package mcpserver

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"testing"
)

func TestV1HidesComplianceConfigurationDespiteHistoricalConsent(t *testing.T) {
	session, ctx := automationSession(t, []string{Scope, ComplianceConfigurationReadScope, ComplianceConfigurationManageScope}, func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("disabled workflow reached API: %s", r.URL.Path)
	})
	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"authrail_list_compliance_frameworks", "authrail_get_control_draft", "authrail_create_control_draft"} {
		for _, tool := range listed.Tools {
			if tool.Name == name {
				t.Fatalf("disabled tool discovered: %s", name)
			}
		}
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]any{}})
		if err == nil && !result.IsError {
			t.Fatalf("disabled tool callable: %s", name)
		}
	}
}
