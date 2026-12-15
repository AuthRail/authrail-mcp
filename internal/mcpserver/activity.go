package mcpserver

import (
	"errors"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"net/url"
)

const ActivityReadScope = "activity.read"

type activityListInput struct {
	Source          string `json:"source,omitempty" jsonschema:"Use assistant for your assistant reads and retained AuthRail management commands; records (default) for governed Action and manual/imported records"`
	Query           string `json:"query,omitempty"`
	InventoryItemID string `json:"inventoryItemId,omitempty"`
	RuntimeActionID string `json:"runtimeActionId,omitempty"`
	ActionCategory  string `json:"actionCategory,omitempty"`
	Limit           int    `json:"limit,omitempty"`
	Cursor          string `json:"cursor,omitempty"`
}
type activityIDInput struct {
	ActivityID string `json:"activityId"`
}
type activityRevisionInput struct {
	ActivityID string `json:"activityId"`
	RevisionID string `json:"revisionId" jsonschema:"Exact retained Activity revision UUID"`
}
type activitySectionInput struct {
	ActivityID string `json:"activityId"`
	RevisionID string `json:"revisionId"`
	Section    string `json:"section,omitempty" jsonschema:"overview, audience or references; default overview"`
	Cursor     string `json:"cursor,omitempty"`
	Limit      int    `json:"limit,omitempty"`
}
type activityHistoryInput struct {
	ActivityID string `json:"activityId"`
	Limit      int    `json:"limit,omitempty"`
	Cursor     string `json:"cursor,omitempty"`
}
type activityReviewsInput struct {
	ActivityID string `json:"activityId"`
	RevisionID string `json:"revisionId"`
	Limit      int    `json:"limit,omitempty"`
	Cursor     string `json:"cursor,omitempty"`
}
type activityChoicesInput struct {
	Query  string `json:"query,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

func activityPage(q url.Values, cursor string, limit int) (string, error) {
	if limit > 20 {
		return "", errors.New("Use a bounded page up to20")
	}
	return workspacePage(q, workspacePageInput{Cursor: cursor, Limit: limit})
}
func addActivityReadTools(server *mcp.Server, backend *Backend) {
	addWorkspaceTool(server, backend, delegatedToolInput[activityListInput]{name: "authrail_list_activity_records", description: "Read Activity Records. Use source=assistant for your assistant reads, setup requests and retained AuthRail management commands. The default source=records finds visible governed Action and integrated-system records. Authorised reads, processed commands and provider effects remain distinct. This never executes or retries work.", scope: ActivityReadScope, method: http.MethodGet, readonly: true, prepare: func(input activityListInput) (string, any, error) {
		if input.Source != "" && input.Source != "records" && input.Source != "assistant" {
			return "", nil, errors.New("Choose assistant or records activity")
		}
		if input.Source == "assistant" && (input.Query != "" || input.InventoryItemID != "" || input.RuntimeActionID != "" || input.ActionCategory != "") {
			return "", nil, errors.New("Assistant activity does not use Action record filters")
		}
		if input.Limit > 3 {
			return "", nil, errors.New("Use an Activity summary page up to3; full outcomes are read by exact detail")
		}
		if input.InventoryItemID != "" && !frameworkID.MatchString(input.InventoryItemID) || input.RuntimeActionID != "" && !frameworkID.MatchString(input.RuntimeActionID) {
			return "", nil, errors.New("Use exact returned filter UUIDs")
		}
		q := url.Values{}
		if input.Source != "" {
			q.Set("source", input.Source)
		}
		if input.Query != "" {
			q.Set("query", input.Query)
		}
		if input.InventoryItemID != "" {
			q.Set("inventoryItemId", input.InventoryItemID)
		}
		if input.RuntimeActionID != "" {
			q.Set("runtimeActionId", input.RuntimeActionID)
		}
		if input.ActionCategory != "" {
			q.Set("actionCategory", input.ActionCategory)
		}
		query, err := activityPage(q, input.Cursor, input.Limit)
		return "/organisation/mcp/activity?" + query, nil, err
	}})
	addWorkspaceTool(server, backend, delegatedToolInput[activityIDInput]{name: "authrail_get_activity_record", description: "Read the exact current visible Activity revision. Follow separate bounded history and review tools; a reported outcome is not independent provider-effect proof.", scope: ActivityReadScope, method: http.MethodGet, readonly: true, prepare: func(input activityIDInput) (string, any, error) {
		if !frameworkID.MatchString(input.ActivityID) {
			return "", nil, errors.New("Use an exact Activity UUID")
		}
		return "/organisation/mcp/activity/" + input.ActivityID, nil, nil
	}})
	addWorkspaceTool(server, backend, delegatedToolInput[activitySectionInput]{name: "authrail_get_activity_revision", description: "Read an exact retained Activity revision within its original audience. Later corrections or reviews do not rewrite this content.", scope: ActivityReadScope, method: http.MethodGet, readonly: true, prepare: func(input activitySectionInput) (string, any, error) {
		if !frameworkID.MatchString(input.ActivityID) || !frameworkID.MatchString(input.RevisionID) {
			return "", nil, errors.New("Use exact Activity and revision UUIDs")
		}
		if input.Section != "" && input.Section != "overview" && input.Section != "audience" && input.Section != "references" {
			return "", nil, errors.New("Use a supported Activity content section")
		}
		q := url.Values{}
		if input.Section != "" {
			q.Set("section", input.Section)
		}
		query, err := activityPage(q, input.Cursor, input.Limit)
		return "/organisation/mcp/activity/" + input.ActivityID + "/revisions/" + input.RevisionID + "?" + query, nil, err
	}})
	addWorkspaceTool(server, backend, delegatedToolInput[activityHistoryInput]{name: "authrail_get_activity_history", description: "Read bounded correction history for a visible Activity Record, newest first. Use returned exact revision IDs to inspect content; continuation remains bound to your workspace and filters.", scope: ActivityReadScope, method: http.MethodGet, readonly: true, prepare: func(input activityHistoryInput) (string, any, error) {
		if !frameworkID.MatchString(input.ActivityID) {
			return "", nil, errors.New("Use an exact Activity UUID")
		}
		q, err := activityPage(url.Values{}, input.Cursor, input.Limit)
		return "/organisation/mcp/activity/" + input.ActivityID + "/history?" + q, nil, err
	}})
	addWorkspaceTool(server, backend, delegatedToolInput[activityReviewsInput]{name: "authrail_get_activity_reviews", description: "Read bounded human review history for one exact visible Activity revision. A review decision is distinct from a verified attestation, passing Test or execution proof.", scope: ActivityReadScope, method: http.MethodGet, readonly: true, prepare: func(input activityReviewsInput) (string, any, error) {
		if input.Limit > 4 {
			return "", nil, errors.New("Use a review page up to4; longer notes remain available through continuation")
		}
		if !frameworkID.MatchString(input.ActivityID) || !frameworkID.MatchString(input.RevisionID) {
			return "", nil, errors.New("Use exact Activity and revision UUIDs")
		}
		q, err := activityPage(url.Values{}, input.Cursor, input.Limit)
		return "/organisation/mcp/activity/" + input.ActivityID + "/revisions/" + input.RevisionID + "/reviews?" + q, nil, err
	}})
	for _, kind := range []string{"categories", "classifications"} {
		addWorkspaceTool(server, backend, delegatedToolInput[activityChoicesInput]{name: "authrail_list_activity_" + kind, description: "Find a bounded page of permitted Activity " + kind + " for activity filtering. This metadata grants no additional source access.", scope: ActivityReadScope, method: http.MethodGet, readonly: true, prepare: func(input activityChoicesInput) (string, any, error) {
			q := url.Values{}
			if input.Query != "" {
				q.Set("query", input.Query)
			}
			query, err := activityPage(q, input.Cursor, input.Limit)
			return "/organisation/mcp/activity/" + kind + "?" + query, nil, err
		}})
	}
	for _, operation := range []struct{ name, method, suffix, description string }{
		{"authrail_get_activity_attestation", http.MethodGet, "/attestation", "Read exact Activity attestation status and integrity proof metadata. It does not establish business execution, compliance or a passing Test."},
		{"authrail_verify_activity_attestation", http.MethodPost, "/attestation/verify", "Verify an exact visible Activity attestation hash/signature and inspect any correction reference. An unfinished proof has no verification result; integrity alone is not compliance."},
		{"authrail_download_activity_attestation", http.MethodPost, "/attestation/download", "Open private JSON/PDF attestation download in AuthRail for an exact visible revision. No signed storage URL or file bytes enter assistant results."},
	} {
		addWorkspaceTool(server, backend, delegatedToolInput[activityRevisionInput]{name: operation.name, description: operation.description, scope: ActivityReadScope, method: operation.method, readonly: true, prepare: func(input activityRevisionInput) (string, any, error) {
			if !frameworkID.MatchString(input.ActivityID) || !frameworkID.MatchString(input.RevisionID) {
				return "", nil, errors.New("Use exact Activity and revision UUIDs")
			}
			path := "/organisation/mcp/activity/" + input.ActivityID + operation.suffix
			if operation.method == http.MethodGet {
				return path + "?" + url.Values{"revisionId": {input.RevisionID}}.Encode(), nil, nil
			}
			return path, struct {
				RevisionID string `json:"revisionId"`
			}{input.RevisionID}, nil
		}})
	}
}
