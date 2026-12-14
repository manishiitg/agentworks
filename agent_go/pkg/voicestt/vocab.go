package voicestt

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"
	"unicode"
	"unicode/utf16"
)

// Voice Vocabulary (#7978): a person's and a project's own spellings for the
// names and terms speech-to-text gets wrong. Matching runs here, on the
// server, on every partial and final transcript before it reaches any client,
// so Mac, web, phone and Paired boxes behave the same and the log can explain
// every change. No model call: a prebuilt map plus a small sound-alike index.

// VocabTerm is one correctly spelled word or phrase and the ways it is usually
// misheard (its sounds-likes).
type VocabTerm struct {
	Text       string   `json:"text"`
	SoundsLike []string `json:"sounds_like,omitempty"`
	Source     string   `json:"source,omitempty"`
}

// Replacement is one change made to a transcript. Start/End are UTF-16 offsets
// into the changed text (what JavaScript string indexes use).
type Replacement struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Start int    `json:"start"`
	End   int    `json:"end"`
	Kind  string `json:"kind"` // "listed" | "sounds_like"
}

const (
	ReplacementListed     = "listed"
	ReplacementSoundsLike = "sounds_like"
)

// TextFilter rewrites transcript text before it is sent to the client.
type TextFilter interface {
	Apply(text string) (string, []Replacement)
}

type textFilterKey struct{}

// WithTextFilter attaches a filter to a stream request's context. Both the
// in-process engine and the voice-helper proxy apply it to every transcript.
func WithTextFilter(ctx context.Context, f TextFilter) context.Context {
	if f == nil {
		return ctx
	}
	return context.WithValue(ctx, textFilterKey{}, f)
}

func textFilterFrom(ctx context.Context) TextFilter {
	f, _ := ctx.Value(textFilterKey{}).(TextFilter)
	return f
}

// vocabStats counts replacements in committed (final) transcripts only, so a
// partial that is later revised is not counted twice.
type vocabStats struct {
	listed, soundsLike int
}

func applyTextFilter(f TextFilter, msg *StreamMessage, stats *vocabStats) {
	if f == nil || msg.Text == "" || (msg.Type != "partial" && msg.Type != "final") {
		return
	}
	text, reps := f.Apply(msg.Text)
	msg.Text = text
	msg.Replacements = reps
	if msg.Type == "final" {
		for _, r := range reps {
			if r.Kind == ReplacementSoundsLike {
				stats.soundsLike++
			} else {
				stats.listed++
			}
		}
	}
}

// VocabMatcher replaces listed sounds-likes (and, optionally, close
// sound-alikes) with their terms.
type VocabMatcher struct {
	listed     map[string]string   // normalized phrase -> term
	maxWords   int                 // longest listed phrase, in words
	byKey      map[string][]string // phonetic key -> terms eligible for sound-alike matching
	soundAlike bool
	mu         sync.RWMutex
	keep       map[string]bool // normalized phrases the person chose never to change
}

// Keep stops a heard phrase from changing for the rest of this stream (the
// person pressed Keep on an underlined word).
func (m *VocabMatcher) Keep(phrase string) {
	n := normalizePhrase(phrase)
	if m == nil || n == "" {
		return
	}
	m.mu.Lock()
	m.keep[n] = true
	m.keep[strings.ReplaceAll(n, " ", "")] = true
	m.mu.Unlock()
}

// vocabControl is a client text frame about the vocabulary:
// {"action":"vocab_keep","text":"sorab","kind":"listed","never":false}.
type vocabControl struct {
	Action string `json:"action"`
	Text   string `json:"text"`
	Kind   string `json:"kind"`
	Never  bool   `json:"never"`
}

// handleVocabControl applies a vocab_keep frame to the stream's filter and
// reports whether the frame was one (so the helper proxy does not forward it).
// "Never change this" is saved to the person's list by the app's own API call;
// here it only stops later changes in this stream.
func handleVocabControl(f TextFilter, data []byte) bool {
	var ctrl vocabControl
	if json.Unmarshal(data, &ctrl) != nil || ctrl.Action != "vocab_keep" {
		return false
	}
	if m, ok := f.(*VocabMatcher); ok {
		m.Keep(ctrl.Text)
	}
	scope := "message"
	if ctrl.Never {
		scope = "never"
	}
	kind := ReplacementListed
	if ctrl.Kind == ReplacementSoundsLike {
		kind = ReplacementSoundsLike
	}
	log.Printf("[VOICE] event=vocab_undo kind=%s scope=%s", kind, scope)
	return true
}

