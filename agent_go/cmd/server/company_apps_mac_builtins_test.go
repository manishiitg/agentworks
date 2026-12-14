package server

import "testing"

// Owner, 14 Dec: a paired Mac project offered "Connect Slack" while the person's Slack was on the Mac and used there.
// The Mac's own Google and Slack accounts count on top of the server's list.
func TestMacBuiltinOverlayCountsTheMacsOwnAccounts(t *testing.T) {
	server := personCompanyAppsView{Collapsed: true, Apps: []personCompanyApp{
		{Name: "Google", State: "connect"},
		{Name: "Slack", State: "connect"},
		{Name: "Brain", State: "connected"},
		{Name: "Notion", State: "connect", Hidden: true},
	}}.withPrefs(companyAppsView{Collapsed: true, Hidden: []string{"Notion"}})
	if server.ToConnect != 2 {
		t.Fatalf("server to_connect = %d, want 2", server.ToConnect)
	}
	inventory := projectVaultInventory{Vaults: []projectVaultGroup{{ID: "personal", Items: []projectVaultItem{
		// Slack as me on this Mac, a Vault MCP connection marked App "slack", used in this project.
		{ID: "c-slack", Kind: "mcp", App: "slack", Status: "connected", Selected: true, Source: "you", Location: "mac"},
		// Google connected on this Mac for another project, not picked here.
		{ID: "g-1", Kind: "google", Status: "connected", CanSelect: true, Source: "you", Location: "mac"},
	}}}}

	view, reasons := macBuiltinOverlay(server, inventory)
	got := map[string]personCompanyApp{}
	for _, app := range view.Apps {
		got[app.Name] = app
	}
	if s := got["Slack"]; s.State != "connected" || s.NeedsYou || s.ConnectionID != "c-slack" || reasons["Slack"] != "mac_account_used_here" {
		t.Fatalf("Slack = %+v reason=%s, want connected with nothing to do", s, reasons["Slack"])
	}
	// Not picked here: one click, Use here, with no sign-in. A personal account never joins a project on its own.
	if g := got["Google"]; g.State != "use_here" || !g.NeedsYou || g.ConnectionID != "g-1" || g.connectionKind != "google" || reasons["Google"] != "mac_account_not_used_here" {
		t.Fatalf("Google = %+v reason=%s, want use_here", g, reasons["Google"])
	}
	if n := got["Notion"]; n.State != "connect" || !n.Hidden || n.NeedsYou {
		t.Fatalf("Notion = %+v, want the person's hide kept", n)
	}
	if _, looked := reasons["Brain"]; looked || got["Brain"].State != "connected" {
		t.Fatalf("Brain = %+v, want the server's answer untouched", got["Brain"])
	}
	if view.ToConnect != 1 || !view.Collapsed {
		t.Fatalf("to_connect = %d collapsed = %t, want 1 and the choice kept", view.ToConnect, view.Collapsed)
	}

	// The server's own connected answer stays; a Mac with no account changes nothing.
	view, reasons = macBuiltinOverlay(personCompanyAppsView{Apps: []personCompanyApp{{Name: "Slack", State: "connected"}, {Name: "Google", State: "connect"}}}, projectVaultInventory{})
	if view.Apps[0].State != "connected" || reasons["Slack"] != "server_connected" || view.Apps[1].State != "connect" || reasons["Google"] != "no_mac_account" {
		t.Fatalf("view = %+v reasons = %v", view.Apps, reasons)
	}
	if needsMacBuiltinCheck(personCompanyAppsView{Apps: []personCompanyApp{{Name: "Slack", State: "connected"}, {Name: "Notion", State: "connect"}}}) {
		t.Fatal("the Mac's Vault was read although every built-in was connected")
	}
}
