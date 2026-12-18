package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"

	"path"
	"regexp"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	workflow "github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/agents/workflow/step_based_workflow"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspace"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

// A publication always targets a named project. The desktop binding identifies
// the Team, which can contain several independently administered projects.
type appPublishOptions struct {
	SourceProject string `json:"source_project,omitempty"`
	Placement     string `json:"placement,omitempty"`
	WorkflowOnly  bool   `json:"workflow_only,omitempty"`

	Roles map[string]string `json:"app_roles,omitempty"`

	Machine   bool   `json:"personal_machine,omitempty"`
	ReviewKey string `json:"review_key,omitempty"`

	appLinks
	Routes  map[string]string `json:"agent_routes,omitempty"`
	Online  string            `json:"online_project,omitempty"`
	Team    string            `json:"publish_team,omitempty"`
	Agent   string            `json:"online_agent,omitempty"`
	Release *appRelease       `json:"release,omitempty"`
	// NewProject names the online project that mode new_project makes for this app (#8041).
	NewProject string `json:"new_project_name,omitempty"`
	// Unlink lists IDs or names that link_app removes from the app's links (#8041).
	Unlink []string `json:"unlink,omitempty"`
}
type appRelease struct {
	Roles map[string]string

	Required    []string
	Functions   []crewFunctionSpec
	AgentRoutes map[string]string
	Assets      map[string][]byte
	Page        dashboards.Snapshot
	Tables      []appSeed
	Workflows   []appWorkflow
}

// Only a selected route key crosses projects, never a source conversation key.
func appWorkflowRoute(standalone bool, project, owner string, agents []string) string {
	if standalone {
		return "workflow"
	}
	if len(agents) == 1 {
		return agents[0]
	}
	if tab, ok := strings.CutPrefix(owner, project+codeChatSideMarker); ok && appSelected(agents, tab) {
		return tab
	}
	return ""
}

type appWorkflow struct {
	AgentRoute string `json:",omitempty"`
	Definition workflow.CrewScriptDefinition
	Files      map[string]string
}
type appChoice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type appPublishResult struct {
	Replayed bool `json:"already_published,omitempty"`
	DataKept bool `json:"online_data_preserved,omitempty"`
	// Local diagnostics only. Never accept stage or error text from a remote payload.
	stage          string
	SetupPending   bool              `json:"setup_pending,omitempty"`
	TimerWorkflows map[string]string `json:"timer_workflows,omitempty"`
	WorkflowRoutes map[string]string `json:"workflow_routes,omitempty"`

	Blocked   []string  `json:"blocked,omitempty"`
	ReviewKey string    `json:"review_key,omitempty"`
	Seeds     []appSeed `json:"table_review,omitempty"`
	Pending   []string  `json:"pending,omitempty"`
	Machine   bool      `json:"personal_machine,omitempty"`
	Saved     bool      `json:"saved,omitempty"`
	// OneStep: the app_groups flag (#8041) is on, so the dialog shows one summary with everything already chosen.
	OneStep bool `json:"one_step,omitempty"`
	// Unavailable counts Team projects left out of the picker because this person cannot add apps there.
	Unavailable int `json:"unavailable,omitempty"`

	Links       appLinks          `json:"links"`
	LocalAgents []appChoice       `json:"local_agents,omitempty"`
	Functions   []string          `json:"functions,omitempty"`
	Routes      map[string]string `json:"agent_routes,omitempty"`
	TimerAgents map[string]string `json:"timer_agents,omitempty"`
	Assets      []string          `json:"assets,omitempty"`
	Agents      []appChoice       `json:"agents,omitempty"`
	Projects    []appChoice       `json:"projects,omitempty"`
	Workflows   []appChoice       `json:"workflows,omitempty"`
	Timers      []appChoice       `json:"timers,omitempty"`
	Tables      []string          `json:"tables,omitempty"`
	Revision    string            `json:"revision,omitempty"`
	Target      string            `json:"target_revision,omitempty"`
	Audience    string            `json:"audience,omitempty"`
	Link        string            `json:"url,omitempty"`
	Moved       map[string]string `json:"moved,omitempty"`
}

func appReleaseID(team, project, id string) string {
	return fmt.Sprintf("app-%x", sha256.Sum256([]byte(team+"\x00"+project+"\x00"+id)))[:28]
}

