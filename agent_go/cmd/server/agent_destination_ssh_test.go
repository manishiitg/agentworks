package server

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestMachineConversationOmitsToolAndSystemContext(t *testing.T) {
	history := []llmtypes.MessageContent{
		{Role: "system", Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "private"}}},
		{Role: "user", Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "question"}}},
		{Role: "tool", Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "private"}}},
		{Role: "assistant", Parts: []llmtypes.ContentPart{llmtypes.ToolCall{ID: "private"}, llmtypes.TextContent{Text: "answer"}}},
	}
	kept := machineConversation(history)
	body, err := json.Marshal(kept)
	if err != nil || len(kept) != 2 || kept[0].Role != "user" || kept[1].Role != "assistant" || strings.Contains(string(body), "private") {
		t.Fatal("machine transfer should carry only conversation text in order")
	}
}

func TestMachineContinuationRequiresLocalWriteAndRun(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("personal SSH receiver is Linux")
	}
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	token := &accesstokens.Token{CrewIDs: []string{"target"}, Scopes: []string{"crews:write"}}
	claims := &UserClaims{UserID: "owner", AccessToken: token}
	if machineContinuationAllowed(claims, "target") {
		t.Fatal("writing files does not grant a turn")
	}
	token.Scopes = append(token.Scopes, "crews:run")
	if !machineContinuationAllowed(claims, "target") || machineContinuationAllowed(claims, "other") {
		t.Fatal("expected a project-scoped machine handoff")
	}
	t.Setenv("MULTI_USER_MODE", "true")
	if machineContinuationAllowed(claims, "target") {
		t.Fatal("machine route must not bypass online admission")
	}
}
