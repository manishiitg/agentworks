package server

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	agentevents "github.com/manishiitg/mcpagent/events"
)

// /btw: the side question's copy is hidden from the tab strip and agent lists,
// is named after its question and is told to answer without changing anything.
func TestBtwSideQuestionCopyIsHiddenAndReadOnly(t *testing.T) {
	key := "proj" + codeChatSideMarker + btwChatPrefix + "1234"
	if !isBtwConversationKey(key) || !hiddenFromTabStrip(key) {
		t.Fatalf("a side-question copy must be hidden from the tab strip: %q", key)
	}
	if hiddenFromTabStrip("proj"+codeChatSideMarker+"fork-1234") || isBtwConversationKey("proj"+codeChatSideMarker+"fork-1234") {
		t.Fatal("an ordinary fork stays visible")
	}
	name := btwChatName("  is the   Batch B retry change safe if the gateway restarts mid-call and the bridge is reconnecting?  ")
	if !strings.HasPrefix(name, "btw: is the Batch B retry") || !strings.HasSuffix(name, "…") || len([]rune(name)) > btwNameMaxRunes+6 {
		t.Fatalf("name = %q", name)
	}
	note := btwFirstTurnNote("MCP Review")
	for _, want := range []string{"Side question", "does not see this question", "do not edit files"} {
		if !strings.Contains(note, want) {
			t.Fatalf("note misses %q: %s", want, note)
		}
	}
}

// #7377: when a review (or /btw) turn fails before producing an assistant reply, btwQuestionState
// surfaces the recorded failure reason instead of swallowing it behind "ended without an answer."
func TestBtwQuestionStateSurfacesTurnFailure(t *testing.T) {
	journal, err := storeevents.OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "events.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	store := storeevents.NewEventStore(100)
	defer store.Stop()
	store.SetDurableJournal(journal)
	api := &StreamingAPI{eventStore: store}

	sessionID := "review-failed-session"
	now := time.Now().UTC()
	store.SetSessionOwner(sessionID, "owner")
	if err := store.SetSessionPersistenceClass(sessionID, storeevents.SessionPersistenceInteractiveChat); err != nil {
		t.Fatal(err)
	}
	store.AddEvent(sessionID, storeevents.Event{
		ID:        "ev-fork",
		Type:      "chat_forked",
		Timestamp: now,
		Data:      &agentevents.AgentEvent{Type: "chat_forked", Timestamp: now},
	})
	store.AddEvent(sessionID, storeevents.Event{
		ID:        "ev-user",
		Type:      "user_message",
		Timestamp: now.Add(time.Second),
		Data: &agentevents.AgentEvent{
			Type:      "user_message",
			Timestamp: now.Add(time.Second),
			Data:      &agentevents.UserMessageEvent{Content: "[Second-model review] Review the work."},
		},
	})

	tab := crewOwnerChat{
		OwnerID: "owner",
		Record: ProductConversationRecord{
			ConversationKey: "proj" + codeChatSideMarker + reviewChatPrefix + "1",
			SessionID:       sessionID,
			Provider:        "codex-cli",
			ModelID:         "gpt-6.1-sol",
		},
		Identity: ProductAgentIdentity{Name: "Review (gpt-6.1-sol): chat's work"},
	}

	// Without a failure event, falls back to the generic message.
	fallback := api.btwQuestionState(context.Background(), tab, "review")
	if fallback.Status != "failed" || fallback.Error != "The review ended without an answer." {
		t.Fatalf("fallback = %+v", fallback)
	}

	// With a recorded conversation_error event after the fork marker, surfaces the real error.
	wantErr := "selected LLM failed: codex-cli/gpt-6.1-sol [model_not_found]: codex-cli model not available: unknown provider for model gpt-6.1-sol (pick another model)"
	store.AddEvent(sessionID, storeevents.Event{
		ID:        "ev-err",
		Type:      "conversation_error",
		Timestamp: now.Add(2 * time.Second),
		Error:     wantErr,
		Data: &agentevents.AgentEvent{
			Type:      "conversation_error",
			Timestamp: now.Add(2 * time.Second),
			Data:      &agentevents.ConversationErrorEvent{Error: wantErr},
		},
	})
	got := api.btwQuestionState(context.Background(), tab, "review")
	if got.Status != "failed" || got.Error != wantErr {
		t.Fatalf("got status=%q error=%q, want %q", got.Status, got.Error, wantErr)
	}
	if got.ModelID != "gpt-6.1-sol" || got.Provider != "codex-cli" {
		t.Fatalf("got provider=%q model=%q", got.Provider, got.ModelID)
	}
}
