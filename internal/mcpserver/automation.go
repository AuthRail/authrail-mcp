package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxAutomationRevision = 2147483646

type automationPolicyPublishInput struct {
	PolicyID                   string `json:"policyId"`
	VersionID                  string `json:"versionId"`
	IdempotencyKey             string `json:"idempotencyKey" jsonschema:"Stable UUID reused only for identical publication input"`
	ExpectedRevision           int    `json:"expectedRevision" jsonschema:"Exact saved draft revision, not the published version number"`
	ExpectedAutomationRevision int    `json:"expectedAutomationRevision" jsonschema:"Current human-granted automation revision returned by authrail_get_assistant_automation"`
	AllowUnassessedCoverage    *bool  `json:"allowUnassessedCoverage,omitempty"`
}

type automationRailPublishInput struct {
	RailID                     string `json:"railId"`
	VersionID                  string `json:"versionId"`
	IdempotencyKey             string `json:"idempotencyKey" jsonschema:"Stable UUID reused only for identical publication input"`
	ExpectedRevision           int    `json:"expectedRevision" jsonschema:"Exact saved and tested draft revision"`
	ExpectedAutomationRevision int    `json:"expectedAutomationRevision" jsonschema:"Current human-granted automation revision returned by authrail_get_assistant_automation"`
}

type automationRailActivationInput struct {
	DeploymentID               string   `json:"deploymentId"`
	IdempotencyKey             string   `json:"idempotencyKey" jsonschema:"Stable UUID reused only for this exact activation"`
	ExpectedSequence           int      `json:"expectedSequence" jsonschema:"Current saved deployment sequence"`
	RailVersionIDs             []string `json:"railVersionIds" jsonschema:"One to 128 unique published Rail VERSION UUIDs; include every Rail that must remain selected"`
	Mode                       string   `json:"mode" jsonschema:"enforce; this tool cannot assert a new executor boundary"`
	ExpectedAutomationRevision int      `json:"expectedAutomationRevision" jsonschema:"Current human-granted automation revision returned by authrail_get_assistant_automation"`
}

