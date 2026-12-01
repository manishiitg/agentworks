package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// Server-owned deeper Catch me up (#5143):
// - Default window is "since_last" (per-viewer, per-Team mark kept on the server);
//   "day" (Today) and "week" (This week) remain available.
// - Reads each Whole-chat teammate agent's turns in [since, until] via the existing
//   by-turn history reader (crewTeamReadChat): ask + final answer + time, no tool
//   output, capped per agent and in total, carrying owner_guidance.
// - Private agents contribute status, branch, PR, CI only; Only-me agents are excluded.
// - Server picks the writer (viewer's last chosen shared agent, else an idle one),
//   queues a non-steering request, tracks the reply, and stores the latest summary
//   per viewer and Team so closing the card loses nothing.

const (
	crewTeamCatchUpStateFile        = "catch-up-state.json"
	crewTeamCatchUpMaxTurnsPerAgent = 15
	crewTeamCatchUpMaxTurnsTotal    = 80
	crewTeamCatchUpAskedCap         = 300
	crewTeamCatchUpReplyCap         = 500
	// The prompt is queued to the writer as one agent message, which is capped at codeChatMessageMaxRune (20000);
	// a 28000 budget made big Teams fail with "message must contain 1 to 20000 characters" (#5199).
	crewTeamCatchUpMaxPromptRunes = codeChatMessageMaxRune - 1500
	crewTeamCatchUpReadParallel   = 6
	crewTeamCatchUpRunTimeout     = 5 * time.Minute
	crewTeamCatchUpPollWait       = 8 * time.Second
)

type crewTeamCatchUpBadge = apicontract.TeamCatchUpBadge

type crewTeamCatchUpReadAgent struct {
	AgentID     string `json:"agent_id"`
	AgentName   string `json:"agent_name"`
	OwnerID     string `json:"owner_id"`
	OwnerName   string `json:"owner_name"`
	You         bool   `json:"you,omitempty"`
	Mode        string `json:"mode"`             // "whole_chat" | "private_status" | "skipped"
	Source      string `json:"source,omitempty"` // "live" | "server_copy" | "status_only"
	Online      bool   `json:"online,omitempty"`
	TurnsRead   int    `json:"turns_read,omitempty"`
	TurnsTotal  int    `json:"turns_total,omitempty"`
	Capped      bool   `json:"capped,omitempty"`
	HasGuidance bool   `json:"has_guidance,omitempty"`
	SkipReason  string `json:"skip_reason,omitempty"`
	Branch      string `json:"branch,omitempty"`
	PRNumber    int    `json:"pr_number,omitempty"`
	PRState     string `json:"pr_state,omitempty"`
	PRURL       string `json:"pr_url,omitempty"`
	CIState     string `json:"ci_state,omitempty"`
	IssueRef    string `json:"issue_ref,omitempty"`
	IssueURL    string `json:"issue_url,omitempty"`
	Activity    string `json:"activity,omitempty"`
	WatchKey    string `json:"watch_key,omitempty"`
}

type crewTeamCatchUpRun struct {
	ID               string                     `json:"id"`
	Status           string                     `json:"status"` // "reading" | "writing" | "done" | "nothing_new" | "refused" | "failed" | "cancelled"
	Period           string                     `json:"period"` // "since_last" | "day" | "week"
	WindowLabel      string                     `json:"window_label"`
	SinceAt          string                     `json:"since_at,omitempty"`
	UntilAt          string                     `json:"until_at,omitempty"`
	Users            []string                   `json:"users,omitempty"`
	ScopeLabel       string                     `json:"scope_label"`
	StartedAt        string                     `json:"started_at"`
	CompletedAt      string                     `json:"completed_at,omitempty"`
	DurationMs       int64                      `json:"duration_ms,omitempty"`
	WriterID         string                     `json:"writer_id,omitempty"`
	WriterName       string                     `json:"writer_name,omitempty"`
	WriterAddress    string                     `json:"writer_address,omitempty"`
	WriterTab        string                     `json:"writer_tab,omitempty"`
	WriterReason     string                     `json:"writer_reason,omitempty"` // "explicit" | "last_chosen" | "idle" | "busy_fallback" | "offline_fallback"
	WriterBusy       bool                       `json:"writer_busy,omitempty"`
	WriterOnline     bool                       `json:"writer_online,omitempty"`
	InboxID          string                     `json:"inbox_id,omitempty"`
	MessageID        string                     `json:"message_id,omitempty"`
	ReadAgents       []crewTeamCatchUpReadAgent `json:"read_agents,omitempty"`
	TotalAgentsRead  int                        `json:"total_agents_read"`
	TotalTurnsRead   int                        `json:"total_turns_read"`
	DigestsRead      int                        `json:"digests_read,omitempty"`
	DigestDates      []string                   `json:"digest_dates,omitempty"`
	TurnsSinceDigest string                     `json:"turns_since_digest,omitempty"`
	QuietPeople      []string                   `json:"quiet_people,omitempty"`
	Summary          string                     `json:"summary,omitempty"`
	Error            string                     `json:"error,omitempty"`
	RefusalReason    string                     `json:"refusal_reason,omitempty"`
	Prompt           string                     `json:"prompt,omitempty"`
	MarkMoved        bool                       `json:"mark_moved,omitempty"`
}

type crewTeamCatchUpViewerState struct {
	LastCatchUpAt   string              `json:"last_catch_up_at,omitempty"`
	PreferredWriter string              `json:"preferred_writer,omitempty"`
	Run             *crewTeamCatchUpRun `json:"run,omitempty"`
	Ask             *crewTeamAskTeamRun `json:"ask,omitempty"`
}

type crewTeamCatchUpStore struct {
	Viewers map[string]*crewTeamCatchUpViewerState `json:"viewers"`
}

type crewTeamCatchUpRosterPerson struct {
	UserID string `json:"user_id"`
	Name   string `json:"name"`
	You    bool   `json:"you,omitempty"`
	Online bool   `json:"online,omitempty"`
}

type crewTeamCatchUpView struct {
	ProjectID        string                        `json:"project_id"`
	TeamName         string                        `json:"team_name"`
	GeneratedAt      string                        `json:"generated_at"`
	LastCatchUpAt    string                        `json:"last_catch_up_at,omitempty"`
	LastCatchUpLabel string                        `json:"last_catch_up_label,omitempty"`
	NewAgentsCount   int                           `json:"new_agents_count"`
	PreferredWriter  string                        `json:"preferred_writer,omitempty"`
	Roster           []crewTeamCatchUpRosterPerson `json:"roster"`
	OwnAgents        []crewTeamCatchUpOwnAgent     `json:"own_agents,omitempty"`
	Run              *crewTeamCatchUpRun           `json:"run,omitempty"`
	Ask              *crewTeamAskTeamRun           `json:"ask,omitempty"`
	Next             string                        `json:"next,omitempty"`
}

type crewTeamCatchUpRequest struct {
	Action  string   `json:"action,omitempty"` // "start" (default) | "cancel" | "mark_seen" | "set_writer" | "chat_catch_up"
	Period  string   `json:"period,omitempty"` // "since_last" (default) | "day" | "week"
	Users   []string `json:"users,omitempty"`
	Writer  string   `json:"writer,omitempty"`
	Refresh bool     `json:"refresh,omitempty"`
}

type crewTeamCatchUpCollectedAgent struct {
	Meta       crewTeamCatchUpReadAgent
	Guidance   string
	Turns      []crewTeamChatTurnView
	Work       *crewTeamWorkContext
	Overlaps   []crewTeamOverlap
	Doing      string
	Notice     string
	UntimedMsg string
}

type crewTeamCatchUpCollectedPerson struct {
	UserID    string
	Name      string
	You       bool
	Online    bool
	Agents    []crewTeamCatchUpCollectedAgent
	Decisions []crewTeamOverviewItem
	Quiet     bool
}

var (
	crewTeamCatchUpMuMap     sync.Map // project -> *sync.Mutex
	crewTeamCatchUpCache     sync.Map // project -> crewTeamCatchUpStore
	crewTeamCatchUpRunCancel sync.Map // project+"\x00"+viewer -> cancelEntry
	// Test seams (nil in production; nil falls back to real implementations to avoid init cycles).
	crewTeamCatchUpReadChatFn func(ctx context.Context, viewer, target string, args map[string]any) (map[string]any, error)
	crewTeamCatchUpMailFn     func(api *StreamingAPI, ctx context.Context, claims *UserClaims, args map[string]any) (map[string]any, error)
	crewTeamCatchUpDigestsFn  func(project string, since time.Time, maxDays int) []committedTeamDigestItem
)

func crewTeamCatchUpDigests(project string, since time.Time, maxDays int) []committedTeamDigestItem {
	if crewTeamCatchUpDigestsFn != nil {
		return crewTeamCatchUpDigestsFn(project, since, maxDays)
	}
	return committedTeamDigestsSince(project, since, maxDays)
}

