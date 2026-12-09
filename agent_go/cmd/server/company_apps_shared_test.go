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
	cases := []struct {
		name  string
		inv   projectVaultInventory
		state string
	}{
		{"not shared with them", inventory(false, projectVaultItem{ID: "other", Kind: "mcp", CanSelect: true}), "ask_access"},
		{"shared, not used here", inventory(false, projectVaultItem{ID: "c1", Kind: "mcp", CanSelect: true}), "use_here"},
		{"used here", inventory(false, projectVaultItem{ID: "c1", Kind: "mcp", Selected: true}), "connected"},
		{"online project uses its own vault", inventory(true, projectVaultItem{ID: "c1", Kind: "mcp"}), "waiting_for_admin"},
	}
	for _, c := range cases {
		if row := companyAccountRow(app, c.inv, true); row.State != c.state || !row.CompanyAccount {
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
