package server

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

// Collaborator right-side view (#9151 slice B, AI Teammates v2 §1):
// A paired Collaborator (not owner or co-owner) on an online agent gets a chat-first
// view: right pane closed by default, only this agent's Artifacts and Live Apps (view
// and comment), and the Team panel only if they are already in that Team. Space Files,
// Secrets, MCPs, Skills, Schedules, Share settings, other agents, workers and Asks are
// refused by the backend and omitted from the UI. Co-owners and Ask-only people keep
// existing behaviour unchanged.

const (
	collaboratorPanelArtifactsApps = "artifacts_apps"
	collaboratorPanelTeam          = "team"
)

type crewCollaboratorArtifactApp struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Artifact     bool   `json:"artifact,omitempty"`
	ShortCode    string `json:"short_code,omitempty"`
	DocumentPath string `json:"document_path,omitempty"`
	CanComment   bool   `json:"can_comment"`
}

type crewCollaboratorViewResponse struct {
	Collaborator     bool                          `json:"collaborator"`
	DefaultRightOpen bool                          `json:"default_right_open"`
	InTeam           bool                          `json:"in_team"`
	CanType          bool                          `json:"can_type"`
	Panels           []string                      `json:"panels"`
	ArtifactsApps    []crewCollaboratorArtifactApp `json:"artifacts_apps"`
}

func logCollaboratorViewRefusal(project, agent, viewer, surface, reason string, extra ...any) {
	kv := []any{
		"project", project,
		"viewer", teamLogID(viewer),
		"surface", surface,
		"outcome", "refused",
		"reason", reason,
	}
	if strings.TrimSpace(agent) != "" {
		kv = append(kv, "agent", agent)
	}
	kv = append(kv, extra...)
	logOnlineAgent("collaborator_view", kv...)
}

// crewCollaboratorRestricted reports whether viewer is a non-maintainer (neither owner
// nor co-owner) accessing an online Space under online_agents_v1, where Space internals
// (Files, Secrets, MCPs, Skills, Schedules, Share settings, other agents, workers) must
// be refused by the server (#9151). Co-owners, owners, local/Mac projects, and servers
// without online_agents_v1 return false.
func crewCollaboratorRestricted(project, viewer string) bool {
	project = strings.TrimSpace(project)
	viewer = strings.TrimSpace(viewer)
	if !featureflags.On("online_agents_v1") || IsLocalMode() || project == "" || viewer == "" {
		return false
	}
	if !crewLivesOnServer(project) {
		return false
	}
	return !crewServerProjectBuilder(project, viewer)
}

// crewProjectIDForWorkspace resolves the canonical project ID for a Crew workspace root.
func crewProjectIDForWorkspace(root string) string {
	if rec, ok := crewOwnerRecordAt(root); ok && strings.TrimSpace(rec.ProjectID) != "" {
		return strings.TrimSpace(rec.ProjectID)
	}
	return strings.TrimSpace(crewProjectIDOfRoot(root))
}

// crewCollaboratorInTeam reports whether viewer is already a member of project's Team
// (so the Team panel is allowed alongside this agent's Artifacts/Live Apps).
func crewCollaboratorInTeam(t crewTeam, project, viewer string) bool {
	viewer = strings.TrimSpace(viewer)
	if viewer == "" {
		return false
	}
	if t.On && t.member(viewer) {
		return true
	}
	return crewLivesOnServer(project) && crewServerOnlineTeamMember(project, viewer)
}

// crewCollaboratorPairedAgents returns every agent in project where viewer currently has
// active paired read access (both Team members and online_agents_v1 chosen outsiders).
func crewCollaboratorPairedAgents(project, viewer string) (crewTeam, []crewTeamRegisteredAgent) {
	project = strings.TrimSpace(project)
	viewer = strings.TrimSpace(viewer)
	if project == "" || viewer == "" {
		return crewTeam{}, nil
	}
	t, err := readCrewTeam(project)
	if err != nil {
		return crewTeam{}, nil
	}
	now := crewPairNow()
	var paired []crewTeamRegisteredAgent
	for _, raw := range t.Agents {
		if raw.ID == "" {
			continue
		}
		a := t.withProjectRecord(raw)
		if t.pairAllows(a.ID, viewer, now) {
			paired = append(paired, a)
		}
	}
	return t, paired
}

