package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
)

const (
	crewFunctionStatusAwaitingApproval = "awaiting_approval"

	functionApprovalPending  = "pending"
	functionApprovalApproved = "approved"
	functionApprovalDenied   = "denied"
	functionApprovalExpired  = "expired"
)

// structuredFunctionCallerAskKey carries trusted Ask-thread resume context
// (receiving inbox + read-only flag) from registerCrewPublishedFunctionTools
// into startCrewFunctionCall so approval resume stays on the exact receiving
// execution session and never widens into Builder mode or wakes Main (#9151/#9153).
type structuredFunctionCallerAskKey struct{}

type structuredFunctionCallerAsk struct {
	InboxID     string
	AskReadOnly bool
}

// functionApprovalResumeHook is an optional seam for tests and future Ask-thread
// callers to customize how an asker's chat is resumed after a gated Function is
// approved, denied, or expires. Returning true means the hook handled delivery.
var functionApprovalResumeHook func(api *StreamingAPI, call *crewFunctionCall, outcome, summary string) bool

// functionApprovalTTL is overridable in tests; production reuses the Needs-you
// card's defaultPersonNeedTTL (24h).
var functionApprovalTTL = defaultPersonNeedTTL

func logFunctionApprovalEvent(call *crewFunctionCall, outcome, reason string, extra ...any) {
	if call == nil {
		return
	}
	attr := attributionForCrewFunctionCall(call)
	kv := []any{
		"outcome", outcome,
		"reason", reason,
		"call", attr.CallID,
		"project", attr.ProjectID,
		"function", attr.Function,
		"actor", attr.Actor,
		"requested_by", attributionPersonLogLabel(attr.RequestedBy),
		"approved_by", attributionPersonLogLabel(attr.ApprovedBy),
	}
	kv = append(kv, extra...)
	logOnlineAgent("function_approval", kv...)
}

// functionTargetMaintainers returns the active maintainers who own target and
// may approve (or bypass approval on) its gated Functions. Space Users, Askers,
// and paired Collaborators are never included.
func functionTargetMaintainers(ctx context.Context, target triggerTarget) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		key := sanitizeUserIDForPath(id)
		if seen[key] || !activeMCPPerson(id) {
			return
		}
		seen[key] = true
		out = append(out, id)
	}
	switch target.Kind {
	case triggerCallerCrew:
		if crewLivesOnServer(target.CrewID) {
			for _, id := range crewVaultOwners(target.CrewID) {
				add(id)
			}
			return out
		}
		add(firstNonEmptyTrimmed(ownerOfCrewProjectID(target.CrewID), target.CrewOwner))
		root := strings.TrimSpace(target.Path)
		if root == "" && target.CrewID != "" {
			root = crewProjectRootByID(target.CrewID)
		}
		if root != "" {
			for _, id := range crewCoOwnersOnly(root) {
				add(id)
			}
		}
	case triggerCallerWorkflow:
		add(workflowOwner(target.Path))
	}
	return out
}

func callerIsFunctionMaintainer(userID string, maintainers []string) bool {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false
	}
	targetKey := sanitizeUserIDForPath(userID)
	for _, m := range maintainers {
		if sanitizeUserIDForPath(m) == targetKey {
			return true
		}
	}
	return false
}

func cloneFunctionApprovalArgs(args map[string]interface{}) map[string]interface{} {
	if len(args) == 0 {
		return map[string]interface{}{}
	}
	raw, err := json.Marshal(args)
	if err != nil {
		cp := make(map[string]interface{}, len(args))
		for k, v := range args {
			cp[k] = v
		}
		return cp
	}
	var cp map[string]interface{}
	if json.Unmarshal(raw, &cp) != nil || cp == nil {
		return map[string]interface{}{}
	}
	return cp
}

