package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
)

// Protects #5143 third chat level (Summaries only) and Daily team digest job:
// - Summaries only: refused on teammate history read, fork, and Catch me up; STILL copied to server (crewOfflineAppWanted=true)
// - Private: no server copy (crewOfflineAppWanted=false) and skipped by Daily team digest
// - Only me: excluded from Daily team digest
// - Daily team digest reads ONLY new turns since last_run_at across Whole chat + Summaries only, carries owner_guidance,
//   spends zero turns when nothing is new, prefers online project runner, and advances last_run_at on completion.
func TestTeamDigestSummariesOnlyBoundaryAndRun(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"creator","products":["work"]},
		{"id":"u-ravi","username":"ravi","role":"creator","products":["work"]},
		{"id":"u-asha","username":"asha","role":"creator","products":["work"]},
		{"id":"u-dev","username":"dev","role":"creator","products":["work"]}
	]}`)
	const project = "proj-digest-test"
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: project, OwnerID: "owner", ProjectID: project}); err != nil {
		t.Fatal(err)
	}

	// 1. Always-shared paths include team/DECISIONS.md and team/digests/<date>.md, never root MEMORY.md.
	if !crewTeamSetupPath("team/DECISIONS.md") || !crewTeamSetupPath("team/digests/2026-12-01.md") {
		t.Fatal("team/DECISIONS.md and team/digests/*.md must be always-shared Team paths")
	}
	if crewTeamSetupPath("MEMORY.md") {
		t.Fatal("personal root MEMORY.md must never be always-shared")
	}

	// 2. Chat level mapping and synced-copy admission: Whole chat + Summaries only sync; Private does not.
	if mapped, ok := crewChatShareFromLevel("summaries"); !ok || mapped != crewChatShareSummaries {
		t.Fatalf("expected summaries -> %q, got %q ok=%v", crewChatShareSummaries, mapped, ok)
	}
	if crewChatShareReadable(crewChatShareSummaries) {
		t.Fatal("Summaries only must NOT be readable by teammates")
	}
	if !crewChatShareDigestible(crewChatShareSummaries) || crewChatShareDigestible(crewChatShareAgent) {
		t.Fatal("Summaries only must be digestible; Private must NOT be digestible")
	}

	now := time.Now().UTC()
	recentTurnAt := now.Add(-15 * time.Minute)
	oldTurnAt := now.Add(-36 * time.Hour)

	team := crewTeam{
		On:        true,
		ProjectID: project,
		Name:      "Core Team",
		OwnerID:   "owner",
		People: []crewTeamPerson{
			{UserID: "u-ravi"},
			{UserID: "u-asha"},
			{UserID: "u-dev"},
		},
		Agents: map[string]crewTeamRegisteredAgent{
			"own-helper":    {ID: "own-helper", OwnerID: "owner", ChatKey: project + ":side:helper", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive}},
			"asha-whole":    {ID: "asha-whole", OwnerID: "u-asha", ChatKey: project + ":side:whole", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive, WhenOthersAsk: "Keep summaries concise."}},
			"ravi-summary":  {ID: "ravi-summary", OwnerID: "u-ravi", ChatKey: project + ":side:sum", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareSummaries, WhenOthersAsk: "Never mention internal draft codes."}},
			"dev-private":   {ID: "dev-private", OwnerID: "u-dev", ChatKey: project + ":side:priv", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareAgent}},
			"asha-only-me":  {ID: "asha-only-me", OwnerID: "u-asha", ChatKey: project + ":side:mine", InTeam: false, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive}},
		},
	}

	// Verify crewOfflineAppWanted: Whole chat & Summaries only = true; Private & Only-me = false.
	if wanted, err := crewOfflineAppWanted(team, team.Agents["ravi-summary"]); err != nil || !wanted {
		t.Fatalf("Summaries only must stay synced for the digest job, got wanted=%v err=%v", wanted, err)
	}
	if wanted, err := crewOfflineAppWanted(team, team.Agents["dev-private"]); err != nil || wanted {
		t.Fatalf("Private must NEVER be synced to server, got wanted=%v err=%v", wanted, err)
	}
	if wanted, err := crewOfflineAppWanted(team, team.Agents["asha-only-me"]); err != nil || wanted {
		t.Fatalf("Only-me must NEVER be synced to server, got wanted=%v err=%v", wanted, err)
	}

	// Verify Fork refuses Summaries only.
	if err := crewAgentSelfForkAdmit(team, "owner", team.Agents["ravi-summary"]); err == nil || !strings.Contains(strings.ToLower(err.Error()), "summaries only") {
		t.Fatalf("expected Summaries only fork refusal, got %v", err)
	}

	// Verify Share card options show 3 levels and warn when no online project exists.
	optsNoOnline := crewShareChatOptions(true, false)
	if len(optsNoOnline) != 3 || optsNoOnline[1].Value != "summaries" || !strings.Contains(optsNoOnline[1].Line, "owner's agent") {
		t.Fatalf("expected 3 Share options with owner-Mac warning, got %+v", optsNoOnline)
	}
	optsWithOnline := crewShareChatOptions(true, true)
	if strings.Contains(optsWithOnline[1].Line, "owner's agent") {
		t.Fatalf("expected no owner-Mac warning when online project exists, got %q", optsWithOnline[1].Line)
	}

	// 3. Test digest turn collection and end-to-end server run.
	people := []crewTeamAgentsPerson{
		{
			UserID: "owner", Name: "Owner", Owner: true, MacOn: true,
			Agents: []crewTeamAgent{
				{ID: "own-helper", Name: "Owner Helper", Tab: "helper", ChatKey: project + ":side:helper", Place: "mac", InTeam: true, Address: "agent:owner/helper"},
			},
		},
		{
			UserID: "u-asha", Name: "Asha", MacOn: true,
			Agents: []crewTeamAgent{
				{ID: "asha-whole", Name: "Reviewer", Tab: "whole", ChatKey: project + ":side:whole", Place: "mac", InTeam: true, Address: "agent:asha/whole", lastWorkedAt: recentTurnAt},
				{ID: "asha-only-me", Name: "Personal Draft", Tab: "mine", ChatKey: project + ":side:mine", Place: "mac", InTeam: false, lastWorkedAt: recentTurnAt},
			},
		},
		{
			UserID: "u-ravi", Name: "Ravi", MacOn: true,
			Agents: []crewTeamAgent{
				{ID: "ravi-summary", Name: "Builder", Tab: "sum", ChatKey: project + ":side:sum", Place: "mac", InTeam: true, Address: "agent:ravi/sum", lastWorkedAt: recentTurnAt},
			},
		},
		{
			UserID: "u-dev", Name: "Dev", MacOn: true,
			Agents: []crewTeamAgent{
				{ID: "dev-private", Name: "QA Private", Tab: "priv", ChatKey: project + ":side:priv", Place: "mac", InTeam: true, Address: "agent:dev/priv", lastWorkedAt: recentTurnAt},
			},
		},
	}

	origSynced := crewTeamDigestSyncedChatFn
	origMail := crewTeamCatchUpMailFn
	t.Cleanup(func() {
		crewTeamDigestSyncedChatFn = origSynced
		crewTeamCatchUpMailFn = origMail
	})

	crewTeamDigestSyncedChatFn = func(tm crewTeam, a crewTeamRegisteredAgent) (crewTeamChatLines, error) {
		switch a.ID {
		case "asha-whole":
			return crewTeamChatLines{turns: []crewTeamChatTurn{
				{at: oldTurnAt, asked: "OLD_TURN_OUTSIDE_WINDOW", reply: "Old reply"},
				{at: recentTurnAt, asked: "Ship pair polish", reply: "Merged PR #509"},
			}}, nil
		case "ravi-summary":
			return crewTeamChatLines{turns: []crewTeamChatTurn{
				{at: recentTurnAt, asked: "Speed up project switch", reply: "Landed PR #505"},
			}}, nil
		case "dev-private":
			t.Fatalf("digest MUST NEVER read Private agent dev-private")
		case "asha-only-me":
			t.Fatalf("digest MUST NEVER read Only-me agent asha-only-me")
		}
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}

	var queuedPrompt string
	var queueCalls atomic.Int32
	crewTeamCatchUpMailFn = func(api *StreamingAPI, ctx context.Context, claims *UserClaims, args map[string]any) (map[string]any, error) {
		switch fmt.Sprint(args["action"]) {
		case "queue":
			queueCalls.Add(1)
			queuedPrompt = fmt.Sprint(args["message"])
			return map[string]any{"inbox_id": "inbox-dg-1", "message_id": "msg-dg-1"}, nil
		case "read":
			return map[string]any{
				"next_cursor": 1,
				"messages":    []map[string]any{{"message": "Digest complete: 3 decisions, 2 facts"}},
			}, nil
		case "stop":
			return map[string]any{"stopped": true}, nil
		}
		return nil, fmt.Errorf("unexpected action")
	}

	api := &StreamingAPI{}
	ownerClaims := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(context.Background(), UserContextKey, ownerClaims)

	ready := api.startCrewTeamDigestRun(ctx, ownerClaims, team, people, false)
	<-ready

	var cfg crewTeamDigestConfig
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cfg = readCrewTeamDigestConfig(project)
		if cfg.LastRunStatus == "done" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if cfg.LastRunStatus != "done" || cfg.LastRunAgents != 2 || cfg.LastRunTurns != 2 || cfg.LastDecisionsAdded != 3 || cfg.LastFactsAdded != 2 {
		t.Fatalf("expected done digest with 2 agents, 2 turns, 3 decisions, 2 facts, got %+v", cfg)
	}
	if !strings.Contains(queuedPrompt, "Ship pair polish") || !strings.Contains(queuedPrompt, "Speed up project switch") {
		t.Fatalf("expected both Whole-chat and Summaries-only new turns in digest prompt")
	}
	if strings.Contains(queuedPrompt, "OLD_TURN_OUTSIDE_WINDOW") {
		t.Fatalf("old turn outside digest window leaked into digest prompt")
	}
	if !strings.Contains(queuedPrompt, "Never mention internal draft codes.") || !strings.Contains(queuedPrompt, "Summaries only") {
		t.Fatalf("expected owner_guidance and Summaries-only guard in digest prompt")
	}

	// Second run immediately after: nothing new -> zero turns spent!
	callsBefore := queueCalls.Load()
	readyNothing := api.startCrewTeamDigestRun(ctx, ownerClaims, team, people, false)
	<-readyNothing
	afterNothing := readCrewTeamDigestConfig(project)
	if afterNothing.LastRunStatus != "nothing_new" || queueCalls.Load() != callsBefore {
		t.Fatalf("expected nothing_new with 0 extra turns, got status=%q calls=%d->%d", afterNothing.LastRunStatus, callsBefore, queueCalls.Load())
	}
}

// Protects #5143 Part 3:
// - Digest-first Catch me up: reads daily digests + team/DECISIONS.md + team/KNOWLEDGE.md first, fetches ONLY post-digest Whole-chat turns,
//   never reads Summaries-only or Private raw chats, and records DigestsRead/TurnsSinceDigest.
// - Ask the team: puts digests + team/DECISIONS.md + team/KNOWLEDGE.md first, lists ONLY Whole-chat
//   addresses (excludes Summaries-only, Private, Only-me), queues viewer's writer, and persists answer.
func TestTeamDigestFirstCatchUpAndAskTeam(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"viewer","username":"viewer","role":"creator","products":["work"]},
		{"id":"u-asha","username":"asha","role":"creator","products":["work"]},
		{"id":"u-ravi","username":"ravi","role":"creator","products":["work"]},
		{"id":"u-dev","username":"dev","role":"creator","products":["work"]}
	]}`)
	const project = "proj-digest-part3-test"
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: project, OwnerID: "viewer", ProjectID: project}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	digestAt := now.Add(-2 * time.Hour).Truncate(time.Second)
	todayStr := now.Format("2006-01-02")

	// Persist digest watermark so Catch me up advances turnSince to digestAt.
	if _, err := updateCrewTeamDigestConfig(project, func(c *crewTeamDigestConfig) {
		c.LastRunAt = digestAt.Format(time.RFC3339)
		c.LastRunDate = todayStr
		c.LastRunStatus = "done"
	}); err != nil {
		t.Fatal(err)
	}

	team := crewTeam{
		On:        true,
		ProjectID: project,
		Name:      "Core Team",
		OwnerID:   "viewer",
		People: []crewTeamPerson{
			{UserID: "u-asha"},
			{UserID: "u-ravi"},
			{UserID: "u-dev"},
		},
		Agents: map[string]crewTeamRegisteredAgent{
			"own-writer":   {ID: "own-writer", OwnerID: "viewer", ChatKey: project + ":side:writer", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive}},
			"asha-whole":   {ID: "asha-whole", OwnerID: "u-asha", ChatKey: project + ":side:whole", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive}},
			"ravi-summary": {ID: "ravi-summary", OwnerID: "u-ravi", ChatKey: project + ":side:sum", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareSummaries}},
			"dev-private":  {ID: "dev-private", OwnerID: "u-dev", ChatKey: project + ":side:priv", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareAgent}},
			"asha-only-me": {ID: "asha-only-me", OwnerID: "u-asha", ChatKey: project + ":side:mine", InTeam: false, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive}},
		},
	}

	people := []crewTeamAgentsPerson{
		{
			UserID: "viewer", Name: "Viewer", Owner: true, MacOn: true,
			Agents: []crewTeamAgent{
				{ID: "own-writer", Name: "My Helper", Tab: "writer", ChatKey: project + ":side:writer", Place: "mac", InTeam: true, Address: "agent:viewer/writer"},
			},
		},
		{
			UserID: "u-asha", Name: "Asha", MacOn: true,
			Agents: []crewTeamAgent{
				{ID: "asha-whole", Name: "Reviewer", Tab: "whole", ChatKey: project + ":side:whole", Place: "mac", InTeam: true, Address: "agent:asha/whole", lastWorkedAt: now.Add(-15 * time.Minute)},
				{ID: "asha-only-me", Name: "Secret Draft", Tab: "mine", ChatKey: project + ":side:mine", Place: "mac", InTeam: false, Address: "agent:asha/onlyme", lastWorkedAt: now.Add(-10 * time.Minute)},
			},
		},
		{
			UserID: "u-ravi", Name: "Ravi", MacOn: true,
			Agents: []crewTeamAgent{
				{ID: "ravi-summary", Name: "Builder", Tab: "sum", ChatKey: project + ":side:sum", Place: "mac", InTeam: true, Address: "agent:ravi/sum", lastWorkedAt: now.Add(-15 * time.Minute)},
			},
		},
		{
			UserID: "u-dev", Name: "Dev", MacOn: true,
			Agents: []crewTeamAgent{
				{ID: "dev-private", Name: "QA Private", Tab: "priv", ChatKey: project + ":side:priv", Place: "mac", InTeam: true, Address: "agent:dev/priv", lastWorkedAt: now.Add(-15 * time.Minute)},
			},
		},
	}

	origDigests := crewTeamCatchUpDigestsFn
	origRead := crewTeamCatchUpReadChatFn
	origMail := crewTeamCatchUpMailFn
	origAskFile := crewTeamAskFileFn
	t.Cleanup(func() {
		crewTeamCatchUpDigestsFn = origDigests
		crewTeamCatchUpReadChatFn = origRead
		crewTeamCatchUpMailFn = origMail
		crewTeamAskFileFn = origAskFile
	})

	crewTeamCatchUpDigestsFn = func(proj string, since time.Time, maxDays int) []committedTeamDigestItem {
		return []committedTeamDigestItem{
			{
				Date:       todayStr,
				Path:       "team/digests/" + todayStr + ".md",
				ModifiedAt: digestAt.Format(time.RFC3339),
				Content:    "## Highlights\n- Pair popover fix shipped [PR #511](https://example.com/pr/511)\n## Ravi (Summaries only)\n- **Done:** Faster project switching [PR #505](https://example.com/pr/505)",
			},
		}
	}
	crewTeamAskFileFn = func(proj, rel string) (string, bool) {
		switch rel {
		case crewTeamDecisionsFile:
			return "# Team Decisions\n\n## Pair is separate from Share\n- 1 Dec · owner · PR #509\n", true
		case crewTeamKnowledgeFile:
			return "# Team Knowledge\n\n- Always rebase PRs onto main.\n", true
		}
		return "", false
	}

	var seenReadSince string
	crewTeamCatchUpReadChatFn = func(ctx context.Context, viewer, target string, args map[string]any) (map[string]any, error) {
		if strings.Contains(target, "ravi") || strings.Contains(target, "dev") || strings.Contains(target, "onlyme") {
			t.Fatalf("Catch me up MUST NEVER read raw turns from Summaries-only/Private/Only-me target %q", target)
		}
		seenReadSince = fmt.Sprint(args["since"])
		return map[string]any{
			"result": []crewTeamChatTurnView{
				{Turn: 1, At: now.Add(-15 * time.Minute).Format(time.RFC3339), From: "asha", Asked: "Polish digest card", Reply: "Ready for review"},
			},
		}, nil
	}

	var lastPrompt string
	crewTeamCatchUpMailFn = func(api *StreamingAPI, ctx context.Context, claims *UserClaims, args map[string]any) (map[string]any, error) {
		switch fmt.Sprint(args["action"]) {
		case "queue":
			lastPrompt = fmt.Sprint(args["message"])
			title := fmt.Sprint(args["title"])
			if strings.Contains(title, "Ask") {
				return map[string]any{"inbox_id": "inbox-ask-1", "message_id": "msg-ask-1"}, nil
			}
			return map[string]any{"inbox_id": "inbox-cu-1", "message_id": "msg-cu-1"}, nil
		case "read":
			if fmt.Sprint(args["inbox_id"]) == "inbox-ask-1" {
				return map[string]any{
					"next_cursor": 1,
					"messages":    []map[string]any{{"message": "Pair popover was fixed in PR #511."}},
				}, nil
			}
			return map[string]any{
				"next_cursor": 1,
				"messages":    []map[string]any{{"message": "## Asha\n- **Done:** Polish digest card `turn #1`"}},
			}, nil
		case "stop":
			return map[string]any{"stopped": true}, nil
		}
		return nil, fmt.Errorf("unexpected mail action")
	}

	api := &StreamingAPI{}
	claims := &UserClaims{UserID: "viewer", Username: "viewer"}
	ctx := context.WithValue(context.Background(), UserContextKey, claims)

	// 1. Digest-first Catch me up
	ready := api.startCrewTeamCatchUpRun(ctx, claims, team, people, crewTeamCatchUpRequest{Action: "start", Period: "day"})
	<-ready

	var cuRun *crewTeamCatchUpRun
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cuRun = readCrewTeamCatchUpViewer(project, "viewer").Run
		if cuRun != nil && cuRun.Status == "done" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if cuRun == nil || cuRun.Status != "done" || cuRun.DigestsRead != 1 || cuRun.TurnsSinceDigest != digestAt.Format(time.RFC3339) {
		t.Fatalf("expected digest-first done Catch me up run, got %+v", cuRun)
	}
	if seenReadSince != digestAt.Format(time.RFC3339) {
		t.Fatalf("expected Whole-chat readChat since=%s (post-digest), got %s", digestAt.Format(time.RFC3339), seenReadSince)
	}
	if !strings.Contains(lastPrompt, "Pair popover fix shipped") || !strings.Contains(lastPrompt, "Polish digest card") {
		t.Fatalf("expected both digest content and post-digest turn in Catch me up prompt")
	}
	if !strings.Contains(lastPrompt, "Pair is separate from Share") || !strings.Contains(lastPrompt, "Always rebase PRs onto main.") {
		t.Fatalf("expected team/DECISIONS.md and team/KNOWLEDGE.md in Catch me up prompt")
	}

	// 2. Ask the team
	askReady := api.startCrewTeamAskTeamRun(ctx, claims, team, people, "What happened with Pair?", "")
	<-askReady

	var askRun *crewTeamAskTeamRun
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		askRun = readCrewTeamCatchUpViewer(project, "viewer").Ask
		if askRun != nil && askRun.Status == "done" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if askRun == nil || askRun.Status != "done" || !strings.Contains(askRun.Answer, "PR #511") {
		t.Fatalf("expected completed Ask the team answer, got %+v", askRun)
	}
	if askRun.DigestsIncluded != 1 || !askRun.HasDecisions || !askRun.HasKnowledge || askRun.WholeChatAgents != 1 || askRun.SummariesOnlyCount != 1 || askRun.PrivateCount != 1 {
		t.Fatalf("unexpected Ask the team admission counts: %+v", askRun)
	}
	if !strings.Contains(lastPrompt, "Pair is separate from Share") || !strings.Contains(lastPrompt, "Always rebase PRs onto main.") {
		t.Fatalf("expected decisions and knowledge in Ask the team prompt")
	}
	if strings.Contains(lastPrompt, "agent:ravi/sum") || strings.Contains(lastPrompt, "agent:dev/priv") || strings.Contains(lastPrompt, "agent:asha/onlyme") {
		t.Fatalf("Ask the team prompt MUST NOT expose Summaries-only, Private, or Only-me agent addresses")
	}
	// Verify Catch me up view surfaces the persisted Ask run too.
	cuView := api.buildCrewTeamCatchUpView(ctx, team, people, "viewer", false)
	if cuView.Ask == nil || cuView.Ask.ID != askRun.ID {
		t.Fatalf("expected Catch me up view to include persisted Ask run")
	}
}

