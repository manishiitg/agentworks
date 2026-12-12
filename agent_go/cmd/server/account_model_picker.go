package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	llm "github.com/manishiitg/multi-llm-provider-go"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/agycli"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/musecli"
	"golang.org/x/sync/singleflight"
)

// accountModelLister is how one coding-agent CLI lists the models a signed-in
// account may run. Providers can supply either a CLI command (`command` +
// `parse`, e.g. `cursor-agent --list-models`, `agy models`) or a direct
// Go/RPC/SDK callback (`list`, e.g. Muse MSP `model/list`, Codex app-server
// `model/list`, Claude Agent SDK `supportedModels()`). All listers share the
// same per-account admission, singleflight, SWR memory+disk cache, connected-
// server remote proxy, code-catalog pricing enrichment, and Allowed models
// enforcement (#6808).
type accountModelLister struct {
	name     string
	command  func(context.Context) (providerSetupCommand, error)
	parse    func(string) []dynamicModelEntry
	list     func(ctx context.Context, target providerAccountTarget) ([]dynamicModelEntry, string, error)
	cacheTag string
	fallback func() []dynamicModelEntry
	choices  func([]dynamicModelEntry) []dynamicModelEntry
}

func hasAccountModelLister(provider string) bool {
	_, ok := accountModelListers[strings.ToLower(strings.TrimSpace(provider))]
	return ok
}

func (l accountModelLister) cacheKey(accountID string, target providerAccountTarget, spec providerSetupCommand) string {
	if l.list != nil {
		tag := strings.TrimSpace(l.cacheTag)
		if tag == "" {
			tag = "rpc"
		}
		return accountID + "\x00" + target.Home + "\x00" + tag
	}
	return accountID + "\x00" + target.Home + "\x00" + spec.command + "\x00" + strings.Join(spec.args, "\x00")
}

func (l accountModelLister) fallbackModels(provider string) []dynamicModelEntry {
	if l.fallback != nil {
		return enrichDynamicModelsFromCatalog(provider, l.name, l.fallback())
	}
	return catalogFallbackModels(provider)
}

func (l accountModelLister) formatChoices(models []dynamicModelEntry) []dynamicModelEntry {
	if l.choices != nil {
		return l.choices(models)
	}
	return models
}

func (l accountModelLister) fetch(ctx context.Context, provider string, target providerAccountTarget, spec providerSetupCommand) ([]dynamicModelEntry, string, error) {
	started := time.Now()
	var models []dynamicModelEntry
	var raw string
	var err error
	if l.list != nil {
		models, raw, err = l.list(ctx, target)
	} else {
		raw, err = runProviderAccountCommand(ctx, target, spec, 20*time.Second)
		if err == nil && l.parse != nil {
			models = l.parse(raw)
		}
	}
	if err != nil {
		return nil, raw, err
	}
	enriched := enrichDynamicModelsFromCatalog(provider, l.name, models)
	log.Printf("[ACCOUNT_MODELS] event=listed provider=%s account=%s source=live models=%d ms=%d",
		provider, target.ID, len(enriched), time.Since(started).Milliseconds())
	return enriched, raw, nil
}

// catalogFallbackModels builds fallback entries from the static code catalog,
// excluding retired model IDs.
func catalogFallbackModels(provider string) []dynamicModelEntry {
	defaultModel := llm.GetDefaultModel(llm.Provider(provider))
	meta := providerModelMetadata(provider)
	models := make([]dynamicModelEntry, 0, len(meta))
	seen := map[string]bool{}
	for _, m := range meta {
		if m == nil {
			continue
		}
		id := strings.TrimSpace(m.ModelID)
		if id == "" || llmtypes.IsRetiredModelID(provider, id) {
			continue
		}
		key := strings.ToLower(id)
		if seen[key] {
			continue
		}
		seen[key] = true
		name := strings.TrimSpace(m.ModelName)
		if name == "" {
			name = id
		}
		models = append(models, dynamicModelEntry{
			ModelID:       id,
			ModelName:     name,
			IsDefault:     strings.EqualFold(id, defaultModel),
			SupportsTools: m.SupportsToolCalls,
			ContextWindow: m.ContextWindow,
			CostInput:     m.InputCostPer1MTokens,
			CostOutput:    m.OutputCostPer1MTokens,
		})
	}
	return models
}

