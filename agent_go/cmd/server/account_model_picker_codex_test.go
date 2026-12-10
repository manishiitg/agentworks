package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/codexcli"
)

func TestCodexAccountModelPickerLiveListFoldingAndFallback(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	resetCache := func() {
		accountModelCatalog.Lock()
		accountModelCatalog.models = make(map[string][]dynamicModelEntry)
		accountModelCatalog.fetched = make(map[string]time.Time)
		accountModelCatalog.refreshing = make(map[string]bool)
		accountModelCatalog.diskEntries = make(map[string]persistedAccountModelEntry)
		accountModelCatalog.Unlock()
	}
	resetCache()

	origFn := codexAccountModelsFn
	t.Cleanup(func() {
		codexAccountModelsFn = origFn
		resetCache()
	})

	var (
		listErr     error
		capturedEnv []string
	)
	codexAccountModelsFn = func(_ context.Context, runEnv []string) ([]codexcli.AccountModel, string, error) {
		capturedEnv = append([]string(nil), runEnv...)
		if listErr != nil {
			return nil, "", listErr
		}
		return []codexcli.AccountModel{
			{ID: "gpt-6.3-sol", DisplayName: "GPT-6.3-Sol", IsDefault: true},
			{ID: "gpt-6.2-sol", DisplayName: "GPT-6.2-Sol"},
			{ID: "gpt-6.1-sol", DisplayName: "GPT-6.1-Sol"},
			{ID: "gpt-6.2-astra", DisplayName: "GPT-6.2-Astra"},
			{ID: "gpt-6-astra", DisplayName: "GPT-6-Astra"},
			{ID: "gpt-6.1-terra", DisplayName: "GPT-6.1 Terra"},
			{ID: "gpt-6-luna", DisplayName: "GPT-6-Luna"},
			{ID: "gpt-5.5", DisplayName: "GPT-5.5", Upgrade: "gpt-6-sol"},
		}, `[]`, nil
	}

	// 1. Cold RPC error falls back cleanly to catalogFallbackModels("codex-cli").
	listErr = errors.New("app-server exited")
	wFallback := env.do(t, env.api.handleGetProviderModels, http.MethodGet, "/models?latest=true&connection_id=global:codex-cli", "bob", nil, map[string]string{"provider": "codex-cli"})
	if wFallback.Code != http.StatusOK {
		t.Fatalf("fallback HTTP %d: %s", wFallback.Code, wFallback.Body.String())
	}
	var fallbackResp dynamicModelsResponse
	if err := json.Unmarshal(wFallback.Body.Bytes(), &fallbackResp); err != nil {
		t.Fatal(err)
	}
	if !fallbackResp.SelectionDisabled || fallbackResp.Source != "fallback_metadata" || len(fallbackResp.Models) == 0 {
		t.Fatalf("unexpected fallback response: %+v", fallbackResp)
	}

	// 2. Live RPC list folds older family versions (#6775), preserves brand-new
	// gpt-6.3-sol, enriches catalog pricing, and propagates into shared discovery.
	listErr = nil
	wLive := env.do(t, env.api.handleGetProviderModels, http.MethodGet, "/models?latest=true&connection_id=global:codex-cli", "bob", nil, map[string]string{"provider": "codex-cli"})
	if wLive.Code != http.StatusOK {
		t.Fatalf("live HTTP %d: %s", wLive.Code, wLive.Body.String())
	}
	var liveResp dynamicModelsResponse
	if err := json.Unmarshal(wLive.Body.Bytes(), &liveResp); err != nil {
		t.Fatal(err)
	}
	if liveResp.SelectionDisabled || liveResp.Source != "cli_account" {
		t.Fatalf("unexpected live response: %+v", liveResp)
	}
	if len(capturedEnv) == 0 {
		t.Fatalf("expected isolated environment to be passed to codexAccountModelsFn")
	}

	byID := map[string]dynamicModelEntry{}
	for _, m := range liveResp.Models {
		byID[m.ModelID] = m
	}
	for _, latestID := range []string{"gpt-6.3-sol", "gpt-6.2-astra", "gpt-6.1-terra", "gpt-6-luna"} {
		m, ok := byID[latestID]
		if !ok {
			t.Fatalf("missing latest model %q in live response: %+v", latestID, liveResp.Models)
		}
		if m.Older {
			t.Fatalf("latest model %q should not be marked Older: %+v", latestID, m)
		}
	}
	for _, olderID := range []string{"gpt-6.2-sol", "gpt-6.1-sol", "gpt-6-astra", "gpt-5.5"} {
		m, ok := byID[olderID]
		if !ok {
			t.Fatalf("missing older runnable model %q in live response", olderID)
		}
		if !m.Older {
			t.Fatalf("superseded model %q should be marked Older: %+v", olderID, m)
		}
	}
	if got := byID["gpt-6.3-sol"].ModelName; got != "GPT-6.3 Sol" {
		t.Fatalf("gpt-6.3-sol ModelName = %q, want %q", got, "GPT-6.3 Sol")
	}
	if sol62 := byID["gpt-6.2-sol"]; sol62.ContextWindow <= 0 || sol62.CostInput <= 0 {
		t.Fatalf("gpt-6.2-sol was not enriched from code catalog: %+v", sol62)
	}

	// 3. Shared consumers pick up brand-new gpt-6.3-sol from the global cache.
	disc := discoveryModelOptions("codex-cli")
	foundDisc := false
	for _, id := range disc {
		if strings.EqualFold(id, "gpt-6.3-sol") {
			foundDisc = true
			break
		}
	}
	if !foundDisc {
		t.Fatalf("discoveryModelOptions(codex-cli) missing live model gpt-6.3-sol: %v", disc)
	}

	autoPub := autoPublishedCodingAgentModelMetadata("codex-cli")
	foundPub := false
	for _, m := range autoPub {
		if strings.EqualFold(m.ModelID, "gpt-6.3-sol") {
			foundPub = true
			break
		}
	}
	if !foundPub {
		t.Fatalf("autoPublishedCodingAgentModelMetadata(codex-cli) missing live model gpt-6.3-sol")
	}
}
