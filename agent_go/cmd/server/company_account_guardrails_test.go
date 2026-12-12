package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStopSetupSessionsWhenAccountDeleted(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "claude-code")

	// Create a personal cli_login account.
	w := env.do(t, env.api.handleProviderConnections, http.MethodPost, "/api/provider-connections", "admin", map[string]any{
		"provider":     "claude-code",
		"display_name": "Accidental Duplicate",
		"auth_method":  "cli_login",
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create cli_login account: status=%d body=%s", w.Code, w.Body.String())
	}
	var created ProviderConnection
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created: %v", err)
	}

	// Register a mock running setup session bound to created.ID.
	stopped := false
	mgr := env.api.providerSetupManager()
	sess := &providerSetupSession{
		id:        "provider-setup-orphan-1",
		bindingID: created.ID,
		ownerID:   "admin",
		provider:  "claude-code",
		action:    "authenticate",
		status:    "running",
		cancel:    func() { stopped = true },
	}
	mgr.mu.Lock()
	mgr.sessions[sess.id] = sess
	mgr.mu.Unlock()

	// Deleting the account must cancel and remove the bound setup session immediately.
	del := env.do(t, env.api.handleProviderConnection, http.MethodDelete, "/api/provider-connections/"+created.ID, "admin", nil, map[string]string{"connectionID": created.ID})
	if del.Code != http.StatusNoContent {
		t.Fatalf("delete account: status=%d body=%s", del.Code, del.Body.String())
	}
	if !stopped {
		t.Fatal("deleting account did not cancel active setup session")
	}
	if _, stillExists := mgr.get(sess.id); stillExists {
		t.Fatal("setup session still present in manager after account delete")
	}
}

func TestServerAccountDisplayNameAndDuplicateIdentityDetection(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "claude-code")

	// Admin sets custom display_name + max_effort on global:claude-code without creating a second account.
	w := env.do(t, env.api.handleProviderConnection, http.MethodPatch, "/api/provider-connections/global:claude-code", "admin", map[string]any{
		"display_name": "Engineering Claude",
		"max_effort":   "medium",
	}, map[string]string{"connectionID": "global:claude-code"})
	if w.Code != http.StatusNoContent {
		t.Fatalf("patch global:claude-code: status=%d body=%s", w.Code, w.Body.String())
	}

	views, err := env.api.listProviderAccountViews(context.Background(), "admin", true, providerAccountScope{Principal: "admin"})
	if err != nil {
		t.Fatalf("listProviderAccountViews: %v", err)
	}
	var found *providerAccountView
	for i := range views {
		if views[i].ID == "global:claude-code" {
			found = &views[i]
			break
		}
	}
	if found == nil || found.DisplayName != "Engineering Claude" || found.MaxEffort != "medium" {
		t.Fatalf("global:claude-code view = %+v, want DisplayName='Engineering Claude' MaxEffort='medium'", found)
	}

	// Duplicate email identity detection marks secondary accounts sharing the same email.
	configuredTrue := true
	dupViews := []providerAccountView{
		{ProviderConnection: ProviderConnection{ID: "global:claude-code", Provider: "claude-code", DisplayName: "Engineering Claude"}, Configured: &configuredTrue, Identity: "alex@example.com"},
		{ProviderConnection: ProviderConnection{ID: "acc-2", Provider: "claude-code", DisplayName: "Alex's Claude"}, Configured: &configuredTrue, Identity: "ALEX@example.com"},
		{ProviderConnection: ProviderConnection{ID: "acc-3", Provider: "claude-code", DisplayName: "Other Claude"}, Configured: &configuredTrue, Identity: "other@example.com"},
	}
	fillProviderAccountDuplicateIdentities(dupViews)
	if dupViews[0].DuplicateOf != "" {
		t.Fatalf("primary account should not be marked duplicate: %+v", dupViews[0])
	}
	if dupViews[1].DuplicateOf != "Engineering Claude" {
		t.Fatalf("duplicate account DuplicateOf = %q, want 'Engineering Claude'", dupViews[1].DuplicateOf)
	}
	if dupViews[2].DuplicateOf != "" {
		t.Fatalf("distinct email account should not be marked duplicate: %+v", dupViews[2])
	}
}

