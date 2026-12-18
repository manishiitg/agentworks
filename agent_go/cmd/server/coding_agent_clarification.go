package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	mcpagent "github.com/manishiitg/mcpagent/agent"
	unifiedevents "github.com/manishiitg/mcpagent/events"
	llmproviders "github.com/manishiitg/multi-llm-provider-go"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/codingtimeout"
)

const clarificationPromptPrefix = "clarification:"

type pendingCodingAgentClarification struct {
	sessionID      string
	provider       string
	promptID       string
	questions      []unifiedevents.CodingAgentQuestionPrompt
	answers        chan []unifiedevents.CodingAgentQuestionAnswer
	ctx            context.Context
	askedAt        time.Time
	expiresAt      time.Time
	ask            *crewAskInputScope // Non-nil only for an external, attended Crew Ask.
	sharedSender   string             // Non-empty only for another person's shared Mac agent turn (#3469).
	turnID         string
	askedTurn      string // the turn that asked, as clarificationTurnToken saw it
	recovered      bool   // ordinary question restored as new-message input, never a native approval
	requestKind    string // trusted provider/tool request type, not inferred from its prose
	nativeAsync    bool   // transcript question; answer continues the admitted chat instead of a waiting tool
	rcPrompt       bool   // remote session permission/question handled via onSettled without local /api/query follow-up
	closureMessage string // Optional server explanation shown when a card closes.
	// forwardedTo is the parent chat a worker's question was sent to (worker_chats.go): the card stays answerable,
	// but the chat waits on the parent, so it is not "Needs you" and alerts no one.
	forwardedTo string
	// waitsOnParent: the worker waits for the parent's answer (not on_question=assume): "Waiting on parent".
	waitsOnParent bool
	// onSettled, when set, hears the answer as it is recorded (auto is true for an automatic answer), so a server
	// action such as an approval does not depend on a waiting tool call (worktree_scripts.go).
	onSettled func(auto bool, answers []unifiedevents.CodingAgentQuestionAnswer)
	// forwardAt is when a worker's unanswered question goes to its parent (worker_forward.go, #6139); zero when it
	// stays with the person. forwardKept: the person kept it or wrote instead. forwardState is set only while a
	// forward_* event is written.
	forwardAt        time.Time
	forwardMinutes   int
	forwardParent    string
	forwardParentKey string
	forwardKept      bool
	forwardState     string
}

type clarificationSettledKey struct{}

// withClarificationSettled makes the next waitForCodingAgentClarification on ctx call fn when it is answered.
func withClarificationSettled(ctx context.Context, fn func(bool, []unifiedevents.CodingAgentQuestionAnswer)) context.Context {
	return context.WithValue(ctx, clarificationSettledKey{}, fn)
}

func codingAgentClarificationSchema() map[string]interface{} {
	option := map[string]interface{}{"type": "object", "required": []string{"label"}, "additionalProperties": false, "properties": map[string]interface{}{
		"label":       map[string]interface{}{"type": "string", "minLength": 1, "maxLength": 500},
		"description": map[string]interface{}{"type": "string", "maxLength": 1000},
	}}
	question := map[string]interface{}{"type": "object", "required": []string{"id", "question", "options"}, "additionalProperties": false, "properties": map[string]interface{}{
		"id":             map[string]interface{}{"type": "string", "minLength": 1, "maxLength": 100},
		"header":         map[string]interface{}{"type": "string", "maxLength": 100},
		"question":       map[string]interface{}{"type": "string", "minLength": 1, "maxLength": 20000},
		"options":        map[string]interface{}{"type": "array", "minItems": 0, "maxItems": 12, "items": option},
		"multi_select":   map[string]interface{}{"type": "boolean"},
		"allow_other":    map[string]interface{}{"type": "boolean"},
		"min_selections": map[string]interface{}{"type": "integer", "minimum": 1, "maximum": 12},
		"max_selections": map[string]interface{}{"type": "integer", "minimum": 1, "maximum": 12},
	}}
	return map[string]interface{}{"type": "object", "required": []string{"questions"}, "additionalProperties": false, "properties": map[string]interface{}{
		"questions": map[string]interface{}{"type": "array", "minItems": 1, "maxItems": 12, "items": question,
			"description": "Each question: id, question, options as objects like {\"label\": \"Yes\", \"description\": \"optional\"} (no id on an option), optional multi_select and allow_other."},
	}}
}

// codingAgentNeedsClarificationRoute: registering request_clarification also
// makes it findable through search_tools, so it is registered only where
// something calls it: Cursor (offered on attended turns; its SDK cannot answer
// its own AskQuestion) and Claude's terminal, whose question hook posts the
// answer to this route. Claude's chat view (SDK), Codex, Pi, Muse and ACP
// agents ask with their own question tool and never see it (decisions log,
// 21 Nov).
func codingAgentNeedsClarificationRoute(provider, claudeTransport string) bool {
	switch {
	case strings.EqualFold(strings.TrimSpace(provider), "cursor-cli"):
		return true
	case strings.EqualFold(strings.TrimSpace(provider), "claude-code"):
		return !strings.EqualFold(strings.TrimSpace(claudeTransport), llmproviders.ClaudeCodeTransportSDK)
	}
	return false
}