// NewVocabMatcher builds a matcher. Earlier lists win on clashes, so pass the
// person's own list before the project's.
func NewVocabMatcher(lists [][]VocabTerm, soundAlike bool, keep []string) *VocabMatcher {
	m := &VocabMatcher{listed: map[string]string{}, byKey: map[string][]string{}, soundAlike: soundAlike, keep: map[string]bool{}}
	for _, k := range keep {
		if n := normalizePhrase(k); n != "" {
			m.keep[n] = true
		}
	}
	seenKey := map[string]bool{}
	for _, list := range lists {
		for _, t := range list {
			term := strings.TrimSpace(t.Text)
			if term == "" {
				continue
			}
			for _, phrase := range append([]string{term}, t.SoundsLike...) {
				n := normalizePhrase(phrase)
				if n == "" || m.keep[n] {
					continue
				}
				if _, taken := m.listed[n]; taken {
					continue
				}
				m.listed[n] = term
				if w := len(strings.Fields(n)); w > m.maxWords {
					m.maxWords = w
				}
			}
			letters := lettersOnly(term)
			if len([]rune(letters)) >= 4 && !seenKey[letters] {
				seenKey[letters] = true
				key := phoneticKey(letters)
				m.byKey[key] = append(m.byKey[key], term)
			}
		}
	}
	if m.maxWords > 5 {
		m.maxWords = 5
	}
	return m
}

// Empty reports whether there is nothing to match.
func (m *VocabMatcher) Empty() bool { return m == nil || len(m.listed) == 0 }

type vocabToken struct {
	text       string
	start, end int // byte offsets
	protected  bool
}