func crewTeamCatchUpReadChat(ctx context.Context, viewer, target string, args map[string]any) (map[string]any, error) {
	if crewTeamCatchUpReadChatFn != nil {
		return crewTeamCatchUpReadChatFn(ctx, viewer, target, args)
	}
	return crewTeamReadChat(ctx, viewer, target, args)
}

func (api *StreamingAPI) crewTeamCatchUpMail(ctx context.Context, claims *UserClaims, args map[string]any) (map[string]any, error) {
	if crewTeamCatchUpMailFn != nil {
		return crewTeamCatchUpMailFn(api, ctx, claims, args)
	}
	return api.crewTeamCatchUpMailCall(ctx, claims, args)
}

type crewTeamCatchUpCancelEntry struct {
	runID  string
	cancel context.CancelFunc
}

func crewTeamCatchUpMutex(project string) *sync.Mutex {
	v, _ := crewTeamCatchUpMuMap.LoadOrStore(project, &sync.Mutex{})
	return v.(*sync.Mutex)
}

func cloneCrewTeamCatchUpViewer(v *crewTeamCatchUpViewerState) *crewTeamCatchUpViewerState {
	if v == nil {
		return &crewTeamCatchUpViewerState{}
	}
	cp := *v
	if v.Run != nil {
		run := *v.Run
		if len(v.Run.Users) > 0 {
			run.Users = append([]string(nil), v.Run.Users...)
		}
		if len(v.Run.ReadAgents) > 0 {
			run.ReadAgents = append([]crewTeamCatchUpReadAgent(nil), v.Run.ReadAgents...)
		}
		if len(v.Run.QuietPeople) > 0 {
			run.QuietPeople = append([]string(nil), v.Run.QuietPeople...)
		}
		if len(v.Run.DigestDates) > 0 {
			run.DigestDates = append([]string(nil), v.Run.DigestDates...)
		}
		cp.Run = &run
	}
	if v.Ask != nil {
		ask := *v.Ask
		if len(v.Ask.DigestDates) > 0 {
			ask.DigestDates = append([]string(nil), v.Ask.DigestDates...)
		}
		cp.Ask = &ask
	}
	return &cp
}

func readCrewTeamCatchUpStoreLocked(project string) crewTeamCatchUpStore {
	if cached, ok := crewTeamCatchUpCache.Load(project); ok {
		return cached.(crewTeamCatchUpStore)
	}
	store := crewTeamCatchUpStore{Viewers: map[string]*crewTeamCatchUpViewerState{}}
	dir, err := crewTeamDir(project)
	if err == nil {
		if raw, rerr := os.ReadFile(filepath.Join(dir, crewTeamCatchUpStateFile)); rerr == nil {
			var parsed crewTeamCatchUpStore
			if json.Unmarshal(raw, &parsed) == nil && parsed.Viewers != nil {
				store = parsed
			}
		}
	}
	crewTeamCatchUpCache.Store(project, store)
	return store
}

func writeCrewTeamCatchUpStoreLocked(project string, store crewTeamCatchUpStore) error {
	if store.Viewers == nil {
		store.Viewers = map[string]*crewTeamCatchUpViewerState{}
	}
	crewTeamCatchUpCache.Store(project, store)
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return fsutil.WriteJSONAtomic(filepath.Join(dir, crewTeamCatchUpStateFile), store, 0600)
}

func readCrewTeamCatchUpViewer(project, viewer string) *crewTeamCatchUpViewerState {
	mu := crewTeamCatchUpMutex(project)
	mu.Lock()
	defer mu.Unlock()
	store := readCrewTeamCatchUpStoreLocked(project)
	return cloneCrewTeamCatchUpViewer(store.Viewers[viewer])
}

func updateCrewTeamCatchUpViewer(project, viewer string, fn func(*crewTeamCatchUpViewerState) bool) (*crewTeamCatchUpViewerState, error) {
	mu := crewTeamCatchUpMutex(project)
	mu.Lock()
	defer mu.Unlock()
	store := readCrewTeamCatchUpStoreLocked(project)
	if store.Viewers == nil {
		store.Viewers = map[string]*crewTeamCatchUpViewerState{}
	}
	cur := cloneCrewTeamCatchUpViewer(store.Viewers[viewer])
	changed := fn(cur)
	if !changed {
		return cloneCrewTeamCatchUpViewer(cur), nil
	}
	store.Viewers[viewer] = cur
	if err := writeCrewTeamCatchUpStoreLocked(project, store); err != nil {
		return cloneCrewTeamCatchUpViewer(cur), err
	}
	return cloneCrewTeamCatchUpViewer(cur), nil
}

func crewTeamCatchUpClearCache(project string) {
	crewTeamCatchUpCache.Delete(project)
}

func crewOfflineHistoryModTime(project, agentID string) time.Time {
	dir, err := crewOfflineDirectory(project, agentID)
	if err != nil {
		return time.Time{}
	}
	info, err := os.Stat(filepath.Join(dir, "history.json"))
	if err != nil {
		return time.Time{}
	}
	return info.ModTime().UTC()
}

func crewTeamAgentActiveSince(project string, a crewTeamAgent, live crewTeamLiveAgent, readable bool, since time.Time) bool {
	if a.Activity == "running" || a.Activity == "waiting" || live.Activity == "running" || live.Activity == "waiting" {
		return true
	}
	if !a.lastWorkedAt.IsZero() && a.lastWorkedAt.After(since) {
		return true
	}
	if !a.waitingSince.IsZero() && a.waitingSince.After(since) {
		return true
	}
	for _, ts := range []string{live.LastMessageAt, a.lastMessage.LastMessageAt} {
		if ts == "" {
			continue
		}
		if parsed, err := time.Parse(time.RFC3339Nano, ts); err == nil && parsed.After(since) {
			return true
		}
		if parsed, err := time.Parse(time.RFC3339, ts); err == nil && parsed.After(since) {
			return true
		}
	}
	wc := live.WorkContext
	if wc == nil {
		wc = a.WorkContext
	}
	if wc != nil && wc.UpdatedAt != "" {
		if parsed, err := time.Parse(time.RFC3339, wc.UpdatedAt); err == nil && parsed.After(since) {
			return true
		}
	}
	if readable && a.ID != "" {
		if mod := crewOfflineHistoryModTime(project, a.ID); !mod.IsZero() && mod.After(since) {
			return true
		}
	}
	return false
}

// crewTeamCatchUpCountNewAgents counts admitted teammate agents (OwnerID != viewer)
// that worked since the viewer's last catch-up mark (or last 24h if never caught up).
func crewTeamCatchUpCountNewAgents(t crewTeam, people []crewTeamAgentsPerson, live crewTeamLiveView, reachRows []crewTeamReachableAgent, viewer string, mark time.Time) int {
	reachByID := map[string]crewTeamReachableAgent{}
	for _, r := range reachRows {
		if r.Kind == "agent" {
			reachByID[r.ID] = r
		}
	}
	liveByID := map[string]crewTeamLiveAgent{}
	for _, list := range [][]crewTeamLiveAgent{live.Agents, live.Idle} {
		for _, row := range list {
			liveByID[row.ID] = row
		}
	}
	count := 0
	for _, p := range people {
		if p.UserID == viewer {
			continue
		}
		for _, a := range p.Agents {
			rRow, admitted := reachByID[a.ID]
			if !admitted || !a.InTeam {
				continue
			}
			readable := rRow.ChatReadable || crewChatShareReadable(rRow.ChatShare)
			if crewTeamAgentActiveSince(t.ProjectID, a, liveByID[a.ID], readable, mark) {
				count++
			}
		}
	}
	return count
}

func crewTeamCatchUpEffectiveMark(state *crewTeamCatchUpViewerState, now time.Time) (time.Time, bool) {
	if state != nil && state.LastCatchUpAt != "" {
		if parsed, err := time.Parse(time.RFC3339, state.LastCatchUpAt); err == nil {
			return parsed, true
		}
	}
	return now.Add(-24 * time.Hour), false
}

// crewTeamCatchUpBadgeFor computes the lightweight Catch me up badge attached to Team tab reads.
func crewTeamCatchUpBadgeFor(t crewTeam, people []crewTeamAgentsPerson, live crewTeamLiveView, reachRows []crewTeamReachableAgent, viewer string) *crewTeamCatchUpBadge {
	if !t.On || !crewTeamReachOpen(t, viewer) {
		return nil
	}
	now := time.Now().UTC()
	st := readCrewTeamCatchUpViewer(t.ProjectID, viewer)
	mark, _ := crewTeamCatchUpEffectiveMark(st, now)
	newCount := crewTeamCatchUpCountNewAgents(t, people, live, reachRows, viewer, mark)
	badge := &crewTeamCatchUpBadge{
		NewAgents:     newCount,
		LastCatchUpAt: st.LastCatchUpAt,
	}
	if st.Run != nil {
		switch st.Run.Status {
		case "reading", "writing":
			badge.RunStatus = st.Run.Status
		case "done":
			if !st.Run.MarkMoved {
				badge.RunStatus = "done"
				badge.HasSummary = true
			}
		}
	}
	return badge
}

