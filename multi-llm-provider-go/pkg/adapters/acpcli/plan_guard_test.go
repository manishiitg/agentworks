package acpcli

import (
	"encoding/json"
	"testing"
)

// A plan turn refuses the agent's changing tools, whatever the tools mode, and
// lets reads, plain read commands and the agent's own plan file through.
func TestPlanTurnRefusesChanges(t *testing.T) {
	for _, tc := range []struct {
		kind, raw, want string
	}{
		{"switch_mode", `{"modeId":"default"}`, "plan_turn_mode_switch"},
		{"edit", `{"TargetFile":"/work/repo/main.go"}`, "plan_turn_file_change"},
		{"edit", `{"TargetFile":"/Users/a/.gemini/antigravity/brain/x/implementation_plan.md"}`, ""},
		{"edit", `{"TargetFile":"/Users/a/.gemini/plan.md","Other":"/work/repo/x"}`, "plan_turn_file_change"},
		{"delete", `{"path":"/work/repo/a"}`, "plan_turn_file_change"},
		{"edit", `{}`, "plan_turn_file_change"},
		{"execute", `{"CommandLine":"gh issue create --title x"}`, "plan_turn_command"},
		{"execute", `{"CommandLine":"git worktree add ../x"}`, "plan_turn_command"},
		{"execute", `{"CommandLine":"git commit -m x"}`, "plan_turn_command"},
		{"execute", `{"command":"./deploy.sh verify"}`, "plan_turn_command"},
		{"execute", `{"command":"ls > out.txt"}`, "plan_turn_command"},
		{"execute", `{"command":"find . -name x -delete"}`, "plan_turn_command"},
		{"execute", `{"CommandLine":"git -C repo log --oneline -5"}`, ""},
		{"execute", `{"command":"gh issue view 12"}`, ""},
		{"execute", `{"command":"grep -rn plan src"}`, ""},
		{"read", `{"path":"/work/repo/main.go"}`, ""},
		{"search", `{}`, ""},
		{"other", `{"ServerName":"agentworks","ToolName":"list_files"}`, ""},
	} {
		var req permissionRequest
		req.ToolCall.Kind = tc.kind
		req.ToolCall.RawInput = json.RawMessage(tc.raw)
		if got := planTurnRefusal(req); got != tc.want {
			t.Errorf("%s %s: refusal = %q, want %q", tc.kind, tc.raw, got, tc.want)
		}
	}
}
