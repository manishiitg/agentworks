package events

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/mcpagent/events"
)

// The turn phase (PLAT-861-220). The Working line used to show a playful word from the moment the person sent a
// message, even while the agent had not started (a launch stuck on a screen, a retry waiting out its delay). The
// server now says what the turn is really doing, from the events it already sees, and the browser only displays it:
//
//	starting         the turn began; the agent has produced nothing yet
//	retrying         a launch or call failed and the next attempt is waiting
//	waiting_for_you  the agent asked a question and waits for the answer
//	running          the agent produced output
//	compacting       an idle compaction is tidying the chat (PLAT-872); no person turn is running
//
// A change is announced as one "turn_phase" event (application-defined, carried as GenericEventData). It is not
// stored in the durable history: the in-memory session events replay it, and a chat without one keeps the old line.
const turnPhaseEventType = "turn_phase"

const (
	turnPhaseStarting       = "starting"
	turnPhaseRetrying       = "retrying"
	turnPhaseWaitingForYou  = "waiting_for_you"
	turnPhaseRunning        = "running"
	turnPhaseCompacting     = "compacting"
	turnPhaseCompactingText = "Tidying this chat while you were away"
	turnPhaseCompactingNow  = "Compacting this chat"
	turnPhaseStaleAfter     = 6 * time.Hour
	turnPhaseRetrySuffix    = " - retrying original model"
	turnPhaseWaitingMessage = "Waiting for your answer"
)

type turnPhaseState struct {
	phase    string
	label    string // "Muse", "Claude" or "the agent"
	provider string // runtime-issued provider identity, for content-free lifecycle logs
	reason   string
	attempt  int
	total    int
	nextIn   string
	updated  time.Time
	announce string // signature of the last announced state
}

var (
	turnPhasesMu     sync.Mutex
	turnPhases       = map[string]*turnPhaseState{}
	turnPhaseSweptAt time.Time
)

