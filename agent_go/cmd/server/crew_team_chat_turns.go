package server

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/redaction"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// A teammate's synced chat is read by turn, not by saved row (owner, 30 Nov): one turn is what was asked plus
// everything the agent did until the next ask. A saved row is one model step or an empty tool-result row, so one
// exchange was dozens of rows and "what is it working on" took many single-row reads.

const (
	crewTeamTurnRangeDefault = 10
	crewTeamTurnRangeMax     = 30
	crewTeamTurnNow          = 3  // the latest turns shown when no question is given
	crewTeamTurnRequests     = 10 // the person's latest requests shown when no question is given
	crewTeamTurnAskedShort   = 400
	crewTeamTurnReplyShort   = 800
	crewTeamTurnRequestShort = 160
	crewTeamTurnKeep         = 4000 // asked and reply kept per turn; the full turn is read from its lines
	crewTeamTurnRequestsMax  = 200  // requests=true lists at most this many
	crewTeamTurnShortAsk     = 40   // a request this short ("yes, do it") shows the end of the question it answers
	crewTeamTurnBefore       = 200
)

// crewTeamChatArgError is a read the caller asked for wrongly (a bad regex, a turn out of range): a bad request,
// not an access refusal.
type crewTeamChatArgError struct{ error }

func crewTeamChatArg(format string, args ...any) error {
	return crewTeamChatArgError{fmt.Errorf(format, args...)}
}

// crewTeamChatTurn indexes one turn into the numbered lines: lines[start:end].
type crewTeamChatTurn struct {
	start, end int
	agent      bool      // started by another agent's message, not the person
	at         time.Time // when it was asked (zero when the chat kept no time for it)
	asked      string
	reply      string
	tools      []string
}

// crewTeamChatTurnView is one turn in short: what was asked, the agent's last reply and which tools it used.
type crewTeamChatTurnView struct {
	Turn  int    `json:"turn"`
	At    string `json:"at,omitempty"`
	From  string `json:"from"`
	Asked string `json:"asked,omitempty"`
	Reply string `json:"reply,omitempty"`
	Tools string `json:"tools,omitempty"`
}

type crewTeamChatRequest struct {
	Turn  int    `json:"turn"`
	At    string `json:"at,omitempty"`
	Asked string `json:"asked"`
	// Before is the end of the agent's previous reply when the request is a short answer to it ("yes, do it").
	Before string `json:"before,omitempty"`
}

type crewTeamChatFullTurn struct {
	Turn       int    `json:"turn"`
	At         string `json:"at,omitempty"`
	From       string `json:"from"`
	Text       string `json:"text"`
	NextOffset int    `json:"next_offset,omitempty"`
}

type crewTeamChatMatch struct {
	Turn    int    `json:"turn"`
	At      string `json:"at,omitempty"`
	From    string `json:"from"`
	Asked   string `json:"asked,omitempty"`
	Snippet string `json:"snippet"`
}

type crewTeamChatSearchResult struct {
	Turns   int                 `json:"turns"`
	Matches []crewTeamChatMatch `json:"matches"`
	More    bool                `json:"more,omitempty"`
}

// crewTeamChatTurns groups a chat into turns, indexed into the lines chatHistoryLines numbers from the same history
// (one line per non-system message).
func crewTeamChatTurns(history []llmtypes.MessageContent, times []time.Time) []crewTeamChatTurn {
	var turns []crewTeamChatTurn
	line := 0
	for i, m := range history {
		role := strings.ToLower(string(m.Role))
		if role == "system" {
			continue
		}
		var at time.Time
		if i < len(times) {
			at = times[i]
		}
		text := crewTeamMessageText(m)
		if asked, ok := crewTeamTurnAsk(role, text); ok || len(turns) == 0 {
			if len(turns) > 0 {
				turns[len(turns)-1].end = line
			}
			turns = append(turns, crewTeamChatTurn{start: line, agent: crewTeamFromAgent(asked), asked: crewTeamKeep(asked), at: at})
			if ok {
				line++
				continue
			}
		}
		t := &turns[len(turns)-1]
		if t.at.IsZero() {
			t.at = at
		}
		if role == "ai" || role == "assistant" {
			if strings.TrimSpace(text) != "" {
				t.reply = crewTeamKeep(text)
			}
			for _, part := range m.Parts {
				if c, ok := part.(llmtypes.ToolCall); ok && c.FunctionCall != nil && c.FunctionCall.Name != "" {
					t.tools = append(t.tools, c.FunctionCall.Name)
				}
			}
		}
		line++
	}
	if len(turns) > 0 {
		turns[len(turns)-1].end = line
	}
	return turns
}

