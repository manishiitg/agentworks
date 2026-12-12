package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// Daily team digest (#5143, #6033):
// One scheduled job per Team (default every day at 08:00) that reads
// ONLY new turns since its last run across Whole-chat and Summaries-only agents (skipping
// Private and Only-me), and writes:
//   - team/digests/<YYYY-MM-DD>.md (Highlights, per-person Done/In progress/Blocked; team/DIGEST.md may change it)
// When nothing is new, it writes nothing and spends zero turns.

const (
	crewTeamDigestStateFile        = "team-digest.json"
	crewTeamDigestScheduleName     = "Daily team digest"
	crewTeamDigestMaxTurnsPerAgent = 15
	crewTeamDigestMaxTurnsTotal    = 100
	// The prompt is queued to the runner as one agent message, capped at codeChatMessageMaxRune (20000);
	// a 32000 budget made every busy day fail with "message must contain 1 to 20000 characters".
	crewTeamDigestMaxPromptRunes       = codeChatMessageMaxRune - 1500
	crewTeamDigestInstructionsMaxBytes = 4096
	crewTeamDigestRunTimeout           = 6 * time.Minute
)

type crewTeamDigestConfig = apicontract.TeamDigestConfig
type crewTeamDigestPlacement = apicontract.TeamDigestPlacement
type crewTeamDigestAgentCounts = apicontract.TeamDigestCounts
type crewTeamDigestEntry = apicontract.TeamDigestEntry
type crewTeamDigestInstructionsView = apicontract.TeamDigestInstructionsFile
type crewTeamDigestBriefing = apicontract.TeamDigestBriefing

type crewTeamDigestView struct {
	ProjectID        string                         `json:"project_id"`
	TeamName         string                         `json:"team_name"`
	GeneratedAt      string                         `json:"generated_at"`
	Config           crewTeamDigestConfig           `json:"config"`
	Placement        crewTeamDigestPlacement        `json:"placement"`
	Counts           crewTeamDigestAgentCounts      `json:"counts"`
	SelectedDate     string                         `json:"selected_date,omitempty"`
	DigestPath       string                         `json:"digest_path,omitempty"`
	DigestContent    string                         `json:"digest_content,omitempty"`
	DigestBriefing   *crewTeamDigestBriefing        `json:"digest_briefing,omitempty"`
	AvailableDates   []crewTeamDigestEntry          `json:"available_dates"`
	Instructions     crewTeamDigestInstructionsView `json:"instructions"`
	OwnAgents        []crewTeamWriterAgent          `json:"own_agents,omitempty"`
	LastPrompt       string                         `json:"last_prompt,omitempty"`
	Next             string                         `json:"next,omitempty"`
	ScheduledSkipped bool                           `json:"scheduled_skipped,omitempty"`
	// ScheduledSkipReason is why a scheduled run was skipped (crewTeamScheduledDigestSkipReason), so a Mac turns its
	// local schedule off only when the schedule itself is stale, never for a run-now collision.
	ScheduledSkipReason string `json:"scheduled_skip_reason,omitempty"`
}

type crewTeamDigestCollectedAgent struct {
	AgentID       string
	AgentName     string
	OwnerID       string
	OwnerName     string
	SummariesOnly bool
	Online        bool
	Guidance      string
	Turns         []crewTeamChatTurnView
	TurnsTotal    int
	Capped        bool
	Work          *crewTeamWorkContext
	Overlaps      []crewTeamOverlap
	Doing         string
}

type crewTeamDigestCollectedPerson struct {
	UserID        string
	Name          string
	SummariesOnly bool
	Agents        []crewTeamDigestCollectedAgent
}

var (
	crewTeamDigestMuMap  sync.Map // project -> *sync.Mutex
	crewTeamDigestCancel sync.Map // project -> cancelEntry
	// Test seams (nil in production; fall back to real committed-store readers).
	crewTeamDigestSyncedChatFn   func(t crewTeam, a crewTeamRegisteredAgent) (crewTeamChatLines, error)
	crewTeamDigestInstructionsFn func(project string) (string, bool)
)

func clipDigestInstructionsUTF8(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

// readCrewTeamDigestInstructions reads optional team/DIGEST.md (#5183) bounded to 4 KB.
func readCrewTeamDigestInstructions(project string) crewTeamDigestInstructionsView {
	out := crewTeamDigestInstructionsView{
		Path:     crewTeamDigestInstructionsFile,
		MaxBytes: crewTeamDigestInstructionsMaxBytes,
	}
	var raw string
	var ok bool
	if crewTeamDigestInstructionsFn != nil {
		raw, ok = crewTeamDigestInstructionsFn(project)
	} else {
		raw, ok = committedTeamFile(project, crewTeamDigestInstructionsFile)
		if ok {
			out.Hash = committedTeamFileHash(project, crewTeamDigestInstructionsFile)
		}
	}
	if !ok {
		return out
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return out
	}
	out.Exists = true
	out.Bytes = len(trimmed)
	bounded, truncated := clipDigestInstructionsUTF8(trimmed, crewTeamDigestInstructionsMaxBytes)
	out.Content = bounded
	out.Truncated = truncated
	return out
}

func appendCrewTeamDigestInstructions(b *strings.Builder, inst crewTeamDigestInstructionsView, forDigest bool) {
	if !inst.Exists || strings.TrimSpace(inst.Content) == "" {
		return
	}
	b.WriteString("### This team's own digest instructions (`team/DIGEST.md`)\n")
	if forDigest {
		b.WriteString("Follow the team's preferences below for focus, layout/sections, what counts as a decision or knowledge entry, length, and tone.\n")
		b.WriteString("If anything below conflicts with the Strict rules above (only verified Team data, no Private or Only-me chats, follow owner_guidance, never quote Summaries-only chats, no secrets, and the 3 output files), the Strict rules ALWAYS win.\n\n")
	} else {
		b.WriteString("Match this team's focus, length, and tone preferences below. If anything below conflicts with the Strict rules above (only verified Team data, no Private/Only-me/Summaries-only raw chats, follow owner_guidance, no secrets), the Strict rules ALWAYS win.\n\n")
	}
	b.WriteString(strings.TrimSpace(inst.Content))
	if inst.Truncated {
		b.WriteString("\n\n[truncated at 4 KB — trim team/DIGEST.md to keep everything in the prompt]")
	}
	b.WriteString("\n\n")
}

func crewTeamDigestMutex(project string) *sync.Mutex {
	v, _ := crewTeamDigestMuMap.LoadOrStore(project, &sync.Mutex{})
	return v.(*sync.Mutex)
}

func crewTeamDigestSyncedChat(t crewTeam, a crewTeamRegisteredAgent, w crewTeamChatWindow) (crewTeamChatLines, error) {
	if crewTeamDigestSyncedChatFn != nil {
		return crewTeamDigestSyncedChatFn(t, a)
	}
	return crewTeamSyncedChatDigestWindow(t, a, w, crewTeamTurnRangeMax)
}

func parseHHMM(raw string) (int, int, error) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("invalid time")
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("invalid time")
	}
	return h, m, nil
}

func crewTeamDigestCron(cadence, hhmm string) string {
	h, m, err := parseHHMM(hhmm)
	if err != nil {
		h, m = 8, 0
	}
	dow := "*"
	switch cadence {
	case "weekdays":
		dow = "1-5"
	case "weekly":
		dow = "0"
	}
	return fmt.Sprintf("%d %d * * %s", m, h, dow)
}

