package server

import (
	"context"
	"encoding/json"
	"net/http"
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

	// 4. Pi Chat Completions reasoning_effort must be clamped.
	out, _, changed = withProxyMaxEffort([]byte(`{"model":"gpt-6-luna","reasoning_effort":"high"}`), "pi-cli", "low")
	if !changed || !strings.Contains(string(out), `"reasoning_effort":"low"`) {
		t.Fatalf("pi-cli clamp: got (%s, changed=%v)", string(out), changed)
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
