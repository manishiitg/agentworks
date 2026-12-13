package server

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// #7049: remote agent-directory reads must return immediately with a reason= log
// line instead of waiting on an unready SSH tunnel (offline/connecting/reconnecting)
// or dialing a connection in cooldown/backoff.
func TestDesktopAgentNetworkSkipsUnreadySSHTunnelWithoutDialing(t *testing.T) {
	resetDesktopAgentNetworkCacheForTest()
	t.Cleanup(resetDesktopAgentNetworkCacheForTest)

	connID := "aabbccddeeff0011aabbccddeeff0011"
	conn := desktopConnection{
		ID:     connID,
		Name:   "ssh-box",
		Server: "ssh://dev@example.com",
		Kind:   desktopConnectionKindSSH,
		SSH:    &desktopSSHConfig{Target: "dev@example.com"},
		User:   UserInfo{ID: "u1", Username: "dev"},
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	for _, state := range []string{"offline", "connecting", "reconnecting"} {
		t.Run("state_"+state, func(t *testing.T) {
			logOnChangeLast.Delete("agent_dir_remote_cd|" + connID)
			logBuf.Reset()

			sshTunnels.mu.Lock()
			sshTunnels.entries[connID] = &sshTunnelEntry{
				id:      connID,
				state:   state,
				readyCh: make(chan struct{}),
			}
			sshTunnels.mu.Unlock()
			t.Cleanup(func() {
				sshTunnels.mu.Lock()
				delete(sshTunnels.entries, connID)
				sshTunnels.mu.Unlock()
			})

			start := time.Now()
			rows, ok := desktopAgentNetworkRowsForConnection(context.Background(), "u1", conn)
			elapsed := time.Since(start)
			if ok || len(rows) != 0 {
				t.Fatalf("state=%s: got (rows=%d, ok=%v), want empty/false", state, len(rows), ok)
			}
			if elapsed >= 100*time.Millisecond {
				t.Fatalf("state=%s: blocked for %v, expected immediate return", state, elapsed)
			}
			logged := logBuf.String()
			want := "event=remote_fetch_skipped conn=" + connID + " reason=tunnel_not_ready state=" + state
			if !strings.Contains(logged, want) {
				t.Fatalf("expected log %q, got %q", want, logged)
			}
		})
	}
}

func TestDesktopAgentNetworkEscalatingBackoffAndReset(t *testing.T) {
	resetDesktopAgentNetworkCacheForTest()
	t.Cleanup(resetDesktopAgentNetworkCacheForTest)

	if got := desktopAgentNetworkBackoffForFailures(1); got != 30*time.Second {
		t.Fatalf("failures=1 backoff=%v, want 30s", got)
	}
	if got := desktopAgentNetworkBackoffForFailures(2); got != 60*time.Second {
		t.Fatalf("failures=2 backoff=%v, want 60s", got)
	}
	if got := desktopAgentNetworkBackoffForFailures(3); got != 2*time.Minute {
		t.Fatalf("failures=3 backoff=%v, want 2m", got)
	}
	if got := desktopAgentNetworkBackoffForFailures(4); got != 4*time.Minute {
		t.Fatalf("failures=4 backoff=%v, want 4m", got)
	}
	if got := desktopAgentNetworkBackoffForFailures(5); got != 5*time.Minute {
		t.Fatalf("failures=5 backoff=%v, want capped 5m", got)
	}
	if got := desktopAgentNetworkFetchReason(context.DeadlineExceeded, &crewRemoteTransportError{Message: "the server took too long; retrying"}); got != "timeout" {
		t.Fatalf("fetchReason(DeadlineExceeded, wrapped)=%q, want timeout", got)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := srv.URL
	srv.Close()

	conn := desktopConnection{
		ID:     "conn-backoff-1",
		Name:   "dead-box",
		Server: deadURL,
		Token:  "tok",
		User:   UserInfo{ID: "u1"},
	}
	cacheKey := "u1\x00" + conn.ID + "\x00" + conn.Server + "\x00" + conn.User.ID

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })
	logOnChangeLast.Delete("agent_dir_remote_cd|" + conn.ID)

	// First failure records failCount=1 and sets 30s backoff.
	if _, ok := desktopAgentNetworkRowsForConnection(context.Background(), "u1", conn); ok {
		t.Fatalf("expected failure on dead server")
	}
	desktopAgentNetworkCache.Lock()
	fc1 := desktopAgentNetworkCache.failCount[cacheKey]
	desktopAgentNetworkCache.Unlock()
	if fc1 != 1 {
		t.Fatalf("failCount after 1st failure = %d, want 1", fc1)
	}

	// Subsequent call during backoff returns immediately with reason=backoff.
	start := time.Now()
	if _, ok := desktopAgentNetworkRowsForConnection(context.Background(), "u1", conn); ok {
		t.Fatalf("expected skip during backoff")
	}
	if elapsed := time.Since(start); elapsed >= 100*time.Millisecond {
		t.Fatalf("backoff skip took %v, want immediate return", elapsed)
	}
	if !strings.Contains(logBuf.String(), "reason=backoff") {
		t.Fatalf("expected reason=backoff log, got %q", logBuf.String())
	}

	// Expire backoff window to simulate a second failure and verify escalation.
	desktopAgentNetworkCache.Lock()
	desktopAgentNetworkCache.failUntil[cacheKey] = time.Now().Add(-time.Second)
	desktopAgentNetworkCache.Unlock()
	if _, ok := desktopAgentNetworkRowsForConnection(context.Background(), "u1", conn); ok {
		t.Fatalf("expected 2nd failure on dead server")
	}
	desktopAgentNetworkCache.Lock()
	fc2 := desktopAgentNetworkCache.failCount[cacheKey]
	until2 := desktopAgentNetworkCache.failUntil[cacheKey]
	desktopAgentNetworkCache.Unlock()
	if fc2 != 2 || time.Until(until2) < 45*time.Second {
		t.Fatalf("after 2nd failure: failCount=%d remaining=%v, want count=2 and ~60s backoff", fc2, time.Until(until2))
	}

	// Invalidation clears backoff so a reconnected server can be fetched immediately.
	invalidateDesktopAgentNetworkCache("u1", conn.ID)
	desktopAgentNetworkCache.Lock()
	_, hasUntil := desktopAgentNetworkCache.failUntil[cacheKey]
	_, hasCount := desktopAgentNetworkCache.failCount[cacheKey]
	desktopAgentNetworkCache.Unlock()
	if hasUntil || hasCount {
		t.Fatalf("expected invalidateDesktopAgentNetworkCache to clear failUntil/failCount")
	}
}

