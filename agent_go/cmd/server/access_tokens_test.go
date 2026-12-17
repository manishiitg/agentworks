package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
)

func tokenTestSetup(t *testing.T) *StreamingAPI {
	t.Helper()
	t.Setenv("AGENTWORKS_STATE_ROOT", filepath.Join(t.TempDir(), "state"))
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AUTH_SECRET", "token-test-signing-secret")
	return &StreamingAPI{}
}

func TestAccessTokenHTTPManagementAndRestrictions(t *testing.T) {
	api := tokenTestSetup(t)
	jwt, err := GenerateJWT(GetDefaultUserID(), "owner", "")
	if err != nil {
		t.Fatal(err)
	}
	router := mux.NewRouter()
	router.HandleFunc("/api/auth/access-tokens", api.handleAccessTokens).Methods("GET", "POST")
	router.HandleFunc("/api/auth/access-tokens/{id}", api.handleAccessTokens).Methods("DELETE")
	router.HandleFunc("/api/external/v1/tools", api.handleExternalTools)
	router.HandleFunc("/api/external/v1/call", api.handleExternalCall)
	handler := AuthMiddleware(router)
	request := func(method, path, body, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	issued := request("POST", "/api/auth/access-tokens", `{"name":"Local CLI","scopes":["workflows:read","files:read"],"all_workflows":true,"expires_in_days":30}`, jwt)
	if issued.Code != 201 {
		t.Fatal(issued.Code, issued.Body)
	}
	if issued.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("token response may be cached")
	}
	var created struct {
		Token    string             `json:"token"`
		Metadata accesstokens.Token `json:"access_token"`
	}
	json.Unmarshal(issued.Body.Bytes(), &created)
	if created.Token == "" {
		t.Fatal("missing token")
	}
	list := request("GET", "/api/auth/access-tokens", "", jwt)
	if list.Code != 200 || strings.Contains(list.Body.String(), created.Token) {
		t.Fatal("token disclosed in list")
	}
	catalog := request("GET", "/api/external/v1/tools", "", created.Token)
	var catalogBody struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if catalog.Code != 200 || json.Unmarshal(catalog.Body.Bytes(), &catalogBody) != nil {
		t.Fatal(catalog.Code, catalog.Body)
	}
	visible := map[string]bool{}
	for _, tool := range catalogBody.Tools {
		visible[tool.Name] = true
	}
	if !visible["files"] || !visible["workflow"] {
		t.Fatal(catalog.Code, catalog.Body)
	}
	for _, path := range []string{"/api/auth/access-tokens", "/api/auth/password", "/api/wp/api/documents", "/api/query"} {
		w := request("POST", path, `{}`, created.Token)
		if w.Code != 403 {
			t.Fatal("PAT escaped external API", path, w.Code)
		}
	}
	query := httptest.NewRequest("GET", "/api/external/v1/tools?token="+created.Token, nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, query)
	if w.Code != 401 {
		t.Fatal("PAT accepted from URL")
	}
	revoked := request("DELETE", "/api/auth/access-tokens/"+created.Metadata.ID, "", jwt)
	if revoked.Code != 204 {
		t.Fatal(revoked.Code, revoked.Body)
	}
	if w = request("GET", "/api/external/v1/tools", "", created.Token); w.Code != 401 {
		t.Fatal("revocation not enforced", w.Code)
	}
}
func TestAccessTokenIssuingReplacesPreviousToken(t *testing.T) {
	api := tokenTestSetup(t)
	jwt, err := GenerateJWT(GetDefaultUserID(), "owner", "")
	if err != nil {
		t.Fatal(err)
	}
	router := mux.NewRouter()
	router.HandleFunc("/api/auth/access-tokens", api.handleAccessTokens).Methods("GET", "POST")
	router.HandleFunc("/api/external/v1/tools", api.handleExternalTools)
	handler := AuthMiddleware(router)
	request := func(method, path, body, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	issue := func(name string) (string, string) {
		t.Helper()
		w := request("POST", "/api/auth/access-tokens", `{"name":"`+name+`","scopes":["workflows:read","files:read"],"all_workflows":true,"expires_in_days":30}`, jwt)
		if w.Code != 201 {
			t.Fatalf("issue %s: %d %s", name, w.Code, w.Body.String())
		}
		var created struct {
			Token    string             `json:"token"`
			Metadata accesstokens.Token `json:"access_token"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
			t.Fatal(err)
		}
		return created.Token, created.Metadata.ID
	}
	// Empty names default server-side now that the dialog asks for none.
	unnamed := request("POST", "/api/auth/access-tokens", `{"scopes":["workflows:read"],"all_workflows":true,"expires_in_days":7}`, jwt)
	if unnamed.Code != 201 {
		t.Fatalf("unnamed issue: %d %s", unnamed.Code, unnamed.Body.String())
	}
	first, _ := issue("First")
	if w := request("GET", "/api/external/v1/tools", "", first); w.Code != 200 {
		t.Fatalf("first token rejected before replacement: %d", w.Code)
	}
	second, _ := issue("Second")
	if w := request("GET", "/api/external/v1/tools", "", first); w.Code != 401 || !strings.Contains(w.Body.String(), "invalid_token") {
		t.Fatalf("replaced token still accepted: %d %s", w.Code, w.Body.String())
	}
	if w := request("GET", "/api/external/v1/tools", "", second); w.Code != 200 {
		t.Fatalf("replacement token rejected: %d", w.Code)
	}
	list := request("GET", "/api/auth/access-tokens", "", jwt)
	var listed struct {
		Tokens []accesstokens.Token `json:"tokens"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	live := 0
	for _, token := range listed.Tokens {
		if token.RevokedAt == nil && token.ExpiresAt.After(time.Now()) {
			live++
		}
	}
	if live != 1 {
		t.Fatalf("%d live tokens, want exactly 1", live)
	}
}

func TestTokenSessionWorkflowReadRoot(t *testing.T) {
	tokenClaims := &UserClaims{UserID: "owner", AccessToken: &accesstokens.Token{ID: "t"}}
	appClaims := &UserClaims{UserID: "owner"}
	cases := []struct {
		name   string
		claims *UserClaims
		folder string
		want   string
	}{
		{"token session scoped to its workflow", tokenClaims, "Workflow/Invoices", "Workflow/Invoices/"},
		{"token session trims trailing slash", tokenClaims, "Workflow/Invoices/", "Workflow/Invoices/"},
		{"app session scoped to its workflow too", appClaims, "Workflow/Invoices", "Workflow/Invoices/"},
		{"nil claims scoped to the workflow", nil, "Workflow/Invoices", "Workflow/Invoices/"},
		{"unresolved folder grants nothing", tokenClaims, "", ""},
		{"blank folder grants nothing", appClaims, "   ", ""},
	}
	for _, tc := range cases {
		if got := tokenSessionWorkflowReadRoot(tc.claims, tc.folder); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestAccessTokenIdentityFailsClosed(t *testing.T) {
	tokenTestSetup(t)
	t.Setenv("MULTI_USER_MODE", "true")
	content := withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true}]}`)
	token := accesstokens.Token{UserID: "owner", Username: "owner"}
	if _, err := accessTokenClaims(token); err != nil {
		t.Fatal(err)
	}
	*content = `{"users":[{"id":"owner","username":"owner","disabled":true}]}`
	if _, err := accessTokenClaims(token); err == nil {
		t.Fatal("disabled account accepted")
	}
	*content = `{"users":[]}`
	if _, err := accessTokenClaims(token); err == nil {
		t.Fatal("removed account accepted")
	}
	*content = `broken`
	if _, err := accessTokenClaims(token); err == nil {
		t.Fatal("directory failure accepted")
	}
}
func TestAccessTokenStateOutsideWorkspace(t *testing.T) {
	tokenTestSetup(t)
	root := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", root)
	t.Setenv("AGENTWORKS_STATE_ROOT", filepath.Join(root, "state"))
	if store, err := openAccessTokens(); err == nil {
		store.Close()
		t.Fatal("token store exposed in workspace")
	}
}
func TestAccessTokenScopesNeverTrustJWTJSON(t *testing.T) {
	var claims UserClaims
	if err := json.Unmarshal([]byte(`{"user_id":"owner","AccessToken":{"AllWorkflows":true},"access_token":{}}`), &claims); err != nil {
		t.Fatal(err)
	}
	if claims.AccessToken != nil {
		t.Fatal("claims deserialized PAT authority")
	}
}
func TestAccessTokenExpiry(t *testing.T) {
	api := tokenTestSetup(t)
	store, err := openAccessTokens()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	old := time.Now().Add(-2 * time.Hour)
	_, raw, err := store.Issue(context.Background(), accesstokens.Token{Name: "expired", UserID: GetDefaultUserID(), AllWorkflows: true, Scopes: []string{"workflows:read"}, ExpiresAt: old.Add(time.Hour)}, old)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/api/external/v1/tools", nil)
	r.Header.Set("Authorization", "Bearer "+raw)
	w := httptest.NewRecorder()
	AuthMiddleware(http.HandlerFunc(api.handleExternalTools)).ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal("expired PAT accepted", w.Code)
	}
}

func TestAccessTokenWorkflowFilterAndAccountIntersection(t *testing.T) {
	tokenTestSetup(t)
	f := newExternalToolsFixture(t)
	// Give owner ordinary access to both workflows; the PAT narrows this to one.
	f.write(t, "Workflow/secret/workflow.json", `{"id":"secret","label":"Private research","access":{"owners":["owner"]}}`)
	claims := &UserClaims{UserID: "owner", Username: "owner", AccessToken: &accesstokens.Token{Scopes: []string{"workflows:read"}, WorkflowIDs: []string{"invoices"}}}
	call := func(name string, args map[string]any) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"name": name, "arguments": args})
		w := httptest.NewRecorder()
		f.api.handleExternalCall(w, adminRequest("POST", "/api/external/v1/call", string(body), claims, nil))
		return w
	}
	w := call("workflow", map[string]any{"action": "list"})
	if w.Code != 200 || strings.Contains(w.Body.String(), `"secret"`) {
		t.Fatal("workflow scope ignored", w.Code, w.Body)
	}
	w = call("workflow", map[string]any{"action": "get", "workflow_id": "secret"})
	if w.Code != 404 {
		t.Fatal("out-of-scope workflow accessible", w.Code)
	}
	claims.UserID = "reader"
	claims.Username = "reader"
	w = call("files", map[string]any{"action": "read", "workflow_id": "invoices", "path": "docs/process.md"})
	if w.Code != 403 {
		t.Fatal("token scope not enforced", w.Code, w.Body)
	}
	w = call("files", map[string]any{"action": "code", "workflow_id": "invoices"})
	if w.Code != 403 {
		t.Fatal("code inventory scope not enforced", w.Code, w.Body)
	}
}

func TestAccessTokenRuntimeLeaseAndCancellation(t *testing.T) {
	tokenTestSetup(t)
	f := newExternalToolsFixture(t)
	store, err := openAccessTokens()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now()
	token, _, err := store.Issue(context.Background(), accesstokens.Token{Name: "Reader", UserID: "owner", Username: "owner", AllWorkflows: true, Scopes: []string{"workflows:read", "files:read"}, ExpiresAt: now.Add(time.Hour)}, now)
	if err != nil {
		t.Fatal(err)
	}
	entry := accessTokenSession{token.ID, "pat-test", "Workflow/invoices", WorkflowAccessOwner}
	if !accessTokenSessionAllowed(context.Background(), entry) {
		t.Fatal("valid runtime lease denied")
	}
	if err = store.Revoke(context.Background(), token.ID, "owner", now); err != nil {
		t.Fatal(err)
	}
	if accessTokenSessionAllowed(context.Background(), entry) {
		t.Fatal("revoked runtime lease accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.api.stoppedSessions = map[string]bool{}
	f.api.sessionBusy = map[string]bool{}
	f.api.agentCancelFuncs = map[string]context.CancelFunc{"pat-test": cancel}
	f.api.accessTokenSessions.sessions = map[string]accessTokenSession{"pat-test": entry}
	f.api.cancelAccessTokenSessions(token.ID)
	if ctx.Err() == nil {
		t.Fatal("revocation did not cancel active turn")
	}
	if !f.api.isSessionMarkedStopped("pat-test") {
		t.Fatal("runtime not stopped against new work")
	}
}

func TestLocalFullAccessTokenIssuance(t *testing.T) {
	api := tokenTestSetup(t)
	withMemoryUserDirectory(t, `{"users":[]}`)
	t.Setenv("AGENT_PRODUCTS", "knowledgebase")
	t.Setenv("AGENTWORKS_KNOWLEDGEBASE_ROOT", filepath.Join(t.TempDir(), "knowledgebase"))
	request := func(claims *UserClaims, bodies ...string) *httptest.ResponseRecorder {
		body := `{"name":"Local agent","local_full_access":true}`
		if len(bodies) > 0 {
			body = bodies[0]
		}
		r := httptest.NewRequest(http.MethodPost, "/api/auth/access-tokens", strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, claims))
		w := httptest.NewRecorder()
		api.handleAccessTokens(w, r)
		return w
	}
	claims := &UserClaims{UserID: GetDefaultUserID(), Username: "user"}
	w := request(claims)
	if w.Code != http.StatusCreated {
		t.Fatalf("local full token: %d %s", w.Code, w.Body.String())
	}
	var issued struct {
		AccessToken accesstokens.Token `json:"access_token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	if issued.AccessToken.Name != "agentworks-local" {
		t.Fatal("local token name must be fixed")
	}
	if !issued.AccessToken.NonExpiring {
		t.Fatal("local token must not expire")
	}
	for _, scope := range mcpOAuthScopesFor(claims, mcpOAuthScopes) {
		if !issued.AccessToken.Allows(scope) {
			t.Errorf("missing available scope %s", scope)
		}
	}
	if !issued.AccessToken.AllWorkflows || !issued.AccessToken.AllCrews || issued.AccessToken.KnowledgebaseFolders != nil || issued.AccessToken.KnowledgebaseIdentityID != "" {
		t.Fatal("full token must follow the local account's live access")
	}
	// MCP acts with the person's role; a local app has no reduced token.
	for _, body := range []string{`{"local_full_access":true,"expires_in_days":-1}`, `{"local_full_access":true,"expires_in_days":91}`, `{"local_read_only":true}`} {
		if response := request(claims, body); response.Code != 400 {
			t.Fatalf("invalid local preset accepted: %s %d", body, response.Code)
		}
	}
	if w := request(&UserClaims{UserID: "another-user"}); w.Code != http.StatusForbidden {
		t.Fatalf("foreign local identity admitted: %d", w.Code)
	}
	t.Setenv("MULTI_USER_MODE", "true")
	if _, err := accessTokenClaims(issued.AccessToken); err == nil {
		t.Fatal("non-expiring local token admitted after enabling multi-user mode")
	}
	if w := request(claims); w.Code != http.StatusForbidden {
		t.Fatalf("multi-user full local token admitted: %d", w.Code)
	}
}
