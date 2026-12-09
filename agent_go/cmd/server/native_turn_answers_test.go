package server

import (
	"path/filepath"
	"testing"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	agentevents "github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/acpcli"
)

func idleAnswerTestStore(t *testing.T, sid string, chunks ...string) *StreamingAPI {
	t.Helper()
	journal, err := storeevents.OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "events.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	store := storeevents.NewEventStore(200)
	t.Cleanup(store.Stop)
	store.SetDurableJournal(journal)
	if err := store.SetSessionPersistenceClass(sid, storeevents.SessionPersistenceInteractiveChat); err != nil {
		t.Fatal(err)
	}
	add := func(id, kind string, data agentevents.EventData) {
		store.AddEvent(sid, storeevents.Event{ID: id, Type: kind, Timestamp: time.Now(), SessionID: sid, ExecutionKind: "main", Data: agentevents.NewAgentEvent(data)})
	}
	if len(chunks) > 0 {
		add("start", "streaming_start", &agentevents.StreamingStartEvent{})
		for i, chunk := range chunks {
			add("chunk-"+string(rune('a'+i)), "streaming_chunk", &agentevents.StreamingChunkEvent{Content: chunk, ChunkIndex: i + 1, Source: "content", IsDelta: true})
		}
	}
	return &StreamingAPI{eventStore: store}
}

// agentworks#3128 (PLAT-872-117): a Cursor turn that goes quiet without turn-ended reaches the idle limit. The
// answer it already streamed is saved in the chat history right after the person's message, replacing the
// cancel placeholder, instead of being lost.
func TestKeepStreamedAnswerOnIdleSavesTheCursorAnswer(t *testing.T) {
	const sid = "idle-cursor-chat"
	api := idleAnswerTestStore(t, sid, "The fix is ", "in the bridge.")
	defer takeNativeTurnAnswers(sid)
	if !api.keepStreamedAnswerOnIdle(sid, "cursor-cli", "why did it hang?") {
		t.Fatal("the streamed Cursor answer was not kept")
	}
	history := []llmtypes.MessageContent{
		llmtypes.TextParts(llmtypes.ChatMessageTypeHuman, "earlier"),
		llmtypes.TextParts(llmtypes.ChatMessageTypeAI, "earlier answer"),
		llmtypes.TextParts(llmtypes.ChatMessageTypeHuman, "why did it hang?"),
		llmtypes.TextParts(llmtypes.ChatMessageTypeAI, canceledNoResponseText),
	}
	saved := api.historyWithNativeTurnAnswers(sid, history)
	if len(saved) != 4 || saved[3].Role != llmtypes.ChatMessageTypeAI || historyText(saved[3]) != "The fix is in the bridge." || historyText(saved[2]) != "why did it hang?" {
		t.Fatalf("saved history = %#v", saved)
	}
	// The answer is saved once: a second save of the same turn adds nothing.
	if again := api.historyWithNativeTurnAnswers(sid, saved); len(again) != 4 {
		t.Fatalf("answer saved twice: %#v", again)
	}
}

// Other providers keep today's idle behaviour (Claude has its own release), and a turn with no streamed prose has
// nothing to keep.
func TestKeepStreamedAnswerOnIdleOnlyCursorWithStreamedText(t *testing.T) {
	for name, tc := range map[string]struct {
		provider string
		chunks   []string
	}{
		"codex":         {provider: "codex-cli", chunks: []string{"partial"}},
		"claude":        {provider: "claude-code", chunks: []string{"partial"}},
		"cursor silent": {provider: "cursor-cli"},
		"cursor blank":  {provider: "cursor-cli", chunks: []string{"  "}},
	} {
		t.Run(name, func(t *testing.T) {
			sid := "idle-" + name
			api := idleAnswerTestStore(t, sid, tc.chunks...)
			defer takeNativeTurnAnswers(sid)
			if api.keepStreamedAnswerOnIdle(sid, tc.provider, "hi") {
				t.Fatal("kept an answer it should not")
			}
			if answers := takeNativeTurnAnswers(sid); len(answers) != 0 {
				t.Fatalf("recorded %d answers", len(answers))
			}
		})
	}
	if (*StreamingAPI)(nil).keepStreamedAnswerOnIdle("x", "cursor-cli", "hi") {
		t.Fatal("nil api kept an answer")
	}
}

