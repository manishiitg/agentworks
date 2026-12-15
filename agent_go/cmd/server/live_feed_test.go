package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
)

type syncedSSEWriter struct {
	mu          sync.Mutex
	header      http.Header
	status      int
	buf         bytes.Buffer
	failAfter   int
	writes      int
	writeErr    error
	deadlines   []time.Time
	flushSignal chan struct{}
}

func newSyncedSSEWriter() *syncedSSEWriter {
	return &syncedSSEWriter{
		header:      make(http.Header),
		flushSignal: make(chan struct{}, 32),
	}
}

func (w *syncedSSEWriter) Header() http.Header { return w.header }

func (w *syncedSSEWriter) WriteHeader(code int) {
	w.mu.Lock()
	w.status = code
	w.mu.Unlock()
}

func (w *syncedSSEWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes++
	if w.writeErr != nil && w.writes > w.failAfter {
		return 0, w.writeErr
	}
	return w.buf.Write(p)
}

func (w *syncedSSEWriter) Flush() {
	select {
	case w.flushSignal <- struct{}{}:
	default:
	}
}

func (w *syncedSSEWriter) SetWriteDeadline(t time.Time) error {
	w.mu.Lock()
	w.deadlines = append(w.deadlines, t)
	w.mu.Unlock()
	return nil
}

func (w *syncedSSEWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func waitForWebSeenFlush() {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		webSeen.Lock()
		saving := webSeen.saving
		webSeen.Unlock()
		if !saving {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestHandleLiveFeedResyncCoalescingAndUserFilter(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Cleanup(waitForWebSeenFlush)
	origFlush := liveFeedFlushInterval
	origHeartbeat := liveFeedHeartbeatInterval
	liveFeedFlushInterval = 15 * time.Millisecond
	liveFeedHeartbeatInterval = time.Hour
	t.Cleanup(func() {
		liveFeedFlushInterval = origFlush
		liveFeedHeartbeatInterval = origHeartbeat
	})

	api := &StreamingAPI{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	claims := &UserClaims{UserID: "alice", Username: "alice"}
	req := httptest.NewRequest(http.MethodGet, "/api/live", nil).WithContext(context.WithValue(ctx, UserContextKey, claims))
	w := newSyncedSSEWriter()

	done := make(chan struct{})
	go func() {
		defer close(done)
		api.handleLiveFeed(w, req)
	}()

	// Wait for initial resync flush.
	select {
	case <-w.flushSignal:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial resync")
	}

	// Publish duplicate sessions notices + owner-scoped browser notices for alice and bob.
	livefeed.Default.Publish(livefeed.Sessions, "")
	livefeed.Default.Publish(livefeed.Sessions, "")
	livefeed.Default.PublishToUser(livefeed.Browser, "bob", "")
	livefeed.Default.PublishToUser(livefeed.Browser, "alice", "")

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		body := w.String()
		if strings.Contains(body, `"kind":"browser"`) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handleLiveFeed did not exit after cancel")
	}

	body := w.String()
	if !strings.Contains(body, "event: resync\ndata: {}\n\n") {
		t.Fatalf("missing initial resync in %q", body)
	}
	if got := strings.Count(body, `"kind":"sessions"`); got != 1 {
		t.Fatalf("expected 1 coalesced sessions notice, got %d in %q", got, body)
	}
	if got := strings.Count(body, `"kind":"browser"`); got != 1 {
		t.Fatalf("expected exactly 1 browser notice (alice only), got %d in %q", got, body)
	}
	// Verify bounded write deadlines were set and cleared around writes.
	w.mu.Lock()
	deadlines := append([]time.Time(nil), w.deadlines...)
	w.mu.Unlock()
	hasNonZero := false
	hasZeroReset := false
	for _, d := range deadlines {
		if !d.IsZero() {
			hasNonZero = true
		} else if hasNonZero {
			hasZeroReset = true
		}
	}
	if !hasNonZero || !hasZeroReset {
		t.Fatalf("expected bounded write deadline set and cleared, got %v", deadlines)
	}
}

func TestHandleLiveFeedExitsImmediatelyOnShutdown(t *testing.T) {
	origFlush := liveFeedFlushInterval
	liveFeedFlushInterval = 20 * time.Millisecond
	t.Cleanup(func() { liveFeedFlushInterval = origFlush })

	api := &StreamingAPI{}
	req := httptest.NewRequest(http.MethodGet, "/api/live", nil)
	w := newSyncedSSEWriter()

	done := make(chan struct{})
	go func() {
		defer close(done)
		api.handleLiveFeed(w, req)
	}()

	select {
	case <-w.flushSignal:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial resync")
	}

	api.closeLiveFeedStreamsForShutdown()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handleLiveFeed did not exit on server shutdown")
	}
}

func TestHandleLiveFeedWriteTimeoutClosesStream(t *testing.T) {
	if got := liveFeedWriteErrorReason(os.ErrDeadlineExceeded); got != "write_timeout" {
		t.Fatalf("liveFeedWriteErrorReason(ErrDeadlineExceeded) = %q, want write_timeout", got)
	}

	origFlush := liveFeedFlushInterval
	liveFeedFlushInterval = 15 * time.Millisecond
	t.Cleanup(func() { liveFeedFlushInterval = origFlush })

	api := &StreamingAPI{}
	req := httptest.NewRequest(http.MethodGet, "/api/live", nil)
	w := newSyncedSSEWriter()
	w.failAfter = 2 // let initial resync pass (event + data lines), fail on next write
	w.writeErr = os.ErrDeadlineExceeded

	done := make(chan struct{})
	go func() {
		defer close(done)
		api.handleLiveFeed(w, req)
	}()

	select {
	case <-w.flushSignal:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial resync")
	}

	livefeed.Default.Publish(livefeed.Sessions, "")
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handleLiveFeed did not exit after write timeout")
	}
}

func TestLiveFeedAccessDoesNotCacheCrewRevocation(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	_, _ = newExternalCrewCommandFixture(t)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "other")

	other := &UserClaims{UserID: "other", Username: "other"}
	access := newLiveFeedAccess(other)

	if !access.visible(t.Context(), externalCommandCrewRoot, livefeed.Plan) {
		t.Fatal("expected shared Crew to be visible before revocation")
	}
	// Revoke sharing without touching workflow.json / manifestMutationGeneration.
	stopCrewUsersForTest(t, externalCommandCrewRoot)
	if access.visible(t.Context(), externalCommandCrewRoot, livefeed.Plan) {
		t.Fatal("revoked Crew remained visible in liveFeedAccess cache")
	}
}

