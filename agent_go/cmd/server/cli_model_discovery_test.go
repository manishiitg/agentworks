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

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
)

// #6808: a CLI provider registered with a Go/RPC/SDK `list` callback gets
// code-catalog pricing enrichment, retired-ID deduplication, brand-new model
// passthrough into pickers/discovery/auto-publish/Allowed models, fallback on
// error, and strict isolation from personal-account inventories.
func TestCLIModelDiscoverySharedLayerWithListCallback(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	t.Setenv("META_API_KEY", "test-muse-key")

	// Provide a fake `muse` executable on PATH so runtimeAvailableForProvider passes.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "muse"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	var listErr error
	var listFn func(ctx context.Context, target providerAccountTarget) ([]dynamicModelEntry, string, error)
	listFn = func(_ context.Context, target providerAccountTarget) ([]dynamicModelEntry, string, error) {
		if listErr != nil {
			return nil, "rpc unreachable", listErr
		}
		if target.Record != nil && target.Record.OwnerUserID == "alice" {
			return []dynamicModelEntry{
				{ModelID: "muse-private-only", ModelName: "Muse Private Only"},
			}, "", nil
		}
		return []dynamicModelEntry{
			{ModelID: "muse-ember-1.0", ModelName: "Muse Ember 1.0"},
			{ModelID: "muse-ember-1.1", ModelName: "Muse Ember 1.1"},
			{ModelID: "muse-ember-1.2", ModelName: "Muse Ember 1.2"},
		}, "", nil
	}

	origLister, hadOrig := accountModelListers["muse-cli"]
	accountModelListers["muse-cli"] = accountModelLister{
		name:     "Muse",
		cacheTag: "msp-model-list",
		list: func(ctx context.Context, target providerAccountTarget) ([]dynamicModelEntry, string, error) {
			return listFn(ctx, target)
		},
	}
	resetCache := func() {
		accountModelCatalog.Lock()
		accountModelCatalog.models = make(map[string][]dynamicModelEntry)
		accountModelCatalog.fetched = make(map[string]time.Time)
		accountModelCatalog.refreshing = make(map[string]bool)
		accountModelCatalog.diskEntries = make(map[string]persistedAccountModelEntry)
		accountModelCatalog.Unlock()
	}
	resetCache()
	t.Cleanup(func() {
		if hadOrig {
			accountModelListers["muse-cli"] = origLister
		} else {
			delete(accountModelListers, "muse-cli")
		}
		resetCache()
	})

	// 1. Cold error falls back to code catalog (excluding retired IDs).
	listErr = errors.New("msp dial failed")
	wFallback := env.do(t, env.api.handleGetProviderModels, http.MethodGet, "/models?latest=true&connection_id=global:muse-cli", "bob", nil, map[string]string{"provider": "muse-cli"})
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

	// 2. Live RPC list enriches known pricing, deduplicates retired muse-ember-1.0 -> 1.1,
	// and exposes brand-new muse-ember-1.2 without any static catalog change.
	listErr = nil
	wLive := env.do(t, env.api.handleGetProviderModels, http.MethodGet, "/models?latest=true&connection_id=global:muse-cli", "bob", nil, map[string]string{"provider": "muse-cli"})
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
	var ids []string
	var ember11 dynamicModelEntry
	for _, m := range liveResp.Models {
		ids = append(ids, m.ModelID)
		if m.ModelID == "muse-ember-1.1" {
			ember11 = m
		}
	}
	if strings.Join(ids, ",") != "muse-ember-1.1,muse-ember-1.2" {
		t.Fatalf("live model IDs = %v, want [muse-ember-1.1 muse-ember-1.2]", ids)
	}
	if ember11.CostInput <= 0 || ember11.ContextWindow <= 0 {
		t.Fatalf("muse-ember-1.1 was not enriched from code catalog: %+v", ember11)
	}

	// 3. Shared consumers all pick up brand-new muse-ember-1.2 from the cached live list.
	if !accountListedModel("muse-cli", "muse-ember-1.2") {
		t.Fatal("accountListedModel refused brand-new model on registered accountModelLister")
	}
	if err := checkKnownModels("muse-cli", []string{"muse-ember-1.2"}); err != nil {
		t.Fatalf("checkKnownModels refused live-listed model: %v", err)
	}
	if !containsFold(discoveryModelOptions("muse-cli"), "muse-ember-1.2") {
		t.Fatalf("discoveryModelOptions missed live model: %v", discoveryModelOptions("muse-cli"))
	}
	autoMeta := autoPublishedCodingAgentModelMetadata("muse-cli")
	foundAutoNew := false
	for _, m := range autoMeta {
		if m.ModelID == "muse-ember-1.2" {
			foundAutoNew = true
		}
		if m.ModelID == "muse-ember-1.0" {
			t.Fatal("auto-publish resurrected retired muse-ember-1.0")
		}
	}
	if !foundAutoNew {
		t.Fatalf("autoPublishedCodingAgentModelMetadata missed live muse-ember-1.2: %+v", autoMeta)
	}

	// 4. Admin Allowed models editor (GET /models?full=true without latest=true) includes muse-ember-1.2.
	wFull := env.do(t, env.api.handleGetProviderModels, http.MethodGet, "/models?full=true", "admin", nil, map[string]string{"provider": "muse-cli"})
	if wFull.Code != http.StatusOK {
		t.Fatalf("full HTTP %d: %s", wFull.Code, wFull.Body.String())
	}
	var fullResp dynamicModelsResponse
	if err := json.Unmarshal(wFull.Body.Bytes(), &fullResp); err != nil {
		t.Fatal(err)
	}
	foundFullNew := false
	for _, m := range fullResp.Models {
		if m.ModelID == "muse-ember-1.2" {
			foundFullNew = true
		}
	}
	if !foundFullNew {
		t.Fatalf("admin full catalog missed live muse-ember-1.2: %+v", fullResp.Models)
	}

	// 5. Admin Allowed models restricts normal users to muse-ember-1.2 while admin full=true still sees all.
	if code := patchAllowed(env, t, "admin", "global:muse-cli", []string{"muse-ember-1.2"}); code != http.StatusNoContent {
		t.Fatalf("patchAllowed status = %d", code)
	}
	wRestricted := env.do(t, env.api.handleGetProviderModels, http.MethodGet, "/models?latest=true&connection_id=global:muse-cli", "bob", nil, map[string]string{"provider": "muse-cli"})
	var restrictedResp dynamicModelsResponse
	if err := json.Unmarshal(wRestricted.Body.Bytes(), &restrictedResp); err != nil {
		t.Fatal(err)
	}
	if len(restrictedResp.Models) != 1 || restrictedResp.Models[0].ModelID != "muse-ember-1.2" {
		t.Fatalf("allowed-models filter did not narrow picker: %+v", restrictedResp.Models)
	}
	wAdminFull := env.do(t, env.api.handleGetProviderModels, http.MethodGet, "/models?latest=true&full=true&connection_id=global:muse-cli", "admin", nil, map[string]string{"provider": "muse-cli"})
	var adminFullResp dynamicModelsResponse
	if err := json.Unmarshal(wAdminFull.Body.Bytes(), &adminFullResp); err != nil {
		t.Fatal(err)
	}
	if len(adminFullResp.Models) != 2 {
		t.Fatalf("admin latest+full should see all live models, got: %+v", adminFullResp.Models)
	}

	// 6. Personal account live inventory must never leak into server-wide discovery cache.
	aliceAcct := env.addAccount(t, "alice", map[string]interface{}{
		"provider":     "muse-cli",
		"display_name": "Alice Muse",
		"credential":   "alice-key",
	})
	wAlice := env.do(t, env.api.handleGetProviderModels, http.MethodGet, "/models?latest=true&connection_id="+aliceAcct.ID, "alice", nil, map[string]string{"provider": "muse-cli"})
	if wAlice.Code != http.StatusOK {
		t.Fatalf("alice HTTP %d: %s", wAlice.Code, wAlice.Body.String())
	}
	for _, m := range cachedAccountModelsForProvider("muse-cli") {
		if m.ModelID == "muse-private-only" {
			t.Fatal("personal account model leaked into server-wide cachedAccountModelsForProvider")
		}
	}
}

