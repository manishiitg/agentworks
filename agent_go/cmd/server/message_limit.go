package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

// Limit for each message (#4897): a chat may cap what one message (one turn and its helpers) spends and how many
// steps it takes. The count starts from zero every time a message starts; the limit stays with the chat until the
// person changes it. When a message reaches either limit the server stops the turn, as Stop does, and says so in the
// chat. Steps are tool calls. Spend is the cost ledger's figure for the turn (API models) or the coding app's own
// running estimate from its status line (Claude Code, Codex); a coding app reports after a step, so it can go
// slightly over.

const messageLimitNoticeType = "message_limit_notice"

// messageLimitTurn is one session's current (or last) message.
type messageLimitTurn struct {
	ExecutionID string
	USDLimit    float64
	StepLimit   int
	USD         float64
	Steps       int
	// statusBase is the coding app's cumulative cost when the message started.
	statusBase float64
	Paused     string // "usd" or "steps" once stopped at the limit
	// Once: the limit came from ⌥↵ for this message only, not the chat's own.
	Once bool
}

var messageLimits = struct {
	sync.Mutex
	turns      map[string]*messageLimitTurn
	statusCost map[string]float64 // last cumulative status-line cost per session
	// next is ⌥↵'s limit for the session's next message only; the next message to start takes it.
	next map[string]chatMessageLimitRequest
}{turns: map[string]*messageLimitTurn{}, statusCost: map[string]float64{}, next: map[string]chatMessageLimitRequest{}}

// startMessageLimitTurn resets the session's count for a new message and reads the chat's limit once.
func startMessageLimitTurn(executionID, sessionID, owner string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	turn := &messageLimitTurn{ExecutionID: strings.TrimSpace(executionID)}
	if tab, ok := chatContextTabForSession(context.Background(), owner, sessionID); ok {
		turn.USDLimit, turn.StepLimit = tab.Identity.MessageLimitUSD, tab.Identity.MessageLimitSteps
	}
	messageLimits.Lock()
	if next, ok := messageLimits.next[sessionID]; ok {
		delete(messageLimits.next, sessionID)
		turn.USDLimit, turn.StepLimit, turn.Once = next.USD, next.Steps, true
	}
	turn.statusBase = messageLimits.statusCost[sessionID]
	messageLimits.turns[sessionID] = turn
	messageLimits.Unlock()
}

// messageLimitTurnFor returns a copy of the session's current or last message's count.
func messageLimitTurnFor(sessionID string) (messageLimitTurn, bool) {
	messageLimits.Lock()
	defer messageLimits.Unlock()
	turn, ok := messageLimits.turns[strings.TrimSpace(sessionID)]
	if !ok {
		return messageLimitTurn{}, false
	}
	return *turn, true
}

// setMessageLimitForRunningTurn applies a changed limit to the message already running, so lowering it takes effect now.
func setMessageLimitForRunningTurn(sessionID string, usd float64, steps int) {
	messageLimits.Lock()
	defer messageLimits.Unlock()
	if turn, ok := messageLimits.turns[strings.TrimSpace(sessionID)]; ok && turn.Paused == "" && !turn.Once {
		turn.USDLimit, turn.StepLimit = usd, steps
	}
}

// observeMessageLimit counts steps and spend from the session's events and stops the message at its limit.
func (api *StreamingAPI) observeMessageLimit(sessionID string, event storeevents.Event) {
	switch event.Type {
	case "tool_call_start", "llm_generation_end", "status_line":
	default:
		return
	}
	statusCost, hasStatus := 0.0, false
	if event.Type == "status_line" {
		statusCost, hasStatus = statusLineCost(event)
		if !hasStatus {
			return
		}
	}
	ledgerCost, hasLedger := 0.0, false
	if event.Type == "llm_generation_end" && api.costLedger != nil {
		if turn, ok := messageLimitTurnFor(sessionID); ok && turn.ExecutionID != "" && turn.Paused == "" {
			if summary, err := api.costLedger.SummarizeExecution(turn.ExecutionID); err == nil && summary != nil {
				ledgerCost, hasLedger = summary.Total.TotalCostUSD, true
			}
		}
	}

	messageLimits.Lock()
	if hasStatus {
		messageLimits.statusCost[sessionID] = statusCost
	}
	turn, ok := messageLimits.turns[sessionID]
	if !ok || turn.Paused != "" {
		messageLimits.Unlock()
		return
	}
	switch {
	case event.Type == "tool_call_start":
		turn.Steps++
	case hasStatus && statusCost-turn.statusBase > turn.USD:
		turn.USD = statusCost - turn.statusBase
	case hasLedger && ledgerCost > turn.USD:
		turn.USD = ledgerCost
	}
	if turn.USDLimit > 0 && turn.USD >= turn.USDLimit {
		turn.Paused = "usd"
	} else if turn.StepLimit > 0 && turn.Steps >= turn.StepLimit {
		turn.Paused = "steps"
	}
	paused := *turn
	messageLimits.Unlock()
	if paused.Paused != "" {
		go api.pauseMessageAtLimit(sessionID, paused)
	}
}

