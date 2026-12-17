package knowledgebase

import (
	"context"
	"testing"
)

func TestBrainOrgTeamPersonGrants(t *testing.T) {
	s, err := New(Config{Root: t.TempDir(), OrganizationID: "org-test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	ctx := context.Background()
	if err := s.SyncPlatformIdentities(ctx, []Identity{
		{ID: "admin", Name: "Admin"},
		{ID: "alice", Name: "Alice"},
		{ID: "bob", Name: "Bob"},
	}); err != nil {
		t.Fatal(err)
	}
	s.SetCompanyTeams([]Team{
		{ID: "team_eng", Name: "Engineering", Members: []string{"alice"}},
		{ID: "team_sales", Name: "Sales", Members: []string{"bob"}},
	})

	admin := Principal{IdentityID: "admin", IsAdmin: true}
	alice := Principal{IdentityID: "alice"}
	bob := Principal{IdentityID: "bob"}

	// Create folders: Company (org-wide Reader), Engineering (Team Editor), Engineering/Payments (Person Owner for Alice)
	mcpCall(t, s, admin, ToolUpdate, map[string]any{"action": "create_folder", "folder_path": "", "name": "Company", "request_id": "mk-company"})
	mcpCall(t, s, admin, ToolUpdate, map[string]any{"action": "create_folder", "folder_path": "", "name": "Engineering", "request_id": "mk-eng"})
	mcpCall(t, s, admin, ToolUpdate, map[string]any{"action": "create_folder", "folder_path": "Engineering", "name": "Payments", "request_id": "mk-pay"})

	// Create a service account to verify org:all does not leak to service accounts.
	saRes := mcpCall(t, s, admin, ToolAccess, map[string]any{
		"action":     "create_service_account",
		"folder_path": "",
		"name":       "CI Bot",
		"request_id": "mk-sa",
	})
	saID := saRes["identity_id"].(string)
	sa := Principal{IdentityID: saID}

	// Initially neither Alice nor Bob can read anywhere.
	if s.CanReadSomewhere(alice) || s.CanReadSomewhere(bob) {
		t.Fatalf("expected no access before grants")
	}

	// 1. Organization-wide Reader grant on Company.
	companyInspect := mcpCall(t, s, admin, ToolAccess, map[string]any{"action": "inspect", "folder_path": "Company"})
	orgGrant := mcpCall(t, s, admin, ToolAccess, map[string]any{
		"action":               "grant",
		"folder_path":          "Company",
		"scope":                "organization",
		"role":                 "Reader",
		"expected_acl_version": companyInspect["acl_version"],
		"request_id":           "grant-org-company",
	})
	if orgGrant["scope"] != "organization" || orgGrant["identity_id"] != OrgGrantSubject {
		t.Fatalf("unexpected org grant result: %#v", orgGrant)
	}
	if s.effective(alice, "Company") != roleReader || s.effective(bob, "Company") != roleReader {
		t.Fatalf("expected both active users to get Reader on Company")
	}
	if s.effective(sa, "Company") != 0 {
		t.Fatalf("expected service account NOT to inherit org:all grant, got %d", s.effective(sa, "Company"))
	}

	// 2. Team grant on Engineering by Team Name ("Engineering" -> team_eng).
	engInspect := mcpCall(t, s, admin, ToolAccess, map[string]any{"action": "inspect", "folder_path": "Engineering"})
	teamGrant := mcpCall(t, s, admin, ToolAccess, map[string]any{
		"action":               "grant",
		"folder_path":          "Engineering",
		"scope":                "team",
		"team_id":              "Engineering",
		"role":                 "Editor",
		"expected_acl_version": engInspect["acl_version"],
		"request_id":           "grant-team-eng",
	})
	if teamGrant["scope"] != "team" || teamGrant["team_id"] != "team_eng" || teamGrant["identity_id"] != "team:team_eng" {
		t.Fatalf("unexpected team grant result: %#v", teamGrant)
	}
	if s.effective(alice, "Engineering") != roleEditor || s.effective(alice, "Engineering/Payments") != roleEditor {
		t.Fatalf("expected Alice (in Engineering) to inherit Editor on Engineering/Payments")
	}
	if s.effective(bob, "Engineering") != 0 {
		t.Fatalf("expected Bob (not in Engineering) to have no access to Engineering")
	}

	// 3. TeamFolderCount reflects org + team folders.
	if got := s.TeamFolderCount("team_eng"); got != 2 {
		t.Fatalf("expected TeamFolderCount(team_eng)=2 (Company + Engineering), got %d", got)
	}
	if got := s.TeamFolderCount("team_sales"); got != 1 {
		t.Fatalf("expected TeamFolderCount(team_sales)=1 (Company only), got %d", got)
	}

	// 4. Highest role wins across Org + Team + Person (Alice gets Owner on Engineering/Payments).
	payInspect := mcpCall(t, s, admin, ToolAccess, map[string]any{"action": "inspect", "folder_path": "Engineering/Payments"})
	mcpCall(t, s, admin, ToolAccess, map[string]any{
		"action":               "grant",
		"folder_path":          "Engineering/Payments",
		"scope":                "person",
		"identity_id":          "alice",
		"role":                 "Owner",
		"expected_acl_version": payInspect["acl_version"],
		"request_id":           "grant-alice-pay",
	})
	if s.effective(alice, "Engineering/Payments") != roleOwner {
		t.Fatalf("expected Alice to have Owner on Engineering/Payments")
	}

	// 5. Token caps still cap Team/Org roles.
	caps := []Cap{{FolderPath: "", Role: "reader"}}
	cappedAlice := Principal{IdentityID: "alice", Caps: &caps}
	if s.effective(cappedAlice, "Engineering") != roleReader {
		t.Fatalf("expected token cap to limit Team Editor to Reader")
	}

	// 6. Live Team membership changes take effect immediately.
	s.SetCompanyTeams([]Team{
		{ID: "team_eng", Name: "Engineering", Members: []string{"bob"}},
		{ID: "team_sales", Name: "Sales", Members: []string{"bob"}},
	})
	if s.effective(bob, "Engineering") != roleEditor {
		t.Fatalf("expected Bob to gain Editor immediately on joining Engineering")
	}
	if s.effective(alice, "Engineering") != 0 {
		t.Fatalf("expected Alice to lose Engineering Editor immediately after leaving Engineering")
	}
	if s.effective(alice, "Engineering/Payments") != roleOwner {
		t.Fatalf("expected Alice to keep direct Person Owner grant on Engineering/Payments")
	}

	// 7. inspect & list expose scope, team_id, and active teams list.
	afterInspect := mcpCall(t, s, admin, ToolAccess, map[string]any{"action": "inspect", "folder_path": "Engineering"})
	teamsList, ok := afterInspect["teams"].([]any)
	if !ok || len(teamsList) != 2 {
		t.Fatalf("expected 2 teams in inspect output, got %#v", afterInspect["teams"])
	}
	grantsList, ok := afterInspect["grants"].([]any)
	if !ok || len(grantsList) != 1 {
		t.Fatalf("expected 1 grant on Engineering, got %#v", afterInspect["grants"])
	}
	firstGrant := asMap(grantsList[0])
	if firstGrant["scope"] != "team" || firstGrant["team_id"] != "team_eng" || firstGrant["name"] != "Engineering" {
		t.Fatalf("unexpected team grant metadata: %#v", firstGrant)
	}

	// 8. Validation errors & revoking org/team grants.
	mcpError(t, s, admin, ToolAccess, map[string]any{
		"action":               "grant",
		"folder_path":          "Company",
		"scope":                "organization",
		"team_id":              "team_eng",
		"role":                 "Reader",
		"expected_acl_version": orgGrant["acl_version"],
		"request_id":           "bad-org-with-team",
	}, "INVALID_ARGUMENT")
	mcpError(t, s, admin, ToolAccess, map[string]any{
		"action":               "grant",
		"folder_path":          "Company",
		"scope":                "team",
		"team_id":              "nonexistent",
		"role":                 "Reader",
		"expected_acl_version": orgGrant["acl_version"],
		"request_id":           "bad-team-missing",
	}, "NOT_FOUND")

	// Revoke Team grant and Org grant.
	mcpCall(t, s, admin, ToolAccess, map[string]any{
		"action":               "revoke",
		"folder_path":          "Engineering",
		"scope":                "team",
		"team_id":              "team_eng",
		"expected_acl_version": afterInspect["acl_version"],
		"request_id":           "revoke-team-eng",
	})
	if s.effective(bob, "Engineering") != 0 {
		t.Fatalf("expected Bob to lose Engineering access after Team revoke")
	}

	mcpCall(t, s, admin, ToolAccess, map[string]any{
		"action":               "revoke",
		"folder_path":          "Company",
		"scope":                "organization",
		"expected_acl_version": orgGrant["acl_version"],
		"request_id":           "revoke-org-company",
	})
	if s.effective(bob, "Company") != 0 {
		t.Fatalf("expected Bob to lose Company access after Organization revoke")
	}
}
