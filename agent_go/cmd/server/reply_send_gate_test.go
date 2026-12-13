package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

func newTestReplyGateEnv(t *testing.T, withAutopilot bool) (*StreamingAPI, map[string]string, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	files := map[string]string{}
	if withAutopilot {
		list := projectTaskList{
			Steps: []string{"New", "Doing", "Done"},
			Lead:  "Project lead",
			Mode:  "auto",
		}
		b, _ := json.Marshal(list)
		files["Crew/test-proj/db/project-tasks.json"] = string(b)
	}
	api := &StreamingAPI{}
	dispatcher := &ProjectActionDispatcher{
		api: api,
		readFile: func(_ context.Context, p string) (string, bool, error) {
			mu.Lock()
			defer mu.Unlock()
			v, ok := files[p]
			return v, ok, nil
		},
		writeFile: func(_ context.Context, p, content string) error {
			mu.Lock()
			defer mu.Unlock()
			files[p] = content
			return nil
		},
	}
	api.projectActions = dispatcher
	return api, files, &mu
}

func TestReplyPolicyModesAndPreLLMFilters(t *testing.T) {
	now := time.Now()
	base := &conditiontrigger.ReplyWait{
		Source:       conditiontrigger.ReplySourceSlack,
		ConnectionID: "slack",
		TargetID:     "C0CHAN0001",
		SinceTS:      "1796284400.000000",
		Label:        "#dev-qa",
		Ongoing:      true,
	}

	// Backward compatibility with legacy AutoReply boolean.
	if got := base.EffectiveReplyMode(); got != conditiontrigger.ReplyModeDraft {
		t.Fatalf("default mode = %q, want draft", got)
	}
	base.AutoReply = true
	if got := base.EffectiveReplyMode(); got != conditiontrigger.ReplyModeFull {
		t.Fatalf("auto_reply=true mode = %q, want full", got)
	}
	base.ReplyMode = conditiontrigger.ReplyModeObserve
	if got := base.EffectiveReplyMode(); got != conditiontrigger.ReplyModeObserve {
		t.Fatalf("explicit reply_mode=observe got %q", got)
	}
	if rule := slackWaitReplyRule(base); !strings.Contains(rule, "Observe only") {
		t.Fatalf("observe rule = %q", rule)
	}

	base.ReplyMode = conditiontrigger.ReplyModeSafe
	base.CustomRule = "Answer QA build status only"
	if rule := slackWaitReplyRule(base); !strings.HasPrefix(rule, "On:") || !strings.Contains(rule, "create_draft") || !strings.Contains(rule, "Answer QA build status only") {
		t.Fatalf("safe rule = %q", rule)
	}

	// Pre-LLM wake filters: skip_bots, skip_self, mentions_only.
	filtered := &conditiontrigger.ReplyWait{
		Source:       conditiontrigger.ReplySourceSlack,
		ConnectionID: "slack",
		TargetID:     "C0CHAN0001",
		SinceTS:      "1796284400.000000",
		Label:        "#dev-qa",
		Ongoing:      true,
		ReplyMode:    conditiontrigger.ReplyModeDraft,
		SkipBots:     true,
		SkipSelf:     true,
		MentionsOnly: true,
	}
	msgs := []slackMsg{
		{Name: "Owner", UID: "U0OWNER01", TS: "1796284500.000001", Text: "my own post"},
		{Name: "Deploy Bot", UID: "B0BOT0001", TS: "1796284500.000002", Text: "build green", IsBot: true},
		{Name: "Teammate One", UID: "U0TEAM001", TS: "1796284500.000003", Text: "random chatter without mention"},
		{Name: "Teammate Two", UID: "U0TEAM002", TS: "1796284500.000004", Text: "hey <@U0OWNER01> is build 42 ready?"},
	}
	res, err := slackWaitPoll("cond-filter", "rev-1", filtered, nil, "U0OWNER01", msgs, now)
	if err != nil {
		t.Fatalf("slackWaitPoll: %v", err)
	}
	if res.Delivered != 1 || res.Filtered != 3 {
		t.Fatalf("delivered=%d filtered=%d reasons=%v", res.Delivered, res.Filtered, res.FilteredReasons)
	}
	if res.FilteredReasons["skip_self"] != 1 || res.FilteredReasons["skip_bots"] != 1 || res.FilteredReasons["mentions_only"] != 1 {
		t.Fatalf("unexpected filter reasons: %+v", res.FilteredReasons)
	}
	payload := res.Out.Events[0].Payload
	if payload["reply_mode"] != conditiontrigger.ReplyModeDraft {
		t.Fatalf("reply_mode in payload = %v, want draft", payload["reply_mode"])
	}
	replies := payload["replies"].([]map[string]interface{})
	if len(replies) != 1 || replies[0]["user_id"] != "U0TEAM002" {
		t.Fatalf("expected only mentioned message, got %+v", replies)
	}
	// Cursor advanced past all filtered messages, so next poll delivers nothing.
	again, err := slackWaitPoll("cond-filter", "rev-1", filtered, res.Out.State, "U0OWNER01", msgs, now)
	if err != nil || again.Delivered != 0 || again.Filtered != 0 {
		t.Fatalf("second poll should be empty: %+v err=%v", again, err)
	}
}

