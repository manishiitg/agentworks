package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"reflect"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"golang.org/x/oauth2"
)

const slackWatchKind = "slack_watch"

func portableSlackWatch(s productschedule.Schedule) bool {
	c := s.Condition
	if c == nil || c.Target.Kind != "agent" || c.Once {
		return false
	}
	w := c.EffectiveReplyWait()
	// Sent-message waits use SentID instead of SinceTS as their cursor.
	return w != nil && w.Source == conditiontrigger.ReplySourceSlack && w.Ongoing && w.SentID == "" && w.TargetID != "" && w.ConnectionID != "" && w.ChatKey != "" && w.SessionID != ""
}

func slackWatchSignature(s productschedule.Schedule) [32]byte {
	return sha256.Sum256([]byte(conditionView(s).Revision))
}

// Resolve each end independently. Vault connection IDs are local, and a Slack
// display name alone cannot distinguish either a person or a workspace.
func (api *StreamingAPI) slackWatchFingerprint(ctx context.Context, user, connection, ownerUID string) string {
	token, _, err := api.slackWaitToken(ctx, user, connection)
	if err != nil {
		return ""
	}
	who, err := slackTokenIdentity(ctx, &oauth2.Token{AccessToken: token})
	if err != nil || who.User == "" || who.Team == "" || (ownerUID != "" && ownerUID != who.User) {
		return ""
	}
	return conditiontrigger.Hash(who.Team + "\x00" + who.User)
}

// Only attest the caller's exact paused revision, not arbitrary Slack logins.
func (api *StreamingAPI) handleSlackWatchBinding(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := personalConnectionActor(ctx)
	if user == "" || !canManagePersonalConnection(r, user) || api.projectActions == nil {
		http.Error(w, "Slack account unavailable", http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	project, id := q.Get("project"), q.Get("id")
	job, err := api.projectActions.Job(ctx, user, projectScheduleJobID(crewProfileID, project, id))
	s := job.Effective()
	if err == nil && job.UserID == user && job.ProjectID == project && s.ID == id && !s.Enabled && portableSlackWatch(s) && conditionView(s).Revision == q.Get("revision") {
		if binding := api.slackWatchFingerprint(ctx, user, s.Condition.EffectiveReplyWait().ConnectionID, ""); binding != "" {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"binding": binding})
			return
		}
	}
	log.Printf("[SMART_WATCHER] event=binding_refused project=%s watcher=%s reason=unconfirmed_account_or_revision", project, id)
	http.Error(w, "Cannot confirm this Slack Watcher", http.StatusConflict)
}

func (api *StreamingAPI) slackCheckpoint(ctx context.Context, job productScheduleJob) (replyWaitState, bool) {
	var state replyWaitState
	if _, busy := api.projectActions.Running(job.UserID, job.ID()); busy {
		return state, false
	}
	ledger, err := api.projectActions.conditionService().engine.Read(ctx, conditionKey(job))
	if err != nil || ledger.Done || !ledger.CompletedAt.IsZero() || conditiontrigger.Pending(ledger) != 0 {
		return state, false
	}
	if len(ledger.State) > 0 && json.Unmarshal(ledger.State, &state) != nil {
		return state, false
	}
	state.Cursor = max(state.Cursor, job.Schedule.Condition.EffectiveReplyWait().SinceTS)
	_, busy := api.projectActions.Running(job.UserID, job.ID())
	return state, !busy && state.Cursor != ""
}

func (api *StreamingAPI) moveSlackWatch(ctx context.Context, user string, conn desktopConnection, dest, tab string, job productScheduleJob) (string, error) {
	s := job.Effective()
	state, ok := api.slackCheckpoint(ctx, job)
	if !ok {
		return "", errors.New("could not confirm the last checked message. This Watcher stays on this Mac")
	}
	binding := api.slackWatchFingerprint(ctx, user, s.Condition.EffectiveReplyWait().ConnectionID, state.OwnerUID)
	if binding == "" {
		return "", errors.New("check your Slack login. This Watcher stays on this Mac")
	}
	verify := func(staged apicontract.ConditionTrigger) bool {
		q := url.Values{"project": {dest}, "id": {staged.ID}, "revision": {staged.Revision}}
		var reply struct {
			Binding string `json:"binding"`
		}
		return crewTeamRemoteJSON(ctx, user, conn, http.MethodGet, "/api/integrations/slack/watch-binding?"+q.Encode(), nil, &reply) == nil && reply.Binding == binding
	}
	pause := func() bool {
		if !api.pauseNativeWatch(ctx, user, job.ProjectID, s) {
			return false
		}
		// A poll could have finished during staging. Never activate a stale cursor.
		after, ok := api.slackCheckpoint(ctx, job)
		return ok && after.Cursor == state.Cursor && after.OwnerUID == state.OwnerUID
	}
	return stageSlackWatch(s, dest, tab, state.Cursor, destinationWatchPost(ctx, user, conn, dest), verify, pause)
}

func stageSlackWatch(s productschedule.Schedule, dest, tab, cursor string, post func(map[string]any) (apicontract.ConditionTrigger, error), verify func(apicontract.ConditionTrigger) bool, pause func() bool) (string, error) {
	wait := *s.Condition.EffectiveReplyWait()
	requestID := "move-slack-" + conditiontrigger.Hash(wait.ChatKey+"\x00"+s.ID)
	wait.ChatKey, wait.SessionID, wait.ConnectionID, wait.Preview = "", "", "", ""
	wait.SinceTS = cursor
	staged, err := post(map[string]any{"action": "create", "request_id": requestID, "trigger": map[string]any{
		"name": s.Name, "enabled": false, "cron_expression": s.CronExpression, "timezone": s.Timezone, "reply_wait": wait,
		"target": map[string]any{"kind": "agent", "chat_id": tab, "message": s.Condition.Target.Message},
	}})
	matches := func(got apicontract.ConditionTrigger) bool {
		w := got.ReplyWait
		if got.ID == "" || got.Revision == "" || got.Enabled || got.Once ||
			got.Target.Kind != "agent" || got.Target.ChatID != tab || got.Target.Message != s.Condition.Target.Message ||
			got.Timezone != s.Timezone || got.CronExpression != s.CronExpression ||
			w == nil || w.ConnectionID == "" || w.SessionID == "" || w.ChatKey != dest+codeChatSideMarker+tab {
			return false
		}
		want := conditionReplyWaitContract(&wait)
		want.ChatKey, want.SessionID, want.ConnectionID, want.Label = w.ChatKey, w.SessionID, w.ConnectionID, w.Label
		return reflect.DeepEqual(want, w)
	}
	if err != nil || !matches(staged) || !verify(staged) {
		return "", errors.New("could not confirm a paused Watcher with the same Slack account, workspace, settings and chat. The Mac Watcher is unchanged")
	}
	if !s.Enabled {
		return staged.ID, nil
	}
	if !pause() {
		return "", errors.New("could not confirm the Mac pause and checkpoint. The destination Watcher stays paused; check both before resuming")
	}
	active, err := post(map[string]any{"action": "update", "id": staged.ID, "expected_revision": staged.Revision, "trigger": map[string]any{"enabled": true}})
	if err != nil || active.ID != staged.ID || !active.Enabled || active.Revision == "" || !reflect.DeepEqual(active.ReplyWait, staged.ReplyWait) || !reflect.DeepEqual(active.Target, staged.Target) {
		return "", errors.New("this Mac is paused. Check the destination Watcher before resuming either one")
	}
	return active.ID, nil
}