// enrichDynamicModelsFromCatalog attaches pricing, context window, and display
// names from the static code catalog onto live CLI-reported models without
// dropping newly released model IDs. Retired IDs are remapped and deduped.
func enrichDynamicModelsFromCatalog(provider, defaultGroup string, models []dynamicModelEntry) []dynamicModelEntry {
	if len(models) == 0 {
		return models
	}
	catalogByID := map[string]*llmtypes.ModelMetadata{}
	for _, m := range providerModelMetadata(provider) {
		if m == nil {
			continue
		}
		if key := strings.ToLower(strings.TrimSpace(m.ModelID)); key != "" {
			catalogByID[key] = m
		}
	}
	defaultModel := llm.GetDefaultModel(llm.Provider(provider))
	hasDefault := false
	for _, m := range models {
		if m.IsDefault {
			hasDefault = true
			break
		}
	}
	out := make([]dynamicModelEntry, 0, len(models))
	seen := map[string]bool{}
	for _, m := range models {
		id := strings.TrimSpace(m.ModelID)
		if id == "" {
			continue
		}
		if current, retired := llmtypes.ResolveRetiredModelID(provider, id); retired {
			id = current
		}
		key := strings.ToLower(id)
		if seen[key] {
			continue
		}
		seen[key] = true
		m.ModelID = id
		meta := catalogByID[key]
		if meta == nil && strings.EqualFold(strings.TrimSpace(provider), "agy-cli") {
			// Live `agy models` includes slugs beyond the static fallback (e.g. Claude through
			// Antigravity, Orchestrator, or newly released Gemini models); resolve pricing and
			// context window dynamically by base model instead of leaving them at zero (#6808).
			meta, _ = agycli.GetAgyModelMetadata(id)
		}
		if meta != nil {
			if strings.TrimSpace(m.ModelName) == "" {
				m.ModelName = meta.ModelName
			}
			if m.ContextWindow == 0 && meta.ContextWindow > 0 {
				m.ContextWindow = meta.ContextWindow
			}
			if m.CostInput == 0 && meta.InputCostPer1MTokens > 0 {
				m.CostInput = meta.InputCostPer1MTokens
			}
			if m.CostOutput == 0 && meta.OutputCostPer1MTokens > 0 {
				m.CostOutput = meta.OutputCostPer1MTokens
			}
			if !m.SupportsTools && meta.SupportsToolCalls {
				m.SupportsTools = true
			}
		}
		if strings.TrimSpace(m.ModelName) == "" {
			m.ModelName = id
		}
		if strings.TrimSpace(m.Group) == "" && strings.TrimSpace(defaultGroup) != "" {
			m.Group = defaultGroup
		}
		if !hasDefault && defaultModel != "" && strings.EqualFold(id, defaultModel) {
			m.IsDefault = true
		}
		out = append(out, m)
	}
	return out
}

// cachedAccountModelsForProvider returns the freshest cached live model list
// for a provider's shared server account ("global:<provider>"). Personal
// accounts are intentionally never read here so one person's account inventory
// can never leak to server-wide discovery or other callers (PLAT-387/872).
func cachedAccountModelsForProvider(provider string) []dynamicModelEntry {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		return nil
	}
	globalAccount := "global:" + provider
	prefix := globalAccount + "\x00"

	accountModelCatalog.Lock()
	loadAccountModelDiskLocked()
	var best []dynamicModelEntry
	var bestAt time.Time
	for key, models := range accountModelCatalog.models {
		if !strings.HasPrefix(key, prefix) || len(models) == 0 {
			continue
		}
		ts := accountModelCatalog.fetched[key]
		if len(best) == 0 || ts.After(bestAt) {
			best = models
			bestAt = ts
		}
	}
	if len(best) == 0 {
		for _, entry := range accountModelCatalog.diskEntries {
			if !strings.EqualFold(entry.Provider, provider) || entry.AccountID != globalAccount || len(entry.Models) == 0 {
				continue
			}
			if len(best) == 0 || entry.FetchedAt.After(bestAt) {
				best = entry.Models
				bestAt = entry.FetchedAt
			}
		}
	}
	out := append([]dynamicModelEntry(nil), best...)
	accountModelCatalog.Unlock()

	if len(out) == 0 {
		return nil
	}
	defaultGroup := ""
	if lister, ok := accountModelListers[provider]; ok {
		defaultGroup = lister.name
	}
	return enrichDynamicModelsFromCatalog(provider, defaultGroup, out)
}

// catalogModelsForProvider merges the shared server account's cached live
// models (when present) with the static code catalog, deduplicated and
// excluding retired IDs. Used by admin Allowed models (`?full=true`),
// knownProviderModelIDs, and non-picker model queries (#6829).
func catalogModelsForProvider(provider string) ([]dynamicModelEntry, string) {
	models := make([]dynamicModelEntry, 0)
	seen := map[string]bool{}
	source := "metadata_registry"
	add := func(m dynamicModelEntry) {
		id := strings.TrimSpace(m.ModelID)
		key := strings.ToLower(id)
		if key == "" || seen[key] || llmtypes.IsRetiredModelID(provider, id) {
			return
		}
		seen[key] = true
		m.ModelID = id
		models = append(models, m)
	}
	if hasAccountModelLister(provider) {
		if live := cachedAccountModelsForProvider(provider); len(live) > 0 {
			for _, m := range live {
				add(m)
			}
			source = "cli_account_cached+metadata_registry"
		}
	}
	for _, m := range catalogFallbackModels(provider) {
		add(m)
	}
	return models, source
}

