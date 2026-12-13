package server

import (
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

	workflow "github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/agents/workflow/step_based_workflow"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspace"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

// A publication always targets a named project. The desktop binding identifies
// the Team, which can contain several independently administered projects.
type appPublishOptions struct {
	Assets    []string    `json:"assets,omitempty"`
	Online    string      `json:"online_project,omitempty"`
	Team      string      `json:"publish_team,omitempty"`
	Tables    []string    `json:"tables,omitempty"`
	Workflows []string    `json:"workflows,omitempty"`
	Timers    []string    `json:"timers,omitempty"`
	Agent     string      `json:"online_agent,omitempty"`
	Release   *appRelease `json:"release,omitempty"`
}
type appRelease struct {
	Assets    map[string][]byte
	Page      dashboards.Snapshot
	Tables    []appSeed
	Workflows []appWorkflow
}
type appWorkflow struct {
	Definition workflow.CrewScriptDefinition
	Files      map[string]string
}
type appChoice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type appPublishResult struct {
	Assets    []string          `json:"assets,omitempty"`
	Agents    []appChoice       `json:"agents,omitempty"`
	Projects  []appChoice       `json:"projects,omitempty"`
	Workflows []appChoice       `json:"workflows,omitempty"`
	Timers    []appChoice       `json:"timers,omitempty"`
	Tables    []string          `json:"tables,omitempty"`
	Revision  string            `json:"revision,omitempty"`
	Target    string            `json:"target_revision,omitempty"`
	Audience  string            `json:"audience,omitempty"`
	Link      string            `json:"url,omitempty"`
	Moved     map[string]string `json:"moved,omitempty"`
}

func appReleaseID(team, project, id string) string {
	return fmt.Sprintf("app-%x", sha256.Sum256([]byte(team+"\x00"+project+"\x00"+id)))[:28]
}

func (api *StreamingAPI) publishLocalApp(r *http.Request, claims *UserClaims, t dashboardTarget, id, mode, revision, expected string, in appPublishOptions) (appPublishResult, error) {
	var out appPublishResult
	ctx := r.Context()
	if !IsLocalMode() || claims.UserID != GetDefaultUserID() || claims.Scope != "" || t.Kind != "crew" || !dashboardAuthoringAllowed(claims, &t) || !crewTeamClaims(claims, t.ID, true) || dashboardFileGuard(claims) != nil {
		return out, fmt.Errorf("Open the app as its builder in the local project")
	}
	local, binding, conn, err := api.desktopCrewChatBinding(ctx, t.ID)
	if err != nil {
		return out, fmt.Errorf("Connect this project to its Team and sign in first")
	}
	team := binding.PeerProjectID
	var view struct {
		Projects []crewTeamTabOnlineProject `json:"online_projects"`
	}
	if err = crewTeamRemoteJSON(ctx, local.UserID, conn, "GET", "/api/crew-teams/"+url.PathEscape(team)+"/tab", nil, &view); err != nil {
		return out, err
	}
	found := false
	for _, p := range view.Projects {
		if p.ProjectID != "" {
			out.Projects = append(out.Projects, appChoice{p.ProjectID, p.Name})
			found = found || in.Online == p.ProjectID
		}
	}
	if in.Online == "" && mode != "publish" {
		return out, nil
	}
	if !found {
		return out, fmt.Errorf("Choose an online project in this Team")
	}
	src, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: t.Root, Action: "get", ID: id, Edit: true})
	if err != nil || src.Snapshot == nil || src.Dashboard == nil || src.Snapshot.Artifact {
		return out, fmt.Errorf("Select a saved project app. Use Team sharing for an Artifact")
	}
	out.Revision = src.Dashboard.Revision
	destID := appReleaseID(team, t.ID, id)
	unlock := lockPublication("publish-timers:" + t.ID)
	defer unlock()
	timers, err := openAppReceipt("timers:" + t.ID)
	if err != nil {
		return out, err
	}
	request := map[string]any{"action": "receive_app", "online_project": in.Online, "publish_team": team, "dashboard_id": destID}
	var dest appPublishResult
	if err = crewTeamRemoteJSON(ctx, local.UserID, conn, "POST", "/api/dashboards", request, &dest); err != nil {
		return out, err
	}
	out.Target, out.Audience = dest.Target, dest.Audience
	out.Agents = dest.Agents
	publishing := mode == "publish"
	if publishing && (revision != out.Revision || expected != dest.Target) {
		return out, fmt.Errorf("The local or online app changed. Review the latest versions")
	}
	release := appRelease{Page: *src.Snapshot}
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
	if dest.Target == "" {
		rows, e := client.QueryAuthorizedWorkflowDB(ctx, workspace.QueryWorkflowDBParams{DBPath: db, SQL: "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name", MaxRows: 500})
		if e == nil {
			for _, row := range rows.Rows {
				if name, ok := row["name"].(string); ok && appSQLName.MatchString(name) {
					out.Tables = append(out.Tables, name)
				}
			}
		}
		if publishing && len(in.Tables) > 0 {
			release.Tables, err = appTableSnapshot(ctx, client, db, out.Tables, in.Tables)
			if err != nil {
				return out, err
			}
		}
	} else if len(in.Tables) > 0 {
		return out, fmt.Errorf("Republishing keeps the online data")
	}
	for _, wf := range crewWorkflowsOf(t.Root) {
		def, e := readCrewScript(ctx, wf.Root)
		if e != nil || def == nil {
			continue
		}
		out.Workflows = append(out.Workflows, appChoice{wf.ID, def.Name})
		if !publishing || !appSelected(in.Workflows, wf.ID) {
			continue
		}
		if _, _, e := crewWorkflowCopySource(ctx, claims, wf.ID); e != nil {
			return out, e
		}
		item := appWorkflow{Definition: *def, Files: map[string]string{}}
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
	jobs, e := api.projectActions.JobsForUserProject(ctx, claims.UserID, t.ID)
	if e != nil {
		return out, fmt.Errorf("Could not check local schedules")
	}
	selected := []productScheduleJob{}
	for _, job := range jobs {
		s := job.Schedule
		if _, already := timers.IDs[s.ID]; already {
			continue
		}
		if job.UserID != claims.UserID || job.ProjectID != t.ID || job.Profile.ID != crewProfileID || s.WorkflowID != "" || !portableTimer(s) {
			continue
		}
		if _, ok := destinationTimerRequest(s, time.Now()); !ok {
			continue
		}
		out.Timers = append(out.Timers, appChoice{s.ID, s.Name})
		if appSelected(in.Timers, s.ID) {
			selected = append(selected, job)
		}
	}
	if !publishing {
		return out, nil
	}
	if len(selected) != len(in.Timers) || len(release.Workflows) != len(in.Workflows) {
		return out, fmt.Errorf("A selected dependency changed. Review the app again")
	}
	agentOK := false
	for _, a := range out.Agents {
		agentOK = agentOK || a.ID == in.Agent
	}
	if len(selected) > 0 && !agentOK {
		return out, fmt.Errorf("Choose the destination agent for scheduled messages")
	}
	request["release"], request["expected_revision"] = release, expected
	raw, _ := json.Marshal(request)
	if len(raw) > 16<<20 {
		return out, fmt.Errorf("The release exceeds 16 MiB. Move larger data separately first")
	}
	if err = crewTeamRemoteJSON(ctx, local.UserID, conn, "POST", "/api/dashboards", request, &dest); err != nil {
		return out, err
	}
	if dest.Link == "" {
		return out, fmt.Errorf("The server did not confirm the app. Check the destination before retrying")
	}
	out.Target, out.Link = dest.Target, dest.Link
	out.Moved = map[string]string{}
	for _, job := range selected {
		// Persist intent before the remote call. A lost response must never blindly start a second timer.
		timers.IDs[job.Schedule.ID] = "pending:" + binding.ConnectionID + ":" + team + ":" + in.Online + ":" + in.Agent
		if e := timers.save(); e != nil {
			return out, e
		}
		online, e := stageChatTimer(ctx, claims.UserID, conn, in.Online, in.Agent, job.Schedule, func() bool {
			paused, e := api.projectActions.SetEnabled(ctx, claims.UserID, job.ID(), false)
			return e == nil && !paused.Schedule.Enabled
		})
		if e != nil {
			return out, fmt.Errorf("App saved. Check online schedules before retrying. %w", e)
		}
		timers.IDs[job.Schedule.ID] = binding.ConnectionID + ":" + team + ":" + in.Online + ":" + in.Agent + ":" + online
		if e := timers.save(); e != nil {
			return out, e
		}
		out.Moved[job.Schedule.ID] = online
	}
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
	if IsLocalMode() || c.Scope != "" || c.AccessToken != nil || !crewTeamClaims(c, in.Team, false) || !regexp.MustCompile("^app-[0-9a-f]{24}$").MatchString(id) {
		return out, fmt.Errorf("Use your signed-in server account")
	}
	team, e := readCrewTeam(in.Team)
	if e != nil || team.ProjectID != in.Team || !team.On || !team.member(c.UserID) || !team.hasProject(in.Online) || !crewLivesOnServer(in.Online) || crewRelayTwin(in.Online) {
		return out, fmt.Errorf("Choose a server project belonging to this Team")
	}
	crew, _, _, ok := api.externalCrewResolve(ctx, c, in.Online)
	if !ok || !crew.OwnedByCaller || crew.OwnerID != c.UserID {
		return out, fmt.Errorf("Choose an online project you own")
	}
	t, e := api.dashboardTarget(ctx, c, crew.Binding.WorkspacePath)
	if e != nil || t.ID != in.Online || !dashboardAuthoringAllowed(c, &t) {
		return out, fmt.Errorf("App editing access is required")
	}
	if p, e := readPublishedProject(ctx, t.Root); e != nil || p != nil {
		return out, fmt.Errorf("Choose an editable online project")
	}
	state, e := api.readRunShare(ctx, c, t)
	if e != nil || state.Mode != runSharePrivate {
		return out, fmt.Errorf("This project shares pages beyond its Team. Choose a Team-only project")
	}
	out.Audience = "Everyone who can use this online project, including its other Teams"
	agents, e := crewShareAgents(ctx, c.UserID, t.Root, true)
	if e != nil {
		return out, e
	}
	for _, a := range agents {
		if tab, ok := strings.CutPrefix(a.ChatID, t.ID+codeChatSideMarker); ok && tab != "" {
			out.Agents = append(out.Agents, appChoice{tab, a.Name})
		}
	}
	unlock := lockPublication("app:" + t.ID + ":" + id)
	defer unlock()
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
	rel := in.Release
	if rel == nil {
		return out, nil
	}
	if expected != out.Target || rel.Page.Artifact || len(rel.Page.Files) == 0 {
		return out, fmt.Errorf("Review the latest app version before publishing")
	}
	receipt, e := openAppReceipt("release:" + t.ID + ":" + id)
	if e != nil {
		return out, e
	}
	if expected != "" && receipt.Revision != "" && expected != receipt.Revision {
		return out, fmt.Errorf("The app was edited online. Resolve those changes before republishing")
	}
	req := dashboards.Request{Root: t.Root, Action: "create", ID: id, Title: rel.Page.Title, Files: rel.Page.Files, Edit: true}
	if expected != "" {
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
	for _, wf := range rel.Workflows {
		if _, exists := receipt.IDs[wf.Definition.ID]; exists {
			return out, fmt.Errorf("This workflow was already imported. Clear its selection to reuse it")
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
	for _, wf := range rel.Workflows {
		old := wf.Definition.ID
		var created crewExecutableBinding
		body := map[string]string{"name": wf.Definition.Name, "description": wf.Definition.Description, "kind": "script"}
		if e = crewPanelRead(r, api.handleCrewExecutables, "POST", "/api/crew-executables", nil, url.Values{"crew_id": {t.ID}}, body, &created); e != nil || created.ID == "" {
			return out, fmt.Errorf("Could not create online workflow. Check the destination for existing names and earlier imports")
		}
		for name, text := range wf.Files {
			if e = writeCrewScriptFile(ctx, &created, name, text); e != nil {
				return out, e
			}
		}
		wf.Definition.ID = created.ID
		if e = saveCrewScriptDefinition(ctx, &created, &wf.Definition, nil); e != nil {
			return out, e
		}
		receipt.IDs[old] = created.ID
		if e = receipt.save(); e != nil {
			return out, e
		}
	}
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
	replaceAppReferences(req.Files, receipt.IDs)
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
	validation, e := api.dashboardValidation(ctx, c, t, saved.ResolvedPath)
	if e != nil || json.Unmarshal([]byte(validation), &check) != nil || !check.Valid {
		return out, fmt.Errorf("Saved online, but validation failed. Check queries and file references in the destination. Schedules stayed local")
	}
	var link struct {
		URL string `json:"url"`
	}
	if e = crewPanelRead(r, api.handleDashboards, "POST", "/api/dashboards", nil, nil, map[string]string{"workspace": t.Root, "action": "link", "dashboard_id": id}, &link); e != nil || link.URL == "" {
		return out, fmt.Errorf("Saved online. Check the app link in the destination")
	}
	out.Link = link.URL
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
		log.Printf("[APP_PUBLISH] event=refused actor=%q project=%q target=%q app=%q reason=handoff_failed", c.UserID, t.ID, in.Online, id)
		externalError(w, 409, "publish_failed", e.Error())
		return
	}
	log.Printf("[APP_PUBLISH] event=checked actor=%q project=%q target=%q app=%q saved=%t timers=%d", c.UserID, t.ID, in.Online, id, out.Link != "", len(out.Moved))
	externalJSON(w, out)
}