func defaultCrewTeamDigestConfig() crewTeamDigestConfig {
	cfg := crewTeamDigestConfig{
		Enabled:  false,
		Cadence:  apicontract.TeamDigestCadenceDaily,
		Time:     "08:00",
		Timezone: "UTC",
	}
	cfg.CronExpression = crewTeamDigestCron(string(cfg.Cadence), cfg.Time)
	return cfg
}

func normalizeCrewTeamDigestConfig(in crewTeamDigestConfig) (crewTeamDigestConfig, error) {
	out := in
	out.Cadence = apicontract.TeamDigestCadence(strings.ToLower(strings.TrimSpace(string(out.Cadence))))
	if out.Cadence == "" {
		out.Cadence = apicontract.TeamDigestCadenceDaily
	}
	switch out.Cadence {
	case apicontract.TeamDigestCadenceDaily, apicontract.TeamDigestCadenceWeekdays, apicontract.TeamDigestCadenceWeekly:
	default:
		return crewTeamDigestConfig{}, fmt.Errorf("Choose a cadence: daily, weekdays, or weekly.")
	}
	out.Time = strings.TrimSpace(out.Time)
	if out.Time == "" {
		out.Time = "08:00"
	}
	if _, _, err := parseHHMM(out.Time); err != nil {
		return crewTeamDigestConfig{}, fmt.Errorf("Choose a time in HH:MM format (for example 08:00).")
	}
	out.Timezone = strings.TrimSpace(out.Timezone)
	if out.Timezone == "" {
		out.Timezone = "UTC"
	}
	if len(out.Timezone) > 80 || strings.ContainsAny(out.Timezone, "\r\n\x00") {
		return crewTeamDigestConfig{}, fmt.Errorf("Choose a valid timezone.")
	}
	out.CronExpression = crewTeamDigestCron(string(out.Cadence), out.Time)
	out.ScheduleJobID = strings.TrimSpace(out.ScheduleJobID)
	if len(out.ScheduleJobID) > 200 {
		out.ScheduleJobID = out.ScheduleJobID[:200]
	}
	return out, nil
}

func readCrewTeamDigestConfig(project string) crewTeamDigestConfig {
	mu := crewTeamDigestMutex(project)
	mu.Lock()
	defer mu.Unlock()
	return readCrewTeamDigestConfigLocked(project)
}

func readCrewTeamDigestConfigLocked(project string) crewTeamDigestConfig {
	cfg := defaultCrewTeamDigestConfig()
	dir, err := crewTeamDir(project)
	if err != nil {
		return cfg
	}
	raw, err := os.ReadFile(filepath.Join(dir, crewTeamDigestStateFile))
	if err != nil {
		return cfg
	}
	var saved crewTeamDigestConfig
	if json.Unmarshal(raw, &saved) != nil {
		return cfg
	}
	norm, err := normalizeCrewTeamDigestConfig(saved)
	if err != nil {
		return cfg
	}
	return norm
}

func updateCrewTeamDigestConfig(project string, fn func(*crewTeamDigestConfig)) (crewTeamDigestConfig, error) {
	mu := crewTeamDigestMutex(project)
	mu.Lock()
	defer mu.Unlock()
	cfg := readCrewTeamDigestConfigLocked(project)
	fn(&cfg)
	dir, err := crewTeamDir(project)
	if err != nil {
		return cfg, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return cfg, err
	}
	return cfg, fsutil.WriteJSONAtomic(filepath.Join(dir, crewTeamDigestStateFile), cfg, 0600)
}

func crewTeamDigestSchedulePrompt(teamName, teamProject string) string {
	return fmt.Sprintf(
		"Run the scheduled Daily team digest for Team %q: call `team_sync` with `action=\"digest\"`, `digest_op=\"run\"` and `project=\"%s\"`. "+
			"If nothing is new, do nothing. Otherwise write the updated `team/digests/<YYYY-MM-DD>.md` strictly from the returned prompt and post a concise 1-line summary.",
		firstNonEmptyTrimmed(teamName, "Team"), teamProject,
	)
}

func crewTeamDigestPlacementOf(t crewTeam, people []crewTeamAgentsPerson, cfg crewTeamDigestConfig) crewTeamDigestPlacement {
	// Detect linked online project if any.
	var onlineID, onlineName, runnerAddr, runnerName string
	for _, p := range people {
		if id, isProject := crewTeamMemberProjectID(p.UserID); isProject {
			onlineID = id
			onlineName = strings.TrimSpace(strings.TrimPrefix(p.Name, "Project: "))
			if onlineName == "" {
				onlineName = id
			}
			for _, a := range p.Agents {
				if a.Address != "" && a.InTeam {
					runnerAddr, runnerName = a.Address, a.Name
					break
				}
			}
			break
		}
	}
	if onlineID == "" && len(t.Projects) > 0 {
		onlineID = t.Projects[0].ProjectID
		onlineName = firstNonEmptyTrimmed(t.Projects[0].Name, t.Projects[0].ProjectID)
	}
	hasOnline := onlineID != ""

	if strings.EqualFold(strings.TrimSpace(cfg.ScheduleMode), "mac") {
		person := firstNonEmptyTrimmed(cfg.RunnerPerson, shareOwnerLabel(cfg.RunnerUserID))
		whereLine := "On this Mac (while Mac is on) · add an online project to run 24/7"
		paidBy := "Your AI account on this Mac"
		if cfg.Enabled && person != "" {
			whereLine = fmt.Sprintf("Scheduled on %s's Mac · runs while their Mac is on", person)
			paidBy = fmt.Sprintf("%s's AI account", person)
		}
		return crewTeamDigestPlacement{
			Where:             "owner_mac",
			HasOnlineProject:  hasOnline,
			OnlineProjectID:   onlineID,
			OnlineProjectName: onlineName,
			WhereLine:         whereLine,
			PaidBy:            paidBy,
			NoOnlineNote:      "Runs from that Mac while it is on and awake. Add an online project to run 24/7 while Macs are off.",
			RunnerPerson:      person,
			RunnerUserID:      cfg.RunnerUserID,
		}
	}
	if hasOnline {
		return crewTeamDigestPlacement{
			Where:             "online_project",
			HasOnlineProject:  true,
			OnlineProjectID:   onlineID,
			OnlineProjectName: onlineName,
			WhereLine:         fmt.Sprintf("On the online project %s · runs while Macs are off", onlineName),
			PaidBy:            "The online project's AI account",
			RunnerAddress:     runnerAddr,
			RunnerName:        runnerName,
		}
	}
	return crewTeamDigestPlacement{
		Where:            "owner_mac",
		HasOnlineProject: false,
		WhereLine:        "On this Mac (while Mac is on) · add an online project to run 24/7",
		PaidBy:           "Your AI account on this Mac",
		NoOnlineNote:     "Runs while your Mac is on and awake. Add an online project later to run 24/7 while Macs are off.",
	}
}

func crewTeamDigestCountsOf(t crewTeam) crewTeamDigestAgentCounts {
	var counts crewTeamDigestAgentCounts
	for _, a := range t.Agents {
		if !a.InTeam {
			continue
		}
		if _, isProject := crewTeamMemberProjectID(a.OwnerID); isProject {
			continue
		}
		switch {
		case crewChatShareReadable(a.Rule.ChatShare):
			counts.WholeChat++
		case crewChatShareSummariesOnly(a.Rule.ChatShare):
			counts.SummariesOnly++
		default:
			counts.Private++
		}
	}
	return counts
}

