package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// #6375: a failed/timed-out operation=tabs read must back off per (person, project)
// instead of hammering the relay socket on every Team poll, log backoff transitions
// via logOnChange (not once per poll), and clear backoff immediately on reconnect.
func TestCrewMacTabsBacksOffOnFailureAndRecoversOnReconnect(t *testing.T) {
	person, project, pair := "owner-6375", "proj-6375", "pair-6375"
	cacheKey := project + "\x00" + person
	backoffKey := crewMacTabsBackoffKey(person)

	origSteps := crewMacTabsBackoffSteps
	crewMacTabsBackoffSteps = []time.Duration{time.Hour, 2 * time.Hour}
	t.Cleanup(func() {
		crewMacTabsBackoffSteps = origSteps
		crewMacTabsFailures.Delete(backoffKey)
		crewMacTabsPersonSlots.Delete(backoffKey)
		crewMacTeamTabsCache.Delete(cacheKey)
		crewMacTabsRefreshing.Delete(cacheKey)
		logOnChangeLast.Delete(crewMacTabsBackoffLogKey(person))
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
	crewMacTeamTabsCache.Store(cacheKey, crewMacTeamTabsRead{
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
	clearCrewMacTabsBackoff(person, "reconnect")
	if crewMacTabsBackedOff(person, time.Now()) {
		t.Fatal("backoff survived reconnect clear")
	}
	if !strings.Contains(buf.String(), "[CREW_MAC_TABS] event=recovered") {
		t.Fatalf("expected recovery log, got:\n%s", buf.String())
	}
}

// #6375: when one person has 10+ projects bound to the same Mac relay socket,
// (1) concurrent tabs probes are capped per person (never a 10-way simultaneous wave), and
// (2) a failure on one project immediately backs off all sibling projects for that person.
func TestCrewMacTabsPerPersonBackoffAndConcurrencyCapStopsMultiProjectStorm(t *testing.T) {
	person := "owner-6375-multi"
	backoffKey := crewMacTabsBackoffKey(person)

	origSteps := crewMacTabsBackoffSteps
	crewMacTabsBackoffSteps = []time.Duration{time.Hour, 2 * time.Hour}
	t.Cleanup(func() {
		crewMacTabsBackoffSteps = origSteps
		crewMacTabsFailures.Delete(backoffKey)
		crewMacTabsPersonSlots.Delete(backoffKey)
		logOnChangeLast.Delete(crewMacTabsBackoffLogKey(person))
		for i := range 10 {
			p := fmt.Sprintf("proj-multi-%d", i)
			k := p + "\x00" + person
			crewMacTeamTabsCache.Delete(k)
			crewMacTabsRefreshing.Delete(k)
		}
	})

	twins := map[string]string{}
	for i := range 10 {
		p := fmt.Sprintf("proj-multi-%d", i)
		twins[p] = fmt.Sprintf("pair-multi-%d", i)
		crewMacTeamTabsCache.Store(p+"\x00"+person, crewMacTeamTabsRead{
			at:   time.Now().Add(-time.Minute),
			tabs: []crewMacTeamTab{{Person: person, Tab: "t1"}},
		})
	}

	var (
		inFlight    atomic.Int32
		maxInFlight atomic.Int32
		totalCalls  atomic.Int32
		releaseMu   sync.Mutex
		releaseCh   = make(chan struct{})
		entered     = make(chan struct{}, 10)
	)
	sock := &crewMacSocket{
		owner:      person,
		device:     "dev-6375-multi",
		name:       "BusyMac",
		twins:      twins,
		pending:    map[string]chan crewChatResult{},
		dispatched: map[string]chan struct{}{},
		lastSeen:   time.Now(),
	}
	sock.send = func(msg crewRelayMessage) error {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		totalCalls.Add(1)
		entered <- struct{}{}
		go func() {
			<-releaseCh
			inFlight.Add(-1)
			sock.mu.Lock()
			ch := sock.pending[msg.Call.ID]
			sock.mu.Unlock()
			if ch != nil {
				ch <- crewChatResult{ID: msg.Call.ID, Status: http.StatusGatewayTimeout, Body: json.RawMessage(`{"error":"timeout"}`)}
			}
		}()
		return nil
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

	// Trigger all 10 projects in parallel: only crewMacTabsMaxInFlightPerPerson (2) may enter.
	for i := range 10 {
		p := fmt.Sprintf("proj-multi-%d", i)
		tabs, ok := readPersonMacTabsWithPair(context.Background(), person, p, twins[p], true)
		if !ok || len(tabs) != 1 {
			t.Fatalf("project %s lost cached tabs: ok=%t len=%d", p, ok, len(tabs))
		}
	}
	for range crewMacTabsMaxInFlightPerPerson {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for bounded tabs probes to start")
		}
	}
	time.Sleep(25 * time.Millisecond)
	if got := maxInFlight.Load(); got > crewMacTabsMaxInFlightPerPerson {
		t.Fatalf("max concurrent tabs probes for one person = %d, want <= %d", got, crewMacTabsMaxInFlightPerPerson)
	}
	if got := totalCalls.Load(); got != crewMacTabsMaxInFlightPerPerson {
		t.Fatalf("total tabs calls started across 10 projects = %d, want %d", got, crewMacTabsMaxInFlightPerPerson)
	}

	// Release the in-flight probes as 504 timeouts: shared per-person backoff must block all 10 projects.
	releaseMu.Lock()
	close(releaseCh)
	releaseMu.Unlock()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !crewMacTabsBackedOff(person, time.Now()) {
		time.Sleep(10 * time.Millisecond)
	}
	if !crewMacTabsBackedOff(person, time.Now()) {
		t.Fatal("expected shared per-person backoff after probe timeout")
	}

	// Wait for both in-flight probes to finish cleanup, then poll all 10 projects again: 0 new calls.
	for time.Now().Before(deadline) && inFlight.Load() > 0 {
		time.Sleep(10 * time.Millisecond)
	}
	beforeCalls := totalCalls.Load()
	for i := range 10 {
		p := fmt.Sprintf("proj-multi-%d", i)
		tabs, ok := readPersonMacTabsWithPair(context.Background(), person, p, twins[p], true)
		if !ok || len(tabs) != 1 {
			t.Fatalf("project %s lost cached tabs during backoff", p)
		}
	}
	time.Sleep(25 * time.Millisecond)
	if afterCalls := totalCalls.Load(); afterCalls != beforeCalls {
		t.Fatalf("sibling projects fired %d extra tabs calls during per-person backoff", afterCalls-beforeCalls)
	}
	if !strings.Contains(buf.String(), "[CREW_MAC_TABS] event=backoff") || !strings.Contains(buf.String(), "scope=person") {
		t.Fatalf("expected scope=person backoff log, got:\n%s", buf.String())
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
