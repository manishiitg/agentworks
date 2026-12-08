package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// #6375: a failed/timed-out operation=tabs read must back off per (person, project)
// instead of hammering the relay socket on every Team poll, log backoff transitions
// via logOnChange (not once per poll), and clear backoff immediately on reconnect.
func TestCrewMacTabsBacksOffOnFailureAndRecoversOnReconnect(t *testing.T) {
	person, project, pair := "owner-6375", "proj-6375", "pair-6375"
	key := crewMacTabsBackoffKey(project, person)

	origSteps := crewMacTabsBackoffSteps
	crewMacTabsBackoffSteps = []time.Duration{time.Hour, 2 * time.Hour}
	t.Cleanup(func() {
		crewMacTabsBackoffSteps = origSteps
		crewMacTabsFailures.Delete(key)
		crewMacTeamTabsCache.Delete(key)
		crewMacTabsRefreshing.Delete(key)
		logOnChangeLast.Delete(crewMacTabsBackoffLogKey(key))
	})

	var calls atomic.Int32
	sock := &crewMacSocket{
		owner:      person,
		device:     "dev-6375",
		name:       "TestMac",
		twins:      map[string]string{project: pair},
		pending:    map[string]chan crewChatResult{},
		dispatched: map[string]chan struct{}{},
		lastSeen:   time.Now(),
	}
	// Wire send to deliver a 500 ack so readPersonMacTabsNow fails immediately.
	sock.send = func(msg crewRelayMessage) error {
		calls.Add(1)
		sock.mu.Lock()
		ch := sock.pending[msg.Call.ID]
		sock.mu.Unlock()
		if ch != nil {
			ch <- crewChatResult{ID: msg.Call.ID, Status: http.StatusInternalServerError, Body: json.RawMessage(`{"error":"busy"}`)}
		}
		return nil
	}

	regKey := sock.owner + "/" + sock.device
	crewMacSockets.Lock()
	crewMacSockets.byDevice[regKey] = sock
	crewMacSockets.Unlock()
	t.Cleanup(func() { sock.unregister() })

	// Seed a stale cached list (>15s old) so readPersonMacTabsWithPair triggers refresh.
	crewMacTeamTabsCache.Store(key, crewMacTeamTabsRead{
		at:   time.Now().Add(-time.Minute),
		tabs: []crewMacTeamTab{{Person: person, Tab: "t1"}},
	})

	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	// First failed read puts (person, project) into backoff and logs once.
	if _, ok := readPersonMacTabsNow(context.Background(), person, project, pair, true); ok {
		t.Fatal("expected readPersonMacTabsNow to fail on 500")
	}
	if calls.Load() != 1 {
		t.Fatalf("calls after first failure = %d, want 1", calls.Load())
	}

	// Five subsequent Team polls must serve stale cached tabs and NOT fire more tabs calls or re-log.
	for i := 0; i < 5; i++ {
		tabs, ok := readPersonMacTabsWithPair(context.Background(), person, project, pair, true)
		if !ok || len(tabs) != 1 {
			t.Fatalf("poll %d lost cached tabs: ok=%t len=%d", i, ok, len(tabs))
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("polls during backoff fired extra tabs calls: got %d, want 1", calls.Load())
	}
	if count := strings.Count(buf.String(), "[CREW_MAC_TABS] event=backoff"); count != 1 {
		t.Fatalf("backoff log count = %d, want 1\nlogs:\n%s", count, buf.String())
	}

	// Reconnect clears backoff immediately; next successful read recovers.
	clearCrewMacTabsBackoff(person, project)
	if crewMacTabsBackedOff(key, time.Now()) {
		t.Fatal("backoff survived reconnect clear")
	}
	if !strings.Contains(buf.String(), "[CREW_MAC_TABS] event=recovered") {
		t.Fatalf("expected recovery log, got:\n%s", buf.String())
	}
}

// #6375: a parallel timeout burst counts as one wave (no false drop), an ack resets
// the counter, and repeated sequential timeout waves close and unregister a half-open
// relay socket with reason=command_timeout_dead_socket.
func TestClassifyCrewMacCommandErrorClosesHalfOpenSocketAfterRepeatedTimeouts(t *testing.T) {
	origThreshold := crewRelayDeadSocketTimeoutThreshold
	crewRelayDeadSocketTimeoutThreshold = 3
	t.Cleanup(func() { crewRelayDeadSocketTimeoutThreshold = origThreshold })

	var closed atomic.Bool
	sock := &crewMacSocket{
		owner:      "owner-dead-6375",
		device:     "dev-dead-6375",
		name:       "WedgedMac",
		twins:      map[string]string{"proj-1": "pair-1"},
		pending:    map[string]chan crewChatResult{},
		dispatched: map[string]chan struct{}{},
		lastSeen:   time.Now(),
		close:      func() { closed.Store(true) },
	}
	regKey := sock.owner + "/" + sock.device
	crewMacSockets.Lock()
	crewMacSockets.byDevice[regKey] = sock
	crewMacSockets.Unlock()
	t.Cleanup(func() { sock.unregister() })

	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	// Wave 1: two parallel commands that started together only count as 1 timeout wave.
	t0 := time.Now().Add(-10 * time.Second)
	res1 := classifyCrewMacCommandError(context.Background(), sock.owner, "proj-1", "tabs", sock, true, context.DeadlineExceeded, t0, "timeout")
	res1b := classifyCrewMacCommandError(context.Background(), sock.owner, "proj-2", "tabs", sock, true, context.DeadlineExceeded, t0, "timeout")
	if res1.Status != http.StatusGatewayTimeout || res1b.Status != http.StatusGatewayTimeout || closed.Load() {
		t.Fatalf("single parallel burst should not close socket: status=%d/%d closed=%t", res1.Status, res1b.Status, closed.Load())
	}

	// Wave 2 (started after wave 1): still below threshold (2 < 3).
	time.Sleep(2 * time.Millisecond)
	t1 := time.Now()
	res2 := classifyCrewMacCommandError(context.Background(), sock.owner, "proj-1", "tabs", sock, true, context.DeadlineExceeded, t1, "timeout")
	if res2.Status != http.StatusGatewayTimeout || closed.Load() {
		t.Fatalf("wave 2 closed prematurely: status=%d closed=%t", res2.Status, closed.Load())
	}

	// Wave 3 (started after wave 2): reaches threshold 3 -> closes & unregisters half-open socket with 503.
	time.Sleep(2 * time.Millisecond)
	t2 := time.Now()
	res3 := classifyCrewMacCommandError(context.Background(), sock.owner, "proj-1", "tabs", sock, true, context.DeadlineExceeded, t2, "timeout")
	if res3.Status != http.StatusServiceUnavailable {
		t.Fatalf("wave 3 status = %d, want 503", res3.Status)
	}
	if !closed.Load() {
		t.Fatal("expected half-open socket close() to be called on 3rd timeout wave")
	}
	if crewMacSocketFor(sock.owner, "proj-1", "pair-1") != nil {
		t.Fatal("half-open socket remained registered after closing")
	}
	if !strings.Contains(buf.String(), "reason=command_timeout_dead_socket") {
		t.Fatalf("expected reason=command_timeout_dead_socket in logs:\n%s", buf.String())
	}
}