// createFunctionApprovalNeedCard creates one standard platform Needs-you card
// addressed to all active maintainers so first click claims atomically and
// clears the card for the rest. Never puts raw inputs, secrets, or chat text on
// the card.
func (api *StreamingAPI) createFunctionApprovalNeedCard(ctx context.Context, call *crewFunctionCall, maintainers []string) (inboxID, messageID string, expiresAt time.Time, err error) {
	if len(maintainers) == 0 {
		return "", "", time.Time{}, fmt.Errorf("no active maintainer available")
	}
	now := time.Now().UTC()
	ttl := functionApprovalTTL
	if ttl <= 0 {
		ttl = defaultPersonNeedTTL
	}
	expiresAt = now.Add(ttl)

	projectID := call.TargetID
	targetLabel := firstNonEmptyTrimmed(call.TargetLabel, call.TargetID, "this project")
	requesterLabel := firstNonEmptyTrimmed(shareOwnerLabel(call.RequestedBy), crewPersonShortName(call.RequestedBy), "A teammate")
	title := fmt.Sprintf("Approve %s?", call.Function)
	bodyText := fmt.Sprintf("%s\n\n%s asked to run %q on %s. Approve to run that exact call once, or Deny to refuse.", title, requesterLabel, call.Function, targetLabel)

	asker := agentMessageEndpoint{
		Kind:           triggerCallerCrew,
		ID:             projectID,
		UserID:         call.RequestedBy,
		Label:          targetLabel,
		Session:        call.CallerSessionID,
		FunctionCallID: call.ID,
	}
	dest := agentMessageEndpoint{
		Kind:   agentSoloPersonKind,
		UserID: maintainers[0],
		ID:     projectID,
		Label:  "Maintainers",
	}
	m := agentMessage{
		ID:                     "msg-" + uuid.NewString(),
		Sequence:               1,
		From:                   0,
		SentAt:                 now,
		Submission:             "fn-approval-" + call.ID,
		MessageType:            "request",
		Delivery:               "delivered",
		DeliveredAt:            now,
		ExpiresAt:              expiresAt,
		TeamRequest:            true,
		Buttons:                []string{"Approve", "Deny"},
		Title:                  title,
		Text:                   bodyText,
		FunctionApprovalCallID: call.ID,
		RecipientUserIDs:       append([]string(nil), maintainers...),
	}

	agentMessageMu.Lock()
	s, readErr := readAgentMessageStore(ctx)
	if readErr != nil {
		agentMessageMu.Unlock()
		return "", "", time.Time{}, readErr
	}
	pruneAgentConversations(&s, now, maintainers[0])
	if len(s.Conversations) >= agentConversationKeep {
		agentMessageMu.Unlock()
		return "", "", time.Time{}, fmt.Errorf("conversation capacity reached")
	}
	c := agentConversation{
		ID:        "inbox-" + uuid.NewString(),
		Endpoints: [2]agentMessageEndpoint{asker, dest},
		Messages:  []agentMessage{m},
		Next:      1,
	}
	s.Conversations = append(s.Conversations, c)
	saveErr := saveAgentMessageStore(ctx, s)
	agentMessageMu.Unlock()
	if saveErr != nil {
		return "", "", time.Time{}, saveErr
	}

	if projectID != "" {
		publishCrewPanelChanged(projectID)
	}
	for _, recipient := range needRequestTargetUsers(dest, m) {
		livefeed.Default.PublishToUser(livefeed.NeedsYou, recipient, "")
		go notifyTeamNeedCreated(recipient, projectID, m.ID, targetLabel)
	}
	log.Printf("[NEEDS_YOU] event=created mode=function_approval inbox=%s request=%s call=%s project=%s function=%q maintainers=%d expires_at=%s",
		c.ID, m.ID, call.ID, projectID, call.Function, len(maintainers), expiresAt.Format(time.RFC3339))
	return c.ID, m.ID, expiresAt, nil
}

