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

// One-call Team search (#5480, #5597, #5705):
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
	// Synced chats are warmed off the search request path on offline-copy commit and via the
	// bounded background pool (crewTeamSearchWarmChat). Keep synchronous waiting for cold chats
	// to a brief grace window so fast small chats still finish inline while large cold chats
	// warm asynchronously without racing proxy timeouts (#5692, #5705).
	crewTeamSearchColdWait = 600 * time.Millisecond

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

type crewTeamSearchParams struct {
	Person   string
	Query    string
	Regex    bool
	Mode     string // "browse" | "search"
	SinceRaw string
	UntilRaw string
	Matcher  *crewTeamSearchMatcher
	Window   crewTeamChatWindow
	Now      time.Time
}

func parseCrewTeamSearchParams(person, query string, regex bool, sinceRaw, untilRaw string, now time.Time) (crewTeamSearchParams, error) {
	person = strings.TrimSpace(person)
	query = strings.TrimSpace(query)
	sinceRaw = strings.TrimSpace(sinceRaw)
	untilRaw = strings.TrimSpace(untilRaw)

	matcher, err := newCrewTeamSearchMatcher(query, regex)
	if err != nil {
		return crewTeamSearchParams{}, err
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
	var w crewTeamChatWindow
	if w.since, err = crewTeamSearchParseTime(sinceRaw, now); err != nil {
		return crewTeamSearchParams{}, err
	}
	if w.until, err = crewTeamSearchParseTime(untilRaw, now); err != nil {
		return crewTeamSearchParams{}, err
	}
	return crewTeamSearchParams{
		Person:   person,
		Query:    query,
		Regex:    regex,
		Mode:     mode,
		SinceRaw: sinceRaw,
		UntilRaw: untilRaw,
		Matcher:  matcher,
		Window:   w,
		Now:      now,
	}, nil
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
		sectionMentionsPerson := len(personTokens) == 0 || crewTeamSearchTextMentionsAny(sec.heading, personTokens)
		if !sectionMentionsPerson {
			for _, l := range sec.lines {
				if crewTeamSearchTextMentionsAny(l, personTokens) {
					sectionMentionsPerson = true
					break
				}
			}
		}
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

// --- Unified byte-budget trimmer (#5705) ---

type crewTeamSearchBudgetBucket struct {
	chats     *[]crewTeamSearchChatHit
	digests   *[]crewTeamSearchDocHit
	knowledge *[]crewTeamSearchDocHit
	live      *[]crewTeamSearchLiveAgent
	truncated *bool
}

type crewTeamSearchTrimPass struct {
	field   string
	minKeep int
}

var (
	crewTeamSearchSingleTrimPasses = []crewTeamSearchTrimPass{
		{"chats", 3}, {"digests", 3}, {"knowledge", 2}, {"live", 6},
		{"chats", 0}, {"digests", 0}, {"knowledge", 0},
	}
	crewTeamSearchAllTrimPasses = []crewTeamSearchTrimPass{
		{"chats", 2}, {"digests", 2}, {"knowledge", 1}, {"live", 3},
		{"chats", 0}, {"digests", 0}, {"knowledge", 0}, {"live", 0},
	}
)

func crewTeamSearchTrimLargestBucket(buckets []crewTeamSearchBudgetBucket, field string, minKeep int) bool {
	bestIdx := -1
	bestLen := minKeep
	for i := range buckets {
		var n int
		switch field {
		case "chats":
			n = len(*buckets[i].chats)
		case "digests":
			n = len(*buckets[i].digests)
		case "knowledge":
			n = len(*buckets[i].knowledge)
		case "live":
			n = len(*buckets[i].live)
		}
		if n > bestLen {
			bestLen = n
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return false
	}
	b := buckets[bestIdx]
	switch field {
	case "chats":
		*b.chats = (*b.chats)[:len(*b.chats)-1]
	case "digests":
		*b.digests = (*b.digests)[:len(*b.digests)-1]
	case "knowledge":
		*b.knowledge = (*b.knowledge)[:len(*b.knowledge)-1]
	case "live":
		*b.live = (*b.live)[:len(*b.live)-1]
	}
	if b.truncated != nil {
		*b.truncated = true
	}
	return true
}

func crewTeamSearchBucketsHaveSummariesHit(buckets []crewTeamSearchBudgetBucket) bool {
	for _, b := range buckets {
		for _, c := range *b.chats {
			if c.ChatShare == "summaries_only" {
				return true
			}
		}
	}
	return false
}

// crewTeamSearchEnforceByteBudget trims single-team or cross-team search replies to stay within
// maxBytes, keeping PrivacyNotice accurate if every summaries_only hit is trimmed away.
func crewTeamSearchEnforceByteBudget(
	payload any,
	maxBytes int,
	buckets []crewTeamSearchBudgetBucket,
	passes []crewTeamSearchTrimPass,
	replyTruncated *bool,
	privacyNotice *string,
) []byte {
	data, err := json.Marshal(payload)
	if err != nil || len(data) <= maxBytes {
		return data
	}
	if replyTruncated != nil {
		*replyTruncated = true
	}
	for len(data) > maxBytes {
		trimmed := false
		for _, p := range passes {
			if crewTeamSearchTrimLargestBucket(buckets, p.field, p.minKeep) {
				trimmed = true
				break
			}
		}
		if !trimmed {
			return data
		}
		if privacyNotice != nil && *privacyNotice != "" && !crewTeamSearchBucketsHaveSummariesHit(buckets) {
			*privacyNotice = ""
		}
		data, err = json.Marshal(payload)
		if err != nil {
			return data
		}
	}
	return data
}

func crewTeamSearchEnforceBudget(reply *crewTeamSearchReply, maxBytes int) []byte {
	buckets := []crewTeamSearchBudgetBucket{{
		chats:     &reply.Chats,
		digests:   &reply.Digests,
		knowledge: &reply.Knowledge,
		live:      &reply.Live,
		truncated: &reply.Truncated,
	}}
	return crewTeamSearchEnforceByteBudget(reply, maxBytes, buckets, crewTeamSearchSingleTrimPasses, &reply.Truncated, &reply.PrivacyNotice)
}

func crewTeamSearchAllEnforceBudget(reply *crewTeamSearchAllReply, maxBytes int) []byte {
	buckets := make([]crewTeamSearchBudgetBucket, len(reply.ActiveTeams))
	for i := range reply.ActiveTeams {
		buckets[i] = crewTeamSearchBudgetBucket{
			chats:     &reply.ActiveTeams[i].Chats,
			digests:   &reply.ActiveTeams[i].Digests,
			knowledge: &reply.ActiveTeams[i].Knowledge,
			live:      &reply.ActiveTeams[i].Live,
			truncated: &reply.ActiveTeams[i].Truncated,
		}
	}
	return crewTeamSearchEnforceByteBudget(reply, maxBytes, buckets, crewTeamSearchAllTrimPasses, &reply.Truncated, &reply.PrivacyNotice)
}

// --- Single-team search phases (#5705) ---

func crewTeamSearchMatchPeople(t crewTeam, people []crewTeamAgentsPerson, personFilter string) (
	matched []crewTeamAgentsPerson,
	matchedNames, allNames, personTokens []string,
	labels map[string]string,
) {
	labels = crewTeamPersonLabels(t)
	for _, p := range people {
		if p.UserID != "" && strings.TrimSpace(p.Name) != "" && labels[p.UserID] == "" {
			labels[p.UserID] = strings.TrimSpace(p.Name)
		}
	}
	seenNames := map[string]bool{}
	for _, p := range people {
		name := firstNonEmptyTrimmed(p.Name, labels[p.UserID], shareOwnerLabel(p.UserID))
		if name != "" && !seenNames[name] {
			seenNames[name] = true
			allNames = append(allNames, name)
		}
		if personFilter == "" || crewTeamSearchNameMatches(personFilter, crewTeamSearchPersonCandidates(p, labels)...) {
			matched = append(matched, p)
			if name != "" {
				matchedNames = append(matchedNames, name)
			}
		}
	}
	if personFilter != "" && len(matched) > 0 {
		personTokens = crewTeamSearchPersonTokens(matched, labels)
		if len(personTokens) == 0 {
			personTokens = []string{strings.ToLower(personFilter)}
		}
	}
	return matched, matchedNames, allNames, personTokens, labels
}

func crewTeamSearchCollectDigests(projectID string, w crewTeamChatWindow, now time.Time, matcher *crewTeamSearchMatcher, personTokens []string, browse bool) ([]crewTeamSearchDocHit, time.Time) {
	digestSinceDate := w.since.UTC().Add(-24 * time.Hour).Format("2006-01-02")
	digestUntilDate := now.UTC().Format("2006-01-02")
	if !w.until.IsZero() {
		digestUntilDate = w.until.UTC().Format("2006-01-02")
	}
	var hits []crewTeamSearchDocHit
	var latestDigestAt time.Time
	digestsScanned := 0
	for _, entry := range crewTeamSearchListDigests(projectID) {
		if entry.Date < digestSinceDate || entry.Date > digestUntilDate {
			continue
		}
		if digestsScanned >= crewTeamSearchMaxDigestFiles || len(hits) >= crewTeamSearchMaxDocHits {
			break
		}
		content, ok := crewTeamSearchReadFile(projectID, entry.Path)
		if !ok || strings.TrimSpace(content) == "" {
			continue
		}
		digestsScanned++
		if latestDigestAt.IsZero() {
			if parsed, perr := time.Parse(time.RFC3339, entry.ModifiedAt); perr == nil {
				latestDigestAt = parsed
			}
		}
		remaining := crewTeamSearchMaxDocHits - len(hits)
		hits = append(hits, crewTeamSearchScanMarkdown(entry.Path, entry.Date, content, matcher, personTokens, browse, remaining)...)
	}
	return hits, latestDigestAt
}

func crewTeamSearchCollectKnowledge(projectID string, matcher *crewTeamSearchMatcher, personTokens []string, browse bool) []crewTeamSearchDocHit {
	const knowledgeBudget = 8
	var hits []crewTeamSearchDocHit
	for _, rel := range []string{crewTeamDecisionsFile, crewTeamKnowledgeFile} {
		if len(hits) >= knowledgeBudget {
			break
		}
		content, ok := crewTeamSearchReadFile(projectID, rel)
		if !ok || strings.TrimSpace(content) == "" {
			continue
		}
		limit := knowledgeBudget - len(hits)
		if browse && rel != crewTeamDecisionsFile && len(personTokens) == 0 {
			limit = min(limit, 3)
		}
		hits = append(hits, crewTeamSearchScanMarkdown(rel, "", content, matcher, personTokens, browse, limit)...)
	}
	return hits
}

type crewTeamSearchAgentTarget struct {
	personName      string
	agent           crewTeamAgent
	reg             crewTeamRegisteredAgent
	shareLabel      string
	addr            string
	ownPerson       bool
	isSummariesOnly bool
	job             *crewTeamWarmJob
	serverFallback  bool
}

func crewTeamSearchBuildLiveItem(a crewTeamAgent, liveRow crewTeamLiveAgent, rRow crewTeamReachableAgent, personName, shareLabel, addr string, online bool) crewTeamSearchLiveAgent {
	item := crewTeamSearchLiveAgent{
		Person:    personName,
		AgentName: a.Name,
		Address:   addr,
		Activity:  firstNonEmptyTrimmed(liveRow.Activity, a.Activity, "idle"),
		Online:    online,
		ChatShare: shareLabel,
	}
	if !liveRow.Private && shareLabel != "private" {
		item.Doing = crewTeamClip(liveRow.Doing, 140)
	}
	wc := liveRow.WorkContext
	if wc == nil {
		wc = a.WorkContext
	}
	if wc != nil {
		item.Branch = wc.Branch
		item.PRNumber = wc.PRNumber
		item.PRURL = wc.PRURL
		item.IssueRef = wc.IssueRef
	}
	if !a.lastWorkedAt.IsZero() {
		item.LastActiveAt = a.lastWorkedAt.UTC().Format(time.RFC3339)
	}
	return item
}

func crewTeamSearchExtractAgentHits(
	t crewTeam,
	target crewTeamSearchAgentTarget,
	chat crewTeamChatLines,
	params crewTeamSearchParams,
	chatWindow crewTeamChatWindow,
	viewer string,
) (hits []crewTeamSearchChatHit, totalMatches int, truncated bool) {
	guidance := ""
	if !target.ownPerson {
		guidance = crewTeamClip(strings.TrimSpace(target.reg.Rule.WhenOthersAsk), 300)
	}
	if params.Mode == "search" {
		if target.isSummariesOnly {
			matchedTurns, more := crewTeamSearchSummariesTurns(chat.turns, params.Matcher, chatWindow, crewTeamSearchMaxHitsPerAgent)
			truncated = more
			for _, tr := range matchedTurns {
				snippet := crewTeamSearchSnippetForText(tr.reply, params.Matcher, crewTeamSearchSnippetCap)
				if !params.Matcher.matches(tr.reply) {
					snippet = crewTeamSearchSnippetForText(tr.asked, params.Matcher, crewTeamSearchSnippetCap)
				}
				hits = append(hits, crewTeamSearchChatHit{
					Person:        target.personName,
					AgentName:     target.agent.Name,
					ChatShare:     "summaries_only",
					At:            tr.when(),
					From:          tr.from(),
					Asked:         crewTeamClip(tr.asked, crewTeamSearchBrowseAskedCap),
					Snippet:       snippet,
					OwnerGuidance: guidance,
				})
				totalMatches++
			}
		} else if res, serr := crewTeamChatSearch(chat.lines, chat.turns, params.Query, params.Regex, chatWindow); serr == nil {
			truncated = res.More || len(res.Matches) > crewTeamSearchMaxHitsPerAgent
			totalMatches = len(res.Matches)
			for _, m := range res.Matches[:min(len(res.Matches), crewTeamSearchMaxHitsPerAgent)] {
				hits = append(hits, crewTeamSearchChatHit{
					Person:        target.personName,
					AgentName:     target.agent.Name,
					ChatShare:     target.shareLabel,
					Address:       target.addr,
					Turn:          m.Turn,
					At:            m.At,
					From:          m.From,
					Asked:         crewTeamClip(m.Asked, crewTeamSearchBrowseAskedCap),
					Snippet:       crewTeamClip(m.Snippet, crewTeamSearchSnippetCap),
					OwnerGuidance: guidance,
				})
			}
		}
	} else {
		if target.isSummariesOnly {
			matchedTurns, more := crewTeamSearchSummariesTurns(chat.turns, nil, chatWindow, crewTeamSearchMaxHitsPerAgent)
			truncated = more
			for _, tr := range matchedTurns {
				hits = append(hits, crewTeamSearchChatHit{
					Person:        target.personName,
					AgentName:     target.agent.Name,
					ChatShare:     "summaries_only",
					At:            tr.when(),
					From:          tr.from(),
					Asked:         crewTeamClip(tr.asked, crewTeamSearchBrowseAskedCap),
					Reply:         crewTeamClip(tr.reply, crewTeamSearchBrowseReplyCap),
					OwnerGuidance: guidance,
				})
				totalMatches++
			}
		} else if views, rerr := crewTeamChatRange(chat.turns, -crewTeamSearchMaxHitsPerAgent, crewTeamSearchMaxHitsPerAgent, chatWindow); rerr == nil {
			totalMatches = len(views)
			for i := len(views) - 1; i >= 0; i-- {
				tv := views[i]
				hits = append(hits, crewTeamSearchChatHit{
					Person:        target.personName,
					AgentName:     target.agent.Name,
					ChatShare:     target.shareLabel,
					Address:       target.addr,
					Turn:          tv.Turn,
					At:            tv.At,
					From:          tv.From,
					Asked:         crewTeamClip(tv.Asked, crewTeamSearchBrowseAskedCap),
					Reply:         crewTeamClip(tv.Reply, crewTeamSearchBrowseReplyCap),
					Tools:         crewTeamClip(tv.Tools, 120),
					OwnerGuidance: guidance,
				})
			}
		}
	}
	if !target.ownPerson && len(hits) > 0 && chat.binding.valid() {
		what := "searched team chats"
		if params.Mode == "browse" {
			what = "checked recent team work"
		}
		recordCrewTeamChatRead(t, target.reg, chat.binding, viewer, what, fmt.Sprintf("saw %d hit(s)", len(hits)))
	}
	return hits, totalMatches, truncated
}

func (api *StreamingAPI) crewTeamSearchCollectAgents(
	ctx context.Context,
	t crewTeam,
	matchedPeople []crewTeamAgentsPerson,
	labels map[string]string,
	reachRows []crewTeamReachableAgent,
	live crewTeamLiveView,
	viewer string,
	params crewTeamSearchParams,
	chatWindow crewTeamChatWindow,
	loadDeadline time.Time,
	reply *crewTeamSearchReply,
) (liveRows []crewTeamSearchLiveAgent, allChatHits []crewTeamSearchChatHit, totalChatMatches int) {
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

	var pending []crewTeamSearchAgentTarget
	addHits := func(target crewTeamSearchAgentTarget, chat crewTeamChatLines) {
		hits, count, trunc := crewTeamSearchExtractAgentHits(t, target, chat, params, chatWindow, viewer)
		allChatHits = append(allChatHits, hits...)
		totalChatMatches += count
		if trunc {
			reply.Truncated = true
		}
	}

	// Pass 1: build live rows, check privacy boundaries, read warm cache immediately, and enqueue
	// any cold synced chats into the background warmer without blocking the request loop.
	for _, p := range matchedPeople {
		personName := firstNonEmptyTrimmed(p.Name, labels[p.UserID], shareOwnerLabel(p.UserID))
		ownPerson := p.UserID == viewer || crewTeamProjectMaker(p.UserID) == viewer

		for _, a := range p.Agents {
			rRow, inReach := reachByID[a.ID]
			reg, hasReg := t.Agents[a.ID]
			if !ownPerson && (!a.InTeam || !inReach) {
				continue
			}

			chatShare := rRow.ChatShare
			if hasReg && reg.Rule.ChatShare != "" {
				chatShare = reg.Rule.ChatShare
			}
			shareLabel := crewTeamSearchChatShareLabel(ownPerson, chatShare)
			liveRow := liveByID[a.ID]
			online := liveRow.Online || rRow.Online || a.Place == "server" || p.MacOn
			addr := firstNonEmptyTrimmed(rRow.Address, a.Address)
			if addr == "" && hasReg && reg.ID != "" {
				addr = crewTeamAgentAddressIn(t, reg.ID)
			}
			liveRows = append(liveRows, crewTeamSearchBuildLiveItem(a, liveRow, rRow, personName, shareLabel, addr, online))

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
			if params.Mode == "browse" && !a.lastWorkedAt.IsZero() && !chatWindow.since.IsZero() && a.lastWorkedAt.Before(chatWindow.since.Add(-5*time.Minute)) {
				continue
			}

			target := crewTeamSearchAgentTarget{
				personName:      personName,
				agent:           a,
				reg:             reg,
				shareLabel:      shareLabel,
				addr:            addr,
				ownPerson:       ownPerson,
				isSummariesOnly: isSummariesOnly,
			}

			if crewTeamSearchChatLinesFn != nil {
				chat, err := crewTeamSearchChatLinesFn(t, reg)
				if err != nil {
					if errors.Is(err, errCrewTeamSearchWarming) {
						reply.Visibility.WarmingAgents++
						reply.Truncated = true
					} else if errors.Is(err, errCrewTeamNoSyncedChat) {
						reply.Visibility.UnsyncedAgents++
					}
					continue
				}
				addHits(target, chat)
				continue
			}

			chat, hit, err := crewTeamCachedChatLines(t, reg)
			if hit {
				addHits(target, chat)
				continue
			}
			if err != nil {
				if errors.Is(err, errCrewTeamNoSyncedChat) {
					_, isProject := crewTeamMemberProjectID(reg.OwnerID)
					if a.Place == "server" || isProject {
						target.serverFallback = true
						pending = append(pending, target)
					} else {
						reply.Visibility.UnsyncedAgents++
					}
				}
				continue
			}

			// Cold synced chat: kick off background warming right away; Pass 2 collects any
			// fast chats that finish before loadDeadline and leaves large ones warming async.
			target.job = crewTeamSearchWarmChat(t, reg)
			pending = append(pending, target)
		}
	}

	// Pass 2: collect any pending cold/server chats that finish within the brief grace window.
	for _, target := range pending {
		if target.serverFallback {
			if time.Now().After(loadDeadline) {
				reply.Visibility.WarmingAgents++
				reply.Truncated = true
				continue
			}
			chat, err := api.loadServerHistoryForTeamSearch(ctx, target.reg)
			if err != nil {
				if errors.Is(err, errCrewTeamNoSyncedChat) {
					reply.Visibility.UnsyncedAgents++
				}
				continue
			}
			addHits(target, chat)
			continue
		}

		// Check non-blocking first in case the job already completed while other jobs ran.
		select {
		case <-target.job.done:
			if target.job.err == nil {
				addHits(target, target.job.chat)
			} else if errors.Is(target.job.err, errCrewTeamNoSyncedChat) {
				reply.Visibility.UnsyncedAgents++
			}
			continue
		default:
		}

		remaining := time.Until(loadDeadline)
		if remaining <= 0 {
			reply.Visibility.WarmingAgents++
			reply.Truncated = true
			continue
		}
		timer := time.NewTimer(remaining)
		select {
		case <-target.job.done:
			timer.Stop()
			if target.job.err == nil {
				addHits(target, target.job.chat)
			} else if errors.Is(target.job.err, errCrewTeamNoSyncedChat) {
				reply.Visibility.UnsyncedAgents++
			}
		case <-timer.C:
			reply.Visibility.WarmingAgents++
			reply.Truncated = true
		case <-ctx.Done():
			timer.Stop()
			return liveRows, allChatHits, totalChatMatches
		}
	}

	return liveRows, allChatHits, totalChatMatches
}

func crewTeamSearchActivityRank(act string) int {
	switch act {
	case "running":
		return 0
	case "waiting":
		return 1
	default:
		return 2
	}
}

func crewTeamSearchFinalizeReply(reply *crewTeamSearchReply, liveRows []crewTeamSearchLiveAgent, allChatHits []crewTeamSearchChatHit, totalChatMatches int) {
	sort.SliceStable(liveRows, func(i, j int) bool {
		ri, rj := crewTeamSearchActivityRank(liveRows[i].Activity), crewTeamSearchActivityRank(liveRows[j].Activity)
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
		time.Now().Add(crewTeamSearchColdWait), true,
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
	params, err := parseCrewTeamSearchParams(personFilter, query, regex, sinceRaw, untilRaw, crewTeamSearchNow())
	if err != nil {
		return crewTeamSearchReply{}, err
	}

	reply := crewTeamSearchReply{
		ProjectID:   t.ProjectID,
		TeamName:    t.Name,
		GeneratedAt: params.Now.UTC().Format(time.RFC3339),
		Mode:        params.Mode,
		Person:      params.Person,
		Query:       params.Query,
		Since:       params.SinceRaw,
		Until:       params.UntilRaw,
	}

	matchedPeople, matchedNames, allNames, personTokens, labels := crewTeamSearchMatchPeople(t, people, params.Person)
	reply.MatchedPeople = matchedNames
	if params.Person != "" && len(matchedPeople) == 0 {
		reply.Note = fmt.Sprintf("No matching teammate or linked project for %q in this Team. Available: %s.", params.Person, strings.Join(allNames, ", "))
		return reply, nil
	}

	browse := params.Mode == "browse"
	var latestDigestAt time.Time
	reply.Digests, latestDigestAt = crewTeamSearchCollectDigests(t.ProjectID, params.Window, params.Now, params.Matcher, personTokens, browse)

	if params.Mode == "search" || includeBrowseKnowledge {
		reply.Knowledge = crewTeamSearchCollectKnowledge(t.ProjectID, params.Matcher, personTokens, browse)
	}

	chatWindow := params.Window
	if browse && !latestDigestAt.IsZero() && latestDigestAt.After(chatWindow.since) && len(reply.Digests) > 0 {
		chatWindow.since = latestDigestAt
	}

	liveRows, allChatHits, totalChatMatches := api.crewTeamSearchCollectAgents(
		ctx, t, matchedPeople, labels, reachRows, live, viewer, params, chatWindow, loadDeadline, &reply,
	)
	crewTeamSearchFinalizeReply(&reply, liveRows, allChatHits, totalChatMatches)
	return reply, nil
}

// --- Cross-team search phases (project="all", #5597, #5705) ---

type crewTeamSearchAdmittedTeam struct {
	team      crewTeam
	people    []crewTeamAgentsPerson
	reachRows []crewTeamReachableAgent
	live      crewTeamLiveView
	working   bool
	latest    time.Time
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

func crewTeamSearchLoadAdmittedTeams(ctx context.Context, claims *UserClaims) ([]crewTeamSearchAdmittedTeam, error) {
	root, err := crewroot.StateRoot()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(root, "team-folders"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var admitted []crewTeamSearchAdmittedTeam
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		t, readErr := readCrewTeam(entry.Name())
		if readErr != nil || !crewTeamReachOpen(t, claims.UserID) || !crewTeamClaims(claims, t.ProjectID, false) {
			continue
		}
		people := teamAgentsByPerson(ctx, t, claims.UserID)
		reachRows := crewTeamReachableFrom(ctx, t, claims.UserID, people)
		live := crewTeamLiveFrom(ctx, t, people, claims.UserID, reachRows)
		working, latest := crewTeamSearchTeamRecentActivity(people, live, t.ProjectID)
		admitted = append(admitted, crewTeamSearchAdmittedTeam{
			team:      t,
			people:    people,
			reachRows: reachRows,
			live:      live,
			working:   working,
			latest:    latest,
		})
	}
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
	return admitted, nil
}

func (api *StreamingAPI) crewTeamSearchCollectAllTeams(
	ctx context.Context,
	claims *UserClaims,
	admitted []crewTeamSearchAdmittedTeam,
	params crewTeamSearchParams,
	loadDeadline time.Time,
	reply *crewTeamSearchAllReply,
) (totalWarming, totalPrivate int) {
	for _, item := range admitted {
		sub, serr := api.crewTeamSearchForWithOptions(
			ctx, item.team, item.people, item.reachRows, item.live,
			claims.UserID, params.Person, params.Query, params.Regex, params.SinceRaw, params.UntilRaw,
			loadDeadline, false,
		)
		if serr != nil {
			continue
		}
		teamLabel := firstNonEmptyTrimmed(item.team.Name, item.team.ProjectID)
		if params.Person != "" && len(sub.MatchedPeople) == 0 {
			continue
		}
		totalPrivate += sub.Visibility.PrivateAgents
		if !crewTeamSearchTeamIsActive(sub, params.Mode, params.Window.since) {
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
	return totalWarming, totalPrivate
}

// handleCrewTeamSearchAll serves GET /api/crew-teams/all/search (#5597, #5705).
func (api *StreamingAPI) handleCrewTeamSearchAll(w http.ResponseWriter, r *http.Request, claims *UserClaims, started time.Time) {
	if !crewTeamClaims(claims, "", false) {
		log.Printf("[TEAM_SEARCH] project=all event=refused reason=forbidden")
		externalError(w, http.StatusForbidden, "team_forbidden", "Open your Team from your own AgentWorks account.")
		return
	}

	q := r.URL.Query()
	regex, _ := strconv.ParseBool(strings.TrimSpace(q.Get("regex")))
	params, err := parseCrewTeamSearchParams(q.Get("person"), q.Get("query"), regex, q.Get("since"), q.Get("until"), crewTeamSearchNow())
	if err != nil {
		log.Printf("[TEAM_SEARCH] project=all viewer=%s event=refused reason=bad_request query_len=%d regex=%t since=%q until=%q",
			claims.UserID, len(strings.TrimSpace(q.Get("query"))), regex, strings.TrimSpace(q.Get("since")), strings.TrimSpace(q.Get("until")))
		externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
		return
	}

	admitted, err := crewTeamSearchLoadAdmittedTeams(r.Context(), claims)
	if err != nil {
		log.Printf("[TEAM_SEARCH] project=all viewer=%s event=failed error=%q", claims.UserID, err.Error())
		externalError(w, http.StatusInternalServerError, "team_search_failed", "Teams could not be loaded.")
		return
	}

	reply := crewTeamSearchAllReply{
		ProjectID:    crewTeamSearchAllProjectID,
		GeneratedAt:  params.Now.UTC().Format(time.RFC3339),
		Mode:         params.Mode,
		Person:       params.Person,
		Query:        params.Query,
		Since:        params.SinceRaw,
		Until:        params.UntilRaw,
		TeamsChecked: len(admitted),
	}

	totalWarming, totalPrivate := api.crewTeamSearchCollectAllTeams(
		r.Context(), claims, admitted, params, time.Now().Add(crewTeamSearchColdWait), &reply,
	)

	buckets := make([]crewTeamSearchBudgetBucket, len(reply.ActiveTeams))
	for i := range reply.ActiveTeams {
		buckets[i].chats = &reply.ActiveTeams[i].Chats
	}
	if crewTeamSearchBucketsHaveSummariesHit(buckets) {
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
		claims.UserID, reply.Mode, params.Person != "", len(params.Query), params.Regex, reply.Since,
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
