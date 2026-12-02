package server

import (
	"context"
	"testing"

	"github.com/manishiitg/mcpagent/toolguard"
	"github.com/mark3labs/mcp-go/mcp"
)

// A plan turn changes nothing until the person approves the plan (a plan turn once opened an issue,
// committed and ran verify): its AgentWorks tools and app tools that change things are refused on the
// server; reads run, and the chat's next ordinary turn is untouched.
func TestPlanTurnRefusesChangingTools(t *testing.T) {
	session := "chat-plan-guard"
	yes, no := true, false
	hint := func(readOnly *bool) func(context.Context) (mcp.ToolAnnotation, bool, error) {
		return func(context.Context) (mcp.ToolAnnotation, bool, error) {
			return mcp.ToolAnnotation{ReadOnlyHint: readOnly}, true, nil
		}
	}
	cases := []struct {
		name string
		call toolguard.Call
		runs bool
	}{
		{"shell", toolguard.Call{Kind: toolguard.KindVirtual, Tool: "execute_shell_command"}, false},
		{"message send", toolguard.Call{Kind: toolguard.KindCustom, Tool: "messages", Args: map[string]any{"action": "send"}}, false},
		{"database mutate", toolguard.Call{Kind: toolguard.KindCustom, Tool: "database", Args: map[string]any{"action": "mutate"}}, false},
		{"database query", toolguard.Call{Kind: toolguard.KindCustom, Tool: "database", Args: map[string]any{"action": "query"}}, true},
		{"search tools", toolguard.Call{Kind: toolguard.KindVirtual, Tool: "search_tools"}, true},
		{"call_tool runs a write", toolguard.Call{Kind: toolguard.KindVirtual, Tool: "call_tool", Args: map[string]any{"tool_name": "sessions", "arguments": map[string]any{"action": "open"}}}, false},
		{"call_tool runs a read", toolguard.Call{Kind: toolguard.KindVirtual, Tool: "call_tool", Args: map[string]any{"tool_name": "sessions", "arguments": map[string]any{"action": "list"}}}, true},
		{"app tool marked read-only", toolguard.Call{Kind: toolguard.KindMCP, Tool: "create_report", Annotations: hint(&yes)}, true},
		{"app tool marked as writing", toolguard.Call{Kind: toolguard.KindMCP, Tool: "get_or_create", Annotations: hint(&no)}, false},
		{"app tool with no hint", toolguard.Call{Kind: toolguard.KindMCP, Tool: "create_issue", Annotations: hint(nil)}, false},
		{"app tool with no hint that reads", toolguard.Call{Kind: toolguard.KindMCP, Tool: "list_issues", Annotations: hint(nil)}, true},
	}
	end := markNativePlanTurn(session)
	for _, c := range cases {
		c.call.SessionID = session + ":vt:trace"
		if runs := !serverToolGuard(context.Background(), c.call).Stub; runs != c.runs {
			t.Errorf("%s: runs = %t, want %t", c.name, runs, c.runs)
		}
	}
	end()
	shell := toolguard.Call{SessionID: session, Kind: toolguard.KindVirtual, Tool: "execute_shell_command"}
	if serverToolGuard(context.Background(), shell).Stub {
		t.Fatal("after the plan turn ends, its tools run again")
	}
}