// pauseCrewFunctionForApproval stores the paused call and emits a Needs-you
// card to all active maintainers before anything executes.
func (api *StreamingAPI) pauseCrewFunctionForApproval(ctx context.Context, call *crewFunctionCall, args map[string]interface{}, maintainers []string, timeout time.Duration) error {
	inboxID, cardID, expiresAt, err := api.createFunctionApprovalNeedCard(ctx, call, maintainers)
	if err != nil {
		return err
	}
	call.mu.Lock()
	call.Status = crewFunctionStatusAwaitingApproval
	call.ApprovalRequired = true
	call.ApprovalState = functionApprovalPending
	call.ApprovalInboxID = inboxID
	call.ApprovalCardID = cardID
	call.ApprovalExpiresAt = expiresAt
	call.ApprovalMaintainers = append([]string(nil), maintainers...)
	call.ApprovalArgs = cloneFunctionApprovalArgs(args)
	call.ApprovalTimeoutSeconds = int(timeout / time.Second)
	call.admissionHeld = false
	call.UpdatedAt = time.Now().UTC()
	call.mu.Unlock()
	call.saveIndex()
	call.persist()
	logFunctionApprovalEvent(call, "requested", "maintainer_approval_required", "card", cardID, "maintainers", len(maintainers), "expires_at", expiresAt.Format(time.RFC3339))
	api.armFunctionApprovalExpiry(call)
	return nil
}

// armFunctionApprovalExpiry watches a pending approval call's Needs-you expiry
// deadline so an unanswered card fails cleanly and notifies the asker.
func (api *StreamingAPI) armFunctionApprovalExpiry(call *crewFunctionCall) {
	if call == nil {
		return
	}
	call.mu.Lock()
	if call.approvalTimerArmed || call.ApprovalState != functionApprovalPending || call.ApprovalExpiresAt.IsZero() {
		call.mu.Unlock()
		return
	}
	call.approvalTimerArmed = true
	deadline := call.ApprovalExpiresAt
	done := call.done
	call.mu.Unlock()

	go func() {
		wait := time.Until(deadline)
		if wait > 0 {
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-done:
				return
			case <-timer.C:
			}
		}
		api.expireFunctionApprovalCall(call)
	}()
}

// expireFunctionApprovalCall transitions an unanswered pending call to expired
// once its Needs-you card deadline has passed, clears maintainer trays, and
// tells the asker plainly.
func (api *StreamingAPI) expireFunctionApprovalCall(call *crewFunctionCall) {
	if call == nil {
		return
	}
	now := time.Now().UTC()
	call.mu.Lock()
	if call.ApprovalState != functionApprovalPending || call.ApprovalDispatched || call.closed {
		call.mu.Unlock()
		return
	}
	if !call.ApprovalExpiresAt.IsZero() && now.Before(call.ApprovalExpiresAt) {
		call.mu.Unlock()
		return
	}
	call.ApprovalState = functionApprovalExpired
	call.UpdatedAt = now
	maintainers := append([]string(nil), call.ApprovalMaintainers...)
	fnName := call.Function
	call.mu.Unlock()

	msg := fmt.Sprintf("No maintainer responded in time to approve running function %q (the approval request expired). Ask again if you still need it.", fnName)
	if !call.finish("failed", nil, msg) {
		return
	}
	for _, recipient := range maintainers {
		livefeed.Default.PublishToUser(livefeed.NeedsYou, recipient, "")
	}
	logFunctionApprovalEvent(call, "expired", "card_expired")
	if api != nil {
		api.resumeFunctionApprovalCaller(call, "expired", msg)
	}
}

// maybeExpirePendingFunctionApproval settles a pending call immediately if its
// Needs-you card deadline has already passed (e.g. after restart or on poll).
func (api *StreamingAPI) maybeExpirePendingFunctionApproval(call *crewFunctionCall) {
	if call == nil {
		return
	}
	call.mu.Lock()
	expired := call.ApprovalState == functionApprovalPending && !call.ApprovalDispatched && !call.closed && !call.ApprovalExpiresAt.IsZero() && !time.Now().UTC().Before(call.ApprovalExpiresAt)
	call.mu.Unlock()
	if expired {
		api.expireFunctionApprovalCall(call)
	}
}

