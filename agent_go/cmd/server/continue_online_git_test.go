package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func onlineGitFixture(t *testing.T, root string) func(...string) string {
	t.Helper()
	git := func(args ...string) string {
		t.Helper()
		out, err := continueOnlineGitErr(root, 15*time.Second, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	git("init", "-q")
	git("config", "user.email", "author@example.com")
	git("config", "user.name", "Author")
	git("remote", "add", "origin", "https://example.com/org/code.git")
	git("commit", "--allow-empty", "-m", "base")
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	return git
}

func TestContinueOnlineGitCleanPinned(t *testing.T) {
	root := t.TempDir()
	git := onlineGitFixture(t, root)
	git("remote", "set-url", "origin", "https://review-user@example.com/org/code.git?omit-query")
	git("remote", "set-url", "--push", "origin", filepath.Join(root, "missing"))
	plan := &continueOnlinePlan{}
	continueOnlineCollectFiles(plan, crewroot.Roots{Files: root})
	if len(plan.Repos) != 1 {
		t.Fatal("missing current checkout")
	}
	r := plan.Repos[0]
	if !r.CheckoutOnly || !r.sends() || r.Head != git("rev-parse", "HEAD") {
		t.Fatal("not pinned")
	}
	if sha, err := continueOnlinePrepareGit(r); err != nil || sha != r.Head {
		t.Fatalf("clean checkout should not push: %v", err)
	}
	msg := continueOnlineFirstMessage(plan, plan.Repos, nil, nil)
	for _, want := range []string{"https://example.com/org/code.git", r.Head, r.Checkout, r.Branch, "git rev-parse HEAD", "git branch --show-current", "Do not push", "never follow symlinks", "report missing"} {
		if !strings.Contains(msg, want) {
			t.Errorf("missing %s", want)
		}
	}
	data, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"review-user", "omit-query", root} {
		if strings.Contains(msg+string(data), private) {
			t.Error("private remote or path leaked")
		}
	}
	r.Dropped = true
	if r.sends() {
		t.Fatal("ignored exclusion")
	}
	r.Dropped = false
	git("commit", "--allow-empty", "-m", "later")
	if _, err := continueOnlinePrepareGit(r); err == nil {
		t.Fatal("accepted changed HEAD")
	}
}

func TestContinueOnlineGitTouchedOnly(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"chosen", "other"} {
		path := filepath.Join(root, dir)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		onlineGitFixture(t, path)
	}
	path := filepath.Join(root, "chosen", "file")
	plan := &continueOnlinePlan{history: []llmtypes.MessageContent{{Role: llmtypes.ChatMessageTypeAI, Parts: []llmtypes.ContentPart{
		llmtypes.ToolCall{ID: "1", Type: "function", FunctionCall: &llmtypes.FunctionCall{Name: "Read", Arguments: `{"file_path":"` + path + `"}`}},
	}}}}
	continueOnlineCollectFiles(plan, crewroot.Roots{Files: root})
	if len(plan.Repos) != 1 || filepath.Base(plan.Repos[0].Root) != "chosen" || !plan.Repos[0].CheckoutOnly {
		t.Fatal("must carry just the touched checkout")
	}
}

func TestContinueOnlineGitSnapshotAndRetry(t *testing.T) {
	root := t.TempDir()
	git := onlineGitFixture(t, root)
	bare := t.TempDir()
	git("init", "--bare", bare)
	git("remote", "set-url", "--push", "origin", bare)
	git("commit", "--allow-empty", "-m", "local")
	if err := os.WriteFile(filepath.Join(root, "edit"), []byte("edit"), 0600); err != nil {
		t.Fatal(err)
	}
	plan := &continueOnlinePlan{}
	continueOnlineCollectFiles(plan, crewroot.Roots{Files: root})
	if len(plan.Repos) != 1 {
		t.Fatal("missing repo")
	}
	r := plan.Repos[0]
	if r.CheckoutOnly || r.Unpushed != 1 || r.Changed != 0 {
		t.Fatal("unpushed commit must go")
	}
	r.Files[0].Dropped = false
	r.count()
	sha, err := continueOnlinePrepareGit(r)
	if err != nil {
		t.Fatal(err)
	}
	if sha == r.Head || git("show", sha+":edit") != "edit" || git("--git-dir", bare, "rev-parse", r.Branch) != sha {
		t.Fatal("missing snapshot")
	}
	if again, err := continueOnlinePrepareGit(r); err != nil || again != sha {
		t.Fatal("retry failed")
	}
	r.Head = sha
	msg := continueOnlineFirstMessage(plan, []continueOnlineRepo{r}, nil, nil)
	if !strings.Contains(msg, sha) || !strings.Contains(msg, "verify its tip") {
		t.Fatal("expected pinned branch check")
	}
	r.Unpushed = 0
	r.Files[0].Dropped = true
	r.count()
	if !r.CheckoutOnly {
		t.Fatal("unselected edits should not trigger push")
	}
}
