package server

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

// Worker chats (#5592, owner 4 Dec): a chat an agent opened or forked under itself works for it. In a turn its parent
// started, its questions, plan approvals and forms go to the parent's inbox instead of the person: the parent answers
// from what it knows or asks the person itself. The chat shows "Waiting on parent", never "Needs you", and alerts no
// one. A turn the person typed, a schedule or another agent's message is not a worker turn and behaves as before.

// workerOn: this chat sends its questions to its parent. Any sub-chat with a parent (ForkedFrom != "") defaults
// to worker ON unless explicitly turned off (Worker == false, owner 8 Dec): this covers both new forks (except /btw
// and second-opinion reviews, which save Worker=false) and existing sub-chats where Worker was unset (nil). A chat
// or group moved under another agent stays non-worker when Make worker is unchecked (fork_parent.go saves Worker=false).
// A chat nested under another chat is its worker, always (owner, 18 Dec, #8963): a chat that doesn't need to be
// a worker is not nested. Turning Worker off moves it out (product_conversation_registry.go).
func (identity ProductAgentIdentity) workerOn() bool {
	return strings.TrimSpace(identity.ForkedFrom) != ""
}

// workerAssumes: a worker that carries on with the likeliest answer instead of waiting for its parent's.
func (identity ProductAgentIdentity) workerAssumes() bool {
	return identity.WorkerOnQuestion == workerOnQuestionAssume
}

const workerOnQuestionAssume = "assume"

// workerQuestionCap is how many questions one worker task may send its parent before it decides alone.
const workerQuestionCap = 6

// workerTurn is a running worker turn: which chat, which parent, and the parent's task inbox it answers in.
type workerTurn struct {
	Owner      string
	ChatKey    string
	Name       string
	ParentKey  string
	ParentName string
	Inbox      string
	Assume     bool
}

// workerTurns holds the sessions whose running turn is a worker turn (session -> workerTurn), like nativePlanTurns.
var workerTurns sync.Map

// workerSenders keeps each chat session's own send_message (session -> *agentSendHolder), so a worker's question is
// sent to its parent the way the agent would send it.
var workerSenders sync.Map

type workerQuestionCounter struct {
	count    atomic.Int64
	lastSeen atomic.Int64
}

// workerQuestionCounts counts the questions sent per parent inbox (inbox -> *workerQuestionCounter).
var workerQuestionCounts sync.Map

// workerTurnFor decides at turn start whether this turn is a worker turn: the chat is a worker and the turn was
// delivered by a message from its own parent chat. Logged for agent-message turns only.
func workerTurnFor(ctx context.Context, owner, sessionID string, tab chatContextTab) (workerTurn, bool) {
	delivery, _ := ctx.Value(deliveredAgentMessageKey{}).(map[string]interface{})
	if delivery["source"] != "agent_message" {
		return workerTurn{}, false
	}
	sender, _ := delivery["sender_chat_key"].(string)
	senderUser, _ := delivery["sender_user_id"].(string)
	inbox, _ := delivery["agent_message_inbox"].(string)
	parent := strings.TrimSpace(tab.Identity.ForkedFrom)
	reason := ""
	switch {
	case parent == "":
		reason = "no_parent"
	case !tab.Identity.workerOn():
		reason = "flag_off"
	case sender == "" || sender != parent || senderUser != owner:
		reason = "other_sender"
	case inbox == "":
		reason = "no_inbox"
	}
	if reason != "" {
		logOnChange("worker_not|"+sessionID, "[WORKER] event=not_worker session=%s chat=%s reason=%s", sessionID, tab.Record.ConversationKey, reason)
		return workerTurn{}, false
	}
	label, _ := delivery["sender_label"].(string)
	w := workerTurn{Owner: owner, ChatKey: tab.Record.ConversationKey, Name: firstNonEmptyTrimmed(tab.Identity.Name, "your worker"),
		ParentKey: parent, ParentName: firstNonEmptyTrimmed(label, "your parent chat"), Inbox: inbox, Assume: tab.Identity.workerAssumes()}
	log.Printf("[WORKER] event=turn session=%s chat=%s parent=%s inbox=%s mode=%s", sessionID, w.ChatKey, parent, inbox, map[bool]string{true: "assume", false: "wait"}[w.Assume])
	return w, true
}

