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
)

func TestResolveAccountAccentColors(t *testing.T) {
	resetLoggedAccountDefaultColorsForTest()
	t.Cleanup(resetLoggedAccountDefaultColorsForTest)

	var logBuf bytes.Buffer
	oldOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(oldOut) })

	configuredTrue := true
	configuredFalse := false

	// 1. Single account for a provider (even alongside an unconfigured server placeholder) gets no default colour.
	single := resolveAccountAccentColors("alice", []accountAccentColorInput{
		{ID: "global:claude-code", Provider: "claude-code", Relation: "server", Configured: &configuredFalse},
		{ID: "acc-1", Provider: "claude-code", Relation: "own"},
		{ID: "global:codex-cli", Provider: "codex-cli", Relation: "server", Configured: &configuredTrue},
	})
	if single["acc-1"].Color != "" || single["acc-1"].Default {
		t.Fatalf("single user account = %+v, want empty color", single["acc-1"])
	}
	if single["global:codex-cli"].Color != "" || single["global:codex-cli"].Default {
		t.Fatalf("single server account = %+v, want empty color", single["global:codex-cli"])
	}
	if strings.Contains(logBuf.String(), "default_assigned") {
		t.Fatalf("single accounts should not log default_assigned, got: %s", logBuf.String())
	}

	// 2. Single account with a user-picked colour always keeps the picked colour.
	singlePicked := resolveAccountAccentColors("alice", []accountAccentColorInput{
		{ID: "global:codex-cli", Provider: "codex-cli", Relation: "server", Configured: &configuredTrue, AccentColor: "#2563EB"},
	})
	if singlePicked["global:codex-cli"].Color != "#2563eb" || singlePicked["global:codex-cli"].Default {
		t.Fatalf("picked single account = %+v, want #2563eb default=false", singlePicked["global:codex-cli"])
	}

	// 3. 2+ accounts for the same provider get distinct deterministic default colours automatically.
	multi := resolveAccountAccentColors("alice", []accountAccentColorInput{
		{ID: "acc-b", Provider: "claude-code", Relation: "own", ViaConnection: "srv-company"},
		{ID: "global:claude-code", Provider: "claude-code", Relation: "server", Configured: &configuredTrue},
		{ID: "acc-a", Provider: "claude-code", Relation: "own"},
		// Unrelated single codex account stays colourless.
		{ID: "global:codex-cli", Provider: "codex-cli", Relation: "server", Configured: &configuredTrue},
	})
	if multi["global:claude-code"].Color != defaultAccountAccentPalette[0] || !multi["global:claude-code"].Default {
		t.Fatalf("global:claude-code = %+v, want %s default=true", multi["global:claude-code"], defaultAccountAccentPalette[0])
	}
	if multi["acc-a"].Color != defaultAccountAccentPalette[1] || !multi["acc-a"].Default {
		t.Fatalf("acc-a = %+v, want %s default=true", multi["acc-a"], defaultAccountAccentPalette[1])
	}
	if multi["acc-b"].Color != defaultAccountAccentPalette[2] || !multi["acc-b"].Default {
		t.Fatalf("acc-b = %+v, want %s default=true", multi["acc-b"], defaultAccountAccentPalette[2])
	}
	if multi["global:codex-cli"].Color != "" {
		t.Fatalf("single codex = %+v, want empty", multi["global:codex-cli"])
	}
	logsAfterFirst := logBuf.String()
	if !strings.Contains(logsAfterFirst, "[ACCOUNT_COLOR] event=default_assigned person=alice provider=claude-code account=global:claude-code color=#2f5d46 provider_accounts=3") {
		t.Fatalf("missing default_assigned log: %s", logsAfterFirst)
	}

	// Repeated poll with identical accounts must stay quiet (no duplicate log spam).
	logBuf.Reset()
	_ = resolveAccountAccentColors("alice", []accountAccentColorInput{
		{ID: "acc-b", Provider: "claude-code", Relation: "own", ViaConnection: "srv-company"},
		{ID: "global:claude-code", Provider: "claude-code", Relation: "server", Configured: &configuredTrue},
		{ID: "acc-a", Provider: "claude-code", Relation: "own"},
	})
	if logBuf.Len() != 0 {
		t.Fatalf("repeated poll should stay quiet, got: %s", logBuf.String())
	}

	// 4. A picked colour always wins, and unpicked siblings skip it so all remain distinct.
	logBuf.Reset()
	pickedWins := resolveAccountAccentColors("alice", []accountAccentColorInput{
		{ID: "global:claude-code", Provider: "claude-code", Relation: "server", Configured: &configuredTrue},
		{ID: "acc-a", Provider: "claude-code", Relation: "own", AccentColor: "#2f5d46"},
	})
	if pickedWins["acc-a"].Color != "#2f5d46" || pickedWins["acc-a"].Default {
		t.Fatalf("picked acc-a = %+v, want #2f5d46 default=false", pickedWins["acc-a"])
	}
	if pickedWins["global:claude-code"].Color != "#7c5cd6" || !pickedWins["global:claude-code"].Default {
		t.Fatalf("unpicked sibling = %+v, want #7c5cd6 default=true (skipping picked #2f5d46)", pickedWins["global:claude-code"])
	}

	// 5. Dropping back to 1 account clears the default and logs default_cleared.
	logBuf.Reset()
	backToSingle := resolveAccountAccentColors("alice", []accountAccentColorInput{
		{ID: "global:claude-code", Provider: "claude-code", Relation: "server", Configured: &configuredTrue},
	})
	if backToSingle["global:claude-code"].Color != "" || backToSingle["global:claude-code"].Default {
		t.Fatalf("backToSingle = %+v, want empty", backToSingle["global:claude-code"])
	}
	if !strings.Contains(logBuf.String(), "[ACCOUNT_COLOR] event=default_cleared person=alice provider=claude-code account=global:claude-code provider_accounts=1 reason=single_account") {
		t.Fatalf("missing default_cleared log: %s", logBuf.String())
	}
}

