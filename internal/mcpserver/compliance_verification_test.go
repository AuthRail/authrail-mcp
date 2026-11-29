package mcpserver

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"testing"
)

func TestV1HidesComplianceVerificationDespiteHistoricalConsent(t *testing.T) {
	session, ctx := automationSession(t, []string{Scope, ComplianceVerificationReadScope, ComplianceVerificationManageScope}, func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("disabled workflow reached API: %s", r.URL.Path)
	})
	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"authrail_save_test_definition", "authrail_list_operational_findings", "authrail_review_evidence_record"} {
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