// Apply returns text with listed sounds-likes and close sound-alikes replaced.
func (m *VocabMatcher) Apply(text string) (string, []Replacement) {
	if m.Empty() || text == "" {
		return text, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	toks := tokenizeVocab(text)
	var out strings.Builder
	var reps []Replacement
	last := 0
	for i := 0; i < len(toks); {
		n, term, kind := m.matchAt(text, toks, i)
		if n == 0 {
			i++
			continue
		}
		from := text[toks[i].start:toks[i+n-1].end]
		out.WriteString(text[last:toks[i].start])
		start := utf16Len(out.String())
		out.WriteString(term)
		reps = append(reps, Replacement{From: from, To: term, Start: start, End: start + utf16Len(term), Kind: kind})
		last = toks[i+n-1].end
		i += n
	}
	if len(reps) == 0 {
		return text, nil
	}
	out.WriteString(text[last:])
	return out.String(), reps
}

// matchAt finds the longest window starting at token i that should change.
func (m *VocabMatcher) matchAt(text string, toks []vocabToken, i int) (int, string, string) {
	if toks[i].protected {
		return 0, "", ""
	}
	maxN := m.maxWords
	if maxN < 3 {
		maxN = 3
	}
	for n := maxN; n >= 1; n-- {
		if i+n > len(toks) || !joinable(text, toks[i:i+n]) {
			continue
		}
		window := text[toks[i].start:toks[i+n-1].end]
		norm := normalizePhrase(window)
		if m.keep[norm] {
			return 0, "", ""
		}
		if term, ok := m.listed[norm]; ok && n <= m.maxWords {
			if window == term {
				return 0, "", "" // already spelled right
			}
			return n, term, ReplacementListed
		}
	}
	if !m.soundAlike {
		return 0, "", ""
	}
	for n := 3; n >= 1; n-- {
		if i+n > len(toks) || !joinable(text, toks[i:i+n]) {
			continue
		}
		if term := m.soundAlikeTerm(toks[i : i+n]); term != "" {
			return n, term, ReplacementSoundsLike
		}
	}
	return 0, "", ""
}

func (m *VocabMatcher) soundAlikeTerm(window []vocabToken) string {
	allCommon := true
	var b strings.Builder
	for _, t := range window {
		w := strings.ToLower(t.text)
		if !commonEnglish[w] {
			allCommon = false
		}
		b.WriteString(lettersOnly(w))
	}
	// Ordinary English words are never changed by a sound-alike.
	if allCommon {
		return ""
	}
	cand := b.String()
	if len([]rune(cand)) < 4 || m.keep[cand] {
		return ""
	}
	for _, term := range m.byKey[phoneticKey(cand)] {
		target := strings.ToLower(lettersOnly(term))
		if target == cand {
			continue // only spacing or case differs: leave it to the listed match
		}
		if editRatio(cand, target) <= 0.34 {
			return term
		}
	}
	return ""
}

// joinable: the window's tokens are separated only by spaces or hyphens.
func joinable(text string, toks []vocabToken) bool {
	for k := 0; k < len(toks); k++ {
		if toks[k].protected {
			return false
		}
		if k > 0 {
			gap := text[toks[k-1].end:toks[k].start]
			if strings.Trim(gap, " -") != "" || len(gap) > 3 {
				return false
			}
		}
	}
	return true
}

// tokenizeVocab splits text into word tokens. Words inside code, URLs, paths,
// file names and @mentions are marked protected and never changed.
func tokenizeVocab(text string) []vocabToken {
	var toks []vocabToken
	chunkStart := -1
	flush := func(end int) {
		if chunkStart < 0 {
			return
		}
		chunk := text[chunkStart:end]
		protected := strings.ContainsAny(chunk, "/\\@`_<>{}=") || strings.Contains(chunk, "://") || hasInnerDot(chunk)
		wordStart := -1
		for j, r := range chunk {
			isWord := unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'' || r == '’'
			if isWord && wordStart < 0 {
				wordStart = j
			}
			if !isWord && wordStart >= 0 {
				toks = append(toks, vocabToken{text: chunk[wordStart:j], start: chunkStart + wordStart, end: chunkStart + j, protected: protected})
				wordStart = -1
			}
		}
		if wordStart >= 0 {
			toks = append(toks, vocabToken{text: chunk[wordStart:], start: chunkStart + wordStart, end: end, protected: protected})
		}
		chunkStart = -1
	}
	for i, r := range text {
		if unicode.IsSpace(r) {
			flush(i)
			continue
		}
		if chunkStart < 0 {
			chunkStart = i
		}
	}
	flush(len(text))
	// Trim possessive/quote marks so "Fluxboard's" still matches "fluxboard".
	for k := range toks {
		t := strings.TrimRight(toks[k].text, "'’")
		for _, suffix := range []string{"'s", "’s", "'S", "’S"} {
			if len(t) > len(suffix) && strings.HasSuffix(t, suffix) {
				t = strings.TrimSuffix(t, suffix)
				break
			}
		}
		toks[k].end -= len(toks[k].text) - len(t)
		toks[k].text = t
	}
	return toks
}

// hasInnerDot is true for "main.go" or "example.com", not for "done." at a
// sentence end.
func hasInnerDot(chunk string) bool {
	rs := []rune(chunk)
	for i := 1; i < len(rs)-1; i++ {
		if rs[i] == '.' && unicode.IsLetter(rs[i-1]) && unicode.IsLetter(rs[i+1]) {
			return true
		}
	}
	return false
}

func normalizePhrase(s string) string {
	var words []string
	for _, f := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return unicode.IsSpace(r) || r == '-' }) {
		if w := lettersDigits(f); w != "" {
			words = append(words, w)
		}
	}
	return strings.Join(words, " ")
}

func lettersDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s)
}

