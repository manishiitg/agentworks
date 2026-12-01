package mcpagent

import (
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/musecli"
)

// #5230: on Muse's serve connection the card also takes the person's own
// typed answer (allow_other), and a typed answer shows on the settled card.
func TestMuseQuestionUsesSharedCodingAgentContract(t *testing.T) {
	requested := codingAgentQuestionFromMuse(musecli.QuestionEvent{
		Sequence: 17, NativeSessionID: "native-1", PromptID: "prompt-1", Kind: "user_input_prompt_requested",
		Questions: []musecli.Question{{ID: "scope", Header: "Scope", Question: "Choose a scope", Options: []musecli.QuestionOption{{Label: "One"}, {Label: "Two", Description: "Wide"}}}},
	}, true)
	if requested.Provider != "muse-cli" || requested.Kind != "requested" || requested.EventID != "muse:question:native-1:17" || requested.Questions[0].MultiSelect || requested.Questions[0].Options[1].Description != "Wide" || !requested.Questions[0].AllowOther {
		t.Fatalf("requested: %+v", requested)
	}
	settled := codingAgentQuestionFromMuse(musecli.QuestionEvent{
		Sequence: 18, NativeSessionID: "native-1", PromptID: "prompt-1", Kind: "user_input_prompt_settled", Outcome: "answered",
		Answers: []musecli.QuestionAnswer{{ID: "scope", SelectedLabel: "Two"}},
	}, true)
	if settled.Kind != "settled" || settled.Outcome != "answered" || len(settled.Answers[0].SelectedLabels) != 1 || settled.Answers[0].SelectedLabels[0] != "Two" {
		t.Fatalf("settled: %+v", settled)
	}
	typed := codingAgentQuestionFromMuse(musecli.QuestionEvent{
		Sequence: 19, NativeSessionID: "native-1", PromptID: "prompt-2", Kind: "user_input_prompt_settled", Outcome: "answered",
		Answers: []musecli.QuestionAnswer{{ID: "scope", FreeText: "Only the docs folder"}},
	}, true)
	if typed.Answers[0].OtherText != "Only the docs folder" {
		t.Fatalf("typed answer: %+v", typed.Answers)
	}
	// The terminal connection takes only the listed options.
	if terminal := codingAgentQuestionFromMuse(musecli.QuestionEvent{Kind: "user_input_prompt_requested", Questions: []musecli.Question{{ID: "scope", Question: "Choose", Options: []musecli.QuestionOption{{Label: "One"}}}}}, false); terminal.Questions[0].AllowOther {
		t.Fatal("terminal Muse question offered a typed answer")
	}
}
