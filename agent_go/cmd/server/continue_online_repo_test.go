package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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

// With no GitHub, work files are uploaded as copies (owner, 19 Dec): loose files, and a folder with no remote with
// everything in Git plus the chat's own changes. Other changed files and key-like ones stay.
func TestMoveWithoutGitHubUploadsWorkFiles(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	files := t.TempDir()
	if err := os.WriteFile(filepath.Join(files, "MEMORY.md"), []byte("m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loose := filepath.Join(t.TempDir(), "report.csv")
	if err := os.WriteFile(loose, []byte("a,b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(dir, "app")
	for name, body := range map[string]string{"main.py": "print(1)\n", "server.pem": "x\n"} {
		if err := os.MkdirAll(app, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(app, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-qm", "start"}} {
		if _, err := continueOnlineGitErr(app, 15*time.Second, args...); err != nil {
			t.Fatal(err)
		}
	}
	chatFile := filepath.Join(app, "chat.py")
	for _, path := range []string{chatFile, filepath.Join(app, "other.py")} {
		if err := os.WriteFile(path, []byte("print(2)\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	plan := &continueOnlinePlan{Chat: "Fix", Skipped: []string{}, history: chatWrote(loose, chatFile)}
	continueOnlineCollectFiles(plan, crewroot.Roots{Files: files})
	plan.settleFiles(nil)
	to := []string{}
	for _, f := range plan.Files {
		to = append(to, f.To)
	}
	slices.Sort(to)
	if plan.FilesVia != "direct" || len(plan.loose) != 0 || len(plan.Repos) != 0 || !slices.Equal(to, []string{"code/app/chat.py", "code/app/main.py", "from-mac/report.csv"}) {
		t.Fatalf("via=%q loose=%v repos=%d files=%v", plan.FilesVia, plan.loose, len(plan.Repos), to)
	}
	if len(plan.Setup) != 1 || len(plan.Notices) != 0 || len(plan.Skipped) != 2 {
		t.Fatalf("setup=%d notices=%v skipped=%v, want setup kept, no notice, the key file and the other change named", len(plan.Setup), plan.Notices, plan.Skipped)
	}
}
