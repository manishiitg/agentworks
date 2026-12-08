package server

import (
	"net/http"
	"net/http/httptest"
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
