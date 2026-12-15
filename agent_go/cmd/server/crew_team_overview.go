package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
	"golang.org/x/sync/singleflight"
)

// The Team overview says what a Team is doing now and what it got done, from what really happened: its agents'
// chats, decisions and tokens used (#3900). Commits and changed files are not counted: they measured folder activity
// (pulls, syncs, every branch), not what people did (owner, 30 Nov). It is built only
// from rows the viewer already sees in the live Team view; chat titles follow the same Live rule as previews and
// chat text never appears.

type crewTeamOverviewCounts = apicontract.TeamOverviewCounts

type crewTeamOverviewNow = apicontract.TeamOverviewNow

type crewTeamOverviewItem = apicontract.TeamOverviewItem

type crewTeamOverviewChat struct {
	Title    string    `json:"title,omitempty"`
	Agent    string    `json:"agent"`
	Person   string    `json:"person"`
	Messages int       `json:"messages,omitempty"`
	At       time.Time `json:"at"`
	ownerID  string
	session  string
}

type crewTeamOverviewAgentTokens = apicontract.TeamOverviewAgentTokens

type crewTeamOverviewTokens struct {
	Person string                        `json:"person"`
	Tokens int64                         `json:"tokens"`
	Agents []crewTeamOverviewAgentTokens `json:"agents,omitempty"`
	userID string
}

// One person's part of a Team (or, merged by the monitor, of all the viewer's Teams).
type crewTeamOverviewPerson = apicontract.TeamOverviewPerson

type crewTeamOverview struct {
	Period  apicontract.TeamOverviewPeriod `json:"period"`
	Label   string                         `json:"label"`
	Now     []crewTeamOverviewNow          `json:"now"`
	NowMore int                            `json:"now_more,omitempty"`
	// Quiet: nobody is working and nothing was done in the period; the menu folds quiet Teams into one line.
	Quiet     bool                     `json:"quiet,omitempty"`
	Counts    crewTeamOverviewCounts   `json:"counts"`
	Done      string                   `json:"done,omitempty"`
	Last      *crewTeamOverviewItem    `json:"last,omitempty"`
	Chats     []crewTeamOverviewChat   `json:"chats,omitempty"`
	Decisions []crewTeamOverviewItem   `json:"decisions,omitempty"`
	Tokens    []crewTeamOverviewTokens `json:"tokens,omitempty"`
	People    []crewTeamOverviewPerson `json:"people"`
}

func (o *crewTeamOverview) toWire() *apicontract.TeamOverview {
	if o == nil {
		return nil
	}
	var chats []apicontract.TeamOverviewChat
	if len(o.Chats) > 0 {
		chats = make([]apicontract.TeamOverviewChat, 0, len(o.Chats))
		for _, c := range o.Chats {
			chats = append(chats, apicontract.TeamOverviewChat{
				Title:    c.Title,
				Agent:    c.Agent,
				Person:   c.Person,
				Messages: c.Messages,
				At:       c.At,
			})
		}
	}
	var tokens []apicontract.TeamOverviewTokens
	if len(o.Tokens) > 0 {
		tokens = make([]apicontract.TeamOverviewTokens, 0, len(o.Tokens))
		for _, tok := range o.Tokens {
			tokens = append(tokens, apicontract.TeamOverviewTokens{
				Person: tok.Person,
				Tokens: tok.Tokens,
				Agents: tok.Agents,
			})
		}
	}
	return &apicontract.TeamOverview{
		Period:    o.Period,
		Label:     o.Label,
		Now:       o.Now,
		NowMore:   o.NowMore,
		Quiet:     o.Quiet,
		Counts:    o.Counts,
		Done:      o.Done,
		Last:      o.Last,
		Chats:     chats,
		Decisions: o.Decisions,
		Tokens:    tokens,
		People:    o.People,
	}
}

// Periods are rolling windows, so they mean the same on every server whatever its time zone.
func crewTeamOverviewWindow(period string) (string, string, time.Duration) {
	if period == "week" {
		return "week", "last 7 days", 7 * 24 * time.Hour
	}
	return "day", "today", 24 * time.Hour
}

