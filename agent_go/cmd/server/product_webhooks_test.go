package server

import (
	"context"
	"net/http/httptest"
	"testing"
)

// #5562 (reverses #3286): Crew chat webhooks persist in webhooks.json, refuse
// hidden isolated sessions, validate bearer/github auth, filter non-matching
// events cleanly, and keep internal caller bindings intact.
func TestCrewChatWebhooksLifecycleAndEventFilter(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	root := "Crew/project-1"
	mock := &mockWorkspaceAPI{files: map[string]string{}}
	ws := httptest.NewServer(mock)
	defer ws.Close()
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	ctx := context.Background()

	triggerID := "4c98bba9-b433-4bf8-b1de-68eebd143a6c"
	manifest := productProjectManifest{
		Product: "work",
		ID:      "project-1",
		OwnerID: "owner",
		Triggers: []productWebhookTrigger{
			{
				ID:             triggerID,
				Name:           "GitHub PRs",
				Enabled:        true,
				Message:        "Review incoming PR",
				RunDestination: runDestinationChat,
				Webhook:        &WorkflowWebhookConfig{AuthMode: "github", EncryptedSecret: "sealed-fixture"},
				EventFilter:    []string{"Pull_Request", "pull_request_review"},
			},
			{
				ID:             "5d98bba9-b433-4bf8-b1de-68eebd143a6d",
				Name:           "Report",
				Enabled:        true,
				Message:        "Summarise",
				Kind:           triggerKindInternal,
				RunDestination: runDestinationIsolated,
				Caller:         &triggerCaller{Type: triggerCallerWorkflow, ID: "workflow-1"},
			},
		},
	}

	if err := saveCrewEntryActions(ctx, root, manifest); err != nil {
		t.Fatalf("saveCrewEntryActions: %v", err)
	}
	reloaded := productProjectManifest{Product: "work", ID: "project-1", OwnerID: "owner"}
	if err := loadCrewEntryActions(ctx, root, &reloaded); err != nil {
		t.Fatalf("loadCrewEntryActions: %v", err)
	}
	if len(reloaded.Triggers) != 2 {
		t.Fatalf("expected 2 triggers (1 chat webhook + 1 internal binding), got %d", len(reloaded.Triggers))
	}
	hook := reloaded.Triggers[0]
	if hook.ID != triggerID || hook.RunDestination != runDestinationChat || hook.Webhook == nil || hook.Webhook.AuthMode != "github" {
		t.Fatalf("unexpected reloaded webhook: %+v", hook)
	}
	if len(hook.EventFilter) != 2 || hook.EventFilter[0] != "pull_request" || hook.EventFilter[1] != "pull_request_review" {
		t.Fatalf("unexpected normalized event filter: %+v", hook.EventFilter)
	}
	if !matchesWebhookEventFilter(hook.EventFilter, "PULL_REQUEST") {
		t.Fatal("expected pull_request to match event filter")
	}
	if matchesWebhookEventFilter(hook.EventFilter, "push") || matchesWebhookEventFilter(hook.EventFilter, "") {
		t.Fatal("expected push/empty to be ignored by event filter")
	}

	// Chat webhooks must refuse hidden isolated sessions.
	isolated := hook
	isolated.RunDestination = runDestinationIsolated
	if err := validateProductWebhook(isolated); err == nil {
		t.Fatal("chat webhook with run_destination=isolated must be refused")
	}
	// Chat and new-chat destinations both validate.
	newChat := hook
	newChat.RunDestination = runDestinationNew
	if err := validateProductWebhook(newChat); err != nil {
		t.Fatalf("chat webhook with run_destination=new should validate: %v", err)
	}
	// Internal caller bindings continue validating.
	if err := validateProductWebhook(reloaded.Triggers[1]); err != nil {
		t.Fatalf("internal caller binding should validate: %v", err)
	}
}
