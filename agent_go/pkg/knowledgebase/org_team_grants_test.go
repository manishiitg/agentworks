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

func TestBrainOrgTeamPrecedenceAndOverlap(t *testing.T) {
	s, err := New(Config{Root: t.TempDir(), OrganizationID: "org-prec"})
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
		{ID: "team_a", Name: "Team A", Members: []string{"alice"}},
		{ID: "team_b", Name: "Team B", Members: []string{"alice"}},
	})

	admin := Principal{IdentityID: "admin", IsAdmin: true}
	alice := Principal{IdentityID: "alice"}
	bob := Principal{IdentityID: "bob"}

	mcpCall(t, s, admin, ToolUpdate, map[string]any{"action": "create_folder", "folder_path": "", "name": "Roadmap", "request_id": "mk-roadmap"})

	// Grant Team A Reader, Team B Editor, and Alice Person Reader (must NOT downgrade Team B Editor).
	insp := mcpCall(t, s, admin, ToolAccess, map[string]any{"action": "inspect", "folder_path": "Roadmap"})
	g1 := mcpCall(t, s, admin, ToolAccess, map[string]any{
		"action": "grant", "folder_path": "Roadmap", "scope": "team", "team_id": "team_a",
		"role": "Reader", "expected_acl_version": insp["acl_version"], "request_id": "g-a",
	})
	g2 := mcpCall(t, s, admin, ToolAccess, map[string]any{
		"action": "grant", "folder_path": "Roadmap", "scope": "team", "team_id": "team_b",
		"role": "Editor", "expected_acl_version": g1["acl_version"], "request_id": "g-b",
	})
	mcpCall(t, s, admin, ToolAccess, map[string]any{
		"action": "grant", "folder_path": "Roadmap", "scope": "person", "identity_id": "alice",
		"role": "Reader", "expected_acl_version": g2["acl_version"], "request_id": "g-alice-r",
	})

	if got := s.effective(alice, "Roadmap"); got != roleEditor {
		t.Fatalf("expected Team Editor to override Person Reader (max wins), got %d", got)
	}
	if !s.CanWriteSomewhere(alice) {
		t.Fatalf("expected CanWriteSomewhere=true for Alice via Team B Editor grant")
	}
	if s.CanWriteSomewhere(bob) {
		t.Fatalf("expected CanWriteSomewhere=false for Bob with no grants")
	}

	// Token cap Reader limits CanWriteSomewhere to false even with Team Editor.
	caps := []Cap{{FolderPath: "", Role: "reader"}}
	if s.CanWriteSomewhere(Principal{IdentityID: "alice", Caps: &caps}) {
		t.Fatalf("expected CanWriteSomewhere=false when token cap is Reader")
	}

	// Remove Alice from Team B -> drops cleanly to Reader (via Team A + Person), and CanWriteSomewhere becomes false.
	s.SetCompanyTeams([]Team{
		{ID: "team_a", Name: "Team A", Members: []string{"alice"}},
		{ID: "team_b", Name: "Team B", Members: []string{}},
	})
	if got := s.effective(alice, "Roadmap"); got != roleReader {
		t.Fatalf("expected Alice to drop to Reader after leaving Team B, got %d", got)
	}
	if s.CanWriteSomewhere(alice) {
		t.Fatalf("expected CanWriteSomewhere=false after Alice leaves Team B")
	}

	// Service account never gets CanWriteSomewhere from org:all Editor.
	saRes := mcpCall(t, s, admin, ToolAccess, map[string]any{
		"action": "create_service_account", "folder_path": "", "name": "Sync Bot", "request_id": "mk-sa-prec",
	})
	sa := Principal{IdentityID: saRes["identity_id"].(string)}
	insp2 := mcpCall(t, s, admin, ToolAccess, map[string]any{"action": "inspect", "folder_path": "Roadmap"})
	mcpCall(t, s, admin, ToolAccess, map[string]any{
		"action": "grant", "folder_path": "Roadmap", "scope": "organization",
		"role": "Editor", "expected_acl_version": insp2["acl_version"], "request_id": "g-org-editor",
	})
	if !s.CanWriteSomewhere(bob) {
		t.Fatalf("expected Bob to get CanWriteSomewhere=true via org:all Editor")
	}
	if s.CanWriteSomewhere(sa) {
		t.Fatalf("expected service account CanWriteSomewhere=false under org:all Editor")
	}
}

