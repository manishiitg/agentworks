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

// #8188: the server keeps a Google account carried from the Mac only when its own Google sign-in app is the Mac's and
// Google renews the token as the same account. Anything else asks for one sign-in online, and nothing is saved.
func TestGoogleImportKeepsOnlyASameAppSameAccountSignIn(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GMAIL_OAUTH_CLIENTS_DIR", t.TempDir())
	t.Setenv("GMAIL_OAUTH_TOKEN_DIR", t.TempDir())
	t.Setenv("GOG_HOME", t.TempDir())
	withMemoryUserDirectory(t, `{"users":[{"id":"alice","username":"alice","can_create":true},{"id":"bob","username":"bob","can_create":true}]}`)
	ws := httptest.NewServer(&mockWorkspaceAPI{files: map[string]string{}})
	t.Cleanup(ws.Close)
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	t.Cleanup(services.SetGogClientStore(services.StoreGogClientForTest))
	prevSvc := services.GetGmailService()
	services.SetGmailService(nil)
	t.Cleanup(func() { services.SetGmailService(prevSvc) })
	svc, err := ensureGmailService()
	if err != nil {
		t.Fatal(err)
	}

	prevApp, prevVerify, prevImport := googleImportServerApp, googleImportVerifyRefresh, googleImportAccount
	t.Cleanup(func() {
		googleImportServerApp, googleImportVerifyRefresh, googleImportAccount = prevApp, prevVerify, prevImport
	})
	googleImportServerApp = func() (string, string, bool) { return "server-app.example.com", "server-secret", true }
	verifiedAs, verifyCalls := "", 0
	googleImportVerifyRefresh = func(_ context.Context, client, token string) (string, []string, string, error) {
		verifyCalls++
		if client != services.PlatformGoogleClientName || token != "mac-refresh" {
			t.Errorf("renewed with client %q", client)
		}
		return verifiedAs, []string{"https://www.googleapis.com/auth/gmail.send"}, token, nil
	}
	googleImportAccount = func(ctx context.Context, svc *services.GmailService, id, email, refreshToken string, scopes []string) error {
		if refreshToken != "mac-refresh" {
			t.Error("imported another refresh token")
		}
		return svc.UpdateConfig(ctx, func(cfg *services.GmailConfig) (bool, error) {
			for i := range cfg.Connections {
				if cfg.Connections[i].ID == id {
					c := &cfg.Connections[i]
					c.Email, c.Status, c.Enabled, c.Scopes = email, services.GmailConnectionConnected, true, scopes
				}
			}
			return true, nil
		})
	}

	var logs bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	api := &StreamingAPI{logger: loggerv2.NewNoop()}
	router := mux.NewRouter()
	api.registerVaultMeRoutes(router.PathPrefix("/api").Subrouter())
	call := func(user, origin string, body any) (*httptest.ResponseRecorder, googleImportAnswer) {
		t.Helper()
		raw, ok := body.(string)
		if !ok {
			data, _ := json.Marshal(body)
			raw = string(data)
		}
		r := googleAppRequest(http.MethodPost, "/api/vault/me/google/import", raw, user)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		var answer googleImportAnswer
		_ = json.Unmarshal(w.Body.Bytes(), &answer)
		return w, answer
	}
	request := func(clientID string) googleImportRequest {
		return googleImportRequest{Email: "alice@example.com", ClientID: clientID, RefreshToken: "mac-refresh", AllowReadAccess: true}
	}

	if w, _ := call("alice", "https://page.example.com", request("server-app.example.com")); w.Code != http.StatusForbidden {
		t.Fatalf("a web page could import a Google sign-in: %d", w.Code)
	}
	for _, bad := range []string{
		`{"email":"alice@example.com","client_id":"server-app.example.com","refresh_token":"mac-refresh","client_secret":"x"}`,
		`{"email":"alice@example.com","client_id":"server-app.example.com"}`,
		`{"email":"alice","client_id":"server-app.example.com","refresh_token":"mac-refresh"}`,
		`{"email":"alice@example.com","client_id":"","refresh_token":"mac-refresh"}`,
		`not json`,
	} {
		if w, _ := call("alice", "", bad); w.Code != http.StatusBadRequest {
			t.Fatalf("bad request %s: %d %s", bad, w.Code, w.Body.String())
		}
	}

	w, answer := call("alice", "", request("mac-app.example.com"))
	if w.Code != http.StatusConflict || !answer.NeedsSignIn || answer.Reason != "different_client" || answer.Error != googleImportSignInLine {
		t.Fatalf("a different sign-in app: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(logs.String(), "[GOOGLE_ACCOUNTS] event=import_refused reason=different_client person=") {
		t.Fatalf("refusal not logged: %s", logs.String())
	}

	verifiedAs = "someone-else@example.com"
	if w, answer := call("alice", "", request("server-app.example.com")); w.Code != http.StatusConflict || !answer.NeedsSignIn || answer.Reason != "different_account" {
		t.Fatalf("another account's token: %d %s", w.Code, w.Body.String())
	}
	if verifyCalls != 1 || len(svc.ListConnections()) != 0 {
		t.Fatalf("a refused import renewed %d times or saved %d accounts", verifyCalls, len(svc.ListConnections()))
	}

	verifiedAs = "alice@example.com"
	w, answer = call("alice", "", request("server-app.example.com"))
	if w.Code != http.StatusOK || answer.ID == "" || !answer.DefaultSet || answer.Already {
		t.Fatalf("import: %d %s", w.Code, w.Body.String())
	}
	conn, ok := svc.GetConnection(answer.ID)
	if !ok || !conn.Personal || conn.OwnerID != "alice" || conn.ClientName != services.PlatformGoogleClientName || conn.Email != "alice@example.com" || !conn.AllowReadAccess {
		t.Fatalf("imported account: %+v", conn)
	}
	if def, ok := svc.PersonalDefaultFor("alice"); !ok || def.ID != answer.ID {
		t.Fatalf("imported account is not the default: %+v", def)
	}
	if !strings.Contains(logs.String(), "[GOOGLE_ACCOUNTS] event=imported connection="+answer.ID) || !strings.Contains(logs.String(), "default_set=true") {
		t.Fatalf("import not logged: %s", logs.String())
	}

	// Moving another chat again changes nothing.
	calls := verifyCalls
	if w, again := call("alice", "", request("server-app.example.com")); w.Code != http.StatusOK || !again.Already || again.ID != answer.ID || verifyCalls != calls {
		t.Fatalf("an account already here: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(logs.String(), "mac-refresh") || strings.Contains(logs.String(), "server-secret") {
		t.Fatal("a token or secret was logged")
	}
}

// The Mac sends the account with its app's client ID only, and its card line says what happened. An old server answers
// 404: the person signs in once online.
func TestContinueOnlineCarryGoogleSendsTheAccountAndSaysWhatHappened(t *testing.T) {
	prevID, prevExport := googleCarryClientID, googleCarryExport
	t.Cleanup(func() { googleCarryClientID, googleCarryExport = prevID, prevExport })
	googleCarryClientID = func(name string) (string, error) {
		if name != "mac-client" {
			t.Errorf("client %q", name)
		}
		return "mac-app.example.com", nil
	}
	googleCarryExport = func(context.Context, *services.GmailService, string) (string, error) { return "mac-refresh", nil }

	status, reply := http.StatusConflict, `{"error":"x","reason":"different_client","needs_sign_in":true}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/vault/me/google/import" || r.Header.Get("Authorization") != "Bearer mac-sign-in" {
			t.Errorf("called %s", r.URL.Path)
		}
		var in googleImportRequest
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil || in.Email != "alice@example.com" || in.ClientID != "mac-app.example.com" || in.RefreshToken != "mac-refresh" || !in.AllowAgentWriteAccess {
			t.Errorf("sent %+v (%v)", in, err)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	defer server.Close()

	var logs bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	api := &StreamingAPI{}
	plan := &continueOnlinePlan{ProjectID: "online-1", conn: desktopConnection{ID: "c1", Server: server.URL, Token: "mac-sign-in"}}
	account := services.GmailConnection{ID: "g1", Personal: true, OwnerID: "alice", Email: "alice@example.com", ClientName: "mac-client", AuthBackend: "gog", AllowAgentWriteAccess: true}
	if text := api.continueOnlineCarryGoogle(context.Background(), "alice", plan, nil, account); text != googleCarrySignIn {
		t.Fatalf("different app: %q", text)
	}
	status, reply = http.StatusOK, `{"id":"g9","default_set":true}`
	if text := api.continueOnlineCarryGoogle(context.Background(), "alice", plan, nil, account); text != googleCarryWorks {
		t.Fatalf("moved: %q", text)
	}
	status, reply = http.StatusNotFound, `{"error":"not found"}`
	if text := api.continueOnlineCarryGoogle(context.Background(), "alice", plan, nil, account); text != googleCarrySignIn {
		t.Fatalf("old server: %q", text)
	}
	out := logs.String()
	for _, want := range []string{`kind=google name="g1" outcome=needs_sign_in reason="different_client"`, `kind=google name="g1" outcome=ok reason=""`, `outcome=needs_sign_in reason="old_server"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing log %s in %s", want, out)
		}
	}
	if strings.Contains(out, "mac-refresh") || strings.Contains(out, "alice@example.com") {
		t.Fatal("a token or the account's address was logged")
	}
}

func TestOnlineGoogleOutcome(t *testing.T) {
	for _, tc := range []struct {
		status                int
		answer                googleImportAnswer
		outcome, reason, text string
	}{
		{200, googleImportAnswer{ID: "g1"}, "ok", "", googleCarryWorks},
		{200, googleImportAnswer{Already: true}, "ok", "already", googleCarryWorks},
		{404, googleImportAnswer{}, "needs_sign_in", "old_server", googleCarrySignIn},
		{409, googleImportAnswer{NeedsSignIn: true, Reason: "different_client"}, "needs_sign_in", "different_client", googleCarrySignIn},
		{502, googleImportAnswer{Reason: "unreachable"}, "failed", "unreachable", googleCarryNotMoved},
		{500, googleImportAnswer{}, "failed", "status 500", googleCarryNotMoved},
	} {
		outcome, reason, text := onlineGoogleOutcome(tc.status, tc.answer)
		if outcome != tc.outcome || reason != tc.reason || text != tc.text {
			t.Fatalf("%d %+v: %s %s %q", tc.status, tc.answer, outcome, reason, text)
		}
	}
}
