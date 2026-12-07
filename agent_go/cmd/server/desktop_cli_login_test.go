package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
)

// #6242: the Mac app keeps the CLI's default login on the account it is signed into. The server issues a CLI login only
// for the signed-in caller's own account; another person's default login is kept as a named login, never lost.
func TestDesktopKeepsCLIDefaultLoginOnAppAccount(t *testing.T) {
	desktopTestEnvironment(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("WORKSPACE_DOCS_PATH", filepath.Join(t.TempDir(), "docs"))
	t.Setenv("MULTI_USER_MODE", "false")
	api := &StreamingAPI{}
	router := mux.NewRouter()
	router.HandleFunc(cliOAuthDesktopPath, api.handleCLIOAuthDesktop).Methods("GET", "POST")
	remote := httptest.NewServer(AuthMiddleware(router))
	defer remote.Close()
	t.Setenv("PUBLIC_URL", remote.URL)
	session := func(user string) string {
		t.Helper()
		token, err := GenerateJWT(user, user, "")
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	if err := writeDesktopConnections("owner", []desktopConnection{{ID: "c1", Server: remote.URL, User: UserInfo{ID: "person-x"}, Token: session("person-x")}}); err != nil {
		t.Fatal(err)
	}
	path, err := agentworksclient.DefaultConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	loginOwner := func(cfg agentworksclient.Config) string {
		t.Helper()
		store, err := openMCPOAuthStore()
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		return store.cliRefreshTokenUser(context.Background(), cfg.RefreshToken, remote.URL+"/api/external/v1")
	}

	// No default login: the app's account becomes it; a second check changes nothing.
	if outcome, reason, _ := syncDesktopCLILoginOnce(context.Background(), "owner", ""); outcome != "set" || reason != "missing" {
		t.Fatalf("missing default login: %s %s", outcome, reason)
	}
	first, _ := agentworksclient.LoadConfig(path)
	if first.Server != remote.URL || loginOwner(first) != "person-x" {
		t.Fatalf("default login is not the app's account: %s", first.Server)
	}
	if outcome, _, _ := syncDesktopCLILoginOnce(context.Background(), "owner", ""); outcome != "current" {
		t.Fatalf("a current login was replaced: %s", outcome)
	}

	// The app is now signed in as someone else while the default login is still the earlier person's (the live
	// report: the app as a teammate, the CLI as the Team owner). The default follows the app; the earlier login is kept
	// under that person's name.
	if err := writeDesktopConnections("owner", []desktopConnection{{ID: "c2", Server: remote.URL, User: UserInfo{ID: "person-y"}, Token: session("person-y")}}); err != nil {
		t.Fatal(err)
	}
	outcome, reason, _ := syncDesktopCLILoginOnce(context.Background(), "owner", "")
	if outcome != "moved_previous" || reason != "other_person" {
		t.Fatalf("another person's default login: %s %s", outcome, reason)
	}
	now, _ := agentworksclient.LoadConfig(path)
	kept, _ := agentworksclient.LoginPath("person-x")
	named, _ := agentworksclient.LoadConfig(kept)
	if loginOwner(now) != "person-y" || named.RefreshToken != first.RefreshToken || loginOwner(named) != "person-x" {
		t.Fatal("the default login did not move to the app's account with the previous one kept by name")
	}

	// Only a signed-in session mints, and only for itself: a CLI credential cannot ask for another login.
	req, _ := http.NewRequest(http.MethodPost, remote.URL+cliOAuthDesktopPath, nil)
	req.Header.Set("Authorization", "Bearer "+now.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode == http.StatusOK {
		t.Fatal("a CLI credential minted another CLI login")
	}
}