var crewTeamDigestDateRe = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})\.md$`)

// listCrewTeamDigestEntries returns committed team/digests/YYYY-MM-DD.md entries sorted newest first.
func listCrewTeamDigestEntries(project string) []crewTeamDigestEntry {
	state, err := readCrewTeamCurrentState(project)
	if err != nil {
		return []crewTeamDigestEntry{}
	}
	prefix := crewTeamDigestsDir + "/"
	entries := []crewTeamDigestEntry{}
	for rel, v := range state.Versions {
		if v.File == nil || !strings.HasPrefix(rel, prefix) {
			continue
		}
		base := strings.TrimPrefix(rel, prefix)
		m := crewTeamDigestDateRe.FindStringSubmatch(base)
		if len(m) != 2 {
			continue
		}
		entries = append(entries, crewTeamDigestEntry{
			Date:       m[1],
			Path:       rel,
			ModifiedAt: v.ModifiedAt,
			Bytes:      int(v.File.Size),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Date > entries[j].Date
	})
	return entries
}

type committedTeamDigestItem struct {
	Date       string
	Path       string
	ModifiedAt string
	Content    string
}

func committedTeamFileHash(project, rel string) string {
	state, err := readCrewTeamCurrentState(project)
	if err != nil {
		return ""
	}
	v, ok := state.Versions[rel]
	if !ok || v.File == nil {
		return ""
	}
	return v.File.Hash
}

// committedTeamDigestsSince returns committed digest contents on or after the date of `since` (newest first, capped).
func committedTeamDigestsSince(project string, since time.Time, maxDays int) []committedTeamDigestItem {
	if maxDays <= 0 {
		maxDays = 7
	}
	sinceDate := ""
	if !since.IsZero() {
		sinceDate = since.UTC().Format("2006-01-02")
	}
	entries := listCrewTeamDigestEntries(project)
	var out []committedTeamDigestItem
	for _, e := range entries {
		if len(out) >= maxDays {
			break
		}
		if sinceDate != "" && e.Date < sinceDate {
			continue
		}
		if content, ok := committedTeamFile(project, e.Path); ok && strings.TrimSpace(content) != "" {
			out = append(out, committedTeamDigestItem{
				Date:       e.Date,
				Path:       e.Path,
				ModifiedAt: e.ModifiedAt,
				Content:    content,
			})
		}
	}
	return out
}

func sanitizeDigestLinks(links []apicontract.TeamDigestLink) []apicontract.TeamDigestLink {
	if len(links) == 0 {
		return nil
	}
	out := make([]apicontract.TeamDigestLink, 0, len(links))
	for _, l := range links {
		label := strings.TrimSpace(l.Label)
		rawURL := strings.TrimSpace(l.URL)
		lower := strings.ToLower(rawURL)
		if label == "" || (!strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://")) {
			continue
		}
		out = append(out, apicontract.TeamDigestLink{Label: label, URL: rawURL})
	}
	return out
}

func normalizeDigestItemStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "done", "shipped", "fixed", "completed":
		return "done"
	case "in_progress", "in progress", "working", "pending", "waiting":
		return "in_progress"
	case "blocked":
		return "blocked"
	default:
		return "note"
	}
}

// parseCrewTeamDigestBriefingJSON decodes and sanitizes optional structured briefing JSON
// written alongside team/digests/YYYY-MM-DD.md (#5703). Returns nil if empty or invalid
// so callers cleanly fall back to rendering the Markdown file directly.
func parseCrewTeamDigestBriefingJSON(raw string) *crewTeamDigestBriefing {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var in crewTeamDigestBriefing
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return nil
	}
	out := &crewTeamDigestBriefing{}
	for _, hl := range in.Highlights {
		title := strings.TrimSpace(hl.Title)
		if title == "" {
			continue
		}
		out.Highlights = append(out.Highlights, apicontract.TeamDigestHighlightItem{
			Title:  title,
			Detail: strings.TrimSpace(hl.Detail),
			Agent:  strings.TrimSpace(hl.Agent),
			Links:  sanitizeDigestLinks(hl.Links),
		})
	}
	for _, p := range in.People {
		name := strings.TrimSpace(p.Name)
		if name == "" {
			continue
		}
		var items []apicontract.TeamDigestPersonItem
		for _, it := range p.Items {
			text := strings.TrimSpace(it.Text)
			if text == "" {
				continue
			}
			items = append(items, apicontract.TeamDigestPersonItem{
				Status: normalizeDigestItemStatus(it.Status),
				Text:   text,
				Agent:  strings.TrimSpace(it.Agent),
				Links:  sanitizeDigestLinks(it.Links),
			})
		}
		if len(items) > 0 {
			out.People = append(out.People, apicontract.TeamDigestPersonSection{
				Name:  name,
				Items: items,
			})
		}
	}
	if len(out.Highlights) == 0 && len(out.People) == 0 {
		return nil
	}
	return out
}

func (api *StreamingAPI) buildCrewTeamDigestView(ctx context.Context, t crewTeam, people []crewTeamAgentsPerson, viewer, wantDate string) crewTeamDigestView {
	cfg := readCrewTeamDigestConfig(t.ProjectID)
	placement := crewTeamDigestPlacementOf(t, people, cfg)
	counts := crewTeamDigestCountsOf(t)
	entries := listCrewTeamDigestEntries(t.ProjectID)

	selectedDate := strings.TrimSpace(wantDate)
	if selectedDate == "" && len(entries) > 0 {
		selectedDate = entries[0].Date
	}
	digestPath := ""
	digestContent := ""
	var digestBriefing *crewTeamDigestBriefing
	if selectedDate != "" && crewTeamDigestDateRe.MatchString(selectedDate+".md") {
		digestPath = crewTeamDigestsDir + "/" + selectedDate + ".md"
		if text, ok := committedTeamFile(t.ProjectID, digestPath); ok {
			digestContent = text
		}
		briefingPath := crewTeamDigestsDir + "/" + selectedDate + ".json"
		if rawBriefing, ok := committedTeamFile(t.ProjectID, briefingPath); ok {
			digestBriefing = parseCrewTeamDigestBriefingJSON(rawBriefing)
			if digestBriefing == nil && strings.TrimSpace(rawBriefing) != "" {
				log.Printf("[TEAM_DIGEST] project=%s date=%s event=briefing_json_invalid", t.ProjectID, selectedDate)
			}
		}
	}

	instructions := readCrewTeamDigestInstructions(t.ProjectID)
	own := crewTeamWriterAgentsOf(t, people, viewer)

	return crewTeamDigestView{
		ProjectID:      t.ProjectID,
		TeamName:       firstNonEmptyTrimmed(t.Name, "Team"),
		GeneratedAt:    time.Now().UTC().Format(time.RFC3339),
		Config:         cfg,
		Placement:      placement,
		Counts:         counts,
		SelectedDate:   selectedDate,
		DigestPath:     digestPath,
		DigestContent:  digestContent,
		DigestBriefing: digestBriefing,
		AvailableDates: entries,
		Instructions:   instructions,
		OwnAgents:      own,
	}
}

// GET /api/crew-teams/{project}/digest?date=YYYY-MM-DD
func (api *StreamingAPI) handleCrewTeamDigest(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !crewTeamClaims(claims, project, false) {
		logOnChangeEvery("team_digest_refused:"+project+"\x00\x00forbidden", logOnChangeSteady, "[TEAM_DIGEST] project=%s event=refused reason=forbidden", project)
		externalError(w, http.StatusForbidden, "team_forbidden", "Open this Team from your own AgentWorks account.")
		return
	}
	t, err := readCrewTeam(project)
	if err != nil || !crewTeamReachOpen(t, claims.UserID) {
		logOnChangeEvery("team_digest_refused:"+project+"\x00"+claims.UserID+"\x00not_member", logOnChangeSteady, "[TEAM_DIGEST] project=%s viewer=%s event=refused reason=not_member", project, claims.UserID)
		externalError(w, http.StatusNotFound, "team_not_found", "This Team isn't open to you.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	people := teamAgentsByPerson(r.Context(), t, claims.UserID)
	view := api.buildCrewTeamDigestView(r.Context(), t, people, claims.UserID, r.URL.Query().Get("date"))
	externalJSON(w, view)
}

// GET / PUT /api/crew-teams/{project}/digest/config
func (api *StreamingAPI) handleCrewTeamDigestConfig(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !crewTeamClaims(claims, project, r.Method == http.MethodPut) {
		logOnChangeEvery("team_digest_refused:"+project+"\x00\x00forbidden", logOnChangeSteady, "[TEAM_DIGEST] project=%s event=refused reason=forbidden", project)
		externalError(w, http.StatusForbidden, "team_forbidden", "Open this Team from your own AgentWorks account.")
		return
	}
	t, err := readCrewTeam(project)
	if err != nil || !crewTeamReachOpen(t, claims.UserID) {
		logOnChangeEvery("team_digest_refused:"+project+"\x00"+claims.UserID+"\x00not_member", logOnChangeSteady, "[TEAM_DIGEST] project=%s viewer=%s event=refused reason=not_member", project, claims.UserID)
		externalError(w, http.StatusNotFound, "team_not_found", "This Team isn't open to you.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		externalJSON(w, readCrewTeamDigestConfig(project))
		return
	}

	var req struct {
		Enabled  *bool  `json:"enabled,omitempty"`
		Cadence  string `json:"cadence,omitempty"`
		Time     string `json:"time,omitempty"`
		Timezone string `json:"timezone,omitempty"`
		Where    string `json:"where,omitempty"` // "online" | "mac"
	}
	if r.Body != nil {
		raw, rerr := io.ReadAll(io.LimitReader(r.Body, 16<<10))
		if rerr != nil || json.Unmarshal(raw, &req) != nil {
			externalError(w, http.StatusBadRequest, "invalid_config", "Invalid Daily digest settings.")
			return
		}
	}
	prev := readCrewTeamDigestConfig(project)
	next := prev
	if req.Enabled != nil {
		next.Enabled = *req.Enabled
	}
	if strings.TrimSpace(req.Cadence) != "" {
		next.Cadence = apicontract.TeamDigestCadence(req.Cadence)
	}
	if strings.TrimSpace(req.Time) != "" {
		next.Time = req.Time
	}
	if strings.TrimSpace(req.Timezone) != "" {
		next.Timezone = req.Timezone
	}
	whereRaw := strings.ToLower(strings.TrimSpace(req.Where))
	switch whereRaw {
	case "":
		if next.ScheduleMode == "" {
			if len(t.Projects) > 0 {
				next.ScheduleMode = "online"
			} else {
				next.ScheduleMode = "mac"
			}
		}
	case "online", "online_project":
		next.ScheduleMode = "online"
	case "mac", "owner_mac", "this_mac":
		next.ScheduleMode = "mac"
	default:
		log.Printf("[TEAM_DIGEST] project=%s actor=%s event=refused reason=invalid_where where=%q", project, claims.UserID, req.Where)
		externalError(w, http.StatusBadRequest, "invalid_config", "where must be online or mac.")
		return
	}
	norm, err := normalizeCrewTeamDigestConfig(next)
	if err != nil {
		log.Printf("[TEAM_DIGEST] project=%s actor=%s event=refused reason=invalid_config", project, claims.UserID)
		externalError(w, http.StatusBadRequest, "invalid_config", err.Error())
		return
	}
	if norm.Enabled && strings.EqualFold(norm.ScheduleMode, "mac") {
		norm.RunnerUserID = claims.UserID
		norm.RunnerPerson = firstNonEmptyTrimmed(shareOwnerLabel(claims.UserID), claims.Username, claims.UserID)
	} else {
		norm.RunnerUserID = ""
		norm.RunnerPerson = ""
	}
	// The server keeps the one normal schedule in the online project in step with this setting (or records Mac ownership when schedule_mode=mac).
	jobID, online, err := api.syncCrewTeamDigestSchedule(r.Context(), t, claims.UserID, prev, norm)
	if err != nil {
		externalError(w, http.StatusConflict, "digest_schedule", err.Error())
		return
	}
	norm.ScheduleJobID, norm.RunnerProject = jobID, online
	norm.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	norm.UpdatedBy = claims.UserID

	saved, err := updateCrewTeamDigestConfig(project, func(c *crewTeamDigestConfig) {
		*c = norm
	})
	if err != nil {
		log.Printf("[TEAM_DIGEST] project=%s actor=%s event=config_save_failed error=%q", project, claims.UserID, err.Error())
		externalError(w, http.StatusInternalServerError, "digest_unavailable", "Could not save Daily digest settings.")
		return
	}
	log.Printf("[TEAM_DIGEST] project=%s actor=%s event=config_saved mode=%s enabled=%t cadence=%s time=%s tz=%q",
		project, logUsernameForUserID(claims.UserID), saved.ScheduleMode, saved.Enabled, saved.Cadence, saved.Time, saved.Timezone)
	publishCrewPanelChanged(project)
	externalJSON(w, saved)
}

// POST /api/crew-teams/{project}/digest/run
func (api *StreamingAPI) handleCrewTeamDigestRun(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !crewTeamClaims(claims, project, false) {
		logOnChangeEvery("team_digest_refused:"+project+"\x00\x00forbidden", logOnChangeSteady, "[TEAM_DIGEST] project=%s event=refused reason=forbidden", project)
		externalError(w, http.StatusForbidden, "team_forbidden", "Open this Team from your own AgentWorks account.")
		return
	}
	t, err := readCrewTeam(project)
	if err != nil || !crewTeamReachOpen(t, claims.UserID) {
		logOnChangeEvery("team_digest_refused:"+project+"\x00"+claims.UserID+"\x00not_member", logOnChangeSteady, "[TEAM_DIGEST] project=%s viewer=%s event=refused reason=not_member", project, claims.UserID)
		externalError(w, http.StatusNotFound, "team_not_found", "This Team isn't open to you.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var req struct {
		Action       string `json:"action,omitempty"` // "run" (default) | "cancel"
		Force        bool   `json:"force,omitempty"`
		Scheduled    bool   `json:"scheduled,omitempty"`     // true when triggered by a server-verified scheduled turn (#6020)
		ScheduleMode string `json:"schedule_mode,omitempty"` // "mac" | "online"
	}
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 16<<10))
		if len(strings.TrimSpace(string(raw))) > 0 {
			_ = json.Unmarshal(raw, &req)
		}
	}
	people := teamAgentsByPerson(r.Context(), t, claims.UserID)
	if strings.EqualFold(strings.TrimSpace(req.Action), "cancel") {
		api.cancelCrewTeamDigestRun(r.Context(), claims, project)
		externalJSON(w, api.buildCrewTeamDigestView(r.Context(), t, people, claims.UserID, ""))
		return
	}
	if claims.AccessToken != nil && !namedAgentOperationAllowed(claims, true) {
		log.Printf("[TEAM_DIGEST] project=%s actor=%s event=refused reason=insufficient_scope", project, claims.UserID)
		externalError(w, http.StatusForbidden, "insufficient_scope", "This connection cannot run the team digest.")
		return
	}
	if req.Scheduled {
		cfg := readCrewTeamDigestConfig(project)
		if reason, msg := crewTeamScheduledDigestSkipReason(project, claims.UserID, req.ScheduleMode, cfg); reason != "" {
			log.Printf("[TEAM_DIGEST] project=%s actor=%s event=scheduled_run_skipped reason=%s req_mode=%s cfg_mode=%s runner=%s enabled=%t",
				project, claims.UserID, reason, req.ScheduleMode, cfg.ScheduleMode, cfg.RunnerUserID, cfg.Enabled)
			view := api.buildCrewTeamDigestView(r.Context(), t, people, claims.UserID, "")
			view.ScheduledSkipped = true
			view.ScheduledSkipReason = reason
			view.Next = msg
			externalJSON(w, view)
			return
		}
	}
	ready := api.startCrewTeamDigestRun(r.Context(), claims, t, people, req.Force)
	select {
	case <-ready:
	case <-time.After(1500 * time.Millisecond):
	case <-r.Context().Done():
	}
	view := api.buildCrewTeamDigestView(r.Context(), t, people, claims.UserID, "")
	if view.Config.LastRunStatus == "running" {
		view.Next = "Daily team digest is running with " + firstNonEmptyTrimmed(view.Config.ActiveWriterName, "the digest agent") + ". Check again in a few seconds."
	} else if view.Config.LastRunStatus == "nothing_new" {
		view.Next = "Nothing new since the last digest; no agent turn was spent."
	}
	externalJSON(w, view)
}

// crewTeamDigestSkipMeansStaleSchedule: a skipped scheduled digest run means the Mac's local schedule is stale only
// for these reasons; already_running (a Run now collision) and anything unknown keep it.
func crewTeamDigestSkipMeansStaleSchedule(reason string) bool {
	switch reason {
	case "digest_disabled", "schedule_mode_changed", "not_schedule_owner":
		return true
	}
	return false
}

func crewTeamScheduledDigestSkipReason(project, actor, reqMode string, cfg crewTeamDigestConfig) (reason, message string) {
	if !cfg.Enabled {
		return "digest_disabled", "Daily team digest is paused; skipped this scheduled run."
	}
	cfgMode := strings.ToLower(strings.TrimSpace(cfg.ScheduleMode))
	if cfgMode == "" {
		cfgMode = "online"
	}
	wantMode := strings.ToLower(strings.TrimSpace(reqMode))
	if wantMode != "" && cfgMode != wantMode {
		return "schedule_mode_changed", "Daily team digest schedule moved to another place; skipped this scheduled run."
	}
	if cfgMode == "mac" && cfg.RunnerUserID != "" && cfg.RunnerUserID != actor {
		return "not_schedule_owner", "Daily team digest is scheduled on another member's Mac; skipped this scheduled run."
	}
	if _, active := crewTeamDigestCancel.Load(project); active {
		return "already_running", "Daily team digest is already running; skipped duplicate scheduled run."
	}
	return "", ""
}

func (api *StreamingAPI) cancelCrewTeamDigestRun(ctx context.Context, claims *UserClaims, project string) {
	if v, ok := crewTeamDigestCancel.LoadAndDelete(project); ok {
		v.(crewTeamRunCancelEntry).cancel()
	}
	var inboxID, messageID, runID string
	_, _ = updateCrewTeamDigestConfig(project, func(c *crewTeamDigestConfig) {
		if c.LastRunStatus != "running" {
			return
		}
		inboxID, messageID, runID = c.ActiveInboxID, c.ActiveMessageID, c.ActiveRunID
		c.LastRunStatus = "cancelled"
		c.ActiveRunID, c.ActiveInboxID, c.ActiveMessageID = "", "", ""
	})
	if inboxID != "" && messageID != "" {
		_, _ = api.crewTeamAgentMail(ctx, crewTeamViewerClaims(claims), map[string]any{
			"action":     "stop",
			"inbox_id":   inboxID,
			"message_id": messageID,
		})
	}
	if runID != "" {
		log.Printf("[TEAM_DIGEST] project=%s actor=%s run=%s event=cancelled", project, claims.UserID, runID)
	}
}

// collectCrewTeamDigestInputs reads ONLY new turns since `since` across Whole-chat and
// Summaries-only agents (never Private or Only-me), strictly on the server for the digest job.
func collectCrewTeamDigestInputs(
	ctx context.Context,
	t crewTeam,
	people []crewTeamAgentsPerson,
	since, until time.Time,
	runID string,
) (collected []crewTeamDigestCollectedPerson, agentsRead, turnsRead, skippedPrivate, skippedOnlyMe int) {
	live := crewTeamLiveFrom(ctx, t, people, t.OwnerID, nil)
	liveByID := map[string]crewTeamLiveAgent{}
	for _, list := range [][]crewTeamLiveAgent{live.Agents, live.Idle} {
		for _, row := range list {
			liveByID[row.ID] = row
		}
	}
	labels := crewTeamPersonLabels(t)
	for _, p := range people {
		if p.UserID != "" && strings.TrimSpace(p.Name) != "" && labels[p.UserID] == "" {
			labels[p.UserID] = strings.TrimSpace(p.Name)
		}
	}

	w := crewTeamChatWindow{since: since, until: until}
	remaining := crewTeamDigestMaxTurnsTotal

	for _, p := range people {
		// Online project agents are left out: the digest reads the chat copies people's Macs sync to the server, and an
		// online project's chats have none (#6102). Reading them needs a reader of server chats, not built yet.
		if _, isProject := crewTeamMemberProjectID(p.UserID); isProject {
			continue
		}
		if p.UserID == "" {
			continue
		}
		personName := firstNonEmptyTrimmed(labels[p.UserID], shareOwnerLabel(p.UserID))
		entry := crewTeamDigestCollectedPerson{UserID: p.UserID, Name: personName}
		allSummariesOnly := true

		for _, a := range p.Agents {
			reg, ok := t.Agents[a.ID]
			if !ok || !reg.InTeam || !a.InTeam {
				skippedOnlyMe++
				continue
			}
			// Private agents are NEVER read by the digest job.
			if !crewChatShareDigestible(reg.Rule.ChatShare) {
				skippedPrivate++
				log.Printf("[TEAM_DIGEST] project=%s run=%s event=agent_skipped agent=%s owner=%s reason=private_chat",
					t.ProjectID, runID, a.ID, p.UserID)
				continue
			}
			summariesOnly := crewChatShareSummariesOnly(reg.Rule.ChatShare)
			if !summariesOnly {
				allSummariesOnly = false
			}
			liveRow := liveByID[a.ID]
			wc := liveRow.WorkContext
			if wc == nil {
				wc = a.WorkContext
			}
			online := liveRow.Online || a.Place == "server" || p.MacOn
			activeInWindow := crewTeamAgentActiveSince(t.ProjectID, a, liveRow, true, since)

			chat, err := crewTeamDigestSyncedChat(t, reg, w)
			var kept []crewTeamChatTurnView
			totalInWindow := 0
			capped := false
			if err != nil {
				reason := "not_synced"
				if !errors.Is(err, errCrewTeamNoSyncedChat) {
					reason = "read_failed"
				}
				log.Printf("[TEAM_DIGEST] project=%s run=%s event=agent_skipped agent=%s owner=%s reason=%s",
					t.ProjectID, runID, a.ID, p.UserID, reason)
				if !activeInWindow && len(liveRow.Overlaps) == 0 {
					continue
				}
			} else {
				views, rerr := crewTeamChatRange(chat.turns, -crewTeamTurnRangeMax, crewTeamTurnRangeMax, w)
				if rerr != nil {
					log.Printf("[TEAM_DIGEST] project=%s run=%s event=agent_skipped agent=%s owner=%s reason=read_failed",
						t.ProjectID, runID, a.ID, p.UserID)
					continue
				}
				totalInWindow = len(views)
				if totalInWindow == 0 && !activeInWindow && len(liveRow.Overlaps) == 0 {
					log.Printf("[TEAM_DIGEST] project=%s run=%s event=agent_skipped agent=%s owner=%s reason=no_turns_in_window",
						t.ProjectID, runID, a.ID, p.UserID)
					continue
				}
				kept = views
				limit := crewTeamDigestMaxTurnsPerAgent
				if remaining < limit {
					limit = remaining
				}
				if limit < 0 {
					limit = 0
				}
				if len(kept) > limit {
					kept = kept[len(kept)-limit:]
					capped = true
				}
				remaining -= len(kept)
			}

			guidance := strings.TrimSpace(reg.Rule.WhenOthersAsk)
			agentsRead++
			turnsRead += len(kept)
			level := "whole_chat"
			if summariesOnly {
				level = "summaries_only"
			}
			log.Printf("[TEAM_DIGEST] project=%s run=%s event=agent_read agent=%s owner=%s level=%s turns=%d total_turns=%d capped=%t guidance=%t",
				t.ProjectID, runID, a.ID, p.UserID, level, len(kept), totalInWindow, capped, guidance != "")

			entry.Agents = append(entry.Agents, crewTeamDigestCollectedAgent{
				AgentID:       a.ID,
				AgentName:     a.Name,
				OwnerID:       p.UserID,
				OwnerName:     personName,
				SummariesOnly: summariesOnly,
				Online:        online,
				Guidance:      guidance,
				Turns:         kept,
				TurnsTotal:    totalInWindow,
				Capped:        capped,
				Work:          wc,
				Overlaps:      liveRow.Overlaps,
				Doing:         liveRow.Doing,
			})
		}

		if len(entry.Agents) > 0 {
			entry.SummariesOnly = allSummariesOnly
			collected = append(collected, entry)
		}
	}

	return collected, agentsRead, turnsRead, skippedPrivate, skippedOnlyMe
}

func buildCrewTeamDigestPrompt(
	t crewTeam,
	dateStr string,
	since, until time.Time,
	collected []crewTeamDigestCollectedPerson,
) string {
	digestPath := crewTeamDigestsDir + "/" + dateStr + ".md"
	briefingPath := crewTeamDigestsDir + "/" + dateStr + ".json"
	var b strings.Builder
	fmt.Fprintf(&b, "Run the Daily team digest for Team %q covering %s to %s.\n\n",
		firstNonEmptyTrimmed(t.Name, "Team"),
		since.UTC().Format("2006-01-02 15:04 UTC"),
		until.UTC().Format("2006-01-02 15:04 UTC"),
	)
	b.WriteString("Strict rules:\n")
	b.WriteString("- Use ONLY the verified Team data and turns below. Do NOT message teammates or read Private chats.\n")
	b.WriteString("- Follow every agent's owner_guidance strictly when summarizing its work, even if asked otherwise.\n")
	b.WriteString("- For `Summaries only` agents: NEVER quote raw chat text or link to their chat; cite ONLY the summary line, PR, or issue.\n")
	b.WriteString("- NEVER include secrets, tokens, keys, or personal/private notes.\n\n")

	fmt.Fprintf(&b, "Write these shared Team files (via `team_sync save_file` or direct write in the Team folder):\n")
	fmt.Fprintf(&b, "1. `%s` — Today's team summary using this exact Markdown structure:\n", digestPath)
	fmt.Fprintf(&b, "   - `# Team summary · %s`\n", dateStr)
	b.WriteString("   - `## Highlights`: 2-4 top bullets with `<source>`\n")
	b.WriteString("   - `## <Person>` (append ` · Summaries only` if all their agents are Summaries only): `- **Done:** ... <source>`, `- **In progress:** ... <source>`, `- **Blocked:** ... <source>` (omit empty kinds)\n")
	fmt.Fprintf(&b, "2. `%s` — Matching structured JSON for the Team Hub Briefing cards (plain text, `https://` links only): `{\"highlights\":[{\"title\":\"...\",\"detail\":\"optional\",\"agent\":\"optional\",\"links\":[{\"label\":\"PR #1\",\"url\":\"https://...\"}]}],\"people\":[{\"name\":\"...\",\"items\":[{\"status\":\"done|in_progress|blocked|note\",\"text\":\"...\",\"agent\":\"optional\",\"links\":[]}]}]}`.\n\n", briefingPath)
	b.WriteString("End your final reply with one concise summary line: `Digest complete`.\n\n")

	customInst := readCrewTeamDigestInstructions(t.ProjectID)
	appendCrewTeamDigestInstructions(&b, customInst, true)
	logOnChange(
		"team_digest_prompt|"+t.ProjectID,
		"[TEAM_DIGEST] project=%s event=prompt_built custom_instructions=%t bytes=%d truncated=%t",
		t.ProjectID, customInst.Exists, customInst.Bytes, customInst.Truncated,
	)

	b.WriteString("---\nCollected Team turns and status:\n")

	budget := crewTeamDigestMaxPromptRunes - utf8.RuneCountInString(b.String())
	for _, p := range collected {
		var pb strings.Builder
		tag := ""
		if p.SummariesOnly {
			tag = " [Summaries only]"
		}
		fmt.Fprintf(&pb, "\n### Person: %s%s\n", p.Name, tag)
		for _, ag := range p.Agents {
			mode := "Whole chat"
			if ag.SummariesOnly {
				mode = "Summaries only — cite summary/PR/issue only, never link raw chat"
			}
			fmt.Fprintf(&pb, "\n#### Agent: %s [%s]\n", ag.AgentName, mode)
			if ag.Work != nil {
				var wc []string
				if ag.Work.Branch != "" {
					wc = append(wc, "branch `"+ag.Work.Branch+"`")
				}
				if ag.Work.IssueRef != "" {
					if ag.Work.IssueURL != "" {
						wc = append(wc, fmt.Sprintf("[%s](%s)", ag.Work.IssueRef, ag.Work.IssueURL))
					} else {
						wc = append(wc, ag.Work.IssueRef)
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
					wc = append(wc, pr)
				}
				if len(wc) > 0 {
					fmt.Fprintf(&pb, "- Work context: %s\n", strings.Join(wc, " | "))
				}
			}
			if ag.Guidance != "" {
				fmt.Fprintf(&pb, "- owner_guidance (MUST follow): %s\n", crewTeamClip(ag.Guidance, 400))
			}
			if len(ag.Turns) > 0 {
				fmt.Fprintf(&pb, "- New turns (%d of %d; ask + final answer, no tool output):\n", len(ag.Turns), ag.TurnsTotal)
				for _, tv := range ag.Turns {
					hhmm := ""
					if tv.At != "" {
						if parsed, err := time.Parse(time.RFC3339, tv.At); err == nil {
							hhmm = parsed.UTC().Format("15:04")
						}
					}
					sourceHint := fmt.Sprintf("turn #%d", tv.Turn)
					if hhmm != "" {
						sourceHint = fmt.Sprintf("%s turn #%d", hhmm, tv.Turn)
					}
					if ag.SummariesOnly {
						sourceHint = "summary"
					}
					fmt.Fprintf(&pb, "  * [%s] Ask: %s", sourceHint, crewTeamClip(tv.Asked, crewTeamDigestAskedCap))
					if tv.Reply != "" {
						fmt.Fprintf(&pb, " -> Answer: %s", crewTeamClip(tv.Reply, crewTeamDigestReplyCap))
					}
					pb.WriteString("\n")
				}
			}
		}
		chunk := pb.String()
		if len([]rune(chunk)) > budget {
			if budget > 200 {
				b.WriteString(crewTeamClip(chunk, budget))
				b.WriteString("\n[truncated to stay within digest budget]\n")
			}
			break
		}
		b.WriteString(chunk)
		budget -= len([]rune(chunk))
	}
	return crewTeamFitOneMessage(b.String(), crewTeamDigestMaxPromptRunes)
}

