package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// People in a Team watch each other's agents that work on a Mac (owner, 5 Nov, "A Team is a shared room": every
// in-team agent and its chat, live, watch only). Two kinds of Mac agents:
//   - the owner's, on the Mac that holds the Crew: only those In team; Only me is never listed or streamed;
//   - a member's, after "Add to my Mac" (crew_team_where.go): all their agents in this Crew.
// Their tab lists show them, and the relay streams those conversations, read-only, to the others in the Team.

type crewMacTeamTab struct {
	InitialInTeam *bool
	crewTeamMessagePreview
	WorkContext    *crewTeamWorkContext  `json:"work_context,omitempty"`
	WorkFiles      []crewTeamWorkFileSet `json:"-"` // ephemeral in-memory only; never written to *-mac-tabs.json
	Person         string                // whose Mac it is
	Tab            string                // "main" or the Mac tab id
	ConversationID string                // the Mac conversation, as the relay addresses it
	Name           string
	Examples       []string
	Purpose        string // its one line, from the Mac's tab
	Position       int    // sidebar/tab order on the Mac
	Pinned         *bool  // nil defaults to true (older snapshots); false = archived on the Mac
	ForkedFrom     string // parent tab id on the Mac ("main" or side tab id)
	MachineName    string `json:",omitempty"` // the linked SSH machine it runs on, through this Mac
	Worker         bool   // Worker mode on under ForkedFrom on the Mac (#5823)
	OnlyMe         bool   // a member's agent they keep to themselves: only they see it
}

type crewMacTeamTabsRead struct {
	at   time.Time
	tabs []crewMacTeamTab
}

// crewMacTeamTabsCache keeps the last read per Crew and person, so the others still see the agents (and their history
// from the relay cache) while that Mac is off.
var crewMacTeamTabsCache sync.Map

// crewMacPairFor is the relay pair of this person's Mac for this Crew: the owner's from the Crew's binding, a member's
// from the Team record once their agents work on their Mac.
func crewMacPairFor(person, project string) (string, bool) {
	b, err := crewroot.ReadSync(project)
	twin := err == nil && b != nil && b.Side == "server" && b.Editing == "local" && b.PendingAction == ""
	if person == ownerOfCrewProjectID(project) && twin {
		return b.PairID, b.PairID != ""
	}
	if !twin && (err != nil || b != nil) {
		return "", false // a Crew in the middle of a move, or unreadable
	}
	t, err := readCrewTeamReadOnly(project)
	if err != nil || ownerOfCrewProjectID(project) != t.OwnerID {
		return "", false
	}
	return t.recordedMacPair(person)
}

// crewMacPairForTeam is crewMacPairFor when the caller already loaded t, avoiding a redundant team.json read.
func crewMacPairForTeam(person string, t crewTeam) (string, bool) {
	project := t.ProjectID
	b, err := crewroot.ReadSync(project)
	twin := err == nil && b != nil && b.Side == "server" && b.Editing == "local" && b.PendingAction == ""
	if person == ownerOfCrewProjectID(project) && twin {
		return b.PairID, b.PairID != ""
	}
	if !twin && (err != nil || b != nil) {
		return "", false
	}
	if ownerOfCrewProjectID(project) != t.OwnerID {
		return "", false
	}
	return t.recordedMacPair(person)
}

// callCrewMacPair sends one command to this person's Mac for this Crew.
func callCrewMacPair(ctx context.Context, person, project, pair string, call crewChatCall, timeout time.Duration) crewChatResult {
	sock := crewMacSocketFor(person, project, pair)
	if sock == nil {
		data, _ := json.Marshal(map[string]any{"error": crewMacOffMessage})
		return crewChatResult{Status: 503, Body: data}
	}
	started := time.Now()
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result, dispatched, err := sock.command(callCtx, project, call)
	if err != nil {
		return classifyCrewMacCommandError(ctx, person, project, call.Operation, sock, dispatched, err, started, "That Mac did not answer in time.")
	}
	return result
}

// personMacTabs are this person's agents on their Mac that the Team may watch; a member's Only me ones are marked
// (only they see them: crewMacTabsFor).
func personMacTabs(ctx context.Context, person, project string) []crewMacTeamTab {
	team, err := readCrewTeam(project)
	if err != nil || !team.member(person) {
		return nil
	}
	tabs, ok := readPersonMacTabs(ctx, person, project, true)
	if !ok {
		return nil
	}
	return markCrewMacOnlyMe(team, person, tabs)
}

// markCrewMacOnlyMe marks the person's Only me tabs from the Team's saved record. The Mac's list never carries it, so
// every reader that filters by it marks first (#8444: the Team list's reader did not, and kept every tab).
func markCrewMacOnlyMe(team crewTeam, person string, tabs []crewMacTeamTab) []crewMacTeamTab {
	out := slices.Clone(tabs)
	now := crewPairNow()
	for i := range out {
		out[i].OnlyMe = !team.agentInTeam(person, out[i].Tab) && !team.hasActivePairForOwnerTab(person, out[i].Tab, now)
		// An agent the Team has not saved yet is Only me (#8197), whatever the Mac's join default says.
		if _, known := team.registeredAgent(person, out[i].Tab); !known {
			out[i].OnlyMe = true
		}
	}
	return out
}

