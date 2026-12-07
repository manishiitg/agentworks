package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
)

// A Mac whose default login was another person's could only switch with a new browser sign-in, although the person's
// own login was already saved under a name. logins use swaps it without a browser and keeps the old default, named
// after its account; an unknown name is refused with the saved names.
func TestLoginsUse(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(key, home)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var call struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		_ = json.NewDecoder(r.Body).Decode(&call)
		if r.URL.Path == "/api/external/v1/call" && call.Name == "messages" && call.Arguments["action"] == "list_agents" && r.Header.Get("Authorization") == "Bearer aw_cli_access_previous" {
			_, _ = w.Write([]byte(`{"signed_in_as":"teammate@example.com","agents":[]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	save := func(name, who string) {
		path, err := agentworksclient.LoginPath(name)
		if err == nil {
			err = agentworksclient.SaveConfig(path, agentworksclient.Config{Server: server.URL, Token: "aw_cli_access_" + who, RefreshToken: "aw_cli_refresh_" + who, ExpiresAt: time.Now().Add(time.Hour)})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	refreshOf := func(name string) string {
		path, _ := agentworksclient.LoginPath(name)
		cfg, _ := agentworksclient.LoadConfig(path)
		return cfg.RefreshToken
	}
	save(agentworksclient.DefaultLoginName, "previous")
	save("mine", "mine")
	env := func(string) string { return "" }
	use := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), append([]string{"logins", "use"}, args...), strings.NewReader(""), &stdout, &stderr, env)
		if out := stdout.String() + stderr.String(); strings.Contains(out, "aw_cli_") || strings.Contains(out, home) {
			t.Fatalf("logins use printed a credential or a file path: %q", out)
		}
		return code, stdout.String(), stderr.String()
	}

	if code, _, stderr := use("nobody"); code == 0 || !strings.Contains(stderr, "mine") {
		t.Fatalf("an unknown login name must be refused with the saved names: code=%d %q", code, stderr)
	}
	if refreshOf(agentworksclient.DefaultLoginName) != "aw_cli_refresh_previous" {
		t.Fatal("a refused use changed the default login")
	}

	if code, stdout, stderr := use("mine"); code != 0 || !strings.Contains(stdout, "teammate") {
		t.Fatalf("use mine: code=%d %q %q", code, stdout, stderr)
	}
	if refreshOf(agentworksclient.DefaultLoginName) != "aw_cli_refresh_mine" {
		t.Fatal("the named login did not become the default")
	}
	if refreshOf("teammate") != "aw_cli_refresh_previous" {
		t.Fatal("the previous default was not kept under its account name")
	}
	if code, _, _ := use("mine"); code == 0 {
		t.Fatal("a login that is already the default must be refused")
	}

	// Switching back reuses the name the previous default already has; it is not saved a second time.
	code, stdout, stderr := use("teammate", "--json")
	var reply struct {
		Default string `json:"default"`
		KeptAs  string `json:"previous_kept_as"`
	}
	if code != 0 || json.Unmarshal([]byte(stdout), &reply) != nil || reply.Default != "teammate" || reply.KeptAs != "mine" {
		t.Fatalf("switch back: code=%d %q %q", code, stdout, stderr)
	}
	logins, _ := agentworksclient.ListLogins()
	if len(logins) != 3 || refreshOf(agentworksclient.DefaultLoginName) != "aw_cli_refresh_previous" {
		t.Fatalf("switching back left %d saved logins or the wrong default", len(logins))
	}
}
