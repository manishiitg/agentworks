package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func TestCompanyKeysRemoteServerForIgnoresSSHAndUsesPairedWorkspace(t *testing.T) {
	desktopTestEnvironment(t)
	docsDir := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docsDir)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")

	const owner = "default"
	const projectID = "mac-proxy-proj"
	if err := os.MkdirAll(filepath.Join(docsDir, "Crew", projectID), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:   "work",
		Folder:    projectID,
		ProjectID: projectID,
		OwnerID:   owner,
	}); err != nil {
		t.Fatal(err)
	}

	// 1 company server + 1 SSH connection -> must resolve to the company server (ignoring SSH).
	if err := writeDesktopConnections(owner, []desktopConnection{
		{ID: "conn-org-1", Name: "Org Server", Server: "https://org1.example.com", Token: "tok-1"},
		{ID: "conn-ssh-1", Name: "Dev Box", Server: "ssh://dev@example.com", Kind: desktopConnectionKindSSH, SSH: &desktopSSHConfig{Target: "dev@example.com"}},
	}); err != nil {
		t.Fatal(err)
	}

	conn, ok := companyKeysRemoteServerFor(owner, "")
	if !ok || conn.ID != "conn-org-1" {
		t.Fatalf("with 1 org server + 1 SSH: got ok=%t conn=%+v, want conn-org-1", ok, conn)
	}

	// 2 company servers + 1 SSH connection -> unpaired is ambiguous (false), paired workspace picks its server.
	if err := writeDesktopConnections(owner, []desktopConnection{
		{ID: "conn-org-1", Name: "Org One", Server: "https://org1.example.com", Token: "tok-1"},
		{ID: "conn-org-2", Name: "Org Two", Server: "https://org2.example.com", Token: "tok-2"},
		{ID: "conn-ssh-1", Name: "Dev Box", Server: "ssh://dev@example.com", Kind: desktopConnectionKindSSH, SSH: &desktopSSHConfig{Target: "dev@example.com"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync(projectID, crewroot.SyncBinding{
		Mode: "relay", PairID: "pair-mac-proxy", Side: "local", Editing: "local",
		ConnectionID: "conn-org-2", PeerProjectID: "server-proj-2", PeerServer: "https://org2.example.com",
	}); err != nil {
		t.Fatal(err)
	}

	if _, ok := companyKeysRemoteServerFor(owner, ""); ok {
		t.Fatal("expected ambiguous unpaired lookup with 2 org servers to return false")
	}
	folder := "Crew/" + projectID
	if conn, ok := companyKeysRemoteServerFor(owner, folder); !ok || conn.ID != "conn-org-2" {
		t.Fatalf("paired workspace lookup: got ok=%t conn=%+v, want conn-org-2", ok, conn)
	}
	ctx := withCompanyRemoteWorkspace(context.Background(), folder)
	if conn, ok := companyKeysRemoteServerForCtx(ctx, owner, ""); !ok || conn.ID != "conn-org-2" {
		t.Fatalf("context workspace lookup: got ok=%t conn=%+v, want conn-org-2", ok, conn)
	}
}

func TestMacOrgVaultToolsProxyToCompanyServer(t *testing.T) {
	desktopTestEnvironment(t)
	docsDir := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docsDir)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")

	var hits []string
	var lastPutCompanyApp map[string]any
	var lastPutSignInApp map[string]any
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer org-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"missing token"}`))
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/vault/company-keys":
			_, _ = w.Write([]byte(`{"on":true,"admin":true,"items":[{"name":"ORG_DEMO_KEY","access":"organization","audience_label":"Everyone"}],"available_teams":[{"id":"cteam_1","name":"Engineering"}],"available_users":[{"id":"u1","name":"Alice","email":"alice@example.com"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/secrets/encrypt":
			_, _ = w.Write([]byte(`{"encrypted":"enc-blob"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/vault/company-keys/QA_REMOTE_KEY":
			_, _ = w.Write([]byte(`{"saved":"QA_REMOTE_KEY"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/admin/company-apps":
			_, _ = w.Write([]byte(`{"apps":[{"name":"Notion","access":"organization","audience_label":"Everyone"}],"catalog":[{"name":"Linear"}],"available_keys":["ORG_DEMO_KEY"]}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/admin/company-apps/Sentry":
			_ = json.NewDecoder(r.Body).Decode(&lastPutCompanyApp)
			_, _ = w.Write([]byte(`{"added":"Sentry"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/admin/company-apps/Sentry":
			_, _ = w.Write([]byte(`{"removed":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/vault/company-mcps/access":
			_, _ = w.Write([]byte(`{"admin":true,"items":[{"connector_id":"c-1","name":"Sentry","access":"organization"}]}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/vault/company-mcps/c-1/access":
			_, _ = w.Write([]byte(`{"connector_id":"c-1","access":"scoped","linked_key":"ORG_DEMO_KEY"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/admin/mcp-apps":
			_, _ = w.Write([]byte(`{"apps":[{"key":"google","label":"Google","configured":true}],"redirect_uri":"https://org.example.com/api/oauth/callback"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/admin/mcp-apps/slack":
			_ = json.NewDecoder(r.Body).Decode(&lastPutSignInApp)
			_, _ = w.Write([]byte(`{"saved":"slack","client_id":"cid-123"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/admin/mcp-apps/slack":
			_, _ = w.Write([]byte(`{"removed":"slack"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/admin/company-apps/ForbiddenApp":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"Admin access required on company server"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer remote.Close()

	const owner = "default"
	if err := writeDesktopConnections(owner, []desktopConnection{
		{ID: "conn-org", Name: "Org Server", Server: remote.URL, Token: "org-tok"},
		{ID: "conn-ssh", Name: "Dev Box", Server: "ssh://dev@example.com", Kind: desktopConnectionKindSSH, SSH: &desktopSSHConfig{Target: "dev@example.com"}},
	}); err != nil {
		t.Fatal(err)
	}

	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: owner, Username: owner})

	// 1. In-chat company_secrets proxies cleanly even with an SSH connection present.
	_, execs, _ := createCompanySecretsTools(owner, "")
	execFn, ok := execs[externalCompanySecretsTool].(func(context.Context, map[string]interface{}) (string, error))
	if !ok {
		t.Fatalf("missing %s executor", externalCompanySecretsTool)
	}
	listOut, err := execFn(ctx, map[string]any{"action": "list"})
	if err != nil || !strings.Contains(listOut, "ORG_DEMO_KEY") {
		t.Fatalf("company_secrets list = %q err=%v", listOut, err)
	}
	setOut, err := execFn(ctx, map[string]any{"action": "set", "name": "QA_REMOTE_KEY", "value": "do-not-leak-val", "access": "organization"})
	if err != nil || !strings.Contains(setOut, "QA_REMOTE_KEY") || strings.Contains(setOut, "do-not-leak-val") {
		t.Fatalf("company_secrets set = %q err=%v", setOut, err)
	}

	// 2. capLayerConnectionAccess proxies Org MCP / Sign-in app operations to the company server.
	api := &StreamingAPI{}
	appsOut, err := api.capLayerConnectionAccess(ctx, owner, "company_apps", json.RawMessage(`{}`))
	if err != nil || !strings.Contains(appsOut, "ORG_DEMO_KEY") || !strings.Contains(appsOut, "Notion") {
		t.Fatalf("company_apps = %q err=%v", appsOut, err)
	}
	putOut, err := api.capLayerConnectionAccess(ctx, owner, "configure_company_app", json.RawMessage(`{"name":"Sentry","url":"https://mcp.sentry.example.com/mcp","linked_key":"ORG_DEMO_KEY","access":"scoped","allowed_teams":["Engineering"]}`))
	if err != nil || !strings.Contains(putOut, "Org Server") || !strings.Contains(putOut, "Sentry") {
		t.Fatalf("configure_company_app put = %q err=%v", putOut, err)
	}
	if lastPutCompanyApp["linked_key"] != "ORG_DEMO_KEY" || lastPutCompanyApp["url"] != "https://mcp.sentry.example.com/mcp" {
		t.Fatalf("forwarded company app payload = %+v", lastPutCompanyApp)
	}
	delOut, err := api.capLayerConnectionAccess(ctx, owner, "configure_company_app", json.RawMessage(`{"name":"Sentry","remove":true}`))
	if err != nil || !strings.Contains(delOut, "Removed Sentry") || !strings.Contains(delOut, "Org Server") {
		t.Fatalf("configure_company_app delete = %q err=%v", delOut, err)
	}
	if _, err := api.capLayerConnectionAccess(ctx, owner, "configure_company_app", json.RawMessage(`{"name":"ForbiddenApp"}`)); err == nil || !strings.Contains(err.Error(), "Admin access required") {
		t.Fatalf("expected remote 403 error, got %v", err)
	}

	mcpAccessOut, err := api.capLayerConnectionAccess(ctx, owner, "list_mcp_access", json.RawMessage(`{}`))
	if err != nil || !strings.Contains(mcpAccessOut, "c-1") {
		t.Fatalf("list_mcp_access = %q err=%v", mcpAccessOut, err)
	}
	setAccessOut, err := api.capLayerConnectionAccess(ctx, owner, "set_mcp_access", json.RawMessage(`{"connector_id":"c-1","access":"scoped","linked_key":"ORG_DEMO_KEY"}`))
	if err != nil || !strings.Contains(setAccessOut, "ORG_DEMO_KEY") {
		t.Fatalf("set_mcp_access = %q err=%v", setAccessOut, err)
	}

	signInListOut, err := api.capLayerConnectionAccess(ctx, owner, "sign_in_apps", json.RawMessage(`{}`))
	if err != nil || !strings.Contains(signInListOut, "https://org.example.com/api/oauth/callback") {
		t.Fatalf("sign_in_apps = %q err=%v", signInListOut, err)
	}
	signInPutOut, err := api.capLayerConnectionAccess(ctx, owner, "configure_sign_in_app", json.RawMessage(`{"key":"slack","client_id":"cid-123","client_secret":"super-secret-oauth"}`))
	if err != nil || !strings.Contains(signInPutOut, "Org Server") || strings.Contains(signInPutOut, "super-secret-oauth") {
		t.Fatalf("configure_sign_in_app put = %q err=%v", signInPutOut, err)
	}
	if lastPutSignInApp["client_id"] != "cid-123" {
		t.Fatalf("forwarded sign-in app payload = %+v", lastPutSignInApp)
	}
	signInDelOut, err := api.capLayerConnectionAccess(ctx, owner, "configure_sign_in_app", json.RawMessage(`{"key":"slack","remove":true}`))
	if err != nil || !strings.Contains(signInDelOut, "Org Server") {
		t.Fatalf("configure_sign_in_app delete = %q err=%v", signInDelOut, err)
	}

	// 3. Delegated shared-ask and webhook turns refuse mutating Organization MCP/App calls.
	delegatedCtx := context.WithValue(ctx, crewMacSharedAskKey{}, &crewMacSharedAsk{Sender: "teammate"})
	if _, err := api.capLayerConnectionAccess(delegatedCtx, owner, "configure_company_app", json.RawMessage(`{"name":"Notion"}`)); err == nil {
		t.Fatal("expected delegated shared-ask configure_company_app to be refused")
	}
	webhookCtx := context.WithValue(ctx, directWebhookExecutionKey{}, true)
	if _, err := api.capLayerConnectionAccess(webhookCtx, owner, "set_mcp_access", json.RawMessage(`{"connector_id":"c-1","access":"organization"}`)); err == nil {
		t.Fatal("expected webhook set_mcp_access to be refused")
	}

	// 4. HTTP GET /api/admin/mcp-apps also proxies to the company server in local mode.
	rec := personalRoute(api, (*StreamingAPI).handleListMCPApps, http.MethodGet, "/api/admin/mcp-apps", "", owner, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "https://org.example.com/api/oauth/callback") {
		t.Fatalf("handleListMCPApps = %d %s", rec.Code, rec.Body.String())
	}

	if len(hits) < 10 {
		t.Fatalf("expected proxied remote hits, got %v", hits)
	}
}