func formatCatchUpMarkLabel(ts string, now time.Time) string {
	if ts == "" {
		return ""
	}
	parsed, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return ""
	}
	pUTC := parsed.UTC()
	nUTC := now.UTC()
	hhmm := pUTC.Format("15:04") + " UTC"
	pYear, pMonth, pDay := pUTC.Date()
	nYear, nMonth, nDay := nUTC.Date()
	if pYear == nYear && pMonth == nMonth && pDay == nDay {
		return "today " + hhmm
	}
	yUTC := nUTC.AddDate(0, 0, -1)
	if pYear == yUTC.Year() && pMonth == yUTC.Month() && pDay == yUTC.Day() {
		return "yesterday " + hhmm
	}
	return pUTC.Format("2 Jan 15:04") + " UTC"
}

func crewTeamCatchUpNormalizePeriod(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "day", "today", "24h":
		return "day"
	case "week", "7d":
		return "week"
	default:
		return "since_last"
	}
}

func crewTeamCatchUpWindowFor(period string, state *crewTeamCatchUpViewerState, now time.Time) (since time.Time, label string) {
	switch period {
	case "day":
		return now.Add(-24 * time.Hour), "Today"
	case "week":
		return now.Add(-7 * 24 * time.Hour), "This week"
	default:
		mark, hasMark := crewTeamCatchUpEffectiveMark(state, now)
		if hasMark {
			return mark, "Since " + formatCatchUpMarkLabel(state.LastCatchUpAt, now)
		}
		return mark, "Since last catch-up · last 24h"
	}
}

func crewTeamCatchUpOwnAgentsOf(t crewTeam, people []crewTeamAgentsPerson, viewer string) []crewTeamCatchUpOwnAgent {
	out := []crewTeamCatchUpOwnAgent{}
	for _, p := range people {
		if p.UserID != viewer {
			continue
		}
		for _, a := range p.Agents {
			if a.Address == "" || !a.InTeam {
				continue
			}
			online := a.Place == "server" || p.MacOn || (p.Owner && IsLocalMode())
			busy := a.Activity == "running" || a.Activity == "waiting"
			out = append(out, crewTeamCatchUpOwnAgent{
				ID:           a.ID,
				Name:         a.Name,
				Address:      a.Address,
				Tab:          a.Tab,
				Busy:         busy,
				Online:       online,
				lastWorkedAt: a.lastWorkedAt,
			})
		}
	}
	return out
}

func crewTeamCatchUpRosterOf(t crewTeam, people []crewTeamAgentsPerson, live crewTeamLiveView, viewer string) []crewTeamCatchUpRosterPerson {
	labels := crewTeamPersonLabels(t)
	for _, p := range people {
		if p.UserID != "" && strings.TrimSpace(p.Name) != "" && labels[p.UserID] == "" {
			labels[p.UserID] = strings.TrimSpace(p.Name)
		}
	}
	presence := map[string]bool{}
	for _, p := range live.People {
		presence[p.UserID] = p.Online
	}
	seen := map[string]bool{}
	roster := []crewTeamCatchUpRosterPerson{}
	add := func(uid string) {
		if uid == "" || seen[uid] {
			return
		}
		seen[uid] = true
		roster = append(roster, crewTeamCatchUpRosterPerson{
			UserID: uid,
			Name:   firstNonEmptyTrimmed(labels[uid], shareOwnerLabel(uid)),
			You:    uid == viewer,
			Online: presence[uid],
		})
	}
	add(t.OwnerID)
	for _, p := range t.People {
		if !p.Invited {
			add(p.UserID)
		}
	}
	sort.Slice(roster, func(i, j int) bool {
		if roster[i].You != roster[j].You {
			return !roster[i].You
		}
		return roster[i].Name < roster[j].Name
	})
	return roster
}

// crewTeamCatchUpPickWriter implements Requirement #3:
// 1. Explicit writer chosen in request (must be an admitted own shared agent).
// 2. Viewer's last chosen own shared agent (PreferredWriter).
// 3. First idle own shared agent (preferring online).
// 4. Busy/offline fallback if all own agents are busy or offline.
func crewTeamCatchUpPickWriter(own []crewTeamCatchUpOwnAgent, explicit, preferred string) (*crewTeamCatchUpOwnAgent, string) {
	if len(own) == 0 {
		return nil, "no_own_agent"
	}
	match := func(want string) *crewTeamCatchUpOwnAgent {
		want = strings.TrimSpace(want)
		if want == "" {
			return nil
		}
		for i := range own {
			if strings.EqualFold(own[i].Address, want) || strings.EqualFold(own[i].ID, want) || strings.EqualFold(own[i].Name, want) {
				cp := own[i]
				return &cp
			}
		}
		return nil
	}
	if explicit != "" {
		if picked := match(explicit); picked != nil {
			return picked, "explicit"
		}
	}
	if preferred != "" {
		if picked := match(preferred); picked != nil {
			return picked, "last_chosen"
		}
	}
	// Among idle agents, the most recently used first: live 1 Dec, the first-listed idle agent was a Mac default chat
	// that had never been used and could not take the digest ("unavailable"), so the run wrote nothing.
	var idle *crewTeamCatchUpOwnAgent
	for _, wantOnline := range []bool{true, false} {
		for i := range own {
			if own[i].Busy || wantOnline && !own[i].Online {
				continue
			}
			if idle == nil || own[i].lastWorkedAt.After(idle.lastWorkedAt) {
				cp := own[i]
				idle = &cp
			}
		}
		if idle != nil {
			return idle, "idle"
		}
	}
	for i := range own {
		if own[i].Online {
			cp := own[i]
			return &cp, "busy_fallback"
		}
	}
	cp := own[0]
	return &cp, "offline_fallback"
}

func (api *StreamingAPI) buildCrewTeamCatchUpView(ctx context.Context, t crewTeam, people []crewTeamAgentsPerson, viewer string, ack bool) crewTeamCatchUpView {
	now := time.Now().UTC()
	reachRows := crewTeamReachableFrom(ctx, t, viewer, people)
	live := crewTeamLiveFrom(ctx, t, people, viewer, reachRows)
	state := readCrewTeamCatchUpViewer(t.ProjectID, viewer)

	// Opening/acknowledging a completed entire-team summary moves the viewer's mark to now.
	if ack && state.Run != nil && state.Run.Status == "done" && !state.Run.MarkMoved && len(state.Run.Users) == 0 {
		nextMark := firstNonEmptyTrimmed(state.Run.UntilAt, now.Format(time.RFC3339))
		if updated, err := updateCrewTeamCatchUpViewer(t.ProjectID, viewer, func(st *crewTeamCatchUpViewerState) bool {
			if st.Run == nil || st.Run.Status != "done" || st.Run.MarkMoved || len(st.Run.Users) > 0 {
				return false
			}
			st.LastCatchUpAt = nextMark
			st.Run.MarkMoved = true
			return true
		}); err == nil {
			state = updated
			log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=mark_moved mark=%s", t.ProjectID, viewer, state.Run.ID, nextMark)
		}
	}

	mark, _ := crewTeamCatchUpEffectiveMark(state, now)
	newCount := crewTeamCatchUpCountNewAgents(t, people, live, reachRows, viewer, mark)
	own := crewTeamCatchUpOwnAgentsOf(t, people, viewer)
	roster := crewTeamCatchUpRosterOf(t, people, live, viewer)
	runStatus := ""
	if state.Run != nil {
		runStatus = state.Run.Status
	}
	// What the card will show ("N agents worked" vs "Nothing new"), logged when it changes (#5208: a "Nothing new"
	// report could not be checked from the log).
	logOnChange("team_catch_up|view|"+t.ProjectID+"|"+viewer,
		"[TEAM_CATCH_UP] project=%s viewer=%s event=view mark=%s new_agents=%d own_agents=%d run_status=%s",
		t.ProjectID, viewer, mark.Format(time.RFC3339), newCount, len(own), firstNonEmptyTrimmed(runStatus, "-"))

	view := crewTeamCatchUpView{
		ProjectID:        t.ProjectID,
		TeamName:         firstNonEmptyTrimmed(t.Name, "Team"),
		GeneratedAt:      now.Format(time.RFC3339),
		LastCatchUpAt:    state.LastCatchUpAt,
		LastCatchUpLabel: formatCatchUpMarkLabel(state.LastCatchUpAt, now),
		NewAgentsCount:   newCount,
		PreferredWriter:  state.PreferredWriter,
		Roster:           roster,
		OwnAgents:        own,
		Run:              state.Run,
		Ask:              state.Ask,
	}
	return view
}

