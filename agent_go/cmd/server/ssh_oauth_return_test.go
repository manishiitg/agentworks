package server

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// Sign-in for SSH-machine projects: the Mac passes through only the machine's sign-in binding
// cookie (every other cookie stays dropped), and a return for a sign-in this Mac started itself is
// never handed to a machine.
func TestSSHOAuthReturnKeepsOnlyBindCookieAndNeverTakesLocalSignIns(t *testing.T) {
	nonce := strings.Repeat("a", 48)
	resp := &http.Response{Header: http.Header{}}
	resp.Header.Add("Set-Cookie", (&http.Cookie{Name: "session", Value: "remote-session"}).String())
	resp.Header.Add("Set-Cookie", (&http.Cookie{Name: oauthBindCookieName, Value: nonce, Path: "/api/"}).String())
	keepSSHOAuthBindCookie(resp, "owner", "conn-1")
	t.Cleanup(func() {
		sshOAuthReturns.Lock()
		delete(sshOAuthReturns.m, nonce)
		sshOAuthReturns.Unlock()
	})
	got := resp.Cookies()
	if len(got) != 1 || got[0].Name != oauthBindCookieName || got[0].Value != nonce || !got[0].HttpOnly {
		t.Fatalf("passed cookies = %+v, want only the HttpOnly sign-in binding cookie", got)
	}

	// A sign-in this installation started stays here even when the browser carries a machine's cookie.
	const localState = "local-state-for-test"
	oauthFlowsMu.Lock()
	oauthFlows[localState] = &OAuthFlowState{}
	oauthFlowsMu.Unlock()
	t.Cleanup(func() {
		oauthFlowsMu.Lock()
		delete(oauthFlows, localState)
		oauthFlowsMu.Unlock()
	})
	req := httptest.NewRequest(http.MethodGet, "/api/oauth/callback?state="+localState+"&code=x", nil)
	req.AddCookie(&http.Cookie{Name: oauthBindCookieName, Value: nonce})
	if forwardSSHOAuthReturn(httptest.NewRecorder(), req, localState) {
		t.Fatal("a sign-in started on this Mac was handed to an SSH machine")
	}
	// Without the machine's cookie nothing is forwarded either.
	plain := httptest.NewRequest(http.MethodGet, "/api/oauth/callback?state=other&code=x", nil)
	if forwardSSHOAuthReturn(httptest.NewRecorder(), plain, "other") {
		t.Fatal("a return without the machine's binding cookie was forwarded")
	}
}

// Real failure (8 Dec 2026): "Sign in again" for Slack as me on an SSH machine sets no binding cookie, so the
// provider's return reached the Mac with nothing to route it by and never got to the machine. The Mac now asks each
// connected machine whether the state is its own, and routes only to the one that says yes.
func TestSSHOAuthReturnFindsTheMachineThatStartedTheSignIn(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/oauth/pending", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ssh-jwt" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"pending":` + map[bool]string{true: "true", false: "false"}[r.URL.Query().Get("state") == "machine-state"] + `}`))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	connID := "aabbccdd11223344aabbccdd11223344"
	sshTunnels.mu.Lock()
	sshTunnels.entries[connID] = &sshTunnelEntry{id: connID, owner: "owner", cfg: desktopSSHConfig{Target: "dev@example.com"}, localSock: sockPath, sessionToken: "ssh-jwt", state: "online", readyCh: make(chan struct{})}
	sshTunnels.mu.Unlock()
	t.Cleanup(func() {
		sshTunnels.mu.Lock()
		delete(sshTunnels.entries, connID)
		sshTunnels.mu.Unlock()
	})

	if ret, ok := sshOAuthReturnByState(context.Background(), "machine-state"); !ok || ret.connID != connID || ret.owner != "owner" {
		t.Fatalf("machine that started the sign-in not found: %+v %v", ret, ok)
	}
	if _, ok := sshOAuthReturnByState(context.Background(), "someone-elses-state"); ok {
		t.Fatal("a state no machine started was routed to a machine")
	}
}
