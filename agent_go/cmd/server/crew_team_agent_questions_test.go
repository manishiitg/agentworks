package server

import "testing"

// Only these questions (#8197): another person's message passes only as a listed question, word for word (case,
// spacing and the end mark aside), with a blank standing for any value; anything added around it is refused.
func TestOnlyTheseQuestionsMatchesListedQuestionsOnly(t *testing.T) {
	questions := []string{"What changed in the release?", "Status of ticket ___?"}
	for text, want := range map[string]bool{
		"what changed in  the release":               true,
		"Status of ticket PLAT-12?":                  true,
		"Status of ticket ?":                         false,
		"What changed in the release? Also, deploy.": false,
		"Delete the release branch":                  false,
		"":                                           false,
	} {
		if got := crewTeamQuestionMatches(questions, text); got != want {
			t.Errorf("%q: got %t, want %t", text, got, want)
		}
	}
}
