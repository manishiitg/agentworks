package server

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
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

// #6446: approving a plan card mid-turn clears nativePlanTurns before the coding app
// resumes execution in the same turn; requesting changes, rejecting, auto-answering,
// or answering a non-plan question keeps the guard active.
func TestPlanApprovalClearsNativePlanTurnGuard(t *testing.T) {
	planArgs := func(kind string) map[string]interface{} {
		return map[string]interface{}{
			"native_request_kind": kind,
			"questions": []map[string]interface{}{{
				"id":          "plan",
				"question":    "Approve this plan?",
				"options":     []map[string]interface{}{{"label": "Approve"}, {"label": "Reject"}},
				"allow_other": true,
			}},
		}
	}
	cases := []struct {
		name        string
		kind        string
		auto        bool
		input       []codingAgentQuestionAnswerInput
		wantCleared bool
	}{
		{
			name:        "explicit approve clears guard",
			kind:        "plan_approval",
			input:       []codingAgentQuestionAnswerInput{{ID: "plan", SelectedLabels: []string{"Approve"}}},
			wantCleared: true,
		},
		{
			name:        "changes text keeps guard",
			kind:        "plan_approval",
			input:       []codingAgentQuestionAnswerInput{{ID: "plan", OtherText: "revise step 2"}},
			wantCleared: false,
		},
		{
			name:        "reject keeps guard",
			kind:        "plan_approval",
			input:       []codingAgentQuestionAnswerInput{{ID: "plan", SelectedLabels: []string{"Reject"}}},
			wantCleared: false,
		},
		{
			name:        "auto answer keeps guard",
			kind:        "plan_approval",
			auto:        true,
			wantCleared: false,
		},
		{
			name:        "ordinary question with Approve keeps guard",
			kind:        "question",
			input:       []codingAgentQuestionAnswerInput{{ID: "plan", SelectedLabels: []string{"Approve"}}},
			wantCleared: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })

			session := "chat-plan-approve-" + strings.ReplaceAll(tc.name, " ", "-")
			end := markNativePlanTurn(session)
			defer end()

			msgCall := toolguard.Call{SessionID: session + ":vt:trace", Kind: toolguard.KindCustom, Tool: "messages", Args: map[string]any{"action": "send"}}
			if !serverToolGuard(context.Background(), msgCall).Stub {
				t.Fatal("expected messages send to be refused before plan settlement")
			}

			api := &StreamingAPI{eventStore: events.NewEventStore(100)}
			api.setSessionBusy(session, true)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			var guardActiveWhenResumed bool
			go func() {
				_, err := api.waitForCodingAgentClarification(ctx, session, "claude-code", planArgs(tc.kind))
				_, guardActiveWhenResumed = inNativePlanTurn(session)
				done <- err
			}()
			p := pendingClarificationForTest(t, api, session)
			if err := api.submitCodingAgentClarification(session, "claude-code", p.promptID, tc.auto, tc.input); err != nil {
				t.Fatalf("submitCodingAgentClarification: %v", err)
			}
			if err := <-done; err != nil {
				t.Fatalf("waitForCodingAgentClarification: %v", err)
			}

			stillRefused := serverToolGuard(context.Background(), msgCall).Stub
			if tc.wantCleared {
				if guardActiveWhenResumed || stillRefused {
					t.Fatalf("expected plan guard cleared before resume: guardActiveWhenResumed=%t stillRefused=%t", guardActiveWhenResumed, stillRefused)
				}
				wantLog := "[PLAN_MODE] session=" + session + " action=guard_cleared prompt=" + p.promptID + " reason=plan_approved"
				if !strings.Contains(logs.String(), wantLog) {
					t.Fatalf("expected log %q, got: %s", wantLog, logs.String())
				}
			} else {
				if !guardActiveWhenResumed || !stillRefused {
					t.Fatalf("expected plan guard to stay active: guardActiveWhenResumed=%t stillRefused=%t", guardActiveWhenResumed, stillRefused)
				}
				if strings.Contains(logs.String(), "action=guard_cleared") {
					t.Fatalf("unexpected guard_cleared log: %s", logs.String())
				}
			}
		})
	}
}
