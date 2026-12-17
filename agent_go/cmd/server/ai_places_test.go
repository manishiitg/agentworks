package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Protects GET /api/ai-places state/method decisions across Mac, online server, and SSH machine (#6842).
func TestAIPlacesEvaluateAndUseMine(t *testing.T) {
	yes := true
	no := false

	localCaps := map[string]aiPlaceLocalCapability{
		"claude-code": {hasCLILogin: true},
		"codex-cli":   {hasCLILogin: true},
		"cursor-cli":  {hasAPIKey: true, keyAccount: "key-cursor-1"},
	}

	// Online server: company Claude (allows personal -> sign_in), missing Codex (-> move),
	// missing Cursor (-> copy), locked Muse (-> not_allowed), expired Pi (-> expired + sign_in).
	onlineViews := []providerAccountView{
		{ProviderConnection: ProviderConnection{ID: "global:claude-code", Provider: "claude-code", PersonalAccountsAllowed: &yes}, Relation: "server", Usable: true, Configured: &yes},
		{ProviderConnection: ProviderConnection{ID: "global:muse-cli", Provider: "muse-cli", PersonalAccountsAllowed: &no}, Relation: "server", Usable: false, Configured: &no},
		{ProviderConnection: ProviderConnection{ID: "own-pi-1", Provider: "pi-cli"}, Relation: "own", Usable: true, Configured: &yes, Health: "sign_in_needed"},
	}

	claude := evaluateAIPlaceTool(context.Background(), "srv-1", "online", "Company", "claude-code", onlineViews, nil, localCaps, false)
	if claude.State != "company" || claude.Method != "sign_in" {
		t.Fatalf("online claude = %+v, want state=company method=sign_in", claude)
	}
	codex := evaluateAIPlaceTool(context.Background(), "srv-1", "online", "Company", "codex-cli", onlineViews, nil, localCaps, false)
	if codex.State != "missing" || codex.Method != "move" {
		t.Fatalf("online codex = %+v, want state=missing method=move", codex)
	}
	cursor := evaluateAIPlaceTool(context.Background(), "srv-1", "online", "Company", "cursor-cli", onlineViews, nil, localCaps, false)
	if cursor.State != "missing" || cursor.Method != "copy" {
		t.Fatalf("online cursor = %+v, want state=missing method=copy", cursor)
	}
	muse := evaluateAIPlaceTool(context.Background(), "srv-1", "online", "Company", "muse-cli", onlineViews, nil, localCaps, false)
	if muse.State != "not_allowed" || muse.Method != "" {
		t.Fatalf("online locked muse = %+v, want state=not_allowed method=''", muse)
	}
	pi := evaluateAIPlaceTool(context.Background(), "srv-1", "online", "Company", "pi-cli", onlineViews, nil, localCaps, false)
	if pi.State != "expired" || pi.Method != "sign_in" || pi.AccountID != "own-pi-1" {
		t.Fatalf("online expired pi = %+v, want state=expired method=sign_in account=own-pi-1", pi)
	}

	// SSH machine: Codex stays sign_in (never duplicated from Mac), machine's own global login counts as "yours",
	// synced company account counts as "company", and not-installed runtime returns "not_installed".
	machineViews := []providerAccountView{
		{ProviderConnection: ProviderConnection{ID: "global:claude-code", Provider: "claude-code"}, Relation: "server", Usable: true, Configured: &yes},
		{ProviderConnection: ProviderConnection{ID: "sync-cursor", Provider: "cursor-cli", ViaConnection: "srv-1"}, Relation: "own", Usable: true, Configured: &yes},
	}
	manifest := map[string]remoteProviderManifestInfo{
		"agy-cli": {runtimeAvailable: &no},
	}
	mClaude := evaluateAIPlaceTool(context.Background(), "box-1", "machine", "linux-box", "claude-code", machineViews, manifest, localCaps, false)
	if mClaude.State != "yours" || mClaude.AccountID != "global:claude-code" {
		t.Fatalf("machine claude = %+v, want state=yours", mClaude)
	}
	mCodex := evaluateAIPlaceTool(context.Background(), "box-1", "machine", "linux-box", "codex-cli", machineViews, manifest, localCaps, false)
	if mCodex.State != "missing" || mCodex.Method != "sign_in" {
		t.Fatalf("machine codex = %+v, want state=missing method=sign_in", mCodex)
	}
	mCursor := evaluateAIPlaceTool(context.Background(), "box-1", "machine", "linux-box", "cursor-cli", machineViews, manifest, localCaps, false)
	if mCursor.State != "company" || mCursor.Method != "copy" {
		t.Fatalf("machine synced cursor = %+v, want state=company method=copy", mCursor)
	}
	mAgy := evaluateAIPlaceTool(context.Background(), "box-1", "machine", "linux-box", "agy-cli", machineViews, manifest, localCaps, false)
	if mAgy.State != "not_installed" || mAgy.Method != "" {
		t.Fatalf("machine uninstalled agy = %+v, want state=not_installed method=''", mAgy)
	}

	// HTTP handler: unknown place returns 404; missing params on use-mine returns 400; valid GET returns 200.
	env := newProviderAccountsEnv(t, "")
	aliceCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "alice"})

	req404 := httptest.NewRequest(http.MethodGet, "/api/ai-places?place=nonexistent", nil).WithContext(aliceCtx)
	w404 := httptest.NewRecorder()
	env.api.handleAIPlaces(w404, req404)
	if w404.Code != http.StatusNotFound {
		t.Fatalf("unknown place GET /api/ai-places: got %d, want 404", w404.Code)
	}

	reqBad := httptest.NewRequest(http.MethodPost, "/api/ai-places/use-mine", nil).WithContext(aliceCtx)
	wBad := httptest.NewRecorder()
	env.api.handleAIPlaceUseMine(wBad, reqBad)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("empty POST /api/ai-places/use-mine: got %d, want 400", wBad.Code)
	}

	reqOK := httptest.NewRequest(http.MethodGet, "/api/ai-places", nil).WithContext(aliceCtx)
	wOK := httptest.NewRecorder()
	env.api.handleAIPlaces(wOK, reqOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("GET /api/ai-places: got %d %s", wOK.Code, wOK.Body.String())
	}
	var resp aiPlacesResponse
	if err := json.Unmarshal(wOK.Body.Bytes(), &resp); err != nil || len(resp.Places) != 1 || !resp.Places[0].Reachable {
		t.Fatalf("unexpected GET /api/ai-places response: %s (err=%v)", wOK.Body.String(), err)
	}
}

