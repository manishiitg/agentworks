package anthropic

import (
	"testing"

	"github.com/anthropics/anthropic-sdk-go"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestAnthropicPromptCachingBreakpointsToolsAndMultiTurnToolLoop(t *testing.T) {
	ttl := anthropicCacheTTL(nil)
	if ttl != anthropic.CacheControlEphemeralTTLTTL5m {
		t.Fatalf("default ttl = %q, want 5m", ttl)
	}

	tools := convertTools([]llmtypes.Tool{
		{Type: "function", Function: &llmtypes.FunctionDefinition{Name: "alpha", Description: "first"}},
		{Type: "function", Function: &llmtypes.FunctionDefinition{Name: "beta", Description: "second"}},
	})
	applyAnthropicToolCacheBreakpoint(tools, ttl)
	if tools[0].OfTool.CacheControl.Type != "" {
		t.Fatal("only the final tool should carry cache_control")
	}
	if tools[1].OfTool.CacheControl.Type != "ephemeral" {
		t.Fatalf("final tool cache_control = %+v, want ephemeral", tools[1].OfTool.CacheControl)
	}

	// Simulate a multi-turn tool loop: user -> assistant(tool_use) -> tool_result -> assistant -> tool_result.
	msgs, _ := convertMessages([]llmtypes.MessageContent{
		{Role: llmtypes.ChatMessageTypeHuman, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "first prompt"}}},
		{Role: llmtypes.ChatMessageTypeAI, Parts: []llmtypes.ContentPart{llmtypes.ToolCall{ID: "t1", FunctionCall: &llmtypes.FunctionCall{Name: "alpha", Arguments: "{}"}}}},
		{Role: llmtypes.ChatMessageTypeTool, Parts: []llmtypes.ContentPart{llmtypes.ToolCallResponse{ToolCallID: "t1", Content: "res1"}}},
		{Role: llmtypes.ChatMessageTypeAI, Parts: []llmtypes.ContentPart{llmtypes.ToolCall{ID: "t2", FunctionCall: &llmtypes.FunctionCall{Name: "beta", Arguments: "{}"}}}},
		{Role: llmtypes.ChatMessageTypeTool, Parts: []llmtypes.ContentPart{llmtypes.ToolCallResponse{ToolCallID: "t2", Content: "res2"}}},
	})
	applyAnthropicMessageCacheBreakpoints(msgs, ttl)

	marked := 0
	for i, m := range msgs {
		for _, b := range m.Content {
			if cc := contentBlockCacheControl(b); cc != nil && cc.Type == "ephemeral" {
				marked++
				if i != 2 && i != 4 {
					t.Fatalf("unexpected breakpoint on message %d (want only latest 2 user/tool turns 2 and 4)", i)
				}
			}
		}
	}
	if marked != 2 {
		t.Fatalf("expected 2 rolling message breakpoints across tool loop, got %d", marked)
	}
}

func TestAnthropicPromptCachingSkipsEmptyTextAndHonors1hTTL(t *testing.T) {
	opts := &llmtypes.CallOptions{Metadata: &llmtypes.Metadata{Custom: map[string]interface{}{"anthropic_cache_ttl": "1h"}}}
	ttl := anthropicCacheTTL(opts)
	if ttl != anthropic.CacheControlEphemeralTTLTTL1h {
		t.Fatalf("1h ttl = %q, want 1h", ttl)
	}

	msgs := []anthropic.MessageParam{
		{Role: anthropic.MessageParamRoleUser, Content: []anthropic.ContentBlockParamUnion{anthropic.NewTextBlock("non-empty")}},
		{Role: anthropic.MessageParamRoleAssistant, Content: []anthropic.ContentBlockParamUnion{anthropic.NewTextBlock("ok")}},
		{Role: anthropic.MessageParamRoleUser, Content: []anthropic.ContentBlockParamUnion{anthropic.NewTextBlock("")}},
	}
	applyAnthropicMessageCacheBreakpoints(msgs, ttl)
	if msgs[2].Content[0].OfText.CacheControl.Type != "" {
		t.Fatal("empty text block must never receive cache_control")
	}
	if msgs[0].Content[0].OfText.CacheControl.TTL != anthropic.CacheControlEphemeralTTLTTL1h {
		t.Fatalf("expected 1h ttl on non-empty user block, got %q", msgs[0].Content[0].OfText.CacheControl.TTL)
	}
	tokens := buildAnthropicBetaTokens(anthropic.MessageNewParams{Messages: msgs}, opts)
	if !contains(tokens, betaExtendedCacheTTL) {
		t.Fatalf("expected %s beta token for 1h ttl, got %v", betaExtendedCacheTTL, tokens)
	}
}
