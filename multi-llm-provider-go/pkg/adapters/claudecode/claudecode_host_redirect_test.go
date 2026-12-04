package claudecode

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// A worker chat's question goes to its parent (#5592): Claude is told what the host said to do, not that no person
// is attending, for a question, a plan and a command alike.
func TestClaudeGetsHostRedirectText(t *testing.T) {
	const text = "Release planner has your question. End your turn now."
	ctx := llmtypes.WithCodingAgentQuestionHandler(context.Background(), "claude-code", "chat", func(context.Context, map[string]any) (string, error) {
		return "", llmtypes.HostRedirect{Text: text}
	})
	for tool, input := range map[string]string{
		"AskUserQuestion": `{"questions":[{"question":"Which branch?","options":[{"label":"main"}]}]}`,
		"ExitPlanMode":    `{"plan":"1. Do it"}`,
		"Bash":            `{"command":"rm -rf build"}`,
	} {
		got := claudeSDKPermission(ctx, tool, json.RawMessage(input))
		if got["behavior"] != "deny" || got["message"] != text {
			t.Fatalf("%s: got %v", tool, got)
		}
	}
}
