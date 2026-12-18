package server

import (
	"context"
	"fmt"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

func (api *StreamingAPI) crewPanelSources(r *http.Request, project, workspace string, binding crewProjectBinding) []crewPanelSource {
	claims := GetUserFromContext(r.Context())
	projectUser := claims != nil && crewLivesOnServer(project) && crewIsProjectUser(workspace, claims.UserID)
	owner := binding.OwnedByCaller && !projectUser
	_, connectionErr := personalConnectionItemScope(r, workspace, true, "Vault", "Vault")
	connections := connectionErr == nil && !projectUser
	vars := map[string]string{"project": project, "project_id": project}
	read := func(ctx context.Context, handler http.HandlerFunc, route string, query url.Values, out any) error {
		return crewPanelRead(r.WithContext(ctx), handler, http.MethodGet, route, vars, query, nil, out)
	}
	sources := []crewPanelSource{
		{id: "sharing", title: "Sharing", allowed: dashboardScopeAllowed(claims, "share_status"), refreshFor: 15 * time.Second, background: true, coldFastWait: crewPanelColdBackgroundFastWait, read: func(ctx context.Context) (crewPanelSection, error) {
			detail, shared, err := api.crewDashboardSharing(r.WithContext(ctx), workspace)
			return crewPanelSection{Detail: detail, shared: shared}, err
		}},

		// Git status over a Crew's repos takes longer than the panel's other reads (5 Nov: past 2 s on every refresh).
		{id: "changes", title: "Uncommitted", allowed: !projectUser && workspaceReadAllowed(r.Context(), claims, workspace, logicalPathIsCaller, true), timeout: 6 * time.Second, refreshFor: crewPanelCacheTTL, background: true, coldFastWait: crewPanelColdBackgroundFastWait, read: func(ctx context.Context) (crewPanelSection, error) {
			if !workspaceReadAllowed(ctx, claims, workspace, logicalPathIsCaller, true) {
				return crewPanelSection{}, crewPanelReadError{status: http.StatusForbidden, reason: "workspace_read_forbidden"}
			}
			data, status, statusErr := workspaceGitStatusForWorkspace(ctx, r.WithContext(ctx), workspace)
			if statusErr != nil {
				return crewPanelSection{}, crewPanelReadError{status: status, reason: statusErr.Error()}
			}
			section := crewPanelSection{}
			if data.Unavailable {
				return section, nil
			}
			// The side panel's Git row is a map of the project's checkouts. Its
			// file counts are git's own (files not committed yet per checkout),
			// never credited to a chat: reply cards keep per-reply changes
			// (owner, 20 Nov, replacing 12 Nov's "no file count"). Every checkout is listed with its branch and how it stands against
			// its remote; a repository with linked worktrees is a group: its
			// main checkout first, then its worktrees.
			checkouts := map[string]int{}
			repos := map[string]bool{}
			for _, repo := range data.Repos {
				checkouts[repo.Repository]++
				name := repo.Repository
				if name == "" {
					name = repo.Root
				}
				repos[name] = true
			}
			for _, repo := range data.Repos {
				branch := repo.Branch
				if branch == "" {
					branch = "No commits yet"
				}
				folder := crewPanelName(repo.Root, workspace)
				row := crewPanelRow{
					ID:          repo.Root,
					Label:       folder,
					Detail:      branch,
					Count:       crewPanelSyncState(repo),
					Destination: "files",
					Path:        repo.Root,
					crewPanelGitRow: crewPanelGitRow{
						CommitAt:     repo.CommitAt,
						Commit:       repo.Commit,
						GitHubRepo:   repo.GitHubRepo,
						Changed:      len(repo.Files) > 0,
						ChangedFiles: len(repo.Files),
					},
				}
				section.Changed += len(repo.Files)
				if repo.Upstream != "" && !repo.Detached {
					row.FetchedAt = repo.FetchedAt
				}
				switch {
				case repo.Repository != "" && checkouts[repo.Repository] > 1:
					row.Group, row.Label, row.Detail = repo.Repository, branch, "main checkout"
					if repo.Worktree {
						row.Detail = "worktree · " + folder
					}
				case repo.Worktree && repo.Repository != "":
					row.Detail = branch + " · worktree of " + repo.Repository
				}
				section.Rows = append(section.Rows, row)
			}
			if len(repos) == 1 {
				section.Detail = "1 repository"
			} else {
				section.Detail = fmt.Sprintf("%d repositories", len(repos))
			}
			// Worktrees are where agents work in parallel; their count is worth a glance.
			worktrees := 0
			for _, repo := range data.Repos {
				if repo.Worktree {
					worktrees++
				}
			}
			if worktrees == 1 {
				section.Detail += " · 1 worktree"
			} else if worktrees > 1 {
				section.Detail += fmt.Sprintf(" · %d worktrees", worktrees)
			}
			if data.More {
				// The repository limit or the time limit stopped the check: say so
				// instead of a short list.
				if len(section.Rows) == 0 {
					section.Rows = append(section.Rows, crewPanelRow{ID: "more", Label: "Not every repository was checked", Detail: "Open to check them all", Destination: "files"})
				}
				section.Detail += " · not every repository checked"
			}
			// Decided while saving replies, not here (filesnapshots.FileLimit).
			if roots, found, rootErr := crewStorageRoots(workspace); rootErr == nil && found {
				if report, known := (filesnapshots.Store{Root: roots.Files, Private: roots.Private}).FileLimit(); known && report.Over {
					section.FileLimit = &crewPanelFileLimit{CrewFileLimitReport: report, CanFix: owner && roots.Local}
				}
			}
			section.VersionHistory = versionHistoryStatusForPanel(ctx, r.WithContext(ctx), workspace, data, owner)
			return section, nil
		}},
		{id: "dashboards", title: "Artifacts", allowed: dashboardScopeAllowed(claims, "list"), refreshFor: 15 * time.Second, background: true, coldFastWait: crewPanelColdBackgroundFastWait, read: func(ctx context.Context) (crewPanelSection, error) {
			section := crewPanelSection{}
			// The native catalog already includes both authored HTML and managed dashboards.
			for offset := 0; ; {
				var data struct {
					Dashboards []dashboards.Dashboard `json:"dashboards"`
					HasMore    bool                   `json:"has_more"`
				}
				err := crewPanelRead(r.WithContext(ctx), api.handleDashboards, http.MethodPost, "/api/dashboards", nil, nil, map[string]any{"workspace": workspace, "action": "list", "limit": 200, "offset": offset}, &data)
				if err != nil {
					return section, err
				}
				for _, d := range data.Dashboards {
					section.Rows = append(section.Rows, crewPanelRow{
						ID:                    d.ID,
						Label:                 d.Title,
						Path:                  d.DocumentPath,
						Destination:           "dashboard",
						crewPanelDashboardRow: crewPanelDashboardRow{Motion: d.Motion, Artifact: d.Artifact},
					})
				}
				if !data.HasMore || len(data.Dashboards) == 0 {
					break
				}
				offset += len(data.Dashboards)
			}
			section.Detail = crewPanelCount(len(section.Rows), "dashboard")
			return section, nil
		}},
		{id: "connections", title: "MCPs", allowed: connections, noCache: true, read: func(ctx context.Context) (crewPanelSection, error) {
			data, err := api.projectVaultInventory(ctx, claims.UserID, workspace)
			section := crewPanelSection{}
			connected := 0
			mcps := 0
			slackSelected, googleSelected := false, false
			for _, group := range data.Vaults {
				for _, item := range group.Items {
					if !item.Selected {
						continue
					}
					destination := ""
					switch item.Kind {
					case "mcp":
						destination = "mcp:connected"
						mcps++
					case "google":
						destination = "mcp:gmail"
						googleSelected = true
					case "slack":
						destination = "mcp:slack-account"
						slackSelected = true
					default:
						continue
					}
					status := "Saved"
					switch item.Status {
					case "connected", "online":
						status = "Connected"
					case "needs_attention":
						status = "Needs attention"
					case "offline":
						status = "Offline"
					}
					on := item.Status == "connected" || item.Status == "online"
					if on && item.Kind == "mcp" {
						connected++
					}
					detail := status
					if item.AccountEmail != "" {
						detail = item.AccountEmail + " · " + status
					}
					label := item.Name
					switch item.Kind {
					case "slack":
						label = "Slack as me" // owner, 11 Nov: the person's own Slack account, named for what it does
					case "google":
						label = "Google apps" // owner, 11 Nov: named for what it is; the account shows in the detail
					}
					section.Rows = append(section.Rows, crewPanelRow{ID: item.Kind + ":" + item.ID, Label: label, Detail: detail, Destination: destination, Connected: on, Attention: item.Status == "needs_attention"})
				}
			}
			// Google apps and Slack as me are listed even before they are connected, like GitHub (owner, 11 Nov).
			if !googleSelected && api.signInAppReady("google") {
				section.Rows = append(section.Rows, crewPanelRow{ID: "google-account", Label: "Google apps", Detail: "Not connected", Destination: "mcp:gmail"})
			}
			// Slack as me is always listed, like WhatsApp: "Not set up" when this server has no Slack sign-in app yet
			// (owner, 11 Nov: it was missing on the Mac), so people see it exists and where to set it up.
			// On a server Crew, the person's own personal Slack joins their own turns directly (#4165, #4966), so
			// reflect their active personal Vault Slack here instead of showing "Not connected".
			if !slackSelected {
				detail := "Not connected"
				connectedSlack := false
				if serverCrewForPath(workspace) != "" && vaultConfigured() {
					if slacks, ownErr := ownVaultSlacks(ctx, claims.UserID); ownErr == nil {
						savedServers, _, _ := projectAppSelection(ctx, workspace)
						var chosen *personalSlackConnection
						for i := range slacks {
							if slacks[i].Status == "active" && containsExactString(savedServers, vaultServerName(slacks[i].ID)) {
								chosen = &slacks[i]
								break
							}
						}
						if chosen == nil {
							for i := range slacks {
								if slacks[i].Status == "active" {
									chosen = &slacks[i]
									break
								}
							}
						}
						if chosen != nil {
							connectedSlack = true
							detail = "Connected"
							if id := formatSlackIdentity(api.vaultSlackIdentityCached(ctx, chosen.ID, true)); id != "" {
								detail = id + " · Connected"
							}
						}
					}
				}
				if !connectedSlack && !api.slackSignInReady() {
					detail = "Not set up"
				}
				section.Rows = append(section.Rows, crewPanelRow{ID: "slack-account", Label: "Slack as me", Detail: detail, Destination: "mcp:slack-account", Connected: connectedSlack})
			}
			linkedCount := 0
			if savedLinks, linkErr := readSavedLinkedProjects(ctx, workspace); linkErr == nil && len(savedLinks) > 0 {
				for _, saved := range savedLinks {
					if _, ok, _ := savedLinkedProjectAccessible(ctx, workspace, saved); ok {
						linkedCount++
					}
				}
			}
			if machineLinks, linkErr := readSavedLinkedMachineProjects(ctx, workspace); linkErr == nil && len(machineLinks) > 0 {
				for _, saved := range machineLinks {
					if ok, _ := savedLinkedMachineProjectAccessible(ctx, workspace, saved); ok {
						linkedCount++
					}
				}
			}
			if linkedCount > 0 {
				section.Rows = append(section.Rows, crewPanelRow{
					ID:          "linked-projects",
					Label:       "Linked projects",
					Detail:      crewPanelCount(linkedCount, "project"),
					Destination: "mcp:linked-projects",
					Connected:   true,
				})
			}
			section.Detail = "None selected"
			if mcps > 0 {
				section.Detail = fmt.Sprintf("%d connected", connected)
				if mcps != connected {
					section.Detail = fmt.Sprintf("%d of %d connected", connected, mcps)
				}
			}
			// Inventory notices mean a partial lookup, not a confirmed empty selection.
			if err == nil && data.Incomplete {
				section.Error = "Some connections could not be checked."
			}
			return section, err
		}},
		{id: "browser", title: "Browser", allowed: !projectUser && (connections || serverBrowserOnly(workspace)), read: func(ctx context.Context) (crewPanelSection, error) {
			section := crewPanelSection{}
			open := false
			for _, s := range api.liveBrowserSessionsForWorkspace(ctx, workspace) {
				// Completed Playwright recordings are replays, not live connections.
				open = open || s["state"] != "completed"
			}
			if serverBrowserOnly(workspace) {
				// Everyone working in an online project sees which browser it uses, not only its owner.
				physical, err := api.browserWorkspaceAccess(r.WithContext(ctx), workspace, "work", false)
				if err != nil {
					return section, crewPanelReadError{status: http.StatusForbidden, reason: err.Error()}
				}
				settings, err := readWorkspaceBrowserSettings(ctx, physical)
				if err != nil {
					return section, crewPanelReadError{status: http.StatusBadGateway, reason: err.Error()}
				}
				row, note := crewPanelBrowserRow(settings, "", false, open)
				section.Detail, section.Rows = note, []crewPanelRow{row}
				return section, nil
			}
			data, settings, statusCode, err := api.browserExtensionStatusForRequest(r.WithContext(ctx), workspace, "work")
			if err != nil {
				return section, crewPanelReadError{status: statusCode, reason: err.Error()}
			}
			name := ""
			if data.Selected {
				name = "Chrome"
				for _, b := range data.Browsers {
					if b.ID == data.BrowserID {
						name = b.Name
					}
				}
			}
			row, note := crewPanelBrowserRow(settings, name, data.Connected, open)
			section.Detail, section.Rows = note, []crewPanelRow{row}
			return section, nil
		}},
		{id: "github", title: "GitHub", allowed: connections, read: func(ctx context.Context) (crewPanelSection, error) {
			data, statusCode, err := gitHubVaultSummaryForContext(ctx, workspace)
			if err != nil {
				return crewPanelSection{}, crewPanelReadError{status: statusCode, reason: err.Error()}
			}
			label := "Not connected"
			if data.Connected {
				label = "Connected"
				if data.Login != "" {
					label = data.Login + " · " + label
				}
			}
			return crewPanelSection{Rows: []crewPanelRow{{
				ID:                 "github",
				Label:              "GitHub",
				Detail:             label,
				Destination:        "mcp:github",
				Connected:          data.Connected,
				crewPanelGitHubRow: crewPanelGitHubRow{Login: data.Login, Orgs: data.Orgs},
			}}}, nil
		}},
		{id: "brain", title: "Brain", allowed: !projectUser, noCache: true, read: func(ctx context.Context) (crewPanelSection, error) {
			person := ""
			if claims != nil {
				person = claims.UserID
			}
			repos := effectiveBrainRepos(ctx, person, workspace)
			rows := make([]crewPanelRow, 0, len(repos))
			for _, eff := range repos {
				rows = append(rows, crewPanelRow{
					ID:          eff.Repo,
					Label:       eff.Repo,
					Detail:      eff.Source,
					Destination: "mcp:brain",
				})
			}
			detail := "None yet"
			if len(rows) == 1 {
				detail = "1 repository"
			} else if len(rows) > 1 {
				detail = fmt.Sprintf("%d repositories", len(rows))
			}
			return crewPanelSection{Detail: detail, Rows: rows}, nil
		}},
		{id: "slack_bot", title: "Slack bot", allowed: connections && !IsLocalMode(), noCache: true, read: func(ctx context.Context) (crewPanelSection, error) {
			// Connections → Slack bot reads the same choice (crewSlackBotChoiceFor).
			bot, err := api.crewSlackBotChoiceFor(r.WithContext(ctx), workspace, vars)
			section := crewPanelSection{}
			if !bot.Allowed || !bot.Selected {
				return section, err
			}
			section.Rows = append(section.Rows, crewPanelRow{ID: "bot:" + bot.ID, Label: bot.Name, Detail: bot.Name + " · " + bot.Label(), Destination: "mcp:slack-bot", Connected: bot.Configured && bot.Enabled && bot.Verified, Attention: !bot.Configured})
			return section, err
		}},
		{id: "computer_use", title: "Computer use", allowed: connections && IsLocalMode(), read: func(ctx context.Context) (crewPanelSection, error) {
			var data struct {
				Enabled, Active, Installed bool
				Platform                   string
				Permissions                struct {
					Data struct{ Accessibility struct{ State string } }
				}
			}
			err := crewPanelRead(r.WithContext(ctx), api.handleCrewComputerUse, http.MethodGet, "/api/agent-profiles/work/projects/"+url.PathEscape(project)+"/computer-use", map[string]string{"id": "work", "project_id": project}, nil, nil, &data)
			section := crewPanelSection{}
			// Listed even while off on this Mac, like the other first-class connections (owner, 11 Nov).
			if err == nil && !data.Enabled {
				section.Rows = []crewPanelRow{{ID: "computer-use", Label: "Computer use", Detail: "Off", Destination: "mcp:computer-use"}}
			}
			if data.Enabled {
				label := "Needs setup"
				if data.Active {
					label = "Working"
				} else if data.Installed {
					label = "On"
				}
				section.Rows = []crewPanelRow{{ID: "computer-use", Label: "Computer use", Detail: label, Destination: "mcp:computer-use", Connected: data.Installed && (data.Platform != "darwin" || data.Permissions.Data.Accessibility.State == "granted")}}
			}
			return section, err
		}},
		{id: "whatsapp", title: "WhatsApp", allowed: connections && api.whatsappManager != nil, read: func(ctx context.Context) (crewPanelSection, error) {
			// Read the existing caller-scoped service state without the status
			// page's pairing-QR and route-provisioning side effects.
			svc, _, err := whatsappServiceForRequest(r.WithContext(ctx), api.whatsappManager)
			if err != nil {
				return crewPanelSection{}, err
			}
			data := struct{ Connected, Paired bool }{svc.IsConnected(), svc.IsPaired()}
			label := "Not set up"
			if data.Connected {
				label = "Connected"
			} else if data.Paired {
				label = "Not connected"
			}
			return crewPanelSection{Rows: []crewPanelRow{{ID: "whatsapp", Label: "WhatsApp", Detail: label, Destination: "mcp:whatsapp", Connected: data.Connected, Attention: data.Paired && !data.Connected}}}, err
		}},
		{id: "schedules", title: "Schedules", allowed: owner && api.scheduler != nil, stamp: crewPanelAutomationStamp, read: func(ctx context.Context) (crewPanelSection, error) {
			// This Crew's own schedules only. The schedules list route also discovers
			// every workflow on the server for its Crew-children view; the panel
			// dropped those and reads its workflows' schedules below, so it skips
			// that discovery.
			jobs, err := productScheduleJobResponses(r.WithContext(ctx), api.scheduler, "", strings.TrimRight(workspace, "/"))
			section := crewPanelSection{}
			for _, job := range jobs {
				label := "On"
				if !job.Enabled {
					label = "Paused"
				} else if job.NextRunAt != nil {
					zone, zoneErr := time.LoadLocation(job.Timezone)
					if zoneErr != nil {
						zone = time.UTC
					}
					label = "Next · " + job.NextRunAt.In(zone).Format("2 Jan 15:04 MST")
				}
				if job.LastStatus == "running" {
					label = "Running now"
					section.Busy = true
				}
				row := crewPanelRow{ID: "schedule:" + job.ID, Label: job.Name, Detail: label, Destination: "schedules:schedules"}
				if job.Enabled && job.NextRunAt != nil {
					row.nextRun = *job.NextRunAt
				}
				section.Rows = append(section.Rows, row)
			}
			section.Rows = append(section.Rows, crewWorkflowTriggerRows(ctx, workspace, false)...)
			section.Detail = crewPanelCount(len(section.Rows), "schedule")
			return section, err
		}},
		{id: "watchers", title: "Watchers", allowed: owner && api.projectActions != nil, stamp: crewPanelAutomationStamp, read: func(ctx context.Context) (crewPanelSection, error) {
			if claims == nil {
				return crewPanelSection{}, crewPanelReadError{status: http.StatusUnauthorized, reason: "unauthenticated"}
			}
			condCtx := internalBotRequestContext(ctx, claims.UserID)
			if session := r.Header.Get("X-Session-ID"); session != "" {
				condCtx = context.WithValue(condCtx, common.ChatSessionIDKey, session)
			}
			rawOut, err := api.projectActions.conditionService().manage(condCtx, claims.UserID, crewProfileID, project, map[string]interface{}{
				"action":            "list",
				"summary":           true,
				"include_completed": false,
			})
			if err != nil {
				return crewPanelSection{}, crewPanelReadError{status: http.StatusBadRequest, reason: err.Error()}
			}
			section := crewPanelSection{}
			result, _ := rawOut.(apicontract.ConditionTriggerListResponse)
			for _, item := range result.Triggers {
				label := "Paused"
				if item.CompletedAt != "" {
					label = "Completed"
				} else if item.Enabled {
					label = "On"
				}
				section.Rows = append(section.Rows, crewPanelRow{ID: "watcher:" + item.ID, Label: item.Name, Detail: label, Destination: "schedules:conditions"})
			}
			return section, nil
		}},
		// Project activity (#3476): the caller's own feed Watchers; personal even in a shared Crew.
		{id: "activity", title: "Project activity", allowed: !projectUser && api.projectActions != nil && claims != nil, noCache: true, read: func(ctx context.Context) (crewPanelSection, error) {
			svc := api.projectActions.conditionService()
			rows, err := svc.activityRows(ctx, claims.UserID, project)
			if err != nil {
				return crewPanelSection{Rows: rows}, err
			}
			// The shared Tasks list comes first; the person's own feed rows follow.
			if row, ok, err := svc.projectTasksRow(ctx, claims.UserID, project); err != nil {
				return crewPanelSection{Rows: rows}, err
			} else if ok {
				rows = append([]crewPanelRow{row}, rows...)
			}
			return crewPanelSection{Rows: rows}, nil
		}},
		{id: "webhooks", title: "Triggers", allowed: !IsLocalMode() && owner && api.projectActions != nil, stamp: crewPanelAutomationStamp, read: func(ctx context.Context) (crewPanelSection, error) {
			// A webhook starts the Crew's workflow (#3286); the Crew has none of its own.
			return crewPanelSection{Rows: crewWorkflowTriggerRows(ctx, workspace, true)}, nil
		}},
		// One row per Crew workflow, from the Crew's own records (any person with access to the Crew sees the summary).
		{id: "workflow", title: "Workflow", allowed: !projectUser, refreshFor: 5 * time.Second, read: func(ctx context.Context) (crewPanelSection, error) {
			return crewPanelWorkflows(ctx, workspace)
		}},
		{id: "access", title: "Online", allowed: true, refreshFor: 15 * time.Second, background: true, read: func(ctx context.Context) (crewPanelSection, error) {
			var data crewSyncReply
			err := read(ctx, api.handleCrewSync, "/api/crew-sync/"+url.PathEscape(project), nil, &data)
			access := &crewPanelAccess{Where: apicontract.SidebarProjectWhere(data.Where), Place: apicontract.CrewCloudState(data.Place), Role: data.Role, View: data.AccessView, Summary: data.AccessSummary, Tree: data.AccessTree, Asking: []crewPanelAsk{}, CoOwners: data.AccessCoOwners}
			section := crewPanelSection{Access: access}
			place := map[string]string{"mac": "On this Mac", "mac_off": "Mac off", "online": "Online", "offline": "On this Mac · Offline"}[data.Place]
			section.Detail = place
			if data.Place != "offline" && len(data.AccessTree) == 0 && data.AccessSummary != "" {
				section.Detail = strings.Trim(place+" · "+data.AccessSummary, " ·")
			}
			for _, line := range data.AccessTree {
				if line.Progress != nil {
					section.Busy = true
				}
				// While the Team is off its own line says so; the row adds nothing (it would repeat "off").
				if line.Kind == "team" && line.Title != crewAccessTeamOffTitle {
					access.TeamDetail = strings.TrimPrefix(line.Title, "Team · ")
				}
			}
			for _, ask := range data.Asking {
				action := "asked"
				ago := fmt.Sprintf("%d min ago", max(1, int(time.Since(ask.Started).Minutes()+0.5)))
				if ask.Active {
					action = "is asking"
					ago = "now"
					section.Busy = true
				}
				channel := ask.Channel
				switch channel {
				case "website":
					channel = "web"
				case "MCP":
					channel = "AI app"
				}
				if channel != "" {
					ago = channel + " · " + ago
				}
				access.Asking = append(access.Asking, crewPanelAsk{CrewAsk: ask, Label: ask.Sender + " " + action + " " + ask.Agent, Detail: ago})
			}
			return section, err
		}},
	}
	return sources
}

// The Crew's workflows keep their own timers and web addresses in their manifest. They are listed beside the Crew-level ones:
// webhooks are the GitHub and bearer addresses; functions and the Crew's own calls are not triggers a person set up.
func crewWorkflowTriggerRows(ctx context.Context, workspace string, webhooks bool) []crewPanelRow {
	records, err := readCrewExecutables()
	if err != nil {
		return nil
	}
	var rows []crewPanelRow
	for _, binding := range records {
		if canonicalCrewWorkspaceRoot(binding.CrewRoot) != canonicalCrewWorkspaceRoot(workspace) {
			continue
		}
		manifest, found, manifestErr := ReadWorkflowManifest(ctx, binding.Root)
		if manifestErr != nil || !found {
			continue
		}
		for _, schedule := range manifest.Schedules {
			if schedule.Kind != "" || (schedule.ScheduleType == "webhook") != webhooks {
				continue
			}
			label := "Paused"
			if schedule.Enabled {
				label = "On"
			}
			prefix := "schedule:"
			if webhooks {
				prefix = "trigger:"
			}
			rows = append(rows, crewPanelRow{ID: prefix + schedule.ID, Label: schedule.Name, Detail: label + " · " + manifest.Label, Destination: "workflow"})
		}
	}
	return rows
}

// crewDashboardSharing is who the Crew's dashboards are shared with, in the words the Crew menu prints: detail
// ("Only you", "Shared with 2") and shared ("Not shared", "2 people", "Everyone", "Shared with you"). The Share page
// reads the same function, so both say the same thing.
func (api *StreamingAPI) crewDashboardSharing(r *http.Request, workspace string) (detail, shared string, err error) {
	var data struct {
		Owner    bool
		CanShare bool `json:"can_share"`
		Mode     string
		People   []struct{ ID string }
	}
	err = crewPanelRead(r, api.handleDashboards, http.MethodPost, "/api/dashboards", nil, nil, map[string]string{"workspace": workspace, "action": "share_status"}, &data)
	detail, shared = "Only you", "Not shared"
	if !data.Owner && !data.CanShare {
		detail, shared = "Shared with you", "Shared with you"
	} else if data.Mode == "everyone" {
		detail, shared = "Everyone", "Everyone"
	} else if data.Mode == "people" && len(data.People) > 0 {
		people := map[string]bool{}
		for _, person := range data.People {
			people[person.ID] = true
		}
		detail = fmt.Sprintf("Shared with %d", len(people))
		shared = fmt.Sprintf("%d %s", len(people), plural(len(people), "person", "people"))
	}
	return detail, shared, err
}

// crewPanelSyncState says how a checkout stands against its remote branch,
// for the side panel's Git row.
func crewPanelSyncState(repo workspaceGitRepo) string {
	switch {
	case repo.Unpushed > 0:
		return fmt.Sprintf("%d not pushed", repo.Unpushed)
	case repo.Detached:
		return "detached"
	case repo.Upstream == "":
		return "local only"
	case repo.Behind > 0:
		return fmt.Sprintf("%d behind", repo.Behind)
	}
	return "up to date"
}
