package server

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/schedulerstate"
)

func TestFinishCrewTimerEvidenceNilStateStoreNoPanic(t *testing.T) {
	logger := getScheduleLogger()
	prevOut := logger.Writer()
	var buf bytes.Buffer
	logger.SetOutput(&buf)
	t.Cleanup(func() { logger.SetOutput(prevOut) })

	scheduler := &SchedulerService{} // stateStore == nil (simulates post-Stop shutdown)
	job := productScheduleJob{
		ProjectID: "proj-1",
		Schedule:  productschedule.Schedule{ID: "sched-1"},
	}

	err := finishCrewTimerEvidence(context.Background(), scheduler, job, "run-1", "sess-1", context.Canceled)
	if err == nil {
		t.Fatal("expected error when stateStore is closed, got nil")
	}
	logs := buf.String()
	if !strings.Contains(logs, "[CREW_TIMER] event=terminal_persistence_skipped") || !strings.Contains(logs, "reason=state_store_closed") {
		t.Fatalf("expected structured skip log line, got: %q", logs)
	}
}

func TestFinishCrewTimerEvidenceConcurrentWithStopNoRaceOrPanic(t *testing.T) {
	job := productScheduleJob{
		ProjectID: "proj-race",
		Schedule:  productschedule.Schedule{ID: "sched-race"},
	}
	for i := 0; i < 8; i++ {
		dbPath := filepath.Join(t.TempDir(), "scheduler.db")
		store, err := schedulerstate.Open(dbPath)
		if err != nil {
			t.Fatalf("schedulerstate.Open: %v", err)
		}
		now := time.Now().UTC()
		runID := "run-race"
		if err := store.RecordAdmittedRun(context.Background(), schedulerstate.Run{
			RunID:         runID,
			ScopeType:     "crew",
			ScopeID:       job.ProjectID,
			ScheduleID:    job.Schedule.ID,
			TriggerSource: "cron",
			ScheduledFor:  now,
			StartedAt:     now,
		}); err != nil {
			_ = store.Close()
			t.Fatalf("RecordAdmittedRun: %v", err)
		}

		scheduler := &SchedulerService{
			stateStore:           store,
			jobs:                 make(map[string]*registeredJob),
			scheduleFingerprints: make(map[string]string),
			runCancels:           make(map[string]context.CancelFunc),
		}

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			scheduler.Stop()
		}()
		go func() {
			defer wg.Done()
			_ = finishCrewTimerEvidence(context.Background(), scheduler, job, runID, "sess-race", context.Canceled)
		}()
		wg.Wait()
	}
}