// The platform bridge provides the same question/answer lifecycle to Claude,
// Codex and Muse. Only the attended Builder turn registers this tool; it must
// never leave an unattended workflow, bot or scheduled run waiting for a UI.
// unansweredAfter is codingAgentQuestionUnansweredAfter for the turn: 0 waits for the person.
func (api *StreamingAPI) registerCodingAgentClarificationTool(registrar definitionToolRegistrar, sessionID, provider string, unansweredAfter time.Duration) error {
	description := "Ask the user to choose options in this chat and wait for their answers. Put related questions in a single call; give every question a unique id. Supports single choice, multi_select with selection bounds, and a custom text answer when allow_other is true. The user explicitly submits all answers together; subsequent calls create separate prompts. A cancelled or expired prompt returns an error, never an assumed answer. Wait for the result before doing anything else, and do not end your turn while the question is open; if you must end it, say that you will continue when the person answers."
	if codingAgentAsksWithoutWaiting(provider) {
		description = "Ask the user to choose options in this chat. Put related questions in a single call; give every question a unique id. Supports single choice, multi_select with selection bounds, and a custom text answer when allow_other is true. The call returns at once with status shown: the question is on screen and the person's answer arrives later as your next message. After asking, end your turn with one short line saying you will continue when they answer; do not ask the same question again or guess the answer."
	}
	return registrar.RegisterCustomToolWithTimeout("request_clarification", description,
		codingAgentClarificationSchema(), func(ctx context.Context, args map[string]interface{}) (string, error) {
			// This registered tool is ordinary clarification, never a native permission callback.
			typed := make(map[string]interface{}, len(args)+1)
			for key, value := range args {
				typed[key] = value
			}
			typed["native_request_kind"] = "question"
			if text, handled := api.forwardWorkerQuestion(ctx, sessionID, provider, typed); handled {
				return text, nil
			}
			if codingAgentAsksWithoutWaiting(provider) && crewAskInputFromContext(ctx) == nil {
				return api.askCodingAgentQuestionWithoutWaiting(sessionID, provider, typed, unansweredAfter)
			}
			return api.waitForCodingAgentClarification(withQuestionUnansweredAfter(ctx, unansweredAfter), sessionID, provider, typed)
		}, codingtimeout.LongRunningMCPToolTimeout(), "human_tools")
}

// codingAgentAsksWithoutWaiting: Cursor cancels any MCP tool call after 60
// seconds, so a question that waited for the person was cut off and its late
// answer lost (Cursor then re-asked or ended its turn). Cursor's question
// returns at once like Codex's async question; the card stays open and the
// answer continues the chat as a new message (PLAT-872-153).
func codingAgentAsksWithoutWaiting(provider string) bool {
	return strings.EqualFold(strings.TrimSpace(provider), "cursor-cli")
}

// cursorQuestionShown is what Cursor's request_clarification returns: the card is up, nothing is answered yet.
const cursorQuestionShown = "Question shown to the person. Their answer will arrive as your next message. End your turn now: say in one short line that you will continue when they answer, and do not ask the same question again."

// askCodingAgentQuestionWithoutWaiting shows the card and returns. The card has its own prompt ID (like a native
// async Codex question), so several can be open; it closes unanswered after unansweredAfter (an agent-started turn)
// or 24 hours, and an answer starts a new turn with the person's choice.
func (api *StreamingAPI) askCodingAgentQuestionWithoutWaiting(sessionID, provider string, args map[string]interface{}, unansweredAfter time.Duration) (string, error) {
	return api.askCodingAgentQuestionWithoutWaitingThen(sessionID, provider, args, unansweredAfter, nil)
}

// askCodingAgentQuestionWithoutWaitingThen is askCodingAgentQuestionWithoutWaiting with onSettled called on the answer.
func (api *StreamingAPI) askCodingAgentQuestionWithoutWaitingThen(sessionID, provider string, args map[string]interface{}, unansweredAfter time.Duration, onSettled func(bool, []unifiedevents.CodingAgentQuestionAnswer)) (string, error) {
	questions, err := parseCodingAgentClarification(args)
	if err != nil {
		return "", err
	}
	now := time.Now()
	wait := 24 * time.Hour
	if unansweredAfter > 0 {
		wait = unansweredAfter
	}
	requestKind := "question"
	if kind, _ := args["native_request_kind"].(string); kind == "question" || kind == "command_approval" || kind == "plan_approval" || kind == "form" {
		requestKind = kind
	}
	p := &pendingCodingAgentClarification{sessionID: sessionID, provider: provider, promptID: clarificationPromptPrefix + "async-" + uuid.NewString(), questions: questions,
		answers: make(chan []unifiedevents.CodingAgentQuestionAnswer, 1), ctx: context.Background(), askedAt: now, expiresAt: now.Add(wait),
		turnID: api.currentConversationTurnExecutionID(sessionID), askedTurn: api.clarificationTurnToken(sessionID), nativeAsync: true, requestKind: requestKind, onSettled: onSettled}
	api.prepareWorkerForward(p)
	api.codingAgentClarificationsMu.Lock()
	if api.codingAgentClarifications == nil {
		api.codingAgentClarifications = map[string]*pendingCodingAgentClarification{}
	}
	if err := api.emitCodingAgentClarification(p, "requested", "", nil); err != nil {
		api.codingAgentClarificationsMu.Unlock()
		return "", err
	}
	api.codingAgentClarifications[p.promptID] = p
	api.codingAgentClarificationsMu.Unlock()
	log.Printf("[HUMAN_INPUT] session=%s prompt=%s provider=%s status=pending transport=no_wait expires_after=%s", sessionID, p.promptID, provider, formatQuestionWait(wait))
	api.expireRecoveredQuestion(p)
	api.startWorkerForwardTimer(p)
	result, err := json.Marshal(map[string]interface{}{"status": "shown", "prompt_id": p.promptID, "message": cursorQuestionShown})
	return string(result), err
}

