package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
)

// Sharing all of one's agents in an online project at once, and how one's new agents there start (owner, 26 Nov):
// "can we easy toggle to like make all of them whole team" and "there should be a default settings for new agents".
// Both are the maker's own, per online project and Team, and never touch anyone else's agents. A new agent still
// starts as Only me unless its maker chose Whole Team here.

var errCrewTeamOnlineAgentsChoice = errors.New("choose only_me or whole_team")

func crewTeamOnlineAgentsChoice(value string) bool {
	return value == "" || value == "only_me" || value == crewTeamAudienceWholeTeam
}

// setCrewTeamOnlineAgentsSharing saves the maker's default for new agents (newAgents) and/or shares every agent they
// made in the online project with the whole Team or nobody (allNow); "" leaves that part as it is. It returns how many
// agents changed. Both are saved where the project's agents are decided: the default on the project's own record (the
// Team row of a new agent reads it there too), each agent on the project's record when it has the chat, else on the
// Team row (#6102).
func setCrewTeamOnlineAgentsSharing(ctx context.Context, team, project, maker, newAgents, allNow string) (int, error) {
	if !crewTeamOnlineAgentsChoice(newAgents) || !crewTeamOnlineAgentsChoice(allNow) || newAgents == "" && allNow == "" {
		return 0, errCrewTeamOnlineAgentsChoice
	}
	t, err := readCrewTeamRecord(team)
	if err != nil || ownerOfCrewProjectID(team) != t.OwnerID || !crewTeamProjectMakerAllowed(t, project, maker) || !crewTeamAccountActive(maker) {
		log.Printf("[CREW_TEAM] project=%s event=online_agents_sharing online_project=%s user=%s outcome=refused reason=%q", team, project, logUsernameForUserID(maker), "not a maker in this online project and Team")
		return 0, errCrewTeamAgentNotYours
	}
	owner := crewTeamProjectMakerID(project, maker)
	// New agents start in the Team (owner, 1 Dec); only an Only me choice is saved.
	if newAgents != "" {
		value := ""
		if newAgents == crewShareOnlyMe {
			value = crewShareOnlyMe
		}
		if err = setCrewTeamProjectAgentDefault(project, maker, value); err != nil {
			return 0, err
		}
	}
	changed := 0
	if allNow != "" {
		share := allNow == crewTeamAudienceWholeTeam
		for _, row := range t.Agents {
			if row.OwnerID != owner || row.ChatKey == "" {
				continue
			}
			target, person, key := team, owner, row.ID
			current := row
			if canon, saved := crewTeamProjectRecordAgent(project, maker, row.ChatKey); saved {
				target, person, key, current = project, maker, canon.ID, canon
			}
			if current.InTeam == share && (!share || current.Rule.Audience == "") {
				continue
			}
			if share && !current.InTeam && crewTeamAgentSetupMissing(current.Purpose, current.Rule.WhenOthersAsk) != "" {
				continue // sharing needs a purpose and limits, set up in the agent's own chat (#4715)
			}
			if err := updateCrewTeamRegisteredAgent(target, person, key, func(a *crewTeamRegisteredAgent) {
				a.InTeam = share
				if share {
					a.Rule.Audience, a.Rule.People = "", nil
				}
			}); err != nil {
				log.Printf("[CREW_TEAM] project=%s event=online_agent_share_skipped online_project=%s agent=%s saved_on=%s reason=%q", team, project, row.ID, target, err.Error())
				continue
			}
			changed++
			noteCrewTeamAgentChanged(target, person, key)
		}
	}
	publishCrewPanelChanged(team)
	crewServerNotifyLinkedTeams(project)
	crewMacTeamTabsCache.Delete(team + "\x00" + owner)
	crewMacTeamTabsCache.Delete(team + "\x00" + maker)
	log.Printf("[CREW_TEAM] project=%s event=online_agents_sharing online_project=%s user=%s new_agents=%q all_now=%q changed=%d saved_on=project_record", team, project, logUsernameForUserID(maker), newAgents, allNow, changed)
	return changed, nil
}

// handleCrewTeamOnlineAgents is POST /crew-teams/{project}/online-agents {project_id, new_agents?, all_now?}.
func handleCrewTeamOnlineAgents(w http.ResponseWriter, r *http.Request, team, user string) {
	var in struct {
		ProjectID string `json:"project_id"`
		NewAgents string `json:"new_agents"`
		AllNow    string `json:"all_now"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in) != nil || in.ProjectID == "" {
		externalError(w, 400, "invalid_choice", "Choose the online project and Only me or Whole Team.")
		return
	}
	n, err := setCrewTeamOnlineAgentsSharing(r.Context(), team, in.ProjectID, user, in.NewAgents, in.AllNow)
	switch {
	case errors.Is(err, errCrewTeamOnlineAgentsChoice):
		externalError(w, 400, "invalid_choice", "Choose Only me or Whole Team.")
	case errors.Is(err, errCrewTeamAgentNotYours):
		externalError(w, 403, "not_in_project", "Only people who work in that online project share the agents they made there.")
	case err != nil:
		externalError(w, 409, "agent_update_failed", "It was not saved. Try again.")
	default:
		externalJSON(w, map[string]any{"changed": n})
	}
}
