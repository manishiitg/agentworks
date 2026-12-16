package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The shared Tasks list keeps every open task however many finished
// ones pile up, and a step outside the project's list is refused.
func TestProjectTasksKeepOpenWorkAndOwnSteps(t *testing.T) {
	list := projectTaskList{Steps: []string{"New", "Doing", "Done"}}
	list.Tasks = append(list.Tasks, projectTask{ID: "open-old", Step: "Doing"})
	for i := 0; i < projectTasksDoneKept+10; i++ {
		list.Tasks = append(list.Tasks, projectTask{ID: "done-" + strconv.Itoa(i), Step: "done"})
	}
	list.Tasks = append(list.Tasks, projectTask{ID: "open-new"})
	kept := projectTasksTrim(list)
	if len(kept.Tasks) != projectTasksDoneKept+2 || kept.Tasks[0].ID != "open-old" || kept.Tasks[len(kept.Tasks)-1].ID != "open-new" {
		t.Fatalf("kept %d tasks, first %q last %q", len(kept.Tasks), kept.Tasks[0].ID, kept.Tasks[len(kept.Tasks)-1].ID)
	}
	if kept.stepOf(kept.Tasks[len(kept.Tasks)-1]) != "New" {
		t.Fatalf("a task without a step reads as the first step")
	}
	if _, err := projectTasksStep(list, "Review"); err == nil {
		t.Fatal("a step outside the project's steps was accepted")
	}
	if step, err := projectTasksStep(list, "doing"); err != nil || step != "Doing" {
		t.Fatalf("step match: %q %v", step, err)
	}
}

// Needs you is decided by the server: a proposal, an open question, an ask stuck
// on the person and an unassigned task all show there, a held one does not.
func TestProjectTasksNeedsYou(t *testing.T) {
	list := projectTaskList{Steps: []string{"New", "Merged", "Done"}}
	cases := []struct {
		task projectTask
		want bool
	}{
		{projectTask{Assignee: "Docs agent"}, false},
		{projectTask{}, true},
		{projectTask{Proposed: "Docs agent"}, true},
		{projectTask{Assignee: "Docs agent", Waiting: "Which server first?"}, true},
		{projectTask{Held: true}, false},
		{projectTask{Step: "Done"}, false},
		{projectTask{Step: "Merged"}, false}, // past the first step: nobody needs to hand it out
	}
	for i, c := range cases {
		if got := projectTaskView(list, c.task, nil).NeedsYou != ""; got != c.want {
			t.Errorf("case %d: needs you = %v, want %v", i, got, c.want)
		}
	}
	// Off (owner, 27 Nov): nobody drives the list, so unassigned work and chasing aren't flagged.
	off := projectTaskList{Steps: list.Steps, Mode: "off"}
	if v := projectTaskView(off, projectTask{Chase: "stuck", Assignee: "Docs agent"}, nil); v.Chase != "" || projectTaskView(off, projectTask{}, nil).NeedsYou != "" {
		t.Errorf("off mode: chase %q, unassigned flagged %v", v.Chase, projectTaskView(off, projectTask{}, nil).NeedsYou)
	}
	// Old and dismissed (owner, 2 Dec): a week without an update flags an open task (not a held one);
	// a dismissed task reads as done.
	weekAgo := time.Now().Add(-8 * 24 * time.Hour).Unix()
	if v := projectTaskView(list, projectTask{Assignee: "Docs agent", Updated: weekAgo}, nil); v.QuietDays != 8 {
		t.Errorf("old task: quiet days %d", v.QuietDays)
	}
	if v := projectTaskView(list, projectTask{Held: true, Updated: weekAgo}, nil); v.QuietDays != 0 {
		t.Errorf("held task flagged old")
	}
	if v := projectTaskView(list, projectTask{Step: "Done", Dismissed: true, Updated: weekAgo}, nil); !v.Done || !v.Dismissed || v.QuietDays != 0 {
		t.Errorf("dismissed: done %v dismissed %v quiet %d", v.Done, v.Dismissed, v.QuietDays)
	}
	// A list saved while Dismiss stored its reason as text (2 to 5 Dec) still loads.
	var saved projectTaskList
	if err := json.Unmarshal([]byte(`{"tasks":[{"id":"t1","dismissed":"covered by t2"},{"id":"t2","dismissed":true}]}`), &saved); err != nil || !saved.Tasks[0].Dismissed || !saved.Tasks[1].Dismissed {
		t.Errorf("old dismissed text: err %v tasks %+v", err, saved.Tasks)
	}
	// Tasks for you (owner, 6 Dec): "me" means the owner; it needs them and is never chased.
	if v := projectTaskView(list, projectTask{Assignee: projectTaskAssignee("Me"), Step: "Merged", Chase: "nudged"}, nil); !v.Yours || v.NeedsYou == "" || v.Chase != "" {
		t.Errorf("yours: yours %v needs you %q chase %q", v.Yours, v.NeedsYou, v.Chase)
	}
	// Urgent sends only for a task that needs the person.
	if got := notifyUrgentProjectTask(productScheduleJob{UserID: "owner"}, "p1", projectTaskView(list, projectTask{ID: "t1", Assignee: "Docs agent"}, nil)); !strings.HasPrefix(got, "not sent") {
		t.Errorf("urgent on an agent's task: %q", got)
	}
	// The person's answer buttons come only with an open question.
	if v := projectTaskView(list, projectTask{Waiting: "Fix now or later?", Choices: []string{"Fix now", "Later"}}, nil); len(v.Choices) != 2 {
		t.Errorf("choices = %v", v.Choices)
	}
	if _, err := projectTaskChoices([]interface{}{"a", "b", "c", "d", "e"}); err == nil {
		t.Error("five choices: want an error")
	}
}

