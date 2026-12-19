package gateway

import (
	"context"
	"testing"

	"github.com/AuthRail/authrail-mcp/internal/gateway/wire"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestDeniedHooksRecordOutcomeEvenWithoutGRPCError(t *testing.T) {
	previous := otel.GetTracerProvider()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	otel.SetTracerProvider(provider)
	defer otel.SetTracerProvider(previous)
	hooks := &Hooks{}
	ctx := context.Background()
	request, err := hooks.CheckRequest(ctx, &wire.McpRequest{})
	if err != nil || request.GetError() == nil {
		t.Fatal("invalid request was not denied")
	}
	response, err := hooks.CheckResponse(ctx, &wire.McpResponse{})
	if err != nil || response.GetError() == nil {
		t.Fatal("invalid response was not denied")
	}
	spans := recorder.Ended()
	if len(spans) != 2 {
		t.Fatalf("got %d spans", len(spans))
	}
	for i, operation := range []string{"gateway.hook.request", "gateway.hook.response"} {
		attrs := spans[i].Attributes()
		if spans[i].Name() != operation || len(attrs) != 1 || attrs[0].Key != "outcome" || attrs[0].Value.AsString() != "denied" {
			t.Errorf("unexpected %s telemetry", operation)
		}
	}
}
