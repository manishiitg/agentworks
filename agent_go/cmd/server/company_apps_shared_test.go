package server

import "testing"

// One company account (owner, 9 Dec): the company Vault decides who may use it, so the row follows whether the item
// is in the person's project inventory; people without it ask, and the ask closes once they have access.
func TestCompanyAccountAppFollowsVaultSharingAndAccessRequests(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	withMCPConnectionsRoot(t)
	app := companyApp{Name: "Sentry", SignsIn: companySignsInCompany, VaultKind: "mcp", VaultItem: "c1"}
	inventory := func(mode bool, items ...projectVaultItem) projectVaultInventory {
		return projectVaultInventory{ProjectVaultMode: mode, Vaults: []projectVaultGroup{{Items: items}}}
	}
	shared := companyVaultShare{checked: true, servers: map[string]bool{"c1": true}}
	notShared := companyVaultShare{checked: true, servers: map[string]bool{}}
	lent := projectVaultInventory{Vaults: []projectVaultGroup{{Project: true, Items: []projectVaultItem{{ID: "c1", Kind: "mcp", Selected: true}}}}}
	cases := []struct {
		name  string
		inv   projectVaultInventory
		share companyVaultShare
		state string
	}{
		// Review, 9 Dec: whether it is theirs comes from the Vault, never from what the project's owner lends.
		{"not shared with them, though the owner lends it", lent, notShared, "ask_access"},
		{"shared, not used here", inventory(false, projectVaultItem{ID: "c1", Kind: "mcp", CanSelect: true}), shared, "use_here"},
		{"used here", inventory(false, projectVaultItem{ID: "c1", Kind: "mcp", Selected: true}), shared, "connected"},
		{"online project: not in its inventory", inventory(true), shared, "not_here"},
		{"the Vault could not be read", inventory(false), companyVaultShare{}, "not_here"},
	}
	for _, c := range cases {
		if row := companyAccountRow(app, c.inv, true, c.share); row.State != c.state || !row.CompanyAccount {
			t.Errorf("%s: row = %+v, want %s", c.name, row, c.state)
		}
	}

	if err := writeCompanyAppRequests([]companyAppRequest{{ID: "r1", App: "Sentry", Person: "member", At: "2026-12-09T00:00:00Z"}}); err != nil {
		t.Fatal(err)
	}
	rows := withAccessRequests("member", []personCompanyApp{{Name: "Sentry", State: "ask_access"}})
	if rows[0].State != "asked" || len(adminCompanyAppRequests()) != 1 {
		t.Fatalf("after asking: rows = %+v, requests = %+v", rows, adminCompanyAppRequests())
	}
	if rows := withAccessRequests("member", []personCompanyApp{{Name: "Sentry", State: "use_here"}}); rows[0].State != "use_here" || len(adminCompanyAppRequests()) != 0 {
		t.Fatalf("once shared, the ask closes: rows = %+v, requests = %+v", rows, adminCompanyAppRequests())
	}
}
