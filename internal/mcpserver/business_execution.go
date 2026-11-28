package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
)

import "github.com/modelcontextprotocol/go-sdk/mcp"

const BusinessExecuteScope = "business.execute"

var businessBindingDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

type businessRequestInput struct {
	RouteID        string         `json:"routeId"`
	BindingSHA256  string         `json:"bindingSha256"`
	IdempotencyKey string         `json:"idempotencyKey"`
	Arguments      map[string]any `json:"arguments"`
}

// Keep exact JSON number tokens until the API has checked representability.
func (input *businessRequestInput) UnmarshalJSON(raw []byte) error {
	type plain businessRequestInput
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if err := decoder.Decode((*plain)(input)); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("One exact business request is required")
	}
	return nil
}

type businessRequestReference struct {
	RequestID string `json:"requestId"`
}
type businessRequestMutation struct {
	RequestID        string `json:"requestId"`
	ExpectedRevision int    `json:"expectedRevision"`
}

func addBusinessExecutionTools(server *mcp.Server, backend *Backend) {
	addBusinessFileTools(server, backend)
	uuid := map[string]any{"type": "string", "pattern": frameworkID.String()}
	mcp.AddTool(server, &mcp.Tool{Name: "authrail_request_business_action", Description: "Save and request one exact reviewed business action. Use the route and binding returned by AuthRail's reviewed-tool discovery, the reviewed tool's arguments and a UUID idempotency key reused only for identical work. AuthRail checks current authority and Rails. Follow the returned nextStep and continue the saved request instead of creating duplicate work. Submit an authorised approval-gated request to establish its exact approval; an empty approval inbox before submission is not missing reviewer configuration. A sole active workspace member is assigned automatically and confirms personally. Waiting or an unknown outcome never authorises a replacement write.",
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"routeId", "bindingSha256", "idempotencyKey", "arguments"}, "properties": map[string]any{
			"routeId": uuid, "bindingSha256": map[string]any{"type": "string", "pattern": businessBindingDigest.String()}, "idempotencyKey": uuid, "arguments": map[string]any{"type": "object"},
		}},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input businessRequestInput) (*mcp.CallToolResult, map[string]any, error) {
		if !frameworkID.MatchString(input.RouteID) || !frameworkID.MatchString(input.IdempotencyKey) || !businessBindingDigest.MatchString(input.BindingSHA256) || input.Arguments == nil {
			return nil, nil, errors.New("Supply the exact reviewed route, binding digest, UUID idempotency key and tool arguments")
		}
		token, identity := requestIdentity(ctx)
		data, err := backend.businessRequestCall(ctx, token, "authrail_request_business_action", http.MethodPost, "/organisation/mcp/business-requests", input, identity, "")
		return nil, data, err
	})
	mcp.AddTool(server, &mcp.Tool{Name: "authrail_get_business_request", Description: "Read the status of an original saved business request. Only a result AuthRail has approved for release is returned. Follow nextStep: checking, executing and outcome_unknown require inspecting this original request; ready can continue through the resume tool. Awaiting approval does not prove a human decision is missing: inspect the exact approval, then resume the same request at its latest revision if approval is already recorded. This read never dispatches or resumes work.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"requestId"}, "properties": map[string]any{"requestId": uuid}},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input businessRequestReference) (*mcp.CallToolResult, map[string]any, error) {
		if !frameworkID.MatchString(input.RequestID) {
			return nil, nil, errors.New("Choose the original saved request ID")
		}
		token, identity := requestIdentity(ctx)
		data, err := backend.businessRequestCall(ctx, token, "authrail_get_business_request", http.MethodGet, "/organisation/mcp/business-requests/"+input.RequestID, nil, identity, input.RequestID)
		return nil, data, err
	})
	for _, operation := range []struct{ name, path, description string }{
		{"authrail_resume_business_request", "resume", "Continue the same saved request using the latest revision returned by its status read. After its exact human approval is recorded, resume this original request without asking for that approval again. AuthRail rechecks authority and facts, recovers original evidence, and permits a new attempt only when its backend has proven the previous provider call never started or otherwise established safe recovery. This tool is not a blind duplicate write; unknown or failed alone proves no absence of effects. No replacement arguments or reviewer configuration are accepted. Follow nextStep rather than refusing all continuation."},
		{"authrail_cancel_business_request", "cancel", "Request cancellation of the original saved work at its current revision. Cancellation cannot undo a dispatched effect and does not prove an external provider stopped."},
	} {
		mcp.AddTool(server, &mcp.Tool{Name: operation.name, Description: operation.description,
			InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"requestId", "expectedRevision"}, "properties": map[string]any{"requestId": uuid, "expectedRevision": map[string]any{"type": "integer", "minimum": 1}}},
		}, func(ctx context.Context, _ *mcp.CallToolRequest, input businessRequestMutation) (*mcp.CallToolResult, map[string]any, error) {
			if !frameworkID.MatchString(input.RequestID) || input.ExpectedRevision < 1 {
				return nil, nil, errors.New("Supply the original saved request ID and its latest positive revision")
			}
			token, identity := requestIdentity(ctx)
			data, err := backend.businessRequestCall(ctx, token, operation.name, http.MethodPost, "/organisation/mcp/business-requests/"+input.RequestID+"/"+operation.path,
				map[string]int{"expectedRevision": input.ExpectedRevision}, identity, input.RequestID)
			return nil, data, err
		})
	}
}

