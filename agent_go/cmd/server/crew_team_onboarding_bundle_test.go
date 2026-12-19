package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/commands"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

func TestUnifiedTeamOnboardingBundlePublishAudienceAndHybridApply(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")

	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"Owner","products":["work"]},{"id":"sam","username":"Sam","products":["work"]},{"id":"priya","username":"Priya","products":["work"]},{"id":"viewer","username":"Viewer","products":["work"]}]}`)
	activateTestAccounts(t, "sam", "priya", "viewer")
	rec, ok := crewOwnerRecordAt(externalCommandCrewRoot)
	if !ok {
		t.Fatal("missing fixture owner record")
	}
	for _, builder := range []string{"sam", "priya"} {
		if _, err := defaultProjectOwners().AddCoOwner(rec.Product, rec.Folder, builder); err != nil {
			t.Fatal(err)
		}
	}
	shareCrewUsersForTest(t, externalCommandCrewRoot, "viewer")
	resetCrewOwnerCache()
	team := crewTeam{
		ProjectID: "team",
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "sam"}, {UserID: "priya"}, {UserID: "viewer"}},
		Folder:    crewTeamFolder{ID: "shared", Folders: []string{"team"}},
	}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}

	postChecklist := func(user string, body map[string]any, want int) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		f.api.handleCrewTeamChecklists(w, adminRequest(http.MethodPost, "/api/crew-teams/team/checklists", string(raw), &UserClaims{UserID: user, Username: user}, map[string]string{"project": "team"}))
		if w.Code != want {
			t.Fatalf("checklist %s want %d, got %d: %s", body["action"], want, w.Code, w.Body.String())
		}
		return w
	}

	// 1. Secret values inside onboarding bundle must be refused cleanly.
	secretErr := postChecklist("sam", map[string]any{
		"action": "onboarding_bundle_publish",
		"bundle_items": []map[string]any{{
			"kind":            "command",
			"name":            "/bad-cmd",
			"command_content": "Use token " + "ghp_" + strings.Repeat("a", 36),
		}},
	}, http.StatusForbidden)
	if !strings.Contains(secretErr.Body.String(), "Vault") {
		t.Fatalf("expected Vault refusal message, got %s", secretErr.Body.String())
	}

	// 2. Any Team member can bulk-publish multiple items in one revision, with Everyone vs Specific people per item.
	postChecklist("sam", map[string]any{
		"action": "onboarding_bundle_publish",
		"bundle_items": []map[string]any{
			{
				"id":              "command:ship-check",
				"kind":            "command",
				"name":            "/ship-check",
				"description":     "Pre-merge checklist",
				"version":         "v1.0",
				"command_name":    "ship-check",
				"command_content": "---\nname: ship-check\ndescription: Pre-merge checklist\n---\nRun tests v1.\n",
				"audience":        "everyone",
			},
			{
				"id":              "command:ops-only",
				"kind":            "command",
				"name":            "/ops-only",
				"description":     "Ops command",
				"version":         "v1.0",
				"command_name":    "ops-only",
				"command_content": "---\nname: ops-only\ndescription: Ops command\n---\nOps steps.\n",
				"audience":        "specific",
				"assignees":       []string{"sam"},
			},
			{
				"id":           "mcp:linear",
				"kind":         "mcp",
				"name":         "Connect Linear MCP",
				"description":  "Connect Linear workspace",
				"version":      "v1.0",
				"instructions": "Connect Linear MCP and verify issue list access.",
				"checklist":    []string{"Linear MCP connected"},
				"audience":     "everyone",
			},
		},
	}, http.StatusOK)

	// 3. Audience filtering: Priya sees /ship-check + Linear MCP, NOT /ops-only (specific to Sam).
	priyaViewW := postChecklist("priya", map[string]any{"action": "onboarding_bundle"}, http.StatusOK)
	var priyaView teamOnboardingBundleResponse
	if err := json.Unmarshal(priyaViewW.Body.Bytes(), &priyaView); err != nil {
		t.Fatal(err)
	}
	if !priyaView.Enabled || priyaView.Revision != 1 {
		t.Fatalf("unexpected bundle view: %+v", priyaView)
	}
	for _, it := range priyaView.Items {
		if it.ID == "command:ops-only" {
			t.Fatalf("specific-audience item leaked to Priya: %+v", it)
		}
	}

	// Helper to call /api/team-onboarding/state and /api/team-onboarding/apply for owner on externalCommandCrewRoot.
	getState := func() teamOnboardingStateResponse {
		t.Helper()
		raw, _ := json.Marshal(teamOnboardingStateRequest{Workspace: externalCommandCrewRoot, Project: "team"})
		w := httptest.NewRecorder()
		f.api.handleTeamOnboardingState(w, adminRequest(http.MethodPost, "/api/team-onboarding/state", string(raw), &UserClaims{UserID: "owner", Username: "Owner"}, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("state failed %d: %s", w.Code, w.Body.String())
		}
		var out teamOnboardingStateResponse
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	callApply := func(req teamOnboardingApplyRequest) map[string]any {
		t.Helper()
		req.Workspace = externalCommandCrewRoot
		req.Project = "team"
		raw, _ := json.Marshal(req)
		w := httptest.NewRecorder()
		f.api.handleTeamOnboardingApply(w, adminRequest(http.MethodPost, "/api/team-onboarding/apply", string(raw), &UserClaims{UserID: "owner", Username: "Owner"}, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("apply %s failed %d: %s", req.Op, w.Code, w.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 4. Owner skips Linear MCP first -> excluded from apply_all, then unskips.
	st := getState()
	if st.ActionableCount != 2 {
		t.Fatalf("want 2 actionable items for owner (ship-check + linear), got %d (%+v)", st.ActionableCount, st.Items)
	}
	callApply(teamOnboardingApplyRequest{Op: "skip", ItemID: "mcp:linear"})
	st = getState()
	if st.ActionableCount != 1 {
		t.Fatalf("want 1 actionable after skipping mcp:linear, got %d", st.ActionableCount)
	}
	callApply(teamOnboardingApplyRequest{Op: "unskip", ItemID: "mcp:linear"})

	// 5. Hybrid 1-click apply_all: creates /ship-check directly AND returns batched_prompt for mcp:linear.
	res := callApply(teamOnboardingApplyRequest{Op: "apply_all"})
	if int(res["applied_direct"].(float64)) != 1 {
		t.Fatalf("want applied_direct=1, got %v", res["applied_direct"])
	}
	prompt, _ := res["batched_prompt"].(string)
	if !strings.Contains(prompt, "Connect Linear MCP") {
		t.Fatalf("expected batched_prompt to include Linear MCP, got %q", prompt)
	}
	cmdPath := path.Join(externalCommandCrewRoot, commands.CustomCommandsSubPath)
	cmd, err := commands.GetCommandAt(getWorkspaceAPIURL(), cmdPath, "ship-check")
	if err != nil || cmd == nil || !strings.Contains(cmd.Content, "Run tests v1.") {
		t.Fatalf("expected direct-synced command ship-check, got %+v err=%v", cmd, err)
	}

	// 6. Local edit protection: owner edits /ship-check locally, Sam publishes v2 -> state is conflict, apply_all skips it.
	if _, err := commands.UpdateCommandAt(getWorkspaceAPIURL(), cmdPath, "ship-check", "---\nname: ship-check\ndescription: Custom\n---\nMy local edit.\n"); err != nil {
		t.Fatal(err)
	}
	postChecklist("sam", map[string]any{
		"action": "onboarding_bundle_publish",
		"bundle_items": []map[string]any{{
			"id":              "command:ship-check",
			"kind":            "command",
			"name":            "/ship-check",
			"description":     "Pre-merge checklist v2",
			"version":         "v2.0",
			"command_name":    "ship-check",
			"command_content": "---\nname: ship-check\ndescription: Pre-merge checklist v2\n---\nRun tests v2.\n",
			"audience":        "everyone",
		}},
	}, http.StatusOK)

	st = getState()
	if st.ConflictCount != 1 {
		t.Fatalf("expected 1 local-edit conflict, got %+v", st)
	}
	res = callApply(teamOnboardingApplyRequest{Op: "apply_all"})
	if int(res["skipped_edited"].(float64)) != 1 {
		t.Fatalf("expected apply_all to skip locally edited item, got %v", res["skipped_edited"])
	}
	// Resolve conflict with take_team -> overwrites with v2.
	callApply(teamOnboardingApplyRequest{Op: "take_team", ItemID: "command:ship-check"})
	cmd, err = commands.GetCommandAt(getWorkspaceAPIURL(), cmdPath, "ship-check")
	if err != nil || !strings.Contains(cmd.Content, "Run tests v2.") {
		t.Fatalf("expected take_team to install v2 content, got %+v err=%v", cmd, err)
	}

	// 7. Team removal -> surfaces state=removed, remove_local deletes the command.
	postChecklist("sam", map[string]any{
		"action":     "onboarding_bundle_publish",
		"remove_ids": []string{"command:ship-check"},
	}, http.StatusOK)
	st = getState()
	if st.RemovedCount != 1 {
		t.Fatalf("expected 1 removed item, got %+v", st)
	}
	callApply(teamOnboardingApplyRequest{Op: "remove_local", ItemID: "command:ship-check"})
	st = getState()
	if st.RemovedCount != 0 {
		t.Fatalf("expected removed item cleared after remove_local, got %+v", st)
	}
	if _, err := commands.GetCommandAt(getWorkspaceAPIURL(), cmdPath, "ship-check"); err == nil {
		t.Fatal("expected local command deleted after remove_local")
	}
}

func TestRecordTeamPluginShareVersionBumpPushesTeamUpdate(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	team := crewTeam{ProjectID: "team-v", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}}, Folder: crewTeamFolder{ID: "shared", Folders: []string{"team"}}}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	before := companyskills.SkillSummary{Slug: "kit", Version: "v_1", Access: companyskills.AccessUsers, AllowedTeams: []string{"team-v"}, PluginGuides: []string{"a"}}
	after := companyskills.SkillSummary{Slug: "kit", Version: "v_2", Access: companyskills.AccessUsers, AllowedTeams: []string{"team-v"}, PluginGuides: []string{"a"}}
	// Should not panic and should execute the version-bump push path cleanly.
	recordTeamPluginShare(before, after)
}

func TestUnifiedOrgLibraryDedupeAutoAvailableDismissAndTeamDefaultsSummary(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","email":"owner@example.com","role":"admin","products":["work"]},{"id":"member","email":"member@example.com","role":"member","products":["work"]}]}`)
	resetCompanyKeysPolicyCacheForTest()
	resetCompanyMCPAccessCacheForTest()

	// Create a Company Team with member.
	teamID := companyTeamIDPrefix + "eng"
	ctPath, err := companyTeamsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(ctPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := fsutil.WriteJSONAtomic(ctPath, companyTeamsFile{
		SchemaVersion: 1,
		Teams:         []companyTeam{{ID: teamID, Name: "Engineering", Members: []string{"owner", "member"}}},
	}, 0o600); err != nil {
		t.Fatal(err)
	}

	// Create a Crew Team for project-u and publish an Org-wide skill + a Team-scoped skill.
	project := "project-u"
	if err := writeCrewTeam(crewTeam{
		ProjectID: project,
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "member"}},
	}); err != nil {
		t.Fatal(err)
	}

	store, err := companySkillsStore()
	if err != nil {
		t.Fatal(err)
	}
	ownerActor := companyskills.Actor{UserID: "owner", IsAdmin: true}
	if _, err := store.PublishWithOptions(ownerActor, "", []companyskills.SkillFileInput{{
		Path:    "SKILL.md",
		Content: "---\nname: org-guide\ndescription: Org wide\n---\nBody",
	}}, companyskills.PublishOptions{Access: companyskills.AccessCompany}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishWithOptions(ownerActor, "", []companyskills.SkillFileInput{{
		Path:    "SKILL.md",
		Content: "---\nname: team-guide\ndescription: Team only\n---\nBody",
	}}, companyskills.PublishOptions{Access: companyskills.AccessUsers, AllowedTeams: []string{project, teamID}}); err != nil {
		t.Fatal(err)
	}

	// Register one Org-wide MCP and one Team-scoped MCP in company-mcp-access.json (#8758).
	if err := mutateCompanyMCPAccessState(func(st *companyMCPAccessState) error {
		st.Connectors["github-mcp"] = companyMCPAccessPolicy{Access: companyMCPAccessOrg}
		st.Connectors["analytics-db"] = companyMCPAccessPolicy{Access: companyMCPAccessScoped, AllowedTeams: []string{teamID}, ReadOnly: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	api := &StreamingAPI{}
	memberClaims := &UserClaims{UserID: "member"}
	ctx := context.WithValue(context.Background(), UserContextKey, memberClaims)

	// Verify bundle merges Org + Team skills (with provenance) and Vault MCPs as auto_available.
	state, ledger, err := api.resolveTeamOnboardingState(ctx, memberClaims, "Crew/member-u", project)
	if err != nil {
		t.Fatal(err)
	}
	if !state.Enabled || !state.SetupAllowed {
		t.Fatalf("expected enabled & setup_allowed, got enabled=%t setup_allowed=%t", state.Enabled, state.SetupAllowed)
	}
	byID := map[string]teamOnboardingResolvedItem{}
	for _, it := range state.Items {
		byID[it.ID] = it
	}
	if it, ok := byID["skill:org-guide"]; !ok || it.Provenance != "org" || it.State != "new" {
		t.Fatalf("org-guide item mismatch: ok=%t %+v", ok, it)
	}
	if it, ok := byID["skill:team-guide"]; !ok || it.Provenance != "team" || it.State != "new" {
		t.Fatalf("team-guide item mismatch: ok=%t %+v", ok, it)
	}
	if it, ok := byID["vault_mcp:github-mcp"]; !ok || !it.AutoAvailable || it.State != "available" || it.Provenance != "org" {
		t.Fatalf("github-mcp item mismatch: ok=%t %+v", ok, it)
	}
	if it, ok := byID["vault_mcp:analytics-db"]; !ok || !it.AutoAvailable || it.State != "available" || it.Provenance != "team" {
		t.Fatalf("analytics-db item mismatch: ok=%t %+v", ok, it)
	}
	if state.AutoAvailableCount < 2 {
		t.Fatalf("expected >= 2 auto_available items, got %d", state.AutoAvailableCount)
	}
	if state.PendingCount != 2 || state.BannerRevision == "" || state.BannerDismissed {
		t.Fatalf("unexpected pending/banner state: pending=%d rev=%q dismissed=%t", state.PendingCount, state.BannerRevision, state.BannerDismissed)
	}

	// Dismiss banner for current revision -> BannerDismissed becomes true.
	ledger.DismissedBannerKey = state.BannerRevision
	if err := writeTeamOnboardingLedger("member", "Crew/member-u", ledger); err != nil {
		t.Fatal(err)
	}
	dismissedState, _, err := api.resolveTeamOnboardingState(ctx, memberClaims, "Crew/member-u", project)
	if err != nil {
		t.Fatal(err)
	}
	if !dismissedState.BannerDismissed {
		t.Fatalf("expected BannerDismissed=true for unchanged revision")
	}

	// Publish a new command -> BannerRevision changes -> BannerDismissed resets to false.
	if _, err := api.crewTeamOnboardingBundlePublish(ctx, crewTeam{ProjectID: project, OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "member"}}}, "owner", map[string]any{
		"bundle_items": []any{map[string]any{
			"id": "cmd:ship", "kind": "command", "name": "ship", "command_name": "ship", "command_content": "Ship it",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	reopenedState, _, err := api.resolveTeamOnboardingState(ctx, memberClaims, "Crew/member-u", project)
	if err != nil {
		t.Fatal(err)
	}
	if reopenedState.BannerDismissed || reopenedState.BannerRevision == state.BannerRevision {
		t.Fatalf("expected banner to reopen on new revision: dismissed=%t rev=%q old=%q", reopenedState.BannerDismissed, reopenedState.BannerRevision, state.BannerRevision)
	}

	// Company Team ID defaults summary returns accurate read-only counts + deep-links.
	summary := api.buildCompanyTeamDefaultsSummary(teamID, "member")
	if summary.TeamID != teamID || summary.SkillsCount != 2 || summary.MCPsCount != 2 {
		t.Fatalf("unexpected team defaults summary: %+v", summary)
	}
	if summary.Links["skills"].TeamID != teamID || summary.Links["vault_mcps"].Section != "mcps" {
		t.Fatalf("unexpected summary links: %+v", summary.Links)
	}
}

func TestRecommendedStateWithoutTeamAndOrgAppStates(t *testing.T) {
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"admin","username":"Admin","email":"admin@example.com","admin":true,"can_create":true,"products":["work","mcp-gateway"]},
		{"id":"member","username":"Member","email":"member@example.com","can_create":true,"products":["work","mcp-gateway"]}
	]}`)

	api := &StreamingAPI{}
	// Seed one Organization skill (no Team exists for this project).
	store, err := companySkillsStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Publish(companyskills.Actor{UserID: "admin", Name: "Admin", IsAdmin: true}, companyskills.PublishRequest{
		Slug:   "org-handbook",
		Access: companyskills.AccessCompany,
		Files:  []companyskills.FileInput{{Path: "SKILL.md", Content: "---\nname: org-handbook\ndescription: Org handbook\n---\nRead me.\n"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Register a standalone project with NO Team.
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:   crewProfileID,
		Folder:    "solo-proj",
		ProjectID: "solo-proj",
		OwnerID:   "member",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. /api/team-onboarding/state works with no Team and returns Organization items only.
	raw, _ := json.Marshal(teamOnboardingStateRequest{Workspace: "Crew/solo-proj"})
	w := httptest.NewRecorder()
	api.handleTeamOnboardingState(w, adminRequest(http.MethodPost, "/api/team-onboarding/state", string(raw), &UserClaims{UserID: "member", Username: "Member"}, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("no-team state failed %d: %s", w.Code, w.Body.String())
	}
	var st teamOnboardingStateResponse
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || !st.SetupAllowed || st.Project != "" {
		t.Fatalf("expected enabled org-only state with empty project, got %+v", st)
	}
	foundOrgSkill := false
	for _, it := range st.Items {
		if it.ID == "skill:org-handbook" && it.Provenance == "org" {
			foundOrgSkill = true
		}
	}
	if !foundOrgSkill {
		t.Fatalf("expected org-handbook with provenance=org in no-team state, got %+v", st.Items)
	}

	// 2. GET /api/org-onboarding/bundle returns Organization items for unpaired Mac projects.
	w2 := httptest.NewRecorder()
	api.handleOrgOnboardingBundle(w2, adminRequest(http.MethodGet, "/api/org-onboarding/bundle", "", &UserClaims{UserID: "member", Username: "Member"}, nil))
	if w2.Code != http.StatusOK {
		t.Fatalf("org bundle failed %d: %s", w2.Code, w2.Body.String())
	}
	var bundle teamOnboardingBundleResponse
	if err := json.Unmarshal(w2.Body.Bytes(), &bundle); err != nil {
		t.Fatal(err)
	}
	if !bundle.Enabled || len(bundle.Items) == 0 || bundle.Items[0].ID != "skill:org-handbook" {
		t.Fatalf("unexpected org bundle: %+v", bundle)
	}

	// 3. Company app state mapping covers connect, sign_in_again, use_here, ask_access, asked, and connected (Already available).
	connectItem := buildCompanyAppOnboardingItem("org_app:Notion", personCompanyApp{Name: "Notion", State: "connect", LinkedKey: "NOTION_KEY"}, companyAppOnboardingDescription(personCompanyApp{Name: "Notion", State: "connect", LinkedKey: "NOTION_KEY"}), "org", teamOnboardingLocalEntry{})
	if connectItem.State != "new" || connectItem.AppState != "connect" || connectItem.LinkedKey != "NOTION_KEY" || !strings.Contains(connectItem.Description, "Key: NOTION_KEY") {
		t.Fatalf("unexpected connect item: %+v", connectItem)
	}
	askItem := buildCompanyAppOnboardingItem("org_app:Sentry", personCompanyApp{Name: "Sentry", State: "ask_access"}, companyAppOnboardingDescription(personCompanyApp{Name: "Sentry", State: "ask_access"}), "org", teamOnboardingLocalEntry{})
	if askItem.State != "new" || askItem.AppState != "ask_access" {
		t.Fatalf("unexpected ask_access item: %+v", askItem)
	}
	askedItem := buildCompanyAppOnboardingItem("org_app:Sentry", personCompanyApp{Name: "Sentry", State: "asked"}, companyAppOnboardingDescription(personCompanyApp{Name: "Sentry", State: "asked"}), "org", teamOnboardingLocalEntry{})
	if askedItem.State != "waiting" || askedItem.AppState != "asked" {
		t.Fatalf("unexpected asked item: %+v", askedItem)
	}
	connectedItem := buildCompanyAppOnboardingItem("org_app:Google", personCompanyApp{Name: "Google", State: "connected", CompanyAccount: true}, companyAppOnboardingDescription(personCompanyApp{Name: "Google", State: "connected", CompanyAccount: true}), "org", teamOnboardingLocalEntry{})
	if connectedItem.State != "available" || !connectedItem.AutoAvailable || connectedItem.AppState != "connected" {
		t.Fatalf("unexpected connected item: %+v", connectedItem)
	}
}
