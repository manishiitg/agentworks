package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

// "What it runs" (#9057, owner 19 Dec 11:39): one list of everything an agent does, for the person whose agent it is:
// by itself (schedules, watchers, webhooks, workflows), the places it answers in, its apps and its skills. Share ›
// Slack & apps shows the same place rows. Every row comes from the saved jobs, so setup and status are one view.

type agentRun = apicontract.AgentRun

const agentRunSkillsShown = 12

// handleAgentRuns is GET and POST /sessions/{session_id}/agent-runs, always the caller's own chat. POST pauses or
// resumes one row and returns the list again.
func (api *StreamingAPI) handleAgentRuns(w http.ResponseWriter, r *http.Request) {
	session := mux.Vars(r)["session_id"]
	user := GetUserIDFromContext(r.Context())
	if !featureflags.On("online_agents_v1") {
		externalJSON(w, apicontract.AgentRunsResponse{Runs: []agentRun{}, Skills: []string{}})
		return
	}
	tab, ok := chatContextTabForSession(r.Context(), user, session)
	if !ok || tab.ProfileID != crewProfileID || api.projectActions == nil {
		logOnChange("agent_runs_refused|"+user+"|"+session, "[AGENT_RUNS] event=refused user=%s session=%s reason=not_own_chat", logUsernameForUserID(user), session)
		externalError(w, http.StatusNotFound, "chat_not_found", "Open your own agent to see what it runs.")
		return
	}
	out := api.agentRunsFor(r.Context(), user, tab)
	if r.Method == http.MethodPost {
		var in apicontract.AgentRunChange
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in) != nil || in.ID == "" {
			externalError(w, http.StatusBadRequest, "invalid_run", "Say which one to pause or resume.")
			return
		}
		at := -1
		for i := range out.Runs {
			if out.Runs[i].ID == in.ID && out.Runs[i].CanPause {
				at = i
			}
		}
		if at < 0 {
			log.Printf("[AGENT_RUNS] event=set_enabled agent=%s run=%s ok=false reason=not_listed", tab.Record.ConversationKey, in.ID)
			externalError(w, http.StatusNotFound, "run_not_found", "It is no longer set up on this agent. The list is up to date now.")
			return
		}
		if _, err := api.projectActions.SetEnabled(r.Context(), user, in.ID, in.Enabled); err != nil {
			log.Printf("[AGENT_RUNS] event=set_enabled agent=%s run=%s enabled=%t ok=false reason=%q", tab.Record.ConversationKey, in.ID, in.Enabled, err.Error())
			externalError(w, http.StatusConflict, "run_not_saved", err.Error())
			return
		}
		noteScheduleSummaryChange()
		publishCrewPanelChanged(crewResourceProjectID(tab.Record.ConversationKey))
		log.Printf("[AGENT_RUNS] event=set_enabled agent=%s run=%s kind=%s enabled=%t ok=true", tab.Record.ConversationKey, in.ID, out.Runs[at].Kind, in.Enabled)
		out = api.agentRunsFor(r.Context(), user, tab)
	}
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, out)
}

