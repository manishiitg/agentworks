package server

import (
	"log"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// App groups in the left menu (#8041, owner-approved mockup 14 Dec): each app shows the agent, workflows and tables it
// uses, read from its saved links (dashboard_app_links.go). The server decides what an app uses; the menu lists those
// parts under the app and leaves linked workflows out of the Workflows section.

type crewAppUse struct {
	Agents    []appChoice       `json:"agents"`
	Workflows []string          `json:"workflows"`
	Tables    int               `json:"tables"`
	Online    *crewAppOnline    `json:"online,omitempty"`
	Schedules []crewAppSchedule `json:"schedules"`
	// CanMove: Move online is offered (the project's Team is on). Without a Team the app has nowhere online to go.
	CanMove bool `json:"can_move"`
}

// crewAppOnline is where a moved app now lives: the online project, the app's ID there and its link. The left menu
// shows the online app first and keeps this Mac copy behind it until the person removes it.
type crewAppOnline struct {
	Project   string `json:"project"`
	Dashboard string `json:"dashboard"`
	URL       string `json:"url,omitempty"`
}

func appOnlineKey(project, app string) string { return "online:" + project + ":" + app }

// recordAppOnline saves where a moved app went. A failed save only costs the merged row, so it is logged, not returned.
func recordAppOnline(project, app, online, dashboard, link string) {
	receipt, err := openAppReceipt(appOnlineKey(project, app))
	if err == nil {
		receipt.IDs = map[string]string{"project": online, "dashboard": dashboard, "url": link}
		err = receipt.save()
	}
	if err != nil {
		log.Printf("[APP_PUBLISH] event=online_recorded project=%q app=%q target=%q saved=false reason=receipt_unwritable", project, app, online)
		return
	}
	log.Printf("[APP_PUBLISH] event=online_recorded project=%q app=%q target=%q dashboard=%q saved=true", project, app, online, dashboard)
}

func readAppOnline(project, app string) *crewAppOnline {
	receipt, err := openAppReceipt(appOnlineKey(project, app))
	if err != nil || receipt.IDs["dashboard"] == "" {
		return nil
	}
	return &crewAppOnline{Project: receipt.IDs["project"], Dashboard: receipt.IDs["dashboard"], URL: receipt.IDs["url"]}
}

const crewAppUsesMax = 200

var crewAppUseID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// GET /api/crew-app-uses?crew_id=<project>&apps=<id,id,...>
func (api *StreamingAPI) handleCrewAppUses(w http.ResponseWriter, r *http.Request) {
	if api.projectActions == nil || api.projectActions.registry == nil {
		http.Error(w, "Project services are unavailable", 503)
		return
	}
	caller := GetUserIDFromContext(r.Context())
	claims := GetUserFromContext(r.Context())
	if caller == "" || claims == nil || userAccessForClaims(claims).Disabled {
		http.Error(w, "Sign in to open this project.", 401)
		return
	}
	profile, err := api.projectActions.registry.Resolve("work", 0, caller)
	if err != nil {
		http.Error(w, "Project is unavailable", 404)
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("crew_id"))
	project, err := resolveCrewProjectBinding(r.Context(), caller, profile, projectID, "")
	if err != nil {
		logOnChange("app_uses_refused:"+caller+":"+projectID, "[SIDEBAR] event=app_uses_refused project=%s user=%s reason=project_unavailable", projectID, caller)
		http.Error(w, "This project is unavailable. Open a project shared with you.", 403)
		return
	}
	root := project.Binding.WorkspacePath
	if isExternalCrewDirectCall(r.Context()) && !api.externalCrewReferenceAllowed(r.Context(), claims, root, false) {
		http.Error(w, "This project is outside the connection's access.", 403)
		return
	}
	// Behind the app_groups flag (#8043): off, there are no groups and the menu lists apps and workflows as before.
	if !featureflags.On("app_groups") {
		featureFlagRefused("app_groups", "app_uses")
		writeAIJSON(w, map[string]any{"apps": map[string]crewAppUse{}})
		return
	}
	var ids []string
	for _, id := range strings.Split(r.URL.Query().Get("apps"), ",") {
		if id = strings.TrimSpace(id); crewAppUseID.MatchString(id) && !appSelected(ids, id) && len(ids) < crewAppUsesMax {
			ids = append(ids, id)
		}
	}
	apps := map[string]crewAppUse{}
	var agentNames map[string]string
	canMove := IsLocalMode() && api.appMoveAllowed(r.Context(), projectID)
	saved := map[string]appLinks{}
	unlinked := map[string]string{}
	for _, id := range ids {
		links, file, e := readAppLinks(projectID, id)
		if e != nil {
			logOnChange("app_uses_unreadable:"+projectID+":"+id, "[SIDEBAR] event=app_group project=%s app=%s reason=links_unreadable", projectID, id)
			continue
		}
		saved[id] = links
		if !appLinksSaved(file) {
			unlinked[id] = file
		}
	}
	// Links are worked out where things change (an app, workflow or agent saved), never on this read (#8041). Apps never
	// linked before this server started get one queued run for the project.
	if _, started := appAutoLinkStarted.Load(canonicalCrewWorkspaceRoot(root)); len(unlinked) > 0 && !started {
		queueAppAutoLink(root, "first_read")
	}
	logOnChange("app_uses_unlinked:"+projectID, "[SIDEBAR] event=app_uses_read project=%s apps=%d unlinked=%d matched_on_read=0", projectID, len(ids), len(unlinked))
	schedules := api.appSchedules(r, claims, projectID, root, saved)
	for _, id := range ids {
		links, ok := saved[id]
		if !ok {
			continue
		}
		use := crewAppUse{Agents: []appChoice{}, Workflows: append([]string{}, links.Workflows...), Tables: len(links.Tables), Online: readAppOnline(projectID, id), CanMove: canMove, Schedules: schedules[id]}
		if len(links.Agents) > 0 && agentNames == nil {
			agentNames = map[string]string{}
			choices, e := appAgents(r.Context(), caller, dashboardTarget{Root: root, Kind: "crew", ID: projectID})
			if e != nil {
				logOnChange("app_uses_agents:"+projectID, "[SIDEBAR] event=app_group project=%s reason=agents_unavailable", projectID)
			}
			for _, c := range choices {
				agentNames[c.ID] = c.Name
			}
		}
		missing := 0
		for _, tab := range links.Agents {
			if name, ok := agentNames[tab]; ok {
				use.Agents = append(use.Agents, appChoice{tab, name})
			} else {
				missing++ // a linked chat that was deleted or is not visible to this person is left out
			}
		}
		sort.Strings(use.Workflows)
		apps[id] = use
		logOnChange("app_group:"+projectID+":"+id, "[SIDEBAR] event=app_group project=%s app=%s agents=%d agents_missing=%d workflows=%d tables=%d schedules=%d online=%t", projectID, id, len(use.Agents), missing, len(use.Workflows), use.Tables, len(use.Schedules), use.Online != nil)
	}
	// groups: the left menu shows one Apps section, a workflow without a page as its own app (owner, 16 Dec).
	// can_move: Move online 24/7 is offered for this project's apps, including those workflow-only ones.
	writeAIJSON(w, map[string]any{"apps": apps, "groups": true, "can_move": canMove})
}

// crewAppSchedule is one schedule shown under an app in the left menu (owner, 15 Dec 2026): its linked workflows'
// own schedules and any message schedule linked to the app. Clicking it opens the project's Schedules panel.
type crewAppSchedule struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Cron     string `json:"cron,omitempty"`
	Enabled  bool   `json:"enabled"`
	Workflow string `json:"workflow,omitempty"`
}