// markWorkerTurn records a worker turn for its session until the returned func ends it. The parent's message that
// started it answers the worker's open questions and supersedes any active next-steps card.
func (api *StreamingAPI) markWorkerTurn(sessionID string, w workerTurn) func() {
	api.closeWorkerQuestions(sessionID, w.ParentName)
	api.workerForwardAnswered(sessionID, w.ParentName)
	setWorkerKept(sessionID, false, "parent_message")
	api.resolveNextCard(sessionID, "", "parent_turn")
	workerTurns.Store(sessionID, w)
	return func() { workerTurns.CompareAndDelete(sessionID, w) }
}

// workerTurnOf is the calling session's running worker turn (a virtual-tool scope session:vt:<trace> counts).
func workerTurnOf(sessionID string) (workerTurn, bool) {
	base := strings.TrimSpace(sessionID)
	if i := strings.Index(base, ":vt:"); i >= 0 {
		base = base[:i]
	}
	if base == "" {
		return workerTurn{}, false
	}
	value, found := workerTurns.Load(base)
	if !found {
		return workerTurn{}, false
	}
	w, ok := value.(workerTurn)
	return w, ok
}

type workerSendKey struct{}

const (
	workerSendQuestion = "question" // waits on the parent (agentTaskAwaitingParent)
	workerSendNote     = "note"     // tells the parent; the worker carries on
)

// workerSendKind is the server's own worker send on ctx ("" for every other send).
func workerSendKind(ctx context.Context) string {
	kind, _ := ctx.Value(workerSendKey{}).(string)
	return kind
}

// forwardWorkerQuestion sends a worker turn's question, plan approval or form to its parent and returns what the
// agent is told instead of an answer. handled is false outside a worker turn, for an external Ask, or when the
// message could not be sent: the question then goes to the person as before.
func (api *StreamingAPI) forwardWorkerQuestion(ctx context.Context, sessionID, provider string, args map[string]interface{}) (string, bool) {
	w, ok := workerTurnOf(sessionID)
	if !ok || crewAskInputFromContext(ctx) != nil {
		return "", false
	}
	kind, _ := args["native_request_kind"].(string)
	if kind == "command_approval" {
		log.Printf("[WORKER] event=approval_denied session=%s parent=%s provider=%s", sessionID, w.ParentKey, provider)
		return fmt.Sprintf("Not approved: you work for %s and can't ask the person for approvals. Do it another way, or ask %s for it in your reply.", w.ParentName, w.ParentName), true
	}
	questions, err := parseCodingAgentClarification(args)
	if err != nil {
		return "", false
	}
	nowUnix := time.Now().Unix()
	counterVal, loaded := workerQuestionCounts.LoadOrStore(w.Inbox, &workerQuestionCounter{})
	counter := counterVal.(*workerQuestionCounter)
	counter.lastSeen.Store(nowUnix)
	count := int(counter.count.Add(1))
	if !loaded {
		cutoff := nowUnix - int64((24 * time.Hour).Seconds())
		workerQuestionCounts.Range(func(k, v any) bool {
			if c, ok := v.(*workerQuestionCounter); ok && c.lastSeen.Load() < cutoff {
				workerQuestionCounts.Delete(k)
			}
			return true
		})
	}
	if count > workerQuestionCap {
		log.Printf("[WORKER] event=cap_reached session=%s inbox=%s count=%d", sessionID, w.Inbox, count)
		if count == workerQuestionCap+1 {
			_ = api.sendWorkerMessage(ctx, sessionID, w, workerSendNote, fmt.Sprintf("[Note from your worker %s] I have asked you %d questions on this task, so from now on I decide myself and say what I assumed in my report.", w.Name, workerQuestionCap))
		}
		return fmt.Sprintf("You have asked %s %d questions on this task. Decide yourself and say what you assumed in your report.", w.ParentName, workerQuestionCap), true
	}
	sendKind, text := workerSendQuestion, workerQuestionText(w, questions)
	if w.Assume {
		sendKind, text = workerSendNote, workerAssumeText(w, questions)
	}
	p := &pendingCodingAgentClarification{sessionID: sessionID, provider: provider, promptID: clarificationPromptPrefix + "async-" + uuid.NewString(), questions: questions,
		answers: make(chan []unifiedevents.CodingAgentQuestionAnswer, 1), ctx: context.Background(), askedAt: time.Now(), expiresAt: time.Now().Add(24 * time.Hour),
		turnID: api.currentConversationTurnExecutionID(sessionID), askedTurn: api.clarificationTurnToken(sessionID), nativeAsync: true, requestKind: firstNonEmptyTrimmed(kind, "question"), forwardedTo: w.ParentName, waitsOnParent: !w.Assume}
	p.onSettled = func(auto bool, answers []unifiedevents.CodingAgentQuestionAnswer) {
		if auto || len(answers) == 0 {
			return
		}
		// The person answered the worker's card first: the parent need not answer.
		log.Printf("[WORKER] event=answered session=%s by=person inbox=%s ms=%d", sessionID, w.Inbox, time.Since(p.askedAt).Milliseconds())
		go func() {
			_ = api.sendWorkerMessage(context.WithoutCancel(ctx), sessionID, w, workerSendNote, fmt.Sprintf("[Note from your worker %s] The person answered my question themselves: %s. Don't answer it.", w.Name, recoveredQuestionReply(questions, answers)))
		}()
	}
	if err := api.sendWorkerMessage(ctx, sessionID, w, sendKind, text); err != nil {
		log.Printf("[WORKER] event=send_failed session=%s inbox=%s reason=%q", sessionID, w.Inbox, err.Error())
		return "", false
	}
	api.codingAgentClarificationsMu.Lock()
	if api.codingAgentClarifications == nil {
		api.codingAgentClarifications = map[string]*pendingCodingAgentClarification{}
	}
	if err := api.emitCodingAgentClarification(p, "requested", "", nil); err == nil {
		api.codingAgentClarifications[p.promptID] = p
	}
	api.codingAgentClarificationsMu.Unlock()
	api.expireRecoveredQuestion(p)
	log.Printf("[WORKER] event=question_sent session=%s parent=%s inbox=%s kind=%s on_question=%s count=%d provider=%s", sessionID, w.ParentKey, w.Inbox, p.requestKind, map[bool]string{true: "assume", false: "wait"}[w.Assume], count, provider)
	if w.Assume {
		return fmt.Sprintf("Sent to %s. Carry on with the most likely answer, say in your report what you assumed, and change course if %s answers differently.", w.ParentName, w.ParentName), true
	}
	return fmt.Sprintf("%s has your question: you work for it, so it answers instead of the person. End your turn now with one short line; its answer arrives as your next message. Don't ask again.", w.ParentName), true
}

