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
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Protects #5480 one-call Team search access, privacy, and payload-budget rules:
//   - Non-members are refused with 403 team_forbidden on GET /api/crew-teams/{project}/search.
//   - Whole-chat teammate agents match turns with address, turn number, and owner_guidance.
//   - Summaries-only teammate agents match ONLY asked/reply (never tool outputs), omit address/turn,
//     carry owner_guidance, and trigger the mandatory top-level privacy_notice.
//   - Private teammate agents are never read (counted only in visibility.private_agents).
//   - Only-me teammate agents are never read, listed in live, or counted in visibility.
//   - Digest sections match person + query cleanly.
//   - Browse mode skips pre-digest turns when a digest exists and enforces the 16 KB response budget.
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
		if rel == "team/digests/2026-12-03.md" {
			return "# Team summary · 2026-12-03\n\n## Highlights\n- Billing webhook retries shipped by asha [PR #410](https://example.com/pr/410)\n- Search indexing tuned by ravi\n\n## asha\n- **Done:** Updated billing invoice retry backoff [PR #410](https://example.com/pr/410)\n\n## ravi\n- **Done:** Checked billing alerts\n", true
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

	// 4. Person-scoped search matches Asha's digest without Ravi's hits, and omits PrivacyNotice.
	ashaReply, err := api.crewTeamSearchFor(context.Background(), team, people, reachRows, live, "owner", "asha", "billing", false, "7d", "")
	if err != nil {
		t.Fatalf("person-scoped search failed: %v", err)
	}
	if ashaReply.PrivacyNotice != "" {
		t.Fatalf("unexpected privacy_notice when no summaries_only hit returned: %q", ashaReply.PrivacyNotice)
	}
	if len(ashaReply.Digests) == 0 {
		t.Fatalf("expected digest hits for asha+billing, got digests=%+v", ashaReply.Digests)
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
//   - Unauthenticated callers and single-Crew scoped tokens (AllCrews=false) are refused with 403.
//   - Non-member Teams are strictly excluded (never listed in active_teams or quiet_teams, not counted in teams_checked).
//   - Browse mode separates active Teams from quiet Teams (old digests outside 24h do not mark a quiet Team active),
//     while query mode searches digests across all admitted Teams.
//   - Summaries-only hits trigger top-level privacy_notice and strip turn/address/tools; Private chats stay unread;
//     teammate Only-me agents stay invisible.
//   - Budget enforcement trims fairly across Teams to stay within crewTeamSearchAllMaxBytes.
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

	oldAt := now.Add(-72 * time.Hour)
	oldDate := oldAt.UTC().Format("2006-01-02")
	crewTeamSearchDigestListFn = func(p string) []crewTeamDigestEntry {
		if p == projBeta || p == projGamma {
			return []crewTeamDigestEntry{{Date: oldDate, Path: "team/digests/" + oldDate + ".md", ModifiedAt: oldAt.Format(time.RFC3339)}}
		}
		return nil
	}
	crewTeamSearchFileFn = func(p, rel string) (string, bool) {
		if p == projBeta && rel == "team/digests/"+oldDate+".md" {
			return "# Team summary · " + oldDate + "\n\n## Highlights\n- Database migration checklist updated by asha\n", true
		}
		if p == projGamma && rel == "team/digests/"+oldDate+".md" {
			return "# Team summary · " + oldDate + "\n\n## Highlights\n- Secret gamma migration (must never leak)\n", true
		}
		return "", false
	}

	recentAt := now.Add(-1 * time.Hour)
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

	// 4. Query mode (query=migration): matches Beta's digest so Beta becomes active, Gamma still excluded.
	qRec := doReq("/api/crew-teams/all/search?query=migration&since=7d", managerClaims)
	if qRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for query search, got %d: %s", qRec.Code, qRec.Body.String())
	}
	var qReply crewTeamSearchAllReply
	if err := json.Unmarshal(qRec.Body.Bytes(), &qReply); err != nil {
		t.Fatalf("unmarshal query reply: %v", err)
	}
	if len(qReply.ActiveTeams) != 1 || qReply.ActiveTeams[0].ProjectID != projBeta || len(qReply.ActiveTeams[0].Digests) == 0 {
		t.Fatalf("expected Beta Team digest hit in query mode, got %+v", qReply)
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

// Regression test for #6035 (bug 1): server/online-project chats searched via
// loadServerHistoryForTeamSearch must carry real turn timestamps (from persisted ui_events,
// falling back to updated_at/created_at) so default Team search/browse time windows return hits,
// and must populate the cloud handback binding so owner read notes are recorded in returned-answers.json.
func TestCrewTeamSearchServerChatTimestampsAndReadAudit(t *testing.T) {
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	env := newTriggerLinkEnv(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"creator","products":["work"]},
		{"id":"u-asha","username":"asha","role":"creator","products":["work"]}
	]}`)

	const (
		project   = "alpha"
		uiAgentID = "team-agent-11111111-1111-4111-8111-111111111111"
		fbAgentID = "team-agent-22222222-2222-4222-8222-222222222222"
	)
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	prevNow := crewTeamSearchNowFn
	crewTeamSearchNowFn = func() time.Time { return now }
	t.Cleanup(func() { crewTeamSearchNowFn = prevNow })

	root := crewProjectRootByID(project)
	oldAt := now.Add(-36 * time.Hour)
	recentAt := now.Add(-1 * time.Hour)
	fallbackUpdatedAt := now.Add(-30 * time.Minute)
	fallbackCreatedAt := now.Add(-48 * time.Hour)

	recUI := ProductConversationRecord{
		ProfileID:       crewProfileID,
		ConversationKey: project + ":side:srv-ui",
		ConversationID:  "conversation-srv-ui",
		SessionID:       "sess-srv-ui",
		WorkspacePath:   root,
		CreatedAt:       oldAt.Format(time.RFC3339),
		UpdatedAt:       recentAt.Format(time.RFC3339),
	}
	recFallback := ProductConversationRecord{
		ProfileID:       crewProfileID,
		ConversationKey: project + ":side:srv-fallback",
		ConversationID:  "conversation-srv-fallback",
		SessionID:       "sess-srv-fallback",
		WorkspacePath:   root,
		CreatedAt:       fallbackCreatedAt.Format(time.RFC3339),
		UpdatedAt:       fallbackUpdatedAt.Format(time.RFC3339),
	}
	store := defaultProductConversationRegistryStore()
	if err := store.writeDocument(ctx, productConversationRegistryPath("owner"), productConversationRegistryDocument{
		Entries: map[string]ProductConversationRecord{
			productConversationRegistryEntryKey(crewProfileID, recUI.ConversationKey):       recUI,
			productConversationRegistryEntryKey(crewProfileID, recFallback.ConversationKey): recFallback,
		},
		Agents: map[string]ProductAgentIdentity{
			productConversationRegistryEntryKey(crewProfileID, recUI.ConversationKey):       {Name: "Server UI Agent"},
			productConversationRegistryEntryKey(crewProfileID, recFallback.ConversationKey): {Name: "Server Fallback Agent"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	uiHistory := []llmtypes.MessageContent{
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "old checkout timeout bug"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "Logged old checkout timeout"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "fix checkout retry bug"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "Shipped checkout retry fix"),
	}
	uiRaw, err := json.Marshal(map[string]any{
		"user_id":              "owner",
		"session_id":           recUI.SessionID,
		"created_at":           recUI.CreatedAt,
		"updated_at":           recUI.UpdatedAt,
		"conversation_history": uiHistory,
		"ui_events": []map[string]any{
			{"type": "user_message", "timestamp": oldAt.Format(time.RFC3339)},
			{"type": "user_message", "timestamp": recentAt.Format(time.RFC3339)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	uiPath, ok := workProjectChatHistoryConversationPath("owner", root, recUI.SessionID, recentAt)
	if !ok {
		t.Fatal("missing persisted path for ui server chat")
	}
	if err := writeRawFileToWorkspace(ctx, uiPath, string(uiRaw)); err != nil {
		t.Fatal(err)
	}

	fbHistory := []llmtypes.MessageContent{
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "initial checkout schema"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "Created checkout schema"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "verify checkout webhook"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "Verified checkout webhook"),
	}
	fbRaw, err := json.Marshal(map[string]any{
		"user_id":              "owner",
		"session_id":           recFallback.SessionID,
		"created_at":           recFallback.CreatedAt,
		"updated_at":           recFallback.UpdatedAt,
		"conversation_history": fbHistory,
	})
	if err != nil {
		t.Fatal(err)
	}
	fbPath, ok := workProjectChatHistoryConversationPath("owner", root, recFallback.SessionID, fallbackUpdatedAt)
	if !ok {
		t.Fatal("missing persisted path for fallback server chat")
	}
	if err := writeRawFileToWorkspace(ctx, fbPath, string(fbRaw)); err != nil {
		t.Fatal(err)
	}

	team := crewTeam{
		On:        true,
		ProjectID: project,
		Name:      "Alpha Team",
		OwnerID:   "owner",
		People:    []crewTeamPerson{{UserID: "u-asha"}},
		Agents: map[string]crewTeamRegisteredAgent{
			uiAgentID: {
				ID: uiAgentID, OwnerID: "owner", Name: "Server UI Agent", ChatKey: recUI.ConversationKey, InTeam: true,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareLive},
			},
			fbAgentID: {
				ID: fbAgentID, OwnerID: "owner", Name: "Server Fallback Agent", ChatKey: recFallback.ConversationKey, InTeam: true,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareLive},
			},
		},
	}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}

	people := []crewTeamAgentsPerson{{
		UserID: "owner", Name: "owner", MacOn: true,
		Agents: []crewTeamAgent{
			{ID: uiAgentID, Name: "Server UI Agent", InTeam: true, Place: "server", Address: crewTeamAgentAddress(project, uiAgentID)},
			{ID: fbAgentID, Name: "Server Fallback Agent", InTeam: true, Place: "server", Address: crewTeamAgentAddress(project, fbAgentID)},
		},
	}}
	reachRows := []crewTeamReachableAgent{
		{Kind: "agent", ID: uiAgentID, Name: "Server UI Agent", Person: "owner", ChatShare: crewChatShareLive, ChatReadable: true, Online: true, Address: crewTeamAgentAddress(project, uiAgentID)},
		{Kind: "agent", ID: fbAgentID, Name: "Server Fallback Agent", Person: "owner", ChatShare: crewChatShareLive, ChatReadable: true, Online: true, Address: crewTeamAgentAddress(project, fbAgentID)},
	}
	live := crewTeamLiveView{ProjectID: project, Name: team.Name}

	// Default 24h query search as teammate u-asha: both server chats must match their recent turns,
	// while the 36h-old turn on srv-ui is excluded by since=24h.
	reply, err := env.api.crewTeamSearchFor(ctx, team, people, reachRows, live, "u-asha", "", "checkout", false, "24h", "")
	if err != nil {
		t.Fatalf("server chat search failed: %v", err)
	}
	var sawUI, sawFallback bool
	for _, hit := range reply.Chats {
		if strings.Contains(hit.Asked, "old checkout timeout") {
			t.Fatalf("expected 36h-old turn filtered out by since=24h, got %+v", hit)
		}
		switch hit.AgentName {
		case "Server UI Agent":
			sawUI = true
			if hit.At != recentAt.Format(time.RFC3339) {
				t.Fatalf("expected ui_events turn timestamp %s, got %q", recentAt.Format(time.RFC3339), hit.At)
			}
		case "Server Fallback Agent":
			sawFallback = true
			if hit.At != fallbackUpdatedAt.Format(time.RFC3339) {
				t.Fatalf("expected updated_at fallback timestamp %s, got %q", fallbackUpdatedAt.Format(time.RFC3339), hit.At)
			}
		}
	}
	if !sawUI || !sawFallback {
		t.Fatalf("expected hits from both server chats under since=24h, got %+v", reply.Chats)
	}

	// Regression (#6511): server-fallback chats have no background warmer and must not be
	// dropped or reported as WarmingAgents when the 600ms synced-chat loadDeadline expires.
	expiredReply, err := env.api.crewTeamSearchForWithOptions(ctx, team, people, reachRows, live, "u-asha", "", "checkout", false, "24h", "", "", time.Now().Add(-time.Second))
	if err != nil {
		t.Fatalf("server chat search with expired cold-wait deadline failed: %v", err)
	}
	if len(expiredReply.Chats) < 2 || expiredReply.Visibility.WarmingAgents != 0 || expiredReply.Truncated {
		t.Fatalf("expected both server chats with warming=0 truncated=false past synced cold-wait deadline, got chats=%d warming=%d truncated=%t (%+v)",
			len(expiredReply.Chats), expiredReply.Visibility.WarmingAgents, expiredReply.Truncated, expiredReply.Chats)
	}

	// Default 24h browse mode must also return recent server chat turns.
	browseReply, err := env.api.crewTeamSearchFor(ctx, team, people, reachRows, live, "u-asha", "", "", false, "", "")
	if err != nil {
		t.Fatalf("server chat browse failed: %v", err)
	}
	if len(browseReply.Chats) < 2 {
		t.Fatalf("expected recent server chat turns in browse mode, got %+v", browseReply.Chats)
	}

	// Owner read audit must be recorded in returned-answers.json under the exact cloud handback binding.
	dir, err := crewOfflineDirectory(project, uiAgentID)
	if err != nil {
		t.Fatalf("crewOfflineDirectory failed: %v", err)
	}
	binding := crewOfflineBinding{Provider: "agentworks", Session: recUI.SessionID, Attachment: recUI.ConversationID}
	returns, err := readCrewOfflineReturns(dir, binding)
	if err != nil {
		t.Fatalf("readCrewOfflineReturns failed: %v", err)
	}
	if len(returns.Pending) == 0 {
		t.Fatalf("expected owner read audit record for server chat search, got none")
	}
	if returns.Pending[0].Asker != "u-asha" || returns.Pending[0].Question != "searched team chats" {
		t.Fatalf("unexpected read audit record: %+v", returns.Pending[0])
	}
}

// Regression test for #6035 (bug 2): offline-copy sync refresh must skip cold unsearched chats,
// refresh already-warm entries without extending `used` (preserving #3577 idle eviction),
// and discard a background rebuild if the cache entry was evicted while building.
func TestCrewTeamSearchWarmRefreshSkipsColdAndPreservesIdleUsed(t *testing.T) {
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	env := newTriggerLinkEnv(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	const project = "alpha"
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})
	root := crewProjectRootByID(project)
	record := ProductConversationRecord{
		ProfileID:       crewProfileID,
		ConversationKey: project + ":chat:warm-check",
		ConversationID:  "conversation-warm-check",
		SessionID:       "sess-warm-check",
		WorkspacePath:   root,
	}
	store := defaultProductConversationRegistryStore()
	if err := store.writeDocument(ctx, productConversationRegistryPath("owner"), productConversationRegistryDocument{
		Entries: map[string]ProductConversationRecord{
			productConversationRegistryEntryKey(crewProfileID, record.ConversationKey): record,
		},
		Agents: map[string]ProductAgentIdentity{
			productConversationRegistryEntryKey(crewProfileID, record.ConversationKey): {Name: "Warm Check"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	team, err := readCrewTeamOrNew(project, "owner")
	if err != nil {
		t.Fatal(err)
	}
	inTeam := true
	if err := assignCrewTeamAgentIDs(team, []crewTeamAgentsPerson{{
		UserID: "owner",
		Agents: []crewTeamAgent{{Tab: crewAgentKeyTab(record.ConversationKey), ChatKey: record.ConversationKey, Name: "Warm Check", Place: "server", initialInTeam: &inTeam}},
	}}); err != nil {
		t.Fatal(err)
	}
	team, err = readCrewTeam(project)
	if err != nil {
		t.Fatal(err)
	}
	team.On = true
	source, found := team.registeredAgent("owner", record.ConversationKey)
	if !found {
		t.Fatal("missing registered agent")
	}
	source.InTeam = true
	team.Agents[source.ID] = source
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}

	key := team.ProjectID + "\x00" + source.ID
	crewTeamChatLineCache.Delete(key)
	t.Cleanup(func() { crewTeamChatLineCache.Delete(key) })

	persist := func(history []llmtypes.MessageContent) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"user_id":              "owner",
			"session_id":           record.SessionID,
			"conversation_history": history,
		})
		if err != nil {
			t.Fatal(err)
		}
		path, ok := workProjectChatHistoryConversationPath("owner", root, record.SessionID, time.Now())
		if !ok {
			t.Fatal("missing source history path")
		}
		if err := writeRawFileToWorkspace(ctx, path, string(raw)); err != nil {
			t.Fatal(err)
		}
		if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err != nil {
			t.Fatalf("syncCrewOfflineServerTurn failed: %v", err)
		}
	}

	// 1. Sync rev 1 while chat is cold: crewTeamSearchRefreshIfWarm must NOT populate the cache.
	persist([]llmtypes.MessageContent{
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "first question"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "first answer"),
	})
	crewTeamSearchRefreshIfWarm(team, source)
	if _, loaded := crewTeamChatLineCache.Load(key); loaded {
		t.Fatal("cold unsearched chat must not be warmed by crewTeamSearchRefreshIfWarm")
	}

	// 2. Warm the chat at rev 1 with an older `used` timestamp, advance disk to rev 2, and refresh.
	//    The entry must update to rev 2 while keeping `used == oldUsed`, so idle eviction still drops it.
	dir, err := crewOfflineDirectory(team.ProjectID, source.ID)
	if err != nil {
		t.Fatal(err)
	}
	binding, ok := crewOfflineRowBinding(team, source)
	if !ok {
		t.Fatal("expected valid offline row binding")
	}
	h1, err := readCrewOfflineHistory(dir, binding)
	if err != nil || h1.Revision != 1 {
		t.Fatalf("expected rev 1 history, got rev=%d err=%v", h1.Revision, err)
	}
	oldUsed := time.Now().Add(-5 * time.Minute)
	if _, err := buildCrewTeamChatLines(dir, binding, h1, key, oldUsed, false); err != nil {
		t.Fatal(err)
	}

	persist([]llmtypes.MessageContent{
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "first question"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "first answer"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "second question"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "second answer"),
	})
	crewTeamSearchRefreshIfWarm(team, source)

	deadline := time.Now().Add(3 * time.Second)
	var updated crewTeamChatLines
	for time.Now().Before(deadline) {
		if v, ok := crewTeamChatLineCache.Load(key); ok {
			c := v.(crewTeamChatLines)
			if c.revision >= 2 {
				updated = c
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if updated.revision < 2 {
		t.Fatalf("expected warm cache entry to refresh to rev >= 2, got rev=%d", updated.revision)
	}
	if !updated.used.Equal(oldUsed) {
		t.Fatalf("expected background refresh to preserve used=%v, got %v", oldUsed, updated.used)
	}
	sweepCrewTeamChatCache(oldUsed.Add(crewTeamChatCacheIdle + time.Second))
	if _, stillPresent := crewTeamChatLineCache.Load(key); stillPresent {
		t.Fatal("expected idle cache entry to be evicted after crewTeamChatCacheIdle")
	}

	// 3. Evicted while rebuilding: buildCrewTeamChatLines(..., preserveUsed=true) must NOT re-insert.
	h2, err := readCrewOfflineHistory(dir, binding)
	if err != nil || h2.Revision < 2 {
		t.Fatalf("expected rev >= 2 history, got rev=%d err=%v", h2.Revision, err)
	}
	if _, err := buildCrewTeamChatLines(dir, binding, h2, key, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	if _, rePopulated := crewTeamChatLineCache.Load(key); rePopulated {
		t.Fatal("buildCrewTeamChatLines(preserveUsed=true) must not re-insert an evicted cache entry")
	}
}

// #7215: "today" must resolve to the start of the caller's local calendar day (DST-aware),
// never rolling -24h, so turns from late yesterday are excluded even when <24h old.
func TestCrewTeamSearchTodayUsesCallerTimezoneDST(t *testing.T) {
	// 2026-03-08 is US DST spring-forward in America/New_York (02:00 EST -> 03:00 EDT).
	// Local time: 2026-03-08 10:00:00 EDT = 2026-03-08T14:00:00Z.
	// Local midnight start of day: 2026-03-08 00:00:00 EST = 2026-03-08T05:00:00Z (9h earlier, NOT 24h).
	now := time.Date(2026, 3, 8, 14, 0, 0, 0, time.UTC)
	params, err := parseCrewTeamSearchParamsInTZ("", "refund", false, "today", "", "America/New_York", now)
	if err != nil {
		t.Fatalf("parseCrewTeamSearchParamsInTZ failed: %v", err)
	}
	wantStart := time.Date(2026, 3, 8, 5, 0, 0, 0, time.UTC)
	if !params.Window.since.Equal(wantStart) {
		t.Fatalf("America/New_York DST today start=%s want %s", params.Window.since.Format(time.RFC3339), wantStart.Format(time.RFC3339))
	}
	if params.Timezone != "America/New_York" {
		t.Fatalf("timezone=%q want America/New_York", params.Timezone)
	}

	// Asia/Kolkata (+05:30): 2026-12-12 09:30 IST = 2026-12-12T04:00:00Z;
	// local midnight is 2026-12-11T18:30:00Z. A turn at 2026-12-11T18:00:00Z (10h ago) is yesterday.
	nowIST := time.Date(2026, 12, 12, 4, 0, 0, 0, time.UTC)
	istParams, err := parseCrewTeamSearchParamsInTZ("", "", false, "today", "", "Asia/Kolkata", nowIST)
	if err != nil {
		t.Fatalf("Asia/Kolkata today failed: %v", err)
	}
	wantIST := time.Date(2026, 12, 11, 18, 30, 0, 0, time.UTC)
	if !istParams.Window.since.Equal(wantIST) {
		t.Fatalf("Asia/Kolkata today start=%s want %s", istParams.Window.since.Format(time.RFC3339), wantIST.Format(time.RFC3339))
	}

	if _, err := parseCrewTeamSearchParamsInTZ("", "", false, "today", "", "Invalid/Zone", nowIST); err == nil {
		t.Fatal("invalid timezone must be rejected")
	}
}

// #7215: Team search distinguishes checked_at from latest_evidence_at, tags evidence_mode="saved",
// reports partial/stale/offline coverage accurately, and never adds private source names/counts beyond visibility.
func TestCrewTeamSearchFreshnessAndCoverageContract(t *testing.T) {
	checked := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	evidence := time.Date(2026, 12, 12, 8, 15, 0, 0, time.UTC)
	reply := crewTeamSearchReply{
		ProjectID:    "proj-1",
		TeamName:     "Core",
		GeneratedAt:  checked.Format(time.RFC3339),
		CheckedAt:    checked.Format(time.RFC3339),
		EvidenceMode: "saved",
		WindowStart:  time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
		WindowEnd:    checked.Format(time.RFC3339),
		WindowTZ:     "UTC",
		Mode:         "search",
		Since:        "today",
		Visibility:   crewTeamSearchVisibility{WholeChatAgents: 1, PrivateAgents: 1, PrivateAgentNames: []string{"secret-box"}},
	}
	live := []crewTeamSearchLiveAgent{{Person: "Riya", AgentName: "Checkout", Online: false, ChatShare: "whole_chat"}}
	chats := []crewTeamSearchChatHit{{Person: "Riya", AgentName: "Checkout", ChatShare: "whole_chat", At: evidence.Format(time.RFC3339), Snippet: "retries disabled"}}
	crewTeamSearchFinalizeReply(&reply, live, chats, 1)

	if reply.EvidenceMode != "saved" {
		t.Fatalf("evidence_mode=%q want saved", reply.EvidenceMode)
	}
	if reply.CheckedAt == reply.LatestEvidenceAt || reply.LatestEvidenceAt != evidence.Format(time.RFC3339) {
		t.Fatalf("checked_at=%q latest_evidence_at=%q want distinct %q", reply.CheckedAt, reply.LatestEvidenceAt, evidence.Format(time.RFC3339))
	}
	if reply.Coverage == nil || !reply.Coverage.Partial || reply.Coverage.OfflineAgents != 1 || len(reply.Coverage.SourcesChecked) == 0 {
		t.Fatalf("unexpected coverage: %+v", reply.Coverage)
	}
	if strings.Contains(reply.Coverage.FreshnessNote, "secret-box") {
		t.Fatalf("coverage note leaked private agent name: %q", reply.Coverage.FreshnessNote)
	}

	// Empty today with an old digest (previous day) and a newer live status (or post-until status):
	// latest_evidence_at must stay empty (status is separate from dated work evidence, and both bounds are enforced).
	empty := crewTeamSearchReply{
		ProjectID:    "proj-1",
		TeamName:     "Core",
		GeneratedAt:  checked.Format(time.RFC3339),
		CheckedAt:    checked.Format(time.RFC3339),
		EvidenceMode: "saved",
		WindowStart:  time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
		WindowEnd:    checked.Format(time.RFC3339),
		WindowTZ:     "UTC",
		Mode:         "search",
		Since:        "today",
		Digests:      []crewTeamSearchDocHit{{Source: "team/digests/2026-12-11.md", Date: "2026-12-11", Text: "yesterday summary"}},
	}
	newerStatus := []crewTeamSearchLiveAgent{{Person: "Riya", AgentName: "Checkout", Online: true, ChatShare: "whole_chat", LastActiveAt: checked.Add(5 * time.Minute).Format(time.RFC3339)}}
	crewTeamSearchFinalizeReply(&empty, newerStatus, nil, 0)
	if empty.LatestEvidenceAt != "" {
		t.Fatalf("empty today with old digest + newer status must have empty latest_evidence_at, got %q", empty.LatestEvidenceAt)
	}
	if empty.Coverage == nil || !strings.Contains(empty.Coverage.FreshnessNote, "No saved work evidence found") {
		t.Fatalf("empty search missing freshness warning: %+v", empty.Coverage)
	}

	// Date-only digest inside the window keeps "YYYY-MM-DD" without inventing UTC midnight.
	todayDigest := crewTeamSearchReply{
		ProjectID:    "proj-1",
		TeamName:     "Core",
		GeneratedAt:  checked.Format(time.RFC3339),
		CheckedAt:    checked.Format(time.RFC3339),
		EvidenceMode: "saved",
		WindowStart:  time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
		WindowEnd:    checked.Format(time.RFC3339),
		WindowTZ:     "UTC",
		Mode:         "search",
		Since:        "today",
		Digests:      []crewTeamSearchDocHit{{Source: "team/digests/2026-12-12.md", Date: "2026-12-12", Text: "today summary"}},
	}
	crewTeamSearchFinalizeReply(&todayDigest, nil, nil, 0)
	if todayDigest.LatestEvidenceAt != "2026-12-12" {
		t.Fatalf("date-only digest must not invent midnight, got %q", todayDigest.LatestEvidenceAt)
	}

	// Final budget truncation must flip Coverage.Partial to true.
	bigReply := crewTeamSearchReply{
		ProjectID:    "proj-1",
		TeamName:     "Core",
		GeneratedAt:  checked.Format(time.RFC3339),
		CheckedAt:    checked.Format(time.RFC3339),
		EvidenceMode: "saved",
		WindowStart:  time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
		WindowEnd:    checked.Format(time.RFC3339),
		WindowTZ:     "UTC",
		Mode:         "search",
		Since:        "today",
	}
	bigChats := []crewTeamSearchChatHit{
		{Person: "Riya", AgentName: "Checkout", ChatShare: "whole_chat", At: evidence.Format(time.RFC3339), Snippet: strings.Repeat("a", 500)},
		{Person: "Riya", AgentName: "Checkout", ChatShare: "whole_chat", At: evidence.Add(-time.Minute).Format(time.RFC3339), Snippet: strings.Repeat("b", 500)},
	}
	crewTeamSearchFinalizeReply(&bigReply, nil, bigChats, 2)
	if bigReply.Coverage.Partial {
		t.Fatalf("pre-budget reply should not be partial yet: %+v", bigReply.Coverage)
	}
	_ = crewTeamSearchEnforceBudget(&bigReply, 900)
	if !bigReply.Truncated || !bigReply.Coverage.Partial {
		t.Fatalf("final budget truncation must preserve partial coverage: truncated=%t coverage=%+v", bigReply.Truncated, bigReply.Coverage)
	}
}

// #7215: project=all preserves partial coverage (unsynced/warming/offline) from quiet teams.
func TestCrewTeamSearchAllPreservesQuietTeamPartialCoverage(t *testing.T) {
	origNow := crewTeamSearchNowFn
	origLines := crewTeamSearchChatLinesFn
	origDigests := crewTeamSearchDigestListFn
	t.Cleanup(func() {
		crewTeamSearchNowFn = origNow
		crewTeamSearchChatLinesFn = origLines
		crewTeamSearchDigestListFn = origDigests
	})
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	crewTeamSearchNowFn = func() time.Time { return now }
	crewTeamSearchDigestListFn = func(string) []crewTeamDigestEntry { return nil }
	crewTeamSearchChatLinesFn = func(crewTeam, crewTeamRegisteredAgent) (crewTeamChatLines, error) {
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}

	quietTeam := crewTeam{
		ProjectID: "proj-quiet",
		Name:      "Quiet Team",
		On:        true,
		OwnerID:   "u-owner",
		Agents: map[string]crewTeamRegisteredAgent{
			"agent-unsynced": {
				ID:      "agent-unsynced",
				OwnerID: "u-riya",
				Name:    "Checkout",
				InTeam:  true,
				Rule:    crewTeamAgentRule{ChatShare: crewChatShareLive},
			},
		},
	}
	admitted := []crewTeamSearchAdmittedTeam{{
		team: quietTeam,
		people: []crewTeamAgentsPerson{{
			UserID: "u-riya",
			Name:   "Riya",
			Agents: []crewTeamAgent{{ID: "agent-unsynced", Name: "Checkout", InTeam: true}},
		}},
		reachRows: []crewTeamReachableAgent{{
			Team:         "proj-quiet",
			TeamName:     "Quiet Team",
			ID:           "agent-unsynced",
			Kind:         "agent",
			Name:         "Checkout",
			PersonID:     "u-riya",
			Person:       "Riya",
			Address:      "agent:riya/agent-unsynced",
			Online:       true,
			ChatReadable: true,
		}},
	}}
	params, err := parseCrewTeamSearchParamsInTZ("", "refund", false, "today", "", "UTC", now)
	if err != nil {
		t.Fatal(err)
	}
	reply := crewTeamSearchAllReply{
		ProjectID:   crewTeamSearchAllProjectID,
		WindowStart: params.Window.since.UTC().Format(time.RFC3339),
		WindowEnd:   now.UTC().Format(time.RFC3339),
		WindowTZ:    "UTC",
	}
	totals := (&StreamingAPI{}).crewTeamSearchCollectAllTeams(t.Context(), &UserClaims{UserID: "u-owner"}, admitted, params, now.Add(time.Second), &reply)
	if len(reply.QuietTeams) != 1 || reply.QuietTeams[0] != "Quiet Team" {
		t.Fatalf("expected Quiet Team in QuietTeams, got %+v", reply.QuietTeams)
	}
	if totals.unsynced != 1 {
		t.Fatalf("expected quiet team unsynced count=1, got %+v", totals)
	}
	cov := crewTeamSearchBuildCoverage(crewTeamSearchVisibility{UnsyncedAgents: totals.unsynced}, totals.offline, false, reply.Truncated)
	if !cov.Partial {
		t.Fatalf("quiet unsynced team must mark project=all coverage partial: %+v", cov)
	}
}
