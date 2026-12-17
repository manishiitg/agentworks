package server

import (
	"context"
	"encoding/json"
	"github.com/gorilla/mux"
	"github.com/manishiitg/mcpagent/llm"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProviderConnectionsLifecycleAndAuthorization(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AUTH_SECRET", "account-test-only-secret")
	t.Setenv("LLM_CONFIG_LOCKED", "")
	t.Setenv("ALLOW_PERSONAL_PROVIDER_CONNECTIONS", "")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "codex-cli,muse-cli")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"alice","username":"alice","can_create":true,"products":[]},{"id":"bob","username":"bob","can_create":true,"products":[]}]}`)
	mock := &mockWorkspaceAPI{files: map[string]string{}}
	ws := httptest.NewServer(mock)
	defer ws.Close()
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	api := &StreamingAPI{}
	create := func(user, name, key string) ProviderConnection {
		w := httptest.NewRecorder()
		api.handleProviderConnections(w, sharedSecretsRequest("POST", "/", user, map[string]string{"provider": "codex-cli", "display_name": name, "credential": key}))
		if w.Code != 201 {
			t.Fatalf("create status %d: %s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), key) {
			t.Fatal("credential exposed")
		}
		var result ProviderConnection
		if json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal("invalid metadata")
		}
		return result
	}
	a := create("alice", "Account A", "private-key-A")
	b := create("alice", "Account B", "private-key-B")
	if a.ID == b.ID {
		t.Fatal("duplicate account ID")
	}
	mock.mu.Lock()
	stored := mock.files[providerConnectionsPath]
	mock.mu.Unlock()
	if stored == "" || strings.Contains(stored, "private-key") {
		t.Fatal("registry was not encrypted")
	}
	keysA, err := api.connectionAPIKeys(context.Background(), providerAccountScope{Principal: "alice"}, "codex-cli", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	keysB, err := api.connectionAPIKeys(context.Background(), providerAccountScope{Principal: "alice"}, "codex-cli", b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if *keysA.CodexCLI != "private-key-A" || *keysB.CodexCLI != "private-key-B" {
		t.Fatal("wrong credential resolved")
	}
	if keysA.RuntimeEnvironment["HOME"] == keysB.RuntimeEnvironment["HOME"] {
		t.Fatal("accounts share a runtime home")
	}
	config, err := os.ReadFile(filepath.Join(keysB.RuntimeEnvironment["CODEX_HOME"], "config.toml"))
	if err != nil || !strings.Contains(string(config), `cli_auth_credentials_store = "file"`) {
		t.Fatal("Codex account does not use file credentials")
	}
	for _, attempt := range []struct{ user, provider, id string }{{"bob", "codex-cli", b.ID}, {"", "codex-cli", b.ID}, {"alice", "muse-cli", b.ID}, {"alice", "codex-cli", "missing"}, {"alice", "codex-cli", "global:muse-cli"}} {
		if _, err := api.connectionAPIKeys(context.Background(), providerAccountScope{Principal: attempt.user}, attempt.provider, attempt.id); err == nil {
			t.Fatalf("unauthorized binding accepted: %+v", attempt)
		}
	}
	w := httptest.NewRecorder()
	api.handleProviderConnections(w, sharedSecretsRequest("GET", "/", "bob", nil))
	if strings.Contains(w.Body.String(), a.ID) || strings.Contains(w.Body.String(), b.ID) {
		t.Fatal("another user's accounts exposed")
	}
	req := mux.SetURLVars(sharedSecretsRequest("DELETE", "/", "bob", nil), map[string]string{"connectionID": b.ID})
	w = httptest.NewRecorder()
	api.handleProviderConnection(w, req)
	if w.Code != 404 {
		t.Fatal("other user deleted account")
	}
	req = mux.SetURLVars(sharedSecretsRequest("PATCH", "/", "alice", map[string]string{"display_name": "Renamed B", "credential": "rotated-B"}), map[string]string{"connectionID": b.ID})
	w = httptest.NewRecorder()
	api.handleProviderConnection(w, req)
	if w.Code != 204 {
		t.Fatalf("rotate status %d", w.Code)
	}
	rotated, err := api.connectionAPIKeys(context.Background(), providerAccountScope{Principal: "alice"}, "codex-cli", b.ID)
	if err != nil || *rotated.CodexCLI != "rotated-B" || rotated.RuntimeEnvironment["HOME"] != keysB.RuntimeEnvironment["HOME"] {
		t.Fatal("rotation changed identity or failed to update credential")
	}
	req = mux.SetURLVars(sharedSecretsRequest("DELETE", "/", "alice", nil), map[string]string{"connectionID": b.ID})
	w = httptest.NewRecorder()
	api.handleProviderConnection(w, req)
	if w.Code != 204 {
		t.Fatalf("delete status %d", w.Code)
	}
	if _, err := api.connectionAPIKeys(context.Background(), providerAccountScope{Principal: "alice"}, "codex-cli", b.ID); err == nil {
		t.Fatal("deleted account fell back to global credentials")
	}
	t.Setenv("LLM_CONFIG_LOCKED", "codex-cli")
	if _, err := api.connectionAPIKeys(context.Background(), providerAccountScope{Principal: "alice"}, "codex-cli", a.ID); err == nil {
		t.Fatal("administrator lock bypassed")
	}
	t.Setenv("ALLOW_PERSONAL_PROVIDER_CONNECTIONS", "true")
	if _, err := api.connectionAPIKeys(context.Background(), providerAccountScope{Principal: "alice"}, "codex-cli", a.ID); err != nil {
		t.Fatal("explicit personal-account opt-in ignored")
	}
}

func TestProviderConnectionSetupEnvironmentIsAccountScoped(t *testing.T) {
	t.Setenv("CURSOR_AUTH_TOKEN", "global-cursor-token")
	t.Setenv("GEMINI_API_KEY", "global-gemini-key")
	t.Setenv("GOOGLE_API_KEY", "global-google-key")
	t.Setenv("CODEX_API_KEY", "global-codex-key")
	t.Setenv("META_API_KEY", "global-muse-key")
	serverEnv := strings.Join(providerConnectionSetupEnvironment("server-test", &llm.ProviderAPIKeys{}, true), "\n")
	for _, want := range []string{"CURSOR_AUTH_TOKEN=global-cursor-token", "GEMINI_API_KEY=global-gemini-key", "GOOGLE_API_KEY=global-google-key"} {
		if !strings.Contains(serverEnv, want) {
			t.Fatalf("server account lost credential %s", strings.Split(want, "=")[0])
		}
	}
	keys, err := connectionCredentialKeys(storedProviderConnection{ProviderConnection: ProviderConnection{Provider: "codex-cli", AuthMethod: "cli_login"}})
	if err != nil {
		t.Fatal(err)
	}
	keys.RuntimeEnvironment = map[string]string{"HOME": "/account-B/home", "CODEX_HOME": "/account-B/codex"}
	env := strings.Join(providerConnectionSetupEnvironment("test", keys), "\n")
	if strings.Contains(env, "global-codex-key") || strings.Contains(env, "global-muse-key") || strings.Contains(env, "global-cursor-token") || strings.Contains(env, "global-gemini-key") || strings.Contains(env, "global-google-key") || !strings.Contains(env, "CODEX_HOME=/account-B/codex") {
		t.Fatal("setup inherited a global identity or lost account paths")
	}
}

// A person who added their own account for a provider uses it by default in their Crew or Code;
// another person's account, another provider's, or one known not signed in is never picked.
func TestOwnDefaultProviderAccountID(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AUTH_SECRET", "account-test-only-secret")
	t.Setenv("LLM_CONFIG_LOCKED", "")
	t.Setenv("ALLOW_PERSONAL_PROVIDER_CONNECTIONS", "")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "codex-cli,muse-cli")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"alice","username":"alice","can_create":true,"products":[]},{"id":"bob","username":"bob","can_create":true,"products":[]}]}`)
	mock := &mockWorkspaceAPI{files: map[string]string{}}
	ws := httptest.NewServer(mock)
	defer ws.Close()
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	api := &StreamingAPI{}
	create := func(user, provider, name string) ProviderConnection {
		w := httptest.NewRecorder()
		api.handleProviderConnections(w, sharedSecretsRequest("POST", "/", user, map[string]string{"provider": provider, "display_name": name, "credential": "k-" + name}))
		if w.Code != 201 {
			t.Fatalf("create status %d: %s", w.Code, w.Body.String())
		}
		var result ProviderConnection
		_ = json.Unmarshal(w.Body.Bytes(), &result)
		return result
	}
	ctx := context.Background()
	if got := ownDefaultProviderAccountID(ctx, "alice", "codex-cli"); got != "" {
		t.Fatalf("no account yet, got %q", got)
	}
	bobs := create("bob", "codex-cli", "bob")
	create("alice", "muse-cli", "alice-muse")
	if got := ownDefaultProviderAccountID(ctx, "alice", "codex-cli"); got != "" {
		t.Fatalf("picked someone else's or another provider's account: %q", got)
	}
	mine := create("alice", "codex-cli", "alice-codex")
	if got := ownDefaultProviderAccountID(ctx, "alice", "codex-cli"); got != mine.ID {
		t.Fatalf("own account not picked: %q want %q", got, mine.ID)
	}
	if got := ownDefaultProviderAccountID(ctx, "bob", "codex-cli"); got != bobs.ID {
		t.Fatalf("bob gets his own: %q", got)
	}
	rememberProviderAccountStatus(mine.ID, providerAccountStatus{State: "signed_out"})
	if configured, ok := cachedProviderAccountConfigured(mine.ID); ok && configured != nil && !*configured {
		if got := ownDefaultProviderAccountID(ctx, "alice", "codex-cli"); got != "" {
			t.Fatalf("picked an account known not signed in: %q", got)
		}
	}
}

