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

// A Mac whose saved server sign-in expired (401 after a week unused) showed "Cannot reach" with a stale
// "Cursor ✓ company" box (#8592). 401 is Signed out with no company box; 403 is not a sign-in problem, so it never
// offers Sign in again (no re-sign-in loop).
func TestDesktopOverviewExpiredSignInIsSignedOutNotUnreachable(t *testing.T) {
	server := desktopConnection{ID: "srv-1", Name: "Example", Server: "https://agents.example.com"}
	if status, _ := overviewServerStatus("owner", server, 401, nil); status != overviewSignIn {
		t.Fatalf("401 = %s, want %s", status, overviewSignIn)
	}
	if status, _ := overviewServerStatus("owner", server, 403, nil); status != overviewStatusUnavailable {
		t.Fatalf("403 = %s, want %s", status, overviewStatusUnavailable)
	}
	if status, _ := overviewServerStatus("owner", server, 500, nil); status != overviewStatusUnavailable {
		t.Fatalf("500 = %s, want %s", status, overviewStatusUnavailable)
	}
	company := []storedProviderConnection{{ProviderConnection: ProviderConnection{OwnerUserID: "owner", ViaConnection: "srv-1", Provider: "cursor"}}}
	if cell := overviewCellForPlace(server, "cursor", nil, company, "owner", overviewSignIn); cell.State != "sign_in" {
		t.Fatalf("company account while signed out = %+v, want sign_in", cell)
	}
	if cell := overviewCellForPlace(server, "cursor", nil, company, "owner", overviewConnected); cell.State != "ready" || cell.Use != "Company" {
		t.Fatalf("company account while connected = %+v, want ready/Company", cell)
	}
}
