package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/projectinstructions"
)

// Shared team/MEMORY.md + scheduled auto-distill (#5116):
// Builds an admitted distillation brief strictly from shared Team sources
// (reusing crewTeamCatchUpOf admission: Only-me agents excluded, Agent-only
// chat text redacted, secrets/private MEMORY.md never read) and stores the
// Team's scheduled auto-distill config so teammates see who runs it and don't
// duplicate schedules.

const (
	crewTeamMemoryConfigFile   = "team-memory.json"
	crewTeamMemoryScheduleName = "Distill Team memory"
)

type crewTeamMemoryConfig struct {
	Enabled        bool   `json:"enabled"`
	Cadence        string `json:"cadence"`                   // "daily", "weekdays", "weekly"
	Time           string `json:"time"`                      // "HH:MM" 24-hour
	Timezone       string `json:"timezone"`                  // IANA timezone, default "UTC"
	Period         string `json:"period"`                    // "day" or "week"
	CronExpression string `json:"cron_expression"`           // derived 5-field cron
	RunnerUserID   string `json:"runner_user_id,omitempty"`  // person whose project runs the schedule
	ScheduleJobID  string `json:"schedule_job_id,omitempty"` // real Crew scheduled job ID in runner's project
	UpdatedAt      string `json:"updated_at,omitempty"`
	UpdatedBy      string `json:"updated_by,omitempty"`
}

type crewTeamMemoryConfigView struct {
	crewTeamMemoryConfig
	RunnerName      string `json:"runner_name,omitempty"`
	RunnerYou       bool   `json:"runner_you,omitempty"`
	UpdatedByName   string `json:"updated_by_name,omitempty"`
	ScheduleName    string `json:"schedule_name"`
	ScheduleMessage string `json:"schedule_message"`
}

type crewTeamMemoryFileView struct {
	Path       string `json:"path"`
	Exists     bool   `json:"exists"`
	Bytes      int    `json:"bytes"`
	MaxBytes   int    `json:"max_bytes"`
	Truncated  bool   `json:"truncated,omitempty"`
	Hash       string `json:"hash,omitempty"`
	Author     string `json:"author,omitempty"`
	ModifiedAt string `json:"modified_at,omitempty"`
	Content    string `json:"content,omitempty"`
}

type crewTeamMemorySources struct {
	TotalPeople    int `json:"total_people"`
	ActivePeople   int `json:"active_people"`
	PRs            int `json:"prs"`
	Decisions      int `json:"decisions"`
	ReadableChats  int `json:"readable_chats"`
	MetaOnlyPeople int `json:"meta_only_people"`
	Overlaps       int `json:"overlaps"`
}

type crewTeamMemoryDistillBrief struct {
	ProjectID   string                    `json:"project_id"`
	TeamName    string                    `json:"team_name"`
	Period      string                    `json:"period"`
	Label       string                    `json:"label"`
	GeneratedAt string                    `json:"generated_at"`
	Memory      crewTeamMemoryFileView    `json:"memory"`
	Sources     crewTeamMemorySources     `json:"sources"`
	Config      crewTeamMemoryConfigView  `json:"config"`
	OwnAgents   []crewTeamCatchUpOwnAgent `json:"own_agents,omitempty"`
	Prompt      string                    `json:"prompt"`
}

func defaultCrewTeamMemoryConfig() crewTeamMemoryConfig {
	cfg := crewTeamMemoryConfig{
		Enabled:  false,
		Cadence:  "daily",
		Time:     "21:00",
		Timezone: "UTC",
		Period:   "day",
	}
	cfg.CronExpression = crewTeamMemoryCron(cfg.Cadence, cfg.Time)
	return cfg
}