// #8711 / #6224: on a Mac with a synced company account (ViaConnection != ""),
// ownDefaultProviderAccountID must prefer the Mac's own login (global:<provider>)
// and personal local accounts over the synced company proxy, falling back to the
// synced account only when the Mac has no ready local login of its own.
func TestOwnDefaultProviderAccountPrefersLocalOverSyncedCompany(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AUTH_SECRET", "account-test-only-secret")
	t.Setenv("LLM_CONFIG_LOCKED", "")
	t.Setenv("ALLOW_PERSONAL_PROVIDER_CONNECTIONS", "")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "claude-code")
	t.Setenv("MULTI_USER_MODE", "false")
	mock := &mockWorkspaceAPI{files: map[string]string{}}
	ws := httptest.NewServer(mock)
	defer ws.Close()
	t.Setenv("WORKSPACE_API_URL", ws.URL)

	ctx := context.Background()
	now := time.Now().UTC()
	syncedCompany := storedProviderConnection{
		ProviderConnection: ProviderConnection{
			ID:            "synced-company-claude",
			Provider:      "claude-code",
			DisplayName:   "Company · Claude Code (company)",
			OwnerUserID:   "default",
			Scope:         "user",
			AuthMethod:    "api_key",
			ViaConnection: "srv-company",
			UpdatedAt:     now.Add(2 * time.Minute),
		},
		Credential: "sk-ant-oat01-agentworks-placeholder",
	}
	if err := saveProviderConnections(ctx, []storedProviderConnection{syncedCompany}); err != nil {
		t.Fatalf("save synced company account: %v", err)
	}

	prevReady := localServerAccountReadyForDefault
	t.Cleanup(func() { localServerAccountReadyForDefault = prevReady })

	// 1. Local Mac login (global:claude-code) is ready: must win over synced company account.
	localServerAccountReadyForDefault = func(_ context.Context, _ string) bool { return true }
	if got := ownDefaultProviderAccountID(ctx, "default", "claude-code"); got != "" {
		t.Fatalf("with ready local Mac login, got %q, want empty (global:claude-code)", got)
	}

	// 2. Local Mac login is not configured/paused: fall back to synced company account.
	localServerAccountReadyForDefault = func(_ context.Context, _ string) bool { return false }
	if got := ownDefaultProviderAccountID(ctx, "default", "claude-code"); got != syncedCompany.ID {
		t.Fatalf("without local Mac login, got %q, want synced company fallback %q", got, syncedCompany.ID)
	}

	// 3. Synced OwnOnServer account beats synced company account when falling back.
	syncedOwn := storedProviderConnection{
		ProviderConnection: ProviderConnection{
			ID:            "synced-own-claude",
			Provider:      "claude-code",
			DisplayName:   "Company · Claude Code (yours, Mac + online)",
			OwnerUserID:   "default",
			Scope:         "user",
			AuthMethod:    "api_key",
			ViaConnection: "srv-company",
			OwnOnServer:   true,
			UpdatedAt:     now.Add(1 * time.Minute),
		},
		Credential: "sk-ant-oat01-agentworks-own",
	}
	if err := saveProviderConnections(ctx, []storedProviderConnection{syncedCompany, syncedOwn}); err != nil {
		t.Fatalf("save synced accounts: %v", err)
	}
	if got := ownDefaultProviderAccountID(ctx, "default", "claude-code"); got != syncedOwn.ID {
		t.Fatalf("synced OwnOnServer should beat company fallback: got %q, want %q", got, syncedOwn.ID)
	}

	// 4. Personal local account (ViaConnection == "") beats synced accounts even if older.
	personalLocal := storedProviderConnection{
		ProviderConnection: ProviderConnection{
			ID:          "personal-local-claude",
			Provider:    "claude-code",
			DisplayName: "Personal Claude",
			OwnerUserID: "default",
			Scope:       "user",
			AuthMethod:  "cli_login",
			UpdatedAt:   now,
		},
	}
	if err := saveProviderConnections(ctx, []storedProviderConnection{syncedCompany, syncedOwn, personalLocal}); err != nil {
		t.Fatalf("save accounts with personal local: %v", err)
	}
	if got := ownDefaultProviderAccountID(ctx, "default", "claude-code"); got != personalLocal.ID {
		t.Fatalf("personal local account should beat newer synced accounts: got %q, want %q", got, personalLocal.ID)
	}
}

