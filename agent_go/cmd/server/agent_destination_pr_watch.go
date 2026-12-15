package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

// Reporting watches follow one commit. A coding watch also needs its
// checkout, edits and review cursor; don't restart it from scratch.
func portablePRWatch(s productschedule.Schedule) bool {
	if s.Condition == nil || s.Condition.GitHubPR == nil || s.Condition.Target.Kind != "agent" {
		return false
	}
	p := s.Condition.GitHubPR
	return (p.Mode == "checks" || p.Mode == "deployment") && p.Login != "" && p.HeadSHA != "" && p.SessionID != ""
}

func (api *StreamingAPI) pauseNativeWatch(ctx context.Context, user, project string, s productschedule.Schedule) bool {
	result, err := api.projectActions.conditionService().manage(ctx, user, crewProfileID, project, map[string]any{
		"action": "update", "id": s.ID, "expected_revision": conditionView(s).Revision, "trigger": map[string]any{"enabled": false},
	})
	saved, ok := result.(apicontract.ConditionTrigger)
	return err == nil && ok && saved.ID == s.ID && !saved.Enabled
}

// Send only the public detector settings. The destination resolves its own
// authorized GitHub connection, checkout, current head and chat session.
func stagePRWatch(ctx context.Context, user string, conn desktopConnection, dest, tab string, s productschedule.Schedule, pause func() bool) (string, error) {
	p := s.Condition.GitHubPR
	post := destinationWatchPost(ctx, user, conn, dest)
	staged, err := post(map[string]any{"action": "create", "request_id": "move-" + conditiontrigger.Hash(s.ID+"\x00"+tab), "trigger": map[string]any{
		"name": s.Name, "enabled": false, "cron_expression": s.CronExpression, "timezone": s.Timezone,
		"github_pr": map[string]any{"repository": p.Repository, "number": p.Number, "mode": p.Mode, "review_bots": p.ReviewBots},
		"target":    map[string]any{"kind": "agent", "chat_id": tab},
	}})
	matches := func(w apicontract.ConditionTrigger) bool {
		q := w.GitHubPR
		return w.ID != "" && w.Revision != "" && q != nil && q.ChatKey == dest+codeChatSideMarker+tab && q.SessionID != "" && q.ConnectionID != "" &&
			strings.EqualFold(p.Login, q.Login) && p.HeadSHA == q.HeadSHA && p.Repository == q.Repository && p.Number == q.Number && p.Mode == string(q.Mode) && w.CronExpression == s.CronExpression && w.Timezone == s.Timezone
	}
	if err != nil || staged.Enabled || !matches(staged) {
		log.Printf("[AGENT_DESTINATION] event=watch_refused project=%s actor=%s watch=%s reason=destination_not_confirmed", dest, user, s.ID)
		return "", fmt.Errorf("could not confirm a paused Watcher with the same GitHub login, PR head, time and chat. Check online; the Mac Watcher is unchanged")
	}
	if !s.Enabled {
		return staged.ID, nil
	}
	if !pause() {
		return "", fmt.Errorf("could not confirm the original Watcher pause. The online Watcher is paused")
	}
	active, err := post(map[string]any{"action": "update", "id": staged.ID, "expected_revision": staged.Revision, "trigger": map[string]any{"enabled": true}})
	if err != nil || active.ID != staged.ID || !active.Enabled || !matches(active) {
		return "", fmt.Errorf("the Mac Watcher is paused. Check the online Watcher before resuming either one")
	}
	return active.ID, nil
}

func destinationWatchPost(ctx context.Context, user string, conn desktopConnection, dest string) func(map[string]any) (apicontract.ConditionTrigger, error) {
	return func(args map[string]any) (apicontract.ConditionTrigger, error) {
		args["project_id"] = dest
		args["profile_id"] = crewProfileID
		var reply apicontract.ConditionTrigger
		err := crewTeamRemoteJSON(ctx, user, conn, http.MethodPost, "/api/condition-triggers", args, &reply)
		return reply, err
	}
}