var accountModelListers = map[string]accountModelLister{
	"claude-code": {name: "Claude Code", cacheTag: "sdk-supported-models", list: listClaudeAccountModels},
	"codex-cli":   {name: "Codex", cacheTag: "app-server-model-list", list: listCodexAccountModels, choices: codexModelChoices},
	"cursor-cli": {name: "Cursor", command: func(ctx context.Context) (providerSetupCommand, error) { return cursorAccountCommand(ctx, "models") },
		parse: func(out string) []dynamicModelEntry { models, _ := parseCursorModelList(out); return models }, choices: cursorModelChoices},
	"agy-cli": {name: "Antigravity", command: func(context.Context) (providerSetupCommand, error) {
		return providerSetupCommand{command: "agy", args: []string{"models"}}, nil
	}, parse: parseAgyModelList, fallback: agyFallbackModels},
	"muse-cli": {name: "Muse", cacheTag: "msp-model-list", list: museAccountModels},
}

// museAccountModels asks the account's own `muse serve` for MSP model/list,
// in a throwaway folder with only the account's environment (#6808).
// AgentWorks' default Muse model is kept even when Muse leaves it out (Muse
// lists contributor tiers under their base id), since it is what new chats run.
func museAccountModels(ctx context.Context, target providerAccountTarget) ([]dynamicModelEntry, string, error) {
	dir, err := os.MkdirTemp("", "agentworks-muse-models-*")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(dir)
	started := time.Now()
	listed, raw, err := musecli.ListMuseModels(ctx, nonInteractiveCLIEnv(target.Env), dir)
	if err != nil {
		log.Printf("[MUSE] event=model_list result=failed account=%s ms=%d reason=%s", target.ID, time.Since(started).Milliseconds(), safeProviderText(err.Error()))
		return nil, raw, err
	}
	models, added := museAccountModelEntries(listed)
	log.Printf("[MUSE] event=model_list result=ok account=%s listed=%d default_added=%t ms=%d", target.ID, len(listed), added, time.Since(started).Milliseconds())
	return models, raw, nil
}

// museAccountModelEntries turns Muse's list into picker entries with
// AgentWorks' default first when Muse left it out; added reports that.
func museAccountModelEntries(listed []musecli.MuseListedModel) (models []dynamicModelEntry, added bool) {
	models = make([]dynamicModelEntry, 0, len(listed)+1)
	hasDefault := false
	for _, m := range listed {
		isDefault := strings.EqualFold(m.ID, musecli.DefaultModelID)
		hasDefault = hasDefault || isDefault
		models = append(models, dynamicModelEntry{ModelID: m.ID, ModelName: m.Name, IsDefault: isDefault, SupportsTools: true, ContextWindow: m.ContextWindow})
	}
	if !hasDefault {
		models = append([]dynamicModelEntry{{ModelID: musecli.DefaultModelID, IsDefault: true, SupportsTools: true}}, models...)
	}
	return models, !hasDefault
}

type persistedAccountModelEntry struct {
	Provider  string              `json:"provider,omitempty"`
	AccountID string              `json:"account_id,omitempty"`
	Models    []dynamicModelEntry `json:"models"`
	FetchedAt time.Time           `json:"fetched_at"`
}

var accountModelCatalog = struct {
	sync.Mutex
	models      map[string][]dynamicModelEntry
	fetched     map[string]time.Time
	refreshing  map[string]bool
	diskPath    string
	diskLoaded  bool
	diskEntries map[string]persistedAccountModelEntry
}{
	models:      make(map[string][]dynamicModelEntry),
	fetched:     make(map[string]time.Time),
	refreshing:  make(map[string]bool),
	diskEntries: make(map[string]persistedAccountModelEntry),
}

const accountModelDiskMaxEntries = 64

var accountModelCatalogCachePath = defaultAccountModelCatalogCachePath

func defaultAccountModelCatalogCachePath() string {
	if len(os.Args) > 0 && strings.HasSuffix(filepath.Base(os.Args[0]), ".test") {
		return ""
	}
	cacheDir, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(cacheDir) == "" {
		return ""
	}
	return filepath.Join(cacheDir, "Runloop", "account-model-catalog.json")
}

func accountModelDiskKey(cacheKey string) string {
	sum := sha256.Sum256([]byte(cacheKey))
	return hex.EncodeToString(sum[:])
}

func loadAccountModelDiskLocked() {
	path := accountModelCatalogCachePath()
	if path == "" {
		return
	}
	if accountModelCatalog.diskLoaded && accountModelCatalog.diskPath == path {
		return
	}
	accountModelCatalog.diskPath = path
	accountModelCatalog.diskLoaded = true
	accountModelCatalog.diskEntries = make(map[string]persistedAccountModelEntry)
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var loaded map[string]persistedAccountModelEntry
	if json.Unmarshal(raw, &loaded) == nil && loaded != nil {
		accountModelCatalog.diskEntries = loaded
	}
}

