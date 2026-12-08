package server

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

// Protects #5110 Team Catch me up admission, multi-person/entire-team scoping,
// Agent-only metadata-only redaction, Only-me exclusion, and quiet-person detection.
func TestTeamCatchUpScopeAndPrivacy(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"creator","products":["work"]},
		{"id":"u-maya","username":"maya","role":"creator","products":["work"]},
		{"id":"u-devon","username":"devon","role":"creator","products":["work"]},
		{"id":"u-alex","username":"alex","role":"creator","products":["work"]}
	]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "proj-catchup", OwnerID: "owner", ProjectID: "proj-catchup"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	team := crewTeam{
		On:        true,
		ProjectID: "proj-catchup",
		Name:      "Core Team",
		OwnerID:   "owner",
		People: []crewTeamPerson{
			{UserID: "u-maya"},
			{UserID: "u-devon"},
			{UserID: "u-alex"},
			{UserID: "u-invited", Invited: true},
		},
		Agents: map[string]crewTeamRegisteredAgent{
			"own-main":     {ID: "own-main", OwnerID: "owner", ChatKey: "proj-catchup:side:main", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive}},
			"maya-nav":     {ID: "maya-nav", OwnerID: "u-maya", ChatKey: "proj-catchup:side:nav", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive}},
			"maya-private": {ID: "maya-private", OwnerID: "u-maya", ChatKey: "proj-catchup:side:priv", InTeam: false, Rule: crewTeamAgentRule{ChatShare: crewChatShareAgent}},
			"devon-worker": {ID: "devon-worker", OwnerID: "u-devon", ChatKey: "proj-catchup:side:worker", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareAgent}},
		},
	}

	people := []crewTeamAgentsPerson{
		{
			UserID: "owner", Name: "You", Owner: true, MacOn: true,
			Agents: []crewTeamAgent{
				{
					ID: "own-main", Name: "My Agent", Tab: "main", ChatKey: "proj-catchup:side:main", Place: "mac", InTeam: true, Address: "agent:owner/main",
					WorkContext: &crewTeamWorkContext{Repo: "example/core", Branch: "feat/auth", UpdatedAt: now},
					workFiles:   []crewTeamWorkFileSet{{Repo: "example/core", Branch: "feat/auth", Files: []string{"server/tab.go"}, UpdatedAt: now}},
				},
			},
		},
		{
			UserID: "u-maya", Name: "Maya", MacOn: true,
			Agents: []crewTeamAgent{
				{
					ID: "maya-nav", Name: "Team Nav", Tab: "nav", ChatKey: "proj-catchup:side:nav", Place: "mac", InTeam: true, Activity: "running", Address: "agent:maya/nav",
					lastMessage: crewTeamMessagePreview{LastMessage: "Finished sidebar grouping"},
					WorkContext: &crewTeamWorkContext{Repo: "example/core", Branch: "feat/nav", PRNumber: 421, PRState: "open", CIState: "pass", UpdatedAt: now},
					workFiles:   []crewTeamWorkFileSet{{Repo: "example/core", Branch: "feat/nav", Files: []string{"server/tab.go"}, UpdatedAt: now}},
				},
				{
					// Only-me agent must NEVER appear in owner's Catch me up brief or prompt.
					ID: "maya-private", Name: "Secret Draft", Tab: "priv", ChatKey: "proj-catchup:side:priv", Place: "mac", InTeam: false,
					lastMessage: crewTeamMessagePreview{LastMessage: "SUPER_PRIVATE_NOTE"},
					WorkContext: &crewTeamWorkContext{Repo: "example/core", Branch: "feat/secret", UpdatedAt: now},
				},
			},
		},
		{
			UserID: "u-devon", Name: "Devon", MacOn: false,
			Agents: []crewTeamAgent{
				{
					// Agent-only agent: metadata (work_context) allowed, chat excerpt MUST be redacted.
					ID: "devon-worker", Name: "Payments Worker", Tab: "worker", ChatKey: "proj-catchup:side:worker", Place: "mac", InTeam: true, Address: "agent:devon/worker",
					lastMessage: crewTeamMessagePreview{LastMessage: "PRIVATE_AGENT_ONLY_TEXT"},
					WorkContext: &crewTeamWorkContext{Repo: "example/billing", Branch: "fix/retry", UpdatedAt: now},
				},
			},
		},
		{
			UserID: "u-alex", Name: "Alex", MacOn: false,
			Agents: []crewTeamAgent{},
		},
	}

	// 1. Entire team brief excludes invited users and Only-me agents, redacts Agent-only chat text, and detects quiet people.
	all := crewTeamCatchUpOf(context.Background(), team, people, "owner", "day", nil)
	if all.Period != "day" || all.TotalPeople != 4 || len(all.People) != 4 {
		t.Fatalf("expected 4 joined members in entire-team brief, got total=%d len=%d", all.TotalPeople, len(all.People))
	}
	if len(all.OwnAgents) != 1 || all.OwnAgents[0].Address != "agent:owner/main" {
		t.Fatalf("expected 1 own sender agent, got %+v", all.OwnAgents)
	}
	if strings.Contains(all.Prompt, "Secret Draft") || strings.Contains(all.Prompt, "SUPER_PRIVATE_NOTE") || strings.Contains(all.Prompt, "feat/secret") {
		t.Fatalf("only_me agent leaked into Catch me up prompt: %s", all.Prompt)
	}
	if strings.Contains(all.Prompt, "PRIVATE_AGENT_ONLY_TEXT") {
		t.Fatalf("agent_only chat excerpt leaked into Catch me up prompt: %s", all.Prompt)
	}

	byID := map[string]crewTeamCatchUpPerson{}
	for _, p := range all.People {
		byID[p.UserID] = p
	}
	maya := byID["u-maya"]
	if len(maya.Agents) != 1 || maya.Agents[0].ID != "maya-nav" || !maya.Agents[0].Readable {
		t.Fatalf("unexpected maya agents (only_me must be excluded): %+v", maya.Agents)
	}
	if len(maya.Agents[0].Overlaps) == 0 {
		t.Fatalf("expected maya-nav overlap on server/tab.go to be included in brief")
	}
	devon := byID["u-devon"]
	if !devon.MetaOnly || devon.Quiet || len(devon.Agents) != 1 || devon.Agents[0].Readable || devon.Agents[0].LastMessage != "" || devon.Agents[0].WorkContext == nil {
		t.Fatalf("devon agent_only should be meta_only with redacted last_message and intact work_context, got %+v", devon)
	}
	alex := byID["u-alex"]
	if !alex.Quiet {
		t.Fatalf("alex with no shared activity should be marked quiet, got %+v", alex)
	}

	// 2. Multi-person subset (2 people by ID + unknown outsider ignored).
	subset := crewTeamCatchUpOf(context.Background(), team, people, "owner", "week", []string{"u-maya", "u-devon", "outsider-999"})
	if subset.Period != "week" || len(subset.People) != 2 {
		t.Fatalf("expected 2 matched people in week subset, got period=%q len=%d", subset.Period, len(subset.People))
	}
	if !strings.Contains(subset.Prompt, "since=7d") {
		t.Fatalf("expected week prompt to reference since=7d, got %s", subset.Prompt)
	}

	// 3. Single person query by ID.
	one := crewTeamCatchUpOf(context.Background(), team, people, "owner", "day", []string{"u-maya"})
	if len(one.People) != 1 || one.People[0].UserID != "u-maya" {
		t.Fatalf("expected single person u-maya, got %+v", one.People)
	}
}

