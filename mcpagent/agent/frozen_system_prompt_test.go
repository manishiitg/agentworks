package mcpagent

import (
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/instructions"
)

func frozenTestMsg(role llmtypes.ChatMessageType, text string) llmtypes.MessageContent {
	return llmtypes.MessageContent{Role: role, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}}}
}

func frozenTestPrompt(extra string) string {
	lines := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		lines = append(lines, "stable rule line "+strings.Repeat("x", i))
	}
	if extra != "" {
		lines = append(lines[:20], append([]string{extra}, lines[20:]...)...)
	}
	return strings.Join(lines, "\n")
}

// A mid-chat setting change on an API-model chat must not rewrite the cached
// system prompt (#6696): the saved prompt stays byte-identical and the change
// rides on the turn's message, once, until the chat is rebuilt.
func TestFrozenSystemPromptKeepsCacheAcrossTurns(t *testing.T) {
	base := frozenTestPrompt("")
	changed := frozenTestPrompt("- **Brain**: notes/")
	human := func(s string) llmtypes.MessageContent { return frozenTestMsg(llmtypes.ChatMessageTypeHuman, s) }
	ai := func(s string) llmtypes.MessageContent { return frozenTestMsg(llmtypes.ChatMessageTypeAI, s) }

	// New chat: the full current prompt.
	turn1, out := freezeSystemPrompt([]llmtypes.MessageContent{human("hi")}, base)
	if out.kind != "fresh" || messageText(turn1[0]) != base || messageText(turn1[1]) != "hi" {
		t.Fatalf("new chat: kind=%s", out.kind)
	}

	// Unchanged next turn: byte-identical system prompt, message untouched.
	turn2, out := freezeSystemPrompt(append(turn1, ai("hello"), human("/plan go")), base)
	if out.kind != "unchanged" || messageText(turn2[0]) != base || messageText(turn2[3]) != "/plan go" {
		t.Fatalf("unchanged turn: kind=%s", out.kind)
	}

	// Mid-chat change: saved prompt kept, the diff follows the person's text.
	turn3, out := freezeSystemPrompt(append(turn2, ai("ok"), human("/plan next")), changed)
	if out.kind != "changes" || messageText(turn3[0]) != base {
		t.Fatalf("change: kind=%s system rewritten=%t", out.kind, messageText(turn3[0]) != base)
	}
	msg := messageText(turn3[5])
	if !strings.HasPrefix(msg, "/plan next\n\n"+instructions.ChangesStart+"\n") || !strings.Contains(msg, "+- **Brain**: notes/") {
		t.Fatalf("change note missing or before the person's text: %q", msg)
	}

	// The note is sent once: the next turn holds it.
	turn4, out := freezeSystemPrompt(append(turn3, ai("ok"), human("more")), changed)
	if out.kind != "held" || messageText(turn4[0]) != base || messageText(turn4[7]) != "more" {
		t.Fatalf("held: kind=%s", out.kind)
	}

	// Switched back off: one note says the system prompt applies as is.
	turn5, out := freezeSystemPrompt(append(turn4, ai("ok"), human("again")), base)
	if out.kind != "current" || !strings.HasSuffix(messageText(turn5[9]), frozenPromptCurrentNote) {
		t.Fatalf("revert: kind=%s", out.kind)
	}
	if _, out = freezeSystemPrompt(append(turn5, ai("ok"), human("quiet")), base); out.kind != "unchanged" {
		t.Fatalf("after revert: kind=%s", out.kind)
	}

	// Compaction or reset rebuilds the history without the saved system
	// message: the chat re-baselines on the current prompt with no note.
	compacted, out := freezeSystemPrompt([]llmtypes.MessageContent{human("summary of earlier chat"), ai("ok"), human("next")}, changed)
	if out.kind != "fresh" || messageText(compacted[0]) != changed || messageText(compacted[3]) != "next" {
		t.Fatalf("re-baseline: kind=%s", out.kind)
	}

	// A change too large for a note replaces the system prompt.
	replaced, out := freezeSystemPrompt(append(turn4, ai("ok"), human("new profile")), "an entirely different prompt")
	if out.kind != "replaced" || messageText(replaced[0]) != "an entirely different prompt" {
		t.Fatalf("large change: kind=%s", out.kind)
	}
}
