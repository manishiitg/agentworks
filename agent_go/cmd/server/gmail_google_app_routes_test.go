package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	loggerv2 "github.com/manishiitg/mcpagent/logger/v2"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
)

func googleAppRequest(method, target, body, userID string) *http.Request {
	req := httptest.NewRequest(method, target, bytes.NewBufferString(body))
	return req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: userID, Username: userID}))
}

// The status says whether the server has a Google app and where Google sends the person back:
// the callback the app already registers, so no new redirect URI is needed.
func TestGoogleAppStatusAndReturnURI(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AUTH_SECRET", "test-auth-secret-with-enough-entropy")
	withMCPConnectionsRoot(t)
	status := func() (bool, string) {
		req := googleAppRequest(http.MethodGet, "https://app.example.com/api/human-feedback/gmail/google-app", "", "alice")
		req.Host = "app.example.com"
		rec := httptest.NewRecorder()
		googleAppStatusHandler(nil)(rec, req)
		var out struct {
			Configured  bool   `json:"configured"`
			RedirectURI string `json:"redirect_uri"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Configured, out.RedirectURI
	}
	if configured, _ := status(); configured {
		t.Fatal("configured with no app stored")
	}
	if err := writeMCPApp("google", mcpApp{ClientID: "cid.apps.googleusercontent.com", ClientSecret: "shh"}); err != nil {
		t.Fatal(err)
	}
	configured, uri := status()
	if !configured || !strings.HasSuffix(uri, "/api/oauth/callback") {
		t.Fatalf("status = %v %q, want configured and the shared /api/oauth/callback", configured, uri)
	}
}

// Connecting needs the server's Google app, and only a Code's owner connects an account to it.
func TestGoogleAppConnectRefusals(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AUTH_SECRET", "test-auth-secret-with-enough-entropy")
	t.Setenv("MULTI_USER_MODE", "true")
	withMCPConnectionsRoot(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"alice","username":"alice","can_create":true},{"id":"bob","username":"bob","can_create":true}]}`)
	body := `{"workspace_path":"_users/alice/Chats/Code/projects/app-1"}`
	call := func(user string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		googleAppConnectHandler(nil)(rec, googleAppRequest(http.MethodPost, "/x", body, user))
		return rec
	}
	if rec := call("alice"); rec.Code != http.StatusConflict {
		t.Fatalf("no Google app configured: %d %s", rec.Code, rec.Body.String())
	}
	if err := writeMCPApp("google", mcpApp{ClientID: "cid.apps.googleusercontent.com", ClientSecret: "shh"}); err != nil {
		t.Fatal(err)
	}
	if rec := call("bob"); rec.Code != http.StatusForbidden {
		t.Fatalf("another person connected to alice's Code: %d %s", rec.Code, rec.Body.String())
	}
}

// A Google sign-in that returns through /api/oauth/callback (the one redirect URI the app
// registers) is handed to the Gmail completion, not rejected as an unknown MCP sign-in.
func TestOAuthCallbackHandsGmailSignInToGmail(t *testing.T) {
	t.Setenv("GMAIL_OAUTH_CLIENTS_DIR", t.TempDir())
	t.Setenv("GOG_HOME", t.TempDir())
	restore := services.SetGogClientStore(services.StoreGogClientForTest)
	t.Cleanup(restore)
	api, _ := newCodePrivacyFixture(t)
	t.Setenv("MULTI_USER_MODE", "false")
	api.logger = loggerv2.NewNoop()
	if _, err := services.EnsurePlatformOAuthClient(context.Background(), "cid.apps.googleusercontent.com", "shh"); err != nil {
		t.Fatal(err)
	}
	authURL, err := services.BeginGmailOAuth("", "conn-1", services.PlatformGoogleClientName, "https://app.example.com/api/oauth/callback", true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	i := strings.Index(authURL, "state=")
	state := authURL[i+len("state="):]
	if j := strings.Index(state, "&"); j >= 0 {
		state = state[:j]
	}
	rec := httptest.NewRecorder()
	api.handleOAuthCallback(rec, googleAppRequest(http.MethodGet, "/api/oauth/callback?state="+state+"&error=access_denied", "", "alice"))
	if !strings.Contains(rec.Body.String(), "Sign-in cancelled") {
		t.Fatalf("a Gmail sign-in was not handed to Gmail: %d %s", rec.Code, rec.Body.String())
	}
	// An unknown state is still an MCP callback problem, not Gmail's.
	rec = httptest.NewRecorder()
	api.handleOAuthCallback(rec, googleAppRequest(http.MethodGet, "/api/oauth/callback?state=unknown&code=x", "", "alice"))
	if strings.Contains(rec.Body.String(), "Sign-in cancelled") || rec.Code == http.StatusOK {
		t.Fatalf("an unknown state was treated as a Gmail sign-in: %d", rec.Code)
	}

	// On a server with several people Google's code waits for the person who started the sign-in, so a link
	// finished in a teammate's browser cannot put the teammate's mailbox into this connection.
	t.Setenv("MULTI_USER_MODE", "true")
	authURL, err = services.BeginGmailOAuth("alice", "conn-1", services.PlatformGoogleClientName, "https://app.example.com/api/oauth/callback", true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	state = authURL[strings.Index(authURL, "state=")+len("state="):]
	if j := strings.Index(state, "&"); j >= 0 {
		state = state[:j]
	}
	t.Cleanup(func() { oauthReturns.Lock(); delete(oauthReturns.m, state); oauthReturns.Unlock() })
	rec = httptest.NewRecorder()
	api.handleOAuthCallback(rec, googleAppRequest(http.MethodGet, "/api/oauth/callback?state="+state+"&code=x", "", "bob"))
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusFound || !strings.Contains(loc, oauthReturnParam+"=") || strings.Contains(loc, state) {
		t.Fatalf("a Google sign-in on a multi-person server did not mint a fresh completion nonce: %d %q", rec.Code, loc)
	}
	nonce := loc[strings.Index(loc, oauthReturnParam+"=")+len(oauthReturnParam+"="):]
	t.Cleanup(func() { oauthReturns.Lock(); delete(oauthReturns.m, nonce); oauthReturns.Unlock() })
	if _, err := takeOAuthReturn(nonce, "bob"); err == nil {
		t.Fatal("a teammate could finish another person's Google sign-in")
	}
	if _, err := takeOAuthReturn(nonce, "alice"); err == nil {
		t.Fatal("held code was not discarded after cross-user mismatch")
	}
}

// #8095: Google connect supports Copy link into another browser profile (no aw_oauth_bind
// cookie), a second Connect click keeps an already-open sign-in valid, and every callback
// refusal logs [GMAIL_OAUTH] event=callback_refused without leaking code, state, or token.
func TestGmailOAuthAllowsAnyBrowserLogsRefusalsAndKeepsPriorTabValid(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AUTH_SECRET", "test-auth-secret-with-enough-entropy")
	t.Setenv("GMAIL_OAUTH_CLIENTS_DIR", t.TempDir())
	t.Setenv("GMAIL_OAUTH_TOKEN_DIR", t.TempDir())
	t.Setenv("GOG_HOME", t.TempDir())
	t.Setenv("MULTI_USER_MODE", "true")
	withMCPConnectionsRoot(t)
	restore := services.SetGogClientStore(services.StoreGogClientForTest)
	t.Cleanup(restore)
	prevSvc := services.GetGmailService()
	services.SetGmailService(nil)
	t.Cleanup(func() { services.SetGmailService(prevSvc) })
	api, _ := newCodePrivacyFixture(t)
	api.logger = loggerv2.NewNoop()
	if err := writeMCPApp("google", mcpApp{ClientID: "cid.apps.googleusercontent.com", ClientSecret: "shh"}); err != nil {
		t.Fatal(err)
	}
	if _, err := services.EnsurePlatformOAuthClient(context.Background(), "cid.apps.googleusercontent.com", "shh"); err != nil {
		t.Fatal(err)
	}
	svc, err := ensureGmailService()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := svc.CreateConnection(context.Background(), services.GmailConnectionInput{
		Personal:    true,
		OwnerID:     "owner",
		DisplayName: "Owner Gmail",
		ClientName:  services.PlatformGoogleClientName,
	})
	if err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	// Start two sign-ins via startGmailOAuthHandler (the same path personalGoogleOperation uses).
	startSignIn := func() string {
		t.Helper()
		req := mux.SetURLVars(googleAppRequest(http.MethodPost, "/api/human-feedback/gmail/connections/"+conn.ID+"/auth/start", "", "owner"), map[string]string{"id": conn.ID})
		rec := httptest.NewRecorder()
		startGmailOAuthHandler(api)(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("startGmailOAuthHandler: %d %s", rec.Code, rec.Body.String())
		}
		if cookies := rec.Result().Cookies(); len(cookies) != 0 {
			t.Fatalf("Gmail OAuth start unexpectedly set browser-bind cookie: %+v", cookies)
		}
		var out GmailOAuthStartResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		st := oauthURLStateParam(out.AuthURL)
		if !strings.HasPrefix(st, services.GmailOAuthStatePrefix) {
			t.Fatalf("expected %q prefix on state, got %q", services.GmailOAuthStatePrefix, st)
		}
		return st
	}

	state1 := startSignIn()
	state2 := startSignIn()
	t.Cleanup(func() {
		services.DiscardGmailOAuthState(state1)
		services.DiscardGmailOAuthState(state2)
	})

	// 1. Finishing state1 from a DIFFERENT browser (no cookies) succeeds even after a second Connect click.
	cbRec := httptest.NewRecorder()
	api.handleOAuthCallback(cbRec, httptest.NewRequest(http.MethodGet, "/api/oauth/callback?state="+state1+"&code=secret-code-tab1", nil))
	loc := cbRec.Header().Get("Location")
	if cbRec.Code != http.StatusFound || !strings.Contains(loc, oauthReturnParam+"=") {
		t.Fatalf("cross-browser callback for state1 failed: %d %q %s", cbRec.Code, loc, cbRec.Body.String())
	}
	nonce := loc[strings.Index(loc, oauthReturnParam+"=")+len(oauthReturnParam+"="):]
	t.Cleanup(func() { oauthReturns.Lock(); delete(oauthReturns.m, nonce); oauthReturns.Unlock() })
	if _, stillLive := services.GmailOAuthPendingConnection(state2); !stillLive {
		t.Fatal("state2 was unexpectedly invalidated by state1")
	}

	// 2. Cancelled callback logs reason=cancelled with connection id and no secret values.
	cancelRec := httptest.NewRecorder()
	api.handleOAuthCallback(cancelRec, httptest.NewRequest(http.MethodGet, "/api/oauth/callback?state="+state2+"&error=access_denied", nil))
	if cancelRec.Code != http.StatusBadRequest {
		t.Fatalf("cancelled callback: %d", cancelRec.Code)
	}

	// 3. Reused/expired gmail_ state routes to Gmail callback and logs reason=no_pending_state.
	expiredState := services.GmailOAuthStatePrefix + "expired-secret-state"
	expiredRec := httptest.NewRecorder()
	api.handleOAuthCallback(expiredRec, httptest.NewRequest(http.MethodGet, "/api/oauth/callback?state="+expiredState+"&code=secret-code-expired", nil))
	if expiredRec.Code != http.StatusBadRequest {
		t.Fatalf("expired gmail state callback: %d", expiredRec.Code)
	}

	// 4. Exchange failure logs reason=exchange_failed with connection id and no code/state.
	state3 := startSignIn()
	t.Cleanup(func() { services.DiscardGmailOAuthState(state3) })
	failReq := googleAppRequest(http.MethodPost, "/api/oauth/complete", "", "other")
	if _, err := api.finishGmailOAuth(failReq.Context(), failReq, state3, "secret-code-other"); err == nil {
		t.Fatal("expected finishGmailOAuth failure for non-owner")
	}

	logs := logBuf.String()
	for _, want := range []string{
		"[GMAIL_OAUTH] event=callback_refused reason=cancelled connection=" + conn.ID,
		"[GMAIL_OAUTH] event=callback_refused reason=no_pending_state connection=",
		"[GMAIL_OAUTH] event=callback_refused reason=exchange_failed connection=" + conn.ID,
	} {
		if !strings.Contains(logs, want) {
			t.Fatalf("missing log line %q in:\n%s", want, logs)
		}
	}
	for _, secret := range []string{state1, state2, state3, expiredState, "secret-code-tab1", "secret-code-expired", "secret-code-other"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("sensitive OAuth value %q leaked into logs:\n%s", secret, logs)
		}
	}
}
