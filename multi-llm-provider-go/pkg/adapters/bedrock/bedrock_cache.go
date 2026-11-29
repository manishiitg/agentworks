package bedrock

import (
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
)

// bedrockSupportsPromptCaching reports whether the Bedrock Converse model ID
// accepts CachePoint blocks (Anthropic Claude and Amazon Nova families,
// including cross-region inference profile prefixes like us./eu./apac./global.).
func bedrockSupportsPromptCaching(modelID string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	return strings.Contains(lower, "anthropic.claude-") || strings.Contains(lower, "amazon.nova-")
}

// applyBedrockPromptCaching appends Bedrock Converse CachePoint blocks to
// system, tools, and up to two rolling user-role messages (staying within the
// 4-checkpoint Converse limit: 1 system + 1 tools + <=2 messages).
func applyBedrockPromptCaching(
	modelID string,
	system []types.SystemContentBlock,
	tools []types.Tool,
	messages []types.Message,
) ([]types.SystemContentBlock, []types.Tool, []types.Message) {
	if !bedrockSupportsPromptCaching(modelID) {
		return system, tools, messages
	}

	cachePoint := types.CachePointBlock{Type: types.CachePointTypeDefault}

	if len(system) > 0 {
		systemChars := 0
		for _, block := range system {
			if txt, ok := block.(*types.SystemContentBlockMemberText); ok {
				systemChars += len(txt.Value)
			}
		}
		if systemChars/4 >= 1024 || len(tools) > 0 {
			out := make([]types.SystemContentBlock, len(system), len(system)+1)
			copy(out, system)
			out = append(out, &types.SystemContentBlockMemberCachePoint{Value: cachePoint})
			system = out
		}
	}

	if len(tools) > 0 {
		out := make([]types.Tool, len(tools), len(tools)+1)
		copy(out, tools)
		out = append(out, &types.ToolMemberCachePoint{Value: cachePoint})
		tools = out
	}

	if len(messages) == 0 {
		return system, tools, messages
	}
	if len(messages) == 1 {
		msgChars := 0
		for _, block := range messages[0].Content {
			if txt, ok := block.(*types.ContentBlockMemberText); ok {
				msgChars += len(txt.Value)
			}
		}
		if msgChars/4 < 1024 {
			return system, tools, messages
		}
	}

	outMessages := make([]types.Message, len(messages))
	copy(outMessages, messages)
	placed := 0
	for i := len(outMessages) - 1; i >= 0 && placed < 2; i-- {
		if outMessages[i].Role != types.ConversationRoleUser || len(outMessages[i].Content) == 0 {
			continue
		}
		content := make([]types.ContentBlock, len(outMessages[i].Content), len(outMessages[i].Content)+1)
		copy(content, outMessages[i].Content)
		content = append(content, &types.ContentBlockMemberCachePoint{Value: cachePoint})
		outMessages[i].Content = content
		placed++
	}

	return system, tools, outMessages
}
