package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@x.com", "-c", "user.name=T", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const gitTestProject = "_users/alice/Chats/Code/projects/p1"

// gitTestEnv builds a Code root holding one repo (app/) with a commit, a
// modified file, a staged new file and an untracked file.
func gitTestEnv(t *testing.T) (docs, repo string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("MULTI_USER_MODE", "true")
	docs = t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docs)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"alice","username":"alice","email":"alice@x.com","can_create":true,"products":[]},
		{"id":"bob","username":"bob","email":"bob@x.com","can_create":true,"products":[]}]}`)
	repo = filepath.Join(docs, filepath.FromSlash(gitTestProject), "app")
	if err := os.MkdirAll(filepath.Dir(repo), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, filepath.Dir(repo), "init", "-q", "-b", "main", "app")
	writeFile(t, filepath.Join(repo, "a.txt"), "one\n")
	writeFile(t, filepath.Join(repo, "keep.txt"), "keep\n")
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-q", "-m", "first commit")
	writeFile(t, filepath.Join(repo, "a.txt"), "one\ntwo\n")
	writeFile(t, filepath.Join(repo, "new.txt"), "new\n")
	gitRun(t, repo, "add", "new.txt")
	writeFile(t, filepath.Join(repo, "loose.txt"), "loose\n")
	return docs, repo
}

func gitGet(t *testing.T, user string, query url.Values) (int, map[string]any) {
	t.Helper()
	api := &StreamingAPI{}
	req := sharedSecretsRequest(http.MethodGet, "/api/workspace-git?"+query.Encode(), user, nil)
	w := httptest.NewRecorder()
	requireWorkflowReadAccessCallerRelative(api.handleWorkspaceGit)(w, req)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

func TestWorkspaceGitStatusFindsNestedRepoAndChanges(t *testing.T) {
	_, repoDir := gitTestEnv(t)
	// PLAT-746-259: collapsing a new directory hid filenames and counted it as one file.
	writeFile(t, filepath.Join(repoDir, "scripts", "first.ts"), "first\n")
	writeFile(t, filepath.Join(repoDir, "scripts", "nested", "second.ts"), "second\n")
	code, body := gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}})
	if code != http.StatusOK {
		t.Fatalf("status: %d %v", code, body)
	}
	repos := body["repos"].([]any)
	if len(repos) != 1 {
		t.Fatalf("repos: %v", repos)
	}
	repo := repos[0].(map[string]any)
	if repo["root"] != "app" || repo["branch"] != "main" {
		t.Fatalf("repo: %v", repo)
	}
	got := map[string]string{}
	for _, f := range repo["files"].([]any) {
		file := f.(map[string]any)
		got[file["path"].(string)] = file["status"].(string)
	}
	want := map[string]string{"a.txt": "modified", "new.txt": "added", "loose.txt": "untracked", "scripts/first.ts": "untracked", "scripts/nested/second.ts": "untracked"}
	for path, status := range want {
		if got[path] != status {
			t.Fatalf("%s = %q, want %q (all: %v)", path, got[path], status, got)
		}
	}
	if _, clean := got["keep.txt"]; clean {
		t.Fatalf("an unchanged file is listed: %v", got)
	}
	// A large new folder must retain the existing list cap, not inflate the response.
	for i := 0; i < workspaceGitMaxFiles; i++ {
		writeFile(t, filepath.Join(repoDir, "generated", fmt.Sprintf("file-%05d.txt", i)), "new\n")
	}
	code, body = gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}})
	if code != http.StatusOK {
		t.Fatalf("large status: %d %v", code, body)
	}
	large := body["repos"].([]any)[0].(map[string]any)
	if len(large["files"].([]any)) != workspaceGitMaxFiles || large["truncated"] != true {
		t.Fatalf("large status must be capped and marked partial")
	}
	encoded, _ := json.Marshal(body)
	if len(encoded) > 1<<20 {
		t.Fatalf("large status response grew beyond one MiB: %d", len(encoded))
	}
	// An expired read cannot turn a partial/empty result into a clean-worktree count.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := sharedSecretsRequest(http.MethodGet, "/api/workspace-git?workspace_path="+url.QueryEscape(gitTestProject), "alice", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	api := &StreamingAPI{}
	requireWorkflowReadAccessCallerRelative(api.handleWorkspaceGit)(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expired status: %d %s", w.Code, w.Body.String())
	}
}

func TestWorkspaceGitDiffAndLog(t *testing.T) {
	gitTestEnv(t)
	code, body := gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"diff"}, "repo": {"app"}, "file": {"a.txt"}})
	if code != http.StatusOK || !strings.Contains(body["diff"].(string), "+two") {
		t.Fatalf("diff: %d %v", code, body)
	}
	code, body = gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"log"}, "repo": {"app"}, "file": {"a.txt"}})
	commits, _ := body["commits"].([]any)
	if code != http.StatusOK || len(commits) != 1 || commits[0].(map[string]any)["subject"] != "first commit" {
		t.Fatalf("log: %d %v", code, body)
	}
	if refs := commits[0].(map[string]any)["refs"].([]any); len(refs) == 0 || !strings.Contains(refs[0].(string), "main") {
		t.Fatalf("refs: %v", refs)
	}
	hash := commits[0].(map[string]any)["hash"].(string)
	code, body = gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"show"}, "repo": {"app"}, "file": {"a.txt"}, "commit": {hash}})
	if code != http.StatusOK || !strings.Contains(body["diff"].(string), "+one") {
		t.Fatalf("show: %d %v", code, body)
	}
	if code, _ := gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"show"}, "repo": {"app"}, "file": {"a.txt"}, "commit": {"--output=/tmp/x"}}); code != http.StatusBadRequest {
		t.Fatalf("option-looking commit accepted: %d", code)
	}
}

func TestWorkspaceGitRefusesOtherPeopleAndBadPaths(t *testing.T) {
	gitTestEnv(t)
	if code, _ := gitGet(t, "bob", url.Values{"workspace_path": {gitTestProject}}); code != http.StatusForbidden {
		t.Fatalf("a stranger read alice's Code git: %d", code)
	}
	for _, file := range []string{"../../etc/passwd", "/etc/passwd", "-p", "a/../b"} {
		if code, _ := gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"diff"}, "repo": {"app"}, "file": {file}}); code != http.StatusBadRequest {
			t.Fatalf("file %q accepted: %d", file, code)
		}
	}
	if code, _ := gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"log"}, "repo": {"../../.."}}); code != http.StatusBadRequest {
		t.Fatalf("repo escape accepted: %d", code)
	}
}

// A repo is untrusted input: its config must not run code, and a .git file or
// alternates must not reach outside the folder.
func TestWorkspaceGitHostileRepos(t *testing.T) {
	docs, repo := gitTestEnv(t)
	marker := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "fsmon.sh")
	writeFile(t, script, "#!/bin/sh\ntouch "+marker+"\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	// core.fsmonitor and an external diff would run a command.
	cfg := filepath.Join(repo, ".git", "config")
	existing, _ := os.ReadFile(cfg)
	writeFile(t, cfg, string(existing)+"\n[core]\n\tfsmonitor = "+script+"\n[diff]\n\texternal = "+script+"\n")
	// Control: plain git does run the configured command, so the check below
	// proves the handler's hardening rather than an inert config.
	_ = exec.Command("git", "-C", repo, "status").Run()
	if _, err := os.Stat(marker); err != nil {
		t.Skip("this git does not run core.fsmonitor here; the hostile-config check would prove nothing")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}})
	gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"diff"}, "repo": {"app"}, "file": {"a.txt"}})
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a repo's config ran a command")
	}

	// A .git FILE naming a git dir elsewhere is not a repo here.
	other := filepath.Join(docs, filepath.FromSlash(gitTestProject), "linked")
	writeFile(t, filepath.Join(other, ".git"), "gitdir: "+filepath.Join(repo, ".git")+"\n")
	// Alternates borrow objects from another path.
	borrower := filepath.Join(docs, filepath.FromSlash(gitTestProject), "borrower")
	gitRun(t, filepath.Dir(borrower), "init", "-q", "borrower")
	writeFile(t, filepath.Join(borrower, ".git", "objects", "info", "alternates"), filepath.Join(repo, ".git", "objects")+"\n")
	_, body := gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}})
	roots := map[string]bool{}
	for _, r := range body["repos"].([]any) {
		roots[r.(map[string]any)["root"].(string)] = true
	}
	if roots["linked"] || roots["borrower"] || !roots["app"] {
		t.Fatalf("repos listed: %v", roots)
	}
}

func TestWorkspaceGitNoRepoIsEmpty(t *testing.T) {
	docs, _ := gitTestEnv(t)
	writeFile(t, filepath.Join(docs, "_users", "alice", "Chats", "Code", "projects", "empty", "readme.md"), "x")
	code, body := gitGet(t, "alice", url.Values{"workspace_path": {"_users/alice/Chats/Code/projects/empty"}})
	// An empty project lists "repos": [], not null. Comma-ok so a regression
	// fails this test instead of panicking and hiding every later test.
	repos, isList := body["repos"].([]any)
	if code != http.StatusOK || !isList || len(repos) != 0 {
		t.Fatalf("no repo: %d %v", code, body)
	}
}

// The Files pane sends the Code's path as the browser knows it: the logical
// "Chats/Code/projects/<id>" form resolves under the caller's own tree.
func TestWorkspaceGitLogicalPathResolvesUnderCaller(t *testing.T) {
	gitTestEnv(t)
	code, body := gitGet(t, "alice", url.Values{"workspace_path": {"Chats/Code/projects/p1"}})
	if code != http.StatusOK || len(body["repos"].([]any)) != 1 {
		t.Fatalf("logical path: %d %v", code, body)
	}
	// A leading slash (some callers send one) still works.
	code, body = gitGet(t, "alice", url.Values{"workspace_path": {"/Chats/Code/projects/p1"}})
	if code != http.StatusOK || len(body["repos"].([]any)) != 1 {
		t.Fatalf("leading slash: %d %v", code, body)
	}
	// Bob's logical path is Bob's own tree, which holds nothing.
	code, body = gitGet(t, "bob", url.Values{"workspace_path": {"Chats/Code/projects/p1"}})
	if code != http.StatusOK || len(body["repos"].([]any)) != 0 {
		t.Fatalf("bob's own tree: %d %v", code, body)
	}
}

func TestWorkspaceGitFindsReposTwoFoldersDeepButNotInDependencies(t *testing.T) {
	docs, _ := gitTestEnv(t)
	project := filepath.Join(docs, filepath.FromSlash(gitTestProject))
	deep := filepath.Join(project, "code", "service")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, deep, "init", "-q")
	hidden := filepath.Join(project, "node_modules", "pkg")
	if err := os.MkdirAll(hidden, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, hidden, "init", "-q")
	_, body := gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}})
	roots := map[string]bool{}
	for _, r := range body["repos"].([]any) {
		roots[r.(map[string]any)["root"].(string)] = true
	}
	if !roots["app"] || !roots["code/service"] || roots["node_modules/pkg"] {
		t.Fatalf("repos: %v", roots)
	}
	// PLAT-746-833: an agent worktree in app/.claude/worktrees was invisible
	// (dot folders are skipped), and a listed nested checkout also counted as
	// one untracked folder of its parent.
	repo := filepath.Join(project, "app")
	gitRun(t, repo, "worktree", "add", "-q", "-b", "feature", filepath.Join(repo, ".claude", "worktrees", "feature"))
	_, body = gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}})
	var worktree, parent map[string]any
	for _, r := range body["repos"].([]any) {
		switch r.(map[string]any)["root"] {
		case "app/.claude/worktrees/feature":
			worktree = r.(map[string]any)
		case "app":
			parent = r.(map[string]any)
		}
	}
	if worktree == nil || worktree["worktree"] != true || worktree["repository"] != "app" {
		t.Fatalf("hidden agent worktree: %v", body["repos"])
	}
	for _, f := range parent["files"].([]any) {
		if path := f.(map[string]any)["path"].(string); strings.HasPrefix(path, ".claude/worktrees/") {
			t.Fatalf("nested worktree counted in its parent: %s", path)
		}
	}
}

// The platform's private .sandbox-cache folder never shows up as a change, is never walked into (an unreadable folder inside it must not warn), and
// "stage everything" does not add it.
func TestWorkspaceGitIgnoresPlatformPrivateFolder(t *testing.T) {
	_, repo := gitTestEnv(t)
	// PLAT-746-766: omit untracked dependencies but retain deliberate tracked edits.
	for _, folder := range []string{"node_modules", "bower_components", "jspm_packages", ".venv", "venv", "__pycache__"} {
		writeFile(t, filepath.Join(repo, folder, "untracked.txt"), "dependency noise")
	}
	tracked := filepath.Join(repo, "node_modules", "tracked.txt")
	writeFile(t, tracked, "before")
	gitRun(t, repo, "add", "-f", "node_modules/tracked.txt")
	gitRun(t, repo, "commit", "-qm", "track dependency fixture")
	writeFile(t, tracked, "after")
	private := filepath.Join(repo, ".sandbox-cache", "cli-home", "muse-cli", "tmp", "muse-workspace-probe-abc")
	if err := os.MkdirAll(private, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(private, "note.txt"), "x\n")
	writeFile(t, filepath.Join(repo, ".sandbox-cache", "home.txt"), "x\n")
	if err := os.Chmod(private, 0); err == nil {
		t.Cleanup(func() { _ = os.Chmod(private, 0o755) })
	}
	status, err := workspaceGitStatus(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range status.Files {
		if strings.Contains(f.Path, ".sandbox-cache") {
			t.Fatalf("platform folder listed as a change: %+v", f)
		}
	}
	if out, err := workspaceGitRunWrite(context.Background(), repo, nil, "add", "-A"); err != nil || strings.Contains(out, "warning") {
		t.Fatalf("stage everything: %v %q", err, out)
	}
	staged, _ := workspaceGitRunWrite(context.Background(), repo, nil, "diff", "--cached", "--name-only")
	if strings.Contains(staged, "untracked.txt") {
		t.Fatalf("stage everything added ignored dependencies: %q", staged)
	}
	if !strings.Contains(staged, "node_modules/tracked.txt") {
		t.Fatalf("tracked dependency edit disappeared: %q", staged)
	}
	if strings.Contains(staged, ".sandbox-cache") {
		t.Fatalf("stage everything added the platform folder: %q", staged)
	}
	if !strings.Contains(staged, "loose.txt") {
		t.Fatalf("stage everything must still add real changes: %q", staged)
	}
}

// The log exposes web links, never the credential-bearing remote itself.
func TestWorkspaceGitCommitLinks(t *testing.T) {
	_, repo := gitTestEnv(t)
	for _, tc := range []struct {
		remote string
		linked bool
	}{
		{"git@github.com:example/project.git", true},
		{"ssh://git@github.com/example/project.git", true},
		{"https://user:synthetic-password@github.com/example/project.git?credential=synthetic", true},
		{"https://github.com.example.com/example/project.git", false},
		{"https://example.com/example/project.git", false},
	} {
		gitRun(t, repo, "config", "remote.origin.url", tc.remote)
		code, body := gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"log"}, "repo": {"app"}})
		commits, _ := body["commits"].([]any)
		if code != http.StatusOK || len(commits) != 1 {
			t.Fatal("log unavailable")
		}
		commit := commits[0].(map[string]any)
		link, _ := commit["web_url"].(string)
		if tc.linked {
			if link != "https://github.com/example/project/commit/"+commit["hash"].(string) {
				t.Fatal("expected canonical credential-free GitHub commit link")
			}
		} else if link != "" {
			t.Fatal("non-GitHub remote returned a GitHub link")
		}
	}
}

// Branch / PR review (PLAT-746-200) compares with the default branch from the
// merge-base, like a pull request: the feature branch's own upstream is never
// the base (that would hide pushed work), and later commits on main are not
// shown as this branch's changes.
func TestWorkspaceGitBranchCompareUsesMergeBaseNotUpstream(t *testing.T) {
	_, repo := gitTestEnv(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitRun(t, filepath.Dir(remote), "init", "-q", "--bare", "remote.git")
	gitRun(t, repo, "remote", "add", "origin", remote)
	gitRun(t, repo, "push", "-q", "origin", "main")
	gitRun(t, repo, "checkout", "-q", "-b", "feature")
	writeFile(t, filepath.Join(repo, "pushed.txt"), "pushed\n")
	gitRun(t, repo, "add", "pushed.txt")
	gitRun(t, repo, "commit", "-q", "-m", "pushed", "pushed.txt")
	gitRun(t, repo, "push", "-q", "-u", "origin", "feature")
	writeFile(t, filepath.Join(repo, "local.txt"), "local\n")
	gitRun(t, repo, "add", "local.txt")
	gitRun(t, repo, "commit", "-q", "-m", "local", "local.txt")
	gitRun(t, repo, "checkout", "-q", "main")
	writeFile(t, filepath.Join(repo, "mainonly.txt"), "main\n")
	gitRun(t, repo, "add", "mainonly.txt")
	gitRun(t, repo, "commit", "-q", "-m", "main later", "mainonly.txt")
	gitRun(t, repo, "push", "-q", "origin", "main")
	gitRun(t, repo, "checkout", "-q", "feature")

	q := url.Values{"workspace_path": {gitTestProject}, "op": {"branch_compare"}, "repo": {"app"}}
	code, body := gitGet(t, "alice", q)
	if code != http.StatusOK || body["branch"] != "feature" || body["base"] != "origin/main" || body["unpushed"] != float64(1) {
		t.Fatalf("compare: %d %v", code, body)
	}
	files := map[string]string{}
	for _, f := range body["files"].([]any) {
		files[f.(map[string]any)["path"].(string)] = f.(map[string]any)["status"].(string)
	}
	if len(files) != 2 || files["pushed.txt"] != "added" || files["local.txt"] != "added" {
		t.Fatalf("files: %v", files)
	}
	baseSHA, headSHA := body["base_sha"].(string), body["head_sha"].(string)
	first, _ := exec.Command("git", "-C", repo, "rev-parse", "main~1").Output()
	if baseSHA != strings.TrimSpace(string(first)) {
		t.Fatalf("base_sha %s is not the merge-base %s", baseSHA, first)
	}
	code, body = gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"branch_diff"}, "repo": {"app"}, "file": {"pushed.txt"}, "base_sha": {baseSHA}, "head_sha": {headSHA}})
	if code != http.StatusOK || !strings.Contains(body["diff"].(string), "+pushed") {
		t.Fatalf("branch_diff: %d %v", code, body)
	}
	q.Set("base", "--output=/tmp/x")
	if code, _ := gitGet(t, "alice", q); code != http.StatusBadRequest {
		t.Fatalf("option-looking base accepted: %d", code)
	}
}

// PLAT-746-319: the imported parent folder's panel skipped real linked
// worktrees because it recognized only .git directories.
func TestWorkspaceGitLinkedWorktreeKeepsProjectBoundary(t *testing.T) {
	docs, repo := gitTestEnv(t)
	root := filepath.Join(docs, filepath.FromSlash(gitTestProject))
	linked := filepath.Join(root, "feature")
	gitRun(t, repo, "worktree", "add", "-q", "-b", "feature", linked)
	writeFile(t, filepath.Join(linked, "a.txt"), "worktree change\n")
	code, body := gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}})
	if code != http.StatusOK {
		t.Fatalf("worktree status: %d %+v", code, body)
	}
	found := false
	for _, value := range body["repos"].([]any) {
		r := value.(map[string]any)
		if r["root"] == "feature" {
			found = r["branch"] == "feature" && len(r["files"].([]any)) == 1
		}
	}
	if !found {
		t.Fatalf("worktree absent from panel: %+v", body)
	}
	code, body = gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "repo": {"feature"}, "op": {"diff"}, "file": {"a.txt"}})
	if code != http.StatusOK || !strings.Contains(body["diff"].(string), "+worktree change") {
		t.Fatalf("worktree diff: %d %+v", code, body)
	}
	code, body = gitPost(t, "alice", map[string]any{"workspace_path": gitTestProject, "repo": "feature", "op": "stage", "files": []string{"a.txt"}})
	if code != http.StatusOK || gitOut(t, linked, "diff", "--cached", "--name-only") != "a.txt" {
		t.Fatalf("worktree stage: %d %+v", code, body)
	}
	// The shared repository config still supplies the existing filter refusal.
	gitRun(t, repo, "config", "filter.example.clean", "unused-fixture-command")
	code, _ = gitPost(t, "alice", map[string]any{"workspace_path": gitTestProject, "repo": "feature", "op": "stage", "files": []string{"a.txt"}})
	if code != http.StatusConflict {
		t.Fatalf("worktree bypassed common config refusal: %d", code)
	}
	// A real worktree whose common Git directory is outside this project stays refused.
	external := t.TempDir()
	gitRun(t, external, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(external, "private.txt"), "private")
	gitRun(t, external, "add", "-A")
	gitRun(t, external, "commit", "-q", "-m", "fixture")
	outside := filepath.Join(root, "outside")
	gitRun(t, external, "worktree", "add", "-q", "-b", "outside", outside)
	code, _ = gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "repo": {"outside"}, "op": {"diff"}, "file": {"private.txt"}})
	if code != http.StatusNotFound {
		t.Fatalf("external Git directory admitted: %d", code)
	}
}

// One commit for the diff pane: its message and the files it changed against
// its first parent; a first commit compares with the empty tree, and each
// file's diff comes from branch_diff with the returned parent and hash.
func TestWorkspaceGitCommitListsItsFiles(t *testing.T) {
	_, repo := gitTestEnv(t)
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-q", "-m", "second commit", "-m", "Why it changed.")
	get := func(commit string) (int, map[string]any) {
		return gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"commit"}, "repo": {"app"}, "commit": {commit}})
	}
	_, logBody := gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"log"}, "repo": {"app"}})
	commits := logBody["commits"].([]any)
	second, first := commits[0].(map[string]any)["hash"].(string), commits[1].(map[string]any)["hash"].(string)
	code, body := get(second)
	files, _ := body["files"].([]any)
	if code != http.StatusOK || body["subject"] != "second commit" || body["body"] != "Why it changed." || body["parent"] != first || len(files) != 3 {
		t.Fatalf("second: %d %v", code, body)
	}
	byPath := map[string]string{}
	for _, f := range files {
		byPath[f.(map[string]any)["path"].(string)] = f.(map[string]any)["status"].(string)
	}
	if byPath["a.txt"] != "modified" || byPath["new.txt"] != "added" || byPath["loose.txt"] != "added" {
		t.Fatalf("files: %v", byPath)
	}
	code, diff := gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"branch_diff"}, "repo": {"app"}, "file": {"a.txt"}, "base_sha": {first}, "head_sha": {second}})
	if code != http.StatusOK || !strings.Contains(diff["diff"].(string), "+two") {
		t.Fatalf("file diff: %d %v", code, diff)
	}
	code, body = get(first)
	if code != http.StatusOK || body["parent"] != workspaceGitEmptyTree || len(body["files"].([]any)) != 2 {
		t.Fatalf("first: %d %v", code, body)
	}
	code, diff = gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"branch_diff"}, "repo": {"app"}, "file": {"keep.txt"}, "base_sha": {workspaceGitEmptyTree}, "head_sha": {first}})
	if code != http.StatusOK || !strings.Contains(diff["diff"].(string), "+keep") {
		t.Fatalf("first commit file diff: %d %v", code, diff)
	}
	for _, bad := range []string{"--all", "HEAD", "deadbeefdeadbeef"} {
		if code, _ := get(bad); code == http.StatusOK {
			t.Fatalf("%q accepted", bad)
		}
	}
	if code, _ := gitGet(t, "bob", url.Values{"workspace_path": {gitTestProject}, "op": {"commit"}, "repo": {"app"}, "commit": {second}}); code == http.StatusOK {
		t.Fatal("another person read the commit")
	}
}

// #3266: each checkout carries its last commit and when its repository last fetched.
func TestWorkspaceGitStatusLastCommitAndFetchTime(t *testing.T) {
	_, repoDir := gitTestEnv(t)
	code, body := gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}})
	if code != http.StatusOK {
		t.Fatalf("status: %d %v", code, body)
	}
	repo := body["repos"].([]any)[0].(map[string]any)
	if repo["commit"] != "first commit" || repo["commit_at"] == nil || repo["commit_at"].(float64) <= 0 {
		t.Fatalf("last commit: %v", repo)
	}
	if _, ok := repo["fetched_at"]; ok {
		t.Fatalf("a repository that never fetched has no fetch time: %v", repo)
	}
	fetched := time.Now().Add(-31 * 24 * time.Hour).Truncate(time.Second)
	head := filepath.Join(repoDir, ".git", "FETCH_HEAD")
	writeFile(t, head, "")
	if err := os.Chtimes(head, fetched, fetched); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repoDir, "commit", "-q", "-m", "second commit")
	_, body = gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}})
	repo = body["repos"].([]any)[0].(map[string]any)
	if repo["commit"] != "second commit" || int64(repo["fetched_at"].(float64)) != fetched.Unix() {
		t.Fatalf("after a commit and a fetch: %v", repo)
	}
}

// Chat code links and Ctrl+K find project files from Git's file lists, not a
// folder walk (a whole-project walk froze a large laptop project). A shortened
// path still resolves, and new untracked files are found.
func TestWorkspaceGitFindFilesFromFileLists(t *testing.T) {
	_, repoDir := gitTestEnv(t)
	writeFile(t, filepath.Join(repoDir, "cmd", "server", "server.go"), "package main\n")
	code, body := gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"find"}, "mode": {"path"}, "q": {"server/server.go"}})
	files, _ := body["files"].([]any)
	if code != http.StatusOK || len(files) != 1 || files[0].(map[string]any)["path"] != "app/cmd/server/server.go" {
		t.Fatalf("path find: %d %v", code, body)
	}
	code, body = gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"find"}, "q": {"KEEP"}})
	files, _ = body["files"].([]any)
	if code != http.StatusOK || len(files) != 1 || files[0].(map[string]any)["file"] != "keep.txt" {
		t.Fatalf("name find: %d %v", code, body)
	}
	if code, _ := gitGet(t, "alice", url.Values{"workspace_path": {gitTestProject}, "op": {"find"}, "mode": {"path"}, "q": {"../etc/passwd"}}); code != http.StatusBadRequest {
		t.Fatalf("escaping path accepted: %d", code)
	}
}