// Protects #5183: optional team/DIGEST.md custom digest instructions.
// - Always-shared Team file (crewTeamSetupPath)
// - Bounded at 4 KB with truncation note
// - Appended after fixed Strict rules with safety-rules-always-win clause in Digest, Catch me up, and Ask the team prompts
// - Reported on team_sync action=digest view (Instructions.Exists / Bytes / Truncated)
func TestTeamDigestCustomInstructions(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")

	if !crewTeamSetupPath(crewTeamDigestInstructionsFile) {
		t.Fatal("team/DIGEST.md must be an always-shared Team path")
	}

	origInstFn := crewTeamDigestInstructionsFn
	t.Cleanup(func() { crewTeamDigestInstructionsFn = origInstFn })

	team := crewTeam{On: true, ProjectID: "proj-custom-digest", Name: "Core Team", OwnerID: "owner"}
	now := time.Now().UTC()

	// 1. Absent file -> not included, Exists=false.
	crewTeamDigestInstructionsFn = func(project string) (string, bool) { return "", false }
	api := &StreamingAPI{}
	emptyView := api.buildCrewTeamDigestView(context.Background(), team, nil, "owner", "")
	if emptyView.Instructions.Exists || emptyView.Instructions.Bytes != 0 || emptyView.Instructions.Path != crewTeamDigestInstructionsFile {
		t.Fatalf("expected absent instructions view, got %+v", emptyView.Instructions)
	}
	emptyDigestPrompt := buildCrewTeamDigestPrompt(team, "2026-12-01", now.Add(-24*time.Hour), now, nil, nil, "", "")
	if strings.Contains(emptyDigestPrompt, "This team's own digest instructions") {
		t.Fatal("absent team/DIGEST.md must not add custom instructions section")
	}

	// 2. Oversized (> 4 KB) file -> bounded, Truncated=true, included AFTER Strict rules in all 3 prompts.
	oversized := "Focus on customer blockers and release risks.\n" + strings.Repeat("x", crewTeamDigestInstructionsMaxBytes+250)
	crewTeamDigestInstructionsFn = func(project string) (string, bool) { return oversized, true }

	view := api.buildCrewTeamDigestView(context.Background(), team, nil, "owner", "")
	if !view.Instructions.Exists || !view.Instructions.Truncated || view.Instructions.Bytes != len(oversized) || len(view.Instructions.Content) > crewTeamDigestInstructionsMaxBytes {
		t.Fatalf("expected truncated 4 KB instructions view, got exists=%v trunc=%v bytes=%d contentLen=%d",
			view.Instructions.Exists, view.Instructions.Truncated, view.Instructions.Bytes, len(view.Instructions.Content))
	}

	digestPrompt := buildCrewTeamDigestPrompt(team, "2026-12-01", now.Add(-24*time.Hour), now, nil, nil, "", "")
	catchUpPrompt := buildDeepCatchUpPrompt(team, "Today", "entire team", now.Add(-24*time.Hour), now.Add(-24*time.Hour), now, nil, nil, nil, nil)
	askPrompt := buildAskTeamPrompt(team, "Any blockers?", nil, "", "", nil)

	for name, p := range map[string]string{
		"digest":   digestPrompt,
		"catch_up": catchUpPrompt,
		"ask_team": askPrompt,
	} {
		strictIdx := strings.Index(p, "Strict rules:")
		customIdx := strings.Index(p, "This team's own digest instructions")
		if strictIdx < 0 || customIdx <= strictIdx {
			t.Fatalf("%s prompt must place custom instructions AFTER Strict rules (strict=%d custom=%d)", name, strictIdx, customIdx)
		}
		if !strings.Contains(p, "Strict rules ALWAYS win") {
			t.Fatalf("%s prompt must state that Strict rules always win on conflict", name)
		}
		if !strings.Contains(p, "Focus on customer blockers and release risks.") || !strings.Contains(p, "[truncated at 4 KB") {
			t.Fatalf("%s prompt missing custom instructions body or truncation note", name)
		}
	}
}