func TestBrainOrgTeamSearchLinksAndHistoryIsolation(t *testing.T) {
	s, err := New(Config{Root: t.TempDir(), OrganizationID: "org-iso"})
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
	})

	admin := Principal{IdentityID: "admin", IsAdmin: true}
	alice := Principal{IdentityID: "alice"}
	bob := Principal{IdentityID: "bob"}

	mcpCall(t, s, admin, ToolUpdate, map[string]any{"action": "create_folder", "folder_path": "", "name": "Shared", "request_id": "mk-shared"})
	mcpCall(t, s, admin, ToolUpdate, map[string]any{"action": "create_folder", "folder_path": "", "name": "Engineering", "request_id": "mk-eng"})

	sharedInsp := mcpCall(t, s, admin, ToolAccess, map[string]any{"action": "inspect", "folder_path": "Shared"})
	mcpCall(t, s, admin, ToolAccess, map[string]any{
		"action": "grant", "folder_path": "Shared", "scope": "organization",
		"role": "Reader", "expected_acl_version": sharedInsp["acl_version"], "request_id": "g-shared-org",
	})
	engInsp := mcpCall(t, s, admin, ToolAccess, map[string]any{"action": "inspect", "folder_path": "Engineering"})
	mcpCall(t, s, admin, ToolAccess, map[string]any{
		"action": "grant", "folder_path": "Engineering", "scope": "team", "team_id": "team_eng",
		"role": "Editor", "expected_acl_version": engInsp["acl_version"], "request_id": "g-eng-team",
	})

	// Create cross-linked notes containing the same rare keyword.
	mcpCall(t, s, admin, ToolUpdate, map[string]any{
		"action": "create", "path": "Shared/public.md", "title": "Public",
		"content": "Shared zephyrvault note referencing [[Engineering/secret]].\n", "request_id": "c-pub",
	})
	mcpCall(t, s, admin, ToolUpdate, map[string]any{
		"action": "create", "path": "Engineering/secret.md", "title": "Secret",
		"content": "Confidential zephyrvault architecture referencing [[Shared/public]].\n", "request_id": "c-sec",
	})

	// 1. Search isolation (fts & literal): Bob sees only Shared/public.md; Alice sees both.
	for _, mode := range []string{"fts", "literal"} {
		bobSearch := mcpCall(t, s, bob, ToolRead, map[string]any{"action": "search", "query": "zephyrvault", "mode": mode})
		bobMatches := bobSearch["matches"].([]any)
		if len(bobMatches) != 1 || asMap(bobMatches[0])["path"] != "Shared/public.md" {
			t.Fatalf("mode=%s: expected Bob to see only Shared/public.md, got %#v", mode, bobMatches)
		}
		aliceSearch := mcpCall(t, s, alice, ToolRead, map[string]any{"action": "search", "query": "zephyrvault", "mode": mode})
		aliceMatches := aliceSearch["matches"].([]any)
		if len(aliceMatches) != 2 {
			t.Fatalf("mode=%s: expected Alice to see 2 matches, got %#v", mode, aliceMatches)
		}
	}

	// 2. Backlink isolation: Bob reading Shared/public.md must NOT see Engineering/secret.md in backlinks.
	bobRead := mcpCall(t, s, bob, ToolRead, map[string]any{"action": "read", "path": "Shared/public.md"})
	if bl, ok := bobRead["backlinks"].([]any); ok && len(bl) != 0 {
		t.Fatalf("expected 0 readable backlinks for Bob on Shared/public.md, got %#v", bl)
	}
	aliceRead := mcpCall(t, s, alice, ToolRead, map[string]any{"action": "read", "path": "Shared/public.md"})
	if bl, ok := aliceRead["backlinks"].([]any); !ok || len(bl) != 1 {
		t.Fatalf("expected 1 readable backlink for Alice on Shared/public.md, got %#v", aliceRead["backlinks"])
	}

	// 3. Direct read / write / history isolation for Bob on Engineering.
	mcpError(t, s, bob, ToolRead, map[string]any{"action": "read", "path": "Engineering/secret.md"}, "NOT_FOUND")
	mcpError(t, s, bob, ToolUpdate, map[string]any{
		"action": "create", "path": "Engineering/unauth.md", "content": "nope\n", "request_id": "bob-unauth",
	}, "NOT_FOUND")

	bobChanges := mcpCall(t, s, bob, ToolBrowse, map[string]any{"action": "changes"})
	if commits, ok := bobChanges["commits"].([]any); ok {
		for _, c := range commits {
			files, _ := asMap(c)["files"].([]any)
			for _, f := range files {
				if asMap(f)["path"] == "Engineering/secret.md" {
					t.Fatalf("Bob's changes feed leaked Engineering/secret.md: %#v", c)
				}
			}
		}
	}

	// 4. PromptFolderSummary reflects Org + Team folders accurately.
	bobFolders, _, bobCanRead, bobCanWrite := s.PromptFolderSummary(bob, 2, 12)
	if !bobCanRead || bobCanWrite || len(bobFolders) != 1 || bobFolders[0] != "Shared" {
		t.Fatalf("unexpected Bob PromptFolderSummary: folders=%v canRead=%v canWrite=%v", bobFolders, bobCanRead, bobCanWrite)
	}
	aliceFolders, _, aliceCanRead, aliceCanWrite := s.PromptFolderSummary(alice, 2, 12)
	if !aliceCanRead || !aliceCanWrite || len(aliceFolders) != 2 {
		t.Fatalf("unexpected Alice PromptFolderSummary: folders=%v canRead=%v canWrite=%v", aliceFolders, aliceCanRead, aliceCanWrite)
	}
}

