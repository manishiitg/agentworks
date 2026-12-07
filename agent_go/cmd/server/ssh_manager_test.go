package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestBuildSSHTunnelArgsAndID(t *testing.T) {
	id := sshConnectionID("owner", "devbox", 0)
	if !regexp.MustCompile(`^[a-f0-9]{32}$`).MatchString(id) {
		t.Fatalf("sshConnectionID = %q, must be 32 lowercase hex chars", id)
	}

	args := buildSSHTunnelArgs(desktopSSHConfig{
		Target:     "devbox",
		Port:       2299,
		RemoteUser: "agentworks",
		RemoteHome: "/home/agentworks",
	}, 45123, "/tmp/ctrl.sock")

	mustContainPairs := [][2]string{
		{"-o", "ExitOnForwardFailure=yes"},
		{"-o", "BatchMode=yes"},
		{"-o", "StrictHostKeyChecking=yes"},
		{"-o", "ControlPath=/tmp/ctrl.sock"},
		{"-p", "2299"},
		{"-l", "agentworks"},
		{"-L", "127.0.0.1:45123:/home/agentworks/.local/share/agentworks/run/agent.sock"},
		{"--", "devbox"},
	}
	for _, pair := range mustContainPairs {
		found := false
		for i := 0; i < len(args)-1; i++ {
			if args[i] == pair[0] && args[i+1] == pair[1] {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("args %v missing pair %v", args, pair)
		}
	}

	// When target already has user@host, do not pass duplicate -l flag.
	argsWithUser := buildSSHTunnelArgs(desktopSSHConfig{
		Target:     "ubuntu@example.com",
		RemoteUser: "ubuntu",
		RemoteSock: "/home/ubuntu/.local/share/agentworks/run/agent.sock",
	}, 45124, "")
	if slices.Contains(argsWithUser, "-l") {
		t.Errorf("argsWithUser %v should not contain -l when target already specifies user@", argsWithUser)
	}
}

func TestSummarizeSSHStderr(t *testing.T) {
	cases := []struct {
		stderr string
		want   string
	}{
		{"REMOTE HOST IDENTIFICATION HAS CHANGED!", "Host key changed"},
		{"Host key verification failed.", "not in your known_hosts"},
		{"Permission denied (publickey,password).", "SSH authentication was refused"},
		{"ssh: Could not resolve hostname nope.example: nodename", "Could not resolve"},
		{"channel 2: open failed: connect failed: No such file or directory", "not listening on its Unix socket"},
	}
	for _, tc := range cases {
		got := summarizeSSHStderr(tc.stderr, nil)
		if !strings.Contains(got, tc.want) {
			t.Errorf("summarizeSSHStderr(%q) = %q, want substring %q", tc.stderr, got, tc.want)
		}
	}
}

func TestLoginOverSSHTunnel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/auth/login" {
			http.Error(w, "unexpected", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token": "ssh-session-jwt-123",
			"user":  map[string]string{"id": "default", "username": "devuser"},
		})
	}))
	defer srv.Close()

	token, user, err := loginOverSSHTunnel(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("loginOverSSHTunnel: %v", err)
	}
	if token != "ssh-session-jwt-123" || user.Username != "devuser" {
		t.Fatalf("got token=%q user=%+v", token, user)
	}
}
