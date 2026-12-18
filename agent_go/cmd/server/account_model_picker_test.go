package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// PLAT-872: a paid Cursor account lists 270 models, each family as up to twenty
// cards. Group by family with variant chips, keep every exact ID, fold older versions.
func TestCursorPickerGroupsFamiliesAndVariants(t *testing.T) {
	models, _ := parseCursorModelList(`Available models
auto - Auto (current, default)
claude-opus-5-1m-max-thinking-fast - Claude Opus 5 1M Max Thinking Fast
claude-opus-5-1m - Claude Opus 5 1M
claude-opus-4-8-1m-extra-high - Claude Opus 4.8 1M Extra High
claude-fable-5-1-1m-low - Claude Fable 5.1 1M Low (NO ZDR)
grok-4.10-medium-fast - Grok 4.10  Medium Fast​​
grok-4.9-medium - Grok 4.9 Medium
`)
	got := cursorModelChoices(models)
	type row struct {
		id, group, family, variant, note string
		older                            bool
	}
	var rows []row
	for _, m := range got {
		rows = append(rows, row{m.ModelID, m.Group, m.Family, m.Variant, m.FamilyNote, m.Older})
	}
	want := []row{
		{"auto", "Cursor", "Auto", "", "", false},
		{"claude-opus-5-1m-max-thinking-fast", "Anthropic", "Claude Opus 5", "Max · Thinking · Fast", "1M context", false},
		{"claude-opus-5-1m", "Anthropic", "Claude Opus 5", "Standard", "1M context", false},
		{"claude-opus-4-8-1m-extra-high", "Anthropic", "Claude Opus 4.8", "Extra High", "1M context", true},
		{"claude-fable-5-1-1m-low", "Anthropic", "Claude Fable 5.1", "Low", "1M context · NO ZDR", false},
		{"grok-4.10-medium-fast", "xAI", "Grok 4.10", "Medium · Fast", "", false},
		{"grok-4.9-medium", "xAI", "Grok 4.9", "Medium", "", true},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("choices =\n%+v\nwant\n%+v", rows, want)
	}
	if !got[0].IsDefault {
		t.Fatal("Auto lost its default mark")
	}
}