func (api *StreamingAPI) publishLocalApp(r *http.Request, claims *UserClaims, t dashboardTarget, id, mode, revision, expected string, in appPublishOptions) (appPublishResult, error) {
	var out appPublishResult
	out.stage = "source_access"
	out.OneStep = featureflags.On("app_groups")
	ctx := r.Context()
	if !IsLocalMode() {
		return out, &appDestinationFailure{reason: "already_online", message: "This app is already online. Use Share to manage access here."}
	}
	if claims.UserID != GetDefaultUserID() || claims.Scope != "" || t.Kind != "crew" || !dashboardAuthoringAllowed(claims, &t) || !crewTeamClaims(claims, t.ID, true) || dashboardFileGuard(claims) != nil {
		return out, fmt.Errorf("Open the app as its builder in the local project")
	}
	if mode == "new_project" {
		out.stage = "new_project"
		if !out.OneStep {
			featureFlagRefused("app_groups", "app_new_project")
			return out, fmt.Errorf("Choose a connected Team project")
		}
		made, err := api.newAppProject(ctx, claims.UserID, t.ID, in.NewProject)
		if err != nil {
			return out, err
		}
		out.Projects = []appChoice{made}
		return out, nil
	}
	out.stage = "source_snapshot"
	var page dashboards.Snapshot
	workflowID, standalone := strings.CutPrefix(id, "workflow:")
	if standalone {
		if !crewMacTabID(workflowID) || (mode != "review" && mode != "publish") || len(in.Tables)+len(in.Agents)+len(in.Assets)+len(in.Functions)+len(in.Required) > 0 {
			return out, fmt.Errorf("Review one saved workflow and its own schedules")
		}
		in.Workflows = []string{workflowID}
	} else {
		src, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: t.Root, Action: "get", ID: id, Edit: true})
		if err != nil || src.Snapshot == nil || src.Dashboard == nil || src.Snapshot.Artifact {
			return out, fmt.Errorf("Select a saved project app. Use Team sharing for an Artifact")
		}
		page = *src.Snapshot
		out.Revision = src.Dashboard.Revision
	}
	unlock := lockPublication("publish-timers:" + t.ID)
	defer unlock()
	out.stage = "schedule_receipt"
	timers, err := openAppReceipt("timers:" + t.ID)
	if err != nil {
		return out, err
	}
	localOnly := mode == "links" || mode == "save_links"
	if !localOnly && mode != "review" && mode != "publish" {
		return out, fmt.Errorf("Choose links, save_links, review or publish")
	}
	links, file, e := readAppLinks(t.ID, id)
	if e != nil {
		return out, e
	}
	var dest appPublishResult
	var request map[string]any
	var routes *appReceipt
	var conn desktopConnection
	var team, connection, localUser, destID string
	if !localOnly {
		localUser = claims.UserID
		var target string
		out.stage = "destination_lookup"
		conn, team, target, err = api.appDestination(ctx, localUser, t.ID, in.Online, in.Placement, &out)
		if err != nil {
			return out, err
		}
		if target == "" {
			if mode == "publish" {
				return out, fmt.Errorf("Select a destination")
			}
			out.Revision = ""
			return out, nil
		}
		connection = conn.ID
		in.Online = target
		out.Machine = conn.Kind == desktopConnectionKindSSH
		namespace := team
		if out.Machine {
			namespace = "machine:" + connection
		}
		destID = appReleaseID(namespace, t.ID, id)
		request = map[string]any{"workflow_only": standalone, "action": "receive_app", "online_project": target, "publish_team": team, "dashboard_id": destID, "personal_machine": out.Machine}
		if !standalone && !out.Machine {
			request["source_project"] = t.ID
			request["workflows"] = links.Workflows
		}
		out.stage = "remote_review"
		if err = crewTeamRemoteJSON(ctx, localUser, conn, "POST", "/api/dashboards", request, &dest); err != nil {
			return out, err
		}
		if dest.ReviewKey == "" || out.Machine != dest.Machine {
			return out, fmt.Errorf("Update AgentWorks at the destination before sending the app")
		}
		request["review_key"] = dest.ReviewKey
		out.stage = "route_receipt"
		routes, err = openAppReceipt("routes:" + connection + ":" + team + ":" + in.Online + ":" + destID)
		if err != nil {
			return out, err
		}
		out.Routes = routes.IDs
	}
	out.Target, out.Audience = dest.Target, dest.Audience
	out.Agents = dest.Agents
	publishing := mode == "publish"
	out.stage = "revision_check"
	reviewed := appReviewSnapshot{
		Source:      appDigest([]any{localUser, t.ID, id, links}),
		Destination: appDigest([]any{connection, conn.User.ID, team, in.Online, destID}),
		Audience:    dest.ReviewKey, Revision: out.Revision, Target: dest.Target,
	}
	fingerprint := appDigest(in)
	if publishing && !standalone && routes.Confirmed.replay(reviewed, fingerprint, revision, expected, dest, &out) {
		log.Printf("[APP_PUBLISH] event=already_published project=%q target=%q app=%q", t.ID, in.Online, id)
		return out, nil
	}
	out.stage = "dependencies"
	out.Links = links
	teamApp := !localOnly && !standalone && !out.Machine
	out.LocalAgents, err = appAgents(ctx, claims.UserID, t)
	if err != nil {
		return out, err
	}
	out.TimerAgents = map[string]string{}
	out.TimerWorkflows = map[string]string{}
	release := appRelease{Required: in.Required, Page: page}
	out.Functions, release.Functions, err = appFunctionSpecs(ctx, t, claims.UserID, in.Functions)
	if err != nil {
		return out, err
	}
	if dest.Target != "" {
		out.Links.Tables = nil
	}

	client := api.reportPreviewWorkspaceClient(ctx, claims, t.Root)
	out.Assets = appAssets(release.Page.Files)
	if publishing {
		release.Assets = map[string][]byte{}
		for _, name := range in.Assets {
			if !appSelected(out.Assets, name) {
				return out, fmt.Errorf("Review referenced assets again")
			}
			data, e := client.DownloadFile(ctx, t.Root+"/"+name)
			if e != nil {
				return out, fmt.Errorf("Cannot load a selected asset")
			}
			release.Assets[name] = data
		}
	}
	db := path.Join(t.Root, "db/db.sqlite")
	if dest.Target == "" && !standalone {
		rows, e := client.QueryAuthorizedWorkflowDB(ctx, workspace.QueryWorkflowDBParams{DBPath: db, SQL: "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name", MaxRows: 500})
		if e == nil {
			for _, row := range rows.Rows {
				if name, ok := row["name"].(string); ok && appSQLName.MatchString(name) {
					out.Tables = append(out.Tables, name)
				}
			}
		}
		if !localOnly && len(in.Tables) > 0 {
			release.Tables, err = appTableSnapshot(ctx, client, db, out.Tables, in.Tables)
			if err != nil {
				return out, err
			}
		}
	} else if len(in.Tables) > 0 && publishing {
		return out, fmt.Errorf("An app already exists here. Check the online copy first. To update it, review and publish without tables; online data stays in place")
	}
	if !localOnly {
		out.DataKept = dest.Target != "" && !standalone
		if !publishing {
			out.Seeds = release.Tables
		}
	}
	out.stage = "workflow_review"
	for _, wf := range crewWorkflowsOf(t.Root) {
		if standalone && wf.ID != workflowID {
			continue
		}
		def, e := readCrewScript(ctx, wf.Root)
		if e != nil || def == nil {
			continue
		}
		out.Workflows = append(out.Workflows, appChoice{wf.ID, def.Name})
		if (!publishing && !standalone) || !appSelected(in.Workflows, wf.ID) {
			continue
		}
		if _, _, e := crewWorkflowCopySource(ctx, claims, wf.ID); e != nil {
			return out, e
		}
		item := appWorkflow{AgentRoute: appWorkflowRoute(standalone, t.ID, wf.LinkedAgent, in.Agents), Definition: *def, Files: map[string]string{}}
		dir := path.Join(wf.Root, "code")
		paths, e := listWorkspaceFilesRecursive(ctx, dir)
		if e != nil {
			return out, e
		}
		for _, p := range paths {
			name := strings.TrimPrefix(p, dir+"/")
			if name == "script.json" || !crewScriptEditableFile(name) {
				continue
			}
			text, ok, e := readFileFromWorkspace(ctx, dir+"/"+name)
			if e != nil || !ok {
				return out, fmt.Errorf("Could not read workflow source")
			}
			item.Files[name] = text
		}
		release.Workflows = append(release.Workflows, item)
	}
	if standalone {
		if len(release.Workflows) != 1 {
			return out, fmt.Errorf("Choose a Python workflow in this project")
		}
		selectedWorkflow := release.Workflows[0]
		if len(selectedWorkflow.Definition.Secrets) > 0 {
			return out, fmt.Errorf("This workflow requires secrets. Set it up at the destination instead; no keys were moved")
		}
		out.Revision = appDigest(selectedWorkflow)
		reviewed.Revision = out.Revision
		out.Links = appLinks{Workflows: []string{workflowID}}
		release.Page.Title = selectedWorkflow.Definition.Name
		out.LocalAgents = nil
		out.Functions = nil
	}
	if !localOnly {
		out.ReviewKey = reviewed.key(release.Tables)
		if publishing {
			out.stage = "revision_check"
			if err := reviewed.check(in.ReviewKey, revision, expected, release.Tables); err != nil {
				return out, err
			}
			// Only the matched snapshot may supply the destination compare-and-swap.
			expected = reviewed.Target
		}
	}
	out.stage = "schedule_review"
	jobs, e := api.projectActions.JobsForUserProject(ctx, claims.UserID, t.ID)
	if e != nil {
		return out, fmt.Errorf("Could not check local schedules")
	}
	// Workflow-owned clocks are not returned by JobsForUserProject.
	roots := map[string]string{}
	if !standalone && !out.Machine {
		seen := map[string]bool{}
		for _, job := range jobs {
			seen[job.Schedule.ID] = true
		}
		for _, wf := range crewWorkflowsOf(t.Root) {
			if !appSelected(appChoiceIDs(out.Workflows), wf.ID) {
				continue
			}
			level, m := workflowAccessForWorkspacePath(ctx, claims, wf.Root)
			if level != WorkflowAccessOwner || m == nil || m.CreatedBy != claims.UserID {
				continue
			}
			for _, clock := range m.Schedules {
				if clock.RunAs != claims.UserID || clock.ScheduleType == "webhook" {
					continue
				}
				timer, ok := appWorkflowTimer(wf.ID, clock, time.Now())
				if !ok {
					log.Printf("[APP_PUBLISH] event=timer_skipped workflow=%q schedule=%q reason=unsupported_clock_or_input", wf.ID, clock.ID)
					continue
				}
				if seen[timer.ID] {
					return out, fmt.Errorf("Two schedules have the same ID. Review the project schedules")
				}
				seen[timer.ID] = true
				roots[timer.ID] = wf.Root
				jobs = append(jobs, productScheduleJob{Schedule: timer})
			}
		}
	}
	selected := []productScheduleJob{}
	for _, job := range jobs {
		s := job.Schedule
		if standalone && s.WorkflowID != workflowID {
			continue
		}
		if receipt, already := timers.IDs[s.ID]; already {
			if strings.HasPrefix(receipt, "pending:") && appSelected(links.Timers, s.ID) {
				out.Pending = append(out.Pending, s.Name)
			}
			for i, v := range out.Links.Timers {
				if v == s.ID {
					out.Links.Timers = append(out.Links.Timers[:i], out.Links.Timers[i+1:]...)
					break
				}
			}
			continue
		}
		if roots[s.ID] == "" && (job.UserID != claims.UserID || job.ProjectID != t.ID || job.Profile.ID != crewProfileID || (s.RunAs != "" && s.RunAs != claims.UserID)) {
			continue
		}
		if _, ok := appTimerRequest(s, time.Now(), s.WorkflowID); !ok {
			continue
		}
		if s.WorkflowID != "" {
			if !appSelected(appChoiceIDs(out.Workflows), s.WorkflowID) {
				continue
			}
			out.TimerWorkflows[s.ID] = s.WorkflowID
			if roots[s.ID] != "" && appSelected(links.Workflows, s.WorkflowID) && !appSelected(out.Links.Timers, s.ID) {
				out.Links.Timers = append(out.Links.Timers, s.ID)
			}
		} else if tab, ok := strings.CutPrefix(scheduleChatKey(job), t.ID+codeChatSideMarker); ok && appSelected(appChoiceIDs(out.LocalAgents), tab) {
			out.TimerAgents[s.ID] = tab
		}
		out.Timers = append(out.Timers, appChoice{s.ID, s.Name})
		if appSelected(in.Timers, s.ID) {
			selected = append(selected, job)
		}
	}
	if teamApp {
		selection, phase := out.Links, "review"
		if publishing {
			selection, phase = in.appLinks, "publish"
		}
		log.Printf("[APP_PUBLISH] event=links_selected project=%q target=%q app=%q phase=%s workflows=%d agents=%d timers=%d tables=%d assets=%d functions=%d required_functions=%d",
			t.ID, in.Online, id, phase, len(selection.Workflows), len(selection.Agents), len(selection.Timers), len(selection.Tables), len(selection.Assets), len(selection.Functions), len(selection.Required))
	}
	out.stage = "link_validation"
	if mode == "save_links" || publishing {
		for _, id := range in.Timers {
			if wf := out.TimerWorkflows[id]; wf != "" && !appSelected(in.Workflows, wf) {
				return out, fmt.Errorf("Select the workflow for each workflow schedule")
			}
		}
	}
	if mode == "save_links" {
		log.Printf("[APP_PUBLISH] event=links_requested project=%q app=%q workflows=%d functions=%d agents=%d timers=%d tables=%d assets=%d", t.ID, id, len(in.Workflows), len(in.Required)+len(in.Functions), len(in.Agents), len(in.Timers), len(in.Tables), len(in.Assets))
		if revision != out.Revision {
			return out, fmt.Errorf("App changed. Open app links again")
		}
		if e := in.appLinks.check(out); e != nil {
			return out, e
		}
		out.Links = in.appLinks
		if e := saveLinkedApp(file, in.appLinks); e != nil {
			return out, e
		}
		// The left menu re-reads app groups on a report change, so new links show at once (#8041).
		publishReportChanged(t.Root)
		return out, nil
	}
	if !publishing {
		return out, nil
	}
	if len(selected) != len(in.Timers) || len(release.Workflows) != len(in.Workflows) {
		return out, fmt.Errorf("A selected dependency changed. Review the app again")
	}
	if e := in.appLinks.check(out); e != nil {
		return out, e
	}
	release.AgentRoutes = map[string]string{}
	release.Roles = map[string]string{}
	out.stage = "agent_mapping"
	for _, id := range in.Agents {
		if in.Routes[id] == "new:"+id {
			if strings.TrimSpace(in.Roles[id]) == "" {
				return out, fmt.Errorf("Describe the new app agent")
			}
			release.Roles[id] = in.Roles[id]
		} else if !appSelected(appChoiceIDs(out.Agents), in.Routes[id]) {
			return out, fmt.Errorf("Match each linked agent to an online agent")
		}
		release.AgentRoutes[id] = in.Routes[id]
	}
	if standalone {
		release.AgentRoutes["workflow"] = "new:workflow"
		release.Roles["workflow"] = "Maintain this workflow. Check its code, inputs and dependencies. Flag missing setup rather than changing access or sending credentials."
	}
	recipient := func(id string) string {
		if out.TimerWorkflows[id] != "" {
			return ""
		}
		if v := in.Routes["timer:"+id]; v != "" && !strings.HasPrefix(v, "new:") {
			return v
		}
		if v := release.AgentRoutes[out.TimerAgents[id]]; v != "" {
			return v
		}
		return in.Agent
	}
	for _, id := range in.Timers {
		if out.TimerWorkflows[id] == "" && recipient(id) != "new:"+out.TimerAgents[id] && !appSelected(appChoiceIDs(out.Agents), recipient(id)) {
			return out, fmt.Errorf("Choose a recipient for each scheduled message")
		}
	}
	request["release"], request["expected_revision"] = release, expected
	raw, _ := json.Marshal(request)
	if len(raw) > 16<<20 {
		return out, fmt.Errorf("The release exceeds 16 MiB. Move larger data separately first")
	}
	ctx = context.WithValue(ctx, crewTeamTimeoutKey{}, 3*time.Minute)
	dest = appPublishResult{}
	out.stage = "remote_install"
	if err = crewTeamRemoteJSON(ctx, localUser, conn, "POST", "/api/dashboards", request, &dest); err != nil {
		return out, err
	}
	if dest.Target == "" || (!dest.Saved && !dest.SetupPending) || dest.Machine != out.Machine || (!standalone && !out.Machine && dest.Link == "") {
		return out, fmt.Errorf("The server did not confirm the app. Check the destination before retrying")
	}

	out.Target, out.Link = dest.Target, dest.Link
	release.AgentRoutes = dest.Routes
	out.Routes = dest.Routes
	out.WorkflowRoutes = dest.WorkflowRoutes
	routes.Confirmed = nil
	routes.IDs = dest.Routes
	if routes.IDs == nil {
		routes.IDs = map[string]string{}
	}
	out.stage = "route_save"
	if e := routes.save(); e != nil {
		return out, e
	}
	if teamApp {
		// Where the app now lives online, so the left menu puts the Mac copy behind the online one (#8041).
		recordAppOnline(t.ID, id, in.Online, destID, dest.Link)
		picked := "chosen"
		if len(out.Projects) <= 1 {
			picked = "auto"
		}
		// team_off is always false here: with the Team off appDestination refuses with reason=team_off before this point.
		log.Printf("[APP_GROUPS] event=moved project=%q app=%q target=%q picked=%s team_off=false one_step=%t setup_pending=%t workflows=%d agents=%d timers=%d tables=%d assets=%d functions=%d",
			t.ID, id, in.Online, picked, out.OneStep, dest.SetupPending, len(in.Workflows), len(in.Agents), len(selected), len(in.Tables), len(in.Assets), len(in.Functions))
	}
	// The remote receipt confirms installation, not readiness. Never stage timers here.
	if dest.SetupPending {
		out.Saved, out.SetupPending = true, true
		log.Printf("[APP_PUBLISH] event=setup_pending project=%q target=%q app=%q schedules_kept=%d reason=turn_timeout", t.ID, in.Online, id, len(selected))
		return out, nil
	}
	out.Moved = map[string]string{}
	out.stage = "schedule_handoff"
	for _, job := range selected {
		if job.Schedule.WorkflowID != "" && dest.WorkflowRoutes[job.Schedule.WorkflowID] == "" {
			return out, fmt.Errorf("Missing workflow at destination. Schedules stayed on this Mac")
		}
		if job.Schedule.WorkflowID == "" && recipient(job.Schedule.ID) == "" {
			return out, fmt.Errorf("Missing agent at destination. Schedules stayed on this Mac")
		}
	}
	for _, job := range selected {
		// Persist intent before the remote call. A lost response must never blindly start a second timer.
		timers.IDs[job.Schedule.ID] = "pending:" + connection + ":" + team + ":" + in.Online + ":" + recipient(job.Schedule.ID)
		if e := timers.save(); e != nil {
			return out, e
		}
		online, e := stageAppTimer(ctx, claims.UserID, conn, in.Online, recipient(job.Schedule.ID), dest.WorkflowRoutes[job.Schedule.WorkflowID], job.Schedule, func() bool {
			if root := roots[job.Schedule.ID]; root != "" {
				return api.pauseAppWorkflowTimer(r, root, job.Schedule.ID)
			}
			paused, e := api.projectActions.SetEnabled(ctx, claims.UserID, job.ID(), false)
			return e == nil && !paused.Schedule.Enabled
		})
		if e != nil {
			return out, fmt.Errorf("App saved. Check online schedules before retrying. %w", e)
		}
		timers.IDs[job.Schedule.ID] = connection + ":" + team + ":" + in.Online + ":" + recipient(job.Schedule.ID) + ":" + online
		if e := timers.save(); e != nil {
			return out, e
		}
		out.Moved[job.Schedule.ID] = online
	}
	if !standalone {
		routes.Confirmed = &appPublishConfirmation{Snapshot: reviewed, Request: fingerprint, Installed: out.Target, Link: out.Link, Moved: out.Moved, WorkflowRoutes: out.WorkflowRoutes}
		if err := routes.save(); err != nil {
			return out, fmt.Errorf("Installed online but the confirmation could not be saved. Check the online app before retrying")
		}
	}
	out.Saved = true
	return out, nil
}
func appSelected(values []string, id string) bool {
	for _, v := range values {
		if v == id {
			return true
		}
	}
	return false
}