// sendWorkerMessage sends text to the worker's parent in its task inbox, with the chat's own send_message.
func (api *StreamingAPI) sendWorkerMessage(ctx context.Context, sessionID string, w workerTurn, kind, text string) error {
	value, ok := workerSenders.Load(sessionID)
	holder, _ := value.(*agentSendHolder)
	if !ok || holder == nil || holder.send == nil {
		return fmt.Errorf("this chat cannot send messages")
	}
	_, err := holder.send(context.WithValue(ctx, workerSendKey{}, kind), map[string]interface{}{"inbox_id": w.Inbox, "message": text, "status": "in_progress"})
	return err
}

// closeWorkerQuestions closes a session's forwarded cards once its parent has written back.
func (api *StreamingAPI) closeWorkerQuestions(sessionID, parent string) {
	api.codingAgentClarificationsMu.Lock()
	defer api.codingAgentClarificationsMu.Unlock()
	for id, p := range api.codingAgentClarifications {
		if p == nil || p.sessionID != sessionID || p.forwardedTo == "" {
			continue
		}
		p.closureMessage = "Answered by " + parent + "."
		_ = api.emitCodingAgentClarification(p, "settled", "closed", nil)
		delete(api.codingAgentClarifications, id)
		log.Printf("[WORKER] event=answered session=%s by=parent prompt=%s ms=%d", sessionID, p.promptID, time.Since(p.askedAt).Milliseconds())
	}
}

