package server

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
)

func drainNotifyQueue() {
	resetNotifyRecentFinished()
	for {
		select {
		case <-notifyQueue:
		default:
			return
		}
	}
}

func TestNotifyMacRelayTurnTransitionsAndWebOnly(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	drainNotifyQueue()
	t.Cleanup(drainNotifyQueue)

	// Active on Mac: enqueues with macActive=true so notifyDeliverUser enforces phone_mode
	// (deferring needs_you for 45s fallback and skipping finished unless phone_mode=always).
	notifyMacRelayTurn("owner-1", "proj-alpha", "conv-1", "running", "waiting", crewRelayTurnMeta{
		agentName: "claude fixes",
		macActive: boolPtr(true),
	})
	notifyMacRelayTurn("owner-1", "proj-alpha", "conv-1", "running", "idle", crewRelayTurnMeta{
		agentName:    "claude fixes",
		outcome:      "completed",
		hasNextSteps: true,
		macActive:    boolPtr(true),
	})
	for _, wantEvent := range []string{notifyEventNeedsYou, notifyEventFinished} {
		select {
		case job := <-notifyQueue:
			if job.event != wantEvent || job.macActive == nil || !*job.macActive {
				t.Fatalf("expected macActive=true job for %s, got %+v", wantEvent, job)
			}
		case <-time.After(time.Second):
			t.Fatalf("expected %s job carrying macActive=true", wantEvent)
		}
	}
	drainNotifyQueue()

	// Away from Mac: running -> waiting enqueues a privacy-safe Needs-you webOnly notification.
	notifyMacRelayTurn("owner-1", "proj-alpha", "conv-1", "running", "waiting", crewRelayTurnMeta{
		agentName: "claude fixes",
		macActive: boolPtr(false),
	})
	select {
	case job := <-notifyQueue:
		if job.event != notifyEventNeedsYou {
			t.Fatalf("event = %q, want %q", job.event, notifyEventNeedsYou)
		}
		if len(job.direct) != 1 || !job.direct[0].webOnly || job.direct[0].user != "owner-1" {
			t.Fatalf("unexpected direct target: %+v", job.direct)
		}
		if !strings.HasPrefix(job.direct[0].msg.Title, "claude fixes needs you") {
			t.Fatalf("title = %q, want prefix 'claude fixes needs you'", job.direct[0].msg.Title)
		}
		if job.direct[0].msg.Route != "/projects/proj-alpha?mobile_tab=needs" {
			t.Fatalf("route = %q, want /projects/proj-alpha?mobile_tab=needs", job.direct[0].msg.Route)
		}
	case <-time.After(time.Second):
		t.Fatal("expected needs_you notification on running -> waiting when away")
	}

	// Duplicate waiting -> waiting must not re-notify.
	notifyMacRelayTurn("owner-1", "proj-alpha", "conv-1", "waiting", "waiting", crewRelayTurnMeta{macActive: boolPtr(false)})
	select {
	case extra := <-notifyQueue:
		t.Fatalf("unexpected duplicate notification on waiting -> waiting: %+v", extra)
	default:
	}

	// Away from Mac: running -> idle (completed) enqueues a finished webOnly notification.
	notifyMacRelayTurn("owner-1", "proj-alpha", "conv-1", "running", "idle", crewRelayTurnMeta{
		agentName: "claude fixes",
		outcome:   "completed",
		macActive: boolPtr(false),
	})
	select {
	case job := <-notifyQueue:
		if job.event != notifyEventFinished || len(job.direct) != 1 || !job.direct[0].webOnly {
			t.Fatalf("unexpected finished job: %+v", job)
		}
		if !strings.HasPrefix(job.direct[0].msg.Title, "claude fixes finished") || job.direct[0].msg.Body != "Tap to open the chat." {
			t.Fatalf("unexpected finished message: %+v", job.direct[0].msg)
		}
	case <-time.After(time.Second):
		t.Fatal("expected finished notification on running -> idle when away")
	}

	// Away from Mac: running -> idle with next steps enqueues a next-steps finished push.
	notifyMacRelayTurn("owner-1", "proj-alpha", "conv-2", "running", "idle", crewRelayTurnMeta{
		agentName:    "claude fixes",
		outcome:      "completed",
		hasNextSteps: true,
		macActive:    boolPtr(false),
	})
	select {
	case job := <-notifyQueue:
		if job.event != notifyEventFinished || !strings.HasPrefix(job.direct[0].msg.Title, "claude fixes has next steps") || job.direct[0].msg.Body != "Tap to pick a next step." {
			t.Fatalf("unexpected next-steps message: %+v", job)
		}
	case <-time.After(time.Second):
		t.Fatal("expected next-steps notification when away")
	}

	// Away from Mac: running -> idle (failed) enqueues a failed notification.
	notifyMacRelayTurn("owner-1", "proj-alpha", "conv-1", "running", "idle", crewRelayTurnMeta{
		agentName: "claude fixes",
		outcome:   "failed",
		macActive: boolPtr(false),
	})
	select {
	case job := <-notifyQueue:
		if job.event != notifyEventFailed || !strings.HasPrefix(job.direct[0].msg.Title, "claude fixes couldn't finish") {
			t.Fatalf("unexpected failed job: %+v", job)
		}
	case <-time.After(time.Second):
		t.Fatal("expected failed notification when away")
	}

	// Stopped turns and agent-message-only turns must NOT buzz the phone even when away.
	notifyMacRelayTurn("owner-1", "proj-alpha", "conv-1", "running", "idle", crewRelayTurnMeta{
		outcome:   "stopped",
		macActive: boolPtr(false),
	})
	notifyMacRelayTurn("owner-1", "proj-alpha", "conv-1", "running", "idle", crewRelayTurnMeta{
		outcome:              "completed",
		agentMessageOnlyTurn: true,
		macActive:            boolPtr(false),
	})
	// Idle -> idle sends nothing.
	notifyMacRelayTurn("owner-1", "proj-alpha", "conv-1", "idle", "idle", crewRelayTurnMeta{macActive: boolPtr(false)})
	select {
	case extra := <-notifyQueue:
		t.Fatalf("unexpected notification on stopped/agent-message-only/idle: %+v", extra)
	default:
	}

	// Verify notifySend skips Mac devices and desktop livefeed sound alerts when webOnly=true, and respects NeedsMeOff.
	const macDevice = "mac-device-1"
	ch, stop := notifyStreamListen(macDevice)
	defer stop()
	sub := livefeed.Default.Subscribe()
	defer livefeed.Default.Unsubscribe(sub)
	sub.Drain()

	if err := writeNotifyRecord(notifyRecord{
		UserID: "owner-1",
		Devices: []notifyDevice{{
			ID:   macDevice,
			Kind: notifyKindMac,
		}},
	}); err != nil {
		t.Fatal(err)
	}

	api := &StreamingAPI{}
	api.notifySend(t.Context(), notifyJob{
		event:   notifyEventNeedsYou,
		session: "paired-mac-proj-alpha",
		direct: []notifyDirect{{
			user:    "owner-1",
			webOnly: true,
			msg:     notifyMessage{Title: "Mac needs you", Body: "Waiting", Route: "/projects/proj-alpha?mobile_tab=needs"},
		}},
	})
	select {
	case got := <-ch:
		t.Fatalf("webOnly direct notification leaked to Mac stream: %+v", got)
	default:
	}
	if notices, _ := sub.Drain(); len(notices) != 0 {
		t.Fatalf("webOnly direct notification leaked sound_alert to livefeed: %+v", notices)
	}

	// When webOnly=false and NeedsMeOff=true, Needs-you is suppressed even for Mac devices.
	if err := writeNotifyRecord(notifyRecord{
		UserID: "owner-1",
		Prefs:  notifyPrefs{NeedsMeOff: true},
		Devices: []notifyDevice{{
			ID:   macDevice,
			Kind: notifyKindMac,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	api.notifySend(t.Context(), notifyJob{
		event:   notifyEventNeedsYou,
		session: "team-need:proj-alpha",
		direct: []notifyDirect{{
			user: "owner-1",
			msg:  notifyMessage{Title: "Agent needs you", Body: "Tap", Route: "/projects/proj-alpha?mobile_tab=needs"},
		}},
	})
	select {
	case got := <-ch:
		t.Fatalf("NeedsMeOff did not suppress direct needs_you notification: %+v", got)
	default:
	}

	// When NeedsMeOff=false and webOnly=false, Mac stream receives it.
	if err := writeNotifyRecord(notifyRecord{
		UserID: "owner-1",
		Devices: []notifyDevice{{
			ID:   macDevice,
			Kind: notifyKindMac,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	api.notifySend(t.Context(), notifyJob{
		event:   notifyEventNeedsYou,
		session: "team-need:proj-alpha",
		direct: []notifyDirect{{
			user: "owner-1",
			msg:  notifyMessage{Title: "Agent needs you", Body: "Tap", Route: "/projects/proj-alpha?mobile_tab=needs"},
		}},
	})
	select {
	case got := <-ch:
		if got.Event != notifyEventNeedsYou || got.Route != "/projects/proj-alpha?mobile_tab=needs" {
			t.Fatalf("unexpected delivered message: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("expected Mac device to receive non-webOnly needs_you notification")
	}
	if notices, _ := sub.Drain(); len(notices) == 0 || notices[0].Kind != livefeed.SoundAlert {
		t.Fatalf("expected non-webOnly direct needs_you notification to emit sound_alert, got %+v", notices)
	}
}

func TestNotifyTeamNeedCreated(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	drainNotifyQueue()
	t.Cleanup(drainNotifyQueue)

	notifyTeamNeedCreated("person-2", "crew-beta", "msg-need-1", "Release Helper")
	select {
	case job := <-notifyQueue:
		if job.event != notifyEventNeedsYou {
			t.Fatalf("event = %q, want %q", job.event, notifyEventNeedsYou)
		}
		if job.session != "team-need:crew-beta:msg-need-1" || job.teamNeedID != "msg-need-1" {
			t.Fatalf("unexpected team need session/id: session=%q id=%q", job.session, job.teamNeedID)
		}
		if len(job.direct) != 1 || job.direct[0].user != "person-2" || job.direct[0].webOnly {
			t.Fatalf("unexpected direct target: %+v", job.direct)
		}
		msg := job.direct[0].msg
		if !strings.HasPrefix(msg.Title, "Release Helper needs you") {
			t.Fatalf("unexpected title: %q", msg.Title)
		}
		if msg.Route != "/projects/crew-beta?mobile_tab=needs" {
			t.Fatalf("route = %q, want /projects/crew-beta?mobile_tab=needs", msg.Route)
		}
	case <-time.After(time.Second):
		t.Fatal("expected team need notification to be enqueued")
	}
}

func TestDesktopCrewChangesRelayReadOnly(t *testing.T) {
	// Verify query allowlisting drops non-read parameters such as workspace_path or commit message.
	raw := url.Values{
		"op":             []string{"diff"},
		"repo":           []string{"sub"},
		"file":           []string{"main.go"},
		"workspace_path": []string{"/etc/passwd"},
		"message":        []string{"should-drop"},
	}
	filtered := crewChatChangesQuery(raw)
	if filtered.Get("op") != "diff" || filtered.Get("repo") != "sub" || filtered.Get("file") != "main.go" {
		t.Fatalf("allowed query keys lost: %v", filtered)
	}
	if filtered.Get("workspace_path") != "" || filtered.Get("message") != "" {
		t.Fatalf("disallowed query keys were forwarded: %v", filtered)
	}

	// Verify crewSyncRoots failure returns 403 and disallowed ops are rejected before hitting git.
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("DEFAULT_USER_ID", "owner")
	api := &StreamingAPI{}
	denied := api.desktopCrewChanges(t.Context(), &UserClaims{UserID: "other", Username: "other"}, "missing-project", crewChatCall{
		ID:        "c1",
		Operation: "changes",
		Query:     url.Values{"op": []string{"status"}},
	})
	if denied.Status != 403 {
		t.Fatalf("missing/unauthorized project status = %d, want 403", denied.Status)
	}
}

func TestCollectActiveSessionsIncludesOwnerMacRelayTurns(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	drainNotifyQueue()
	t.Cleanup(func() {
		crewRelayStreams.clearRunning("owner-a", "proj-mac")
		crewRelayStreams.clearRunning("owner-b", "proj-other")
		drainNotifyQueue()
	})

	crewRelayStreams.setTurnState("owner-a", "proj-mac", "conv-run", "running")
	crewRelayStreams.setTurnState("owner-a", "proj-mac", "conv-wait", "waiting")
	crewRelayStreams.setTurnState("owner-b", "proj-other", "conv-foreign", "running")

	api := &StreamingAPI{}
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner-a", Username: "owner-a"})
	sessions := api.collectActiveSessions(ctx)

	var foundRun, foundWait bool
	for _, s := range sessions {
		if s.SessionID == crewChatSessionID("proj-other", "conv-foreign") {
			t.Fatalf("leaked another owner's Mac relay turn: %+v", s)
		}
		if s.SessionID == crewChatSessionID("proj-mac", "conv-run") {
			foundRun = true
			if s.Status != "running" || s.NeedsUserInput || s.RuntimeState == nil || s.RuntimeState.Phase != runtimePhaseRunning {
				t.Fatalf("unexpected running session: %+v", s)
			}
		}
		if s.SessionID == crewChatSessionID("proj-mac", "conv-wait") {
			foundWait = true
			if !s.NeedsUserInput || s.RuntimeState == nil || s.RuntimeState.Phase != runtimePhaseWaiting || !s.RuntimeState.WaitingForUser {
				t.Fatalf("unexpected waiting session: %+v", s)
			}
		}
	}
	if !foundRun || !foundWait {
		t.Fatalf("expected both running (%t) and waiting (%t) owner Mac relay turns in collectActiveSessions", foundRun, foundWait)
	}

	crewRelayStreams.clearRunning("owner-a", "proj-mac")
	after := api.collectActiveSessions(ctx)
	for _, s := range after {
		if s.CrewProjectID == "proj-mac" {
			t.Fatalf("expected cleared Mac relay turn to disappear, got %+v", s)
		}
	}
}

func TestCollectActiveSessionsIncludesOwnerMacRecentlyFinishedTurns(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	drainNotifyQueue()
	t.Cleanup(func() {
		crewRelayStreams.forget("owner-a", "proj-alpha")
		crewRelayStreams.forget("owner-a", "proj-beta")
		crewRelayStreams.forget("owner-b", "proj-foreign")
		drainNotifyQueue()
	})

	// Cross-project completed turn with rich metadata.
	crewRelayStreams.setTurnStateWithMeta("owner-a", "proj-alpha", "conv-ok", "running", crewRelayTurnMeta{
		agentName: "Mobile & Remote Control",
	})
	crewRelayStreams.setTurnStateWithMeta("owner-a", "proj-alpha", "conv-ok", "idle", crewRelayTurnMeta{
		agentName: "Mobile & Remote Control",
		outcome:   "completed",
		lastLine:  "Published mockup for review.",
		turnCount: 4,
		costUSD:   0.18,
	})

	// Second project failed turn.
	crewRelayStreams.setTurnStateWithMeta("owner-a", "proj-beta", "conv-fail", "running", crewRelayTurnMeta{
		agentName: "Deploy Watcher",
	})
	crewRelayStreams.setTurnStateWithMeta("owner-a", "proj-beta", "conv-fail", "idle", crewRelayTurnMeta{
		agentName: "Deploy Watcher",
		outcome:   "failed",
		lastLine:  "Build exited with status 1.",
		turnCount: 2,
	})

	// Foreign user's finished turn must never leak.
	crewRelayStreams.setTurnState("owner-b", "proj-foreign", "conv-secret", "running")
	crewRelayStreams.setTurnStateWithMeta("owner-b", "proj-foreign", "conv-secret", "idle", crewRelayTurnMeta{
		agentName: "Secret Agent",
		lastLine:  "Private summary",
	})

	// Disconnected running turn must NOT fabricate a finished turn.
	crewRelayStreams.setTurnState("owner-a", "proj-beta", "conv-drop", "running")
	crewRelayStreams.clearRunning("owner-a", "proj-beta")

	api := &StreamingAPI{}
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner-a", Username: "owner-a"})
	sessions := api.collectActiveSessions(ctx)

	var foundOK, foundFail bool
	for _, s := range sessions {
		if s.SessionID == crewChatSessionID("proj-foreign", "conv-secret") {
			t.Fatalf("leaked foreign owner's finished Mac turn: %+v", s)
		}
		if s.SessionID == crewChatSessionID("proj-beta", "conv-drop") {
			t.Fatalf("disconnect fabricated a recently finished turn: %+v", s)
		}
		if s.SessionID == crewChatSessionID("proj-alpha", "conv-ok") {
			foundOK = true
			if s.Status != "completed" || s.DisplayStatus != "idle" || s.Title != "Mobile & Remote Control" || s.LastLine != "Published mockup for review." || s.TurnCount != 4 || s.CostUSD != 0.18 {
				t.Fatalf("unexpected completed Mac session: %+v", s)
			}
			if s.RuntimeState == nil || s.RuntimeState.Phase != runtimePhaseCompleted || s.RuntimeState.CompletedAt == nil {
				t.Fatalf("expected completed RuntimeState with CompletedAt, got %+v", s.RuntimeState)
			}
		}
		if s.SessionID == crewChatSessionID("proj-beta", "conv-fail") {
			foundFail = true
			if s.Status != "failed" || s.Title != "Deploy Watcher" || s.LastLine != "Build exited with status 1." || s.TurnCount != 2 {
				t.Fatalf("unexpected failed Mac session: %+v", s)
			}
			if s.RuntimeState == nil || s.RuntimeState.Phase != runtimePhaseFailed || s.RuntimeState.CompletedAt == nil {
				t.Fatalf("expected failed RuntimeState with CompletedAt, got %+v", s.RuntimeState)
			}
		}
	}
	if !foundOK || !foundFail {
		t.Fatalf("expected both completed (%t) and failed (%t) cross-project Mac turns", foundOK, foundFail)
	}

	// Starting a new turn clears finishedAt and returns status=running.
	crewRelayStreams.setTurnStateWithMeta("owner-a", "proj-alpha", "conv-ok", "running", crewRelayTurnMeta{
		agentName: "Mobile & Remote Control",
	})
	for _, s := range api.collectActiveSessions(ctx) {
		if s.SessionID == crewChatSessionID("proj-alpha", "conv-ok") {
			if s.Status != "running" || s.RuntimeState == nil || s.RuntimeState.Phase != runtimePhaseRunning || s.RuntimeState.CompletedAt != nil {
				t.Fatalf("restarted turn should clear CompletedAt and return running, got %+v", s)
			}
		}
	}
}

func TestCrewEventsLastLineStripsNextBlockAndCodeFences(t *testing.T) {
	withNext := `{"events":[
		{"type":"user_message","data":{"data":{"content":"Fix mobile cards"}}},
		{"type":"unified_completion","data":{"data":{"final_result":"Merged PR #123 and verified routes.\n\n` + "```" + `next\n{\"summary\":\"Done\",\"question\":\"Deploy now?\",\"options\":[\"Yes\",\"Later\"]}\n` + "```" + `"}}}
	]}`
	if got := crewEventsLastLine([]byte(withNext)); got != "Merged PR #123 and verified routes." {
		t.Fatalf("expected real reply without next fence, got %q", got)
	}

	withCodeFence := `{"events":[
		{"type":"llm_generation_end","data":{"data":{"content":"## Updated routing\n- Routed Open chat via openAgentTab\n` + "```" + `ts\nopenAgentTab(id)\n` + "```" + `"}}}
	]}`
	if got := crewEventsLastLine([]byte(withCodeFence)); got != "Updated routing Routed Open chat via openAgentTab openAgentTab(id)" {
		t.Fatalf("expected readable llm_generation_end preview without fences, got %q", got)
	}

	assistantMsg := `{"events":[
		{"type":"assistant_message","data":{"content":"Ready for your review."}},
		{"type":"conversation_end","data":{"content":"` + "```" + `"}}
	]}`
	if got := crewEventsLastLine([]byte(assistantMsg)); got != "Ready for your review." {
		t.Fatalf("expected fallback to earlier readable assistant_message when trailing event is fence-only, got %q", got)
	}

	preview, nextPrompt, hasNext := crewEventsSummary([]byte(withNext))
	if preview != "Merged PR #123 and verified routes." || nextPrompt != "Deploy now?" || !hasNext {
		t.Fatalf("crewEventsSummary(withNext) = (%q, %q, %t), want (preview, 'Deploy now?', true)", preview, nextPrompt, hasNext)
	}
	if _, _, hasNext := crewEventsSummary([]byte(withCodeFence)); hasNext {
		t.Fatal("ordinary code fence must not trigger hasNextSteps")
	}
}

func TestRichMobilePushSnippetsRoutesAndBurstDedup(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	drainNotifyQueue()
	t.Cleanup(drainNotifyQueue)

	// 1. Markdown/link/next-block stripping and truncation.
	rawReply := "## Update\n- Shipped **PR #6892** in [notes.md](file:///Users/demo/notes.md) with `renotify: true`.\n\n```next\n{\"summary\":\"All set\",\"question\":\"Restart Mac backend now?\",\"options\":[\"Yes\",\"Later\"]}\n```"
	if got := cleanNotificationSnippet(rawReply, 140); got != "Update Shipped PR #6892 in notes.md with renotify: true." {
		t.Fatalf("cleanNotificationSnippet = %q", got)
	}
	q, summary, ok := extractNextFenceCard(rawReply)
	if !ok || q != "Restart Mac backend now?" || summary != "All set" {
		t.Fatalf("extractNextFenceCard = (%q, %q, %t)", q, summary, ok)
	}

	// 2. Waiting approval includes cleaned prompt and opens needs tab with agent pre-selected.
	notifyMacRelayTurn("member-1", "proj-team", "conv-a", "running", "waiting", crewRelayTurnMeta{
		tabID:     "tab-mobile",
		agentName: "Mobile & Remote Control",
		prompt:    "Allow command: `./deploy.sh verify`",
		macActive: boolPtr(false),
	})
	select {
	case job := <-notifyQueue:
		msg := job.direct[0].msg
		if !strings.HasPrefix(msg.Title, "Mobile & Remote Control needs you") {
			t.Fatalf("waiting title = %q", msg.Title)
		}
		if msg.Body != "Allow command: ./deploy.sh verify" {
			t.Fatalf("waiting body = %q", msg.Body)
		}
		if msg.Route != "/projects/proj-team?agent=mac-member-1-tab-mobile&mobile_tab=needs" {
			t.Fatalf("waiting route = %q", msg.Route)
		}
	case <-time.After(time.Second):
		t.Fatal("expected waiting push")
	}

	// 3. Finished reply with snippet uses compact title, cleaned snippet body, and direct chat route.
	notifyMacRelayTurn("member-1", "proj-team", "conv-a", "running", "idle", crewRelayTurnMeta{
		tabID:     "tab-mobile",
		agentName: "Mobile & Remote Control",
		outcome:   "completed",
		lastLine:  "Merged **PR #6892** and updated [notes.md](file:///demo/notes.md).",
		macActive: boolPtr(false),
	})
	select {
	case job := <-notifyQueue:
		msg := job.direct[0].msg
		if !strings.HasPrefix(msg.Title, "Mobile & Remote Control") || strings.Contains(msg.Title, "finished") {
			t.Fatalf("expected compact snippet title, got %q", msg.Title)
		}
		if msg.Body != "Merged PR #6892 and updated notes.md." {
			t.Fatalf("finished body = %q", msg.Body)
		}
		if msg.Route != "/projects/proj-team?agent=mac-member-1-tab-mobile&mobile_tab=chat" {
			t.Fatalf("finished route = %q", msg.Route)
		}
	case <-time.After(time.Second):
		t.Fatal("expected finished push")
	}

	// 4. Rapid duplicate finished push on the same (owner, session) within 15s is suppressed.
	notifyMacRelayTurn("member-1", "proj-team", "conv-a", "running", "idle", crewRelayTurnMeta{
		tabID:     "tab-mobile",
		agentName: "Mobile & Remote Control",
		outcome:   "completed",
		lastLine:  "Second flicker right after.",
		macActive: boolPtr(false),
	})
	select {
	case extra := <-notifyQueue:
		t.Fatalf("expected rapid duplicate finished push to be suppressed, got %+v", extra)
	default:
	}

	// 5. Next-step turn on a different chat sends the ```next question in the body and opens that chat.
	notifyMacRelayTurn("member-1", "proj-team", "conv-b", "running", "idle", crewRelayTurnMeta{
		tabID:        "main",
		agentName:    "Main",
		outcome:      "completed",
		hasNextSteps: true,
		prompt:       "Which rollout option should I run?",
		lastLine:     "Prepared both options.",
		macActive:    boolPtr(false),
	})
	select {
	case job := <-notifyQueue:
		msg := job.direct[0].msg
		if msg.Body != "Which rollout option should I run?" {
			t.Fatalf("next-steps body = %q", msg.Body)
		}
		if msg.Route != "/projects/proj-team?agent=mac-member-1-mac-main&mobile_tab=chat" {
			t.Fatalf("next-steps main route = %q", msg.Route)
		}
	case <-time.After(time.Second):
		t.Fatal("expected next-steps push on conv-b")
	}

	// 6. Failed turn on conv-a is never suppressed by the finished burst window.
	notifyMacRelayTurn("member-1", "proj-team", "conv-a", "running", "idle", crewRelayTurnMeta{
		tabID:     "tab-mobile",
		agentName: "Mobile & Remote Control",
		outcome:   "failed",
		lastLine:  "Build failed on go vet.",
		macActive: boolPtr(false),
	})
	select {
	case job := <-notifyQueue:
		msg := job.direct[0].msg
		if job.event != notifyEventFailed || msg.Body != "Build failed on go vet." {
			t.Fatalf("failed push = %+v", msg)
		}
		if msg.Route != "/projects/proj-team?agent=mac-member-1-tab-mobile&mobile_tab=chat" {
			t.Fatalf("failed route = %q", msg.Route)
		}
	case <-time.After(time.Second):
		t.Fatal("expected failed push not to be suppressed by finished burst window")
	}

	// 7. Server-side notifyText and notifyChatRouteForEvent helpers.
	title, body := notifyText(notifyEventFinished, notifyChat{agent: "Release Helper", crew: "Demo"}, "Deployed **v2** successfully.", false, 2)
	if title != "Release Helper · Demo" || body != "Deployed v2 successfully." {
		t.Fatalf("notifyText finished = (%q, %q)", title, body)
	}
	if got := notifyChatRouteForEvent("crew-1", "crew-1:chat:helper", notifyEventFinished); got != "/projects/crew-1?agent=helper&mobile_tab=chat" {
		t.Fatalf("notifyChatRouteForEvent finished = %q", got)
	}
	if got := notifyChatRouteForEvent("crew-1", "crew-1:chat:helper", notifyEventNeedsYou); got != "/projects/crew-1?agent=helper&mobile_tab=needs" {
		t.Fatalf("notifyChatRouteForEvent needs_you = %q", got)
	}
}

func TestDesktopMacPresenceAndRelayActiveSuppression(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	drainNotifyQueue()
	t.Cleanup(drainNotifyQueue)

	// 1. IOHIDSystem HIDIdleTime parsing and threshold logic.
	sample := `    | |   "HIDIdleTime" = 45000000000`
	idle, ok := parseIOHIDIdleTime(sample)
	if !ok || idle != 45*time.Second {
		t.Fatalf("parseIOHIDIdleTime = (%v, %t), want (45s, true)", idle, ok)
	}
	origIdleFn := macSystemIdleFn
	t.Cleanup(func() {
		macSystemIdleFn = origIdleFn
		resetMacIdleCache()
	})
	macSystemIdleFn = func(context.Context) (time.Duration, bool) { return 30 * time.Second, true }
	resetMacIdleCache()
	if !desktopUserActiveOnMac(t.Context()) {
		t.Fatal("expected active when HIDIdleTime=30s")
	}
	macSystemIdleFn = func(context.Context) (time.Duration, bool) { return 3 * time.Minute, true }
	resetMacIdleCache()
	if desktopUserActiveOnMac(t.Context()) {
		t.Fatal("expected away when HIDIdleTime=3m")
	}

	// 2. Relay socket ping updates server-side Mac presence, suppressing web push while keeping Mac stream working.
	api := &StreamingAPI{}
	sock := &crewMacSocket{
		owner:  "presence-owner",
		device: "mac-presence-test",
		send:   func(crewRelayMessage) error { return nil },
		twins:  map[string]string{},
	}
	crewMacSockets.Lock()
	crewMacSockets.byDevice[sock.device] = sock
	crewMacSockets.Unlock()
	t.Cleanup(func() {
		crewMacSockets.Lock()
		delete(crewMacSockets.byDevice, sock.device)
		crewMacSockets.Unlock()
	})

	api.crewRelayHandle(t.Context(), sock, crewRelayMessage{Type: "ping", MacActive: boolPtr(true)})
	if !crewUserActiveOnMac("presence-owner") {
		t.Fatal("expected crewUserActiveOnMac=true after ping with mac_active=true")
	}
	// notifyMacRelayTurn with nil meta.macActive falls back to crewUserActiveOnMac and stays quiet.
	notifyMacRelayTurn("presence-owner", "proj-alpha", "conv-1", "running", "waiting", crewRelayTurnMeta{agentName: "Agent"})
	select {
	case extra := <-notifyQueue:
		t.Fatalf("expected relay turn push suppressed while socket reports mac_active=true, got %+v", extra)
	default:
	}

	// Mac stream device still receives alerts while Mac is active, while web device is skipped.
	const macDevice = "mac-presence-stream"
	ch, stop := notifyStreamListen(macDevice)
	defer stop()
	if err := writeNotifyRecord(notifyRecord{
		UserID: "presence-owner",
		Devices: []notifyDevice{
			{ID: macDevice, Kind: notifyKindMac},
			{ID: "phone-web-1", Kind: notifyKindWeb, Endpoint: "https://web.push.apple.com/test"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	api.notifyDeliver(t.Context(), "presence-owner", notifyDevice{ID: macDevice, Kind: notifyKindMac}, notifyJob{event: notifyEventNeedsYou, session: "s1"}, notifyMessage{Title: "Need you"})
	select {
	case <-ch:
	default:
		t.Fatal("expected Mac device stream to still receive alert when mac_active=true")
	}
	// Web device with bogus endpoint would error if attempted; skipping mac_active prevents any HTTP call.
	api.notifyDeliver(t.Context(), "presence-owner", notifyDevice{ID: "phone-web-1", Kind: notifyKindWeb, Endpoint: "https://127.0.0.1:1/never-called"}, notifyJob{event: notifyEventNeedsYou, session: "s1"}, notifyMessage{Title: "Need you"})

	// Flip to away via ping -> crewUserActiveOnMac becomes false and waiting push fires.
	api.crewRelayHandle(t.Context(), sock, crewRelayMessage{Type: "ping", MacActive: boolPtr(false)})
	if crewUserActiveOnMac("presence-owner") {
		t.Fatal("expected crewUserActiveOnMac=false after ping with mac_active=false")
	}
	notifyMacRelayTurn("presence-owner", "proj-alpha", "conv-1", "running", "waiting", crewRelayTurnMeta{agentName: "Agent"})
	select {
	case job := <-notifyQueue:
		if job.event != notifyEventNeedsYou {
			t.Fatalf("expected needs_you push after mac_active=false, got %+v", job)
		}
	case <-time.After(time.Second):
		t.Fatal("expected needs_you push once Mac went away")
	}
}

func TestCrewAccessPageIncludesRemoteControlForOnlineProjects(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	t.Setenv("AGENTWORKS_STATE_DIR", stateRoot)
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	registry := newTestRegistry(t)
	prev := defaultProjectOwnersOverride
	defaultProjectOwnersOverride = registry
	t.Cleanup(func() { defaultProjectOwnersOverride = prev })
	if err := registry.Register(projectOwnerRecord{Product: "work", Folder: "online-proj-1", OwnerID: "owner-1", Shared: true, ProjectID: "online-proj-1"}); err != nil {
		t.Fatal(err)
	}

	hasRemoteTab := func(tabs []crewAccessTab) bool {
		for _, tab := range tabs {
			if tab.ID == "mac" && tab.Label == "Remote Control" && tab.Group == "online" {
				return true
			}
		}
		return false
	}

	// Owner of a server-hosted online project gets Remote Control (for pre-logged-in phone QR) alongside People & Artifacts.
	ownerReply := crewSyncReply{ProjectID: "online-proj-1", Place: "online", Role: "owner", AccessView: "server_crew"}
	crewAccessPage(&ownerReply)
	if !hasRemoteTab(ownerReply.AccessTabs) {
		t.Fatalf("owner online project missing Remote Control tab: %+v", ownerReply.AccessTabs)
	}
	if !ownerReply.AccessCoOwners || !ownerReply.AccessLaptop {
		t.Fatalf("expected AccessCoOwners=true and AccessLaptop=true, got coOwners=%v laptop=%v", ownerReply.AccessCoOwners, ownerReply.AccessLaptop)
	}
	if ownerReply.AccessMac != nil {
		t.Fatalf("online server project should not fabricate AccessMac card: %+v", ownerReply.AccessMac)
	}

	// Co-owner gets Remote Control + People without owner laptop access.
	coOwnerReply := crewSyncReply{ProjectID: "online-proj-1", Place: "online", Role: "co_owner", AccessView: "server_crew"}
	crewAccessPage(&coOwnerReply)
	if !hasRemoteTab(coOwnerReply.AccessTabs) {
		t.Fatalf("co-owner online project missing Remote Control tab: %+v", coOwnerReply.AccessTabs)
	}
	if !coOwnerReply.AccessCoOwners || coOwnerReply.AccessLaptop {
		t.Fatalf("expected AccessCoOwners=true and AccessLaptop=false for co-owner, got coOwners=%v laptop=%v", coOwnerReply.AccessCoOwners, coOwnerReply.AccessLaptop)
	}

	// Team member gets Remote Control alongside Team & Artifacts.
	memberReply := crewSyncReply{ProjectID: "team-proj-1", Place: "online", Role: "member", AccessView: "team"}
	crewAccessPage(&memberReply)
	if !hasRemoteTab(memberReply.AccessTabs) {
		t.Fatalf("team member missing Remote Control tab: %+v", memberReply.AccessTabs)
	}

	// Summary-only viewers (ProjectUser / shared ask-only) do not gain access tabs.
	summaryReply := crewSyncReply{ProjectID: "online-proj-1", Place: "online", Role: "user", AccessView: "summary"}
	crewAccessPage(&summaryReply)
	if len(summaryReply.AccessTabs) != 0 {
		t.Fatalf("summary-only viewer should have no access tabs, got %+v", summaryReply.AccessTabs)
	}
}