func snapshotAccountModelDiskLocked(cacheKey, provider, accountID string, models []dynamicModelEntry, fetchedAt time.Time) (string, map[string]persistedAccountModelEntry) {
	path := accountModelCatalogCachePath()
	if path == "" {
		return "", nil
	}
	loadAccountModelDiskLocked()
	dk := accountModelDiskKey(cacheKey)
	if len(models) > 0 && !fetchedAt.IsZero() {
		if len(accountModelCatalog.diskEntries) >= accountModelDiskMaxEntries {
			var oldestKey string
			var oldestTime time.Time
			for k, v := range accountModelCatalog.diskEntries {
				if oldestKey == "" || v.FetchedAt.Before(oldestTime) {
					oldestKey, oldestTime = k, v.FetchedAt
				}
			}
			if oldestKey != "" {
				delete(accountModelCatalog.diskEntries, oldestKey)
			}
		}
		accountModelCatalog.diskEntries[dk] = persistedAccountModelEntry{
			Provider:  provider,
			AccountID: accountID,
			Models:    append([]dynamicModelEntry(nil), models...),
			FetchedAt: fetchedAt,
		}
	} else {
		delete(accountModelCatalog.diskEntries, dk)
	}
	snap := make(map[string]persistedAccountModelEntry, len(accountModelCatalog.diskEntries))
	for k, v := range accountModelCatalog.diskEntries {
		snap[k] = persistedAccountModelEntry{
			Provider:  v.Provider,
			AccountID: v.AccountID,
			Models:    append([]dynamicModelEntry(nil), v.Models...),
			FetchedAt: v.FetchedAt,
		}
	}
	return path, snap
}

func writeAccountModelDiskSnapshot(path string, snap map[string]persistedAccountModelEntry) {
	if path == "" || snap == nil {
		return
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".account-model-catalog-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	_ = tmp.Chmod(0o600)
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
	}
}

// storeAccountModelCatalog persists a freshly fetched account model list in
// memory and on disk; an empty list clears the fetched timestamp so a
// signed-out account surfaces on the next check (PLAT-872-64).
func storeAccountModelCatalog(key, provider, accountID string, models []dynamicModelEntry) {
	var diskPath string
	var diskSnap map[string]persistedAccountModelEntry
	accountModelCatalog.Lock()
	if len(models) > 0 {
		now := time.Now()
		accountModelCatalog.models[key] = append([]dynamicModelEntry(nil), models...)
		accountModelCatalog.fetched[key] = now
		diskPath, diskSnap = snapshotAccountModelDiskLocked(key, provider, accountID, models, now)
	} else {
		accountModelCatalog.fetched[key] = time.Time{}
		diskPath, diskSnap = snapshotAccountModelDiskLocked(key, provider, accountID, nil, time.Time{})
	}
	accountModelCatalog.Unlock()
	writeAccountModelDiskSnapshot(diskPath, diskSnap)
}

var accountModelFetchGroup singleflight.Group

// globalAccountModels lists the shared server account's models for callers without a picker request (the
// Allowed models editor, published-model tools): the account's cached list first, else one run of the same
// lister (login, keys, pricing, retired IDs) stored in the same cache the picker reads (#6808).
func globalAccountModels(ctx context.Context, provider string) ([]dynamicModelEntry, string) {
	lister, ok := accountModelListers[provider]
	if !ok {
		return nil, "no_lister"
	}
	if cached := cachedAccountModelsForProvider(provider); len(cached) > 0 {
		return cached, ""
	}
	if _, err := runtimeAvailableForProvider(provider); err != nil {
		return nil, "runtime_not_installed"
	}
	target, err := globalProviderAccountTarget(ctx, provider)
	if err != nil {
		return nil, "provider_disabled"
	}
	var spec providerSetupCommand
	if lister.list == nil {
		if spec, err = lister.command(ctx); err != nil {
			return nil, "setup_incomplete"
		}
	}
	id := target.ID
	key := lister.cacheKey(id, target, spec)
	val, _, _ := accountModelFetchGroup.Do(key, func() (any, error) {
		listed, _, runErr := lister.fetch(ctx, provider, target, spec)
		if runErr != nil {
			return []dynamicModelEntry(nil), nil
		}
		return listed, nil
	})
	models, _ := val.([]dynamicModelEntry)
	if len(models) == 0 {
		return nil, "list_command_failed"
	}
	storeAccountModelCatalog(key, provider, id, models)
	return append([]dynamicModelEntry(nil), models...), ""
}

// accountModelsFresh is how long an account's own list is reused without
// refreshing; accountModelsStale is how long a cached list (including disk
// cache across restarts/sleep) can still be served immediately while
// refreshing in the background (#4576, #6829).
var (
	accountModelsFresh = 30 * time.Minute
	accountModelsStale = 7 * 24 * time.Hour
)

