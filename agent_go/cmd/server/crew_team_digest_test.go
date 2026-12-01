package server

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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