// #6614: ACP (agy) steered answers are recorded per block ID (updating in place across usage_update + endBlock)
// and restored into history right after their user prompts even when the outer turn is canceled on restart.
func TestRecordACPTurnAnswersPreservesSteeredRepliesOnCancel(t *testing.T) {
	const sid = "agy-steered-cancel-chat"
	api := &StreamingAPI{}
	defer takeNativeTurnAnswers(sid)

	// Block 1 reported on usage_update, then updated on endBlock with the same BlockID (no duplicate).
	recordACPTurnAnswer(acpcli.TurnAnswer{
		Owner:   sid,
		BlockID: "acp:agy:native-1:1",
		Text:    "Committed; waiting for push.",
		Answers: "continue",
		At:      time.Now(),
	})
	recordACPTurnAnswer(acpcli.TurnAnswer{
		Owner:   sid,
		BlockID: "acp:agy:native-1:1",
		Text:    "Committed (1f51e5f402); waiting for push.",
		Answers: "continue",
		At:      time.Now(),
	})
	// Block 2 answers a steered user message whose live prompt carried Turn context.
	recordACPTurnAnswer(acpcli.TurnAnswer{
		Owner:   sid,
		BlockID: "acp:agy:native-1:2",
		Text:    "Removed the Repo actions card.",
		Answers: "in preview. remove repo actions\n\n⚙️ Turn context: Current local time: Wednesday",
		At:      time.Now(),
	})
	// Block 3 (like step:4157) finished before restart canceled the outer turn.
	recordACPTurnAnswer(acpcli.TurnAnswer{
		Owner:   sid,
		BlockID: "acp:agy:native-1:3",
		Text:    "**Standard vs Developer** is a per-project UI visibility mode.",
		Answers: "difference between developer and standard?\n\n⚙️ Turn context: Current local time: Wednesday",
		At:      time.Now(),
	})

	history := []llmtypes.MessageContent{
		llmtypes.TextParts(llmtypes.ChatMessageTypeHuman, "continue"),
		llmtypes.TextParts(llmtypes.ChatMessageTypeHuman, "in preview. remove repo actions"),
		llmtypes.TextParts(llmtypes.ChatMessageTypeHuman, "difference between developer and standard?"),
		llmtypes.TextParts(llmtypes.ChatMessageTypeAI, canceledNoResponseText),
	}
	saved := api.historyWithNativeTurnAnswers(sid, history)
	want := []struct {
		role llmtypes.ChatMessageType
		text string
	}{
		{llmtypes.ChatMessageTypeHuman, "continue"},
		{llmtypes.ChatMessageTypeAI, "Committed (1f51e5f402); waiting for push."},
		{llmtypes.ChatMessageTypeHuman, "in preview. remove repo actions"},
		{llmtypes.ChatMessageTypeAI, "Removed the Repo actions card."},
		{llmtypes.ChatMessageTypeHuman, "difference between developer and standard?"},
		{llmtypes.ChatMessageTypeAI, "**Standard vs Developer** is a per-project UI visibility mode."},
	}
	if len(saved) != len(want) {
		t.Fatalf("saved len = %d, want %d: %#v", len(saved), len(want), saved)
	}
	for i, w := range want {
		if saved[i].Role != w.role || historyText(saved[i]) != w.text {
			t.Fatalf("saved[%d] = (%s, %q), want (%s, %q)", i, saved[i].Role, historyText(saved[i]), w.role, w.text)
		}
	}
	if again := api.historyWithNativeTurnAnswers(sid, saved); len(again) != len(want) {
		t.Fatalf("second save duplicated answers: %#v", again)
	}
}