// The product picker discovers the selected account, never another account's
// cached inventory. Admission and allowed-model rules are the execution rules.
func (api *StreamingAPI) handleAccountModelPicker(w http.ResponseWriter, r *http.Request, provider string) {
	lister := accountModelListers[provider]
	caller, ok := requireSignedIn(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("connection_id"))
	if id == "" {
		id = "global:" + provider
	}
	scope := providerAccountScope{Principal: caller, WorkspacePath: r.URL.Query().Get("workspace_path"), Product: r.URL.Query().Get("product")}
	if _, err := api.admitProviderAccount(r.Context(), scope, provider, id); err != nil {
		logOnChange("account_models|refused|not_admitted|"+provider+"|"+id+"|"+caller,
			"[ACCOUNT_MODELS] event=refused provider=%s account=%s person=%s reason=not_admitted error=%v", provider, id, caller, err)
		msg := strings.TrimSpace(err.Error())
		if msg == "" {
			msg = "This account is unavailable here. Choose another account."
		}
		http.Error(w, msg, http.StatusForbidden)
		return
	}
	target, err := api.resolveProviderAccountTarget(r.Context(), id, provider)
	if err != nil {
		logOnChange("account_models|refused|target_unavailable|"+provider+"|"+id+"|"+caller,
			"[ACCOUNT_MODELS] event=refused provider=%s account=%s person=%s reason=target_unavailable error=%v", provider, id, caller, err)
		http.Error(w, "Account could not be loaded. Try again.", http.StatusServiceUnavailable)
		return
	}
	if _, err = runtimeAvailableForProvider(provider); err != nil {
		via := ""
		if target.Record != nil {
			via = target.Record.ViaConnection
		}
		appInstalled := provider == "cursor-cli" && cursorAppInstalled()
		logOnChange("account_models|refused|runtime_not_installed|"+provider+"|"+id+"|"+caller,
			"[ACCOUNT_MODELS] event=refused provider=%s account=%s person=%s via=%s reason=runtime_not_installed cursor_app=%v checked=%q error=%v",
			provider, id, caller, via, appInstalled, strings.Join(runtimeFallbackDirs(), ","), err)
		http.Error(w, runtimeMissingMessage(provider, lister.name, companyAccountProxyHost() != ""), http.StatusServiceUnavailable)
		return
	}
	forceRefresh := r.URL.Query().Get("refresh") == "true" || r.URL.Query().Get("force") == "true"
	// On the Mac, a connected server's company account runs on the server's own login: ask that server for its
	// model list directly instead of running a local CLI/SDK subprocess with a placeholder token (#5246).
	if target.Record != nil && target.Record.ViaConnection != "" && !target.Record.OwnOnServer {
		api.handleRemoteAccountModelPicker(w, r, provider, lister, caller, *target.Record, forceRefresh)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	var spec providerSetupCommand
	if lister.list == nil {
		spec, err = lister.command(ctx)
		if err != nil {
			logOnChange("account_models|refused|setup_incomplete|"+provider+"|"+id+"|"+caller,
				"[ACCOUNT_MODELS] event=refused provider=%s account=%s person=%s reason=setup_incomplete error=%v", provider, id, caller, err)
			http.Error(w, lister.name+" is still being set up. Try again shortly.", http.StatusServiceUnavailable)
			return
		}
	}
	cacheKey := lister.cacheKey(id, target, spec)
	accountModelCatalog.Lock()
	loadAccountModelDiskLocked()
	cached, fetchedAt := accountModelCatalog.models[cacheKey], accountModelCatalog.fetched[cacheKey]
	fromDisk := false
	if len(cached) == 0 && fetchedAt.IsZero() {
		if entry, ok := accountModelCatalog.diskEntries[accountModelDiskKey(cacheKey)]; ok && len(entry.Models) > 0 && !entry.FetchedAt.IsZero() {
			cached = entry.Models
			fetchedAt = entry.FetchedAt
			fromDisk = true
		}
	}
	var models []dynamicModelEntry
	usedCached := false
	triggerBG := false
	if !forceRefresh && len(cached) > 0 && !fetchedAt.IsZero() {
		age := time.Since(fetchedAt)
		if !fromDisk && age < accountModelsFresh {
			models = append([]dynamicModelEntry(nil), cached...)
			usedCached = true
		} else if age < accountModelsStale {
			models = append([]dynamicModelEntry(nil), cached...)
			usedCached = true
			if fromDisk {
				accountModelCatalog.models[cacheKey] = append([]dynamicModelEntry(nil), cached...)
				accountModelCatalog.fetched[cacheKey] = fetchedAt
			}
			if !accountModelCatalog.refreshing[cacheKey] {
				accountModelCatalog.refreshing[cacheKey] = true
				triggerBG = true
			}
		}
	}
	accountModelCatalog.Unlock()

	if triggerBG {
		go func(key string, t providerAccountTarget, l accountModelLister, s providerSetupCommand) {
			defer func() {
				accountModelCatalog.Lock()
				delete(accountModelCatalog.refreshing, key)
				accountModelCatalog.Unlock()
			}()
			bgCtx, bgCancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer bgCancel()
			val, _, _ := accountModelFetchGroup.Do(key, func() (any, error) {
				listed, out, runErr := l.fetch(bgCtx, provider, t, s)
				if runErr != nil {
					logOnChange("account_models|refused|bg_list_failed|"+provider+"|"+id,
						"[ACCOUNT_MODELS] event=refused provider=%s account=%s reason=list_command_failed error=%v detail=%q", provider, id, runErr, safeProviderText(out))
					return []dynamicModelEntry(nil), nil
				}
				return listed, nil
			})
			refreshed, _ := val.([]dynamicModelEntry)
			storeAccountModelCatalog(key, provider, id, refreshed)
		}(cacheKey, target, lister, spec)
	}

	var listErr error
	var listOutput string
	if !usedCached {
		type listResult struct {
			models []dynamicModelEntry
			out    string
			err    error
		}
		val, _, _ := accountModelFetchGroup.Do(cacheKey, func() (any, error) {
			fetchCtx, fetchCancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
			defer fetchCancel()
			listed, out, runErr := lister.fetch(fetchCtx, provider, target, spec)
			if runErr != nil {
				return listResult{out: out, err: runErr}, nil
			}
			return listResult{models: listed, out: out}, nil
		})
		if res, ok := val.(listResult); ok {
			listErr, listOutput = res.err, res.out
			if len(res.models) > 0 {
				models = append([]dynamicModelEntry(nil), res.models...)
			}
		}
	}
	// PLAT-872-64: losing SDK authentication must not erase the account's
	// model display. Cached rows never establish readiness or execution rights.
	selectionDisabled := len(models) == 0
	source, detail := "cli_account", ""
	if selectionDisabled {
		reason := "empty_list"
		if listErr != nil {
			reason = "list_command_failed"
		}
		logOnChange("account_models|refused|"+reason+"|"+provider+"|"+id+"|"+caller,
			"[ACCOUNT_MODELS] event=refused provider=%s account=%s person=%s reason=%s error=%v detail=%q", provider, id, caller, reason, listErr, safeProviderText(listOutput))
		accountModelCatalog.Lock()
		models = append([]dynamicModelEntry(nil), accountModelCatalog.models[cacheKey]...)
		accountModelCatalog.Unlock()
		source, detail = "account_cache", lister.name+" models could not be refreshed. Check this account in Settings → AI accounts."
		if len(models) == 0 {
			models, source = lister.fallbackModels(provider), "fallback_metadata"
			logOnChange("cli_models|fallback|"+provider+"|"+id+"|"+reason,
				"[CLI_MODELS] event=fallback_to_catalog provider=%s account=%s reason=%s count=%d", provider, id, reason, len(models))
		}
		if configured, ok := cachedProviderAccountConfigured(id); ok && configured != nil && !*configured {
			detail = lister.name + " — sign in again in Settings → AI accounts. Models are shown for reference."
		}
	} else if !usedCached {
		storeAccountModelCatalog(cacheKey, provider, id, models)
	}
	adminFull := r.URL.Query().Get("full") == "true" && currentUserIsAdmin(r)
	var allowed []string
	if !adminFull {
		allowed, _, err = accountAllowedModels(withModelLimitPerson(r.Context(), caller), provider, id)
		if err != nil {
			logOnChange("account_models|refused|policy_unreadable|"+provider+"|"+id+"|"+caller,
				"[ACCOUNT_MODELS] event=refused provider=%s account=%s person=%s reason=policy_unreadable error=%v", provider, id, caller, err)
			http.Error(w, "Account model settings could not be loaded. Try again.", http.StatusServiceUnavailable)
			return
		}
	}
	filtered := make([]dynamicModelEntry, 0, len(models))
	for _, m := range models {
		if len(allowed) == 0 || modelAllowed(allowed, m.ModelID) {
			filtered = append(filtered, m)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(dynamicModelsResponse{Provider: provider, ModelSelectionMode: "dynamic", Models: lister.formatChoices(filtered), Source: source, Error: detail, SelectionDisabled: selectionDisabled})
}

// handleRemoteAccountModelPicker fetches an account-listed provider's models from the connected server that
// owns the company account, avoiding a local CLI/SDK subprocess with a placeholder token on the Mac (#5246).
func (api *StreamingAPI) handleRemoteAccountModelPicker(w http.ResponseWriter, r *http.Request, provider string, lister accountModelLister, caller string, record storedProviderConnection, forceRefresh bool) {
	c, err := desktopConnectionFor(record.OwnerUserID, record.ViaConnection)
	if err != nil {
		logOnChange("account_models|refused|server_connection_missing|"+provider+"|"+record.ID+"|"+caller,
			"[ACCOUNT_MODELS] event=refused provider=%s account=%s person=%s via=%s reason=server_connection_missing error=%v", provider, record.ID, caller, record.ViaConnection, err)
		http.Error(w, "The connected server is not available. Reconnect it in Settings.", http.StatusServiceUnavailable)
		return
	}
	serverName := friendlyServerName(c.Name, c.Server)
	query := url.Values{}
	query.Set("latest", "true")
	query.Set("connection_id", "global:"+provider)
	if forceRefresh {
		query.Set("refresh", "true")
	}
	endpoint := strings.TrimRight(c.Server, "/") + "/api/llm-config/providers/" + url.PathEscape(provider) + "/models?" + query.Encode()
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, endpoint, nil)
	if err != nil {
		logOnChange("account_models|refused|remote_request_invalid|"+provider+"|"+record.ID+"|"+caller,
			"[ACCOUNT_MODELS] event=refused provider=%s account=%s person=%s via=%s reason=remote_request_invalid error=%v", provider, record.ID, caller, record.ViaConnection, err)
		http.Error(w, "Could not load "+lister.name+" models from "+serverName+".", http.StatusServiceUnavailable)
		return
	}
	resp, err := desktopServerDo(desktopHTTPClient(), record.OwnerUserID, c, req)
	if err != nil {
		logOnChange("account_models|refused|remote_unreachable|"+provider+"|"+record.ID+"|"+caller,
			"[ACCOUNT_MODELS] event=refused provider=%s account=%s person=%s via=%s reason=remote_unreachable error=%v", provider, record.ID, caller, record.ViaConnection, err)
		http.Error(w, "Could not reach "+serverName+" to load "+lister.name+" models. Check your server connection.", http.StatusServiceUnavailable)
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		logOnChange("account_models|refused|remote_status|"+provider+"|"+record.ID+"|"+strconv.Itoa(resp.StatusCode),
			"[ACCOUNT_MODELS] event=refused provider=%s account=%s person=%s via=%s status=%d reason=remote_refused detail=%q", provider, record.ID, caller, record.ViaConnection, resp.StatusCode, safeProviderText(msg))
		if msg == "" {
			msg = lister.name + " models could not be loaded from " + serverName + "."
		}
		status := resp.StatusCode
		if status != http.StatusForbidden && status != http.StatusTooManyRequests {
			status = http.StatusServiceUnavailable
		}
		http.Error(w, msg, status)
		return
	}
	var remote dynamicModelsResponse
	if err := json.Unmarshal(body, &remote); err != nil {
		logOnChange("account_models|refused|remote_decode_failed|"+provider+"|"+record.ID+"|"+caller,
			"[ACCOUNT_MODELS] event=refused provider=%s account=%s person=%s via=%s reason=remote_decode_failed error=%v", provider, record.ID, caller, record.ViaConnection, err)
		http.Error(w, lister.name+" models from "+serverName+" could not be read. Try again.", http.StatusServiceUnavailable)
		return
	}
	if len(record.AllowedModels) > 0 {
		kept := make([]dynamicModelEntry, 0, len(remote.Models))
		for _, m := range remote.Models {
			if modelAllowed(record.AllowedModels, m.ModelID) {
				kept = append(kept, m)
			}
		}
		remote.Models = kept
	}
	logOnChange("account_models|via_server|"+provider+"|"+record.ID+"|"+remote.Source+"|"+strconv.Itoa(len(remote.Models)),
		"[ACCOUNT_MODELS] event=via_server provider=%s account=%s person=%s via=%s models=%d source=%s disabled=%v",
		provider, record.ID, caller, record.ViaConnection, len(remote.Models), remote.Source, remote.SelectionDisabled)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(remote)
}

var cursorModelVersion = regexp.MustCompile(`[0-9]+`)
var cursorModelParen = regexp.MustCompile(`\s*\(([^)]*)\)`)
var cursorModelEfforts = []string{"Extra High", "Minimal", "Medium", "None", "High", "Low", "Max"}

// cursorModelChoices groups the account's Cursor list (PLAT-872). Each model came as up to fourteen
// cards ("Claude Opus 5 1M Max Thinking Fast"); split the name into its family and variant so the
// picker shows one row per family with its variants as chips, and mark families with a newer version
// as older. Every entry keeps its exact runnable ID; nothing is invented.
func cursorModelChoices(models []dynamicModelEntry) []dynamicModelEntry {
	type familyInfo struct {
		key     string
		version []int
		notes   []string
	}
	families := map[string]*familyInfo{}
	newest := map[string][]int{}
	result := make([]dynamicModelEntry, 0, len(models))
	for _, model := range models {
		name := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
			if unicode.Is(unicode.Cf, r) {
				return -1
			}
			return r
		}, model.ModelName)), " ")
		var notes []string
		for _, m := range cursorModelParen.FindAllStringSubmatch(name, -1) {
			if note := strings.TrimSpace(m[1]); note != "" && !strings.Contains(strings.ToLower(note), "default") && !strings.Contains(strings.ToLower(note), "current") {
				notes = append(notes, note)
			}
		}
		name = strings.TrimSpace(cursorModelParen.ReplaceAllString(name, ""))
		name, effort, thinking, fast, long := splitCursorModelName(name)
		parts := []string{effort}
		if effort == "" {
			parts[0] = "Standard"
		}
		if thinking != "" {
			parts = append(parts, thinking)
		}
		if fast {
			parts = append(parts, "Fast")
		}
		model.Family, model.Variant = name, strings.Join(parts, " · ")
		if strings.EqualFold(model.ModelID, "auto") {
			model.Family, model.Variant = "Auto", ""
		}
		model.Group = cursorModelMaker(model.Family)
		info := families[model.Family]
		if info == nil {
			info = &familyInfo{key: strings.Trim(cursorModelVersion.ReplaceAllString(strings.ToLower(model.Family), ""), " .-")}
			for _, part := range cursorModelVersion.FindAllString(model.Family, -1) {
				n, _ := strconv.Atoi(part)
				info.version = append(info.version, n)
			}
			families[model.Family] = info
			if versionNewer(info.version, newest[info.key]) {
				newest[info.key] = info.version
			}
		}
		if long && !slices.Contains(info.notes, "1M context") {
			info.notes = append(info.notes, "1M context")
		}
		for _, note := range notes {
			if !slices.Contains(info.notes, note) {
				info.notes = append(info.notes, note)
			}
		}
		result = append(result, model)
	}
	for i := range result {
		info := families[result[i].Family]
		result[i].FamilyNote = strings.Join(info.notes, " · ")
		result[i].Older = versionNewer(newest[info.key], info.version)
	}
	return result
}