func TestWithProxyMaxEffortClaudeAndPiEnforcement(t *testing.T) {
	// 1. Claude request omitting output_config must still be clamped to medium (cannot default to high).
	out, _, changed := withProxyMaxEffort([]byte(`{"model":"claude-opus-5","max_tokens":4096}`), "claude-code", "medium")
	if !changed || !strings.Contains(string(out), `"output_config":{"effort":"medium"}`) {
		t.Fatalf("claude missing output_config: got (%s, changed=%v)", string(out), changed)
	}

	// 2. Claude request with higher thinking.budget_tokens must clamp budget_tokens AND output_config.effort.
	out, _, changed = withProxyMaxEffort([]byte(`{"model":"claude-opus-5","output_config":{"effort":"max"},"thinking":{"type":"enabled","budget_tokens":50000}}`), "claude-code", "medium")
	if !changed || !strings.Contains(string(out), `"effort":"medium"`) || !strings.Contains(string(out), `"budget_tokens":10000`) {
		t.Fatalf("claude thinking+effort clamp: got (%s, changed=%v)", string(out), changed)
	}

	// 3. Claude request already at low effort with small thinking budget must not be modified.
	_, _, changed = withProxyMaxEffort([]byte(`{"model":"claude-sonnet-5","output_config":{"effort":"low"},"thinking":{"type":"enabled","budget_tokens":2000}}`), "claude-code", "medium")
	if changed {
		t.Fatal("claude low effort within medium cap should not be modified")
	}

	// 4. Pi Chat Completions reasoning_effort must be lowered when present, and never injected when absent.
	out, _, changed = withProxyMaxEffort([]byte(`{"model":"gpt-6-luna","reasoning_effort":"high"}`), "pi-cli", "low")
	if !changed || !strings.Contains(string(out), `"reasoning_effort":"low"`) {
		t.Fatalf("pi-cli clamp: got (%s, changed=%v)", string(out), changed)
	}
	if _, _, changed = withProxyMaxEffort([]byte(`{"model":"gpt-6-luna","messages":[]}`), "pi-cli", "medium"); changed {
		t.Fatal("pi-cli request without reasoning_effort must not have reasoning_effort injected")
	}

	// 4b. Claude background/small models (e.g. Haiku) must never have output_config.effort added when omitted.
	if _, _, changed = withProxyMaxEffort([]byte(`{"model":"claude-haiku-4-5-20251001","max_tokens":512}`), "claude-code", "medium"); changed {
		t.Fatal("claude haiku request without output_config must not have output_config.effort added")
	}

	// 4c. Provider-specific cap translation avoids invalid upstream effort strings.
	out, _, changed = withProxyMaxEffort([]byte(`{"model":"claude-opus-5","output_config":{"effort":"high"}}`), "claude-code", "minimal")
	if !changed || !strings.Contains(string(out), `"effort":"low"`) {
		t.Fatalf("claude minimal cap must translate to low: got (%s, changed=%v)", string(out), changed)
	}
	out, _, changed = withProxyMaxEffort([]byte(`{"model":"claude-opus-5","output_config":{"effort":"persistent"}}`), "claude-code", "ultra")
	if !changed || !strings.Contains(string(out), `"effort":"max"`) {
		t.Fatalf("claude ultra cap must translate to max: got (%s, changed=%v)", string(out), changed)
	}
	out, _, changed = withProxyMaxEffort([]byte(`{"model":"gpt-5.4","reasoning":{"effort":"persistent"}}`), "codex-cli", "max")
	if !changed || !strings.Contains(string(out), `"effort":"xhigh"`) {
		t.Fatalf("codex gpt-5.4 max cap must translate to xhigh: got (%s, changed=%v)", string(out), changed)
	}
	out, _, changed = withProxyMaxEffort([]byte(`{"model":"gpt-5.2-thinking","reasoning":{"effort":"persistent"}}`), "codex-cli", "ultra")
	if !changed || !strings.Contains(string(out), `"effort":"high"`) {
		t.Fatalf("codex gpt-5.2-thinking ultra cap must translate to high: got (%s, changed=%v)", string(out), changed)
	}

	// 5. Generation path guard must skip Anthropic count_tokens so output_config is never injected there.
	if isProxyGenerationPath("v1/messages/count_tokens") || isProxyGenerationPath("messages/count_tokens") || isProxyGenerationPath("count_tokens") {
		t.Fatal("count_tokens must not be treated as a generation path")
	}
	if !isProxyGenerationPath("v1/messages") || !isProxyGenerationPath("v1/responses") || !isProxyGenerationPath("chat/completions") {
		t.Fatal("generation endpoints must be treated as generation paths")
	}

	// 6. Synced company account name uses custom server label when set, falling back to default.
	if got := serverAccountOnMacName("Acme", "claude-code", false, "Engineering Claude"); got != "Acme · Engineering Claude" {
		t.Fatalf("custom company label = %q, want 'Acme · Engineering Claude'", got)
	}
	if got := serverAccountOnMacName("Acme", "claude-code", false, adminManagedProviderAccountName); got != "Acme · Claude Code (company)" {
		t.Fatalf("default company label = %q, want 'Acme · Claude Code (company)'", got)
	}
}

