package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
)

func TestDesktopProxySoftStaleAndScopedSSEInvalidation(t *testing.T) {
	desktopTestEnvironment(t)
	resetDesktopProxyCacheForTest()
	t.Cleanup(func() {
		resetDesktopProxyCacheForTest()
		clearDesktopProxyUnreachable("conn-swr")
	})

	var tabVersion, headerVersion, panelVersion, avatarHits atomic.Int32
	tabVersion.Store(1)
	headerVersion.Store(1)
	panelVersion.Store(1)

	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/crew-teams/team-1/tab":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"version": tabVersion.Load()})
		case "/api/header-summary":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"version": headerVersion.Load()})
		case "/api/crews/proj-1/panel":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"version": panelVersion.Load()})
		case "/api/account/avatar":
			n := avatarHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"hit": n})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer remote.Close()

	if err := writeDesktopConnections("owner-a", []desktopConnection{{ID: "conn-swr", Server: remote.URL, Token: "tok-a", User: UserInfo{ID: "u-a"}}}); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{}
	proxyGet := func(apiPath string) *httptest.ResponseRecorder {
		r := desktopTestRequest(http.MethodGet, "/api/connections/conn-swr/"+apiPath, "", "owner-a")
		r = mux.SetURLVars(r, map[string]string{"connection": "conn-swr", "path": apiPath})
		w := httptest.NewRecorder()
		api.handleDesktopConnectionProxy(w, r)
		return w
	}

	// Prime cache for tab, header-summary, panel, and avatar.
	for _, p := range []string{"api/crew-teams/team-1/tab", "api/header-summary", "api/crews/proj-1/panel", "api/account/avatar"} {
		if w := proxyGet(p); w.Code != 200 || w.Header().Get("X-AgentWorks-Proxy-Cache") != "miss" {
			t.Fatalf("prime %s: code=%d cache=%q", p, w.Code, w.Header().Get("X-AgentWorks-Proxy-Cache"))
		}
	}

	// 1. Scoped soft-stale (team.busy -> /api/crew-teams/) serves stale immediately and refreshes in background,
	//    while leaving header-summary and avatar fresh hits.
	tabVersion.Store(2)
	markDesktopProxyCacheStale("owner-a", "conn-swr", "/api/crew-teams/")

	if w := proxyGet("api/header-summary"); w.Header().Get("X-AgentWorks-Proxy-Cache") != "hit" {
		t.Fatalf("header-summary unexpectedly staled: %q", w.Header().Get("X-AgentWorks-Proxy-Cache"))
	}
	if w := proxyGet("api/account/avatar"); w.Header().Get("X-AgentWorks-Proxy-Cache") != "hit" || avatarHits.Load() != 1 {
		t.Fatalf("avatar unexpectedly staled: cache=%q hits=%d", w.Header().Get("X-AgentWorks-Proxy-Cache"), avatarHits.Load())
	}
	wStale := proxyGet("api/crew-teams/team-1/tab")
	if wStale.Code != 200 || wStale.Header().Get("X-AgentWorks-Proxy-Cache") != "stale" || !strings.Contains(wStale.Body.String(), `"version":1`) {
		t.Fatalf("expected immediate SWR stale v1, got code=%d cache=%q body=%s", wStale.Code, wStale.Header().Get("X-AgentWorks-Proxy-Cache"), wStale.Body.String())
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		wFresh := proxyGet("api/crew-teams/team-1/tab")
		if strings.Contains(wFresh.Body.String(), `"version":2`) && wFresh.Header().Get("X-AgentWorks-Proxy-Cache") == "hit" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("background SWR refresh never updated tab to v2: cache=%q body=%s", wFresh.Header().Get("X-AgentWorks-Proxy-Cache"), wFresh.Body.String())
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 2. UI-only SSE frame (sound_alert) must NOT invalidate any cached entry.
	lw := &desktopLiveInvalidatingWriter{ResponseWriter: httptest.NewRecorder(), owner: "owner-a", connID: "conn-swr"}
	_, _ = io.WriteString(lw, "event: change\ndata: {\"kind\":\"sound_alert\"}\n\n")
	if w := proxyGet("api/crew-teams/team-1/tab"); w.Header().Get("X-AgentWorks-Proxy-Cache") != "hit" {
		t.Fatalf("sound_alert invalidated tab cache: %q", w.Header().Get("X-AgentWorks-Proxy-Cache"))
	}

	// 3. Scoped crew_panel SSE frame soft-stales only /api/crews/, leaving tab and avatar fresh.
	panelVersion.Store(2)
	_, _ = io.WriteString(lw, "event: change\ndata: {\"kind\":\"crew_panel\"}\n\n")
	if w := proxyGet("api/crew-teams/team-1/tab"); w.Header().Get("X-AgentWorks-Proxy-Cache") != "hit" {
		t.Fatalf("crew_panel invalidated tab cache: %q", w.Header().Get("X-AgentWorks-Proxy-Cache"))
	}
	if w := proxyGet("api/crews/proj-1/panel"); w.Header().Get("X-AgentWorks-Proxy-Cache") != "stale" {
		t.Fatalf("crew_panel did not soft-stale panel: %q", w.Header().Get("X-AgentWorks-Proxy-Cache"))
	}

	// 4. event: resync hard-evicts non-avatar entries while preserving 5m avatar cache.
	headerVersion.Store(2)
	_, _ = io.WriteString(lw, "event: resync\ndata: {}\n\n")
	if w := proxyGet("api/header-summary"); w.Header().Get("X-AgentWorks-Proxy-Cache") != "miss" || !strings.Contains(w.Body.String(), `"version":2`) {
		t.Fatalf("resync did not hard-evict header-summary: cache=%q body=%s", w.Header().Get("X-AgentWorks-Proxy-Cache"), w.Body.String())
	}
	if w := proxyGet("api/account/avatar"); w.Header().Get("X-AgentWorks-Proxy-Cache") != "hit" || avatarHits.Load() != 1 {
		t.Fatalf("resync evicted avatar cache: cache=%q hits=%d", w.Header().Get("X-AgentWorks-Proxy-Cache"), avatarHits.Load())
	}
}