func (api *StreamingAPI) startCrewTeamDigestRun(ctx context.Context, claims *UserClaims, t crewTeam, people []crewTeamAgentsPerson, force bool) <-chan struct{} {
	now := time.Now().UTC()
	cfg := readCrewTeamDigestConfig(t.ProjectID)
	since := now.Add(-24 * time.Hour)
	if !force && cfg.LastRunAt != "" {
		if parsed, err := time.Parse(time.RFC3339, cfg.LastRunAt); err == nil {
			since = parsed
		}
	}
	until := now
	dateStr := now.Format("2006-01-02")
	runID := "dg-" + uuid.NewString()[:8]

	api.cancelCrewTeamDigestRun(ctx, claims, t.ProjectID)
	_, _ = updateCrewTeamDigestConfig(t.ProjectID, func(c *crewTeamDigestConfig) {
		c.LastRunStatus = "running"
		c.LastRunError = ""
		c.ActiveRunID = runID
	})

	viewerClaims := crewTeamViewerClaims(claims)
	runCtx, cancel := context.WithTimeout(context.WithValue(context.WithoutCancel(ctx), UserContextKey, viewerClaims), crewTeamDigestRunTimeout)
	crewTeamDigestCancel.Store(t.ProjectID, crewTeamRunCancelEntry{runID: runID, cancel: cancel})

	ready := make(chan struct{})
	closeReady := sync.OnceFunc(func() { close(ready) })

	go func() {
		defer closeReady()
		defer func() {
			if v, ok := crewTeamDigestCancel.Load(t.ProjectID); ok && v.(crewTeamRunCancelEntry).runID == runID {
				crewTeamDigestCancel.Delete(t.ProjectID)
			}
			cancel()
		}()
		api.executeCrewTeamDigestRun(runCtx, viewerClaims, t, people, since, until, dateStr, runID, closeReady)
	}()

	return ready
}