func versionNewer(a, b []int) bool {
	for i := 0; i < len(a) || i < len(b); i++ {
		x, y := 0, 0
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x > y
		}
	}
	return false
}

// splitCursorModelName peels the variant words off the end of a Cursor name:
// "Claude Opus 5 1M Max Thinking Fast" is family "Claude Opus 5", effort Max, Thinking, Fast, 1M context.
func splitCursorModelName(name string) (family, effort, thinking string, fast, long bool) {
	cut := func(suffix string) bool {
		if len(name) > len(suffix) && strings.EqualFold(name[len(name)-len(suffix)-1:], " "+suffix) {
			name = strings.TrimSpace(name[:len(name)-len(suffix)-1])
			return true
		}
		return false
	}
	for {
		switch {
		case cut("Fast"):
			fast = true
		case cut("No Thinking"):
			thinking = "No thinking"
		case cut("Thinking"):
			thinking = "Thinking"
		case cut("1M"):
			long = true
		default:
			found := false
			for _, e := range cursorModelEfforts {
				if effort == "" && cut(e) {
					effort, found = e, true
					break
				}
			}
			if !found {
				return name, effort, thinking, fast, long
			}
		}
	}
}

// cursorModelMaker is the company heading a Cursor family is listed under.
func cursorModelMaker(family string) string {
	first := strings.ToLower(strings.SplitN(family, " ", 2)[0])
	switch {
	case first == "auto" || first == "composer":
		return "Cursor"
	case first == "claude":
		return "Anthropic"
	case strings.HasPrefix(first, "gpt") || first == "codex":
		return "OpenAI"
	case first == "gemini":
		return "Google"
	case first == "grok":
		return "xAI"
	case first == "glm":
		return "Z.AI"
	case first == "kimi":
		return "Moonshot"
	case first == "deepseek":
		return "DeepSeek"
	}
	return strings.SplitN(family, " ", 2)[0]
}

