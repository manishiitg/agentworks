package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Login rule (the person decides login changes): the agent's plan-only look never connects the Mac's gh login; only the
// person's Run online click does.
func TestPlanLookDoesNotConnectGitHub(t *testing.T) {
	asked := false
	old := githubLoginAvailable
	githubLoginAvailable = func(string) bool { asked = true; return false }
	oldLookup := projectGitHubForMove
	projectGitHubForMove = func(context.Context, string, string) (*githubAccountRecord, error) { return nil, nil }
	defer func() { githubLoginAvailable, projectGitHubForMove = old, oldLookup }()
	api := &StreamingAPI{}
	plan := &continueOnlinePlan{macRoot: t.TempDir()}
	api.continueOnlineGitHubAccount(context.Background(), "owner", plan)
	if asked {
		t.Fatal("plan-only look tried to connect the Mac's GitHub login")
	}
	api.continueOnlineGitHubAccount(context.WithValue(context.Background(), runOnlineOneClickKey{}, true), "owner", plan)
	if !asked {
		t.Fatal("Run online click did not try the Mac's GitHub login")
	}
}

// Moving the same chat again reuses its files repository and a folder's origin from a move that stopped partway,
// instead of piling up -2…-5 repositories; a failed repository step leaves only the work files behind.
func TestMoveAgainReusesRepositories(t *testing.T) {
	posts := 0
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/user/repos":
			posts++
			http.Error(w, `{"message":"name already exists"}`, http.StatusUnprocessableEntity)
		case r.Method == http.MethodGet && r.URL.Path == "/user":
			_ = json.NewEncoder(w).Encode(map[string]string{"login": "owner"})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/owner/fix-files":
			_ = json.NewEncoder(w).Encode(map[string]string{"clone_url": "https://github.com/owner/fix-files.git"})
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer fake.Close()
	old := githubAPIBase
	githubAPIBase = fake.URL
	defer func() { githubAPIBase = old }()

	folder := t.TempDir()
	git := onlineGitFixture(t, folder) // has an origin already
	before := git("remote", "get-url", "origin")
	if got, err := createPrivateRepoForFolder(context.Background(), "tok", folder, "app", false); err != nil || got != before || posts != 0 {
		t.Fatalf("folder with an origin: url=%q err=%v posts=%d, want its origin and no new repository", got, err, posts)
	}

	loose := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(loose, []byte("n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	repos, err := newRepos(context.Background(), "tok", "Fix", nil, []string{loose})
	if err != nil || len(repos) != 1 || repos[0].Origin != "https://github.com/owner/fix-files.git" {
		t.Fatalf("files repository = %+v err=%v, want the existing fix-files reused", repos, err)
	}
	defer os.RemoveAll(repos[0].Root)

	plan := &continueOnlinePlan{Repos: []continueOnlineRepo{{Name: "new", create: true}, {Name: "app", Origin: before, Head: "abc", Unpushed: 1}}, loose: []string{loose}}
	plan.uploadDirectly("github_repo_failed", nil)
	if len(plan.Repos) != 1 || plan.Repos[0].Name != "app" || len(plan.loose) != 0 || len(plan.Files) != 1 || len(plan.Skipped) != 1 {
		t.Fatalf("after a failed repository step repos=%+v loose=%v skipped=%v", plan.Repos, plan.loose, plan.Skipped)
	}
}