type crewTeamOverviewCached struct {
	at  time.Time
	out crewTeamOverview
}

var crewTeamOverviewCache sync.Map // project\x00viewer\x00period\x00detail -> crewTeamOverviewCached

// The menu polls often; the overview's inputs (history files, the cost ledger) are read at most every 30 s.
const crewTeamOverviewFor = 30 * time.Second

// crewTeamOverviewOf builds the overview of team for viewer from its live view. detail adds the lists the
// Overview page shows; the menu needs only the counts, the newest item and who is working.
func crewTeamOverviewOf(ctx context.Context, t crewTeam, live crewTeamLiveView, viewer, period string, detail bool) crewTeamOverview {
	period, label, span := crewTeamOverviewWindow(period)
	key := strings.Join([]string{t.ProjectID, viewer, period, fmt.Sprint(detail)}, "\x00")
	now := time.Now()
	out := crewTeamOverview{Period: apicontract.TeamOverviewPeriod(period), Label: label, Now: []crewTeamOverviewNow{}, People: []crewTeamOverviewPerson{}}
	for _, row := range crewTeamWorkingPeople(live) {
		out.Now = append(out.Now, crewTeamOverviewNow{Agent: row.Name, Person: crewTeamOverviewWho(row), UserID: row.OwnerID, Title: row.Title, WorkContext: row.WorkContext, Overlaps: row.Overlaps})
	}
	if v, ok := crewTeamOverviewCache.Load(key); ok && now.Sub(v.(crewTeamOverviewCached).at) < crewTeamOverviewFor {
		cached := v.(crewTeamOverviewCached).out
		cached.Now, cached.NowMore = out.Now, 0
		return crewTeamOverviewFinish(cached, live, detail)
	}
	since := now.Add(-span)
	labels := crewTeamPersonLabels(t)
	name := func(user string) string {
		if user == viewer {
			return "You"
		}
		return firstNonEmptyTrimmed(labels[user], shareOwnerLabel(user))
	}
	chats := crewTeamOverviewChats(ctx, t, live, since)
	macTokens := crewTeamOverviewMacUsage(t, live, period)
	decisions := []crewTeamOverviewItem{}
	decisionOwners := []string{}
	_, posts, _ := crewTeamRequestPosts(ctx, t, viewer)
	for _, post := range posts {
		if post.Private || post.At.Before(since) || strings.TrimSpace(post.Line) == "" {
			continue
		}
		decisions = append(decisions, crewTeamOverviewItem{Kind: "decision", Person: name(post.OwnerID), UserID: post.OwnerID, Line: crewTeamMessageLine(post.Line), At: post.At})
		decisionOwners = append(decisionOwners, post.OwnerID)
	}
	tokens := crewTeamOverviewAddMacTokens(crewTeamOverviewTokensFor(ctx, t.ProjectID, since, chats, name), macTokens, name)

	out.Counts = crewTeamOverviewCounts{Chats: len(chats), Decisions: len(decisions)}
	for _, row := range tokens {
		out.Counts.Tokens += row.Tokens
	}
	items := []crewTeamOverviewItem{}
	for _, c := range chats {
		items = append(items, crewTeamOverviewItem{Kind: "chat", Person: c.Person, UserID: c.ownerID, Line: crewTeamOverviewChatLine(c), At: c.At})
	}
	for _, d := range decisions {
		items = append(items, crewTeamOverviewItem{Kind: "decision", Person: d.Person, UserID: d.UserID, Line: "decided “" + d.Line + "”", At: d.At})
	}
	if newest := crewTeamOverviewNewest(items); newest != nil {
		out.Last = newest
	}

	// People: everyone in the Team, with what they and their agents did.
	people := map[string]*crewTeamOverviewPerson{}
	person := func(user string) *crewTeamOverviewPerson {
		if people[user] == nil {
			people[user] = &crewTeamOverviewPerson{UserID: user, Person: name(user), Now: []crewTeamOverviewNow{}, Teams: []string{live.Name}}
		}
		return people[user]
	}
	for _, user := range append([]string{t.OwnerID}, crewTeamPeopleIDs(t)...) {
		person(user)
	}
	for _, row := range crewTeamWorkingPeople(live) {
		p := person(row.OwnerID)
		p.Working = 1
		p.Now = append(p.Now, crewTeamOverviewNow{Agent: row.Name, Person: p.Person, UserID: row.OwnerID, Title: row.Title, Team: live.Name, WorkContext: row.WorkContext, Overlaps: row.Overlaps})
	}
	personItems := map[string][]crewTeamOverviewItem{}
	for _, c := range chats {
		person(c.ownerID).Counts.Chats++
		personItems[c.ownerID] = append(personItems[c.ownerID], crewTeamOverviewItem{Kind: "chat", Person: c.Person, Line: crewTeamOverviewChatLine(c), At: c.At})
	}
	for i, d := range decisions {
		person(decisionOwners[i]).Counts.Decisions++
		personItems[decisionOwners[i]] = append(personItems[decisionOwners[i]], crewTeamOverviewItem{Kind: "decision", Person: d.Person, Line: "decided “" + d.Line + "”", At: d.At})
	}
	for _, row := range tokens {
		person(row.userID).Counts.Tokens += row.Tokens
	}
	for user, p := range people {
		p.Last = crewTeamOverviewNewest(personItems[user])
		out.People = append(out.People, *p)
	}
	crewTeamOverviewSortPeople(out.People)

	if detail {
		out.Chats = chats[:min(len(chats), 50)]
		out.Decisions = decisions
		out.Tokens = tokens
	}
	crewTeamOverviewCache.Store(key, crewTeamOverviewCached{at: now, out: out})
	return crewTeamOverviewFinish(out, live, detail)
}