func parseCodingAgentClarification(args map[string]interface{}) ([]unifiedevents.CodingAgentQuestionPrompt, error) {
	data, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("invalid clarification questions")
	}
	var input struct {
		Questions []unifiedevents.CodingAgentQuestionPrompt `json:"questions"`
	}
	if err := json.Unmarshal(data, &input); err != nil {
		return nil, fmt.Errorf("invalid clarification questions")
	}
	if len(input.Questions) == 0 || len(input.Questions) > 12 {
		return nil, fmt.Errorf("provide 1 to 12 questions")
	}
	ids := map[string]bool{}
	for i := range input.Questions {
		q := &input.Questions[i]
		q.ID, q.Question = strings.TrimSpace(q.ID), strings.TrimSpace(q.Question)
		if q.ID == "" || len(q.ID) > 100 || ids[q.ID] || q.Question == "" || len(q.Question) > 20000 || (len(q.Options) == 0 && !q.AllowOther) || len(q.Options) > 12 {
			return nil, fmt.Errorf("each question needs a unique id, text, and options or a custom answer field")
		}
		ids[q.ID] = true
		labels := map[string]bool{}
		for j := range q.Options {
			o := &q.Options[j]
			o.Label = strings.TrimSpace(o.Label)
			if o.Label == "" || len(o.Label) > 500 || len(o.Description) > 1000 || labels[o.Label] {
				return nil, fmt.Errorf("option labels must be nonempty and unique")
			}
			labels[o.Label] = true
		}
		if !q.MultiSelect && (q.MinSelections > 1 || q.MaxSelections > 1) {
			return nil, fmt.Errorf("selection bounds require multi_select")
		}
		min, max := clarificationSelectionBounds(*q)
		available := len(q.Options)
		if q.AllowOther {
			available++
		}
		if q.MinSelections < 0 || q.MaxSelections < 0 || min > max || min > available || max > available {
			return nil, fmt.Errorf("invalid selection bounds for %s", q.ID)
		}
	}
	return input.Questions, nil
}

func clarificationSelectionBounds(q unifiedevents.CodingAgentQuestionPrompt) (int, int) {
	if !q.MultiSelect {
		return 1, 1
	}
	min, max := q.MinSelections, q.MaxSelections
	if min == 0 {
		min = 1
	}
	if max == 0 {
		max = len(q.Options)
		if q.AllowOther {
			max++
		}
	}
	return min, max
}

func (api *StreamingAPI) emitCodingAgentClarification(p *pendingCodingAgentClarification, kind, outcome string, answers []unifiedevents.CodingAgentQuestionAnswer) error {
	if p.ask != nil {
		return nil // External questions belong only to their asking connection.
	}
	now := time.Now()
	data := &unifiedevents.CodingAgentQuestionEvent{
		BaseEventData: unifiedevents.BaseEventData{Timestamp: now, SessionID: p.sessionID, Metadata: map[string]interface{}{"turn_id": p.turnID}},
		Provider:      p.provider, PromptID: p.promptID, Kind: kind, Outcome: outcome, Answers: answers,
	}
	if p.requestKind != "" {
		data.Metadata["native_request_kind"] = p.requestKind
	}
	if p.recovered {
		data.Metadata["response_mode"] = "message"
	}
	if !p.expiresAt.IsZero() {
		data.Metadata["expires_at"] = p.expiresAt.UTC().Format(time.RFC3339Nano)
	}
	if kind == "requested" || kind == "recovered" {
		data.Questions = p.questions
	}
	if p.closureMessage != "" {
		data.Metadata["message"] = p.closureMessage
	}
	if p.forwardedTo != "" {
		data.Metadata["forwarded_to"] = p.forwardedTo
	}
	if !p.forwardAt.IsZero() && !p.forwardKept && (kind == "requested" || kind == "recovered") {
		data.Metadata["forward_at"] = p.forwardAt.UTC().Format(time.RFC3339Nano)
		data.Metadata["forward_parent"] = p.forwardParent
		data.Metadata["forward_minutes"] = p.forwardMinutes
		data.Metadata["forward_parent_key"] = p.forwardParentKey
	}
	if p.forwardState != "" {
		data.Metadata["forward_state"] = p.forwardState
	}
	return api.eventStore.AddEventChecked(p.sessionID, events.Event{
		ID: p.promptID + ":" + kind, Type: "coding_agent_question", Timestamp: now, SessionID: p.sessionID,
		Data: &unifiedevents.AgentEvent{Type: unifiedevents.CodingAgentQuestion, Timestamp: now, SessionID: p.sessionID, Component: "system", Data: data},
	})
}

// pendingCodingAgentQuestion reports a question, plan or command approval that is waiting for the person in this
// chat. It is the live waiter itself, so the tab and sidebar show "Needs you" for as long as the agent is really
// stopped on it, whoever started the turn. External Ask questions belong to their asking connection, not the tab.
func (api *StreamingAPI) pendingCodingAgentQuestion(sessionID string) (time.Time, string, bool) {
	if api == nil || sessionID == "" {
		return time.Time{}, "", false
	}
	api.codingAgentClarificationsMu.Lock()
	defer api.codingAgentClarificationsMu.Unlock()
	var p *pendingCodingAgentClarification
	for _, candidate := range api.codingAgentClarifications {
		if candidate != nil && candidate.sessionID == sessionID && candidate.ask == nil && candidate.forwardedTo == "" && (p == nil || candidate.askedAt.Before(p.askedAt) || candidate.askedAt.Equal(p.askedAt) && candidate.promptID < p.promptID) {
			p = candidate
		}
	}
	if p == nil || p.ask != nil {
		return time.Time{}, "", false
	}
	message := ""
	if len(p.questions) > 0 {
		message = p.questions[0].Question
		if runes := []rune(message); len(runes) > 160 {
			message = string(runes[:157]) + "..."
		}
	}
	return p.askedAt, message, true
}