func normalizeCrewTeamMemoryConfig(in crewTeamMemoryConfig) (crewTeamMemoryConfig, error) {
	out := in
	out.Cadence = strings.ToLower(strings.TrimSpace(out.Cadence))
	if out.Cadence == "" {
		out.Cadence = "daily"
	}
	switch out.Cadence {
	case "daily", "weekdays", "weekly":
	default:
		return crewTeamMemoryConfig{}, fmt.Errorf("Choose a cadence: daily, weekdays, or weekly.")
	}
	out.Time = strings.TrimSpace(out.Time)
	if out.Time == "" {
		out.Time = "21:00"
	}
	if _, _, err := parseHHMM(out.Time); err != nil {
		return crewTeamMemoryConfig{}, fmt.Errorf("Choose a time in HH:MM format (for example 21:00).")
	}
	out.Timezone = strings.TrimSpace(out.Timezone)
	if out.Timezone == "" {
		out.Timezone = "UTC"
	}
	if len(out.Timezone) > 80 || strings.ContainsAny(out.Timezone, "\r\n\x00") {
		return crewTeamMemoryConfig{}, fmt.Errorf("Choose a valid timezone.")
	}
	if out.Cadence == "weekly" {
		out.Period = "week"
	} else {
		out.Period = "day"
	}
	out.CronExpression = crewTeamMemoryCron(out.Cadence, out.Time)
	out.ScheduleJobID = strings.TrimSpace(out.ScheduleJobID)
	if len(out.ScheduleJobID) > 200 {
		out.ScheduleJobID = out.ScheduleJobID[:200]
	}
	return out, nil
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

func crewTeamMemoryCron(cadence, hhmm string) string {
	h, m, err := parseHHMM(hhmm)
	if err != nil {
		h, m = 21, 0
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

func crewTeamMemorySchedulePrompt(teamName, period string) string {
	if period != "week" {
		period = "day"
	}
	name := firstNonEmptyTrimmed(teamName, "this Team")
	return fmt.Sprintf(
		"Run scheduled Team memory distillation for %s:\n"+
			"1. Call team_sync with action=\"memory_distill\" and period=%q to get the admitted shared Team snapshot and current team/MEMORY.md.\n"+
			"2. Extract only new, verified, durable team-wide facts (conventions, architecture quirks, ownership, resolved root causes, decisions). Never include secrets, private Only-me chat text, personal-only notes, or one-off status updates.\n"+
			"3. Merge updates into existing topics in team/MEMORY.md, prune superseded or stale entries so the file stays concise (under 12 KB), and save team/MEMORY.md only if something durable changed.\n"+
			"4. Reply briefly with what was added, updated, or pruned; if nothing durable changed, say so without modifying team/MEMORY.md.",
		name, period,
	)
}

func readCrewTeamMemoryConfig(project string) crewTeamMemoryConfig {
	dir, err := crewTeamDir(project)
	if err != nil {
		return defaultCrewTeamMemoryConfig()
	}
	raw, err := os.ReadFile(filepath.Join(dir, crewTeamMemoryConfigFile))
	if err != nil {
		return defaultCrewTeamMemoryConfig()
	}
	var cfg crewTeamMemoryConfig
	if json.Unmarshal(raw, &cfg) != nil {
		return defaultCrewTeamMemoryConfig()
	}
	norm, err := normalizeCrewTeamMemoryConfig(cfg)
	if err != nil {
		return defaultCrewTeamMemoryConfig()
	}
	return norm
}

func writeCrewTeamMemoryConfig(project string, cfg crewTeamMemoryConfig) error {
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	if err := agentworksclient.EnsurePrivateDirectory(dir); err != nil {
		return err
	}
	mu := crewTeamRecordMutex(dir)
	mu.Lock()
	defer mu.Unlock()
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(filepath.Join(dir, crewTeamMemoryConfigFile), append(raw, '\n'), 0o600)
}

func crewTeamMemoryConfigViewFor(cfg crewTeamMemoryConfig, teamName, viewer string) crewTeamMemoryConfigView {
	view := crewTeamMemoryConfigView{
		crewTeamMemoryConfig: cfg,
		ScheduleName:         crewTeamMemoryScheduleName,
		ScheduleMessage:      crewTeamMemorySchedulePrompt(teamName, cfg.Period),
	}
	if cfg.RunnerUserID != "" {
		view.RunnerName = shareOwnerLabel(cfg.RunnerUserID)
		view.RunnerYou = cfg.RunnerUserID == viewer
	}
	if cfg.UpdatedBy != "" {
		view.UpdatedByName = shareOwnerLabel(cfg.UpdatedBy)
	}
	return view
}

// GET /api/crew-teams/{project}/memory/distill?period=day|week
func (api *StreamingAPI) handleCrewTeamMemoryDistill(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !crewTeamClaims(claims, project, false) {
		log.Printf("[TEAM_MEMORY] project=%s event=refused reason=forbidden", project)
		externalError(w, http.StatusForbidden, "team_forbidden", "Open this Team from your own AgentWorks account.")
		return
	}
	t, err := readCrewTeam(project)
	if err != nil || !crewTeamReachOpen(t, claims.UserID) {
		log.Printf("[TEAM_MEMORY] project=%s viewer=%s event=refused reason=not_member", project, claims.UserID)
		externalError(w, http.StatusNotFound, "team_not_found", "This Team isn't open to you.")
		return
	}
	if !crewTeamGuardAllows(claims, crewTeamMemoryFile, false) {
		log.Printf("[TEAM_MEMORY] project=%s viewer=%s event=refused reason=file_guard", project, claims.UserID)
		externalError(w, http.StatusForbidden, "team_path_forbidden", "This connection cannot read team/MEMORY.md.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	period := r.URL.Query().Get("period")
	people := teamAgentsByPerson(r.Context(), t, claims.UserID)
	brief := crewTeamMemoryDistillOf(r.Context(), t, people, claims.UserID, period)
	log.Printf("[TEAM_MEMORY] project=%s viewer=%s event=distill_brief period=%s active=%d prs=%d decisions=%d readable=%d bytes=%d truncated=%v",
		project, claims.UserID, brief.Period, brief.Sources.ActivePeople, brief.Sources.PRs, brief.Sources.Decisions, brief.Sources.ReadableChats, brief.Memory.Bytes, brief.Memory.Truncated)
	externalJSON(w, brief)
}

// GET/PUT /api/crew-teams/{project}/memory/config
func (api *StreamingAPI) handleCrewTeamMemoryConfig(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	write := r.Method == http.MethodPut
	if !crewTeamClaims(claims, project, write) {
		log.Printf("[TEAM_MEMORY] project=%s event=refused reason=forbidden method=%s", project, r.Method)
		externalError(w, http.StatusForbidden, "team_forbidden", "Open this Team from your own AgentWorks account.")
		return
	}
	t, err := readCrewTeam(project)
	if err != nil || !crewTeamReachOpen(t, claims.UserID) {
		log.Printf("[TEAM_MEMORY] project=%s viewer=%s event=refused reason=not_member method=%s", project, claims.UserID, r.Method)
		externalError(w, http.StatusNotFound, "team_not_found", "This Team isn't open to you.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		cfg := readCrewTeamMemoryConfig(project)
		externalJSON(w, crewTeamMemoryConfigViewFor(cfg, t.Name, claims.UserID))
		return
	}
	var req struct {
		Enabled       *bool  `json:"enabled"`
		Cadence       string `json:"cadence"`
		Time          string `json:"time"`
		Timezone      string `json:"timezone"`
		ScheduleJobID string `json:"schedule_job_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&req); err != nil {
		externalError(w, http.StatusBadRequest, "invalid_request", "Send valid JSON for Team memory auto-distill settings.")
		return
	}
	prev := readCrewTeamMemoryConfig(project)
	next := prev
	if req.Enabled != nil {
		next.Enabled = *req.Enabled
	}
	if strings.TrimSpace(req.Cadence) != "" {
		next.Cadence = req.Cadence
	}
	if strings.TrimSpace(req.Time) != "" {
		next.Time = req.Time
	}
	if strings.TrimSpace(req.Timezone) != "" {
		next.Timezone = req.Timezone
	}
	if strings.TrimSpace(req.ScheduleJobID) != "" {
		next.ScheduleJobID = req.ScheduleJobID
	}
	norm, err := normalizeCrewTeamMemoryConfig(next)
	if err != nil {
		log.Printf("[TEAM_MEMORY] project=%s actor=%s event=refused reason=invalid_config", project, claims.UserID)
		externalError(w, http.StatusBadRequest, "invalid_config", err.Error())
		return
	}
	if norm.Enabled {
		norm.RunnerUserID = claims.UserID
	}
	norm.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	norm.UpdatedBy = claims.UserID
	if err := writeCrewTeamMemoryConfig(project, norm); err != nil {
		log.Printf("[TEAM_MEMORY] project=%s actor=%s event=config_save_failed reason=%q", project, claims.UserID, err)
		externalError(w, http.StatusInternalServerError, "team_memory_unavailable", "Could not save Team memory settings. Try again.")
		return
	}
	log.Printf("[TEAM_MEMORY] project=%s actor=%s event=config_saved enabled=%v cadence=%s time=%s tz=%q runner=%s",
		project, logUsernameForUserID(claims.UserID), norm.Enabled, norm.Cadence, norm.Time, norm.Timezone, logUsernameForUserID(norm.RunnerUserID))
	publishCrewPanelChanged(project)
	externalJSON(w, crewTeamMemoryConfigViewFor(norm, t.Name, claims.UserID))
}

func crewTeamMemoryDistillOf(ctx context.Context, t crewTeam, people []crewTeamAgentsPerson, viewer, rawPeriod string) crewTeamMemoryDistillBrief {
	catchUp := crewTeamCatchUpOf(ctx, t, people, viewer, rawPeriod, nil)
	mem := readCrewTeamMemoryFileView(t.ProjectID)
	cfg := readCrewTeamMemoryConfig(t.ProjectID)

	sources := crewTeamMemorySources{
		TotalPeople:  catchUp.TotalPeople,
		ActivePeople: catchUp.ActiveCount,
	}
	seenPRs := map[string]bool{}
	for _, p := range catchUp.People {
		if p.MetaOnly {
			sources.MetaOnlyPeople++
		}
		sources.Decisions += len(p.Decisions)
		for _, a := range p.Agents {
			if a.Readable {
				sources.ReadableChats++
			}
			if a.WorkContext != nil && a.WorkContext.PRNumber > 0 {
				prKey := fmt.Sprintf("%s#%d", a.WorkContext.Repo, a.WorkContext.PRNumber)
				if !seenPRs[prKey] {
					seenPRs[prKey] = true
					sources.PRs++
				}
			}
			sources.Overlaps += len(a.Overlaps)
		}
	}

	brief := crewTeamMemoryDistillBrief{
		ProjectID:   t.ProjectID,
		TeamName:    firstNonEmptyTrimmed(t.Name, "Team"),
		Period:      catchUp.Period,
		Label:       catchUp.Label,
		GeneratedAt: catchUp.GeneratedAt,
		Memory:      mem,
		Sources:     sources,
		Config:      crewTeamMemoryConfigViewFor(cfg, t.Name, viewer),
		OwnAgents:   catchUp.OwnAgents,
	}
	brief.Prompt = buildTeamMemoryDistillPrompt(brief, catchUp)
	return brief
}

func readCrewTeamMemoryFileView(project string) crewTeamMemoryFileView {
	view := crewTeamMemoryFileView{
		Path:     crewTeamMemoryFile,
		MaxBytes: projectinstructions.TeamMemoryMaxBytes,
	}
	if content, found := committedTeamMemory(project); found {
		view.Exists = true
		view.Content = content
		view.Bytes = len(content)
		view.Truncated = len(strings.TrimSpace(content)) > projectinstructions.TeamMemoryMaxBytes
	}
	if state, err := readCrewTeamCurrentState(project); err == nil {
		if v, ok := state.Versions[crewTeamMemoryFile]; ok && v.File != nil {
			view.Hash = v.File.Hash
			if v.Author != "" {
				view.Author = shareOwnerLabel(v.Author)
			}
			view.ModifiedAt = v.ModifiedAt
			if !view.Exists {
				view.Bytes = int(v.File.Size)
				view.Truncated = view.Bytes > projectinstructions.TeamMemoryMaxBytes
			}
		}
	}
	return view
}

func buildTeamMemoryDistillPrompt(brief crewTeamMemoryDistillBrief, catchUp crewTeamCatchUpBrief) string {
	var b strings.Builder
	since := "24h"
	if brief.Period == "week" {
		since = "7d"
	}
	fmt.Fprintf(&b, "Distill shared Team memory (`%s`) for %s from verified shared Team activity (%s).\n\n", crewTeamMemoryFile, brief.TeamName, brief.Label)
	b.WriteString("Strict rules:\n")
	b.WriteString("- Use ONLY the admitted shared Team snapshot below (and optional silent history reads of listed readable chats via `messages action=history target=<address> requests=true since=" + since + "` — never send messages to teammates).\n")
	b.WriteString("- NEVER include secrets, tokens, keys, private `Only me` chats, personal `MEMORY.md` entries, or raw chat transcripts.\n")
	b.WriteString("- Save ONLY durable, team-wide facts that future work needs: architecture/codebase conventions, resolved root causes, service/module ownership, agreed decisions, and gotchas.\n")
	b.WriteString("- Merge into existing topics in `team/MEMORY.md` instead of duplicating; prune superseded or stale entries so the file stays concise (under 12 KB; 16 KB is the hard injection cap).\n")
	b.WriteString("- Use the reverse-chronological format (`# Team Memory`, then `## YYYY-MM-DD — Topic` with short **Summary**, **Details**, and **Source** bullets).\n")
	b.WriteString("- Write the updated file to `team/MEMORY.md` (only if durable facts changed) and reply with a concise 2-5 bullet changelog of what was added, updated, or pruned (or say \"No new durable Team facts to add\" if nothing changed).\n\n")

	if brief.Memory.Exists && strings.TrimSpace(brief.Memory.Content) != "" {
		existing := brief.Memory.Content
		if len(existing) > projectinstructions.TeamMemoryMaxBytes {
			existing = existing[:projectinstructions.TeamMemoryMaxBytes] + "\n...[truncated]..."
		}
		fmt.Fprintf(&b, "Current `%s` (%d bytes):\n```markdown\n%s\n```\n\n", crewTeamMemoryFile, brief.Memory.Bytes, strings.TrimSpace(existing))
	} else {
		fmt.Fprintf(&b, "Current `%s`: none yet (create it if durable Team facts are found below).\n\n", crewTeamMemoryFile)
	}

	// Reuse the already-admitted snapshot lines from catchUp.
	if idx := strings.Index(catchUp.Prompt, "Verified Team snapshot:"); idx >= 0 {
		b.WriteString(catchUp.Prompt[idx:])
	} else {
		b.WriteString("Verified Team snapshot:\n- No shared Team activity recorded in this window.\n")
	}
	return b.String()
}
