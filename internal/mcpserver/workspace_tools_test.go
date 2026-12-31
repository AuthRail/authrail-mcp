package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Discovery must distinguish each optional domain scope, including read-only consent.
func TestWorkspaceDiscoveryKeepsDomainConsentSeparate(t *testing.T) {
	groups := []struct{ scope, tool string }{
		{OrganisationReadScope, "authrail_get_organisation"}, {OrganisationManageScope, "authrail_manage_organisation"},
		{AgentInventoryReadScope, "authrail_list_agent_inventory"}, {AgentInventoryManageScope, "authrail_create_agent_inventory_item"},
		{ActivityReadScope, "authrail_list_activity_records"},
		{PoliciesReadScope, "authrail_list_policies"}, {PoliciesManageScope, "authrail_create_policy_draft"},
		{AccountReadScope, "authrail_get_my_account"}, {AccountManageScope, "authrail_update_my_account_profile"},
		{NotificationsReadScope, "authrail_list_my_notifications"}, {NotificationsManageScope, "authrail_mark_notification_read"},
	}
	for _, group := range groups {
		switch group.scope {
		case OrganisationReadScope, PoliciesReadScope, PoliciesManageScope:
		default:
			continue
		}
		t.Run(group.scope, func(t *testing.T) {
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/auth/mcp/introspect" {
					t.Errorf("Discovery reached domain execution: %s", r.URL.Path)
					w.WriteHeader(500)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(Identity{Active: true, UserID: "user-1", SessionID: "session-1", OrganisationID: "org-1", ClientID: "client-1", Scopes: []string{Scope, group.scope}, ExpiresAt: time.Now().Add(time.Minute)})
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
			client := mcp.NewClient(&mcp.Implementation{Name: "consent-check", Version: "1"}, nil)
			session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: resource, HTTPClient: &http.Client{Transport: bearerTransport{strings.Repeat("u", 32)}}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			listed, err := session.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			names := map[string]bool{}
			for _, tool := range listed.Tools {
				names[tool.Name] = true
			}
			for _, candidate := range groups {
				if names[candidate.tool] != (candidate.scope == group.scope) {
					t.Errorf("scope %s exposed %s=%v", group.scope, candidate.tool, names[candidate.tool])
				}
			}
		})
	}
}