// agentMessageQuestionTimeout bounds a question asked in a turn another agent's message started (owner, 2026-10-28:
// "much faster like 5 min"). Nobody may be at the tab, so after this the question gets the unattended answer and the
// chat stops showing "Needs you". A turn the person started keeps waiting until answered or stopped. Var for tests.
var agentMessageQuestionTimeout = 5 * time.Minute

// clarificationOutcomeUnanswered settles a card nobody answered in time; the chat says it was answered automatically.
const clarificationOutcomeUnanswered = "unanswered"

// errNoAttendingUser is the answer an unattended turn's question gets today (llmtypes.AskCodingAgentQuestion without
// a handler): each provider then declines it, rejects the plan or denies the command, as in a schedule.
var errNoAttendingUser = errors.New("no attending user; ask in your reply")

// codingAgentQuestionUnansweredAfter is how long this turn's questions wait for the person: only a turn delivered by
// another agent (AgentMessageInbox) is bounded.
func codingAgentQuestionUnansweredAfter(req *QueryRequest) time.Duration {
	if req != nil && strings.TrimSpace(req.AgentMessageInbox) != "" {
		return agentMessageQuestionTimeout
	}
	return 0
}

type questionUnansweredAfterKey struct{}

func withQuestionUnansweredAfter(ctx context.Context, after time.Duration) context.Context {
	if after <= 0 {
		return ctx
	}
	return context.WithValue(ctx, questionUnansweredAfterKey{}, after)
}