func (api *StreamingAPI) agentRunsFor(ctx context.Context, user string, tab chatContextTab) apicontract.AgentRunsResponse {
	key := tab.Record.ConversationKey
	project := crewResourceProjectID(key)
	out := apicontract.AgentRunsResponse{On: true, Runs: []agentRun{}, Skills: []string{}}

	_, binding, manifest, owner, err := api.projectActions.projectManifestAnyOwner(ctx, user, crewProfileID, project)
	if err != nil {
		logOnChange("agent_runs|"+key, "[AGENT_RUNS] event=list agent=%s outcome=failed reason=%q", key, err.Error())
		return out
	}
	// The default agent also has what belongs to the project: workflows, webhooks and jobs with no chat of their own.
	isDefault := key == project || key == strings.TrimSpace(manifest.DefaultAgentKey) || key == crewOwnerDefaultChatKey(project, user)

	seen := map[string]bool{}
	chats := scheduleProjectChatsCache{}
	runs := agentProfileRuntimeWorkspace(user, binding.WorkspacePath)
	for _, job := range api.agentRunJobs(ctx, user, project) {
		eff := job.Effective()
		if seen[job.ID()] || job.UserID != user || job.ProjectID != project || job.Profile.ID != crewProfileID || watcherKnownCompleted(job) {
			continue
		}
		chat := crewShareJobChatKey(job, eff)
		if chat != key && !(isDefault && (chat == "" || chat == project || eff.WorkflowID != "")) {
			continue
		}
		if cfg := eff.Condition; cfg != nil && (cfg.Once || cfg.Native()) {
			ledger, readErr := api.projectActions.conditionService().engine.Read(ctx, conditionKey(job))
			if readErr == nil && (ledger.Done || !ledger.CompletedAt.IsZero() || !ledger.OnceCompletedAt.IsZero()) {
				continue
			}
		}
		seen[job.ID()] = true
		out.Runs = append(out.Runs, api.agentRunRow(job, eff, api.projectActions.jobResponseWithChats(job, runs, chats)))
	}
	if isDefault && user == owner {
		out.Runs = append(out.Runs, agentRunProjectRows(api.projectActions.crewAutomationsByTab(ctx, user, project))...)
	}
	out.Runs = append(out.Runs, agentRunApps(ctx, project, binding.WorkspacePath, key)...)

	if inventory, skillErr := skills.DiscoverSkillsIn(getWorkspaceAPIURL(), binding.WorkspacePath); skillErr == nil {
		names := skills.ActiveProjectSkillNames(inventory)
		out.SkillsTotal = len(names)
		out.Skills = append(out.Skills, names[:min(len(names), agentRunSkillsShown)]...)
	}

	order := map[apicontract.AgentRunGroup]int{apicontract.AgentRunGroupSelf: 0, apicontract.AgentRunGroupPlace: 1, apicontract.AgentRunGroupApp: 2}
	sort.SliceStable(out.Runs, func(i, j int) bool { return order[out.Runs[i].Group] < order[out.Runs[j].Group] })
	counts, failed := map[apicontract.AgentRunGroup]int{}, 0
	for _, run := range out.Runs {
		counts[run.Group]++
		if run.Status == apicontract.AgentRunFailed {
			failed++
		}
	}
	logOnChange("agent_runs|"+key, "[AGENT_RUNS] event=list agent=%s default=%t self=%d places=%d apps=%d failed=%d skills=%d", key, isDefault, counts[apicontract.AgentRunGroupSelf], counts[apicontract.AgentRunGroupPlace], counts[apicontract.AgentRunGroupApp], failed, out.SkillsTotal)
	return out
}

// agentRunJobs are the person's own saved jobs in the project; a co-owner's live under the project owner's root.
func (api *StreamingAPI) agentRunJobs(ctx context.Context, user, project string) []productScheduleJob {
	jobs, err := api.projectActions.JobsForUserProject(ctx, user, project)
	if err != nil {
		log.Printf("[AGENT_RUNS] event=jobs project=%s user=%s outcome=failed reason=%q", project, logUsernameForUserID(user), err.Error())
	}
	if owner := ownerOfCrewProjectID(project); owner != "" && owner != user {
		if root := crewProjectRootByID(project); root != "" {
			if more, moreErr := api.projectActions.JobsForBuilderWorkspace(ctx, user, root); moreErr == nil {
				jobs = append(jobs, more...)
			}
		}
	}
	return jobs
}