// workerForwardedEvent: a question card a worker sent to its parent; it alerts no one.
func workerForwardedEvent(event events.Event) bool {
	agentEvent := event.Data
	if agentEvent == nil {
		return false
	}
	question, ok := agentEvent.Data.(*unifiedevents.CodingAgentQuestionEvent)
	if !ok || question == nil {
		return false
	}
	forwarded, _ := question.Metadata["forwarded_to"].(string)
	return forwarded != ""
}

// workerPassUpRules tell the parent when a worker's question is its own to answer and when it is the person's.
const workerPassUpRules = "Answer it yourself from your brief, your chat, the repo and the decisions log, and reply here; your reply starts my next turn. " +
	"Ask your person in your own chat (end your reply with a ```next card) only for money, access, sharing or Team membership, secrets, deleting or migrating data, client-server deploys, anything outward-facing, or what they said they decide; then tell me you are waiting on them and pass their answer on. " +
	"If you are a worker yourself, ask your own parent instead."

func workerQuestionLines(questions []unifiedevents.CodingAgentQuestionPrompt) string {
	var b strings.Builder
	for i, q := range questions {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(q.Question)
		if len(q.Options) > 0 {
			labels := make([]string, 0, len(q.Options))
			for _, option := range q.Options {
				labels = append(labels, option.Label)
			}
			b.WriteString("\nOptions: " + strings.Join(labels, " / "))
		}
	}
	return b.String()
}

func workerQuestionText(w workerTurn, questions []unifiedevents.CodingAgentQuestionPrompt) string {
	return fmt.Sprintf("[Question from your worker %s]\n%s\n\n%s", w.Name, workerQuestionLines(questions), workerPassUpRules)
}

func workerAssumeText(w workerTurn, questions []unifiedevents.CodingAgentQuestionPrompt) string {
	return fmt.Sprintf("[Note from your worker %s] I am carrying on with the most likely answer to:\n%s\n\nReply here only if that is wrong.", w.Name, workerQuestionLines(questions))
}

// workerTurnLine is the per-turn note of a worker turn: it tells the agent where its questions go, also for apps
// that can only cancel a question without saying why.
func workerTurnLine(w workerTurn) string {
	then := "end your turn and wait for its answer"
	if w.Assume {
		then = "carry on with the most likely answer and say what you assumed"
	}
	return fmt.Sprintf("Worker: you work for %s. You can't ask the person; your questions and approvals go to %s. If one comes back cancelled or declined, that is why: %s. Your report says what you assumed.", w.ParentName, w.ParentName, then)
}

// workerRefusal is what a worker gets when it tries to ask the person itself.
func workerRefusal(w workerTurn) string {
	return fmt.Sprintf("You work for %s, so you can't ask the person yourself: put this to %s in your reply in its task inbox (%s). It asks the person when the decision is theirs.", w.ParentName, w.ParentName, w.Inbox)
}

// chatWorkerView is the chat menu's Worker row: on or off, and the parent its questions go to.
type chatWorkerView = apicontract.ChatWorkerView

// chatWorkerViewFor is the Worker row of a chat with a parent; nil for a chat with none.
func chatWorkerViewFor(ctx context.Context, owner string, tab chatContextTab) *chatWorkerView {
	parent := strings.TrimSpace(tab.Identity.ForkedFrom)
	if parent == "" {
		return nil
	}
	name := "its parent chat"
	if identity, err := defaultProductConversationRegistryStore().agentIdentity(ctx, owner, tab.ProfileID, parent); err == nil && strings.TrimSpace(identity.Name) != "" {
		name = strings.TrimSpace(identity.Name)
	}
	return &chatWorkerView{On: tab.Identity.workerOn(), Parent: name, ForwardMinutes: workerForwardMinutes(tab.Identity)}
}

// saveSpawnWorker saves a new chat's Worker choice when an agent opens or forks it: a chat beside its maker, in a
// group or in another project is its own agent, never a worker; under its maker it is one unless worker=false.
func saveSpawnWorker(ctx context.Context, userID, profileID, key string, own bool, args map[string]interface{}) {
	if key == "" {
		return
	}
	on := !own
	if value, ok := args["worker"].(bool); ok && !value {
		on = false
	}
	change := chatContextChange{Worker: &on}
	if on && strings.TrimSpace(stringToolArg(args, "on_question")) == workerOnQuestionAssume {
		assume := workerOnQuestionAssume
		change.OnQuestion = &assume
	}
	if _, err := defaultProductConversationRegistryStore().setChatContextOptions(ctx, userID, profileID, key, change, userID); err != nil {
		log.Printf("[WORKER] event=spawn_save_failed chat=%s err=%q", key, err.Error())
	}
}

