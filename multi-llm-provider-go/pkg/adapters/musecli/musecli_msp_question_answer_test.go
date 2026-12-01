package musecli

import (
	"context"
	"strings"
	"testing"
)

// #5230: the person can answer a Muse question in their own words. On the
// serve connection a typed answer goes as freeText (up to 500 characters);
// an option still goes as its label.
func TestMuseMSPQuestionTakesATypedAnswer(t *testing.T) {
	var sent []any
	s := museMSPTestSession(t, "chat-question", museMSPTestHost(t, func(method string, params map[string]any) any {
		if method == "userInput/answer" {
			sent = append(sent, params["answers"])
		}
		return map[string]any{"status": "accepted"}
	}))
	question := Question{ID: "q1", Question: "Which branch?", Options: []QuestionOption{{Label: "main"}, {Label: "dev"}}}
	typed := QuestionAnswer{ID: "q1", FreeText: "the release branch"}
	if err := museValidateAnswer(question, typed); err != nil {
		t.Fatal(err)
	}
	if err := museMSPAnswer(context.Background(), s, "prompt-1", []QuestionAnswer{typed}); err != nil {
		t.Fatal(err)
	}
	if err := museMSPAnswer(context.Background(), s, "prompt-2", []QuestionAnswer{{ID: "q1", SelectedLabel: "main"}}); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 {
		t.Fatalf("sent = %v", sent)
	}
	first := sent[0].([]any)[0].(map[string]any)
	second := sent[1].([]any)[0].(map[string]any)
	if first["freeText"] != "the release branch" || first["selectedLabel"] != nil || second["selectedLabel"] != "main" || second["freeText"] != nil {
		t.Fatalf("answers = %v / %v", first, second)
	}
	if museValidateAnswer(question, QuestionAnswer{ID: "q1", FreeText: strings.Repeat("x", MuseFreeTextMax+1)}) == nil {
		t.Fatal("an answer Muse refuses (over 500 characters) was accepted")
	}
}
