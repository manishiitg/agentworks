package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
)

func callProviderAccountsTool(api *StreamingAPI, claims *UserClaims, args map[string]any) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(context.WithValue(context.Background(), UserContextKey, claims))
	w := httptest.NewRecorder()
	api.externalProviderAccountsCall(w, req, args)
	return w
}

func TestProviderAccountsToolListModels(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "pi-cli")
	t.Setenv("AGENTWORKS_BYOK_ALLOW_PRIVATE_ENDPOINTS", "1")

	catalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[
			{"id":"vendor/alpha-agent:free","name":"Alpha Agent (free)","context_length":262144,"pricing":{"prompt":"0","completion":"0"},"supported_parameters":["tools"]},
			{"id":"vendor/beta-agent:free","name":"Beta Agent (free)","context_length":131072,"pricing":{"prompt":"0","completion":"0"},"supported_parameters":["tools"]},
			{"id":"vendor/chat-only:free","name":"Chat Only (free)","context_length":32000,"pricing":{"prompt":"0","completion":"0"},"supported_parameters":["temperature"]},
			{"id":"vendor/paid-coder","name":"Paid Coder","context_length":200000,"pricing":{"prompt":"0.000001","completion":"0.000003"},"supported_parameters":["tools"]}]}`))
	}))
	defer catalog.Close()

	savedURL := openRouterModelsAPIURL
	openRouterModelsAPIURL = catalog.URL
	defer func() { openRouterModelsAPIURL = savedURL }()
	byokCatalogCache.Lock()
	delete(byokCatalogCache.models, "openrouter")
	byokCatalogCache.Unlock()
	defer func() {
		byokCatalogCache.Lock()
		delete(byokCatalogCache.models, "openrouter")
		byokCatalogCache.Unlock()
	}()

	account := env.addAccount(t, "alice", map[string]any{
		"provider":            "pi-cli",
		"underlying_provider": "openrouter",
		"display_name":        "Alice OpenRouter",
		"credential":          "sk-or-v1-test-key",
	})

	alice := &UserClaims{UserID: "alice"}

	// Missing both account_id and service -> 400.
	if w := callProviderAccountsTool(env.api, alice, map[string]any{"action": "list_models"}); w.Code != http.StatusBadRequest {
		t.Fatalf("missing target: got %d %s, want 400", w.Code, w.Body.String())
	}

	// Public service lookup without account_id, with free_only + recommended_only + limit=1.
	w := callProviderAccountsTool(env.api, alice, map[string]any{
		"action":           "list_models",
		"service":          "openrouter",
		"free_only":        true,
		"recommended_only": true,
		"limit":            1,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("list_models by service: got %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Models       []byokModel `json:"models"`
		DefaultModel string      `json:"default_model"`
		Total        int         `json:"total"`
		Returned     int         `json:"returned"`
		Truncated    bool        `json:"truncated"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Total != 2 || resp.Returned != 1 || !resp.Truncated || len(resp.Models) != 1 {
		t.Fatalf("unexpected paging/filter result: %+v", resp)
	}
	if resp.Models[0].ModelID != "openrouter/vendor/alpha-agent:free" {
		t.Fatalf("first model = %q, want openrouter/vendor/alpha-agent:free", resp.Models[0].ModelID)
	}

	// Lookup by account_id with query filter and read-only token (crews:read).
	readOnlyAlice := &UserClaims{UserID: "alice", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}}}
	w = callProviderAccountsTool(env.api, readOnlyAlice, map[string]any{
		"action":     "list_models",
		"account_id": account.ID,
		"query":      "paid",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("list_models by account_id with crews:read: got %d %s", w.Code, w.Body.String())
	}
	resp = struct {
		Models       []byokModel `json:"models"`
		DefaultModel string      `json:"default_model"`
		Total        int         `json:"total"`
		Returned     int         `json:"returned"`
		Truncated    bool        `json:"truncated"`
	}{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Total != 1 || resp.Returned != 1 || resp.Truncated || resp.Models[0].ModelID != "openrouter/vendor/paid-coder" {
		t.Fatalf("query filter result = %+v", resp)
	}
}

func TestProviderAccountsToolTryModel(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "pi-cli")
	t.Setenv("AGENTWORKS_BYOK_ALLOW_PRIVATE_ENDPOINTS", "1")

	const secretKey = "sk-or-v1-super-secret-probe-key"
	hits := 0
	var gotAuth string
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"tool_calls":[{"function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]}}]}`))
	}))
	defer probe.Close()

	savedService := byokServices["openrouter"]
	patched := savedService
	patched.ChatURL = probe.URL
	byokServices["openrouter"] = patched
	defer func() { byokServices["openrouter"] = savedService }()

	account := env.addAccount(t, "alice", map[string]any{
		"provider":            "pi-cli",
		"underlying_provider": "openrouter",
		"display_name":        "Alice OpenRouter",
		"credential":          secretKey,
		"sharing":             map[string]any{"mode": "shared", "users": []string{"bob"}},
	})

	alice := &UserClaims{UserID: "alice"}

	// Missing account_id -> 400.
	if w := callProviderAccountsTool(env.api, alice, map[string]any{"action": "try_model", "model": "openrouter/vendor/agent:free"}); w.Code != http.StatusBadRequest {
		t.Fatalf("missing account_id: got %d %s, want 400", w.Code, w.Body.String())
	}

	// Missing model -> 400.
	if w := callProviderAccountsTool(env.api, alice, map[string]any{"action": "try_model", "account_id": account.ID}); w.Code != http.StatusBadRequest {
		t.Fatalf("missing model: got %d %s, want 400", w.Code, w.Body.String())
	}

	// Read-only token -> 403, must not call upstream.
	readOnlyAlice := &UserClaims{UserID: "alice", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}}}
	if w := callProviderAccountsTool(env.api, readOnlyAlice, map[string]any{"action": "try_model", "account_id": account.ID, "model": "openrouter/vendor/agent:free"}); w.Code != http.StatusForbidden {
		t.Fatalf("crews:read try_model: got %d %s, want 403", w.Code, w.Body.String())
	}

	// Non-owner (even though account is shared with bob) -> 403, must not call upstream.
	bob := &UserClaims{UserID: "bob"}
	if w := callProviderAccountsTool(env.api, bob, map[string]any{"action": "try_model", "account_id": account.ID, "model": "openrouter/vendor/agent:free"}); w.Code != http.StatusForbidden {
		t.Fatalf("non-owner try_model: got %d %s, want 403", w.Code, w.Body.String())
	}
	if hits != 0 {
		t.Fatalf("refused try_model calls hit upstream %d times", hits)
	}

	// Owner succeeds and never leaks the credential.
	w := callProviderAccountsTool(env.api, alice, map[string]any{
		"action":     "try_model",
		"account_id": account.ID,
		"model":      "openrouter/vendor/agent:free",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("owner try_model: got %d %s", w.Code, w.Body.String())
	}
	if hits != 1 || gotAuth != "Bearer "+secretKey {
		t.Fatalf("upstream probe hits=%d auth=%q", hits, gotAuth)
	}
	if strings.Contains(w.Body.String(), secretKey) {
		t.Fatalf("try_model response leaked credential")
	}
	var check byokCheck
	if err := json.Unmarshal(w.Body.Bytes(), &check); err != nil {
		t.Fatalf("decode check: %v", err)
	}
	if check.State != "ok" {
		t.Fatalf("check state = %+v, want ok", check)
	}
}