// crewTeamOverviewFinish applies the parts that must be current on every read: who is working now.
func crewTeamOverviewFinish(out crewTeamOverview, live crewTeamLiveView, detail bool) crewTeamOverview {
	working := map[string][]crewTeamOverviewNow{}
	for _, row := range crewTeamWorkingPeople(live) {
		working[row.OwnerID] = append(working[row.OwnerID], crewTeamOverviewNow{Agent: row.Name, Person: crewTeamOverviewWho(row), UserID: row.OwnerID, Title: row.Title, Team: live.Name, WorkContext: row.WorkContext, Overlaps: row.Overlaps})
	}
	people := slices.Clone(out.People)
	for i := range people {
		people[i].Now = append([]crewTeamOverviewNow{}, working[people[i].UserID]...)
		people[i].Working = len(people[i].Now)
		people[i].Done = crewTeamOverviewDoneLine(people[i].Counts)
	}
	out.People = people
	if !detail && len(out.Now) > 2 {
		out.NowMore = len(out.Now) - 2
		out.Now = out.Now[:2]
	}
	out.Done = crewTeamOverviewDoneLine(out.Counts)
	out.Quiet = len(live.Agents) == 0 && out.Done == ""
	return out
}

// crewTeamWorkingPeople is the people working now, each once with their first working agent: the Team menu counts
// and lists people, not agents (owner, 27 Nov).
func crewTeamWorkingPeople(live crewTeamLiveView) []crewTeamLiveAgent {
	seen := map[string]bool{}
	out := []crewTeamLiveAgent{}
	for _, row := range live.Agents {
		if !seen[row.OwnerID] {
			seen[row.OwnerID] = true
			out = append(out, row)
		}
	}
	return out
}

func crewTeamPeopleWorkingLabel(n int) string {
	if n == 1 {
		return "1 person working"
	}
	return fmt.Sprintf("%d people working", n)
}

// The viewer's own agents are "You", whichever Mac they run on; the device name belongs on the agent rows, not here.
func crewTeamOverviewWho(row crewTeamLiveAgent) string {
	if row.You {
		return "You"
	}
	return row.Person
}

