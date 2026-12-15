package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Guard discovery must keep its consent, exact delegation and tenant binding.
// This verifies the MCP transport contract, not server-side OAuth or publication.
func TestGuardProtectionsUseConsentedDelegation(t *testing.T) {
	for _, scenario := range []string{"allowed", "missing-scope", "wrong-identity"} {
		t.Run(scenario, func(t *testing.T) {
			var reads atomic.Int32
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/auth/mcp/introspect":
					scopes := []string{Scope}
					if scenario != "missing-scope" {
						scopes = append(scopes, RuntimeDraftsScope)
					}
					_ = json.NewEncoder(w).Encode(Identity{Active: true, UserID: "user-1", SessionID: "session-1", OrganisationID: "org-1", ClientID: "client-1", Scopes: scopes, ExpiresAt: time.Now().Add(time.Minute)})
				case "/auth/mcp/delegations/exchange":
					var input struct{ Token, Tool string }
					_ = json.NewDecoder(r.Body).Decode(&input)
					if r.Method != http.MethodPost || input.Token != strings.Repeat("u", 32) || input.Tool != "authrail_list_guard_protections" || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("s", 32) {
						t.Error("incorrect named-tool delegation")
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": "guard-delegation", "expiresAt": time.Now().Add(time.Minute)})
				case "/organisation/mcp/rails/guard-protections":
					if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer guard-delegation" || r.Header.Get("X-Organisation-Id") != "org-1" || r.URL.RawQuery != "" {
						t.Error("incorrect Guard catalogue request")
					}
					reads.Add(1)
					organisation := "org-1"
					if scenario == "wrong-identity" {
						organisation = "org-2"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"organisationId": organisation, "userId": "user-1", "data": map[string]any{"protections": []string{"block_credentials_v1"}}})
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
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
			client := mcp.NewClient(&mcp.Implementation{Name: "verification", Version: "1"}, nil)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: resource, HTTPClient: &http.Client{Transport: bearerTransport{strings.Repeat("u", 32)}}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			tools, err := session.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, tool := range tools.Tools {
				if tool.Name == "authrail_list_guard_protections" {
					found = true
					if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
						t.Fatal("Guard discovery is not identified as read-only")
					}
				}
			}
			if found != (scenario != "missing-scope") {
				t.Fatal("Guard discovery ignored consent")
			}
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "authrail_list_guard_protections", Arguments: map[string]any{}})
			if scenario == "allowed" {
				if err != nil || result.IsError || reads.Load() != 1 {
					t.Fatalf("Guard discovery failed: %v %v", result, err)
				}
				invalid, invalidErr := session.CallTool(ctx, &mcp.CallToolParams{Name: "authrail_list_guard_protections", Arguments: map[string]any{"organisationId": "org-2"}})
				if invalidErr == nil && !invalid.IsError || reads.Load() != 1 {
					t.Fatal("Guard discovery accepted an agent-supplied tenant")
				}
			} else if err == nil && !result.IsError {
				t.Fatal("Guard discovery accepted missing consent or mismatched identity")
			}
		})
	}
}