func TestReadPiAuthExpiryFromHome(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".pi", "agent")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// With a refresh token present, short-lived access-token `expires` must not mark the sign-in expired.
	past := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	rawRefresh, _ := json.Marshal(map[string]any{
		"google-ai-ultra": map[string]any{"refresh": "ref-token-present", "expires": past.UnixMilli()},
	})
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), rawRefresh, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readPiAuthExpiryFromHome(home); got != nil {
		t.Fatalf("refreshable Pi login returned expiry %v, want nil", got)
	}

	// Without a refresh token, `expires` is honored.
	want := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	rawNoRefresh, _ := json.Marshal(map[string]any{
		"google-ai-ultra": map[string]any{"expires": want.UnixMilli()},
	})
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), rawNoRefresh, 0o600); err != nil {
		t.Fatal(err)
	}
	got := readPiAuthExpiryFromHome(home)
	if got == nil || !got.Equal(want) {
		t.Fatalf("readPiAuthExpiryFromHome() = %v, want %v", got, want)
	}
}

// Protects local agy auth detection on restart: fast `agy login --status` avoids
// network timeouts, and an inconclusive cold-start probe leaves Configured nil
// so /api/ai-places does not falsely show "Your Antigravity isn't on This Mac yet".
func TestAgyLocalAuthProbeAndInconclusiveConfigured(t *testing.T) {
	binDir := t.TempDir()
	fakeAgy := filepath.Join(binDir, "agy")
	if err := os.WriteFile(fakeAgy, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")

	oldLoginStatus, oldModels, oldLookPath := agyCLILoginStatusCommand, agyCLIModelsCommand, agyCLIAuthLookPath
	t.Cleanup(func() {
		agyCLILoginStatusCommand = oldLoginStatus
		agyCLIModelsCommand = oldModels
		agyCLIAuthLookPath = oldLookPath
		invalidateProviderAuthProbe("agy-cli")
	})
	agyCLIAuthLookPath = func(string) (string, error) { return fakeAgy, nil }

	// 1. Fast `agy login --status` succeeds -> authenticated without running `agy models`.
	invalidateProviderAuthProbe("agy-cli")
	modelsCalled := 0
	agyCLILoginStatusCommand = func(context.Context) ([]byte, error) {
		return []byte("Signed in as user@example.com (Google OAuth).\n"), nil
	}
	agyCLIModelsCommand = func(context.Context) ([]byte, error) {
		modelsCalled++
		return []byte("Fetching available models...\ngemini-4-neon-medium\tGemini 4 Neon\n"), nil
	}
	if auth, conclusive := agyCLILocalAuthState(); !auth || !conclusive {
		t.Fatalf("login --status signed in = (%t, %t), want (true, true)", auth, conclusive)
	}
	if modelsCalled != 0 {
		t.Fatalf("expected agy models skipped when login --status succeeds, called %d times", modelsCalled)
	}

	// 2. Older agy lacking `login --status` falls back to `agy models`.
	invalidateProviderAuthProbe("agy-cli")
	agyCLILoginStatusCommand = func(context.Context) ([]byte, error) {
		return []byte("Error: unknown flag: --status\n"), errors.New("exit status 1")
	}
	if auth, conclusive := agyCLILocalAuthState(); !auth || !conclusive {
		t.Fatalf("unsupported login --status fallback = (%t, %t), want (true, true)", auth, conclusive)
	}
	if modelsCalled != 1 {
		t.Fatalf("expected agy models fallback called once, got %d", modelsCalled)
	}

	// 3. Cold-start timeout/error is inconclusive: fillProviderAccountConfigured leaves
	// Configured nil (unknown) and evaluateAIPlaceTool keeps state="yours", not "missing".
	invalidateProviderAuthProbe("agy-cli")
	agyCLILoginStatusCommand = func(context.Context) ([]byte, error) {
		return nil, context.DeadlineExceeded
	}
	if auth, conclusive := agyCLILocalAuthState(); auth || conclusive {
		t.Fatalf("timeout probe = (%t, %t), want (false, false)", auth, conclusive)
	}
	env := newProviderAccountsEnv(t, "")
	views := []providerAccountView{
		{ProviderConnection: ProviderConnection{ID: "global:agy-cli", Provider: "agy-cli"}, Relation: "server", Usable: true},
	}
	env.api.fillProviderAccountConfigured(context.Background(), views, nil)
	if views[0].Configured != nil {
		t.Fatalf("inconclusive cold-start agy probe set Configured=%v, want nil", *views[0].Configured)
	}
	tool := evaluateAIPlaceTool(context.Background(), "mac", "mac", "This Mac", "agy-cli", views, nil, nil, true)
	if tool.State != "yours" {
		t.Fatalf("inconclusive cold-start agy probe produced ai-place state=%q, want yours", tool.State)
	}

	// 4. Explicit "not signed in" is conclusive: Configured=&false and state="missing".
	invalidateProviderAuthProbe("agy-cli")
	agyCLILoginStatusCommand = func(context.Context) ([]byte, error) {
		return []byte("Error: not signed in; run 'agy login' to sign in\n"), errors.New("exit status 1")
	}
	viewsSignedOut := []providerAccountView{
		{ProviderConnection: ProviderConnection{ID: "global:agy-cli", Provider: "agy-cli"}, Relation: "server", Usable: true},
	}
	env.api.fillProviderAccountConfigured(context.Background(), viewsSignedOut, nil)
	if viewsSignedOut[0].Configured == nil || *viewsSignedOut[0].Configured {
		t.Fatalf("conclusive signed-out agy probe set Configured=%v, want &false", viewsSignedOut[0].Configured)
	}
	toolMissing := evaluateAIPlaceTool(context.Background(), "mac", "mac", "This Mac", "agy-cli", viewsSignedOut, nil, nil, true)
	if toolMissing.State != "missing" {
		t.Fatalf("conclusive signed-out agy probe produced ai-place state=%q, want missing", toolMissing.State)
	}
}

// #8727: steady missing/expired AI_PLACE tool_state polls must be quiet via logOnChange,
// log immediately on transitions (missing -> yours -> missing), and stay scoped per actor.
func TestAIPlaceToolStateLogOnChange(t *testing.T) {
	resetKeys := func() {
		logOnChangeLast.Range(func(k, _ any) bool {
			if key, ok := k.(string); ok && strings.HasPrefix(key, "ai_place|") {
				logOnChangeLast.Delete(key)
			}
			return true
		})
	}
	resetKeys()
	t.Cleanup(resetKeys)

	var logBuf bytes.Buffer
	oldOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(oldOut) })

	no := false
	yes := true
	missingViews := []providerAccountView{
		{ProviderConnection: ProviderConnection{ID: "own-1", Provider: "cursor-cli"}, Relation: "own", Usable: true, Configured: &no},
	}
	readyViews := []providerAccountView{
		{ProviderConnection: ProviderConnection{ID: "own-1", Provider: "cursor-cli"}, Relation: "own", Usable: true, Configured: &yes},
	}

	// First poll logs once.
	_ = evaluateAIPlaceToolForActor(context.Background(), "alice", "server", "online", "This server", "cursor-cli", missingViews, nil, nil, false)
	if strings.Count(logBuf.String(), "[AI_PLACE] event=tool_state") != 1 {
		t.Fatalf("first missing poll should log once, got: %s", logBuf.String())
	}

	// Repeated identical poll stays quiet.
	logBuf.Reset()
	_ = evaluateAIPlaceToolForActor(context.Background(), "alice", "server", "online", "This server", "cursor-cli", missingViews, nil, nil, false)
	if logBuf.Len() != 0 {
		t.Fatalf("repeated steady missing poll should stay quiet, got: %s", logBuf.String())
	}

	// Different actor on same place still logs its own state.
	_ = evaluateAIPlaceToolForActor(context.Background(), "bob", "server", "online", "This server", "cursor-cli", missingViews, nil, nil, false)
	if !strings.Contains(logBuf.String(), "actor=bob") {
		t.Fatalf("separate actor should log its own missing state, got: %s", logBuf.String())
	}

	// Transition to yours clears the key so a subsequent regression to missing logs again.
	logBuf.Reset()
	_ = evaluateAIPlaceToolForActor(context.Background(), "alice", "server", "online", "This server", "cursor-cli", readyViews, nil, nil, false)
	if logBuf.Len() != 0 {
		t.Fatalf("yours state should not log tool_state, got: %s", logBuf.String())
	}
	_ = evaluateAIPlaceToolForActor(context.Background(), "alice", "server", "online", "This server", "cursor-cli", missingViews, nil, nil, false)
	if !strings.Contains(logBuf.String(), "actor=alice") {
		t.Fatalf("regression back to missing after yours should log again, got: %s", logBuf.String())
	}
}