func crewTeamPeopleIDs(t crewTeam) []string {
	out := []string{}
	for _, p := range t.People {
		if p.UserID != t.OwnerID {
			out = append(out, p.UserID)
		}
	}
	return out
}

// Working people first, then the most recent work, then by name.
func crewTeamOverviewSortPeople(people []crewTeamOverviewPerson) {
	slices.SortFunc(people, func(a, b crewTeamOverviewPerson) int {
		if (a.Working > 0) != (b.Working > 0) {
			if a.Working > 0 {
				return -1
			}
			return 1
		}
		var at, bt time.Time
		if a.Last != nil {
			at = a.Last.At
		}
		if b.Last != nil {
			bt = b.Last.At
		}
		if c := bt.Compare(at); c != 0 {
			return c
		}
		return strings.Compare(a.Person, b.Person)
	})
}

func crewTeamOverviewNewest(items []crewTeamOverviewItem) *crewTeamOverviewItem {
	var newest *crewTeamOverviewItem
	for i := range items {
		if newest == nil || items[i].At.After(newest.At) {
			newest = &items[i]
		}
	}
	if newest == nil {
		return nil
	}
	item := *newest
	return &item
}

func crewTeamOverviewChatLine(c crewTeamOverviewChat) string {
	if c.Title == "" {
		return "worked with " + c.Agent
	}
	return "worked on “" + c.Title + "” with " + c.Agent
}

// One plain line of counts, leaving out what is zero: "9 chats · 1 decision · 2.4M tokens".
func crewTeamOverviewDoneLine(c crewTeamOverviewCounts) string {
	parts := []string{}
	add := func(n int, one, many string) {
		if n == 1 {
			parts = append(parts, "1 "+one)
		} else if n > 1 {
			parts = append(parts, crewTeamOverviewNumber(int64(n))+" "+many)
		}
	}
	add(c.Chats, "chat", "chats")
	add(c.Decisions, "decision", "decisions")
	if c.Tokens > 0 {
		parts = append(parts, crewTeamOverviewTokensLabel(c.Tokens)+" tokens")
	}
	return strings.Join(parts, " · ")
}

func crewTeamOverviewNumber(n int64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func crewTeamOverviewTokensLabel(n int64) string {
	switch {
	case n >= 1_000_000:
		return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1_000_000), ".0") + "M"
	case n >= 1_000:
		return fmt.Sprintf("%dK", n/1_000)
	}
	return fmt.Sprint(n)
}

// crewTeamOverviewChats lists the chats the viewer's visible agents worked in during the period. A server chat comes
// from its owner's chat history; an agent whose chats live on a Mac counts its latest chat from the shared preview.
func crewTeamOverviewChats(ctx context.Context, t crewTeam, live crewTeamLiveView, since time.Time) []crewTeamOverviewChat {
	out := []crewTeamOverviewChat{}
	rows := append(slices.Clone(live.Agents), live.Idle...)
	byOwner := map[string]map[string]crewTeamLiveAgent{}
	for _, row := range rows {
		if row.ChatKey == "" {
			continue
		}
		if byOwner[row.OwnerID] == nil {
			byOwner[row.OwnerID] = map[string]crewTeamLiveAgent{}
		}
		byOwner[row.OwnerID][row.ChatKey] = row
	}
	for owner, keys := range byOwner {
		found := map[string]bool{}
		for _, s := range crewTeamChatSessions(ctx, owner, t.ProjectID, func(key string) bool { _, ok := keys[key]; return ok }) {
			at, err := time.Parse(time.RFC3339Nano, firstNonEmptyTrimmed(s.LastMessageAt, s.UpdatedAt))
			if err != nil || at.Before(since) {
				continue
			}
			row := keys[s.key]
			found[s.key] = true
			chat := crewTeamOverviewChat{Agent: row.Name, Person: crewTeamOverviewWho(row), Messages: s.MessageCount, At: at, ownerID: owner, session: s.SessionID}
			// The title follows the agent's Live rule, the same as its preview: a hidden agent's chat is only counted.
			if crewTeamOverviewTitleShared(t, row) {
				chat.Title = crewTeamMessageLine(s.Title)
			}
			out = append(out, chat)
		}
		for key, row := range keys {
			if found[key] {
				continue
			}
			at, err := time.Parse(time.RFC3339Nano, row.LastMessageAt)
			if err != nil || at.Before(since) {
				continue
			}
			out = append(out, crewTeamOverviewChat{Title: row.Title, Agent: row.Name, Person: crewTeamOverviewWho(row), At: at, ownerID: owner})
		}
	}
	slices.SortFunc(out, func(a, b crewTeamOverviewChat) int { return b.At.Compare(a.At) })
	return out
}

