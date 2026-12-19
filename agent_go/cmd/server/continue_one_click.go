package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// One-click Run online (Online Agents v1, #9057; owner 18 Dec 19:25). The person's click is the whole decision: the
// destination follows the chat's own status and the move starts at once. Problems that block it are said once.

type runOnlineOneClickKey struct{}

func runOnlineOneClick(ctx context.Context) bool {
	_, on := ctx.Value(runOnlineOneClickKey{}).(continuePlace)
	return on
}

const chooseServerProblem = "Choose the server for your private chat."

// privatePlace is the person's private online space. A project with no Team link can reach several companies'
// servers: the one that already holds this project's space is used, and list order never decides which company gets
// a private chat. choose=true: the person says which server, once.
func privatePlace(rows []continuePlace) (place continuePlace, choose bool) {
	var all, used []continuePlace
	for _, row := range rows {
		if row.Space != onlineSpaceMine {
			continue
		}
		all = append(all, row)
		if row.Problem == "" && row.Project != "" {
			used = append(used, row)
		}
	}
	switch {
	case len(all) == 1:
		return all[0], false
	case len(used) == 1:
		return used[0], false
	}
	return continuePlace{}, len(all) > 1
}

// continueTeamAgent is the part of a Team tab row that says whether a chat is shared with the Team.
type continueTeamAgent struct {
	Tab      string `json:"tab"`
	Mine     bool   `json:"mine"`
	InTeam   bool   `json:"in_team"`
	Audience string `json:"audience"`
	Shared   bool   `json:"shared"`
}

// chatIsTeam: this person's chat on tab is shared with the Team (paired with the Team or chosen people, or the Team
// can ask it). A private chat, or one this person doesn't own, is not.
func (view continueTeamView) chatIsTeam(tab string) bool {
	for _, a := range view.Agents {
		if a.Mine && a.Tab == tab {
			return a.InTeam || a.Shared || (a.Audience != "" && a.Audience != crewTeamAudienceOnlyMe)
		}
	}
	return false
}

const multipleTeamProjectsProblem = "Ask the owner to keep one Team online project."

// oneClickPlace picks where a chat goes: the Team's online project for a Team chat when the Team can take it, else
// the person's private online space. Two Team online projects is the one case that stops with a problem.
func oneClickPlace(rows []continuePlace, teamChat bool) (continuePlace, string, string) {
	if teamChat {
		for _, row := range rows {
			if row.Space != onlineSpaceTeam {
				continue
			}
			if row.Problem == "" {
				return row, "team_chat", ""
			}
			if row.Problem == multipleTeamProjectsProblem {
				return continuePlace{}, "", row.Problem
			}
		}
	}
	reason := "private_chat"
	if teamChat {
		reason = "no_team"
	}
	row, choose := privatePlace(rows)
	if choose {
		return continuePlace{}, "", chooseServerProblem
	}
	if row.Space == onlineSpaceMine && row.Problem == "" {
		return row, reason, ""
	}
	problem := row.Problem
	for _, other := range rows {
		problem = firstNonEmptyTrimmed(problem, other.Problem)
	}
	return continuePlace{}, "", firstNonEmptyTrimmed(problem, "No online project is available for this chat. Check this project's server connection.")
}

// chosenPlace is the server the person picked when several could take this chat, checked against the current rows.
func chosenPlace(rows []continuePlace, chosen continuePlace) (continuePlace, string, string) {
	for _, row := range rows {
		if row.Space == onlineSpaceMine && row.matches(chosen) {
			return row, "person_choice", ""
		}
	}
	return continuePlace{}, "", "That destination is no longer available. Choose again."
}

// handleRunOnlineOneClick is POST /api/crew-teams/{project}/continue-online/run {key, place?}: the person's own Mac chat moves
// online now. The plan card above the message box shows the move.
func (api *StreamingAPI) handleRunOnlineOneClick(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !featureflags.On("online_agents_v1") {
		featureFlagRefused("online_agents_v1", "run_online_one_click")
		externalError(w, 404, "feature_off", "Choose where to run it.")
		return
	}
	if !IsLocalMode() || claims == nil || !crewTeamClaims(claims, project, true) || ownerOfCrewProjectID(project) != claims.UserID || claims.Provider == "bot_route" {
		logOnlineAgent("placed", "project", project, "outcome", "refused", "reason", "not_local_owner")
		externalError(w, 403, "owner_only", "Run online from your own Mac project.")
		return
	}
	var in struct {
		Key   string        `json:"key"`
		Place continuePlace `json:"place"` // only when the person had to choose between several servers
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil || strings.TrimSpace(in.Key) == "" {
		externalError(w, 400, "invalid_arguments", "Open the chat you want to run online and try again.")
		return
	}
	record, _, err := destinationSource(r.Context(), claims.UserID, project, in.Key)
	if err != nil || record.SessionID == "" {
		logOnlineAgent("placed", "project", project, "agent", in.Key, "outcome", "refused", "reason", "no_source")
		externalError(w, 409, "no_source", "Send a message in this chat first.")
		return
	}
	ctx := context.WithValue(r.Context(), runOnlineOneClickKey{}, in.Place)
	const note = "Continued from the Mac with one click. The whole conversation is above: carry on from the last message."
	if _, err := api.continueOnlinePropose(ctx, claims.UserID, record.SessionID, project, record.ConversationKey, "", note, nil, nil, nil, nil, false); err != nil {
		logOnlineAgent("placed", "project", project, "agent", record.ConversationKey, "outcome", "refused", "reason", "plan_problem")
		externalError(w, 409, "cannot_move", err.Error())
		return
	}
	key := continueOnlineCardKey(claims.UserID, record.SessionID)
	continueOnlineCards.Lock()
	plan := continueOnlineCards.plans[key]
	start := plan != nil && plan.Status == "proposed"
	jobs := 0
	if start {
		jobs = plan.moveRunningJobs()
		plan.Status, plan.Steps, plan.Done = "moving", nil, nil
	}
	space, online, reason := "", "", ""
	if plan != nil {
		space, online, reason = plan.Space, plan.ProjectID, plan.oneClickReason
	}
	continueOnlineCards.Unlock()
	if start {
		go api.continueOnlineMove(claims.UserID, key)
	}
	kind := "private"
	if space == onlineSpaceTeam {
		kind = "team"
	}
	logOnlineAgent("placed", "project", project, "agent", record.ConversationKey, "space", firstNonEmptyTrimmed(online, "new"), "kind", kind, "reason", reason, "schedules", jobs, "outcome", "started")
	log.Printf("[CONTINUE_ONLINE] event=move_started project=%s online_project=%s auto=one_click", project, online)
	externalJSON(w, map[string]any{"status": "moving", "session": record.SessionID})
}
