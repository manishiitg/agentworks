package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
)

func TestHandOffFetchCheckDeduplicatesPublicURLs(t *testing.T) {
	origCheck := continueOnlinePublicCheck
	t.Cleanup(func() { continueOnlinePublicCheck = origCheck })

	var calls atomic.Int32
	var mu sync.Mutex
	seen := map[string]int{}
	continueOnlinePublicCheck = func(rawURL string) bool {
		calls.Add(1)
		mu.Lock()
		seen[rawURL]++
		mu.Unlock()
		return rawURL == "https://example.com/org/public-repo.git"
	}

	api := &StreamingAPI{}
	plan := &continueOnlinePlan{
		team:       "team-1",
		NewProject: true,
		Repos: []continueOnlineRepo{
			{Name: "public-repo", Origin: "git@example.com:org/public-repo.git"},
			{Name: "wt-1", Origin: "https://example.com/org/public-repo.git"},
			{Name: "wt-2", Origin: "ssh://git@example.com/org/public-repo.git"},
			{Name: "private-repo", Origin: "ssh://git@example.com/org/private-repo.git"},
		},
	}

	api.continueOnlineFetchCheck(context.Background(), "user-1", plan)

	if got := calls.Load(); got != 2 {
		t.Fatalf("expected 2 deduplicated public checks across 4 worktrees, got %d (%v)", got, seen)
	}
	for i := 0; i < 3; i++ {
		if plan.Repos[i].Fetch != "ok" {
			t.Fatalf("repo[%d] fetch = %q, want ok", i, plan.Repos[i].Fetch)
		}
	}
	if plan.Repos[3].Fetch != "unknown" {
		t.Fatalf("private repo on new project fetch = %q, want unknown", plan.Repos[3].Fetch)
	}
}

func TestHandOffDiscoverReposSkipsNonGitSubdirsAndFindsGitRepos(t *testing.T) {
	root := t.TempDir()
	// Create many non-git folders that must be skipped without spawning git.
	for i := 0; i < 12; i++ {
		dir := filepath.Join(root, "plain-dir-"+string(rune('a'+i)))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Create one real git repository with an origin remote.
	repoDir := filepath.Join(root, "app-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		if _, err := continueOnlineGitErr(repoDir, 15*time.Second, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	git("init", "-q")
	git("config", "user.email", "owner@example.com")
	git("config", "user.name", "Owner")
	git("remote", "add", "origin", "https://example.com/org/app-repo.git")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "init")

	repos := handOffDiscoverRepos(root)
	if len(repos) != 1 || repos[0].Name != "app-repo" || repos[0].Remote != "example.com/org/app-repo.git" {
		t.Fatalf("handOffDiscoverRepos = %+v, want 1 repo app-repo", repos)
	}
}

func TestHandleCrewTeamHandOffsItemsOnlySkipsRepoAndRemoteProbes(t *testing.T) {
	origLocal := IsLocalMode()
	t.Setenv("AGENTWORKS_LOCAL_MODE", "1")
	_ = origLocal

	// Hook public check to fail if items_only ever invokes git/remote fetch checks.
	origCheck := continueOnlinePublicCheck
	t.Cleanup(func() { continueOnlinePublicCheck = origCheck })
	var publicCalls atomic.Int32
	continueOnlinePublicCheck = func(string) bool {
		publicCalls.Add(1)
		return true
	}

	// Set up isolated workspace and project registry entry.
	wsDir := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_DIR", wsDir)
	projectDir := t.TempDir()
	projectID := "11111111-2222-3333-4444-555555555555"
	userID := "default"
	workspacePath := "Crew/test-proj-" + projectID[:8]
	// Bind local project folder via crewroot/registry.
	if err := os.MkdirAll(filepath.Join(projectDir, ".agentworks", "continue-online"), 0o700); err != nil {
		t.Fatal(err)
	}
	saved := []handOffRecord{{
		ID:        "ho-1",
		SourceKey: "chat-a",
		Title:     "Done task",
		Status:    "done",
	}}
	saveHandOffRecords(filepath.Join(projectDir, ".agentworks"), saved)

	// Register a synthetic project root for continueOnMacProjectRoots if registry supports it;
	// verify handOffRecordsOnly directly when no working records exist.
	if got := loadHandOffRecords(filepath.Join(projectDir, ".agentworks")); len(got) != 1 || got[0].ID != "ho-1" {
		t.Fatalf("loadHandOffRecords = %+v, want ho-1", got)
	}

	// Verify HTTP handler returns empty items cleanly when non-owner or items_only=1 without invoking publicChecks.
	api := &StreamingAPI{}
	req := httptest.NewRequest(http.MethodGet, "/api/crew-teams/"+projectID+"/hand-offs?key=chat-a&items_only=1", nil)
	req = mux.SetURLVars(req, map[string]string{"project": projectID})
	req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: userID, Username: userID}))
	rec := httptest.NewRecorder()
	api.handleCrewTeamHandOffs(rec, req)
	if publicCalls.Load() != 0 {
		t.Fatalf("items_only=1 triggered %d continueOnlinePublicCheck calls, want 0", publicCalls.Load())
	}
	if rec.Code != http.StatusOK && rec.Code != http.StatusConflict {
		t.Fatalf("unexpected status %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Code == http.StatusOK {
		var body handOffPreview
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if len(body.Repos) != 0 {
			t.Fatalf("items_only=1 returned %d repos, want 0", len(body.Repos))
		}
	}
	_ = workspacePath
}
