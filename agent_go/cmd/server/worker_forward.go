package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

// Worker forward (#6139, owner 7 Dec): a worker's question that waits on the person (a turn the person, a schedule or
// another agent started) goes to the worker's parent after the worker's wait, at most 15 minutes, when nobody
// answered. The card shows the countdown; the person can answer, send it now or keep it. The parent answers within its
// own authority; owner-only decisions go to the person in the parent's own chat with its recommendation. It goes
// one level up only: a turn a forwarded question started never forwards again. Command approvals never go.

const (
	// workerForwardMaxMinutes is the longest a worker's question waits on the person before it goes to the parent;
	// it is also the default (owner, 7 Dec: "max 15min").
	workerForwardMaxMinutes = 15
	// workerForwardTrigger marks the parent turn a forwarded question starts (one level up only).
	workerForwardTrigger = "worker_forward"
	// clarificationOutcomeForwarded settles a card the server sent to the parent.
	clarificationOutcomeForwarded = "forwarded"
	// workerForwardEventKind updates a card's forward state (kept, answered) without settling it again.
	workerForwardEventKind = "forward"
)

// workerForwardMinutes is a worker's wait before its unanswered question goes to the parent: unset is the default,
// 0 is off, anything above the cap is the cap.
func workerForwardMinutes(identity ProductAgentIdentity) int {
	if identity.WorkerForwardMinutes == nil {
		return workerForwardMaxMinutes
	}
	return clampWorkerForwardMinutes(*identity.WorkerForwardMinutes)
}

func clampWorkerForwardMinutes(minutes int) int {
	switch {
	case minutes <= 0:
		return 0
	case minutes > workerForwardMaxMinutes:
		return workerForwardMaxMinutes
	default:
		return minutes
	}
}

// workerForwardUnit is a minute; a var so tests need not wait.
var workerForwardUnit = time.Minute

// workerForwardBeforeExpiry is how long before an expiring question closes it is sent instead.
var workerForwardBeforeExpiry = 5 * time.Second

// restoreWorkerForward reads a card's countdown back from its saved requested event after a restart.
func restoreWorkerForward(p *pendingCodingAgentClarification, metadata map[string]interface{}) {
	at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(metadata["forward_at"]))
	if err != nil || at.IsZero() {
		return
	}
	parentKey := ""
	p.forwardAt, p.forwardParent = at, strings.TrimSpace(fmt.Sprint(metadata["forward_parent"]))
	switch minutes := metadata["forward_minutes"].(type) {
	case float64:
		p.forwardMinutes = int(minutes)
	case int:
		p.forwardMinutes = minutes
	}
	if key, ok := metadata["forward_parent_key"].(string); ok {
		parentKey = key
	}
	p.forwardParentKey = parentKey
	log.Printf("[WORKER_FORWARD] event=waiting session=%s prompt=%s parent=%s minutes=%d reason=restored", p.sessionID, p.promptID, parentKey, p.forwardMinutes)
}

// workerForwardPlan decides whether a new question card in this chat counts down to its parent, and why not.
type workerForwardPlan struct {
	Parent    string // the parent's name, for the card
	ParentKey string
	Minutes   int
	Reason    string // why it does not count down ("" when it does)
}

// planWorkerForwardFor is the pure decision: the chat's identity, the card's kind, the running turn's trigger,
// and whether the turn was typed directly by the person in the app.
// Owner 13 Dec: worker question cards and Next steps cards count down to the parent after the worker's wait
// (default 15 min) if the person doesn't respond — including on person-typed turns. Plain-text replies do not forward.
func planWorkerForwardFor(identity ProductAgentIdentity, parentName, requestKind, turnTrigger string, external, alreadyForwarded, personTurn bool) workerForwardPlan {
	plan := workerForwardPlan{Parent: parentName, ParentKey: strings.TrimSpace(identity.ForkedFrom)}
	switch {
	case external:
		plan.Reason = "external_ask"
	case alreadyForwarded:
		plan.Reason = "worker_turn"
	case plan.ParentKey == "":
		plan.Reason = "no_parent"
	case !identity.workerOn():
		plan.Reason = "not_worker"
	case requestKind == "command_approval":
		plan.Reason = "command_approval"
	case turnTrigger == workerForwardTrigger:
		plan.Reason = "one_level"
	default:
		plan.Minutes = workerForwardMinutes(identity)
		if plan.Minutes == 0 {
			plan.Reason = "setting_off"
		}
	}
	return plan
}