func TestEffectiveWorkflowAccessMapUsesManifestIndexAndInvalidates(t *testing.T) {
	var listCalls, readCalls atomic.Int32
	origList, origRead := workflowManifests.list, workflowManifests.read
	t.Cleanup(func() {
		workflowManifests.mu.Lock()
		workflowManifests.list = origList
		workflowManifests.read = origRead
		workflowManifests.built = false
		workflowManifests.entries = nil
		workflowManifests.order = nil
		workflowManifests.mu.Unlock()
	})

	var currentID atomic.Value
	currentID.Store("wf-a")

	workflowManifests.mu.Lock()
	workflowManifests.built = false
	workflowManifests.entries = nil
	workflowManifests.order = nil
	workflowManifests.list = func(context.Context) ([]string, map[string]manifestStamp, error) {
		listCalls.Add(1)
		return []string{"Workflow/wf-a"}, map[string]manifestStamp{
			"Workflow/wf-a": {modified: "2026-12-02T00:00:00Z", size: 100, known: true, present: true},
		}, nil
	}
	workflowManifests.read = func(_ context.Context, folder string) (*WorkflowManifest, bool, error) {
		readCalls.Add(1)
		id := currentID.Load().(string)
		return &WorkflowManifest{
			ID:        id,
			CreatedBy: "alice",
			Access:    &WorkflowAccess{Owners: []string{"alice"}},
		}, true, nil
	}
	workflowManifests.mu.Unlock()

	alice := &UserClaims{UserID: "alice", Username: "alice"}
	m1, err := effectiveWorkflowAccessMap(context.Background(), alice)
	if err != nil || m1["wf-a"] == "" {
		t.Fatalf("first effectiveWorkflowAccessMap: map=%v err=%v", m1, err)
	}
	m2, err := effectiveWorkflowAccessMap(context.Background(), alice)
	if err != nil || m2["wf-a"] == "" {
		t.Fatalf("second effectiveWorkflowAccessMap: map=%v err=%v", m2, err)
	}
	if listCalls.Load() != 1 || readCalls.Load() != 1 {
		t.Fatalf("expected index cache hit on second call, got list=%d read=%d", listCalls.Load(), readCalls.Load())
	}

	// Mutating workflow.json must immediately invalidate the index for the next /auth/me call.
	currentID.Store("wf-a-updated")
	noteWorkspaceMutation("Workflow/wf-a/workflow.json", false)
	m3, err := effectiveWorkflowAccessMap(context.Background(), alice)
	if err != nil {
		t.Fatalf("post-mutation effectiveWorkflowAccessMap: err=%v", err)
	}
	if _, stillOld := m3["wf-a"]; stillOld || m3["wf-a-updated"] == "" {
		t.Fatalf("expected updated manifest after mutation, got %v", m3)
	}
	if readCalls.Load() != 2 {
		t.Fatalf("expected manifest re-read after mutation, got read=%d", readCalls.Load())
	}
}

