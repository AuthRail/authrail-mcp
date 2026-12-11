package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func dataReadTool() DiscoveryTool {
	return DiscoveryTool{Name: "read_supplier", InputSchema: json.RawMessage(`{"type":"object","properties":{"recordId":{"type":"string"}},"required":["recordId"],"additionalProperties":false}`), OutputSchema: json.RawMessage(`{"type":"object"}`), Annotations: json.RawMessage(`{"readOnlyHint":true,"destructiveHint":false}`)}
}
func dataReadServer(t *testing.T, tool DiscoveryTool, result string, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" || r.Header.Get("Cookie") != "" || r.Header.Get(ticketHeader) != "" {
			t.Error("private reader credential boundary changed")
			http.Error(w, "denied", 401)
			return
		}
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Error("invalid JSON-RPC request")
			return
		}
		if strings.HasPrefix(request.Method, "notifications/") {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		payload := ""
		switch request.Method {
		case "initialize":
			payload = `{"protocolVersion":"2025-11-25","serverInfo":{"name":"fixture","version":"1"},"capabilities":{"tools":{}}}`
		case "tools/list":
			encoded, _ := json.Marshal(tool)
			payload = `{"tools":[` + string(encoded) + `]}`
		case "tools/call":
			calls.Add(1)
			if !bytes.Contains(request.Params, []byte(`"recordId":"supplier-1"`)) || !bytes.Contains(request.Params, []byte(`"name":"read_supplier"`)) {
				t.Error("reviewed read arguments changed")
			}
			payload = result
		default:
			t.Errorf("unexpected protocol method %s", request.Method)
			http.Error(w, "denied", 400)
			return
		}
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`+string(request.ID)+`,"result":`+payload+`}`)
	}))
}
func readDataFixture(t *testing.T, tool DiscoveryTool, input DataReadInput, result string) (json.RawMessage, error, int32) {
	t.Helper()
	var calls atomic.Int32
	server := dataReadServer(t, tool, result, &calls)
	defer server.Close()
	input.Endpoint = server.URL
	input.Authorization = "Bearer fixture-token"
	client := &http.Client{Transport: &discoveryHTTPTransport{base: http.DefaultTransport, endpoint: server.URL, authorization: input.Authorization}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	value, err := readMCPData(ctx, client, input)
	return value, err, calls.Load()
}
func TestDataReadUsesExactReviewedToolAndPreservesStructuredNumbers(t *testing.T) {
	tool := dataReadTool()
	digest, _ := dataToolDigest(tool)
	raw, err, calls := readDataFixture(t, tool, DataReadInput{ToolName: tool.Name, ToolSHA256: digest, Arguments: json.RawMessage(`{"recordId":"supplier-1"}`)}, `{"content":[],"structuredContent":{"accountId":"finance","recordId":"supplier-1","observedAt":"2026-12-11T00:00:00Z","data":{"amount":9007199254740993}}}`)
	if err != nil || calls != 1 || !bytes.Contains(raw, []byte(`9007199254740993`)) {
		t.Fatalf("read failed or structured number rounded: %s %v %d", raw, err, calls)
	}
}
func TestDataReadRejectsChangedOrNonReadOnlyToolBeforeCall(t *testing.T) {
	original := dataReadTool()
	digest, _ := dataToolDigest(original)
	for _, test := range []struct {
		name   string
		change func(*DiscoveryTool, *DataReadInput)
	}{
		{"tool missing", func(_ *DiscoveryTool, input *DataReadInput) { input.ToolName = "missing" }},
		{"schema drift", func(tool *DiscoveryTool, _ *DataReadInput) { tool.InputSchema = json.RawMessage(`{"type":"object"}`) }},
		{"no read declaration", func(tool *DiscoveryTool, _ *DataReadInput) { tool.Annotations = json.RawMessage(`{}`) }},
		{"destructive declaration", func(tool *DiscoveryTool, _ *DataReadInput) {
			tool.Annotations = json.RawMessage(`{"readOnlyHint":true,"destructiveHint":true}`)
		}},
		{"required remote task", func(tool *DiscoveryTool, _ *DataReadInput) {
			tool.Execution = json.RawMessage(`{"taskSupport":"required"}`)
		}},
		{"invalid reviewed input", func(_ *DiscoveryTool, input *DataReadInput) { input.Arguments = json.RawMessage(`{"recordId":1}`) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			tool := original
			input := DataReadInput{ToolName: tool.Name, ToolSHA256: digest, Arguments: json.RawMessage(`{"recordId":"supplier-1"}`)}
			test.change(&tool, &input)
			_, err, calls := readDataFixture(t, tool, input, `{"content":[],"structuredContent":{}}`)
			if !errors.Is(err, errUntrustedData) || calls != 0 {
				t.Fatalf("invalid read invoked tool: %v %d", err, calls)
			}
		})
	}
}
func TestDataReadRejectsInvalidProviderResult(t *testing.T) {
	tool := dataReadTool()
	digest, _ := dataToolDigest(tool)
	for _, result := range []string{`{"content":[{"type":"text","text":"not evidence"}]}`, `{"content":[],"structuredContent":[],"isError":false}`, `{"content":[],"structuredContent":{},"isError":true}`, `{"content":[],"structuredContent":{"large":"` + strings.Repeat("x", maxDataReadBytes) + `"}}`} {
		_, err, calls := readDataFixture(t, tool, DataReadInput{ToolName: tool.Name, ToolSHA256: digest, Arguments: json.RawMessage(`{"recordId":"supplier-1"}`)}, result)
		if err == nil || calls != 1 {
			t.Fatalf("invalid provider result accepted: %v %d", err, calls)
		}
	}
	tool.OutputSchema = json.RawMessage(`{"type":"object","required":["data"]}`)
	digest, _ = dataToolDigest(tool)
	_, err, _ := readDataFixture(t, tool, DataReadInput{ToolName: tool.Name, ToolSHA256: digest, Arguments: json.RawMessage(`{"recordId":"supplier-1"}`)}, `{"content":[],"structuredContent":{"wrong":true}}`)
	if err == nil {
		t.Fatal("output schema ignored")
	}
}
func TestDataReaderRequiresPrivateServiceAndRejectsPrivateDestination(t *testing.T) {
	reader := NewDataReader(&API{token: "private-fixture-token"})
	base := `{"endpoint":"https://127.0.0.1/mcp","authorization":"Bearer hidden-fixture","toolName":"read_supplier","toolSha256":"` + strings.Repeat("a", 64) + `","arguments":{},"timeoutMs":100}`
	for _, test := range []struct {
		name, method, body, authorization string
		status                            int
	}{
		{"no service access", http.MethodPost, base, "", 401},
		{"wrong service access", http.MethodPost, base, "Bearer wrong", 401},
		{"wrong method", http.MethodGet, base, "Bearer private-fixture-token", 405},
		{"private endpoint", http.MethodPost, base, "Bearer private-fixture-token", 502},
		{"extra field", http.MethodPost, strings.TrimSuffix(base, "}") + `,"unsafe":true}`, "Bearer private-fixture-token", 400},
		{"unbounded timeout", http.MethodPost, strings.Replace(base, `"timeoutMs":100`, `"timeoutMs":10001`, 1), "Bearer private-fixture-token", 400},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, "/data-read", strings.NewReader(test.body))
			if test.authorization != "" {
				request.Header.Set("Authorization", test.authorization)
			}
			response := httptest.NewRecorder()
			reader.Handler().ServeHTTP(response, request)
			if response.Code != test.status {
				t.Fatalf("status %d wanted%d", response.Code, test.status)
			}
			if strings.Contains(response.Body.String(), "hidden-fixture") || strings.Contains(response.Body.String(), "127.0.0.1") {
				t.Fatal("private details escaped")
			}
		})
	}
	request := httptest.NewRequest(http.MethodPost, "/data-read", strings.NewReader(base))
	request.Header.Add("Authorization", "Bearer private-fixture-token")
	request.Header.Add("Authorization", "Bearer private-fixture-token")
	response := httptest.NewRecorder()
	reader.Handler().ServeHTTP(response, request)
	if response.Code != 401 {
		t.Fatal("duplicate service credential accepted")
	}
}
func TestDataToolDigestMatchesAPICanonicalJSON(t *testing.T) {
	tool := DiscoveryTool{Name: "read_supplier", Description: "Finance <read> \u2028 \\u2028", InputSchema: json.RawMessage(`{"type":"object","properties":{"recordId":{"type":"string"},"small":{"minimum":0.000001},"large":{"maximum":1e21}},"required":["recordId"],"additionalProperties":false}`), Annotations: json.RawMessage(`{"destructiveHint":false,"readOnlyHint":true}`)}
	digest, err := dataToolDigest(tool)
	if err != nil || digest != "f357eb41518c1121d64e3934ae5f024082feeb7488de2e8e19d703c099b89a45" {
		t.Fatalf("API canonical hash mismatch %s %v", digest, err)
	}
}

func TestDataReaderClassifiesUntrustedReadsSeparatelyFromAvailability(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*DiscoveryTool)
		result string
		status int
	}{
		{"changed reviewed tool", func(tool *DiscoveryTool) { tool.Description = "changed" }, `{"content":[],"structuredContent":{}}`, 422},
		{"malformed structured output", nil, `{"content":[],"structuredContent":[]}`, 422},
		{"missing structured output", nil, `{"content":[]}`, 422},
		{"oversized structured output", nil, `{"content":[],"structuredContent":{"large":"` + strings.Repeat("x", maxDataReadBytes) + `"}}`, 422},
		{"output schema mismatch", func(tool *DiscoveryTool) {
			tool.OutputSchema = json.RawMessage(`{"type":"object","required":["data"]}`)
		}, `{"content":[],"structuredContent":{}}`, 422},
		{"remote read unavailable", nil, `{"content":[],"isError":true}`, 502},
	} {
		t.Run(test.name, func(t *testing.T) {
			tool := dataReadTool()
			if test.name == "output schema mismatch" {
				test.change(&tool)
			}
			digest, _ := dataToolDigest(tool)
			if test.change != nil && test.name != "output schema mismatch" {
				test.change(&tool)
			}
			var calls atomic.Int32
			server := dataReadServer(t, tool, test.result, &calls)
			defer server.Close()
			reader := NewDataReader(&API{token: "private-fixture-token"})
			reader.newClient = func(_ context.Context, input DiscoveryInput) (*http.Client, *http.Transport, error) {
				base := http.DefaultTransport.(*http.Transport).Clone()
				return &http.Client{Transport: &discoveryHTTPTransport{base: base, endpoint: server.URL, authorization: input.Authorization}}, base, nil
			}
			body, _ := json.Marshal(DataReadInput{Endpoint: server.URL, Authorization: "Bearer fixture-token", ToolName: "read_supplier", ToolSHA256: digest, Arguments: json.RawMessage(`{"recordId":"supplier-1"}`), TimeoutMS: 3000})
			request := httptest.NewRequest(http.MethodPost, "/data-read", bytes.NewReader(body))
			request.Header.Set("Authorization", "Bearer private-fixture-token")
			response := httptest.NewRecorder()
			reader.Handler().ServeHTTP(response, request)
			if response.Code != test.status {
				t.Fatalf("status %d wanted %d: %s", response.Code, test.status, response.Body.String())
			}
			if response.Code == 422 && response.Body.String() != "Data source response could not be verified.\n" {
				t.Fatal("untrusted error leaked details")
			}
		})
	}
	t.Run("network timeout remains unavailable", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(300 * time.Millisecond):
			}
		}))
		defer server.Close()
		tool := dataReadTool()
		digest, _ := dataToolDigest(tool)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		_, err := readMCPData(ctx, server.Client(), DataReadInput{Endpoint: server.URL, ToolName: tool.Name, ToolSHA256: digest, Arguments: json.RawMessage(`{"recordId":"supplier-1"}`)})
		if err == nil || errors.Is(err, errUntrustedData) {
			t.Fatalf("network failure misclassified: %v", err)
		}
	})
}
