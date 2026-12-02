package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	mcpagent "github.com/manishiitg/mcpagent/agent"
	agentevents "github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/musecli"
)

func seedMultiTurnForkSource(t *testing.T, f *externalToolsFixture, parent ProductConversationRecord, journal *storeevents.SQLiteEventJournal) (ev1, ev2, ev3 string) {
	t.Helper()
	private, ok := resolveLocalWorkflowDir(parent.WorkspacePath)
	if !ok {
		t.Fatal("missing private history root")
	}
	historyFile := filepath.Join(private, "builder", "conversation", time.Now().Format("2006-01-02"), chatHistoryConversationFileName(parent.SessionID))
	if err := os.MkdirAll(filepath.Dir(historyFile), 0700); err != nil {
		t.Fatal(err)
	}
	history := `{"session_id":"` + parent.SessionID + `","conversation_history":[
		{"Role":"system","Parts":[{"Text":"system instructions"}]},
		{"Role":"human","Parts":[{"Text":"First question"}]},
		{"Role":"ai","Parts":[{"Text":"First reply"}]},
		{"Role":"human","Parts":[{"Text":"Second question"}]},
		{"Role":"ai","Parts":[{"Text":"Second reply"}]},
		{"Role":"human","Parts":[{"Text":"Second question"}]},
		{"Role":"ai","Parts":[{"Text":"Third reply"}]}
	]}`
	if err := os.WriteFile(historyFile, []byte(history), 0600); err != nil {
		t.Fatal(err)
	}
	f.api.eventStore.SetSessionOwner(parent.SessionID, "owner")
	if err := f.api.eventStore.SetSessionPersistenceClass(parent.SessionID, storeevents.SessionPersistenceInteractiveChat); err != nil {
		t.Fatal(err)
	}
	appendEvent := func(id, typ, content string, seq int64) {
		var data *agentevents.AgentEvent
		if typ == "user_message" {
			data = agentevents.NewAgentEvent(&agentevents.UserMessageEvent{Content: content, Role: "user"})
		} else {
			completion := agentevents.NewUnifiedCompletionEvent("coding_agent", "retained", "", content, "completed", 0, 1)
			data = &agentevents.AgentEvent{Type: agentevents.EventType(typ), Data: completion}
		}
		ev := storeevents.Event{
			ID:        id,
			SessionID: parent.SessionID,
			Type:      typ,
			Sequence:  seq,
			Timestamp: time.Now().UTC(),
			Data:      data,
		}
		if _, _, err := journal.Append(parent.SessionID, ev); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}
	appendEvent("u-1", "user_message", "First question", 1)
	appendEvent("a-1", "unified_completion", "First reply", 2)
	appendEvent("u-2", "user_message", "Second question", 3)
	appendEvent("a-2", "unified_completion", "Second reply", 4)
	appendEvent("u-3", "user_message", "Second question", 5)
	appendEvent("a-3", "unified_completion", "Third reply", 6)
	return "u-1", "u-2", "u-3"
}

