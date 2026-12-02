package step_based_workflow

import (
	"encoding/json"
	"testing"
)

func TestWebhookProgressPersistsWithoutLiveEventBridge(t *testing.T) {
	files := map[string]string{"Workflow/instagram/planning/plan.json": snapshotTestPlan(t, "smoke", "Smoke test")}
	controller := &StepBasedWorkflowOrchestrator{BaseOrchestrator: newFakeWorkspaceAPIWithContent(t, files), selectedRunFolder: "iteration-3-hook/dev", executionOptions: &ExecutionOptions{WebhookInputFile: "delivery.json"}}
	plan, err := controller.ReadCurrentPlan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	controller.emitStepStartedEvent(t.Context(), plan.Steps[0], 0, "")
	const file = "Workflow/instagram/runs/iteration-3-hook/dev/webhook_progress.json"
	var progress map[string]WebhookProgressEntry
	if err := json.Unmarshal([]byte(files[file]), &progress); err != nil || progress["smoke:"].Status != "running" {
		t.Fatalf("running progress not persisted: %s %v", files[file], err)
	}
	controller.emitStepFinishedEvent(t.Context(), plan.Steps[0], 0, "")
	if err := json.Unmarshal([]byte(files[file]), &progress); err != nil || progress["smoke:"].Status != "completed" {
		t.Fatalf("completed progress not persisted: %s %v", files[file], err)
	}
}

func snapshotTestPlan(t *testing.T, id, description string) string {
	t.Helper()
	data, err := json.Marshal(map[string]interface{}{"steps": []interface{}{map[string]interface{}{
		"id": id, "title": id, "type": "agent", "description": description,
		"items": []interface{}{map[string]interface{}{"id": "work", "type": "user_message", "message": "Do and verify work."}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