func TestProviderConnectionsAndLimitsAgreeOnDefaultAccentColors(t *testing.T) {
	_ = newProviderAccountsEnv(t, "")
	resetLoggedAccountDefaultColorsForTest()
	t.Cleanup(resetLoggedAccountDefaultColorsForTest)
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "codex-cli,claude-code")
	t.Setenv("CODEX_API_KEY", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")

	api := &StreamingAPI{}
	ctx := context.Background()

	// Create two codex-cli accounts and one claude-code account (none with picked colours).
	addAccount := func(provider, name, cred, color string) ProviderConnection {
		body := map[string]any{"provider": provider, "display_name": name, "credential": cred}
		if color != "" {
			body["accent_color"] = color
		}
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/provider-connections", bytes.NewReader(raw))
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: "u1", Username: "u1"}))
		rec := httptest.NewRecorder()
		api.handleProviderConnections(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %s %s failed: %d %s", provider, name, rec.Code, rec.Body.String())
		}
		var created ProviderConnection
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
			t.Fatalf("decode created: %v", err)
		}
		return created
	}

	codexA := addAccount("codex-cli", "Codex A", "sk-codex-a", "")
	codexB := addAccount("codex-cli", "Codex B", "sk-codex-b", "")
	claudeOnly := addAccount("claude-code", "Claude Only", "sk-ant-oat01-only", "")

	views, err := api.listProviderAccountViews(ctx, "u1", true, providerAccountScope{Principal: "u1"})
	if err != nil {
		t.Fatalf("listProviderAccountViews: %v", err)
	}
	byID := map[string]providerAccountView{}
	for _, v := range views {
		byID[v.ID] = v
	}

	// Single claude-code account must get NO colour and NO dot.
	if byID[claudeOnly.ID].AccentColor != "" || byID[claudeOnly.ID].AccentColorDefault {
		t.Fatalf("single claude-code account = %+v, want no accent color", byID[claudeOnly.ID])
	}
	// Two codex-cli accounts must get distinct server-assigned default colours.
	if byID[codexA.ID].AccentColor == "" || byID[codexB.ID].AccentColor == "" {
		t.Fatalf("expected default colors on both codex accounts: A=%+v B=%+v", byID[codexA.ID], byID[codexB.ID])
	}
	if byID[codexA.ID].AccentColor == byID[codexB.ID].AccentColor {
		t.Fatalf("expected distinct default colors on codex accounts, both got %s", byID[codexA.ID].AccentColor)
	}
	if !byID[codexA.ID].AccentColorDefault || !byID[codexB.ID].AccentColorDefault {
		t.Fatalf("expected AccentColorDefault=true on both codex accounts")
	}

	// /api/provider-accounts/limits must report the exact same server-decided colours.
	limReq := httptest.NewRequest(http.MethodGet, "/api/provider-accounts/limits", nil)
	limReq = limReq.WithContext(context.WithValue(limReq.Context(), UserContextKey, &UserClaims{UserID: "u1", Username: "u1"}))
	limRec := httptest.NewRecorder()
	api.handleAccountLimits(limRec, limReq)
	if limRec.Code != http.StatusOK {
		t.Fatalf("/api/provider-accounts/limits status=%d body=%s", limRec.Code, limRec.Body.String())
	}
	var limPayload struct {
		Accounts []accountLimitsView `json:"accounts"`
	}
	if err := json.Unmarshal(limRec.Body.Bytes(), &limPayload); err != nil {
		t.Fatalf("decode limits: %v", err)
	}
	limByID := map[string]accountLimitsView{}
	for _, a := range limPayload.Accounts {
		limByID[a.AccountID] = a
	}
	if limByID[codexA.ID].AccentColor != byID[codexA.ID].AccentColor || limByID[codexB.ID].AccentColor != byID[codexB.ID].AccentColor {
		t.Fatalf("limits colors (%q, %q) != provider-connections colors (%q, %q)",
			limByID[codexA.ID].AccentColor, limByID[codexB.ID].AccentColor,
			byID[codexA.ID].AccentColor, byID[codexB.ID].AccentColor)
	}
	if limByID[claudeOnly.ID].AccentColor != "" {
		t.Fatalf("limits single claude account color = %q, want empty", limByID[claudeOnly.ID].AccentColor)
	}
}

