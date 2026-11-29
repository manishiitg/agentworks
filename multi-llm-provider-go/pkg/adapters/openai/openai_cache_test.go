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

	// Multiple system messages: only the last system message may be marked so
	// total breakpoints stay within Anthropic's 4-breakpoint cap (<=3 here).
	multiSys := []openai.ChatCompletionMessageParamUnion{
		openai.SystemMessage("System part 1."),
		openai.SystemMessage("System part 2."),
		openai.SystemMessage("System part 3."),
		openai.UserMessage("first"),
		openai.AssistantMessage("calling tool"),
		openai.ToolMessage("tool output", "call-1"),
	}
	cachedMulti := applyOpenRouterCacheControl("anthropic/claude-sonnet-4.5", multiSys)
	rawMulti, err := json.Marshal(cachedMulti)
	if err != nil {
		t.Fatalf("marshal multi-system cached messages: %v", err)
	}
	if got := strings.Count(string(rawMulti), `"cache_control":{"type":"ephemeral"}`); got != 3 {
		t.Fatalf("expected 3 cache_control markers (only last system + 2 turns), got %d in %s", got, string(rawMulti))
	}
	rawFirstSys, _ := json.Marshal(cachedMulti[0])
	rawSecondSys, _ := json.Marshal(cachedMulti[1])
	rawThirdSys, _ := json.Marshal(cachedMulti[2])
	if strings.Contains(string(rawFirstSys), "cache_control") || strings.Contains(string(rawSecondSys), "cache_control") {
		t.Fatalf("earlier system messages must not be marked: sys0=%s sys1=%s", string(rawFirstSys), string(rawSecondSys))
	}
	if !strings.Contains(string(rawThirdSys), "cache_control") {
		t.Fatalf("last system message must be marked: sys2=%s", string(rawThirdSys))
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

func TestIsNativeOpenAI(t *testing.T) {
	native := &OpenAIAdapter{compatibility: OpenAICompatibilityConfig{ProviderName: "openai"}}
	if !native.isNativeOpenAI(false) {
		t.Fatal("expected native openai adapter to report isNativeOpenAI=true")
	}
	if native.isNativeOpenAI(true) {
		t.Fatal("openrouter must report isNativeOpenAI=false")
	}
	for _, name := range []string{"", "z-ai", "kimi", "openrouter", "vllm", "deepseek"} {
		a := &OpenAIAdapter{compatibility: OpenAICompatibilityConfig{ProviderName: name}}
		if a.isNativeOpenAI(false) {
			t.Fatalf("ProviderName=%q must report isNativeOpenAI=false", name)
		}
	}
}