func (api *StreamingAPI) receiveOnlineApp(r *http.Request, c *UserClaims, id, expected string, in appPublishOptions) (appPublishResult, error) {
	var out appPublishResult
	ctx := r.Context()
	var team crewTeam
	out.stage = "receiver_access"
	if c.Scope != "" || !regexp.MustCompile("^app-[0-9a-f]{24}$").MatchString(id) {
		return out, fmt.Errorf("Use your signed-in server account")
	}
	if in.Machine {
		if in.Team != "" || !machineContinuationAllowed(c, in.Online) || c.UserID != GetDefaultUserID() {
			return out, fmt.Errorf("Choose your own signed-in dev box project")
		}
		out.Machine = true
	} else {
		if IsLocalMode() || c.AccessToken != nil || !crewTeamClaims(c, in.Team, false) {
			return out, fmt.Errorf("Use your signed-in server account")
		}
		var e error
		team, e = readCrewTeam(in.Team)
		if e != nil || team.ProjectID != in.Team {
			return out, fmt.Errorf("Choose a server project belonging to this Team")
		}
	}
	t, stage, e := api.checkShareDestination(ctx, c, team, in.Online)
	out.stage = stage
	if e != nil {
		return out, e
	}
	out.Audience, out.ReviewKey = appAudience(t, c.UserID)
	out.Agents, e = appAgents(ctx, c.UserID, t)
	if e != nil {
		return out, e
	}
	unlock := lockPublication("app:" + t.ID)
	defer unlock()
	out.stage = "target_review"
	list, e := dashboardWorkspaceRequest(ctx, dashboards.Request{Action: "list", Root: t.Root, Edit: true})
	if e != nil {
		return out, e
	}
	for _, d := range list.Dashboards {
		if d.ID == id {
			if d.Artifact || !d.Managed {
				return out, fmt.Errorf("App ID already used")
			}
			out.Target = d.Revision
		}
	}
	out.stage = "release_receipt"
	receipt, e := openAppReceipt("release:" + t.ID + ":" + id)
	if e != nil {
		return out, e
	}
	rel := in.Release
	if in.WorkflowOnly {
		if out.Target != "" {
			return out, fmt.Errorf("The destination ID belongs to an app")
		}
		out.Target = receipt.Revision
		if rel != nil && (len(rel.Workflows) != 1 || len(rel.Page.Files)+len(rel.Assets)+len(rel.Tables)+len(rel.Functions)+len(rel.Required) > 0 || len(rel.AgentRoutes) != 1 || rel.AgentRoutes["workflow"] != "new:workflow") {
			return out, fmt.Errorf("Choose one workflow and its setup agent")
		}
	}
	// A saved standalone workflow and its app share an identity, never a name match.
	// Verify the destination still exists before skipping it.
	if !in.WorkflowOnly && !in.Machine && in.SourceProject != "" {
		live := map[string]bool{}
		for _, wf := range crewWorkflowsOf(t.Root) {
			live[wf.ID] = true
		}
		out.WorkflowRoutes = map[string]string{}
		for _, src := range in.Workflows {
			if !crewMacTabID(src) {
				return out, fmt.Errorf("Invalid workflow link")
			}
			prior, err := openAppReceipt(workflowReceiptKey(t.ID, in.Team, in.SourceProject, src))
			if err != nil {
				return out, err
			}
			remote := receipt.IDs[src]
			if !live[remote] {
				remote = prior.IDs[src]
			}
			if live[remote] {
				receipt.IDs[src] = remote
				out.WorkflowRoutes[src] = remote
			} else {
				delete(receipt.IDs, src)
			}
		}
		out.ReviewKey = appDigest([]any{out.ReviewKey, in.Workflows, out.WorkflowRoutes})
	}
	if rel == nil {
		return out, nil
	}
	out.stage = "review_validation"
	if expected != out.Target || rel.Page.Artifact || (!in.WorkflowOnly && len(rel.Page.Files) == 0) {
		return out, fmt.Errorf("Review the latest app version before publishing")
	}
	if in.ReviewKey != out.ReviewKey {
		return out, fmt.Errorf("The audience changed. Review again")
	}
	if expected != "" && receipt.Revision != "" && expected != receipt.Revision {
		return out, fmt.Errorf("The app was edited online. Resolve those changes before republishing")
	}
	out.stage = "release_validation"
	req := dashboards.Request{Root: t.Root, Action: "create", ID: id, Title: rel.Page.Title, Description: rel.Page.Description, Icon: rel.Page.Icon, Image: rel.Page.Image, Files: rel.Page.Files, Edit: true}
	if expected != "" && !in.WorkflowOnly {
		if len(rel.Tables) > 0 {
			return out, fmt.Errorf("An update cannot replace online data")
		}
		prev, e := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: t.Root, Action: "get", ID: id, Edit: true})
		if e != nil || prev.Snapshot == nil {
			return out, fmt.Errorf("Cannot read online revision")
		}
		req.Action, req.ExpectedRevision = "update", expected
		for k := range prev.Snapshot.Files {
			if _, ok := req.Files[k]; !ok {
				req.Remove = append(req.Remove, k)
			}
		}
	}
	if len(rel.Required) > 0 {
		funcs, e := readCrewFunctions(ctx, appFunctionTarget(t, c.UserID))
		if e != nil {
			return out, e
		}
		for _, name := range rel.Required {
			if _, exists := findCrewFunction(funcs, name); !exists {
				return out, fmt.Errorf("Set up the required function %s in the online project first", name)
			}
		}
	}
	for local, remote := range rel.AgentRoutes {
		if remote == "new:"+local && strings.TrimSpace(rel.Roles[local]) != "" {
			continue
		}
		if local == "" || !appSelected(appChoiceIDs(out.Agents), remote) {
			return out, fmt.Errorf("Review the online agent matches")
		}
	}
	var onlineWorkflows []string
	for _, wf := range crewWorkflowsOf(t.Root) {
		onlineWorkflows = append(onlineWorkflows, wf.ID)
	}
	for _, wf := range rel.Workflows {
		if old := receipt.IDs[wf.Definition.ID]; old != "" && !appSelected(onlineWorkflows, old) {
			return out, fmt.Errorf("Linked online workflow is missing")
		}
		if len(wf.Definition.Secrets) > 0 {
			return out, fmt.Errorf("Set up workflows requiring secrets in the online project before publishing")
		}
		if wf.Definition.ID == "" || wf.Definition.Name == "" {
			return out, fmt.Errorf("Missing workflow identity")
		}
		for name := range wf.Files {
			if name == "script.json" || !crewScriptEditableFile(name) {
				return out, fmt.Errorf("Invalid workflow source path")
			}
		}
	}
	paths := appAssets(req.Files)
	for name := range rel.Assets {
		if !appSelected(paths, name) {
			return out, fmt.Errorf("Only referenced assets may be transferred")
		}
	}
	for _, name := range paths {
		if _, sent := rel.Assets[name]; !sent && receipt.IDs[name] == "" {
			return out, fmt.Errorf("Select required asset %s", name)
		}
	}
	out.stage = "agent_setup"
	for local, remote := range rel.AgentRoutes {
		if remote == "new:"+local {
			tab, err := api.appAgent(r, c, t, id, local, rel.Page.Title, rel.Roles[local], out.Agents)
			if err != nil {
				return out, err
			}
			rel.AgentRoutes[local] = tab
		}
	}
	out.Routes = rel.AgentRoutes
	out.stage = "table_import"
	if len(rel.Tables) > 0 {
		ops, e := appSeedStatements(rel.Tables)
		if e != nil {
			return out, e
		}
		client := api.reportPreviewWorkspaceClient(ctx, c, t.Root)
		if _, e = client.InitializeWorkflowDB(ctx, workspace.InitializeWorkflowDBParams{DBPath: path.Join(t.Root, "db/db.sqlite")}); e != nil {
			return out, fmt.Errorf("Could not initialize online project data")
		}
		if _, e = client.MutateAuthorizedWorkflowDB(ctx, workspace.MutateWorkflowDBParams{DBPath: path.Join(t.Root, "db/db.sqlite"), Statements: ops}); e != nil {
			return out, fmt.Errorf("Could not create the selected tables. Existing tables cannot be replaced. Check the project database before retrying")
		}
	}
	out.stage = "workflow_import"
	for _, wf := range rel.Workflows {
		old := wf.Definition.ID
		if out.WorkflowRoutes[old] != "" {
			continue
		}
		linked := ""
		if tab := rel.AgentRoutes[wf.AgentRoute]; wf.AgentRoute != "" && tab != "" {
			linked = t.ID + codeChatSideMarker + tab
		}
		var created crewExecutableBinding
		if existing := receipt.IDs[old]; existing != "" {
			for _, v := range crewWorkflowsOf(t.Root) {
				if v.ID == existing {
					created = v
					break
				}
			}
			if created.ID == "" {
				return out, fmt.Errorf("Online workflow not found")
			}
			// Repair earlier imports, but keep a destination owner's explicit choice.
			if created.LinkedAgent == "" && linked != "" {
				body := map[string]string{"id": created.ID, "linked_agent": linked}
				if e = crewPanelRead(r, api.handleCrewExecutables, "PATCH", "/api/crew-executables", nil, url.Values{"crew_id": {t.ID}}, body, &created); e != nil {
					return out, fmt.Errorf("Could not link the workflow. Choose its agent in the destination project")
				}

			}
		} else {
			body := map[string]string{"name": wf.Definition.Name, "description": wf.Definition.Description, "kind": "script", "linked_agent": linked}
			if e = crewPanelRead(r, api.handleCrewExecutables, "POST", "/api/crew-executables", nil, url.Values{"crew_id": {t.ID}}, body, &created); e != nil || created.ID == "" {
				return out, fmt.Errorf("Could not create online workflow. Check the destination for existing names and earlier imports")
			}
		}
		reason := "mapped"
		if linked == "" {
			reason = "no_selected_owner"
		}
		if created.LinkedAgent != "" && created.LinkedAgent != linked {
			reason = "existing_owner"
		}
		log.Printf("[APP_PUBLISH] event=workflow_agent project=%q workflow=%q linked_agent=%q reason=%s", t.ID, created.ID, created.LinkedAgent, reason)
		for name, text := range wf.Files {
			if e = writeCrewScriptFile(ctx, &created, name, text); e != nil {
				return out, e
			}
		}
		wf.Definition.ID = created.ID
		if e = saveCrewScriptDefinition(ctx, &created, &wf.Definition, nil); e != nil {
			return out, e
		}
		if out.WorkflowRoutes == nil {
			out.WorkflowRoutes = map[string]string{}
		}
		out.WorkflowRoutes[old] = created.ID
		receipt.IDs[old] = created.ID
		if !in.WorkflowOnly && !in.Machine && in.SourceProject != "" {
			prior, err := openAppReceipt(workflowReceiptKey(t.ID, in.Team, in.SourceProject, old))
			if err != nil {
				return out, err
			}
			prior.IDs[old] = created.ID
			prior.Revision = appDigest(wf)
			if err = prior.save(); err != nil {
				return out, err
			}
		}
		if e = receipt.save(); e != nil {
			return out, e
		}
	}
	if in.WorkflowOnly {
		wf := rel.Workflows[0]
		installed := out.WorkflowRoutes[wf.Definition.ID]
		receipt.Revision = appDigest(wf)
		out.Target = receipt.Revision
		if e = receipt.save(); e != nil {
			return out, e
		}
		if e = api.checkAppAgent(ctx, c.UserID, t.ID, id, out.Routes["workflow"], installed); e != nil {
			if e == context.DeadlineExceeded {
				out.SetupPending = true
				return out, nil
			}
			return out, e
		}
		out.Saved = true
		log.Printf("[APP_PUBLISH] event=workflow_checked project=%s workflow=%s", t.ID, installed)
		return out, nil
	}
	out.stage = "asset_import"
	client := api.reportPreviewWorkspaceClient(ctx, c, t.Root)
	for name, data := range rel.Assets {
		filename := fmt.Sprintf("%x-%s", sha256.Sum256(data), path.Base(name))
		folder := path.Join(t.Root, "db/assets", id)
		if receipt.IDs[name] == strings.TrimPrefix(folder+"/"+filename, t.Root+"/") {
			continue
		}
		actual, e := client.UploadBinary(ctx, folder, filename, data)
		if e != nil {
			return out, fmt.Errorf("Could not upload asset %s", name)
		}
		receipt.IDs[name] = strings.TrimPrefix(actual, t.Root+"/")
	}
	if e = installAppFunctions(ctx, t, c, rel.Functions, receipt); e != nil {
		return out, e
	}
	replaceAppReferences(req.Files, receipt.IDs)
	for name, text := range req.Files {
		req.Files[name] = remapAgentIDs(text, rel.AgentRoutes)
	}
	out.stage = "app_save"
	saved, e := dashboardWorkspaceRequest(ctx, req)
	if e != nil || saved.Dashboard == nil {
		return out, fmt.Errorf("Could not save the app. Check imported dependencies before retrying")
	}
	out.Target = saved.Dashboard.Revision
	receipt.Revision = out.Target
	if e = receipt.save(); e != nil {
		return out, e
	}
	var check struct {
		Valid bool `json:"valid"`
	}
	out.stage = "app_validation"
	validation, e := api.dashboardValidation(ctx, c, t, saved.ResolvedPath)
	if e != nil || json.Unmarshal([]byte(validation), &check) != nil || !check.Valid {
		return out, fmt.Errorf("Saved online, but validation failed. Check queries and file references in the destination. Schedules stayed local")
	}
	// Bound the whole group, not just each agent, within the Mac request timeout.
	checkCtx, cancelChecks := context.WithTimeout(ctx, 150*time.Second)
	defer cancelChecks()
	checked := map[string]bool{}
	out.stage = "agent_check"
	var installedFlows []string
	for _, wf := range rel.Workflows {
		if dst := out.WorkflowRoutes[wf.Definition.ID]; dst != "" {
			installedFlows = append(installedFlows, dst)
		}
	}
	for _, tab := range rel.AgentRoutes {
		if checked[tab] {
			continue
		}
		if err := api.checkAppAgent(checkCtx, c.UserID, t.ID, id, tab, "", installedFlows...); err != nil {
			if err == context.DeadlineExceeded {
				out.SetupPending = true
				break
			}
			return out, err
		}
		checked[tab] = true
	}
	if in.Machine {
		out.Saved = !out.SetupPending
		return out, nil
	}
	var link struct {
		URL string `json:"url"`
	}
	out.stage = "app_link"
	if e = crewPanelRead(r, api.handleDashboards, "POST", "/api/dashboards", nil, nil, map[string]string{"workspace": t.Root, "action": "link", "dashboard_id": id}, &link); e != nil || link.URL == "" {
		return out, fmt.Errorf("Saved online. Check the app link in the destination")
	}
	out.Link = link.URL
	out.Saved = !out.SetupPending
	return out, nil
}

func (api *StreamingAPI) appPublishCall(w http.ResponseWriter, r *http.Request, c *UserClaims, t dashboardTarget, id, mode, revision, expected string, in appPublishOptions, receive bool) {
	var out appPublishResult
	var e error
	if receive {
		out, e = api.receiveOnlineApp(r, c, id, expected, in)
	} else {
		out, e = api.publishLocalApp(r, c, t, id, mode, revision, expected, in)
	}
	if e != nil {
		reason, status := appRefusal(e)
		log.Printf("[APP_PUBLISH] event=refused actor=%q project=%q target=%q app=%q receive=%t stage=%s reason=%s upstream_status=%d", c.UserID, t.ID, in.Online, id, receive, out.stage, reason, status)
		externalError(w, 409, "publish_failed", e.Error())
		return
	}
	log.Printf("[APP_PUBLISH] event=checked actor=%q project=%q target=%q app=%q saved=%t timers=%d", c.UserID, t.ID, in.Online, id, out.Saved, len(out.Moved))
	externalJSON(w, out)
}
