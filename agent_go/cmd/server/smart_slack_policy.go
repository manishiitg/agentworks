package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// A match is a reason to wake the agent, not permission to reply. Apply the
// current card even for active threads. Mark skips in place so polling advances.
func (api *StreamingAPI) smartSlackPolicy(ctx context.Context, job productScheduleJob, w *conditiontrigger.ReplyWait, reader slackWaitReader, msgs []slackMsg) ([]slackMsg, error) {
	mode := w.EffectiveReplyMode()
	if strings.TrimSpace(w.FilterRule) == "" || (mode != conditiontrigger.ReplyModeSafe && mode != conditiontrigger.ReplyModeFull) {
		return msgs, nil
	}
	if !slices.ContainsFunc(msgs, func(m slackMsg) bool { return m.smartSkip == "" && !m.Bot() }) {
		return msgs, nil
	}
	a, err := smartWatcherAgent(ctx, job, w.ChatKey)
	if err != nil {
		return nil, errors.New("could not read the current Team reply rules")
	}
	blocked := applyWatchRules(a, msgs, func(uid string) string {
		u, e := reader.client.GetUserInfoContext(ctx, uid)
		if e != nil || u == nil {
			return ""
		}
		who, _ := resolvePlaceSender(ctx, "slack", uid, u.Profile.Email)
		return who
	})
	for reason, count := range blocked {
		log.Printf("[SMART_WATCHER] event=reply_policy project=%s watcher=%s session=%s outcome=skipped reason=%s count=%d", job.ProjectID, job.Schedule.ID, w.SessionID, reason, count)
	}
	return msgs, nil
}

func applyWatchRules(a crewTeamRegisteredAgent, msgs []slackMsg, resolve func(string) string) map[string]int {
	blocked := map[string]int{}
	senders := map[string]string{}
	for i := range msgs {
		m := &msgs[i]
		if m.smartSkip != "" || m.Bot() {
			continue
		}
		if a.Rule.QuestionsOnly && !crewTeamQuestionMatches(a.Examples, m.Text) {
			m.smartSkip = "team_questions_only"
		} else if len(a.Rule.WhenAsks) > 0 {
			who, ok := senders[m.UID]
			if !ok {
				who = resolve(m.UID)
				senders[m.UID] = who
			}
			if who == "" && !featureflags.On("online_agents_v1") {
				m.smartSkip = "sender_unresolved"
			} else if who == "" {
				// v1 §9: an unmatched sender gets the general rule instead of being skipped.
				logOnChange("watch_sender_unresolved:"+m.UID, "[SMART_WATCHER] event=sender_unresolved uid=%s outcome=general_rule", m.UID)
			}
		}
		if m.smartSkip != "" {
			blocked[m.smartSkip]++
			continue
		}
		m.smartGuidance = a.Rule.forAsker(senders[m.UID])
	}
	return blocked
}

// Match only the owner's exact conversation, never another agent with the same display name.
func smartWatcherAgent(ctx context.Context, job productScheduleJob, key string) (crewTeamRegisteredAgent, error) {
	var empty crewTeamRegisteredAgent
	project, user := job.ProjectID, job.UserID
	if key == "" || project == "" || user == "" {
		return empty, errors.New("missing watch target")
	}
	if !IsLocalMode() {
		t, err := readCrewTeamCtx(ctx, project)
		if os.IsNotExist(err) {
			return empty, nil
		}
		if err != nil {
			return empty, err
		}
		a, _ := t.registeredAgent(user, crewTeamRuleKey(ctx, t, user, key))
		return a, nil
	}
	binding, err := crewroot.ReadSync(project)
	if err != nil {
		return empty, err
	}
	var team string
	var conn desktopConnection
	if binding != nil && binding.Side == "local" {
		team = binding.PeerProjectID
		conn, err = desktopConnectionFor(user, binding.ConnectionID)
	} else {
		team, conn, err = machineProjectTeam(ctx, user, project, job.WorkspacePath)
	}
	if err != nil || team == "" {
		return empty, err
	}
	var view crewTeamTabReply
	if err = crewTeamRemoteJSON(ctx, user, conn, http.MethodGet, "/api/crew-teams/"+url.PathEscape(team)+"/tab", nil, &view); err != nil {
		return empty, err
	}
	tab := macSharedAgentTab(project, key)
	if tab == "" {
		return empty, errors.New("missing chat tab")
	}
	for _, row := range view.Agents {
		if !row.Mine || row.WatchKey != macSharedAgentChatKey(team, tab) {
			continue
		}
		r := crewTeamAgentRule{QuestionsOnly: row.QuestionsOnly, WhenOthersAsk: row.WhenOthersAsk, WhenAsks: map[string]string{}}
		for _, line := range row.WhenAsks {
			r.WhenAsks[line.UserID] = line.Line
		}
		return crewTeamRegisteredAgent{Rule: r, Examples: row.Examples}, nil
	}
	return empty, errors.New("no matching Team agent")
}
