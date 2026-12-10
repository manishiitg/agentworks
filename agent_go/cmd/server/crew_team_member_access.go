package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"slices"

	"github.com/gorilla/mux"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// PLAT-856: members manage their own participation, never the owner's Mac or settings.
func (api *StreamingAPI) handleCrewTeamMemberAction(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !crewTeamClaims(claims, project, true) {
		externalError(w, 403, "team_forbidden", "Open this Team with your own account.")
		return
	}
	if mux.Vars(r)["op"] == "online-agents" {
		handleCrewTeamOnlineAgents(w, r, project, claims.UserID)
		return
	}
	t, err := readCrewTeam(project)
	op := mux.Vars(r)["op"]
	serverBuilder := (op == "agent-rule" || op == "agent-visibility") && crewServerProjectBuilder(project, claims.UserID)
	if serverBuilder && err != nil {
		if owner := ownerOfCrewProjectID(project); owner != "" {
			t, err = readCrewTeamOrNew(project, owner)
		}
	}
	// Sharing an agent someone made in one of the Team's online projects is that person's, whether or not they are in
	// the Team (a co-owner of the project), and is never a change to the Team's Mac project (owner, 26 Nov).
	onlineAgent, sharingOnly := false, op == "agent-visibility"
	if err == nil && (op == "agent-rule" || op == "agent-visibility") {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var peek crewTeamAgentRuleChange
		_ = json.Unmarshal(raw, &peek)
		sharingOnly = sharingOnly || peek.sharingOnly()
		_, onlineAgent = crewTeamMemberProjectID(crewTeamRuleActor(t, claims.UserID, peek.Key))
	}
	if err != nil || (!t.member(claims.UserID) && !onlineAgent && !serverBuilder) || ownerOfCrewProjectID(project) != t.OwnerID || !crewTeamAccountActive(t.OwnerID) {
		externalError(w, 403, "team_member_required", "Join this project's Team first.")
		return
	}
	// The owner may change how their agents are shared from their phone (owner, 10 Dec, #6909); an agent's purpose and
	// limits, and leaving, stay on the Mac.
	if !onlineAgent && !serverBuilder && !sharingOnly && refuseCrewOwnerOnline(w, r, project, claims.UserID) {
		return
	}
	if sharingOnly && crewOwnerOnlineOfMacCrew(r, project, claims.UserID) {
		log.Printf("[CREW_TEAM] project=%s actor=%s event=share_from_online op=%s", project, logUsernameForUserID(claims.UserID), op)
	}
	// The caller's own agent's "When others ask" rule (crew_when_others_ask.go).
	if mux.Vars(r)["op"] == "agent-rule" {
		handleCrewTeamAgentRule(w, r, project, claims.UserID)
		return
	}
	// In team / Only me for one of the caller's own agents, the owner's included, for every Crew kind (crew_team_in_team.go).
	if mux.Vars(r)["op"] == "agent-visibility" {
		var in struct {
			Key    string `json:"agent_key"`
			InTeam *bool  `json:"in_team"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in) != nil || in.InTeam == nil {
			externalError(w, 400, "invalid_agent", "Choose your agent and whether it is shared.")
			return
		}
		var setup crewTeamNeedsSetupError
		if err = setCrewTeamAgentChoice(r.Context(), project, crewTeamRuleActor(t, claims.UserID, in.Key), in.Key, *in.InTeam); errors.Is(err, errCrewTeamAgentNotYours) {
			externalError(w, 403, "agent_not_yours", "Choose one of your own agents in this Team.")
			return
		} else if errors.As(err, &setup) {
			externalError(w, 409, "needs_setup", setup.Error())
			return
		} else if err != nil {
			externalError(w, 409, "agent_update_failed", "It was not saved. Try again.")
			return
		}
		externalJSON(w, map[string]any{"in_team": *in.InTeam})
		return
	}
	if t.OwnerID == claims.UserID {
		externalError(w, 403, "team_owner_stays", "The project's owner stays in its Team. Turn the Team off instead.")
		return
	}
	dir, err := crewTeamDir(project)
	if err != nil {
		externalError(w, 409, "team_save_failed", err.Error())
		return
	}
	unlock, err := wf.LockWorkspace(r.Context(), dir)
	if err != nil {
		externalError(w, 409, "team_save_failed", err.Error())
		return
	}
	defer unlock()
	t, err = readCrewTeam(project)
	if err != nil || t.OwnerID == claims.UserID || !t.member(claims.UserID) {
		externalError(w, 403, "team_member_required", "You are not a member of this Team now.")
		return
	}
	previous := t
	previous.People = slices.Clone(t.People)
	t.People = slices.DeleteFunc(t.People, func(p crewTeamPerson) bool { return p.UserID == claims.UserID })
	t.Revision++
	if err = writeCrewTeam(t); err != nil {
		externalError(w, 409, "team_save_failed", err.Error())
		return
	}
	api.stopRemovedCrewTeamSessions(previous, t)
	log.Printf("[CREW_TEAM] project=%s actor=%s event=left revision=%d", project, logUsernameForUserID(claims.UserID), t.Revision)
	go api.removeStaleCrewTeamServerCopies(context.WithoutCancel(r.Context()))
	externalJSON(w, map[string]bool{"left": true})
}
