package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSecondOpinionCopyIsHiddenAndReadOnly(t *testing.T) {
	key := "proj" + codeChatSideMarker + reviewChatPrefix + "1234"
	if !isReviewConversationKey(key) || !hiddenFromTabStrip(key) {
		t.Fatalf("a review copy must be hidden from the tab strip: %q", key)
	}
	if isUserViewConversationKey(key) || isBtwConversationKey(key) {
		t.Fatal("a review copy has its own prefix, distinct from user-view and btw copies")
	}
	if hiddenFromTabStrip("proj"+codeChatSideMarker+"fork-1234") || isReviewConversationKey("proj"+codeChatSideMarker+"fork-1234") {
		t.Fatal("an ordinary fork stays visible")
	}
	name := reviewChatName("gpt-5.3", "reply", "  check edge cases and missing rollback steps for annual billing cutover  ")
	if !strings.HasPrefix(name, "Review (gpt-5.3):") || !strings.HasSuffix(name, "…") || len([]rune(name)) > reviewNameMaxRunes+1 {
		t.Fatalf("name = %q", name)
	}
	if planName := reviewChatName("gpt-5.3", "plan", ""); planName != "Review (gpt-5.3): plan" {
		t.Fatalf("planName = %q", planName)
	}
	note := reviewFirstTurnNote("Launch Ops", "claude-opus-4-6", "plan")
	for _, want := range []string{"Independent second-model review", "proposed plan", "claude-opus-4-6", "NEVER edit files", "review-findings"} {
		if !strings.Contains(note, want) {
			t.Fatalf("note misses %q: %s", want, note)
		}
	}
	msg := reviewTurnMessage("plan", "check rollback", "1. Deploy v2\n2. Remove v1")
	for _, want := range []string{reviewPromptAnchorTag, "Focus especially on: check rollback", "Proposed plan:", "1. Deploy v2"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("msg misses %q: %s", want, msg)
		}
	}
}

func TestForkCrewChatRejectsInvalidReviewRequests(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "claude-code")
	f, _ := newExternalCrewCommandFixture(t)
	owners := projectOwnersAt(os.Getenv("AGENTWORKS_STATE_ROOT"))
	if err := owners.Register(projectOwnerRecord{Product: "work", Folder: "dest-proj", ProjectID: "dest", OwnerID: "owner"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.docs, "Crew/dest-proj"), 0700); err != nil {
		t.Fatal(err)
	}
	f.write(t, "Crew/dest-proj/.agentworks/settings/product.json", `{"schema_version":1,"product":"work","id":"dest","title":"Finance Workspace","session_id":"sess-dest"}`)
	f.write(t, "Crew/dest-proj/.agentworks/settings/workflow.json", `{"id":"dest","label":"Finance Workspace","created_by":"owner"}`)

	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})
	profile, err := f.api.agentProfiles.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, _, err := resolveConversationBindingForUser(ctx, "owner", profile, "team:chat:source")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	private, ok := resolveLocalWorkflowDir(parent.WorkspacePath)
	if !ok {
		t.Fatal("missing private history root")
	}
	historyFile := filepath.Join(private, "builder", "conversation", time.Now().Format("2006-01-02"), chatHistoryConversationFileName(parent.SessionID))
	if err := os.MkdirAll(filepath.Dir(historyFile), 0700); err != nil {
		t.Fatal(err)
	}
	history := `{"session_id":"` + parent.SessionID + `","conversation_history":[{"Role":"human","Parts":[{"Text":"Draft rollout checklist"}]},{"Role":"ai","Parts":[{"Text":"Ready"}]}]}`
	if err := os.WriteFile(historyFile, []byte(history), 0600); err != nil {
		t.Fatal(err)
	}

	ownerReq := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)

	// 1. Refuse combining side_question and review.
	status, body := scheduleHandler(ownerReq, f.api.handleForkCrewChat, http.MethodPost, "/api/agent-profiles/work/conversation/fork", map[string]string{"id": "work"}, nil, map[string]any{
		"conversation_key": parent.ConversationKey,
		"side_question":    "Quick check?",
		"review":           map[string]any{"engine": "claude-code"},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("expected 400 for combining side_question and review, got %d %s", status, body)
	}

	// 2. Refuse combining review with cross-project target_project.
	status, body = scheduleHandler(ownerReq, f.api.handleForkCrewChat, http.MethodPost, "/api/agent-profiles/work/conversation/fork", map[string]string{"id": "work"}, nil, map[string]any{
		"conversation_key": parent.ConversationKey,
		"target_project":   "dest",
		"review":           map[string]any{"engine": "claude-code"},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("expected 400 for review with target_project, got %d %s", status, body)
	}

	// 3. Refuse an unknown/unavailable reviewer engine with 422 model_unavailable.
	status, body = scheduleHandler(ownerReq, f.api.handleForkCrewChat, http.MethodPost, "/api/agent-profiles/work/conversation/fork", map[string]string{"id": "work"}, nil, map[string]any{
		"conversation_key": parent.ConversationKey,
		"review":           map[string]any{"engine": "nonexistent-engine"},
	})
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), "model_unavailable") {
		t.Fatalf("expected 422 model_unavailable for unknown reviewer engine, got %d %s", status, body)
	}
}
