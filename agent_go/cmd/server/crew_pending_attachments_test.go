package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

// PLAT-746-828: an upload made by someone else, or in another Crew/tab/session, must not become an attachment to this
// person's message. The message may arrive before its plan: the composer sends as soon as it has the file's hash.
func TestPendingChatAttachmentRequiresSameCallerProjectConversationAndSession(t *testing.T) {
	hash := strings.Repeat("a", 64)
	conversation := "project-example:chat:side"
	req := QueryRequest{AgentProfileID: crewProfileID, AgentProfileConversationKey: conversation, Query: "", PendingAttachments: []pendingChatAttachment{{Hash: hash, Name: "ignored-client-path"}}}
	key := pendingAttachmentKey("person", "session", req, hash)
	api := &StreamingAPI{}
	if err := api.validatePendingChatAttachments("person", "session", req); err != nil {
		t.Fatal(err)
	}
	api.planPendingChatUpload(key)
	api.finishPendingChatUpload(key, "Crew/example/uploads/image.png", 100)
	for _, tc := range []struct{ name, user, session, conversation string }{
		{"other person", "other", "session", conversation},
		{"other project", "person", "session", "other-project:chat:side"},
		{"other tab", "person", "session", "project-example:chat:another"},
		{"other session", "person", "another", conversation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := req
			input.AgentProfileConversationKey = tc.conversation
			input.PendingAttachments = []pendingChatAttachment{{Hash: hash}}
			_ = api.validatePendingChatAttachments(tc.user, tc.session, input)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			if err := api.resolvePendingChatAttachments(ctx, tc.user, tc.session, &input); err == nil || strings.Contains(input.Query, "image.png") {
				t.Fatalf("received an upload outside its conversation identity: %v %q", err, input.Query)
			}
		})
	}
	// Only the authorized writer's committed path reaches the prompt, not Name. A screenshot may be sent without a
	// caption (PLAT-746-938).
	if err := api.resolvePendingChatAttachments(context.Background(), "person", "session", &req); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(req.Query, "Crew/example/uploads/image.png") || strings.Contains(req.Query, "ignored-client-path") || len(req.PendingAttachments) != 0 {
		t.Fatalf("wrong resolved request: %#v", req)
	}
}

func TestUnfinishedAttachmentCancellationNeverSendsTextAlone(t *testing.T) {
	req := QueryRequest{AgentProfileID: crewProfileID, AgentProfileConversationKey: "project-example:chat:side", Query: "Read the image", PendingAttachments: []pendingChatAttachment{{Hash: strings.Repeat("a", 64)}}}
	api := &StreamingAPI{}
	api.planPendingChatUpload(pendingAttachmentKey("person", "session", req, req.PendingAttachments[0].Hash))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := api.resolvePendingChatAttachments(ctx, "person", "session", &req); err == nil {
		t.Fatal("unfinished attachment did not refuse delivery")
	}
	if req.Query != "Read the image" || len(req.PendingAttachments) != 1 {
		t.Fatal("failed upload consumed or partially modified the message")
	}
	other := req
	other.PendingAttachments = []pendingChatAttachment{{Hash: strings.Repeat("b", 64)}}
	if pendingAttachmentSubmissionQuery(req) == pendingAttachmentSubmissionQuery(other) {
		t.Fatal("submission identity ignored different attachments")
	}
}

// Reviewer follow-up: a failed write refuses promptly, and a new plan can retry.
func TestFailedPendingAttachmentRefusesImmediatelyAndCanBePlannedAgain(t *testing.T) {
	api := &StreamingAPI{}
	req := QueryRequest{AgentProfileID: crewProfileID, AgentProfileConversationKey: "project-example:chat:side", Query: "Read image", PendingAttachments: []pendingChatAttachment{{Hash: strings.Repeat("a", 64)}}}
	key := pendingAttachmentKey("person", "session", req, req.PendingAttachments[0].Hash)
	api.planPendingChatUpload(key)
	entry, err := api.pendingChatUpload(key)
	if err != nil {
		t.Fatal(err)
	}
	api.failPendingChatUpload(key)
	select {
	case <-entry.Ready:
	default:
		t.Fatal("failed file did not wake its waiting message")
	}
	if err := api.validatePendingChatAttachments("person", "session", req); err == nil {
		t.Fatal("failed upload accepted")
	}
	api.planPendingChatUpload(key)
	api.finishPendingChatUpload(key, "Crew/example/uploads/retry.png", 100)
	if err := api.resolvePendingChatAttachments(context.Background(), "person", "session", &req); err != nil {
		t.Fatal(err)
	}
}

