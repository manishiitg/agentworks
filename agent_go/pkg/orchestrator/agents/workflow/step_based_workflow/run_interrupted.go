package step_based_workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowrun"
)

// InterruptedRunError is the saved reason of a run the server's own stop cut short. The schedule history uses the
// same words.
const InterruptedRunError = "interrupted: server restarted"

// InterruptedRun is what SettleInterruptedRun decided about one saved run.
type InterruptedRun struct {
	Settled      bool
	Reason       string // why the record was left alone; empty when settled
	StartedAt    time.Time
	LastActivity time.Time
	FailedStep   string
}

// SettleInterruptedRun closes a run that is still saved as "running" although the server that ran it is gone. It
// records the same outcome as a person's Stop (status "failed", stopped) so the run can be resumed or run again, plus
// the reason. It works on the raw record, so fields this build does not know stay.
//
// Only a run started before serverStarted is touched: a later one belongs to this server. The check, the edit and
// the save happen under the lock every other writer of the record takes.
func SettleInterruptedRun(ctx context.Context, workspace, folder string, serverStarted time.Time,
	read func(context.Context, string) (string, bool, error), write func(context.Context, string, string) error) (InterruptedRun, error) {
	defer lockRunMetadata(workspace, folder)()
	file := strings.TrimSuffix(workspace, "/") + "/" + workflowRunMetadataPath(folder)
	raw, found, err := read(ctx, file)
	if err != nil {
		return InterruptedRun{}, fmt.Errorf("read run metadata: %w", err)
	}
	if !found {
		return InterruptedRun{Reason: "no_record"}, nil
	}
	meta := map[string]interface{}{}
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		return InterruptedRun{}, fmt.Errorf("parse run metadata: %w", err)
	}
	out := markRunInterrupted(meta, serverStarted)
	if !out.Settled {
		return out, nil
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return InterruptedRun{}, fmt.Errorf("marshal run metadata: %w", err)
	}
	if err := write(ctx, file, string(data)); err != nil {
		return InterruptedRun{}, fmt.Errorf("write run metadata: %w", err)
	}
	return out, nil
}

func markRunInterrupted(meta map[string]interface{}, serverStarted time.Time) InterruptedRun {
	status, _ := meta["status"].(string)
	if workflowrun.CanonicalStatus(status) != workflowrun.StatusRunning {
		return InterruptedRun{Reason: "not_running"}
	}
	started := runRecordTime(meta["started_at"])
	if started.IsZero() {
		started = runRecordTime(meta["created_at"])
	}
	if !started.Before(serverStarted) {
		return InterruptedRun{Reason: "started_after_server", StartedAt: started}
	}
	// Nobody saved when the run ended. The last thing it recorded is the honest end: "now" would show a run that
	// died after a minute as one that took days.
	last := started
	for _, key := range []string{"python_steps", "python_agents"} {
		records, _ := meta[key].(map[string]interface{})
		for _, item := range records {
			record, _ := item.(map[string]interface{})
			for _, field := range []string{"started_at", "completed_at"} {
				if at := runRecordTime(record[field]); at.After(last) && at.Before(serverStarted) {
					last = at
				}
			}
		}
	}
	if last.IsZero() {
		started, last = serverStarted, serverStarted
	}
	step, _ := runFailureStep(meta["python_steps"])
	if step.ID != "" {
		meta["failed_step"] = map[string]interface{}{"id": step.ID, "name": step.Name}
	}
	// A step or AI call left "running" would keep counting on the run's page.
	for _, key := range []string{"python_steps", "python_agents"} {
		records, _ := meta[key].(map[string]interface{})
		for _, item := range records {
			record, _ := item.(map[string]interface{})
			if record["status"] != "running" {
				continue
			}
			record["status"] = "failed"
			record["completed_at"] = formatRFC3339UTC(last)
			if at := runRecordTime(record["started_at"]); !at.IsZero() {
				record["duration_ms"] = last.Sub(at).Milliseconds()
			}
			if detail, _ := record["detail"].(string); detail == "" {
				record["detail"] = InterruptedRunError
			}
		}
	}
	meta["stopped"] = true
	meta["error"] = InterruptedRunError
	applyRunFinalization(meta, string(workflowrun.StatusFailed), started, last)
	return InterruptedRun{Settled: true, StartedAt: started, LastActivity: last, FailedStep: step.Name}
}

func runRecordTime(value interface{}) time.Time {
	text, _ := value.(string)
	at, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}
	}
	return at
}