func TestSyncCompanyAccountPreservesCustomLabelAndClearedColor(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "claude-code")

	oldBootstrapHost := desktopBootstrapHost
	desktopBootstrapHost = ""
	setLocalModelProxyHost("127.0.0.1:18080")
	t.Cleanup(func() {
		desktopBootstrapHost = oldBootstrapHost
		setLocalModelProxyHost("")
		forgetCompanySync("default")
	})
	forgetCompanySync("default")

	viewsUnreachable := false
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/provider-connections":
			if viewsUnreachable {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"connections": []map[string]any{
					{
						"provider":     "claude-code",
						"relation":     "server",
						"display_name": "Engineering Claude",
						"accent_color": "#3b82f6",
					},
				},
			})
		case "/api/model-proxy/claude-code/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-4-6"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer remote.Close()

	if err := writeDesktopConnections("default", []desktopConnection{{
		ID:     "srv-acme",
		Name:   "Acme",
		Server: remote.URL,
		Token:  "company-jwt",
		User:   UserInfo{ID: "u1", Username: "alex"},
	}}); err != nil {
		t.Fatalf("writeDesktopConnections: %v", err)
	}

	// Initial sync loads custom label and server colour.
	env.api.syncCompanyAccounts(context.Background(), "default")
	findSynced := func() *storedProviderConnection {
		records, err := loadProviderConnections(context.Background())
		if err != nil {
			t.Fatalf("loadProviderConnections: %v", err)
		}
		for i := range records {
			if records[i].ViaConnection == "srv-acme" && records[i].Provider == "claude-code" {
				return &records[i]
			}
		}
		t.Fatalf("synced claude-code record not found")
		return nil
	}
	synced := findSynced()
	if synced.DisplayName != "Acme · Engineering Claude" || synced.AccentColor != "#3b82f6" {
		t.Fatalf("initial sync = (name=%q color=%q), want ('Acme · Engineering Claude', '#3b82f6')", synced.DisplayName, synced.AccentColor)
	}

	// Clearing the colour locally via PATCH must persist AccentColorOverride so a later sync does not refill it.
	patch := env.do(t, env.api.handleProviderConnection, http.MethodPatch, "/api/provider-connections/"+synced.ID, "default", map[string]any{
		"accent_color": "",
	}, map[string]string{"connectionID": synced.ID})
	if patch.Code != http.StatusNoContent {
		t.Fatalf("clear synced colour PATCH: status=%d body=%s", patch.Code, patch.Body.String())
	}

	// Re-sync while server still sends #3b82f6: cleared colour must stick.
	env.api.syncCompanyAccounts(context.Background(), "default")
	synced = findSynced()
	if synced.AccentColor != "" || !synced.AccentColorOverride {
		t.Fatalf("after clear+resync: color=%q override=%v, want empty+true", synced.AccentColor, synced.AccentColorOverride)
	}

	// Re-sync while /api/provider-connections is briefly unreachable: custom label must NOT flip back to '(company)'.
	viewsUnreachable = true
	env.api.syncCompanyAccounts(context.Background(), "default")
	synced = findSynced()
	if synced.DisplayName != "Acme · Engineering Claude" {
		t.Fatalf("during transient views failure: DisplayName=%q, want 'Acme · Engineering Claude'", synced.DisplayName)
	}
}