// A chat title is shared when its agent is the viewer's own or a Team agent (its chat is readable, #7509).
func crewTeamOverviewTitleShared(t crewTeam, row crewTeamLiveAgent) bool {
	if row.You {
		return true
	}
	registered, ok := t.Agents[row.ID]
	return ok && registered.pairedWithWholeTeam() && registered.Kind != "terminal"
}

type crewTeamChatSession struct {
	ChatHistorySession
	key string
}

// crewTeamChatSessions is every saved chat session of owner's chats in project that include admits.
func crewTeamChatSessions(ctx context.Context, owner, project string, include func(key string) bool) []crewTeamChatSession {
	out := []crewTeamChatSession{}
	path := productConversationRegistryPath(owner)
	mu := productConversationRegistryMutex(path)
	mu.RLock()
	doc, err := defaultProductConversationRegistryStore().directoryReadDocument(ctx, path)
	mu.RUnlock()
	if err != nil {
		return out
	}
	indexes := map[string]chatHistoryIndex{}
	seen := map[string]bool{}
	for _, record := range doc.Entries {
		if record.ProfileID != crewProfileID || crewResourceProjectID(record.ConversationKey) != project || !include(record.ConversationKey) {
			continue
		}
		conv, ok := workProjectChatHistoryConversationPath(owner, record.WorkspacePath, record.SessionID, time.Now())
		if !ok {
			conv = chatHistoryConversationPath(owner, record.SessionID, time.Now())
		}
		indexPath := chatHistoryIndexWorkspacePath(owner, conv)
		index, loaded := indexes[indexPath]
		if !loaded {
			index = newChatHistoryIndex()
			if data, exists, e := readFileFromWorkspace(ctx, indexPath); e == nil && exists {
				_ = json.Unmarshal([]byte(data), &index)
			}
			indexes[indexPath] = index
		}
		for _, entry := range index.Entries {
			session := entry.Session
			if record.SessionID == "" || session.SessionID != record.SessionID || seen[session.SessionID] {
				continue
			}
			seen[session.SessionID] = true
			if session.Title == "" {
				session.Title = record.Title
			}
			out = append(out, crewTeamChatSession{ChatHistorySession: session, key: record.ConversationKey})
		}
	}
	return out
}

