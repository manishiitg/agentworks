package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/chatlog"
	workspacehandlers "github.com/manishiitg/coding-agent-loop/workspace/handlers"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/spf13/viper"
)

func TestCrewSnapshotWatchLooseTokenTracksLooseAndIgnoresRepoInternalEdits(t *testing.T) {
	root := t.TempDir()
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	repoDir := filepath.Join(realRoot, "repo-a")
	gitDir := filepath.Join(repoDir, ".git")
	if err := os.MkdirAll(gitDir, 0755); err != nil {
		t.Fatal(err)
	}

	w := &workspaceGitWatch{
		root:         realRoot,
		gen:          1,
		repos:        map[string]*workspaceGitCached{},
		listChanges:  1,
		looseChanges: 1,
	}
	watch := crewSnapshotWatch{w: w}
	if _, ok := watch.Token(repoDir); !ok {
		t.Fatal("Token returned ok=false")
	}
	watch.Located(repoDir, gitDir, gitDir)

	tok0, ok := watch.LooseToken()
	if !ok {
		t.Fatal("LooseToken ok=false")
	}

	// Non-structural edit inside a known repo must not advance LooseToken.
	w.note(filepath.Join(repoDir, "src", "main.go"), false)
	tok1, _ := watch.LooseToken()
	if tok1 != tok0 {
		t.Fatalf("repo-internal edit advanced LooseToken: %d -> %d", tok0, tok1)
	}

	// Edit to a loose file outside any repo must advance LooseToken.
	w.note(filepath.Join(realRoot, "notes.md"), false)
	tok2, _ := watch.LooseToken()
	if tok2 <= tok1 {
		t.Fatalf("loose file edit did not advance LooseToken: %d -> %d", tok1, tok2)
	}

	// Edit to root .gitignore must advance LooseToken.
	w.note(filepath.Join(realRoot, ".gitignore"), false)
	tok3, _ := watch.LooseToken()
	if tok3 <= tok2 {
		t.Fatalf("root .gitignore edit did not advance LooseToken: %d -> %d", tok2, tok3)
	}

	// Structural change on a repo's .git must advance LooseToken.
	w.note(filepath.Join(repoDir, ".git"), true)
	tok4, _ := watch.LooseToken()
	if tok4 <= tok3 {
		t.Fatalf("repo .git structural event did not advance LooseToken: %d -> %d", tok3, tok4)
	}
}

