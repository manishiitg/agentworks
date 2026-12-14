package voicestt

import (
	"reflect"
	"testing"
)

// Voice Vocabulary (#7978): listed sounds-likes and guarded sound-alikes are
// replaced; ordinary English, code, paths and kept phrases never are.
func TestVocabMatcherReplacesOnlyWhatItShould(t *testing.T) {
	personal := []VocabTerm{
		{Text: "Ishaan Varma", SoundsLike: []string{"ishan verma"}},
		{Text: "Kestrel", SoundsLike: []string{"castrel"}},
		{Text: "Fluxboard"},
	}
	project := []VocabTerm{
		{Text: "Landlock", SoundsLike: []string{"land lock"}},
		{Text: "Kestrel", SoundsLike: []string{"kestral"}}, // personal entry wins; still listed
	}
	m := NewVocabMatcher([][]VocabTerm{personal, project}, true, []string{"flux bord"})

	cases := []struct {
		name, in, want string
		kinds          []string
	}{
		{"listed phrases and case", "ask ishan verma about the castrel sync after the land lock change in agentworks", "ask Ishaan Varma about the Kestrel sync after the Landlock change in agentworks", []string{"listed", "listed", "listed"}},
		{"sound-alike of an unlisted spelling", "the flux bored export failed", "the Fluxboard export failed", []string{"sounds_like"}},
		{"term in the wrong case", "open fluxboard now", "open Fluxboard now", []string{"listed"}},
		{"already right is untouched", "Kestrel and Fluxboard", "Kestrel and Fluxboard", nil},
		{"ordinary English never becomes a term", "the castle board was bored", "the castle board was bored", nil},
		{"paths, urls and mentions are protected", "see src/castrel/main.go and https://example.com/castrel and @castrel", "see src/castrel/main.go and https://example.com/castrel and @castrel", nil},
		{"kept phrase stays", "flux bord again", "flux bord again", nil},
		{"punctuation around a match", "is it castrel's turn? castrel.", "is it Kestrel's turn? Kestrel.", []string{"listed", "listed"}},
	}
	for _, c := range cases {
		got, reps := m.Apply(c.in)
		if got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
		var kinds []string
		for _, r := range reps {
			kinds = append(kinds, r.Kind)
			if sub := string([]rune(got)[r.Start:r.End]); sub != r.To {
				t.Errorf("%s: span %d-%d is %q, want %q", c.name, r.Start, r.End, sub, r.To)
			}
		}
		if !reflect.DeepEqual(kinds, c.kinds) {
			t.Errorf("%s: kinds %v want %v", c.name, kinds, c.kinds)
		}
	}

	if got, _ := NewVocabMatcher([][]VocabTerm{personal}, false, nil).Apply("the flux bored export"); got != "the flux bored export" {
		t.Errorf("sound-alike switch off: got %q", got)
	}
}

// Offsets are UTF-16 units, what the browser uses to draw the underline.
func TestVocabMatcherOffsetsAreUTF16(t *testing.T) {
	m := NewVocabMatcher([][]VocabTerm{{{Text: "Kestrel", SoundsLike: []string{"castrel"}}}}, false, nil)
	got, reps := m.Apply("🎙 castrel")
	if got != "🎙 Kestrel" || len(reps) != 1 || reps[0].Start != 3 || reps[0].End != 10 {
		t.Fatalf("got %q %+v", got, reps)
	}
}

// Keep on an underlined word stops that phrase changing for the rest of the
// stream, including its sound-alike.
func TestVocabMatcherKeepStopsLaterChanges(t *testing.T) {
	m := NewVocabMatcher([][]VocabTerm{{{Text: "Sorabh", SoundsLike: []string{"sorab"}}}}, true, nil)
	if !handleVocabControl(m, []byte(`{"action":"vocab_keep","text":"sorab","kind":"listed"}`)) {
		t.Fatal("vocab_keep frame not handled")
	}
	if got, reps := m.Apply("ask sorab today"); got != "ask sorab today" || len(reps) != 0 {
		t.Fatalf("kept phrase changed: %q %+v", got, reps)
	}
	if handleVocabControl(m, []byte(`{"action":"finish"}`)) {
		t.Fatal("finish must reach the engine")
	}
}

// Learning from a fix (#7978): only a misheard spelling the person corrected
// is offered, never a rewording, an added sentence or an ordinary-word edit.
func TestVocabMatcherSuggestsOnlySpellingFixes(t *testing.T) {
	cases := []struct {
		name, before, after string
		want                []VocabSuggestion
	}{
		{"spelling fix", "the flux bored export failed", "the Fluxboard export failed", []VocabSuggestion{{Heard: "flux bored", Term: "Fluxboard"}}},
		{"case and spacing", "ask about agent works today", "ask about AgentWorks today", []VocabSuggestion{{Heard: "agent works", Term: "AgentWorks"}}},
		{"two fixes", "ask sorab about castrel", "ask Sorabh about Kestrel", []VocabSuggestion{{Heard: "sorab", Term: "Sorabh"}, {Heard: "castrel", Term: "Kestrel"}}},
		{"rewording", "ask sorab about the export", "ask Priya about the export", nil},
		{"typed addition", "the export failed", "Hi team, the export failed", nil},
		{"ordinary word fix", "put it over their", "put it over there", nil},
		{"code is not a word", "open the file", "open the main.go file", nil},
	}
	for _, c := range cases {
		if got := SuggestFixes(c.before, c.after); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v want %+v", c.name, got, c.want)
		}
	}
}
