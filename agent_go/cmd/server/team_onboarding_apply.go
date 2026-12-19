package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/commands"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

type teamOnboardingLocalEntry struct {
	ItemID             string `json:"item_id"`
	Kind               string `json:"kind"`
	Name               string `json:"name"`
	Version            string `json:"version,omitempty"`
	AppliedDigest      string `json:"applied_digest,omitempty"`
	BaselineHash       string `json:"baseline_hash,omitempty"`
	AcknowledgedDigest string `json:"acknowledged_digest,omitempty"`
	Skipped            bool   `json:"skipped,omitempty"`
	Detached           bool   `json:"detached,omitempty"`
	LocalCommandName   string `json:"local_command_name,omitempty"`
	LocalSkillFolder   string `json:"local_skill_folder,omitempty"`
	LocalPluginID      string `json:"local_plugin_id,omitempty"`
	LocalScheduleID    string `json:"local_schedule_id,omitempty"`
}

type teamOnboardingLocalLedger struct {
	Entries            map[string]teamOnboardingLocalEntry `json:"entries"`
	DismissedBannerKey string                              `json:"dismissed_banner_key,omitempty"`
}

type teamOnboardingResolvedItem struct {
	teamOnboardingItem
	Mode          string `json:"mode"`  // direct | vault | connect | chat
	State         string `json:"state"` // new | update | conflict | removed | skipped | done | available
	PrevVersion   string `json:"prev_version,omitempty"`
	LocalSchedule string `json:"local_schedule_id,omitempty"`
}

type teamOnboardingStateRequest struct {
	Workspace string `json:"workspace_path"`
	Project   string `json:"project,omitempty"`
}

type teamOnboardingApplyRequest struct {
	Workspace string `json:"workspace_path"`
	Project   string `json:"project,omitempty"`
	Op        string `json:"op"` // apply_all | apply_item | skip | unskip | keep_mine | take_team | remove_local | keep_local | dismiss_banner
	ItemID    string `json:"item_id,omitempty"`
	Timezone  string `json:"timezone,omitempty"`
}

type teamOnboardingStateResponse struct {
	Enabled            bool                         `json:"enabled"`
	SetupAllowed       bool                         `json:"setup_allowed"`
	Project            string                       `json:"project"`
	Revision           int                          `json:"revision"`
	Items              []teamOnboardingResolvedItem `json:"items"`
	People             []teamOnboardingPerson       `json:"people,omitempty"`
	PendingCount       int                          `json:"pending_count"`
	ActionableCount    int                          `json:"actionable_count"`
	AutoAvailableCount int                          `json:"auto_available_count"`
	ConflictCount      int                          `json:"conflict_count"`
	RemovedCount       int                          `json:"removed_count"`
	BannerDismissed    bool                         `json:"banner_dismissed"`
	BannerRevision     string                       `json:"banner_revision,omitempty"`
	PersonalMCPCatchUp bool                         `json:"personal_mcp_catchup,omitempty"`
}

var teamOnboardingLocalMu sync.Mutex

func teamOnboardingLocalPath(person, workspace string) (string, error) {
	root, err := crewroot.StateRoot()
	if err != nil || root == "" {
		return "", errors.New("Could not open local onboarding state")
	}
	sum := sha256.Sum256([]byte(person + "\x00" + workspace))
	return filepath.Join(root, "team-onboarding-local", hex.EncodeToString(sum[:16])+".json"), nil
}

func readTeamOnboardingLedger(person, workspace string) (teamOnboardingLocalLedger, error) {
	file, err := teamOnboardingLocalPath(person, workspace)
	if err != nil {
		return teamOnboardingLocalLedger{}, err
	}
	teamOnboardingLocalMu.Lock()
	defer teamOnboardingLocalMu.Unlock()
	l := teamOnboardingLocalLedger{Entries: map[string]teamOnboardingLocalEntry{}}
	raw, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return l, nil
		}
		return teamOnboardingLocalLedger{}, err
	}
	if json.Unmarshal(raw, &l) != nil || l.Entries == nil {
		l.Entries = map[string]teamOnboardingLocalEntry{}
	}
	return l, nil
}

func writeTeamOnboardingLedger(person, workspace string, l teamOnboardingLocalLedger) error {
	file, err := teamOnboardingLocalPath(person, workspace)
	if err != nil {
		return err
	}
	teamOnboardingLocalMu.Lock()
	defer teamOnboardingLocalMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	return fsutil.WriteJSONAtomic(file, l, 0600)
}

