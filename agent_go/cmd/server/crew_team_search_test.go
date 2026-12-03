package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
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