// #5666: Daily team digest can be scheduled on a member's Mac when a Team has no online project (while explicit
// where="online" still refuses with a clear hint, and invalid where returns 400).
func TestCrewTeamDigestScheduleSupportsMacAndOnlineModes(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner-1","username":"Maya","role":"creator","products":["work"]},
		{"id":"member-1","username":"Liam","role":"creator","products":["work"]}
	]}`)
	project := "team-mac-digest-test"
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: project, OwnerID: "owner-1", ProjectID: project}); err != nil {
		t.Fatal(err)
	}
	team := crewTeam{
		On:        true,
		ProjectID: project,
		Name:      "Acme Product",
		OwnerID:   "owner-1",
		People:    []crewTeamPerson{{UserID: "member-1"}},
	}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{}
	claims := &UserClaims{UserID: "owner-1", Username: "Maya"}

	putConfig := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/crew-teams/"+project+"/digest/config", strings.NewReader(body))
		req = mux.SetURLVars(req.WithContext(context.WithValue(req.Context(), UserContextKey, claims)), map[string]string{"project": project})
		w := httptest.NewRecorder()
		api.handleCrewTeamDigestConfig(w, req)
		return w
	}

	// 1. Scheduling on Mac works even without an online project and records Mac ownership on the Team.
	w := putConfig(`{"enabled":true,"cadence":"weekdays","time":"09:00","timezone":"UTC","where":"mac"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("mac schedule expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var saved crewTeamDigestConfig
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.Enabled || saved.ScheduleMode != "mac" || saved.RunnerUserID != "owner-1" || saved.RunnerPerson == "" {
		t.Fatalf("unexpected saved mac digest config: %+v", saved)
	}
	placement := crewTeamDigestPlacementOf(team, nil, saved)
	if placement.Where != "owner_mac" || placement.HasOnlineProject || !strings.Contains(placement.WhereLine, "Scheduled on") {
		t.Fatalf("unexpected mac placement: %+v", placement)
	}

	// 2. Explicit where="online" without an online project refuses with 409 and explains This Mac.
	wOnline := putConfig(`{"enabled":true,"where":"online"}`)
	if wOnline.Code != http.StatusConflict || !strings.Contains(wOnline.Body.String(), "This Mac") {
		t.Fatalf("online without project expected 409 mentioning This Mac, got %d: %s", wOnline.Code, wOnline.Body.String())
	}

	// 3. Invalid where returns 400.
	wBad := putConfig(`{"enabled":true,"where":"cloud9"}`)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("invalid where expected 400, got %d: %s", wBad.Code, wBad.Body.String())
	}
}

