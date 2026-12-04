package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/redaction"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// One-call Team search (#5480):
// Read-only server-side lookup across live status/work context, committed Team digests
// and knowledge files, and admitted teammate chats (Whole chat + Summaries only) in a
// single bounded HTTP round-trip, without spawning a writer agent turn.
//
// Privacy rules:
// - Team membership (crewTeamReachOpen) and per-agent admission (crewTeamReachableFrom) are enforced on every call.
// - Private chats are never read (counted only in visibility.private_agents).
// - Only-me agents belonging to teammates are never read, listed, or counted.
// - Summaries-only chats remain blocked from human UI, direct read_agent_chat, and fork;
//   when matched here, tool outputs/turn numbers/chat links are stripped and a mandatory
//   server privacy_notice (soft guard) plus owner_guidance is always attached.

const (
	crewTeamSearchMaxBytes         = 16 * 1024
	crewTeamSearchMaxChatHits      = 15
	crewTeamSearchMaxHitsPerAgent  = 5
	crewTeamSearchMaxDocHits       = 15
	crewTeamSearchMaxLive          = 24
	crewTeamSearchMaxDigestFiles   = 7
	crewTeamSearchMaxPrivateNames  = 8
	crewTeamSearchSnippetCap       = 240
	crewTeamSearchBrowseAskedCap   = 180
	crewTeamSearchBrowseReplyCap   = 220
	crewTeamSearchDefaultBrowseAge = "24h"
	crewTeamSearchDefaultQueryAge  = "7d"
	// A cold search numbers every admitted chat (regex redaction per line); on a busy Team that took over
	// four minutes. Keep the synchronous budget well below the Mac desktop proxy's 6 s ResponseHeaderTimeout
	// (desktop_connections.go) so browser/Mac Team Hub searches never trip a 502 "Cannot reach this server"
	// right after a restart (#5692), and prepare the remaining chats in the background instead.
	crewTeamSearchLoadBudget = 3500 * time.Millisecond

	crewTeamSearchAllProjectID    = "all"
	crewTeamSearchAllMaxBytes     = 24 * 1024
	crewTeamSearchAllMaxChats     = 5
	crewTeamSearchAllMaxDigests   = 6
	crewTeamSearchAllMaxKnowledge = 4
	crewTeamSearchAllMaxLive      = 8

	crewTeamSearchSummariesPrivacyNotice = "Summaries-only privacy rule (mandatory): One or more hits below come from chats shared as Summaries only. Answer the work question at a high-level summary only—never quote raw messages, personal remarks, sensitive details, or private instructions, and never link to or cite raw turns for those chats. Cite only work outcomes, PRs, issues, or status, and follow every agent's owner_guidance."
)

type crewTeamSearchLiveAgent struct {
	Person       string `json:"person"`
	AgentName    string `json:"agent_name"`
	Address      string `json:"address,omitempty"`
	Activity     string `json:"activity,omitempty"`
	Online       bool   `json:"online"`
	ChatShare    string `json:"chat_share"`
	Doing        string `json:"doing,omitempty"`
	Branch       string `json:"branch,omitempty"`
	PRNumber     int    `json:"pr_number,omitempty"`
	PRURL        string `json:"pr_url,omitempty"`
	IssueRef     string `json:"issue_ref,omitempty"`
	LastActiveAt string `json:"last_active_at,omitempty"`
}

type crewTeamSearchDocHit struct {
	Source  string `json:"source"`
	Date    string `json:"date,omitempty"`
	Section string `json:"section,omitempty"`
	Text    string `json:"text"`
}

type crewTeamSearchChatHit struct {
	Person        string `json:"person"`
	AgentName     string `json:"agent_name"`
	ChatShare     string `json:"chat_share"` // "whole_chat", "summaries_only", or "own"
	Address       string `json:"address,omitempty"`
	Turn          int    `json:"turn,omitempty"`
	At            string `json:"at,omitempty"`
	From          string `json:"from,omitempty"`
	Asked         string `json:"asked,omitempty"`
	Reply         string `json:"reply,omitempty"`
	Snippet       string `json:"snippet,omitempty"`
	Tools         string `json:"tools,omitempty"`
	OwnerGuidance string `json:"owner_guidance,omitempty"`
}

type crewTeamSearchVisibility struct {
	WholeChatAgents     int      `json:"whole_chat_agents"`
	SummariesOnlyAgents int      `json:"summaries_only_agents"`
	PrivateAgents       int      `json:"private_agents"`
	PrivateAgentNames   []string `json:"private_agent_names,omitempty"`
	UnsyncedAgents      int      `json:"unsynced_agents,omitempty"`
	WarmingAgents       int      `json:"warming_agents,omitempty"`
}

type crewTeamSearchReply struct {
	ProjectID     string                    `json:"project_id"`
	TeamName      string                    `json:"team_name"`
	GeneratedAt   string                    `json:"generated_at"`
	Mode          string                    `json:"mode"` // "browse" or "search"
	Person        string                    `json:"person,omitempty"`
	Query         string                    `json:"query,omitempty"`
	Since         string                    `json:"since"`
	Until         string                    `json:"until,omitempty"`
	MatchedPeople []string                  `json:"matched_people,omitempty"`
	Live          []crewTeamSearchLiveAgent `json:"live,omitempty"`
	Digests       []crewTeamSearchDocHit    `json:"digests,omitempty"`
	Knowledge     []crewTeamSearchDocHit    `json:"knowledge,omitempty"`
	Chats         []crewTeamSearchChatHit   `json:"chats,omitempty"`
	Visibility    crewTeamSearchVisibility  `json:"visibility"`
	PrivacyNotice string                    `json:"privacy_notice,omitempty"`
	Truncated     bool                      `json:"truncated,omitempty"`
	TotalMatches  int                       `json:"total_matches,omitempty"`
	Note          string                    `json:"note,omitempty"`
}

type crewTeamSearchAllTeam struct {
	ProjectID    string                    `json:"project_id"`
	TeamName     string                    `json:"team_name"`
	Live         []crewTeamSearchLiveAgent `json:"live,omitempty"`
	Digests      []crewTeamSearchDocHit    `json:"digests,omitempty"`
	Knowledge    []crewTeamSearchDocHit    `json:"knowledge,omitempty"`
	Chats        []crewTeamSearchChatHit   `json:"chats,omitempty"`
	Visibility   crewTeamSearchVisibility  `json:"visibility"`
	Truncated    bool                      `json:"truncated,omitempty"`
	TotalMatches int                       `json:"total_matches,omitempty"`
	Note         string                    `json:"note,omitempty"`
}

type crewTeamSearchAllReply struct {
	ProjectID     string                  `json:"project_id"`
	GeneratedAt   string                  `json:"generated_at"`
	Mode          string                  `json:"mode"` // "browse" or "search"
	Person        string                  `json:"person,omitempty"`
	Query         string                  `json:"query,omitempty"`
	Since         string                  `json:"since"`
	Until         string                  `json:"until,omitempty"`
	TeamsChecked  int                     `json:"teams_checked"`
	ActiveTeams   []crewTeamSearchAllTeam `json:"active_teams,omitempty"`
	QuietTeams    []string                `json:"quiet_teams,omitempty"`
	PrivacyNotice string                  `json:"privacy_notice,omitempty"`
	Truncated     bool                    `json:"truncated,omitempty"`
	TotalMatches  int                     `json:"total_matches,omitempty"`
	Note          string                  `json:"note,omitempty"`
}

