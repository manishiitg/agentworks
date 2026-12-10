package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// The owner's phone sees and changes the Slack watches of the project's chats on their Mac (#6909): the watches live on
// the Mac, so the website's list and its Stop, duration and Reply by itself are passed on to it. Everything else about
// Watchers still changes only on the Mac.

// crewMacSlackWatches is the owner's Slack watches on their Mac, each under the chat's session on this website; false
// when the project does not live on the caller's own connected Mac or that Mac cannot answer.
func (api *StreamingAPI) crewMacSlackWatches(r *http.Request, project string) ([]apicontract.ConditionTrigger, bool) {
	if !api.crewMacSlackWatchesReachable(r, project) {
		return nil, false
	}
	result := api.callCrewMac(r, project, crewChatCall{Operation: "slack_watches"})
	var out struct {
		Triggers []apicontract.ConditionTrigger `json:"triggers"`
	}
	if result.Status != http.StatusOK || json.Unmarshal(result.Body, &out) != nil {
		logOnChange("crew_mac_slack|list|"+project, "[SLACK_WAIT] event=mac_list_unavailable project=%s status=%d reason=%q", project, result.Status, crewChatRelayReason(result))
		return nil, false
	}
	triggers := []apicontract.ConditionTrigger{}
	for _, trigger := range out.Triggers {
		// The Mac names the chat by its conversation; the website's session is built from it.
		if trigger.ReplyWait == nil || strings.TrimSpace(trigger.ReplyWait.SessionID) == "" {
			continue
		}
		trigger.ReplyWait.SessionID = crewChatSessionID(project, trigger.ReplyWait.SessionID)
		triggers = append(triggers, trigger)
	}
	logOnChange("crew_mac_slack|list|"+project, "[SLACK_WAIT] event=mac_list project=%s watches=%d", project, len(triggers))
	return triggers, true
}

// routeCrewMacSlackWatchUpdate passes a change of one Slack watch on to the owner's Mac; false when the Mac does not
// have this watch, so the server's own answer stands.
func (api *StreamingAPI) routeCrewMacSlackWatchUpdate(w http.ResponseWriter, r *http.Request, project string, args map[string]interface{}) bool {
	if !api.crewMacSlackWatchesReachable(r, project) {
		return false
	}
	raw, _ := json.Marshal(args)
	result := api.callCrewMac(r, project, crewChatCall{Operation: "slack_watch_update", Args: raw})
	log.Printf("[SLACK_WAIT] event=mac_update project=%s watch=%v status=%d reason=%q", project, args["id"], result.Status, crewChatRelayReason(result))
	switch {
	case result.Status == http.StatusNotFound:
		return false
	case result.Status == http.StatusOK:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(result.Body)
	default:
		message := crewChatResultError(result)
		if message == "" || strings.Contains(strings.ToLower(message), "unknown") {
			message = "Update AgentWorks on your Mac to change this from your phone."
		}
		http.Error(w, message, result.Status)
	}
	return true
}

func (api *StreamingAPI) crewMacSlackWatchesReachable(r *http.Request, project string) bool {
	if api == nil {
		return false
	}
	target, ok := api.crewMacSelfRelay(r, project)
	return ok && target.ownerRelay && crewMacSocketFor(target.ownerID, strings.TrimSpace(project), target.pairID) != nil
}

// desktopCrewSlackWatches runs on the Mac: the Slack watches of the owner's own tabs, each naming its chat by its
// conversation, without scripts or secret names.
func (api *StreamingAPI) desktopCrewSlackWatches(ctx context.Context, claims *UserClaims, profile agentprofiles.Profile, project string, call crewChatCall) crewChatResult {
	watches, status, message := api.desktopCrewOwnSlackWatches(ctx, claims, profile, project)
	if status != 0 {
		return crewChatFail(call, status, message)
	}
	body, _ := json.Marshal(map[string]any{"triggers": watches})
	return crewChatResult{ID: call.ID, Status: http.StatusOK, Body: body}
}

