package server

import (
	"log"
	"strings"
	"sync"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/mcpagent/llm"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/acpcli"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/claudecode"
)

// Answers Claude or an ACP coding agent (Antigravity) finished inside one long
// chat turn (PLAT-872): the turn's own answer and the answers to steers sent
// while it ran. The chat history used to learn them only from the turn's final
// reply, so when that turn was released or cancelled (or spanned multiple
// steers) earlier and finished replies were never saved. Providers report each
// reply as it finishes; the turn's normal history save (the same save path,
// also run on cancel) puts each answer right after the message it replies to.

type nativeTurnAnswer struct {
	BlockID string
	Text    string
	Answers string
	At      time.Time
}

var nativeTurnAnswers = struct {
	sync.Mutex
	bySession map[string][]nativeTurnAnswer
}{bySession: map[string][]nativeTurnAnswer{}}

func recordNativeTurnAnswerEntry(owner, blockID, text, answers string, at time.Time) {
	sessionID := strings.TrimSpace(owner)
	if sessionID == "" || strings.TrimSpace(text) == "" {
		return
	}
	blockID = strings.TrimSpace(blockID)
	entry := nativeTurnAnswer{BlockID: blockID, Text: text, Answers: answers, At: at}
	nativeTurnAnswers.Lock()
	existing := nativeTurnAnswers.bySession[sessionID]
	updated := false
	if blockID != "" {
		for i := range existing {
			if existing[i].BlockID == blockID {
				existing[i] = entry
				updated = true
				break
			}
		}
	}
	if !updated {
		existing = append(existing, entry)
	}
	nativeTurnAnswers.bySession[sessionID] = existing
	count := len(existing)
	nativeTurnAnswers.Unlock()
	if blockID != "" {
		log.Printf("[NATIVE_ANSWER] recorded session=%s answer=%d block=%s updated=%t chars=%d", sessionID, count, blockID, updated, len(text))
	} else {
		log.Printf("[NATIVE_ANSWER] recorded session=%s answer=%d chars=%d", sessionID, count, len(text))
	}
}

func recordNativeTurnAnswer(answer claudecode.SDKAnswer) {
	recordNativeTurnAnswerEntry(answer.Owner, "", answer.Text, answer.Answers, answer.At)
}

func recordACPTurnAnswer(answer acpcli.TurnAnswer) {
	recordNativeTurnAnswerEntry(answer.Owner, answer.BlockID, answer.Text, answer.Answers, answer.At)
}

func takeNativeTurnAnswers(sessionID string) []nativeTurnAnswer {
	nativeTurnAnswers.Lock()
	defer nativeTurnAnswers.Unlock()
	answers := nativeTurnAnswers.bySession[sessionID]
	delete(nativeTurnAnswers.bySession, sessionID)
	return answers
}

// historyWithNativeTurnAnswers is the turn's history save with every answer
// Claude finished in it. An answer already saved (an assistant text equal to
// it) is not added again. A final reply that is just the turn's answers joined
// is replaced by the separate answers, each after the message it replies to.
func (api *StreamingAPI) historyWithNativeTurnAnswers(sessionID string, history []llmtypes.MessageContent) []llmtypes.MessageContent {
	answers := takeNativeTurnAnswers(sessionID)
	if len(answers) == 0 {
		return history
	}
	merged, added := mergeNativeTurnAnswers(history, answers)
	log.Printf("[NATIVE_ANSWER] saved session=%s answers=%d added=%d history=%d->%d", sessionID, len(answers), added, len(history), len(merged))
	return merged
}

// idleAnswerProviders keep the answer already streamed when the idle limit ends
// a turn. Claude has its own release (releaseAnsweredCodingTurn). Cursor's
// bridge ends a turn itself once Cursor reports turn-ended; a run that goes
// quiet without it reached the idle limit and lost the answer (PLAT-872-117,
// agentworks#3128).
var idleAnswerProviders = map[string]bool{string(llm.ProviderCursorCLI): true}