func TestProjectTaskChecklist(t *testing.T) {
	task := projectTask{}
	if changed, err := projectTaskChecklist(&task, map[string]interface{}{"checklist_add": []interface{}{"Server field", "Panel list", "Skill line"}}, "Docs agent", 1); err != nil || !changed || len(task.Checks) != 3 {
		t.Fatalf("add: changed=%v err=%v checks=%v", changed, err, task.Checks)
	}
	if _, err := projectTaskChecklist(&task, map[string]interface{}{"checklist_done": float64(2)}, "Docs agent", 2); err != nil || !task.Checks[1].Done {
		t.Fatalf("done: err=%v checks=%v", err, task.Checks)
	}
	if changed, _ := projectTaskChecklist(&task, map[string]interface{}{"checklist_done": float64(2)}, "Docs agent", 3); changed {
		t.Fatal("ticking a ticked item again should change nothing")
	}
	if _, err := projectTaskChecklist(&task, map[string]interface{}{"checklist_open": float64(2), "checklist_remove": float64(1)}, "Docs agent", 4); err != nil || len(task.Checks) != 2 || task.Checks[0].Done || task.Checks[0].Text != "Panel list" {
		t.Fatalf("open and remove: err=%v checks=%v", err, task.Checks)
	}
	for _, bad := range []map[string]interface{}{{"checklist_done": float64(9)}, {"checklist_done": 1.5}, {"checklist_remove": "one"}, {"checklist_add": []interface{}{" "}}} {
		if _, err := projectTaskChecklist(&task, bad, "", 5); err == nil {
			t.Fatalf("%v: want an error", bad)
		}
	}
	if view := projectTaskView(projectTaskList{}, task, nil); len(view.Checks) != 2 {
		t.Fatalf("view checklist = %v", view.Checks)
	}
}

// The lead's groups decide where a task shows: a task in a group the lead later
// removed falls back to Other instead of vanishing, an unknown group is refused,
// and past-due work shows as overdue until it is done.
func TestProjectTaskGroupsAndDue(t *testing.T) {
	list := projectTaskList{Steps: []string{"New", "Doing", "Done"}, Groups: []projectTaskGroup{{Name: "Billing"}}}
	task := projectTask{ID: "t1", Step: "Doing"}
	if _, err := projectTaskPlace(list, &task, map[string]interface{}{"group": "billing", "due": "2000-01-02", "pinned": true}); err != nil || task.Group != "Billing" || !task.Pinned {
		t.Fatalf("place: %+v %v", task, err)
	}
	if _, err := projectTaskPlace(list, &task, map[string]interface{}{"group": "Marketing"}); err == nil {
		t.Fatal("a group the lead never made was accepted")
	}
	if _, err := projectTaskPlace(list, &task, map[string]interface{}{"due": "next friday"}); err == nil {
		t.Fatal("a due date that isn't a date was accepted")
	}
	tasks := conditionFeedTaskIndex(context.Background(), "")
	if v := projectTaskView(list, task, tasks); v.Group != "Billing" || !v.Overdue {
		t.Fatalf("view: group %q overdue %v", v.Group, v.Overdue)
	}
	list.Groups = nil
	task.Step = "Done"
	if v := projectTaskView(list, task, tasks); v.Group != "" || v.Overdue {
		t.Fatalf("removed group or done work: group %q overdue %v", v.Group, v.Overdue)
	}
	if _, err := projectTaskGroups([]interface{}{map[string]interface{}{"name": "Other"}}); err == nil {
		t.Fatal("a group named Other was accepted")
	}
}