func TestReplyPRUnavailableCooldownAppliesOnlyToBudgetedLookups(t *testing.T) {
	var hits atomic.Int32
	var failUpstream atomic.Bool
	failUpstream.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if failUpstream.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if strings.Contains(r.URL.Path, "/pulls") && !strings.Contains(r.URL.Path, "/reviews") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"number":91,"html_url":"https://github.com/acme/repo/pull/91","state":"open","head":{"sha":"abc123","ref":"feat-cool"}}]`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/check-runs") {
			_, _ = w.Write([]byte(`{"total_count":0,"check_runs":[]}`))
			return
		}
		if strings.Contains(r.URL.Path, "/status") {
			_, _ = w.Write([]byte(`{"state":"pending","total_count":0}`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	oldURL := githubAPIURL
	githubAPIURL = srv.URL
	defer func() { githubAPIURL = oldURL }()

	// First budgeted lookup fails -> records unavailable cooldown.
	if pr := cachedGitHubPullRequestStatusWithBudget(context.Background(), "tok-cool", "acme/repo", "feat-cool", 500*time.Millisecond); pr != nil && pr.State != "unavailable" {
		t.Fatalf("first budgeted lookup = %+v, want nil or unavailable", pr)
	}
	afterFirst := hits.Load()
	if afterFirst != 1 {
		t.Fatalf("hits after first lookup = %d, want 1", afterFirst)
	}

	// Second budgeted lookup during cooldown must not hit upstream again.
	if pr := cachedGitHubPullRequestStatusWithBudget(context.Background(), "tok-cool", "acme/repo", "feat-cool", 500*time.Millisecond); pr != nil {
		t.Fatalf("cooldown budgeted lookup = %+v, want nil", pr)
	}
	if hits.Load() != afterFirst {
		t.Fatalf("budgeted lookup bypassed unavailable cooldown: hits=%d want=%d", hits.Load(), afterFirst)
	}

	// Explicit synchronous retry (coldBudget == 0) must bypass cooldown and recover.
	failUpstream.Store(false)
	pr := cachedGitHubPullRequestStatusWithBudget(context.Background(), "tok-cool", "acme/repo", "feat-cool", 0)
	if pr == nil || pr.Number != 91 {
		t.Fatalf("explicit retry did not recover PR: %+v", pr)
	}
}

func TestPersistChatTailSeedsSourceAfterFirstWriteAndAvoidsNoSourceFallback(t *testing.T) {
	docs := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docs)
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	priorDocs := viper.Get("docs-dir")
	viper.Set("docs-dir", docs)
	t.Cleanup(func() { viper.Set("docs-dir", priorDocs) })
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"creator"}]}`)

	const root = "Workflow/example"
	const session = "persist-seed-new"
	path := root + "/builder/conversation/2026-12-01/" + chatHistoryConversationFileName(session)

	var fullReads, fullWrites, appendCalls atomic.Int64
	router := gin.New()
	router.Any("/api/documents/*filepath", func(c *gin.Context) {
		p := strings.TrimPrefix(c.Param("filepath"), "/")
		if p == path && c.Request.Method == http.MethodGet && c.Query("header_only") != "true" {
			fullReads.Add(1)
		}
		if p == path && c.Request.Method == http.MethodPut {
			fullWrites.Add(1)
		}
		if p == path+"/append-history" && c.Request.Method == http.MethodPost {
			appendCalls.Add(1)
		}
		workspacehandlers.HandleDocumentRequest(c)
	})
	upstream := httptest.NewServer(router)
	defer upstream.Close()
	t.Setenv("WORKSPACE_API_URL", upstream.URL)

	api := &StreamingAPI{}
	turn1 := []llmtypes.MessageContent{
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "first question"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "first answer"),
	}
	// Turn 1 starts with NO resumeHistorySources entry (brand-new session).
	api.persistChatConversationToPathWithTerminalSession(session, "", "multi-agent", "owner", turn1, nil, nil, path)
	if fullWrites.Load() != 1 {
		t.Fatalf("turn 1 fullWrites = %d, want 1", fullWrites.Load())
	}
	api.conversationMux.RLock()
	seeded := api.resumeHistorySources[session]
	api.conversationMux.RUnlock()
	if seeded == nil || !seeded.prefixStable {
		t.Fatalf("expected turn 1 full write to seed prefixStable resumeHistorySources, got %+v", seeded)
	}

	// Turn 2 must take the append-only tail fast path with zero full reads/writes.
	turn2 := append(append([]llmtypes.MessageContent(nil), turn1...),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "second question"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "second answer"),
	)
	readsBefore, writesBefore := fullReads.Load(), fullWrites.Load()
	api.persistChatConversationToPathWithTerminalSession(session, "", "multi-agent", "owner", turn2, nil, nil, path)
	if appendCalls.Load() != 1 {
		t.Fatalf("turn 2 appendCalls = %d, want 1", appendCalls.Load())
	}
	if fullReads.Load() != readsBefore || fullWrites.Load() != writesBefore {
		t.Fatalf("turn 2 fell back to full read/write: reads=%d->%d writes=%d->%d", readsBefore, fullReads.Load(), writesBefore, fullWrites.Load())
	}

	// Verify persisted transcript on disk has all 4 messages intact.
	local := filepath.Join(docs, filepath.FromSlash(path))
	data, err := chatlog.Load(local)
	if err != nil {
		t.Fatalf("chatlog.Load: %v", err)
	}
	var doc struct {
		History []llmtypes.MessageContent `json:"conversation_history"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(doc.History) != 4 {
		t.Fatalf("persisted history len = %d, want 4", len(doc.History))
	}
}

func TestDesktopProxyCacheIsolationSingleflightInvalidationAndStaleOn502(t *testing.T) {
	desktopTestEnvironment(t)
	resetDesktopProxyCacheForTest()
	t.Cleanup(func() {
		resetDesktopProxyCacheForTest()
		clearDesktopProxyUnreachable("conn-1")
	})

	var tabHits, authHits, postHits atomic.Int32
	var tabVersion atomic.Int32
	tabVersion.Store(1)

	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/crew-teams/proj-1/tab":
			n := tabHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Set-Cookie", "remote=secret")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":   r.Header.Get("Authorization"),
				"version": tabVersion.Load(),
				"hit":     n,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/auth/me":
			n := authHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"hit": n})
		case r.Method == http.MethodPost && r.URL.Path == "/api/crew-teams/proj-1/tab":
			postHits.Add(1)
			tabVersion.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer remote.Close()

	if err := writeDesktopConnections("owner-a", []desktopConnection{{ID: "conn-1", Server: remote.URL, Token: "tok-a", User: UserInfo{ID: "u-a"}}}); err != nil {
		t.Fatal(err)
	}
	if err := writeDesktopConnections("owner-b", []desktopConnection{{ID: "conn-1", Server: remote.URL, Token: "tok-b", User: UserInfo{ID: "u-b"}}}); err != nil {
		t.Fatal(err)
	}

	api := &StreamingAPI{}
	proxyCall := func(method, owner, apiPath string) *httptest.ResponseRecorder {
		r := desktopTestRequest(method, "/api/connections/conn-1/"+apiPath, "", owner)
		r = mux.SetURLVars(r, map[string]string{"connection": "conn-1", "path": apiPath})
		w := httptest.NewRecorder()
		api.handleDesktopConnectionProxy(w, r)
		return w
	}

	// 1. Allowlisted GET caches on second call and strips Set-Cookie.
	w1 := proxyCall(http.MethodGet, "owner-a", "api/crew-teams/proj-1/tab")
	if w1.Code != 200 || w1.Header().Get("X-AgentWorks-Proxy-Cache") != "miss" || w1.Header().Get("Set-Cookie") != "" {
		t.Fatalf("first call: code=%d cache=%q cookie=%q", w1.Code, w1.Header().Get("X-AgentWorks-Proxy-Cache"), w1.Header().Get("Set-Cookie"))
	}
	w2 := proxyCall(http.MethodGet, "owner-a", "api/crew-teams/proj-1/tab")
	if w2.Code != 200 || w2.Header().Get("X-AgentWorks-Proxy-Cache") != "hit" || tabHits.Load() != 1 {
		t.Fatalf("second call did not hit cache: code=%d cache=%q hits=%d", w2.Code, w2.Header().Get("X-AgentWorks-Proxy-Cache"), tabHits.Load())
	}

	// 2. Owner B must NEVER receive Owner A's cached response.
	wb := proxyCall(http.MethodGet, "owner-b", "api/crew-teams/proj-1/tab")
	if wb.Code != 200 || !strings.Contains(wb.Body.String(), "Bearer tok-b") || strings.Contains(wb.Body.String(), "tok-a") {
		t.Fatalf("cross-owner cache leak: code=%d body=%s", wb.Code, wb.Body.String())
	}

	// 3. Non-allowlisted GET (/api/auth/me) is never cached.
	_ = proxyCall(http.MethodGet, "owner-a", "api/auth/me")
	_ = proxyCall(http.MethodGet, "owner-a", "api/auth/me")
	if authHits.Load() != 2 {
		t.Fatalf("/api/auth/me was cached: hits=%d want=2", authHits.Load())
	}

	// 4. Mutation through proxy invalidates Owner A's cache immediately.
	wPost := proxyCall(http.MethodPost, "owner-a", "api/crew-teams/proj-1/tab")
	if wPost.Code != 200 || postHits.Load() != 1 {
		t.Fatalf("mutation failed: code=%d", wPost.Code)
	}
	wAfterMut := proxyCall(http.MethodGet, "owner-a", "api/crew-teams/proj-1/tab")
	if wAfterMut.Code != 200 || !strings.Contains(wAfterMut.Body.String(), `"version":2`) {
		t.Fatalf("post-mutation GET served stale cache: code=%d body=%s", wAfterMut.Code, wAfterMut.Body.String())
	}

	// 5. SSE /api/live change frame (even split across writes) invalidates cache.
	rec := httptest.NewRecorder()
	lw := &desktopLiveInvalidatingWriter{ResponseWriter: rec, owner: "owner-a", connID: "conn-1"}
	_, _ = io.WriteString(lw, "event: cha")
	_, _ = io.WriteString(lw, "nge\ndata: {}\n\n")
	tabVersion.Store(3)
	wAfterLive := proxyCall(http.MethodGet, "owner-a", "api/crew-teams/proj-1/tab")
	if wAfterLive.Code != 200 || !strings.Contains(wAfterLive.Body.String(), `"version":3`) {
		t.Fatalf("SSE /api/live change did not invalidate cache: code=%d body=%s", wAfterLive.Code, wAfterLive.Body.String())
	}

	// 6. Stale-on-502 fallback during unreachable cooldown serves cached 200.
	// Expire freshUntil and staleUntil but keep errUntil valid.
	desktopProxyCache.Lock()
	for k, e := range desktopProxyCache.entries {
		if e.owner == "owner-a" {
			e.freshUntil = time.Now().Add(-time.Second)
			e.staleUntil = time.Now().Add(-time.Second)
			e.errUntil = time.Now().Add(time.Minute)
			desktopProxyCache.entries[k] = e
		}
	}
	desktopProxyCache.Unlock()
	markDesktopProxyUnreachable("conn-1")
	wStaleErr := proxyCall(http.MethodGet, "owner-a", "api/crew-teams/proj-1/tab")
	if wStaleErr.Code != 200 || wStaleErr.Header().Get("X-AgentWorks-Proxy-Cache") != "stale-error" {
		t.Fatalf("cooldown fallback failed: code=%d cache=%q body=%s", wStaleErr.Code, wStaleErr.Header().Get("X-AgentWorks-Proxy-Cache"), wStaleErr.Body.String())
	}
}

func TestDesktopAgentNetworkRowsParallelSWRAndCooldownFallback(t *testing.T) {
	desktopTestEnvironment(t)
	resetDesktopAgentNetworkCacheForTest()
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Cleanup(func() {
		resetDesktopAgentNetworkCacheForTest()
		clearDesktopProxyUnreachable("net-a")
		clearDesktopProxyUnreachable("net-b")
	})

	var hitsA, hitsB atomic.Int32
	makeServer := func(counter *atomic.Int32, name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			counter.Add(1)
			time.Sleep(80 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"agents": []map[string]any{
					{"id": "agent:owner/" + name, "target": "agent:owner/" + name, "agent_id": "id-" + name, "name": name},
				},
			})
		}))
	}
	srvA := makeServer(&hitsA, "alpha")
	defer srvA.Close()
	srvB := makeServer(&hitsB, "beta")
	defer srvB.Close()

	if err := writeDesktopConnections("owner", []desktopConnection{
		{ID: "net-a", Server: srvA.URL, Token: "t-a", User: UserInfo{ID: "u1"}},
		{ID: "net-b", Server: srvB.URL, Token: "t-b", User: UserInfo{ID: "u2"}},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Parallel fetch across both connections completes in < 150 ms (vs >= 160 ms sequential).
	start := time.Now()
	rows, note := desktopAgentNetworkRows(context.Background(), "owner")
	elapsed := time.Since(start)
	if note != "" || len(rows) != 2 {
		t.Fatalf("rows=%d note=%q", len(rows), note)
	}
	if elapsed >= 150*time.Millisecond {
		t.Fatalf("network rows took %v, expected parallel execution (< 150ms)", elapsed)
	}

	// 2. Second call hits fresh SWR cache with zero extra upstream calls.
	rows2, note2 := desktopAgentNetworkRows(context.Background(), "owner")
	if note2 != "" || len(rows2) != 2 || hitsA.Load() != 1 || hitsB.Load() != 1 {
		t.Fatalf("second call did not hit cache: rows=%d hitsA=%d hitsB=%d", len(rows2), hitsA.Load(), hitsB.Load())
	}

	// 3. Cooldown on net-a serves stale cached rows without hitting upstream.
	desktopAgentNetworkCache.Lock()
	for k, e := range desktopAgentNetworkCache.entries {
		if e.connID == "net-a" {
			e.freshUntil = time.Now().Add(-time.Second)
			e.staleUntil = time.Now().Add(-time.Second)
			e.errUntil = time.Now().Add(time.Minute)
			desktopAgentNetworkCache.entries[k] = e
		}
	}
	desktopAgentNetworkCache.Unlock()
	markDesktopProxyUnreachable("net-a")
	rows3, note3 := desktopAgentNetworkRows(context.Background(), "owner")
	if note3 != "" || len(rows3) != 2 || hitsA.Load() != 1 {
		t.Fatalf("cooldown fallback failed: rows=%d note=%q hitsA=%d", len(rows3), note3, hitsA.Load())
	}

	// 4. Invalidation clears cache and fetches fresh on next call (once cooldown cleared).
	clearDesktopProxyUnreachable("net-a")
	invalidateDesktopAgentNetworkCache("owner", "net-a")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = desktopAgentNetworkRows(context.Background(), "owner")
		}()
	}
	wg.Wait()
	if hitsA.Load() != 2 {
		t.Fatalf("post-invalidation concurrent calls were not coalesced: hitsA=%d want=2", hitsA.Load())
	}
}
