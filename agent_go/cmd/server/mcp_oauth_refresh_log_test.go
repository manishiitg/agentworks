package server

import (
	"strings"
	"testing"
)

// #7116: repeated refresh_refused audit lines for the same family/reason are
// throttled via logOnChangeSteady while new reasons/families still log immediately.
func TestMCPOAuthRefreshRefusedUsesSteadyLogOnChange(t *testing.T) {
	logs := captureLogs(t)
	grant := mcpOAuthGrant{FamilyID: "fam-steady-1", ClientID: "agentworks-cli"}
	k1 := "mcp_oauth_refresh_refused|" + grant.FamilyID + "|" + grant.ClientID + "|refresh_expired"
	k2 := "mcp_oauth_refresh_refused|" + grant.FamilyID + "|" + grant.ClientID + "|already_revoked"
	logOnChangeLast.Delete(k1)
	logOnChangeLast.Delete(k2)
	t.Cleanup(func() {
		logOnChangeLast.Delete(k1)
		logOnChangeLast.Delete(k2)
	})

	for i := 0; i < 5; i++ {
		mcpOAuthAudit(grant, "refresh_refused", "refresh_expired")
	}
	if got := strings.Count(logs.String(), `reason="refresh_expired"`); got != 1 {
		t.Fatalf("refresh_expired log count = %d, want 1:\n%s", got, logs.String())
	}

	// A different refusal reason logs immediately.
	mcpOAuthAudit(grant, "refresh_refused", "already_revoked")
	if got := strings.Count(logs.String(), `reason="already_revoked"`); got != 1 {
		t.Fatalf("already_revoked log count = %d, want 1:\n%s", got, logs.String())
	}
}