// keptWithPerson stops a countdown the plan would start while the person holds the worker's cards (Keep for me,
// worker_forward_hold.go).
func (plan *workerForwardPlan) keptWithPerson(sessionID string) {
	if plan.Reason == "" && workerKeptWithPerson(sessionID) {
		plan.Reason, plan.Minutes = "kept_for_person", 0
	}
}

// currentConversationTurnTrigger is the running turn's triggered_by ("" when none is running).
func (api *StreamingAPI) currentConversationTurnTrigger(sessionID string) string {
	if api == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	api.trackedWorkflowExecutionsMux.RLock()
	defer api.trackedWorkflowExecutionsMux.RUnlock()
	var best *TrackedWorkflowExecution
	for _, execution := range api.trackedWorkflowExecutions {
		if execution == nil || execution.SessionID != sessionID || execution.Status != trackedExecutionStatusRunning || execution.Source != trackedExecutionSourceConversationTurn {
			continue
		}
		if best == nil || execution.StartedAt.After(best.StartedAt) {
			best = execution
		}
	}
	if best == nil {
		return ""
	}
	return strings.TrimSpace(best.TriggeredBy)
}

// workerParentName is a parent chat's display name.
func workerParentName(ctx context.Context, owner, profileID, parentKey string) string {
	if identity, err := defaultProductConversationRegistryStore().agentIdentity(ctx, owner, profileID, parentKey); err == nil && strings.TrimSpace(identity.Name) != "" {
		return strings.TrimSpace(identity.Name)
	}
	return "its parent chat"
}

// prepareWorkerForward sets a new card's countdown before it is shown, so its first event carries forward_at.
// It reads the chat's settings once; a chat that is not a worker logs nothing.
func (api *StreamingAPI) prepareWorkerForward(p *pendingCodingAgentClarification) {
	if api == nil || p == nil || api.eventStore == nil || p.ask != nil || p.forwardedTo != "" {
		return
	}
	owner := api.eventStore.GetSessionOwner(p.sessionID)
	if owner == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tab, found := chatContextTabForSession(ctx, owner, p.sessionID)
	if !found || strings.TrimSpace(tab.Identity.ForkedFrom) == "" {
		return
	}
	parentName := workerParentName(ctx, owner, tab.ProfileID, tab.Identity.ForkedFrom)
	plan := planWorkerForwardFor(tab.Identity, parentName, p.requestKind, api.currentConversationTurnTrigger(p.sessionID), false, false, false)
	plan.keptWithPerson(p.sessionID)
	if plan.Reason != "" {
		if plan.Reason != "not_worker" {
			log.Printf("[WORKER_FORWARD] event=kept session=%s prompt=%s parent=%s reason=%s", p.sessionID, p.promptID, plan.ParentKey, plan.Reason)
		}
		return
	}
	p.forwardAt = p.askedAt.Add(time.Duration(plan.Minutes) * workerForwardUnit)
	// A question that closes unanswered sooner (a turn another agent started waits 5 min) goes just before it closes.
	if !p.expiresAt.IsZero() && !p.expiresAt.After(p.forwardAt) {
		p.forwardAt = p.expiresAt.Add(-workerForwardBeforeExpiry)
		plan.Minutes = max(int(p.forwardAt.Sub(p.askedAt)/workerForwardUnit), 1)
	}
	p.forwardMinutes = plan.Minutes
	p.forwardParent = plan.Parent
	p.forwardParentKey = plan.ParentKey
	log.Printf("[WORKER_FORWARD] event=waiting session=%s prompt=%s parent=%s minutes=%d kind=%s", p.sessionID, p.promptID, plan.ParentKey, plan.Minutes, firstNonEmptyTrimmed(p.requestKind, "question"))
}

// startWorkerForwardTimer sends the card to the parent at its forward time unless it was answered or kept first.
func (api *StreamingAPI) startWorkerForwardTimer(p *pendingCodingAgentClarification) {
	if p == nil || p.forwardAt.IsZero() {
		return
	}
	time.AfterFunc(max(time.Until(p.forwardAt), 0), func() { api.forwardQuestionToParent(p, "timer") })
}

// pendingClarificationKeyLocked is p's key in the pending map ("" when it is no longer pending). Caller holds the lock.
func (api *StreamingAPI) pendingClarificationKeyLocked(p *pendingCodingAgentClarification) string {
	for key, candidate := range api.codingAgentClarifications {
		if candidate == p {
			return key
		}
	}
	return ""
}