func crewTeamCatchUpSelectMemberIDs(t crewTeam, people []crewTeamAgentsPerson, viewer string, requested []string) ([]string, int) {
	labels := crewTeamPersonLabels(t)
	for _, p := range people {
		if p.UserID != "" && strings.TrimSpace(p.Name) != "" && labels[p.UserID] == "" {
			labels[p.UserID] = strings.TrimSpace(p.Name)
		}
	}
	allMembers := make([]string, 0, len(t.People)+1)
	teammates := make([]string, 0, len(t.People))
	seen := map[string]bool{}
	add := func(uid string) {
		if uid == "" || seen[uid] {
			return
		}
		seen[uid] = true
		allMembers = append(allMembers, uid)
		if uid != viewer {
			teammates = append(teammates, uid)
		}
	}
	add(t.OwnerID)
	for _, p := range t.People {
		if !p.Invited {
			add(p.UserID)
		}
	}
	if len(requested) == 0 {
		if len(teammates) > 0 {
			return teammates, len(teammates)
		}
		return allMembers, len(allMembers)
	}
	matched := []string{}
	seenSel := map[string]bool{}
	for _, req := range requested {
		reqLower := strings.ToLower(strings.TrimSpace(req))
		if reqLower == "" {
			continue
		}
		for _, uid := range allMembers {
			if seenSel[uid] {
				continue
			}
			name := strings.ToLower(firstNonEmptyTrimmed(labels[uid], shareOwnerLabel(uid)))
			if strings.EqualFold(uid, req) || name == reqLower || (len(reqLower) >= 2 && strings.HasPrefix(name, reqLower)) {
				seenSel[uid] = true
				matched = append(matched, uid)
			}
		}
	}
	return matched, len(teammates)
}

func crewTeamCatchUpScopeLabel(t crewTeam, people []crewTeamAgentsPerson, selectedIDs []string, explicit bool) string {
	if !explicit {
		return "entire team"
	}
	if len(selectedIDs) == 0 {
		return "no matching teammates"
	}
	labels := crewTeamPersonLabels(t)
	for _, p := range people {
		if p.UserID != "" && strings.TrimSpace(p.Name) != "" && labels[p.UserID] == "" {
			labels[p.UserID] = strings.TrimSpace(p.Name)
		}
	}
	if len(selectedIDs) == 1 {
		return firstNonEmptyTrimmed(labels[selectedIDs[0]], shareOwnerLabel(selectedIDs[0]))
	}
	names := make([]string, 0, min(len(selectedIDs), 3))
	for i := 0; i < len(selectedIDs) && i < 3; i++ {
		name := firstNonEmptyTrimmed(labels[selectedIDs[i]], shareOwnerLabel(selectedIDs[i]))
		if fields := strings.Fields(name); len(fields) > 0 {
			names = append(names, fields[0])
		}
	}
	out := strings.Join(names, ", ")
	if len(selectedIDs) > 3 {
		out += fmt.Sprintf(" +%d", len(selectedIDs)-3)
	}
	return fmt.Sprintf("%d people (%s)", len(selectedIDs), out)
}

func crewTeamCatchUpSameScope(run *crewTeamCatchUpRun, period string, requested []string) bool {
	if run == nil || run.Period != period || len(run.Users) != len(requested) {
		return false
	}
	if len(requested) == 0 {
		return true
	}
	a := append([]string(nil), run.Users...)
	b := append([]string(nil), requested...)
	sort.Strings(a)
	sort.Strings(b)
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}

func (api *StreamingAPI) crewTeamCatchUpCancelActive(ctx context.Context, claims *UserClaims, project string) {
	viewer := claims.UserID
	key := project + "\x00" + viewer
	if v, ok := crewTeamCatchUpRunCancel.LoadAndDelete(key); ok {
		v.(crewTeamCatchUpCancelEntry).cancel()
	}
	var inboxID, messageID, runID, writerName string
	var started time.Time
	_, _ = updateCrewTeamCatchUpViewer(project, viewer, func(st *crewTeamCatchUpViewerState) bool {
		if st.Run == nil || (st.Run.Status != "reading" && st.Run.Status != "writing") {
			return false
		}
		inboxID = st.Run.InboxID
		messageID = st.Run.MessageID
		runID = st.Run.ID
		writerName = st.Run.WriterName
		if parsed, err := time.Parse(time.RFC3339, st.Run.StartedAt); err == nil {
			started = parsed
		}
		now := time.Now().UTC()
		st.Run.Status = "cancelled"
		st.Run.CompletedAt = now.Format(time.RFC3339)
		if !started.IsZero() {
			st.Run.DurationMs = now.Sub(started).Milliseconds()
		}
		return true
	})
	if inboxID != "" && messageID != "" {
		viewerClaims := crewTeamCatchUpViewerClaims(claims)
		_, _ = api.crewTeamCatchUpMail(ctx, viewerClaims, map[string]any{
			"action":     "stop",
			"inbox_id":   inboxID,
			"message_id": messageID,
		})
	}
	if runID != "" {
		dur := int64(0)
		if !started.IsZero() {
			dur = time.Since(started).Milliseconds()
		}
		log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=cancelled writer=%q duration_ms=%d", project, viewer, runID, writerName, dur)
	}
}

func crewTeamCatchUpViewerClaims(claims *UserClaims) *UserClaims {
	if claims == nil {
		return nil
	}
	cp := *claims
	cp.AccessToken = nil
	return &cp
}

func (api *StreamingAPI) crewTeamCatchUpMailCall(ctx context.Context, claims *UserClaims, args map[string]any) (map[string]any, error) {
	if claims == nil {
		return nil, fmt.Errorf("sign in to run Catch me up")
	}
	reqCtx := context.WithValue(ctx, UserContextKey, claims)
	req := httptest.NewRequest(http.MethodPost, "/api/external/v1/call", nil).WithContext(reqCtx)
	rec := httptest.NewRecorder()
	api.externalAgentMessages(rec, req, args)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		if rec.Code >= 300 {
			return nil, fmt.Errorf("agent message failed (%d)", rec.Code)
		}
		return nil, err
	}
	if rec.Code >= 300 {
		if eObj, ok := out["error"].(map[string]any); ok {
			if msg := strings.TrimSpace(fmt.Sprint(eObj["message"])); msg != "" && msg != "<nil>" {
				return nil, fmt.Errorf("%s", msg)
			}
		}
		return nil, fmt.Errorf("agent message failed (%d)", rec.Code)
	}
	return out, nil
}

// startCrewTeamCatchUpRun kicks off the server-owned read -> pick writer -> queue -> track pipeline.
// Returns a channel that closes as soon as the read/queue phase finishes (or on fast nothing_new/refused).
func (api *StreamingAPI) startCrewTeamCatchUpRun(ctx context.Context, claims *UserClaims, t crewTeam, people []crewTeamAgentsPerson, req crewTeamCatchUpRequest) <-chan struct{} {
	viewer := claims.UserID
	now := time.Now().UTC()
	period := crewTeamCatchUpNormalizePeriod(req.Period)
	prevState := readCrewTeamCatchUpViewer(t.ProjectID, viewer)
	since, windowLabel := crewTeamCatchUpWindowFor(period, prevState, now)
	until := now

	selectedIDs, _ := crewTeamCatchUpSelectMemberIDs(t, people, viewer, req.Users)
	scopeLabel := crewTeamCatchUpScopeLabel(t, people, selectedIDs, len(req.Users) > 0)
	runID := "cu-" + uuid.NewString()[:8]

	// Cancel any prior active run for this viewer.
	api.crewTeamCatchUpCancelActive(ctx, claims, t.ProjectID)

	initialRun := &crewTeamCatchUpRun{
		ID:          runID,
		Status:      "reading",
		Period:      period,
		WindowLabel: windowLabel,
		SinceAt:     since.UTC().Format(time.RFC3339),
		UntilAt:     until.UTC().Format(time.RFC3339),
		Users:       append([]string(nil), req.Users...),
		ScopeLabel:  scopeLabel,
		StartedAt:   now.Format(time.RFC3339),
		ReadAgents:  []crewTeamCatchUpReadAgent{},
	}

	// Persist preferred writer immediately if viewer explicitly selected one.
	explicitWriter := strings.TrimSpace(req.Writer)
	ownAtStart := crewTeamCatchUpOwnAgentsOf(t, people, viewer)
	_, _ = updateCrewTeamCatchUpViewer(t.ProjectID, viewer, func(st *crewTeamCatchUpViewerState) bool {
		if explicitWriter != "" {
			if picked, _ := crewTeamCatchUpPickWriter(ownAtStart, explicitWriter, ""); picked != nil {
				st.PreferredWriter = picked.Address
			}
		}
		st.Run = initialRun
		return true
	})

	log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=start period=%s since=%s until=%s requested=%d selected=%d",
		t.ProjectID, viewer, runID, period, initialRun.SinceAt, initialRun.UntilAt, len(req.Users), len(selectedIDs))

	viewerClaims := crewTeamCatchUpViewerClaims(claims)
	runCtx, cancel := context.WithTimeout(context.WithValue(context.WithoutCancel(ctx), UserContextKey, viewerClaims), crewTeamCatchUpRunTimeout)
	cancelKey := t.ProjectID + "\x00" + viewer
	crewTeamCatchUpRunCancel.Store(cancelKey, crewTeamCatchUpCancelEntry{runID: runID, cancel: cancel})

	ready := make(chan struct{})
	closeReady := sync.OnceFunc(func() { close(ready) })

	go func() {
		defer closeReady()
		defer func() {
			if v, ok := crewTeamCatchUpRunCancel.Load(cancelKey); ok && v.(crewTeamCatchUpCancelEntry).runID == runID {
				crewTeamCatchUpRunCancel.Delete(cancelKey)
			}
			cancel()
		}()
		api.executeCrewTeamCatchUpRun(runCtx, viewerClaims, t, people, selectedIDs, period, since, until, windowLabel, scopeLabel, runID, explicitWriter, closeReady)
	}()

	return ready
}

