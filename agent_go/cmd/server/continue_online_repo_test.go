package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func chatWrote(paths ...string) []llmtypes.MessageContent {
	parts := []llmtypes.ContentPart{}
	for i, p := range paths {
		parts = append(parts, llmtypes.ToolCall{ID: string(rune('a' + i)), Type: "function", FunctionCall: &llmtypes.FunctionCall{Name: "Write", Arguments: `{"file_path":"` + p + `"}`}})
	}
	return []llmtypes.MessageContent{{Role: llmtypes.ChatMessageTypeAI, Parts: parts}}
}

// Online Agents v1 §8: work files move only through GitHub. A folder with no GitHub repository gets a private one in
// the person's account, made at move time; the files outside any Git folder go into one private repository too.
func TestMoveCreatesPrivateRepoWhenFolderHasNone(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	root := t.TempDir()
	git := onlineGitFixture(t, root)
	git("remote", "remove", "origin")
	loose := filepath.Join(t.TempDir(), "notes.md")
	for _, p := range []string{filepath.Join(root, "chat.txt"), loose} {
		if err := os.WriteFile(p, []byte("new\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	created := []map[string]any{}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/user/repos" || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unexpected", http.StatusBadRequest)
			return
		}
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		created = append(created, in)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"clone_url": "https://github.com/owner/" + in["name"].(string) + ".git"})
	}))
	defer fake.Close()
	old := githubAPIBase
	githubAPIBase = fake.URL
	defer func() { githubAPIBase = old }()

	plan := &continueOnlinePlan{Chat: "Fix", Skipped: []string{}, history: chatWrote(filepath.Join(root, "chat.txt"), loose)}
	continueOnlineCollectFiles(plan, crewroot.Roots{Files: t.TempDir()})
	if len(plan.Files) != 0 || len(plan.Repos) != 1 || !plan.Repos[0].create || plan.Repos[0].Changed != 1 || len(plan.loose) != 1 {
		t.Fatalf("plan files=%d repos=%+v loose=%v, want no copied work files, one new-repo folder and one loose file", len(plan.Files), plan.Repos, plan.loose)
	}
	plan.settleFiles(&githubAccountRecord{ID: "gh"})
	if plan.FilesVia != "github" {
		t.Fatalf("files = %q, want github", plan.FilesVia)
	}
	if err := plan.makeNewRepos(context.Background(), "tok"); err != nil {
		t.Fatal(err)
	}
	if len(created) != 2 || created[0]["private"] != true || created[1]["private"] != true {
		t.Fatalf("created = %+v, want two private repositories", created)
	}
	if got := git("remote", "get-url", "origin"); !strings.HasPrefix(got, "https://github.com/owner/") || plan.Repos[0].Origin != got || plan.Repos[0].create {
		t.Fatalf("folder origin = %q, plan origin = %q", got, plan.Repos[0].Origin)
	}
	if len(plan.Repos) != 2 || !plan.Repos[1].sends() || plan.Repos[1].Unpushed != 1 {
		t.Fatalf("loose files repo = %+v", plan.Repos)
	}
	extra := plan.Repos[1]
	defer os.RemoveAll(extra.Root)
	if got, _ := continueOnlineGitErr(extra.Root, 15*time.Second, "show", extra.Head+":notes.md"); got != "new" {
		t.Fatalf("notes.md in the loose files repository = %q", got)
	}
}

// Review Focus 4: with no GitHub, only work files stay behind; setup and everything else still moves.
func TestMoveWithoutGitHubSkipsWorkFilesOnly(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	files := t.TempDir()
	if err := os.WriteFile(filepath.Join(files, "MEMORY.md"), []byte("m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loose := filepath.Join(t.TempDir(), "report.csv")
	if err := os.WriteFile(loose, []byte("a,b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := &continueOnlinePlan{Chat: "Fix", Skipped: []string{}, history: chatWrote(loose)}
	continueOnlineCollectFiles(plan, crewroot.Roots{Files: files})
	plan.settleFiles(nil)
	if plan.FilesVia != "none" || len(plan.Files) != 0 || len(plan.loose) != 0 || len(plan.Repos) != 0 {
		t.Fatalf("files=%q copied=%d loose=%d repos=%d, want none", plan.FilesVia, len(plan.Files), len(plan.loose), len(plan.Repos))
	}
	if len(plan.Setup) != 1 || len(plan.Notices) != 1 {
		t.Fatalf("setup=%d notices=%v, want setup kept and one Connect GitHub notice", len(plan.Setup), plan.Notices)
	}
}
