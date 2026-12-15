package claudecode

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/internal/nativeinput"
)

// Claude tool permission cards (#8241): the one mapping from a canUseTool request to the card a person answers, and
// from their answers back to the result Claude gets. A chat AgentWorks runs (claudeSDKPermission) and a claude.ai
// session it attends (the /browser relay) both use it, so the two never drift.

type (
	PermissionOption   = nativeinput.Option
	PermissionQuestion = nativeinput.Question
	PermissionAnswer   = nativeinput.Answer
)

// Card kinds, as the host's question lifecycle names them.
const (
	PermissionKindQuestion = string(nativeinput.QuestionRequest)
	PermissionKindPlan     = string(nativeinput.PlanApprovalRequest)
	PermissionKindCommand  = string(nativeinput.CommandApprovalRequest)
)

type claudeAskedQuestion struct {
	Question    string               `json:"question"`
	Options     []nativeinput.Option `json:"options"`
	MultiSelect bool                 `json:"multiSelect"`
}

func claudeAskedQuestions(input map[string]any) []claudeAskedQuestion {
	var request struct {
		Questions []claudeAskedQuestion `json:"questions"`
	}
	raw, err := json.Marshal(input)
	if err != nil || json.Unmarshal(raw, &request) != nil {
		return nil
	}
	return request.Questions
}

// PermissionCard is the card for one request: Claude's questions for AskUserQuestion, the plan for ExitPlanMode,
// else an allow-once approval naming what Claude wants to do. ok is false when AskUserQuestion has no questions.
func PermissionCard(tool string, input map[string]any) (kind string, questions []PermissionQuestion, ok bool) {
	switch tool {
	case "AskUserQuestion":
		asked := claudeAskedQuestions(input)
		if len(asked) == 0 {
			return "", nil, false
		}
		out := make([]PermissionQuestion, 0, len(asked))
		for i, q := range asked {
			out = append(out, PermissionQuestion{ID: fmt.Sprint(i), Question: q.Question, Options: q.Options, MultiSelect: q.MultiSelect, AllowOther: true})
		}
		return PermissionKindQuestion, out, true
	case "ExitPlanMode":
		plan, _ := input["plan"].(string)
		// The person approves, rejects, or types what to change (#3711).
		return PermissionKindPlan, []PermissionQuestion{{ID: "plan", Question: "Approve this plan?\n" + plan,
			Options: []PermissionOption{{Label: "Approve"}, {Label: "Reject"}}, AllowOther: true}}, true
	}
	return PermissionKindCommand, []PermissionQuestion{nativeinput.CommandQuestion(PermissionDescription(tool, input))}, true
}

// PermissionDescription is the approval text for a tool that changes something: the command, the file change, the
// artifact, or the tool's name for any other tool.
func PermissionDescription(tool string, input map[string]any) string {
	switch tool {
	case "Bash", "PowerShell", "Monitor":
		command, _ := input["command"].(string)
		return "Allow Claude to run this command?\n\n" + command
	case "Edit", "MultiEdit", "Write", "NotebookEdit":
		return claudeFileChangeDescription(tool, input)
	case "Artifact":
		return claudeSDKToolDescription(tool, input)
	}
	for _, key := range []string{"command", "file_path", "url", "path"} {
		if v, _ := input[key].(string); strings.TrimSpace(v) != "" {
			return "Allow Claude to use " + tool + "?\n\n" + strings.TrimSpace(v)
		}
	}
	return "Allow Claude to use " + tool + "?"
}

// PermissionResult turns the person's answers to PermissionCard into the canUseTool result Claude gets.
func PermissionResult(tool string, input map[string]any, answers []PermissionAnswer) map[string]any {
	switch tool {
	case "AskUserQuestion":
		asked := claudeAskedQuestions(input)
		mapped := map[string]string{}
		for i, a := range answers {
			if i < len(asked) {
				mapped[asked[i].Question] = strings.Join(nativeinput.Values(a), ", ")
			}
		}
		input["answers"] = mapped
		return map[string]any{"behavior": "allow", "updatedInput": input}
	case "ExitPlanMode":
		if len(answers) != 1 {
			return map[string]any{"behavior": "deny", "message": "This request was not approved. Use the chat or account setup to continue."}
		}
		if denied := planAnswerDenial(answers[0]); denied != nil {
			return denied
		}
		return map[string]any{"behavior": "allow", "updatedInput": input}
	}
	if len(answers) == 1 && len(answers[0].SelectedLabels) == 1 && strings.EqualFold(answers[0].SelectedLabels[0], "Allow") {
		return map[string]any{"behavior": "allow", "updatedInput": input}
	}
	return map[string]any{"behavior": "deny", "message": "Not done: you chose Deny."}
}
