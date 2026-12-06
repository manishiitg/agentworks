package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
)

// Protects #5480 one-call Team search access, privacy, and payload-budget rules:
// - Non-members are refused with 403 team_forbidden on GET /api/crew-teams/{project}/search.
// - Whole-chat teammate agents match turns with address, turn number, and owner_guidance.
// - Summaries-only teammate agents match ONLY asked/reply (never tool outputs), omit address/turn,
//   carry owner_guidance, and trigger the mandatory top-level privacy_notice.
// - Private teammate agents are never read (counted only in visibility.private_agents).
// - Only-me teammate agents are never read, listed in live, or counted in visibility.
// - Digest and multi-line DECISIONS.md sections match person + query cleanly.
// - Browse mode skips pre-digest turns when a digest exists and enforces the 16 KB response budget.
func TestCrewTeamSearchAccessAndPrivacyRules(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"creator","products":["work"]},
		{"id":"u-asha","username":"asha","role":"creator","products":["work"]},
		{"id":"u-ravi","username":"ravi","role":"creator","products":["work"]},
		{"id":"u-dev","username":"dev","role":"creator","products":["work"]},
		{"id":"u-outsider","username":"outsider","role":"creator","products":["work"]}
	]}`)

	const project = "proj-search-test"
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: project, OwnerID: "owner", ProjectID: project}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	prevNow := crewTeamSearchNowFn
	crewTeamSearchNowFn = func() time.Time { return now }
	t.Cleanup(func() { crewTeamSearchNowFn = prevNow })

	team := crewTeam{
		On:        true,
		ProjectID: project,
		Name:      "Core Team",
		OwnerID:   "owner",
		People: []crewTeamPerson{
			{UserID: "u-asha"},
			{UserID: "u-ravi"},
			{UserID: "u-dev"},
		},
		Agents: map[string]crewTeamRegisteredAgent{
			"asha-whole": {
				ID: "asha-whole", OwnerID: "u-asha", Name: "Asha Dev", ChatKey: project + ":side:whole", InTeam: true,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareLive, WhenOthersAsk: "Summarize PR status only."},
			},
			"ravi-summary": {
				ID: "ravi-summary", OwnerID: "u-ravi", Name: "Ravi Ops", ChatKey: project + ":side:sum", InTeam: true,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareSummaries, WhenOthersAsk: "No internal hostnames."},
			},
			"dev-private": {
				ID: "dev-private", OwnerID: "u-dev", Name: "Dev Private", ChatKey: project + ":side:priv", InTeam: true,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareAgent},
			},
			"asha-only-me": {
				ID: "asha-only-me", OwnerID: "u-asha", Name: "Asha Secret", ChatKey: project + ":side:mine", InTeam: false,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareLive},
			},
		},
	}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}

	api := &StreamingAPI{}

	// 1. Non-member HTTP refusal.
	outsiderReq := httptest.NewRequest(http.MethodGet, "/api/crew-teams/"+project+"/search?query=billing", nil)
	outsiderReq = mux.SetURLVars(outsiderReq.WithContext(context.WithValue(outsiderReq.Context(), UserContextKey, &UserClaims{UserID: "u-outsider", Username: "outsider"})), map[string]string{"project": project})
	rec := httptest.NewRecorder()
	api.handleCrewTeamSearch(rec, outsiderReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for outsider, got %d: %s", rec.Code, rec.Body.String())
	}

	// Wire deterministic digests, decisions, and synced chats.
	digestTime := now.Add(-2 * time.Hour)
	prevList := crewTeamSearchDigestListFn
	prevFile := crewTeamSearchFileFn
	prevChat := crewTeamSearchChatLinesFn
	t.Cleanup(func() {
		crewTeamSearchDigestListFn = prevList
		crewTeamSearchFileFn = prevFile
		crewTeamSearchChatLinesFn = prevChat
	})

	crewTeamSearchDigestListFn = func(p string) []crewTeamDigestEntry {
		if p != project {
			return nil
		}
		return []crewTeamDigestEntry{{
			Date:       "2026-12-03",
			Path:       "team/digests/2026-12-03.md",
			ModifiedAt: digestTime.Format(time.RFC3339),
		}}
	}
	crewTeamSearchFileFn = func(p, rel string) (string, bool) {
		if p != project {
			return "", false
		}
		switch rel {
		case "team/digests/2026-12-03.md":
			return "# Team summary · 2026-12-03\n\n## Highlights\n- Billing webhook retries shipped by asha [PR #410](https://example.com/pr/410)\n- Search indexing tuned by ravi\n\n## asha\n- **Done:** Updated billing invoice retry backoff [PR #410](https://example.com/pr/410)\n\n## ravi\n- **Done:** Checked billing alerts\n", true
		case crewTeamDecisionsFile:
			return "# Team Decisions\n\n## 2026-12-03 — Keep billing retries idempotent\n- **Who:** asha\n- **Summary:** Enforce idempotency keys on billing webhooks.\n", true
		}
		return "", false
	}

	preDigestAt := digestTime.Add(-3 * time.Hour)
	postDigestAt := digestTime.Add(30 * time.Minute)
	crewTeamSearchChatLinesFn = func(_ crewTeam, a crewTeamRegisteredAgent) (crewTeamChatLines, error) {
		switch a.ID {
		case "asha-whole":
			return crewTeamChatLines{
				lines: []chatHistoryLine{
					{Line: 1, Role: "user", Text: "fix old billing typo"},
					{Line: 2, Role: "assistant", Text: "Fixed old billing typo"},
					{Line: 3, Role: "user", Text: "update billing webhook"},
					{Line: 4, Role: "tool", Text: "tool_output: billing_tool_token_xyz"},
					{Line: 5, Role: "assistant", Text: "Updated billing webhook in PR #410"},
				},
				turns: []crewTeamChatTurn{
					{start: 0, end: 2, at: preDigestAt, asked: "fix old billing typo", reply: "Fixed old billing typo"},
					{start: 2, end: 5, at: postDigestAt, asked: "update billing webhook", reply: "Updated billing webhook in PR #410", tools: []string{"edit_file"}},
				},
			}, nil
		case "ravi-summary":
			return crewTeamChatLines{
				lines: []chatHistoryLine{
					{Line: 1, Role: "user", Text: "check billing alerts"},
					{Line: 2, Role: "tool", Text: "secret_tool_only_marker"},
					{Line: 3, Role: "assistant", Text: "Billing alerts are green now"},
				},
				turns: []crewTeamChatTurn{
					{start: 0, end: 3, at: postDigestAt, asked: "check billing alerts", reply: "Billing alerts are green now"},
				},
			}, nil
		case "dev-private":
			t.Errorf("Private agent dev-private must NEVER have its chat loaded by team search")
			return crewTeamChatLines{}, nil
		case "asha-only-me":
			t.Errorf("Only-me agent asha-only-me must NEVER have its chat loaded by team search")
			return crewTeamChatLines{}, nil
		}
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}

	people := []crewTeamAgentsPerson{
		{
			UserID: "u-asha", Name: "asha", MacOn: true,
			Agents: []crewTeamAgent{
				{ID: "asha-whole", Name: "Asha Dev", InTeam: true, Activity: "running", Place: "mac", Address: crewTeamAgentAddress(project, "asha-whole")},
				{ID: "asha-only-me", Name: "Asha Secret", InTeam: false, Activity: "idle", Place: "mac"},
			},
		},
		{
			UserID: "u-ravi", Name: "ravi", MacOn: true,
			Agents: []crewTeamAgent{
				{ID: "ravi-summary", Name: "Ravi Ops", InTeam: true, Activity: "idle", Place: "mac", Address: crewTeamAgentAddress(project, "ravi-summary")},
			},
		},
		{
			UserID: "u-dev", Name: "dev", MacOn: true,
			Agents: []crewTeamAgent{
				{ID: "dev-private", Name: "Dev Private", InTeam: true, Activity: "running", Place: "mac", Address: crewTeamAgentAddress(project, "dev-private")},
			},
		},
	}
	reachRows := []crewTeamReachableAgent{
		{Kind: "agent", ID: "asha-whole", Name: "Asha Dev", Person: "asha", ChatShare: crewChatShareLive, ChatReadable: true, Online: true, Address: crewTeamAgentAddress(project, "asha-whole")},
		{Kind: "agent", ID: "ravi-summary", Name: "Ravi Ops", Person: "ravi", ChatShare: crewChatShareSummaries, ChatReadable: false, Online: true, Address: crewTeamAgentAddress(project, "ravi-summary")},
		{Kind: "agent", ID: "dev-private", Name: "Dev Private", Person: "dev", ChatShare: crewChatShareAgent, ChatReadable: false, Online: true, Address: crewTeamAgentAddress(project, "dev-private")},
	}
	live := crewTeamLiveView{ProjectID: project, Name: team.Name}

	// 2. Whole-team search for "billing": hits Whole chat + Summaries only, skips Private & Only me, sets PrivacyNotice.
	reply, err := api.crewTeamSearchFor(context.Background(), team, people, reachRows, live, "owner", "", "billing", false, "7d", "")
	if err != nil {
		t.Fatalf("whole-team search failed: %v", err)
	}
	if reply.Visibility.WholeChatAgents != 1 || reply.Visibility.SummariesOnlyAgents != 1 || reply.Visibility.PrivateAgents != 1 {
		t.Fatalf("unexpected visibility counts: %+v", reply.Visibility)
	}
	for _, row := range reply.Live {
		if row.AgentName == "Asha Secret" {
			t.Fatal("Only-me agent leaked into live rows")
		}
	}
	if reply.PrivacyNotice == "" {
		t.Fatal("expected mandatory privacy_notice when summaries_only hits are returned")
	}
	var sawWhole, sawSummary bool
	for _, hit := range reply.Chats {
		switch hit.AgentName {
		case "Asha Dev":
			sawWhole = true
			if hit.ChatShare != "whole_chat" || hit.Turn == 0 || hit.Address == "" {
				t.Fatalf("whole_chat hit missing metadata: %+v", hit)
			}
			if hit.OwnerGuidance != "Summarize PR status only." {
				t.Fatalf("whole_chat hit missing owner_guidance: %+v", hit)
			}
		case "Ravi Ops":
			sawSummary = true
			if hit.ChatShare != "summaries_only" || hit.Turn != 0 || hit.Address != "" {
				t.Fatalf("summaries_only hit must omit turn/address: %+v", hit)
			}
			if hit.OwnerGuidance != "No internal hostnames." {
				t.Fatalf("summaries_only hit missing owner_guidance: %+v", hit)
			}
		default:
			t.Fatalf("unexpected chat hit from %q", hit.AgentName)
		}
	}
	if !sawWhole || !sawSummary {
		t.Fatalf("expected both whole_chat and summaries_only hits, got %+v", reply.Chats)
	}

	// 3. Summaries-only search must NOT match tool-only text.
	toolOnlyReply, err := api.crewTeamSearchFor(context.Background(), team, people, reachRows, live, "owner", "ravi", "secret_tool_only_marker", false, "7d", "")
	if err != nil {
		t.Fatalf("tool-only search failed: %v", err)
	}
	if len(toolOnlyReply.Chats) != 0 || toolOnlyReply.PrivacyNotice != "" {
		t.Fatalf("summaries_only must not search tool output lines, got chats=%+v notice=%q", toolOnlyReply.Chats, toolOnlyReply.PrivacyNotice)
	}

	// 4. Person-scoped search matches Asha's digest + multi-line DECISIONS.md without Ravi's hits, and omits PrivacyNotice.
	ashaReply, err := api.crewTeamSearchFor(context.Background(), team, people, reachRows, live, "owner", "asha", "billing", false, "7d", "")
	if err != nil {
		t.Fatalf("person-scoped search failed: %v", err)
	}
	if ashaReply.PrivacyNotice != "" {
		t.Fatalf("unexpected privacy_notice when no summaries_only hit returned: %q", ashaReply.PrivacyNotice)
	}
	if len(ashaReply.Digests) == 0 || len(ashaReply.Knowledge) == 0 {
		t.Fatalf("expected both digest and multi-line DECISIONS.md hits for asha+billing, got digests=%+v knowledge=%+v", ashaReply.Digests, ashaReply.Knowledge)
	}
	for _, d := range ashaReply.Digests {
		if strings.Contains(strings.ToLower(d.Section), "ravi") || strings.Contains(strings.ToLower(d.Text), "ravi") {
			t.Fatalf("person filter leaked another teammate's digest line: %+v", d)
		}
	}

	// 5. Browse mode (no query) uses post-digest cutoff (skips preDigestAt turn) and enforces 16 KB budget.
	browseReply, err := api.crewTeamSearchFor(context.Background(), team, people, reachRows, live, "owner", "asha", "", false, "", "")
	if err != nil {
		t.Fatalf("browse failed: %v", err)
	}
	if browseReply.Since != crewTeamSearchDefaultBrowseAge {
		t.Fatalf("expected default browse since=%q, got %q", crewTeamSearchDefaultBrowseAge, browseReply.Since)
	}
	for _, c := range browseReply.Chats {
		if strings.Contains(c.Asked, "old billing typo") {
			t.Fatalf("browse mode should skip pre-digest turn when digest covers it: %+v", c)
		}
	}

	oversized := browseReply
	bigText := strings.Repeat("x", 2500)
	for i := 0; i < 12; i++ {
		oversized.Chats = append(oversized.Chats, crewTeamSearchChatHit{Person: "asha", AgentName: "Asha Dev", ChatShare: "whole_chat", Asked: bigText, Reply: bigText})
	}
	budgeted := crewTeamSearchEnforceBudget(&oversized, crewTeamSearchMaxBytes)
	if len(budgeted) > crewTeamSearchMaxBytes || !oversized.Truncated {
		t.Fatalf("expected payload <= %d bytes and truncated=true, got bytes=%d truncated=%v", crewTeamSearchMaxBytes, len(budgeted), oversized.Truncated)
	}
}

// Protects #5597 cross-team search (GET /api/crew-teams/all/search):
// - Unauthenticated callers and single-Crew scoped tokens (AllCrews=false) are refused with 403.
// - Non-member Teams are strictly excluded (never listed in active_teams or quiet_teams, not counted in teams_checked).
// - Browse mode separates active Teams from quiet Teams (old DECISIONS.md alone does not mark a quiet Team active),
//   while query mode searches knowledge across all admitted Teams.
// - Summaries-only hits trigger top-level privacy_notice and strip turn/address/tools; Private chats stay unread;
//   teammate Only-me agents stay invisible.
// - Budget enforcement trims fairly across Teams to stay within crewTeamSearchAllMaxBytes.
func TestCrewTeamSearchAllAcrossTeams(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"u-manager","username":"manager","role":"creator","products":["work"]},
		{"id":"u-asha","username":"asha","role":"creator","products":["work"]},
		{"id":"u-ravi","username":"ravi","role":"creator","products":["work"]},
		{"id":"u-outsider","username":"outsider","role":"creator","products":["work"]}
	]}`)

	const (
		projAlpha = "proj-all-alpha"
		projBeta  = "proj-all-beta"
		projGamma = "proj-all-gamma"
	)
	for _, rec := range []projectOwnerRecord{
		{Product: "work", Folder: projAlpha, OwnerID: "u-manager", ProjectID: projAlpha},
		{Product: "work", Folder: projBeta, OwnerID: "u-manager", ProjectID: projBeta},
		{Product: "work", Folder: projGamma, OwnerID: "u-outsider", ProjectID: projGamma},
	} {
		if err := defaultProjectOwners().Register(rec); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	prevNow := crewTeamSearchNowFn
	crewTeamSearchNowFn = func() time.Time { return now }
	t.Cleanup(func() { crewTeamSearchNowFn = prevNow })

	const (
		idAlphaWhole  = "team-agent-11111111-1111-4111-8111-111111111111"
		idAlphaSum    = "team-agent-22222222-2222-4222-8222-222222222222"
		idAlphaPriv   = "team-agent-33333333-3333-4333-8333-333333333333"
		idAlphaOnlyMe = "team-agent-44444444-4444-4444-8444-444444444444"
		idBetaOld     = "team-agent-55555555-5555-4555-8555-555555555555"
		idGammaWhole  = "team-agent-66666666-6666-4666-8666-666666666666"
	)

	alpha := crewTeam{
		RegistryVersion: 1,
		On:              true,
		ProjectID:       projAlpha,
		Name:            "Alpha Team",
		OwnerID:         "u-manager",
		People:          []crewTeamPerson{{UserID: "u-asha"}, {UserID: "u-ravi"}},
		Agents: map[string]crewTeamRegisteredAgent{
			idAlphaWhole: {
				ID: idAlphaWhole, OwnerID: "u-asha", Tab: "whole", Place: "mac", Name: "Asha Dev", ChatKey: projAlpha + ":side:whole", InTeam: true,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareLive, WhenOthersAsk: "Summarize outcomes."},
			},
			idAlphaSum: {
				ID: idAlphaSum, OwnerID: "u-ravi", Tab: "sum", Place: "mac", Name: "Ravi Ops", ChatKey: projAlpha + ":side:sum", InTeam: true,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareSummaries, WhenOthersAsk: "Keep internal details private."},
			},
			idAlphaPriv: {
				ID: idAlphaPriv, OwnerID: "u-ravi", Tab: "priv", Place: "mac", Name: "Ravi Private", ChatKey: projAlpha + ":side:priv", InTeam: true,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareAgent},
			},
			idAlphaOnlyMe: {
				ID: idAlphaOnlyMe, OwnerID: "u-asha", Tab: "mine", Place: "mac", Name: "Asha Private Tab", ChatKey: projAlpha + ":side:mine", InTeam: false,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareLive},
			},
		},
	}
	beta := crewTeam{
		RegistryVersion: 1,
		On:              true,
		ProjectID:       projBeta,
		Name:            "Beta Team",
		OwnerID:         "u-manager",
		People:          []crewTeamPerson{{UserID: "u-asha"}},
		Agents: map[string]crewTeamRegisteredAgent{
			idBetaOld: {
				ID: idBetaOld, OwnerID: "u-asha", Tab: "old", Place: "mac", Name: "Beta Agent", ChatKey: projBeta + ":side:old", InTeam: true,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareLive},
			},
		},
	}
	gamma := crewTeam{
		RegistryVersion: 1,
		On:              true,
		ProjectID:       projGamma,
		Name:            "Gamma Secret Team",
		OwnerID:         "u-outsider",
		People:          []crewTeamPerson{{UserID: "u-ravi"}},
		Agents: map[string]crewTeamRegisteredAgent{
			idGammaWhole: {
				ID: idGammaWhole, OwnerID: "u-outsider", Tab: "whole", Place: "mac", Name: "Gamma Agent", ChatKey: projGamma + ":side:whole", InTeam: true,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareLive},
			},
		},
	}
	for _, tm := range []crewTeam{alpha, beta, gamma} {
		if err := writeCrewTeam(tm); err != nil {
			t.Fatal(err)
		}
	}

	prevList := crewTeamSearchDigestListFn
	prevFile := crewTeamSearchFileFn
	prevChat := crewTeamSearchChatLinesFn
	t.Cleanup(func() {
		crewTeamSearchDigestListFn = prevList
		crewTeamSearchFileFn = prevFile
		crewTeamSearchChatLinesFn = prevChat
	})

	crewTeamSearchDigestListFn = func(p string) []crewTeamDigestEntry { return nil }
	crewTeamSearchFileFn = func(p, rel string) (string, bool) {
		if p == projBeta && rel == crewTeamDecisionsFile {
			return "# Team Decisions\n\n## 2026-11-20 — Database migration checklist\n- **Who:** asha\n- **Summary:** Run dry-run migration before deploy.\n", true
		}
		if p == projGamma && rel == crewTeamDecisionsFile {
			return "# Team Decisions\n\n## 2026-12-04 — Secret gamma migration\n- **Summary:** Must never leak to non-member.\n", true
		}
		return "", false
	}

	recentAt := now.Add(-1 * time.Hour)
	oldAt := now.Add(-72 * time.Hour)
	crewTeamSearchChatLinesFn = func(tm crewTeam, a crewTeamRegisteredAgent) (crewTeamChatLines, error) {
		switch a.ID {
		case idAlphaPriv:
			t.Fatalf("private chat must never be loaded by project=all search")
		case idAlphaOnlyMe:
			t.Fatalf("teammate only_me chat must never be loaded by project=all search")
		case idGammaWhole:
			t.Fatalf("non-member Team chat must never be loaded by project=all search")
		case idAlphaWhole:
			return crewTeamChatLines{
				lines: []chatHistoryLine{
					{Line: 1, Role: "user", Text: "Fix checkout webhook"},
					{Line: 2, Role: "assistant", Text: "Shipped checkout webhook fix in PR #201"},
				},
				turns: []crewTeamChatTurn{{start: 0, end: 2, at: recentAt, asked: "Fix checkout webhook", reply: "Shipped checkout webhook fix in PR #201", tools: []string{"bash"}}},
			}, nil
		case idAlphaSum:
			return crewTeamChatLines{
				lines: []chatHistoryLine{
					{Line: 1, Role: "user", Text: "Deploy staging"},
					{Line: 2, Role: "assistant", Text: "Staging deploy completed cleanly"},
				},
				turns: []crewTeamChatTurn{{start: 0, end: 2, at: recentAt, asked: "Deploy staging", reply: "Staging deploy completed cleanly"}},
			}, nil
		case idBetaOld:
			return crewTeamChatLines{
				lines: []chatHistoryLine{
					{Line: 1, Role: "user", Text: "Old work"},
					{Line: 2, Role: "assistant", Text: "Done 3 days ago"},
				},
				turns: []crewTeamChatTurn{{start: 0, end: 2, at: oldAt, asked: "Old work", reply: "Done 3 days ago"}},
			}, nil
		}
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}

	api := &StreamingAPI{}
	doReq := func(rawURL string, claims *UserClaims) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, rawURL, nil)
		if claims != nil {
			req = req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
		}
		req = mux.SetURLVars(req, map[string]string{"project": "all"})
		rec := httptest.NewRecorder()
		api.handleCrewTeamSearch(rec, req)
		return rec
	}

	// 1. Unauthenticated and single-Crew scoped tokens are refused with 403.
	if rec := doReq("/api/crew-teams/all/search", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for nil claims, got %d", rec.Code)
	}
	scopedClaims := &UserClaims{
		UserID:   "u-manager",
		Username: "manager",
		AccessToken: &accesstokens.Token{
			Scopes:   []string{"crews:read"},
			AllCrews: false,
			CrewIDs:  []string{projAlpha},
		},
	}
	if rec := doReq("/api/crew-teams/all/search", scopedClaims); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for single-Crew scoped token, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Bad regex returns 400.
	managerClaims := &UserClaims{UserID: "u-manager", Username: "manager"}
	if rec := doReq("/api/crew-teams/all/search?query=[unclosed&regex=true", managerClaims); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid regex, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Browse mode (since=24h): alpha active, beta quiet, gamma excluded; summaries_only triggers privacy_notice.
	rec := doReq("/api/crew-teams/all/search?since=24h", managerClaims)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for manager browse, got %d: %s", rec.Code, rec.Body.String())
	}
	var browse crewTeamSearchAllReply
	if err := json.Unmarshal(rec.Body.Bytes(), &browse); err != nil {
		t.Fatalf("unmarshal browse reply: %v", err)
	}
	if browse.ProjectID != "all" || browse.TeamsChecked != 2 {
		t.Fatalf("expected project_id=all teams_checked=2, got %+v", browse)
	}
	if len(browse.ActiveTeams) != 1 || browse.ActiveTeams[0].ProjectID != projAlpha {
		t.Fatalf("expected only alpha in active_teams, got %+v", browse.ActiveTeams)
	}
	if len(browse.QuietTeams) != 1 || browse.QuietTeams[0] != "Beta Team" {
		t.Fatalf("expected only Beta Team in quiet_teams, got %+v", browse.QuietTeams)
	}
	if strings.Contains(rec.Body.String(), "Gamma") || strings.Contains(rec.Body.String(), "Asha Private Tab") {
		t.Fatalf("non-member Team or only_me agent leaked in response: %s", rec.Body.String())
	}
	if browse.PrivacyNotice == "" {
		t.Fatalf("expected top-level privacy_notice when summaries_only hit returned")
	}
	alphaRes := browse.ActiveTeams[0]
	if alphaRes.Visibility.PrivateAgents != 1 {
		t.Fatalf("expected private_agents=1 on alpha, got %+v", alphaRes.Visibility)
	}
	sawSummaries := false
	for _, hit := range alphaRes.Chats {
		if hit.ChatShare == "summaries_only" && (hit.Turn != 0 || hit.Address != "" || hit.Tools != "") {
			t.Fatalf("summaries_only hit leaked turn/address/tools: %+v", hit)
		}
		// A person's screen (no for=agent) never gets the words of a Summaries-only chat.
		if hit.ChatShare == "summaries_only" {
			sawSummaries = true
			if hit.Asked != "" || hit.Reply != "" || hit.Snippet != "" {
				t.Fatalf("summaries_only text reached a person's screen: %+v", hit)
			}
		}
	}
	if !sawSummaries {
		t.Fatal("expected a summaries_only hit in browse mode")
	}
	// The team_sync agent tool (for=agent) still gets the text to summarise.
	agentRec := doReq("/api/crew-teams/all/search?since=24h&for=agent", managerClaims)
	var agentBrowse crewTeamSearchAllReply
	if err := json.Unmarshal(agentRec.Body.Bytes(), &agentBrowse); err != nil || len(agentBrowse.ActiveTeams) == 0 {
		t.Fatalf("agent browse failed: %d %s", agentRec.Code, agentRec.Body.String())
	}
	agentText := false
	for _, hit := range agentBrowse.ActiveTeams[0].Chats {
		if hit.ChatShare == "summaries_only" && (hit.Asked != "" || hit.Reply != "") {
			agentText = true
		}
	}
	if !agentText {
		t.Fatal("agent search lost the summaries_only text it must summarise")
	}

	// 4. Query mode (query=migration): matches Beta's DECISIONS.md so Beta becomes active, Gamma still excluded.
	qRec := doReq("/api/crew-teams/all/search?query=migration&since=7d", managerClaims)
	if qRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for query search, got %d: %s", qRec.Code, qRec.Body.String())
	}
	var qReply crewTeamSearchAllReply
	if err := json.Unmarshal(qRec.Body.Bytes(), &qReply); err != nil {
		t.Fatalf("unmarshal query reply: %v", err)
	}
	if len(qReply.ActiveTeams) != 1 || qReply.ActiveTeams[0].ProjectID != projBeta || len(qReply.ActiveTeams[0].Knowledge) == 0 {
		t.Fatalf("expected Beta Team knowledge hit in query mode, got %+v", qReply)
	}
	if strings.Contains(qRec.Body.String(), "Gamma") {
		t.Fatalf("non-member Team leaked in query mode: %s", qRec.Body.String())
	}

	// 5. Budget enforcement trims fairly across multiple active Teams without exceeding crewTeamSearchAllMaxBytes,
	//    and clears PrivacyNotice if every summaries_only hit is trimmed away (#5705).
	big := crewTeamSearchAllReply{
		ProjectID:     "all",
		Mode:          "browse",
		PrivacyNotice: crewTeamSearchSummariesPrivacyNotice,
		ActiveTeams: []crewTeamSearchAllTeam{
			{ProjectID: "t1", TeamName: "T1"},
			{ProjectID: "t2", TeamName: "T2"},
		},
	}
	chunk := strings.Repeat("a", 2500)
	for i := 0; i < 6; i++ {
		big.ActiveTeams[0].Chats = append(big.ActiveTeams[0].Chats, crewTeamSearchChatHit{Person: "asha", ChatShare: "whole_chat", Asked: chunk, Reply: chunk})
		big.ActiveTeams[1].Chats = append(big.ActiveTeams[1].Chats, crewTeamSearchChatHit{Person: "ravi", ChatShare: "whole_chat", Asked: chunk, Reply: chunk})
	}
	big.ActiveTeams[1].Chats = append(big.ActiveTeams[1].Chats, crewTeamSearchChatHit{Person: "ravi", ChatShare: "summaries_only", Asked: chunk, Reply: chunk})
	raw := crewTeamSearchAllEnforceBudget(&big, crewTeamSearchAllMaxBytes)
	if len(raw) > crewTeamSearchAllMaxBytes || !big.Truncated {
		t.Fatalf("expected budgeted payload <= %d and truncated=true, got bytes=%d truncated=%v", crewTeamSearchAllMaxBytes, len(raw), big.Truncated)
	}
	if big.PrivacyNotice != "" {
		t.Fatalf("expected PrivacyNotice cleared once trailing summaries_only hit was trimmed, got %q", big.PrivacyNotice)
	}
}
