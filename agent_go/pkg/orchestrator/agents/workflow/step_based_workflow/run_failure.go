package step_based_workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// recordRunFailure saves why a run did not finish (#6485), so its row can say
// "Failed at <step>: <why>" or "Stopped" without opening logs. The failed step
// is the Python step that failed first (outer steps fail after it as the error
// bubbles up); without one, the step still running when the run ended. A run a
// person stopped keeps status "failed" and is marked stopped.
func (hcpo *StepBasedWorkflowOrchestrator) recordRunFailure(ctx context.Context, folder string, runErr error) {
	stopped := isWorkflowCancellationErr(ctx, runErr)
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var stepName string
	err := hcpo.upsertRunMetadata(saveCtx, folder, func(meta map[string]interface{}) {
		step, detail := runFailureStep(meta["python_steps"])
		reason := detail
		if reason == "" && runErr != nil {
			reason = runErr.Error()
		}
		if stopped {
			meta["stopped"] = true
			reason = ""
		}
		if reason != "" {
			meta["error"] = boundedRunEvidenceText(reason)
		}
		if step.ID != "" {
			meta["failed_step"] = map[string]interface{}{"id": step.ID, "name": step.Name}
			stepName = step.Name
		}
	})
	if err != nil {
		hcpo.GetLogger().Warn(fmt.Sprintf("[RUN_FAILURE] event=record_failed run=%s reason=%q", folder, err.Error()))
		return
	}
	hcpo.GetLogger().Info(fmt.Sprintf("[RUN_FAILURE] event=recorded run=%s stopped=%t failed_step=%q", folder, stopped, stepName))
}

func runFailureStep(raw interface{}) (PythonStepEvidence, string) {
	data, err := json.Marshal(raw)
	if err != nil {
		return PythonStepEvidence{}, ""
	}
	steps := map[string]PythonStepEvidence{}
	if json.Unmarshal(data, &steps) != nil {
		return PythonStepEvidence{}, ""
	}
	var failed, running PythonStepEvidence
	for _, step := range steps {
		switch step.Status {
		case "failed":
			if failed.ID == "" || step.CompletedAt < failed.CompletedAt {
				failed = step
			}
		case "running":
			if running.ID == "" || step.StartedAt > running.StartedAt {
				running = step
			}
		}
	}
	if failed.ID != "" {
		return failed, failed.Detail
	}
	return running, ""
}

// recordRunUpdatesTo saves the chat a run's notify() updates went to (#6485),
// once per run: the Runs page links "Updates went to" to that chat.
func (hcpo *StepBasedWorkflowOrchestrator) recordRunUpdatesTo(ctx context.Context, sessionID string) {
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := hcpo.upsertRunMetadata(saveCtx, hcpo.selectedRunFolder, func(meta map[string]interface{}) {
		if _, found := meta["updates_to"]; !found {
			meta["updates_to"] = sessionID
		}
	}); err != nil {
		hcpo.GetLogger().Warn(fmt.Sprintf("[RUN_UPDATES] event=record_failed run=%s reason=%q", hcpo.selectedRunFolder, err.Error()))
	}
}
