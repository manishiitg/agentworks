package server

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"slices"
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
	if !crewMacTabID(tab) || strings.ContainsAny(tab, ":/\\") {
		return ProductConversationRecord{}, "invalid_tab"
	}
	key := project + codeChatSideMarker + tab
	chat, found, err := crewTabForKey(ctx, person, crewProfileID, key, crewProjectRootByID(project))
	if err != nil {
		return ProductConversationRecord{}, "registry_unavailable"
	}
	if hiddenFromTabStrip(key) || crewFunctionTabKey(key) || !found || chat.OwnerID != person || chat.Record.IsDefaultAgent || key == crewOwnerDefaultChatKey(project, person) {
		return ProductConversationRecord{}, "own_side_chat_required"
	}
	chat.Record.Title = firstNonEmptyTrimmed(chat.Identity.Name, chat.Record.Title, "Agent")
	return chat.Record, ""
}

type projectAgentReview struct {
	ReviewKey string   `json:"review_key"`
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
	people := projectAgentAudience(project)
	slices.Sort(people)
	for _, id := range people {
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
	slices.Sort(out.Apps)
	slices.Sort(out.Schedules)
	out.ReviewKey = projectAgentReviewKey(record, people, out)
	if r.Method == http.MethodPost {
		var in struct {
			ReviewKey string `json:"review_key"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in) != nil || in.ReviewKey != out.ReviewKey {
			refuse(409, "review_changed", "Review the current audience and setup before sharing.")
			return
		}
		if err := api.saveProjectAgent(ctx, project, person, record); err != nil {
			refuse(409, "promotion_unavailable", "Could not make this a project agent. Check Project agents and refresh.")
			return
		}
		log.Printf("[PROJECT_AGENT] event=promoted project=%q user=%q chat=%q people=%d", project, person, record.ConversationKey, len(people))
		publishCrewPanelChanged(project)
		externalJSON(w, map[string]bool{"shared": true})
		return
	}
	log.Printf("[PROJECT_AGENT] event=review project=%q user=%q chat=%q people=%d apps=%d schedules=%d", project, person, record.ConversationKey, len(out.People), len(out.Apps), len(out.Schedules))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}