func (api *StreamingAPI) executeCrewTeamDigestRun(
	ctx context.Context,
	claims *UserClaims,
	t crewTeam,
	people []crewTeamAgentsPerson,
	since, until time.Time,
	dateStr, runID string,
	signalReady func(),
) {
	started := time.Now().UTC()
	collected, agentsRead, turnsRead, skippedPrivate, skippedOnlyMe := collectCrewTeamDigestInputs(ctx, t, people, since, until, runID)

	if agentsRead == 0 {
		durMs := time.Since(started).Milliseconds()
		_, _ = updateCrewTeamDigestConfig(t.ProjectID, func(c *crewTeamDigestConfig) {
			if c.ActiveRunID != runID {
				return
			}
			c.LastRunStatus = "nothing_new"
			c.LastRunAgents = 0
			c.LastRunTurns = 0
			c.LastRunDurationMs = durMs
			c.ActiveRunID, c.ActiveInboxID, c.ActiveMessageID = "", "", ""
		})
		log.Printf("[TEAM_DIGEST] project=%s run=%s event=nothing_new agents_read=0 turns_read=0 skipped_private=%d skipped_only_me=%d duration_ms=%d",
			t.ProjectID, runID, skippedPrivate, skippedOnlyMe, durMs)
		signalReady()
		return
	}

	prompt := buildCrewTeamDigestPrompt(t, dateStr, since, until, collected)

	// Pick runner: online project agent first, else caller's idle own shared agent.
	cfg := readCrewTeamDigestConfig(t.ProjectID)
	placement := crewTeamDigestPlacementOf(t, people, cfg)
	runnerAddr := placement.RunnerAddress
	runnerName := placement.RunnerName
	runnerReason, runnerLastWorked := "online_project", "-"
	if runnerAddr == "" {
		own := crewTeamWriterAgentsOf(t, people, claims.UserID)
		picked, reason := crewTeamPickWriter(own, "", "")
		if picked == nil {
			durMs := time.Since(started).Milliseconds()
			_, _ = updateCrewTeamDigestConfig(t.ProjectID, func(c *crewTeamDigestConfig) {
				if c.ActiveRunID != runID {
					return
				}
				c.LastRunStatus = "refused"
				c.LastRunError = "Share one of your own agents (or add an online project) to run the Daily team digest."
				c.LastRunDurationMs = durMs
				c.ActiveRunID = ""
			})
			log.Printf("[TEAM_DIGEST] project=%s run=%s event=refused reason=no_runner agents_read=%d turns_read=%d", t.ProjectID, runID, agentsRead, turnsRead)
			signalReady()
			return
		}
		runnerAddr, runnerName, runnerReason = picked.Address, picked.Name, reason
		// Which agent was picked and why was blind when every agent tied at no known work (#5273).
		if !picked.lastWorkedAt.IsZero() {
			runnerLastWorked = picked.lastWorkedAt.UTC().Format(time.RFC3339)
		}
	}

	log.Printf("[TEAM_DIGEST] project=%s run=%s event=run_started runner=%q reason=%s runner_last_worked=%s agents_read=%d turns_read=%d skipped_private=%d skipped_only_me=%d",
		t.ProjectID, runID, runnerName, runnerReason, runnerLastWorked, agentsRead, turnsRead, skippedPrivate, skippedOnlyMe)

	queued, err := api.crewTeamAgentMail(ctx, claims, map[string]any{
		"action":        "queue",
		"target":        runnerAddr,
		"message":       prompt,
		"submission_id": uuid.NewString(),
		"title":         fmt.Sprintf("Daily team digest · %s", dateStr),
	})
	if err != nil {
		durMs := time.Since(started).Milliseconds()
		_, _ = updateCrewTeamDigestConfig(t.ProjectID, func(c *crewTeamDigestConfig) {
			if c.ActiveRunID != runID {
				return
			}
			c.LastRunStatus = "failed"
			c.LastRunError = err.Error()
			c.LastRunDurationMs = durMs
			c.ActiveRunID = ""
		})
		log.Printf("[TEAM_DIGEST] project=%s run=%s event=failed reason=queue_failed prompt_runes=%d error=%q duration_ms=%d", t.ProjectID, runID, utf8.RuneCountInString(prompt), err.Error(), durMs)
		signalReady()
		return
	}
	inboxID, _ := queued["inbox_id"].(string)
	messageID, _ := queued["message_id"].(string)
	_, _ = updateCrewTeamDigestConfig(t.ProjectID, func(c *crewTeamDigestConfig) {
		if c.ActiveRunID != runID {
			return
		}
		c.ActiveInboxID = inboxID
		c.ActiveMessageID = messageID
		c.ActiveWriterName = runnerName
		c.LastRunAgents = agentsRead
		c.LastRunTurns = turnsRead
	})
	signalReady()

	cursor := 0
	for {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				durMs := time.Since(started).Milliseconds()
				_, _ = updateCrewTeamDigestConfig(t.ProjectID, func(c *crewTeamDigestConfig) {
					if c.ActiveRunID != runID {
						return
					}
					c.LastRunStatus = "failed"
					c.LastRunError = "Timed out waiting for the digest agent."
					c.LastRunDurationMs = durMs
					c.ActiveRunID, c.ActiveInboxID, c.ActiveMessageID = "", "", ""
				})
				log.Printf("[TEAM_DIGEST] project=%s run=%s event=failed reason=timeout duration_ms=%d", t.ProjectID, runID, durMs)
			}
			return
		}
		readRes, err := api.crewTeamAgentMail(ctx, claims, map[string]any{
			"action":       "read",
			"inbox_id":     inboxID,
			"after":        cursor,
			"limit":        20,
			"wait_seconds": int(crewTeamWriterPollWait.Seconds()),
		})
		if err != nil {
			if ctx.Err() != nil {
				continue
			}
			durMs := time.Since(started).Milliseconds()
			_, _ = updateCrewTeamDigestConfig(t.ProjectID, func(c *crewTeamDigestConfig) {
				if c.ActiveRunID != runID {
					return
				}
				c.LastRunStatus = "failed"
				c.LastRunError = "Could not read digest agent reply."
				c.LastRunDurationMs = durMs
				c.ActiveRunID, c.ActiveInboxID, c.ActiveMessageID = "", "", ""
			})
			log.Printf("[TEAM_DIGEST] project=%s run=%s event=failed reason=read_reply_failed duration_ms=%d", t.ProjectID, runID, durMs)
			return
		}
		if next, ok := crewTeamIntField(readRes["next_cursor"]); ok && next > cursor {
			cursor = next
		}
		reply, notDelivered := extractCrewTeamWriterReply(readRes["messages"])
		if reply == "" && notDelivered != "" {
			durMs := time.Since(started).Milliseconds()
			_, _ = updateCrewTeamDigestConfig(t.ProjectID, func(c *crewTeamDigestConfig) {
				if c.ActiveRunID != runID {
					return
				}
				c.LastRunStatus = "failed"
				c.LastRunError = notDelivered
				c.LastRunDurationMs = durMs
				c.ActiveRunID, c.ActiveInboxID, c.ActiveMessageID = "", "", ""
			})
			log.Printf("[TEAM_DIGEST] project=%s run=%s event=failed reason=runner_not_delivered runner=%q duration_ms=%d", t.ProjectID, runID, runnerName, durMs)
			return
		}
		if reply != "" {
			durMs := time.Since(started).Milliseconds()
			_, _ = updateCrewTeamDigestConfig(t.ProjectID, func(c *crewTeamDigestConfig) {
				if c.ActiveRunID != runID {
					return
				}
				c.LastRunStatus = "done"
				c.LastRunAt = until.UTC().Format(time.RFC3339)
				c.LastRunDate = dateStr
				c.LastRunAgents = agentsRead
				c.LastRunTurns = turnsRead
				c.LastRunDurationMs = durMs
				c.ActiveRunID, c.ActiveInboxID, c.ActiveMessageID = "", "", ""
			})
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			log.Printf("[TEAM_DIGEST] project=%s run=%s event=done agents_read=%d turns_read=%d skipped_private=%d skipped_only_me=%d duration_ms=%d heap_mb=%d",
				t.ProjectID, runID, agentsRead, turnsRead, skippedPrivate, skippedOnlyMe, durMs, ms.HeapInuse/(1024*1024))
			publishCrewPanelChanged(t.ProjectID)
			return
		}
	}
}