// keepStreamedAnswerOnIdle records the answer the turn already streamed, just
// before the idle limit cancels it, so the turn's normal history save (also run
// on cancel) keeps it after the person's message. Only the platform's own
// contiguous main-chat prose counts, never screen captures or a stream with
// gaps. The turn still ends as idle; false when there is nothing to keep.
func (api *StreamingAPI) keepStreamedAnswerOnIdle(sessionID, provider, prompt string) bool {
	provider = strings.TrimSpace(provider)
	if api == nil || api.eventStore == nil || !idleAnswerProviders[provider] {
		return false
	}
	prefix, _ := api.eventStore.StreamingPrefix(sessionID)
	text := strings.TrimSpace(storeevents.StreamingPrefixText(prefix))
	if text == "" {
		return false
	}
	recordNativeTurnAnswer(claudecode.SDKAnswer{Owner: sessionID, Text: text, Answers: prompt, At: time.Now()})
	log.Printf("[TURN IDLE] session=%s provider=%s: kept the answer already streamed (chars=%d) in the chat history before ending the quiet turn", sessionID, provider, len(text))
	return true
}

const canceledNoResponseText = "[Request canceled — no response generated]"

func historyText(message llmtypes.MessageContent) string {
	var b strings.Builder
	for _, part := range message.Parts {
		if text, ok := part.(llmtypes.TextContent); ok {
			b.WriteString(text.Text)
		}
	}
	return b.String()
}

func normalizedHistoryText(text string) string { return strings.Join(strings.Fields(text), " ") }

// normalizedAnswerPrompt strips per-turn wrappers ([AGENTWORKS SESSION] and trailing
// ⚙️ Chat settings / ⚙️ Turn context notes) so a provider's recorded prompt matches the
// user message stored in conversation history.
func normalizedAnswerPrompt(text string) string {
	s := cleanChatHistoryQuery(text)
	for _, marker := range []string{"\n\n⚙️ Chat settings:", "\n\n" + turnContextMarker} {
		if idx := strings.Index(s, marker); idx >= 0 {
			s = s[:idx]
		}
	}
	return normalizedHistoryText(s)
}

func mergeNativeTurnAnswers(history []llmtypes.MessageContent, answers []nativeTurnAnswer) ([]llmtypes.MessageContent, int) {
	out := append([]llmtypes.MessageContent(nil), history...)
	if len(answers) > 1 {
		texts := make([]string, 0, len(answers))
		for _, a := range answers {
			texts = append(texts, strings.TrimSpace(a.Text))
		}
		joined := normalizedHistoryText(strings.Join(texts, "\n\n"))
		for i := len(out) - 1; i >= 0; i-- {
			if out[i].Role == llmtypes.ChatMessageTypeAI {
				if normalizedHistoryText(historyText(out[i])) == joined {
					out = append(out[:i], out[i+1:]...)
				}
				break
			}
		}
	}
	added, last := 0, -1
	for _, a := range answers {
		text := normalizedHistoryText(a.Text)
		existing := -1
		for i, m := range out {
			if m.Role == llmtypes.ChatMessageTypeAI && normalizedHistoryText(historyText(m)) == text {
				existing = i
				break
			}
		}
		if existing >= 0 {
			last = max(last, existing)
			continue
		}
		at := len(out)
		if at > 0 && out[at-1].Role == llmtypes.ChatMessageTypeAI && historyText(out[at-1]) == canceledNoResponseText {
			at--
		}
		if prompt := normalizedHistoryText(a.Answers); prompt != "" {
			cleanPrompt := normalizedAnswerPrompt(a.Answers)
			for i := len(out) - 1; i > last; i-- {
				if out[i].Role != llmtypes.ChatMessageTypeHuman {
					continue
				}
				msgText := historyText(out[i])
				if normalizedHistoryText(msgText) == prompt || (cleanPrompt != "" && normalizedAnswerPrompt(msgText) == cleanPrompt) {
					at = i + 1
					break
				}
			}
		}
		if at <= last {
			at = last + 1
		}
		message := llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeAI, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: a.Text}}}
		out = append(out[:at], append([]llmtypes.MessageContent{message}, out[at:]...)...)
		last = at
		added++
	}
	// The cancel placeholder is not needed once the turn's answers are saved.
	if added > 0 && len(out) > 1 && out[len(out)-1].Role == llmtypes.ChatMessageTypeAI && historyText(out[len(out)-1]) == canceledNoResponseText &&
		out[len(out)-2].Role == llmtypes.ChatMessageTypeAI {
		out = out[:len(out)-1]
	}
	return out, added
}