// PLAT-387/872: discover the selected login only; another person's catalog
// must be refused before running the CLI. The fake is only the CLI boundary.
func TestCursorPickerUsesAuthorizedAccountInventory(t *testing.T) {
	env := newProviderAccountsEnv(t, "")
	a := env.addAccount(t, "alice", map[string]interface{}{"provider": "cursor-cli", "display_name": "First", "credential": "test-first-key"})
	b := env.addAccount(t, "alice", map[string]interface{}{"provider": "cursor-cli", "display_name": "Second", "credential": "test-second-key"})
	bin := t.TempDir()
	script := `#!/bin/sh
if [ -n "$CURSOR_AUTH_TOKEN" ]; then exit 10; fi
case "$CURSOR_API_KEY" in
 test-first-key) printf 'first-2 - First 2\nfirst-3 - First 3\n';;
 test-second-key) printf 'second-1 - Second 1\n';;
 *) exit 11;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "cursor-agent"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	sdk := filepath.Join(bin, "sdk.cjs")
	if err := os.WriteFile(sdk, []byte(`exports.Cursor={models:{list:async()=>{
 if(process.env.CURSOR_AUTH_TOKEN)throw Error('ambient credential');
 const ids=process.env.CURSOR_API_KEY==='test-first-key'?['first-2','first-3']:process.env.CURSOR_API_KEY==='test-second-key'?['second-1']:[];
 return ids.map(id=>({id,displayName:id}));
 }}};`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CURSOR_SDK_PATH", sdk)
	t.Setenv("CURSOR_AUTH_TOKEN", "ambient-token-must-not-reach-private-account")
	for _, transport := range []string{"sdk", "acp"} {
		t.Setenv("CURSOR_CLI_TRANSPORT", transport)

		for _, tc := range []struct {
			user, id, want string
			status         int
		}{
			{"alice", a.ID, "first-2,first-3", http.StatusOK},
			{"alice", b.ID, "second-1", http.StatusOK},
			{"bob", a.ID, "", http.StatusForbidden},
		} {
			w := env.do(t, env.api.handleGetProviderModels, http.MethodGet, "/models?latest=true&connection_id="+tc.id, tc.user, nil, map[string]string{"provider": "cursor-cli"})
			if w.Code != tc.status {
				t.Fatalf("%s account %s: HTTP %d: %s", tc.user, tc.id, w.Code, w.Body.String())
			}
			if tc.status == http.StatusOK {
				var response dynamicModelsResponse
				if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
					t.Fatal(err)
				}
				var ids []string
				for _, m := range response.Models {
					ids = append(ids, m.ModelID)
				}
				if strings.Join(ids, ",") != tc.want {
					t.Fatalf("wrong account inventory: %+v", response.Models)
				}
			}
		}
	}
	// PLAT-872-64: a signed-out SDK keeps only this account's previous catalog,
	// visibly disabled; another caller still cannot read it.
	t.Setenv("CURSOR_CLI_TRANSPORT", "sdk")
	if err := os.WriteFile(sdk, []byte(`exports.Cursor={models:{list:async()=>{throw Error('sign in again')}}};`), 0600); err != nil {
		t.Fatal(err)
	}
	// Lists are reused for a few minutes; let them run out so the signed-out account is asked again.
	accountModelCatalog.Lock()
	for key := range accountModelCatalog.fetched {
		accountModelCatalog.fetched[key] = time.Time{}
	}
	accountModelCatalog.Unlock()
	for _, tc := range []struct {
		user, id, want string
		status         int
	}{
		{"alice", a.ID, "first-2", http.StatusOK},
		{"alice", b.ID, "second-1", http.StatusOK},
		{"bob", a.ID, "", http.StatusForbidden},
	} {
		w := env.do(t, env.api.handleGetProviderModels, http.MethodGet, "/models?latest=true&connection_id="+tc.id, tc.user, nil, map[string]string{"provider": "cursor-cli"})
		if w.Code != tc.status {
			t.Fatalf("signed-out catalog status: %d", w.Code)
		}
		if w.Code != http.StatusOK {
			continue
		}
		var response dynamicModelsResponse
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if !response.SelectionDisabled || response.Error == "" || response.Source != "account_cache" || len(response.Models) == 0 || response.Models[0].ModelID != tc.want {
			t.Fatalf("wrong display-only catalog: %+v", response)
		}
	}
}

// `agy models` output: a status line, then "<id>\t<name>" (piped) or
// space-aligned columns (TTY) per model the signed-in account may run.
func TestAgyPickerReadsAccountModelList(t *testing.T) {
	models := parseAgyModelList(
		"Fetching available models...\n" +
			"gemini-4-neon-high\tGemini 4 Neon (High)\n" +
			"gemini-pro-orchestrator-neon\tOrchestrator (Neon)\n" +
			"\r⠙ Fetching available models...\rclaude-opus-5-5-low            Claude Opus 5.5 (Low)\n" +
			"claude-sonnet-5-5-high         Claude Sonnet 5.5 (High)\n",
	)
	var got []string
	for _, m := range models {
		got = append(got, m.ModelID+"|"+m.Family+"|"+m.Variant+"|"+m.Group)
	}
	want := []string{
		"gemini-4-neon-high|Gemini 4 Neon|High|Google",
		"gemini-pro-orchestrator-neon|Orchestrator|Neon|Google",
		"claude-opus-5-5-low|Claude Opus 5.5|Low|Anthropic",
		"claude-sonnet-5-5-high|Claude Sonnet 5.5|High|Anthropic",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("agy models parsed as %v", got)
	}
}

// #6808 parity: both fallback and live `agy models` entries (including Claude
// and Orchestrator slugs, plus unknown future slugs) carry pricing, context
// windows, groups, and family/variant metadata.
func TestAgyPickerEnrichesLiveAndFallbackModels(t *testing.T) {
	lister := accountModelListers["agy-cli"]
	fallback := lister.fallbackModels("agy-cli")
	if len(fallback) == 0 {
		t.Fatal("agy fallback models empty")
	}
	groups := map[string]int{}
	for _, m := range fallback {
		wantGroup := "Google"
		if strings.HasPrefix(m.ModelID, "claude-") {
			wantGroup = "Anthropic"
		}
		if m.Group != wantGroup || m.Family == "" || m.Variant == "" || !m.SupportsTools || m.ContextWindow <= 0 || m.CostInput <= 0 || m.CostOutput <= 0 {
			t.Fatalf("fallback model missing enriched fields or wrong group (want %s): %+v", wantGroup, m)
		}
		groups[m.Group]++
	}
	if groups["Google"] == 0 || groups["Anthropic"] == 0 {
		t.Fatalf("expected both Google and Anthropic models in agy fallback, got groups=%v", groups)
	}

	raw := "Fetching available models...\n" +
		"gemini-4-neon-xhigh\tGemini 4 Neon (XHigh)\n" +
		"gemini-helium-xhigh\tGemini Helium (XHigh)\n" +
		"gemini-pro-orchestrator-neon\tOrchestrator (Neon)\n" +
		"claude-opus-5-5-high\tClaude Opus 5.5 (High)\n" +
		"gemini-future-ultra-high\tGemini Future Ultra (High)\n"
	live := enrichDynamicModelsFromCatalog("agy-cli", lister.name, parseAgyModelList(raw))
	byID := map[string]dynamicModelEntry{}
	for _, m := range live {
		byID[m.ModelID] = m
	}
	for _, id := range []string{"gemini-4-neon-xhigh", "gemini-helium-xhigh", "gemini-pro-orchestrator-neon", "claude-opus-5-5-high"} {
		m, ok := byID[id]
		if !ok {
			t.Fatalf("missing live model %s", id)
		}
		if !m.SupportsTools || m.ContextWindow <= 0 || m.CostInput <= 0 || m.CostOutput <= 0 {
			t.Fatalf("live model %s not dynamically enriched: %+v", id, m)
		}
	}
	future, ok := byID["gemini-future-ultra-high"]
	if !ok || future.Family != "Gemini Future Ultra" || future.Variant != "High" || future.Group != "Google" || !future.SupportsTools {
		t.Fatalf("unknown future model dropped or malformed: %+v", future)
	}
}

// #6808: the Allowed models editor (dynamic list, no account choice) once ran its own cursor-agent
// with the server's bare environment and no pricing; it must read the shared account through the
// same lister and cache as the account picker.
func TestCursorAllowedModelsUsesSharedAccountLister(t *testing.T) {
	newProviderAccountsEnv(t, "")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "cursor-agent"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	orig := accountModelListers["cursor-cli"]
	calls := 0
	lister := orig
	lister.cacheTag = "test-list"
	lister.list = func(_ context.Context, target providerAccountTarget) ([]dynamicModelEntry, string, error) {
		calls++
		if target.ID != "global:cursor-cli" || !target.Server {
			t.Errorf("listed %q server=%v, want the shared server account", target.ID, target.Server)
		}
		return []dynamicModelEntry{{ModelID: "new-cursor-model", ModelName: "New Cursor Model"}}, "", nil
	}
	accountModelListers["cursor-cli"] = lister
	reset := func() {
		accountModelCatalog.Lock()
		accountModelCatalog.models = make(map[string][]dynamicModelEntry)
		accountModelCatalog.fetched = make(map[string]time.Time)
		accountModelCatalog.diskEntries = make(map[string]persistedAccountModelEntry)
		accountModelCatalog.Unlock()
	}
	reset()
	t.Cleanup(func() { accountModelListers["cursor-cli"] = orig; reset() })

	resp := fetchCursorCLIModels()
	if resp.Source != "cli_account" || len(resp.Models) != 1 || resp.Models[0].ModelID != "new-cursor-model" {
		t.Fatalf("fetchCursorCLIModels = source %q models %+v, want the shared account's live list", resp.Source, resp.Models)
	}
	if got := cachedAccountModelsForProvider("cursor-cli"); len(got) != 1 || got[0].ModelID != "new-cursor-model" {
		t.Fatalf("shared account cache = %+v, want the listed model stored for the picker", got)
	}
	fetchCursorCLIModels()
	if calls != 1 {
		t.Fatalf("lister ran %d times, want 1 (second call reads the shared cache)", calls)
	}
}
