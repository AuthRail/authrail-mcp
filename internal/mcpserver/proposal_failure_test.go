package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProposalFailureOnlyExposesKnownDomainCodes(t *testing.T) {
	for _, tc := range []struct{ code, want string }{
		{"rail_proposal_unavailable", "without reconnecting"},
		{"unexpected_secret", errBackend.Error()},
	} {
		t.Run(tc.code, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprintf(w, `{"code":%q,"message":"private-provider-diagnostic"}`, tc.code)
			}))
			defer s.Close()
			b := &Backend{origin: s.URL, client: s.Client()}
			var output map[string]any
			err := b.call(context.Background(), http.MethodPost, "/organisation/mcp/policy-rails/proposals", "token", "org", map[string]string{}, &output)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private-provider-diagnostic") {
				t.Fatalf("unsafe or missing diagnostic: %v", err)
			}
		})
	}
}