func TestCrewPanelNoticeAllowedOwnerSharedAndRevoked(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "other")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	owner := &UserClaims{UserID: "owner", Username: "owner"}
	other := &UserClaims{UserID: "other", Username: "other"}
	notice := livefeed.Notice{Kind: livefeed.CrewPanel, Project: "team"}

	if !f.api.crewPanelNoticeAllowed(t.Context(), owner, notice) {
		t.Fatal("expected owner to receive crew_panel notice")
	}
	if !f.api.crewPanelNoticeAllowed(t.Context(), other, notice) {
		t.Fatal("expected shared user to receive crew_panel notice")
	}

	// Revoke sharing: FindAllByProjectID + live admission must deny immediately.
	stopCrewUsersForTest(t, externalCommandCrewRoot)
	if f.api.crewPanelNoticeAllowed(t.Context(), other, notice) {
		t.Fatal("revoked user still received crew_panel notice")
	}
	if !f.api.crewPanelNoticeAllowed(t.Context(), owner, notice) {
		t.Fatal("owner should still receive crew_panel notice after sharing stops")
	}
}

func TestNoteWebOpenSerializesConcurrentSaves(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)

	webSeen.Lock()
	origAt, origOpen, origVia, origLast := webSeen.at, webSeen.open, webSeen.via, webSeen.last
	origLoaded, origSaved, origSaving, origDirty := webSeen.loaded, webSeen.saved, webSeen.saving, webSeen.dirty
	webSeen.at = map[string]time.Time{}
	webSeen.open = map[string]int{}
	webSeen.via = map[string]map[string]int{}
	webSeen.last = map[string]string{}
	webSeen.loaded = true
	webSeen.saved = time.Time{}
	webSeen.saving = false
	webSeen.dirty = false
	webSeen.Unlock()

	t.Cleanup(func() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			webSeen.Lock()
			saving := webSeen.saving
			webSeen.Unlock()
			if !saving {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		webSeen.Lock()
		webSeen.at, webSeen.open, webSeen.via, webSeen.last = origAt, origOpen, origVia, origLast
		webSeen.loaded, webSeen.saved, webSeen.saving, webSeen.dirty = origLoaded, origSaved, origSaving, origDirty
		webSeen.Unlock()
	})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			noteWebOpen("user-concurrent", "website", 1)
			noteWebOpen("user-concurrent", "website", -1)
		}()
	}
	wg.Wait()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		webSeen.Lock()
		saving := webSeen.saving
		webSeen.Unlock()
		if !saving {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	raw, err := os.ReadFile(filepath.Join(stateRoot, "team-last-seen.json"))
	if err != nil {
		t.Fatalf("read team-last-seen.json: %v", err)
	}
	var saved map[string]time.Time
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatalf("unmarshal team-last-seen.json: %v", err)
	}
	if _, ok := saved["user-concurrent"]; !ok {
		t.Fatalf("expected user-concurrent in saved map, got %v", saved)
	}
}
