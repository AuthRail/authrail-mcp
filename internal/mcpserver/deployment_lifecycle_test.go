package mcpserver

import (
	"context"
	"encoding/json"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The real MCP listener must keep exact named delegation and metadata-only setup semantics.
func TestDeploymentLifecycleNamedAuthority(t *testing.T) {
	const item = "00000000-0000-4000-8000-000000000001"
	const deployment = "00000000-0000-4000-8000-000000000002"
	const requestKey = "00000000-0000-4000-8000-000000000003"
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth/mcp/introspect":
			_ = json.NewEncoder(w).Encode(Identity{Active: true, UserID: "person", SessionID: "session", OrganisationID: "workspace", ClientID: "assistant", Scopes: []string{Scope, RuntimeDeploymentsScope}, ExpiresAt: time.Now().Add(time.Minute)})
		case "/auth/mcp/delegations/exchange":
			var body struct{ Token, Tool string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Token != strings.Repeat("u", 32) {
				t.Error("wrong user token")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": "named-" + body.Tool, "expiresAt": time.Now().Add(time.Minute)})
		default:
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer named-authrail_") || r.Header.Get("X-Organisation-Id") != "workspace" {
				t.Error("lost subject/tenant authority")
			}
			var data map[string]any
			delegated := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer named-")
			switch delegated {
			case "authrail_create_deployment":
				if r.Method != http.MethodPost || r.URL.Path != "/organisation/mcp/runtime/ai-systems/"+item+"/deployments" {
					t.Error("wrong create route")
				}
				var body map[string]string
				_ = json.NewDecoder(r.Body).Decode(&body)
				if len(body) != 2 || body["name"] != "Staging app" || body["idempotencyKey"] != requestKey {
					t.Error("creation broadened identity or lost retry key")
				}
				data = map[string]any{"deployment": map[string]any{"id": deployment, "name": "Staging app", "kind": "application"}}
			case "authrail_list_deployments":
				if r.Method != http.MethodGet || r.URL.Path != "/organisation/mcp/runtime/ai-systems/"+item+"/deployments" || r.URL.Query().Get("limit") != "30" {
					t.Error("wrong scoped list")
				}
				data = map[string]any{"deployments": []any{map[string]any{"id": deployment, "kind": "application"}}, "nextCursor": nil}
			case "authrail_get_deployment":
				if r.Method != http.MethodGet || r.URL.Path != "/organisation/mcp/runtime/deployments/"+deployment {
					t.Error("wrong exact read")
				}
				data = map[string]any{"deployment": map[string]any{"id": deployment, "kind": "assistant", "name": "Sales assistant"}}
			case "authrail_rename_deployment":
				if r.Method != http.MethodPatch || r.URL.Path != "/organisation/mcp/runtime/deployments/"+deployment {
					t.Error("wrong rename route")
				}
				var body map[string]string
				_ = json.NewDecoder(r.Body).Decode(&body)
				if len(body) != 2 || body["name"] != "Sales assistant" || body["expectedName"] != "Assistant connection" {
					t.Error("rename changed identity fields or lost compare-and-swap")
				}
				data = map[string]any{"deployment": map[string]any{"id": deployment, "kind": "assistant", "name": "Sales assistant"}}
			case "authrail_prepare_deployment_setup":
				if r.Method != http.MethodPost || r.URL.Path != "/organisation/mcp/runtime/deployments/"+deployment+"/setup/handoff" {
					t.Error("wrong protected setup handoff")
				}
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if len(body) != 0 {
					t.Error("setup navigation accepted credential or callback input")
				}
				data = map[string]any{"handoffUrl": "https://app.example.invalid/mcp/handoff#handoff=signed-reference", "navigationOnly": true}
			default:
				t.Errorf("unexpected named tool %s", delegated)
				w.WriteHeader(404)
				return
			}
			calls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"organisationId": "workspace", "userId": "person", "data": data})
		}
	}))
	defer api.Close()
	endpoint := httptest.NewUnstartedServer(nil)
	resource := "http://" + endpoint.Listener.Addr().String()
	backend, err := NewBackend(Config{APIURL: api.URL, ResourceURL: resource, ServiceToken: strings.Repeat("s", 32), AllowLoopback: true})
	if err != nil {
		t.Fatal(err)
	}
	endpoint.Config.Handler = Handler(backend)
	endpoint.Start()
	defer endpoint.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "lifecycle-verification", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: resource, HTTPClient: &http.Client{Transport: bearerTransport{strings.Repeat("u", 32)}}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	cases := []struct {
		tool string
		args map[string]any
	}{
		{"authrail_create_deployment", map[string]any{"itemId": item, "name": "Staging app", "idempotencyKey": requestKey}},
		{"authrail_list_deployments", map[string]any{"itemId": item, "limit": 30}},
		{"authrail_get_deployment", map[string]any{"deploymentId": deployment}},
		{"authrail_rename_deployment", map[string]any{"deploymentId": deployment, "name": "Sales assistant", "expectedName": "Assistant connection"}},
		{"authrail_prepare_deployment_setup", map[string]any{"deploymentId": deployment}},
	}
	for _, c := range cases {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: c.tool, Arguments: c.args})
		if err != nil || result.IsError {
			t.Fatalf("%s failed: %v %v", c.tool, result, err)
		}
	}
	if calls.Load() != 5 {
		t.Fatal("one exact call per lifecycle command required")
	}
	for _, args := range []map[string]any{{"deploymentId": "../other", "name": "Sales assistant", "expectedName": "Assistant connection"}, {"deploymentId": deployment, "name": " ", "expectedName": "Assistant connection"}, {"deploymentId": deployment, "name": "Sales assistant", "expectedName": "Assistant connection", "kind": "assistant"}} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "authrail_rename_deployment", Arguments: args})
		if err == nil && !result.IsError {
			t.Fatal("invalid or identity-changing rename accepted")
		}
	}
	if calls.Load() != 5 {
		t.Fatal("invalid rename reached backend")
	}
}
