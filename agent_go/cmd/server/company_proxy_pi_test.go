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

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/picli"
)

func TestPiCompanyGatewayProxyOfferRefuseSyncAndForward(t *testing.T) {
	_ = newProviderAccountsEnv(t, "")
	templateDir := t.TempDir()
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "pi-cli")
	t.Setenv(picli.EnvPiAgentTemplateDir, templateDir)
	t.Setenv("ACME_API_KEY", "real-acme-secret-key")

	// Mock upstream company AI gateway verifying real key header injection (authHeader=false, api-key header).
	var upstreamModels []string
	var upstreamAuthHeader, upstreamAPIKeyHeader string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models/v1/chat/completions" {
			http.Error(w, "wrong path: "+r.URL.Path, http.StatusNotFound)
			return
		}
		upstreamAuthHeader = r.Header.Get("Authorization")
		upstreamAPIKeyHeader = r.Header.Get("api-key")
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		upstreamModels = append(upstreamModels, req.Model)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "chatcmpl-1",
			"model": req.Model,
			"choices": []map[string]any{{
				"index":   0,
				"message": map[string]any{"role": "assistant", "content": "ok"},
			}},
			"usage": map[string]any{
				"prompt_tokens":            120,
				"completion_tokens":        30,
				"prompt_tokens_details":    map[string]any{"cached_tokens": 50},
				"completion_tokens_details": map[string]any{"reasoning_tokens": 10},
			},
		})
	}))
	defer upstream.Close()

	modelsJSON := `{
  "providers": {
    "acme": {
      "baseUrl": "` + upstream.URL + `/models/v1",
      "api": "openai-completions",
      "apiKey": "$ACME_API_KEY",
      "headers": { "api-key": "$ACME_API_KEY" },
      "authHeader": false,
      "models": [
        { "id": "gpt-6-luna", "name": "Acme Luna", "baseUrl": "` + upstream.URL + `/models/v1", "input": ["text"], "reasoning": true },
        { "id": "gpt-6-mini", "name": "Acme Mini", "input": ["text"] }
      ]
    }
  }
}`
	settingsJSON := `{"modelThinkingLevels":{"acme/gpt-6-luna":"off"}}`
	if err := os.WriteFile(filepath.Join(templateDir, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(templateDir, "settings.json"), []byte(settingsJSON), 0o600); err != nil {
		t.Fatalf("write settings.json: %v", err)
	}

	// Restrict global:pi-cli to acme/gpt-6-luna only to test allowed_models filtering and substitution.
	if err := saveProviderAccountSettings(context.Background(), providerAccountSettings{
		AllowedModels: map[string][]string{"pi-cli": {"acme/gpt-6-luna"}},
	}); err != nil {
		t.Fatalf("saveProviderAccountSettings: %v", err)
	}

	ledger, err := costledger.NewSQLiteLedger(filepath.Join(t.TempDir(), "costs.sqlite"))
	if err != nil {
		t.Fatalf("NewSQLiteLedger: %v", err)
	}
	defer ledger.Close()
	api := &StreamingAPI{costLedger: ledger}

	withCaller := func(r *http.Request) *http.Request {
		return r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: "alice", Username: "alice"}))
	}

	// 1. Before lend-pi-cli is turned on, GET /v1/models must refuse with 404.
	refusedReq := withCaller(httptest.NewRequest(http.MethodGet, "/api/model-proxy/pi-cli/v1/models", nil))
	refusedReq = mux.SetURLVars(refusedReq, map[string]string{"provider": "pi-cli", "path": "models"})
	refusedRec := httptest.NewRecorder()
	api.handleCompanyModelProxy(refusedRec, refusedReq)
	if refusedRec.Code != http.StatusNotFound {
		t.Fatalf("un-lent pi-cli status = %d, want 404 (body=%s)", refusedRec.Code, refusedRec.Body.String())
	}

	// 2. Turn on lending (same lend-pi-cli switch as other company accounts).
	lf := lendFile("pi-cli")
	if err := os.MkdirAll(filepath.Dir(lf), 0o700); err != nil {
		t.Fatalf("mkdir lend dir: %v", err)
	}
	if err := os.WriteFile(lf, []byte("on\n"), 0o600); err != nil {
		t.Fatalf("write lend-pi-cli: %v", err)
	}

	// Stand up a mock company server backed by api's real handlers.
	router := mux.NewRouter()
	router.HandleFunc("/api/provider-connections", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"connections": []providerAccountView{{
				ProviderConnection: ProviderConnection{
					ID:            "global:pi-cli",
					Provider:      "pi-cli",
					DisplayName:   "Admin-managed account",
					AllowedModels: []string{"acme/gpt-6-luna"},
				},
				Relation: "server",
			}},
		})
	}).Methods(http.MethodGet)
	router.HandleFunc("/api/model-proxy/{provider}/v1/{path:.+}", func(w http.ResponseWriter, r *http.Request) {
		api.handleCompanyModelProxy(w, withCaller(r))
	}).Methods(http.MethodGet, http.MethodPost)
	router.HandleFunc("/api/model-proxy/{provider}/catalog", func(w http.ResponseWriter, r *http.Request) {
		api.handleCompanyModelCatalog(w, withCaller(r))
	}).Methods(http.MethodGet)

	companySrv := httptest.NewServer(router)
	defer companySrv.Close()

	// Verify /catalog never leaks real upstream URL or real API key.
	catResp, err := http.Get(companySrv.URL + "/api/model-proxy/pi-cli/catalog")
	if err != nil || catResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /catalog err=%v status=%v", err, catResp)
	}
	var cat piCompanyCatalogPayload
	if err := json.NewDecoder(catResp.Body).Decode(&cat); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	catResp.Body.Close()
	if strings.Contains(string(cat.ModelsJSON), upstream.URL) || strings.Contains(string(cat.ModelsJSON), "real-acme-secret-key") {
		t.Fatalf("catalog leaked upstream URL or secret key: %s", string(cat.ModelsJSON))
	}
	if len(cat.Models) != 1 || cat.Models[0] != "acme/gpt-6-luna" {
		t.Fatalf("catalog models = %v, want [acme/gpt-6-luna]", cat.Models)
	}

	// 3. Simulate a linked SSH machine syncing company accounts from companySrv.
	oldBootstrapHost := desktopBootstrapHost
	desktopBootstrapHost = ""
	t.Cleanup(func() {
		desktopBootstrapHost = oldBootstrapHost
		setLocalModelProxyHost("")
	})
	setLocalModelProxyHost("127.0.0.1:18123")
	forgetCompanySync("default")
	if err := writeDesktopConnections("default", []desktopConnection{{
		ID:     "srv-company-pi",
		Name:   "Company",
		Server: companySrv.URL,
		Token:  "company-tok",
	}}); err != nil {
		t.Fatalf("writeDesktopConnections: %v", err)
	}

	api.syncCompanyAccounts(context.Background(), "default")

	records, err := loadProviderConnections(context.Background())
	if err != nil {
		t.Fatalf("loadProviderConnections: %v", err)
	}
	var synced *storedProviderConnection
	for i := range records {
		if records[i].ViaConnection == "srv-company-pi" && records[i].Provider == "pi-cli" {
			synced = &records[i]
			break
		}
	}
	if synced == nil {
		t.Fatalf("expected synced pi-cli company account, got records=%+v", records)
	}
	if len(synced.AllowedModels) != 1 || synced.AllowedModels[0] != "acme/gpt-6-luna" {
		t.Fatalf("synced AllowedModels = %v, want [acme/gpt-6-luna]", synced.AllowedModels)
	}

	// 4. Verify runtime keys configure per-account PI_CLI_AGENT_TEMPLATE_DIR pointing at local loopback proxy.
	keys, err := providerConnectionRuntimeKeys(*synced)
	if err != nil {
		t.Fatalf("providerConnectionRuntimeKeys: %v", err)
	}
	if keys.PiProviderKeys["acme"] != synced.Credential {
		t.Fatalf("PiProviderKeys[acme] = %q, want placeholder credential", keys.PiProviderKeys["acme"])
	}
	acctTmplDir := keys.RuntimeEnvironment[picli.EnvPiAgentTemplateDir]
	if acctTmplDir == "" {
		t.Fatalf("expected PI_CLI_AGENT_TEMPLATE_DIR in RuntimeEnvironment")
	}
	loadedTmpl, err := picli.LoadPiAgentTemplateFromDir(acctTmplDir)
	if err != nil || loadedTmpl == nil {
		t.Fatalf("LoadPiAgentTemplateFromDir(%q) failed: %v", acctTmplDir, err)
	}
	wantProxyBase := "http://127.0.0.1:18123/api/desktop-model-proxy/" + synced.ID + "/v1"
	if !strings.Contains(string(loadedTmpl.ModelsJSON), wantProxyBase) {
		t.Fatalf("synced models.json missing local proxy baseUrl %q: %s", wantProxyBase, string(loadedTmpl.ModelsJSON))
	}
	if level, ok := loadedTmpl.PinnedThinkingLevel("acme", "gpt-6-luna"); !ok || level != "off" {
		t.Fatalf("synced settings.json thinking level = (%q, %v), want (off, true)", level, ok)
	}

	// 5. Proxy a Chat Completions turn from the machine's loopback proxy -> company server -> upstream gateway.
	// Send disallowed "gpt-6-mini" to verify substitution to allowed "gpt-6-luna" + usage accounting.
	proxyReq := httptest.NewRequest(http.MethodPost, "/api/desktop-model-proxy/"+synced.ID+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-6-mini","messages":[{"role":"user","content":"hi"}]}`))
	proxyReq.RemoteAddr = "127.0.0.1:54321"
	proxyReq.Header.Set("Authorization", "Bearer "+synced.Credential)
	proxyReq = mux.SetURLVars(proxyReq, map[string]string{"account": synced.ID, "path": "chat/completions"})
	proxyRec := httptest.NewRecorder()
	api.handleDesktopModelProxy(proxyRec, proxyReq)
	if proxyRec.Code != http.StatusOK {
		t.Fatalf("proxied chat/completions status = %d body=%s", proxyRec.Code, proxyRec.Body.String())
	}
	if upstreamAuthHeader != "" || upstreamAPIKeyHeader != "real-acme-secret-key" {
		t.Fatalf("upstream headers auth=%q api-key=%q, want empty auth and real api-key", upstreamAuthHeader, upstreamAPIKeyHeader)
	}
	if len(upstreamModels) != 1 || upstreamModels[0] != "gpt-6-luna" {
		t.Fatalf("upstream received models = %v, want substituted [gpt-6-luna]", upstreamModels)
	}

	// Unknown model not in template is refused with 400.
	badReq := httptest.NewRequest(http.MethodPost, "/api/desktop-model-proxy/"+synced.ID+"/v1/chat/completions", strings.NewReader(`{"model":"unknown-model"}`))
	badReq.RemoteAddr = "127.0.0.1:54321"
	badReq.Header.Set("Authorization", "Bearer "+synced.Credential)
	badReq = mux.SetURLVars(badReq, map[string]string{"account": synced.ID, "path": "chat/completions"})
	badRec := httptest.NewRecorder()
	api.handleDesktopModelProxy(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("unknown model status = %d, want 400 (body=%s)", badRec.Code, badRec.Body.String())
	}

	// Verify tokens were counted in the server's cost ledger under pi-cli / acme/gpt-6-luna.
	summary, err := ledger.Summarize("", "")
	if err != nil {
		t.Fatalf("ledger.Summarize: %v", err)
	}
	if summary.Total.PromptTokens != 120 || summary.Total.CompletionTokens != 30 || summary.Total.CacheReadTokens != 50 || summary.Total.ReasoningTokens != 10 {
		t.Fatalf("ledger totals = %+v, want prompt=120 completion=30 cached=50 reasoning=10", summary.Total)
	}
}
