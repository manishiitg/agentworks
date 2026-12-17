package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/commands"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
)

func TestUnifiedTeamOnboardingBundlePublishAudienceAndHybridApply(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")

	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"Owner","products":["work"]},{"id":"sam","username":"Sam","products":["work"]},{"id":"priya","username":"Priya","products":["work"]}]}`)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "sam", "priya")
	team := crewTeam{
		ProjectID: "team",
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "sam"}, {UserID: "priya"}},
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