// workerAwaitingParent names the parent a worker chat waits on, while it has a question its parent hasn't answered.
func (api *StreamingAPI) workerAwaitingParent(sessionID string) string {
	api.codingAgentClarificationsMu.Lock()
	defer api.codingAgentClarificationsMu.Unlock()
	for _, p := range api.codingAgentClarifications {
		if p != nil && p.sessionID == sessionID && p.waitsOnParent {
			return p.forwardedTo
		}
	}
	// A question sent to the parent after the person didn't answer (worker_forward.go) waits on it too.
	if value, ok := workerForwardsOut.Load(sessionID); ok {
		return value.(workerForwardOut).Parent
	}
	return ""
}

// workerForwardDue is when a worker chat's question waiting on the person goes to its parent (worker_forward.go,
// #6139), for the left menu's countdown; nil when no question is counting down.
func (api *StreamingAPI) workerForwardDue(sessionID string) *time.Time {
	api.codingAgentClarificationsMu.Lock()
	defer api.codingAgentClarificationsMu.Unlock()
	var due *time.Time
	for _, p := range api.codingAgentClarifications {
		if p == nil || p.sessionID != sessionID || p.forwardAt.IsZero() || p.forwardKept || p.forwardedTo != "" {
			continue
		}
		if due == nil || p.forwardAt.Before(*due) {
			at := p.forwardAt.UTC()
			due = &at
		}
	}
	return due
}

// workerAddedMessage tells a parent that the person made one of its chats its worker by hand (owner, 5 Dec): the
// parent did not open it, so it would not otherwise know that the chat's questions now come to it.
const workerAddedMessage = "[Worker added] %s is now your worker. Its questions come to you, not to your person: answer them in their thread, and ask your person only when the decision is theirs. To give it work, send messages action=ask with target=%s. Read \"Managing a worker\" in the crew-agents skill for how."

// workerModeOnMessage tells the worker itself (owner, 5 Dec: "it didn't send a msg to the actual agent").
const workerModeOnMessage = "[Worker mode on] You now work for %s. In turns %s starts, your questions and approvals go to it, not to the person; report back in its task thread with status=done (the result and what you assumed) or blocked. A turn the person types to you is theirs. Read \"Working as a worker\" in the crew-agents skill. Nothing to do now: wait for a task from %s."

// workerRemovedMessage and workerModeOffMessage tell both sides when the person turns Worker off (owner, 5 Dec).
const workerRemovedMessage = "[Worker removed] %s is no longer your worker: its questions go to your person now, and it does not report to you. Message it like any other agent if you still need it."
const workerModeOffMessage = "[Worker mode off] You no longer work for %s: when you need to ask something, ask the person directly. Finish or hand back any task %s already gave you as usual. Nothing to do now."

// workerAddedRetries is how many times a busy chat is tried again, a minute apart, before the notice is dropped.
const workerAddedRetries = 30