// resolveFunctionApprovalDecision applies the winning maintainer's Approve or
// Deny click from the Needs-you card. Approval persists ApprovalDispatched=true
// before dispatching so neither a double click nor a server restart can run the
// saved call twice.
func (api *StreamingAPI) resolveFunctionApprovalDecision(ctx context.Context, callID, maintainerID string, approved bool, note string) (string, error) {
	call := lookupCrewFunctionCall(callID)
	if call == nil {
		return "That function call is no longer available.", nil
	}
	api.maybeExpirePendingFunctionApproval(call)

	now := time.Now().UTC()
	maintainerLabel := firstNonEmptyTrimmed(shareOwnerLabel(maintainerID), crewPersonShortName(maintainerID), "A maintainer")

	call.mu.Lock()
	if call.ApprovalState != functionApprovalPending || call.ApprovalDispatched || call.closed {
		state := call.ApprovalState
		call.mu.Unlock()
		logFunctionApprovalEvent(call, "ignored", "already_settled", "state", state, "decided_by", attributionPersonLogLabel(maintainerID))
		return "That approval request was already handled.", nil
	}
	if !approved {
		call.ApprovalState = functionApprovalDenied
		call.UpdatedAt = now
		fnName := call.Function
		call.mu.Unlock()
		msg := fmt.Sprintf("%s denied running function %q.", maintainerLabel, fnName)
		if trimmed := strings.TrimSpace(note); trimmed != "" {
			msg += " Note: " + trimmed
		}
		call.finish("failed", nil, msg)
		logFunctionApprovalEvent(call, "denied", "maintainer_denied", "decided_by", attributionPersonLogLabel(maintainerID))
		api.resumeFunctionApprovalCaller(call, "denied", msg)
		return fmt.Sprintf("Denied %s; the asker has been told.", fnName), nil
	}

	// Atomically claim execution before releasing the lock and persist BEFORE
	// dispatching so a crash or restart can never start a second run.
	call.ApprovalState = functionApprovalApproved
	call.ApprovedBy = strings.TrimSpace(maintainerID)
	call.ApprovalDispatched = true
	call.Status = "running"
	call.UpdatedAt = now
	fnName := call.Function
	savedArgs := cloneFunctionApprovalArgs(call.ApprovalArgs)
	timeout := time.Duration(call.ApprovalTimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = triggerTargetDefaultTimeout
	}
	call.mu.Unlock()
	call.persist()

	logFunctionApprovalEvent(call, "approved", "maintainer_approved")
	go api.dispatchApprovedCrewFunctionCall(context.WithoutCancel(ctx), call, savedArgs, timeout)
	return fmt.Sprintf("Approved %s; running once now and resuming the asker's chat.", fnName), nil
}

// dispatchApprovedCrewFunctionCall resolves the saved function target and runs
// the exact saved call once, then resumes the asker's chat when it settles.
func (api *StreamingAPI) dispatchApprovedCrewFunctionCall(ctx context.Context, call *crewFunctionCall, args map[string]interface{}, timeout time.Duration) {
	if api == nil || call == nil {
		return
	}
	callCtx := context.WithValue(ctx, UserContextKey, &UserClaims{UserID: call.UserID})
	functions, err := callableFunctions(callCtx, call.target)
	if err != nil {
		msg := "approved function could not start: " + err.Error()
		call.finish("failed", nil, msg)
		api.resumeFunctionApprovalCaller(call, "failed", msg)
		return
	}
	fn, ok := findCrewFunction(functions, call.Function)
	if !ok {
		msg := fmt.Sprintf("approved function %q is no longer published", call.Function)
		call.finish("failed", nil, msg)
		api.resumeFunctionApprovalCaller(call, "failed", msg)
		return
	}
	if err := api.dispatchCrewFunctionCallNow(callCtx, call, fn, args, timeout); err != nil {
		api.resumeFunctionApprovalCaller(call, "failed", err.Error())
		return
	}
	go func() {
		<-call.done
		snap := call.snapshot()
		outcome, _ := snap["status"].(string)
		summary := formatApprovedFunctionResumeMessage(call, snap)
		api.resumeFunctionApprovalCaller(call, outcome, summary)
	}()
}