func (b *Backend) businessRequestCall(ctx context.Context, token, tool, method, path string, input any, identity Identity, expectedID string) (map[string]any, error) {
	data, err := b.delegatedCall(ctx, token, tool, method, path, BusinessExecuteScope, input, identity)
	if err != nil {
		return nil, err
	}
	safe, err := safeBusinessRequest(data)
	if err != nil || expectedID != "" && safe["requestId"] != expectedID {
		return nil, errBackend
	}
	return safe, nil
}

func safeBusinessRequest(data map[string]any) (map[string]any, error) {
	allowed := map[string]bool{"requestId": true, "revision": true, "status": true, "actionId": true, "approvalRequestId": true, "resultReleased": true, "result": true, "requiresRefresh": true, "taskState": true, "cancellationRequested": true}
	for key := range data {
		if !allowed[key] {
			return nil, errBackend
		}
	}
	requestID, _ := data["requestId"].(string)
	revision, ok := data["revision"].(float64)
	if !frameworkID.MatchString(requestID) || !ok || revision < 1 || revision > 9007199254740991 || revision != float64(int64(revision)) {
		return nil, errBackend
	}
	status, _ := data["status"].(string)
	validStatus := map[string]bool{"checking": true, "awaiting_approval": true, "ready": true, "executing": true, "checking_result": true, "succeeded": true, "failed": true, "blocked": true, "result_withheld": true, "outcome_unknown": true, "cancelled": true, "superseded": true}
	released, ok := data["resultReleased"].(bool)
	_, hasResult := data["result"]
	if !validStatus[status] || !ok || released && (status != "succeeded" || !hasResult) || !released && hasResult {
		return nil, errBackend
	}
	for _, key := range []string{"actionId", "approvalRequestId"} {
		if value, exists := data[key]; exists {
			id, ok := value.(string)
			if !ok || !frameworkID.MatchString(id) {
				return nil, errBackend
			}
		}
	}
	if value, exists := data["requiresRefresh"]; exists {
		if _, ok := value.(bool); !ok {
			return nil, errBackend
		}
	}
	if value, exists := data["cancellationRequested"]; exists {
		if _, ok := value.(bool); !ok {
			return nil, errBackend
		}
	}
	if value, exists := data["taskState"]; exists {
		state, ok := value.(string)
		states := map[string]bool{"TASK_STATE_UNSPECIFIED": true, "TASK_STATE_SUBMITTED": true, "TASK_STATE_WORKING": true, "TASK_STATE_COMPLETED": true, "TASK_STATE_FAILED": true, "TASK_STATE_CANCELED": true, "TASK_STATE_INPUT_REQUIRED": true, "TASK_STATE_REJECTED": true, "TASK_STATE_AUTH_REQUIRED": true}
		if !ok || !states[state] {
			return nil, errBackend
		}
	}
	// Derive guidance only after validating the API result; never forward agent or
	// upstream instructions as continuation authority. Guidance itself cannot dispatch.
	safe := make(map[string]any, len(data)+1)
	for key, value := range data {
		safe[key] = value
	}
	requiresRefresh, _ := data["requiresRefresh"].(bool)
	safe["nextStep"] = businessRequestNextStep(status, requiresRefresh, released, requestID, revision)
	// Keep output within the same bounded protocol envelope as the API response.
	encoded, err := json.Marshal(safe)
	if err != nil || len(encoded) > maxResponse {
		return nil, errBackend
	}
	return safe, nil
}

