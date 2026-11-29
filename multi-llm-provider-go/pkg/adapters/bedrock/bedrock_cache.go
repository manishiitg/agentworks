package bedrock

import (
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
)

// bedrockIsCacheableClaude reports whether a Bedrock Anthropic Claude model ID
// supports Converse CachePoint blocks (3.5 Haiku, 3.7 Sonnet, and 4.x/5.x).
// Older Claude models (Claude 2, Instant, 3 Opus/Sonnet/Haiku) reject cachePoint.
func bedrockIsCacheableClaude(modelID string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	if !strings.Contains(lower, "anthropic.claude-") {
		return false
	}
	for _, token := range []string{
		"claude-3-5-haiku",
		"claude-3.5-haiku",
		"claude-3-7-sonnet",
		"claude-3.7-sonnet",
		"claude-opus-4",
		"claude-sonnet-4",
		"claude-haiku-4",
		"claude-4",
		"claude-opus-5",
		"claude-sonnet-5",
		"claude-haiku-5",
		"claude-5",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

// bedrockIsCacheableNova reports whether a Bedrock Amazon Nova text model ID
// supports Converse CachePoint blocks (system and messages; Nova rejects tool cachePoints).
func bedrockIsCacheableNova(modelID string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	for _, token := range []string{
		"amazon.nova-micro",
		"amazon.nova-lite",
		"amazon.nova-pro",
		"amazon.nova-premier",
		"amazon.nova-2-",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

// bedrockSupportsPromptCaching reports whether the Bedrock Converse model ID
// accepts CachePoint blocks.
func bedrockSupportsPromptCaching(modelID string) bool {
	return bedrockIsCacheableClaude(modelID) || bedrockIsCacheableNova(modelID)
}

// applyBedrockPromptCaching appends Bedrock Converse CachePoint blocks to
// system, tools (Claude only), and up to two rolling user-role messages
// (staying within the 4-checkpoint Converse limit: 1 system + 1 tools + <=2 messages).
func applyBedrockPromptCaching(
	modelID string,
	system []types.SystemContentBlock,
	tools []types.Tool,
	messages []types.Message,
) ([]types.SystemContentBlock, []types.Tool, []types.Message) {
	isClaude := bedrockIsCacheableClaude(modelID)
	isNova := !isClaude && bedrockIsCacheableNova(modelID)
	if !isClaude && !isNova {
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

	// Amazon Nova rejects CachePoint blocks in toolConfig.tools; attach only for Claude.
	if len(tools) > 0 && isClaude {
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