func splitAgyModelName(name string) (family, variant string) {
	family = name
	if open := strings.LastIndex(name, " ("); open > 0 && strings.HasSuffix(name, ")") {
		return name[:open], name[open+2 : len(name)-1]
	}
	return family, ""
}

var (
	agyColumnSplitRe = regexp.MustCompile(`\s{2,}`)
	agyANSIEscapeRe  = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
)

func agyModelGroup(family string) string {
	if strings.EqualFold(strings.SplitN(family, " ", 2)[0], "orchestrator") {
		return "Google"
	}
	return cursorModelMaker(family)
}

// parseAgyModelList reads `agy models`: one "<id>\t<name>" (piped) or
// "<id>   <name>" (TTY) line per model the signed-in account may run, e.g.
// "gemini-4-neon-high\tGemini 4 Neon (High)" or "claude-opus-5-5-high\tClaude Opus 5.5 (High)".
// The name's parenthesis is the variant, so the picker shows one row per model
// with its levels as chips, under the company that makes it.
func parseAgyModelList(output string) []dynamicModelEntry {
	var models []dynamicModelEntry
	for _, rawLine := range strings.Split(output, "\n") {
		// Strip spinner updates overwritten with \r on TTY output.
		if cr := strings.LastIndexByte(rawLine, '\r'); cr >= 0 {
			rawLine = rawLine[cr+1:]
		}
		line := strings.TrimSpace(agyANSIEscapeRe.ReplaceAllString(rawLine, ""))
		if line == "" {
			continue
		}
		id, name, ok := strings.Cut(line, "\t")
		if !ok {
			parts := agyColumnSplitRe.Split(line, 2)
			if len(parts) == 2 {
				id, name, ok = parts[0], parts[1], true
			}
		}
		id, name = strings.TrimSpace(id), strings.TrimSpace(name)
		if !ok || id == "" || name == "" || strings.ContainsAny(id, " /") {
			continue
		}
		family, variant := splitAgyModelName(name)
		group := agyModelGroup(family)
		models = append(models, dynamicModelEntry{ModelID: id, ModelName: name, Family: family, Variant: variant, Group: group})
	}
	return models
}

// agyFallbackModels is the built-in Antigravity catalog, shown for reference
// when the account cannot list its own models.
func agyFallbackModels() []dynamicModelEntry {
	var models []dynamicModelEntry
	for _, m := range agycli.GetAllAgyCLIModels() {
		family, variant := splitAgyModelName(m.ModelName)
		models = append(models, dynamicModelEntry{ModelID: m.ModelID, ModelName: m.ModelName, Family: family, Variant: variant, Group: agyModelGroup(family)})
	}
	return models
}
