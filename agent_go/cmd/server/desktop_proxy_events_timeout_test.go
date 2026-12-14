package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
)

// #7049: /api/sessions/{id}/events and /api/crew-teams/{project}/events are
// JSON polling endpoints, not SSE streams. They must enforce
// desktopProxyResponseHeaderTimeout and unreachable cooldown instead of hanging
// indefinitely, while genuine streams remain exempt.
func TestDesktopProxySessionEventsBoundedAndStreamsExempt(t *testing.T) {
	desktopTestEnvironment(t)
	logs := captureLogs(t)
	oldHeaderTimeout := desktopProxyResponseHeaderTimeout
	oldCooldown := desktopProxyCooldown
	desktopProxyResponseHeaderTimeout = 80 * time.Millisecond
	desktopProxyCooldown = 2 * time.Second
	t.Cleanup(func() {
		desktopProxyResponseHeaderTimeout = oldHeaderTimeout
		desktopProxyCooldown = oldCooldown
		desktopProxyTransportMu.Lock()
		desktopProxyTransport = nil
		desktopProxyStreamTrans = nil
		desktopProxyTransportMu.Unlock()
		desktopProxyCooldownMu.Lock()
		desktopProxyUnreach = map[string]time.Time{}
		desktopProxyFailures = map[string]int{}
		desktopProxyProbing = map[string]bool{}
		desktopProxyLastOK = map[string]time.Time{}
		desktopProxyCooldownMu.Unlock()
	})

	// Classification checks: JSON /events polls vs genuine streams.
	plainReq := httptest.NewRequest(http.MethodGet, "/", nil)
	sseReq := httptest.NewRequest(http.MethodGet, "/", nil)
	sseReq.Header.Set("Accept", "text/event-stream")
	if isDesktopProxyStreamingRequest(plainReq, "/api/sessions/paired-mac-x/events", false) {
		t.Fatal("/api/sessions/{id}/events must NOT be classified as streaming")
	}
	if isDesktopProxyStreamingRequest(plainReq, "/api/crew-teams/proj-1/events", false) {
		t.Fatal("/api/crew-teams/{project}/events must NOT be classified as streaming")
	}
	for _, streamPath := range []string{"/api/events", "/api/external/v1/agents/events", "/api/sessions/paired-mac-x/events/stream"} {
		if !isDesktopProxyStreamingRequest(plainReq, streamPath, false) {
			t.Fatalf("%s must remain classified as streaming", streamPath)
		}
	}
	if !isDesktopProxyStreamingRequest(sseReq, "/api/live", false) {
		t.Fatal("Accept: text/event-stream must remain classified as streaming")
	}

	var pollHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/external/v1/agents/events" || r.URL.Path == "/api/sessions/paired-mac-x/events/stream" {
			time.Sleep(150 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("stream-ok"))
			return
		}
		pollHits.Add(1)
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	if err := writeDesktopConnections("owner", []desktopConnection{{ID: "conn-ev", Server: upstream.URL, Token: "tok"}}); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{}
	makeReq := func(path string) *http.Request {
		r := desktopTestRequest(http.MethodGet, "/api/connections/conn-ev/"+path, "", "owner")
		return mux.SetURLVars(r, map[string]string{"connection": "conn-ev", "path": path})
	}

	// 1. Stalled paired-mac /events poll must time out at ResponseHeaderTimeout (502) and log ms=.
	start := time.Now()
	w1 := httptest.NewRecorder()
	api.handleDesktopConnectionProxy(w1, makeReq("api/sessions/paired-mac-x/events"))
	if w1.Code != http.StatusBadGateway {
		t.Fatalf("stalled session /events status = %d, want 502", w1.Code)
	}
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Fatalf("stalled session /events took %v, expected bounded header timeout", elapsed)
	}
	if !strings.Contains(logs.String(), "[CREW_CONNECTION] event=proxy_failed connection=conn-ev path=\"/api/sessions/paired-mac-x/events\" ms=") {
		t.Fatalf("expected proxy_failed log with ms=, got:\n%s", logs.String())
	}

	// 2. Subsequent session /events poll during cooldown must fail fast without dialing upstream.
	start = time.Now()
	w2 := httptest.NewRecorder()
	api.handleDesktopConnectionProxy(w2, makeReq("api/sessions/paired-mac-x/events"))
	if w2.Code != http.StatusBadGateway {
		t.Fatalf("cooldown session /events status = %d, want 502", w2.Code)
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("cooldown session /events took %v, want <50ms", elapsed)
	}
	if pollHits.Load() != 1 {
		t.Fatalf("cooldown call dialed upstream: hits = %d, want 1", pollHits.Load())
	}

	// 3. Genuine streams remain exempt from ResponseHeaderTimeout and cooldown.
	for _, p := range []string{"api/external/v1/agents/events", "api/sessions/paired-mac-x/events/stream"} {
		w := httptest.NewRecorder()
		api.handleDesktopConnectionProxy(w, makeReq(p))
		if w.Code != http.StatusOK {
			t.Fatalf("stream %s status = %d, want 200", p, w.Code)
		}
	}
}

// #7049: read-only relay operations (events, queue) use a shorter timeout than
// write operations (send, upload, resolve) so hung Mac sockets don't hold
// singleflight waiters for 55 s.
func TestCrewMacCommandTimeoutBoundsReads(t *testing.T) {
	if got := crewMacCommandTimeout("events"); got != crewMacReadTimeout || got >= crewMacWriteTimeout {
		t.Fatalf("events timeout = %v, want %v (< %v)", got, crewMacReadTimeout, crewMacWriteTimeout)
	}
	// 14 Dec log check: sidebar list reads on a stalled Mac waited ~45 s (mac_tabs_unavailable waited_ms=44978).
	for _, op := range []string{"queue", "tabs", "agent_groups", "sidebar_order", "slack_watches"} {
		if got := crewMacCommandTimeout(op); got != crewMacReadTimeout {
			t.Fatalf("%s timeout = %v, want %v", op, got, crewMacReadTimeout)
		}
	}
	for _, op := range []string{"send", "resolve", "upload", "answer"} {
		if got := crewMacCommandTimeout(op); got != crewMacWriteTimeout {
			t.Fatalf("%s timeout = %v, want %v", op, got, crewMacWriteTimeout)
		}
	}
}
