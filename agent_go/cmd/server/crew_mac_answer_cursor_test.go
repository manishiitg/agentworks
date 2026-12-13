package server

import (
	"bytes"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/chatlog"
)

func TestAwaitMacAgentAnswerAdvancesCursorAndPreservesAnswerAcrossSlices(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	store := agentMessageStore{Conversations: []agentConversation{{
		ID:   "inbox-cursor-1",
		Next: 1,
		Endpoints: [2]agentMessageEndpoint{
			{UserID: "other", Kind: triggerCallerUser, ID: "other", External: true, NamedAgentID: "agent-other"},
			{UserID: "owner", Kind: triggerCallerCrew, Profile: "work", ID: "team", ChatKey: "team"},
		},
		Messages: []agentMessage{{ID: "ask-cursor-1", From: 0, Sequence: 1, Text: "answer this", SentAt: time.Now(), Delivery: "delivered"}},
	}}}
	if err := saveAgentMessageStore(t.Context(), store); err != nil {
		t.Fatal(err)
	}

	prevRead := macAgentAnswerReadForTest
	prevFloor := macAgentPollMinInterval
	macAgentPollMinInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		macAgentAnswerReadForTest = prevRead
		macAgentPollMinInterval = prevFloor
	})

	var logBuf bytes.Buffer
	prevLogOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(prevLogOut) })

	var calls atomic.Int32
	var seenAfter []int
	macAgentAnswerReadForTest = func(_ *StreamingAPI, _ macAgentAwaiting, after, _ int) (map[string]any, int) {
		n := calls.Add(1)
		seenAfter = append(seenAfter, after)
		if n == 1 {
			// Turn is running: prompt + interim/final assistant text returned at seq 12.
			return map[string]any{
				"working":     true,
				"next_after":  12,
				"turn_cursor": true,
				"messages": []any{
					map[string]any{"role": "you", "text": "answer this"},
					map[string]any{"role": "assistant", "text": "final answer across slices"},
				},
			}, 200
		}
		// Turn finished with no additional messages after seq 12: previously seen answer must still deliver.
		return map[string]any{
			"working":     false,
			"next_after":  12,
			"turn_cursor": true,
			"messages":    []any{},
		}, 200
	}

	f.api.awaitMacAgentAnswer(macAgentAwaiting{
		Inbox:      "inbox-cursor-1",
		Submission: "ask-cursor-1",
		From:       1,
		Project:    "team",
		Tab:        macDefaultTab,
		Mac:        "owner",
		SenderID:   "other",
		Started:    time.Now(),
	})

	if got := calls.Load(); got != 2 {
		t.Fatalf("calls = %d, want 2", got)
	}
	if !slices.Equal(seenAfter, []int{0, 12}) {
		t.Fatalf("after sequence = %v, want [0 12]", seenAfter)
	}
	saved, err := readAgentMessageStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Conversations) != 1 || !slices.ContainsFunc(saved.Conversations[0].Messages, func(m agentMessage) bool {
		return m.From == 1 && m.Text == "final answer across slices"
	}) {
		t.Fatalf("expected delivered answer in inbox, got %+v", saved.Conversations)
	}
	if logs := logBuf.String(); !strings.Contains(logs, "action=answer_sent polls=2 ") {
		t.Fatalf("expected polls=2 in answer_sent log, got %q", logs)
	}
}

