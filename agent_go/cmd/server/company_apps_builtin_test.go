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
	// RTS, 9 Dec: in an online project the person's own Vault apps are listed unticked but join their own chats there,
	// so a Jam (or Slack) signed in to their own Vault is connected, not "Connect".
	online := func(items ...projectVaultItem) projectVaultInventory {
		return projectVaultInventory{ProjectVaultMode: true, Vaults: []projectVaultGroup{{ID: "yours", Items: items}}}
	}
	if state, id := companyAppState(online(projectVaultItem{ID: "c-jam", Kind: "mcp", Provider: "Jam", Source: "you", Status: "connected"}), "Jam"); state != "connected" || id != "c-jam" {
		t.Errorf("own Jam in an online project: state %s id %s, want connected c-jam", state, id)
	}
	if state, _ := companyAppState(online(projectVaultItem{ID: "c-jam", Kind: "mcp", Provider: "Jam", Source: "you", Status: "needs_attention"}), "Jam"); state != "sign_in_again" {
		t.Errorf("own signed-out Jam in an online project: state %s, want sign_in_again", state)
	}
	if row, _ := slack.row(context.Background(), "owner", "Crew/demo", online(projectVaultItem{ID: "s3", Kind: "mcp", App: "slack", Source: "you", Status: "connected"})); row.State != "connected" {
		t.Errorf("own Slack in an online project: row = %+v, want connected", row)
	}
	for _, c := range cases {
		row, ok := google.row(context.Background(), "owner", "Crew/demo", c.inv)
		if !ok || row.State != c.state || row.Opens != "mcp:gmail" {
			t.Errorf("%s: row = %+v (ok %t), want state %s opening Google apps", c.name, row, ok, c.state)
		}
	}
}
