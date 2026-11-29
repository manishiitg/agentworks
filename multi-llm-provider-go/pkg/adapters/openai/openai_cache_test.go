package openai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"
)

func TestNormalizePromptCacheKey(t *testing.T) {
	if got := normalizePromptCacheKey("   "); got != "" {
		t.Fatalf("blank key = %q, want empty", got)
	}
	if got := normalizePromptCacheKey("session-123"); got != "session-123" {
		t.Fatalf("short key = %q, want session-123", got)
	}
	longKey := strings.Repeat("x", 100)
	got1 := normalizePromptCacheKey(longKey)
	got2 := normalizePromptCacheKey(longKey)
	if len(got1) != 64 || got1 != got2 {
		t.Fatalf("long key must deterministically hash to 64 chars, got len=%d (%q vs %q)", len(got1), got1, got2)
	}
}

func TestOpenRouterExplicitCacheControl(t *testing.T) {
	msgs := []openai.ChatCompletionMessageParamUnion{
		openai.SystemMessage("You are a helpful assistant."),
		openai.UserMessage("first"),
		openai.AssistantMessage("calling tool"),
		openai.ToolMessage("tool output", "call-1"),
	}

	cached := applyOpenRouterCacheControl("anthropic/claude-sonnet-4.5", msgs)
	raw, err := json.Marshal(cached)
	if err != nil {
		t.Fatalf("marshal cached messages: %v", err)
	}
	count := strings.Count(string(raw), `"cache_control":{"type":"ephemeral"}`)
	if count != 3 {
		t.Fatalf("expected 3 cache_control markers (system + user + tool), got %d in %s", count, string(raw))
	}

	// Non-Anthropic/Gemini OpenRouter models should stay unchanged.
	unchanged := applyOpenRouterCacheControl("openai/gpt-5", msgs)
	rawUnchanged, err := json.Marshal(unchanged)
	if err != nil {
		t.Fatalf("marshal unchanged messages: %v", err)
	}
	if strings.Contains(string(rawUnchanged), "cache_control") {
		t.Fatalf("did not expect cache_control on openai/gpt-5: %s", string(rawUnchanged))
	}
}
