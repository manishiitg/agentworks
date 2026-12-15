package server

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// Autopilot tasks follow the ask that hands them out (owner, 15 Dec: "agents work on tasks on their own").
// The server already wakes, reminds and reports a stalled ask; a task tied to its ask gets all of that, and the
// ask's state keeps the task current without the lead remembering to update it:
//   - an ask that names its task (task_id, or "Task t12" in the text) is linked to it when it is sent;
//   - the worker saying done moves the task on to the check step (Review), or to the last step when there is none;
//   - a stalled ask marks the task stuck, so the lead reassigns it on its next look;
//   - any reply on the ask counts as an update, so a task being worked on never looks quiet.
//
// Behind autopilot_linked_asks.
const autopilotLinkedAsksFlag = "autopilot_linked_asks"

var autopilotTaskMention = regexp.MustCompile(`(?i)\btask\s+#?(t\d{1,6})\b`)

func autopilotLinkedAsksOn() bool { return featureflags.On(autopilotLinkedAsksFlag) }

// autopilotAskTaskID is the task an ask names: its task_id, else the first "Task t12" in the message.
func autopilotAskTaskID(args map[string]interface{}) string {
	if id := strings.ToLower(strings.TrimSpace(stringToolArg(args, "task_id"))); id != "" {
		return id
	}
	if m := autopilotTaskMention.FindStringSubmatch(stringToolArg(args, "message")); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

// linkAskToAutopilotTask runs after an ask was sent. It never fails the send; the receipt says what happened.
func (api *StreamingAPI) linkAskToAutopilotTask(ctx context.Context, userID string, args map[string]interface{}, receipt map[string]interface{}) {
	if api == nil || api.projectActions == nil || receipt == nil || stringToolArg(args, "inbox_id") != "" {
		return
	}
	taskID := autopilotAskTaskID(args)
	if taskID == "" {
		return
	}
	if !autopilotLinkedAsksOn() {
		featureFlagRefused(autopilotLinkedAsksFlag, "ask_link")
		return
	}
	inbox, _ := receipt["inbox_id"].(string)
	message, _ := receipt["message_id"].(string)
	refuse := func(reason string) {
		log.Printf("[AUTOPILOT] event=ask_link task=%s inbox=%s message=%s linked=false reason=%s", taskID, inbox, message, reason)
	}
	if inbox == "" || message == "" {
		refuse("no_receipt")
		return
	}
	conv, m, ok := conditionFeedTaskIndex(ctx, userID).find(conditionFeedTask{Inbox: inbox, Message: message})
	if !ok || m.MessageType != "request" {
		refuse("not_a_request")
		return
	}
	project := crewResourceProjectID(conv.Endpoints[m.From].ChatKey)
	if project == "" {
		refuse("no_project")
		return
	}
	by := firstNonEmptyTrimmed(autopilotAgentName(conv.Endpoints[m.From].Label), "The lead")
	_, err := api.projectActions.conditionService().projectTasksAction(context.WithoutCancel(ctx), userID, crewProfileID, project, "task_update",
		map[string]interface{}{"task_id": taskID, "task": map[string]interface{}{"inbox_id": inbox, "message_id": message}, "by": by})
	if err != nil {
		refuse("task_update_failed")
		receipt["task_link"] = fmt.Sprintf("Not linked to Task %s: %s", taskID, err.Error())
		return
	}
	log.Printf("[AUTOPILOT] event=ask_link project=%s task=%s inbox=%s message=%s to=%q linked=true", project, taskID, inbox, message, conv.Endpoints[1-m.From].Label)
	receipt["task_link"] = fmt.Sprintf("Linked to Task %s: its status now follows this ask (done moves it on, a stall marks it stuck).", taskID)
}

// autopilotAgentName drops a raw chat id ("chat-3f9a…"), which is not a name anyone recognises.
func autopilotAgentName(label string) string {
	label = strings.TrimSpace(label)
	if strings.HasPrefix(label, "chat-") && !strings.Contains(label, " ") {
		return ""
	}
	return label
}

// settleProjectTaskAsks applies each linked ask's state to its task. It changes only on a new state or a newer
// reply, so a person or the lead moving a task back is not undone. Reports whether anything changed.
func settleProjectTaskAsks(list *projectTaskList, tasks *conditionFeedTasks, now time.Time) (changed []string) {
	if !autopilotLinkedAsksOn() {
		return nil
	}
	steps := list.steps()
	for i := range list.Tasks {
		t := &list.Tasks[i]
		if len(t.Tasks) == 0 || t.Held || list.done(*t) {
			continue
		}
		allDone, found, newlyDone, newlyStalled := true, 0, "", ""
		for j := range t.Tasks {
			link := &t.Tasks[j]
			conv, m, ok := tasks.find(link.conditionFeedTask)
			if !ok {
				continue
			}
			found++
			state, _ := agentTaskState(conv, m, now)
			if reply, ok := agentTaskLatestReply(conv, m); ok && reply.SentAt.Unix() > t.Updated {
				t.Updated = reply.SentAt.Unix()
				if t.Chase == "nudged" && reply.SentAt.Unix() > t.ChaseAt {
					t.Chase, t.ChaseAt = "", 0
				}
				changed = append(changed, t.ID+":reply")
			}
			if state != "done" {
				allDone = false
			}
			if state == link.Seen || state == "" {
				continue
			}
			who := firstNonEmptyTrimmed(autopilotAgentName(link.Agent), autopilotAgentName(t.Assignee), "The agent")
			switch state {
			case "done":
				newlyDone = who
			case "stalled":
				newlyStalled = who
			}
			link.Seen = state
			changed = append(changed, t.ID+":"+state)
		}
		at := now.Unix()
		if newlyStalled != "" {
			t.Chase, t.ChaseAt = "stuck", at
			t.Activity = append(t.Activity, projectTaskEvent{Kind: "agent", Text: newlyStalled + " stopped without finishing", At: at})
			t.Updated = at
		}
		if newlyDone != "" && allDone && found > 0 {
			// The check step is the one before the last; the lead checks the result there before Done.
			target := steps[len(steps)-1]
			if len(steps) >= 3 {
				target = steps[len(steps)-2]
			}
			if cur := indexOfStep(steps, list.stepOf(*t)); cur < indexOfStep(steps, target) {
				t.Step = target
				t.Chase, t.ChaseAt = "", 0
				t.History = append(t.History, conditionFeedMove{At: at, By: newlyDone, Step: target, Note: "Finished its ask"})
			}
			t.Activity = append(t.Activity, projectTaskEvent{Kind: "agent", Text: newlyDone + " said it's done", At: at})
			t.Updated = at
		}
	}
	return changed
}

func indexOfStep(steps []string, step string) int {
	for i, s := range steps {
		if strings.EqualFold(s, step) {
			return i
		}
	}
	return 0
}

// settleProjectTaskAsksSaved settles linked asks and saves the list when something changed. The first pass runs
// on the list already read, so an unchanged list costs no lock and no write.
func (c *conditionService) settleProjectTaskAsksSaved(ctx context.Context, base productScheduleJob, list *projectTaskList, tasks *conditionFeedTasks) {
	probe := *list
	probe.Tasks = append([]projectTask(nil), list.Tasks...)
	for i := range probe.Tasks {
		probe.Tasks[i].Tasks = append([]projectTaskLink(nil), list.Tasks[i].Tasks...)
	}
	if len(settleProjectTaskAsks(&probe, tasks, time.Now())) == 0 {
		return
	}
	projectTasksLock.Lock()
	defer projectTasksLock.Unlock()
	fresh, err := c.readProjectTasks(ctx, base)
	if err != nil {
		return
	}
	changed := settleProjectTaskAsks(&fresh, tasks, time.Now())
	if len(changed) == 0 {
		return
	}
	if err := c.writeProjectTasks(ctx, base, fresh); err != nil {
		log.Printf("[AUTOPILOT] event=ask_settle project=%s changed=%d saved=false reason=write_failed", base.ProjectID, len(changed))
		return
	}
	log.Printf("[AUTOPILOT] event=ask_settle project=%s changed=%s", base.ProjectID, strings.Join(changed, ","))
	*list = fresh
}