// #8727: an admin polling /api/provider-connections and /api/provider-accounts/limits when other
// users have private accounts must get identical colours and zero default_assigned/default_cleared churn.
func TestAdminLimitsAndConnectionsDoNotChurnAccountColors(t *testing.T) {
	_ = newProviderAccountsEnv(t, "")
	resetLoggedAccountDefaultColorsForTest()
	t.Cleanup(resetLoggedAccountDefaultColorsForTest)
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "codex-cli")
	t.Setenv("CODEX_API_KEY", "sk-server-codex")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"admin-1","username":"admin-1","role":"admin","can_create":true},{"id":"member-1","username":"member-1","can_create":true}]}`)

	api := &StreamingAPI{}
	ctx := context.Background()

	// member-1 adds a private codex account; admin-1 only has global:codex-cli.
	raw, _ := json.Marshal(map[string]any{"provider": "codex-cli", "display_name": "Member Codex", "credential": "sk-member-codex"})
	createReq := httptest.NewRequest(http.MethodPost, "/api/provider-connections", bytes.NewReader(raw))
	createReq = createReq.WithContext(context.WithValue(createReq.Context(), UserContextKey, &UserClaims{UserID: "member-1", Username: "member-1"}))
	createRec := httptest.NewRecorder()
	api.handleProviderConnections(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create member account failed: %d %s", createRec.Code, createRec.Body.String())
	}

	var logBuf bytes.Buffer
	oldOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(oldOut) })

	for i := 0; i < 3; i++ {
		views, err := api.listProviderAccountViews(ctx, "admin-1", true, providerAccountScope{Principal: "admin-1"})
		if err != nil {
			t.Fatalf("listProviderAccountViews iter %d: %v", i, err)
		}
		limReq := httptest.NewRequest(http.MethodGet, "/api/provider-accounts/limits", nil)
		limReq = limReq.WithContext(context.WithValue(limReq.Context(), UserContextKey, &UserClaims{UserID: "admin-1", Username: "admin-1", Role: "admin"}))
		limRec := httptest.NewRecorder()
		api.handleAccountLimits(limRec, limReq)
		if limRec.Code != http.StatusOK {
			t.Fatalf("handleAccountLimits iter %d: %d %s", i, limRec.Code, limRec.Body.String())
		}
		var limPayload struct {
			Accounts []accountLimitsView `json:"accounts"`
		}
		if err := json.Unmarshal(limRec.Body.Bytes(), &limPayload); err != nil {
			t.Fatalf("decode limits iter %d: %v", i, err)
		}
		connGlobalColor := ""
		for _, v := range views {
			if v.ID == "global:codex-cli" {
				connGlobalColor = v.AccentColor
			}
		}
		limGlobalColor := ""
		for _, a := range limPayload.Accounts {
			if a.AccountID == "global:codex-cli" {
				limGlobalColor = a.AccentColor
			}
		}
		if connGlobalColor != "" || limGlobalColor != "" {
			t.Fatalf("iter %d: admin global:codex-cli should have no default color (other user's private account must not count), got conn=%q limits=%q", i, connGlobalColor, limGlobalColor)
		}
	}
	if strings.Contains(logBuf.String(), "[ACCOUNT_COLOR]") {
		t.Fatalf("alternating admin connections/limits polls should emit zero [ACCOUNT_COLOR] churn, got: %s", logBuf.String())
	}

	// Workspace-scoped and unscoped evaluations must not flap each other's logOnChange state.
	configuredTrue := true
	_ = resolveAccountAccentColorsForScope("admin-1", "", []accountAccentColorInput{
		{ID: "global:codex-cli", Provider: "codex-cli", Relation: "server", Configured: &configuredTrue},
	})
	_ = resolveAccountAccentColorsForScope("admin-1", "Crew/alpha", []accountAccentColorInput{
		{ID: "global:codex-cli", Provider: "codex-cli", Relation: "server", Configured: &configuredTrue},
		{ID: "shared-crew-codex", Provider: "codex-cli", Relation: "shared_with_crew"},
	})
	logBuf.Reset()
	for i := 0; i < 3; i++ {
		_ = resolveAccountAccentColorsForScope("admin-1", "", []accountAccentColorInput{
			{ID: "global:codex-cli", Provider: "codex-cli", Relation: "server", Configured: &configuredTrue},
		})
		_ = resolveAccountAccentColorsForScope("admin-1", "Crew/alpha", []accountAccentColorInput{
			{ID: "global:codex-cli", Provider: "codex-cli", Relation: "server", Configured: &configuredTrue},
			{ID: "shared-crew-codex", Provider: "codex-cli", Relation: "shared_with_crew"},
		})
	}
	if logBuf.Len() != 0 {
		t.Fatalf("alternating scoped and unscoped polls should not flap [ACCOUNT_COLOR], got: %s", logBuf.String())
	}
}