// Protects #5143 server-owned Catch me up:
// - Reads only Whole-chat teammates' turns (capped at 15/agent, no tool output, owner_guidance travels)
// - Private agents contribute status/PR only (history reader never called); Only-me excluded
// - Server picks idle writer first, then honors last-chosen writer, queues non-steering
// - Summary persists on server; viewing with ack moves mark and clears badge
// - Nothing new spends zero writer turns; cancel stops queued run; no_own_agent refuses cleanly
func TestTeamCatchUpDeepServerFlow(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"creator","products":["work"]},
		{"id":"u-maya","username":"maya","role":"creator","products":["work"]},
		{"id":"u-devon","username":"devon","role":"creator","products":["work"]},
		{"id":"u-alex","username":"alex","role":"creator","products":["work"]}
	]}`)
	const project = "proj-catchup-deep"
	crewTeamCatchUpClearCache(project)
	t.Cleanup(func() { crewTeamCatchUpClearCache(project) })
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: project, OwnerID: "owner", ProjectID: project}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	recentTS := now.Add(-10 * time.Minute).Format(time.RFC3339)
	team := crewTeam{
		On:        true,
		ProjectID: project,
		Name:      "Core Team",
		OwnerID:   "owner",
		People: []crewTeamPerson{
			{UserID: "u-maya"},
			{UserID: "u-devon"},
			{UserID: "u-alex"},
		},
		Agents: map[string]crewTeamRegisteredAgent{
			"own-busy":     {ID: "own-busy", OwnerID: "owner", ChatKey: project + ":side:busy", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive}},
			"own-idle":     {ID: "own-idle", OwnerID: "owner", ChatKey: project + ":side:idle", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive}},
			"maya-nav":     {ID: "maya-nav", OwnerID: "u-maya", ChatKey: project + ":side:nav", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive, WhenOthersAsk: "Summarize outcomes only, never quote internal draft labels."}},
			"maya-private": {ID: "maya-private", OwnerID: "u-maya", ChatKey: project + ":side:priv", InTeam: false, Rule: crewTeamAgentRule{ChatShare: crewChatShareAgent}},
			"devon-worker": {ID: "devon-worker", OwnerID: "u-devon", ChatKey: project + ":side:worker", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareAgent}},
		},
	}

	people := []crewTeamAgentsPerson{
		{
			UserID: "owner", Name: "Owner", Owner: true, MacOn: true,
			Agents: []crewTeamAgent{
				{ID: "own-busy", Name: "Busy Builder", Tab: "busy", ChatKey: project + ":side:busy", Place: "mac", InTeam: true, Activity: "running", Address: "agent:owner/busy"},
				{ID: "own-idle", Name: "Idle Helper", Tab: "idle", ChatKey: project + ":side:idle", Place: "mac", InTeam: true, Activity: "idle", Address: "agent:owner/idle"},
			},
		},
		{
			UserID: "u-maya", Name: "Maya", MacOn: true,
			Agents: []crewTeamAgent{
				{
					ID: "maya-nav", Name: "Reviewer", Tab: "nav", ChatKey: project + ":side:nav", Place: "mac", InTeam: true, Activity: "idle", Address: "agent:maya/nav",
					lastWorkedAt: now.Add(-10 * time.Minute),
					WorkContext:  &crewTeamWorkContext{Repo: "example/core", Branch: "feat/nav", PRNumber: 509, PRState: "merged", PRURL: "https://example.com/pr/509", CIState: "pass", UpdatedAt: recentTS},
				},
				{
					ID: "maya-private", Name: "Secret Draft", Tab: "priv", ChatKey: project + ":side:priv", Place: "mac", InTeam: false,
					lastWorkedAt: now.Add(-5 * time.Minute),
					WorkContext:  &crewTeamWorkContext{Repo: "example/core", Branch: "feat/secret", UpdatedAt: recentTS},
				},
			},
		},
		{
			UserID: "u-devon", Name: "Devon", MacOn: false,
			Agents: []crewTeamAgent{
				{
					ID: "devon-worker", Name: "QA", Tab: "worker", ChatKey: project + ":side:worker", Place: "mac", InTeam: true, Address: "agent:devon/worker",
					lastWorkedAt: now.Add(-12 * time.Minute),
					WorkContext:  &crewTeamWorkContext{Repo: "example/core", Branch: "qa/sounds", PRNumber: 507, PRState: "open", PRURL: "https://example.com/pr/507", CIState: "pass", UpdatedAt: recentTS},
				},
			},
		},
		{UserID: "u-alex", Name: "Alex", MacOn: false},
	}

	origRead := crewTeamCatchUpReadChatFn
	origMail := crewTeamCatchUpMailFn
	t.Cleanup(func() {
		crewTeamCatchUpReadChatFn = origRead
		crewTeamCatchUpMailFn = origMail
	})

	var readMu sync.Mutex
	readTargets := []string{}
	crewTeamCatchUpReadChatFn = func(ctx context.Context, viewer, target string, args map[string]any) (map[string]any, error) {
		readMu.Lock()
		readTargets = append(readTargets, target)
		readMu.Unlock()
		if args["since"] == "" || args["until"] == "" {
			return nil, fmt.Errorf("missing since/until window")
		}
		sinceParsed, err := time.Parse(time.RFC3339, fmt.Sprint(args["since"]))
		if err != nil {
			return nil, err
		}
		// Only return turns if the window includes 10 minutes ago.
		turnAt := now.Add(-10 * time.Minute)
		if turnAt.Before(sinceParsed) {
			return map[string]any{"result": []crewTeamChatTurnView{}}, nil
		}
		views := make([]crewTeamChatTurnView, 0, 20)
		for i := 1; i <= 20; i++ {
			views = append(views, crewTeamChatTurnView{
				Turn:  i,
				At:    turnAt.Format(time.RFC3339),
				From:  "person",
				Asked: fmt.Sprintf("Task %d on nav", i),
				Reply: fmt.Sprintf("Completed step %d", i),
				Tools: "Bash ×9, Read ×4",
			})
		}
		return map[string]any{
			"result":         views,
			"owner_guidance": "Summarize outcomes only, never quote internal draft labels.",
		}, nil
	}

	var mailMu sync.Mutex
	var lastQueuedTarget, lastQueuedAction, lastQueuedPrompt string
	var queueCalls atomic.Int32
	var stopCalls atomic.Int32
	blockReply := make(chan struct{})
	close(blockReply) // start unblocked

	crewTeamCatchUpMailFn = func(api *StreamingAPI, ctx context.Context, claims *UserClaims, args map[string]any) (map[string]any, error) {
		act := fmt.Sprint(args["action"])
		switch act {
		case "queue":
			queueCalls.Add(1)
			mailMu.Lock()
			lastQueuedAction = act
			lastQueuedTarget = fmt.Sprint(args["target"])
			lastQueuedPrompt = fmt.Sprint(args["message"])
			mailMu.Unlock()
			return map[string]any{"inbox_id": "inbox-cu-1", "message_id": "msg-cu-1"}, nil
		case "read":
			select {
			case <-blockReply:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return map[string]any{
				"next_cursor": 1,
				"messages": []map[string]any{
					{"message": "## Maya\n- **Done:** Merged nav polish [PR #509](https://example.com/pr/509)\n\nQuiet: Alex"},
				},
			}, nil
		case "stop":
			stopCalls.Add(1)
			return map[string]any{"stopped": true}, nil
		default:
			return nil, fmt.Errorf("unexpected mail action %s", act)
		}
	}

	api := &StreamingAPI{}
	ownerClaims := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(context.Background(), UserContextKey, ownerClaims)

	// Initial badge shows 2 active teammate agents (maya-nav + devon-worker; excludes maya-private Only-me and owner's own agents).
	initial := api.buildCrewTeamCatchUpView(ctx, team, people, "owner", false)
	if initial.NewAgentsCount != 2 {
		t.Fatalf("expected initial badge new_agents_count=2, got %d", initial.NewAgentsCount)
	}

	// 1. Start default since_last catch-up: server picks idle writer, caps turns, strips tool output, includes owner_guidance, excludes Only-me.
	ready := api.startCrewTeamCatchUpRun(ctx, ownerClaims, team, people, crewTeamCatchUpRequest{Action: "start"})
	<-ready

	var doneView crewTeamCatchUpView
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		doneView = api.buildCrewTeamCatchUpView(ctx, team, people, "owner", false)
		if doneView.Run != nil && doneView.Run.Status == "done" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if doneView.Run == nil || doneView.Run.Status != "done" {
		t.Fatalf("expected completed run, got %+v", doneView.Run)
	}
	if doneView.Run.WriterID != "own-idle" || doneView.Run.WriterReason != "idle" {
		t.Fatalf("expected server to pick idle writer own-idle, got id=%q reason=%q", doneView.Run.WriterID, doneView.Run.WriterReason)
	}
	if doneView.Run.TotalAgentsRead != 2 || doneView.Run.TotalTurnsRead != crewTeamCatchUpMaxTurnsPerAgent {
		t.Fatalf("expected 2 agents read and %d capped turns, got agents=%d turns=%d", crewTeamCatchUpMaxTurnsPerAgent, doneView.Run.TotalAgentsRead, doneView.Run.TotalTurnsRead)
	}

	readMu.Lock()
	if len(readTargets) != 1 || !strings.Contains(readTargets[0], "maya-nav") {
		t.Fatalf("history read must only run on Whole-chat maya-nav (never Private or Only-me), got %+v", readTargets)
	}
	readMu.Unlock()

	mailMu.Lock()
	if lastQueuedAction != "queue" || lastQueuedTarget != "agent:owner/idle" {
		t.Fatalf("expected non-steering queue to agent:owner/idle, got action=%q target=%q", lastQueuedAction, lastQueuedTarget)
	}
	if !strings.Contains(lastQueuedPrompt, "Summarize outcomes only, never quote internal draft labels.") {
		t.Fatalf("owner_guidance did not travel into writer prompt")
	}
	if strings.Contains(lastQueuedPrompt, "Bash ×9") {
		t.Fatalf("tool counts/output leaked into catch-up prompt")
	}
	if strings.Contains(lastQueuedPrompt, "Secret Draft") || strings.Contains(lastQueuedPrompt, "feat/secret") {
		t.Fatalf("Only-me agent leaked into catch-up prompt")
	}
	if strings.Contains(lastQueuedPrompt, "Task 1 on nav") || !strings.Contains(lastQueuedPrompt, "Task 20 on nav") {
		t.Fatalf("expected per-agent cap to keep newest 15 turns (6..20), got prompt snippet")
	}
	mailMu.Unlock()

	// 2. Opening summary with ack=true advances viewer mark and clears badge to 0.
	if doneView.LastCatchUpAt != "" {
		t.Fatalf("mark should not move before summary is opened with ack=true, got %q", doneView.LastCatchUpAt)
	}
	acked := api.buildCrewTeamCatchUpView(ctx, team, people, "owner", true)
	if acked.LastCatchUpAt == "" || !acked.Run.MarkMoved {
		t.Fatalf("expected ack=true to move mark, got mark=%q moved=%v", acked.LastCatchUpAt, acked.Run.MarkMoved)
	}
	if acked.NewAgentsCount != 0 {
		t.Fatalf("expected badge count=0 after mark moved past recent work, got %d", acked.NewAgentsCount)
	}

	// 3. Running since_last again with nothing new spends ZERO agent turns.
	callsBefore := queueCalls.Load()
	readyNothing := api.startCrewTeamCatchUpRun(ctx, ownerClaims, team, people, crewTeamCatchUpRequest{Action: "start", Period: "since_last"})
	<-readyNothing
	nothingView := api.buildCrewTeamCatchUpView(ctx, team, people, "owner", false)
	if nothingView.Run == nil || nothingView.Run.Status != "nothing_new" {
		t.Fatalf("expected nothing_new when no teammate worked after mark, got %+v", nothingView.Run)
	}
	if queueCalls.Load() != callsBefore {
		t.Fatalf("nothing_new must spend zero agent turns, queueCalls changed %d -> %d", callsBefore, queueCalls.Load())
	}

	// 4. Explicit writer choice persists PreferredWriter and is used on subsequent runs (last_chosen). It is saved by
	// the agent's Team row ID, so renaming the agent (a new address) keeps the choice; the card shows its address.
	_, _ = updateCrewTeamCatchUpViewer(project, "owner", func(st *crewTeamCatchUpViewerState) bool {
		st.PreferredWriter = "own-busy"
		return true
	})
	blockReply = make(chan struct{}) // pause reply to test writing + cancel
	readyDay := api.startCrewTeamCatchUpRun(ctx, ownerClaims, team, people, crewTeamCatchUpRequest{Action: "start", Period: "day"})
	<-readyDay
	writingView := api.buildCrewTeamCatchUpView(ctx, team, people, "owner", false)
	if writingView.Run == nil || writingView.Run.Status != "writing" || writingView.Run.WriterID != "own-busy" || writingView.Run.WriterReason != "last_chosen" {
		t.Fatalf("expected writing with last_chosen own-busy, got %+v", writingView.Run)
	}
	if writingView.PreferredWriter != "agent:owner/busy" {
		t.Fatalf("the saved writer must show as its current address, got %q", writingView.PreferredWriter)
	}
	api.crewTeamCatchUpCancelActive(ctx, ownerClaims, project)
	cancelledView := api.buildCrewTeamCatchUpView(ctx, team, people, "owner", false)
	if cancelledView.Run == nil || cancelledView.Run.Status != "cancelled" || stopCalls.Load() < 1 {
		t.Fatalf("expected cancelled run and stop mail call, got run=%+v stopCalls=%d", cancelledView.Run, stopCalls.Load())
	}

	// 5. Viewer with no own shared agents gets plain refusal (no_own_agent) with prompt fallback.
	noOwnPeople := append([]crewTeamAgentsPerson(nil), people...)
	noOwnPeople[0] = crewTeamAgentsPerson{UserID: "owner", Name: "Owner", Owner: true, MacOn: true, Agents: nil}
	readyRefuse := api.startCrewTeamCatchUpRun(ctx, ownerClaims, team, noOwnPeople, crewTeamCatchUpRequest{Action: "start", Period: "day"})
	<-readyRefuse
	refusedView := api.buildCrewTeamCatchUpView(ctx, team, noOwnPeople, "owner", false)
	if refusedView.Run == nil || refusedView.Run.Status != "refused" || refusedView.Run.RefusalReason != "no_own_agent" || refusedView.Run.Prompt == "" {
		t.Fatalf("expected refused no_own_agent with prompt fallback, got %+v", refusedView.Run)
	}
}

// Protects #5143 empty-chat window range read: reading since/until on a synced chat with 0 turns returns empty slice, not an error.
func TestTeamCatchUpEmptyWindowRange(t *testing.T) {
	w := crewTeamChatWindow{since: time.Now().Add(-time.Hour), until: time.Now()}
	views, err := crewTeamChatRange(nil, -crewTeamTurnRangeMax, crewTeamTurnRangeMax, w)
	if err != nil || len(views) != 0 {
		t.Fatalf("expected empty slice with nil error for 0-turn window read, got views=%+v err=%v", views, err)
	}
}

// Regression (#5199): a big Team's catch-up prompt was built to 28000 runes, but the writer gets it as one agent
// message capped at codeChatMessageMaxRune, so the run failed with "message must contain 1 to 20000 characters".
func TestTeamPromptsFitOneAgentMessage(t *testing.T) {
	now := time.Now().UTC()
	digests := []committedTeamDigestItem{{Date: "2026-12-01", Path: "team/digests/2026-12-01.md", Content: strings.Repeat("- done item [PR #1](https://example.com/pr/1)\n", 400)}}
	people := []crewTeamCatchUpCollectedPerson{}
	for p := 0; p < 6; p++ {
		person := crewTeamCatchUpCollectedPerson{Name: fmt.Sprintf("Teammate %d", p)}
		for a := 0; a < 4; a++ {
			agent := crewTeamCatchUpCollectedAgent{Meta: crewTeamCatchUpReadAgent{AgentName: fmt.Sprintf("agent-%d", a), Mode: "whole_chat"}}
			for i := 1; i <= 15; i++ {
				agent.Turns = append(agent.Turns, crewTeamChatTurnView{Turn: i, From: "owner", Asked: strings.Repeat("ask ", 100), Reply: strings.Repeat("answer ", 100)})
			}
			person.Agents = append(person.Agents, agent)
		}
		people = append(people, person)
	}
	prompt := buildDeepCatchUpPrompt(crewTeam{Name: "Team"}, "Today", "entire team", now.Add(-24*time.Hour), now.Add(-time.Hour), now, digests, nil, people, []string{"Quiet One"})
	if n := utf8.RuneCountInString(prompt); n > codeChatMessageMaxRune {
		t.Fatalf("catch-up prompt is %d runes; the writer message limit is %d", n, codeChatMessageMaxRune)
	}
	if !strings.Contains(prompt, "### Person: Teammate 0") || !strings.Contains(prompt, "\n#### Agent: agent-0") {
		t.Fatalf("clipped prompt must keep its first person block with line breaks intact")
	}

	// The Daily team digest is queued the same way; its 32000 budget failed a busy day live with the same error.
	origInstFn := crewTeamDigestInstructionsFn
	t.Cleanup(func() { crewTeamDigestInstructionsFn = origInstFn })
	crewTeamDigestInstructionsFn = func(string) (string, bool) { return "", false }
	collected := []crewTeamDigestCollectedPerson{}
	for _, p := range people {
		dp := crewTeamDigestCollectedPerson{Name: p.Name}
		for _, a := range p.Agents {
			dp.Agents = append(dp.Agents, crewTeamDigestCollectedAgent{AgentName: a.Meta.AgentName, Turns: a.Turns})
		}
		collected = append(collected, dp)
	}
	digest := buildCrewTeamDigestPrompt(crewTeam{ProjectID: "proj-digest-size", Name: "Team"}, "2026-12-01", now.Add(-24*time.Hour), now, nil, collected)
	if n := utf8.RuneCountInString(digest); n > codeChatMessageMaxRune {
		t.Fatalf("digest prompt is %d runes; the runner message limit is %d", n, codeChatMessageMaxRune)
	}
}

// Regression (live 1 Dec): the server's "could not take your message" notice from a Mac writer was saved as the
// Daily team digest's answer (event=done, nothing written). Notices carry a reply status and are not answers.
func TestCatchUpReplySkipsMacNotices(t *testing.T) {
	notDeliveredMsg := map[string]any{"message": "The owner's agent could not take your message, so it was not delivered.", "reply_status": "blocked"}
	stillWorking := map[string]any{"message": "Still working; I'll reply when done.", "reply_status": "in_progress"}
	answer := map[string]any{"message": "# Team summary"}

	if reply, notDelivered := extractCatchUpReply([]any{notDeliveredMsg}); reply != "" || notDelivered == "" {
		t.Fatalf("a not-delivered notice must fail the run, not answer it: reply=%q notDelivered=%q", reply, notDelivered)
	}
	if reply, notDelivered := extractCatchUpReply([]any{stillWorking}); reply != "" || notDelivered != "" {
		t.Fatalf("a progress notice must keep the run waiting: reply=%q notDelivered=%q", reply, notDelivered)
	}
	if reply, _ := extractCatchUpReply([]any{stillWorking, answer}); reply != "# Team summary" {
		t.Fatalf("the real answer must be returned without the progress notice, got %q", reply)
	}
}

// Regression (live 1 Dec): the digest picked the first-listed idle agent, a never-used Mac default chat that could not
// take the message. The most recently used idle agent writes instead.
func TestCatchUpWriterPrefersRecentlyUsedIdleAgent(t *testing.T) {
	now := time.Now()
	own := []crewTeamCatchUpOwnAgent{
		{ID: "unused-default", Online: true},
		{ID: "busy-recent", Online: true, Busy: true, lastWorkedAt: now},
		{ID: "used-earlier", Online: true, lastWorkedAt: now.Add(-time.Hour)},
	}
	if picked, reason := crewTeamCatchUpPickWriter(own, "", ""); picked == nil || picked.ID != "used-earlier" || reason != "idle" {
		t.Fatalf("expected the most recently used idle agent, got %+v (%s)", picked, reason)
	}
	// Right after a server restart no Mac chat stream is known yet: the Mac's last-message time still ranks them,
	// or the first listed (a never-used default chat) wrote and the Mac refused it.
	afterRestart := []crewTeamCatchUpOwnAgent{
		{ID: "unused-default", Online: true, lastWorkedAt: crewTeamAgentLastWorked(time.Time{}, crewTeamMessagePreview{})},
		{ID: "used", Online: true, lastWorkedAt: crewTeamAgentLastWorked(time.Time{}, crewTeamMessagePreview{LastMessageAt: now.Add(-time.Hour).Format(time.RFC3339Nano)})},
	}
	if picked, _ := crewTeamCatchUpPickWriter(afterRestart, "", ""); picked == nil || picked.ID != "used" {
		t.Fatalf("after a restart expected the agent with the latest message, got %+v", picked)
	}
}

// Regression (#5568): a Catch me up run saved with WindowLabel "Since today 03:16 UTC" on 2 Dec must not keep saying
// "today" when viewed on later days.
func TestCatchUpLiveWindowLabelUpdatesOnLaterDay(t *testing.T) {
	dec2 := time.Date(2026, 12, 2, 3, 21, 56, 0, time.UTC)
	dec3 := time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC)
	dec4 := time.Date(2026, 12, 4, 2, 46, 0, 0, time.UTC)

	sinceRun := &crewTeamCatchUpRun{
		Period:      "since_last",
		WindowLabel: "Since today 03:16 UTC",
		SinceAt:     "2026-12-02T03:16:52Z",
		UntilAt:     dec2.Format(time.RFC3339),
	}
	if got := crewTeamCatchUpLiveWindowLabel(sinceRun, dec2); got != "Since today 03:16 UTC" {
		t.Fatalf("same-day label mismatch: got %q", got)
	}
	if got := crewTeamCatchUpLiveWindowLabel(sinceRun, dec3); got != "Since yesterday 03:16 UTC" {
		t.Fatalf("next-day label mismatch: got %q", got)
	}
	if got := crewTeamCatchUpLiveWindowLabel(sinceRun, dec4); got != "Since 2 Dec 03:16 UTC" {
		t.Fatalf("later-day label mismatch: got %q", got)
	}

	dayRun := &crewTeamCatchUpRun{Period: "day", WindowLabel: "Today", UntilAt: dec2.Format(time.RFC3339)}
	if got := crewTeamCatchUpLiveWindowLabel(dayRun, dec2); got != "Today" {
		t.Fatalf("same-day period=day mismatch: got %q", got)
	}
	if got := crewTeamCatchUpLiveWindowLabel(dayRun, dec4); got != "24h · 2 Dec" {
		t.Fatalf("later-day period=day mismatch: got %q", got)
	}
}