// ownerMacTabsAll is every agent on the Crew owner's Mac, the default agent included, whatever the Team chose (the
// owner's own list while the Team is off).
func ownerMacTabsAll(ctx context.Context, project string) []crewMacTeamTab {
	tabs, _ := readPersonMacTabs(ctx, ownerOfCrewProjectID(project), project, true)
	if !slices.ContainsFunc(tabs, func(t crewMacTeamTab) bool { return t.Tab == macDefaultTab }) {
		tabs = append(tabs, crewMacTeamTab{Tab: macDefaultTab})
	}
	return tabs
}

// readPersonMacTabs is the last agent list read from this person's Mac (at most 15 s old, else read again while the
// Mac is on, else the last one kept). withDefault also reads its default agent.
func readPersonMacTabs(ctx context.Context, person, project string, withDefault bool) ([]crewMacTeamTab, bool) {
	pair, ok := crewMacPairFor(person, project)
	if !ok {
		return nil, false
	}
	return readPersonMacTabsWithPair(ctx, person, project, pair, withDefault)
}

func readPersonMacTabsForTeam(ctx context.Context, person string, t crewTeam, withDefault bool) ([]crewMacTeamTab, bool) {
	pair, ok := crewMacPairForTeam(person, t)
	if !ok {
		return nil, false
	}
	return readPersonMacTabsWithPair(ctx, person, t.ProjectID, pair, withDefault)
}

func readPersonMacTabsWithPair(ctx context.Context, person, project, pair string, withDefault bool) ([]crewMacTeamTab, bool) {
	key := project + "\x00" + person
	cached, _ := crewMacTeamTabsCache.Load(key)
	online := crewMacSocketFor(person, project, pair) != nil
	// A list read before is answered at once; an online Mac is asked again in the background when it is older than
	// 15 s. Waiting on the Mac here held every Team tab up to 20 s whenever that Mac was busy (owner, 10 Nov).
	if v, ok := cached.(crewMacTeamTabsRead); ok {
		if online && time.Since(v.at) >= 15*time.Second && !crewMacTabsBackedOff(person, time.Now()) {
			refreshPersonMacTabs(key, person, project, pair, withDefault)
		}
		return v.tabs, true
	}
	// After a restart nothing is in memory: the last list read from that Mac, kept on disk, so a message to its
	// agents still waits for the Mac instead of being refused as not shared.
	if tabs, ok := readSavedCrewMacTabs(project, person); ok {
		crewMacTeamTabsCache.Store(key, crewMacTeamTabsRead{tabs: tabs}) // zero time: read the Mac again once it is back
		if online && !crewMacTabsBackedOff(person, time.Now()) {
			refreshPersonMacTabs(key, person, project, pair, withDefault)
		}
		return tabs, true
	}
	if !online || crewMacTabsBackedOff(person, time.Now()) {
		return nil, false
	}
	// Never read from this Mac: ask it now, briefly.
	read, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	tabs, ok := readPersonMacTabsNow(read, person, project, pair, withDefault)
	if !ok {
		return nil, false
	}
	crewMacTeamTabsCache.Store(key, crewMacTeamTabsRead{at: time.Now(), tabs: tabs})
	return tabs, true
}

// pruneDeletedCrewMacAgents removes a person's Mac agents from the Team record once a fresh answer from that Mac no
// longer lists them (owner, 20 Nov: agents a teammate deleted on their Mac still showed in the Team menu). Deleting
// an agent on a Mac only removed its listing from that Mac's own copy, and the Team view puts registered agents
// back when a Mac read misses them. Only a complete answer from the Mac itself prunes; an offline Mac, a failed read
// or a kept list never does. Terminal chats, the default agent and function tabs have their own lifecycle and are left alone.
func pruneDeletedCrewMacAgents(project, person string, present map[string]bool) {
	stale := func(a crewTeamRegisteredAgent) bool {
		return a.OwnerID == person && a.Place == "mac" && a.Kind != "terminal" && a.Tab != "" && a.Tab != macDefaultTab && !crewFunctionTabKey(a.ChatKey) && !present[a.Tab]
	}
	pruneDeletedCrewAgents(project, person, stale)
}

// pruneDeletedCrewAgents removes the agents stale says are gone from the Team record.
func pruneDeletedCrewAgents(project, person string, stale func(crewTeamRegisteredAgent) bool) {
	t, err := readCrewTeam(project)
	if err != nil || !slices.ContainsFunc(slices.Collect(maps.Values(t.Agents)), stale) {
		return
	}
	dir, err := crewTeamDir(project)
	if err != nil {
		return
	}
	mu := crewTeamRecordMutex(dir)
	mu.Lock()
	t, err = readCrewTeam(project)
	if err != nil {
		mu.Unlock()
		return
	}
	reserved := pendingCrewAgentForkCopyIDs(project, time.Now().UTC())
	removed := []string{}
	for id, a := range t.Agents {
		if stale(a) && !reserved[id] {
			delete(t.Agents, id)
			removed = append(removed, id)
		}
	}
	if len(removed) == 0 {
		mu.Unlock()
		return
	}
	t.Revision++
	err = writeCrewTeamFileAtomic(dir, t)
	mu.Unlock()
	if err != nil {
		log.Printf("[CREW_TEAM] project=%s person=%s event=deleted_agents_prune_failed count=%d", project, person, len(removed))
		return
	}
	slices.Sort(removed)
	log.Printf("[CREW_TEAM] project=%s person=%s event=deleted_agents_pruned count=%d agents=%s", project, person, len(removed), strings.Join(removed, ","))
	go pushCrewTeamRecordChanged(t)
	publishCrewPanelChanged(project)
}

