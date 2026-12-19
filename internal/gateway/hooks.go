package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/AuthRail/authrail-mcp/internal/gateway/wire"
	"github.com/AuthRail/authrail-mcp/internal/telemetry"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/types/known/structpb"
)

type Hooks struct {
	wire.UnimplementedExtMcpServer
	API *API
}

func denied() *wire.AuthorizationError {
	return &wire.AuthorizationError{Code: wire.AuthorizationError_PERMISSION_DENIED, Reason: "Account action is not available"}
}

func (h *Hooks) CheckRequest(ctx context.Context, request *wire.McpRequest) (*wire.McpRequestResult, error) {
	carrier := http.Header{}
	for _, header := range request.Headers {
		if (strings.EqualFold(header.Key, "traceparent") || strings.EqualFold(header.Key, "tracestate")) && len(header.Value) < 512 {
			carrier.Set(header.Key, string(header.Value))
		}
	}
	ctx = otel.GetTextMapPropagator().Extract(ctx, propagation.HeaderCarrier(carrier))
	ctx, end := telemetry.Begin(ctx, "gateway.hook.request", trace.SpanKindServer)
	outcome := "denied"
	defer func() { end(outcome) }()
	fail := func() (*wire.McpRequestResult, error) {
		return &wire.McpRequestResult{
			Result: &wire.McpRequestResult_Error{Error: denied()}}, nil
	}
	if len(request.ServiceNames) != 1 || !validTarget(request.ServiceNames[0]) || len(request.McpRequest) > maxBody/2 {
		return fail()
	}
	if request.Method != "server/discover" && request.Method != "initialize" && request.Method != "notifications/initialized" &&
		request.Method != "tools/list" && request.Method != "tools/call" {
		return fail()
	}
	ticket := ""

	for _, header := range request.Headers {

		if strings.EqualFold(header.Key, ticketHeader) {
			if ticket != "" || !validTicket(string(header.Value)) {
				return fail()
			}
			ticket = string(header.Value)
		}
	}

	if ticket == "" {
		return fail()
	}
	params := request.McpRequest
	if len(params) == 0 {
		params = []byte("{}")
	}
	if !json.Valid(params) {
		return fail()
	}
	check := RequestCheck{Ticket: ticket, Target: request.ServiceNames[0], Protocol: "mcp", Method: request.Method, Params: string(params)}
	if request.MetadataContext != nil {
		check.SessionID = metadataText(request.MetadataContext, "sessionId")
	}
	outputSchema := ""
	if request.Method == "tools/call" {
		resolution, err := h.API.resolve(ctx, ticket)
		var input struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err != nil || resolution.Target != check.Target || resolution.Protocol != "mcp" || resolution.ReviewedTool == nil || json.Unmarshal(params, &input) != nil || input.Name != resolution.ReviewedTool.Name || ValidateReviewedSchema(resolution.ReviewedTool.InputSchema, input.Arguments) != nil {
			return fail()
		}
		outputSchema = string(resolution.ReviewedTool.OutputSchema)
	}
	permission, err := h.API.request(ctx, check)
	if err != nil || !permission.DeadlineAt.After(time.Now()) {
		return fail()
	}
	if request.Method == "tools/call" && !validTicket(permission.AttemptToken) {
		return fail()
	}
	mutation := &wire.HeaderMutation{Remove: []string{ticketHeader, "Authorization", "Cookie", "X-Organisation-Id"}}
	if permission.Authorization != nil {
		// Set/remove ordering is gateway-defined; do not remove the newly set value.
		mutation.Remove = []string{ticketHeader, "Cookie", "X-Organisation-Id"}
		mutation.Set = []*wire.McpHeader{{Key: "Authorization", Value: []byte(*permission.Authorization)}}
	}
	propagated := http.Header{}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(propagated))
	metadata, err := structpb.NewStruct(map[string]interface{}{"outputSchema": outputSchema, "attemptToken": permission.AttemptToken, "traceparent": propagated.Get("traceparent"), "tracestate": propagated.Get("tracestate")})
	if err != nil {
		return fail()
	}
	outcome = "ok"
	return &wire.McpRequestResult{Result: &wire.McpRequestResult_Pass{Pass: &wire.Pass{}},
		HeaderMutation: mutation, Metadata: metadata}, nil
}

func (h *Hooks) CheckResponse(ctx context.Context, response *wire.McpResponse) (*wire.McpResponseResult, error) {
	ctx = otel.GetTextMapPropagator().Extract(ctx, propagation.HeaderCarrier(http.Header{
		"Traceparent": []string{metadataText(response.MetadataContext, "traceparent")},
		"Tracestate":  []string{metadataText(response.MetadataContext, "tracestate")},
	}))
	ctx, end := telemetry.Begin(ctx, "gateway.hook.response", trace.SpanKindServer)
	outcome := "denied"
	defer func() { end(outcome) }()
	fail := func() (*wire.McpResponseResult, error) {
		return &wire.McpResponseResult{
			Result: &wire.McpResponseResult_Error{Error: denied()}}, nil
	}
	if response.Method != "tools/call" || len(response.ServiceNames) != 1 ||
		!validTarget(response.ServiceNames[0]) || len(response.McpResponse) > maxBody/2 || !json.Valid(response.McpResponse) {
		return fail()
	}
	attempt := metadataText(response.MetadataContext, "attemptToken")

	if !validTicket(attempt) {
		return fail()
	}
	var result struct {
		StructuredContent json.RawMessage `json:"structuredContent"`
		IsError           bool            `json:"isError"`
	}
	contractValid := json.Unmarshal(response.McpResponse, &result) == nil && !result.IsError && ValidateReviewedSchema(json.RawMessage(metadataText(response.MetadataContext, "outputSchema")), result.StructuredContent) == nil
	retainCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := h.API.response(retainCtx, ResponseCheck{ReviewedContractValid: &contractValid, AttemptToken: attempt, Target: response.ServiceNames[0],
		Protocol: "mcp", Method: response.Method, Result: string(response.McpResponse)}); err != nil {
		return fail()
	}
	outcome = "ok"
	if !contractValid {
		outcome = "invalid_result"
	}
	return &wire.McpResponseResult{Result: &wire.McpResponseResult_Pass{Pass: &wire.Pass{}}}, nil
}

func metadataText(metadata *structpb.Struct, key string) string {
	if metadata == nil {
		return ""
	}
	value := metadata.Fields[key]
	if value == nil {
		return ""
	}
	return value.GetStringValue()
}
