package server

import (
	"context"
	"testing"
)

// Google, Slack and GitHub are company apps without an admin adding them (owner, 9 Dec): listed once their sign-in
// app is set, with a state from the person's own accounts; Connect opens Google's and Slack's own setup.
func TestCompanyBuiltinAppsFollowTheSignInAppAndThePersonsAccounts(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AUTH_SECRET", "test-auth-secret-with-enough-entropy")
	withMCPConnectionsRoot(t)
	if got := readyCompanyBuiltins(); len(got) != 0 {
		t.Fatalf("no sign-in apps set, built-ins = %+v", got)
	}
	if err := writeMCPApp("slack", mcpApp{ClientID: "slack-client", ClientSecret: "slack-secret"}); err != nil {
		t.Fatal(err)
	}
	ready := readyCompanyBuiltins()
	if len(ready) != 1 || ready[0].Name != "Slack" {
		t.Fatalf("with the Slack app set, built-ins = %+v", ready)
	}
	google := companyBuiltinFor("google")
	inventory := func(items ...projectVaultItem) projectVaultInventory {
		return projectVaultInventory{Vaults: []projectVaultGroup{{Items: items}}}
	}
	cases := []struct {
		name  string
		inv   projectVaultInventory
		state string
	}{
		{"used here", inventory(projectVaultItem{ID: "g1", Kind: "google", Status: "connected", Selected: true}), "connected"},
		{"saved, not used here", inventory(projectVaultItem{ID: "g2", Kind: "google", Status: "connected", CanSelect: true}), "use_here"},
		{"used here, signed out", inventory(projectVaultItem{ID: "g3", Kind: "google", Status: "needs_attention", Selected: true}), "sign_in_again"},
		{"only a Slack account", inventory(projectVaultItem{ID: "s1", Kind: "slack", Status: "connected", Selected: true}), "connect"},
	}
	// Reported 9 Dec: Slack as me used here showed "Not connected" because it is listed as its Vault MCP connection.
	slack := *companyBuiltinFor("Slack")
	if row, _ := slack.row(context.Background(), "owner", "Crew/demo", inventory(projectVaultItem{ID: "s2", Kind: "mcp", App: "slack", Status: "connected", Selected: true})); row.State != "connected" {
		t.Errorf("Slack used here as its MCP connection: row = %+v, want connected", row)
	}
	for _, c := range cases {
		row, ok := google.row(context.Background(), "owner", "Crew/demo", c.inv)
		if !ok || row.State != c.state || row.Opens != "mcp:gmail" {
			t.Errorf("%s: row = %+v (ok %t), want state %s opening Google apps", c.name, row, ok, c.state)
		}
	}
}
