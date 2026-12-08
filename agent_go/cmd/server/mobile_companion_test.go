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

	// Transition running -> waiting enqueues a privacy-safe Needs-you webOnly notification.
	notifyMacRelayTurn("owner-1", "proj-alpha", "conv-1", "running", "waiting")
	select {
	case job := <-notifyQueue:
		if job.event != notifyEventNeedsYou {
			t.Fatalf("event = %q, want %q", job.event, notifyEventNeedsYou)
		}
		if len(job.direct) != 1 || !job.direct[0].webOnly || job.direct[0].user != "owner-1" {
			t.Fatalf("unexpected direct target: %+v", job.direct)
		}
		if job.direct[0].msg.Route != "/projects/proj-alpha?mobile_tab=needs" {
			t.Fatalf("route = %q, want /projects/proj-alpha?mobile_tab=needs", job.direct[0].msg.Route)
		}
	case <-time.After(time.Second):
		t.Fatal("expected needs_you notification on running -> waiting")
	}

	// Duplicate waiting -> waiting must not re-notify.
	notifyMacRelayTurn("owner-1", "proj-alpha", "conv-1", "waiting", "waiting")
	select {
	case extra := <-notifyQueue:
		t.Fatalf("unexpected duplicate notification on waiting -> waiting: %+v", extra)
	default:
	}

	// Transition running -> idle must NOT enqueue a finished push (avoids buzzing the phone on every Mac turn).
	notifyMacRelayTurn("owner-1", "proj-alpha", "conv-1", "running", "idle")
	select {
	case extra := <-notifyQueue:
		t.Fatalf("unexpected finished notification on running -> idle: %+v", extra)
	default:
	}

	// Idle -> idle sends nothing.
	notifyMacRelayTurn("owner-1", "proj-alpha", "conv-1", "idle", "idle")
	select {
	case extra := <-notifyQueue:
		t.Fatalf("unexpected notification on idle -> idle: %+v", extra)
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

	notifyTeamNeedCreated("person-2", "crew-beta", "Release Helper")
	select {
	case job := <-notifyQueue:
		if job.event != notifyEventNeedsYou {
			t.Fatalf("event = %q, want %q", job.event, notifyEventNeedsYou)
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
}
