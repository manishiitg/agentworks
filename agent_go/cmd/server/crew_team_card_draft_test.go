package server

import "testing"

// #8197: the card draft takes the model's JSON even inside prose or a code fence, keeps at most 3 distinct questions,
// and an answer with no purpose is no card (the box then shows empty editable lines, never a refusal).
func TestAgentCardDraftParsesOnlyUsableCards(t *testing.T) {
	card, ok := parseAgentCardDraft("Here it is:\n```json\n{\"purpose\": \" Release  notes \", \"questions\": [\"What changed?\", \"what changed?\", \"\", \"Is 4.2 out?\", \"Who signed off?\", \"Extra\"], \"can\": [\"Draft notes.\"], \"cannot\": [\"Deploy\"], \"icons\": [\"🚀\", \"x\", \"🚀\", \"📦\"], \"name\": \"Release helper\"}\n```")
	if !ok || card.Purpose != "Release notes" || len(card.Questions) != 3 || card.Questions[1] != "Is 4.2 out?" || card.WhenOthersAsk != "Can: Draft notes\nWon't: Deploy" || card.Name != "Release helper" || card.Icon != "🚀" || len(card.Icons) != 2 {
		t.Fatalf("usable card: ok=%t %+v", ok, card)
	}
	for _, answer := range []string{"no json here", `{"purpose": "", "questions": ["x"]}`, `{"purpose": 3}`} {
		if _, ok := parseAgentCardDraft(answer); ok {
			t.Fatalf("unusable answer accepted: %q", answer)
		}
	}
}
