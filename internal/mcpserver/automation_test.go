package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const automationResourceID = "00000000-0000-4000-8000-000000000001"
const automationVersionID = "00000000-0000-4000-8000-000000000002"
const automationCommandID = "00000000-0000-4000-8000-000000000003"

func automationSettingsFixture() map[string]any {
	return map[string]any{"revision": 2, "appRevision": 0, "available": true, "assistantName": "ChatGPT", "deploymentName": "Hosted assistant",
		"businessMode": "rails", "policyMode": "automatic", "railMode": "automatic", "allowContextualAI": false,
		"scope": map[string]any{"accountNames": []string{"Cloudflare"}, "actionCount": 44}, "blockers": []string{}}
}

func TestAutomationSettingsRequireCurrentApplicationRevision(t *testing.T) {
	for _, revision := range []any{nil, -1, 0.5, "1", maxAutomationRevision + 1} {
		settings := automationSettingsFixture()
		settings["appRevision"] = revision
		encoded, _ := json.Marshal(settings)
		var decoded map[string]any
		_ = json.Unmarshal(encoded, &decoded)
		if validAssistantAutomationSettings(decoded) {
			t.Fatalf("accepted invalid application revision %v", revision)
		}
	}
}

func automationSession(t *testing.T, scopes []string, handler http.HandlerFunc) (*mcp.ClientSession, context.Context) {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth/mcp/introspect":
			_ = json.NewEncoder(w).Encode(Identity{Active: true, UserID: "user", SessionID: "session", OrganisationID: "org", ClientID: "client", Scopes: scopes, ExpiresAt: time.Now().Add(time.Minute)})
		case "/auth/mcp/delegations/exchange":
			var input struct{ Token, Tool string }
			if json.NewDecoder(r.Body).Decode(&input) != nil || input.Token != strings.Repeat("u", 32) || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("s", 32) {
				t.Error("lost private named delegation boundary")
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": "delegation-" + input.Tool, "expiresAt": time.Now().Add(time.Minute)})
		default:
			handler(w, r)
		}
	}))
	t.Cleanup(api.Close)
	endpoint := httptest.NewUnstartedServer(nil)
	resource := "http://" + endpoint.Listener.Addr().String()
	backend, err := NewBackend(Config{APIURL: api.URL, ResourceURL: resource, ServiceToken: strings.Repeat("s", 32), AllowLoopback: true})
	if err != nil {
		t.Fatal(err)
	}
	endpoint.Config.Handler = Handler(backend)
	endpoint.Start()
	t.Cleanup(endpoint.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	client := mcp.NewClient(&mcp.Implementation{Name: "automation-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: resource,
		HTTPClient: &http.Client{Transport: bearerTransport{strings.Repeat("u", 32)}}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session, ctx
}

func TestAutomationToolsRequireTheirExistingConsentAndNeverExposeSelfGrant(t *testing.T) {
	for _, scope := range []string{"", PoliciesManageScope, RuntimeDraftsScope, RuntimeDeploymentsScope} {
		t.Run(scope, func(t *testing.T) {
			scopes := []string{Scope}
			if scope != "" {
				scopes = append(scopes, scope)
			}
			session, ctx := automationSession(t, scopes, func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected call %s", r.URL.Path) })
			tools, err := session.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			found := make(map[string]bool)
			for _, tool := range tools.Tools {
				found[tool.Name] = true
			}
			if !found["authrail_get_assistant_automation"] || found["authrail_publish_policy"] != (scope == PoliciesManageScope) ||
				found["authrail_activate_assistant_rails"] != (scope == RuntimeDeploymentsScope) {
				t.Fatal("automation tools escaped their consent groups")
			}
			for _, kind := range []string{"policy", "guard", "data"} {
				if found["authrail_publish_"+kind+"_rail"] != (scope == RuntimeDraftsScope) {
					t.Fatal("Rail publication escaped draft consent plus server-owned grant")
				}
			}
			for _, forbidden := range []string{"authrail_save_assistant_automation", "authrail_update_assistant_automation", "authrail_grant_assistant_automation"} {
				if found[forbidden] {
					t.Fatal("assistant can modify its own automation authority")
				}
			}
		})
	}
}

func TestAutomationPublicationAndActivationKeepExactNamedAuthority(t *testing.T) {
	scopes := []string{Scope, PoliciesManageScope, RuntimeDraftsScope, RuntimeDeploymentsScope}
	var calls atomic.Int32
	session, ctx := automationSession(t, scopes, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Organisation-Id") != "org" {
			t.Error("lost authenticated workspace")
		}
		name := "authrail_get_assistant_automation"
		if r.URL.Path == "/organisation/mcp/assistant-automation" {
			if r.Method != http.MethodGet {
				t.Error("settings read mutated authority")
			}
			settings := automationSettingsFixture()
			settings["assistantName"] = strings.Repeat("名", 100)
			_ = json.NewEncoder(w).Encode(map[string]any{"organisationId": "org", "userId": "user", "data": settings})
		} else {
			var body map[string]any
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("publication/activation needs exact JSON POST")
			}
			if body["idempotencyKey"] != automationCommandID || body["expectedAutomationRevision"] != float64(2) {
				t.Error("lost command identity or reviewed automation revision")
			}
			switch r.URL.Path {
			case "/organisation/mcp/policy-workspace/" + automationResourceID + "/versions/" + automationVersionID + "/publish":
				name = "authrail_publish_policy"
				if body["expectedRevision"] != float64(3) || body["allowUnassessedCoverage"] != true || len(body) != 4 {
					t.Error("changed exact Policy publication")
				}
			case "/organisation/mcp/runtime/deployments/" + automationResourceID + "/automatic-activation":
				name = "authrail_activate_assistant_rails"
				ids, _ := body["railVersionIds"].([]any)
				if body["expectedSequence"] != float64(0) || body["mode"] != "enforce" || len(ids) != 1 || ids[0] != automationVersionID || len(body) != 5 {
					t.Error("changed exact automatic activation")
				}
			default:
				for _, kind := range []string{"policy", "guard", "data"} {
					if r.URL.Path == "/organisation/mcp/"+kind+"-rails/"+automationResourceID+"/drafts/"+automationVersionID+"/publish" {
						name = "authrail_publish_" + kind + "_rail"
					}
				}
				if name == "authrail_get_assistant_automation" || body["expectedRevision"] != float64(3) || len(body) != 3 {
					t.Errorf("unexpected finalization path or body %s", r.URL.Path)
				}
			}
			for _, reserved := range []string{"confirmedProtectedBoundary", "acknowledged", "automationGrantVersionId", "actorUserId", "organisationId"} {
				if _, present := body[reserved]; present {
					t.Error("model supplied reserved authority or human assertion")
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"organisationId": "org", "userId": "user", "data": map[string]any{"status": "published"}})
		}
		if r.Header.Get("Authorization") != "Bearer delegation-"+name {
			t.Error("lost exact tool delegation")
		}
		calls.Add(1)
	})
	call := func(name string, args map[string]any) {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || result.IsError {
			t.Fatalf("%s: %v %v", name, result, err)
		}
	}
	call("authrail_get_assistant_automation", map[string]any{})
	call("authrail_publish_policy", map[string]any{"policyId": automationResourceID, "versionId": automationVersionID, "idempotencyKey": automationCommandID, "expectedRevision": 3, "expectedAutomationRevision": 2, "allowUnassessedCoverage": true})
	for _, kind := range []string{"policy", "guard", "data"} {
		call("authrail_publish_"+kind+"_rail", map[string]any{"railId": automationResourceID, "versionId": automationVersionID, "idempotencyKey": automationCommandID, "expectedRevision": 3, "expectedAutomationRevision": 2})
	}
	call("authrail_activate_assistant_rails", map[string]any{"deploymentId": automationResourceID, "idempotencyKey": automationCommandID, "expectedSequence": 0, "expectedAutomationRevision": 2, "railVersionIds": []string{automationVersionID}, "mode": "enforce"})
	if calls.Load() != 6 {
		t.Fatal("finalization did not reach the exact named endpoints")
	}
}