func formatApprovedFunctionResumeMessage(call *crewFunctionCall, snap map[string]interface{}) string {
	approver := firstNonEmptyTrimmed(shareOwnerLabel(call.ApprovedBy), crewPersonShortName(call.ApprovedBy), "A maintainer")
	status, _ := snap["status"].(string)
	if status == "failed" {
		errText, _ := snap["error"].(string)
		return fmt.Sprintf("[Function approval update] %s approved function %q (call %s), and the run failed: %s", approver, call.Function, call.ID, errText)
	}
	body := ""
	if answer, _ := snap["answer"].(string); strings.TrimSpace(answer) != "" {
		body = truncateTriggerTargetResult(strings.TrimSpace(answer))
	} else if res := snap["result"]; res != nil {
		if encoded, err := json.MarshalIndent(res, "", "  "); err == nil {
			body = truncateTriggerTargetResult(string(encoded))
		}
	}
	if body == "" {
		return fmt.Sprintf("[Function approval update] %s approved function %q (call %s) and it completed.", approver, call.Function, call.ID)
	}
	return fmt.Sprintf("[Function approval update] %s approved function %q (call %s) and it completed.\n\nResult:\n%s", approver, call.Function, call.ID, body)
}

// verifyFunctionApprovalAskInbox checks that sessionID is still the receiving
// execution session bound to inboxID (never the publisher's AskMainSession),
// matches the original asker, and still passes live conversation admission.
func (api *StreamingAPI) verifyFunctionApprovalAskInbox(ctx context.Context, inboxID, sessionID, requestedBy string) (owner string, ok bool, reason string) {
	inboxID = strings.TrimSpace(inboxID)
	sessionID = strings.TrimSpace(sessionID)
	requestedBy = strings.TrimSpace(requestedBy)
	if inboxID == "" || sessionID == "" {
		return "", false, "missing_inbox_or_session"
	}
	s, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		return "", false, "mailbox_unavailable"
	}
	for _, c := range s.Conversations {
		if c.ID != inboxID {
			continue
		}
		for idx, e := range c.Endpoints {
			if e.ReplyInbox != inboxID {
				continue
			}
			if e.Session != sessionID {
				return "", false, "inbox_session_mismatch"
			}
			if e.AskRollback {
				return "", false, "ask_rollback_refused"
			}
			if e.AskMainSession != "" && (sessionID == e.AskMainSession || e.Session == e.AskMainSession) {
				return "", false, "ask_main_session_refused"
			}
			otherIdx := 1 - idx
			other := c.Endpoints[otherIdx]
			if requestedBy != "" {
				if e.PublishedAsker != "" && sanitizeUserIDForPath(e.PublishedAsker) != sanitizeUserIDForPath(requestedBy) {
					return "", false, "inbox_caller_mismatch"
				}
				if pa := publishedAsker(other); pa != "" && sanitizeUserIDForPath(pa) != sanitizeUserIDForPath(requestedBy) {
					return "", false, "inbox_caller_mismatch"
				}
				if userAccessForClaims(&UserClaims{UserID: requestedBy}).Disabled {
					return "", false, "caller_disabled"
				}
			}
			if e.UserID != "" && userAccessForClaims(&UserClaims{UserID: e.UserID}).Disabled {
				return "", false, "owner_disabled"
			}
			if api != nil && api.agentMessageSessionClosed(sessionID) {
				return "", false, "session_closed"
			}
			var lastAsk agentMessage
			hasLastAsk := false
			for i := len(c.Messages) - 1; i >= 0; i-- {
				if c.Messages[i].From == otherIdx {
					lastAsk = c.Messages[i]
					hasLastAsk = true
					break
				}
			}
			if api != nil && hasLastAsk {
				if err := api.recheckAgentMessageAdmission(ctx, c, lastAsk); err != nil {
					return "", false, "admission_refused"
				}
			} else {
				if err := validateMessageDestination(ctx, e); err != nil {
					return "", false, "admission_refused"
				}
				if err := recheckAgentConversationContact(ctx, c); err != nil {
					return "", false, "admission_refused"
				}
			}
			return strings.TrimSpace(e.UserID), true, ""
		}
		return "", false, "inbox_endpoint_missing"
	}
	return "", false, "inbox_not_found"
}