// crewTeamOverviewTokensFor adds up the tokens this server recorded for the project since the time, by the person
// who started the work and by agent (through the chat each session belongs to).
func crewTeamOverviewTokensFor(ctx context.Context, project string, since time.Time, chats []crewTeamOverviewChat, name func(string) string) []crewTeamOverviewTokens {
	out := []crewTeamOverviewTokens{}
	api := runningServerAPI
	if api == nil || api.costLedger == nil {
		return out
	}
	agentOf := map[string]string{}
	for _, c := range chats {
		if c.session != "" {
			agentOf[c.session] = c.Agent
		}
	}
	byPerson := map[string]*crewTeamOverviewTokens{}
	byAgent := map[string]map[string]int64{}
	_ = api.costLedger.VisitProductEntries(ctx, "crew", project, since, func(e costledger.Entry) error {
		var a costledger.Aggregate
		a.AddEntry(e)
		tokens := crewTeamWorkTokens(a)
		if tokens <= 0 {
			return nil
		}
		user := firstNonEmptyTrimmed(e.ActorID, e.UserID)
		if byPerson[user] == nil {
			byPerson[user] = &crewTeamOverviewTokens{Person: name(user), userID: user}
			byAgent[user] = map[string]int64{}
		}
		byPerson[user].Tokens += tokens
		byAgent[user][firstNonEmptyTrimmed(agentOf[e.SessionID], "Other work")] += tokens
		return nil
	})
	for user, row := range byPerson {
		for agent, n := range byAgent[user] {
			row.Agents = append(row.Agents, crewTeamOverviewAgentTokens{Agent: agent, Tokens: n})
		}
		slices.SortFunc(row.Agents, func(a, b crewTeamOverviewAgentTokens) int { return int(b.Tokens - a.Tokens) })
		out = append(out, *row)
	}
	slices.SortFunc(out, func(a, b crewTeamOverviewTokens) int { return int(b.Tokens - a.Tokens) })
	return out
}

