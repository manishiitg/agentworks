package brainrepo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestNormalizeRepoSlug(t *testing.T) {
	valid := map[string]string{
		"example-org/docs":                        "example-org/docs",
		"https://github.com/example-org/docs":     "example-org/docs",
		"https://github.com/example-org/docs.git": "example-org/docs",
		"git@github.com:example-org/docs.git":     "example-org/docs",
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

func TestMirrorSyncIncrementalIndexAndFTSSearch(t *testing.T) {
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

	mgr := NewManager(filepath.Join(tmp, "mirrors"))
	mgr.RemoteURLOverride = func(string) string { return originDir }

	ctx := context.Background()
	st, err := mgr.Sync(ctx, "example-org/handbook", "", true)
	if err != nil {
		t.Fatalf("initial Sync failed: %v", err)
	}
	if !st.Synced || st.HeadSHA == "" || st.FTSDocCount != 3 {
		t.Fatalf("expected synced status with SHA and 3 docs, got %+v", st)
	}
	if want := "Architecture decisions, runbooks, and service guides for the platform."; st.ReadmeSummary != want {
		t.Fatalf("ReadmeSummary = %q, want %q", st.ReadmeSummary, want)
	}

	// FTS5 search ("session expiry") should find auth.md with mode "fts".
	hits, err := mgr.Search(ctx, []string{"example-org/handbook"}, "", "session expiry", 5)
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(hits) == 0 || hits[0].Path != "auth.md" || hits[0].Mode != "fts" {
		t.Fatalf("expected auth.md FTS hit, got %+v", hits)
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

func TestPartialCloneRecoveryAndLargeDocIndexing(t *testing.T) {
	tmp := t.TempDir()
	originDir := filepath.Join(tmp, "origin")
	if err := os.MkdirAll(originDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, originDir, "init")

	// Write a >512 KB markdown document to verify large decision logs are indexed in FTS5.
	largeBody := make([]byte, 0, 700*1024)
	largeBody = append(largeBody, []byte("# Decisions Log\n\n")...)
	chunk := []byte("Repeated architecture decision record entry for load testing.\n")
	for len(largeBody) < 650*1024 {
		largeBody = append(largeBody, chunk...)
	}
	largeBody = append(largeBody, []byte("\n## Final Decision\n\nUNIQUE_LARGE_DOC_TOKEN_9034 confirmed.\n")...)
	if err := os.WriteFile(filepath.Join(originDir, "DECISIONS.md"), largeBody, 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, originDir, "add", ".")
	runTestGit(t, originDir, "commit", "-m", "add large decisions log")

	mirrorsDir := filepath.Join(tmp, "mirrors")
	mgr := NewManager(mirrorsDir)
	mgr.RemoteURLOverride = func(string) string { return originDir }

	// Seed a broken partial .git directory (like an interrupted clone) with no valid HEAD or index.sqlite.
	repoDir, err := RepoDir(mirrorsDir, "example-org/large-docs")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	pre, err := mgr.Status("example-org/large-docs")
	if err != nil {
		t.Fatal(err)
	}
	if pre.Synced {
		t.Fatalf("partial .git without indexed HEAD must not report synced=true: %+v", pre)
	}

	// Sync must detect the invalid HEAD, wipe the partial dir, clone cleanly, and index the >512 KB file.
	ctx := context.Background()
	st, err := mgr.Sync(ctx, "example-org/large-docs", "", true)
	if err != nil {
		t.Fatalf("Sync recovery failed: %v", err)
	}
	if !st.Synced || st.HeadSHA == "" || st.FTSDocCount != 1 {
		t.Fatalf("expected recovered synced status with 1 doc, got %+v", st)
	}

	hits, err := mgr.Search(ctx, []string{"example-org/large-docs"}, "", "UNIQUE_LARGE_DOC_TOKEN_9034", 5)
	if err != nil || len(hits) == 0 || hits[0].Path != "DECISIONS.md" {
		t.Fatalf("expected DECISIONS.md hit for large doc, got (%+v, %v)", hits, err)
	}
}

func TestAccessCheckerMultiTokenCacheAndInvalidate(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		if r.URL.Path == "/repos/example-org/private-docs" && r.Header.Get("Authorization") == "Bearer tok-org" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"private":true,"permissions":{"pull":true,"push":false}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	checker := NewAccessChecker(srv.URL, 5*time.Minute)
	ctx := context.Background()

	// Candidate #1 gets 404 and is cached for (alice, repo, tok-personal).
	res1 := checker.Check(ctx, "alice", "tok-personal", "example-org/private-docs")
	if res1.Pull || res1.Reason != "github_404" {
		t.Fatalf("candidate 1 = %+v, want github_404", res1)
	}
	// Candidate #2 for the same user + repo must NOT hit candidate #1's negative cache.
	res2 := checker.Check(ctx, "alice", "tok-org", "example-org/private-docs")
	if !res2.Pull {
		t.Fatalf("candidate 2 = %+v, want pull=true", res2)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("expected 2 remote checks (one per token), got %d", got)
	}
	// Repeat calls hit each token's cache entry.
	_ = checker.Check(ctx, "alice", "tok-personal", "example-org/private-docs")
	_ = checker.Check(ctx, "alice", "tok-org", "example-org/private-docs")
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("expected cached repeats with 2 total calls, got %d", got)
	}
	// InvalidateUser clears all token entries for alice.
	checker.InvalidateUser("alice")
	_ = checker.Check(ctx, "alice", "tok-org", "example-org/private-docs")
	if got := atomic.LoadInt32(&calls); got != 3 {
		t.Fatalf("expected 3rd call after InvalidateUser, got %d", got)
	}
}

func TestExtractReadmeSummaryUTF8RuneTruncation(t *testing.T) {
	dir := t.TempDir()
	// Multi-byte UTF-8 characters crossing the 180-byte boundary must stay valid UTF-8.
	longText := strings.Repeat("日本語テスト・", 40)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Guide\n\n"+longText+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	summary := extractReadmeSummary(dir)
	if !utf8.ValidString(summary) {
		t.Fatalf("summary is not valid UTF-8: %q", summary)
	}
	if got := utf8.RuneCountInString(summary); got > readmeSummaryLimit {
		t.Fatalf("summary rune count = %d, want <= %d", got, readmeSummaryLimit)
	}
}
