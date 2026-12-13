package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/gorilla/mux"
)

// A project agent reaches the project's seats, not just its linked Teams.
// Never use the broader audience for a personal agent's Pair or sharing rule.
func projectAgentAudience(project string) []string {
	if !crewLivesOnServer(project) {
		return nil
	}
	ids := crewCoOwnerIDs(crewProjectRootByID(project))
	if owner := ownerOfCrewProjectID(project); crewTeamAccountActive(owner) {
		ids = append(ids, owner)
	}
	return ids
}

// A co-owner may be able to see a colleague's entire chat. That does not
// authorize promoting it. Resolve the actual tab owner, not a supplied maker.
func ownProjectAgentSource(ctx context.Context, project, person, tab string) (ProductConversationRecord, string) {
	if !crewServerProjectBuilder(project, person) {
		return ProductConversationRecord{}, "builder_required"
	}
	if tab == "" || strings.ContainsAny(tab, ":/\\") {
		return ProductConversationRecord{}, "invalid_tab"
	}
	key := project + codeChatSideMarker + tab
	chat, found, err := crewTabForKey(ctx, person, crewProfileID, key, crewProjectRootByID(project))
	if err != nil {
		return ProductConversationRecord{}, "registry_unavailable"
	}
	if !found || chat.OwnerID != person || chat.Record.IsDefaultAgent || key == crewOwnerDefaultChatKey(project, person) {
		return ProductConversationRecord{}, "own_side_chat_required"
	}
	return chat.Record, ""
}

type projectAgentReview struct {
	Title     string   `json:"title"`
	People    []string `json:"people"`
	Apps      []string `json:"project_apps"`
	Schedules []string `json:"schedules"`
}

// Review never registers a new agent, changes a share or resaves a timer.
// Only project app labels are needed; the combined inventory includes personal accounts.
func (api *StreamingAPI) handleProjectAgentReview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := GetUserFromContext(ctx)
	project := mux.Vars(r)["project"]
	person := ""
	refuse := func(code int, reason, message string) {
		log.Printf("[PROJECT_AGENT] event=review project=%q user=%q reason=%s", project, person, reason)
		externalError(w, code, reason, message)
	}
	if !crewTeamClaims(claims, project, true) {
		refuse(403, "project_access_required", "Open this project with your own account.")
		return
	}
	person = claims.UserID
	record, reason := ownProjectAgentSource(ctx, project, person, r.URL.Query().Get("tab"))
	if reason == "registry_unavailable" {
		refuse(503, reason, "Could not check this chat. Try again.")
		return
	}
	if reason != "" {
		refuse(403, reason, "Choose your own agent in an online project you own or co-own.")
		return
	}
	out := projectAgentReview{Title: record.Title, People: []string{}, Apps: []string{}, Schedules: []string{}}
	for _, id := range projectAgentAudience(project) {
		out.People = append(out.People, crewPersonShortName(id))
	}
	if vaultConfigured() {
		vault, err := api.readCrewVault(ctx, project)
		if err != nil {
			refuse(503, "vault_unavailable", "Could not check project connections. Try again.")
			return
		}
		for _, app := range vault.Apps {
			out.Apps = append(out.Apps, firstNonEmptyTrimmed(app.Label, app.Provider))
		}
	}
	jobs, err := api.projectActions.JobsForUserProject(ctx, person, project)
	if err != nil || api.projectActions == nil {
		refuse(503, "schedules_unavailable", "Could not check schedules. Try again.")
		return
	}
	for _, job := range jobs {
		if job.UserID == person && scheduleChatKey(job) == record.ConversationKey {
			out.Schedules = append(out.Schedules, job.Schedule.Name)
		}
	}
	log.Printf("[PROJECT_AGENT] event=review project=%q user=%q chat=%q people=%d apps=%d schedules=%d", project, person, record.ConversationKey, len(out.People), len(out.Apps), len(out.Schedules))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}
