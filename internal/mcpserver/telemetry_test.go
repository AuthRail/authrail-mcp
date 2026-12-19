package mcpserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AuthRail/authrail-mcp/internal/telemetry"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Exercise real OTLP/HTTP export and shutdown against an isolated local receiver.
func TestTelemetryToolFailureAndAuthentication(t *testing.T) {
	var mu sync.Mutex
	payloads := map[string]string{}
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		mu.Lock()
		payloads[r.URL.Path] += string(body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(200)
	}))
	defer collector.Close()
	for _, signal := range []string{"TRACES", "METRICS"} {
		t.Setenv("OTEL_EXPORTER_OTLP_"+signal+"_ENDPOINT", collector.URL+"/v1/"+strings.ToLower(signal))
		t.Setenv("OTEL_EXPORTER_OTLP_"+signal+"_HEADERS", "")
		t.Setenv("OTEL_EXPORTER_OTLP_"+signal+"_COMPRESSION", "none")
	}
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "")
	t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment.name=testing")
	stop := telemetry.Start(context.Background(), "authrail-mcp")
	parent := "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		value := r.Header.Get("traceparent")
		if !strings.HasPrefix(value, parent[:36]) || value == parent {
			t.Error("missing child context")
		}
		w.WriteHeader(403)
	}))
	defer api.Close()
	backend := &Backend{origin: api.URL, client: api.Client(), serviceToken: "sensitive-service-token"}
	handler := telemetry.HTTP("mcp.request", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := observeRPC(func(ctx context.Context, _ string, _ mcp.Request) (mcp.Result, error) {
			if _, err := backend.Introspect(ctx, "sensitive-user-credential"); err == nil {
				t.Error("authentication unexpectedly succeeded")
			}
			return &mcp.CallToolResult{IsError: true}, nil
		})
		for _, method := range []string{"tools/call", "sensitive-untrusted-method"} {
			if _, err := call(r.Context(), method, nil); err != nil {
				t.Error(err)
			}
		}
	}))
	req := httptest.NewRequest("POST", "/?token=sensitive-url", nil)
	req.Header.Set("traceparent", parent)
	handler.ServeHTTP(httptest.NewRecorder(), req)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if err := stop(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, path := range []string{"/v1/metrics", "/v1/traces"} {
		body := payloads[path]
		for _, field := range []string{"authrail-mcp", "service.instance.id", "mcp.request", "mcp.tools/call", "mcp.other", "tool_error", "mcp.authenticate", "mcp.introspect", "denied"} {
			if !strings.Contains(body, field) {
				t.Errorf("%s missing %s", path, field)
			}
		}
		if strings.Contains(body, "sensitive-") {
			t.Errorf("%s exposed private material", path)
		}
	}
}