// workerForwardAnswer is what a waiting agent is told when its question went to the parent instead.
func workerForwardAnswer(parent string, minutes int, now bool) string {
	why := fmt.Sprintf("The person didn't answer in %d min", minutes)
	if now {
		why = "The person sent it on"
	}
	return fmt.Sprintf("%s, so your question went to %s. End your turn now with one short line; %s's answer arrives as your next message.", why, parent, parent)
}

// forwardQuestionToParent settles the card as sent and starts one turn in the parent with the question.
// via is "timer" or "person" (Send to parent now).
func (api *StreamingAPI) forwardQuestionToParent(p *pendingCodingAgentClarification, via string) bool {
	api.codingAgentClarificationsMu.Lock()
	key := api.pendingClarificationKeyLocked(p)
	if key == "" || p.forwardKept || p.forwardAt.IsZero() {
		api.codingAgentClarificationsMu.Unlock()
		return false
	}
	minutes := p.forwardMinutes
	if via == "person" {
		p.closureMessage = fmt.Sprintf("Sent to %s.", p.forwardParent)
	} else {
		p.closureMessage = fmt.Sprintf("Sent to %s — you didn't reply in %d min.", p.forwardParent, minutes)
	}
	p.forwardedTo = p.forwardParent
	if err := api.emitCodingAgentClarification(p, "settled", clarificationOutcomeForwarded, nil); err != nil {
		p.forwardedTo = ""
		api.codingAgentClarificationsMu.Unlock()
		log.Printf("[WORKER_FORWARD] event=kept session=%s prompt=%s parent=%s reason=emit_failed", p.sessionID, p.promptID, p.forwardParentKey)
		return false
	}
	delete(api.codingAgentClarifications, key)
	api.codingAgentClarificationsMu.Unlock()
	if !p.nativeAsync {
		// The agent is waiting on this card: tell it the question went to the parent, so it ends its turn.
		answers := make([]unifiedevents.CodingAgentQuestionAnswer, 0, len(p.questions))
		for _, q := range p.questions {
			answers = append(answers, unifiedevents.CodingAgentQuestionAnswer{ID: q.ID, OtherText: workerForwardAnswer(p.forwardParent, minutes, via == "person")})
		}
		select {
		case p.answers <- answers:
		default:
		}
	}
	owner := api.eventStore.GetSessionOwner(p.sessionID)
	log.Printf("[WORKER_FORWARD] event=forwarded session=%s prompt=%s parent=%s via=%s minutes=%d ms=%d", p.sessionID, p.promptID, p.forwardParentKey, via, minutes, time.Since(p.askedAt).Milliseconds())
	storeWorkerForward(p.sessionID, workerForwardOut{PromptID: p.promptID, Provider: p.provider, Parent: p.forwardParent, ParentKey: p.forwardParentKey, Owner: owner, Questions: p.questions})
	go api.tellParentForwardedQuestion(context.Background(), owner, p, via)
	return true
}

// workerForwardOut is a question a worker sent its parent that the parent has not answered yet.
type workerForwardOut struct {
	AppPlanID string
	PromptID  string
	Provider  string
	Parent    string
	ParentKey string
	Owner     string
	Questions []unifiedevents.CodingAgentQuestionPrompt
}

// workerForwardsOut holds each worker session's forwarded question until its parent answers or the person does.
var workerForwardsOut sync.Map

// Serialize replacements with plan-specific removal. The forwarded payload
// contains a slice so sync.Map.CompareAndDelete cannot compare it directly.
var workerForwardWrite sync.Mutex

func storeWorkerForward(session string, out workerForwardOut) {
	workerForwardWrite.Lock()
	defer workerForwardWrite.Unlock()
	workerForwardsOut.Store(session, out)
}

// workerForwardRules: what the parent may decide, and what stays the person's.
const workerForwardRules = "Answer it yourself only when the decision is yours to make: from your brief, your chat, the repo and the decisions log. " +
	"Reply with messages action=ask target=%s; your message starts its next turn. " +
	"If it is the person's to decide (money, access, sharing or Team membership, logins or secrets, deleting or migrating data, client-server deploys, anything outward-facing, or what they said they decide), don't decide: ask the person in your own chat (end your reply with a ```next card) with your recommendation, and tell the worker you asked them. " +
	"Don't pass it further up."