// #4271: normal GET /api/provider-connections returns cached accounts without
// blocking on remote company-account sync.
func TestProviderConnectionsGetDoesNotBlockOnCompanySync(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AUTH_SECRET", "account-test-only-secret")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "codex-cli")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"sync-user","username":"sync-user","can_create":true,"products":[]}]}`)
	mock := &mockWorkspaceAPI{files: map[string]string{}}
	ws := httptest.NewServer(mock)
	defer ws.Close()
	t.Setenv("WORKSPACE_API_URL", ws.URL)

	prevHost := desktopBootstrapHost
	desktopBootstrapHost = "http://127.0.0.1:1"
	t.Cleanup(func() { desktopBootstrapHost = prevHost })

	// Hold the per-owner sync mutex so a blocking syncCompanyAccounts call would stall.
	lockAny, _ := companySyncLocks.LoadOrStore("sync-user", &sync.Mutex{})
	mu := lockAny.(*sync.Mutex)
	mu.Lock()
	t.Cleanup(func() {
		// Prevent the background goroutine from hitting the network after unlock.
		companySync.Lock()
		companySync.at["sync-user"] = time.Now()
		companySync.Unlock()
		mu.Unlock()
	})

	api := &StreamingAPI{}
	start := time.Now()
	w := httptest.NewRecorder()
	api.handleProviderConnections(w, sharedSecretsRequest("GET", "/api/provider-connections", "sync-user", nil))
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("GET /api/provider-connections blocked on company sync for %v", elapsed)
	}
	if w.Code != 200 {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
}