// crewAgentOwnedDashboardIDs returns the exact set of managed Artifacts (from artifact_agents)
// and Live Apps (from appLinks.Agents) that belong to one specific agent in project.
func crewAgentOwnedDashboardIDs(ctx context.Context, project, root, ownerID, chatKey string) map[string]bool {
	out := map[string]bool{}
	project = strings.TrimSpace(project)
	root = strings.TrimSpace(root)
	chatKey = strings.TrimSpace(chatKey)
	if project == "" || root == "" || chatKey == "" {
		return out
	}
	makers := map[string]bool{}
	if owner := strings.TrimSpace(ownerID); owner != "" {
		makers[owner] = true
		if maker := crewTeamProjectMaker(owner); maker != "" {
			makers[maker] = true
		}
	}
	if store, err := openArtifactCommentStore(); err == nil {
		rows, qErr := store.db.QueryContext(ctx, `SELECT dashboard, owner FROM artifact_agents WHERE root=? AND chat_key=?`, root, chatKey)
		if qErr == nil {
			for rows.Next() {
				var dashID, rowOwner string
				if rows.Scan(&dashID, &rowOwner) == nil && dashID != "" {
					if len(makers) == 0 || makers[strings.TrimSpace(rowOwner)] {
						out[dashID] = true
					}
				}
			}
			rows.Close()
		}
		store.Close()
	}
	tab, hasTab := strings.CutPrefix(chatKey, project+codeChatSideMarker)
	if hasTab && tab != "" {
		if list, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: root, Action: "list"}); err == nil {
			for _, app := range list.Dashboards {
				if app.Artifact {
					continue
				}
				links, _, linkErr := readAppLinks(project, app.ID)
				if linkErr == nil && appSelected(links.Agents, tab) {
					out[app.ID] = true
				}
			}
		}
	}
	return out
}

// crewCollaboratorAllowedDashboardIDs returns the union of Artifacts and Live Apps owned by
// the agent(s) viewer is actively paired with in project. The boolean reports whether viewer
// is a paired Collaborator in project (false for Ask-only or non-paired Run-mode viewers).
func crewCollaboratorAllowedDashboardIDs(ctx context.Context, project, root, viewer string) (map[string]bool, bool) {
	_, paired := crewCollaboratorPairedAgents(project, viewer)
	if len(paired) == 0 {
		return nil, false
	}
	allowed := map[string]bool{}
	for _, a := range paired {
		for id := range crewAgentOwnedDashboardIDs(ctx, project, root, a.OwnerID, a.ChatKey) {
			allowed[id] = true
		}
	}
	return allowed, true
}

func crewCollaboratorArtifactItems(ctx context.Context, project, root string, allowedIDs map[string]bool) []crewCollaboratorArtifactApp {
	items := []crewCollaboratorArtifactApp{}
	if root == "" || len(allowedIDs) == 0 {
		return items
	}
	list, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: root, Action: "list"})
	if err != nil {
		return items
	}
	target := dashboardTarget{Root: root, Kind: "crew", ID: project, PageOnly: true}
	for _, d := range list.Dashboards {
		if !allowedIDs[d.ID] {
			continue
		}
		code := ""
		if d.Managed {
			row := map[string]any{}
			addDashboardQuestionResource(ctx, target, d, row)
			if shortPath, _ := row["short_path"].(string); strings.HasPrefix(shortPath, "/d/") {
				code = strings.TrimPrefix(shortPath, "/d/")
			}
		}
		items = append(items, crewCollaboratorArtifactApp{
			ID:           d.ID,
			Title:        d.Title,
			Artifact:     d.Artifact,
			ShortCode:    code,
			DocumentPath: d.DocumentPath,
			CanComment:   d.Artifact && !d.Motion,
		})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Title < items[j].Title })
	return items
}

func resolveCollaboratorAgent(t crewTeam, agentRef string) (crewTeamRegisteredAgent, bool) {
	agentRef = strings.TrimSpace(agentRef)
	if agentRef == "" {
		return crewTeamRegisteredAgent{}, false
	}
	if a, ok := t.Agents[agentRef]; ok {
		return t.withProjectRecord(a), true
	}
	for _, a := range t.Agents {
		if a.ChatKey == agentRef || a.Tab == agentRef {
			return t.withProjectRecord(a), true
		}
	}
	return crewTeamRegisteredAgent{}, false
}

