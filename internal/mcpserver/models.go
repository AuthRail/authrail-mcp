package mcpserver

import (
	"context"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	listModelsTool  = "authrail_list_available_models"
	invokeModelTool = "authrail_invoke_model"
	modelsPath      = "/organisation/mcp/models"
	invokeModelPath = modelsPath + "/invoke"
)

type modelInput struct {
	Name            string `json:"name"`
	Input           string `json:"input"`
	MaxOutputTokens *int   `json:"maxOutputTokens,omitempty"`
}

func addModelTools(server *mcp.Server, backend *Backend) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        listModelsTool,
		Description: "List the named models this assistant connection can call. Use a returned name to invoke a model.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ noArguments) (*mcp.CallToolResult, map[string]any, error) {
		token, identity := requestIdentity(ctx)
		data, err := backend.delegatedRead(ctx, token, listModelsTool, modelsPath, Scope, identity)
		return nil, data, err
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        invokeModelTool,
		Description: "Send text to a named AuthRail model and return its response. Use a name from authrail_list_available_models. The call sends the input to the selected provider and may incur costs. The response does not execute an Action. Never send credentials.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: new(bool)},
		InputSchema: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"name", "input"},
			"properties": map[string]any{
				"name":            map[string]any{"type": "string", "pattern": "^[a-z][a-z0-9-]{1,63}$"},
				"input":           map[string]any{"type": "string", "minLength": 1, "maxLength": 64000},
				"maxOutputTokens": map[string]any{"type": "integer", "minimum": 1, "maximum": 4096},
			},
		},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input modelInput) (*mcp.CallToolResult, map[string]any, error) {
		token, identity := requestIdentity(ctx)
		data, err := backend.delegatedCall(ctx, token, invokeModelTool, http.MethodPost, invokeModelPath, Scope, input, identity)
		return nil, data, err
	})
}
