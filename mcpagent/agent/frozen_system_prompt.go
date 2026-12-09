package mcpagent

import (
	"log"
	"strings"

	llm "github.com/manishiitg/multi-llm-provider-go"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/instructions"
)

// API-model chats keep the system prompt they started with (#6696). The system
// prompt is the front of every cached request, so rewriting it when a setting
// changes mid-chat (Brain switched on, an app connected, a folder granted)
// makes the provider re-read the whole conversation uncached. Coding CLIs
// already avoid this with instructions.Tracker; this is the same rule for chats
// whose history the server keeps:
//
//   - A history with no system message (new chat, reset, or a compaction that
//     rebuilt the history) starts with the current prompt.
//   - Otherwise the saved system message stays byte for byte. When the current
//     prompt differs, the turn's own message ends with the difference from that
//     saved prompt. The note is cumulative (always against the saved prompt), so
//     the latest note in the history alone says what the chat follows; nothing
//     outside the history has to be remembered, and a server restart changes
//     nothing.
//   - A change too large for a short diff replaces the system prompt instead.
//
// The note sits after the person's text, so a leading slash command stays
// first, and the app hides it from the chat bubble by its marker.

const (
	frozenPromptChangedNote = `Your AgentWorks instructions changed after this chat started. Below is the whole difference from the system instructions this chat started with, as a diff: "-" lines are removed, "+" lines are added, other lines are unchanged context. Follow the system instructions with these changes; this replaces any earlier instructions-changed note.`
	frozenPromptCurrentNote = `Your AgentWorks instructions are now exactly the system instructions; ignore any earlier instructions-changed note.`
)

// frozenPromptOutcome is what one turn did with its system prompt; logged by the caller.
type frozenPromptOutcome struct {
	kind      string // fresh, unchanged, held, changes, current, replaced, no_turn_message
	diffBytes int
}

func systemMessage(text string) llmtypes.MessageContent {
	return llmtypes.MessageContent{
		Role:  llmtypes.ChatMessageTypeSystem,
		Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}},
	}
}

func messageText(m llmtypes.MessageContent) string {
	var b strings.Builder
	for _, part := range m.Parts {
		if tc, ok := part.(llmtypes.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// latestPromptNote is the most recent instructions note carried by a person's
// message before the turn's own message, or "" when none was sent.
func latestPromptNote(messages []llmtypes.MessageContent, before int) string {
	marker := "\n\n" + instructions.ChangesStart + "\n"
	for i := before - 1; i >= 0; i-- {
		if messages[i].Role != llmtypes.ChatMessageTypeHuman {
			continue
		}
		text := messageText(messages[i])
		if at := strings.LastIndex(text, marker); at >= 0 {
			return text[at+len(marker):]
		}
	}
	return ""
}

// appendPromptNote puts note at the end of the message's last text part.
func appendPromptNote(m llmtypes.MessageContent, note string) llmtypes.MessageContent {
	block := "\n\n" + instructions.ChangesStart + "\n" + note
	parts := append([]llmtypes.ContentPart(nil), m.Parts...)
	for i := len(parts) - 1; i >= 0; i-- {
		if tc, ok := parts[i].(llmtypes.TextContent); ok {
			tc.Text += block
			parts[i] = tc
			m.Parts = parts
			return m
		}
	}
	m.Parts = append(parts, llmtypes.TextContent{Text: strings.TrimLeft(block, "\n")})
	return m
}

// freezeSystemPrompt places current as the system prompt of messages under the
// rules above. It never modifies the caller's slice elements in place.
func freezeSystemPrompt(messages []llmtypes.MessageContent, current string) ([]llmtypes.MessageContent, frozenPromptOutcome) {
	sysIdx := -1
	for i, m := range messages {
		if m.Role == llmtypes.ChatMessageTypeSystem {
			sysIdx = i
			break
		}
	}
	if sysIdx < 0 {
		return append([]llmtypes.MessageContent{systemMessage(current)}, messages...), frozenPromptOutcome{kind: "fresh"}
	}
	out := append([]llmtypes.MessageContent(nil), messages...)
	base := messageText(out[sysIdx])
	last := len(out) - 1
	if strings.Contains(base, availableToolsOpenTag) || strings.Contains(base, "{{TOOL_STRUCTURE}}") {
		// A saved prompt from before tool inventories were removed: never keep it.
		out[sysIdx] = systemMessage(current)
		return out, frozenPromptOutcome{kind: "replaced"}
	}
	if last <= sysIdx || out[last].Role != llmtypes.ChatMessageTypeHuman {
		// No new message from the person to carry a note: keep the saved prompt; the next one carries it.
		if base == current {
			return out, frozenPromptOutcome{kind: "unchanged"}
		}
		return out, frozenPromptOutcome{kind: "no_turn_message"}
	}
	previous := latestPromptNote(out, last)
	want, kind := "", "unchanged"
	if base != current {
		diff, ok := instructions.Lines(base, current)
		if !ok {
			// Too large for a note: start over from the current prompt, and say earlier notes no longer apply.
			out[sysIdx] = systemMessage(current)
			if previous != "" {
				out[last] = appendPromptNote(out[last], frozenPromptCurrentNote)
			}
			return out, frozenPromptOutcome{kind: "replaced"}
		}
		want, kind = frozenPromptChangedNote+"\n\n"+diff, "changes"
	} else if previous != "" && previous != frozenPromptCurrentNote {
		// Back to the saved prompt after an earlier change note.
		want, kind = frozenPromptCurrentNote, "current"
	}
	if want == "" || want == previous {
		if kind == "changes" {
			kind = "held"
		}
		return out, frozenPromptOutcome{kind: kind}
	}
	out[last] = appendPromptNote(out[last], want)
	return out, frozenPromptOutcome{kind: kind, diffBytes: len(want)}
}

// keepsFrozenSystemPrompt reports whether this agent's chats keep their saved
// system prompt. Coding CLIs hold instructions in their own session and follow
// changes through instructions.Tracker; their history system message is only a
// launch input and always takes the current prompt.
func (a *Agent) keepsFrozenSystemPrompt() bool {
	return !llm.IsCodingAgentProvider(a.provider, a.modelID)
}

func logFrozenPrompt(a *Agent, outcome frozenPromptOutcome, promptBytes int) {
	if outcome.kind == "unchanged" || outcome.kind == "fresh" || outcome.kind == "held" {
		return
	}
	log.Printf("[PROMPT_CACHE] event=system_prompt_frozen provider=%s model=%s kind=%s note_bytes=%d prompt_bytes=%d", a.provider, a.modelID, outcome.kind, outcome.diffBytes, promptBytes)
}