func (api *StreamingAPI) executeCrewTeamCatchUpRun(
	ctx context.Context,
	claims *UserClaims,
	t crewTeam,
	people []crewTeamAgentsPerson,
	selectedIDs []string,
	period string,
	since, until time.Time,
	windowLabel, scopeLabel, runID, explicitWriter string,
	signalReady func(),
) {
	viewer := claims.UserID
	started := time.Now().UTC()

	saveRun := func(mutate func(*crewTeamCatchUpRun)) bool {
		stillMine := false
		_, _ = updateCrewTeamCatchUpViewer(t.ProjectID, viewer, func(st *crewTeamCatchUpViewerState) bool {
			if st.Run == nil || st.Run.ID != runID || st.Run.Status == "cancelled" {
				return false
			}
			stillMine = true
			mutate(st.Run)
			return true
		})
		return stillMine
	}

	overviewPeriod := "day"
	if period == "week" || until.Sub(since) > 36*time.Hour {
		overviewPeriod = "week"
	}
	reachRows := crewTeamReachableFrom(ctx, t, viewer, people)
	live := crewTeamLiveFrom(ctx, t, people, viewer, reachRows)
	overview := crewTeamOverviewOf(ctx, t, live, viewer, overviewPeriod, true)

	reachByID := map[string]crewTeamReachableAgent{}
	for _, r := range reachRows {
		if r.Kind == "agent" {
			reachByID[r.ID] = r
		}
	}
	liveByID := map[string]crewTeamLiveAgent{}
	for _, list := range [][]crewTeamLiveAgent{live.Agents, live.Idle} {
		for _, row := range list {
			liveByID[row.ID] = row
		}
	}
	presenceByOwner := map[string]bool{}
	for _, p := range live.People {
		presenceByOwner[p.UserID] = p.Online
	}
	peopleByID := map[string]crewTeamAgentsPerson{}
	for _, p := range people {
		peopleByID[p.UserID] = p
	}
	decisionsByOwner := map[string][]crewTeamOverviewItem{}
	for _, d := range overview.Decisions {
		if !d.At.IsZero() && d.At.Before(since) {
			continue
		}
		decisionsByOwner[d.UserID] = append(decisionsByOwner[d.UserID], d)
	}
	labels := crewTeamPersonLabels(t)
	for _, p := range people {
		if p.UserID != "" && strings.TrimSpace(p.Name) != "" && labels[p.UserID] == "" {
			labels[p.UserID] = strings.TrimSpace(p.Name)
		}
	}

	// Digest-first (#5143): read committed daily team digests in [since, until] first, then
	// read only NEW Whole-chat turns since the last digest (never Summaries-only or Private raw turns).
	digestCfg := readCrewTeamDigestConfig(t.ProjectID)
	rawDigests := crewTeamCatchUpDigests(t.ProjectID, since, 7)
	digests := make([]committedTeamDigestItem, 0, len(rawDigests))
	digestDates := make([]string, 0, len(rawDigests))
	for _, d := range rawDigests {
		if period == "since_last" {
			tsStr := d.ModifiedAt
			if tsStr == "" && digestCfg.LastRunDate == d.Date {
				tsStr = digestCfg.LastRunAt
			}
			if tsStr != "" {
				if parsed, perr := time.Parse(time.RFC3339, tsStr); perr == nil && !parsed.After(since) {
					continue
				}
			}
		}
		digests = append(digests, d)
		digestDates = append(digestDates, d.Date)
	}
	turnSince := since
	turnsSinceDigest := ""
	if len(digests) > 0 {
		candidateTS := digestCfg.LastRunAt
		if candidateTS == "" {
			candidateTS = digests[0].ModifiedAt
		}
		if candidateTS != "" {
			if parsed, perr := time.Parse(time.RFC3339, candidateTS); perr == nil && parsed.After(since) && parsed.Before(until) {
				turnSince = parsed
				turnsSinceDigest = parsed.UTC().Format(time.RFC3339)
			}
		}
		log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=digests_read digests=%d turn_since=%s",
			t.ProjectID, viewer, runID, len(digests), turnSince.UTC().Format(time.RFC3339))
		if !saveRun(func(r *crewTeamCatchUpRun) {
			r.DigestsRead = len(digests)
			r.DigestDates = append([]string(nil), digestDates...)
			r.TurnsSinceDigest = turnsSinceDigest
		}) {
			return
		}
	}

	turnSinceRFC := turnSince.UTC().Format(time.RFC3339)
	untilRFC := until.UTC().Format(time.RFC3339)

	remainingTurns := crewTeamCatchUpMaxTurnsTotal
	totalAgentsRead := 0
	totalTurnsRead := 0
	agentsChecked := 0
	skippedOnlyMe := 0
	readMetas := []crewTeamCatchUpReadAgent{}
	collectedPeople := make([]crewTeamCatchUpCollectedPerson, 0, len(selectedIDs))
	quietNames := []string{}

	// targetOf decides once per agent whether it is skipped (Only me), whether its whole chat is readable and at which
	// address; the parallel prefetch and the in-order loop below share it so they never disagree.
	type catchUpTarget struct {
		rRow                crewTeamReachableAgent
		inReach, skip, read bool
		chatShare, address  string
	}
	targetOf := func(uid string, a crewTeamAgent) catchUpTarget {
		own := uid == viewer
		rRow, inReach := reachByID[a.ID]
		if (!own && (!a.InTeam || !inReach)) || (own && !a.InTeam) {
			return catchUpTarget{skip: true}
		}
		chatShare, address := rRow.ChatShare, rRow.Address
		if reg, ok := t.Agents[a.ID]; ok {
			if chatShare == "" {
				chatShare = reg.Rule.ChatShare
			}
			if address == "" {
				address = crewTeamAgentAddress(t.ProjectID, reg.ID)
			}
		}
		if address == "" {
			address = a.Address
		}
		readable := (inReach && (rRow.ChatReadable || crewChatShareReadable(chatShare))) || (own && crewChatShareReadable(chatShare))
		return catchUpTarget{rRow: rRow, inReach: inReach, read: readable, chatShare: chatShare, address: address}
	}

	// Each read goes to the owner's Mac and can take 20-35 s, so start them all at once (a few at a time) and consume
	// the results in order below: the run takes about as long as the slowest read, not the sum (#5199).
	type catchUpReadResult struct {
		res  map[string]any
		err  error
		done chan struct{}
	}
	readArgs := map[string]any{
		"since": turnSinceRFC,
		"until": untilRFC,
		"from":  -crewTeamTurnRangeMax,
		"limit": crewTeamTurnRangeMax,
	}
	prefetched := map[string]*catchUpReadResult{}
	readSlots := make(chan struct{}, crewTeamCatchUpReadParallel)
	for _, uid := range selectedIDs {
		for _, a := range peopleByID[uid].Agents {
			tg := targetOf(uid, a)
			if tg.skip || !tg.read {
				continue
			}
			r := &catchUpReadResult{done: make(chan struct{})}
			prefetched[a.ID] = r
			args := make(map[string]any, len(readArgs))
			for k, v := range readArgs {
				args[k] = v
			}
			go func(address string, r *catchUpReadResult) {
				defer close(r.done)
				select {
				case readSlots <- struct{}{}:
				case <-ctx.Done():
					r.err = ctx.Err()
					return
				}
				defer func() { <-readSlots }()
				r.res, r.err = crewTeamCatchUpReadChat(ctx, viewer, address, args)
			}(tg.address, r)
		}
	}
	log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=reads_started reads=%d parallel=%d",
		t.ProjectID, viewer, runID, len(prefetched), crewTeamCatchUpReadParallel)

	for _, uid := range selectedIDs {
		if ctx.Err() != nil {
			return
		}
		own := uid == viewer
		personName := firstNonEmptyTrimmed(labels[uid], shareOwnerLabel(uid))
		personEntry := crewTeamCatchUpCollectedPerson{
			UserID:    uid,
			Name:      personName,
			You:       own,
			Online:    presenceByOwner[uid],
			Decisions: decisionsByOwner[uid],
		}
		pData := peopleByID[uid]
		for _, a := range pData.Agents {
			if ctx.Err() != nil {
				return
			}
			// Only-me teammate agents are strictly excluded — never read, never returned.
			tg := targetOf(uid, a)
			if tg.skip {
				if !own {
					skippedOnlyMe++
				}
				continue
			}
			agentsChecked++
			liveRow := liveByID[a.ID]
			rRow, chatShare, readable := tg.rRow, tg.chatShare, tg.read
			online := liveRow.Online || rRow.Online || a.Place == "server" || pData.MacOn
			wc := liveRow.WorkContext
			if wc == nil {
				wc = a.WorkContext
			}
			activeInWindow := crewTeamAgentActiveSince(t.ProjectID, a, liveRow, readable, turnSince)

			baseMeta := crewTeamCatchUpReadAgent{
				AgentID:   a.ID,
				AgentName: a.Name,
				OwnerID:   uid,
				OwnerName: personName,
				You:       own,
				Online:    online,
				Activity:  firstNonEmptyTrimmed(liveRow.Activity, a.Activity),
				WatchKey:  firstNonEmptyTrimmed(liveRow.WatchKey, a.ChatKey),
			}
			if wc != nil {
				baseMeta.Branch = wc.Branch
				baseMeta.PRNumber = wc.PRNumber
				baseMeta.PRState = wc.PRState
				baseMeta.PRURL = wc.PRURL
				baseMeta.CIState = wc.CIState
				baseMeta.IssueRef = wc.IssueRef
				baseMeta.IssueURL = wc.IssueURL
			}

			// Private or Summaries-only agent: status, branch, PR, CI only — NEVER read raw chat history on teammate catch-up.
			if !readable {
				skipReason := "private_chat"
				if crewChatShareSummariesOnly(chatShare) {
					skipReason = "summaries_only"
				}
				if !activeInWindow && len(liveRow.Overlaps) == 0 {
					log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=agent_skipped agent=%s owner=%s reason=%s",
						t.ProjectID, viewer, runID, a.ID, uid, skipReason)
					continue
				}
				baseMeta.Mode = "private_status"
				baseMeta.Source = "status_only"
				baseMeta.SkipReason = skipReason
				log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=agent_skipped agent=%s owner=%s reason=%s mode=private_status",
					t.ProjectID, viewer, runID, a.ID, uid, skipReason)
				totalAgentsRead++
				readMetas = append(readMetas, baseMeta)
				personEntry.Agents = append(personEntry.Agents, crewTeamCatchUpCollectedAgent{
					Meta:     baseMeta,
					Work:     wc,
					Overlaps: liveRow.Overlaps,
					Doing:    liveRow.Doing,
				})
				if !saveRun(func(r *crewTeamCatchUpRun) {
					r.ReadAgents = append([]crewTeamCatchUpReadAgent(nil), readMetas...)
					r.TotalAgentsRead = totalAgentsRead
					r.TotalTurnsRead = totalTurnsRead
				}) {
					return
				}
				continue
			}

			// Whole-chat agent: its turns in [turnSince, until] were prefetched above through the by-turn reader.
			var res map[string]any
			var err error
			if r := prefetched[a.ID]; r != nil {
				select {
				case <-r.done:
				case <-ctx.Done():
					return
				}
				res, err = r.res, r.err
			} else {
				res, err = crewTeamCatchUpReadChat(ctx, viewer, tg.address, readArgs)
			}
			if err != nil {
				reason := catchUpReadErrorReason(err)
				log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=agent_skipped agent=%s owner=%s reason=%s",
					t.ProjectID, viewer, runID, a.ID, uid, reason)
				// Still surface live status/PR metadata if the agent worked in the window.
				if activeInWindow || len(liveRow.Overlaps) > 0 {
					baseMeta.Mode = "private_status"
					baseMeta.Source = "status_only"
					baseMeta.SkipReason = reason
					totalAgentsRead++
					readMetas = append(readMetas, baseMeta)
					personEntry.Agents = append(personEntry.Agents, crewTeamCatchUpCollectedAgent{
						Meta:     baseMeta,
						Work:     wc,
						Overlaps: liveRow.Overlaps,
						Doing:    liveRow.Doing,
					})
					if !saveRun(func(r *crewTeamCatchUpRun) {
						r.ReadAgents = append([]crewTeamCatchUpReadAgent(nil), readMetas...)
						r.TotalAgentsRead = totalAgentsRead
						r.TotalTurnsRead = totalTurnsRead
					}) {
						return
					}
				}
				continue
			}

			allViews, _ := res["result"].([]crewTeamChatTurnView)
			guidance, _ := res["owner_guidance"].(string)
			notice, _ := res["notice"].(string)
			untimedMsg, _ := res["untimed"].(string)

			if len(allViews) == 0 && !activeInWindow && len(liveRow.Overlaps) == 0 {
				log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=agent_skipped agent=%s owner=%s reason=no_turns_in_window",
					t.ProjectID, viewer, runID, a.ID, uid)
				continue
			}

			// Cap per agent and across the whole catch-up (keep newest turns).
			kept := allViews
			capped := false
			limit := crewTeamCatchUpMaxTurnsPerAgent
			if remainingTurns < limit {
				limit = remainingTurns
			}
			if limit < 0 {
				limit = 0
			}
			if len(kept) > limit {
				kept = kept[len(kept)-limit:]
				capped = true
			}
			remainingTurns -= len(kept)

			source := "live"
			if !online {
				source = "server_copy"
			}
			baseMeta.Mode = "whole_chat"
			baseMeta.Source = source
			baseMeta.TurnsRead = len(kept)
			baseMeta.TurnsTotal = len(allViews)
			baseMeta.Capped = capped
			baseMeta.HasGuidance = strings.TrimSpace(guidance) != ""

			totalAgentsRead++
			totalTurnsRead += len(kept)
			readMetas = append(readMetas, baseMeta)
			personEntry.Agents = append(personEntry.Agents, crewTeamCatchUpCollectedAgent{
				Meta:       baseMeta,
				Guidance:   strings.TrimSpace(guidance),
				Turns:      kept,
				Work:       wc,
				Overlaps:   liveRow.Overlaps,
				Doing:      liveRow.Doing,
				Notice:     notice,
				UntimedMsg: untimedMsg,
			})

			log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=agent_read agent=%s owner=%s mode=whole_chat source=%s turns=%d total_turns=%d capped=%t guidance=%t",
				t.ProjectID, viewer, runID, a.ID, uid, source, len(kept), len(allViews), capped, baseMeta.HasGuidance)

			if !saveRun(func(r *crewTeamCatchUpRun) {
				r.ReadAgents = append([]crewTeamCatchUpReadAgent(nil), readMetas...)
				r.TotalAgentsRead = totalAgentsRead
				r.TotalTurnsRead = totalTurnsRead
			}) {
				return
			}
		}

		if len(personEntry.Agents) == 0 && len(personEntry.Decisions) == 0 {
			personEntry.Quiet = true
			quietNames = append(quietNames, personName)
		}
		collectedPeople = append(collectedPeople, personEntry)
	}

	// Collect viewer-targeted Needs-you items and active overlaps involving viewer.
	needsYouLines := collectCatchUpNeedsYou(live, viewer)

	// Nothing new: spend ZERO agent turns!
	hasAnyDecisions := false
	for _, p := range collectedPeople {
		if len(p.Decisions) > 0 {
			hasAnyDecisions = true
			break
		}
	}
	if len(digests) == 0 && totalAgentsRead == 0 && !hasAnyDecisions && len(needsYouLines) == 0 {
		doneAt := time.Now().UTC()
		durMs := doneAt.Sub(started).Milliseconds()
		saveRun(func(r *crewTeamCatchUpRun) {
			r.Status = "nothing_new"
			r.QuietPeople = quietNames
			r.CompletedAt = doneAt.Format(time.RFC3339)
			r.DurationMs = durMs
		})
		log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=nothing_new agents_checked=%d skipped_only_me=%d duration_ms=%d",
			t.ProjectID, viewer, runID, agentsChecked, skippedOnlyMe, durMs)
		signalReady()
		return
	}

	prompt := buildDeepCatchUpPrompt(t, windowLabel, scopeLabel, since, turnSince, until, digests, needsYouLines, collectedPeople, quietNames)

	// Server picks the writer agent.
	ownAgents := crewTeamCatchUpOwnAgentsOf(t, people, viewer)
	curState := readCrewTeamCatchUpViewer(t.ProjectID, viewer)
	writer, writerReason := crewTeamCatchUpPickWriter(ownAgents, explicitWriter, curState.PreferredWriter)
	if writer == nil {
		doneAt := time.Now().UTC()
		durMs := doneAt.Sub(started).Milliseconds()
		saveRun(func(r *crewTeamCatchUpRun) {
			r.Status = "refused"
			r.RefusalReason = "no_own_agent"
			r.QuietPeople = quietNames
			r.Prompt = prompt
			r.CompletedAt = doneAt.Format(time.RFC3339)
			r.DurationMs = durMs
		})
		log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=refused reason=no_own_agent agents_read=%d turns_read=%d skipped_only_me=%d",
			t.ProjectID, viewer, runID, totalAgentsRead, totalTurnsRead, skippedOnlyMe)
		signalReady()
		return
	}

	log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=writer_picked writer=%s reason=%s busy=%t online=%t agents_read=%d turns_read=%d skipped_only_me=%d",
		t.ProjectID, viewer, runID, writer.ID, writerReason, writer.Busy, writer.Online, totalAgentsRead, totalTurnsRead, skippedOnlyMe)

	// Queue non-steering ask on the writer agent.
	queueArgs := map[string]any{
		"action":        "queue",
		"target":        writer.Address,
		"message":       prompt,
		"submission_id": uuid.NewString(),
		"title":         fmt.Sprintf("Catch me up · %s", windowLabel),
	}
	if !writer.Online {
		queueArgs["offline"] = "wait"
	}
	queued, err := api.crewTeamCatchUpMail(ctx, claims, queueArgs)
	if err != nil {
		doneAt := time.Now().UTC()
		durMs := doneAt.Sub(started).Milliseconds()
		saveRun(func(r *crewTeamCatchUpRun) {
			r.Status = "failed"
			r.WriterID = writer.ID
			r.WriterName = writer.Name
			r.WriterAddress = writer.Address
			r.WriterTab = writer.Tab
			r.WriterReason = writerReason
			r.WriterBusy = writer.Busy
			r.WriterOnline = writer.Online
			r.QuietPeople = quietNames
			r.Prompt = prompt
			r.Error = err.Error()
			r.CompletedAt = doneAt.Format(time.RFC3339)
			r.DurationMs = durMs
		})
		log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=failed writer=%s reason=queue_failed duration_ms=%d",
			t.ProjectID, viewer, runID, writer.ID, durMs)
		signalReady()
		return
	}

	inboxID, _ := queued["inbox_id"].(string)
	messageID, _ := queued["message_id"].(string)
	if inboxID == "" {
		doneAt := time.Now().UTC()
		durMs := doneAt.Sub(started).Milliseconds()
		saveRun(func(r *crewTeamCatchUpRun) {
			r.Status = "failed"
			r.WriterID = writer.ID
			r.WriterName = writer.Name
			r.WriterAddress = writer.Address
			r.QuietPeople = quietNames
			r.Prompt = prompt
			r.Error = "Your agent did not return a reply thread."
			r.CompletedAt = doneAt.Format(time.RFC3339)
			r.DurationMs = durMs
		})
		log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=failed writer=%s reason=missing_inbox duration_ms=%d",
			t.ProjectID, viewer, runID, writer.ID, durMs)
		signalReady()
		return
	}

	if !saveRun(func(r *crewTeamCatchUpRun) {
		r.Status = "writing"
		r.WriterID = writer.ID
		r.WriterName = writer.Name
		r.WriterAddress = writer.Address
		r.WriterTab = writer.Tab
		r.WriterReason = writerReason
		r.WriterBusy = writer.Busy
		r.WriterOnline = writer.Online
		r.InboxID = inboxID
		r.MessageID = messageID
		r.QuietPeople = quietNames
		r.Prompt = prompt
	}) {
		return
	}
	signalReady()

	// Track the writer's reply until done, cancelled, or timed out.
	cursor := 0
	for {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				doneAt := time.Now().UTC()
				durMs := doneAt.Sub(started).Milliseconds()
				saveRun(func(r *crewTeamCatchUpRun) {
					r.Status = "failed"
					r.Error = "Timed out waiting for your agent's reply."
					r.CompletedAt = doneAt.Format(time.RFC3339)
					r.DurationMs = durMs
				})
				log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=failed writer=%s reason=timeout duration_ms=%d",
					t.ProjectID, viewer, runID, writer.ID, durMs)
			}
			return
		}
		readRes, err := api.crewTeamCatchUpMail(ctx, claims, map[string]any{
			"action":       "read",
			"inbox_id":     inboxID,
			"after":        cursor,
			"limit":        20,
			"wait_seconds": int(crewTeamCatchUpPollWait.Seconds()),
		})
		if err != nil {
			if ctx.Err() != nil {
				continue
			}
			doneAt := time.Now().UTC()
			durMs := doneAt.Sub(started).Milliseconds()
			saveRun(func(r *crewTeamCatchUpRun) {
				r.Status = "failed"
				r.Error = "Could not read your agent's reply."
				r.CompletedAt = doneAt.Format(time.RFC3339)
				r.DurationMs = durMs
			})
			log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=failed writer=%s reason=read_reply_failed duration_ms=%d",
				t.ProjectID, viewer, runID, writer.ID, durMs)
			return
		}
		if next, ok := catchUpIntField(readRes["next_cursor"]); ok && next > cursor {
			cursor = next
		}
		replyText, notDelivered := extractCatchUpReply(readRes["messages"])
		if replyText == "" && notDelivered != "" {
			doneAt := time.Now().UTC()
			durMs := doneAt.Sub(started).Milliseconds()
			saveRun(func(r *crewTeamCatchUpRun) {
				r.Status = "failed"
				r.Error = notDelivered
				r.CompletedAt = doneAt.Format(time.RFC3339)
				r.DurationMs = durMs
			})
			log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=failed writer=%s reason=writer_not_delivered duration_ms=%d",
				t.ProjectID, viewer, runID, writer.ID, durMs)
			return
		}
		if replyText != "" {
			doneAt := time.Now().UTC()
			durMs := doneAt.Sub(started).Milliseconds()
			saveRun(func(r *crewTeamCatchUpRun) {
				r.Status = "done"
				r.Summary = replyText
				r.Prompt = ""
				r.CompletedAt = doneAt.Format(time.RFC3339)
				r.DurationMs = durMs
			})
			log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=done writer=%s duration_ms=%d summary_bytes=%d",
				t.ProjectID, viewer, runID, writer.ID, durMs, len(replyText))
			return
		}
	}
}