// buildFunctionApprovalResumeRequest constructs the queued continuation turn
// for call.CallerSessionID. Ask-origin calls strictly preserve CrewAskReadOnly,
// PinRunMode, guest/asker attribution, and the trusted ReplyInbox, recheck live
// admission, and fail closed if the receiving inbox no longer binds
// call.CallerSessionID or would fall back to Main.
func (api *StreamingAPI) buildFunctionApprovalResumeRequest(ctx context.Context, call *crewFunctionCall, summary string) (sessionID, owner string, req QueryRequest, failReason string) {
	call.mu.Lock()
	sessionID = strings.TrimSpace(call.CallerSessionID)
	sessionOwner := strings.TrimSpace(call.CallerSessionOwner)
	workspacePath := strings.TrimSpace(call.CallerWorkspacePath)
	inboxID := strings.TrimSpace(call.CallerInboxID)
	askReadOnly := call.CallerAskReadOnly
	requestedBy := firstNonEmptyTrimmed(call.RequestedBy, call.UserID)
	userID := strings.TrimSpace(call.UserID)
	call.mu.Unlock()
	if sessionID == "" {
		return "", "", QueryRequest{}, "no_session"
	}
	inboxOwner := ""
	if inboxID != "" {
		var ok bool
		inboxOwner, ok, failReason = api.verifyFunctionApprovalAskInbox(ctx, inboxID, sessionID, requestedBy)
		if !ok {
			return sessionID, "", QueryRequest{}, failReason
		}
	} else {
		if api != nil && api.agentMessageSessionClosed(sessionID) {
			return sessionID, "", QueryRequest{}, "session_closed"
		}
		if requestedBy != "" && userAccessForClaims(&UserClaims{UserID: requestedBy}).Disabled {
			return sessionID, "", QueryRequest{}, "caller_disabled"
		}
	}
	if api != nil {
		owner = firstNonEmptyTrimmed(api.mcpSessionPerson(sessionID), inboxOwner, sessionOwner, userID)
		workspacePath = firstNonEmptyTrimmed(api.projectRootForSession(sessionID), workspacePath)
	} else {
		owner = firstNonEmptyTrimmed(inboxOwner, sessionOwner, userID)
	}
	if owner == "" {
		return sessionID, "", QueryRequest{}, "no_owner"
	}
	if userAccessForClaims(&UserClaims{UserID: owner}).Disabled {
		return sessionID, "", QueryRequest{}, "owner_disabled"
	}
	req = QueryRequest{
		Query:          summary,
		SelectedFolder: workspacePath,
		DeliveryMode:   "queue",
		TriggeredBy:    "function_approval",
	}
	if askReadOnly || inboxID != "" {
		req.PinRunMode = true
		req.CrewAskReadOnly = true
		req.CrewGuestCaller = requestedBy
		req.AskedBy = requestedBy
		req.AgentMessageInbox = inboxID
		req.AgentMessageFromOtherPerson = true
		req.IsAutoNotification = true
		req.DisableLiveInputDelivery = true
	}
	return sessionID, owner, req, ""
}

