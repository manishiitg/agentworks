package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Continue online (#4520) copies the files a chat changed to the server; a .env file may hold key values and never
// leaves the Mac (keys go to the online project's vault by name), not even when the Mac agent adds it to the plan.
func TestContinueOnlineNeverCopiesEnvFiles(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"notes/plan.md": "plan", ".env": "TOKEN=x", "src/.env.local": "TOKEN=y", ".agentworks/mockups/a.html": "<p>"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	call := func(name, args string) llmtypes.ContentPart {
		return llmtypes.ToolCall{ID: name, Type: "function", FunctionCall: &llmtypes.FunctionCall{Name: name, Arguments: args}}
	}
	plan := &continueOnlinePlan{Chat: "Fix", Skipped: []string{}, history: []llmtypes.MessageContent{{Role: llmtypes.ChatMessageTypeAI, Parts: []llmtypes.ContentPart{
		call("Write", `{"file_path":"notes/plan.md"}`),
		call("Edit", `{"file_path":"`+filepath.Join(root, ".env")+`"}`),
		call("apply_patch", `{"input":"*** Update File: src/.env.local\n"}`),
		call("Read", `{"file_path":"notes/other.md"}`),
	}}}}
	continueOnlineCollectFiles(plan, crewroot.Roots{Files: root, Resources: filepath.Join(root, ".agentworks")})
	if len(plan.Files) != 1 || plan.Files[0].To != "from-mac/notes/plan.md" {
		t.Fatalf("files = %+v, want only from-mac/notes/plan.md", plan.Files)
	}
	if len(plan.Skipped) != 2 {
		t.Fatalf("skipped = %v, want both .env files named as not copied", plan.Skipped)
	}
	roots := crewroot.Roots{Files: root}
	if why := plan.addFile("src/.env.local", "needs the keys", roots); why == "" {
		t.Fatal("the agent added a .env file to the plan")
	}
	// A file from a hidden folder goes under the same path without the dots (the server takes no hidden folders).
	if why := plan.addFile(".agentworks/mockups/a.html", "the approved mockup", roots); why != "" || plan.Files[1].To != "from-mac/agentworks/mockups/a.html" {
		t.Fatalf("add hidden-folder file: why=%q files=%+v", why, plan.Files)
	}
}

// The pushed branch carries only the chat's own uncommitted files on top of HEAD: other uncommitted work in the same
// folder is listed unticked and stays on the Mac unless the agent keeps it (it was about to go along with an unrelated
// edit, #4520).
func TestContinueOnlineBranchHasOnlyTheChatsFiles(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string {
		out, err := continueOnlineGitErr(root, 30*time.Second, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	git("init", "-q")
	git("config", "user.email", "owner@example.com")
	git("config", "user.name", "Owner")
	git("remote", "add", "origin", "https://example.com/repo.git")
	for _, name := range []string{"chat.txt", "other.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("old\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-q", "-m", "base")
	for _, name := range []string{"chat.txt", "other.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("new\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	plan := &continueOnlinePlan{Chat: "Fix", Skipped: []string{}, history: []llmtypes.MessageContent{{Role: llmtypes.ChatMessageTypeAI, Parts: []llmtypes.ContentPart{
		llmtypes.ToolCall{ID: "1", Type: "function", FunctionCall: &llmtypes.FunctionCall{Name: "Edit", Arguments: `{"file_path":"` + filepath.Join(root, "chat.txt") + `"}`}},
	}}}}
	continueOnlineCollectFiles(plan, crewroot.Roots{Files: t.TempDir()})
	if len(plan.Repos) != 1 || plan.Repos[0].Changed != 1 || len(plan.Repos[0].Files) != 2 {
		t.Fatalf("repos = %+v, want the repository with the chat's one changed file ticked and the other listed", plan.Repos)
	}
	sha, err := continueOnlineSnapshot(plan.Repos[0])
	if err != nil {
		t.Fatal(err)
	}
	if got := git("show", sha+":chat.txt"); got != "new" {
		t.Fatalf("chat.txt on the branch = %q, want the chat's change", got)
	}
	if got := git("show", sha+":other.txt"); got != "old" {
		t.Fatalf("other.txt on the branch = %q, want it untouched", got)
	}
	if git("status", "--porcelain", "--", "other.txt") == "" {
		t.Fatal("the folder's own uncommitted change was lost")
	}
}

// Continue online v4 (#6721): the move starts by itself only when the Mac agent kept code's plan as is and no repo
// that sends needs a GitHub key.
func TestContinueOnlineAutoStartRule(t *testing.T) {
	cases := []struct {
		name string
		plan continueOnlinePlan
		want bool
	}{
		{
			name: "ordinary private chat starts without a second click",
			plan: continueOnlinePlan{Space: "mine"},
			want: true,
		}, {
			name: "private destination alone does not approve login transfer",
			plan: continueOnlinePlan{Space: "mine", Carry: &continueOnlineCarry{GitHub: true}},
			want: false,
		}, {
			name: "machine must not silently upload project memory",
			plan: continueOnlinePlan{Machine: true, Setup: []continueOnlineFile{{Path: "MEMORY.md"}}},
			want: false,
		}, {
			name: "machine branches require review even on public repositories",
			plan: continueOnlinePlan{Machine: true, Repos: []continueOnlineRepo{{Name: "repo", Fetch: "ok", Changed: 1}}},
			want: false,
		}, {
			name: "unchanged plan with public or keyed repo auto-starts",
			plan: continueOnlinePlan{Repos: []continueOnlineRepo{{Name: "app", Changed: 1, Fetch: "ok"}}},
			want: true,
		},
		{
			name: "agent held back or added something waits on card",
			plan: continueOnlinePlan{agentChanged: true, Repos: []continueOnlineRepo{{Name: "app", Changed: 1, Fetch: "ok"}}},
			want: false,
		},
		{
			name: "sending repo missing GITHUB_TOKEN waits on card",
			plan: continueOnlinePlan{Repos: []continueOnlineRepo{{Name: "app", Changed: 1, Fetch: "needs_key"}}},
			want: false,
		},
		{
			name: "dropped repo missing GITHUB_TOKEN does not block auto-start",
			plan: continueOnlinePlan{Repos: []continueOnlineRepo{{Name: "app", Changed: 0, Dropped: true, Fetch: "needs_key"}}},
			want: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.plan.shouldAutoStart(); got != tc.want {
				t.Fatalf("shouldAutoStart() = %v, want %v", got, tc.want)
			}
		})
	}
	// Live test on 14 Dec (#8089): the chat's agent unticked a login on the card. Only the person unticks, so the
	// agent's drop is ignored and the move still waits for the person's Move click; the person's untick applies.
	plan := continueOnlinePlan{Space: "mine", Also: []continueOnlineAlso{{ID: "a1", Source: "~/.aws/credentials", Kind: "file"}}}
	if !plan.setLine("also:a1", false, "not needed", "agent") || plan.Also[0].Dropped || plan.agentUntick != 1 || plan.shouldAutoStart() {
		t.Fatalf("agent untick: dropped=%v ignored=%d autoStart=%v, want kept, 1 ignored, waits for Move", plan.Also[0].Dropped, plan.agentUntick, plan.shouldAutoStart())
	}
	if plan.setLine("also:a1", false, "You unticked it.", "you"); !plan.Also[0].Dropped {
		t.Fatal("the person's untick must drop the line")
	}
}

// Continue on this Mac (#6721 v4, part 2): a clean checkout switches to the online branch; a dirty checkout with
// uncommitted changes is never touched or stashed and gets a new sibling worktree instead. .env and traversal paths
// are refused when writing from-online/ files.
func TestContinueOnMacCheckoutAndDirtyWorktree(t *testing.T) {
	base := t.TempDir()
	bare := filepath.Join(base, "origin.git")
	if _, err := continueOnlineGitErr(base, 30*time.Second, "init", "--bare", "-q", bare); err != nil {
		t.Fatal(err)
	}
	checkout := filepath.Join(base, "shop-app")
	if _, err := continueOnlineGitErr(base, 30*time.Second, "clone", "-q", bare, checkout); err != nil {
		t.Fatal(err)
	}
	git := func(dir string, args ...string) string {
		out, err := continueOnlineGitErr(dir, 30*time.Second, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	git(checkout, "config", "user.email", "owner@example.com")
	git(checkout, "config", "user.name", "Owner")
	if err := os.WriteFile(filepath.Join(checkout, "a.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(checkout, "add", ".")
	git(checkout, "commit", "-q", "-m", "base")
	git(checkout, "push", "-q", "origin", "HEAD:refs/heads/main")
	// Push an online branch with a new commit.
	git(checkout, "checkout", "-q", "-b", "online/fix-login")
	if err := os.WriteFile(filepath.Join(checkout, "a.txt"), []byte("v2-online\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(checkout, "add", "a.txt")
	git(checkout, "commit", "-q", "-m", "online fix")
	git(checkout, "push", "-q", "origin", "online/fix-login")
	git(checkout, "checkout", "-q", "main")
	git(checkout, "branch", "-D", "online/fix-login")

	// Clean checkout switches directly to online/fix-login.
	applied, usedWT, err := applyOnlineBranchOnMac(checkout, "shop-app", "online/fix-login", "Fix login")
	if err != nil || usedWT || applied != checkout {
		t.Fatalf("clean checkout: applied=%q usedWT=%v err=%v", applied, usedWT, err)
	}
	if got := git(checkout, "rev-parse", "--abbrev-ref", "HEAD"); got != "online/fix-login" {
		t.Fatalf("branch = %q, want online/fix-login", got)
	}

	// Switch back to main and make a local uncommitted change: must use a new sibling worktree and keep local edits intact.
	git(checkout, "checkout", "-q", "main")
	git(checkout, "branch", "-D", "online/fix-login")
	if err := os.WriteFile(filepath.Join(checkout, "local-wip.txt"), []byte("unsaved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	applied, usedWT, err = applyOnlineBranchOnMac(checkout, "shop-app", "online/fix-login", "Fix login")
	if err != nil || !usedWT || applied == checkout {
		t.Fatalf("dirty checkout: applied=%q usedWT=%v err=%v", applied, usedWT, err)
	}
	if got := git(checkout, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
		t.Fatalf("dirty checkout switched branch to %q, want main", got)
	}
	if data, err := os.ReadFile(filepath.Join(checkout, "local-wip.txt")); err != nil || string(data) != "unsaved\n" {
		t.Fatalf("dirty local file was modified or lost: %q %v", string(data), err)
	}
	if data, err := os.ReadFile(filepath.Join(applied, "a.txt")); err != nil || string(data) != "v2-online\n" {
		t.Fatalf("new worktree missing online commit: %q %v", string(data), err)
	}

	// from-online/ writes regular files and refuses .env and traversal.
	filesRoot := t.TempDir()
	written := writeFromOnlineFiles(filesRoot, []continueToMacFile{
		{Rel: "notes/summary.md", ContentBase64: "aGVsbG8="},
		{Rel: ".env", ContentBase64: "U0VDUkVUPTE="},
		{Rel: "../escape.txt", ContentBase64: "YmFk"},
	})
	if len(written) != 1 || written[0] != "from-online/notes/summary.md" {
		t.Fatalf("written = %v, want only from-online/notes/summary.md", written)
	}
}

// Hand off a task (#6721 v4, part 3): requires a git repository with an origin remote (empty folder returns none),
// detects default branch and dirty count, and persists hand-off records in private storage.
func TestHandOffDiscoverReposAndStore(t *testing.T) {
	empty := t.TempDir()
	if repos := handOffDiscoverRepos(empty); len(repos) != 0 {
		t.Fatalf("empty folder repos = %+v, want none", repos)
	}
	root := t.TempDir()
	repoDir := filepath.Join(root, "shop-app")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		if _, err := continueOnlineGitErr(repoDir, 30*time.Second, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "owner@example.com")
	git("config", "user.name", "Owner")
	git("remote", "add", "origin", "https://example.com/org/shop-app.git")
	if err := os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "init")
	if err := os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("wip\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	repos := handOffDiscoverRepos(root)
	if len(repos) != 1 || repos[0].Name != "shop-app" || repos[0].DefaultBranch != "main" || repos[0].DirtyCount != 1 {
		t.Fatalf("repos = %+v, want 1 shop-app on main with 1 dirty file", repos)
	}
	priv := t.TempDir()
	saveHandOffRecords(priv, []handOffRecord{{ID: "h1", Title: "Flaky tests", Status: "working"}})
	got := loadHandOffRecords(priv)
	if len(got) != 1 || got[0].ID != "h1" || got[0].Status != "working" {
		t.Fatalf("loaded handoffs = %+v, want h1", got)
	}
}

// #7535: an old prompt must never send to a newer selection or another chat.
func TestContinuePickBoundToChatAndTarget(t *testing.T) {
	mine := continuePlace{Kind: "server", Connection: "company", Team: "team", Space: "mine"}
	shared := mine
	shared.Space = "team"
	if mine.matches(shared) {
		t.Fatal("first use conflated Mine and Team")
	}
	src := continueSource{"owner", "source", "chat"}
	p := &continuePick{place: continuePlace{Kind: "server", Connection: "company", Team: "team", Project: "target"}, ref: "pick:current"}
	continuePicks.Store(src, p)
	defer continuePicks.Delete(src)
	for _, action := range []string{"continue_online_plan", "continue_online_propose"} {
		if got, err := src.resolve(p.ref, action); err != nil || got != p {
			t.Fatal("selected destination not available")
		}
	}
	other := src
	other.chat = "different"
	if _, err := other.resolve(p.ref, "continue_online_propose"); err == nil {
		t.Fatal("selection reused across chats")
	}
	if _, err := src.resolve(p.ref, "continue_on_machine"); err == nil {
		t.Fatal("server pick routed to machine")
	}
	for _, ref := range []string{"pick:previous", ""} {
		if _, err := src.resolve(ref, "continue_online_propose"); err == nil {
			t.Fatal("stale or missing reference accepted")
		}
	}
	changed := p.place
	changed.Project = ""
	if !p.place.matches(p.place) || p.place.matches(changed) {
		t.Fatal("missing destination fell back to new project")
	}
}

// #7535: a follow-up can never target another chat, or fall through to the paired
// server if the machine handoff is no longer the current one.
func TestHandoffAnswerBoundToDestination(t *testing.T) {
	key := continueOnlineCardKey("owner", "machine-answer")
	continueOnlineCards.Lock()
	continueOnlineCards.plans[key] = &continueOnlinePlan{Machine: true, macProject: "mac", Status: "moved", ProjectID: "dest", Done: &continueOnlineDone{ChatID: "correct", SetupState: "checking"}}
	continueOnlineCards.Unlock()
	defer func() {
		continueOnlineCards.Lock()
		delete(continueOnlineCards.plans, key)
		continueOnlineCards.Unlock()
	}()
	for _, tc := range [][3]string{{"machine-answer", "dest", "wrong"}, {"machine-answer", "other", "correct"}, {"unrelated", "dest", "correct"}} {
		if recordContinueSetup("owner", tc[0], "mac", tc[1], tc[2], "ready") == nil {
			t.Fatal("accepted setup from unrelated handoff")
		}
		_, err := (&StreamingAPI{}).continueOnlineAnswer(context.Background(), "owner", tc[0], "mac", tc[1], tc[2], "answer")
		if err == nil || !strings.Contains(err.Error(), "only the destination chat") {
			t.Fatalf("wrong destination: %v", err)
		}
	}
	if err := recordContinueSetup("owner", "machine-answer", "mac", "dest", "correct", "ready"); err != nil {
		t.Fatal(err)
	}
}

// PLAT-746-2473: a new or unchecked key must not sneak in via a second
// source, and a timer requires its own current, explicit approval.
func TestContinueReviewKeepsExclusionsAndRequiresTimerOptIn(t *testing.T) {
	p := &continueOnlinePlan{}
	timer := p.option(transferSchedules, "timer", "job", "Morning", "")
	if timer.Selected || p.shouldAutoStart() {
		t.Fatal("schedule must wait for review and start unchecked")
	}
	req := CreateScheduleRequest{Name: "Morning", CronExpression: "30 10 * * *", Timezone: "Asia/Kolkata"}
	timer.signature = timerSignature(req, true)
	keep := p.option(transferSecrets, "key", "KEEP", "KEEP", "")
	drop := p.option(transferSecrets, "key", "DROP", "DROP", "")
	if p.chooseReview(map[string]bool{timer.ID: true, keep.ID: true, "old": false}) || timer.Selected {
		t.Fatal("accepted stale choices")
	}
	if !p.chooseReview(map[string]bool{timer.ID: true, keep.ID: true, drop.ID: false}) || !p.wants("timer", "job") {
		t.Fatal("reviewed choices were lost")
	}
	got := p.reviewedKeys([]onlineKeyItem{{name: "KEEP"}, {name: "DROP"}, {name: "NEW"}}, []onlineKeyItem{{name: "DROP", value: "fixture"}})
	if len(got) != 1 || got[0].name != "KEEP" {
		t.Fatal("unreviewed key would move")
	}
	if p.checkTimer("job", req, true) != nil || p.checkTimer("job", req, false) == nil {
		t.Fatal("missed paused state change")
	}
	req.Timezone = "UTC"
	if p.checkTimer("job", req, true) == nil {
		t.Fatal("missed schedule time change")
	}
}