// These are navigation instructions, not assertions of approval, safe retry or provider effects.
func businessRequestNextStep(status string, requiresRefresh, released bool, requestID string, revision float64) map[string]any {
	step := map[string]any{
		"action":    "inspect_original",
		"tool":      "authrail_get_business_request",
		"arguments": map[string]any{"requestId": requestID},
		"message":   "Inspect this original saved request for its next retained outcome. Do not create a duplicate business request.",
	}
	resume := func(message string) {
		step["action"] = "resume_original"
		step["tool"] = "authrail_resume_business_request"
		step["arguments"] = map[string]any{"requestId": requestID, "expectedRevision": revision}
		step["message"] = message
	}
	switch status {
	case "ready":
		resume("Resume this same saved request at the returned revision. AuthRail will recheck authority and facts; do not create a new intent or repeat a recorded approval.")
	case "awaiting_approval":
		step["action"] = "check_exact_approval"
		delete(step, "tool")
		delete(step, "arguments")
		step["requestId"] = requestID
		step["expectedRevision"] = revision
		step["message"] = "Inspect the exact approval attached to this original request. If it is pending, obtain its assigned human review link. If approval is already recorded, read the latest request revision and resume this same request; do not ask for the same decision again. A sole active workspace member is assigned automatically. An empty approval inbox is not evidence that reviewer configuration is missing. Never create a replacement write."
		if requiresRefresh {
			resume("Resume this original request at the returned revision so AuthRail can refresh its exact review and current authority. If a changed review still requires a human decision, obtain that exact assigned review. This does not approve anything or authorise a duplicate write. A sole active workspace member is assigned automatically; do not invent reviewer setup from an empty inbox.")
		}
	case "checking", "executing", "checking_result":
		step["message"] = "Work is still being checked or executed. Inspect this original saved request and retain its identity. Do not claim completion or create a duplicate write."
	case "outcome_unknown":
		step["message"] = "Inspect the original request and its retained Action evidence. The provider outcome is unknown; this is neither success nor proof of no effects. When the user has authorised continuation, use the same request's latest revision with authrail_resume_business_request so AuthRail can inspect original evidence and enforce safe recovery. Do not create or dispatch a replacement write based on this status."
	case "failed":
		step["action"] = "inspect_failure"
		step["message"] = "Inspect this original request and its retained Action failure before further work. Failed alone does not prove no provider effects or authorise a retry. When the user has authorised continuation, use the same request's latest revision with authrail_resume_business_request and let AuthRail decide whether its retained evidence permits recovery. Do not invent a replacement request."
	case "succeeded":
		delete(step, "tool")
		delete(step, "arguments")
		if released {
			step["action"] = "show_released_result"
			step["message"] = "Show the released result and its retained Activity Record. This request succeeded; do not repeat the business action."
		} else {
			step["action"] = "inspect_result_access"
			step["message"] = "Execution succeeded but this response contains no released result. Check current result access; do not invent provider data or repeat the action."
		}
	case "result_withheld":
		step["action"] = "inspect_result_access"
		step["message"] = "Inspect this original request's result-access decision. No provider result was released; do not infer its contents or repeat the business action to bypass that decision."
	case "blocked", "cancelled", "superseded":
		step["action"] = "inspect_terminal_state"
		step["message"] = "Inspect the original request's retained reason and current authority. Do not resume or replace it automatically. Cancellation or supersession does not prove an already dispatched provider effect was undone."
	}
	return step
}
