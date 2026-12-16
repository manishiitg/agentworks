package server

import "testing"

func TestDesktopOverviewSSHClassifiesCompanyAndLocalAccounts(t *testing.T) {
	tr := true
	fl := false
	sshConn := desktopConnection{
		ID:   "ssh-devbox",
		Name: "devbox",
		Kind: desktopConnectionKindSSH,
	}

	// Synced company account only -> Company (never mislabeled as "Yours").
	cell := overviewCellForPlace(sshConn, "claude-code", []providerAccountView{
		{ProviderConnection: ProviderConnection{ID: "global:claude-code", Provider: "claude-code", Scope: "global"}, Relation: "server", Configured: &fl},
		{ProviderConnection: ProviderConnection{ID: "via-1", Provider: "claude-code", Scope: "user", ViaConnection: "srv-1"}, Relation: "own", Configured: &tr},
	}, nil, "owner", overviewConnected)
	if cell.State != "ready" || cell.Use != "Company" || cell.Detail != "Company server's account" {
		t.Fatalf("company-only on SSH = %+v, want ready/Company/Company server's account", cell)
	}

	// Machine default CLI login only -> Yours (not Company: off).
	cell = overviewCellForPlace(sshConn, "codex-cli", []providerAccountView{
		{ProviderConnection: ProviderConnection{ID: "global:codex-cli", Provider: "codex-cli", Scope: "global"}, Relation: "server", Configured: &tr},
	}, nil, "owner", overviewConnected)
	if cell.State != "ready" || cell.Use != "Yours" {
		t.Fatalf("machine default login on SSH = %+v, want ready/Yours", cell)
	}

	// Both machine default login and synced company account -> Company + yours.
	cell = overviewCellForPlace(sshConn, "codex-cli", []providerAccountView{
		{ProviderConnection: ProviderConnection{ID: "global:codex-cli", Provider: "codex-cli", Scope: "global"}, Relation: "server", Configured: &tr},
		{ProviderConnection: ProviderConnection{ID: "via-2", Provider: "codex-cli", Scope: "user", ViaConnection: "srv-1"}, Relation: "own", Configured: &tr},
	}, nil, "owner", overviewConnected)
	if cell.State != "ready" || cell.Use != "Company + yours" {
		t.Fatalf("company+local on SSH = %+v, want ready/Company + yours", cell)
	}

	// Own-on-server login synced via company server -> Yours.
	cell = overviewCellForPlace(sshConn, "codex-cli", []providerAccountView{
		{ProviderConnection: ProviderConnection{ID: "via-own", Provider: "codex-cli", Scope: "user", ViaConnection: "srv-1", OwnOnServer: true}, Relation: "own", Configured: &tr},
	}, nil, "owner", overviewConnected)
	if cell.State != "ready" || cell.Use != "Yours" {
		t.Fatalf("own_on_server on SSH = %+v, want ready/Yours", cell)
	}
}