// Goals: the server, not the panel, decides on track or behind from the due
// date, and a second reading the same day replaces the first.
func TestProjectGoalProgress(t *testing.T) {
	list := projectTaskList{}
	now := time.Now()
	created := now.Add(-10 * 24 * time.Hour).Unix()
	due := now.Add(9 * 24 * time.Hour).Format("2006-01-02")
	if _, err := projectGoalSet(&list, map[string]interface{}{"name": "Followers", "target": 2000.0, "start": 1000.0, "due": due}, "Lead", created); err != nil {
		t.Fatal(err)
	}
	if _, err := projectGoalSet(&list, map[string]interface{}{"name": "followers", "value": 1200.0}, "Lead", now.Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := projectGoalSet(&list, map[string]interface{}{"id": "g1", "value": 1300.0}, "Lead", now.Unix()); err != nil {
		t.Fatal(err)
	}
	g := projectGoalView(list, list.Goals[0], now)
	if len(list.Goals) != 1 || len(g.Points) != 1 || g.Now != 1300 || g.Status != "behind" {
		t.Fatalf("halfway in time at 30%%: goals %d points %d now %v status %q", len(list.Goals), len(g.Points), g.Now, g.Status)
	}
	// The reading schedule stopping must show, not leave the number silently still.
	if g.QuietDays != 0 || projectGoalView(list, list.Goals[0], now.Add(3*24*time.Hour)).QuietDays != 3 {
		t.Fatalf("quiet days: today %d, three days later %d", g.QuietDays, projectGoalView(list, list.Goals[0], now.Add(3*24*time.Hour)).QuietDays)
	}
	list.Goals[0].Points[0].Value = 2000
	if g := projectGoalView(list, list.Goals[0], now); g.Status != "reached" {
		t.Fatalf("at target: status %q", g.Status)
	}
	if _, err := projectGoalOf(list, "g9"); err == nil {
		t.Fatal("a task was tied to a goal that doesn't exist")
	}
}

// Autopilot's lead sees the Team's context links only with autopilot_team_context on (test installations),
// and only watchable links: Brain folders and pages stay out.
func TestAutopilotTeamContextFollowsFlag(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	dir, err := crewTeamDir("p1")
	if err != nil {
		t.Fatal(err)
	}
	book := teamSourceBook{Version: 2, Sources: []teamSource{
		{ID: "ref-1", Kind: teamBrainKind, Title: "Team brain", Path: "Shared/Teams/p1"},
		{ID: "ref-2", Kind: "Slack", Title: "#bugs", Purpose: "Bug reports", URL: "https://example.com/archives/C1"},
	}}
	raw, _ := json.Marshal(book)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "team-context.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTWORKS_INSTALL_RING", "customer")
	if refs := autopilotTeamContext("p1"); refs != nil {
		t.Fatalf("flag off but got %v", refs)
	}
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	refs := autopilotTeamContext("p1")
	if len(refs) != 1 || refs[0].Kind != "Slack" || refs[0].URL != "https://example.com/archives/C1" {
		t.Fatalf("refs = %+v", refs)
	}
}