func TestBrainOrgTeamLifecycleAndMutationSafety(t *testing.T) {
	s, err := New(Config{Root: t.TempDir(), OrganizationID: "org-life"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	ctx := context.Background()
	if err := s.SyncPlatformIdentities(ctx, []Identity{
		{ID: "admin", Name: "Admin"},
		{ID: "alice", Name: "Alice"},
	}); err != nil {
		t.Fatal(err)
	}
	s.SetCompanyTeams([]Team{
		{ID: "team_plat_1", Name: "Platform", Members: []string{"alice"}},
		{ID: "team_plat_2", Name: "platform", Members: []string{}},
	})

	admin := Principal{IdentityID: "admin", IsAdmin: true}
	alice := Principal{IdentityID: "alice"}

	mcpCall(t, s, admin, ToolUpdate, map[string]any{"action": "create_folder", "folder_path": "", "name": "Infra", "request_id": "mk-infra"})
	insp := mcpCall(t, s, admin, ToolAccess, map[string]any{"action": "inspect", "folder_path": "Infra"})
	initialVersion := insp["acl_version"]

	// 1. Ambiguous Team name refused; exact Team ID succeeds.
	mcpError(t, s, admin, ToolAccess, map[string]any{
		"action": "grant", "folder_path": "Infra", "scope": "team", "team_id": "Platform",
		"role": "Editor", "expected_acl_version": initialVersion, "request_id": "ambig-name",
	}, "INVALID_ARGUMENT")

	grantArgs := map[string]any{
		"action": "grant", "folder_path": "Infra", "scope": "team", "team_id": "team_plat_1",
		"role": "Editor", "expected_acl_version": initialVersion, "request_id": "grant-plat-1",
	}
	g1 := mcpCall(t, s, admin, ToolAccess, grantArgs)
	// Idempotent replay with same request_id returns identical acl_version.
	g1Replay := mcpCall(t, s, admin, ToolAccess, grantArgs)
	if g1Replay["acl_version"] != g1["acl_version"] {
		t.Fatalf("expected idempotent replay acl_version=%v, got %v", g1["acl_version"], g1Replay["acl_version"])
	}

	// 2. Stale expected_acl_version returns ACL_VERSION_CONFLICT.
	mcpError(t, s, admin, ToolAccess, map[string]any{
		"action": "grant", "folder_path": "Infra", "scope": "organization",
		"role": "Reader", "expected_acl_version": initialVersion, "request_id": "stale-acl",
	}, "ACL_VERSION_CONFLICT")

	// 3. Deleted Team: Alice immediately loses access, inspect flags disabled:true, and stale revoke by ID succeeds.
	s.SetCompanyTeams([]Team{
		{ID: "team_plat_2", Name: "platform", Members: []string{}},
	})
	if s.effective(alice, "Infra") != 0 {
		t.Fatalf("expected Alice to lose Infra access after team_plat_1 was deleted")
	}
	afterDel := mcpCall(t, s, admin, ToolAccess, map[string]any{"action": "inspect", "folder_path": "Infra"})
	grants := afterDel["grants"].([]any)
	if len(grants) != 1 || asMap(grants[0])["disabled"] != true {
		t.Fatalf("expected stale deleted Team grant to show disabled=true, got %#v", grants)
	}
	mcpCall(t, s, admin, ToolAccess, map[string]any{
		"action": "revoke", "folder_path": "Infra", "scope": "team", "team_id": "team_plat_1",
		"expected_acl_version": afterDel["acl_version"], "request_id": "revoke-deleted-team",
	})

	// 4. Disabled user is blocked on CallTool even with org:all Editor grant.
	afterRev := mcpCall(t, s, admin, ToolAccess, map[string]any{"action": "inspect", "folder_path": "Infra"})
	mcpCall(t, s, admin, ToolAccess, map[string]any{
		"action": "grant", "folder_path": "Infra", "scope": "organization",
		"role": "Editor", "expected_acl_version": afterRev["acl_version"], "request_id": "grant-org-infra",
	})
	if err := s.SyncPlatformIdentities(ctx, []Identity{
		{ID: "admin", Name: "Admin"},
		{ID: "alice", Name: "Alice", Disabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	mcpError(t, s, alice, ToolBrowse, map[string]any{"action": "folders", "folder_path": "Infra"}, "FORBIDDEN")
}