// Named routes and optimistic revisions must survive translation without giving
// the agent authority to choose an organisation or a publication endpoint.
func TestDataDraftToolsUseBoundedNamedRoutes(t *testing.T) {
	const sourceID = "00000000-0000-4000-8000-000000000001"
	const versionID = "00000000-0000-4000-8000-000000000002"
	const railID = "00000000-0000-4000-8000-000000000003"
	const operationID = "00000000-0000-4000-8000-000000000004"
	cases := []struct {
		name, method, path string
		args               map[string]any
	}{
		{"authrail_get_protected_mcp_setup", http.MethodGet, "/organisation/mcp/integrations/protected-mcp", map[string]any{}},

		{"authrail_create_action_authoring_session", http.MethodPost, "/organisation/mcp/rails/action-authoring-sessions", map[string]any{"id": sourceID}},
		{"authrail_list_action_authoring_session", http.MethodGet, "/organisation/mcp/rails/action-authoring-sessions", map[string]any{}},
		{"authrail_get_action_authoring_session", http.MethodGet, "/organisation/mcp/rails/action-authoring-sessions/" + sourceID + "?before=7", map[string]any{"sessionId": sourceID, "before": 7}},
		{"authrail_send_message_to_action_authoring_session", http.MethodPost, "/organisation/mcp/rails/action-authoring-sessions/" + sourceID + "/messages", map[string]any{"sessionId": sourceID, "id": versionID, "revision": 7, "message": "Describe this action"}},
		{"authrail_complete_action_authoring_session", http.MethodPost, "/organisation/mcp/rails/action-authoring-sessions/" + sourceID + "/complete", map[string]any{"sessionId": sourceID, "revision": 7}},
		{"authrail_discard_action_authoring_session", http.MethodPost, "/organisation/mcp/rails/action-authoring-sessions/" + sourceID + "/discard", map[string]any{"sessionId": sourceID, "revision": 7}},
		{"authrail_create_connected_action_draft", http.MethodPost, "/organisation/mcp/rails/action-drafts", map[string]any{"idempotencyKey": sourceID, "key": "invoice.pay", "name": "Pay invoice", "contract": map[string]any{"summary": "Candidate for human review"}}},
		{"authrail_save_connected_action_draft", http.MethodPatch, "/organisation/mcp/rails/actions/" + operationID + "/drafts/" + versionID, map[string]any{"operationId": operationID, "versionId": versionID, "revision": 7, "name": "Pay invoice", "contract": map[string]any{"summary": "Changed candidate for review"}}},
		{"authrail_get_connected_action_version", http.MethodGet, "/organisation/mcp/rails/actions/" + operationID + "/versions/" + versionID, map[string]any{"operationId": operationID, "versionId": versionID}},
		{"authrail_get_connected_action_history", http.MethodGet, "/organisation/mcp/rails/actions/" + operationID + "/versions?cursor=" + versionID + "&limit=10", map[string]any{"operationId": operationID, "cursor": versionID, "limit": 10}},
		{"authrail_continue_connected_action_draft", http.MethodPost, "/organisation/mcp/rails/actions/" + operationID + "/drafts", map[string]any{"operationId": operationID, "basedOnVersionId": versionID, "revision": 7, "idempotencyKey": sourceID}},
		{"authrail_get_data_source_options", http.MethodGet, "/organisation/mcp/rails/data-source-options", map[string]any{}},
		{"authrail_list_data_sources", http.MethodGet, "/organisation/mcp/rails/data-sources?afterId=" + sourceID + "&limit=10", map[string]any{"limit": 10, "afterId": sourceID}},
		{"authrail_get_data_source", http.MethodGet, "/organisation/mcp/rails/data-sources/" + sourceID, map[string]any{"sourceId": sourceID}},
		{"authrail_get_data_source_version", http.MethodGet, "/organisation/mcp/rails/data-sources/" + sourceID + "/versions/" + versionID, map[string]any{"sourceId": sourceID, "versionId": versionID}},
		{"authrail_create_data_source_draft", http.MethodPost, "/organisation/mcp/rails/data-source-drafts", map[string]any{"idempotencyKey": sourceID, "key": "customer-consent", "name": "Customer consent", "contract": map[string]any{"formatVersion": 4, "kind": "sdk", "accountBoundary": "account-1"}}},
		{"authrail_save_data_source_draft", http.MethodPatch, "/organisation/mcp/rails/data-sources/" + sourceID + "/drafts/" + versionID, map[string]any{"sourceId": sourceID, "versionId": versionID, "revision": 7, "name": "Consent", "contract": map[string]any{"formatVersion": 4, "kind": "sdk", "accountBoundary": "account-1"}}},
		{"authrail_create_data_rail_draft", http.MethodPost, "/organisation/mcp/rails/data-drafts", map[string]any{"idempotencyKey": sourceID, "name": "Check consent", "operationVersionId": operationID, "sourceContextVersionId": versionID}},
		{"authrail_save_data_rail_draft", http.MethodPatch, "/organisation/mcp/rails/" + railID + "/data-drafts/" + versionID, map[string]any{"railId": railID, "versionId": versionID, "revision": 7, "name": "Check consent", "content": map[string]any{"formatVersion": 2, "examples": []any{}}}},
		{"authrail_test_data_rail_draft", http.MethodPost, "/organisation/mcp/rails/" + railID + "/data-drafts/" + versionID + "/test", map[string]any{"railId": railID, "versionId": versionID, "revision": 7}},
	}
	policyCases := []struct {
		name, method, path string
		args               map[string]any
	}{
		{"authrail_list_rail_policy_sources", http.MethodGet, "/organisation/mcp/policy-rails/sources?cursor=page%2B2&limit=3&query=payment", map[string]any{"limit": 3, "query": "payment", "cursor": "page+2"}},
		{"authrail_get_rail_policy_source", http.MethodGet, "/organisation/mcp/policy-rails/sources/" + sourceID + "/versions/" + versionID, map[string]any{"policyId": sourceID, "versionId": versionID}},
		{"authrail_list_policy_rails", http.MethodGet, "/organisation/mcp/policy-rails?afterId=" + railID + "&limit=10", map[string]any{"afterId": railID, "limit": 10}},
		{"authrail_get_policy_rail", http.MethodGet, "/organisation/mcp/policy-rails/" + railID, map[string]any{"railId": railID}},
		{"authrail_get_policy_rail_history", http.MethodGet, "/organisation/mcp/policy-rails/" + railID + "/history?beforeVersionNumber=7&limit=10", map[string]any{"railId": railID, "beforeVersionNumber": 7, "limit": 10}},
		{"authrail_list_policy_data_facts", http.MethodGet, "/organisation/mcp/policy-rails/data-facts?afterId=" + versionID + "&limit=10&operationVersionId=" + operationID, map[string]any{"operationVersionId": operationID, "afterId": versionID, "limit": 10}},
		{"authrail_propose_policy_rail", http.MethodPost, "/organisation/mcp/policy-rails/proposals", map[string]any{"operationVersionId": operationID, "policyVersionId": versionID, "instructions": "Bound payment requests"}},
		{"authrail_continue_policy_rail_draft", http.MethodPost, "/organisation/mcp/policy-rails/" + railID + "/drafts", map[string]any{"railId": railID, "operationVersionId": operationID, "policyVersionId": versionID, "basedOnVersionId": sourceID}},
		{"authrail_review_policy_rail", http.MethodPost, "/organisation/mcp/policy-rails/" + railID + "/versions/" + versionID + "/review", map[string]any{"railId": railID, "versionId": versionID, "revision": 7}},
	}
	cases = append(cases, policyCases...)
	cases = append(cases, []struct {
		name, method, path string
		args               map[string]any
	}{
		{"authrail_list_guard_rails", http.MethodGet, "/organisation/mcp/guard-rails?afterId=" + railID + "&limit=10", map[string]any{"afterId": railID, "limit": 10}},
		{"authrail_get_guard_rail", http.MethodGet, "/organisation/mcp/guard-rails/" + railID, map[string]any{"railId": railID}},
		{"authrail_get_guard_rail_history", http.MethodGet, "/organisation/mcp/guard-rails/" + railID + "/history?beforeVersionNumber=7&limit=10", map[string]any{"railId": railID, "beforeVersionNumber": 7, "limit": 10}},
		{"authrail_continue_guard_rail_draft", http.MethodPost, "/organisation/mcp/guard-rails/" + railID + "/drafts", map[string]any{"railId": railID, "operationVersionId": operationID, "basedOnVersionId": sourceID}},
		{"authrail_save_guard_rail_draft", http.MethodPatch, "/organisation/mcp/rails/" + railID + "/guard-drafts/" + versionID, map[string]any{"railId": railID, "versionId": versionID, "revision": 7, "name": "Shared protection", "content": map[string]any{"rules": []any{}}, "actions": []map[string]any{{"operationVersionId": operationID, "content": map[string]any{"rules": []any{}}}, {"operationVersionId": sourceID, "content": map[string]any{"rules": []any{}}}}}},
		{"authrail_review_guard_rail", http.MethodPost, "/organisation/mcp/guard-rails/" + railID + "/versions/" + versionID + "/review", map[string]any{"railId": railID, "versionId": versionID, "revision": 7}},
	}...)

	cases = append(cases, []struct {
		name, method, path string
		args               map[string]any
	}{
		{"authrail_list_data_rails", http.MethodGet, "/organisation/mcp/data-rails?afterId=" + railID + "&limit=10", map[string]any{"afterId": railID, "limit": 10}},
		{"authrail_get_data_rail", http.MethodGet, "/organisation/mcp/data-rails/" + railID, map[string]any{"railId": railID}},
		{"authrail_get_data_rail_history", http.MethodGet, "/organisation/mcp/data-rails/" + railID + "/history?beforeVersionNumber=7&limit=10", map[string]any{"railId": railID, "beforeVersionNumber": 7, "limit": 10}},
		{"authrail_continue_data_rail_draft", http.MethodPost, "/organisation/mcp/data-rails/" + railID + "/drafts", map[string]any{"railId": railID, "operationVersionId": operationID, "basedOnVersionId": sourceID, "sourceContextVersionId": versionID}},
		{"authrail_review_data_rail", http.MethodPost, "/organisation/mcp/data-rails/" + railID + "/versions/" + versionID + "/review", map[string]any{"railId": railID, "versionId": versionID, "revision": 7}},
	}...)

	cases = append(cases, []struct {
		name, method, path string
		args               map[string]any
	}{
		{"authrail_get_data_source_history", http.MethodGet, "/organisation/mcp/data-rails/sources/" + sourceID + "/history?beforeVersionNumber=7&limit=10", map[string]any{"sourceId": sourceID, "beforeVersionNumber": 7, "limit": 10}},
		{"authrail_continue_data_source_draft", http.MethodPost, "/organisation/mcp/data-rails/sources/" + sourceID + "/drafts", map[string]any{"sourceId": sourceID, "basedOnVersionId": versionID}},
		{"authrail_review_data_source", http.MethodPost, "/organisation/mcp/data-rails/sources/" + sourceID + "/versions/" + versionID + "/review", map[string]any{"sourceId": sourceID, "versionId": versionID, "revision": 7}},
	}...)

	for _, scope := range []bool{true, false} {
		t.Run(map[bool]string{true: "consented", false: "no-consent"}[scope], func(t *testing.T) {
			var calls atomic.Int32
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/auth/mcp/introspect" {
					scopes := []string{Scope}
					if scope {
						scopes = append(scopes, RuntimeDraftsScope)
					}
					_ = json.NewEncoder(w).Encode(Identity{Active: true, UserID: "user-1", SessionID: "session-1", OrganisationID: "org-1", ClientID: "client-1", Scopes: scopes, ExpiresAt: time.Now().Add(time.Minute)})
					return
				}
				if r.URL.Path == "/auth/mcp/delegations/exchange" {
					var input struct{ Token, Tool string }
					_ = json.NewDecoder(r.Body).Decode(&input)
					found := false
					for _, item := range cases {
						found = found || item.name == input.Tool
					}
					if !scope || !found || input.Token != strings.Repeat("u", 32) {
						t.Error("unexpected Data tool delegation")
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": input.Tool, "expiresAt": time.Now().Add(time.Minute)})
					return
				}
				tool := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
				found := false
				for _, item := range cases {
					if item.name != tool {
						continue
					}
					found = true
					if r.Method != item.method || r.URL.RequestURI() != item.path || r.Header.Get("X-Organisation-Id") != "org-1" {
						t.Errorf("wrong Data route %s %s", r.Method, r.URL.RequestURI())
					}
					if r.Method == http.MethodPatch || tool == "authrail_test_data_rail_draft" || strings.HasPrefix(tool, "authrail_review_") {
						var body map[string]any
						_ = json.NewDecoder(r.Body).Decode(&body)
						if tool == "authrail_save_guard_rail_draft" {
							actions, ok := body["actions"].([]any)
							if !ok || len(actions) != 2 {
								t.Error("multi-action mapping was dropped in the MCP handoff")
							}
						}

						if body["revision"] != float64(7) || body["sourceId"] != nil || body["railId"] != nil || body["versionId"] != nil || body["operationId"] != nil {
							t.Error("revision or path IDs were not translated correctly")
						}
					}
					if tool == "authrail_continue_connected_action_draft" {
						var body map[string]any
						_ = json.NewDecoder(r.Body).Decode(&body)
						if len(body) != 3 || body["revision"] != float64(7) || body["basedOnVersionId"] != versionID || body["idempotencyKey"] != sourceID {
							t.Error("action continuation lost its exact predecessor/retry identity or forwarded a path authority")
						}
					}
				}
				if !found {
					t.Errorf("unexpected Data route %s", r.URL.Path)
					w.WriteHeader(404)
					return
				}
				calls.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{"organisationId": "org-1", "userId": "user-1", "data": map[string]any{"accepted": true}})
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
			client := mcp.NewClient(&mcp.Implementation{Name: "verification", Version: "1"}, nil)
			session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: resource, HTTPClient: &http.Client{Transport: bearerTransport{strings.Repeat("u", 32)}}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			listed, err := session.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range cases {
				found := false
				for _, tool := range listed.Tools {
					found = found || tool.Name == item.name
				}
				if found != scope {
					t.Fatalf("tool %s ignored consent", item.name)
				}
				if !scope {
					continue
				}
				result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: item.name, Arguments: item.args})
				if err != nil || result.IsError {
					t.Fatalf("%s failed: %v %v", item.name, result, err)
				}
			}
			expected := int32(0)
			if scope {
				expected = int32(len(cases))
			}
			if calls.Load() != expected {
				t.Fatal("unexpected backend calls")
			}
			if scope {
				for _, invalid := range []struct {
					tool string
					args map[string]any
				}{
					{"authrail_get_connected_action_version", map[string]any{"operationId": "../../other", "versionId": versionID}},
					{"authrail_get_connected_action_history", map[string]any{"operationId": operationID, "cursor": "foreign/path", "limit": 10}},
					{"authrail_get_connected_action_history", map[string]any{"operationId": operationID, "limit": 51}},
					{"authrail_continue_connected_action_draft", map[string]any{"operationId": operationID, "basedOnVersionId": versionID, "revision": 0, "idempotencyKey": sourceID}},
					{"authrail_continue_connected_action_draft", map[string]any{"operationId": operationID, "basedOnVersionId": versionID, "revision": 7, "idempotencyKey": sourceID, "organisationId": "org-2"}},
				} {
					result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: invalid.tool, Arguments: invalid.args})
					if err == nil && !result.IsError {
						t.Fatal("action lifecycle accepted a malformed reference, stale revision, oversized page or agent-selected tenant")
					}
				}
				for _, invalid := range []map[string]any{{"railId": railID, "versionId": versionID, "revision": 0}, {"railId": railID, "versionId": versionID, "revision": 7, "organisationId": "org-2"}} {
					result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "authrail_test_data_rail_draft", Arguments: invalid})
					if err == nil && !result.IsError {
						t.Fatal("invalid revision or agent tenant accepted")
					}
				}
				for _, invalid := range []map[string]any{{"railId": railID, "versionId": versionID, "revision": 0}, {"railId": railID, "versionId": versionID, "revision": 7, "publish": true}, {"railId": railID, "versionId": versionID, "revision": 7, "organisationId": "org-2"}} {
					for _, tool := range []string{"authrail_review_policy_rail", "authrail_review_guard_rail", "authrail_review_data_rail"} {
						result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: invalid})
						if err == nil && !result.IsError {
							t.Fatal("review handoff accepted invalid revision, publication or agent-selected tenant")
						}
					}
				}
				if calls.Load() != expected {
					t.Fatal("invalid input reached backend")
				}
			}
		})
	}
}