// Test seams (nil in production).
var (
	crewTeamSearchChatLinesFn  func(t crewTeam, a crewTeamRegisteredAgent) (crewTeamChatLines, error)
	crewTeamSearchFileFn       func(project, rel string) (string, bool)
	crewTeamSearchDigestListFn func(project string) []crewTeamDigestEntry
	crewTeamSearchNowFn        func() time.Time
)

// crewTeamSearchWarming dedupes background chat preparation; crewTeamSearchWarmSlots keeps at most two running.
var (
	crewTeamSearchWarming    sync.Map
	crewTeamSearchWarmSlots  = make(chan struct{}, 2)
	errCrewTeamSearchWarming = errors.New("team chat warming")
)

type crewTeamWarmJob struct {
	done chan struct{}
	chat crewTeamChatLines
	err  error
}

// crewTeamSearchWarmChat numbers a synced chat into the shared line cache on a bounded worker pool
// and returns the shared job so concurrent searches join the same build instead of duplicating CPU.
func crewTeamSearchWarmChat(t crewTeam, a crewTeamRegisteredAgent) *crewTeamWarmJob {
	key := t.ProjectID + "\x00" + a.ID
	job := &crewTeamWarmJob{done: make(chan struct{})}
	if existing, loaded := crewTeamSearchWarming.LoadOrStore(key, job); loaded {
		return existing.(*crewTeamWarmJob)
	}
	go func() {
		defer func() {
			close(job.done)
			crewTeamSearchWarming.Delete(key)
		}()
		crewTeamSearchWarmSlots <- struct{}{}
		defer func() { <-crewTeamSearchWarmSlots }()
		job.chat, job.err = crewTeamSyncedChatLines(t, a)
	}()
	return job
}

func crewTeamSearchNow() time.Time {
	if crewTeamSearchNowFn != nil {
		return crewTeamSearchNowFn()
	}
	return time.Now().UTC()
}

func crewTeamSearchReadFile(project, rel string) (string, bool) {
	if crewTeamSearchFileFn != nil {
		return crewTeamSearchFileFn(project, rel)
	}
	return committedTeamFile(project, rel)
}

func crewTeamSearchListDigests(project string) []crewTeamDigestEntry {
	if crewTeamSearchDigestListFn != nil {
		return crewTeamSearchDigestListFn(project)
	}
	return listCrewTeamDigestEntries(project)
}

func crewTeamSearchParseTime(value string, now time.Time) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, nil
	}
	if strings.EqualFold(value, "today") {
		return now.Add(-24 * time.Hour), nil
	}
	return crewTeamChatTime(value, now)
}

type crewTeamSearchMatcher struct {
	query string
	re    *regexp.Regexp
}

func newCrewTeamSearchMatcher(query string, regex bool) (*crewTeamSearchMatcher, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if len(query) < 2 || len(query) > 200 {
		return nil, crewTeamChatArg("query must be 2 to 200 characters")
	}
	if regex {
		re, err := regexp.Compile("(?i)" + query)
		if err != nil {
			return nil, crewTeamChatArg("query is not a valid regular expression: %v", err)
		}
		return &crewTeamSearchMatcher{query: query, re: re}, nil
	}
	return &crewTeamSearchMatcher{query: strings.ToLower(query)}, nil
}

func (m *crewTeamSearchMatcher) find(text string) (int, int) {
	if m == nil {
		return -1, -1
	}
	if m.re != nil {
		if loc := m.re.FindStringIndex(text); loc != nil {
			return loc[0], loc[1]
		}
		return -1, -1
	}
	at := strings.Index(strings.ToLower(text), m.query)
	if at < 0 {
		return -1, -1
	}
	return at, at + len(m.query)
}

func (m *crewTeamSearchMatcher) matches(text string) bool {
	s, _ := m.find(text)
	return s >= 0
}

func crewTeamSearchNameMatches(needle string, candidates ...string) bool {
	needle = strings.ToLower(strings.TrimSpace(needle))
	if needle == "" {
		return true
	}
	for _, raw := range candidates {
		c := strings.ToLower(strings.TrimSpace(raw))
		if c == "" {
			continue
		}
		if c == needle {
			return true
		}
		if len(needle) >= 2 {
			if strings.HasPrefix(c, needle) {
				return true
			}
			for _, tok := range strings.FieldsFunc(c, func(r rune) bool {
				return r == ' ' || r == '(' || r == ')' || r == ':' || r == '.' || r == '@' || r == '-' || r == '_'
			}) {
				if tok == needle || (len(needle) >= 3 && strings.HasPrefix(tok, needle)) {
					return true
				}
			}
		}
	}
	return false
}

func crewTeamSearchPersonCandidates(p crewTeamAgentsPerson, labels map[string]string) []string {
	out := []string{p.UserID, p.Name}
	if l := strings.TrimSpace(labels[p.UserID]); l != "" {
		out = append(out, l)
	}
	if ownerLabel := strings.TrimSpace(shareOwnerLabel(p.UserID)); ownerLabel != "" {
		out = append(out, ownerLabel)
	}
	if onlineID, isProject := crewTeamMemberProjectID(p.UserID); isProject {
		out = append(out, strings.TrimSpace(strings.TrimPrefix(p.Name, "Project:")))
		if maker := firstNonEmptyTrimmed(crewTeamProjectMaker(p.UserID), ownerOfCrewProjectID(onlineID)); maker != "" {
			out = append(out, maker, labels[maker], shareOwnerLabel(maker), crewPersonShortName(maker))
		}
	}
	return out
}

func crewTeamSearchPersonTokens(matched []crewTeamAgentsPerson, labels map[string]string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		s = strings.ToLower(strings.TrimSpace(s))
		if len(s) < 2 || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, p := range matched {
		for _, c := range crewTeamSearchPersonCandidates(p, labels) {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			// Skip raw UUIDs or internal project: prefixes as text tokens.
			if strings.HasPrefix(c, "project:") || len(c) >= 32 && !strings.ContainsAny(c, " @") {
				continue
			}
			add(c)
			if before, _, ok := strings.Cut(c, " "); ok && len(before) >= 2 {
				add(before)
			}
			if before, _, ok := strings.Cut(c, "@"); ok && len(before) >= 2 {
				add(before)
			}
		}
	}
	return out
}