func TestAutomationRejectsUnreviewedInputBeforeDelegation(t *testing.T) {
	var calls atomic.Int32
	session, ctx := automationSession(t, []string{Scope, RuntimeDraftsScope, RuntimeDeploymentsScope}, func(w http.ResponseWriter, _ *http.Request) { calls.Add(1) })
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"authrail_publish_data_rail", map[string]any{"railId": "../another-workspace", "versionId": automationVersionID, "idempotencyKey": automationCommandID, "expectedRevision": 3, "expectedAutomationRevision": 2}},
		{"authrail_publish_guard_rail", map[string]any{"railId": automationResourceID, "versionId": automationVersionID, "idempotencyKey": automationCommandID, "expectedRevision": 3, "expectedAutomationRevision": 0}},
		{"authrail_publish_policy_rail", map[string]any{"railId": automationResourceID, "versionId": automationVersionID, "idempotencyKey": automationCommandID, "expectedRevision": 0, "expectedAutomationRevision": 2}},
		{"authrail_publish_guard_rail", map[string]any{"railId": automationResourceID, "versionId": automationVersionID, "idempotencyKey": automationCommandID, "expectedRevision": 3, "expectedAutomationRevision": 2, "acknowledged": true}},
		{"authrail_activate_assistant_rails", map[string]any{"deploymentId": automationResourceID, "idempotencyKey": automationCommandID, "expectedSequence": 0, "expectedAutomationRevision": 2, "railVersionIds": []string{automationVersionID, automationVersionID}, "mode": "enforce"}},
		{"authrail_activate_assistant_rails", map[string]any{"deploymentId": automationResourceID, "idempotencyKey": automationCommandID, "expectedSequence": 0, "expectedAutomationRevision": 2, "railVersionIds": []string{automationVersionID}, "mode": "observe"}},
		{"authrail_activate_assistant_rails", map[string]any{"deploymentId": automationResourceID, "idempotencyKey": automationCommandID, "expectedSequence": 0, "expectedAutomationRevision": 2, "railVersionIds": []string{automationVersionID}, "mode": "enforce", "confirmedProtectedBoundary": true}},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
		if err == nil && !result.IsError {
			t.Fatalf("%s accepted unreviewed input", tc.name)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid finalization input reached a domain mutation")
	}
}