func formatQuestionWait(d time.Duration) string {
	if d > 0 && d%time.Minute == 0 {
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return d.String()
}

func (api *StreamingAPI) waitForCodingAgentClarification(ctx context.Context, sessionID, provider string, args map[string]interface{}) (string, error) {
	questions, err := parseCodingAgentClarification(args)
	if err != nil {
		return "", err
	}
	ask := crewAskInputFromContext(ctx)
	onSettled, settledByServer := ctx.Value(clarificationSettledKey{}).(func(bool, []unifiedevents.CodingAgentQuestionAnswer))
	requestKind := ""
	if kind, _ := args["native_request_kind"].(string); kind == "question" || kind == "command_approval" || kind == "plan_approval" || kind == "form" {
		requestKind = kind
	}
	if ask == nil && !settledByServer {
		// A worker turn's question goes to its parent chat (worker_chats.go); the agent gets the host's instruction.
		if text, handled := api.forwardWorkerQuestion(ctx, sessionID, provider, args); handled {
			return "", llmtypes.HostRedirect{Text: text}
		}
	}
	if ask != nil {
		if ask.Session != sessionID || api.currentConversationTurnExecutionID(sessionID) != ask.Query {
			return "", fmt.Errorf("this Ask turn has ended; read your chat for its current status")
		}
		if clarificationRequiresOwnerApproval(requestKind, settledByServer) {
			kindLabel := firstNonEmptyTrimmed(requestKind, "server_approval")
			log.Printf("[APPROVAL] event=refused reason=agent_caller session=%s query=%s kind=%s source=external_ask", sessionID, ask.Query, kindLabel)
			return "", fmt.Errorf("only the chat owner can approve %s in their own chat", kindLabel)
		}
		if err := validateCrewAskQuestions(args); err != nil {
			return "", err
		}
	}
	sharedSender := ""
	if sharedAsk, _ := ctx.Value(crewMacSharedAskKey{}).(*crewMacSharedAsk); sharedAsk != nil {
		sharedSender = strings.TrimSpace(sharedAsk.Sender)
	}
	p := &pendingCodingAgentClarification{sessionID: sessionID, provider: provider, promptID: clarificationPromptPrefix + uuid.NewString(), questions: questions, answers: make(chan []unifiedevents.CodingAgentQuestionAnswer, 1), ctx: ctx, askedAt: time.Now(), ask: ask, sharedSender: sharedSender, turnID: api.currentConversationTurnExecutionID(sessionID), askedTurn: api.clarificationTurnToken(sessionID), requestKind: requestKind}
	if after, _ := ctx.Value(questionUnansweredAfterKey{}).(time.Duration); after > 0 && ask == nil {
		p.expiresAt = p.askedAt.Add(after)
	}
	if settledByServer {
		p.onSettled = onSettled
	}
	api.prepareWorkerForward(p)
	api.codingAgentClarificationsMu.Lock()
	if api.codingAgentClarifications == nil {
		api.codingAgentClarifications = map[string]*pendingCodingAgentClarification{}
	}
	if api.codingAgentClarifications[sessionID] != nil {
		api.codingAgentClarificationsMu.Unlock()
		return "", fmt.Errorf("answer the pending clarification before asking another")
	}
	api.codingAgentClarifications[sessionID] = p
	if ask != nil {
		log.Printf("[CREW_ASK_INPUT] session=%s query=%s prompt=%s status=pending", sessionID, ask.Query, p.promptID)
	}
	err = api.emitCodingAgentClarification(p, "requested", "", nil)
	if err != nil {
		delete(api.codingAgentClarifications, sessionID)
	}
	api.codingAgentClarificationsMu.Unlock()
	if err != nil {
		return "", err
	}
	api.startWorkerForwardTimer(p)
	var unanswered <-chan time.Time
	after, _ := ctx.Value(questionUnansweredAfterKey{}).(time.Duration)
	if after > 0 && ask == nil {
		timer := time.NewTimer(after)
		defer timer.Stop()
		unanswered = timer.C
	}
	select {
	case <-unanswered:
		api.codingAgentClarificationsMu.Lock()
		if api.codingAgentClarifications[sessionID] == p {
			delete(api.codingAgentClarifications, sessionID)
			_ = api.emitCodingAgentClarification(p, "settled", clarificationOutcomeUnanswered, nil)
			api.codingAgentClarificationsMu.Unlock()
			log.Printf("[QUESTIONS] auto-answered after=%s session=%s reason=unanswered agent_message=true prompt=%s provider=%s", formatQuestionWait(after), sessionID, p.promptID, provider)
			return "", errNoAttendingUser
		}
		api.codingAgentClarificationsMu.Unlock()
		// The entry is gone: a person's answer was recorded first, or Stop, a newer question or teardown removed it.
		select {
		case answers := <-p.answers:
			result, err := json.Marshal(map[string]interface{}{"status": "answered", "prompt_id": p.promptID, "answers": answers})
			return string(result), err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	case answers := <-p.answers:
		log.Printf("[HUMAN_INPUT] prompt=%s session=%s provider=%s waiter=consumed after_ms=%d", p.promptID, sessionID, provider, time.Since(p.askedAt).Milliseconds())
		result, err := json.Marshal(map[string]interface{}{"status": "answered", "prompt_id": p.promptID, "answers": answers})
		return string(result), err
	case <-ctx.Done():
		api.codingAgentClarificationsMu.Lock()
		// A submitted answer wins if it was durably recorded before cancellation.
		if api.codingAgentClarifications[sessionID] == p {
			delete(api.codingAgentClarifications, sessionID)
			preserve := errors.Is(context.Cause(ctx), errAppRestart) && p.requestKind == "question" && p.ask == nil && (provider == "claude-code" || provider == "codex-cli")
			if !preserve {
				_ = api.emitCodingAgentClarification(p, "settled", "interrupted", nil)
			}
			api.codingAgentClarificationsMu.Unlock()
			if preserve {
				log.Printf("[HUMAN_INPUT] prompt=%s session=%s status=pending reason=restart_question_preserved", p.promptID, sessionID)
			}
			_, hasDeadline := ctx.Deadline()
			log.Printf("[HUMAN_INPUT] prompt=%s session=%s provider=%s waiter=interrupted after_ms=%d err=%v deadline_set=%t", p.promptID, sessionID, provider, time.Since(p.askedAt).Milliseconds(), ctx.Err(), hasDeadline)
			return "", ctx.Err()
		}
		api.codingAgentClarificationsMu.Unlock()
		// p.answers is buffered (size 1). If an answer was delivered before p was
		// removed from the map, return it; otherwise Stop/teardown evicted p without
		// answering, so do not block forever.
		select {
		case answers := <-p.answers:
			log.Printf("[HUMAN_INPUT] prompt=%s session=%s provider=%s waiter=consumed_after_cancel after_ms=%d", p.promptID, sessionID, provider, time.Since(p.askedAt).Milliseconds())
			result, err := json.Marshal(map[string]interface{}{"status": "answered", "prompt_id": p.promptID, "answers": answers})
			return string(result), err
		default:
			return "", ctx.Err()
		}
	}
}

// A typed answer is a short reply, except the changes asked for on a plan: those may be a whole review's findings
// sent from "Review with…" (#5573).
const (
	clarificationOtherLimit     = 2000
	clarificationPlanOtherLimit = 20000
)

func clarificationAnswers(questions []unifiedevents.CodingAgentQuestionPrompt, auto bool, input []codingAgentQuestionAnswerInput) ([]unifiedevents.CodingAgentQuestionAnswer, error) {
	return clarificationAnswersFor("", questions, auto, input)
}

func clarificationAnswersFor(requestKind string, questions []unifiedevents.CodingAgentQuestionPrompt, auto bool, input []codingAgentQuestionAnswerInput) ([]unifiedevents.CodingAgentQuestionAnswer, error) {
	otherLimit := clarificationOtherLimit
	if requestKind == "plan_approval" {
		otherLimit = clarificationPlanOtherLimit
	}
	if !auto && len(input) != len(questions) {
		return nil, fmt.Errorf("answer every question")
	}
	answers := make([]unifiedevents.CodingAgentQuestionAnswer, 0, len(questions))
	for i, q := range questions {
		min, max := clarificationSelectionBounds(q)
		var labels []string
		var other string
		if auto {
			if len(q.Options) < min {
				return nil, fmt.Errorf("type an answer for %s", q.ID)
			}
			for _, option := range q.Options[:min] {
				labels = append(labels, option.Label)
			}
		} else {
			if input[i].ID != q.ID {
				return nil, fmt.Errorf("question order changed")
			}
			labels = input[i].SelectedLabels
			other = strings.TrimSpace(input[i].OtherText)
			if len(labels) == 0 && input[i].SelectedLabel != "" {
				labels = []string{input[i].SelectedLabel}
			}
		}
		count := len(labels)
		if other != "" {
			if !q.AllowOther || len(other) > otherLimit {
				return nil, fmt.Errorf("custom answer is not allowed or too long for %s", q.ID)
			}
			count++
		}
		if count < min || count > max {
			return nil, fmt.Errorf("choose %d to %d options for %s", min, max, q.ID)
		}
		seen := map[string]bool{}
		for _, label := range labels {
			valid := false
			for _, option := range q.Options {
				if label == option.Label {
					valid = true
					break
				}
			}
			if !valid || seen[label] {
				return nil, fmt.Errorf("invalid option for %s", q.ID)
			}
			seen[label] = true
		}
		answers = append(answers, unifiedevents.CodingAgentQuestionAnswer{ID: q.ID, SelectedLabels: append([]string(nil), labels...), OtherText: other})
	}
	return answers, nil
}

// clarificationOutcome says what a submitted answer needs next: when the turn that asked has already ended, the
// waiting tool call can no longer hand the answer to the agent, so the server continues the chat itself.
type clarificationOutcome struct {
	askingTurnEnded bool
	message         string
}

func (api *StreamingAPI) submitCodingAgentClarification(sessionID, provider, promptID string, auto bool, input []codingAgentQuestionAnswerInput) error {
	_, err := api.submitCodingAgentClarificationOutcome(sessionID, provider, promptID, auto, input)
	return err
}

func (api *StreamingAPI) submitCodingAgentClarificationOutcome(sessionID, provider, promptID string, auto bool, input []codingAgentQuestionAnswerInput) (clarificationOutcome, error) {
	api.codingAgentClarificationsMu.Lock()
	defer api.codingAgentClarificationsMu.Unlock()
	p := api.codingAgentClarificationLocked(sessionID, promptID)
	if p == nil || p.promptID != promptID || p.provider != provider || p.ctx.Err() != nil {
		return clarificationOutcome{}, fmt.Errorf("clarification is no longer pending")
	}
	if p.ask != nil {
		return clarificationOutcome{}, fmt.Errorf("answer this question through the project Ask connection that started it")
	}
	answers, err := clarificationAnswersFor(p.requestKind, p.questions, auto, input)
	if err != nil {
		return clarificationOutcome{}, err
	}
	if p.nativeAsync && !p.recovered {
		api.lastQueryMu.RLock()
		_, admitted := api.lastQueryRequests[sessionID]
		api.lastQueryMu.RUnlock()
		if !admitted {
			return clarificationOutcome{}, fmt.Errorf("send a message in this chat before answering this question")
		}
	}
	if err := api.settleCodingAgentClarificationLocked(p, auto, input); err != nil {
		return clarificationOutcome{}, err
	}
	// One line per answer, ids and numbers only: was the agent's turn still running when the person answered?
	// An answer that arrives after its turn ended reaches a waiter nobody is reading (PLAT-825-35).
	current := api.clarificationTurnToken(sessionID)
	ended := clarificationAskingTurnEnded(p.askedTurn, current)
	log.Printf("[HUMAN_INPUT] prompt=%s session=%s provider=%s answered turn=%s asked_turn=%s asking_turn_ended=%t after_ms=%d", promptID, sessionID, provider, turnTokenKind(current), turnTokenKind(p.askedTurn), ended, time.Since(p.askedAt).Milliseconds())
	message := clarificationFollowUpMessage(p.questions, answers)
	if p.recovered {
		ended = true
		message = recoveredQuestionReply(p.questions, answers)
	} else if p.rcPrompt {
		ended = false
	} else if p.nativeAsync && codingAgentAsksWithoutWaiting(p.provider) {
		ended = true // The question tool already returned; nothing is waiting for this answer.
		message = clarificationFollowUpMessage(p.questions, answers) + "\n\n" + nativeAsyncQuestionContinue
	} else if p.nativeAsync {
		ended = true // Async tools already returned an acknowledgement, never an answer waiter.
		message = nativeAsyncQuestionReply(p.questions, answers)
	}
	return clarificationOutcome{askingTurnEnded: ended, message: message}, nil
}

// clarificationTurnToken names the turn running in a chat: what occupies it ("" when idle) and, for a retained CLI
// session, that turn's id, joined with "|".
func (api *StreamingAPI) clarificationTurnToken(sessionID string) string {
	occupant := api.conversationTurnOccupiedBy(sessionID)
	if occupant == "" && api.isSessionBusy(sessionID) {
		occupant = "busy_flag"
	}
	id := ""
	if retained, ok := mcpagent.LookupSession(sessionID); ok {
		id = retained.ActiveTurnID()
	}
	return occupant + "|" + id
}

func splitTurnToken(token string) (occupant, id string) {
	occupant, id, _ = strings.Cut(token, "|")
	return occupant, id
}

func turnTokenKind(token string) string {
	if occupant, _ := splitTurnToken(token); occupant != "" {
		return occupant
	}
	return "none"
}

// clarificationAskingTurnEnded: the turn that asked has ended when the chat is now idle, or when it has a different
// turn than the one that asked (a retained session's turn id changed).
func clarificationAskingTurnEnded(asked, current string) bool {
	occupant, id := splitTurnToken(current)
	if occupant == "" && id == "" {
		return true
	}
	_, askedID := splitTurnToken(asked)
	return askedID != "" && id != askedID
}

// clarificationFollowUpMessage is the follow-up in the person's words: what they chose.
func clarificationFollowUpMessage(questions []unifiedevents.CodingAgentQuestionPrompt, answers []unifiedevents.CodingAgentQuestionAnswer) string {
	parts := make([]string, 0, len(answers))
	for i, answer := range answers {
		chosen := append([]string(nil), answer.SelectedLabels...)
		if other := strings.TrimSpace(answer.OtherText); other != "" {
			chosen = append(chosen, other)
		}
		text := strings.Join(chosen, ", ")
		if len(answers) > 1 && i < len(questions) {
			label := strings.TrimSpace(questions[i].Header)
			if label == "" {
				label = strings.TrimSpace(questions[i].Question)
			}
			if len([]rune(label)) > 60 {
				label = string([]rune(label)[:60])
			}
			text = label + ": " + text
		}
		parts = append(parts, text)
	}
	return "You chose: " + strings.Join(parts, "; ")
}

// clarificationFollowUps remembers which prompts already started a follow-up turn, so an answer continues the chat
// once and never twice.
var clarificationFollowUps sync.Map

// startClarificationFollowUp continues the chat with the person's answer when the turn that asked has already ended.
// It sends "You chose: ..." the way the person typing it would (the same /api/query path and the same person), using
// the chat's last request for its settings. Logged either way, once per prompt id (PLAT-825-35).
func (api *StreamingAPI) startClarificationFollowUp(r *http.Request, sessionID, promptID, message string, recovered ...QueryRequest) {
	if _, already := clarificationFollowUps.LoadOrStore(promptID, true); already {
		return
	}
	api.lastQueryMu.RLock()
	prior, ok := api.lastQueryRequests[sessionID]
	api.lastQueryMu.RUnlock()
	if len(recovered) == 1 {
		prior, ok = recovered[0], true
	}
	if !ok {
		log.Printf("[HUMAN_INPUT] prompt=%s session=%s followup=skipped reason=no_prior_request", promptID, sessionID)
		return
	}
	prior.Query = message
	body, err := json.Marshal(prior)
	if err != nil {
		log.Printf("[HUMAN_INPUT] prompt=%s session=%s followup=skipped reason=encode_failed", promptID, sessionID)
		return
	}
	ctx := context.WithoutCancel(r.Context())
	go func() {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "/api/query", bytes.NewReader(body))
		if err != nil {
			log.Printf("[HUMAN_INPUT] prompt=%s session=%s followup=skipped reason=request_failed", promptID, sessionID)
			return
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Session-ID", sessionID)
		recorder := httptest.NewRecorder()
		api.handleQuery(recorder, request)
		log.Printf("[HUMAN_INPUT] prompt=%s session=%s followup=started status=%d", promptID, sessionID, recorder.Code)
	}()
}

// Caller holds codingAgentClarificationsMu. Blocking tools have one waiter per
// chat; independent native async cards are keyed by their stable prompt ID.
func (api *StreamingAPI) codingAgentClarificationLocked(sessionID, promptID string) *pendingCodingAgentClarification {
	if p := api.codingAgentClarifications[sessionID]; p != nil && p.sessionID == sessionID && p.promptID == promptID {
		return p
	}
	if p := api.codingAgentClarifications[promptID]; p != nil && (p.nativeAsync || p.recovered || p.rcPrompt) && p.sessionID == sessionID {
		return p
	}
	return nil
}

// Caller holds codingAgentClarificationsMu. Choice validation and consuming the
// waiter are shared by native UI cards and scoped external Ask answers.
func (api *StreamingAPI) settleCodingAgentClarificationLocked(p *pendingCodingAgentClarification, auto bool, input []codingAgentQuestionAnswerInput) error {
	answers, err := clarificationAnswersFor(p.requestKind, p.questions, auto, input)
	if err != nil {
		return err
	}
	if err := api.emitCodingAgentClarification(p, "settled", "answered", answers); err != nil {
		return err
	}
	if p.nativeAsync || p.recovered || p.rcPrompt {
		delete(api.codingAgentClarifications, p.promptID)
	} else {
		delete(api.codingAgentClarifications, p.sessionID)
	}
	if p.onSettled != nil {
		p.onSettled(auto, answers)
	}
	if p.ask == nil && !auto && p.requestKind == "plan_approval" && planApprovalExplicitlyApproved(answers) {
		if clearNativePlanTurn(p.sessionID) {
			log.Printf("[PLAN_MODE] session=%s action=guard_cleared prompt=%s reason=plan_approved", p.sessionID, p.promptID)
		}
	}
	p.answers <- answers
	return nil
}

// planApprovalExplicitlyApproved matches planAnswerDenial in claudecode_sdk.go:
// only an explicit "Approve" with no requested-changes text lifts plan mode.
func planApprovalExplicitlyApproved(answers []unifiedevents.CodingAgentQuestionAnswer) bool {
	return len(answers) == 1 &&
		strings.TrimSpace(answers[0].OtherText) == "" &&
		len(answers[0].SelectedLabels) == 1 &&
		answers[0].SelectedLabels[0] == "Approve"
}

// clarificationRequiresOwnerApproval reports prompts that grant command/file
// execution, repo script trust, or permission-mode changes. Only the human
// owner (or an explicitly admitted pairing teammate via pair_answer) may settle
// them; external Ask and shared-agent callers can answer ordinary questions only.
func clarificationRequiresOwnerApproval(requestKind string, hasOnSettled bool) bool {
	return hasOnSettled || requestKind == "command_approval" || requestKind == "plan_approval"
}

// Since #3469 ("one agent, one chat"), another person's shared-agent turn runs
// in the owner's own chat session. Require both matching sender-turn ownership
// and an ordinary (non-approval) prompt so a shared caller can never answer a
// prompt from the owner's own turn or approve commands, plans, or repo setup.
// Never follow an ended question into a new turn under the owner's identity.
func (api *StreamingAPI) submitSharedAgentQuestion(sessionID, senderID, provider, promptID string, auto bool, input []codingAgentQuestionAnswerInput) error {
	api.codingAgentClarificationsMu.Lock()
	defer api.codingAgentClarificationsMu.Unlock()
	p := api.codingAgentClarifications[sessionID]
	if p == nil || p.promptID != promptID || p.provider != provider || p.ctx.Err() != nil || p.ask != nil || p.nativeAsync || p.recovered || clarificationAskingTurnEnded(p.askedTurn, api.clarificationTurnToken(sessionID)) {
		return fmt.Errorf("this question is no longer pending")
	}
	senderID = strings.TrimSpace(senderID)
	if senderID == "" || p.sharedSender == "" || p.sharedSender != senderID {
		log.Printf("[APPROVAL] event=refused reason=sender_mismatch session=%s prompt=%s kind=%s source=shared_agent", sessionID, p.promptID, firstNonEmptyTrimmed(p.requestKind, "question"))
		return fmt.Errorf("this question is no longer pending")
	}
	if clarificationRequiresOwnerApproval(p.requestKind, p.onSettled != nil) {
		log.Printf("[APPROVAL] event=refused reason=agent_caller session=%s prompt=%s kind=%s source=shared_agent", sessionID, p.promptID, firstNonEmptyTrimmed(p.requestKind, "server_approval"))
		return fmt.Errorf("only the chat owner can approve commands, plans or repo setup")
	}
	return api.settleCodingAgentClarificationLocked(p, auto, input)
}

func recoveredQuestionReply(questions []unifiedevents.CodingAgentQuestionPrompt, answers []unifiedevents.CodingAgentQuestionAnswer) string {
	var lines []string
	for i, answer := range answers {
		values := append([]string(nil), answer.SelectedLabels...)
		if answer.OtherText != "" {
			values = append(values, answer.OtherText)
		}
		lines = append(lines, questions[i].Question+"\nAnswer: "+strings.Join(values, ", "))
	}
	return "[Answer to your earlier question after the app restarted]\n" + strings.Join(lines, "\n\n")
}

// The person answers now, with their current claims. Reuse only that same
// person's durable runtime selectors and re-enter ordinary query admission.
func (api *StreamingAPI) recoveredQuestionRequest(r *http.Request, sessionID, promptID string) (*QueryRequest, error) {
	api.codingAgentClarificationsMu.Lock()
	p := api.codingAgentClarificationLocked(sessionID, promptID)
	recovered := p != nil && p.recovered
	api.codingAgentClarificationsMu.Unlock()
	if !recovered {
		return nil, nil
	}
	user := GetUserIDFromContext(r.Context())
	if !websiteDeviceClaims(GetUserFromContext(r.Context())) || api.eventStore == nil || api.eventStore.GetSessionOwner(sessionID) != user {
		return nil, fmt.Errorf("Answer this question in your own chat")
	}
	lock := productConversationRegistryMutex(restartContinuePath(user))
	lock.Lock()
	document, err := api.readRestartContinueRecords(r.Context(), user)
	lock.Unlock()
	if err != nil {
		return nil, fmt.Errorf("Could not restore this chat's settings; send a message in the chat and try again")
	}
	record, ok := document.Chats[sessionID]
	if !ok || record.SessionID != sessionID || record.QueryID == "" {
		return nil, fmt.Errorf("Send a message in this chat before answering this earlier question")
	}
	req := record.Request
	req.Query, req.Message = "", ""
	req.IsAutoNotification, req.DisableLiveInputDelivery = false, false
	req.TriggeredBy, req.TriggeredByLabel, req.DeliveryMode = "interactive", "", ""
	req.CostSourceID, req.CostSourceLabel, req.CostSourceRunID = "", "", ""
	req.AgentMessageFromOtherPerson, req.AskedBy = false, ""
	req.BotPlatform, req.BotChannelID, req.BotThreadTS = "", "", ""
	req.BotConnectionID, req.BotUserID, req.BotUserName, req.BotUserEmail = "", "", "", ""
	req.RequestedSkillID, req.AgentMessageInbox = "", ""
	req.ExecutionOptions, req.PendingAttachments = nil, nil
	return &req, nil
}

// supersedeOpenQuestions closes the ordinary question cards asked before the person's new message: the person moved
// on by typing instead of clicking, so the message is their answer. Covers cards kept across a restart (#4021) and
// questions whose tool already returned (Cursor's request_clarification, Codex async questions): nothing waits on
// those, and an open one kept the chat on "Waiting for your input" for 24 hours under every later turn (#9013).
// Approvals with a callback, external Ask questions and questions forwarded to a parent chat stay open. before keeps
// a question the new turn itself asks.
func (api *StreamingAPI) supersedeOpenQuestions(sessionID string, before time.Time) {
	api.codingAgentClarificationsMu.Lock()
	defer api.codingAgentClarificationsMu.Unlock()
	for key, p := range api.codingAgentClarifications {
		if !questionSupersededByNewMessage(p, sessionID, before) {
			continue
		}
		p.closureMessage = "You sent a new message instead, so this earlier question was closed."
		if err := api.emitCodingAgentClarification(p, "settled", clarificationOutcomeUnanswered, nil); err != nil {
			log.Printf("[HUMAN_INPUT] session=%s prompt=%s status=supersede_failed", sessionID, p.promptID)
			continue
		}
		delete(api.codingAgentClarifications, key)
		log.Printf("[HUMAN_INPUT] session=%s prompt=%s provider=%s status=unanswered reason=new_message recovered=%t", sessionID, p.promptID, p.provider, p.recovered)
	}
}

func questionSupersededByNewMessage(p *pendingCodingAgentClarification, sessionID string, before time.Time) bool {
	if p == nil || p.sessionID != sessionID || p.ask != nil || p.forwardedTo != "" || p.onSettled != nil || !(p.recovered || p.nativeAsync) {
		return false
	}
	if p.requestKind != "" && p.requestKind != "question" {
		return false
	}
	return p.recovered || p.askedAt.Before(before)
}

func (api *StreamingAPI) hasRecoveredQuestion(sessionID string) bool {
	api.codingAgentClarificationsMu.Lock()
	defer api.codingAgentClarificationsMu.Unlock()
	for _, p := range api.codingAgentClarifications {
		if p.sessionID == sessionID && p.recovered && (p.expiresAt.IsZero() || p.expiresAt.After(time.Now())) {
			return true
		}
	}
	return false
}
