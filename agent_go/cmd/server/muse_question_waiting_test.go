package server

import (
	"testing"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	pkgevents "github.com/manishiitg/mcpagent/events"
)

// #4701: a Muse chat with an unanswered question card shows "Needs you", and
// stops once Muse settles the question (answered or auto-answered).
func TestMuseQuestionMarksTheChatNeedsYouUntilSettled(t *testing.T) {
	const sid = "muse-question-chat"
	api, store := newDurableChatAPI(t, sid, "owner")
	api.eventStore = store
	question := func(id, kind string) storeevents.Event {
		data := &pkgevents.CodingAgentQuestionEvent{Provider: "muse-cli", NativeSessionID: "native-1", PromptID: "prompt-1", Kind: kind,
			Questions: []pkgevents.CodingAgentQuestionPrompt{{ID: "q1", Question: "Which branch should I use?"}}}
		return storeevents.Event{ID: id, Type: "coding_agent_question", Timestamp: time.Now(), SessionID: sid, Data: pkgevents.NewAgentEvent(data)}
	}
	store.AddEvent(sid, question("q-requested", "requested"))
	if waiting, kind, _, message := api.deriveSessionUserInputState(sid); !waiting || kind != "coding_agent_question" || message != "Which branch should I use?" {
		t.Fatalf("open Muse question: waiting=%v kind=%q message=%q", waiting, kind, message)
	}
	store.AddEvent(sid, question("q-settled", "settled"))
	if waiting, _, _, _ := api.deriveSessionUserInputState(sid); waiting {
		t.Fatal("a settled Muse question still needs the person")
	}
}