func TestAutomationUnavailableGrantAndIdentityErrorsDoNotLeakPrivateDetails(t *testing.T) {
	for _, condition := range []string{"forbidden", "changed", "unavailable", "other-workspace", "other-user", "private-settings-field"} {
		t.Run(condition, func(t *testing.T) {
			session, ctx := automationSession(t, []string{Scope, PoliciesManageScope}, func(w http.ResponseWriter, r *http.Request) {
				if condition == "forbidden" || condition == "changed" || condition == "unavailable" {
					status := http.StatusForbidden
					if condition == "changed" {
						status = http.StatusConflict
					} else if condition == "unavailable" {
						status = http.StatusInternalServerError
					}
					w.WriteHeader(status)
					fmt.Fprint(w, `{"code":"PRIVATE-AUTHORITY-CODE","message":"PRIVATE-GRANT-MATERIAL"}`)
					return
				}
				org, user := "org", "user"
				data := automationSettingsFixture()
				if condition == "other-workspace" {
					org = "other"
				} else if condition == "other-user" {
					user = "other"
				} else {
					data["credentials"] = "PRIVATE-GRANT-MATERIAL"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"organisationId": org, "userId": user, "data": data})
			})
			name := "authrail_get_assistant_automation"
			args := map[string]any{}
			if slices.Contains([]string{"forbidden", "changed", "unavailable"}, condition) {
				name = "authrail_publish_policy"
				args = map[string]any{"policyId": automationResourceID, "versionId": automationVersionID, "idempotencyKey": automationCommandID, "expectedRevision": 1, "expectedAutomationRevision": 2}
			}
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
			if err == nil && !result.IsError {
				t.Fatal("accepted unavailable or incorrectly bound automation authority")
			}
			encoded, _ := json.Marshal(result)
			if strings.Contains(string(encoded), "PRIVATE-") || err != nil && strings.Contains(err.Error(), "PRIVATE-") {
				t.Fatal("disclosed private authority details")
			}
			if condition == "unavailable" {
				if strings.Contains(string(encoded), "reconnect") || !strings.Contains(string(encoded), "original UUID") {
					t.Fatal("unknown completion suggested reconnection or a replacement command")
				}
			} else if name == "authrail_publish_policy" && !strings.Contains(string(encoded), "human review") && (err == nil || !strings.Contains(err.Error(), "human review")) {
				t.Fatal("unavailable automation did not guide the existing human handoff")
			}
		})
	}
}
