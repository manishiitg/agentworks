package server

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// #3220: a reused status must go stale for every change that alters it (or the Changes view shows old files), and
// only for those (or every worktree commit re-reads the whole folder).
func TestWorkspaceGitWatchStaleOnlyForAffectingChanges(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "work")
	main := filepath.Join(root, "app")
	common := filepath.Join(main, ".git")
	tree := filepath.Join(root, "app-fix")
	treeGit := filepath.Join(common, "worktrees", "app-fix")
	other := filepath.Join(root, "notes")

	fresh := func() *workspaceGitWatch {
		w := &workspaceGitWatch{root: root, repos: map[string]*workspaceGitCached{}}
		for dir, gitDir := range map[string]string{main: common, tree: treeGit, other: filepath.Join(other, ".git")} {
			c := common
			if dir == other {
				c = gitDir
			}
			branch := "main"
			if dir == tree {
				branch = "fix"
			}
			repo := workspaceGitRepo{Branch: branch, Upstream: "origin/" + branch, Files: []workspaceGitFile{{Path: "a.txt"}}}
			w.store(dir, w.begin(dir), repo, gitDir, c)
		}
		return w
	}
	cases := []struct {
		name  string
		path  string
		stale []string
	}{
		{"edit in the main checkout", filepath.Join(main, "src", "a.go"), []string{main}},
		{"edit in a worktree", filepath.Join(tree, "a.go"), []string{tree}},
		{"worktree commit writes its own index", filepath.Join(treeGit, "index"), []string{tree}},
		{"commit writes objects", filepath.Join(common, "objects", "ab", "cdef"), nil},
		{"main checkout index", filepath.Join(common, "index"), []string{main}},
		// Live: commits and fetches by other agents' worktrees kept every checkout of the repository stale.
		{"a commit on the worktree's branch", filepath.Join(common, "refs", "heads", "fix.lock"), []string{tree}},
		{"a fetch moved the main checkout's upstream", filepath.Join(common, "refs", "remotes", "origin", "main"), []string{main}},
		{"another agent's branch moved", filepath.Join(common, "refs", "heads", "other"), nil},
		{"a fetch", filepath.Join(common, "FETCH_HEAD"), nil},
		{"refs repacked", filepath.Join(common, "packed-refs"), []string{main, tree}},
		{"outside every checkout", filepath.Join(root, "README.md"), nil},
	}
	for _, tc := range cases {
		w := fresh()
		w.note(tc.path, false)
		want := map[string]bool{}
		for _, dir := range tc.stale {
			want[dir] = true
		}
		for _, dir := range []string{main, tree, other} {
			if _, ok := w.cached(dir); ok == want[dir] {
				t.Errorf("%s: %s reused=%t, want stale=%t", tc.name, dir, ok, want[dir])
			}
		}
	}

	// #3878: macOS asks for a rescan of one folder when it coalesces changes below it. Only the checkouts at, below
	// or around that folder go stale, not every checkout of the project.
	rescans := []struct {
		name  string
		path  string
		stale []string
	}{
		{"a busy folder inside the main checkout", filepath.Join(main, "node_modules"), []string{main}},
		{"a folder outside every checkout", filepath.Join(root, "docs"), nil},
		{"the repository's Git folder", common, []string{main, tree}},
		{"Git's object store", filepath.Join(common, "objects"), nil},
		{"the whole project", root, []string{main, tree, other}},
	}
	for _, tc := range rescans {
		w := fresh()
		w.rescan(tc.path)
		want := map[string]bool{}
		for _, dir := range tc.stale {
			want[dir] = true
		}
		for _, dir := range []string{main, tree, other} {
			if _, ok := w.cached(dir); ok == want[dir] {
				t.Errorf("rescan %s: %s reused=%t, want stale=%t", tc.name, dir, ok, want[dir])
			}
		}
	}

	// A change during a read keeps the result stale; callers filter the returned files in place.
	w := fresh()
	token := w.begin(main)
	w.note(filepath.Join(main, "b.go"), false)
	w.store(main, token, workspaceGitRepo{}, common, common)
	if _, ok := w.cached(main); ok {
		t.Fatal("a status read across a change was reused")
	}
	repo, _ := w.cached(tree)
	repo.Files[0].Path = "changed"
	if again, _ := w.cached(tree); again.Files[0].Path != "a.txt" {
		t.Fatal("filtering a returned status changed the kept one")
	}
}