func TestAwaitMacAgentAnswerLegacyMacFloorStopsBusySpin(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	store := agentMessageStore{Conversations: []agentConversation{{
		ID:   "inbox-legacy-1",
		Next: 1,
		Endpoints: [2]agentMessageEndpoint{
			{UserID: "other", Kind: triggerCallerUser, ID: "other", External: true, NamedAgentID: "agent-other"},
			{UserID: "owner", Kind: triggerCallerCrew, Profile: "work", ID: "team", ChatKey: "team"},
		},
		Messages: []agentMessage{{ID: "ask-legacy-1", From: 0, Sequence: 1, Text: "legacy", SentAt: time.Now(), Delivery: "delivered"}},
	}}}
	if err := saveAgentMessageStore(t.Context(), store); err != nil {
		t.Fatal(err)
	}

	prevRead := macAgentAnswerReadForTest
	prevFloor := macAgentPollMinInterval
	macAgentPollMinInterval = 60 * time.Millisecond
	t.Cleanup(func() {
		macAgentAnswerReadForTest = prevRead
		macAgentPollMinInterval = prevFloor
	})

	var calls atomic.Int32
	var seenAfter []int
	macAgentAnswerReadForTest = func(_ *StreamingAPI, _ macAgentAwaiting, after, _ int) (map[string]any, int) {
		n := calls.Add(1)
		seenAfter = append(seenAfter, after)
		if n < 3 {
			// Legacy Mac: no turn_cursor field; returns prompt immediately while working.
			return map[string]any{
				"working":    true,
				"next_after": 9,
				"messages":   []any{map[string]any{"role": "you", "text": "legacy"}},
			}, 200
		}
		return map[string]any{
			"working":    false,
			"next_after": 10,
			"messages":   []any{map[string]any{"role": "assistant", "text": "legacy answer"}},
		}, 200
	}

	started := time.Now()
	f.api.awaitMacAgentAnswer(macAgentAwaiting{
		Inbox:      "inbox-legacy-1",
		Submission: "ask-legacy-1",
		From:       1,
		Project:    "team",
		Tab:        macDefaultTab,
		Mac:        "owner",
		SenderID:   "other",
		Started:    time.Now(),
	})
	elapsed := time.Since(started)

	if !slices.Equal(seenAfter, []int{0, 0, 0}) {
		t.Fatalf("legacy Mac after sequence = %v, want [0 0 0]", seenAfter)
	}
	if elapsed < 100*time.Millisecond {
		t.Fatalf("legacy Mac wait elapsed = %v, expected defensive floor >= 100ms across 2 non-terminal polls", elapsed)
	}
}

func TestReadCodeChatTranscriptSnapshotIncrementalSubmissionTurnFilter(t *testing.T) {
	docsRoot := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docsRoot)
	sessionID := "shared-agent-incremental-turn"
	convPath := filepath.Join(docsRoot, "_users", "default", "chat_history", "2026-12-13", chatHistoryConversationFileName(sessionID))
	raw := []byte(`{
		"session_id": "shared-agent-incremental-turn",
		"updated_at": "2026-12-13T10:00:00Z",
		"ui_events": [
			{"sequence": 1, "type": "user_message", "timestamp": "2026-12-13T10:00:00Z", "data": {"data": {"content": "ask alice", "metadata": {"turn_id": "t1", "sender_user_id": "alice", "shared_message_id": "sub-1", "source": "agent_message", "display_content": "ask alice", "sender_label": "Alice"}}}},
			{"sequence": 2, "type": "unified_completion", "timestamp": "2026-12-13T10:00:02Z", "data": {"data": {"final_result": "alice final reply", "metadata": {"turn_id": "t1"}}}},
			{"sequence": 3, "type": "user_message", "timestamp": "2026-12-13T10:00:03Z", "data": {"data": {"content": "ask bob", "metadata": {"turn_id": "t2", "sender_user_id": "bob", "shared_message_id": "sub-2", "source": "agent_message", "display_content": "ask bob", "sender_label": "Bob"}}}},
			{"sequence": 4, "type": "unified_completion", "timestamp": "2026-12-13T10:00:04Z", "data": {"data": {"final_result": "bob private reply", "metadata": {"turn_id": "t2"}}}}
		]
	}`)
	if err := chatlog.Save(convPath, raw); err != nil {
		t.Fatalf("chatlog.Save: %v", err)
	}

	// Reading after seq 1 (past alice's user_message) must still resolve turn t1
	// via snap.allItems and return only alice's assistant reply (never bob's).
	snap, err := readCodeChatTranscriptSnapshot("default", sessionID, "", 1, false)
	if err != nil {
		t.Fatalf("readCodeChatTranscriptSnapshot(after=1): %v", err)
	}
	allowed := submissionTurn(senderOwnTurns(snap.allItems, "alice"), "sub-1")
	allowedTurns := map[string]bool{}
	for _, item := range allowed {
		allowedTurns[item.Turn] = true
	}
	var got []codeTurnItem
	for _, item := range snap.itemsAfter {
		if allowedTurns[item.Turn] {
			got = append(got, item)
		}
	}
	if len(got) != 1 || got[0].Role != "assistant" || got[0].Text != "alice final reply" {
		t.Fatalf("incremental filtered items = %+v, want only alice final reply", got)
	}

	// Reading after seq 4 must return 0 items for alice so the long-poll waits instead of spinning.
	snapDone, err := readCodeChatTranscriptSnapshot("default", sessionID, "", 4, false)
	if err != nil {
		t.Fatalf("readCodeChatTranscriptSnapshot(after=4): %v", err)
	}
	var afterDone []codeTurnItem
	for _, item := range snapDone.itemsAfter {
		if allowedTurns[item.Turn] {
			afterDone = append(afterDone, item)
		}
	}
	if len(afterDone) != 0 {
		t.Fatalf("expected 0 items after seq 4, got %+v", afterDone)
	}
}