func TestMarkDesktopAgentNetworkCacheStalePreservesBackoffAndServesSWR(t *testing.T) {
	resetDesktopAgentNetworkCacheForTest()
	t.Cleanup(resetDesktopAgentNetworkCacheForTest)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n >= 2 {
			time.Sleep(150 * time.Millisecond)
		}
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{"agents":[{"id":"agent:v1","target":"agent:v1","agent_id":"a1"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"agents":[{"id":"agent:v2","target":"agent:v2","agent_id":"a1"}]}`))
	}))
	defer srv.Close()

	conn := desktopConnection{
		ID:     "conn-swr-1",
		Name:   "srv",
		Server: srv.URL,
		Token:  "tok",
		User:   UserInfo{ID: "u1"},
	}

	// Cold fetch populates cache with v1.
	rows, _, ok, mode := desktopAgentNetworkDataForConnectionWithMode(context.Background(), "u1", conn)
	if !ok || mode != "sync" || len(rows) != 1 || rows[0]["target"] != "network:conn-swr-1:agent:v1" {
		t.Fatalf("cold fetch: ok=%t mode=%s rows=%+v", ok, mode, rows)
	}

	// Marking stale (team.changed) must serve v1 immediately (SWR) without blocking on the 150ms refresh.
	markDesktopAgentNetworkCacheStale("u1", conn.ID)
	start := time.Now()
	rows, _, ok, mode = desktopAgentNetworkDataForConnectionWithMode(context.Background(), "u1", conn)
	elapsed := time.Since(start)
	if !ok || mode != "swr" || elapsed >= 100*time.Millisecond || len(rows) != 1 || rows[0]["target"] != "network:conn-swr-1:agent:v1" {
		t.Fatalf("post-stale read: ok=%t mode=%s elapsed=%v rows=%+v, want immediate swr v1", ok, mode, elapsed, rows)
	}

	// Wait for background SWR refresh to land v2.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rows, _, ok, mode = desktopAgentNetworkDataForConnectionWithMode(context.Background(), "u1", conn)
		if ok && mode == "fresh" && len(rows) == 1 && rows[0]["target"] == "network:conn-swr-1:agent:v2" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if mode != "fresh" || len(rows) != 1 || rows[0]["target"] != "network:conn-swr-1:agent:v2" {
		t.Fatalf("expected background refresh to store v2, got mode=%s rows=%+v", mode, rows)
	}

	// Marking stale must NOT wipe failure backoff for failing connections.
	failKey := "u1\x00conn-swr-1\x00" + srv.URL + "\x00u1"
	desktopAgentNetworkCache.Lock()
	desktopAgentNetworkCache.failCount[failKey] = 2
	desktopAgentNetworkCache.failUntil[failKey] = time.Now().Add(time.Minute)
	desktopAgentNetworkCache.Unlock()

	markDesktopAgentNetworkCacheStale("u1", conn.ID)
	desktopAgentNetworkCache.Lock()
	fc := desktopAgentNetworkCache.failCount[failKey]
	fu := desktopAgentNetworkCache.failUntil[failKey]
	desktopAgentNetworkCache.Unlock()
	if fc != 2 || !fu.After(time.Now()) {
		t.Fatalf("expected markDesktopAgentNetworkCacheStale to preserve backoff, got count=%d until=%v", fc, fu)
	}
}