func TestCrewPanelColdBackgroundFastWait(t *testing.T) {
	cache := &crewPanelCache{}
	key := crewPanelCacheKey{caller: "u", project: "p-cold", authority: "a"}
	release := make(chan struct{})
	var reads atomic.Int32
	source := crewPanelSource{
		id:           "changes",
		title:        "Uncommitted",
		allowed:      true,
		refreshFor:   time.Minute,
		background:   true,
		coldFastWait: 30 * time.Millisecond,
		timeout:      5 * time.Second,
		read: func(ctx context.Context) (crewPanelSection, error) {
			reads.Add(1)
			<-release
			return crewPanelSection{Rows: []crewPanelRow{{ID: "repo-1", Label: "main"}}}, nil
		},
	}

	start := time.Now()
	first := cache.collect(context.Background(), key, []crewPanelSource{source}, 2*time.Second)
	elapsed := time.Since(start)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("cold background section blocked %s (expected <= coldFastWait)", elapsed)
	}
	if len(first) != 1 || !first[0].Busy {
		t.Fatalf("expected Busy=true on cold timeout, got %+v", first)
	}

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := cache.collect(context.Background(), key, []crewPanelSource{source}, 2*time.Second)
		if len(got) == 1 && !got[0].Busy && len(got[0].Rows) == 1 && got[0].Rows[0].ID == "repo-1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("background cold read never populated panel cache: %+v", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if reads.Load() != 1 {
		t.Fatalf("expected single coalesced cold read, got %d", reads.Load())
	}
}

func TestSharedAccountTokensUsedRevisionAndWorkspaceStateHotDoc(t *testing.T) {
	if !hotDocumentPath("_users/default/preferences/workspace-state.json") {
		t.Fatal("expected workspace-state.json to be eligible for hotDocumentPath")
	}

	ledger, err := costledger.NewSQLiteLedger(filepath.Join(t.TempDir(), "costs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()

	rev0 := ledger.WriteRevision()
	if rev0 == 0 {
		t.Fatal("expected non-zero initial WriteRevision for SQLite ledger")
	}

	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	if err := ledger.Append(costledger.Entry{
		Timestamp:        now,
		UserID:           "u1",
		Scope:            "chat",
		AccountID:        serverAccountIDPrefix + "anthropic",
		Provider:         "anthropic",
		ModelID:          "claude-sonnet",
		LLMCallCount:     1,
		PromptTokens:     100,
		CompletionTokens: 50,
	}); err != nil {
		t.Fatal(err)
	}
	rev1 := ledger.WriteRevision()
	if rev1 <= rev0 {
		t.Fatalf("expected WriteRevision to increment on Append: before=%d after=%d", rev0, rev1)
	}

	sharedTokenUsageCache.Lock()
	sharedTokenUsageCache.byUser = map[string]cachedSharedTokenUsage{}
	sharedTokenUsageCache.refreshing = map[string]bool{}
	sharedTokenUsageCache.Unlock()

	api := &StreamingAPI{costLedger: ledger}
	u1, err := api.sharedAccountTokensUsed("u1", now)
	if err != nil {
		t.Fatal(err)
	}
	if got := u1[serverAccountIDPrefix+"anthropic"].Day; got != 150 {
		t.Fatalf("initial day tokens=%d want=150", got)
	}

	// Advance past sharedTokenUsageTTL on the same day with zero writes: must hit exact-revision cache.
	later := now.Add(5 * time.Minute)
	u2, err := api.sharedAccountTokensUsed("u1", later)
	if err != nil || u2[serverAccountIDPrefix+"anthropic"].Day != 150 {
		t.Fatalf("idle revision cache failed: u2=%+v err=%v", u2, err)
	}

	// Write a second entry and advance past TTL: WriteRevision changed, so fresh read sees 350.
	if err := ledger.Append(costledger.Entry{
		Timestamp:        later,
		UserID:           "u1",
		Scope:            "chat",
		AccountID:        serverAccountIDPrefix + "anthropic",
		Provider:         "anthropic",
		ModelID:          "claude-sonnet",
		LLMCallCount:     1,
		PromptTokens:     120,
		CompletionTokens: 80,
	}); err != nil {
		t.Fatal(err)
	}
	if ledger.WriteRevision() <= rev1 {
		t.Fatal("expected WriteRevision to advance after second Append")
	}
	u3, err := api.sharedAccountTokensUsed("u1", later.Add(sharedTokenUsageTTL+time.Second))
	if err != nil || u3[serverAccountIDPrefix+"anthropic"].Day != 350 {
		t.Fatalf("post-write tokens=%+v err=%v (want 350)", u3, err)
	}
}