func (api *StreamingAPI) agentRunRow(job productScheduleJob, eff productschedule.Schedule, resp ScheduledJobResponse) agentRun {
	run := agentRun{
		ID: job.ID(), Group: apicontract.AgentRunGroupSelf, Kind: "schedule", Title: agentRunTitle(eff.Name),
		When: crewTabTimingWords(resp), Enabled: resp.Enabled, CanPause: true, LastRunAt: resp.LastRunAt, NextRunAt: resp.NextRunAt,
	}
	switch resp.LastStatus {
	case "running":
		run.Status = apicontract.AgentRunRunning
	case "error":
		run.Status, run.Error = apicontract.AgentRunFailed, resp.LastError
	}
	if eff.WorkflowID != "" {
		run.Kind = "workflow"
	}
	cfg := eff.Condition
	// Set up from Share, so Share shows it, whatever the app.
	if service := crewShareTaggedService(eff.Name); service != "" && (cfg == nil || cfg.GitHubPR == nil) {
		run.Group, run.Service = apicontract.AgentRunGroupPlace, service
	}
	if cfg == nil {
		return run
	}
	run.Kind, run.NextRunAt = "watcher", nil
	switch {
	case cfg.WakesOnEvents():
		run.When = "when something happens"
	case cfg.CheckMode == "inbox":
		run.When = "when an email arrives"
	default:
		run.When = "checks " + run.When
	}
	if cfg.GitHubPR != nil {
		run.When = "until the pull request closes"
		return run // follows the owner's own pull request; nobody reaches the agent there
	}
	if cfg.PersonalGmail() {
		run.Group, run.Service = apicontract.AgentRunGroupPlace, "gmail"
	}
	wait := cfg.EffectiveReplyWait()
	if wait == nil {
		return run
	}
	if service := crewShareJobService(eff, time.Now()); service != "" {
		run.Group, run.Service = apicontract.AgentRunGroupPlace, service
	}
	label := strings.TrimSpace(wait.Label)
	if wait.Source == conditiontrigger.ReplySourceSlack {
		label = api.slackWatchDisplayLabel(job.UserID, wait)
	}
	if run.Group == apicontract.AgentRunGroupPlace {
		run.Title = agentRunPlaceTitle(run.Service, label)
		run.When = agentRunReplyWords(wait.EffectiveReplyMode())
	} else if label != "" {
		run.Title, run.When = "Waiting for a reply in "+label, "until someone replies"
	}
	return run
}

// agentRunTitle is a job's name as a person reads it, without Share's own tag.
func agentRunTitle(name string) string {
	name = strings.TrimSpace(name)
	if crewShareTaggedService(name) != "" {
		name = strings.TrimSpace(name[strings.IndexByte(name, ']')+1:])
	}
	return firstNonEmptyTrimmed(name, "Untitled")
}

func agentRunPlaceTitle(service, label string) string {
	place := "Slack"
	if service == "github" {
		place = "GitHub"
	}
	if label == "" {
		return "Answers in " + place
	}
	return "Answers in " + label + " in " + place
}

func agentRunReplyWords(mode string) string {
	switch mode {
	case conditiontrigger.ReplyModeObserve:
		return "reads only"
	case conditiontrigger.ReplyModeSafe:
		return "answers simple questions itself"
	case conditiontrigger.ReplyModeFull:
		return "answers by itself"
	}
	return "asks you before it replies"
}

// agentRunProjectRows are the rows with no job of their own: webhooks, and workflows run by hand.
func agentRunProjectRows(items []crewTabAutomation) []agentRun {
	var out []agentRun
	for i, item := range items {
		run := agentRun{ID: strings.ToLower(item.Kind) + ":" + strconv.Itoa(i), Group: apicontract.AgentRunGroupSelf, Title: item.Name, When: item.Line, Enabled: item.On}
		switch {
		case item.Kind == "Webhook":
			run.Kind = "webhook"
		case item.Kind == "Workflow" && item.Line == crewWorkflowByHand:
			run.Kind, run.Enabled = "workflow", true
		default:
			continue
		}
		out = append(out, run)
	}
	return out
}

// agentRunApps are the project's apps linked to this agent.
func agentRunApps(ctx context.Context, project, root, key string) []agentRun {
	tab, ok := strings.CutPrefix(key, project+codeChatSideMarker)
	if !ok || tab == "" {
		return nil
	}
	list, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: root, Action: "list"})
	if err != nil {
		log.Printf("[AGENT_RUNS] event=apps agent=%s outcome=failed reason=%q", key, err.Error())
		return nil
	}
	var out []agentRun
	for _, app := range list.Dashboards {
		if app.Artifact {
			continue
		}
		links, _, linkErr := readAppLinks(project, app.ID)
		if linkErr != nil || !appSelected(links.Agents, tab) {
			continue
		}
		run := agentRun{ID: "app:" + app.ID, Group: apicontract.AgentRunGroupApp, Kind: "app", Title: app.Title, Enabled: true, AppPath: app.DocumentPath, WorkspacePath: root}
		if app.UpdatedAt > 0 {
			at := time.Unix(app.UpdatedAt, 0).UTC()
			run.LastRunAt = &at
		}
		out = append(out, run)
	}
	return out
}