// A reused clean checkout crashed the Files view: its file list came back as null.
func TestWorkspaceGitReusedCleanCheckoutKeepsEmptyFileList(t *testing.T) {
	out, err := json.Marshal(workspaceGitCloneRepo(workspaceGitRepo{Files: []workspaceGitFile{}}))
	if err != nil || !strings.Contains(string(out), `"files":[]`) {
		t.Fatalf("clean checkout: %s %v", out, err)
	}
}

func TestWorkspaceGitWatchIgnoresGitignoredUntrackedNoise(t *testing.T) {
	root := t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	repo := filepath.Join(root, "app")
	if err := os.MkdirAll(filepath.Join(repo, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("logs/\ncache/\n*.tmp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "logs", "tracked.log"), []byte("tracked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".gitignore", "app.go")
	runGit("add", "-f", "logs/tracked.log")
	runGit("commit", "-q", "-m", "init")

	gitDir := filepath.Join(repo, ".git")
	w := &workspaceGitWatch{root: root, gen: 1, repos: map[string]*workspaceGitCached{}}
	w.store(repo, w.begin(repo), workspaceGitRepo{Branch: "main"}, gitDir, gitDir)
	snapWatch := crewSnapshotWatch{w: w}
	tok0, ok := snapWatch.Token(repo)
	if !ok {
		t.Fatal("expected snapshot watch token")
	}

	var probes atomic.Int32
	origIgnore := workspaceGitPathIgnored
	workspaceGitPathIgnored = func(dir, rel string) bool {
		probes.Add(1)
		return origIgnore(dir, rel)
	}
	t.Cleanup(func() { workspaceGitPathIgnored = origIgnore })

	// 1. Repeated writes to a gitignored untracked log file probe git once and never invalidate.
	logFile := filepath.Join(repo, "logs", "server_debug.log")
	w.note(logFile, false)
	w.note(logFile, false)
	w.note(logFile, false)
	if probes.Load() != 1 {
		t.Fatalf("expected 1 git check-ignore probe (cached after first), got %d", probes.Load())
	}
	if _, ok := w.cached(repo); !ok {
		t.Fatal("gitignored untracked log write invalidated cached status")
	}
	if tok1, _ := snapWatch.Token(repo); tok1 != tok0 {
		t.Fatalf("gitignored untracked log write changed snapshot token: %d -> %d", tok0, tok1)
	}

	// 2. Rescan of a completely ignored directory with zero tracked files (cache/) does not invalidate.
	w.rescan(filepath.Join(repo, "cache"))
	if _, ok := w.cached(repo); !ok {
		t.Fatal("rescan of completely ignored untracked dir invalidated cached status")
	}

	// 3. Rescan of an ignored directory that contains a force-tracked file (logs/) MUST invalidate.
	w.rescan(filepath.Join(repo, "logs"))
	if _, ok := w.cached(repo); ok {
		t.Fatal("rescan of ignored dir containing tracked file failed to invalidate")
	}

	// Re-store fresh cache and verify tracked file inside ignored dir invalidates via note().
	w.store(repo, w.begin(repo), workspaceGitRepo{Branch: "main"}, gitDir, gitDir)
	w.note(filepath.Join(repo, "logs", "tracked.log"), false)
	if _, ok := w.cached(repo); ok {
		t.Fatal("edit to force-tracked file inside ignored dir failed to invalidate")
	}

	// Re-store fresh cache and verify normal source edit invalidates.
	w.store(repo, w.begin(repo), workspaceGitRepo{Branch: "main"}, gitDir, gitDir)
	w.note(filepath.Join(repo, "app.go"), false)
	if _, ok := w.cached(repo); ok {
		t.Fatal("edit to tracked source file failed to invalidate")
	}

	// Re-store fresh cache, warm ignore cache for scratch.tmp, then edit .gitignore -> clears cache & invalidates.
	w.store(repo, w.begin(repo), workspaceGitRepo{Branch: "main"}, gitDir, gitDir)
	w.note(filepath.Join(repo, "scratch.tmp"), false)
	if _, ok := w.cached(repo); !ok {
		t.Fatal("gitignored *.tmp write invalidated cached status")
	}
	w.note(filepath.Join(repo, ".gitignore"), false)
	if _, ok := w.cached(repo); ok {
		t.Fatal("editing .gitignore failed to invalidate cached status")
	}
	w.mu.Lock()
	cleared := len(w.repos[repo].ignored) == 0 && len(w.repos[repo].notIgnored) == 0
	w.mu.Unlock()
	if !cleared {
		t.Fatal("editing .gitignore did not clear ignore cache")
	}
}

// #5873: noteBatch must coalesce uncached paths into one git check-ignore call
// per repo, skip redundant probes once a repo is already marked in the batch,
// and keep refs/remotes fetches from invalidating filesnapshots reuse tokens.
func TestWorkspaceGitWatchNoteBatchSingleGitCallAndRemoteRefIsolation(t *testing.T) {
	root := t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	repo := filepath.Join(root, "app")
	if err := os.MkdirAll(filepath.Join(repo, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("logs/\n*.tmp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".gitignore", "app.go")
	runGit("commit", "-q", "-m", "init")

	gitDir := filepath.Join(repo, ".git")
	w := &workspaceGitWatch{root: root, gen: 1, repos: map[string]*workspaceGitCached{}}
	w.store(repo, w.begin(repo), workspaceGitRepo{Branch: "main", Upstream: "origin/main"}, gitDir, gitDir)
	snapWatch := crewSnapshotWatch{w: w}
	tok0, ok := snapWatch.Token(repo)
	if !ok {
		t.Fatal("expected snapshot watch token")
	}

	var singleCalls, batchCalls atomic.Int32
	origSingle := workspaceGitPathIgnored
	origBatch := workspaceGitPathsIgnored
	workspaceGitPathIgnored = func(dir, rel string) bool {
		singleCalls.Add(1)
		return origSingle(dir, rel)
	}
	workspaceGitPathsIgnored = func(dir string, rels []string) map[string]bool {
		batchCalls.Add(1)
		return origBatch(dir, rels)
	}
	t.Cleanup(func() {
		workspaceGitPathIgnored = origSingle
		workspaceGitPathsIgnored = origBatch
	})

	// 1. 25 uncached ignored files in one batch -> 1 batched git call, 0 invalidation.
	events := make([]crewTreeEvent, 0, 25)
	for i := range 25 {
		events = append(events, crewTreeEvent{name: filepath.Join(repo, "logs", fmt.Sprintf("f%02d.log", i))})
	}
	w.noteBatch(events)
	if batchCalls.Load() != 1 || singleCalls.Load() != 0 {
		t.Fatalf("expected 1 batched check-ignore call and 0 single calls, got batch=%d single=%d", batchCalls.Load(), singleCalls.Load())
	}
	if _, ok := w.cached(repo); !ok {
		t.Fatal("batched gitignored writes invalidated cached status")
	}
	if tok1, _ := snapWatch.Token(repo); tok1 != tok0 {
		t.Fatalf("batched gitignored writes changed snapshot token: %d -> %d", tok0, tok1)
	}

	// 2. If the batch already invalidates the repo (e.g. .git/index), skip probing 20 more paths.
	batchCalls.Store(0)
	singleCalls.Store(0)
	markedEvents := []crewTreeEvent{{name: filepath.Join(gitDir, "index")}}
	for i := range 20 {
		markedEvents = append(markedEvents, crewTreeEvent{name: filepath.Join(repo, fmt.Sprintf("new_%02d.go", i))})
	}
	w.noteBatch(markedEvents)
	if batchCalls.Load() != 0 || singleCalls.Load() != 0 {
		t.Fatalf("expected 0 check-ignore calls when repo already marked in batch, got batch=%d single=%d", batchCalls.Load(), singleCalls.Load())
	}
	if _, ok := w.cached(repo); ok {
		t.Fatal(".git/index failed to invalidate cached status")
	}
	tokAfterIndex, _ := snapWatch.Token(repo)
	if tokAfterIndex == tok0 {
		t.Fatal(".git/index failed to advance snapshot token")
	}

	// 3. Upstream fetch (refs/remotes/origin/main.lock) invalidates Changes view status
	//    but must NOT advance filesnapshots' snapshot token.
	w.store(repo, w.begin(repo), workspaceGitRepo{Branch: "main", Upstream: "origin/main"}, gitDir, gitDir)
	tokBeforeFetch, _ := snapWatch.Token(repo)
	w.noteBatch([]crewTreeEvent{{name: filepath.Join(gitDir, "refs", "remotes", "origin", "main.lock")}})
	if _, ok := w.cached(repo); ok {
		t.Fatal("refs/remotes/origin/main.lock failed to invalidate Changes view status")
	}
	if tokAfterFetch, _ := snapWatch.Token(repo); tokAfterFetch != tokBeforeFetch {
		t.Fatalf("refs/remotes/origin/main.lock unexpectedly invalidated snapshot token: %d -> %d", tokBeforeFetch, tokAfterFetch)
	}

	// 4. Local branch ref (refs/heads/main.lock) invalidates BOTH status and snapshot token.
	w.store(repo, w.begin(repo), workspaceGitRepo{Branch: "main", Upstream: "origin/main"}, gitDir, gitDir)
	w.noteBatch([]crewTreeEvent{{name: filepath.Join(gitDir, "refs", "heads", "main.lock")}})
	if _, ok := w.cached(repo); ok {
		t.Fatal("refs/heads/main.lock failed to invalidate Changes view status")
	}
	if tokAfterHead, _ := snapWatch.Token(repo); tokAfterHead == tokBeforeFetch {
		t.Fatal("refs/heads/main.lock failed to advance snapshot token")
	}
}

func TestWorkspaceGitWatchSkipsCheckIgnoreOnAlreadyDirtyRepoAndKeepsSiblingsReused(t *testing.T) {
	root := t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	dirtyRepo := filepath.Join(root, "wt-active")
	siblingRepo := filepath.Join(root, "reference-repo")
	for _, dir := range []string{dirtyRepo, siblingRepo} {
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	w := &workspaceGitWatch{root: root, gen: 1, repos: map[string]*workspaceGitCached{}}
	w.store(dirtyRepo, w.begin(dirtyRepo), workspaceGitRepo{Branch: "feature"}, filepath.Join(dirtyRepo, ".git"), filepath.Join(dirtyRepo, ".git"))
	w.store(siblingRepo, w.begin(siblingRepo), workspaceGitRepo{Branch: "main"}, filepath.Join(siblingRepo, ".git"), filepath.Join(siblingRepo, ".git"))
	snapWatch := crewSnapshotWatch{w: w}
	dirtyTok0, ok := snapWatch.Token(dirtyRepo)
	if !ok {
		t.Fatal("expected dirtyRepo token")
	}
	siblingTok0, ok := snapWatch.Token(siblingRepo)
	if !ok {
		t.Fatal("expected siblingRepo token")
	}

	var probeCalls atomic.Int64
	origSingle, origBatch := workspaceGitPathIgnored, workspaceGitPathsIgnored
	workspaceGitPathIgnored = func(dir, rel string) bool {
		probeCalls.Add(1)
		return strings.HasSuffix(rel, ".log")
	}
	workspaceGitPathsIgnored = func(dir string, rels []string) map[string]bool {
		probeCalls.Add(1)
		out := make(map[string]bool, len(rels))
		for _, r := range rels {
			if strings.HasSuffix(r, ".log") {
				out[r] = true
			}
		}
		return out
	}
	t.Cleanup(func() {
		workspaceGitPathIgnored = origSingle
		workspaceGitPathsIgnored = origBatch
	})

	// Batch 1: unignored file marks dirtyRepo dirty (1 check-ignore call); sibling stays clean.
	w.noteBatch([]crewTreeEvent{{name: filepath.Join(dirtyRepo, "file_000.go")}})
	if probeCalls.Load() != 1 {
		t.Fatalf("expected 1 check-ignore call on clean repo, got %d", probeCalls.Load())
	}
	if _, ok := w.cached(dirtyRepo); ok {
		t.Fatal("dirtyRepo should be invalidated after unignored write")
	}
	if _, ok := w.cached(siblingRepo); !ok {
		t.Fatal("siblingRepo should remain cached")
	}

	// Batches 2..51 (burst worktree checkout / multi-file write): dirtyRepo is ALREADY dirty
	// in both Changes view and filesnapshots, so zero extra check-ignore subprocesses may run.
	for b := 0; b < 50; b++ {
		batch := make([]crewTreeEvent, 0, 32)
		for i := 0; i < 32; i++ {
			batch = append(batch, crewTreeEvent{name: filepath.Join(dirtyRepo, fmt.Sprintf("burst_%02d_%02d.go", b, i))})
		}
		w.noteBatch(batch)
	}
	if got := probeCalls.Load(); got != 1 {
		t.Fatalf("expected 0 additional check-ignore calls while repo is already dirty (total=1), got %d", got)
	}

	// Sibling repo's snapshot token must remain untouched (ReposReused preserved).
	if siblingTok1, _ := snapWatch.Token(siblingRepo); siblingTok1 != siblingTok0 {
		t.Fatalf("siblingRepo snapshot token changed unexpectedly: %d -> %d", siblingTok0, siblingTok1)
	}

	// Once filesnapshots observes the new token, subsequent ignored writes in dirtyRepo
	// must probe check-ignore again so ignored logs do not spuriously bump the new token.
	dirtyTok1, _ := snapWatch.Token(dirtyRepo)
	if dirtyTok1 == dirtyTok0 {
		t.Fatal("expected dirtyRepo snapshot token to advance after unignored write")
	}
	w.noteBatch([]crewTreeEvent{{name: filepath.Join(dirtyRepo, "debug.log")}})
	if got := probeCalls.Load(); got != 2 {
		t.Fatalf("expected check-ignore to resume after Token observed dirtyRepo (total=2), got %d", got)
	}
	if dirtyTok2, _ := snapWatch.Token(dirtyRepo); dirtyTok2 != dirtyTok1 {
		t.Fatalf("ignored write after re-observation bumped snapshot token: %d -> %d", dirtyTok1, dirtyTok2)
	}

	// Concurrent begin() guard: while a status read is in flight on dirtyRepo, an unignored
	// write must still advance c.changes so w.store() detects the concurrent edit.
	inFlightToken := w.begin(dirtyRepo)
	w.noteBatch([]crewTreeEvent{{name: filepath.Join(dirtyRepo, "concurrent.go")}})
	w.store(dirtyRepo, inFlightToken, workspaceGitRepo{Branch: "feature"}, filepath.Join(dirtyRepo, ".git"), filepath.Join(dirtyRepo, ".git"))
	if _, ok := w.cached(dirtyRepo); ok {
		t.Fatal("unignored write during in-flight begin() was missed by store()")
	}
}