// Only a current server-issued label identifies the CLI. A model family is
// not an agent identity: Cursor and Pi can run Claude models too.
func turnPhaseEventMetadata(event Event, key string) string {
	if event.Data == nil || event.Data.Data == nil {
		return ""
	}
	if data, ok := event.Data.Data.(interface{ GetBaseEventData() *events.BaseEventData }); ok {
		if base := data.GetBaseEventData(); base != nil {
			value, _ := base.Metadata[key].(string)
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func turnPhaseText(s *turnPhaseState) string {
	label := s.label
	if label == "" {
		label = "the agent"
	}
	switch s.phase {
	case turnPhaseStarting:
		return "Starting " + label
	case turnPhaseRetrying:
		text := "Retrying"
		if s.reason != "" {
			text += ": " + s.reason
		}
		if s.attempt > 0 && s.total > 0 {
			text += fmt.Sprintf(" (attempt %d of %d", s.attempt, s.total)
			if s.nextIn != "" {
				text += ", next in " + s.nextIn
			}
			text += ")"
		}
		return text
	case turnPhaseWaitingForYou:
		return turnPhaseWaitingMessage
	case turnPhaseCompacting:
		if s.reason == "manual" {
			return turnPhaseCompactingNow
		}
		return turnPhaseCompactingText
	}
	return ""
}

// trackTurnPhase moves the session's turn phase on one event and announces the change.
// TurnInProgress reports whether the server sees a turn running for the session: one began (a user message or the
// agent's first event) and no turn-end event has cleared it yet. Stop uses it to interrupt only a turn that is running.
func (es *EventStore) TurnInProgress(sessionID string) bool {
	turnPhasesMu.Lock()
	defer turnPhasesMu.Unlock()
	st := turnPhases[sessionID]
	return st != nil && time.Since(st.updated) <= turnPhaseStaleAfter
}

// PersistedTurnOpen reports whether the session's stored events end inside a turn: the newest turn marker is a user
// message, not a turn end. It reads the stored events, so it also answers after a restart, when the live turn state is
// gone.
func (es *EventStore) PersistedTurnOpen(sessionID string) bool {
	// The newest turn marker is almost always in the last few events; scan in
	// place without hydrating a cold session's full tail into memory, and only
	// fall back to GetAllEventsRaw when recent events hold no marker.
	const recent = 300
	var open, found bool
	es.VisitLastEventsNoHydrate(sessionID, recent, func(e Event) bool {
		if IsTurnEndType(e.Type) {
			open, found = false, true
			return false
		}
		if e.Type == "user_message" {
			open, found = true, true
			return false
		}
		return true
	})
	if found {
		return open
	}
	open, _ = lastTurnMarkerOpen(es.GetAllEventsRaw(sessionID))
	return open
}

// IsTurnEndType identifies whole-turn boundaries, not individual model generations
// or text streams. Restart recovery and live phase tracking share this contract.
func IsTurnEndType(typ string) bool {
	switch typ {
	case "unified_completion", "conversation_end", "conversation_error", "context_cancelled", "agent_error":
		return true
	}
	return false
}

// lastTurnMarkerOpen reads the newest whole-turn marker, including after restart.
func lastTurnMarkerOpen(all []Event) (open, found bool) {
	for i := len(all) - 1; i >= 0; i-- {
		if IsTurnEndType(all[i].Type) {
			return false, true
		}
		if all[i].Type == "user_message" {
			return true, true
		}
	}
	return false, false
}

// EnableTurnPhase makes the store announce turn phases (the server calls it once on its own store).
func (es *EventStore) EnableTurnPhase() {
	es.mu.Lock()
	es.turnPhaseEnabled = true
	es.mu.Unlock()
}

func (es *EventStore) turnPhaseOn() bool {
	es.mu.RLock()
	defer es.mu.RUnlock()
	return es.turnPhaseEnabled
}

// TurnPhaseSnapshot lets server-owned activity metadata retain the current
// phase without announcing a new lifecycle state or restarting its clock.
func (es *EventStore) TurnPhaseSnapshot(sessionID string) (phase, text string, since time.Time) {
	turnPhasesMu.Lock()
	defer turnPhasesMu.Unlock()
	if state := turnPhases[sessionID]; state != nil {
		return state.phase, turnPhaseText(state), state.updated
	}
	return "", "", time.Time{}
}

func (es *EventStore) trackTurnPhase(sessionID string, event Event) {
	if sessionID == "" || event.Type == turnPhaseEventType || !es.turnPhaseOn() {
		return
	}
	now := time.Now()
	turnPhasesMu.Lock()
	// Forget abandoned sessions, at most once a minute: this runs on every event.
	if now.Sub(turnPhaseSweptAt) >= time.Minute {
		turnPhaseSweptAt = now
		for id, st := range turnPhases {
			if now.Sub(st.updated) > turnPhaseStaleAfter {
				delete(turnPhases, id)
			}
		}

	}
	st := turnPhases[sessionID]
	if st != nil && st.phase == turnPhaseCompacting {
		// The idle compaction's own model-call events are not a person's turn;
		// only EndIdleCompaction, a person's message or a turn end leaves this phase.
		if event.Type == "user_message" || IsTurnEndType(event.Type) {
			delete(turnPhases, sessionID)
			st = nil
		} else {
			turnPhasesMu.Unlock()
			return
		}
	}
	var announce *turnPhaseState
	set := func(phase string) {
		if st == nil {
			st = &turnPhaseState{}
			turnPhases[sessionID] = st
		}
		if st.phase != phase {
			st.reason, st.attempt, st.total, st.nextIn = "", 0, 0, ""
		}
		st.phase, st.updated = phase, now
	}
	provider := turnPhaseEventMetadata(event, "provider")
	if st != nil {
		if provider == "" {
			provider = st.provider
		}
		st.provider = provider
	}
	if IsTurnEndType(event.Type) {
		delete(turnPhases, sessionID)
		st = nil
	} else {
		switch event.Type {
		case "user_message":
			if st == nil {
				set(turnPhaseStarting)
			}
		case "llm_generation_start":
			if st == nil {
				set(turnPhaseStarting)
			} else if st.phase == turnPhaseRetrying {
				set(turnPhaseStarting)
			}

		case "retry_attempt":
			if event.Data != nil {
				if d, ok := event.Data.Data.(*events.RetryAttemptEvent); ok && d.Phase == "native_retry_end" {
					if st != nil && st.phase == turnPhaseRetrying {
						set(turnPhaseRunning)
					}
					break
				}
			}
			if st == nil {
				set(turnPhaseStarting)
			}
			if event.Data != nil {
				if d, ok := event.Data.Data.(*events.RetryAttemptEvent); ok {
					set(turnPhaseRetrying)
					st.reason = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(d.Error), turnPhaseRetrySuffix))
					st.reason = strings.ReplaceAll(st.reason, "_", " ")
					st.attempt, st.total, st.nextIn = d.AttemptIndex+1, d.TotalAttempts, d.Duration
					if st.attempt > st.total && st.total > 0 {
						st.attempt = st.total
					}
				}
			}
		case "request_human_feedback", "blocking_human_feedback", "coding_agent_question":
			if st != nil {
				set(turnPhaseWaitingForYou)
			}
		case "human_feedback_resolved", "tool_call_start", "conversation_thinking", "llm_generation_end":
			if st != nil && st.phase != turnPhaseRunning {
				set(turnPhaseRunning)
			}
		case "streaming_chunk":
			if st != nil && st.phase != turnPhaseRunning {
				// The agent's own words. A terminal-screen snapshot is the pane, not output: a sign-in or update screen
				// streamed as terminal text must not turn "starting" into "working".
				source, _, contentLen := streamingChunkFields(event)
				// "prompt_accepted" is the terminal CLI saying it took the prompt: the turn really began, even if it is
				// quiet. Otherwise only the agent's own words count.
				if source == events.StreamingChunkSourcePromptAccepted || (source != "terminal" && contentLen > 0) {
					set(turnPhaseRunning)
				}
			}
		}
	}
	if st != nil {
		st.provider = provider
		if label := turnPhaseEventMetadata(event, "agent_label"); label != "" {
			st.label = label
		}
		sig := fmt.Sprintf("%s|%s|%s|%d|%d|%s", st.phase, st.label, st.reason, st.attempt, st.total, st.nextIn)
		if sig != st.announce {
			st.announce = sig
			copied := *st
			announce = &copied
		}
	}
	turnPhasesMu.Unlock()
	if announce != nil || IsTurnEndType(event.Type) {
		phase := "ended"
		if announce != nil {
			phase = announce.phase
		}
		log.Printf("[CHAT_TURN_PHASE] session=%s execution=%s provider=%s event=%s phase=%s", sessionID, event.ExecutionID, provider, event.Type, phase)
	}
	es.announceTurnPhase(sessionID, announce, now)
}

// compactionHidesEvent keeps a running compaction's own turn out of the chat (PLAT-872). It runs as an internal turn
// built from the person's last message, and its start and model-call events made the screen reopen the reply that
// had just finished: the reply went back to its half-streamed text with a stale "Navigating" line until the next
// message (4 Nov, "Compact at 300K" 20 s after a reply). The person's own message, the "compacted" chat row,
// the usage line and the phase itself still pass.
func compactionHidesEvent(sessionID string, event Event) bool {
	switch event.Type {
	case "user_message", "live_input_confirmed", turnPhaseEventType, "context_compaction", "status_line":
		return false
	}
	turnPhasesMu.Lock()
	st := turnPhases[sessionID]
	turnPhasesMu.Unlock()
	return st != nil && st.phase == turnPhaseCompacting
}

// BeginIdleCompaction shows the idle compaction (PLAT-872) as the chat's turn
// phase, so the Working line says the chat is being tidied instead of
// "running" while the CLI compacts. manual is the tab's "Compact now".
func (es *EventStore) BeginIdleCompaction(sessionID string, manual bool) {
	if sessionID == "" || !es.turnPhaseOn() {
		return
	}
	now := time.Now()
	st := &turnPhaseState{phase: turnPhaseCompacting, updated: now}
	if manual {
		st.reason = "manual"
	}
	st.announce = fmt.Sprintf("%s|%s|%s|%d|%d|%s", st.phase, st.label, st.reason, st.attempt, st.total, st.nextIn)
	turnPhasesMu.Lock()
	turnPhases[sessionID] = st
	turnPhasesMu.Unlock()
	copied := *st
	es.announceTurnPhase(sessionID, &copied, now)
}

// EndIdleCompaction clears the compaction phase; the next person turn starts fresh.
func (es *EventStore) EndIdleCompaction(sessionID string) {
	cleared := false
	turnPhasesMu.Lock()
	if st := turnPhases[sessionID]; st != nil && st.phase == turnPhaseCompacting {
		delete(turnPhases, sessionID)
		cleared = true
	}
	turnPhasesMu.Unlock()
	if cleared {
		es.announceTurnPhase(sessionID, &turnPhaseState{phase: "idle"}, time.Now())
	}
}

func (es *EventStore) announceTurnPhase(sessionID string, announce *turnPhaseState, now time.Time) {
	if announce == nil {
		return
	}
	data := map[string]interface{}{
		"phase": announce.phase,
		"text":  turnPhaseText(announce),
		"since": now.UTC().Format(time.RFC3339Nano),
	}
	if announce.label != "" {
		data["agent_label"] = announce.label
	}
	agentEvent := events.NewAgentEvent(&events.GenericEventData{
		BaseEventData: events.BaseEventData{Timestamp: now},
		Data:          data,
	})
	agentEvent.SessionID = sessionID
	agentEvent.Component = "turn_phase"
	log.Printf("[TURN] phase=%s session=%s text=%q", announce.phase, sessionID, data["text"])
	es.AddEvent(sessionID, Event{
		ID:        fmt.Sprintf("turn-phase-%s-%d", sessionID, now.UnixNano()),
		Type:      turnPhaseEventType,
		Timestamp: now,
		Data:      agentEvent,
		SessionID: sessionID,
	})
}
