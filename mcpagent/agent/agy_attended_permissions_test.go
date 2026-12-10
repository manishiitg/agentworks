package mcpagent

import (
	"testing"

	"github.com/manishiitg/mcpagent/llm"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/agycli"
)

// #6883 / #6887: Agy's attended-turn option must be true ONLY when a person is
// truly attending an interactive ACP turn (userAnswersNativeQuestions), never
// for unattended worker/agent-message/schedule turns or structured exec turns.
func TestAgyAttendedTurnOptionRespectsUserAttendance(t *testing.T) {
	t.Setenv("MCP_BRIDGE_BINARY", "/usr/local/bin/mcpbridge")
	t.Setenv("MCP_API_URL", "http://localhost:8080")
	t.Setenv("MCP_API_TOKEN", "test-token")
	t.Setenv(agycli.AgyTransportEnv, "acp")
	for _, tc := range []struct {
		name       string
		persistent bool
		attended   bool
		toolsMode  string
		want       string
	}{
		{"attended_interactive_full", true, true, codingAgentToolsFull, "true"},
		{"unattended_worker_full", true, false, codingAgentToolsFull, "false"},
		{"non_interactive_exec_full", false, true, codingAgentToolsFull, "false"},
		{"unattended_mcp_only", true, false, codingAgentToolsMCPOnly, "false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := bridgeTestAgent()
			a.provider = llm.ProviderAgyCLI
			a.modelID = "gemini-4-neon-high"
			a.agyPersistentInteractiveSession = tc.persistent
			a.userAnswersNativeQuestions = tc.attended
			a.codingAgentToolsMode = tc.toolsMode
			a.cliSecurityPolicy = confinedTestPolicy()
			opts, err := a.appendAgyCLIIntegrationOptions(nil)
			if err != nil {
				t.Fatalf("appendAgyCLIIntegrationOptions: %v", err)
			}
			callOpts := &llmtypes.CallOptions{}
			for _, fn := range opts {
				fn(callOpts)
			}
			got, _ := callOpts.Metadata.Custom[agycli.MetadataKeyAttendedTurn].(string)
			if got != tc.want {
				t.Fatalf("MetadataKeyAttendedTurn = %q, want %q", got, tc.want)
			}
		})
	}
}