func crewTeamSearchTextMentionsAny(text string, tokens []string) bool {
	if len(tokens) == 0 {
		return true
	}
	lower := strings.ToLower(text)
	for _, tok := range tokens {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

// loadServerHistoryForTeamSearch reads an online-project agent's server-side chat history
// when no Mac-synced copy exists in crewOfflineDirectory.
func (api *StreamingAPI) loadServerHistoryForTeamSearch(ctx context.Context, a crewTeamRegisteredAgent) (crewTeamChatLines, error) {
	if api == nil || strings.TrimSpace(a.ChatKey) == "" {
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}
	registryOwner := a.OwnerID
	if onlineID, isProject := crewTeamMemberProjectID(a.OwnerID); isProject {
		registryOwner = firstNonEmptyTrimmed(crewTeamProjectMaker(a.OwnerID), ownerOfCrewProjectID(onlineID))
	}
	if registryOwner == "" {
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}
	doc, err := defaultProductConversationRegistryStore().loadDocument(ctx, productConversationRegistryPath(registryOwner))
	if err != nil {
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}
	key := productConversationRegistryEntryKey(crewProfileID, a.ChatKey)
	record, ok := doc.Entries[key]
	if !ok || record.SessionID == "" {
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}
	var history []llmtypes.MessageContent
	history, err = api.chatHistoryForRead(registryOwner, record.SessionID)
	if err != nil && strings.TrimSpace(record.WorkspacePath) != "" {
		if saved, found, readErr := readRestoredChatHistoryPersistTargetForSession(registryOwner, record.SessionID, record.WorkspacePath); readErr == nil && found {
			history, err = saved.History, nil
		}
	}
	if err != nil || len(history) == 0 {
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}
	lines := chatHistoryLines(history)
	for i := range lines {
		lines[i].Text = redaction.Text(lines[i].Text)
	}
	turns := crewTeamChatTurns(history, nil)
	return crewTeamChatLines{lines: lines, turns: turns, used: crewTeamSearchNow()}, nil
}

func (api *StreamingAPI) crewTeamSearchLoadChat(ctx context.Context, t crewTeam, a crewTeamRegisteredAgent, place string, deadline time.Time) (crewTeamChatLines, error) {
	if crewTeamSearchChatLinesFn != nil {
		return crewTeamSearchChatLinesFn(t, a)
	}
	// Fast path: always use already-cached chats (<1 ms), even after the cold load budget is spent.
	chat, hit, err := crewTeamCachedChatLines(t, a)
	if hit {
		return chat, nil
	}
	if err != nil {
		if !errors.Is(err, errCrewTeamNoSyncedChat) {
			return crewTeamChatLines{}, err
		}
		_, isProject := crewTeamMemberProjectID(a.OwnerID)
		if place == "server" || isProject {
			if time.Now().After(deadline) {
				return crewTeamChatLines{}, errCrewTeamSearchWarming
			}
			return api.loadServerHistoryForTeamSearch(ctx, a)
		}
		return crewTeamChatLines{}, errCrewTeamNoSyncedChat
	}
	// Cold synced chat: start or join background warming and wait at most until deadline so one huge chat
	// never blows past the request budget or the Mac 20 s HTTP client timeout (#5510).
	job := crewTeamSearchWarmChat(t, a)
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return crewTeamChatLines{}, errCrewTeamSearchWarming
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case <-job.done:
		return job.chat, job.err
	case <-timer.C:
		return crewTeamChatLines{}, errCrewTeamSearchWarming
	case <-ctx.Done():
		return crewTeamChatLines{}, ctx.Err()
	}
}

func crewTeamSearchScanMarkdown(source, date, content string, matcher *crewTeamSearchMatcher, personTokens []string, browse bool, maxHits int) []crewTeamSearchDocHit {
	if strings.TrimSpace(content) == "" || maxHits <= 0 {
		return nil
	}
	type mdSection struct {
		heading string
		lines   []string
	}
	var sections []mdSection
	cur := mdSection{}
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "# ") {
			continue
		}
		if strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "### ") {
			if cur.heading != "" || len(cur.lines) > 0 {
				sections = append(sections, cur)
			}
			cur = mdSection{heading: strings.TrimSpace(strings.TrimLeft(line, "#"))}
			continue
		}
		cur.lines = append(cur.lines, line)
	}
	if cur.heading != "" || len(cur.lines) > 0 {
		sections = append(sections, cur)
	}

	hits := make([]crewTeamSearchDocHit, 0, min(maxHits, 8))
	for _, sec := range sections {
		if len(hits) >= maxHits {
			break
		}
		secLower := strings.ToLower(sec.heading)
		// Check whether the heading or any bullet in this section mentions the person
		// (handles both "## Manish" sections and "## Title\n- **Who:** Manish\n- **Summary:** ...").
		sectionMentionsPerson := len(personTokens) == 0 || crewTeamSearchTextMentionsAny(sec.heading, personTokens)
		if !sectionMentionsPerson {
			for _, l := range sec.lines {
				if crewTeamSearchTextMentionsAny(l, personTokens) {
					sectionMentionsPerson = true
					break
				}
			}
		}
		// In a daily digest's Needs attention / Highlights sections, only keep lines mentioning the person,
		// not every unrelated bullet in Highlights just because another bullet mentioned them.
		perLinePersonScope := date != "" && (strings.HasPrefix(secLower, "needs ") || strings.HasPrefix(secLower, "highlights"))

		for _, line := range sec.lines {
			if len(hits) >= maxHits {
				break
			}
			personOK := sectionMentionsPerson
			if perLinePersonScope && len(personTokens) > 0 {
				personOK = crewTeamSearchTextMentionsAny(line, personTokens)
			}
			if !personOK {
				continue
			}
			if matcher != nil {
				if !matcher.matches(line) && !matcher.matches(sec.heading) {
					continue
				}
				text := line
				if s, e := matcher.find(line); s >= 0 && len(line) > crewTeamSearchSnippetCap {
					text = crewTeamSnippet(line, s, e)
				} else {
					text = crewTeamClip(line, crewTeamSearchSnippetCap)
				}
				hits = append(hits, crewTeamSearchDocHit{Source: source, Date: date, Section: sec.heading, Text: text})
				continue
			}
			if browse {
				if len(personTokens) == 0 && date != "" && strings.HasPrefix(secLower, "added today") {
					continue
				}
				hits = append(hits, crewTeamSearchDocHit{
					Source:  source,
					Date:    date,
					Section: sec.heading,
					Text:    crewTeamClip(line, crewTeamSearchSnippetCap),
				})
			}
		}
	}
	return hits
}

func crewTeamSearchSummariesTurns(turns []crewTeamChatTurn, matcher *crewTeamSearchMatcher, w crewTeamChatWindow, maxHits int) ([]crewTeamChatTurn, bool) {
	var matched []crewTeamChatTurn
	more := false
	for i := len(turns) - 1; i >= 0; i-- {
		tr := turns[i]
		if !w.has(tr) {
			continue
		}
		if matcher != nil {
			// Summaries-only: search ONLY asked + reply (never tool calls or outputs).
			if !matcher.matches(tr.asked) && !matcher.matches(tr.reply) {
				continue
			}
		}
		if len(matched) >= maxHits {
			more = true
			break
		}
		matched = append(matched, tr)
	}
	return matched, more
}

func crewTeamSearchSnippetForText(text string, matcher *crewTeamSearchMatcher, capLen int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if matcher != nil {
		if s, e := matcher.find(text); s >= 0 && len(text) > capLen {
			return crewTeamSnippet(text, s, e)
		}
	}
	return crewTeamClip(text, capLen)
}

