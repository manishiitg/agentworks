package server

import (
	"context"
	unifiedevents "github.com/manishiitg/mcpagent/events"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPluginAccountRead(t *testing.T) {
	answer := []unifiedevents.CodingAgentQuestionAnswer{{ID: "plugin_read", SelectedLabels: []string{pluginAllowOnce}}}
	if pluginAnswer(false, answer) != pluginAllowOnce || pluginAnswer(true, answer) != pluginDeny || pluginAnswer(false, nil) != pluginDeny {
		t.Fatal("approval must be explicit")
	}
	answer[0].OtherText = "yes"
	if pluginAnswer(false, answer) != pluginDeny {
		t.Fatal("freeform answer accepted")
	}
	rec := githubAccountRecord{ID: "one", Login: "example", ConnectedAt: "first"}
	revision := pluginReadIdentity(&rec)
	rec.ConnectedAt = "second"
	if revision == pluginReadIdentity(&rec) {
		t.Fatal("reconnection reused authority")
	}
	d := pluginReadDecision{Target: pluginReadTarget{"project", "example", "run", "owner/repo", 7}, Authority: pluginReadAuthority{declared: true, Repository: "owner/repo", Project: "project", Package: "example"}}
	for _, mode := range []string{"ok", "redirect", "different", "huge", "revoke", "undeclared"} {
		t.Run(mode, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RequestURI() != "/repos/owner/repo/pulls/7" || r.Method != "GET" || r.Header.Get("Authorization") == "" {
					t.Error("unexpected request")
					w.WriteHeader(403)
					return
				}
				switch mode {
				case "redirect":
					http.Redirect(w, r, "/different", 302)
					return
				case "huge":
					w.Write([]byte(strings.Repeat("x", pluginReadLimit+1)))
					return
				case "different":
					w.Write([]byte(`{"number":7,"base":{"repo":{"full_name":"other/repo"}}}`))
					return
				}
				if r.Header.Get("Accept") == "application/vnd.github.diff" {
					w.Write([]byte("changed lines"))
					return
				}
				w.Write([]byte(`{"number":7,"base":{"repo":{"full_name":"owner/repo"}},"title":"sample","extra":"ignored"}`))
			}))
			defer srv.Close()
			old := githubAPIBase
			githubAPIBase = srv.URL
			defer func() { githubAPIBase = old }()
			dec := d
			dec.Authority.declared = mode != "undeclared"
			calls := 0
			got, err := fetchApprovedPull(context.Background(), dec, func() (string, error) {
				calls++
				if mode == "revoke" && calls > 1 {
					return "", context.Canceled
				}
				return "fixture", nil
			})
			if mode == "ok" {
				if err != nil || !strings.Contains(got, "changed lines") || strings.Contains(got, "ignored") || calls != 2 {
					t.Fatal("unexpected result", err)
				}
			} else if err == nil || got != "" || mode == "undeclared" && calls != 0 {
				t.Fatal("failed open")
			}
		})
	}
}
