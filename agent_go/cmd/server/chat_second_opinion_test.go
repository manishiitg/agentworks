package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	unifiedevents "github.com/manishiitg/mcpagent/events"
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
	name := reviewChatName("gpt-5.3", "reply", "  check edge cases and missing rollback steps for annual billing cutover  ", nil)
	if !strings.HasPrefix(name, "Review (gpt-5.3):") || !strings.HasSuffix(name, "…") || len([]rune(name)) > reviewNameMaxRunes+1 {
		t.Fatalf("name = %q", name)
	}
	if planName := reviewChatName("gpt-5.3", "plan", "", nil); planName != "Review (gpt-5.3): plan" {
		t.Fatalf("planName = %q", planName)
	}
	note := reviewFirstTurnNote("Launch Ops", "claude-opus-4-6", "plan", "")
	for _, want := range []string{"Independent second-model review", "proposed plan", "claude-opus-4-6", "NEVER edit files", "review-findings"} {
		if !strings.Contains(note, want) {
			t.Fatalf("note misses %q: %s", want, note)
		}
	}
	if strings.Contains(note, "REVIEW.md") {
		t.Fatalf("empty review guidelines must not inject REVIEW.md section: %s", note)
	}
	noteWithMD := reviewFirstTurnNote("Launch Ops", "claude-opus-4-6", "reply", "- Flag missing SQL indexes\n- Check error handling")
	for _, want := range []string{"Project review guidelines (from REVIEW.md", "never grant write or edit permission", "Flag missing SQL indexes"} {
		if !strings.Contains(noteWithMD, want) {
			t.Fatalf("noteWithMD misses %q: %s", want, noteWithMD)
		}
	}
	msg := reviewTurnMessage("plan", "check rollback", "1. Deploy v2\n2. Remove v1", "")
	for _, want := range []string{reviewPromptAnchorTag, "Focus especially on: check rollback", "Proposed plan:", "1. Deploy v2"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("msg misses %q: %s", want, msg)
		}
	}
}

func TestLoadReviewGuidelines(t *testing.T) {
	// 1. Linked folder files_root takes precedence over project_root.
	res := loadReviewGuidelinesWithReader("Crew/demo", "Crew/demo/_files", func(path string) (string, bool, error) {
		switch path {
		case "Crew/demo/_files/REVIEW.md":
			return "  # Repo review rules\n- Check migrations  ", true, nil
		case "Crew/demo/REVIEW.md":
			return "fallback", true, nil
		default:
			return "", false, nil
		}
	})
	if !res.Applied || res.Source != "files_root" || res.Truncated || !strings.Contains(res.Content, "Check migrations") {
		t.Fatalf("unexpected linked files_root result: %+v", res)
	}

	// 2. Managed project falls back from _files/REVIEW.md to project root REVIEW.md, skipping empty files.
	res = loadReviewGuidelinesWithReader("Crew/demo", "Crew/demo", func(path string) (string, bool, error) {
		switch path {
		case "Crew/demo/_files/REVIEW.md":
			return "   \n  ", true, nil
		case "Crew/demo/REVIEW.md":
			return "- Require auth tests", true, nil
		default:
			return "", false, nil
		}
	})
	if !res.Applied || res.Source != "project_root" || res.Content != "- Require auth tests" {
		t.Fatalf("unexpected managed fallback result: %+v", res)
	}

	// 3. Oversized REVIEW.md truncates cleanly by rune count.
	oversized := strings.Repeat("a", reviewGuidelinesMaxRunes+50)
	res = loadReviewGuidelinesWithReader("Crew/demo", "Crew/demo", func(path string) (string, bool, error) {
		if path == "Crew/demo/_files/REVIEW.md" {
			return oversized, true, nil
		}
		return "", false, nil
	})
	if !res.Applied || !res.Truncated || !strings.HasSuffix(res.Content, "\n[REVIEW.md truncated]") || res.Bytes != len(oversized) {
		t.Fatalf("unexpected truncated result: applied=%v truncated=%v bytes=%d", res.Applied, res.Truncated, res.Bytes)
	}

	// 4. Unreadable REVIEW.md is skipped cleanly without failing.
	res = loadReviewGuidelinesWithReader("Crew/demo", "Crew/demo", func(string) (string, bool, error) {
		return "", false, errors.New("permission denied")
	})
	if res.Applied || !res.Unreadable {
		t.Fatalf("expected unreadable non-applied result, got %+v", res)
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

// A reply review once judged only the reply's summary ("No blockers found") without reading the code the chat
// changed. The review turn must hand over the chat's changed files and linked pull requests.
func TestSecondOpinionReviewsTheChatsChangedCode(t *testing.T) {
	event := func(data map[string]interface{}) storeevents.Event {
		return storeevents.Event{Data: unifiedevents.NewAgentEvent(storeevents.NewGenericEventData("reply_file_changes", data))}
	}
	group := func(file string) map[string]interface{} {
		return map[string]interface{}{"summary": map[string]interface{}{"groups": []map[string]interface{}{{
			"root": "repos/app-fix", "name": "app", "branch": "fix/login", "github_repo": "example/app",
			"files": []map[string]interface{}{{"path": file, "status": "modified"}, {"path": "web/login.ts", "status": "modified"}},
		}}}}
	}
	history := storeevents.ChatFileHistory{
		References: []storeevents.Event{event(group("server/auth.go")), event(group("server/session.go"))},
		PullRequests: []storeevents.Event{{Data: unifiedevents.NewAgentEvent(storeevents.NewGenericEventData("reply_pull_requests", map[string]interface{}{
			"pull_requests": []linkedPullRequest{{Repository: "example/app", Number: 42, State: "merged", Title: "Fix login"}},
		}))}},
	}
	work, files, prs := reviewChatWork(history)
	if files != 3 || prs != 1 {
		t.Fatalf("files=%d prs=%d, want 3 and 1 (web/login.ts listed once): %s", files, prs, work)
	}
	for _, want := range []string{"folder repos/app-fix", "branch fix/login", "server/auth.go", "server/session.go", "example/app#42 (merged)", "gh pr diff"} {
		if !strings.Contains(work, want) {
			t.Fatalf("work misses %q: %s", want, work)
		}
	}
	msg := reviewTurnMessage("reply", "", "", work)
	if !strings.Contains(msg, "server/auth.go") || !strings.Contains(msg, "not only the latest reply") {
		t.Fatalf("reply review must carry the chat's changes: %s", msg)
	}
	if empty, _, _ := reviewChatWork(storeevents.ChatFileHistory{}); empty != "" {
		t.Fatalf("no saved changes must give no list: %q", empty)
	}
	if msg := reviewTurnMessage("reply", "", "", ""); !strings.Contains(msg, "git status") {
		t.Fatalf("without saved changes the reviewer must still be told to find them: %s", msg)
	}
}