func catchUpReadErrorReason(err error) string {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "not on the server yet"):
		return "not_synced"
	case strings.Contains(msg, "private") || strings.Contains(msg, "hidden"):
		return "private_chat"
	case strings.Contains(msg, "not shared") || strings.Contains(msg, "unavailable"):
		return "not_reachable"
	default:
		return "read_failed"
	}
}

func catchUpIntField(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	}
	return 0, false
}

// extractCatchUpReply returns the writer's answer from read messages, and notDelivered when the server said the
// writer could not take the message (a blocked notice). Progress notices (in_progress: Mac off, still working) are
// neither: the run keeps waiting. Live 1 Dec: a "could not take your message" notice was saved as the digest's answer.
func extractCatchUpReply(raw any) (reply, notDelivered string) {
	var items []map[string]any
	switch list := raw.(type) {
	case []any:
		for _, item := range list {
			if m, ok := item.(map[string]any); ok {
				items = append(items, m)
			}
		}
	case []map[string]any:
		items = list
	}
	var parts []string
	for _, m := range items {
		text, _ := m["message"].(string)
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		switch status, _ := m["reply_status"].(string); status {
		case "in_progress":
		case "blocked":
			notDelivered = text
		default:
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n"), notDelivered
}

func collectCatchUpNeedsYou(live crewTeamLiveView, viewer string) []string {
	var lines []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		lines = append(lines, s)
	}
	for _, n := range live.Needs {
		if n == nil || !n.ForMe {
			continue
		}
		who := firstNonEmptyTrimmed(n.Person, n.Agent, "Teammate")
		line := fmt.Sprintf("%s (%s): %s", who, firstNonEmptyTrimmed(n.Agent, "agent"), firstNonEmptyTrimmed(n.Line, n.Message))
		if n.Link != "" {
			line += fmt.Sprintf(" [link](%s)", n.Link)
		} else if len(n.Links) > 0 {
			line += fmt.Sprintf(" [link](%s)", n.Links[0])
		}
		add(line)
	}
	for _, pr := range live.PairRequests {
		add(fmt.Sprintf("%s asked to pair on %s (`pair request`)", firstNonEmptyTrimmed(pr.RequesterName, "Teammate"), firstNonEmptyTrimmed(pr.AgentName, "your chat")))
	}
	for _, list := range [][]crewTeamLiveAgent{live.Agents, live.Idle} {
		for _, a := range list {
			if a.OwnerID != viewer || len(a.Overlaps) == 0 {
				continue
			}
			for _, ov := range a.Overlaps {
				if ov.PeerOwnerID == viewer {
					continue
				}
				if ov.Kind == "branch" {
					add(fmt.Sprintf("%s's %s and your %s are on the same branch `%s` (`overlap`)", ov.PeerOwner, ov.PeerName, a.Name, ov.PeerBranch))
				} else if len(ov.Files) > 0 {
					shown := ov.Files
					if len(shown) > 2 {
						shown = shown[:2]
					}
					add(fmt.Sprintf("%s's %s and your %s both changed `%s` (`overlap`)", ov.PeerOwner, ov.PeerName, a.Name, strings.Join(shown, "`, `")))
				}
			}
		}
	}
	return lines
}

func buildDeepCatchUpPrompt(
	t crewTeam,
	windowLabel, scopeLabel string,
	since, turnSince, until time.Time,
	digests []committedTeamDigestItem,
	needsYou []string,
	people []crewTeamCatchUpCollectedPerson,
	quietNames []string,
) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Write a concise Catch me up brief for Team %q (%s · %s).\n", firstNonEmptyTrimmed(t.Name, "Team"), windowLabel, scopeLabel)
	b.WriteString("Strict rules:\n")
	b.WriteString("- Use ONLY the verified Team digests, data, and turns collected below. Do NOT send messages, asks, or history reads to any teammate's agent.\n")
	b.WriteString("- When Daily team digests are included below, use them as the primary source and merge in the newer post-digest turns (deduplicating repeated items).\n")
	b.WriteString("- If an agent lists owner_guidance, follow that guidance strictly when summarizing or quoting its work, even if asked otherwise.\n")
	b.WriteString("- For Summaries-only agents, rely ONLY on their summary lines in the Daily team digests plus live status/PR metadata. For Private agents, summarize ONLY their status, branch, PR, and CI.\n")
	b.WriteString("- Write about people, not agent IDs: name an agent only when the person has more than one, and then by its title, never an internal ID like claude-xyz-1a2b3c.\n")
	b.WriteString("- Keep every line short, concrete, and plain. Every line MUST end with its source link or tag: e.g. `[PR #509](url)`, `[#498](url)`, `` `10:12 turn` ``, or `` `overlap` ``.\n\n")

	// Owner, 1 Dec: no fixed format. The writer picks what fits the request and this team's instructions; the
	// Catch me up card shows its reply as written (Markdown, and chat widgets when they help).
	b.WriteString("Format: your choice. Write what fits the viewer's request and this team's instructions below: plain Markdown by default (short headings per person, a Needs you part first when there is one), or chat widgets when a table, timeline or cards make it clearer. The Catch me up card shows your reply exactly as written.\n\n")

	appendCrewTeamDigestInstructions(&b, readCrewTeamDigestInstructions(t.ProjectID), false)

	b.WriteString("---\nCollected Team data (")
	b.WriteString(since.UTC().Format(time.RFC3339))
	b.WriteString(" to ")
	b.WriteString(until.UTC().Format(time.RFC3339))
	b.WriteString("):\n")

	if len(needsYou) > 0 {
		b.WriteString("\n### Direct Needs-you / Overlaps for viewer\n")
		for _, line := range needsYou {
			fmt.Fprintf(&b, "- %s\n", line)
		}
	}

	if len(digests) > 0 {
		b.WriteString("\n### Daily team digests (already summarized — use these first)\n")
		digestBudget := 12000
		for _, d := range digests {
			if digestBudget <= 200 {
				break
			}
			chunk := fmt.Sprintf("\n#### Digest %s (%s)\n%s\n", d.Date, d.Path, strings.TrimSpace(d.Content))
			if len([]rune(chunk)) > digestBudget {
				chunk = crewTeamClip(chunk, digestBudget) + "\n[digest truncated]\n"
			}
			b.WriteString(chunk)
			digestBudget -= len([]rune(chunk))
		}
		if turnSince.After(since) {
			fmt.Fprintf(&b, "\n### New Whole-chat turns and live status since %s\n", turnSince.UTC().Format(time.RFC3339))
		}
	}

	budget := crewTeamCatchUpMaxPromptRunes - utf8.RuneCountInString(b.String())
	for _, p := range people {
		if p.Quiet {
			continue
		}
		var pb strings.Builder
		status := "Mac off / offline"
		if p.Online {
			status = "online"
		}
		fmt.Fprintf(&pb, "\n### Person: %s (%s)\n", p.Name, status)
		for _, ag := range p.Agents {
			modeTag := "Whole chat"
			if ag.Meta.Mode == "private_status" {
				modeTag = "Private · status and PRs only"
			} else if ag.Meta.Source == "server_copy" {
				modeTag = "Whole chat · server copy (Mac off)"
			}
			fmt.Fprintf(&pb, "\n#### Agent: %s [%s]\n", ag.Meta.AgentName, modeTag)
			if ag.Meta.Activity != "" || ag.Doing != "" {
				fmt.Fprintf(&pb, "- Status: %s", firstNonEmptyTrimmed(ag.Meta.Activity, "idle"))
				if ag.Doing != "" {
					fmt.Fprintf(&pb, " — %s", crewTeamClip(ag.Doing, 180))
				}
				pb.WriteString("\n")
			}
			if ag.Work != nil {
				var wc []string
				if ag.Work.Repo != "" {
					wc = append(wc, "repo "+ag.Work.Repo)
				}
				if ag.Work.Branch != "" {
					wc = append(wc, "branch `"+ag.Work.Branch+"`")
				}
				if ag.Work.IssueRef != "" {
					if ag.Work.IssueURL != "" {
						wc = append(wc, fmt.Sprintf("issue [%s](%s)", ag.Work.IssueRef, ag.Work.IssueURL))
					} else {
						wc = append(wc, "issue "+ag.Work.IssueRef)
					}
				}
				if ag.Work.PRNumber > 0 {
					pr := fmt.Sprintf("PR #%d", ag.Work.PRNumber)
					if ag.Work.PRURL != "" {
						pr = fmt.Sprintf("[PR #%d](%s)", ag.Work.PRNumber, ag.Work.PRURL)
					}
					if ag.Work.PRState != "" {
						pr += " (" + ag.Work.PRState
						if ag.Work.CIState != "" {
							pr += ", CI " + ag.Work.CIState
						}
						pr += ")"
					}
					if ag.Work.PRTitle != "" {
						pr += " " + crewTeamClip(ag.Work.PRTitle, 120)
					}
					wc = append(wc, pr)
				}
				if len(wc) > 0 {
					fmt.Fprintf(&pb, "- Work context: %s\n", strings.Join(wc, " | "))
				}
			}
			for _, ov := range ag.Overlaps {
				if ov.Kind == "branch" {
					fmt.Fprintf(&pb, "- Overlap: same branch `%s` with %s's %s\n", ov.PeerBranch, ov.PeerOwner, ov.PeerName)
				} else if len(ov.Files) > 0 {
					shown := ov.Files
					if len(shown) > 3 {
						shown = shown[:3]
					}
					fmt.Fprintf(&pb, "- Overlap: files `%s` with %s's %s\n", strings.Join(shown, "`, `"), ov.PeerOwner, ov.PeerName)
				}
			}
			if ag.Guidance != "" {
				fmt.Fprintf(&pb, "- owner_guidance (MUST follow): %s\n", crewTeamClip(ag.Guidance, 400))
			}
			if len(ag.Turns) > 0 {
				fmt.Fprintf(&pb, "- Turns read (%d of %d in window; ask + final answer only, no tool output):\n", len(ag.Turns), ag.Meta.TurnsTotal)
				for _, tv := range ag.Turns {
					hhmm := ""
					if tv.At != "" {
						if parsed, err := time.Parse(time.RFC3339, tv.At); err == nil {
							hhmm = parsed.UTC().Format("15:04")
						}
					}
					tag := fmt.Sprintf("turn #%d", tv.Turn)
					if hhmm != "" {
						tag = fmt.Sprintf("%s turn #%d", hhmm, tv.Turn)
					}
					asked := crewTeamClip(tv.Asked, crewTeamCatchUpAskedCap)
					reply := crewTeamClip(tv.Reply, crewTeamCatchUpReplyCap)
					fmt.Fprintf(&pb, "  * [%s, from=%s] Ask: %s", tag, tv.From, asked)
					if reply != "" {
						fmt.Fprintf(&pb, " -> Answer: %s", reply)
					}
					pb.WriteString("\n")
				}
			}
		}
		for _, d := range p.Decisions {
			fmt.Fprintf(&pb, "- Decision/finding: %s\n", crewTeamClip(d.Line, 200))
		}
		chunk := pb.String()
		if len([]rune(chunk)) > budget {
			if budget > 200 {
				b.WriteString(string([]rune(chunk)[:budget]))
				b.WriteString("\n[truncated to stay within catch-up budget]\n")
			}
			budget = 0
			break
		}
		b.WriteString(chunk)
		budget -= len([]rune(chunk))
	}

	if len(quietNames) > 0 {
		fmt.Fprintf(&b, "\nQuiet teammates (no shared work in this window): %s\n", strings.Join(quietNames, ", "))
	}
	out := b.String()
	if utf8.RuneCountInString(out) > codeChatMessageMaxRune {
		out = string([]rune(out)[:codeChatMessageMaxRune-100]) + "\n[truncated to fit one agent message]\n"
	}
	return out
}