// Record inspection requires its own consent; draft preparation must not silently disclose Runtime history.
func TestRuntimeRecordReadHasSeparateConsent(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		t.Run(map[bool]string{false: "draft-only", true: "record-consent"}[allowed], func(t *testing.T) {
			var reads atomic.Int32
			var delegations atomic.Int32
			cursor := "00000000-0000-4000-8000-000000000003"
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/auth/mcp/introspect":
					scopes := []string{Scope, RuntimeDraftsScope}
					if allowed {
						scopes = append(scopes, RuntimeReadScope)
					}
					_ = json.NewEncoder(w).Encode(Identity{Active: true, UserID: "user-1", SessionID: "session-1", OrganisationID: "org-1", ClientID: "client-1", Scopes: scopes, ExpiresAt: time.Now().Add(time.Minute)})
				case "/auth/mcp/delegations/exchange":
					delegations.Add(1)
					var input struct{ Token, Tool string }
					_ = json.NewDecoder(r.Body).Decode(&input)
					if !allowed || input.Tool != "authrail_get_runtime_action" {
						t.Error("unexpected record delegation")
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": "record-delegation", "expiresAt": time.Now().Add(time.Minute)})
				case "/organisation/mcp/runtime/deployments/00000000-0000-4000-8000-000000000001/actions/00000000-0000-4000-8000-000000000002":
					if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer record-delegation" || r.Header.Get("X-Organisation-Id") != "org-1" {
						t.Error("wrong record authority")
					}
					reads.Add(1)
					_ = json.NewEncoder(w).Encode(map[string]any{"organisationId": "org-1", "userId": "user-1", "data": map[string]any{"action": map[string]any{"state": "succeeded"}}})
				case "/organisation/mcp/runtime/deployments/00000000-0000-4000-8000-000000000001/actions/00000000-0000-4000-8000-000000000002/history":
					if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer record-delegation" || r.Header.Get("X-Organisation-Id") != "org-1" {
						t.Error("wrong paginated record authority")
					}
					reads.Add(1)
					query := r.URL.Query()
					if query.Get("kind") != "receipts" {
						t.Error("unexpected history kind")
					}
					var nextCursor any = cursor
					if query.Get("cursor") == "" {
						if query.Get("limit") != "10" || len(query) != 2 {
							t.Errorf("wrong initial history query: %s", r.URL.RawQuery)
						}
					} else {
						if query.Get("cursor") != cursor || query.Get("limit") != "3" || len(query) != 3 {
							t.Errorf("wrong continued history query: %s", r.URL.RawQuery)
						}
						nextCursor = nil
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"organisationId": "org-1", "userId": "user-1", "data": map[string]any{"records": []any{map[string]any{"id": cursor, "state": "unknown"}}, "pageInfo": map[string]any{"nextCursor": nextCursor}}})
				default:
					t.Errorf("unexpected record route: %s", r.URL.Path)
					w.WriteHeader(404)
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
			client, err := mcp.NewClient(&mcp.Implementation{Name: "verification", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{Endpoint: resource, HTTPClient: &http.Client{Transport: bearerTransport{strings.Repeat("u", 32)}}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			tools, err := client.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, tool := range tools.Tools {
				found = found || tool.Name == "authrail_get_runtime_action"
			}
			if found != allowed {
				t.Fatal("record discovery ignored separate consent")
			}
			result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "authrail_get_runtime_action", Arguments: map[string]any{"deploymentId": "00000000-0000-4000-8000-000000000001", "actionId": "00000000-0000-4000-8000-000000000002"}})
			if allowed {
				if err != nil || result.IsError || reads.Load() != 1 {
					t.Fatalf("record read failed: %+v %v", result, err)
				}
				for index, arguments := range []map[string]any{
					{"deploymentId": "00000000-0000-4000-8000-000000000001", "actionId": "00000000-0000-4000-8000-000000000002", "historyKind": "receipts"},
					{"deploymentId": "00000000-0000-4000-8000-000000000001", "actionId": "00000000-0000-4000-8000-000000000002", "historyKind": "receipts", "historyCursor": cursor, "limit": 3},
				} {
					page, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "authrail_get_runtime_action", Arguments: arguments})
					if err != nil || page.IsError {
						t.Fatalf("history page failed: %+v %v", page, err)
					}
					encoded, _ := json.Marshal(page)
					if index == 0 && !strings.Contains(string(encoded), `"nextCursor":"`+cursor+`"`) || index == 1 && !strings.Contains(string(encoded), `"nextCursor":null`) {
						t.Fatalf("history cursor was lost: %s", encoded)
					}
				}
				if reads.Load() != 3 || delegations.Load() != 3 {
					t.Fatal("history pages did not keep the original delegated read authority")
				}
				for _, invalid := range []map[string]any{
					{"historyCursor": cursor}, {"limit": 3}, {"historyKind": "unknown"},
					{"historyKind": "receipts", "limit": 0}, {"historyKind": "receipts", "limit": 11},
					{"historyKind": "receipts", "historyCursor": cursor + "&kind=approvals"},
					{"historyKind": "receipts", "organisationId": "org-2"},
				} {
					invalid["deploymentId"] = "00000000-0000-4000-8000-000000000001"
					invalid["actionId"] = "00000000-0000-4000-8000-000000000002"
					refused, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "authrail_get_runtime_action", Arguments: invalid})
					if err == nil && !refused.IsError {
						t.Fatal("invalid history input was accepted")
					}
				}
				if reads.Load() != 3 || delegations.Load() != 3 {
					t.Fatal("invalid history input reached the backend")
				}
			} else if reads.Load() != 0 || err == nil && !result.IsError {
				t.Fatal("draft-only grant disclosed record")
			}
			if !allowed {
				refused, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "authrail_get_runtime_action", Arguments: map[string]any{"deploymentId": "00000000-0000-4000-8000-000000000001", "actionId": "00000000-0000-4000-8000-000000000002", "historyKind": "receipts", "historyCursor": cursor, "limit": 3}})
				if err == nil && !refused.IsError || reads.Load() != 0 || delegations.Load() != 0 {
					t.Fatal("history pagination bypassed separate Runtime read consent")
				}
			}
		})
	}
}
