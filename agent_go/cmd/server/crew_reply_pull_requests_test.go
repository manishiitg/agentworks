package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Several chats can share one GitHub login, so a turn links only the pull
// requests its own tool calls name (PLAT-746). These cases pin that rule.
func TestReplyTurnNamesOnlyItsOwnPullRequests(t *testing.T) {
	ghCreate := "{\"command\":\"gh pr create --base dev --fill\"}\nhttps://github.com/example/app/pull/850\n"
	gitPush := "{\"command\":\"git push origin head:refs/heads/agent/topic\"}\nto github.com:example/app.git\n * [new branch]      head -\\u003e agent/topic\n"
	cases := []struct {
		name   string
		texts  []string
		number int
		branch string
		want   bool
	}{
		{"gh pr create prints the link", []string{ghCreate}, 850, "other", true},
		{"a longer PR number is another PR", []string{ghCreate}, 85, "other", false},
		{"push output names repo and branch", []string{gitPush}, 12, "agent/topic", true},
		{"a branch that only starts the same", []string{gitPush}, 12, "agent/top", false},
		{"branch without its repository", []string{"git checkout agent/topic"}, 12, "agent/topic", false},
		{"a fetch listing teammates' branches is not this turn's PR", []string{"{\"command\":\"git pull --ff-only\"}\nfrom github.com:example/app\n   a1b2..c3d4  agent/topic -> origin/agent/topic\n"}, 12, "agent/topic", false},
		{"main is never matched by name", []string{"to github.com:example/app.git\n main -> main"}, 12, "main", false},
	}
	for _, tc := range cases {
		if got := replyTurnNamesPR(tc.texts, "example/app", tc.number, tc.branch); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	if repos := replyTurnRepos([]string{gitPush, ghCreate}); len(repos) != 1 || repos[0] != "example/app" {
		t.Errorf("repos = %v, want [example/app]", repos)
	}
}

func TestGitHubPullRequestStats(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/example/app/pulls/42":
			_, _ = w.Write([]byte(`{"changed_files":5,"additions":232,"deletions":38}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	old := githubAPIURL
	githubAPIURL = srv.URL
	defer func() { githubAPIURL = old }()

	files, add, del, reason, ok := githubPullRequestStats(context.Background(), "tok", "example/app", 42)
	if !ok || reason != "" || files != 5 || add != 232 || del != 38 {
		t.Fatalf("got (%d, %d, %d, %q, %v), want (5, 232, 38, \"\", true)", files, add, del, reason, ok)
	}
	if _, _, _, reason, ok := githubPullRequestStats(context.Background(), "tok", "example/app", 999); ok || reason != "not_found" {
		t.Fatalf("missing PR got (reason=%q, ok=%v), want (\"not_found\", false)", reason, ok)
	}
}

func TestReplyTurnReposSkipsNonRepoPaths(t *testing.T) {
	texts := []string{
		"https://api.github.com/repos/example/app/pulls/12",
		"https://api.github.com/users/alice",
		"https://github.com/user-attachments/assets/abc-123",
		"https://gist.github.com/alice/deadbeef",
		"https://github.com/orgs/example/teams",
		"https://www.github.com/example/other.git",
	}
	got := replyTurnRepos(texts)
	if len(got) != 2 || got[0] != "example/app" || got[1] != "example/other" {
		t.Fatalf("replyTurnRepos = %v, want [example/app example/other]", got)
	}
}

func TestGitHubGETWithBaseReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/bad-json":
			_, _ = w.Write([]byte(`not-json`))
		case "/unauth":
			w.WriteHeader(http.StatusUnauthorized)
		case "/forbidden":
			w.WriteHeader(http.StatusForbidden)
		case "/rate":
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.WriteHeader(http.StatusForbidden)
		case "/429":
			w.WriteHeader(http.StatusTooManyRequests)
		case "/502":
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var dst map[string]any
	cases := []struct {
		path   string
		wantOK bool
		want   string
	}{
		{"/ok", true, ""},
		{"/missing", false, "not_found"},
		{"/unauth", false, "unauthorized"},
		{"/forbidden", false, "forbidden"},
		{"/rate", false, "rate_limited"},
		{"/429", false, "rate_limited"},
		{"/502", false, "http_502"},
		{"/bad-json", false, "decode_error"},
	}
	for _, tc := range cases {
		ok, reason := githubGETWithBaseReason(context.Background(), srv.URL, "secret-token", tc.path, &dst)
		if ok != tc.wantOK || reason != tc.want {
			t.Errorf("%s: got (%v, %q), want (%v, %q)", tc.path, ok, reason, tc.wantOK, tc.want)
		}
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if ok, reason := githubGETWithBaseReason(canceled, srv.URL, "secret-token", "/ok", &dst); ok || reason != "canceled" {
		t.Errorf("canceled: got (%v, %q), want (false, \"canceled\")", ok, reason)
	}
}