func TestOutboundReplySendGateObserveDraftAndSafe(t *testing.T) {
	api, files, mu := newTestReplyGateEnv(t, true)
	sessionID := "session-gate-test"
	defer clearSessionReplyGate(sessionID)

	// Non-communication MCP tool must never be classified as outbound comm send.
	if _, ok := classifyOutboundCommTool("notion_create_page", "notion_create_page"); ok {
		t.Fatal("arbitrary work MCP tool should not be gated")
	}
	if spec, ok := classifyOutboundCommTool("slack_c-123__slack_send_message", "slack_send_message"); !ok || spec.isReaction {
		t.Fatalf("expected slack_send_message to be classified as comm send, got %+v %v", spec, ok)
	}
	if spec, ok := classifyOutboundCommTool("slack_add_reaction", "slack_add_reaction"); !ok || !spec.isReaction {
		t.Fatalf("expected slack_add_reaction to be classified as reaction, got %+v %v", spec, ok)
	}

	// 1. Observe mode hard-blocks slack_send_message with HTTP 403.
	setSessionReplyGate(sessionID, sessionReplyGate{
		ProjectID:     "proj-1",
		WorkspacePath: "Crew/test-proj",
		UserID:        "owner-1",
		WatchID:       "cond-1",
		Source:        conditiontrigger.ReplySourceSlack,
		ConnectionID:  "slack_c1",
		TargetID:      "C0CHAN0001",
		Label:         "#dev-qa",
		Mode:          conditiontrigger.ReplyModeObserve,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tools/mcp/slack_c1/slack_send_message", nil)
	body := []byte(`{"channel_id":"C0CHAN0001","message":"should be blocked"}`)
	if !api.checkOutboundReplyGate(rec, req, sessionID, "slack_c1", "slack_c1", "slack_send_message", "slack_send_message", body) {
		t.Fatal("observe mode must block slack_send_message")
	}
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "reply_policy_observe") {
		t.Fatalf("observe response = %d %s", rec.Code, rec.Body.String())
	}

	// 2. Draft mode holds slack_send_message as a durable HeldReplyDraft and mirrors into Autopilot Tasks.
	setSessionReplyGate(sessionID, sessionReplyGate{
		ProjectID:     "proj-1",
		WorkspacePath: "Crew/test-proj",
		UserID:        "owner-1",
		WatchID:       "cond-1",
		Source:        conditiontrigger.ReplySourceSlack,
		ConnectionID:  "slack_c1",
		TargetID:      "C0CHAN0001",
		ThreadID:      "1796284443.679519",
		Label:         "#dev-qa",
		Mode:          conditiontrigger.ReplyModeDraft,
	})
	rec = httptest.NewRecorder()
	body = []byte(`{"channel_id":"C0CHAN0001","thread_ts":"1796284443.679519","message":"Staging build is ready"}`)
	if !api.checkOutboundReplyGate(rec, req, sessionID, "slack_c1", "slack_c1", "slack_send_message", "slack_send_message", body) {
		t.Fatal("draft mode must intercept slack_send_message")
	}
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"held_as_draft":true`) {
		t.Fatalf("draft response = %d %s", rec.Code, rec.Body.String())
	}

	// Verify durable draft file and mirrored Autopilot Needs-you task.
	mu.Lock()
	draftRaw := files["Crew/test-proj/db/reply-drafts.json"]
	taskRaw := files["Crew/test-proj/db/project-tasks.json"]
	mu.Unlock()
	var doc replyDraftStoreDoc
	if err := json.Unmarshal([]byte(draftRaw), &doc); err != nil || len(doc.Drafts) != 1 {
		t.Fatalf("saved drafts = %s err=%v", draftRaw, err)
	}
	if doc.Drafts[0].Text != "Staging build is ready" || doc.Drafts[0].Status != apicontract.HeldReplyDraftStatusPending || doc.Drafts[0].TaskID == "" {
		t.Fatalf("unexpected draft: %+v", doc.Drafts[0])
	}
	var tasks projectTaskList
	if err := json.Unmarshal([]byte(taskRaw), &tasks); err != nil || len(tasks.Tasks) != 1 {
		t.Fatalf("mirrored tasks = %s err=%v", taskRaw, err)
	}
	if tasks.Tasks[0].DraftTarget == nil || tasks.Tasks[0].DraftTarget.DraftID != doc.Drafts[0].ID || tasks.Tasks[0].Waiting != "Send this reply?" {
		t.Fatalf("unexpected mirrored task: %+v", tasks.Tasks[0])
	}

	// 3. Safe mode allows reactions when enabled, holds when disabled.
	setSessionReplyGate(sessionID, sessionReplyGate{
		ProjectID:        "proj-1",
		WorkspacePath:    "Crew/test-proj",
		UserID:           "owner-1",
		WatchID:          "cond-1",
		Source:           conditiontrigger.ReplySourceSlack,
		ConnectionID:     "slack_c1",
		TargetID:         "C0CHAN0001",
		Mode:             conditiontrigger.ReplyModeSafe,
		ReactionsAllowed: true,
	})
	rec = httptest.NewRecorder()
	if api.checkOutboundReplyGate(rec, req, sessionID, "slack_c1", "slack_c1", "slack_add_reaction", "slack_add_reaction", []byte(`{"channel_id":"C0CHAN0001","name":"white_check_mark"}`)) {
		t.Fatal("safe mode with reactions allowed should pass through")
	}
	setSessionReplyGate(sessionID, sessionReplyGate{
		ProjectID:        "proj-1",
		WorkspacePath:    "Crew/test-proj",
		UserID:           "owner-1",
		WatchID:          "cond-1",
		Source:           conditiontrigger.ReplySourceSlack,
		ConnectionID:     "slack_c1",
		TargetID:         "C0CHAN0001",
		Mode:             conditiontrigger.ReplyModeSafe,
		ReactionsAllowed: false,
	})
	rec = httptest.NewRecorder()
	if !api.checkOutboundReplyGate(rec, req, sessionID, "slack_c1", "slack_c1", "slack_add_reaction", "slack_add_reaction", []byte(`{"channel_id":"C0CHAN0001","name":"white_check_mark"}`)) {
		t.Fatal("safe mode with reactions disabled must hold reaction")
	}

	// 4. Clearing the gate (normal person turn) lets slack_send_message pass through.
	clearSessionReplyGate(sessionID)
	rec = httptest.NewRecorder()
	if api.checkOutboundReplyGate(rec, req, sessionID, "slack_c1", "slack_c1", "slack_send_message", "slack_send_message", body) {
		t.Fatal("cleared gate must not block person turn")
	}
}

func TestApproveAndDismissDraftSecurityAndIdempotency(t *testing.T) {
	api, files, mu := newTestReplyGateEnv(t, true)
	c := api.projectActions.conditionService()

	var execCalls int
	var lastArgs map[string]any
	api.executeApprovedMCPCall = func(_ context.Context, _, _, _ string, args map[string]any) ([]byte, int, error) {
		execCalls++
		lastArgs = args
		return []byte(`{"success":true,"result":"{\"ts\":\"1796285000.000100\",\"channel\":\"C0CHAN0001\"}"}`), http.StatusOK, nil
	}

	saved, err := api.saveHeldReplyDraft(context.Background(), "owner-1", "Crew/test-proj", apicontract.HeldReplyDraft{
		ID:           "draft-test-1",
		ProjectID:    "proj-1",
		SessionID:    "sess-1",
		WatchID:      "cond-1",
		Source:       apicontract.ReplyWaitSourceSlack,
		ConnectionID: "slack_c1",
		Server:       "slack_c1",
		Tool:         "slack_send_message",
		TargetID:     "C0CHAN0001",
		ThreadID:     "1796284443.679519",
		Label:        "#dev-qa",
		Text:         "Original draft",
		Arguments:    map[string]any{"channel_id": "C0CHAN0001", "thread_ts": "1796284443.679519", "message": "Original draft"},
		Reason:       "reply_policy_draft",
		Status:       apicontract.HeldReplyDraftStatusPending,
		CreatedAt:    time.Now().Unix(),
	})
	if err != nil {
		t.Fatalf("saveHeldReplyDraft: %v", err)
	}

	// Agent MCP call (missing direct HTTP context) MUST be refused.
	if _, err := c.replyDraftsActionOnWorkspace(context.Background(), "owner-1", "owner-1", "proj-1", "Crew/test-proj", "approve_draft", map[string]interface{}{"draft_id": saved.ID}); err == nil {
		t.Fatal("agent tool call must not be able to approve its own draft")
	}
	if execCalls != 0 {
		t.Fatalf("expected 0 executions, got %d", execCalls)
	}

	// Non-owner HTTP call MUST be refused.
	humanCtx := withReplyDraftDirectHTTP(context.Background())
	if _, err := c.replyDraftsActionOnWorkspace(humanCtx, "teammate-2", "owner-1", "proj-1", "Crew/test-proj", "approve_draft", map[string]interface{}{"draft_id": saved.ID}); err == nil {
		t.Fatal("non-owner must not approve owner's draft")
	}

	// Owner HTTP approve_draft with edited text executes exactly once and settles Autopilot task.
	out, err := c.replyDraftsActionOnWorkspace(humanCtx, "owner-1", "owner-1", "proj-1", "Crew/test-proj", "approve_draft", map[string]interface{}{
		"draft_id": saved.ID,
		"text":     "Edited & approved reply",
	})
	if err != nil {
		t.Fatalf("approve_draft: %v", err)
	}
	approved := out.(apicontract.HeldReplyDraft)
	if approved.Status != apicontract.HeldReplyDraftStatusSent || approved.Text != "Edited & approved reply" {
		t.Fatalf("approved = %+v", approved)
	}
	if execCalls != 1 || lastArgs["message"] != "Edited & approved reply" {
		t.Fatalf("execCalls=%d lastArgs=%+v", execCalls, lastArgs)
	}

	// Second approve_draft call is idempotent and does NOT double-send.
	out2, err := c.replyDraftsActionOnWorkspace(humanCtx, "owner-1", "owner-1", "proj-1", "Crew/test-proj", "approve_draft", map[string]interface{}{"draft_id": saved.ID})
	if err != nil || out2.(apicontract.HeldReplyDraft).Status != apicontract.HeldReplyDraftStatusSent || execCalls != 1 {
		t.Fatalf("second approve must not re-send: out=%+v err=%v calls=%d", out2, err, execCalls)
	}

	// Mirrored Autopilot task should be settled (no Waiting/Draft/DraftTarget left, activity logged).
	mu.Lock()
	taskRaw := files["Crew/test-proj/db/project-tasks.json"]
	mu.Unlock()
	var tasks projectTaskList
	if err := json.Unmarshal([]byte(taskRaw), &tasks); err != nil || len(tasks.Tasks) != 1 {
		t.Fatalf("tasks = %s err=%v", taskRaw, err)
	}
	if tasks.Tasks[0].Waiting != "" || tasks.Tasks[0].DraftTarget != nil || len(tasks.Tasks[0].Activity) == 0 {
		t.Fatalf("expected settled Autopilot task, got %+v", tasks.Tasks[0])
	}

	// Dismiss draft flow.
	saved2, err := api.saveHeldReplyDraft(context.Background(), "owner-1", "Crew/test-proj", apicontract.HeldReplyDraft{
		ID:        "draft-test-2",
		ProjectID: "proj-1",
		SessionID: "sess-1",
		Source:    apicontract.ReplyWaitSourceSlack,
		Server:    "slack_c1",
		Tool:      "slack_send_message",
		TargetID:  "C0CHAN0001",
		Label:     "#dev-qa",
		Text:      "Skip me",
		Status:    apicontract.HeldReplyDraftStatusPending,
		CreatedAt: time.Now().Unix(),
	})
	if err != nil {
		t.Fatalf("saveHeldReplyDraft 2: %v", err)
	}
	dismissed, err := c.replyDraftsActionOnWorkspace(humanCtx, "owner-1", "owner-1", "proj-1", "Crew/test-proj", "dismiss_draft", map[string]interface{}{"draft_id": saved2.ID})
	if err != nil || dismissed.(apicontract.HeldReplyDraft).Status != apicontract.HeldReplyDraftStatusDismissed {
		t.Fatalf("dismissed = %+v err=%v", dismissed, err)
	}
}

func TestProjectTaskDismissClearsLinkedHeldDraft(t *testing.T) {
	api, _, _ := newTestReplyGateEnv(t, true)
	c := api.projectActions.conditionService()

	saved, err := api.saveHeldReplyDraft(context.Background(), "owner-1", "Crew/test-proj", apicontract.HeldReplyDraft{
		ID:        "draft-orphan-1",
		ProjectID: "proj-1",
		SessionID: "sess-1",
		Source:    apicontract.ReplyWaitSourceSlack,
		Server:    "slack_c1",
		Tool:      "slack_send_message",
		TargetID:  "C0CHAN0001",
		Label:     "#dev-qa",
		Text:      "Should be dismissed when task is dismissed",
		Status:    apicontract.HeldReplyDraftStatusPending,
		CreatedAt: time.Now().Unix(),
	})
	if err != nil {
		t.Fatalf("saveHeldReplyDraft: %v", err)
	}
	if saved.TaskID == "" {
		t.Fatalf("expected mirrored Autopilot task id, got %+v", saved)
	}

	base := productScheduleJob{
		UserID:        "owner-1",
		CrewOwner:     "owner-1",
		ProjectID:     "proj-1",
		WorkspacePath: "Crew/test-proj",
	}
	if _, err := c.projectTasksActionOnBase(context.Background(), "owner-1", base, "task_update", map[string]interface{}{
		"task_id":   saved.TaskID,
		"dismissed": true,
	}); err != nil {
		t.Fatalf("task_update dismissed: %v", err)
	}

	// Also verify moving a draft task directly to Done settles its held draft.
	saved2, err := api.saveHeldReplyDraft(context.Background(), "owner-1", "Crew/test-proj", apicontract.HeldReplyDraft{
		ID:        "draft-orphan-2",
		ProjectID: "proj-1",
		SessionID: "sess-1",
		Source:    apicontract.ReplyWaitSourceSlack,
		Server:    "slack_c1",
		Tool:      "slack_send_message",
		TargetID:  "C0CHAN0001",
		Label:     "#dev-qa",
		Text:      "Should be dismissed when task moves to Done",
		Status:    apicontract.HeldReplyDraftStatusPending,
		CreatedAt: time.Now().Unix(),
	})
	if err != nil || saved2.TaskID == "" {
		t.Fatalf("saveHeldReplyDraft 2: %+v err=%v", saved2, err)
	}
	if _, err := c.projectTasksActionOnBase(context.Background(), "owner-1", base, "task_update", map[string]interface{}{
		"task_id": saved2.TaskID,
		"step":    "Done",
	}); err != nil {
		t.Fatalf("task_update step Done: %v", err)
	}

	listOut, err := c.replyDraftsActionOnWorkspace(context.Background(), "owner-1", "owner-1", "proj-1", "Crew/test-proj", "list_drafts", map[string]interface{}{})
	if err != nil {
		t.Fatalf("list_drafts: %v", err)
	}
	drafts := listOut.(apicontract.HeldReplyDraftListResponse).Drafts
	if len(drafts) != 2 {
		t.Fatalf("expected 2 drafts, got %+v", drafts)
	}
	for _, d := range drafts {
		if d.Status != apicontract.HeldReplyDraftStatusDismissed {
			t.Fatalf("expected linked held draft %s to be dismissed, got %+v", d.ID, d)
		}
	}
}

func TestHeldReplyDraftSignalsSessionNeedsUserInput(t *testing.T) {
	api, _, _ := newTestReplyGateEnv(t, false)
	c := api.projectActions.conditionService()
	sessionID := "session-draft-waiting-indicator"
	t.Cleanup(func() {
		syncPendingReplyDraftsFromDoc(replyDraftStoreDoc{}, sessionID)
	})

	if waiting, _, _, _ := api.deriveSessionUserInputState(sessionID); waiting {
		t.Fatal("session without pending drafts should not wait for user")
	}

	d1, err := api.saveHeldReplyDraft(context.Background(), "owner-1", "Crew/test-proj", apicontract.HeldReplyDraft{
		ID:        "draft-wait-1",
		ProjectID: "proj-1",
		SessionID: sessionID,
		Source:    apicontract.ReplyWaitSourceSlack,
		Server:    "slack_c1",
		Tool:      "slack_send_message",
		TargetID:  "U0PERSON01",
		Label:     "Teammate Two",
		Text:      "Checking now",
		Status:    apicontract.HeldReplyDraftStatusPending,
		CreatedAt: time.Now().Unix(),
	})
	if err != nil {
		t.Fatalf("saveHeldReplyDraft: %v", err)
	}

	waiting, source, _, msg := api.deriveSessionUserInputState(sessionID)
	if !waiting || source != "held_reply_draft" || !strings.Contains(msg, "Teammate Two") {
		t.Fatalf("expected waiting=true source=held_reply_draft for Teammate Two, got waiting=%t source=%q msg=%q", waiting, source, msg)
	}

	// Dismissing the draft clears waiting_for_user immediately.
	humanCtx := withReplyDraftDirectHTTP(context.Background())
	if _, err := c.replyDraftsActionOnWorkspace(humanCtx, "owner-1", "owner-1", "proj-1", "Crew/test-proj", "dismiss_draft", map[string]interface{}{"draft_id": d1.ID}); err != nil {
		t.Fatalf("dismiss_draft: %v", err)
	}
	if waiting, _, _, _ := api.deriveSessionUserInputState(sessionID); waiting {
		t.Fatal("session should stop waiting after draft is dismissed")
	}

	// Raw Slack user IDs fall back to human wording instead of leaking raw IDs when lookup is unavailable.
	if got := api.resolveSlackDraftLabel(context.Background(), "owner-1", sessionID, "", "U0PERSON01", "U0PERSON01"); got != "a direct message" {
		t.Fatalf("resolveSlackDraftLabel raw ID fallback = %q, want a direct message", got)
	}
	if got := api.resolveSlackDraftLabel(context.Background(), "owner-1", sessionID, "", "U0PERSON01", "Teammate Two"); got != "Teammate Two" {
		t.Fatalf("resolveSlackDraftLabel resolved name = %q, want Teammate Two", got)
	}
}

func TestOutboundReplySendGateScheduleAndMCPExecutePaths(t *testing.T) {
	// Single source of truth: slack_schedule_message and slack_post_message are outbound Slack sends,
	// while slack_send_message_draft (UI draft only) is not.
	for _, tool := range []string{"slack_schedule_message", "slack_c-123__slack_schedule_message", "slack_post_message"} {
		if spec, ok := classifyOutboundCommTool(tool, tool); !ok || spec.isReaction || spec.source != apicontract.ReplyWaitSourceSlack {
			t.Fatalf("expected %q to classify as Slack outbound send, got %+v %v", tool, spec, ok)
		}
	}
	if _, ok := classifyOutboundCommTool("slack_send_message_draft", "slack_send_message_draft"); ok {
		t.Fatal("slack_send_message_draft must not be classified as an outbound send")
	}

	api, files, mu := newTestReplyGateEnv(t, true)
	sessionID := "session-schedule-gate-test"
	defer clearSessionReplyGate(sessionID)

	// 1. POST /api/mcp/execute: Observe mode blocks slack_schedule_message and never calls next.
	setSessionReplyGate(sessionID, sessionReplyGate{
		ProjectID:     "proj-1",
		WorkspacePath: "Crew/test-proj",
		UserID:        "owner-1",
		WatchID:       "cond-sched",
		Source:        conditiontrigger.ReplySourceSlack,
		ConnectionID:  "slack_c1",
		TargetID:      "C0CHAN0001",
		Label:         "#ops",
		Mode:          conditiontrigger.ReplyModeObserve,
	})
	nextCalled := false
	guarded := api.guardMCPExecuteReplyGate(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	})

	schedPayload := `{"server":"slack_c1","tool":"slack_c1__slack_schedule_message","session_id":"` + sessionID + `","args":{"channel_id":"C0CHAN0001","message":"Scheduled ping","post_at":1893456000}}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/mcp/execute", strings.NewReader(schedPayload))
	guarded(rec, req)
	if nextCalled {
		t.Fatal("Observe mode must block slack_schedule_message on /api/mcp/execute before next runs")
	}
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "reply_policy_observe") {
		t.Fatalf("Observe /api/mcp/execute = %d %s", rec.Code, rec.Body.String())
	}

	// Non-communication tool passes through /api/mcp/execute with its request body preserved.
	workPayload := `{"server":"notion","tool":"notion_create_page","session_id":"` + sessionID + `","args":{"title":"Note"}}`
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/mcp/execute", strings.NewReader(workPayload))
	guarded(rec, req)
	if !nextCalled || rec.Code != http.StatusOK || rec.Body.String() != workPayload {
		t.Fatalf("non-comm tool on /api/mcp/execute = next=%v code=%d body=%q", nextCalled, rec.Code, rec.Body.String())
	}

	// 2. call_mcp_tool bridge: Observe blocks with error; Draft holds as durable draft preserving post_at.
	if _, handled, err := api.checkMCPCallToolReplyGate(context.Background(), sessionID, "slack_c1", "slack_c1", "slack_schedule_message", "slack_schedule_message", map[string]any{
		"channel_id": "C0CHAN0001",
		"message":    "Scheduled via call_mcp_tool",
		"post_at":    1893456000,
	}); !handled || err == nil || !strings.Contains(err.Error(), "Observe only") {
		t.Fatalf("Observe call_mcp_tool = handled=%v err=%v", handled, err)
	}

	setSessionReplyGate(sessionID, sessionReplyGate{
		ProjectID:     "proj-1",
		WorkspacePath: "Crew/test-proj",
		UserID:        "owner-1",
		WatchID:       "cond-sched",
		Source:        conditiontrigger.ReplySourceSlack,
		ConnectionID:  "slack_c1",
		TargetID:      "C0CHAN0001",
		ThreadID:      "1796284443.679519",
		Label:         "#ops",
		Mode:          conditiontrigger.ReplyModeDraft,
	})
	nextCalled = false
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/mcp/execute", strings.NewReader(schedPayload))
	guarded(rec, req)
	if nextCalled || rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"held_as_draft":true`) {
		t.Fatalf("Draft /api/mcp/execute = next=%v code=%d body=%s", nextCalled, rec.Code, rec.Body.String())
	}

	res, handled, err := api.checkMCPCallToolReplyGate(context.Background(), sessionID, "slack_c1", "slack_c1", "slack_schedule_message", "slack_schedule_message", map[string]any{
		"channel_id": "C0CHAN0001",
		"thread_ts":  "1796284443.679519",
		"message":    "Scheduled via call_mcp_tool",
		"post_at":    1893456000,
	})
	if !handled || err != nil || !strings.Contains(res, "Held as a Draft") {
		t.Fatalf("Draft call_mcp_tool = handled=%v err=%v res=%q", handled, err, res)
	}

	mu.Lock()
	draftRaw := files["Crew/test-proj/db/reply-drafts.json"]
	mu.Unlock()
	var doc replyDraftStoreDoc
	if err := json.Unmarshal([]byte(draftRaw), &doc); err != nil || len(doc.Drafts) != 2 {
		t.Fatalf("saved drafts = %s err=%v", draftRaw, err)
	}
	last := doc.Drafts[1]
	if last.Tool != "slack_schedule_message" || last.Text != "Scheduled via call_mcp_tool" || last.Arguments["post_at"] == nil {
		t.Fatalf("unexpected held schedule draft: %+v", last)
	}
}
