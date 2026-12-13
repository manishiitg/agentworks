package server

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/chatlog"
)

func TestReadCodeChatTranscriptSnapshotSingleDecodeEventsParity(t *testing.T) {
	docsRoot := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docsRoot)
	sessionID := "shared-agent-single-decode"
	convPath := filepath.Join(docsRoot, "_users", "default", "chat_history", "2026-12-13", chatHistoryConversationFileName(sessionID))
	raw := []byte(`{
		"session_id": "shared-agent-single-decode",
		"updated_at": "2026-12-13T10:00:00Z",
		"conversation_history": [{"Role":"human","Parts":[{"Text":"big history"}]}],
		"ui_events": [
			{"sequence": 1, "type": "user_message", "timestamp": "2026-12-13T10:00:00Z", "data": {"data": {"content": "ask 1", "metadata": {"turn_id": "t1", "sender_user_id": "alice", "source": "agent_message", "display_content": "ask 1", "sender_label": "Alice"}}}},
			{"sequence": 2, "type": "tool_call_start", "timestamp": "2026-12-13T10:00:01Z", "data": {"data": {"tool_name": "read_file", "metadata": {"turn_id": "t1"}}}},
			{"sequence": 3, "type": "user_message", "timestamp": "2026-12-13T10:00:02Z", "data": {"data": {"content": "other user", "metadata": {"turn_id": "t2", "sender_user_id": "bob", "source": "agent_message", "display_content": "other user", "sender_label": "Bob"}}}},
			{"sequence": 4, "type": "unified_completion", "timestamp": "2026-12-13T10:00:03Z", "data": {"data": {"final_result": "answer for alice", "metadata": {"turn_id": "t1"}}}}
		]
	}`)
	if err := chatlog.Save(convPath, raw); err != nil {
		t.Fatalf("chatlog.Save: %v", err)
	}

	// Verify single-read snapshot matches the old 3-read path (codeChatTranscript + senderTurnEvents).
	oldAfter, oldLast, err := codeChatTranscript(context.Background(), "default", sessionID, "", 1, 0)
	if err != nil {
		t.Fatalf("codeChatTranscript(after=1): %v", err)
	}
	oldAll, _, err := codeChatTranscript(context.Background(), "default", sessionID, "", 0, 0)
	if err != nil {
		t.Fatalf("codeChatTranscript(after=0): %v", err)
	}
	oldTurns := map[string]bool{}
	for _, it := range senderOwnTurns(oldAll, "alice") {
		oldTurns[it.Turn] = true
	}
	oldEvents, err := senderTurnEvents("default", sessionID, "", 1, oldTurns)
	if err != nil {
		t.Fatalf("senderTurnEvents: %v", err)
	}

	snap, err := readCodeChatTranscriptSnapshot("default", sessionID, "", 1, true)
	if err != nil {
		t.Fatalf("readCodeChatTranscriptSnapshot: %v", err)
	}
	if snap.last != oldLast {
		t.Fatalf("last = %d, want %d", snap.last, oldLast)
	}
	if !reflect.DeepEqual(snap.itemsAfter, oldAfter) {
		t.Fatalf("itemsAfter mismatch:\ngot:  %+v\nwant: %+v", snap.itemsAfter, oldAfter)
	}
	if !reflect.DeepEqual(snap.allItems, oldAll) {
		t.Fatalf("allItems mismatch:\ngot:  %+v\nwant: %+v", snap.allItems, oldAll)
	}
	newTurns := map[string]bool{}
	for _, it := range senderOwnTurns(snap.allItems, "alice") {
		newTurns[it.Turn] = true
	}
	newEvents := filterRawEventsByTurns(snap.rawAfter, newTurns)
	if len(newEvents) != len(oldEvents) || len(newEvents) != 2 {
		t.Fatalf("events len = %d, want %d (2)", len(newEvents), len(oldEvents))
	}
	for i := range newEvents {
		if string(newEvents[i]) != string(oldEvents[i]) {
			t.Fatalf("event[%d] mismatch:\ngot:  %s\nwant: %s", i, newEvents[i], oldEvents[i])
		}
	}

	// Verify StatChatHistoryConversation fingerprint is stable when unchanged and changes on update.
	fp1, ok1 := StatChatHistoryConversation("default", sessionID, "")
	fp2, ok2 := StatChatHistoryConversation("default", sessionID, "")
	if !ok1 || !ok2 || fp1 == "" || fp1 != fp2 {
		t.Fatalf("expected stable stat fingerprint, got (%q,%t) vs (%q,%t)", fp1, ok1, fp2, ok2)
	}
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(convPath, later, later); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	fp3, ok3 := StatChatHistoryConversation("default", sessionID, "")
	if !ok3 || fp3 == fp1 {
		t.Fatalf("expected stat fingerprint to change after write, got %q == %q", fp3, fp1)
	}
}

func TestMacCrewTabExistsRejectsInvalidAndHiddenKeys(t *testing.T) {
	api := &StreamingAPI{}
	claims := &UserClaims{UserID: "owner"}
	for _, tc := range []struct {
		name    string
		project string
		tabKey  string
	}{
		{name: "empty", project: "proj-1", tabKey: ""},
		{name: "default_tab", project: "proj-1", tabKey: "proj-1"},
		{name: "wrong_project", project: "proj-1", tabKey: "proj-2:side:tab-a"},
		{name: "invalid_tab_id", project: "proj-1", tabKey: "proj-1:side:../escape"},
		{name: "hidden_btw", project: "proj-1", tabKey: "proj-1:side:btw-123"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exists, err := api.macCrewTabExists(context.Background(), claims, tc.project, tc.tabKey)
			if err != nil || exists {
				t.Fatalf("macCrewTabExists(%q,%q) = (%t,%v), want (false,nil)", tc.project, tc.tabKey, exists, err)
			}
		})
	}
}