// GET /api/crew-teams/{project}/overview?period=day|week: the Overview page, with its lists.
func (api *StreamingAPI) handleCrewTeamOverview(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !crewTeamClaims(claims, project, false) {
		externalError(w, 403, "team_forbidden", "Open this Team from your own AgentWorks account.")
		return
	}
	// A Team card's Details on the Teams overview, its only reader: admins only where company Teams are on (#8127).
	if !companyTeamsOverviewAllowed(claims) {
		logOnChange("company_teams_overview_details|"+project+"|"+claims.UserID, "[COMPANY_TEAMS] event=overview reason=not_admin viewer=%s route=details project=%s outcome=refused", logUsernameForUserID(claims.UserID), project)
		externalError(w, http.StatusForbidden, "overview_admins_only", companyTeamsOverviewAdminsOnly)
		return
	}
	t, err := readCrewTeam(project)
	if err != nil || !crewTeamReachOpen(t, claims.UserID) {
		externalError(w, 404, "team_not_found", "This Team isn't open to you.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	live := crewTeamLiveFor(r.Context(), t, teamAgentsByPerson(r.Context(), t, claims.UserID), claims.UserID)
	externalJSON(w, crewTeamOverviewOf(r.Context(), t, live, claims.UserID, r.URL.Query().Get("period"), true))
}

// Work that runs on a person's Mac is recorded on that Mac, not here: with its agent list (the "tabs" read the server
// already makes) the Mac sends each agent's tokens (#3900).

// crewMacTeamUsage is one Mac's answer for one Crew, kept in memory only: it changes on every turn, and the agent list
// it rides on is saved and compared to tell the Team tab when agents change.
type crewMacTeamUsage struct {
	tokens map[string][2]int64 // tab -> tokens in the last day, last 7 days
}

var crewMacTeamUsageCache sync.Map // project\x00person -> crewMacTeamUsage

// crewMacTabUsage rides on each row of the Mac's tab list.
type crewMacTabUsage struct {
	TokensDay  int64 `json:"tokens_day,omitempty"`
	TokensWeek int64 `json:"tokens_week,omitempty"`
}

type crewMacUsageCached struct {
	at     time.Time
	tokens map[string][2]int64
}

var crewMacUsageLocal sync.Map // owner\x00project -> crewMacUsageCached

var crewMacUsageFlight singleflight.Group

// macCrewTeamUsage is, on the Mac, the tokens of each of this Crew's chats (by conversation key) in the last day and
// week. Read at most once a minute.
func macCrewTeamUsage(ctx context.Context, owner, project string, keys []string) map[string][2]int64 {
	cacheKey := owner + "\x00" + project
	if v, ok := crewMacUsageLocal.Load(cacheKey); ok && time.Since(v.(crewMacUsageCached).at) < time.Minute {
		return v.(crewMacUsageCached).tokens
	}
	v, _, _ := crewMacUsageFlight.Do(cacheKey, func() (any, error) {
		if cached, ok := crewMacUsageLocal.Load(cacheKey); ok && time.Since(cached.(crewMacUsageCached).at) < time.Minute {
			return cached.(crewMacUsageCached), nil
		}
		now := time.Now()
		weekAgo, dayAgo := now.Add(-7*24*time.Hour), now.Add(-24*time.Hour)
		wanted := map[string]bool{}
		for _, k := range keys {
			wanted[k] = true
		}
		keyOf := map[string]string{}
		for _, s := range crewTeamChatSessions(ctx, owner, project, func(key string) bool { return wanted[key] }) {
			keyOf[s.SessionID] = s.key
		}
		tokens := map[string][2]int64{}
		if api := runningServerAPI; api != nil && api.costLedger != nil && len(keyOf) > 0 {
			if bySession, err := api.costLedger.CrewSessionWorkTokens(ctx, project, dayAgo, weekAgo); err == nil {
				for sessionID, pair := range bySession {
					key := keyOf[sessionID]
					if key == "" {
						continue
					}
					row := tokens[key]
					row[0] += pair[0]
					row[1] += pair[1]
					tokens[key] = row
				}
			}
		}
		entry := crewMacUsageCached{at: now, tokens: tokens}
		crewMacUsageLocal.Store(cacheKey, entry)
		return entry, nil
	})
	return v.(crewMacUsageCached).tokens
}

// crewTeamOverviewMacUsage is, for the agents the viewer sees in the live view, the tokens each used on its Mac in the
// period, by owner, then agent name.
func crewTeamOverviewMacUsage(t crewTeam, live crewTeamLiveView, period string) map[string]map[string]int64 {
	tokens := map[string]map[string]int64{}
	for _, row := range append(slices.Clone(live.Agents), live.Idle...) {
		v, ok := crewMacTeamUsageCache.Load(t.ProjectID + "\x00" + row.OwnerID)
		if !ok {
			continue
		}
		usage := v.(crewMacTeamUsage)
		n := usage.tokens[row.Tab][1]
		if period == "day" {
			n = usage.tokens[row.Tab][0]
		}
		if n > 0 {
			if tokens[row.OwnerID] == nil {
				tokens[row.OwnerID] = map[string]int64{}
			}
			tokens[row.OwnerID][row.Name] += n
		}
	}
	return tokens
}

// crewTeamOverviewAddMacTokens adds the Macs' tokens to this server's, per person and agent.
func crewTeamOverviewAddMacTokens(out []crewTeamOverviewTokens, mac map[string]map[string]int64, name func(string) string) []crewTeamOverviewTokens {
	for user, agents := range mac {
		i := slices.IndexFunc(out, func(r crewTeamOverviewTokens) bool { return r.userID == user })
		if i < 0 {
			out = append(out, crewTeamOverviewTokens{Person: name(user), userID: user})
			i = len(out) - 1
		}
		for agent, n := range agents {
			out[i].Tokens += n
			j := slices.IndexFunc(out[i].Agents, func(a crewTeamOverviewAgentTokens) bool { return a.Agent == agent })
			if j < 0 {
				out[i].Agents = append(out[i].Agents, crewTeamOverviewAgentTokens{Agent: agent})
				j = len(out[i].Agents) - 1
			}
			out[i].Agents[j].Tokens += n
		}
		slices.SortFunc(out[i].Agents, func(a, b crewTeamOverviewAgentTokens) int { return int(b.Tokens - a.Tokens) })
	}
	slices.SortFunc(out, func(a, b crewTeamOverviewTokens) int { return int(b.Tokens - a.Tokens) })
	return out
}

// crewTeamWorkTokens is the work an overview counts: new input and output. Cached prompt tokens are read again on
// every turn, so counting them made a day of work look like a billion tokens (#3900).
func crewTeamWorkTokens(a costledger.Aggregate) int64 {
	return int64(max(a.InputTokens-a.CacheReadTokens, 0) + a.CompletionTokens)
}
