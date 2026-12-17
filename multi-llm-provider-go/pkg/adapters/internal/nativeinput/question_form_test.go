package nativeinput

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// #8780 / #8790: AskForm collapses paired qN + qN_other / qN_custom elicitation
// forms for every CLI (Antigravity, OpenCode, Claude Code, Codex, Grok, Kiro).
func TestAskFormPairsAntigravityQuestions(t *testing.T) {
	schema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"q0": {
				"type": "string",
				"title": "How should plugins reach standalone Claude Code?",
				"enum": ["(Recommended) Auto-sync safe items", "Only sync after clicking Apply all"]
			},
			"q0_other": {
				"type": "string",
				"title": "Other",
				"description": "Optional free-form answer to: How should plugins reach standalone Claude Code?"
			},
			"q1": {
				"type": "array",
				"title": "Which surfaces should be included?",
				"items": {
					"type": "string",
					"enum": ["Web", "Mac", "CLI"]
				}
			},
			"q1_other": {
				"type": "string",
				"title": "Other",
				"description": "Optional free-form answer to: Which surfaces should be included?"
			}
		}
	}`)
	var seen []Question
	ctx := formHandler(t, func(qs []Question) []Answer {
		seen = qs
		return []Answer{
			{ID: "q0", OtherText: "Use workspace-level opt-in"},
			{ID: "q1", SelectedLabels: []string{"Web", "CLI"}, OtherText: "Mobile too"},
		}
	})
	got := AskForm(ctx, "agy-cli", "Antigravity", "", schema)
	if got.Action != "accept" {
		t.Fatalf("action = %q, want accept", got.Action)
	}
	if len(seen) != 2 || !seen[0].AllowOther || seen[0].MultiSelect || !seen[1].AllowOther || !seen[1].MultiSelect {
		t.Fatalf("unexpected paired questions: %+v", seen)
	}
	want := map[string]any{
		"q0_other": "Use workspace-level opt-in",
		"q1":       []string{"Web", "CLI"},
		"q1_other": "Mobile too",
	}
	if !reflect.DeepEqual(got.Content, want) {
		t.Fatalf("content = %#v, want %#v", got.Content, want)
	}

	// Standard choice selection populates q0 directly without q0_other.
	ctx = formHandler(t, func(qs []Question) []Answer {
		return []Answer{
			{ID: "q0", SelectedLabels: []string{"(Recommended) Auto-sync safe items"}},
			{ID: "q1", SelectedLabels: []string{"Mac"}},
		}
	})
	got = AskForm(ctx, "agy-cli", "Antigravity", "", schema)
	wantChoice := map[string]any{
		"q0": "(Recommended) Auto-sync safe items",
		"q1": []string{"Mac"},
	}
	if got.Action != "accept" || !reflect.DeepEqual(got.Content, wantChoice) {
		t.Fatalf("choice result = %#v, want accept %#v", got, wantChoice)
	}
}

// #8790: AgentWorks MCP workspace elicitation sends qN (title=question,
// description=option hints, enum=labels) + qN_other (title="<question> — another answer").
// Claude Code, Codex, and ACP CLIs all call AskForm and must collapse each pair into 1 question.
func TestAskFormPairsWorkspaceElicitationForClaudeAndCodex(t *testing.T) {
	schema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"q0": {
				"type": "string",
				"title": "Which rollout plan?",
				"description": "Fast: ship now; Safe: stage first",
				"enum": ["Fast", "Safe"]
			},
			"q0_other": {
				"type": "string",
				"title": "Which rollout plan? — another answer",
				"maxLength": 2000
			}
		}
	}`)
	var seen []Question
	ctx := formHandler(t, func(qs []Question) []Answer {
		seen = qs
		return []Answer{{ID: "q0", OtherText: "Canary 10% first"}}
	})
	got := AskForm(ctx, "claude-code", "agentworks", "Please answer these questions.", schema)
	if got.Action != "accept" {
		t.Fatalf("action = %q, want accept", got.Action)
	}
	if len(seen) != 1 || !seen[0].AllowOther || !strings.HasPrefix(seen[0].Question, "Which rollout plan?") || !strings.Contains(seen[0].Question, "Fast: ship now") {
		t.Fatalf("unexpected workspace elicitation question: %+v", seen)
	}
	want := map[string]any{"q0_other": "Canary 10% first"}
	if !reflect.DeepEqual(got.Content, want) {
		t.Fatalf("content = %#v, want %#v", got.Content, want)
	}
}

func TestAskFormPairsOpenCodeCustomCompanion(t *testing.T) {
	schema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"q0": {
				"type": "string",
				"title": "Mode",
				"description": "Pick a mode",
				"oneOf": [
					{"const": "fast", "title": "Fast", "description": "Quick run"},
					{"const": "deep", "title": "Deep", "description": "Thorough run"}
				]
			},
			"q0_custom": {
				"type": "string",
				"description": "Type your own answer"
			}
		}
	}`)
	var seen []Question
	ctx := formHandler(t, func(qs []Question) []Answer {
		seen = qs
		return []Answer{{ID: "q0", OtherText: "Balanced"}}
	})
	got := AskForm(ctx, "acp-cli", "OpenCode", "", schema)
	if len(seen) != 1 || seen[0].Question != "Pick a mode" || !seen[0].AllowOther {
		t.Fatalf("unexpected OpenCode question: %+v", seen)
	}
	want := map[string]any{"q0_custom": "Balanced"}
	if got.Action != "accept" || !reflect.DeepEqual(got.Content, want) {
		t.Fatalf("got %#v, want accept %#v", got, want)
	}
}

func TestParseQuestionFormRejectsGenericForm(t *testing.T) {
	generic := json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","title":"Name"},"count":{"type":"integer"}}}`)
	if _, ok := parseQuestionForm(generic); ok {
		t.Fatal("generic form must fall through to formFields")
	}
}