// handleCrewCollaboratorView is GET /api/crew-teams/{project}/collaborator-view?agent_id=<id_or_chat_key>.
// Backend source of truth for what a paired Collaborator's right pane may show (#9151 slice B).
func (api *StreamingAPI) handleCrewCollaboratorView(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "authentication_required", "Sign in to open this chat.")
		return
	}
	viewer := strings.TrimSpace(claims.UserID)
	project := strings.TrimSpace(mux.Vars(r)["project"])
	agentRef := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	if project == "" || agentRef == "" {
		externalError(w, http.StatusBadRequest, "invalid_agent", "Choose an agent first.")
		return
	}
	if !crewTeamAccountActive(viewer) {
		logCollaboratorViewRefusal(project, agentRef, viewer, "view", "account_inactive")
		externalError(w, http.StatusForbidden, "account_inactive", "Your account is inactive.")
		return
	}
	// Owners and co-owners keep the full Space workbench unchanged.
	if crewServerProjectBuilder(project, viewer) || (!crewLivesOnServer(project) && ownerOfCrewProjectID(project) == viewer) {
		externalJSON(w, crewCollaboratorViewResponse{
			Collaborator:     false,
			DefaultRightOpen: true,
			InTeam:           true,
			CanType:          true,
			Panels:           []string{},
			ArtifactsApps:    []crewCollaboratorArtifactApp{},
		})
		return
	}
	t, err := readCrewTeam(project)
	if err != nil {
		logCollaboratorViewRefusal(project, agentRef, viewer, "view", "team_unavailable")
		externalError(w, http.StatusForbidden, "not_paired", "This agent is not shared with you.")
		return
	}
	reg, found := resolveCollaboratorAgent(t, agentRef)
	if !found {
		logCollaboratorViewRefusal(project, agentRef, viewer, "view", "agent_not_found")
		externalError(w, http.StatusForbidden, "not_paired", "This agent is not shared with you.")
		return
	}
	// Agent's own maker keeps normal owner behaviour.
	if viewer == reg.OwnerID || viewer == crewTeamProjectMaker(reg.OwnerID) {
		externalJSON(w, crewCollaboratorViewResponse{
			Collaborator:     false,
			DefaultRightOpen: true,
			InTeam:           true,
			CanType:          true,
			Panels:           []string{},
			ArtifactsApps:    []crewCollaboratorArtifactApp{},
		})
		return
	}
	now := crewPairNow()
	if !t.pairAllows(reg.ID, viewer, now) {
		reason := "not_paired"
		if reg.hadTimedPairExpiredAt(now) {
			reason = "pair_expired"
		}
		logCollaboratorViewRefusal(project, reg.ID, viewer, "view", reason)
		externalError(w, http.StatusForbidden, reason, "This agent is not shared with you.")
		return
	}
	inTeam := crewCollaboratorInTeam(t, project, viewer)
	canType := t.canWrite(reg.ID, viewer, now)
	panels := []string{collaboratorPanelArtifactsApps}
	if inTeam {
		panels = append(panels, collaboratorPanelTeam)
	}
	root := crewProjectRootByID(project)
	allowedIDs := crewAgentOwnedDashboardIDs(r.Context(), project, root, reg.OwnerID, reg.ChatKey)
	items := crewCollaboratorArtifactItems(r.Context(), project, root, allowedIDs)
	logOnChange(
		"collab_view|"+project+"|"+reg.ID+"|"+viewer,
		"%s",
		onlineAgentLine("collaborator_view",
			"project", project,
			"agent", reg.ID,
			"viewer", teamLogID(viewer),
			"surface", "view",
			"outcome", "allowed",
			"in_team", inTeam,
			"can_type", canType,
			"items", len(items),
		),
	)
	externalJSON(w, crewCollaboratorViewResponse{
		Collaborator:     true,
		DefaultRightOpen: false,
		InTeam:           inTeam,
		CanType:          canType,
		Panels:           panels,
		ArtifactsApps:    items,
	})
}