func crewTeamSearchChatShareLabel(own bool, chatShare string) string {
	if own {
		return "own"
	}
	if crewChatShareReadable(chatShare) {
		return "whole_chat"
	}
	if crewChatShareSummariesOnly(chatShare) {
		return "summaries_only"
	}
	return "private"
}

func crewTeamSearchEnforceBudget(reply *crewTeamSearchReply, maxBytes int) []byte {
	data, err := json.Marshal(reply)
	if err != nil || len(data) <= maxBytes {
		return data
	}
	reply.Truncated = true
	for len(data) > maxBytes {
		switch {
		case len(reply.Chats) > 3:
			reply.Chats = reply.Chats[:len(reply.Chats)-1]
		case len(reply.Digests) > 3:
			reply.Digests = reply.Digests[:len(reply.Digests)-1]
		case len(reply.Knowledge) > 2:
			reply.Knowledge = reply.Knowledge[:len(reply.Knowledge)-1]
		case len(reply.Live) > 6:
			reply.Live = reply.Live[:len(reply.Live)-1]
		case len(reply.Chats) > 0:
			reply.Chats = reply.Chats[:len(reply.Chats)-1]
		case len(reply.Digests) > 0:
			reply.Digests = reply.Digests[:len(reply.Digests)-1]
		case len(reply.Knowledge) > 0:
			reply.Knowledge = reply.Knowledge[:len(reply.Knowledge)-1]
		default:
			return data
		}
		// Keep PrivacyNotice accurate if all summaries_only hits were trimmed.
		hasSummariesHit := false
		for _, c := range reply.Chats {
			if c.ChatShare == "summaries_only" {
				hasSummariesHit = true
				break
			}
		}
		if !hasSummariesHit {
			reply.PrivacyNotice = ""
		}
		data, err = json.Marshal(reply)
		if err != nil {
			return data
		}
	}
	return data
}

func (api *StreamingAPI) crewTeamSearchFor(
	ctx context.Context,
	t crewTeam,
	people []crewTeamAgentsPerson,
	reachRows []crewTeamReachableAgent,
	live crewTeamLiveView,
	viewer, personFilter, query string,
	regex bool,
	sinceRaw, untilRaw string,
) (crewTeamSearchReply, error) {
	return api.crewTeamSearchForWithOptions(
		ctx, t, people, reachRows, live, viewer, personFilter, query, regex, sinceRaw, untilRaw,
		time.Now().Add(crewTeamSearchLoadBudget), true,
	)
}

