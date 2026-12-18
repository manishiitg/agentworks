package brainrepo

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNormalizeRepoSlug(t *testing.T) {
	valid := map[string]string{
		"example-org/docs":                     "example-org/docs",
		"https://github.com/example-org/docs":  "example-org/docs",
		"https://github.com/example-org/docs.git": "example-org/docs",
		"git@github.com:example-org/docs.git":  "example-org/docs",
	}
	for in, want := range valid {
		got, err := NormalizeRepoSlug(in)
		if err != nil || got != want {
			t.Fatalf("NormalizeRepoSlug(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "onlyone", "../evil/repo", "a/b/c", "owner/.."} {
		if _, err := NormalizeRepoSlug(bad); err == nil {
			t.Fatalf("NormalizeRepoSlug(%q) expected error, got nil", bad)
		}
	}
}

type fakeEmbedder struct{}

func (f fakeEmbedder) Model() string { return "test:fake-v1" }

func (f fakeEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, txt := range texts {
		lower := strings.ToLower(txt)
		vec := []float32{0.01, 0.01, 0.01}
		if strings.Contains(lower, "session expiry") || strings.Contains(lower, "login timeout") {
			vec[0] = 1.0
		}
		if strings.Contains(lower, "billing") || strings.Contains(lower, "invoice") {
			vec[1] = 1.0
		}
		out[i] = vec
	}
	return out, nil
}

func runTestGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestMirrorSyncIncrementalIndexAndHybridSearch(t *testing.T) {
	tmp := t.TempDir()
	originDir := filepath.Join(tmp, "origin")
	if err := os.MkdirAll(originDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, originDir, "init")
	if err := os.WriteFile(filepath.Join(originDir, "README.md"), []byte("# Engineering Handbook\n\n![badge](https://example.com/b.svg)\n\nArchitecture decisions, runbooks, and service guides for the platform.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(originDir, "auth.md"), []byte("# Auth\n\nSession expiry happens after 24 hours; refresh tokens rotate on use.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(originDir, "old.md"), []byte("# Old Guide\n\nDeprecated legacy note.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, originDir, "add", ".")
	runTestGit(t, originDir, "commit", "-m", "initial docs")

	mgr := NewManager(filepath.Join(tmp, "mirrors"), fakeEmbedder{})
	mgr.RemoteURLOverride = func(string) string { return originDir }

	ctx := context.Background()
	st, err := mgr.Sync(ctx, "example-org/handbook", "", true)
	if err != nil {
		t.Fatalf("initial Sync failed: %v", err)
	}
	if !st.Synced || st.HeadSHA == "" {
		t.Fatalf("expected synced status with SHA, got %+v", st)
	}
	if want := "Architecture decisions, runbooks, and service guides for the platform."; st.ReadmeSummary != want {
		t.Fatalf("ReadmeSummary = %q, want %q", st.ReadmeSummary, want)
	}

	// Semantic search ("login timeout") should find auth.md ("Session expiry") via fakeEmbedder.
	hits, err := mgr.Search(ctx, []string{"example-org/handbook"}, "", "login timeout", 5)
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(hits) == 0 || hits[0].Path != "auth.md" {
		t.Fatalf("expected auth.md as top semantic hit, got %+v", hits)
	}

	// Delete old.md and add billing.md, then force sync to verify incremental update + deletion.
	_ = os.Remove(filepath.Join(originDir, "old.md"))
	if err := os.WriteFile(filepath.Join(originDir, "billing.md"), []byte("# Billing\n\nInvoice reconciliation runs nightly.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, originDir, "add", "-A")
	runTestGit(t, originDir, "commit", "-m", "update docs")

	st2, err := mgr.Sync(ctx, "example-org/handbook", "", true)
	if err != nil {
		t.Fatalf("second Sync failed: %v", err)
	}
	if st2.HeadSHA == st.HeadSHA {
		t.Fatalf("expected updated HEAD SHA after new commit")
	}

	hits, err = mgr.Search(ctx, []string{"example-org/handbook"}, "", "invoice reconciliation", 5)
	if err != nil || len(hits) == 0 || hits[0].Path != "billing.md" {
		t.Fatalf("expected billing.md hit, got (%+v, %v)", hits, err)
	}

	hits, err = mgr.Search(ctx, []string{"example-org/handbook"}, "", "Deprecated legacy", 5)
	if err != nil {
		t.Fatalf("Search deleted doc failed: %v", err)
	}
	for _, h := range hits {
		if h.Path == "old.md" {
			t.Fatalf("deleted doc old.md should not be returned")
		}
	}
}

func TestAccessCheckerPermissionsAndCache(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		switch r.URL.Path {
		case "/repos/example-org/private-docs":
			if r.Header.Get("Authorization") == "Bearer tok-alice" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"private":true,"permissions":{"pull":true,"push":true}}`))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	checker := NewAccessChecker(srv.URL, 5*time.Minute)
	ctx := context.Background()

	// Empty token refused without network call.
	res := checker.Check(ctx, "bob", "", "example-org/private-docs")
	if res.Pull || res.Reason != "no_github_token" {
		t.Fatalf("expected no_github_token, got %+v", res)
	}
	if atomic.LoadInt32(&calls) != 0 {
		t.Fatalf("expected 0 HTTP calls for empty token")
	}

	// Alice allowed and cached.
	res = checker.Check(ctx, "alice", "tok-alice", "example-org/private-docs")
	if !res.Pull || !res.Push {
		t.Fatalf("expected alice pull+push, got %+v", res)
	}
	res2 := checker.Check(ctx, "alice", "tok-alice", "example-org/private-docs")
	if !res2.Pull || atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("expected cached result with 1 total call, got calls=%d", atomic.LoadInt32(&calls))
	}

	// Bob gets 404 even though Alice is cached.
	resBob := checker.Check(ctx, "bob", "tok-bob", "example-org/private-docs")
	if resBob.Pull || resBob.Reason != "github_404" {
		t.Fatalf("expected bob github_404, got %+v", resBob)
	}
}

type flakyBatchEmbedder struct {
	mu          sync.Mutex
	failSubstr  string
	failOnce    bool
	failed      bool
	batchSizes  []int
	totalCalls  int
}

func (e *flakyBatchEmbedder) Model() string { return "test:batch-v1" }

func (e *flakyBatchEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.totalCalls++
	e.batchSizes = append(e.batchSizes, len(texts))
	if e.failOnce && !e.failed && e.failSubstr != "" {
		for _, txt := range texts {
			if strings.Contains(txt, e.failSubstr) {
				e.failed = true
				return nil, errors.New("simulated cpu timeout")
			}
		}
	}
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{0.5, 0.5, 0.5}
	}
	return out, nil
}

func TestEmbedBatchingAndSameSHABackfill(t *testing.T) {
	tmp := t.TempDir()
	originDir := filepath.Join(tmp, "origin")
	if err := os.MkdirAll(originDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, originDir, "init")

	// Create one small doc and one large multi-chunk doc (> embedBatchSize chunks).
	if err := os.WriteFile(filepath.Join(originDir, "small.md"), []byte("# Small\n\nShort guide.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var large strings.Builder
	large.WriteString("# Large Architecture Guide\n\n")
	for i := 0; i < 12; i++ {
		large.WriteString("BACKFILL_MARKER ")
		large.WriteString(strings.Repeat("Detailed technical paragraph covering distributed scheduling and storage guarantees. ", 18))
		large.WriteString("\n\n")
	}
	if err := os.WriteFile(filepath.Join(originDir, "large.md"), []byte(large.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, originDir, "add", ".")
	runTestGit(t, originDir, "commit", "-m", "initial docs")

	emb := &flakyBatchEmbedder{failSubstr: "BACKFILL_MARKER", failOnce: true}
	mgr := NewManager(filepath.Join(tmp, "mirrors"), emb)
	mgr.RemoteURLOverride = func(string) string { return originDir }
	ctx := context.Background()

	// 1. Initial sync: small.md embeds, large.md fails once.
	st1, err := mgr.Sync(ctx, "example-org/docs", "", true)
	if err != nil {
		t.Fatalf("first Sync failed: %v", err)
	}
	if st1.FTSDocCount != 2 {
		t.Fatalf("first Sync FTSDocCount = %d, want 2", st1.FTSDocCount)
	}
	if st1.EmbeddingChunkCount != 1 {
		t.Fatalf("first Sync EmbeddingChunkCount = %d, want 1 (only small.md)", st1.EmbeddingChunkCount)
	}

	// 2. Second sync at the SAME HEAD SHA must backfill large.md in <= embedBatchSize batches without re-embedding small.md.
	emb.mu.Lock()
	callsAfterFirst := emb.totalCalls
	emb.batchSizes = nil
	emb.mu.Unlock()

	st2, err := mgr.Sync(ctx, "example-org/docs", "", true)
	if err != nil {
		t.Fatalf("second Sync (backfill) failed: %v", err)
	}
	if st2.HeadSHA != st1.HeadSHA {
		t.Fatalf("expected same HEAD SHA during backfill")
	}
	if st2.EmbeddingChunkCount <= st1.EmbeddingChunkCount+embedBatchSize {
		t.Fatalf("expected multi-chunk backfill on large.md, got EmbeddingChunkCount=%d", st2.EmbeddingChunkCount)
	}
	emb.mu.Lock()
	backfillBatches := append([]int(nil), emb.batchSizes...)
	callsAfterSecond := emb.totalCalls
	emb.mu.Unlock()
	if callsAfterSecond <= callsAfterFirst {
		t.Fatalf("expected backfill Embed calls, got %d -> %d", callsAfterFirst, callsAfterSecond)
	}
	for _, sz := range backfillBatches {
		if sz > embedBatchSize {
			t.Fatalf("batch size %d exceeded embedBatchSize %d", sz, embedBatchSize)
		}
	}

	// 3. Third sync at the SAME HEAD SHA must skip cleanly with zero Embed calls.
	st3, err := mgr.Sync(ctx, "example-org/docs", "", true)
	if err != nil {
		t.Fatalf("third Sync failed: %v", err)
	}
	if st3.EmbeddingChunkCount != st2.EmbeddingChunkCount {
		t.Fatalf("third Sync EmbeddingChunkCount = %d, want %d", st3.EmbeddingChunkCount, st2.EmbeddingChunkCount)
	}
	emb.mu.Lock()
	callsAfterThird := emb.totalCalls
	emb.mu.Unlock()
	if callsAfterThird != callsAfterSecond {
		t.Fatalf("expected 0 Embed calls once fully backfilled, got %d -> %d", callsAfterSecond, callsAfterThird)
	}
}