// Protects #5703 backend structured digest briefing decoding & safe-link sanitization
// (replacing browser-side Markdown regex scraping) plus recent decisions extraction.
func TestCrewTeamDigestBriefingJSONAndDecisions(t *testing.T) {
	raw := `{
		"needs_attention": [
			{"badge": "Overlap", "text": "version.ts changed on two branches", "links": [{"label": "PR #12", "url": "https://example.com/pr/12"}, {"label": "bad", "url": "javascript:alert(1)"}]}
		],
		"highlights": [
			{"title": "Webhook retries shipped", "detail": "Verified end to end", "agent": "Release agent", "links": [{"label": "#551", "url": "https://example.com/issues/551"}]}
		],
		"people": [
			{"name": "Alex K.", "items": [
				{"status": "shipped", "text": "Merged retry fix"},
				{"status": "blocked", "text": "Waiting on branch overlap"}
			]}
		],
		"decisions_added": 2,
		"facts_added": 3
	}`
	b := parseCrewTeamDigestBriefingJSON(raw)
	if b == nil {
		t.Fatal("expected structured briefing")
	}
	if len(b.NeedsAttention) != 1 || len(b.NeedsAttention[0].Links) != 1 || b.NeedsAttention[0].Links[0].Label != "PR #12" {
		t.Fatalf("expected javascript: link stripped, got %+v", b.NeedsAttention)
	}
	if len(b.People) != 1 || len(b.People[0].Items) != 2 || b.People[0].Items[0].Status != "done" || b.People[0].Items[1].Status != "blocked" {
		t.Fatalf("unexpected normalized person items: %+v", b.People)
	}
	if parseCrewTeamDigestBriefingJSON("{not valid json") != nil {
		t.Fatal("malformed JSON must return nil for plain Markdown fallback")
	}
	if parseCrewTeamDigestBriefingJSON(`{"decisions_added": 1}`) != nil {
		t.Fatal("empty briefing with no sections must return nil for plain Markdown fallback")
	}

	decisions := extractCrewTeamRecentDecisions("# Decisions\n\n## 2026-12-04 — First\n- **Who:** Alex\n- **Source:** PR #1\n\n## 2026-12-03 — Second\n- **Who:** Sam\n", 4)
	if len(decisions) != 2 || decisions[0].Title != "2026-12-04 — First" || decisions[0].Detail != "Who: Alex" {
		t.Fatalf("unexpected recent decisions: %+v", decisions)
	}
}