// #4846: a paused account (user or server) is marked unusable in views and
// refused by admitProviderAccount until resumed; accent_color accepts #RRGGBB
// and rejects malformed values.
func TestProviderAccountPauseAndAccentColor(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AUTH_SECRET", "account-test-only-secret")
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "codex-cli")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"alice","username":"alice","role":"admin","can_create":true,"products":[]}]}`)
	mock := &mockWorkspaceAPI{files: map[string]string{}}
	ws := httptest.NewServer(mock)
	defer ws.Close()
	t.Setenv("WORKSPACE_API_URL", ws.URL)

	api := &StreamingAPI{}
	ctx := context.Background()
	create := httptest.NewRecorder()
	api.handleProviderConnections(create, sharedSecretsRequest("POST", "/api/provider-connections", "alice", map[string]any{
		"provider": "codex-cli", "display_name": "Work Codex", "credential": "sk-test-123", "accent_color": "#2F5D46",
	}))
	if create.Code != 201 {
		t.Fatalf("create status = %d body = %s", create.Code, create.Body.String())
	}
	var created ProviderConnection
	if err := json.Unmarshal(create.Body.Bytes(), &created); err != nil || created.AccentColor != "#2f5d46" {
		t.Fatalf("created = %+v err = %v", created, err)
	}

	patch := func(id string, body map[string]any) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := mux.SetURLVars(sharedSecretsRequest("PATCH", "/api/provider-connections/"+id, "alice", body), map[string]string{"connectionID": id})
		api.handleProviderConnection(w, req)
		return w
	}
	if w := patch(created.ID, map[string]any{"accent_color": "red"}); w.Code != 400 {
		t.Fatalf("bad accent_color status = %d, want 400", w.Code)
	}
	if w := patch(created.ID, map[string]any{"paused": true}); w.Code != 204 {
		t.Fatalf("pause user account status = %d body = %s", w.Code, w.Body.String())
	}
	if _, err := api.admitProviderAccount(ctx, providerAccountScope{Principal: "alice"}, "codex-cli", created.ID); err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("paused user account admitted: err = %v", err)
	}
	if w := patch("global:codex-cli", map[string]any{"paused": true, "accent_color": "#7c5cd6"}); w.Code != 204 {
		t.Fatalf("pause server account status = %d body = %s", w.Code, w.Body.String())
	}
	if _, err := api.admitProviderAccount(ctx, providerAccountScope{Principal: "alice"}, "codex-cli", "global:codex-cli"); err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("paused server account admitted: err = %v", err)
	}
	views, err := api.listProviderAccountViews(ctx, "alice", true, providerAccountScope{Principal: "alice"})
	if err != nil {
		t.Fatalf("list views: %v", err)
	}
	for _, v := range views {
		if v.ID == created.ID && (v.Usable || !v.Paused || v.AccentColor != "#2f5d46") {
			t.Fatalf("user view = %+v", v)
		}
		if v.ID == "global:codex-cli" && (v.Usable || !v.Paused || v.AccentColor != "#7c5cd6") {
			t.Fatalf("server view = %+v", v)
		}
	}
	if w := patch(created.ID, map[string]any{"paused": false}); w.Code != 204 {
		t.Fatalf("resume user account status = %d", w.Code)
	}
	if _, err := api.admitProviderAccount(ctx, providerAccountScope{Principal: "alice"}, "codex-cli", created.ID); err != nil {
		t.Fatalf("resumed user account refused: %v", err)
	}
}

func TestProviderSetupAuthenticateClearsCachedStatusAndRefreshReprobes(t *testing.T) {
	const accountID = "acc-post-signin-test"
	defer forgetProviderAccountStatus(accountID)

	prevProbe := providerAccountStatusProbe
	probeCalls := 0
	providerAccountStatusProbe = func(ctx context.Context, api *StreamingAPI, id string) (providerAccountStatus, bool) {
		if id != accountID {
			return providerAccountStatus{}, false
		}
		probeCalls++
		return providerAccountStatus{State: "signed_in", Identity: "user@example.com"}, true
	}
	t.Cleanup(func() { providerAccountStatusProbe = prevProbe })

	// Pre-sign-in list cached the freshly created browser-login account as signed_out.
	rememberProviderAccountStatus(accountID, providerAccountStatus{State: "signed_out"})

	api := &StreamingAPI{}
	records := []storedProviderConnection{{ProviderConnection: ProviderConnection{ID: accountID, Provider: "codex-cli", AuthMethod: "cli_login"}}}

	// Normal list reads the fresh cached signed_out status without re-probing.
	views := []providerAccountView{{ProviderConnection: ProviderConnection{ID: accountID, Provider: "codex-cli"}, Relation: "own"}}
	api.fillProviderAccountConfigured(context.Background(), views, records)
	if views[0].Configured == nil || *views[0].Configured {
		t.Fatalf("normal list expected cached configured=false, got %v", views[0].Configured)
	}
	if probeCalls != 0 {
		t.Fatalf("normal list should not re-probe fresh cache, probeCalls=%d", probeCalls)
	}

	// ?refresh=true (withProviderAccountConfiguredWait) bypasses fresh cache and returns signed_in.
	viewsRefresh := []providerAccountView{{ProviderConnection: ProviderConnection{ID: accountID, Provider: "codex-cli"}, Relation: "own"}}
	api.fillProviderAccountConfigured(withProviderAccountConfiguredWait(context.Background()), viewsRefresh, records)
	if viewsRefresh[0].Configured == nil || !*viewsRefresh[0].Configured || viewsRefresh[0].Identity != "user@example.com" {
		t.Fatalf("refresh list expected configured=true identity=user@example.com, got configured=%v identity=%q", viewsRefresh[0].Configured, viewsRefresh[0].Identity)
	}
	if probeCalls != 1 {
		t.Fatalf("expected 1 probe on refresh=true, got %d", probeCalls)
	}

	// Completing an authenticate setup session clears a stale signed_out cache entry so the next refresh/list sees signed_in.
	rememberProviderAccountStatus(accountID, providerAccountStatus{State: "signed_out"})
	sess := &providerSetupSession{
		id:          "setup-auth-1",
		provider:    "codex-cli",
		action:      "authenticate",
		bindingID:   accountID,
		status:      "running",
		subscribers: map[chan []byte]struct{}{},
	}
	sess.finish(nil)
	if _, fresh := cachedProviderAccountConfigured(accountID); fresh {
		t.Fatalf("expected authenticate finish() to clear cached status for %s", accountID)
	}
}
