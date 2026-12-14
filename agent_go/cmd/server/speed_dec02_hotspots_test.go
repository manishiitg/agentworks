package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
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

func TestLiveInputHistoryQueueClearsSlotsReleasesSliceAndRemovesIdleWithoutCompetingWorkers(t *testing.T) {
	const sid = "session-live-input-queue-lifecycle"
	t.Cleanup(func() {
		liveInputHistoryQueuesMu.Lock()
		delete(liveInputHistoryQueues, sid)
		liveInputHistoryQueuesMu.Unlock()
	})

	// Phase 1: verify consumed slot zeroing, slice release on drain, and idle map removal.
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondDone := make(chan struct{})
	var got []string
	var gotMu sync.Mutex

	api := &StreamingAPI{
		internalLiveInputAsyncWorker: func(job liveInputHistoryJob) {
			gotMu.Lock()
			got = append(got, job.message)
			idx := len(got)
			gotMu.Unlock()
			if idx == 1 {
				close(firstStarted)
				<-releaseFirst
			} else if idx == 2 {
				close(secondDone)
			}
		},
	}

	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "u1"})
	api.persistLiveInputUserMessageAsync(ctx, sid, "msg-1-large-secret-payload")
	<-firstStarted
	api.persistLiveInputUserMessageAsync(ctx, sid, "msg-2-payload")

	liveInputHistoryQueuesMu.Lock()
	q := liveInputHistoryQueues[sid]
	if q == nil {
		liveInputHistoryQueuesMu.Unlock()
		t.Fatal("expected active queue while worker is running")
	}
	backing := q.jobs[:cap(q.jobs)]
	liveInputHistoryQueuesMu.Unlock()
	if len(backing) == 0 || backing[0].message != "msg-2-payload" {
		t.Fatalf("unexpected queued job before second pop: %+v", backing)
	}

	close(releaseFirst)
	<-secondDone

	deadline := time.Now().Add(2 * time.Second)
	for {
		liveInputHistoryQueuesMu.Lock()
		_, exists := liveInputHistoryQueues[sid]
		jobsNil := q.jobs == nil
		slotCleared := backing[0].message == "" && backing[0].userID == "" && backing[0].sessionID == ""
		liveInputHistoryQueuesMu.Unlock()
		if !exists && jobsNil && slotCleared {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("queue not cleaned up: exists=%t jobsNil=%t slotCleared=%t backing0=%+v", exists, jobsNil, slotCleared, backing[0])
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Phase 2: concurrent enqueue bursts across drain boundaries must never spawn competing workers.
	var activeWorkers, maxWorkers, processed atomic.Int32
	const rounds = 20
	const perRound = 8
	allDone := make(chan struct{})
	api2 := &StreamingAPI{
		internalLiveInputAsyncWorker: func(job liveInputHistoryJob) {
			cur := activeWorkers.Add(1)
			for {
				prev := maxWorkers.Load()
				if cur <= prev || maxWorkers.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(200 * time.Microsecond)
			activeWorkers.Add(-1)
			if processed.Add(1) == rounds*perRound {
				close(allDone)
			}
		},
	}

	var wg sync.WaitGroup
	for r := 0; r < rounds; r++ {
		for i := 0; i < perRound; i++ {
			wg.Add(1)
			msg := fmt.Sprintf("r%d-m%d", r, i)
			go func() {
				defer wg.Done()
				api2.persistLiveInputUserMessageAsync(ctx, sid, msg)
			}()
		}
		wg.Wait()
		time.Sleep(1 * time.Millisecond) // allow worker to race drain/idle removal between rounds
	}

	select {
	case <-allDone:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for async workers: processed=%d/%d", processed.Load(), rounds*perRound)
	}
	if gotMax := maxWorkers.Load(); gotMax != 1 {
		t.Fatalf("competing workers detected for same session: maxConcurrentWorkers=%d want=1", gotMax)
	}
	deadline = time.Now().Add(2 * time.Second)
	for {
		liveInputHistoryQueuesMu.Lock()
		_, exists := liveInputHistoryQueues[sid]
		liveInputHistoryQueuesMu.Unlock()
		if !exists {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("idle queue remained in liveInputHistoryQueues after stress rounds")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestServerBuildRevisionParsesVCSAndLDFlags(t *testing.T) {
	rev, dirty := serverBuildRevision(&debug.BuildInfo{
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "abcdef123456"},
			{Key: "vcs.modified", Value: "true"},
		},
	})
	if rev != "abcdef123456" || !dirty {
		t.Fatalf("vcs build info got (%q, %t), want (abcdef123456, true)", rev, dirty)
	}

	rev, dirty = serverBuildRevision(&debug.BuildInfo{
		Settings: []debug.BuildSetting{
			{Key: "-ldflags", Value: `-X pkg.injectedPlatformVersion=27107b05d6fe+dirty`},
		},
	})
	if rev != "27107b05d6fe" || !dirty {
		t.Fatalf("ldflags build info got (%q, %t), want (27107b05d6fe, true)", rev, dirty)
	}

	rev, dirty = serverBuildRevision(&debug.BuildInfo{})
	if rev != "unknown" || dirty {
		t.Fatalf("empty build info got (%q, %t), want (unknown, false)", rev, dirty)
	}

	// #7914: release directory and SOURCE_REVISIONS fallback when build info has no VCS revision.
	root := t.TempDir()
	releaseDir := filepath.Join(root, "releases", "app-b2382a1d-20261214045608")
	binPath := filepath.Join(releaseDir, "bin", "app-agent")
	if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	if err := os.WriteFile(binPath, []byte("bin"), 0o755); err != nil {
		t.Fatalf("write bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(releaseDir, "SOURCE_REVISIONS"), []byte("mcp-agent-builder-go=b2382a1d67651c094ee6204f786a79a0a3767b93\n"), 0o644); err != nil {
		t.Fatalf("write SOURCE_REVISIONS: %v", err)
	}
	currentLink := filepath.Join(root, "current")
	if err := os.Symlink(releaseDir, currentLink); err != nil {
		t.Fatalf("symlink current: %v", err)
	}
	rel, relRev := serverReleaseInfoFromExe(filepath.Join(currentLink, "bin", "app-agent"))
	if rel != "app-b2382a1d-20261214045608" || relRev != "b2382a1d67651c094ee6204f786a79a0a3767b93" {
		t.Fatalf("release info got (%q, %q), want (app-b2382a1d-20261214045608, b2382a1d67651c094ee6204f786a79a0a3767b93)", rel, relRev)
	}
}

func TestChatStatusPRFallbackCacheAndBackgroundLiveRefresh(t *testing.T) {
	var prState atomic.Value
	prState.Store("open")
	var delayMS atomic.Int64
	delayMS.Store(120)

	ghServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d := delayMS.Load(); d > 0 {
			time.Sleep(time.Duration(d) * time.Millisecond)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/pulls"):
			state := prState.Load().(string)
			fmt.Fprintf(w, `[{"number":42,"title":"PR fallback test","html_url":"https://example.com/pr/42","state":%q,"draft":false,"head":{"sha":"abc123"}}]`, state)
		case strings.HasSuffix(r.URL.Path, "/reviews"):
			fmt.Fprint(w, `[]`)
		case strings.HasSuffix(r.URL.Path, "/pulls/42"):
			fmt.Fprint(w, `{"mergeable_state":"clean"}`)
		case strings.HasSuffix(r.URL.Path, "/check-runs"):
			fmt.Fprint(w, `{"check_runs":[]}`)
		case strings.HasSuffix(r.URL.Path, "/status"):
			fmt.Fprint(w, `{"statuses":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghServer.Close()

	origURL := githubAPIURL
	githubAPIURL = ghServer.URL
	t.Cleanup(func() {
		githubAPIURL = origURL
		replyPRCache.Lock()
		replyPRCache.entries = make(map[[32]byte]replyPRCacheEntry)
		replyPRCache.lastKnown = make(map[[32]byte]replyPRLastKnown)
		replyPRCache.unavailableUntil = make(map[[32]byte]time.Time)
		replyPRCache.refreshing = make(map[[32]byte]bool)
		replyPRCache.Unlock()
	})
	replyPRCache.Lock()
	replyPRCache.entries = make(map[[32]byte]replyPRCacheEntry)
	replyPRCache.lastKnown = make(map[[32]byte]replyPRLastKnown)
	replyPRCache.unavailableUntil = make(map[[32]byte]time.Time)
	replyPRCache.refreshing = make(map[[32]byte]bool)
	replyPRCache.Unlock()

	sub := livefeed.Default.Subscribe()
	defer livefeed.Default.Unsubscribe(sub)

	const projectID = "proj-chat-status-pr-refresh"
	updatedCh := make(chan *filesnapshots.PullRequest, 4)
	onUpdated := func(pr *filesnapshots.PullRequest) {
		publishCrewPanelChanged(projectID)
		updatedCh <- pr
	}

	// 1. Cold open exceeds 20ms budget: returns nil immediately, then background
	// completion populates cache and emits a crew_panel live-feed notice.
	start := time.Now()
	first := cachedGitHubPullRequestStatusWithBudgetAndNotify(context.Background(), "tok-1", "org/repo", "feat-x", 20*time.Millisecond, onUpdated)
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("cold budgeted lookup blocked %v, want <100ms", elapsed)
	}
	if first != nil {
		t.Fatalf("expected nil on cold budget timeout, got %+v", first)
	}
	select {
	case pr := <-updatedCh:
		if pr == nil || pr.Number != 42 || pr.State != "open" {
			t.Fatalf("unexpected background PR update: %+v", pr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for background PR completion callback")
	}
	select {
	case <-sub.Wake:
		notices, _ := sub.Drain()
		found := false
		for _, n := range notices {
			if n.Kind == livefeed.CrewPanel && n.Project == projectID {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected CrewPanel notice for %s, got %+v", projectID, notices)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for livefeed notice after PR update")
	}

	// 2. Warm read hits cache immediately with PR #42.
	warm := cachedGitHubPullRequestStatusWithBudgetAndNotify(context.Background(), "tok-1", "org/repo", "feat-x", 20*time.Millisecond, onUpdated)
	if warm == nil || warm.Number != 42 || warm.State != "open" {
		t.Fatalf("expected warm cached PR #42 open, got %+v", warm)
	}

	// 3. After staleUntil expires, budgeted cold lookup must return last-known PR #42
	// instead of nil while refreshing in background and notifying on state change.
	replyPRCache.Lock()
	replyPRCache.entries = make(map[[32]byte]replyPRCacheEntry)
	replyPRCache.Unlock()
	prState.Store("closed")

	fallback := cachedGitHubPullRequestStatusWithBudgetAndNotify(context.Background(), "tok-1", "org/repo", "feat-x", 20*time.Millisecond, onUpdated)
	if fallback == nil || fallback.Number != 42 || fallback.State != "open" {
		t.Fatalf("expected last-known PR #42 fallback instead of hiding PR, got %+v", fallback)
	}
	select {
	case pr := <-updatedCh:
		if pr == nil || pr.Number != 42 || pr.State != "closed" {
			t.Fatalf("expected updated closed PR #42 callback, got %+v", pr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for refreshed closed PR callback")
	}
}