// statusLineCost reads a coding app's cumulative cost estimate from a status_line event.
func statusLineCost(event storeevents.Event) (float64, bool) {
	if event.Data == nil {
		return 0, false
	}
	var status struct {
		CostUSD float64 `json:"cost_usd"`
	}
	raw, err := json.Marshal(event.Data.Data)
	if err != nil || json.Unmarshal(raw, &status) != nil || status.CostUSD <= 0 {
		return 0, false
	}
	return status.CostUSD, true
}

// pauseMessageAtLimit stops the running message the way Stop does and says why in the chat.
func (api *StreamingAPI) pauseMessageAtLimit(sessionID string, turn messageLimitTurn) {
	log.Printf("[MESSAGE_LIMIT] session=%s execution=%s action=stop reason=%s usd=%.4f usd_limit=%.2f steps=%d step_limit=%d", sessionID, turn.ExecutionID, turn.Paused, turn.USD, turn.USDLimit, turn.Steps, turn.StepLimit)
	api.stopCurrentTurn(sessionID, false)
	scope := "for each message"
	if turn.Once {
		scope = "for this message"
	}
	message := fmt.Sprintf("Paused at the %d-step limit %s.", turn.StepLimit, scope)
	if turn.USD > 0 {
		message = fmt.Sprintf("Paused at the %d-step limit %s (%s so far).", turn.StepLimit, scope, messageLimitUSDText(turn.USD))
	}
	if turn.Paused == "usd" {
		message = fmt.Sprintf("Paused at the %s spending limit %s: this message spent %s over %d steps.", messageLimitUSDText(turn.USDLimit), scope, messageLimitUSDText(turn.USD), turn.Steps)
	}
	if api.eventStore == nil {
		return
	}
	event := storeevents.Event{ID: fmt.Sprintf("message-limit-notice:%d", time.Now().UnixNano()), Type: messageLimitNoticeType, SessionID: sessionID, Timestamp: time.Now(), ExecutionID: "main:" + sessionID, ParentExecutionID: "session:" + sessionID, ExecutionKind: "main_agent", Data: unifiedevents.NewAgentEvent(&unifiedevents.GenericEventData{Data: map[string]interface{}{"message": message, "reason": turn.Paused}})}
	api.eventStore.AddEvent(sessionID, event)
}

func messageLimitUSDText(value float64) string { return fmt.Sprintf("$%.2f", value) }

// chatMessageLimitView is the Mode menu's "Limit for each message" and the Context section's meters.
type chatMessageLimitView struct {
	USD       float64               `json:"usd"`
	Steps     int                   `json:"steps"`
	StepsOnly bool                  `json:"steps_only,omitempty"`
	Turn      *chatMessageLimitTurn `json:"turn,omitempty"`
}

type chatMessageLimitTurn struct {
	USD    float64 `json:"usd"`
	Steps  int     `json:"steps"`
	Paused string  `json:"paused,omitempty"`
	// The limits this message runs under: the chat's own, or ⌥↵'s for this message (Once).
	USDLimit  float64 `json:"usd_limit"`
	StepLimit int     `json:"step_limit"`
	Once      bool    `json:"once,omitempty"`
}

func chatMessageLimitViewFor(sessionID string, identity ProductAgentIdentity, stepsOnly bool) *chatMessageLimitView {
	view := &chatMessageLimitView{USD: identity.MessageLimitUSD, Steps: identity.MessageLimitSteps, StepsOnly: stepsOnly}
	if turn, ok := messageLimitTurnFor(sessionID); ok {
		view.Turn = &chatMessageLimitTurn{USD: turn.USD, Steps: turn.Steps, Paused: turn.Paused, USDLimit: turn.USDLimit, StepLimit: turn.StepLimit, Once: turn.Once}
	}
	return view
}

// chatMessageLimitRequest is the person's choice; 0 means no limit.
type chatMessageLimitRequest struct {
	USD   float64 `json:"usd"`
	Steps int     `json:"steps"`
}

// setNextMessageLimit saves ⌥↵'s limit; the person's next message in this chat starts with it.
func setNextMessageLimit(owner, sessionID string, limit chatMessageLimitRequest) error {
	if limit.USD < 0 || limit.Steps < 0 {
		return fmt.Errorf("a limit cannot be negative; use 0 for no limit")
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return fmt.Errorf("this chat has not started yet; send a first message, then set a limit")
	}
	messageLimits.Lock()
	messageLimits.next[sessionID] = limit
	messageLimits.Unlock()
	log.Printf("[MESSAGE_LIMIT] owner=%s session=%s action=set_next usd=%.2f steps=%d", owner, sessionID, limit.USD, limit.Steps)
	return nil
}

func setChatMessageLimit(ctx context.Context, owner string, tab chatContextTab, limit chatMessageLimitRequest) (chatContextTab, error) {
	if limit.USD < 0 || limit.Steps < 0 {
		return tab, fmt.Errorf("a limit cannot be negative; use 0 for no limit")
	}
	identity, err := defaultProductConversationRegistryStore().setChatContextOptions(ctx, owner, tab.ProfileID, tab.Record.ConversationKey, chatContextChange{MessageLimit: &limit}, owner)
	if err != nil {
		return tab, err
	}
	setMessageLimitForRunningTurn(tab.Record.SessionID, limit.USD, limit.Steps)
	log.Printf("[MESSAGE_LIMIT] owner=%s session=%s action=set usd=%.2f steps=%d", owner, tab.Record.SessionID, limit.USD, limit.Steps)
	tab.Identity = identity
	return tab, nil
}