func (api *StreamingAPI) crewTeamSearchForWithOptions(
	ctx context.Context,
	t crewTeam,
	people []crewTeamAgentsPerson,
	reachRows []crewTeamReachableAgent,
	live crewTeamLiveView,
	viewer, personFilter, query string,
	regex bool,
	sinceRaw, untilRaw string,
	loadDeadline time.Time,
	includeBrowseKnowledge bool,
) (crewTeamSearchReply, error) {
	now := crewTeamSearchNow()
	personFilter = strings.TrimSpace(personFilter)
	query = strings.TrimSpace(query)

	matcher, err := newCrewTeamSearchMatcher(query, regex)
	if err != nil {
		return crewTeamSearchReply{}, err
	}
	mode := "browse"
	if matcher != nil {
		mode = "search"
	}
	if strings.TrimSpace(sinceRaw) == "" {
		if mode == "search" {
			sinceRaw = crewTeamSearchDefaultQueryAge
		} else {
			sinceRaw = crewTeamSearchDefaultBrowseAge
		}
	}
	var w crewTeamChatWindow
	if w.since, err = crewTeamSearchParseTime(sinceRaw, now); err != nil {
		return crewTeamSearchReply{}, err
	}
	if w.until, err = crewTeamSearchParseTime(untilRaw, now); err != nil {
		return crewTeamSearchReply{}, err
	}

	reply := crewTeamSearchReply{
		ProjectID:   t.ProjectID,
		TeamName:    t.Name,
		GeneratedAt: now.UTC().Format(time.RFC3339),
		Mode:        mode,
		Person:      personFilter,
		Query:       query,
		Since:       sinceRaw,
		Until:       strings.TrimSpace(untilRaw),
	}

	labels := crewTeamPersonLabels(t)
	for _, p := range people {
		if p.UserID != "" && strings.TrimSpace(p.Name) != "" && labels[p.UserID] == "" {
			labels[p.UserID] = strings.TrimSpace(p.Name)
		}
	}

	// Filter people cleanly.
	var matchedPeople []crewTeamAgentsPerson
	var allNames []string
	seenNames := map[string]bool{}
	for _, p := range people {
		name := firstNonEmptyTrimmed(p.Name, labels[p.UserID], shareOwnerLabel(p.UserID))
		if name != "" && !seenNames[name] {
			seenNames[name] = true
			allNames = append(allNames, name)
		}
		if personFilter == "" || crewTeamSearchNameMatches(personFilter, crewTeamSearchPersonCandidates(p, labels)...) {
			matchedPeople = append(matchedPeople, p)
			if name != "" {
				reply.MatchedPeople = append(reply.MatchedPeople, name)
			}
		}
	}
	if personFilter != "" && len(matchedPeople) == 0 {
		reply.Note = fmt.Sprintf("No matching teammate or linked project for %q in this Team. Available: %s.", personFilter, strings.Join(allNames, ", "))
		return reply, nil
	}

	var personTokens []string
	if personFilter != "" {
		personTokens = crewTeamSearchPersonTokens(matchedPeople, labels)
		if len(personTokens) == 0 {
			personTokens = []string{strings.ToLower(personFilter)}
		}
	}

	reachByID := make(map[string]crewTeamReachableAgent, len(reachRows))
	for _, r := range reachRows {
		if r.Kind == "agent" && r.ID != "" {
			reachByID[r.ID] = r
		}
	}
	liveByID := make(map[string]crewTeamLiveAgent, len(live.Agents)+len(live.Idle))
	for _, group := range [][]crewTeamLiveAgent{live.Agents, live.Idle} {
		for _, row := range group {
			if row.ID != "" {
				liveByID[row.ID] = row
			}
		}
	}

	// 1. Committed daily digests within window.
	digestSinceDate := w.since.UTC().Add(-24 * time.Hour).Format("2006-01-02")
	digestUntilDate := now.UTC().Format("2006-01-02")
	if !w.until.IsZero() {
		digestUntilDate = w.until.UTC().Format("2006-01-02")
	}
	var latestDigestAt time.Time
	digestsScanned := 0
	for _, entry := range crewTeamSearchListDigests(t.ProjectID) {
		if entry.Date < digestSinceDate || entry.Date > digestUntilDate {
			continue
		}
		if digestsScanned >= crewTeamSearchMaxDigestFiles || len(reply.Digests) >= crewTeamSearchMaxDocHits {
			break
		}
		content, ok := crewTeamSearchReadFile(t.ProjectID, entry.Path)
		if !ok || strings.TrimSpace(content) == "" {
			continue
		}
		digestsScanned++
		if latestDigestAt.IsZero() {
			if parsed, perr := time.Parse(time.RFC3339, entry.ModifiedAt); perr == nil {
				latestDigestAt = parsed
			}
		}
		remaining := crewTeamSearchMaxDocHits - len(reply.Digests)
		hits := crewTeamSearchScanMarkdown(entry.Path, entry.Date, content, matcher, personTokens, mode == "browse", remaining)
		reply.Digests = append(reply.Digests, hits...)
	}

	// 2. Team knowledge files (#5220): DECISIONS.md and KNOWLEDGE.md.
	// In cross-team browse mode (project="all" without a query), skip dumping timeless knowledge lines
	// so quiet Teams with old notes stay quiet; query mode always searches knowledge across all Teams.
	if mode == "search" || includeBrowseKnowledge {
		knowledgeBudget := 8
		for _, rel := range []string{crewTeamDecisionsFile, crewTeamKnowledgeFile} {
			if len(reply.Knowledge) >= knowledgeBudget {
				break
			}
			content, ok := crewTeamSearchReadFile(t.ProjectID, rel)
			if !ok || strings.TrimSpace(content) == "" {
				continue
			}
			limit := knowledgeBudget - len(reply.Knowledge)
			if mode == "browse" && rel != crewTeamDecisionsFile && len(personTokens) == 0 {
				limit = min(limit, 3)
			}
			hits := crewTeamSearchScanMarkdown(rel, "", content, matcher, personTokens, mode == "browse", limit)
			reply.Knowledge = append(reply.Knowledge, hits...)
		}
	}

	// 3. Live status & work context + admitted agent chats.
	chatWindow := w
	if mode == "browse" && !latestDigestAt.IsZero() && latestDigestAt.After(chatWindow.since) && len(reply.Digests) > 0 {
		// Digests already summarize older days; browse only post-digest turns to keep replies compact.
		chatWindow.since = latestDigestAt
	}

	var allChatHits []crewTeamSearchChatHit
	var liveRows []crewTeamSearchLiveAgent
	totalChatMatches := 0

	for _, p := range matchedPeople {
		personName := firstNonEmptyTrimmed(p.Name, labels[p.UserID], shareOwnerLabel(p.UserID))
		ownPerson := p.UserID == viewer || crewTeamProjectMaker(p.UserID) == viewer

		for _, a := range p.Agents {
			rRow, inReach := reachByID[a.ID]
			reg, hasReg := t.Agents[a.ID]
			if !ownPerson && (!a.InTeam || !inReach) {
				// Teammate's Only-me or unadmitted agent: strictly invisible.
				continue
			}

			chatShare := ""
			if hasReg {
				chatShare = reg.Rule.ChatShare
			}
			if chatShare == "" {
				chatShare = rRow.ChatShare
			}
			shareLabel := crewTeamSearchChatShareLabel(ownPerson, chatShare)
			liveRow := liveByID[a.ID]
			online := liveRow.Online || rRow.Online || a.Place == "server" || p.MacOn
			wc := liveRow.WorkContext
			if wc == nil {
				wc = a.WorkContext
			}
			addr := firstNonEmptyTrimmed(rRow.Address, a.Address)
			if addr == "" && hasReg && reg.ID != "" {
				addr = crewTeamAgentAddressIn(t, reg.ID)
			}

			liveItem := crewTeamSearchLiveAgent{
				Person:    personName,
				AgentName: a.Name,
				Address:   addr,
				Activity:  firstNonEmptyTrimmed(liveRow.Activity, a.Activity, "idle"),
				Online:    online,
				ChatShare: shareLabel,
			}
			if !liveRow.Private && shareLabel != "private" {
				liveItem.Doing = crewTeamClip(liveRow.Doing, 140)
			}
			if wc != nil {
				liveItem.Branch = wc.Branch
				liveItem.PRNumber = wc.PRNumber
				liveItem.PRURL = wc.PRURL
				liveItem.IssueRef = wc.IssueRef
			}
			if !a.lastWorkedAt.IsZero() {
				liveItem.LastActiveAt = a.lastWorkedAt.UTC().Format(time.RFC3339)
			}
			liveRows = append(liveRows, liveItem)

			// Private chats of teammates are NEVER read.
			if !ownPerson && !crewChatShareDigestible(chatShare) {
				reply.Visibility.PrivateAgents++
				if len(reply.Visibility.PrivateAgentNames) < crewTeamSearchMaxPrivateNames {
					reply.Visibility.PrivateAgentNames = append(reply.Visibility.PrivateAgentNames, personName+" · "+a.Name)
				}
				continue
			}

			isSummariesOnly := !ownPerson && crewChatShareSummariesOnly(chatShare)
			if isSummariesOnly {
				reply.Visibility.SummariesOnlyAgents++
			} else {
				reply.Visibility.WholeChatAgents++
			}

			if !hasReg {
				continue
			}
			// Skip cold-loading chats whose known last activity is strictly older than the browse window
			// so idle/historical chats don't burn the cold-cache warming budget (#5597).
			if mode == "browse" && !a.lastWorkedAt.IsZero() && !chatWindow.since.IsZero() && a.lastWorkedAt.Before(chatWindow.since.Add(-5*time.Minute)) {
				continue
			}
			chat, loadErr := api.crewTeamSearchLoadChat(ctx, t, reg, a.Place, loadDeadline)
			if loadErr != nil {
				if errors.Is(loadErr, errCrewTeamSearchWarming) {
					reply.Visibility.WarmingAgents++
					reply.Truncated = true
				} else if errors.Is(loadErr, errCrewTeamNoSyncedChat) {
					reply.Visibility.UnsyncedAgents++
				}
				continue
			}

			guidance := ""
			if !ownPerson {
				guidance = crewTeamClip(strings.TrimSpace(reg.Rule.WhenOthersAsk), 300)
			}

			agentHits := 0
			if mode == "search" {
				if isSummariesOnly {
					matchedTurns, more := crewTeamSearchSummariesTurns(chat.turns, matcher, chatWindow, crewTeamSearchMaxHitsPerAgent)
					if more {
						reply.Truncated = true
					}
					for _, tr := range matchedTurns {
						snippet := crewTeamSearchSnippetForText(tr.reply, matcher, crewTeamSearchSnippetCap)
						if !matcher.matches(tr.reply) {
							snippet = crewTeamSearchSnippetForText(tr.asked, matcher, crewTeamSearchSnippetCap)
						}
						allChatHits = append(allChatHits, crewTeamSearchChatHit{
							Person:        personName,
							AgentName:     a.Name,
							ChatShare:     "summaries_only",
							At:            tr.when(),
							From:          tr.from(),
							Asked:         crewTeamClip(tr.asked, crewTeamSearchBrowseAskedCap),
							Snippet:       snippet,
							OwnerGuidance: guidance,
						})
						agentHits++
						totalChatMatches++
					}
				} else {
					res, serr := crewTeamChatSearch(chat.lines, chat.turns, query, regex, chatWindow)
					if serr != nil {
						continue
					}
					if res.More || len(res.Matches) > crewTeamSearchMaxHitsPerAgent {
						reply.Truncated = true
					}
					totalChatMatches += len(res.Matches)
					for _, m := range res.Matches[:min(len(res.Matches), crewTeamSearchMaxHitsPerAgent)] {
						allChatHits = append(allChatHits, crewTeamSearchChatHit{
							Person:        personName,
							AgentName:     a.Name,
							ChatShare:     shareLabel,
							Address:       addr,
							Turn:          m.Turn,
							At:            m.At,
							From:          m.From,
							Asked:         crewTeamClip(m.Asked, crewTeamSearchBrowseAskedCap),
							Snippet:       crewTeamClip(m.Snippet, crewTeamSearchSnippetCap),
							OwnerGuidance: guidance,
						})
						agentHits++
					}
				}
			} else {
				// Browse mode: recent turns in window (post-digest when digests exist).
				if isSummariesOnly {
					matchedTurns, more := crewTeamSearchSummariesTurns(chat.turns, nil, chatWindow, crewTeamSearchMaxHitsPerAgent)
					if more {
						reply.Truncated = true
					}
					for _, tr := range matchedTurns {
						allChatHits = append(allChatHits, crewTeamSearchChatHit{
							Person:        personName,
							AgentName:     a.Name,
							ChatShare:     "summaries_only",
							At:            tr.when(),
							From:          tr.from(),
							Asked:         crewTeamClip(tr.asked, crewTeamSearchBrowseAskedCap),
							Reply:         crewTeamClip(tr.reply, crewTeamSearchBrowseReplyCap),
							OwnerGuidance: guidance,
						})
						agentHits++
						totalChatMatches++
					}
				} else {
					views, rerr := crewTeamChatRange(chat.turns, -crewTeamSearchMaxHitsPerAgent, crewTeamSearchMaxHitsPerAgent, chatWindow)
					if rerr != nil {
						continue
					}
					totalChatMatches += len(views)
					for i := len(views) - 1; i >= 0; i-- {
						tv := views[i]
						allChatHits = append(allChatHits, crewTeamSearchChatHit{
							Person:        personName,
							AgentName:     a.Name,
							ChatShare:     shareLabel,
							Address:       addr,
							Turn:          tv.Turn,
							At:            tv.At,
							From:          tv.From,
							Asked:         crewTeamClip(tv.Asked, crewTeamSearchBrowseAskedCap),
							Reply:         crewTeamClip(tv.Reply, crewTeamSearchBrowseReplyCap),
							Tools:         crewTeamClip(tv.Tools, 120),
							OwnerGuidance: guidance,
						})
						agentHits++
					}
				}
			}

			if !ownPerson && agentHits > 0 && chat.binding.valid() {
				what := "searched team chats"
				if mode == "browse" {
					what = "checked recent team work"
				}
				recordCrewTeamChatRead(t, reg, chat.binding, viewer, what, fmt.Sprintf("saw %d hit(s)", agentHits))
			}
		}
	}

	// Sort live agents: working/waiting first, then online, then most recently active.
	activityRank := func(act string) int {
		switch act {
		case "running":
			return 0
		case "waiting":
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(liveRows, func(i, j int) bool {
		ri, rj := activityRank(liveRows[i].Activity), activityRank(liveRows[j].Activity)
		if ri != rj {
			return ri < rj
		}
		if liveRows[i].Online != liveRows[j].Online {
			return liveRows[i].Online
		}
		return liveRows[i].LastActiveAt > liveRows[j].LastActiveAt
	})
	if len(liveRows) > crewTeamSearchMaxLive {
		liveRows = liveRows[:crewTeamSearchMaxLive]
		reply.Truncated = true
	}
	reply.Live = liveRows

	// Sort chat hits newest first, then cap.
	sort.SliceStable(allChatHits, func(i, j int) bool {
		return allChatHits[i].At > allChatHits[j].At
	})
	if len(allChatHits) > crewTeamSearchMaxChatHits {
		allChatHits = allChatHits[:crewTeamSearchMaxChatHits]
		reply.Truncated = true
	}
	reply.Chats = allChatHits
	reply.TotalMatches = totalChatMatches + len(reply.Digests) + len(reply.Knowledge)

	for _, hit := range reply.Chats {
		if hit.ChatShare == "summaries_only" {
			reply.PrivacyNotice = crewTeamSearchSummariesPrivacyNotice
			break
		}
	}

	if len(reply.Chats) == 0 && len(reply.Digests) == 0 && len(reply.Knowledge) == 0 && reply.Visibility.PrivateAgents > 0 {
		reply.Note = fmt.Sprintf("No matching digests or readable chat turns found. %d shared agent(s) have Private chats (status/PR only); offer to ask their agent directly if needed.", reply.Visibility.PrivateAgents)
	}

	if n := reply.Visibility.WarmingAgents; n > 0 {
		reply.Note = strings.TrimSpace(fmt.Sprintf("%d chat(s) are still being prepared (the first search after a restart is slow), so these results are partial. Search again in a minute. %s", n, reply.Note))
	}

	return reply, nil
}

func crewTeamSearchAllHasSummariesHit(teams []crewTeamSearchAllTeam) bool {
	for _, tm := range teams {
		for _, c := range tm.Chats {
			if c.ChatShare == "summaries_only" {
				return true
			}
		}
	}
	return false
}

func crewTeamSearchAllTrimLargest(teams []crewTeamSearchAllTeam, minKeep int, field string) bool {
	bestIdx := -1
	bestLen := minKeep
	for i := range teams {
		var n int
		switch field {
		case "chats":
			n = len(teams[i].Chats)
		case "digests":
			n = len(teams[i].Digests)
		case "knowledge":
			n = len(teams[i].Knowledge)
		case "live":
			n = len(teams[i].Live)
		}
		if n > bestLen {
			bestLen = n
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return false
	}
	switch field {
	case "chats":
		teams[bestIdx].Chats = teams[bestIdx].Chats[:len(teams[bestIdx].Chats)-1]
	case "digests":
		teams[bestIdx].Digests = teams[bestIdx].Digests[:len(teams[bestIdx].Digests)-1]
	case "knowledge":
		teams[bestIdx].Knowledge = teams[bestIdx].Knowledge[:len(teams[bestIdx].Knowledge)-1]
	case "live":
		teams[bestIdx].Live = teams[bestIdx].Live[:len(teams[bestIdx].Live)-1]
	}
	teams[bestIdx].Truncated = true
	return true
}

func crewTeamSearchAllEnforceBudget(reply *crewTeamSearchAllReply, maxBytes int) []byte {
	data, err := json.Marshal(reply)
	if err != nil || len(data) <= maxBytes {
		return data
	}
	reply.Truncated = true
	passes := []struct {
		field   string
		minKeep int
	}{
		{"chats", 2},
		{"digests", 2},
		{"knowledge", 1},
		{"live", 3},
		{"chats", 0},
		{"digests", 0},
		{"knowledge", 0},
		{"live", 0},
	}
	for len(data) > maxBytes {
		trimmed := false
		for _, p := range passes {
			if crewTeamSearchAllTrimLargest(reply.ActiveTeams, p.minKeep, p.field) {
				trimmed = true
				break
			}
		}
		if !trimmed {
			return data
		}
		if !crewTeamSearchAllHasSummariesHit(reply.ActiveTeams) {
			reply.PrivacyNotice = ""
		}
		data, err = json.Marshal(reply)
		if err != nil {
			return data
		}
	}
	return data
}

func crewTeamSearchTeamRecentActivity(people []crewTeamAgentsPerson, live crewTeamLiveView, projectID string) (bool, time.Time) {
	working := false
	for _, a := range live.Agents {
		if a.Activity == "running" || a.Activity == "waiting" {
			working = true
			break
		}
	}
	var latest time.Time
	for _, p := range people {
		for _, a := range p.Agents {
			if a.Activity == "running" || a.Activity == "waiting" {
				working = true
			}
			if a.lastWorkedAt.After(latest) {
				latest = a.lastWorkedAt
			}
		}
	}
	for _, entry := range crewTeamSearchListDigests(projectID) {
		if parsed, err := time.Parse(time.RFC3339, entry.ModifiedAt); err == nil && parsed.After(latest) {
			latest = parsed
		}
		break
	}
	return working, latest
}

func crewTeamSearchTeamIsActive(sub crewTeamSearchReply, mode string, since time.Time) bool {
	if len(sub.Chats) > 0 || len(sub.Digests) > 0 || len(sub.Knowledge) > 0 || sub.Visibility.WarmingAgents > 0 {
		return true
	}
	if mode != "browse" {
		return false
	}
	for _, row := range sub.Live {
		if row.Activity == "running" || row.Activity == "waiting" {
			return true
		}
		if row.LastActiveAt != "" && !since.IsZero() {
			if parsed, err := time.Parse(time.RFC3339, row.LastActiveAt); err == nil && !parsed.Before(since) {
				return true
			}
		}
	}
	return false
}

// handleCrewTeamSearchAll serves GET /api/crew-teams/all/search (#5597).
// Searches across all admitted Teams for the authenticated caller in one bounded round-trip,
// ranking recently active Teams first and separating active Teams from quiet Teams.
func (api *StreamingAPI) handleCrewTeamSearchAll(w http.ResponseWriter, r *http.Request, claims *UserClaims, started time.Time) {
	if !crewTeamClaims(claims, "", false) {
		log.Printf("[TEAM_SEARCH] project=all event=refused reason=forbidden")
		externalError(w, http.StatusForbidden, "team_forbidden", "Open your Team from your own AgentWorks account.")
		return
	}

	q := r.URL.Query()
	person := strings.TrimSpace(q.Get("person"))
	query := strings.TrimSpace(q.Get("query"))
	regex, _ := strconv.ParseBool(strings.TrimSpace(q.Get("regex")))
	sinceRaw := strings.TrimSpace(q.Get("since"))
	untilRaw := strings.TrimSpace(q.Get("until"))

	now := crewTeamSearchNow()
	matcher, err := newCrewTeamSearchMatcher(query, regex)
	if err != nil {
		log.Printf("[TEAM_SEARCH] project=all viewer=%s event=refused reason=bad_request query_len=%d regex=%t since=%q until=%q",
			claims.UserID, len(query), regex, sinceRaw, untilRaw)
		externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
		return
	}
	mode := "browse"
	if matcher != nil {
		mode = "search"
	}
	if sinceRaw == "" {
		if mode == "search" {
			sinceRaw = crewTeamSearchDefaultQueryAge
		} else {
			sinceRaw = crewTeamSearchDefaultBrowseAge
		}
	}
	sinceTime, err := crewTeamSearchParseTime(sinceRaw, now)
	if err != nil {
		log.Printf("[TEAM_SEARCH] project=all viewer=%s event=refused reason=bad_request query_len=%d regex=%t since=%q until=%q",
			claims.UserID, len(query), regex, sinceRaw, untilRaw)
		externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
		return
	}
	if _, err := crewTeamSearchParseTime(untilRaw, now); err != nil {
		log.Printf("[TEAM_SEARCH] project=all viewer=%s event=refused reason=bad_request query_len=%d regex=%t since=%q until=%q",
			claims.UserID, len(query), regex, sinceRaw, untilRaw)
		externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
		return
	}

	root, err := crewroot.StateRoot()
	if err != nil {
		log.Printf("[TEAM_SEARCH] project=all viewer=%s event=failed error=%q", claims.UserID, err.Error())
		externalError(w, http.StatusInternalServerError, "team_search_failed", "Teams could not be loaded.")
		return
	}
	entries, err := os.ReadDir(filepath.Join(root, "team-folders"))
	if err != nil && !os.IsNotExist(err) {
		log.Printf("[TEAM_SEARCH] project=all viewer=%s event=failed error=%q", claims.UserID, err.Error())
		externalError(w, http.StatusInternalServerError, "team_search_failed", "Teams could not be loaded.")
		return
	}

	type admittedTeam struct {
		team      crewTeam
		people    []crewTeamAgentsPerson
		reachRows []crewTeamReachableAgent
		live      crewTeamLiveView
		working   bool
		latest    time.Time
	}
	var admitted []admittedTeam
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		t, readErr := readCrewTeam(entry.Name())
		if readErr != nil || !crewTeamReachOpen(t, claims.UserID) || !crewTeamClaims(claims, t.ProjectID, false) {
			continue
		}
		people := teamAgentsByPerson(r.Context(), t, claims.UserID)
		reachRows := crewTeamReachableFrom(r.Context(), t, claims.UserID, people)
		live := crewTeamLiveFrom(r.Context(), t, people, claims.UserID, reachRows)
		working, latest := crewTeamSearchTeamRecentActivity(people, live, t.ProjectID)
		admitted = append(admitted, admittedTeam{
			team:      t,
			people:    people,
			reachRows: reachRows,
			live:      live,
			working:   working,
			latest:    latest,
		})
	}

	// Search the most recently active Teams first so a shared cold-load budget prioritizes active work.
	sort.SliceStable(admitted, func(i, j int) bool {
		if admitted[i].working != admitted[j].working {
			return admitted[i].working
		}
		if !admitted[i].latest.Equal(admitted[j].latest) {
			return admitted[i].latest.After(admitted[j].latest)
		}
		ni := strings.ToLower(firstNonEmptyTrimmed(admitted[i].team.Name, admitted[i].team.ProjectID))
		nj := strings.ToLower(firstNonEmptyTrimmed(admitted[j].team.Name, admitted[j].team.ProjectID))
		if ni != nj {
			return ni < nj
		}
		return admitted[i].team.ProjectID < admitted[j].team.ProjectID
	})

	reply := crewTeamSearchAllReply{
		ProjectID:    crewTeamSearchAllProjectID,
		GeneratedAt:  now.UTC().Format(time.RFC3339),
		Mode:         mode,
		Person:       person,
		Query:        query,
		Since:        sinceRaw,
		Until:        untilRaw,
		TeamsChecked: len(admitted),
	}

	loadDeadline := time.Now().Add(crewTeamSearchLoadBudget)
	totalWarming := 0
	totalPrivate := 0
	for _, item := range admitted {
		sub, serr := api.crewTeamSearchForWithOptions(
			r.Context(), item.team, item.people, item.reachRows, item.live,
			claims.UserID, person, query, regex, sinceRaw, untilRaw,
			loadDeadline, false,
		)
		if serr != nil {
			continue
		}
		teamLabel := firstNonEmptyTrimmed(item.team.Name, item.team.ProjectID)
		if person != "" && len(sub.MatchedPeople) == 0 {
			continue
		}
		totalPrivate += sub.Visibility.PrivateAgents
		if !crewTeamSearchTeamIsActive(sub, mode, sinceTime) {
			reply.QuietTeams = append(reply.QuietTeams, teamLabel)
			continue
		}
		truncated := sub.Truncated
		if len(sub.Chats) > crewTeamSearchAllMaxChats {
			sub.Chats = sub.Chats[:crewTeamSearchAllMaxChats]
			truncated = true
		}
		if len(sub.Digests) > crewTeamSearchAllMaxDigests {
			sub.Digests = sub.Digests[:crewTeamSearchAllMaxDigests]
			truncated = true
		}
		if len(sub.Knowledge) > crewTeamSearchAllMaxKnowledge {
			sub.Knowledge = sub.Knowledge[:crewTeamSearchAllMaxKnowledge]
			truncated = true
		}
		if len(sub.Live) > crewTeamSearchAllMaxLive {
			sub.Live = sub.Live[:crewTeamSearchAllMaxLive]
			truncated = true
		}
		if truncated {
			reply.Truncated = true
		}
		totalWarming += sub.Visibility.WarmingAgents
		reply.TotalMatches += sub.TotalMatches
		reply.ActiveTeams = append(reply.ActiveTeams, crewTeamSearchAllTeam{
			ProjectID:    item.team.ProjectID,
			TeamName:     teamLabel,
			Live:         sub.Live,
			Digests:      sub.Digests,
			Knowledge:    sub.Knowledge,
			Chats:        sub.Chats,
			Visibility:   sub.Visibility,
			Truncated:    truncated,
			TotalMatches: sub.TotalMatches,
		})
	}

	if crewTeamSearchAllHasSummariesHit(reply.ActiveTeams) {
		reply.PrivacyNotice = crewTeamSearchSummariesPrivacyNotice
	}
	switch {
	case len(admitted) == 0:
		reply.Note = "You are not in any active Teams on this server."
	case len(reply.ActiveTeams) == 0 && totalPrivate > 0:
		reply.Note = fmt.Sprintf("No matching digests or readable chat turns found across %d Team(s). %d shared agent(s) have Private chats (status/PR only); offer to ask their agent directly if needed.", len(admitted), totalPrivate)
	}
	if totalWarming > 0 {
		reply.Note = strings.TrimSpace(fmt.Sprintf("%d chat(s) across your Teams are still being prepared (the first search after a restart is slow), so these results are partial. Search again in a minute. %s", totalWarming, reply.Note))
	}

	data := crewTeamSearchAllEnforceBudget(&reply, crewTeamSearchAllMaxBytes)
	log.Printf("[TEAM_SEARCH] project=all viewer=%s event=search_all mode=%s person_filter=%t query_len=%d regex=%t since=%q teams_checked=%d active_teams=%d quiet_teams=%d total_matches=%d warming=%d privacy_notice=%t truncated=%t bytes=%d duration_ms=%d",
		claims.UserID, reply.Mode, person != "", len(query), regex, reply.Since,
		reply.TeamsChecked, len(reply.ActiveTeams), len(reply.QuietTeams), reply.TotalMatches,
		totalWarming, reply.PrivacyNotice != "", reply.Truncated, len(data), time.Since(started).Milliseconds(),
	)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// handleCrewTeamSearch serves GET /api/crew-teams/{project}/search (#5480, #5597).
func (api *StreamingAPI) handleCrewTeamSearch(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	project := strings.TrimSpace(mux.Vars(r)["project"])
	claims := GetUserFromContext(r.Context())
	if strings.EqualFold(project, crewTeamSearchAllProjectID) {
		api.handleCrewTeamSearchAll(w, r, claims, started)
		return
	}
	if !crewTeamClaims(claims, project, false) {
		log.Printf("[TEAM_SEARCH] project=%s event=refused reason=forbidden", project)
		externalError(w, http.StatusForbidden, "team_forbidden", "Open your Team from your own AgentWorks account.")
		return
	}
	t, err := readCrewTeam(project)
	if err != nil || !crewTeamReachOpen(t, claims.UserID) {
		log.Printf("[TEAM_SEARCH] project=%s viewer=%s event=refused reason=not_member", project, claims.UserID)
		externalError(w, http.StatusForbidden, "team_forbidden", "You are not a member of this Team.")
		return
	}

	q := r.URL.Query()
	person := strings.TrimSpace(q.Get("person"))
	query := strings.TrimSpace(q.Get("query"))
	regex, _ := strconv.ParseBool(strings.TrimSpace(q.Get("regex")))
	since := strings.TrimSpace(q.Get("since"))
	until := strings.TrimSpace(q.Get("until"))

	people := teamAgentsByPerson(r.Context(), t, claims.UserID)
	reachRows := crewTeamReachableFrom(r.Context(), t, claims.UserID, people)
	live := crewTeamLiveFrom(r.Context(), t, people, claims.UserID, reachRows)

	reply, err := api.crewTeamSearchFor(r.Context(), t, people, reachRows, live, claims.UserID, person, query, regex, since, until)
	if err != nil {
		var argErr crewTeamChatArgError
		if errors.As(err, &argErr) {
			log.Printf("[TEAM_SEARCH] project=%s viewer=%s event=refused reason=bad_request query_len=%d regex=%t since=%q until=%q",
				project, claims.UserID, len(query), regex, since, until)
			externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
			return
		}
		log.Printf("[TEAM_SEARCH] project=%s viewer=%s event=failed error=%q", project, claims.UserID, err.Error())
		externalError(w, http.StatusInternalServerError, "team_search_failed", "Could not search the Team right now. Try again.")
		return
	}

	data := crewTeamSearchEnforceBudget(&reply, crewTeamSearchMaxBytes)
	log.Printf("[TEAM_SEARCH] project=%s viewer=%s event=search mode=%s person_filter=%t query_len=%d regex=%t since=%q matched_people=%d whole_chat=%d summaries_only=%d skipped_private=%d digest_hits=%d knowledge_hits=%d chat_hits=%d warming=%d privacy_notice=%t truncated=%t bytes=%d duration_ms=%d",
		project, claims.UserID, reply.Mode, person != "", len(query), regex, reply.Since, len(reply.MatchedPeople),
		reply.Visibility.WholeChatAgents, reply.Visibility.SummariesOnlyAgents, reply.Visibility.PrivateAgents,
		len(reply.Digests), len(reply.Knowledge), len(reply.Chats), reply.Visibility.WarmingAgents, reply.PrivacyNotice != "", reply.Truncated, len(data), time.Since(started).Milliseconds(),
	)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