func crewTeamMessageText(m llmtypes.MessageContent) string {
	var parts []string
	for _, part := range m.Parts {
		if p, ok := part.(llmtypes.TextContent); ok {
			if text := strings.TrimSpace(p.Text); text != "" {
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

// crewTeamTurnAsk: a typed message starts a turn; tool results, notices and the CLI's own commands do not.
func crewTeamTurnAsk(role, text string) (string, bool) {
	if role != "human" && role != "user" {
		return "", false
	}
	text = cleanChatHistoryQuery(text)
	if text == "" || shouldSkipChatHistoryPreviewText(text) || isClaudeLocalCommandMessage(role, text) || crewTeamCLIRow(text) {
		return "", false
	}
	// Claude Code saves a pasted screenshot as its own message, "[Image: original 2644x1862, …]", next to the typed
	// words; it is part of that ask, not a new request.
	text = strings.TrimSpace(crewTeamImageNote.ReplaceAllString(text, ""))
	return text, text != ""
}

// crewTeamCLIRow is a row Claude Code saves as the person's though it is no request to the agent: a shell command the
// person ran with ! and its output, a skill's text loaded by a slash command, or the note left by pressing Esc (live,
// 30 Nov: these filled a teammate's request list).
func crewTeamCLIRow(text string) bool {
	for _, prefix := range []string{"<bash-input>", "<bash-stdout>", "<bash-stderr>", "Base directory for this skill:", "[Request interrupted by user"} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

var crewTeamImageNote = regexp.MustCompile(`(?m)^\[Image(?: #\d+)?(?::[^\]\n]*)?\]\s*$`)

// crewTeamFromAgent: an AgentWorks message delivered into the chat, or one Claude relays from another session.
func crewTeamFromAgent(text string) bool {
	return strings.Contains(text, "AgentWorks message from ") || strings.Contains(text, "<<<BEGIN msg-") ||
		strings.Contains(text, "came from another Claude session")
}

func crewTeamKeep(text string) string { return crewTeamClip(redaction.Text(text), crewTeamTurnKeep) }

// crewTeamClip shortens to n runes on one line.
func crewTeamClip(text string, n int) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	if len(runes) > n {
		return string(runes[:n-1]) + "…"
	}
	return string(runes)
}

// crewTeamFitOneMessage cuts a prompt that is queued as one agent message to
// max runes, keeping its line breaks (crewTeamClip would flatten them).
func crewTeamFitOneMessage(prompt string, max int) string {
	runes := []rune(prompt)
	if len(runes) <= max {
		return prompt
	}
	return string(runes[:max-60]) + "\n[truncated to fit one agent message]\n"
}

func (t crewTeamChatTurn) from() string {
	if t.agent {
		return "agent"
	}
	return "person"
}

func (t crewTeamChatTurn) when() string {
	if t.at.IsZero() {
		return ""
	}
	return t.at.UTC().Format(time.RFC3339)
}

func (t crewTeamChatTurn) view(n int) crewTeamChatTurnView {
	return crewTeamChatTurnView{Turn: n, At: t.when(), From: t.from(), Asked: crewTeamClip(t.asked, crewTeamTurnAskedShort), Reply: crewTeamClip(t.reply, crewTeamTurnReplyShort), Tools: crewTeamToolCounts(t.tools)}
}

// crewTeamToolCounts: "Bash ×8, Read ×4", most used first.
func crewTeamToolCounts(tools []string) string {
	if len(tools) == 0 {
		return ""
	}
	count := map[string]int{}
	var order []string
	for _, name := range tools {
		if count[name] == 0 {
			order = append(order, name)
		}
		count[name]++
	}
	sort.SliceStable(order, func(i, j int) bool { return count[order[i]] > count[order[j]] })
	out := make([]string, len(order))
	for i, name := range order {
		out[i] = fmt.Sprintf("%s ×%d", name, count[name])
	}
	return strings.Join(out, ", ")
}

// crewTeamChatOverview answers a read with no question: what it is doing now (the latest turns) and why (the
// person's latest requests, one line each).
func crewTeamChatOverview(turns []crewTeamChatTurn) (now []crewTeamChatTurnView, requests []crewTeamChatRequest) {
	for i := max(0, len(turns)-crewTeamTurnNow); i < len(turns); i++ {
		now = append(now, turns[i].view(i+1))
	}
	for i := len(turns) - 1; i >= 0 && len(requests) < crewTeamTurnRequests; i-- {
		if !turns[i].agent && turns[i].asked != "" {
			requests = append(requests, crewTeamChatRequest{Turn: i + 1, At: turns[i].when(), Asked: crewTeamClip(turns[i].asked, crewTeamTurnRequestShort)})
		}
	}
	for i, j := 0, len(requests)-1; i < j; i, j = i+1, j-1 {
		requests[i], requests[j] = requests[j], requests[i]
	}
	return now, requests
}

// crewTeamChatWindow is a since/until filter on when a turn was asked; the zero window takes every turn.
type crewTeamChatWindow struct{ since, until time.Time }

func (w crewTeamChatWindow) set() bool { return !w.since.IsZero() || !w.until.IsZero() }

func (w crewTeamChatWindow) has(t crewTeamChatTurn) bool {
	if !w.set() {
		return true
	}
	return !t.at.IsZero() && (w.since.IsZero() || !t.at.Before(w.since)) && (w.until.IsZero() || t.at.Before(w.until))
}

// crewTeamChatTime reads since/until: a date (2026-11-24), a time (RFC 3339) or an age back from now (90m, 36h, 7d).
func crewTeamChatTime(value string, now time.Time) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, nil
	}
	if n, unit := strings.TrimRight(value, "dhm"), strings.TrimLeft(value, "0123456789"); n != "" && len(unit) == 1 {
		if count, err := strconv.Atoi(n); err == nil && count >= 0 {
			step := map[string]time.Duration{"d": 24 * time.Hour, "h": time.Hour, "m": time.Minute}[unit]
			return now.Add(-time.Duration(count) * step), nil
		}
	}
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t, nil
	}
	if t, err := time.Parse("2006-01-02", value); err == nil {
		return t, nil
	}
	return time.Time{}, crewTeamChatArg("%q is not a time: use a date (2026-11-24), a time (2026-11-24T09:00:00Z) or an age (36h, 7d)", value)
}

// crewTeamChatRange reads limit turns from turn from (1-based); a negative from counts back from the newest. With a
// window and no from, it starts at the window's first turn; turns outside the window are skipped.
func crewTeamChatRange(turns []crewTeamChatTurn, from, limit int, w crewTeamChatWindow) ([]crewTeamChatTurnView, error) {
	if limit <= 0 {
		limit = crewTeamTurnRangeDefault
	}
	limit = min(limit, crewTeamTurnRangeMax)
	if len(turns) == 0 && from <= 0 && w.set() {
		return []crewTeamChatTurnView{}, nil
	}
	if from == 0 {
		from = 1
	}
	if from < 0 {
		from = max(1, len(turns)+from+1)
	}
	if from < 1 || from > len(turns) {
		return nil, crewTeamChatArg("from must be between 1 and %d, or negative to count back from the newest turn", len(turns))
	}
	out := []crewTeamChatTurnView{}
	for i := from - 1; i < len(turns) && len(out) < limit; i++ {
		if w.has(turns[i]) {
			out = append(out, turns[i].view(i+1))
		}
	}
	return out, nil
}

// crewTeamChatRequests lists what the person asked, oldest first, one line each, in the window or the whole chat.
// A short request shows the end of the agent's reply before it, which is the question it decides.
func crewTeamChatRequests(turns []crewTeamChatTurn, w crewTeamChatWindow) (out []crewTeamChatRequest, more bool) {
	out = []crewTeamChatRequest{}
	for i, t := range turns {
		if t.agent || t.asked == "" || !w.has(t) {
			continue
		}
		if len(out) == crewTeamTurnRequestsMax {
			return out, true
		}
		r := crewTeamChatRequest{Turn: i + 1, At: t.when(), Asked: crewTeamClip(t.asked, crewTeamTurnRequestShort)}
		if i > 0 && len([]rune(t.asked)) <= crewTeamTurnShortAsk {
			if reply := []rune(strings.Join(strings.Fields(turns[i-1].reply), " ")); len(reply) > 0 {
				r.Before = string(reply[max(0, len(reply)-crewTeamTurnBefore):])
				if len(reply) > crewTeamTurnBefore {
					r.Before = "…" + r.Before
				}
			}
		}
		out = append(out, r)
	}
	return out, false
}

// crewTeamChatUntimed counts turns the chat kept no time for (saved before times were kept).
func crewTeamChatUntimed(turns []crewTeamChatTurn) int {
	n := 0
	for _, t := range turns {
		if t.at.IsZero() {
			n++
		}
	}
	return n
}

// crewTeamChatTurnText is one whole turn: every message with its tool calls and results, paged like a chat line.
func crewTeamChatTurnText(lines []chatHistoryLine, turns []crewTeamChatTurn, n, offset int) (crewTeamChatFullTurn, error) {
	if n < 1 || n > len(turns) {
		return crewTeamChatFullTurn{}, crewTeamChatArg("turn must be between 1 and %d", len(turns))
	}
	t := turns[n-1]
	var parts []string
	for _, l := range lines[t.start:min(t.end, len(lines))] {
		if strings.TrimSpace(l.Text) != "" {
			parts = append(parts, "["+l.Role+"] "+l.Text)
		}
	}
	text := strings.Join(parts, "\n\n")
	if offset < 0 || offset > 0 && offset >= len(text) {
		return crewTeamChatFullTurn{}, crewTeamChatArg("offset must be between 0 and %d for turn %d; a read without next_offset was its last part", max(0, len(text)-1), n)
	}
	out := crewTeamChatFullTurn{Turn: n, At: t.when(), From: t.from()}
	text = text[offset:]
	if len(text) > chatHistoryReadPageBytes {
		cut := chatHistoryReadPageBytes
		for cut > 0 && !utf8RuneStart(text[cut]) {
			cut--
		}
		text, out.NextOffset = text[:cut], offset+cut
	}
	out.Text = text
	return out, nil
}

// crewTeamChatSearch finds turns whose messages match, newest first, one match per turn. A regex is RE2, so any
// pattern runs in linear time.
func crewTeamChatSearch(lines []chatHistoryLine, turns []crewTeamChatTurn, query string, regex bool, w crewTeamChatWindow) (crewTeamChatSearchResult, error) {
	if len(query) < 2 || len(query) > 200 {
		return crewTeamChatSearchResult{}, crewTeamChatArg("query must be 2 to 200 characters")
	}
	find := func(text string) (int, int) {
		at := strings.Index(strings.ToLower(text), strings.ToLower(query))
		if at < 0 {
			return -1, -1
		}
		return at, at + len(query)
	}
	if regex {
		re, err := regexp.Compile("(?i)" + query)
		if err != nil {
			return crewTeamChatSearchResult{}, crewTeamChatArg("query is not a valid regular expression: %v", err)
		}
		find = func(text string) (int, int) {
			if loc := re.FindStringIndex(text); loc != nil {
				return loc[0], loc[1]
			}
			return -1, -1
		}
	}
	out := crewTeamChatSearchResult{Turns: len(turns), Matches: []crewTeamChatMatch{}}
	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		if !w.has(t) {
			continue
		}
		for _, l := range lines[t.start:min(t.end, len(lines))] {
			start, end := find(l.Text)
			if start < 0 {
				continue
			}
			if len(out.Matches) == chatHistoryReadMatches {
				out.More = true
				return out, nil
			}
			out.Matches = append(out.Matches, crewTeamChatMatch{Turn: i + 1, At: t.when(), From: t.from(), Asked: crewTeamClip(t.asked, 120), Snippet: crewTeamSnippet(l.Text, start, end)})
			break
		}
	}
	return out, nil
}

func crewTeamSnippet(text string, start, end int) string {
	from := max(0, start-chatHistoryReadSnippet/2)
	for from > 0 && !utf8RuneStart(text[from]) {
		from--
	}
	to := min(len(text), max(end, from+chatHistoryReadSnippet))
	for to < len(text) && !utf8RuneStart(text[to]) {
		to++
	}
	snippet := strings.Join(strings.Fields(text[from:to]), " ")
	if from > 0 {
		snippet = "…" + snippet
	}
	if to < len(text) {
		snippet += "…"
	}
	return snippet
}
