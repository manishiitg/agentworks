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