// appSchedules reads the schedules of the workflows and the message schedules the apps link. It reads only what is
// linked: each linked workflow's settings once, and the project's message schedules only when an app links one.
func (api *StreamingAPI) appSchedules(r *http.Request, claims *UserClaims, project, root string, apps map[string]appLinks) map[string][]crewAppSchedule {
	out := map[string][]crewAppSchedule{}
	ctx := r.Context()
	byWorkflow := map[string][]crewAppSchedule{}
	wanted := map[string]bool{}
	timers := false
	for _, l := range apps {
		for _, wf := range l.Workflows {
			wanted[wf] = true
		}
		timers = timers || len(l.Timers) > 0
	}
	if len(wanted) > 0 {
		for _, wf := range crewWorkflowsOf(root) {
			if !wanted[wf.ID] {
				continue
			}
			_, m := workflowAccessForWorkspacePath(ctx, claims, wf.Root)
			if m == nil {
				continue
			}
			for _, s := range m.Schedules {
				if s.ID == "" || s.ScheduleType == "webhook" || s.Webhook != nil {
					continue
				}
				byWorkflow[wf.ID] = append(byWorkflow[wf.ID], crewAppSchedule{ID: s.ID, Name: s.Name, Cron: s.CronExpression, Enabled: s.Enabled, Workflow: wf.ID})
			}
		}
	}
	messages := map[string]crewAppSchedule{}
	if timers && api.projectActions != nil {
		if jobs, err := api.projectActions.JobsForUserProject(ctx, claims.UserID, project); err == nil {
			for _, job := range jobs {
				s := job.Schedule
				messages[s.ID] = crewAppSchedule{ID: s.ID, Name: s.Name, Cron: s.CronExpression, Enabled: s.Enabled, Workflow: s.WorkflowID}
			}
		} else {
			logOnChange("app_schedules:"+project, "[SIDEBAR] event=app_schedules project=%s reason=schedules_unavailable", project)
		}
	}
	for id, l := range apps {
		seen := map[string]bool{}
		list := []crewAppSchedule{}
		for _, wf := range l.Workflows {
			for _, s := range byWorkflow[wf] {
				if !seen[s.ID] {
					seen[s.ID] = true
					list = append(list, s)
				}
			}
		}
		for _, t := range l.Timers {
			if s, ok := messages[t]; ok && !seen[t] {
				seen[t] = true
				list = append(list, s)
			}
		}
		out[id] = list
	}
	return out
}