// #6020: agents shared only with chosen people must never be counted or read into the whole-Team digest.
func TestTeamDigestExcludesChosenAudienceAgents(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"creator","products":["work"]},
		{"id":"u-asha","username":"asha","role":"creator","products":["work"]},
		{"id":"u-ravi","username":"ravi","role":"creator","products":["work"]}
	]}`)
	const project = "proj-digest-chosen-audience"
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: project, OwnerID: "owner", ProjectID: project}); err != nil {
		t.Fatal(err)
	}
	team := crewTeam{
		ProjectID: project,
		Name:      "Example Team",
		OwnerID:   "owner",
		On:        true,
		People: []crewTeamPerson{
			{UserID: "u-asha"},
			{UserID: "u-ravi"},
		},
		Agents: map[string]crewTeamRegisteredAgent{
			"asha-whole":  {ID: "asha-whole", OwnerID: "u-asha", Tab: "t1", ChatKey: project + ":chat:t1", Name: "Public helper", Place: "mac", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive}},
			"ravi-chosen": {ID: "ravi-chosen", OwnerID: "u-ravi", Tab: "t2", ChatKey: project + ":chat:t2", Name: "Chosen only", Place: "mac", InTeam: true, Rule: crewTeamAgentRule{Audience: crewTeamAudienceChosen, People: []string{"owner"}, ChatShare: crewChatShareLive}},
		},
	}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	counts := crewTeamDigestCountsOf(team)
	if counts.WholeChat != 1 || counts.SummariesOnly != 0 || counts.Private != 0 {
		t.Fatalf("chosen-audience agent must not be counted in whole-Team digest: %+v", counts)
	}

	origRead := crewTeamDigestSyncedChatFn
	t.Cleanup(func() { crewTeamDigestSyncedChatFn = origRead })
	now := time.Now().UTC()
	recentAt := now.Add(-10 * time.Minute)
	crewTeamDigestSyncedChatFn = func(tm crewTeam, reg crewTeamRegisteredAgent) (crewTeamChatLines, error) {
		if reg.ID == "ravi-chosen" {
			t.Fatalf("whole-Team digest MUST NEVER read chosen-audience agent %s", reg.ID)
		}
		return crewTeamChatLines{turns: []crewTeamChatTurn{{at: recentAt, asked: "Ship fix", reply: "Merged"}}}, nil
	}

	people := []crewTeamAgentsPerson{
		{UserID: "u-asha", Name: "Asha", MacOn: true, Agents: []crewTeamAgent{{ID: "asha-whole", Name: "Public helper", Tab: "t1", ChatKey: project + ":chat:t1", Place: "mac", InTeam: true, Address: "agent:asha/t1", lastWorkedAt: recentAt}}},
		{UserID: "u-ravi", Name: "Ravi", MacOn: true, Agents: []crewTeamAgent{{ID: "ravi-chosen", Name: "Chosen only", Tab: "t2", ChatKey: project + ":chat:t2", Place: "mac", InTeam: true, Address: "agent:ravi/t2", lastWorkedAt: recentAt}}},
	}
	collected, _, agentsRead, turnsRead, skippedPrivate, _ := collectCrewTeamDigestInputs(context.Background(), team, people, now.Add(-time.Hour), now, "dg-chosen")
	if agentsRead != 1 || turnsRead != 1 || skippedPrivate != 1 || len(collected) != 1 || collected[0].UserID != "u-asha" {
		t.Fatalf("expected only whole-team agent read and chosen-audience skipped: agentsRead=%d turnsRead=%d skippedPrivate=%d collected=%+v", agentsRead, turnsRead, skippedPrivate, collected)
	}
}

// #6020: scheduled digest runs must be skipped when paused, switched to another mode, owned by another Mac member,
// or already running, while manual Run now stays allowed.
func TestTeamDigestScheduledRunGuard(t *testing.T) {
	const project = "proj-digest-sched-guard"
	if reason, _ := crewTeamScheduledDigestSkipReason(project, "u-a", "mac", crewTeamDigestConfig{Enabled: false, ScheduleMode: "mac", RunnerUserID: "u-a"}); reason != "digest_disabled" {
		t.Fatalf("paused digest should skip with digest_disabled, got %q", reason)
	}
	if reason, _ := crewTeamScheduledDigestSkipReason(project, "u-a", "mac", crewTeamDigestConfig{Enabled: true, ScheduleMode: "online"}); reason != "schedule_mode_changed" {
		t.Fatalf("mode mismatch should skip with schedule_mode_changed, got %q", reason)
	}
	if reason, _ := crewTeamScheduledDigestSkipReason(project, "u-a", "mac", crewTeamDigestConfig{Enabled: true, ScheduleMode: "mac", RunnerUserID: "u-b"}); reason != "not_schedule_owner" {
		t.Fatalf("wrong Mac owner should skip with not_schedule_owner, got %q", reason)
	}
	if reason, _ := crewTeamScheduledDigestSkipReason(project, "u-a", "mac", crewTeamDigestConfig{Enabled: true, ScheduleMode: "mac", RunnerUserID: "u-a"}); reason != "" {
		t.Fatalf("matching enabled Mac owner should be allowed, got %q", reason)
	}
	crewTeamDigestCancel.Store(project, crewTeamCatchUpCancelEntry{cancel: func() {}})
	t.Cleanup(func() { crewTeamDigestCancel.Delete(project) })
	if reason, _ := crewTeamScheduledDigestSkipReason(project, "u-a", "mac", crewTeamDigestConfig{Enabled: true, ScheduleMode: "mac", RunnerUserID: "u-a"}); reason != "already_running" {
		t.Fatalf("concurrent scheduled run should skip with already_running, got %q", reason)
	}
}
