package bedrock

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
)

func TestBedrockPromptCachingAddsCachePointsWithinLimit(t *testing.T) {
	sys := []types.SystemContentBlock{&types.SystemContentBlockMemberText{Value: "system instructions"}}
	tools := []types.Tool{&types.ToolMemberToolSpec{Value: types.ToolSpecification{}}}
	msgs := []types.Message{
		{Role: types.ConversationRoleUser, Content: []types.ContentBlock{&types.ContentBlockMemberText{Value: "u1"}}},
		{Role: types.ConversationRoleAssistant, Content: []types.ContentBlock{&types.ContentBlockMemberText{Value: "a1"}}},
		{Role: types.ConversationRoleUser, Content: []types.ContentBlock{&types.ContentBlockMemberText{Value: "u2"}}},
		{Role: types.ConversationRoleAssistant, Content: []types.ContentBlock{&types.ContentBlockMemberText{Value: "a2"}}},
		{Role: types.ConversationRoleUser, Content: []types.ContentBlock{&types.ContentBlockMemberText{Value: "u3"}}},
	}

	gotSys, gotTools, gotMsgs := applyBedrockPromptCaching("us.anthropic.claude-sonnet-4-5-20250929-v1:0", sys, tools, msgs)
	if len(gotSys) != 2 {
		t.Fatalf("expected system CachePoint appended, got len=%d", len(gotSys))
	}
	if _, ok := gotSys[1].(*types.SystemContentBlockMemberCachePoint); !ok {
		t.Fatalf("expected SystemContentBlockMemberCachePoint, got %T", gotSys[1])
	}
	if len(gotTools) != 2 {
		t.Fatalf("expected tool CachePoint appended, got len=%d", len(gotTools))
	}
	if _, ok := gotTools[1].(*types.ToolMemberCachePoint); !ok {
		t.Fatalf("expected ToolMemberCachePoint, got %T", gotTools[1])
	}

	msgCachePoints := 0
	for i, m := range gotMsgs {
		for _, b := range m.Content {
			if _, ok := b.(*types.ContentBlockMemberCachePoint); ok {
				msgCachePoints++
				if i != 2 && i != 4 {
					t.Fatalf("unexpected message CachePoint on index %d (want only latest 2 user turns 2 and 4)", i)
				}
			}
		}
	}
	if msgCachePoints != 2 {
		t.Fatalf("expected 2 rolling message CachePoints, got %d", msgCachePoints)
	}

	// Amazon Nova supports system & message cache points, but must NOT receive a tool CachePoint.
	nSys, nTools, nMsgs := applyBedrockPromptCaching("us.amazon.nova-pro-v1:0", sys, tools, msgs)
	if len(nSys) != 2 {
		t.Fatalf("expected Nova system CachePoint appended, got len=%d", len(nSys))
	}
	if len(nTools) != len(tools) {
		t.Fatalf("Nova must not receive a tool CachePoint, got len=%d", len(nTools))
	}
	if len(nMsgs[4].Content) != 2 {
		t.Fatalf("expected Nova user message CachePoint, got len=%d", len(nMsgs[4].Content))
	}

	// Unsupported models (including older Claude models without cachePoint support) must remain untouched.
	for _, modelID := range []string{
		"meta.llama3-3-70b-instruct-v1:0",
		"anthropic.claude-v2:1",
		"anthropic.claude-instant-v1",
		"anthropic.claude-3-opus-20240229-v1:0",
		"anthropic.claude-3-sonnet-20240229-v1:0",
	} {
		uSys, uTools, uMsgs := applyBedrockPromptCaching(modelID, sys, tools, msgs)
		if len(uSys) != len(sys) || len(uTools) != len(tools) || len(uMsgs[4].Content) != 1 {
			t.Fatalf("unsupported Bedrock model %q must not receive CachePoint blocks", modelID)
		}
	}
}
