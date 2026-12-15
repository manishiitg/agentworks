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

// #8389: the Team still had zero questions after only the examples changed on the Mac.
func TestMacCardSyncWhenOnlyQuestionsChange(t *testing.T) {
	rows := []macAgentRow{{Tab: "one", Name: "Helper", Purpose: "Release checks", Examples: []string{"What changed?"}}}
	saved := []macSharedAgent{{Tab: "one", Name: "Helper", Purpose: "Release checks"}}
	if !macSharedPurposesStale(rows, saved) {
		t.Fatal("adding questions did not trigger sync")
	}
	saved[0].Examples = []string{"What changed?"}
	if macSharedPurposesStale(rows, saved) {
		t.Fatal("unchanged questions triggered another sync")
	}
	rows[0].Examples = []string{"Is it ready?"}
	if !macSharedPurposesStale(rows, saved) {
		t.Fatal("editing a question without changing the count did not trigger sync")
	}
	rows[0].Examples = nil
	if !macSharedPurposesStale(rows, saved) {
		t.Fatal("clearing questions did not trigger sync")
	}
}
