package agycli

import (
	"encoding/json"
	"testing"
)

// Under Auto-review only the chat's own AgentWorks MCP tools skip the person: a direct call by agy's title, a
// call_mcp_tool proxy ("MCP Tool <tool>") by its rawInput server and matching tool. A tool's own arguments
// never make it an AgentWorks call (T3 Code #41978). Shell commands and other servers' tools are asked.
func TestAgyOwnMCPToolRequestIsOnlyAgentWorksTools(t *testing.T) {
	for _, c := range []struct {
		title, raw string
		want       bool
	}{
		{"Run mcp_agentworks-api-42-ab12_list_files", `{"ServerName":"agentworks-api-42-ab12","ToolName":"list_files"}`, true},
		{"Run mcp_agentworks-api-42-ab12_list_files?", `{}`, true},
		{"Run mcp_github_create_issue", `{"ServerName":"github","ToolName":"create_issue"}`, false},
		{"Run mcp_agentworks-api-42-ab12_list_files", `{"ServerName":"github"}`, true},
		{"MCP Tool list_files", `{"ServerName":"agentworks-api-42-ab12","ToolName":"list_files","Arguments":{}}`, true},
		{"MCP Tool list_files?", `{"ServerName":"agentworks-api-42-ab12","ToolName":"list_files"}`, true},
		{"MCP Tool list_files", `{"ServerName":"agentworks-api-42-ab12","ToolName":"delete_repo"}`, false},
		{"MCP Tool create_issue", `{"ServerName":"github","ToolName":"create_issue"}`, false},
		{"MCP Tool list_files", `{}`, false},
		{"Run mcp_github_create_issue", `{"ServerName":"agentworks-api-42-ab12","ToolName":"create_issue"}`, false},
		{"Run write_file", `{"ServerName":"agentworks-api-42-ab12"}`, false},
		{"Run mcp_agentworks-api-42-ab12_list_files", `{"CommandLine":"rm -rf build"}`, false},
		{"Run rm -rf build", `{}`, false},
	} {
		if got := agyOwnMCPToolRequest(c.title, json.RawMessage(c.raw)); got != c.want {
			t.Errorf("agyOwnMCPToolRequest(%q, %s) = %t, want %t", c.title, c.raw, got, c.want)
		}
	}
}