// desktopCrewSlackWatchUpdate runs on the Mac: stop one of those watches, resume it, or change how long it lasts and
// whether the agent answers by itself.
func (api *StreamingAPI) desktopCrewSlackWatchUpdate(ctx context.Context, claims *UserClaims, profile agentprofiles.Profile, project string, call crewChatCall) crewChatResult {
	var in struct {
		ID       string `json:"id"`
		Revision string `json:"expected_revision"`
		Trigger  struct {
			Enabled   *bool `json:"enabled"`
			ReplyWait *struct {
				Ongoing          bool   `json:"ongoing"`
				ExpiresAt        int64  `json:"expires_at"`
				AutoReply        bool   `json:"auto_reply"`
				ReplyMode        string `json:"reply_mode,omitempty"`
				SkipBots         bool   `json:"skip_bots,omitempty"`
				SkipSelf         bool   `json:"skip_self,omitempty"`
				MentionsOnly     bool   `json:"mentions_only,omitempty"`
				ReactionsAllowed *bool  `json:"reactions_allowed,omitempty"`
				CustomRule       string `json:"custom_rule,omitempty"`
			} `json:"reply_wait"`
		} `json:"trigger"`
	}
	if json.Unmarshal(call.Args, &in) != nil || in.ID == "" {
		return crewChatFail(call, http.StatusBadRequest, "Choose a Slack watch.")
	}
	watches, status, message := api.desktopCrewOwnSlackWatches(ctx, claims, profile, project)
	if status != 0 {
		return crewChatFail(call, status, message)
	}
	var watch *apicontract.ReplyWaitConfig
	for _, item := range watches {
		if item.ID == in.ID {
			watch = item.ReplyWait
		}
	}
	if watch == nil {
		return crewChatFail(call, http.StatusNotFound, "This Slack watch is no longer there.")
	}
	change := map[string]interface{}{}
	if in.Trigger.Enabled != nil {
		change["enabled"] = *in.Trigger.Enabled
	}
	if next := in.Trigger.ReplyWait; next != nil {
		stored, err := api.desktopCrewReplyWait(ctx, claims.UserID, project, in.ID)
		if err != nil {
			return crewChatFail(call, http.StatusConflict, "This Slack watch could not be changed. Try again.")
		}
		stored["ongoing"], stored["expires_at"], stored["auto_reply"] = next.Ongoing, next.ExpiresAt, next.AutoReply
		stored["reply_mode"] = next.ReplyMode
		stored["skip_bots"] = next.SkipBots
		stored["skip_self"] = next.SkipSelf
		stored["mentions_only"] = next.MentionsOnly
		if next.ReactionsAllowed != nil {
			stored["reactions_allowed"] = *next.ReactionsAllowed
		} else {
			delete(stored, "reactions_allowed")
		}
		stored["custom_rule"] = next.CustomRule
		change["reply_wait"] = stored
	}
	saved, err := api.projectActions.conditionService().manage(internalBotRequestContext(ctx, claims.UserID), claims.UserID, crewProfileID, project,
		map[string]interface{}{"action": "update", "id": in.ID, "expected_revision": in.Revision, "trigger": change})
	if err != nil {
		return crewChatFail(call, http.StatusBadRequest, err.Error())
	}
	body, _ := json.Marshal(saved)
	return crewChatResult{ID: call.ID, Status: http.StatusOK, Body: body}
}

// desktopCrewReplyWait is a watch's saved Slack settings with the Mac's own session, which an update sends back whole.
func (api *StreamingAPI) desktopCrewReplyWait(ctx context.Context, user, project, id string) (map[string]interface{}, error) {
	triggers, err := api.desktopCrewTriggers(ctx, user, project)
	if err != nil {
		return nil, err
	}
	out := map[string]interface{}{}
	for _, item := range triggers {
		if item.ID == id {
			raw, _ := json.Marshal(item.ReplyWait)
			err = json.Unmarshal(raw, &out)
		}
	}
	return out, err
}

func (api *StreamingAPI) desktopCrewTriggers(ctx context.Context, user, project string) ([]apicontract.ConditionTrigger, error) {
	listed, err := api.projectActions.conditionService().manage(internalBotRequestContext(ctx, user), user, crewProfileID, project,
		map[string]interface{}{"action": "list", "include_completed": true})
	if err != nil {
		return nil, err
	}
	result, _ := listed.(apicontract.ConditionTriggerListResponse)
	return result.Triggers, nil
}

func (api *StreamingAPI) desktopCrewOwnSlackWatches(ctx context.Context, claims *UserClaims, profile agentprofiles.Profile, project string) ([]apicontract.ConditionTrigger, int, string) {
	tabs, status := desktopCrewOwnTabs(ctx, claims, profile, project)
	if status != 0 {
		return nil, status, "Your chats are unavailable on your Mac."
	}
	conversations := map[string]string{}
	for _, tab := range tabs {
		conversations[tab.Record.SessionID] = tab.Record.ConversationID
	}
	triggers, err := api.desktopCrewTriggers(ctx, claims.UserID, project)
	if err != nil {
		return nil, http.StatusServiceUnavailable, "Slack watches are unavailable on your Mac."
	}
	watches := []apicontract.ConditionTrigger{}
	for _, trigger := range triggers {
		if trigger.ReplyWait == nil || trigger.ReplyWait.Source != apicontract.ReplyWaitSourceSlack {
			continue
		}
		conversation := conversations[trigger.ReplyWait.SessionID]
		if trigger.ReplyWait.SessionID == "" || conversation == "" {
			continue
		}
		wait := *trigger.ReplyWait
		wait.SessionID = conversation
		trigger.ReplyWait = &wait
		trigger.Script, trigger.Secrets = "", nil
		watches = append(watches, trigger)
	}
	return watches, 0, ""
}

func crewChatFail(call crewChatCall, status int, message string) crewChatResult {
	body, _ := json.Marshal(map[string]string{"error": message})
	return crewChatResult{ID: call.ID, Status: status, Body: body}
}