func workerForwardText(workerName, address string, minutes int, via string, questions []unifiedevents.CodingAgentQuestionPrompt) string {
	why := fmt.Sprintf("The person didn't answer in %d min, so it comes to you.", minutes)
	if via == "person" {
		why = "The person sent it to you to answer."
	}
	return fmt.Sprintf("[Question from your worker %s] %s\n%s\n\n%s", workerName, why, workerQuestionLines(questions), fmt.Sprintf(workerForwardRules, address))
}

// tellParentForwardedQuestion starts one turn in the parent with the forwarded question.
func (api *StreamingAPI) tellParentForwardedQuestion(ctx context.Context, owner string, p *pendingCodingAgentClarification, via string) {
	api.tellParentFromWorker(ctx, owner, p.sessionID, p.promptID, p.forwardParentKey, func(name, address string) string {
		return workerForwardText(name, address, p.forwardMinutes, via, p.questions)
	})
}

// tellParentFromWorker starts one turn in the worker's parent with text, which names the worker and its address.
func (api *StreamingAPI) tellParentFromWorker(ctx context.Context, owner, sessionID, promptID, parentKey string, text func(name, address string) string) {
	worker, found := chatContextTabForSession(ctx, owner, sessionID)
	if !found {
		log.Printf("[WORKER_FORWARD] event=kept session=%s prompt=%s reason=worker_not_found", sessionID, promptID)
		return
	}
	parent, found, err := crewTabForKey(ctx, owner, worker.ProfileID, parentKey, worker.Record.WorkspacePath)
	if err != nil || !found {
		log.Printf("[WORKER_FORWARD] event=kept session=%s prompt=%s parent=%s reason=parent_not_found", sessionID, promptID, parentKey)
		return
	}
	project := crewResourceProjectID(worker.Record.ConversationKey)
	address := bridgeChatAddress(owner, worker.ProfileID, project, worker.Record.ConversationKey)
	if _, err := api.registerHostedBridgeChat(ctx, owner, hostedBridgeBinding{Profile: worker.ProfileID, Project: project, Chat: worker.Record.ConversationKey}); err != nil {
		address = "its address from messages action=list_agents"
	}
	name := firstNonEmptyTrimmed(worker.Identity.Name, "A chat under you")
	body := text(name, address)
	detail := "Question"
	if promptID == workerNextCardPromptID {
		detail = "Needs a choice"
	}
	ctx = withAutomationOrigin(ctx, automationOriginWorker, name, workerForwardDisplay(body), detail)
	log.Printf("[WORKER_FORWARD] event=origin_stamped session=%s prompt=%s parent=%s kind=worker detail=%q", sessionID, promptID, parentKey, detail)
	api.tellChatOnce(ctx, owner, parent.Record, body, workerForwardTrigger, "worker_forward_told", worker.Record.ConversationKey, parentKey)
}

// keepWorkerQuestion stops a card's countdown: it stays with the person. reason is keep_for_me or person_message.
func (api *StreamingAPI) keepWorkerQuestion(p *pendingCodingAgentClarification, reason string) bool {
	if p == nil || p.forwardAt.IsZero() || p.forwardKept {
		return false
	}
	p.forwardKept = true
	message := "Kept for you."
	if reason == "keep_for_me" {
		message = "Kept for you. Its next questions stay with you too, until its parent writes or a schedule runs."
	}
	_ = api.emitWorkerForwardState(p, "kept", message)
	log.Printf("[WORKER_FORWARD] event=kept session=%s prompt=%s parent=%s reason=%s", p.sessionID, p.promptID, p.forwardParentKey, reason)
	return true
}

// workerForwardPersonWrote: the person typed in the worker. A countdown stops (their message is their answer); a
// question already with the parent is theirs again, and the parent is told not to answer.
func (api *StreamingAPI) workerForwardPersonWrote(sessionID string) {
	if api == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	api.codingAgentClarificationsMu.Lock()
	for _, p := range api.codingAgentClarifications {
		if p != nil && p.sessionID == sessionID {
			api.keepWorkerQuestion(p, "person_message")
		}
	}
	api.codingAgentClarificationsMu.Unlock()
	api.dropWorkerNextCard(sessionID, "person_message")
	value, ok := workerForwardsOut.LoadAndDelete(sessionID)
	if !ok {
		return
	}
	out := value.(workerForwardOut)
	log.Printf("[WORKER_FORWARD] event=person_won session=%s prompt=%s parent=%s", sessionID, out.PromptID, out.ParentKey)
	go func() {
		ctx := context.Background()
		worker, found := chatContextTabForSession(ctx, out.Owner, sessionID)
		if !found {
			return
		}
		parent, found, err := crewTabForKey(ctx, out.Owner, worker.ProfileID, out.ParentKey, worker.Record.WorkspacePath)
		if err != nil || !found {
			return
		}
		text := fmt.Sprintf("[Note from your worker %s] The person answered my question themselves. Don't answer it.", firstNonEmptyTrimmed(worker.Identity.Name, "your worker"))
		api.tellChatOnce(ctx, out.Owner, parent.Record, text, workerForwardTrigger, "worker_forward_person_won", worker.Record.ConversationKey, out.ParentKey)
	}()
}

