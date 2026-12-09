package mcpserver

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type actionSessionCreateInput struct {
	ID string `json:"id" jsonschema:"UUID retained for identical session creation retries"`
}
type actionSessionListInput struct {
	After string `json:"after,omitempty"`
}
type actionSessionGetInput struct {
	SessionID string `json:"sessionId"`
	Before    int    `json:"before,omitempty"`
}
type actionSessionMessageInput struct {
	SessionID string `json:"sessionId"`
	ID        string `json:"id"`
	Revision  int    `json:"revision"`
	Message   string `json:"message"`
}
type actionSessionCloseInput struct {
	SessionID string `json:"sessionId"`
	Revision  int    `json:"revision"`
}

func addActionAuthoringTools(server *mcp.Server, backend *Backend) {
	mcp.AddTool(server, &mcp.Tool{Name: "authrail_create_action_authoring_session", Description: "Start a saved action authoring conversation without attachments. This prepares a proposal, never confirms an action or grants execution."}, func(ctx context.Context, _ *mcp.CallToolRequest, input actionSessionCreateInput) (*mcp.CallToolResult, map[string]any, error) {
		if !frameworkID.MatchString(input.ID) {
			return nil, nil, errors.New("Supply a UUID session ID")
		}
		token, identity := requestIdentity(ctx)
		data, err := backend.runtimeDraft(ctx, token, "authrail_create_action_authoring_session", http.MethodPost, "/organisation/mcp/rails/action-authoring-sessions", input, identity)
		return nil, data, err
	})
	mcp.AddTool(server, &mcp.Tool{Name: "authrail_list_action_authoring_session", Description: "Page your saved action conversations.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, input actionSessionListInput) (*mcp.CallToolResult, map[string]any, error) {
		if input.After != "" && !frameworkID.MatchString(input.After) {
			return nil, nil, errors.New("Invalid cursor")
		}
		token, identity := requestIdentity(ctx)
		data, err := backend.runtimeDraft(ctx, token, "authrail_list_action_authoring_session", http.MethodGet, "/organisation/mcp/rails/action-authoring-sessions"+func() string {
			if input.After != "" {
				return "?after=" + url.QueryEscape(input.After)
			}
			return ""
		}(), nil, identity)
		return nil, data, err
	})
	mcp.AddTool(server, &mcp.Tool{Name: "authrail_get_action_authoring_session", Description: "Read the current action proposal and bounded message history. Poll only while a reply is pending; use before for earlier messages.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, input actionSessionGetInput) (*mcp.CallToolResult, map[string]any, error) {
		if !frameworkID.MatchString(input.SessionID) || input.Before < 0 || input.Before > 101 {
			return nil, nil, errors.New("Invalid session or message cursor")
		}
		path := "/organisation/mcp/rails/action-authoring-sessions/" + input.SessionID
		if input.Before > 0 {
			path += "?before=" + strconv.Itoa(input.Before)
		}
		token, identity := requestIdentity(ctx)
		data, err := backend.runtimeDraft(ctx, token, "authrail_get_action_authoring_session", http.MethodGet, path, nil, identity)
		return nil, data, err
	})
	mcp.AddTool(server, &mcp.Tool{Name: "authrail_send_message_to_action_authoring_session", Description: "Queue an action conversation message using its last-read revision and a UUID message ID retained for identical retries. The AI may ask questions or return a complete proposal."}, func(ctx context.Context, _ *mcp.CallToolRequest, input actionSessionMessageInput) (*mcp.CallToolResult, map[string]any, error) {
		if !frameworkID.MatchString(input.SessionID) || !frameworkID.MatchString(input.ID) || input.Revision < 1 || len(input.Message) < 1 || len(input.Message) > 4000 {
			return nil, nil, errors.New("Supply session, message ID, exact revision and message up to 4000 characters")
		}
		token, identity := requestIdentity(ctx)
		data, err := backend.runtimeDraft(ctx, token, "authrail_send_message_to_action_authoring_session", http.MethodPost, "/organisation/mcp/rails/action-authoring-sessions/"+input.SessionID+"/messages", map[string]any{"id": input.ID, "revision": input.Revision, "message": input.Message}, identity)
		return nil, data, err
	})
	for _, action := range []string{"complete", "discard"} {
		tool := "authrail_" + action + "_action_authoring_session"
		mcp.AddTool(server, &mcp.Tool{Name: tool, Description: "Close a saved action conversation at its exact revision. Complete creates an unreviewed draft from the latest proposal atomically. Human review remains required. Discard retains history."}, func(ctx context.Context, _ *mcp.CallToolRequest, input actionSessionCloseInput) (*mcp.CallToolResult, map[string]any, error) {
			if !frameworkID.MatchString(input.SessionID) || input.Revision < 1 {
				return nil, nil, errors.New("Supply session and exact revision")
			}
			token, identity := requestIdentity(ctx)
			data, err := backend.runtimeDraft(ctx, token, tool, http.MethodPost, "/organisation/mcp/rails/action-authoring-sessions/"+input.SessionID+"/"+action, map[string]any{"revision": input.Revision}, identity)
			return nil, data, err
		})
	}
}