func hashText(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

func onboardingItemMode(it teamOnboardingItem) string {
	if it.AutoAvailable {
		return "vault"
	}
	switch it.Kind {
	case "secret", "app", "vault_mcp":
		return "vault"
	case "connect_app":
		return "connect"
	case "mcp", "step":
		return "chat"
	case "plugin":
		if it.HasScripts {
			return "chat"
		}
		return "direct"
	default:
		return "direct"
	}
}

func (api *StreamingAPI) fetchOnboardingBundleForWorkspace(ctx context.Context, claims *UserClaims, workspace, project string) (teamOnboardingBundleResponse, string, error) {
	if IsLocalMode() {
		if paired, found, err := pairedServerCrewFor(claims.UserID, workspace); err == nil && found && paired.crewID != "" {
			var out teamOnboardingBundleResponse
			route := "/api/crew-teams/" + url.PathEscape(paired.crewID) + "/checklists"
			if err := crewTeamRemoteJSON(ctx, claims.UserID, paired.conn, http.MethodPost, route, map[string]any{"action": "onboarding_bundle"}, &out); err == nil {
				return out, paired.crewID, nil
			}
		}
		// Project has no Team (or server Team is off): pull Organization-only Recommended bundle from the connected company server (#9057).
		if conn, ok := companyKeysRemoteServerFor(claims.UserID, workspace); ok {
			status, data, err := companyKeysRemoteDo(ctx, claims.UserID, conn, http.MethodGet, "/api/org-onboarding/bundle", nil)
			if err == nil && status == http.StatusOK {
				var out teamOnboardingBundleResponse
				if json.Unmarshal(data, &out) == nil {
					return out, "", nil
				}
			}
		}
		if unifiedTeamOnboardingEnabled() {
			return teamOnboardingBundleResponse{Enabled: true, Project: "", Items: []teamOnboardingItem{}}, "", nil
		}
		return teamOnboardingBundleResponse{Enabled: false, Items: []teamOnboardingItem{}}, "", nil
	}
	if project == "" {
		project = crewPanelProjectForPath(workspace)
	}
	if project != "" {
		if team, err := readCrewTeam(project); err == nil && team.On && team.member(claims.UserID) {
			resp, err := api.crewTeamOnboardingBundleView(ctx, team, claims.UserID)
			return resp, project, err
		}
		if crewOnboardingProjectUser(project, claims.UserID) {
			return teamOnboardingBundleResponse{Enabled: unifiedTeamOnboardingEnabled(), Project: project, ProjectUser: true, Items: []teamOnboardingItem{}}, project, nil
		}
	}
	// Project has no Team: serve Organization-only Recommended items (#9057, 19 Dec decision).
	resp, err := api.orgOnboardingBundleView(ctx, claims.UserID)
	return resp, "", err
}

func companyAppOnboardingDescription(app personCompanyApp) string {
	var base string
	switch app.State {
	case "connected":
		if app.CompanyAccount {
			base = "Connected · organization account"
		} else {
			base = "Connected"
		}
	case "ask_access":
		base = "You don’t have access yet"
	case "asked":
		base = "Waiting for an admin"
	case "use_here":
		if app.CompanyAccount {
			base = "Organization account, not used here yet"
		} else {
			base = "Connected, not used here yet"
		}
	case "sign_in_again":
		base = "Signed out"
	default:
		base = "Not connected"
	}
	if strings.TrimSpace(app.LinkedKey) != "" {
		return base + " · Key: " + strings.TrimSpace(app.LinkedKey)
	}
	return base
}

func buildCompanyAppOnboardingItem(id string, app personCompanyApp, desc, prov string, entry teamOnboardingLocalEntry) teamOnboardingResolvedItem {
	ri := teamOnboardingResolvedItem{
		teamOnboardingItem: teamOnboardingItem{
			ID:             id,
			Kind:           "connect_app",
			Name:           app.Name,
			Description:    desc,
			Version:        app.State,
			Digest:         "org_app:" + app.Name + ":" + app.State,
			Audience:       "everyone",
			AudienceLabel:  "Everyone",
			Provenance:     prov,
			ConnectScreen:  app.Opens,
			AppState:       app.State,
			CompanyAccount: app.CompanyAccount,
			LinkedKey:      app.LinkedKey,
			ForMe:          true,
		},
		Mode: "connect",
	}
	switch app.State {
	case "connected":
		ri.State = "available"
		ri.AutoAvailable = true
	case "asked":
		ri.State = "waiting"
	default:
		ri.State = "new"
		if entry.Skipped {
			ri.State = "skipped"
		}
	}
	return ri
}

func (api *StreamingAPI) resolveTeamOnboardingState(ctx context.Context, claims *UserClaims, workspace, project string) (teamOnboardingStateResponse, teamOnboardingLocalLedger, error) {
	// Step timing for slow answers only (team health 19 Dec: p50 461 / p95 927 ms with no step timing, so the slow
	// step was blind). Fast answers stay quiet; a slow one logs at most once a minute per project and person.
	var steps teamOnboardingSteps
	steps.start(time.Now())
	defer func() { steps.logIfSlow(project, claims.UserID) }()
	bundle, teamProject, err := api.fetchOnboardingBundleForWorkspace(ctx, claims, workspace, project)
	steps.mark(&steps.bundle)
	if err != nil {
		return teamOnboardingStateResponse{}, teamOnboardingLocalLedger{}, err
	}
	if !bundle.Enabled {
		return teamOnboardingStateResponse{Enabled: false, SetupAllowed: false, Project: teamProject, Items: []teamOnboardingResolvedItem{}}, teamOnboardingLocalLedger{Entries: map[string]teamOnboardingLocalEntry{}}, nil
	}
	if bundle.ProjectUser {
		logOnChangeEvery("team_onboarding_state|"+bundle.Project+"|"+claims.UserID, 0, "[TEAM_ONBOARDING] event=banner_suppressed project=%s person=%s reason=setup_false", bundle.Project, claims.UserID)
		return teamOnboardingStateResponse{Enabled: true, SetupAllowed: false, Project: bundle.Project, Revision: bundle.Revision, Items: []teamOnboardingResolvedItem{}}, teamOnboardingLocalLedger{Entries: map[string]teamOnboardingLocalEntry{}}, nil
	}
	ledger, err := readTeamOnboardingLedger(claims.UserID, workspace)
	steps.mark(&steps.ledger)
	if err != nil {
		return teamOnboardingStateResponse{}, teamOnboardingLocalLedger{}, err
	}

	// Resolve installed plugins in one call when any plugin item exists.
	pluginState := map[string]string{}
	hasPlugin := false
	for _, it := range bundle.Items {
		if it.Kind == "plugin" {
			hasPlugin = true
			break
		}
	}
	if hasPlugin && workspace != "" {
		if res, err := api.requestPluginSource(ctx, workspace, pluginbundle.Request{Action: "resolve"}); err == nil {
			if raw, ok := res["plugins"]; ok {
				if encoded, err := json.Marshal(raw); err == nil {
					var rows []struct {
						ID     string `json:"id"`
						Digest string `json:"digest"`
						State  string `json:"state"`
					}
					if json.Unmarshal(encoded, &rows) == nil {
						for _, row := range rows {
							pluginState[row.ID] = row.State
						}
					}
				}
			}
		}
	}

	steps.mark(&steps.plugins)

	// Resolve project schedules once when any schedule item exists.
	schedulesByID := map[string]productScheduleJob{}
	localProjectID := firstNonEmptyTrimmed(crewPanelProjectForPath(workspace), project)
	if api.projectActions != nil && localProjectID != "" {
		if jobs, err := api.projectActions.JobsForUserProject(ctx, claims.UserID, localProjectID); err == nil {
			for _, job := range jobs {
				schedulesByID[job.Schedule.ID] = job
			}
		}
	}

	steps.mark(&steps.schedules)

	workspaceAPIURL := getWorkspaceAPIURL()
	commandsPath := path.Join(workspace, commands.CustomCommandsSubPath)
	seen := map[string]bool{}
	resolved := make([]teamOnboardingResolvedItem, 0, len(bundle.Items))
	steps.items = len(bundle.Items)

	for _, it := range bundle.Items {
		if !it.ForMe {
			continue
		}
		seen[it.ID] = true
		entry := ledger.Entries[it.ID]
		mode := onboardingItemMode(it)
		ri := teamOnboardingResolvedItem{
			teamOnboardingItem: it,
			Mode:               mode,
			PrevVersion:        entry.Version,
			LocalSchedule:      entry.LocalScheduleID,
		}

		if mode == "vault" {
			ri.State = "available"
			resolved = append(resolved, ri)
			continue
		}
		if entry.Skipped {
			ri.State = "skipped"
			resolved = append(resolved, ri)
			continue
		}
		if entry.AcknowledgedDigest != "" && entry.AcknowledgedDigest == it.Digest {
			ri.State = "done"
			resolved = append(resolved, ri)
			continue
		}

		switch it.Kind {
		case "plugin":
			st := pluginState[it.Source]
			switch st {
			case "installed":
				ri.State = "done"
			case "different_version", "partial":
				ri.State = "update"
			case "local_changes":
				ri.State = "conflict"
			default:
				if entry.AppliedDigest != "" && entry.AppliedDigest == it.Digest {
					ri.State = "done"
				} else if entry.AppliedDigest != "" {
					ri.State = "update"
				} else {
					ri.State = "new"
				}
			}
		case "skill":
			slug := strings.TrimPrefix(it.Source, "company:")
			if slug == "" {
				slug = normalizeOnboardingSlug(it.Name)
			}
			edited, editErr := installedCompanySkillEdited(workspaceAPIURL, workspace, slug)
			steps.skillChecks++
			if entry.AppliedDigest == "" {
				if editErr == nil && !edited {
					// Already installed and matching marker.
					steps.skillScans++
					if inv, err := skills.DiscoverSkillsIn(workspaceAPIURL, workspace); err == nil && inv != nil {
						found := false
						for _, sk := range inv.Skills {
							if sk.FolderName == slug {
								found = true
								if sk.BrainSource != "" && strings.Contains(sk.BrainSource, it.Digest) {
									ri.State = "done"
								} else {
									ri.State = "update"
								}
								break
							}
						}
						if !found {
							ri.State = "new"
						}
					} else {
						ri.State = "new"
					}
				} else if editErr == nil && edited {
					ri.State = "conflict"
				} else {
					ri.State = "new"
				}
			} else if entry.AppliedDigest == it.Digest {
				ri.State = "done"
			} else if editErr == nil && edited {
				ri.State = "conflict"
			} else {
				ri.State = "update"
			}
		case "command":
			cmdName := firstNonEmptyTrimmed(entry.LocalCommandName, it.CommandName, normalizeOnboardingSlug(it.Name))
			cmd, err := commands.GetCommandAt(workspaceAPIURL, commandsPath, cmdName)
			steps.commandReads++
			if err != nil || cmd == nil {
				ri.State = "new"
			} else if entry.AppliedDigest == it.Digest {
				ri.State = "done"
			} else {
				localHash := hashText(cmd.Content)
				if entry.BaselineHash != "" && localHash != entry.BaselineHash {
					ri.State = "conflict"
				} else if entry.AppliedDigest != "" {
					ri.State = "update"
				} else if localHash == hashText(it.CommandContent) {
					ri.State = "done"
				} else {
					ri.State = "conflict"
				}
			}
		case "schedule":
			job, exists := schedulesByID[entry.LocalScheduleID]
			if !exists || entry.LocalScheduleID == "" {
				ri.State = "new"
			} else if entry.AppliedDigest == it.Digest {
				ri.State = "done"
			} else {
				prompt := ""
				if len(job.Schedule.Messages) > 0 {
					prompt = job.Schedule.Messages[0]
				}
				// Note: pausing/resuming a schedule locally does not count as a conflict.
				localHash := hashText(job.Schedule.Name, job.Schedule.CronExpression, prompt)
				if entry.BaselineHash != "" && localHash != entry.BaselineHash {
					ri.State = "conflict"
				} else {
					ri.State = "update"
				}
			}
		default: // mcp, step
			if entry.AppliedDigest == it.Digest {
				ri.State = "done"
			} else if entry.AppliedDigest != "" {
				ri.State = "update"
			} else {
				ri.State = "new"
			}
		}

		resolved = append(resolved, ri)
	}

	// Surface items that were previously applied here but removed from Team Onboarding (#8688).
	for id, entry := range ledger.Entries {
		if seen[id] || entry.Detached || entry.AppliedDigest == "" {
			continue
		}
		resolved = append(resolved, teamOnboardingResolvedItem{
			teamOnboardingItem: teamOnboardingItem{
				ID:            id,
				Kind:          entry.Kind,
				Name:          firstNonEmptyTrimmed(entry.Name, id),
				Description:   "Removed from Team Onboarding",
				Version:       "Removed",
				AudienceLabel: "Everyone",
				ForMe:         true,
			},
			Mode:          "direct",
			State:         "removed",
			PrevVersion:   entry.Version,
			LocalSchedule: entry.LocalScheduleID,
		})
	}

	steps.mark(&steps.itemsTime)

	// Merge all visible Organization apps (server + Mac, with or without a Team) with full CompanyAppsPanelRow state parity (#9057, 19 Dec decision).
	if workspace != "" {
		if appsView, err := api.companyAppsForWorkspace(ctx, claims.UserID, workspace); err == nil {
			// Index existing app/vault_mcp/connect_app items by normalized name so an item recommended by both Org and Team shows once.
			existingAppIdx := map[string]int{}
			for i, ri := range resolved {
				if ri.Kind == "app" || ri.Kind == "vault_mcp" || ri.Kind == "connect_app" {
					existingAppIdx[strings.ToLower(strings.TrimSpace(ri.Name))] = i
				}
			}
			for _, app := range appsView.Apps {
				if app.Hidden {
					continue
				}
				switch app.State {
				case "connect", "sign_in_again", "use_here", "ask_access", "asked", "connected":
				default:
					continue
				}
				id := "org_app:" + app.Name
				if seen[id] {
					continue
				}
				seen[id] = true

				desc := companyAppOnboardingDescription(app)
				prov := "org"
				if idx, dup := existingAppIdx[strings.ToLower(strings.TrimSpace(app.Name))]; dup {
					if resolved[idx].Provenance == "team" || resolved[idx].Provenance == "org_team" {
						prov = "org_team"
					}
					// Replace the generic Team Vault entry with the richer Organization app entry (preserving merged provenance).
					resolved[idx] = buildCompanyAppOnboardingItem(id, app, desc, prov, ledger.Entries[id])
					continue
				}
				resolved = append(resolved, buildCompanyAppOnboardingItem(id, app, desc, prov, ledger.Entries[id]))
			}
		}
	}

	steps.mark(&steps.apps)

	rev := bundle.Revision
	if rev == 0 && len(resolved) > 0 {
		rev = 1
	}
	out := teamOnboardingStateResponse{
		Enabled:            true,
		SetupAllowed:       true,
		Project:            bundle.Project,
		Revision:           rev,
		Items:              resolved,
		People:             bundle.People,
		PersonalMCPCatchUp: personalMCPCatchUpOn(),
	}
	bannerParts := []string{out.Project}
	for _, ri := range resolved {
		switch ri.State {
		case "available":
			out.AutoAvailableCount++
		case "new", "update":
			out.PendingCount++
			out.ActionableCount++
			bannerParts = append(bannerParts, ri.ID+"="+ri.Digest+":"+ri.State)
		case "conflict":
			out.PendingCount++
			out.ConflictCount++
			bannerParts = append(bannerParts, ri.ID+"="+ri.Digest+":"+ri.State)
		case "removed":
			out.PendingCount++
			out.RemovedCount++
			bannerParts = append(bannerParts, ri.ID+"="+ri.Digest+":"+ri.State)
		}
	}
	if len(bannerParts) > 1 {
		out.BannerRevision = hashText(bannerParts...)
		if ledger.DismissedBannerKey != "" && ledger.DismissedBannerKey == out.BannerRevision {
			out.BannerDismissed = true
		}
	}
	logOnChangeEvery("team_onboarding_state|"+out.Project+"|"+claims.UserID, 0, "[TEAM_ONBOARDING] event=state_computed project=%s person=%s setup_allowed=%t actionable=%d auto_available=%d conflicts=%d removed=%d banner_dismissed=%t revision=%d", out.Project, claims.UserID, out.SetupAllowed, out.ActionableCount, out.AutoAvailableCount, out.ConflictCount, out.RemovedCount, out.BannerDismissed, out.Revision)
	return out, ledger, nil
}

func (api *StreamingAPI) handleTeamOnboardingState(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" {
		externalError(w, http.StatusUnauthorized, "login_required", "Sign in to view Team Onboarding")
		return
	}
	var req teamOnboardingStateRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req) != nil || strings.TrimSpace(req.Workspace) == "" {
		externalError(w, http.StatusBadRequest, "invalid_request", "Provide workspace_path")
		return
	}
	if !crewProjectOwnedByCaller(claims.UserID, req.Workspace) {
		externalError(w, http.StatusForbidden, "workspace_forbidden", "Open your own project")
		return
	}
	state, _, err := api.resolveTeamOnboardingState(r.Context(), claims, req.Workspace, req.Project)
	if err != nil {
		externalError(w, http.StatusBadGateway, "onboarding_unavailable", err.Error())
		return
	}
	externalJSON(w, state)
}