func lettersOnly(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// phoneticKey is a small English sound key (in the spirit of Metaphone):
// letters that sound alike map together, vowels after the first letter drop,
// repeats collapse. "castrel" and "Kestrel" share a key; "castle" does not.
func phoneticKey(s string) string {
	s = lettersOnly(s)
	for _, p := range [][2]string{
		{"sch", "sk"}, {"tch", "x"}, {"ph", "f"}, {"ck", "k"}, {"gh", ""}, {"sh", "x"}, {"ch", "x"},
		{"th", "0"}, {"qu", "kw"}, {"wh", "w"}, {"dg", "j"}, {"x", "ks"},
	} {
		s = strings.ReplaceAll(s, p[0], p[1])
	}
	if strings.HasPrefix(s, "kn") || strings.HasPrefix(s, "gn") || strings.HasPrefix(s, "wr") {
		s = s[1:]
	}
	rs := []rune(s)
	var b strings.Builder
	var prev rune
	for i, r := range rs {
		switch r {
		case 'c':
			if i+1 < len(rs) && (rs[i+1] == 'e' || rs[i+1] == 'i' || rs[i+1] == 'y') {
				r = 's'
			} else {
				r = 'k'
			}
		case 'q':
			r = 'k'
		case 'z':
			r = 's'
		case 'v':
			r = 'f'
		case 'b':
			if prev == 'm' {
				continue
			}
		}
		vowel := strings.ContainsRune("aeiouy", r)
		if i == 0 {
			if vowel {
				r = 'a'
			}
		} else if vowel || r == 'h' || r == 'w' {
			prev = r
			continue
		}
		if r == prev {
			continue
		}
		b.WriteRune(r)
		prev = r
	}
	return b.String()
}

// editRatio is the Levenshtein distance divided by the longer length.
func editRatio(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 && len(rb) == 0 {
		return 0
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	longer := len(ra)
	if len(rb) > longer {
		longer = len(rb)
	}
	return float64(prev[len(rb)]) / float64(longer)
}

// VocabSuggestion is a spelling the person fixed by hand that they could save:
// Heard is what dictation wrote, Term is what they changed it to.
type VocabSuggestion struct {
	Heard string `json:"heard"`
	Term  string `json:"term"`
}

// SuggestFixes compares dictated text with the person's edit of it and returns
// the word fixes worth saving (at most 3). A fix qualifies only when the two
// spellings sound alike (or differ only in case or spacing) and the new one is
// not ordinary English: rewordings, typed additions and grammar fixes never do.
func SuggestFixes(before, after string) []VocabSuggestion {
	a, b := tokenizeVocab(before), tokenizeVocab(after)
	if len(a) == 0 || len(b) == 0 || len(a) > 400 || len(b) > 400 {
		return nil
	}
	// Word-level longest common subsequence; the unmatched runs are the edits.
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i].text == b[j].text {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out []VocabSuggestion
	seen := map[string]bool{}
	consider := func(ha, hb []vocabToken) {
		if len(ha) == 0 || len(hb) == 0 || len(ha) > 3 || len(hb) > 3 || len(out) >= 3 {
			return
		}
		for _, t := range append(append([]vocabToken{}, ha...), hb...) {
			if t.protected {
				return
			}
		}
		heard := before[ha[0].start:ha[len(ha)-1].end]
		term := after[hb[0].start:hb[len(hb)-1].end]
		heardKey, termKey := lettersOnly(heard), lettersOnly(term)
		if len([]rune(termKey)) < 3 || heard == term {
			return
		}
		allCommon := true
		for _, t := range hb {
			if !commonEnglish[strings.ToLower(t.text)] {
				allCommon = false
			}
		}
		if allCommon {
			return
		}
		if heardKey != termKey && phoneticKey(heardKey) != phoneticKey(termKey) && editRatio(heardKey, termKey) > 0.34 {
			return // a rewording, not a misheard spelling
		}
		if key := strings.ToLower(heard) + "\x00" + term; !seen[key] {
			seen[key] = true
			out = append(out, VocabSuggestion{Heard: heard, Term: term})
		}
	}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		si, sj := i, j
		for i < len(a) && j < len(b) && a[i].text != b[j].text {
			if lcs[i+1][j] >= lcs[i][j+1] {
				i++
			} else {
				j++
			}
		}
		if i == len(a) || j == len(b) {
			i, j = len(a), len(b)
		}
		consider(a[si:i], b[sj:j])
		if i < len(a) && j < len(b) {
			i++
			j++
		}
	}
	return out
}

// commonEnglish words are never turned into a term by a sound-alike match
// (a listed sounds-like still applies). Kept short on purpose: names and
// coined project words are rarely among them.
var commonEnglish = func() map[string]bool {
	words := `a about above after again against all also am an and any are around as ask at away back be because been before being below between both but by call came can come could day did do does doing done down each even every few find first for from get give go good got great had has have having he her here him his how i if in into is it its just keep know last let like little long look made make many may me more most much must my new next no not now of off old on once one only or other our out over own part people place put right said same say see she should show so some still such take tell than that the their them then there these they thing think this those through time to too two under up us use very want was way we well went were what when where which while who why will with work would year yes yet you your
able add again ago agent air already always another answer anything area back bad bit board bored book bring build case change check close code cold course cross data deal dear different door early easy end enough error ever face fact far feel file fine fire fix flow free full fun game general given hand hard head hear help high hold home hope hour house idea issue kind land late lead left less level life light line list live lock lot low main mark matter mean mind miss model move name near need never night note number open order page paper past plan play point power problem public quite rather read real reason rest room run save school sea send set short side simple since small sound space start state step stop story sure system talk team test text thank thing today together top try turn until user value view wait walk watch water week while whole word world write wrong`
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}()