// PR2048 review: queue replay must retain the accepted optimistic/submission ID.
func TestPendingAttachmentReplayRetainsSubmissionFingerprintAndAllowsClaimedSteer(t *testing.T) {
	user := GetDefaultUserID()
	req := QueryRequest{AgentProfileID: crewProfileID, AgentProfileConversationKey: "project-example:chat:side", Query: "Read image", PendingAttachments: []pendingChatAttachment{{Hash: strings.Repeat("a", 64)}}}
	turn := queuedConversationTurn{ID: "turn", SubmissionID: "submission", UserID: user, SessionID: "chat", Request: req, Principal: queuedPrincipalFromContext(internalBotRequestContext(context.Background(), user, nil))}
	ctx, err := (&StreamingAPI{}).queuedConversationTurnContext(turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	submitted := ctx.Value(chatSubmissionContextKey{}).(chatSubmissionContext)
	if submitted.Message != pendingAttachmentSubmissionQuery(req) || submitted.ID != queuedTurnDisplayID(turn) {
		t.Fatal("queue replay no longer matches the admitted submission")
	}
	if !shouldQueuePendingAttachments(context.Background(), req) {
		t.Fatal("new upload message bypasses durable admission")
	}
	if shouldQueuePendingAttachments(withConversationTurnQueueExecution(ctx), req) || shouldQueuePendingAttachments(context.WithValue(ctx, queuedMessageSteerKey{}, true), req) {
		t.Fatal("claimed delivery would be sent back into queue admission")
	}
}

// PR2048 review: recalling a completed queued upload must restore its image,
// not only its text. Incomplete uploads cannot be removed for editing yet.
func TestPendingAttachmentRecallProjectsOnlyReadyPathsForSameConversation(t *testing.T) {
	api := &StreamingAPI{}
	req := QueryRequest{AgentProfileID: crewProfileID, AgentProfileConversationKey: "project-example:chat:side", Query: "Read image", PendingAttachments: []pendingChatAttachment{{Hash: strings.Repeat("a", 64)}}}
	turn := queuedConversationTurn{ID: "turn", UserID: "person", SessionID: "chat", Request: req}
	key := pendingAttachmentKey(turn.UserID, turn.SessionID, req, req.PendingAttachments[0].Hash)
	api.planPendingChatUpload(key)
	rows := []PendingQueuedMessage{{MessageID: turn.ID, Content: req.Query}}
	api.projectPendingChatAttachments(turn.UserID, turn.SessionID, []queuedConversationTurn{turn}, rows)
	if !rows[0].AttachmentPending || len(rows[0].AttachmentPaths) != 0 {
		t.Fatal("incomplete attachment can be recalled without its file")
	}
	api.finishPendingChatUpload(key, "Crew/example/uploads/image.png", 100)
	rows = []PendingQueuedMessage{{MessageID: turn.ID, Content: req.Query}}
	api.projectPendingChatAttachments(turn.UserID, turn.SessionID, []queuedConversationTurn{turn}, rows)
	if rows[0].AttachmentPending || len(rows[0].AttachmentPaths) != 1 || rows[0].AttachmentPaths[0] != "Crew/example/uploads/image.png" {
		t.Fatal("completed queued image was lost on recall")
	}
	rows = []PendingQueuedMessage{{MessageID: turn.ID}}
	api.projectPendingChatAttachments("other", turn.SessionID, []queuedConversationTurn{turn}, rows)
	if len(rows[0].AttachmentPaths) != 0 {
		t.Fatal("queued attachment path crossed people")
	}
}

// PLAT-746-938: normal profile chat must preserve the pending-only request,
// accept it before bytes commit, and deliver no partial text while it waits.
func TestCrewProfilePendingOnlyUploadWaitsForCommittedFile(t *testing.T) {
	input := AgentProfileChatRequest{PendingAttachments: []pendingChatAttachment{{Hash: strings.Repeat("c", 64), Name: "image.png"}}}
	req, err := queryRequestForAgentProfileChat(routeTestProfile(crewProfileID, true, ""), input, ProductConversationRecord{ConversationKey: "example:chat:side", SessionID: "session", WorkspacePath: "Crew/example"})
	if err != nil {
		t.Fatal(err)
	}
	if len(req.PendingAttachments) != 1 || req.Query != "" {
		t.Fatalf("adapter dropped the attachment: %#v", req.PendingAttachments)
	}
	api := &StreamingAPI{}
	key := pendingAttachmentKey("person", "session", req, input.PendingAttachments[0].Hash)
	api.planPendingChatUpload(key)
	if err := api.validatePendingChatAttachments("person", "session", req); err != nil {
		t.Fatal(err)
	}
	if !shouldQueuePendingAttachments(context.Background(), req) {
		t.Fatal("upload was not accepted for durable waiting")
	}
	done := make(chan error, 1)
	go func() { done <- api.resolvePendingChatAttachments(context.Background(), "person", "session", &req) }()
	select {
	case err := <-done:
		t.Fatalf("dispatch completed before upload: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	api.finishPendingChatUpload(key, "Crew/example/uploads/image.png", 100)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("committed upload did not wake dispatch")
	}
	if !strings.Contains(req.Query, "Crew/example/uploads/image.png") || len(req.PendingAttachments) != 0 {
		t.Fatal("attachment was not resolved")
	}
}

// #6857: a queued message with a pending image upload must keep its original
// browser client_message_id when replayed after the upload finishes, so the
// durable user_message replaces the provisional bubble instead of leaving a
// duplicate stuck at the bottom of the chat.
func TestPendingAttachmentReplayPreservesClientMessageIDAfterUploadCompletes(t *testing.T) {
	api := &StreamingAPI{}
	user := GetDefaultUserID()
	hash := strings.Repeat("d", 64)
	req := QueryRequest{
		AgentProfileID:              crewProfileID,
		AgentProfileConversationKey: "project-example:chat:side",
		Query:                       "Explain this screenshot",
		PendingAttachments:          []pendingChatAttachment{{Hash: hash, Name: "shot.png"}},
	}
	key := pendingAttachmentKey(user, "chat-1", req, hash)
	api.planPendingChatUpload(key)

	// Upload finishes while the message waits in the turn queue.
	api.finishPendingChatUpload(key, "Crew/example/uploads/shot.png", 2048)

	turn := queuedConversationTurn{
		ID:           "turn-1",
		SubmissionID: "browser-sub-123",
		UserID:       user,
		SessionID:    "chat-1",
		Request:      req,
		Principal:    queuedPrincipalFromContext(internalBotRequestContext(context.Background(), user, nil)),
	}
	ctx, err := api.queuedConversationTurnContext(turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx = withConversationTurnQueueExecution(ctx)

	// Replay path: beginChatSubmission runs before bindReadyChatAttachments.
	replayReq := req
	httpReq := httptest.NewRequest(http.MethodPost, "/api/query", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	_, nextReq, finish, ok := api.beginChatSubmission(w, httpReq, "chat-1", "Crew/example", pendingAttachmentSubmissionQuery(replayReq))
	if !ok {
		t.Fatal("queued replay submission was not accepted")
	}
	defer finish()
	boundCtx := api.bindReadyChatAttachments(nextReq.Context(), user, "chat-1", &replayReq)
	if got := clientMessageIDFromContext(boundCtx); got != "browser-sub-123" {
		t.Fatalf("client_message_id = %q, want %q", got, "browser-sub-123")
	}
	if len(replayReq.PendingAttachments) != 0 || !strings.Contains(replayReq.Query, "Crew/example/uploads/shot.png") {
		t.Fatalf("expected ready attachment to be bound into query, got pending=%d query=%q", len(replayReq.PendingAttachments), replayReq.Query)
	}
	if refs := admittedChatAttachmentsFromContext(boundCtx); len(refs) != 1 || refs[0].Path != "Crew/example/uploads/shot.png" {
		t.Fatalf("expected admitted attachment in context, got %#v", refs)
	}

	// Defense-in-depth: even if req.Query was enriched before beginChatSubmission,
	// a queued execution keeps its admitted client_message_id instead of minting a random UUID.
	enrichedReq := httptest.NewRequest(http.MethodPost, "/api/query", nil).WithContext(ctx)
	_, enrichedNext, finishEnriched, ok := api.beginChatSubmission(httptest.NewRecorder(), enrichedReq, "chat-1", "Crew/example", replayReq.Query)
	if !ok {
		t.Fatal("enriched queued replay submission was not accepted")
	}
	defer finishEnriched()
	if got := clientMessageIDFromContext(enrichedNext.Context()); got != "browser-sub-123" {
		t.Fatalf("enriched queued replay lost client_message_id: got %q, want %q", got, "browser-sub-123")
	}
}

// #6857: batched queued messages delivered via live input must retain
// combined_client_message_ids so every provisional bubble in the batch reconciles.
func TestLiveInputBatchPreservesCombinedClientMessageIDs(t *testing.T) {
	store := events.NewEventStore(100)
	api := &StreamingAPI{eventStore: store}
	attribution := map[string]interface{}{
		"source":                      "queued_batch",
		"combined_client_message_ids": []string{"sub-1", "sub-2"},
		"display_content":             "combined",
	}
	api.recordAttributedCodingAgentUserMessageAt(time.Now(), "sess-batch", "combined", "unknown-provider", "msg-1", "queued_for_injection", "sub-1", attribution)
	recorded := store.GetAllEventsRaw("sess-batch")
	if len(recorded) != 1 {
		t.Fatalf("expected 1 recorded user_message, got %d", len(recorded))
	}
	msg, ok := recorded[0].Data.Data.(*unifiedevents.UserMessageEvent)
	if !ok {
		t.Fatalf("expected UserMessageEvent, got %T", recorded[0].Data.Data)
	}
	ids, ok := msg.Metadata["combined_client_message_ids"].([]string)
	if !ok || len(ids) != 2 || ids[0] != "sub-1" || ids[1] != "sub-2" {
		t.Fatalf("expected combined_client_message_ids=[sub-1 sub-2], got %#v", msg.Metadata["combined_client_message_ids"])
	}
}
