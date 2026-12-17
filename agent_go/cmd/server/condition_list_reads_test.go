package server

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

type countingLedgerStore struct {
	conditiontrigger.Store
	loads int
}

func (s *countingLedgerStore) Load(ctx context.Context, key string) (conditiontrigger.Ledger, error) {
	s.loads++
	return s.Store.Load(ctx, key)
}

// A list of active watchers opened the ledger of every finished one, only to leave it out: about 40 file reads for
// each panel refresh in a project with a few dozen finished one-time watchers.
func TestWatcherListDoesNotReopenFinishedLedgers(t *testing.T) {
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	env, ctx, root := agentEmailCrewFixture(t)
	target := triggerTarget{Kind: triggerCallerCrew, Path: root, CrewID: "mail-checks", CrewProfile: "work", CrewOwner: "owner"}
	if err := writeCrewFunctions(ctx, target, []crewFunction{{Name: "review", Instructions: "Review the supplied ticket."}}); err != nil {
		t.Fatal(err)
	}
	c := env.svc.conditionService()
	var jobs []productScheduleJob
	for i := range 4 {
		out, err := c.manage(ctx, "owner", "work", "mail-checks", map[string]interface{}{"action": "create", "request_id": fmt.Sprintf("watch-%d", i), "trigger": map[string]interface{}{
			"name": fmt.Sprintf("Ticket %d", i), "once": true, "cron_expression": "*/5 * * * *", "timezone": "UTC",
			"script_content": "import json\nprint(json.dumps({'events': [], 'state': {}}))\n",
			"target":         map[string]interface{}{"kind": "function", "function": "review"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		job, err := env.svc.Job(ctx, "owner", projectScheduleJobID("work", "mail-checks", out.(apicontract.ConditionTrigger).ID))
		if err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, job)
	}
	// Three are finished, saved before lists recorded it; the fourth still waits.
	for _, job := range jobs[:3] {
		if err := c.engine.Store.Save(ctx, conditionKey(job), conditiontrigger.Ledger{OnceEventID: "ticket", OnceCompletedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
	}
	store := &countingLedgerStore{Store: c.engine.Store}
	c.engine.Store = store
	list := func(args map[string]interface{}) apicontract.ConditionTriggerListResponse {
		t.Helper()
		store.loads = 0
		args["action"] = "list"
		out, err := c.manage(ctx, "owner", "work", "mail-checks", args)
		if err != nil {
			t.Fatal(err)
		}
		return out.(apicontract.ConditionTriggerListResponse)
	}
	if got := list(map[string]interface{}{"summary": true}); len(got.Triggers) != 1 || store.loads != 4 {
		t.Fatalf("first list: %d watchers, %d ledger reads, want 1 and 4", len(got.Triggers), store.loads)
	}
	if got := list(map[string]interface{}{"summary": true}); len(got.Triggers) != 1 || got.Triggers[0].ID != jobs[3].Schedule.ID || store.loads != 1 {
		t.Fatalf("later list: %+v, %d ledger reads, want only the waiting watcher and 1", got.Triggers, store.loads)
	}
	// The detail list also names callers; it reads the waiting one once for each of its two lists.
	if got := list(map[string]interface{}{}); len(got.Triggers) != 1 || len(got.Callers) != 1 || store.loads != 2 {
		t.Fatalf("detail list: %d watchers, %d callers, %d ledger reads, want 1, 1 and 2", len(got.Triggers), len(got.Callers), store.loads)
	}
	history := list(map[string]interface{}{"summary": true, "include_completed": true})
	finished := 0
	for _, item := range history.Triggers {
		if item.CompletedAt != "" && !item.Enabled {
			finished++
		}
	}
	if len(history.Triggers) != 4 || finished != 3 {
		t.Fatalf("finished watchers lost from the history list: %+v", history.Triggers)
	}

	// One that finishes by being delivered is recorded at once, without waiting for a list to find it.
	c.engine.Store = store.Store
	if err := c.engine.Store.Save(ctx, conditionKey(jobs[3]), conditiontrigger.Ledger{OnceEventID: "ticket", OnceCompletedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	c.drain(ctx, jobs[3])
	saved, err := env.svc.Job(ctx, "owner", jobs[3].ID())
	if err != nil || !watcherKnownCompleted(saved) || saved.State.Watcher == nil || !strings.HasPrefix(saved.State.WatcherCompletedAt, "20") {
		t.Fatalf("delivered watcher not recorded as complete: %+v %v", saved.State, err)
	}
	c.engine.Store = store
	if got := list(map[string]interface{}{"summary": true}); len(got.Triggers) != 0 || store.loads != 0 {
		t.Fatalf("all finished: %d watchers, %d ledger reads, want none", len(got.Triggers), store.loads)
	}
}