var crewMacTabsRefreshing sync.Map // key -> true while one background read of that Mac's list runs

type crewMacTabsFailure struct {
	failures    int
	nextRetryAt time.Time
}

const crewMacTabsMaxInFlightPerPerson = 2

var (
	crewMacTabsFailures     sync.Map // person -> crewMacTabsFailure (shared across all projects on that person's Mac)
	crewMacTabsPersonSlots  sync.Map // person -> chan struct{} (bounded concurrency per Mac)
	crewMacTabsBackoffSteps = []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}
)

func crewMacTabsBackoffKey(person string) string {
	return strings.TrimSpace(person)
}

func crewMacTabsBackoffLogKey(person string) string {
	return "crew_mac_tabs_backoff|" + crewMacTabsBackoffKey(person)
}

func crewMacTabsPersonSlot(person string) chan struct{} {
	key := crewMacTabsBackoffKey(person)
	if v, ok := crewMacTabsPersonSlots.Load(key); ok {
		return v.(chan struct{})
	}
	ch := make(chan struct{}, crewMacTabsMaxInFlightPerPerson)
	actual, _ := crewMacTabsPersonSlots.LoadOrStore(key, ch)
	return actual.(chan struct{})
}

func crewMacTabsBackoffDuration(failures int) time.Duration {
	if len(crewMacTabsBackoffSteps) == 0 {
		return 30 * time.Second
	}
	idx := failures - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(crewMacTabsBackoffSteps) {
		idx = len(crewMacTabsBackoffSteps) - 1
	}
	return crewMacTabsBackoffSteps[idx]
}

func crewMacTabsBackedOff(person string, now time.Time) bool {
	v, ok := crewMacTabsFailures.Load(crewMacTabsBackoffKey(person))
	if !ok {
		return false
	}
	return now.Before(v.(crewMacTabsFailure).nextRetryAt)
}

func noteCrewMacTabsFailure(person, project, reason string) {
	key := crewMacTabsBackoffKey(person)
	failures := 1
	if v, ok := crewMacTabsFailures.Load(key); ok {
		failures = v.(crewMacTabsFailure).failures + 1
	}
	backoff := crewMacTabsBackoffDuration(failures)
	crewMacTabsFailures.Store(key, crewMacTabsFailure{
		failures:    failures,
		nextRetryAt: time.Now().Add(backoff),
	})
	// Shared per-person backoff stops a slow/wedged Mac from firing a parallel 10+ project
	// timeout wave on every Team poll (#6375).
	logOnChange(crewMacTabsBackoffLogKey(key),
		"[CREW_MAC_TABS] event=backoff person=%s project=%s scope=person failures=%d backoff=%s reason=%s",
		sanitizeUserIDForPath(person), project, failures, backoff, reason)
}

func clearCrewMacTabsBackoff(person, project string) {
	key := crewMacTabsBackoffKey(person)
	prev, had := crewMacTabsFailures.LoadAndDelete(key)
	logOnChangeLast.Delete(crewMacTabsBackoffLogKey(key))
	if had {
		log.Printf("[CREW_MAC_TABS] event=recovered person=%s project=%s scope=person after_failures=%d",
			sanitizeUserIDForPath(person), project, prev.(crewMacTabsFailure).failures)
	}
}