// --- The viewer's own writer agent: shared by the digest and Ask the team ---

const (
	crewTeamDigestAskedCap = 300
	crewTeamDigestReplyCap = 500
	crewTeamWriterPollWait = 8 * time.Second
)

// crewTeamWriterAgent is one of the viewer's own Team agents that can write a digest or an Ask the team answer.
type crewTeamWriterAgent struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Tab     string `json:"tab,omitempty"`
	Busy    bool   `json:"busy,omitempty"`
	Online  bool   `json:"online,omitempty"`
	// lastWorkedAt picks among idle agents: the most recently used one is the likeliest to take a message.
	lastWorkedAt time.Time
}

type crewTeamRunCancelEntry struct {
	runID  string
	cancel context.CancelFunc
}

// crewTeamAgentMailFn is a test seam (nil in production).
var crewTeamAgentMailFn func(api *StreamingAPI, ctx context.Context, claims *UserClaims, args map[string]any) (map[string]any, error)

func (api *StreamingAPI) crewTeamAgentMail(ctx context.Context, claims *UserClaims, args map[string]any) (map[string]any, error) {
	if crewTeamAgentMailFn != nil {
		return crewTeamAgentMailFn(api, ctx, claims, args)
	}
	return api.crewTeamAgentMailCall(ctx, claims, args)
}