// A task follows its linked ask (autopilot_linked_asks): the worker's reply counts as an update, its done moves the
// task to the check step once (a lead moving it back is not undone), and a stall marks it stuck.
func TestAutopilotTaskFollowsLinkedAsk(t *testing.T) {
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	ask := agentMessage{ID: "m1", From: 0, Sequence: 1, MessageType: "request", Delivery: "delivered"}
	conv := agentConversation{ID: "inbox-1", Endpoints: [2]agentMessageEndpoint{{Label: "lead"}, {Label: "Docs agent"}}, Messages: []agentMessage{ask}}
	index := &conditionFeedTasks{loaded: true, convs: map[string]agentConversation{"inbox-1": conv}}
	list := projectTaskList{Tasks: []projectTask{{ID: "t1", Step: "Doing", Assignee: "Docs agent", Updated: 100,
		Tasks: []projectTaskLink{{conditionFeedTask: conditionFeedTask{Inbox: "inbox-1", Message: "m1"}, Agent: "Docs agent"}}}}}
	now := time.Now()

	// Working on it: an in-progress reply is an update, the step stays.
	conv.Messages = append(conv.Messages, agentMessage{ID: "m2", From: 1, Sequence: 2, ReplyStatus: "in_progress", SentAt: now.Add(-time.Minute)})
	index.convs["inbox-1"] = conv
	settleProjectTaskAsks(&list, index, now)
	if got := list.Tasks[0]; got.Step != "Doing" || got.Updated != now.Add(-time.Minute).Unix() {
		t.Fatalf("in progress: step=%q updated=%d", got.Step, got.Updated)
	}

	// Done: moves to Review once.
	conv.Messages = append(conv.Messages, agentMessage{ID: "m3", From: 1, Sequence: 3, ReplyStatus: "done", TaskReplyTo: "m1", SentAt: now})
	index.convs["inbox-1"] = conv
	settleProjectTaskAsks(&list, index, now)
	if got := list.Tasks[0]; got.Step != "Review" || got.Tasks[0].Seen != "done" {
		t.Fatalf("done: step=%q seen=%q", got.Step, got.Tasks[0].Seen)
	}
	list.Tasks[0].Step = "Doing" // the lead sends it back
	if changed := settleProjectTaskAsks(&list, index, now); len(changed) != 0 || list.Tasks[0].Step != "Doing" {
		t.Fatalf("a move back was undone: %v step=%q", changed, list.Tasks[0].Step)
	}

	// Stalled: marked stuck.
	list.Tasks[0].Tasks[0].Seen = ""
	conv.Messages = []agentMessage{ask, {ID: "m4", From: 1, Sequence: 2, ReplyStatus: agentTaskStalledStatus, SentAt: now}}
	index.convs["inbox-1"] = conv
	settleProjectTaskAsks(&list, index, now)
	if got := list.Tasks[0]; got.Chase != "stuck" {
		t.Fatalf("stalled: chase=%q", got.Chase)
	}

	// Off for customers.
	t.Setenv("AGENTWORKS_INSTALL_RING", "customer")
	list.Tasks[0].Tasks[0].Seen = ""
	if changed := settleProjectTaskAsks(&list, index, now); changed != nil {
		t.Fatalf("flag off but changed %v", changed)
	}
}

// An outcome goal (owner, 16 Dec) has no number: it is created from done_when alone, its progress is its tasks, it
// never warns about a missing reading, and a proposed goal stays proposed until approved.
func TestProjectOutcomeGoal(t *testing.T) {
	list := projectTaskList{}
	now := time.Now()
	if _, err := projectGoalSet(&list, map[string]interface{}{"name": "Filings"}, "Lead", now.Unix()); err == nil {
		t.Fatal("a goal with neither a target nor done_when was accepted")
	}
	if _, err := projectGoalSet(&list, map[string]interface{}{"name": "Filings", "done_when": "All returns filed", "proposed": true}, "Lead", now.Add(-5*24*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	list.Tasks = []projectTask{{ID: "t1", Goal: "g1", Step: "Done"}, {ID: "t2", Goal: "g1", Step: "Doing"}, {ID: "t3", Goal: "g1", Step: "Done", Dismissed: true}}
	g := projectGoalView(list, list.Goals[0], now)
	if !g.Proposed || g.DoneTasks != 1 || g.OpenTasks != 1 || g.QuietDays != 0 || g.Status != "" {
		t.Fatalf("outcome goal view: %+v", g)
	}
	if _, err := projectGoalSet(&list, map[string]interface{}{"id": "g1", "proposed": false}, "You", now.Unix()); err != nil || list.Goals[0].Proposed {
		t.Fatalf("approve: %v proposed=%v", err, list.Goals[0].Proposed)
	}
}