// tellWorkerChange tells both sides when the person turns Worker on or off by hand: one turn in the parent and one
// in the worker, each once its current reply ends.
// tellWorker false tells only the parent: a worker moved to another chat hears once, from the new one's side.
func (api *StreamingAPI) tellWorkerChange(ctx context.Context, owner string, worker chatContextTab, on, tellWorker bool) {
	parentKey := strings.TrimSpace(worker.Identity.ForkedFrom)
	parent, found, err := crewTabForKey(ctx, owner, worker.ProfileID, parentKey, worker.Record.WorkspacePath)
	if err != nil || !found || strings.TrimSpace(parent.Record.SessionID) == "" {
		log.Printf("[WORKER] event=parent_told chat=%s parent=%s outcome=skipped reason=parent_not_found", worker.Record.ConversationKey, parentKey)
		return
	}
	name := strings.TrimSpace(worker.Identity.Name)
	if name == "" {
		name = "A chat under you"
	}
	parentName := strings.TrimSpace(parent.Identity.Name)
	if parentName == "" {
		parentName = "the chat above you"
	}
	address := bridgeChatAddress(owner, worker.ProfileID, crewResourceProjectID(worker.Record.ConversationKey), worker.Record.ConversationKey)
	if _, err := api.registerHostedBridgeChat(ctx, owner, hostedBridgeBinding{Profile: worker.ProfileID, Project: crewResourceProjectID(worker.Record.ConversationKey), Chat: worker.Record.ConversationKey}); err != nil {
		address = "its address from messages action=list_agents"
	}
	if !on {
		if tellWorker {
			go api.tellChatOnce(ctx, owner, worker.Record, fmt.Sprintf(workerModeOffMessage, parentName, parentName), workerModeOffTrigger, "worker_told", worker.Record.ConversationKey, parentKey)
		}
		api.tellChatOnce(ctx, owner, parent.Record, fmt.Sprintf(workerRemovedMessage, name), workerRemovedTrigger, "parent_told", worker.Record.ConversationKey, parentKey)
		return
	}
	go api.tellChatOnce(ctx, owner, worker.Record, fmt.Sprintf(workerModeOnMessage, parentName, parentName, parentName), workerModeOnTrigger, "worker_told", worker.Record.ConversationKey, parentKey)
	api.tellChatOnce(ctx, owner, parent.Record, fmt.Sprintf(workerAddedMessage, name, address), workerAddedTrigger, "parent_told", worker.Record.ConversationKey, parentKey)
}

// tellChatOnce starts one turn with text in a chat once it is free (tried each minute, up to workerAddedRetries).
func (api *StreamingAPI) tellChatOnce(ctx context.Context, owner string, record ProductConversationRecord, text, trigger, event, chatKey, parentKey string) {
	session := record.SessionID
	if strings.TrimSpace(session) == "" {
		log.Printf("[WORKER] event=%s chat=%s parent=%s outcome=skipped reason=no_session", event, chatKey, parentKey)
		return
	}
	for attempt := 0; ; attempt++ {
		if !api.isSessionBusyForAutoNotification(session) && len(api.conversationQueueOwners(session)) == 0 {
			break
		}
		if attempt >= workerAddedRetries {
			log.Printf("[WORKER] event=%s chat=%s parent=%s session=%s outcome=skipped reason=busy attempts=%d", event, chatKey, parentKey, session, attempt)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(workerAddedRetryDelay):
		}
	}
	// Start the turn the way an agent message does, so a chat that has not run since the app started (no live agent
	// to wake) is told too.
	if err := api.startNoticeTurn(ctx, owner, record, text, trigger); err != nil {
		log.Printf("[WORKER] event=%s chat=%s parent=%s session=%s outcome=not_started reason=%q", event, chatKey, parentKey, session, err.Error())
		return
	}
	log.Printf("[WORKER] event=%s chat=%s parent=%s session=%s outcome=delivered", event, chatKey, parentKey, session)
}

// workerAddedTrigger and workerModeOnTrigger mark the two turns so each chat shows its quiet line.
const (
	workerAddedTrigger   = "worker_added"
	workerModeOnTrigger  = "worker_mode_on"
	workerRemovedTrigger = "worker_removed"
	workerModeOffTrigger = "worker_mode_off"
)

// startNoticeTurn runs one turn in a chat on its own model and account, as an agent message would.
func (api *StreamingAPI) startNoticeTurn(ctx context.Context, owner string, record ProductConversationRecord, text, trigger string) error {
	if api.agentProfiles == nil {
		return fmt.Errorf("project runtime unavailable")
	}
	profile, err := api.agentProfiles.Resolve("work", 0, owner)
	if err != nil {
		return err
	}
	query, err := prepareProductConversationTurn(ctx, owner, profile, AgentProfileChatRequest{Message: text}, record)
	if err != nil {
		return err
	}
	reqMap, err := queryRequestToMap(query)
	if err != nil {
		return err
	}
	attachTrustedResumeTarget(reqMap, query)
	reqMap["triggered_by"] = trigger
	reqMap["is_auto_notification"] = true
	reqMap["disable_live_input_delivery"] = true
	_, err = api.startSessionInternalWithResult(ctx, reqMap, record.SessionID, owner, nil)
	return err
}

// workerAddedRetryDelay is a var so tests need not wait.
var workerAddedRetryDelay = time.Minute
