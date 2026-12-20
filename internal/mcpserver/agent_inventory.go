package mcpserver

import (
	"errors"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"net/url"
)

const AgentInventoryReadScope = "agent_inventory.read"
const AgentInventoryManageScope = "agent_inventory.manage"

type agentInventoryFields struct {
	Name           string   `json:"name" jsonschema:"AI system business name, 2 to 180 characters"`
	Description    string   `json:"description,omitempty" jsonschema:"Optional description, up to 2000 characters"`
	Purpose        string   `json:"purpose" jsonschema:"Reviewed business purpose, 3 to 2000 characters"`
	HumanOversight string   `json:"humanOversight" jsonschema:"Who oversees the system and how, 3 to 2000 characters"`
	DepartmentIDs  []string `json:"departmentIds" jsonschema:"Exact active department UUIDs defining audience; empty means no department restriction"`
	TeamIDs        []string `json:"teamIds" jsonschema:"Exact active team UUIDs defining audience; use only returned workspace IDs"`
}
type agentInventoryListInput struct {
	Query     string `json:"query,omitempty"`
	Lifecycle string `json:"lifecycle,omitempty"`
	Cursor    string `json:"cursor,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}
type agentInventoryItemInput struct {
	ItemID string `json:"itemId"`
}
type agentInventoryHistoryInput struct {
	ItemID string `json:"itemId"`
	Cursor string `json:"cursor,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}
type agentInventoryRevisionInput struct {
	ItemID     string `json:"itemId"`
	RevisionID string `json:"revisionId"`
	Section    string `json:"section,omitempty" jsonschema:"overview, providers or audience; default overview"`
	Cursor     string `json:"cursor,omitempty"`
	Limit      int    `json:"limit,omitempty"`
}
type agentInventoryCreateInput struct {
	IdempotencyKey string               `json:"idempotencyKey" jsonschema:"Stable UUID reused only for identical retries"`
	Fields         agentInventoryFields `json:"fields"`
}
type agentInventoryUpdateInput struct {
	ItemID         string               `json:"itemId"`
	IdempotencyKey string               `json:"idempotencyKey"`
	Revision       int                  `json:"revision" jsonschema:"Exact current revision read before editing"`
	Fields         agentInventoryFields `json:"fields"`
}
type agentInventoryLifecycleInput struct {
	ItemID           string `json:"itemId"`
	IdempotencyKey   string `json:"idempotencyKey"`
	Revision         int    `json:"revision"`
	CurrentLifecycle string `json:"currentLifecycle"`
	Lifecycle        string `json:"lifecycle"`
}
type agentInventoryReviewInput struct {
	ItemID   string `json:"itemId"`
	Revision int    `json:"revision"`
	Action   string `json:"action" jsonschema:"confirm, adopt_revision or discovery_setup; a person must decide in AuthRail"`
}

func validInventoryLifecycle(value string) bool {
	return value == "active" || value == "inactive" || value == "archived"
}
func addAgentInventoryReadTools(server *mcp.Server, backend *Backend) {
	addWorkspaceTool(server, backend, delegatedToolInput[agentInventoryListInput]{name: "authrail_list_agent_inventory", description: "Find visible AI systems and discovered, unconfirmed integrations. Configuration and discovery do not prove execution identity or turn on protection. Continue with the returned cursor.", scope: AgentInventoryReadScope, method: http.MethodGet, readonly: true, prepare: func(input agentInventoryListInput) (string, any, error) {
		if input.Limit > 20 || input.Lifecycle != "" && !validInventoryLifecycle(input.Lifecycle) {
			return "", nil, errors.New("Use a page up to20 and a valid lifecycle")
		}
		q := url.Values{}
		if input.Query != "" {
			q.Set("query", input.Query)
		}
		if input.Lifecycle != "" {
			q.Set("lifecycle", input.Lifecycle)
		}
		query, err := workspacePage(q, workspacePageInput{Cursor: input.Cursor, Limit: input.Limit})
		return "/organisation/mcp/agent-inventory?" + query, nil, err
	}})
	addWorkspaceTool(server, backend, delegatedToolInput[agentInventoryItemInput]{name: "authrail_get_agent_inventory_item", description: "Read current visible AI system identity and its revision overview. Follow exact revision sections for providers and audience, and the history tool for retained configurations.", scope: AgentInventoryReadScope, method: http.MethodGet, readonly: true, prepare: func(input agentInventoryItemInput) (string, any, error) {
		if !frameworkID.MatchString(input.ItemID) {
			return "", nil, errors.New("Use an exact AI system UUID")
		}
		return "/organisation/mcp/agent-inventory/" + input.ItemID, nil, nil
	}})
	addWorkspaceTool(server, backend, delegatedToolInput[agentInventoryHistoryInput]{name: "authrail_get_agent_inventory_history", description: "Read bounded retained configuration revision summaries for a visible AI system. Current and original revision audiences apply; use exact revision reads for content.", scope: AgentInventoryReadScope, method: http.MethodGet, readonly: true, prepare: func(input agentInventoryHistoryInput) (string, any, error) {
		if !frameworkID.MatchString(input.ItemID) || input.Limit > 20 {
			return "", nil, errors.New("Use the exact AI system and page up to20")
		}
		q, err := workspacePage(url.Values{}, workspacePageInput{Cursor: input.Cursor, Limit: input.Limit})
		return "/organisation/mcp/agent-inventory/" + input.ItemID + "/history?" + q, nil, err
	}})
	addWorkspaceTool(server, backend, delegatedToolInput[agentInventoryRevisionInput]{name: "authrail_get_agent_inventory_revision", description: "Read one exact immutable AI configuration in bounded sections. Overview identifies purpose, oversight and classification; providers and audience return pages with explicit continuation. No hidden truncation.", scope: AgentInventoryReadScope, method: http.MethodGet, readonly: true, prepare: func(input agentInventoryRevisionInput) (string, any, error) {
		if !frameworkID.MatchString(input.ItemID) || !frameworkID.MatchString(input.RevisionID) || input.Limit > 20 || input.Section != "" && input.Section != "overview" && input.Section != "providers" && input.Section != "audience" {
			return "", nil, errors.New("Use exact AI system/revision IDs and a supported section with page up to20")
		}
		q := url.Values{}
		if input.Section != "" {
			q.Set("section", input.Section)
		}
		query, err := workspacePage(q, workspacePageInput{Cursor: input.Cursor, Limit: input.Limit})
		return "/organisation/mcp/agent-inventory/" + input.ItemID + "/revisions/" + input.RevisionID + "?" + query, nil, err
	}})
}

func addAgentInventoryManageTools(server *mcp.Server, backend *Backend) {
	addWorkspaceTool(server, backend, delegatedToolInput[agentInventoryCreateInput]{name: "authrail_create_agent_inventory_item", description: "Create an AI system record from reviewed business details under current management permission. Reuse one UUID for unchanged retries; changed input conflicts. The record starts unconfirmed and needs a signed-in person to confirm it. This creates no deployment and grants no Runtime authority.", scope: AgentInventoryManageScope, method: http.MethodPost, prepare: func(input agentInventoryCreateInput) (string, any, error) {
		if !frameworkID.MatchString(input.IdempotencyKey) {
			return "", nil, errors.New("Supply a stable command UUID")
		}
		body := struct {
			agentInventoryFields
			IdempotencyKey string `json:"idempotencyKey"`
		}{input.Fields, input.IdempotencyKey}
		return "/organisation/mcp/agent-inventory", body, nil
	}})
	addWorkspaceTool(server, backend, delegatedToolInput[agentInventoryUpdateInput]{name: "authrail_update_agent_inventory_item", description: "Save a new AI configuration revision against the exact revision you read. Supply all reviewed fields and a stable UUID; identical retries retain the original saved revision, while current metadata may have advanced. Discovered systems still require human confirmation.", scope: AgentInventoryManageScope, method: http.MethodPatch, prepare: func(input agentInventoryUpdateInput) (string, any, error) {
		if !frameworkID.MatchString(input.ItemID) || !frameworkID.MatchString(input.IdempotencyKey) || input.Revision < 1 {
			return "", nil, errors.New("Supply exact AI system, command UUID and current revision")
		}
		body := struct {
			agentInventoryFields
			IdempotencyKey string `json:"idempotencyKey"`
			Revision       int    `json:"revision"`
		}{input.Fields, input.IdempotencyKey, input.Revision}
		return "/organisation/mcp/agent-inventory/" + input.ItemID, body, nil
	}})
	addWorkspaceTool(server, backend, delegatedToolInput[agentInventoryLifecycleInput]{name: "authrail_change_agent_inventory_lifecycle", description: "Change a visible AI system between active, inactive and archived using its exact revision and current lifecycle. Use a stable command UUID. This does not confirm a discovered identity, update deployment configuration or activate Rails.", scope: AgentInventoryManageScope, method: http.MethodPost, prepare: func(input agentInventoryLifecycleInput) (string, any, error) {
		if !frameworkID.MatchString(input.ItemID) || !frameworkID.MatchString(input.IdempotencyKey) || input.Revision < 1 || !validInventoryLifecycle(input.CurrentLifecycle) || !validInventoryLifecycle(input.Lifecycle) {
			return "", nil, errors.New("Supply exact AI system, command UUID, revision and lifecycle values")
		}
		body := struct {
			IdempotencyKey   string `json:"idempotencyKey"`
			Revision         int    `json:"revision"`
			CurrentLifecycle string `json:"currentLifecycle"`
			Lifecycle        string `json:"lifecycle"`
		}{input.IdempotencyKey, input.Revision, input.CurrentLifecycle, input.Lifecycle}
		return "/organisation/mcp/agent-inventory/" + input.ItemID + "/lifecycle", body, nil
	}})
	addWorkspaceTool(server, backend, delegatedToolInput[agentInventoryReviewInput]{name: "authrail_review_agent_inventory_item", description: "Open secure human confirmation of a discovered AI system, review before adopting its current revision on deployments, or manage private integration discovery/setup keys. Bind the exact revision you read. This navigation changes nothing; only the signed-in person can confirm or update deployments.", scope: AgentInventoryManageScope, method: http.MethodPost, readonly: true, prepare: func(input agentInventoryReviewInput) (string, any, error) {
		if !frameworkID.MatchString(input.ItemID) || input.Revision < 1 || input.Action != "confirm" && input.Action != "adopt_revision" && input.Action != "discovery_setup" {
			return "", nil, errors.New("Choose confirm, adopt_revision or discovery_setup for an exact AI system revision")
		}
		return "/organisation/mcp/agent-inventory/" + input.ItemID + "/review", struct {
			Action   string `json:"action"`
			Revision int    `json:"revision"`
		}{input.Action, input.Revision}, nil
	}})
}
