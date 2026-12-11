package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxDataReadBytes = 32 << 10

var errUntrustedData = errors.New("untrusted data source response")

type DataReadInput struct {
	Endpoint      string          `json:"endpoint"`
	Authorization string          `json:"authorization"`
	ToolName      string          `json:"toolName"`
	Arguments     json.RawMessage `json:"arguments"`
	ToolSHA256    string          `json:"toolSha256"`
	TimeoutMS     int             `json:"timeoutMs"`
}

// DataReader executes one privately reviewed read, never an assistant-selected tool.
type DataReader struct {
	api       *API
	capacity  chan struct{}
	newClient func(context.Context, DiscoveryInput) (*http.Client, *http.Transport, error)
}

func NewDataReader(api *API) *DataReader {
	return &DataReader{api: api, capacity: make(chan struct{}, 8), newClient: discoveryHTTPClient}
}
func (d *DataReader) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+d.api.token)) != 1 {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		var input DataReadInput
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF || !validDataReadInput(input) {
			http.Error(w, "Invalid data read", http.StatusBadRequest)
			return
		}
		select {
		case d.capacity <- struct{}{}:
			defer func() { <-d.capacity }()
		default:
			http.Error(w, "Data reader busy", http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), time.Duration(input.TimeoutMS)*time.Millisecond)
		defer cancel()
		client, transport, err := d.newClient(ctx, DiscoveryInput{Endpoint: input.Endpoint, Authorization: input.Authorization})
		if err != nil {
			http.Error(w, "Data source unavailable", http.StatusBadGateway)
			return
		}
		defer transport.CloseIdleConnections()
		result, err := readMCPData(ctx, client, input)
		if err != nil {
			if errors.Is(err, errUntrustedData) {
				http.Error(w, "Data source response could not be verified.", http.StatusUnprocessableEntity)
				return
			}
			http.Error(w, "Data source unavailable", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Result json.RawMessage `json:"result"`
		}{result})
	})
}
func validDataReadInput(input DataReadInput) bool {
	digest, err := hex.DecodeString(input.ToolSHA256)
	return discoveryToolName.MatchString(input.ToolName) && err == nil && len(digest) == sha256.Size && strings.ToLower(input.ToolSHA256) == input.ToolSHA256 &&
		input.TimeoutMS >= 100 && input.TimeoutMS <= 10000 && len(input.Authorization) <= 32768 && (input.Authorization == "" || discoveryBearer.MatchString(input.Authorization)) &&
		len(input.Arguments) <= maxDataReadBytes && discoveryObject(input.Arguments)
}

func readMCPData(ctx context.Context, client *http.Client, input DataReadInput) (json.RawMessage, error) {
	snapshot, err := collectDiscovery(ctx, client, input.Endpoint)
	if err != nil {
		return nil, errBoundary
	}
	var selected *DiscoveryTool
	for i := range snapshot.Tools {
		if snapshot.Tools[i].Name == input.ToolName {
			selected = &snapshot.Tools[i]
			break
		}
	}
	if selected == nil || !readOnlyDataTool(*selected) {
		return nil, errUntrustedData
	}
	digest, err := dataToolDigest(*selected)
	if err != nil || subtle.ConstantTimeCompare([]byte(digest), []byte(input.ToolSHA256)) != 1 || ValidateReviewedSchema(selected.InputSchema, input.Arguments) != nil {
		return nil, errUntrustedData
	}
	params, err := json.Marshal(struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}{input.ToolName, input.Arguments})
	if err != nil {
		return nil, errBoundary
	}
	transport := &recordingTransport{Transport: &mcp.StreamableClientTransport{Endpoint: input.Endpoint, HTTPClient: client, MaxRetries: -1, DisableStandaloneSSE: true, MaxEventSize: maxBody}, params: params}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "authrail-data-reader", Version: "0.1.0"}, nil).Connect(ctx, transport, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		return nil, errBoundary
	}
	defer session.Close()
	_, callErr := session.CallTool(ctx, &mcp.CallToolParams{Name: input.ToolName, Arguments: json.RawMessage(input.Arguments)})
	raw, err := transport.result()
	if err != nil {
		if errors.Is(callErr, errOversized) {
			return nil, errUntrustedData
		}
		return nil, errBoundary
	}
	var result struct {
		IsError           bool            `json:"isError"`
		StructuredContent json.RawMessage `json:"structuredContent"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return nil, errUntrustedData
	}
	if result.IsError {
		return nil, errBoundary
	}
	if callErr != nil || len(result.StructuredContent) > maxDataReadBytes || !discoveryObject(result.StructuredContent) {
		return nil, errUntrustedData
	}
	if len(selected.OutputSchema) > 0 && ValidateReviewedSchema(selected.OutputSchema, result.StructuredContent) != nil {
		return nil, errUntrustedData
	}
	return bytes.Clone(result.StructuredContent), nil
}
func readOnlyDataTool(tool DiscoveryTool) bool {
	var annotations struct {
		ReadOnlyHint    bool `json:"readOnlyHint"`
		DestructiveHint bool `json:"destructiveHint"`
	}
	if json.Unmarshal(tool.Annotations, &annotations) != nil || !annotations.ReadOnlyHint || annotations.DestructiveHint {
		return false
	}
	var execution struct {
		TaskSupport string `json:"taskSupport"`
	}
	return len(tool.Execution) == 0 || json.Unmarshal(tool.Execution, &execution) == nil && execution.TaskSupport != "required"
}

// Match canonicalCustomMcp in the API: recursively sorted keys and JSON number/string encoding.
func dataToolDigest(tool DiscoveryTool) (string, error) {
	raw, err := json.Marshal(tool)
	if err != nil {
		return "", errBoundary
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return "", errBoundary
	}
	var canonical bytes.Buffer
	if !writeDataCanonical(&canonical, value, 0) {
		return "", errBoundary
	}
	digest := sha256.Sum256(canonical.Bytes())
	return hex.EncodeToString(digest[:]), nil
}
func writeDataCanonical(out *bytes.Buffer, value any, depth int) bool {
	if depth > 40 {
		return false
	}
	switch v := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool {
			a, b := utf16.Encode([]rune(keys[i])), utf16.Encode([]rune(keys[j]))
			for k := 0; k < len(a) && k < len(b); k++ {
				if a[k] != b[k] {
					return a[k] < b[k]
				}
			}
			return len(a) < len(b)
		})
		out.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			writeDataString(out, key)
			out.WriteByte(':')
			if !writeDataCanonical(out, v[key], depth+1) {
				return false
			}
		}
		out.WriteByte('}')
	case []any:
		out.WriteByte('[')
		for i, child := range v {
			if i > 0 {
				out.WriteByte(',')
			}
			if !writeDataCanonical(out, child, depth+1) {
				return false
			}
		}
		out.WriteByte(']')
	case string:
		writeDataString(out, v)
	case float64:
		if v == 0 {
			out.WriteByte('0')
			return true
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return false
		}
		out.Write(raw)
	case bool:
		if v {
			out.WriteString("true")
		} else {
			out.WriteString("false")
		}
	case nil:
		out.WriteString("null")
	default:
		return false
	}
	return true
}
func writeDataString(out *bytes.Buffer, value string) {
	const hexChars = "0123456789abcdef"
	out.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			if r < 0x20 {
				out.WriteString(`\u00`)
				out.WriteByte(hexChars[r>>4])
				out.WriteByte(hexChars[r&15])
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
}
