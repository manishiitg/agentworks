package openai

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/packages/param"
)

// normalizePromptCacheKey returns a deterministic prompt_cache_key obeying
// OpenAI's 64-character maximum. Empty input returns "".
func normalizePromptCacheKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) <= 64 {
		return trimmed
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:])
}

// isNativeOpenAI reports whether this adapter talks directly to OpenAI (rather
// than OpenRouter or a third-party OpenAI-compatible provider). Require an
// explicit "openai" ProviderName so third-party compatible endpoints never
// receive an unknown prompt_cache_key parameter.
func (o *OpenAIAdapter) isNativeOpenAI(isOpenRouter bool) bool {
	if isOpenRouter {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(o.compatibility.ProviderName), "openai")
}

// openRouterUsesExplicitCacheControl reports whether an OpenRouter model routes
// to an upstream provider (Anthropic Claude or Google Gemini) that activates
// prompt caching from explicit cache_control breakpoints.
func openRouterUsesExplicitCacheControl(modelID string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	return strings.HasPrefix(lower, "anthropic/") || strings.HasPrefix(lower, "google/gemini")
}

func openRouterEphemeralTextPart(text string) openai.ChatCompletionContentPartTextParam {
	part := openai.ChatCompletionContentPartTextParam{Text: text}
	part.SetExtraFields(map[string]any{
		"cache_control": map[string]string{"type": "ephemeral"},
	})
	return part
}

// applyOpenRouterCacheControl injects ephemeral cache_control markers on the
// system message and up to two rolling user/tool turns for OpenRouter models
// whose upstream providers require explicit breakpoints.
func applyOpenRouterCacheControl(modelID string, messages []openai.ChatCompletionMessageParamUnion) []openai.ChatCompletionMessageParamUnion {
	if !openRouterUsesExplicitCacheControl(modelID) || len(messages) == 0 {
		return messages
	}

	out := make([]openai.ChatCompletionMessageParamUnion, len(messages))
	copy(out, messages)

	multiTurn := len(out) >= 2

	// 1. Mark only the last non-empty system message when multi-turn or large
	// enough to cache, so multiple system messages never push total breakpoints
	// past Anthropic's 4-breakpoint cap (1 system + <=2 turns <= 3).
	for i := len(out) - 1; i >= 0; i-- {
		if out[i].OfSystem == nil {
			continue
		}
		sys := *out[i].OfSystem
		marked := false
		if !param.IsOmitted(sys.Content.OfString) {
			text := sys.Content.OfString.Value
			if text != "" && (multiTurn || len(text)/4 >= 1024) {
				sys.Content = openai.ChatCompletionSystemMessageParamContentUnion{
					OfArrayOfContentParts: []openai.ChatCompletionContentPartTextParam{
						openRouterEphemeralTextPart(text),
					},
				}
				out[i].OfSystem = &sys
				marked = true
			}
		} else if len(sys.Content.OfArrayOfContentParts) > 0 {
			parts := append([]openai.ChatCompletionContentPartTextParam(nil), sys.Content.OfArrayOfContentParts...)
			for j := len(parts) - 1; j >= 0; j-- {
				if parts[j].Text != "" {
					parts[j] = openRouterEphemeralTextPart(parts[j].Text)
					sys.Content.OfArrayOfContentParts = parts
					out[i].OfSystem = &sys
					marked = true
					break
				}
			}
		}
		if marked {
			break
		}
	}

	// 2. Mark up to two rolling user or tool turns from the end so multi-turn
	// chats and tool loops cache the growing prefix.
	placed := 0
	for i := len(out) - 1; i >= 0 && placed < 2; i-- {
		switch {
		case out[i].OfUser != nil:
			user := *out[i].OfUser
			if !param.IsOmitted(user.Content.OfString) {
				text := user.Content.OfString.Value
				if text == "" || (!multiTurn && len(text)/4 < 1024) {
					continue
				}
				part := openRouterEphemeralTextPart(text)
				user.Content = openai.ChatCompletionUserMessageParamContentUnion{
					OfArrayOfContentParts: []openai.ChatCompletionContentPartUnionParam{
						{OfText: &part},
					},
				}
				out[i].OfUser = &user
				placed++
			} else if len(user.Content.OfArrayOfContentParts) > 0 {
				parts := append([]openai.ChatCompletionContentPartUnionParam(nil), user.Content.OfArrayOfContentParts...)
				marked := false
				for j := len(parts) - 1; j >= 0; j-- {
					if parts[j].OfText != nil && parts[j].OfText.Text != "" {
						if !multiTurn && len(parts[j].OfText.Text)/4 < 1024 {
							continue
						}
						part := openRouterEphemeralTextPart(parts[j].OfText.Text)
						parts[j] = openai.ChatCompletionContentPartUnionParam{OfText: &part}
						marked = true
						break
					}
				}
				if marked {
					user.Content.OfArrayOfContentParts = parts
					out[i].OfUser = &user
					placed++
				}
			}
		case out[i].OfTool != nil:
			toolMsg := *out[i].OfTool
			if !param.IsOmitted(toolMsg.Content.OfString) {
				text := toolMsg.Content.OfString.Value
				if text == "" {
					continue
				}
				toolMsg.Content = openai.ChatCompletionToolMessageParamContentUnion{
					OfArrayOfContentParts: []openai.ChatCompletionContentPartTextParam{
						openRouterEphemeralTextPart(text),
					},
				}
				out[i].OfTool = &toolMsg
				placed++
			} else if len(toolMsg.Content.OfArrayOfContentParts) > 0 {
				parts := append([]openai.ChatCompletionContentPartTextParam(nil), toolMsg.Content.OfArrayOfContentParts...)
				for j := len(parts) - 1; j >= 0; j-- {
					if parts[j].Text != "" {
						parts[j] = openRouterEphemeralTextPart(parts[j].Text)
						toolMsg.Content.OfArrayOfContentParts = parts
						out[i].OfTool = &toolMsg
						placed++
						break
					}
				}
			}
		}
	}

	return out
}