func (api *StreamingAPI) applySingleDirectOnboardingItem(ctx context.Context, claims *UserClaims, workspace, project, tz string, it teamOnboardingResolvedItem, ledger *teamOnboardingLocalLedger, forceOverwrite bool) error {
	workspaceAPIURL := getWorkspaceAPIURL()
	entry := ledger.Entries[it.ID]
	entry.ItemID = it.ID
	entry.Kind = it.Kind
	entry.Name = it.Name
	entry.Version = it.Version
	entry.Skipped = false
	entry.Detached = false
	entry.AcknowledgedDigest = ""

	switch it.Kind {
	case "plugin":
		if it.HasScripts {
			return errors.New("scripted plugin requires interactive review in chat")
		}
		inspected, err := api.requestPluginSource(ctx, workspace, pluginbundle.Request{Action: "inspect", Source: it.Source})
		if err != nil {
			return err
		}
		preview, _ := inspected["preview"].(map[string]any)
		digest, _ := preview["digest"].(string)
		pkgID, _ := preview["id"].(string)
		if digest == "" {
			return fmt.Errorf("could not verify plugin preview for %s", it.Name)
		}
		var selected []string
		if rawSkills, ok := preview["skills"].([]any); ok {
			for _, raw := range rawSkills {
				if m, ok := raw.(map[string]any); ok {
					if name, _ := m["name"].(string); name != "" {
						selected = append(selected, name)
					}
				}
			}
		}
		var base string
		if cur, ok := inspected["installed"].(map[string]any); ok {
			base, _ = cur["digest"].(string)
		}
		if _, err := api.requestPluginSource(ctx, workspace, pluginbundle.Request{
			Action:   "install",
			Source:   it.Source,
			ID:       pkgID,
			Digest:   digest,
			Base:     base,
			Selected: selected,
		}); err != nil {
			return err
		}
		entry.AppliedDigest = it.Digest
		entry.LocalPluginID = pkgID

	case "skill":
		slug := strings.TrimPrefix(it.Source, "company:")
		if slug == "" {
			slug = normalizeOnboardingSlug(it.Name)
		}
		actor := companySkillActor(ctx)
		pkg, err := installCompanySkillPackage(ctx, actor, workspaceAPIURL, workspace, slug, forceOverwrite)
		if err != nil {
			return err
		}
		autoSelectInstalledWorkspaceSkills(ctx, workspace, pkg.Slug)
		entry.AppliedDigest = it.Digest
		entry.LocalSkillFolder = pkg.Slug

	case "command":
		cmdName := firstNonEmptyTrimmed(it.CommandName, normalizeOnboardingSlug(it.Name))
		commandsPath := path.Join(workspace, commands.CustomCommandsSubPath)
		if _, err := commands.GetCommandAt(workspaceAPIURL, commandsPath, cmdName); err == nil {
			if _, err := commands.UpdateCommandAt(workspaceAPIURL, commandsPath, cmdName, it.CommandContent); err != nil {
				return err
			}
		} else {
			if _, err := commands.CreateCommandAt(workspaceAPIURL, commandsPath, cmdName, it.CommandContent); err != nil {
				return err
			}
		}
		entry.AppliedDigest = it.Digest
		entry.BaselineHash = hashText(it.CommandContent)
		entry.LocalCommandName = cmdName

	case "schedule":
		if api.projectActions == nil {
			return errors.New("project schedules are unavailable")
		}
		localProjectID := firstNonEmptyTrimmed(crewPanelProjectForPath(workspace), project)
		if localProjectID == "" {
			return errors.New("could not resolve project for schedule")
		}
		scheduleTZ := firstNonEmptyTrimmed(it.ScheduleTZ, tz)
		scheduleName := firstNonEmptyTrimmed(it.ScheduleName, it.Name)
		if entry.LocalScheduleID != "" {
			if _, err := api.projectActions.UpdateProjectSchedule(ctx, claims.UserID, entry.LocalScheduleID, func(s *productschedule.Schedule) {
				s.Name = scheduleName
				s.Description = it.Description
				s.CronExpression = it.ScheduleCron
				if it.ScheduleTZ != "" {
					s.Timezone = it.ScheduleTZ
				}
				s.Messages = []string{it.SchedulePrompt}
				// Preserve teammate's local Enabled/paused toggle on upgrade.
			}); err == nil {
				entry.AppliedDigest = it.Digest
				entry.BaselineHash = hashText(scheduleName, it.ScheduleCron, it.SchedulePrompt)
				ledger.Entries[it.ID] = entry
				return nil
			}
		}
		created, err := api.projectActions.CreateProjectSchedule(ctx, claims.UserID, crewProfileID, localProjectID, productschedule.Schedule{
			Name:           scheduleName,
			Description:    it.Description,
			Enabled:        true,
			CronExpression: it.ScheduleCron,
			Timezone:       scheduleTZ,
			Messages:       []string{it.SchedulePrompt},
		})
		if err != nil {
			return err
		}
		entry.AppliedDigest = it.Digest
		entry.BaselineHash = hashText(scheduleName, it.ScheduleCron, it.SchedulePrompt)
		entry.LocalScheduleID = created.Schedule.ID

	default:
		return fmt.Errorf("item %q cannot be directly synced", it.Name)
	}

	ledger.Entries[it.ID] = entry
	return nil
}

