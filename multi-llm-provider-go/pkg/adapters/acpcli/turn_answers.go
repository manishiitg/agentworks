package acpcli

import (
	"strings"
	"sync/atomic"
	"time"
)

// TurnAnswer is one assistant reply block completed inside an ACP turn: the
// turn's own reply, a reply finished before a mid-turn steer, or a finished
// reply written while a background command still held the turn open.
// Reporting each answer as it finishes lets the host persist it even when the
// outer turn is later cancelled or interrupted by a restart, or spans multiple
// steered prompts.
type TurnAnswer struct {
	Owner   string
	BlockID string
	// Text is the assistant reply for this block. Answers is the user message it replies to.
	Text    string
	Answers string
	At      time.Time
}

var turnAnswerListener atomic.Pointer[func(TurnAnswer)]

// SetTurnAnswerListener receives each assistant reply block completed inside an ACP turn.
func SetTurnAnswerListener(listener func(TurnAnswer)) {
	if listener == nil {
		turnAnswerListener.Store(nil)
		return
	}
	turnAnswerListener.Store(&listener)
}

func notifyTurnAnswer(answer TurnAnswer) {
	if strings.TrimSpace(answer.Owner) == "" || strings.TrimSpace(answer.Text) == "" {
		return
	}
	if listener := turnAnswerListener.Load(); listener != nil {
		(*listener)(answer)
	}
}
