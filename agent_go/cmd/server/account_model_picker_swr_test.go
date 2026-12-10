package server

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// #4576: handleAccountModelPicker serves stale cached CLI models immediately
// while refreshing in the background, and surfaces the updated list once the
// background refresh completes.
func TestAccountModelPickerSWRServesStaleAndRefreshesInBackground(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	acct := env.addAccount(t, "alice", map[string]interface{}{
		"provider":     "cursor-cli",
		"display_name": "Test Cursor",
		"credential":   "test-swr-key",
	})

	bin := t.TempDir()
	marker := filepath.Join(bin, "v2")
	script := `#!/bin/sh
if [ -f "` + marker + `" ]; then
  sleep 0.15
  printf 'model-v2 - Model V2\n'
else
  printf 'model-v1 - Model V1\n'
fi
`
	if err := os.WriteFile(filepath.Join(bin, "cursor-agent"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CURSOR_CLI_TRANSPORT", "acp")

	oldFresh, oldStale := accountModelsFresh, accountModelsStale
	accountModelsFresh = 50 * time.Millisecond
	accountModelsStale = 10 * time.Second
	t.Cleanup(func() {
		accountModelsFresh = oldFresh
		accountModelsStale = oldStale
		accountModelCatalog.Lock()
		accountModelCatalog.models = make(map[string][]dynamicModelEntry)
		accountModelCatalog.fetched = make(map[string]time.Time)
		accountModelCatalog.refreshing = make(map[string]bool)
		accountModelCatalog.Unlock()
	})

	fetch := func() (dynamicModelsResponse, time.Duration) {
		t.Helper()
		start := time.Now()
		w := env.do(t, env.api.handleGetProviderModels, http.MethodGet, "/models?latest=true&connection_id="+acct.ID, "alice", nil, map[string]string{"provider": "cursor-cli"})
		elapsed := time.Since(start)
		if w.Code != http.StatusOK {
			t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
		}
		var resp dynamicModelsResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp, elapsed
	}

	// 1. Cold call fetches v1.
	resp1, _ := fetch()
	if len(resp1.Models) != 1 || resp1.Models[0].ModelID != "model-v1" {
		t.Fatalf("cold models = %+v, want [model-v1]", resp1.Models)
	}

	// 2. Flip CLI to slow v2 and wait past fresh TTL (still inside stale window).
	if err := os.WriteFile(marker, []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(70 * time.Millisecond)

	// 3. Stale hit returns v1 immediately (<80ms) while refreshing in background.
	resp2, elapsed := fetch()
	if elapsed > 80*time.Millisecond {
		t.Fatalf("SWR call took %v, want fast stale return (<80ms)", elapsed)
	}
	if len(resp2.Models) != 1 || resp2.Models[0].ModelID != "model-v1" {
		t.Fatalf("stale models = %+v, want [model-v1]", resp2.Models)
	}

	// 4. After background refresh finishes, next call serves fresh v2.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		resp3, _ := fetch()
		if len(resp3.Models) == 1 && resp3.Models[0].ModelID == "model-v2" {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("background SWR refresh did not update cached models to model-v2")
}

func TestAccountModelPickerPersistsCatalogAcrossColdRestart(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	acct := env.addAccount(t, "alice", map[string]interface{}{
		"provider":     "cursor-cli",
		"display_name": "Test Cursor Disk",
		"credential":   "test-disk-swr-key",
	})

	bin := t.TempDir()
	marker := filepath.Join(bin, "v2")
	script := `#!/bin/sh
if [ -f "` + marker + `" ]; then
  sleep 0.15
  printf 'model-v2 - Model V2\n'
else
  printf 'model-v1 - Model V1\n'
fi
`
	if err := os.WriteFile(filepath.Join(bin, "cursor-agent"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CURSOR_CLI_TRANSPORT", "acp")

	cacheFile := filepath.Join(t.TempDir(), "account-model-catalog.json")
	oldPathFn := accountModelCatalogCachePath
	accountModelCatalogCachePath = func() string { return cacheFile }
	resetMemory := func() {
		accountModelCatalog.Lock()
		accountModelCatalog.models = make(map[string][]dynamicModelEntry)
		accountModelCatalog.fetched = make(map[string]time.Time)
		accountModelCatalog.refreshing = make(map[string]bool)
		accountModelCatalog.diskLoaded = false
		accountModelCatalog.diskPath = ""
		accountModelCatalog.diskEntries = make(map[string]persistedAccountModelEntry)
		accountModelCatalog.Unlock()
	}
	resetMemory()
	t.Cleanup(func() {
		accountModelCatalogCachePath = oldPathFn
		resetMemory()
	})

	fetch := func() (dynamicModelsResponse, time.Duration) {
		t.Helper()
		start := time.Now()
		w := env.do(t, env.api.handleGetProviderModels, http.MethodGet, "/models?latest=true&connection_id="+acct.ID, "alice", nil, map[string]string{"provider": "cursor-cli"})
		elapsed := time.Since(start)
		if w.Code != http.StatusOK {
			t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
		}
		var resp dynamicModelsResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp, elapsed
	}

	// 1. Populate cache on first run and confirm it was written to disk.
	resp1, _ := fetch()
	if len(resp1.Models) != 1 || resp1.Models[0].ModelID != "model-v1" {
		t.Fatalf("initial models = %+v, want [model-v1]", resp1.Models)
	}
	if _, err := os.Stat(cacheFile); err != nil {
		t.Fatalf("expected persisted model catalog at %s: %v", cacheFile, err)
	}

	// 2. Simulate server restart by clearing in-memory maps and switching CLI to slow v2.
	resetMemory()
	if err := os.WriteFile(marker, []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}

	// 3. First call after restart returns persisted v1 immediately (<80ms) while refreshing in background.
	resp2, elapsed := fetch()
	if elapsed > 80*time.Millisecond {
		t.Fatalf("post-restart disk SWR call took %v, want <80ms", elapsed)
	}
	if len(resp2.Models) != 1 || resp2.Models[0].ModelID != "model-v1" {
		t.Fatalf("post-restart models = %+v, want [model-v1]", resp2.Models)
	}

	// 4. Background refresh completes and updates to model-v2.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		resp3, _ := fetch()
		if len(resp3.Models) == 1 && resp3.Models[0].ModelID == "model-v2" {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("background refresh after disk hydration did not update cached models to model-v2")
}

// Regression for #5246: on a Mac, a connected server's Cursor account must
// fetch models from that server rather than running a local CLI/SDK subprocess
// with a placeholder token, and every refusal must log reason=.
func TestAccountModelPickerViaServerAndRefusalLogging(t *testing.T) {
	env := newProviderAccountsEnv(t, "")

	var remoteStatus int
	var remoteBody string
	var remotePath string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remotePath = r.URL.RequestURI()
		if remoteStatus != http.StatusOK {
			http.Error(w, remoteBody, remoteStatus)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(remoteBody))
	}))
	defer remote.Close()

	if err := writeDesktopConnections("alice", []desktopConnection{{ID: "conn-1", Name: "Company", Server: remote.URL, Token: "tok"}}); err != nil {
		t.Fatalf("writeDesktopConnections: %v", err)
	}
	oldBootstrap := desktopBootstrapHost
	desktopBootstrapHost = "127.0.0.1:18000"
	t.Cleanup(func() { desktopBootstrapHost = oldBootstrap })

	// Create a ViaConnection Cursor account directly in the store (matching syncCompanyAccounts).
	record := storedProviderConnection{
		ProviderConnection: ProviderConnection{
			ID:            "via-cursor-1",
			Provider:      "cursor-cli",
			DisplayName:   "Company · Cursor (company)",
			OwnerUserID:   "alice",
			Scope:         "user",
			AuthMethod:    "cli_login",
			ViaConnection: "conn-1",
			AllowedModels: []string{"claude-opus-5", "gpt-5.5"},
		},
		Credential: cursorPlaceholderLogin("placeholder-secret"),
	}
	if err := saveProviderConnections(t.Context(), []storedProviderConnection{record}); err != nil {
		t.Fatalf("saveProviderConnections: %v", err)
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })
	logOnChangeLast.Range(func(k, _ any) bool { logOnChangeLast.Delete(k); return true })

	// 1. Missing cursor-agent binary on local desktop returns 503 with OS-appropriate message and logs reason=runtime_not_installed.
	t.Setenv("PATH", t.TempDir())
	oldDirs, oldApps := runtimeFallbackDirs, cursorAppPaths
	runtimeFallbackDirs = func() []string { return nil }
	cursorAppPaths = func() []string { return nil }
	t.Cleanup(func() { runtimeFallbackDirs, cursorAppPaths = oldDirs, oldApps })
	wMissing := env.do(t, env.api.handleGetProviderModels, http.MethodGet, "/models?latest=true&connection_id="+record.ID, "alice", nil, map[string]string{"provider": "cursor-cli"})
	wantMissing := runtimeMissingMessage("cursor-cli", "Cursor", true)
	if wMissing.Code != http.StatusServiceUnavailable || strings.TrimSpace(wMissing.Body.String()) != wantMissing || !strings.Contains(wMissing.Body.String(), "is not installed on this ") {
		t.Fatalf("missing runtime: HTTP %d %q (want %q)", wMissing.Code, wMissing.Body.String(), wantMissing)
	}
	if !strings.Contains(logBuf.String(), "[ACCOUNT_MODELS] event=refused") || !strings.Contains(logBuf.String(), "reason=runtime_not_installed") {
		t.Fatalf("expected runtime_not_installed refusal log, got: %s", logBuf.String())
	}

	// 2. With cursor-agent installed (even a failing stub), Mac fetches models from the connected server directly.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "cursor-agent"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	remoteStatus = http.StatusOK
	remoteBody = `{"provider":"cursor-cli","model_selection_mode":"dynamic","source":"cli_account","models":[{"model_id":"claude-opus-5","model_name":"Claude Opus 5"},{"model_id":"disallowed-model","model_name":"Disallowed"}]}`

	wOK := env.do(t, env.api.handleGetProviderModels, http.MethodGet, "/models?latest=true&connection_id="+record.ID, "alice", nil, map[string]string{"provider": "cursor-cli"})
	if wOK.Code != http.StatusOK {
		t.Fatalf("via-server HTTP %d: %s", wOK.Code, wOK.Body.String())
	}
	if !strings.Contains(remotePath, "/api/llm-config/providers/cursor-cli/models") || !strings.Contains(remotePath, "connection_id=global%3Acursor-cli") {
		t.Fatalf("unexpected remote path: %q", remotePath)
	}
	var resp dynamicModelsResponse
	if err := json.Unmarshal(wOK.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Models) != 1 || resp.Models[0].ModelID != "claude-opus-5" {
		t.Fatalf("models = %+v, want [claude-opus-5]", resp.Models)
	}
	if !strings.Contains(logBuf.String(), "[ACCOUNT_MODELS] event=via_server") {
		t.Fatalf("expected via_server log, got: %s", logBuf.String())
	}

	// 3. Remote refusal forwards the server's reason and logs reason=remote_refused.
	remoteStatus = http.StatusForbidden
	remoteBody = "The company Cursor sign-in is paused."
	wRefused := env.do(t, env.api.handleGetProviderModels, http.MethodGet, "/models?latest=true&connection_id="+record.ID, "alice", nil, map[string]string{"provider": "cursor-cli"})
	if wRefused.Code != http.StatusForbidden || !strings.Contains(wRefused.Body.String(), "The company Cursor sign-in is paused.") {
		t.Fatalf("remote refusal: HTTP %d %q", wRefused.Code, wRefused.Body.String())
	}
	if !strings.Contains(logBuf.String(), "reason=remote_refused") {
		t.Fatalf("expected remote_refused log, got: %s", logBuf.String())
	}
}

// #6829: a persisted disk cache older than 2h (e.g. overnight sleep) must still
// serve immediately via SWR without blocking on a slow CLI like `agy models`.
func TestAccountModelPickerServesDayOldDiskCacheImmediately(t *testing.T) {
	if accountModelsStale < 24*time.Hour {
		t.Fatalf("accountModelsStale = %v, want >= 24h so overnight caches never block", accountModelsStale)
	}
}