func TestForkFromPointTruncatesThroughChosenTurnAndKeepsSourceIntact(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "claude-code")
	f, _ := newExternalCrewCommandFixture(t)
	journal, err := storeevents.OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "events.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	f.api.eventStore = storeevents.NewEventStore(100)
	defer f.api.eventStore.Stop()
	f.api.eventStore.SetDurableJournal(journal)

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
	_, ev2, ev3 := seedMultiTurnForkSource(t, f, parent, journal)

	claims := crewWriter("owner")
	claims.AccessToken.CrewIDs = []string{"team"}
	claims.AccessToken.AllCrews = false
	req := httptest.NewRequest("POST", "/", nil).WithContext(context.WithValue(t.Context(), UserContextKey, claims))

	// Fork from turn 2 (even though turn 3 has the same prompt text): keeps turns 1 & 2 + their replies, drops turn 3.
	status, body := scheduleHandler(req, f.api.handleForkCrewChat, "POST", "/api/agent-profiles/work/conversation/fork", map[string]string{"id": "work"}, nil, map[string]any{
		"conversation_key": parent.ConversationKey,
		"up_to_event_id":   ev2,
	})
	if status != 200 {
		t.Fatalf("fork from turn 2 failed: %d %s", status, body)
	}
	var forkResp struct {
		SessionID   string `json:"session_id"`
		UpToEventID string `json:"up_to_event_id"`
		Truncated   bool   `json:"truncated"`
		Next        string `json:"next"`
	}
	if err := json.Unmarshal(body, &forkResp); err != nil {
		t.Fatal(err)
	}
	if forkResp.UpToEventID != ev2 || !forkResp.Truncated || !strings.Contains(forkResp.Next, "Forked from that point") {
		t.Fatalf("unexpected fork response: %+v", forkResp)
	}

	rawFork, err := ReadChatHistoryConversation("owner", forkResp.SessionID, parent.WorkspacePath)
	if err != nil {
		t.Fatalf("read forked history: %v", err)
	}
	var forked struct {
		History []llmtypes.MessageContent `json:"conversation_history"`
	}
	if err := json.Unmarshal(rawFork, &forked); err != nil {
		t.Fatal(err)
	}
	// system + turn 1 (human+ai) + turn 2 (human+ai) = 5 rows; turn 3 must not be present.
	if len(forked.History) != 5 {
		t.Fatalf("want 5 kept history rows through turn 2, got %d: %+v", len(forked.History), forked.History)
	}
	if historyText(forked.History[4]) != "Second reply" {
		t.Fatalf("last kept row should be turn 2's reply, got %q", historyText(forked.History[4]))
	}
	// Forked durable journal should also contain only turns 1 and 2 plus the chat_forked marker.
	page, err := journal.ReadPage(forkResp.SessionID, storeevents.DurableEventPageOptions{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 5 {
		t.Fatalf("want 4 dialogue rows + chat_forked marker, got %d", len(page.Events))
	}
	// Source history must remain untouched (all 7 rows).
	rawSource, err := ReadChatHistoryConversation("owner", parent.SessionID, parent.WorkspacePath)
	if err != nil {
		t.Fatal(err)
	}
	var sourceHist struct {
		History []llmtypes.MessageContent `json:"conversation_history"`
	}
	if err := json.Unmarshal(rawSource, &sourceHist); err != nil || len(sourceHist.History) != 7 {
		t.Fatalf("source history mutated: len=%d err=%v", len(sourceHist.History), err)
	}

	// Forking from the latest turn (turn 3) keeps the full history without truncating.
	status, body = scheduleHandler(req, f.api.handleForkCrewChat, "POST", "/api/agent-profiles/work/conversation/fork", map[string]string{"id": "work"}, nil, map[string]any{
		"conversation_key": parent.ConversationKey,
		"up_to_event_id":   ev3,
	})
	if status != 200 {
		t.Fatalf("fork from latest turn failed: %d %s", status, body)
	}
	var latestResp struct {
		SessionID string `json:"session_id"`
		Truncated bool   `json:"truncated"`
	}
	if err := json.Unmarshal(body, &latestResp); err != nil {
		t.Fatal(err)
	}
	if latestResp.Truncated {
		t.Fatal("forking from the latest turn should not mark truncated=true")
	}
	rawLatest, err := ReadChatHistoryConversation("owner", latestResp.SessionID, parent.WorkspacePath)
	if err != nil {
		t.Fatal(err)
	}
	var latestHist struct {
		History []llmtypes.MessageContent `json:"conversation_history"`
	}
	if err := json.Unmarshal(rawLatest, &latestHist); err != nil || len(latestHist.History) != 7 {
		t.Fatalf("want full 7 history rows when forking from latest turn, got %d", len(latestHist.History))
	}

	// Unknown event_id refuses with 404.
	status, _ = scheduleHandler(req, f.api.handleForkCrewChat, "POST", "/api/agent-profiles/work/conversation/fork", map[string]string{"id": "work"}, nil, map[string]any{
		"conversation_key": parent.ConversationKey,
		"up_to_event_id":   "missing-event-id",
	})
	if status != 404 {
		t.Fatalf("expected 404 for unknown up_to_event_id, got %d", status)
	}

	// Combining up_to_event_id with side_question refuses with 400.
	status, _ = scheduleHandler(req, f.api.handleForkCrewChat, "POST", "/api/agent-profiles/work/conversation/fork", map[string]string{"id": "work"}, nil, map[string]any{
		"conversation_key": parent.ConversationKey,
		"up_to_event_id":   ev2,
		"side_question":    "quick check?",
	})
	if status != 400 {
		t.Fatalf("expected 400 for up_to_event_id + side_question, got %d", status)
	}
}

func TestForkFromPointMuseNativeCutDoesNotMutateSource(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})
	profile, err := f.api.agentProfiles.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, _, err := resolveConversationBindingForUser(ctx, "owner", profile, "team:chat:muse-src")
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
	origRuntime := ChatHistoryAgentRuntime{
		Provider:          "muse-cli",
		ExternalSessionID: "muse-orig-1",
		ResumeSupported:   true,
		AgentSessionHandle: &mcpagent.AgentSessionHandle{
			Provider: llmtypes.CodingProviderSessionHandle{
				Provider:        "muse-cli",
				Transport:       llmtypes.CodingProviderTransportMSP,
				NativeSessionID: "muse-orig-1",
			},
		},
	}
	raw, _ := json.Marshal(map[string]any{
		"session_id":           parent.SessionID,
		"conversation_history": []any{},
		"runtime":              origRuntime,
	})
	if err := os.WriteFile(historyFile, raw, 0600); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("POST", "/", nil).WithContext(ctx)
	dest := ProductConversationRecord{SessionID: "muse-fork-1", Provider: "muse-cli", WorkspacePath: parent.WorkspacePath}
	got, err := f.api.forkCrewNativeRuntimeCut(req, parent, dest, forkCutPoint{
		truncated:  true,
		cutText:    "Second question",
		cutFromEnd: 1,
	})
	if err != nil || got == nil {
		t.Fatalf("muse native cut fork failed: runtime=%+v err=%v", got, err)
	}
	wantID := musecli.MuseRewindResumeID("muse-orig-1", "Second question", 1)
	if got.ExternalSessionID != wantID || got.AgentSessionHandle.Provider.NativeSessionID != wantID {
		t.Fatalf("got native id %q, want %q", got.ExternalSessionID, wantID)
	}
}
