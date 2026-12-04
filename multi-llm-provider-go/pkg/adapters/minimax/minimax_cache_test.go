package minimax

import (
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestMiniMaxPromptCachingBreakpoints(t *testing.T) {
	tools := convertTools([]llmtypes.Tool{
		{Type: "function", Function: &llmtypes.FunctionDefinition{Name: "tool_a", Description: "first"}},
		{Type: "function", Function: &llmtypes.FunctionDefinition{Name: "tool_b", Description: "second"}},
	})
	applyMiniMaxToolCacheBreakpoint(tools)
	if tools[0].OfTool.CacheControl.Type != "" {
		t.Fatalf("only the last tool should get cache_control, got %q on first tool", tools[0].OfTool.CacheControl.Type)
	}
	if tools[1].OfTool.CacheControl.Type != "ephemeral" {
		t.Fatalf("expected ephemeral cache_control on last tool, got %q", tools[1].OfTool.CacheControl.Type)
	}

	// Single short turn stays unmarked.
	shortMsgs := []anthropic.MessageParam{
		{Role: anthropic.MessageParamRoleUser, Content: []anthropic.ContentBlockParamUnion{anthropic.NewTextBlock("hi")}},
	}
	applyMiniMaxMessageCacheBreakpoints(shortMsgs)
	if shortMsgs[0].Content[0].OfText.CacheControl.Type != "" {
		t.Fatal("single short user turn should not receive cache_control")
	}

	// Multi-turn + tool_result: only the latest 2 user-role messages are marked (<=4 total with system + tools).
	msgs := []anthropic.MessageParam{
		{Role: anthropic.MessageParamRoleUser, Content: []anthropic.ContentBlockParamUnion{anthropic.NewTextBlock("u1")}},
		{Role: anthropic.MessageParamRoleAssistant, Content: []anthropic.ContentBlockParamUnion{anthropic.NewTextBlock("a1")}},
		{Role: anthropic.MessageParamRoleUser, Content: []anthropic.ContentBlockParamUnion{anthropic.NewTextBlock("u2")}},
		{Role: anthropic.MessageParamRoleAssistant, Content: []anthropic.ContentBlockParamUnion{anthropic.NewTextBlock("a2")}},
		{Role: anthropic.MessageParamRoleUser, Content: []anthropic.ContentBlockParamUnion{anthropic.NewToolResultBlock("call-1", "output", false)}},
	}
	applyMiniMaxMessageCacheBreakpoints(msgs)
	if msgs[0].Content[0].OfText.CacheControl.Type != "" {
		t.Fatal("oldest user turn must not receive cache_control")
	}
	if msgs[2].Content[0].OfText.CacheControl.Type != "ephemeral" {
		t.Fatalf("second-latest user turn expected ephemeral, got %q", msgs[2].Content[0].OfText.CacheControl.Type)
	}
	if msgs[4].Content[0].OfToolResult.CacheControl.Type != "ephemeral" {
		t.Fatalf("latest tool_result turn expected ephemeral, got %q", msgs[4].Content[0].OfToolResult.CacheControl.Type)
	}
}
