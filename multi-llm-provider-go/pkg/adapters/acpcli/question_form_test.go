package acpcli

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/internal/nativeinput"
)

func withQuestionFormHandler(answer func(questions []nativeinput.Question) []nativeinput.Answer) context.Context {
	return llmtypes.WithCodingAgentQuestionHandler(context.Background(), "agy-cli", "chat", func(_ context.Context, args map[string]any) (string, error) {
		if args["native_request_kind"] != string(nativeinput.FormRequest) {
			return "", fmt.Errorf("unexpected kind %v", args["native_request_kind"])
		}
		b, _ := json.Marshal(args["questions"])
		var questions []nativeinput.Question
		_ = json.Unmarshal(b, &questions)
		answers := answer(questions)
		if answers == nil {
			return `{"status":"cancelled"}`, nil
		}
		out, _ := json.Marshal(map[string]any{"status": "answered", "answers": answers})
		return string(out), nil
	})
}

// #8780: Antigravity (agy) ask_question sends paired qN (choices) + qN_other (free-form)
// fields over ACP elicitation/create. They must collapse into one question per pair with
// AllowOther=true, supporting both single-select enum and multi-select array schemas.
func TestParseQuestionFormAntigravityPairs(t *testing.T) {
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
	form, ok := parseQuestionForm(schema)
	if !ok {
		t.Fatal("expected Antigravity qN/qN_other schema to parse as questionForm")
	}
	if len(form.questions) != 2 {
		t.Fatalf("got %d questions, want 2", len(form.questions))
	}
	if form.questions[0].ID != "q0" || !form.questions[0].AllowOther || form.questions[0].MultiSelect {
		t.Fatalf("unexpected q0 shape: %+v", form.questions[0])
	}
	if len(form.questions[0].Options) != 2 || form.questions[0].Options[0].Label != "(Recommended) Auto-sync safe items" {
		t.Fatalf("unexpected q0 options: %+v", form.questions[0].Options)
	}
	if form.questions[1].ID != "q1" || !form.questions[1].AllowOther || !form.questions[1].MultiSelect {
		t.Fatalf("unexpected q1 shape: %+v", form.questions[1])
	}

	// Free-form text on single-select goes to q0_other; multi-select picks + free-form populate both q1 and q1_other.
	ctx := withQuestionFormHandler(func(qs []nativeinput.Question) []nativeinput.Answer {
		return []nativeinput.Answer{
			{ID: "q0", OtherText: "Use workspace-level opt-in"},
			{ID: "q1", SelectedLabels: []string{"Web", "CLI"}, OtherText: "Mobile too"},
		}
	})
	got := form.ask(ctx, "agy-cli", "agy")
	if got.Action != "accept" {
		t.Fatalf("action = %q, want accept", got.Action)
	}
	want := map[string]any{
		"q0_other": "Use workspace-level opt-in",
		"q1":       []string{"Web", "CLI"},
		"q1_other": "Mobile too",
	}
	if !reflect.DeepEqual(got.Content, want) {
		t.Fatalf("content = %#v, want %#v", got.Content, want)
	}

	// Standard choice selection on single-select populates q0 directly without q0_other.
	ctx = withQuestionFormHandler(func(qs []nativeinput.Question) []nativeinput.Answer {
		return []nativeinput.Answer{
			{ID: "q0", SelectedLabels: []string{"(Recommended) Auto-sync safe items"}},
			{ID: "q1", SelectedLabels: []string{"Mac"}},
		}
	})
	got = form.ask(ctx, "agy-cli", "agy")
	wantChoice := map[string]any{
		"q0": "(Recommended) Auto-sync safe items",
		"q1": []string{"Mac"},
	}
	if got.Action != "accept" || !reflect.DeepEqual(got.Content, wantChoice) {
		t.Fatalf("choice result = %#v, want accept %#v", got, wantChoice)
	}
}

func TestParseQuestionFormOpenCodeCustomCompanion(t *testing.T) {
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
	form, ok := parseQuestionForm(schema)
	if !ok {
		t.Fatal("expected OpenCode qN/qN_custom schema to parse")
	}
	ctx := withQuestionFormHandler(func(qs []nativeinput.Question) []nativeinput.Answer {
		return []nativeinput.Answer{{ID: "q0", OtherText: "Balanced"}}
	})
	got := form.ask(ctx, ProviderID, "opencode")
	want := map[string]any{"q0_custom": "Balanced"}
	if got.Action != "accept" || !reflect.DeepEqual(got.Content, want) {
		t.Fatalf("got %#v, want accept %#v", got, want)
	}
}

func TestParseQuestionFormRejectsGenericForm(t *testing.T) {
	generic := json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","title":"Name"},"count":{"type":"integer"}}}`)
	if _, ok := parseQuestionForm(generic); ok {
		t.Fatal("generic form must fall back to nativeinput.AskForm")
	}
	agy, ok := lookupAny("agy")
	if !ok || !agy.QuestionForm {
		t.Fatalf("agy registry entry must enable QuestionForm, got ok=%v QuestionForm=%v", ok, agy.QuestionForm)
	}
}