// resumeFunctionApprovalCaller wakes the asker's chat (whether a current shared
// session or an isolated #9153 Ask thread session) after an approval decision,
// completion, denial, or expiry. Skips duplicate wakes when an in-process
// startCrewFunctionWatch auto-notification is already attached to that session.
func (api *StreamingAPI) resumeFunctionApprovalCaller(call *crewFunctionCall, outcome, summary string) {
	if call == nil {
		return
	}
	call.mu.Lock()
	sessionID := strings.TrimSpace(call.CallerSessionID)
	call.mu.Unlock()
	if sessionID == "" {
		return
	}
	call.notificationMu.Lock()
	hasWatch := call.notificationIDs != nil && call.notificationIDs[sessionID] != ""
	call.notificationMu.Unlock()
	if hasWatch {
		return
	}
	if hook := functionApprovalResumeHook; hook != nil && hook(api, call, outcome, summary) {
		return
	}
	if api == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	targetSession, owner, req, failReason := api.buildFunctionApprovalResumeRequest(ctx, call, summary)
	if failReason != "" {
		log.Printf("[ONLINE_AGENT] event=function_approval_resume outcome=refused call=%s session=%s reason=%s", call.ID, targetSession, failReason)
		return
	}
	ctx = context.WithValue(ctx, UserContextKey, &UserClaims{UserID: owner})
	if _, _, err := api.enqueueConversationTurn(ctx, owner, targetSession, req); err != nil {
		log.Printf("[ONLINE_AGENT] event=function_approval_resume outcome=failed call=%s session=%s reason=%q", call.ID, targetSession, err.Error())
		return
	}
	log.Printf("[ONLINE_AGENT] event=function_approval_resume outcome=queued call=%s session=%s inbox=%s ask_read_only=%t approval_outcome=%s", call.ID, targetSession, req.AgentMessageInbox, req.CrewAskReadOnly, outcome)
}

// rebuildSavedFunctionCallTarget reconstructs in-memory target/caller metadata
// for an awaiting_approval call loaded back from disk after a server restart.
func rebuildSavedFunctionCallTarget(call *crewFunctionCall) {
	if call == nil {
		return
	}
	call.target = triggerTarget{
		Kind:        call.TargetKind,
		Path:        call.TargetPath,
		Label:       call.TargetLabel,
		CrewID:      call.TargetID,
		CrewProfile: firstNonEmptyTrimmed(call.TargetProfileID, crewProfileID),
		CrewOwner:   ownerOfCrewProjectID(call.TargetID),
	}
	if call.TargetKind == triggerCallerWorkflow && call.TargetPath != "" {
		if manifest, exists, err := ReadWorkflowManifest(context.Background(), call.TargetPath); err == nil && exists && manifest != nil {
			call.target.Manifest = manifest
		}
	}
	call.caller = triggerLinkCaller{
		Stamp: triggerCaller{Type: call.CallerKind, ID: call.CallerID, ProfileID: call.CallerProfileID},
		Label: call.CallerLabel,
		Path:  call.CallerPath,
	}
	if call.poll <= 0 {
		call.poll = triggerTargetPollInterval
	}
}

// maintainerApprovedFunctionCall reports whether call is an explicitly
// maintainer-approved published function call whose approver is still a live
// active maintainer of projectID. Used by internal trigger dispatch so an Org
// Asker (who has Ask access rather than Space membership) can execute an exact
// maintainer-approved call while still failing closed if the approver lost
// maintainer rights.
func maintainerApprovedFunctionCall(ctx context.Context, call *crewFunctionCall, projectID, triggerID, callerUserID string) bool {
	if call == nil || strings.TrimSpace(projectID) == "" {
		return false
	}
	call.mu.Lock()
	approved := call.ApprovalState == functionApprovalApproved && call.ApprovalDispatched && strings.TrimSpace(call.ApprovedBy) != ""
	approver := strings.TrimSpace(call.ApprovedBy)
	targetID := strings.TrimSpace(call.TargetID)
	fnTriggerID := strings.TrimSpace(call.TriggerID)
	callUser := strings.TrimSpace(call.UserID)
	target := call.target
	call.mu.Unlock()
	if !approved || targetID != strings.TrimSpace(projectID) {
		return false
	}
	if triggerID != "" && fnTriggerID != strings.TrimSpace(triggerID) {
		return false
	}
	if callerUserID != "" && sanitizeUserIDForPath(callUser) != sanitizeUserIDForPath(callerUserID) {
		return false
	}
	if target.Kind == "" {
		target = triggerTarget{Kind: triggerCallerCrew, CrewID: projectID, CrewProfile: crewProfileID, CrewOwner: ownerOfCrewProjectID(projectID), Path: crewProjectRootByID(projectID)}
	}
	return callerIsFunctionMaintainer(approver, functionTargetMaintainers(ctx, target))
}