// Protects admin/owner access rules, secret non-leakage, and stored Claude Code
// company key wiring for ai_accounts action=set_key (#6352).
func TestProviderAccountsToolSetKey(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "claude-code,codex-cli,pi-cli")
	t.Setenv("ANTHROPIC_API_KEY", "")
	invalidateProviderKeysCache()
	t.Cleanup(invalidateProviderKeysCache)

	const companyKey = "sk-ant-usr-example-company-key-0001"
	const personalOldKey = "sk-or-v1-old-personal-key"
	const personalNewKey = "sk-or-v1-new-personal-key"

	admin := &UserClaims{UserID: "admin"}
	alice := &UserClaims{UserID: "alice"}
	bob := &UserClaims{UserID: "bob"}

	// Non-admin cannot set a company account key -> 403.
	if w := callProviderAccountsTool(env.api, alice, map[string]any{
		"action":     "set_key",
		"account_id": "global:claude-code",
		"key":        companyKey,
	}); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin company set_key: got %d %s, want 403", w.Code, w.Body.String())
	}

	// Read-only token cannot set a key -> 403.
	readOnlyAdmin := &UserClaims{UserID: "admin", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}}}
	if w := callProviderAccountsTool(env.api, readOnlyAdmin, map[string]any{
		"action":     "set_key",
		"account_id": "global:claude-code",
		"key":        companyKey,
	}); w.Code != http.StatusForbidden {
		t.Fatalf("crews:read set_key: got %d %s, want 403", w.Code, w.Body.String())
	}

	// Admin sets global:claude-code key -> 200, never echoes key, wired into stored keys + billing + source + proxy key.
	w := callProviderAccountsTool(env.api, admin, map[string]any{
		"action":     "set_key",
		"account_id": "global:claude-code",
		"key":        companyKey,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("admin company set_key: got %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), companyKey) {
		t.Fatalf("set_key response leaked company key")
	}

	stored, err := LoadProviderKeys(context.Background())
	if err != nil || stored == nil || stored.ClaudeCode != companyKey {
		t.Fatalf("LoadProviderKeys ClaudeCode = %q (err=%v), want %q", stored.ClaudeCode, err, companyKey)
	}
	llmKeys := LoadProviderKeysAsLLMKeys(context.Background())
	if llmKeys == nil || llmKeys.ClaudeCodeOAuthToken == nil || *llmKeys.ClaudeCodeOAuthToken != companyKey {
		t.Fatalf("LoadProviderKeysAsLLMKeys ClaudeCodeOAuthToken = %#v, want company key", llmKeys)
	}
	if got := serverAccountKey(context.Background(), "claude-code"); got != companyKey {
		t.Fatalf("serverAccountKey(claude-code) = %q, want company key", got)
	}
	if kind, _ := serverAccountSource("claude-code", stored); kind != "admin" {
		t.Fatalf("serverAccountSource(claude-code) kind = %q, want admin", kind)
	}
	if billing := serverAccountBilling("claude-code", stored); billing != billingAPIKey {
		t.Fatalf("serverAccountBilling(claude-code) = %q, want %q", billing, billingAPIKey)
	}

	// Personal account: owner can replace credential; non-owner is refused even when shared.
	account := env.addAccount(t, "alice", map[string]any{
		"provider":            "pi-cli",
		"underlying_provider": "openrouter",
		"display_name":        "Alice OpenRouter",
		"credential":          personalOldKey,
		"sharing":             map[string]any{"mode": "shared", "users": []string{"bob"}},
	})
	if w := callProviderAccountsTool(env.api, bob, map[string]any{
		"action":     "set_key",
		"account_id": account.ID,
		"key":        personalNewKey,
	}); w.Code != http.StatusNotFound {
		t.Fatalf("non-owner personal set_key: got %d %s, want 404", w.Code, w.Body.String())
	}
	w = callProviderAccountsTool(env.api, alice, map[string]any{
		"action":     "set_key",
		"account_id": account.ID,
		"key":        personalNewKey,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("owner personal set_key: got %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), personalNewKey) {
		t.Fatalf("set_key response leaked personal key")
	}
	records, err := loadProviderConnections(context.Background())
	if err != nil {
		t.Fatalf("loadProviderConnections: %v", err)
	}
	found := false
	for _, rec := range records {
		if rec.ID == account.ID {
			found = true
			if rec.Credential != personalNewKey {
				t.Fatalf("personal account credential was not updated")
			}
		}
	}
	if !found {
		t.Fatalf("personal account %s not found after set_key", account.ID)
	}
}
