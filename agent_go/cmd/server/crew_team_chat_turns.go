package server

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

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
)

// crewTeamChatTurn indexes one turn into the numbered lines: lines[start:end].
type crewTeamChatTurn struct {
	start, end int
	agent      bool // started by another agent's message, not the person
	asked      string
	reply      string
	tools      []string
}

// crewTeamChatTurnView is one turn in short: what was asked, the agent's last reply and which tools it used.
type crewTeamChatTurnView struct {
	Turn  int    `json:"turn"`
	From  string `json:"from"`
	Asked string `json:"asked,omitempty"`
	Reply string `json:"reply,omitempty"`
	Tools string `json:"tools,omitempty"`
}

type crewTeamChatRequest struct {
	Turn  int    `json:"turn"`
	Asked string `json:"asked"`
}

type crewTeamChatFullTurn struct {
	Turn       int    `json:"turn"`
	From       string `json:"from"`
	Text       string `json:"text"`
	NextOffset int    `json:"next_offset,omitempty"`
}

type crewTeamChatMatch struct {
	Turn    int    `json:"turn"`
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
func crewTeamChatTurns(history []llmtypes.MessageContent) []crewTeamChatTurn {
	var turns []crewTeamChatTurn
	line := 0
	for _, m := range history {
		role := strings.ToLower(string(m.Role))
		if role == "system" {
			continue
		}
		text := crewTeamMessageText(m)
		if asked, ok := crewTeamTurnAsk(role, text); ok || len(turns) == 0 {
			if len(turns) > 0 {
				turns[len(turns)-1].end = line
			}
			turns = append(turns, crewTeamChatTurn{start: line, agent: crewTeamFromAgent(asked), asked: crewTeamKeep(asked)})
			if ok {
				line++
				continue
			}
		}
		t := &turns[len(turns)-1]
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
	if text == "" || shouldSkipChatHistoryPreviewText(text) || isClaudeLocalCommandMessage(role, text) {
		return "", false
	}
	// Claude Code saves a pasted screenshot as its own message, "[Image: original 2644x1862, …]", next to the typed
	// words; it is part of that ask, not a new request.
	text = strings.TrimSpace(crewTeamImageNote.ReplaceAllString(text, ""))
	return text, text != ""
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

func (t crewTeamChatTurn) from() string {
	if t.agent {
		return "agent"
	}
	return "person"
}

func (t crewTeamChatTurn) view(n int) crewTeamChatTurnView {
	return crewTeamChatTurnView{Turn: n, From: t.from(), Asked: crewTeamClip(t.asked, crewTeamTurnAskedShort), Reply: crewTeamClip(t.reply, crewTeamTurnReplyShort), Tools: crewTeamToolCounts(t.tools)}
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
			requests = append(requests, crewTeamChatRequest{Turn: i + 1, Asked: crewTeamClip(turns[i].asked, crewTeamTurnRequestShort)})
		}
	}
	for i, j := 0, len(requests)-1; i < j; i, j = i+1, j-1 {
		requests[i], requests[j] = requests[j], requests[i]
	}
	return now, requests
}

// crewTeamChatRange reads limit turns from turn from (1-based); a negative from counts back from the newest.
func crewTeamChatRange(turns []crewTeamChatTurn, from, limit int) ([]crewTeamChatTurnView, error) {
	if limit <= 0 {
		limit = crewTeamTurnRangeDefault
	}
	limit = min(limit, crewTeamTurnRangeMax)
	if from < 0 {
		from = max(1, len(turns)+from+1)
	}
	if from < 1 || from > len(turns) {
		return nil, fmt.Errorf("from must be between 1 and %d, or negative to count back from the newest turn", len(turns))
	}
	var out []crewTeamChatTurnView
	for i := from - 1; i < len(turns) && len(out) < limit; i++ {
		out = append(out, turns[i].view(i+1))
	}
	return out, nil
}

// crewTeamChatTurnText is one whole turn: every message with its tool calls and results, paged like a chat line.
func crewTeamChatTurnText(lines []chatHistoryLine, turns []crewTeamChatTurn, n, offset int) (crewTeamChatFullTurn, error) {
	if n < 1 || n > len(turns) {
		return crewTeamChatFullTurn{}, fmt.Errorf("turn must be between 1 and %d", len(turns))
	}
	t := turns[n-1]
	var parts []string
	for _, l := range lines[t.start:min(t.end, len(lines))] {
		if strings.TrimSpace(l.Text) != "" {
			parts = append(parts, "["+l.Role+"] "+l.Text)
		}
	}
	text := strings.Join(parts, "\n\n")
	if offset < 0 || offset > len(text) {
		offset = 0
	}
	out := crewTeamChatFullTurn{Turn: n, From: t.from()}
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
func crewTeamChatSearch(lines []chatHistoryLine, turns []crewTeamChatTurn, query string, regex bool) (crewTeamChatSearchResult, error) {
	if len(query) < 2 || len(query) > 200 {
		return crewTeamChatSearchResult{}, fmt.Errorf("query must be 2 to 200 characters")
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
			return crewTeamChatSearchResult{}, fmt.Errorf("query is not a valid regular expression: %v", err)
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
		for _, l := range lines[t.start:min(t.end, len(lines))] {
			start, end := find(l.Text)
			if start < 0 {
				continue
			}
			if len(out.Matches) == chatHistoryReadMatches {
				out.More = true
				return out, nil
			}
			out.Matches = append(out.Matches, crewTeamChatMatch{Turn: i + 1, From: t.from(), Asked: crewTeamClip(t.asked, 120), Snippet: crewTeamSnippet(l.Text, start, end)})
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