func addAssistantAutomationTools(server *mcp.Server, backend *Backend, scopes []string) {
	if slices.Contains(scopes, Scope) {
		mcp.AddTool(server, &mcp.Tool{Name: "authrail_get_assistant_automation", Description: "Read the current automation choices and human-granted authority for this exact assistant and workspace. Read these settings before automatic publication or activation. Automatic business actions still follow active Rails and required approvals. The assistant cannot change its own grant; changes require the person to use Automation in Assistant connections.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
			func(ctx context.Context, _ *mcp.CallToolRequest, _ noArguments) (*mcp.CallToolResult, map[string]any, error) {
				token, identity := requestIdentity(ctx)
				data, err := backend.delegatedRead(ctx, token, "authrail_get_assistant_automation", "/organisation/mcp/assistant-automation", Scope, identity)
				if err != nil {
					return nil, nil, err
				}
				if !validAssistantAutomationSettings(data) {
					return nil, nil, errBackend
				}
				return nil, data, nil
			})
	}
	if slices.Contains(scopes, PoliciesManageScope) {
		mcp.AddTool(server, &mcp.Tool{Name: "authrail_publish_policy", Description: "Publish the exact saved Policy draft only under the person's explicit current Policy automation grant. Read automation settings and the saved draft first. Current permissions, owner, audience, publication checks and any mandatory independent review still apply. Reuse the UUID only for identical input. If automatic publication is not granted or the change is outside its scope, prepare the existing human Policy review handoff; do not claim a person reviewed this revision or reconnect solely because automation is unavailable."},
			func(ctx context.Context, _ *mcp.CallToolRequest, input automationPolicyPublishInput) (*mcp.CallToolResult, map[string]any, error) {
				if !validAutomationPublication(input.PolicyID, input.VersionID, input.IdempotencyKey, input.ExpectedRevision, input.ExpectedAutomationRevision) {
					return nil, nil, errors.New("Supply exact Policy and draft version UUIDs, positive saved and automation revisions, and a stable publication UUID")
				}
				body := automationPublicationBody(input.IdempotencyKey, input.ExpectedRevision, input.ExpectedAutomationRevision)
				if input.AllowUnassessedCoverage != nil {
					body["allowUnassessedCoverage"] = *input.AllowUnassessedCoverage
				}
				token, identity := requestIdentity(ctx)
				data, err := backend.delegatedCall(ctx, token, "authrail_publish_policy", http.MethodPost,
					"/organisation/mcp/policy-workspace/"+input.PolicyID+"/versions/"+input.VersionID+"/publish", PoliciesManageScope, body, identity)
				return nil, data, automationFinalizationError(err)
			})
	}
	if slices.Contains(scopes, RuntimeDraftsScope) {
		for _, kind := range []string{"policy", "guard", "data"} {
			name := "authrail_publish_" + kind + "_rail"
			mcp.AddTool(server, &mcp.Tool{Name: name, Description: "Publish an exact saved and tested " + kind + " Rail draft only under the person's explicit current Rail automation grant. Read the current automation settings and draft revision first; all source, test, permission and privacy checks still apply. Publication alone does not apply the Rail: use authorised automatic activation with exact published version IDs, retaining the Rails already selected. If the grant is manual or the change exceeds it, prepare the existing human Rail review handoff. Never fabricate review or bypass a missing grant."},
				func(ctx context.Context, _ *mcp.CallToolRequest, input automationRailPublishInput) (*mcp.CallToolResult, map[string]any, error) {
					if !validAutomationPublication(input.RailID, input.VersionID, input.IdempotencyKey, input.ExpectedRevision, input.ExpectedAutomationRevision) {
						return nil, nil, errors.New("Supply exact Rail and draft version UUIDs, positive saved and automation revisions, and a stable publication UUID")
					}
					token, identity := requestIdentity(ctx)
					data, err := backend.delegatedCall(ctx, token, name, http.MethodPost,
						"/organisation/mcp/"+kind+"-rails/"+input.RailID+"/drafts/"+input.VersionID+"/publish", RuntimeDraftsScope,
						automationPublicationBody(input.IdempotencyKey, input.ExpectedRevision, input.ExpectedAutomationRevision), identity)
					return nil, data, automationFinalizationError(err)
				})
		}
	}
	if slices.Contains(scopes, RuntimeDeploymentsScope) {
		mcp.AddTool(server, &mcp.Tool{Name: "authrail_activate_assistant_rails", Description: "Apply an exact published Rail selection in Enforce only under the person's explicit current Rail automation grant and AuthRail's retained protected-executor authority. Read automation settings and the latest deployment sequence first. Include every published Rail version to retain. This tool cannot establish or assert a new executor boundary, change automation settings or grant itself another account. If automatic activation is unavailable or the change exceeds the grant, prepare the existing human activation review instead. Reuse the UUID only for the identical selection and sequence."},
			func(ctx context.Context, _ *mcp.CallToolRequest, input automationRailActivationInput) (*mcp.CallToolResult, map[string]any, error) {
				if !validAutomaticActivation(input) {
					return nil, nil, errors.New("Supply exact deployment and activation UUIDs, current sequence, positive automation revision, one to 128 unique published Rail version UUIDs and enforce mode")
				}
				body := map[string]any{"idempotencyKey": input.IdempotencyKey, "expectedSequence": input.ExpectedSequence,
					"railVersionIds": input.RailVersionIDs, "mode": input.Mode, "expectedAutomationRevision": input.ExpectedAutomationRevision}
				token, identity := requestIdentity(ctx)
				data, err := backend.delegatedCall(ctx, token, "authrail_activate_assistant_rails", http.MethodPost,
					"/organisation/mcp/runtime/deployments/"+input.DeploymentID+"/automatic-activation", RuntimeDeploymentsScope, body, identity)
				return nil, data, automationFinalizationError(err)
			})
	}
}

func validAutomationPublication(resourceID, versionID, key string, revision, automationRevision int) bool {
	return frameworkID.MatchString(resourceID) && frameworkID.MatchString(versionID) && frameworkID.MatchString(key) &&
		revision > 0 && revision <= maxAutomationRevision && automationRevision > 0 && automationRevision <= maxAutomationRevision
}

func automationPublicationBody(key string, revision, automationRevision int) map[string]any {
	return map[string]any{"idempotencyKey": key, "expectedRevision": revision, "expectedAutomationRevision": automationRevision}
}

func validAutomaticActivation(input automationRailActivationInput) bool {
	if !frameworkID.MatchString(input.DeploymentID) || !frameworkID.MatchString(input.IdempotencyKey) ||
		input.ExpectedSequence < 0 || input.ExpectedSequence > maxAutomationRevision || input.ExpectedAutomationRevision < 1 ||
		input.ExpectedAutomationRevision > maxAutomationRevision || input.Mode != "enforce" || len(input.RailVersionIDs) < 1 || len(input.RailVersionIDs) > 128 {
		return false
	}
	seen := make(map[string]bool, len(input.RailVersionIDs))
	for _, id := range input.RailVersionIDs {
		if !frameworkID.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func automationFinalizationError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, errBackend) {
		return errors.New("AuthRail could not verify the automatic change. Completion is not confirmed; inspect the saved state before retrying the identical command with its original UUID")
	}
	return fmt.Errorf("%w. Read the current automation grant and exact saved state; if human review is required, prepare its existing secure handoff instead", err)
}

// This read exposes the authority summary, never stored credentials or arbitrary API fields.
func validAssistantAutomationSettings(data map[string]any) bool {
	allowed := []string{"revision", "appRevision", "available", "assistantName", "deploymentName", "businessMode", "policyMode", "railMode", "allowContextualAI", "scope", "blockers"}
	if len(data) != len(allowed) {
		return false
	}
	for key := range data {
		if !slices.Contains(allowed, key) {
			return false
		}
	}
	revision, revisionOK := data["revision"].(float64)
	appRevision, appRevisionOK := data["appRevision"].(float64)
	_, availableOK := data["available"].(bool)
	_, privacyOK := data["allowContextualAI"].(bool)
	if !revisionOK || revision < 0 || revision > maxAutomationRevision || revision != float64(int(revision)) || !availableOK || !privacyOK ||
		!appRevisionOK || appRevision < 0 || appRevision > maxAutomationRevision || appRevision != float64(int(appRevision)) ||
		!boundedAutomationText(data["assistantName"], 180) || data["businessMode"] != "rails" && data["businessMode"] != "confirm" ||
		data["policyMode"] != "review" && data["policyMode"] != "automatic" || data["railMode"] != "review" && data["railMode"] != "automatic" {
		return false
	}
	if data["deploymentName"] != nil && !boundedAutomationText(data["deploymentName"], 180) {
		return false
	}
	scope, ok := data["scope"].(map[string]any)
	if !ok || len(scope) != 2 || !boundedAutomationTexts(scope["accountNames"], 180) {
		return false
	}
	count, ok := scope["actionCount"].(float64)
	return ok && count >= 0 && count <= 9007199254740991 && count == float64(int64(count)) && boundedAutomationTexts(data["blockers"], 500)
}

func boundedAutomationTexts(value any, maximum int) bool {
	values, ok := value.([]any)
	if !ok {
		return false
	}
	for _, item := range values {
		if !boundedAutomationText(item, maximum) {
			return false
		}
	}
	return true
}

func boundedAutomationText(value any, maximum int) bool {
	text, ok := value.(string)
	return ok && utf8.ValidString(text) && len(text) > 0 && utf8.RuneCountInString(text) <= maximum
}