func buildBatchedOnboardingPrompt(items []teamOnboardingResolvedItem) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Complete the remaining Recommended items in this project in one pass, verify each one, and summarize what is ready (never ask for or paste secret values in chat — keep keys in Vault):\n")
	for i, it := range items {
		fmt.Fprintf(&b, "\n%d. **%s** (%s)", i+1, it.Name, it.Kind)
		if it.Description != "" {
			fmt.Fprintf(&b, " — %s", it.Description)
		}
		if it.Kind == "plugin" && it.Source != "" {
			fmt.Fprintf(&b, "\n   - Inspect and ask me to confirm before installing `%s` (includes scripts).", it.Source)
		}
		if it.Instructions != "" {
			fmt.Fprintf(&b, "\n   - Instructions: %s", it.Instructions)
		}
		for _, step := range it.Checklist {
			if strings.TrimSpace(step) != "" {
				fmt.Fprintf(&b, "\n   - Check: %s", strings.TrimSpace(step))
			}
		}
	}
	return b.String()
}

func (api *StreamingAPI) handleTeamOnboardingApply(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" {
		externalError(w, http.StatusUnauthorized, "login_required", "Sign in to apply Team Onboarding")
		return
	}
	var req teamOnboardingApplyRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req) != nil || strings.TrimSpace(req.Workspace) == "" || strings.TrimSpace(req.Op) == "" {
		externalError(w, http.StatusBadRequest, "invalid_request", "Provide workspace_path and op")
		return
	}
	if !crewProjectOwnedByCaller(claims.UserID, req.Workspace) {
		externalError(w, http.StatusForbidden, "workspace_forbidden", "Open your own project")
		return
	}

	start := time.Now()
	state, ledger, err := api.resolveTeamOnboardingState(r.Context(), claims, req.Workspace, req.Project)
	if err != nil {
		externalError(w, http.StatusBadGateway, "onboarding_unavailable", err.Error())
		return
	}
	if !state.Enabled || !state.SetupAllowed {
		externalError(w, http.StatusBadRequest, "onboarding_disabled", "Unified Team Onboarding is not enabled for this workspace")
		return
	}

	byID := map[string]teamOnboardingResolvedItem{}
	for _, it := range state.Items {
		byID[it.ID] = it
	}

	appliedCount, skippedEdited, skippedScripted := 0, 0, 0
	var chatItems []teamOnboardingResolvedItem
	var itemErrors []string

	switch req.Op {
	case "dismiss_banner":
		if state.BannerRevision != "" {
			ledger.DismissedBannerKey = state.BannerRevision
			log.Printf("[TEAM_ONBOARDING] event=banner_dismissed project=%s person=%s revision=%s pending=%d", state.Project, claims.UserID, state.BannerRevision, state.PendingCount)
		}

	case "apply_all":
		ledger.DismissedBannerKey = ""
		for _, it := range state.Items {
			switch it.State {
			case "conflict":
				skippedEdited++
			case "new", "update":
				if it.Mode == "connect" {
					continue
				}
				if it.Mode == "direct" {
					if err := api.applySingleDirectOnboardingItem(r.Context(), claims, req.Workspace, state.Project, req.Timezone, it, &ledger, false); err != nil {
						itemErrors = append(itemErrors, fmt.Sprintf("%s: %v", it.Name, err))
					} else {
						appliedCount++
					}
				} else if it.Mode == "chat" {
					if it.Kind == "plugin" && it.HasScripts {
						skippedScripted++
					}
					chatItems = append(chatItems, it)
				}
			}
		}
		log.Printf("[TEAM_ONBOARDING] event=apply_direct project=%s person=%s revision=%d applied=%d skipped_edited=%d skipped_scripted=%d ms=%d", state.Project, claims.UserID, state.Revision, appliedCount, skippedEdited, skippedScripted, time.Since(start).Milliseconds())

	case "apply_item", "take_team":
		it, ok := byID[req.ItemID]
		if !ok {
			externalError(w, http.StatusNotFound, "item_not_found", "Onboarding item not found")
			return
		}
		if it.Mode == "direct" {
			if err := api.applySingleDirectOnboardingItem(r.Context(), claims, req.Workspace, state.Project, req.Timezone, it, &ledger, req.Op == "take_team"); err != nil {
				externalError(w, http.StatusBadRequest, "apply_failed", err.Error())
				return
			}
			appliedCount = 1
			if req.Op == "take_team" {
				log.Printf("[TEAM_ONBOARDING] event=conflict_resolved project=%s person=%s item=%s choice=take_team", state.Project, claims.UserID, it.ID)
			} else {
				log.Printf("[TEAM_ONBOARDING] event=apply_direct project=%s person=%s revision=%d applied=1 skipped_edited=0 skipped_scripted=0 ms=%d", state.Project, claims.UserID, state.Revision, time.Since(start).Milliseconds())
			}
		} else if it.Mode == "chat" {
			chatItems = append(chatItems, it)
		}

	case "skip", "unskip":
		it, ok := byID[req.ItemID]
		if !ok {
			externalError(w, http.StatusNotFound, "item_not_found", "Onboarding item not found")
			return
		}
		entry := ledger.Entries[it.ID]
		entry.ItemID = it.ID
		entry.Kind = it.Kind
		entry.Name = it.Name
		entry.Skipped = req.Op == "skip"
		ledger.Entries[it.ID] = entry
		log.Printf("[TEAM_ONBOARDING] event=item_skipped project=%s person=%s item=%s skipped=%t", state.Project, claims.UserID, it.ID, entry.Skipped)

	case "keep_mine":
		it, ok := byID[req.ItemID]
		if !ok {
			externalError(w, http.StatusNotFound, "item_not_found", "Onboarding item not found")
			return
		}
		entry := ledger.Entries[it.ID]
		entry.ItemID = it.ID
		entry.Kind = it.Kind
		entry.Name = it.Name
		entry.AcknowledgedDigest = it.Digest
		ledger.Entries[it.ID] = entry
		log.Printf("[TEAM_ONBOARDING] event=conflict_resolved project=%s person=%s item=%s choice=keep_mine", state.Project, claims.UserID, it.ID)

	case "remove_local":
		entry, ok := ledger.Entries[req.ItemID]
		if !ok {
			externalError(w, http.StatusNotFound, "item_not_found", "Onboarding item not found")
			return
		}
		workspaceAPIURL := getWorkspaceAPIURL()
		switch entry.Kind {
		case "command":
			if entry.LocalCommandName != "" {
				_ = commands.DeleteCommandAt(workspaceAPIURL, path.Join(req.Workspace, commands.CustomCommandsSubPath), entry.LocalCommandName)
			}
		case "skill":
			if entry.LocalSkillFolder != "" {
				_ = skills.UninstallSkillIn(r.Context(), workspaceAPIURL, req.Workspace, entry.LocalSkillFolder)
				invalidateWorkspaceCompanySkillSync(req.Workspace)
				autoDeselectUninstalledWorkspaceSkill(r.Context(), req.Workspace, entry.LocalSkillFolder)
			}
		case "schedule":
			if entry.LocalScheduleID != "" && api.projectActions != nil {
				_ = api.projectActions.DeleteProjectSchedule(r.Context(), claims.UserID, entry.LocalScheduleID)
			}
		}
		delete(ledger.Entries, req.ItemID)
		log.Printf("[TEAM_ONBOARDING] event=removal_resolved project=%s person=%s item=%s choice=remove", state.Project, claims.UserID, req.ItemID)

	case "keep_local":
		entry, ok := ledger.Entries[req.ItemID]
		if !ok {
			externalError(w, http.StatusNotFound, "item_not_found", "Onboarding item not found")
			return
		}
		entry.Detached = true
		ledger.Entries[req.ItemID] = entry
		log.Printf("[TEAM_ONBOARDING] event=removal_resolved project=%s person=%s item=%s choice=keep_local", state.Project, claims.UserID, req.ItemID)

	default:
		externalError(w, http.StatusBadRequest, "invalid_op", "Unsupported onboarding operation")
		return
	}

	// Mark interactive items as applied when queued via batched prompt so repeated Apply All doesn't re-queue the same revision.
	batchedPrompt := buildBatchedOnboardingPrompt(chatItems)
	if len(chatItems) > 0 {
		for _, it := range chatItems {
			entry := ledger.Entries[it.ID]
			entry.ItemID = it.ID
			entry.Kind = it.Kind
			entry.Name = it.Name
			entry.Version = it.Version
			entry.AppliedDigest = it.Digest
			entry.Skipped = false
			ledger.Entries[it.ID] = entry
		}
		log.Printf("[TEAM_ONBOARDING] event=apply_prompt_queued project=%s person=%s revision=%d interactive_items=%d", state.Project, claims.UserID, state.Revision, len(chatItems))
	}

	if err := writeTeamOnboardingLedger(claims.UserID, req.Workspace, ledger); err != nil {
		externalError(w, http.StatusInternalServerError, "ledger_save_failed", "Could not save onboarding progress")
		return
	}

	nextState, _, err := api.resolveTeamOnboardingState(r.Context(), claims, req.Workspace, req.Project)
	if err != nil {
		nextState = state
	}
	externalJSON(w, map[string]any{
		"state":            nextState,
		"applied_direct":   appliedCount,
		"skipped_edited":   skippedEdited,
		"skipped_scripted": skippedScripted,
		"batched_prompt":   batchedPrompt,
		"errors":           itemErrors,
	})
}