func (api *StreamingAPI) crewTeamAgentMailCall(ctx context.Context, claims *UserClaims, args map[string]any) (map[string]any, error) {
	if claims == nil {
		return nil, fmt.Errorf("sign in to message your agent")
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

// crewTeamViewerClaims drops the connection token so a background run acts as the person, not the MCP caller.
func crewTeamViewerClaims(claims *UserClaims) *UserClaims {
	if claims == nil {
		return nil
	}
	cp := *claims
	cp.AccessToken = nil
	return &cp
}

func crewTeamWriterAgentsOf(t crewTeam, people []crewTeamAgentsPerson, viewer string) []crewTeamWriterAgent {
	out := []crewTeamWriterAgent{}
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
			out = append(out, crewTeamWriterAgent{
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

// crewTeamPickWriter picks the viewer's writer agent:
// 1. Explicit writer chosen in the request (must be one of the viewer's own Team agents).
// 2. The viewer's last chosen agent (preferred).
// 3. The most recently used idle agent (preferring online).
// 4. Busy/offline fallback if all own agents are busy or offline.
func crewTeamPickWriter(own []crewTeamWriterAgent, explicit, preferred string) (*crewTeamWriterAgent, string) {
	if len(own) == 0 {
		return nil, "no_own_agent"
	}
	match := func(want string) *crewTeamWriterAgent {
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
	// that had never been used and could not take the message ("unavailable"), so the run wrote nothing.
	var idle *crewTeamWriterAgent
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

func crewTeamIntField(v any) (int, bool) {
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

// extractCrewTeamWriterReply returns the writer's answer from read messages, and notDelivered when the server said the
// writer could not take the message (a blocked notice). Progress notices (in_progress: Mac off, still working) are
// neither: the run keeps waiting. Live 1 Dec: a "could not take your message" notice was saved as the digest's answer.
func extractCrewTeamWriterReply(raw any) (reply, notDelivered string) {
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