func TestSharedRetiredModelRemapAcrossAccountAndProfile(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	ctx := context.Background()

	// Even with no allowed-models restriction, retired muse-ember-1.0 remaps to muse-ember-1.1.
	if got, changed, err := resolveAccountModel(ctx, "muse-cli", "global:muse-cli", "muse-ember-1.0"); err != nil || !changed || got != "muse-ember-1.1" {
		t.Fatalf("resolveAccountModel(retired) = (%q, %v, %v), want (muse-ember-1.1, true, nil)", got, changed, err)
	}

	// With allowed_models = [muse-ember-1.1], checking retired muse-ember-1.0 passes via remap.
	if code := patchAllowed(env, t, "admin", "global:muse-cli", []string{"muse-ember-1.1"}); code != http.StatusNoContent {
		t.Fatalf("patchAllowed = %d", code)
	}
	if err := checkAccountModel(ctx, "muse-cli", "global:muse-cli", "muse-ember-1.0"); err != nil {
		t.Fatalf("checkAccountModel refused retired alias of allowed model: %v", err)
	}

	// Profile provider matching remaps retired IDs so saved chats stay on the same provider.
	runtime := agentprofiles.RuntimePolicy{
		Provider: "claude-code",
		ModelID:  "claude-sonnet-5-5",
		ProviderOptions: []agentprofiles.ProviderOption{
			{ID: "muse-cli", Provider: "muse-cli", ModelID: "muse-spark-1.3-contributor", Models: []string{"muse-ember-1.1", "muse-spark-1.3-contributor"}},
		},
	}
	gotProvider, gotModel := resolveProfileRuntimeModel(runtime, "muse-cli", "muse-ember-1.0")
	if gotProvider != "muse-cli" || gotModel != "muse-ember-1.1" {
		t.Fatalf("resolveProfileRuntimeModel = (%q, %q), want (muse-cli, muse-ember-1.1)", gotProvider, gotModel)
	}
}
