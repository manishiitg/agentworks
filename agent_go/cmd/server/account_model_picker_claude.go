package server

import (
	"context"
	"log"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/claudecode"
)

// listClaudeAccountModels lists the models the selected Claude account can run, from the Agent SDK's
// supportedModels() (#6808): no model turn, no saved session, only that account's environment.
var listClaudeAccountModels = func(ctx context.Context, target providerAccountTarget) ([]dynamicModelEntry, string, error) {
	models, raw, err := claudecode.ListAccountModels(ctx, nonInteractiveCLIEnv(target.Env))
	if err != nil {
		log.Printf("[ACCOUNT_MODELS] event=list_failed provider=claude-code account=%s reason=%s", target.ID, err)
		return nil, raw, err
	}
	entries := claudeAccountModelEntries(models)
	log.Printf("[ACCOUNT_MODELS] event=listed provider=claude-code account=%s offered=%d shown=%d", target.ID, len(models), len(entries))
	return entries, raw, nil
}

// claudeAccountModelEntries turns Claude's own list into picker models:
//   - one row per model ID (Claude lists aliases such as "default" and "opus" that run the same model);
//   - Claude Code's main menu models always, so a newly released model shows before our catalog knows it;
//   - its "more models" (older) entries only when our catalog still offers them, so retired models such as the
//     4.x family do not come back;
//   - our "claude-code" Auto choice first, which runs Claude's own default.
func claudeAccountModelEntries(models []claudecode.ClaudeAccountModel) []dynamicModelEntry {
	catalog := map[string]bool{}
	for _, meta := range providerModelMetadata("claude-code") {
		if meta != nil {
			catalog[strings.ToLower(strings.TrimSpace(meta.ModelID))] = true
		}
	}
	entries := []dynamicModelEntry{{ModelID: "claude-code"}}
	seen := map[string]bool{"claude-code": true}
	for _, model := range models {
		id := strings.TrimSpace(model.ResolvedModel)
		if id == "" {
			id = strings.TrimSpace(model.Value)
		}
		if model.Overflow && !catalog[strings.ToLower(id)] {
			continue // an older model the catalog no longer offers (decided on Claude's own ID, before any mapping)
		}
		id = claudecode.CurrentClaudeCodeModel(id) // a retired model in the main menu runs its replacement
		key := strings.ToLower(id)
		if !strings.HasPrefix(key, "claude-") || seen[key] {
			continue
		}
		seen[key] = true
		name := strings.TrimSpace(model.DisplayName)
		if strings.HasPrefix(strings.ToLower(name), "default") {
			name = "" // "Default (recommended)" names the alias, not the model; the catalog names it.
		}
		entries = append(entries, dynamicModelEntry{ModelID: id, ModelName: name, SupportsTools: true})
	}
	return entries
}