// workerForwardAnswered: the parent wrote back to the worker (a worker turn started). The card says who answered.
func (api *StreamingAPI) workerForwardAnswered(sessionID, parentName string) {
	value, ok := workerForwardsOut.LoadAndDelete(sessionID)
	if !ok {
		return
	}
	out := value.(workerForwardOut)
	if out.PromptID != workerNextCardPromptID {
		p := &pendingCodingAgentClarification{sessionID: sessionID, provider: out.Provider, promptID: out.PromptID}
		_ = api.emitWorkerForwardState(p, "answered", "Answered by "+firstNonEmptyTrimmed(parentName, out.Parent)+".")
	}
	log.Printf("[WORKER_FORWARD] event=answered session=%s prompt=%s parent=%s", sessionID, out.PromptID, out.ParentKey)
}

// emitWorkerForwardState records a card's forward state (kept, answered) as its own event on the card.
func (api *StreamingAPI) emitWorkerForwardState(p *pendingCodingAgentClarification, state, message string) error {
	if api == nil || api.eventStore == nil {
		return nil
	}
	saved := p.closureMessage
	p.closureMessage = message
	defer func() { p.closureMessage = saved }()
	p.forwardState = state
	defer func() { p.forwardState = "" }()
	return api.emitCodingAgentClarification(p, workerForwardEventKind+"_"+state, "", nil)
}

// workerQuestionForwardAction runs the card's buttons: now sends it to the parent, keep stops the countdown.
func (api *StreamingAPI) workerQuestionForwardAction(sessionID, promptID, action string) error {
	if promptID == workerNextCardPromptID {
		return api.workerNextCardAction(sessionID, action)
	}
	api.codingAgentClarificationsMu.Lock()
	p := api.codingAgentClarificationLocked(sessionID, promptID)
	if p == nil || p.forwardAt.IsZero() || p.forwardKept {
		api.codingAgentClarificationsMu.Unlock()
		log.Printf("[WORKER_FORWARD] event=refused session=%s prompt=%s action=%s reason=not_counting_down", sessionID, promptID, action)
		return fmt.Errorf("this question is no longer waiting to be sent")
	}
	if action == "keep" {
		api.keepWorkerQuestion(p, "keep_for_me")
		api.codingAgentClarificationsMu.Unlock()
		setWorkerKept(sessionID, true, "keep_for_me")
		return nil
	}
	api.codingAgentClarificationsMu.Unlock()
	if action != "now" {
		return fmt.Errorf("action is now or keep")
	}
	if !api.forwardQuestionToParent(p, "person") {
		return fmt.Errorf("this question is no longer waiting to be sent")
	}
	return nil
}

// handleWorkerQuestionForward is the card's Send to parent now (action=now) and Keep for me (action=keep).
func (api *StreamingAPI) handleWorkerQuestionForward(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	sessionID := strings.TrimSpace(mux.Vars(r)["session_id"])
	if sessionID == "" || !api.canAccessTerminalSession(r, sessionID) {
		http.Error(w, "Session not found", http.StatusNotFound)
		return
	}
	var req struct {
		PromptID string `json:"prompt_id"`
		Action   string `json:"action"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024)).Decode(&req); err != nil || strings.TrimSpace(req.PromptID) == "" {
		http.Error(w, "Send the question and now or keep", http.StatusBadRequest)
		return
	}
	if owner := api.eventStore.GetSessionOwner(sessionID); owner != "" && owner != productWorkspaceUserID(r.Context()) {
		log.Printf("[WORKER_FORWARD] event=refused session=%s prompt=%s action=%s reason=not_owner", sessionID, req.PromptID, req.Action)
		http.Error(w, "Only this chat's owner can send its question on or keep it.", http.StatusForbidden)
		return
	}
	if err := api.workerQuestionForwardAction(sessionID, strings.TrimSpace(req.PromptID), strings.TrimSpace(req.Action)); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}
