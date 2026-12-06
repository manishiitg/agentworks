package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

type projectManagerChatMeta struct {
	ChatID          string `json:"chat_id"`
	Title           string `json:"title"`
	Purpose         string `json:"purpose,omitempty"`
	IsDefaultAgent  bool   `json:"is_default_agent,omitempty"`
	Engine          string `json:"engine,omitempty"`
	ModelID         string `json:"model_id,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	Activity        string `json:"activity"`
	UpdatedAt       string `json:"updated_at,omitempty"`
}

type projectManagerProjectChats struct {
	ProjectID   string                   `json:"project_id"`
	ProjectName string                   `json:"project_name"`
	Chats       []projectManagerChatMeta `json:"chats"`
}

func isStrictProjectOwner(binding crewProjectBinding, userID string) bool {
	if !binding.OwnedByCaller || binding.CoOwner {
		return false
	}
	if sanitizeUserIDForPath(binding.OwnerID) != sanitizeUserIDForPath(userID) {
		return false
	}
	if regOwner, ok := crewProjectOwnerID(binding.Binding.WorkspacePath); ok && sanitizeUserIDForPath(regOwner) != sanitizeUserIDForPath(userID) {
		return false
	}
	return true
}

func isProjectSharedWithAnyone(projectID, workspacePath string) bool {
	if len(crewCoOwnerIDs(workspacePath)) > 0 {
		return true
	}
	if rec, found := crewOwnerRecordAt(workspacePath); found {
		if len(rec.CoOwners) > 0 || len(rec.Users) > 0 || len(crewProjectTeamUserIDs(rec)) > 0 || len(rec.SharedAgents) > 0 || len(rec.Bots) > 0 {
			return true
		}
	}
	if strings.TrimSpace(projectID) != "" {
		if len(readMacSharedAgents(projectID)) > 0 {
			return true
		}
		if t, err := readCrewTeamReadOnly(projectID); err == nil && t.On {
			return true
		}
		if st := readCrewTeamState(projectID); st.TeamOn || strings.TrimSpace(st.MemberOf) != "" {
			return true
		}
	}
	return false
}

// handleProjectManagerListChats implements read-only cross-project chat metadata
// listing (#4678 Slice 1). Scope is strictly server-decided:
//   - Only callable from a project strictly owned by the caller that is not
//     shared with anyone (no co-owners, Users, or Team).
//   - Only includes projects strictly owned by claims.UserID (never shared,
//     co-owned, or Team projects).
//   - Returns metadata only (chat id, title, purpose, engine/model, activity);
//     never chat text, files, or secrets.
func (api *StreamingAPI) handleProjectManagerListChats(
	w http.ResponseWriter,
	r *http.Request,
	claims *UserClaims,
	callerCrew crewProjectBinding,
	callerManifest productProjectManifest,
	targetProjectID string,
) {
	ctx := r.Context()
	callerProjectID := strings.TrimSpace(callerManifest.ID)
	callerWorkspace := callerCrew.Binding.WorkspacePath

	if !isStrictProjectOwner(callerCrew, claims.UserID) {
		log.Printf("[PROJECT_MANAGER] event=refused caller_project=%s reason=not_owner", callerProjectID)
		externalError(w, http.StatusForbidden, "not_owner", "Only the project owner can list chats across owned projects.")
		return
	}
	if isProjectSharedWithAnyone(callerProjectID, callerWorkspace) {
		log.Printf("[PROJECT_MANAGER] event=refused caller_project=%s reason=project_shared", callerProjectID)
		externalError(w, http.StatusForbidden, "project_shared", "Cross-project chat listing is only available from a private project you own (not shared with co-owners, Users, or a Team).")
		return
	}

	profile, err := api.agentProfiles.Resolve(crewProfileID, 0, claims.UserID)
	if err != nil || !userAllowedProduct(claims, profile.Product) {
		externalError(w, http.StatusForbidden, "forbidden", "Project access is unavailable.")
		return
	}

	// Reuse existing owner-only project discovery: listCrewProjectsForOwner with
	// ownerID == claims.UserID never scans other owners' shared/co-owned/Team projects.
	ownedRows, err := listCrewProjectsForOwner(ctx, claims.UserID, claims.UserID, "")
	if err != nil {
		externalError(w, http.StatusInternalServerError, "list_failed", "Could not list owned projects.")
		return
	}

	targetProjectID = strings.TrimSpace(targetProjectID)
	projects := make([]projectManagerProjectChats, 0, len(ownedRows))
	totalChats := 0
	vars := map[string]string{"id": callerManifest.Product}

	for _, row := range ownedRows {
		projID := strings.TrimSpace(fmt.Sprint(row["id"]))
		projName := strings.TrimSpace(fmt.Sprint(row["name"]))
		if projID == "" {
			continue
		}
		if targetProjectID != "" && projID != targetProjectID {
			continue
		}
		if claims.AccessToken != nil {
			if !claims.AccessToken.Allows("crews:read") || !claims.AccessToken.AllowsCrew(workspaceTokenProjectID(projID)) {
				continue
			}
		}
		binding, bindErr := resolveCrewProjectBinding(ctx, claims.UserID, profile, projID, "")
		if bindErr != nil || !isStrictProjectOwner(binding, claims.UserID) {
			continue
		}

		// Reuse existing crewChats + chat-models endpoints, keeping strictly owner-owned
		// tabs and projecting metadata fields only.
		rawChats := api.crewChats(r, claims.UserID, projID, binding.Binding.WorkspacePath)
		modelByKey := map[string]AgentProfileChatModel{}
		if status, body := scheduleHandler(r, api.handleAgentProfileChatModels, http.MethodGet, "/api/agent-profiles/work/chat-models", vars, url.Values{"project_id": {projID}}, nil); status < 400 {
			var modelsResp struct {
				ChatModels []AgentProfileChatModel `json:"chat_models"`
			}
			if json.Unmarshal(body, &modelsResp) == nil {
				for _, m := range modelsResp.ChatModels {
					if key := strings.TrimSpace(m.ConversationKey); key != "" {
						modelByKey[key] = m
					}
				}
			}
		}

		chatMeta := make([]projectManagerChatMeta, 0, len(rawChats))
		for _, c := range rawChats {
			if sanitizeUserIDForPath(c.OwnerID) != sanitizeUserIDForPath(claims.UserID) {
				continue
			}
			activity := "idle"
			if c.SessionID != "" && api.isSessionBusy(c.SessionID) {
				activity = "running"
			}
			meta := projectManagerChatMeta{
				ChatID:         c.ChatID,
				Title:          c.Name,
				Purpose:        c.Purpose,
				IsDefaultAgent: c.IsDefaultAgent,
				Activity:       activity,
				UpdatedAt:      c.UpdatedAt,
			}
			if m, ok := modelByKey[c.key]; ok {
				meta.Engine = m.Engine
				meta.ModelID = m.ModelID
				meta.ReasoningEffort = m.ReasoningEffort
			}
			chatMeta = append(chatMeta, meta)
		}

		projects = append(projects, projectManagerProjectChats{
			ProjectID:   projID,
			ProjectName: projName,
			Chats:       chatMeta,
		})
		totalChats += len(chatMeta)
	}

	if targetProjectID != "" && len(projects) == 0 {
		log.Printf("[PROJECT_MANAGER] event=refused caller_project=%s reason=not_owner", callerProjectID)
		externalError(w, http.StatusForbidden, "not_owner", "Requested project is not owned by you (shared, co-owned, and Team projects are excluded).")
		return
	}

	sort.Slice(projects, func(i, j int) bool {
		return strings.ToLower(projects[i].ProjectName) < strings.ToLower(projects[j].ProjectName)
	})

	log.Printf("[PROJECT_MANAGER] event=list_chats caller_project=%s projects=%d chats=%d", callerProjectID, len(projects), totalChats)
	externalJSON(w, map[string]any{
		"caller_project": callerProjectID,
		"projects":       projects,
		"project_count":  len(projects),
		"chat_count":     totalChats,
	})
}
