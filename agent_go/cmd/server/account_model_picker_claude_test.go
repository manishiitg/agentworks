package server

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/claudecode"
)

// #6808: Claude's own list (Agent SDK supportedModels, as returned for a subscription account) becomes the picker:
// a new main-menu model shows before the catalog knows it, catalog models get pricing, aliases collapse, and older
// "more models" entries the catalog no longer offers (the retired 4.x family) do not come back.
func TestClaudeAccountModelsFromSupportedModels(t *testing.T) {
	live := []claudecode.ClaudeAccountModel{
		{Value: "default", ResolvedModel: "claude-opus-5-5", DisplayName: "Default (recommended)"},
		{Value: "opus", ResolvedModel: "claude-opus-5-5", DisplayName: "Opus 5.5"},
		{Value: "claude-opus-6", ResolvedModel: "claude-opus-6", DisplayName: "Opus 6"},
		{Value: "sonnet", ResolvedModel: "claude-sonnet-5-5", DisplayName: "Sonnet 5.5"},
		{Value: "claude-fable-5-1", ResolvedModel: "claude-fable-5-1", DisplayName: "Fable 5.1", Overflow: true},
		{Value: "claude-opus-4-8", ResolvedModel: "claude-opus-4-8", DisplayName: "Opus 4.8", Overflow: true},
		{Value: "claude-haiku-4-5-20251001", ResolvedModel: "claude-haiku-4-5-20251001", DisplayName: "Haiku 4.5", Overflow: true},
	}
	models := enrichDynamicModelsFromCatalog("claude-code", "Claude Code", claudeAccountModelEntries(live))
	var ids []string
	byID := map[string]dynamicModelEntry{}
	for _, m := range models {
		ids = append(ids, m.ModelID)
		byID[m.ModelID] = m
	}
	if got, want := strings.Join(ids, ","), "claude-code,claude-opus-5-5,claude-opus-6,claude-sonnet-5-5,claude-fable-5-1"; got != want {
		t.Fatalf("models = %s, want %s", got, want)
	}
	if m := byID["claude-opus-5-5"]; m.CostInput == 0 || m.ContextWindow == 0 || strings.HasPrefix(m.ModelName, "Default") {
		t.Fatalf("catalog model not enriched from the catalog: %+v", m)
	}
	if m := byID["claude-opus-6"]; m.ModelName != "Opus 6" || m.Group != "Claude Code" {
		t.Fatalf("new model not passed through with Claude's name: %+v", m)
	}
}

// A failed list (no SDK, signed out, timeout) leaves the picker on the code catalog, without retired models.
func TestClaudeAccountModelsFallBackToCatalogOnError(t *testing.T) {
	original := listClaudeAccountModels
	t.Cleanup(func() { listClaudeAccountModels = original })
	listClaudeAccountModels = func(context.Context, providerAccountTarget) ([]dynamicModelEntry, string, error) {
		return nil, "", errors.New("timeout")
	}
	lister := accountModelListers["claude-code"]
	if _, _, err := lister.fetch(context.Background(), "claude-code", providerAccountTarget{ID: "global:claude-code"}, providerSetupCommand{}); err == nil {
		t.Fatal("a failed list must report its error so the shared layer falls back")
	}
	fallback := lister.fallbackModels("claude-code")
	if len(fallback) == 0 {
		t.Fatal("no catalog fallback for Claude")
	}
	for _, m := range fallback {
		if strings.Contains(m.ModelID, "-4-") {
			t.Fatalf("fallback offers a retired model: %s", m.ModelID)
		}
	}
}