// refreshPersonMacTabs reads a Mac's agent list again in the background, bounded per person
// (at most crewMacTabsMaxInFlightPerPerson concurrent probes across all projects on that Mac);
// a failed read keeps the cached list and backs off the person's Mac across all projects.
func refreshPersonMacTabs(key, person, project, pair string, withDefault bool) {
	if crewMacTabsBackedOff(person, time.Now()) {
		return
	}
	slots := crewMacTabsPersonSlot(person)
	select {
	case slots <- struct{}{}:
	default:
		// Another project on this person's Mac already fills the concurrent probe slots;
		// serve stale cached tabs instead of launching a 10+ project parallel wave (#6375).
		return
	}
	if _, running := crewMacTabsRefreshing.LoadOrStore(key, true); running {
		<-slots
		return
	}
	go func() {
		defer func() {
			crewMacTabsRefreshing.Delete(key)
			<-slots
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if tabs, ok := readPersonMacTabsNow(ctx, person, project, pair, withDefault); ok {
			previous, _ := crewMacTeamTabsCache.Load(key)
			crewMacTeamTabsCache.Store(key, crewMacTeamTabsRead{at: time.Now(), tabs: tabs})
			// Tell the Team tab only when the list changed; a refresh that found the same agents is silent.
			if v, ok := previous.(crewMacTeamTabsRead); !ok || !reflect.DeepEqual(v.tabs, tabs) {
				publishCrewPanelChanged(project)
			}
		}
	}()
}

// buildCrewTeamTabPolicy builds the server-owned per-tab visibility policy for
// person's own tabs on project from the local Team record (zero SQLite touch).
func buildCrewTeamTabPolicy(project, person string) *crewTeamTabPolicy {
	t, err := readCrewTeamReadOnly(project)
	if err != nil {
		return nil
	}
	policy := &crewTeamTabPolicy{
		On:     t.On,
		Member: t.member(person),
	}
	if !policy.On || !policy.Member {
		return policy
	}
	inTeamSeen := map[string]bool{}
	for _, agent := range t.Agents {
		if agent.OwnerID != person || !agent.pairedWithWholeTeam() || agent.Tab == "" {
			continue
		}
		if !inTeamSeen[agent.Tab] {
			inTeamSeen[agent.Tab] = true
			policy.InTeamTabs = append(policy.InTeamTabs, agent.Tab)
		}
	}
	slices.Sort(policy.InTeamTabs)
	return policy
}

// readPersonMacTabsNow asks the Mac for its agents (and its default agent); ok is false when the Mac did not answer the list.
func readPersonMacTabsNow(ctx context.Context, person, project, pair string, withDefault bool) ([]crewMacTeamTab, bool) {
	result := callCrewMacPair(ctx, person, project, pair, crewChatCall{
		Operation:     "tabs",
		Query:         map[string][]string{"team_preview": {"1"}},
		TeamTabPolicy: buildCrewTeamTabPolicy(project, person),
	}, 10*time.Second)
	var rows []AgentProfileSideChat
	if result.Status != http.StatusOK || json.Unmarshal(result.Body, &rows) != nil {
		noteCrewMacTabsFailure(person, project, crewMacTabsFailureReason(result))
		return nil, false
	}
	clearCrewMacTabsBackoff(person, project)
	noteCrewRCLinks(person, project, result.Body)
	var usageRows []crewMacTabUsage
	_ = json.Unmarshal(result.Body, &usageRows)
	usage := crewMacTeamUsage{tokens: map[string][2]int64{}}
	tabs := []crewMacTeamTab{}
	present := map[string]bool{}
	for i, row := range rows {
		_, id, ok := strings.Cut(row.ConversationKey, codeChatSideMarker)
		if row.IsDefaultAgent {
			id, ok = macDefaultTab, true
		}
		if ok {
			present[id] = true
		}
		if i < len(usageRows) {
			if ok {
				usage.tokens[id] = [2]int64{usageRows[i].TokensDay, usageRows[i].TokensWeek}
			}
		}
		if ok && crewMacTabID(id) && row.ConversationID != "" {
			parentTab := ""
			if row.ForkedFrom != "" {
				if _, parentID, hasSide := strings.Cut(row.ForkedFrom, codeChatSideMarker); hasSide && crewMacTabID(parentID) {
					parentTab = parentID
				} else if !strings.Contains(row.ForkedFrom, codeChatSideMarker) {
					parentTab = macDefaultTab
				}
			}
			pinned := row.Pinned
			tabs = append(tabs, crewMacTeamTab{
				InitialInTeam:          row.TeamNewInTeam,
				crewTeamMessagePreview: row.SidebarMessagePreview,
				WorkContext:            workContextSanitize(row.WorkContext),
				WorkFiles:              sanitizeWorkFileSets(row.WorkFiles, time.Now()),
				Person:                 person,
				Tab:                    id,
				ConversationID:         row.ConversationID,
				Name:                   crewMacTabName(row.Name),
				Examples:               row.Examples,
				Purpose:                strings.TrimSpace(row.Purpose),
				Position:               row.Position,
				Pinned:                 &pinned,
				ForkedFrom:             parentTab,
				Worker:                 row.Worker && parentTab != "",
				MachineName:            crewMacTabName(row.MachineName),
			})
		}
	}
	crewMacTeamUsageCache.Store(project+"\x00"+person, usage)
	// The Mac's own complete answer is the truth about which of its agents still exist.
	pruneDeletedCrewMacAgents(project, person, present)
	if !withDefault {
		tabs = slices.DeleteFunc(tabs, func(tab crewMacTeamTab) bool { return tab.Tab == macDefaultTab })
	}

	saveCrewMacTabs(project, person, tabs)
	return tabs, true
}

var crewMacTabsSaveMu sync.Mutex

// crewMacTabsPath keeps, per Crew, the last agent list read from each person's Mac (survives a server restart).
func crewMacTabsPath(project string) (string, error) {
	waiting, err := crewMacWaitingPath(project)
	return strings.TrimSuffix(waiting, "-mac-waiting.json") + "-mac-tabs.json", err
}

func readSavedCrewMacTabs(project, person string) ([]crewMacTeamTab, bool) {
	p, err := crewMacTabsPath(project)
	if err != nil {
		return nil, false
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	saved := map[string][]crewMacTeamTab{}
	if json.Unmarshal(raw, &saved) != nil {
		return nil, false
	}
	tabs, ok := saved[person]
	return tabs, ok
}

func saveCrewMacTabs(project, person string, tabs []crewMacTeamTab) {
	p, err := crewMacTabsPath(project)
	if err != nil {
		return
	}
	// Strip ephemeral WorkFiles before comparing or writing so active-file churn
	// never touches disk (and *-mac-tabs.json never stores file paths).
	cleanTabs := slices.Clone(tabs)
	for i := range cleanTabs {
		cleanTabs[i].WorkFiles = nil
	}
	crewMacTabsSaveMu.Lock()
	defer crewMacTabsSaveMu.Unlock()
	saved := map[string][]crewMacTeamTab{}
	if raw, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(raw, &saved)
	}
	if old, ok := saved[person]; ok && reflect.DeepEqual(old, cleanTabs) {
		return
	}
	saved[person] = cleanTabs
	if err = fsutil.WriteJSONAtomic(p, saved, 0o600); err != nil {
		log.Printf("[CREW_TEAM] project=%s event=mac_tabs_not_saved reason=%q", project, err)
	}
}

// crewMacTabsFor are this person's Mac agents as the viewer may see them: all of their own,
// shared (non-Only-me) tabs, plus any Only-me tab that currently has an active Pair session
// admitting viewer (or any active Pair session when viewer == "" for relay routing lookup).
func crewMacTabsFor(ctx context.Context, person, project, viewer string) []crewMacTeamTab {
	tabs := personMacTabs(ctx, person, project)
	if viewer == person {
		return tabs
	}
	team, teamErr := readCrewTeamReadOnly(project)
	return filterCrewMacTabsForTeam(tabs, person, viewer, team, teamErr == nil)
}

func crewMacTabsForTeam(ctx context.Context, person string, team crewTeam, viewer string) []crewMacTeamTab {
	tabs, _ := readPersonMacTabsForTeam(ctx, person, team, false)
	if viewer == person {
		return tabs
	}
	return filterCrewMacTabsForTeam(markCrewMacOnlyMe(team, person, tabs), person, viewer, team, true)
}

// filterCrewMacTabsForTeam keeps the person's tabs the viewer may use: Pair with the whole Team or Share ("Let the Team
// ask it"), or a Pair that names the viewer. A Pair with chosen people is theirs alone, not every teammate's (#8444).
// A tab the Team has not saved yet follows its Only me mark. An empty viewer (relay routing) keeps any tab someone
// may use.
func filterCrewMacTabsForTeam(tabs []crewMacTeamTab, person, viewer string, team crewTeam, hasTeam bool) []crewMacTeamTab {
	now := crewPairNow()
	return slices.DeleteFunc(slices.Clone(tabs), func(tab crewMacTeamTab) bool {
		if !hasTeam {
			return tab.OnlyMe
		}
		if _, saved := team.registeredAgent(person, tab.Tab); !saved {
			return tab.OnlyMe
		}
		if team.agentAskable(person, tab.Tab) {
			return false
		}
		if viewer != "" {
			return !team.pairAllowsByOwnerTab(person, tab.Tab, viewer, now)
		}
		return !team.hasActivePairForOwnerTab(person, tab.Tab, now)
	})
}

// crewMacPeople are the people whose Mac holds agents of this Crew: its owner, and members on their Mac.
func crewMacPeople(project string) []string {
	people, _ := crewMacPeopleChecked(project)
	return people
}

// crewMacPeopleChecked is crewMacPeople with an error when the Team record or the people directory cannot be read
// now: a caller that would drop held messages for someone not listed must not act on a list that is only incomplete.
func crewMacPeopleChecked(project string) ([]string, error) {
	t, err := readCrewTeam(project)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	owner := ownerOfCrewProjectID(project)
	if err != nil || owner == "" || t.OwnerID != owner || !t.On {
		return nil, nil
	}
	people := []string{owner}
	for _, p := range t.People {
		if _, ok := t.memberMac(p.UserID); !ok {
			continue
		}
		active, err := crewTeamAccountActiveChecked(p.UserID)
		if err != nil {
			return nil, err
		}
		if active {
			people = append(people, p.UserID)
		}
	}
	return people, nil
}

// crewTeamAccountActiveChecked is crewTeamAccountActive that tells an unreadable directory from an inactive account.
func crewTeamAccountActiveChecked(user string) (bool, error) {
	directory, err := loadUserDirectory()
	if err != nil {
		return false, err
	}
	if directory == nil {
		return false, fmt.Errorf("the people directory is unavailable")
	}
	record := directory.byID(user)
	return record != nil && !record.Disabled && userAllowedProduct(&UserClaims{UserID: user}, crewProfileID), nil
}

// crewMacTeamConversation is whose Mac agent this conversation is, and which tab, if the Team may watch it.
func crewMacTeamConversation(ctx context.Context, project, conversation string) (string, string) {
	for _, person := range crewMacPeople(project) {
		for _, t := range crewMacTabsFor(ctx, person, project, "") {
			if t.ConversationID == conversation {
				return person, t.Tab
			}
		}
	}
	return "", ""
}

// crewMacTabRow is a Mac agent as a tab row for someone else in the Team: watch only, with its person.
func crewMacTabRow(project string, tab crewMacTeamTab) AgentProfileSideChat {
	id := tab.Tab
	if tab.Tab == macDefaultTab {
		id = "mac-main"
	}
	if tab.Person != ownerOfCrewProjectID(project) {
		id = "mac-" + sanitizeUserIDForPath(tab.Person) + "-" + id // one key per person's agent
	}
	return AgentProfileSideChat{ConversationKey: project + codeChatSideMarker + id, ConversationID: tab.ConversationID, SessionID: crewChatSessionID(project, tab.ConversationID),
		ChatLocation: "mac", MachineName: tab.MachineName, Name: tab.Name, Pinned: true, TabOwnerID: tab.Person, TabOwnerName: crewOwnerDisplayName(tab.Person)}
}

// crewMacTeamMember is the caller as a joined member (not the owner) of this Mac Crew's Team, with its owner.
func crewMacTeamMember(project, caller string) (string, bool) {
	if IsLocalMode() || !crewRelayTwin(project) {
		return "", false
	}
	t, err := readCrewTeam(project)
	owner := ownerOfCrewProjectID(project)
	if err != nil || owner == "" || t.OwnerID != owner || caller == owner || !t.member(caller) {
		return "", false
	}
	return owner, true
}

// crewTeamMacMemberTabs are the Mac agents of members on their Mac, for someone else in the Team (the owner's list
// adds them directly).
func crewTeamMacMemberTabs(ctx context.Context, project, viewer string) []AgentProfileSideChat {
	out := []AgentProfileSideChat{}
	owner := ownerOfCrewProjectID(project)
	for _, person := range crewMacPeople(project) {
		if person == owner || person == viewer {
			continue
		}
		for _, tab := range crewMacTabsFor(ctx, person, project, viewer) {
			out = append(out, crewMacTabRow(project, tab))
		}
	}
	return out
}

// crewMemberOwnMacTabRow is one of the calling Team member's own Mac agents on web/phone (owner, 30 Nov, #4947):
// writable via Remote Control and carrying their Mac's archived state, order, fork parent, purpose and last-active time.
func crewMemberOwnMacTabRow(project string, tab crewMacTeamTab) AgentProfileSideChat {
	row := crewMacTabRow(project, tab)
	row.CanWrite = true
	row.OnYourMac = true
	row.Purpose = tab.Purpose
	row.Examples = tab.Examples
	row.Position = tab.Position
	row.Pinned = tab.Pinned == nil || *tab.Pinned
	row.SidebarMessagePreview = tab.crewTeamMessagePreview
	if tab.ForkedFrom != "" {
		parent := crewMacTabRow(project, crewMacTeamTab{Person: tab.Person, Tab: tab.ForkedFrom})
		row.ForkedFrom = parent.ConversationKey
		row.Worker = tab.Worker
	}
	return row
}

func sortOwnMacTabs(tabs []crewMacTeamTab) []crewMacTeamTab {
	ordered := slices.Clone(tabs)
	slices.SortStableFunc(ordered, func(a, b crewMacTeamTab) int {
		if a.Tab == macDefaultTab && b.Tab != macDefaultTab {
			return -1
		}
		if b.Tab == macDefaultTab && a.Tab != macDefaultTab {
			return 1
		}
		if a.Position != b.Position {
			if a.Position < b.Position {
				return -1
			}
			return 1
		}
		return 0
	})
	return ordered
}

// routeCrewMemberMacTabs answers a member's tab list of a Mac Crew's online copy: their own tabs (on their Mac,
// writable over Remote Control with Mac archived state/order/forks), the owner's In team Mac agents, and the other
// members' agents, wherever they work.
func (api *StreamingAPI) routeCrewMemberMacTabs(w http.ResponseWriter, r *http.Request, project string) bool {
	caller := GetUserIDFromContext(r.Context())
	owner, ok := crewMacTeamMember(project, caller)
	if !ok {
		return false
	}
	userID, slot, ok := api.agentProfileConversationSlot(w, r, project)
	if !ok {
		return true
	}
	rows, err := api.sideChatsFor(r, userID, slot, project)
	if err != nil {
		writeAgentProfileError(w, http.StatusInternalServerError, err.Error())
		return true
	}
	onMac := crewTeamMemberOnMac(project, caller)
	out := slices.DeleteFunc(rows, func(row AgentProfileSideChat) bool {
		// The owner's agents live on the Mac; a member on their Mac has no server agents here. The same for another
		// member on their Mac: their agents are listed from that Mac below, not from old server rows.
		return row.TabOwnerID == owner || onMac && (row.TabOwnerID == caller || row.TabOwnerID == "") ||
			row.TabOwnerID != "" && row.TabOwnerID != caller && crewTeamMemberOnMac(project, row.TabOwnerID)
	})
	seen := map[string]bool{}
	for _, row := range out {
		seen[row.ConversationKey] = true
	}
	add := func(row AgentProfileSideChat) {
		if !seen[row.ConversationKey] {
			seen[row.ConversationKey] = true
			out = append(out, row)
		}
	}
	if onMac {
		for _, tab := range sortOwnMacTabs(personMacTabs(r.Context(), caller, project)) {
			add(crewMemberOwnMacTabRow(project, tab))
		}
	}
	for _, tab := range crewMacTabsFor(r.Context(), owner, project, caller) {
		add(crewMacTabRow(project, tab))
	}
	for _, row := range crewTeamMacMemberTabs(r.Context(), project, caller) {
		add(row)
	}
	for _, row := range api.onlineProjectTabs(r, project, caller, onMac) {
		add(row)
	}
	writeAgentProfileJSON(w, http.StatusOK, out)
	return true
}

// crewMacTeamWatchContext lets someone in the Team read (only read) the relay stream of another person's Mac agent the
// Team may watch: the read runs as that person, whose Mac holds the chat. Anything else, or any other conversation,
// keeps the caller's own context.
type crewMacTeamWatchKey struct{}
type crewMacTeamWatch struct {
	viewer                             *UserClaims
	project, conversation, person, tab string
	paired                             bool // true when an active Pair session admitted this read
}

// Retain the original viewer for the lifetime of a relay read. Switching the
// routing identity must not discard credential limits or current membership.
func crewMacTeamWatchAllowed(r *http.Request, project string) bool {
	watch, ok := r.Context().Value(crewMacTeamWatchKey{}).(crewMacTeamWatch)
	if !ok {
		return true
	}
	if watch.project != project || !crewChatWebsiteClaims(watch.viewer) || !crewTeamAccountActive(watch.viewer.UserID) {
		return false
	}
	t, err := readCrewTeam(project)
	if err != nil || ownerOfCrewProjectID(project) != t.OwnerID || !crewTeamAccountActive(t.OwnerID) || !t.On || !t.member(watch.viewer.UserID) {
		return false
	}
	person, tab := crewMacTeamConversation(r.Context(), project, watch.conversation)
	if person != watch.person || tab != watch.tab {
		return false
	}
	now := crewPairNow()
	if t.pairAllowsByOwnerTab(person, tab, watch.viewer.UserID, now) {
		return true
	}
	// Pair ended or expired, or no pair: keep the stream open only while the chat is Team.
	return t.agentInTeam(person, tab)
}

func (api *StreamingAPI) crewMacTeamWatchContext(r *http.Request, project, conversation string) (*http.Request, bool) {
	claims := GetUserFromContext(r.Context())
	if IsLocalMode() || !crewChatWebsiteClaims(claims) {
		return r, false
	}
	viewer := claims.UserID
	t, err := readCrewTeam(project)
	if err != nil || ownerOfCrewProjectID(project) != t.OwnerID || !crewTeamAccountActive(t.OwnerID) || !crewTeamAccountActive(viewer) || !t.On || !t.member(viewer) {
		return r, false
	}
	person, tab := crewMacTeamConversation(r.Context(), project, conversation)
	if person == "" || person == viewer {
		return r, false
	}
	paired := t.pairAllowsByOwnerTab(person, tab, viewer, crewPairNow())
	if !paired && !t.agentInTeam(person, tab) {
		return r, false
	}
	// The teammate view polls these reads; log a watch once per viewer, tab and read, and again when paired changes.
	read := strings.TrimPrefix(r.URL.Path, "/api/sessions/")
	logOnChangeEvery("member_watch|"+project+"|"+viewer+"|"+tab+"|"+read, logOnChangeSteady, "[CREW_TEAM] project=%s event=member_watch user=%s of=%s tab=%s paired=%t read=%s", project, logUsernameForUserID(viewer), logUsernameForUserID(person), tab, paired, read)
	ctx := context.WithValue(r.Context(), crewMacTeamWatchKey{}, crewMacTeamWatch{viewer: claims, project: project, conversation: conversation, person: person, tab: tab, paired: paired})
	return r.WithContext(context.WithValue(ctx, UserContextKey, &UserClaims{UserID: person, Username: person})), true
}

// crewMemberMacTarget reads a member's Mac agent from its row key (crewMacTabRow): whose Mac, and which tab.
func crewMemberMacTarget(project, key string) (string, string, bool) {
	id := strings.TrimPrefix(strings.TrimSpace(key), project+codeChatSideMarker)
	rest, ok := strings.CutPrefix(id, "mac-")
	if !ok {
		return "", "", false
	}
	owner := ownerOfCrewProjectID(project)
	for _, person := range crewMacPeople(project) {
		if person == owner {
			continue
		}
		if tab, ok := strings.CutPrefix(rest, sanitizeUserIDForPath(person)+"-"); ok && tab != "" {
			if tab == "mac-main" {
				tab = macDefaultTab
			}
			return person, tab, true
		}
	}
	return "", "", false
}

// crewMemberMacAgentFor is a member's Mac agent the caller may message: the caller is in the Team, not that member,
// and the agent is shared with the Team (agentAskable) or paired with the caller (#8197, #8426).
// own: the message comes from one of the member's own agents of this Crew (crewOwnAgentMessage); it reaches their own
// agent only while that agent is shared with the Team.
func crewMemberMacAgentFor(ctx context.Context, project, key, caller string, own bool) (string, crewMacTeamTab, bool) {
	person, tab, _, ok := crewMemberMacAgentForWithReason(ctx, project, key, caller, own)
	return person, tab, ok
}

func crewMemberMacAgentForWithReason(ctx context.Context, project, key, caller string, own bool) (string, crewMacTeamTab, string, bool) {
	person, tab, ok := crewMemberMacTarget(project, key)
	if !ok {
		return "", crewMacTeamTab{}, "invalid_target", false
	}
	if caller == person && !own {
		return person, crewMacTeamTab{Tab: tab}, "self_not_own", false
	}
	t, err := readCrewTeam(project)
	if err != nil {
		return person, crewMacTeamTab{Tab: tab}, "team_read_failed", false
	}
	if !crewTeamMemberCurrent(t, caller) {
		return person, crewMacTeamTab{Tab: tab}, "caller_not_member", false
	}
	if !t.agentAskable(person, tab) && (caller == person || !t.pairAllowsByOwnerTab(person, tab, caller, crewPairNow())) {
		return person, crewMacTeamTab{Tab: tab}, "not_shared", false
	}
	for _, mt := range crewMacTabsFor(ctx, person, project, caller) {
		if mt.Tab == tab {
			return person, mt, "", true
		}
	}
	return person, crewMacTeamTab{Tab: tab}, "tab_not_found", false
}

// crewMemberMacOffLine is what the sender is told when the member's Mac is off and their agent cannot answer from the
// server (no copy there yet, or no AI program the server can use for it): the message waits for the Mac.
const crewMemberMacOffLine = "Their Mac is off and their agent can't answer from the server yet. Your message is waiting for their Mac."

// deliverToMemberMacAgent hands an agent message to a Team member's agent on their Mac, like the owner's Mac agents:
// it runs there in the sender's own thread, the answer comes back to this inbox. With their Mac off an In team agent
// on their Mac receives the message there; otherwise the message waits
// for the Mac.
func (api *StreamingAPI) deliverToMemberMacAgent(ctx context.Context, c agentConversation, m agentMessage, source, dest agentMessageEndpoint) error {
	// The asker as the Team knows it: a joined online project's Builder turn asks as the project (#3664).
	asker := crewTeamAskerOf(source)
	person, agent, reason, ok := crewMemberMacAgentForWithReason(ctx, dest.ID, dest.ChatKey, asker, (source.ID == dest.ID || source.TeamPanel) && source.UserID != "" && crewOwnAgentMessage(agentMessageEndpoint{UserID: source.UserID, Mode: dest.Mode, Guest: dest.Guest}, source))
	if !ok {
		log.Printf("[CREW_TEAM] project=%s event=member_mac_message refused user=%s of=%s tab=%s agent=%s reason=%s", dest.ID, logUsernameForUserID(source.UserID), logUsernameForUserID(person), agent.Tab, dest.TeamAgentID, reason)
		return fmt.Errorf("This agent isn't shared with you.")
	}
	pair, _ := crewMacPairFor(person, dest.ID)
	sender := crewTeamAskerLabel(asker)
	// Member agents run on their admitted paired Mac.
	run := func(call crewChatCall, timeout time.Duration) crewChatResult {
		return callCrewMacPair(context.Background(), person, dest.ID, pair, call, timeout)
	}

	read := func(after, wait int) (map[string]any, int) {
		raw, _ := json.Marshal(map[string]any{"sender_id": asker, "after": after, "wait_seconds": wait, "submission": m.ID})
		result := run(crewChatCall{Operation: "agent_read", Tab: agent.Tab, Caller: sender, Args: raw}, time.Duration(wait+40)*time.Second)
		var out map[string]any
		_ = json.Unmarshal(result.Body, &out)
		return out, result.Status
	}
	_, senderAgent, _ := agentMessageSender(ctx, source, source.UserID)
	// The agent's person comes from the Team registry (crewMemberMacAgentFor), never from the message.
	member := dest
	member.UserID = person
	raw, _ := json.Marshal(withAgentRuleArgs(ctx, map[string]any{"sender_id": asker, "sender_agent": senderAgent, "ask_side_check": askThreadsEnabled() && m.Kind == "" && m.MessageType == "request", "sender_channel": "AgentBridge", "queued_request": m.QueuedRequest, "own_agent_message": crewOwnAgentMessage(member, source)}, dest.ID, person, crewMacTabRow(dest.ID, agent).ConversationKey))
	ask := crewChatCall{Operation: "agent_ask", Tab: agent.Tab, Message: m.Text, Caller: sender, SenderName: crewPersonShortName(asker), Args: raw, SubmissionID: m.ID}
	from := 1 - m.From
	_, status := read(0, 0)
	if status == http.StatusOK {
		status = run(ask, 60*time.Second).Status
	}
	log.Printf("[CREW_TEAM] project=%s event=member_mac_message of=%s tab=%s user=%s mac_status=%d", dest.ID, logUsernameForUserID(person), agent.Tab, logUsernameForUserID(source.UserID), status)
	if status == http.StatusServiceUnavailable {
		if err := holdForPersonMac(dest.ID, person, "mac_off", ask, c.ID, from); err != nil {
			if errors.Is(err, errCrewMacHeldFull) {
				return fmt.Errorf("Too many of your messages are already waiting for this Mac. Try again when it is back.")
			}
			return fmt.Errorf("Your message could not be saved. Please try again.")
		}
		go api.appendMacAgentNotice(c.ID, from, "in_progress", crewMemberMacOffLine)
		return nil
	}
	if status != http.StatusOK {
		return fmt.Errorf("the agent could not take this message; try again shortly")
	}
	api.startMacAgentAnswer(macAgentAwaiting{Inbox: c.ID, Submission: m.ID, From: from, Project: dest.ID, Tab: agent.Tab, Mac: person, Member: true, SenderID: asker, Caller: sender})
	return nil
}

// withServerCrewMacTabs adds, on a Crew that lives on the server, the agents of members who work on their Mac: the
// viewer's own (watch only here; their server tabs give way to them) and the others', never their Only me ones.
func withServerCrewMacTabs(ctx context.Context, project, viewer string, rows []AgentProfileSideChat) []AgentProfileSideChat {
	people := crewMacPeople(project)
	if len(people) < 2 { // the owner only: nobody works on their Mac
		return rows
	}
	onMac := people[1:]
	out := slices.DeleteFunc(rows, func(row AgentProfileSideChat) bool {
		// A member on their Mac has no server agents here.
		return slices.Contains(onMac, firstNonEmptyTrimmed(row.TabOwnerID, viewer))
	})
	for _, person := range onMac {
		tabs := crewMacTabsFor(ctx, person, project, viewer)
		if person == viewer {
			for _, tab := range sortOwnMacTabs(tabs) {
				out = append(out, crewMemberOwnMacTabRow(project, tab))
			}
			continue
		}
		for _, tab := range tabs {
			out = append(out, crewMacTabRow(project, tab))
		}
	}
	return out
}

// crewMacTabsFailureReason is the status and the Mac's or server's short error text for a failed agent-list read.
func crewMacTabsFailureReason(result crewChatResult) string {
	if result.Status == http.StatusOK {
		return "bad_reply"
	}
	var body struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(result.Body, &body)
	text := strings.Join(strings.Fields(body.Error), "_")
	if len(text) > 60 {
		text = text[:60]
	}
	if text == "" {
		return fmt.Sprintf("status_%d", result.Status)
	}
	return fmt.Sprintf("status_%d:%s", result.Status, text)
}
