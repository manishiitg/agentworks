package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Live multiplayer chat ("Chat together", #4863): lets permitted teammates send messages (with optional file/image
// attachments) directly into an owner's live chat (running on the owner's Mac via relay, or server workspace for online
// projects) and cancel their own queued message. Owner-only actions (approving commands/hooks, Vault secrets,
// model/mode/settings, stopping a running turn, editing history, archiving/deleting) stay refused on separate
// owner-only routes.

const (
	crewPairChatMaxBytes       = 32 << 10
	crewPairMaxAttachments     = 5
	crewPairMaxAttachmentBytes = 4 << 20
	crewPairMaxRequestBytes    = 8 << 20
)

type crewPairAttachment = apicontract.PairAttachment

func validateCrewPairAttachments(items []crewPairAttachment) error {
	if len(items) > crewPairMaxAttachments {
		return fmt.Errorf("attach up to %d files per message", crewPairMaxAttachments)
	}
	total := 0
	for _, item := range items {
		if strings.TrimSpace(item.FileName) == "" || strings.TrimSpace(item.FileBase64) == "" {
			return fmt.Errorf("each attachment needs a file name and content")
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(item.FileBase64))
		if err != nil {
			return fmt.Errorf("could not read attachment %q", crewUploadName(item.FileName))
		}
		if len(raw) == 0 {
			return fmt.Errorf("attachment %q is empty", crewUploadName(item.FileName))
		}
		total += len(raw)
		if total > crewPairMaxAttachmentBytes {
			return fmt.Errorf("attachments total more than %d MB; send fewer or smaller files", crewPairMaxAttachmentBytes>>20)
		}
	}
	return nil
}

// crewPairAttribution builds the server-stamped sender metadata for a Chat together turn. Including client_message_id
// matches EventStore.stampExpectedClientUserMessage so stampExpectedSender attaches source/sender_label/display_content
// on immediate (idle-chat) turns as well as queued turns.
func crewPairAttribution(senderID, senderName, msg, submissionID string) map[string]interface{} {
	attr := map[string]interface{}{
		"source":          "team_pair",
		"sender_label":    senderName,
		"sender_kind":     "teammate",
		"sender_user_id":  senderID,
		"display_content": msg,
	}
	if id := strings.TrimSpace(submissionID); id != "" {
		attr["client_message_id"] = id
	}
	return attr
}

// crewPairQueuedTurnRecheck checks a teammate's waiting Chat together message again when it starts (#8602): the sender
// must still have Can type on this exact chat of its maker, still bound to this session. A downgrade to View only or a
// revoke while it waited fails only this message (team_pair turns are never batched, personQueuedRequest), keeps its
// sender on the failed row and lets the queue move on. The maker's own and other messages are untouched.
func crewPairQueuedTurnRecheck(ctx context.Context, turn queuedConversationTurn) error {
	if IsLocalMode() {
		return nil
	}
	stamp := queuedTurnDisplayAttribution(turn.SessionID, turn)
	if stamp["source"] != "team_pair" {
		return nil
	}
	sender, _ := stamp["sender_user_id"].(string)
	key := strings.TrimSpace(turn.Request.AgentProfileConversationKey)
	allowed, reason := crewPairTypingAllowed(ctx, turn.UserID, key, turn.SessionID, sender)
	log.Printf("[CREW_PAIR] event=queued_recheck project=%s session=%s maker=%s sender=%s turn=%s allowed=%t reason=%s", crewResourceProjectID(key), turn.SessionID, logUsernameForUserID(turn.UserID), logUsernameForUserID(sender), turn.ID, allowed, reason)
	if !allowed {
		return fmt.Errorf("this message waited while its sender's access to type here changed, so it was not sent (%s)", reason)
	}
	return nil
}

// crewPairTypingAllowed: sender may type into maker's chat on key, bound to session, now. The Team record decides
// (projectAgentTypeAccess: Can type, not View only); being in the project or able to ask is not typing.
func crewPairTypingAllowed(ctx context.Context, maker, key, session, sender string) (bool, string) {
	maker, sender = strings.TrimSpace(maker), strings.TrimSpace(sender)
	switch {
	case sender == "":
		return false, "no_sender"
	case sender == maker:
		return true, "maker"
	case key == "" || session == "":
		return false, "no_chat"
	}
	rec, _, found, err := defaultProductConversationRegistryStore().lookupEntryWithIdentity(ctx, maker, crewProfileID, key)
	if err != nil || !found || rec.SessionID != session {
		return false, "binding_changed"
	}
	project := crewResourceProjectID(key)
	t, _ := readCrewTeam(project)
	if t.ProjectID == "" {
		t.ProjectID, t.OwnerID = project, ownerOfCrewProjectID(project)
	}
	var reg crewTeamRegisteredAgent
	for _, a := range t.Agents {
		if a.ID != "" && (a.ChatKey == key || a.ID == key) && (a.OwnerID == maker || crewTeamProjectMaker(a.OwnerID) == maker) {
			reg = a
			break
		}
	}
	if reg.ID == "" {
		return false, "not_registered"
	}
	return projectAgentTypeAccess(t, project, reg.ID, sender)
}

// crewPairChatPrompt stamps the verified teammate sender onto the model-facing turn. The general when_others_ask limits
// stay out of live pairing (owner decision 29 Nov, #4863); only the person's own When <person> asks line is added, when
// the owner set one (owner, 18 Dec 19:19, #9057).
func crewPairChatPrompt(senderName, message string) string {
	return crewPairPromptWithAttachments(senderName, message, nil, "")
}

// crewPairOwnLine is the sender's own When <person> asks line on this agent, never the general rule (Online Agents v1).
func crewPairOwnLine(a crewTeamRegisteredAgent, sender string) string {
	if !featureflags.On("online_agents_v1") {
		return "" // live pairing carries no limits (29 Nov, #4863) until the flag reaches everyone
	}
	return strings.TrimSpace(a.Rule.WhenAsks[strings.TrimSpace(sender)])
}

// crewPairCurrentLine re-reads the sender's own line when a message that waited for the Mac is delivered.
func crewPairCurrentLine(project, owner, tab, sender string) string {
	t, err := readCrewTeam(project)
	if err != nil {
		return ""
	}
	if strings.TrimSpace(tab) == "" {
		tab = macDefaultTab
	}
	if a, ok := t.registeredAgent(owner, tab); ok {
		return crewPairOwnLine(a, sender)
	}
	return ""
}

func crewPairPromptWithAttachments(senderName, message string, attachmentPaths []string, ownLine string) string {
	senderName = strings.TrimSpace(senderName)
	if senderName == "" {
		senderName = "A teammate"
	}
	body := strings.TrimSpace(message)
	prompt := "[Teammate message from " + senderName + " in your shared chat — reply directly in this chat]"
	if body != "" {
		prompt += "\n\n" + body
	}
	if len(attachmentPaths) > 0 {
		prompt += filesInContextMarker + " " + strings.Join(attachmentPaths, ", ")
	}
	if line := strings.TrimSpace(ownLine); line != "" {
		prompt += "\n\n[When " + senderName + " asks: " + line + "]"
	}
	return prompt
}

func (api *StreamingAPI) saveCrewPairAttachments(ctx context.Context, ownerClaims *UserClaims, projectID, workspacePath string, items []crewPairAttachment) ([]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	if err := validateCrewPairAttachments(items); err != nil {
		return nil, err
	}
	workspacePath = strings.TrimSuffix(strings.TrimSpace(workspacePath), "/")
	if workspacePath == "" {
		workspacePath = strings.TrimSuffix(strings.TrimSpace(crewProjectRootByID(projectID)), "/")
	}
	if workspacePath == "" {
		return nil, fmt.Errorf("project workspace is unavailable for attachments")
	}
	reqCtx := context.WithValue(ctx, UserContextKey, ownerClaims)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, "/api/crew-teams/pair-upload", nil)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(items))
	for _, item := range items {
		rel := "uploads/" + uuid.NewString() + "-" + crewUploadName(item.FileName)
		buf := &externalBufferedResponse{}
		api.externalWriteCrewFile(buf, req, ownerClaims, map[string]any{
			"crew_id":        projectID,
			"path":           rel,
			"content_base64": strings.TrimSpace(item.FileBase64),
		})
		if buf.status != http.StatusOK {
			return nil, fmt.Errorf("could not save attachment %q", crewUploadName(item.FileName))
		}
		paths = append(paths, workspacePath+"/"+rel)
	}
	return paths, nil
}

func crewPairChatOwnerOnlySlash(message string) bool {
	trimmed := strings.TrimSpace(message)
	if !strings.HasPrefix(trimmed, "/") {
		return false
	}
	cmd := strings.ToLower(strings.Fields(trimmed)[0])
	switch cmd {
	case "/compact", "/clear", "/reset", "/model", "/settings", "/limits", "/login", "/logout", "/permissions":
		return true
	}
	return false
}

type crewPairAdmitted struct {
	team       crewTeam
	agent      crewTeamRegisteredAgent
	ownerID    string
	ownerName  string
	senderID   string
	senderName string
	// outsider: a company member outside the Team chosen on this agent's Pairing list (Online Agents v1). They see only
	// this agent: no other projects or agents in the # picker, and no project or agent tags on send.
	outsider bool
}

func admitCrewPairChat(r *http.Request, project, agentID string) (crewPairAdmitted, int, string, string) {
	claims := GetUserFromContext(r.Context())
	if !crewChatWebsiteClaims(claims) {
		return crewPairAdmitted{}, http.StatusForbidden, "chat_signin_required", "Sign in through the app or website to message in this chat."
	}
	caller := claims.UserID
	if !crewTeamAccountActive(caller) {
		return crewPairAdmitted{}, http.StatusForbidden, "account_inactive", "Your account is not active on this server."
	}
	t, err := readCrewTeam(project)
	var a crewTeamRegisteredAgent
	var ok, outsider bool
	if err == nil && t.On && t.member(caller) {
		a, ok = t.Agents[agentID]
		if !ok || a.ID == "" {
			return crewPairAdmitted{}, http.StatusNotFound, "agent_not_found", "This agent is no longer available in the Team."
		}
	} else if st, sa, _, found := crewServerPairAgent(r.Context(), project, caller, agentID); found {
		t, a, ok = st, sa, true
	} else if ca, found := t.Agents[agentID]; err == nil && found && crewPairChosenOutsider(t, t.withProjectRecord(ca), caller) {
		a, ok, outsider = ca, true, true
		logOnlineAgent("pair_admitted", "project", project, "agent", ca.ID, "viewer", teamLogID(caller), "scope", "chosen_outside_team")
	} else {
		return crewPairAdmitted{}, http.StatusForbidden, "team_forbidden", "This Team is not available to you."
	}
	owner := a.OwnerID
	if maker := crewTeamProjectMaker(owner); maker != "" {
		owner = maker
	}
	if !crewTeamAccountActive(owner) {
		return crewPairAdmitted{}, http.StatusForbidden, "owner_inactive", "This agent's owner is no longer active."
	}
	ownerName := firstNonEmptyTrimmed(crewPersonShortName(owner), owner)
	if caller == owner {
		return crewPairAdmitted{}, http.StatusBadRequest, "own_agent", "Use your own message box for your own agent."
	}
	if a.Kind == "terminal" {
		return crewPairAdmitted{}, http.StatusForbidden, "pair_unsupported", "You can't type in a terminal agent's chat. Message it instead."
	}
	now := crewPairNow()
	// Recheck every operation, including a composer opened before a downgrade.
	shared := t.withProjectRecord(a)
	if !t.canWrite(a.ID, caller, now) {
		if shared.canReadAt(caller, now) && crewPairViewerInScopeFor(t, shared, caller) {
			logOnChange("team_send|"+project+"|"+a.ID+"|"+caller, "[CREW_TEAM] event=team_send project=%s agent=%s sender=%s outcome=refused reason=view_only", project, a.ID, logUsernameForUserID(caller))
			return crewPairAdmitted{}, http.StatusForbidden, "view_only", "You can view this chat. Ask through your own agent or ask the owner to let you type."
		}
		if shared.hadTimedPairExpiredAt(now) {
			logTeamShareDecision("refused", project, a.ID, caller, crewTeamAudienceOnlyMe, "none", shared.PairExpiresAt, "pair_expired")
			return crewPairAdmitted{}, http.StatusForbidden, "pair_expired", "This shared session ended."
		}
		reason := "only_me"
		if shared.audienceAt(now) == crewTeamAudienceChosen {
			reason = "not_chosen"
		} else if shared.Shared || len(shared.AskPeople) > 0 {
			// Let the Team ask it / ask-only allowlist: askers never type, Stop or approve in its chat (#8241, D4, #8781).
			reason = "share_only"
		}
		logOnChange("team_send|"+project+"|"+a.ID+"|"+caller, "[CREW_TEAM] event=team_send project=%s agent=%s sender=%s audience=%s outcome=refused reason=%s", project, a.ID, logUsernameForUserID(caller), shared.audienceAt(now), reason)
		return crewPairAdmitted{}, http.StatusForbidden, "not_shared", a.Name + " isn't shared with you. Ask " + ownerName + " to add you."
	}
	logOnChange("team_send|"+project+"|"+a.ID+"|"+caller, "[CREW_TEAM] event=team_send project=%s agent=%s sender=%s audience=%s outcome=allowed", project, a.ID, logUsernameForUserID(caller), shared.audience())
	senderName := firstNonEmptyTrimmed(crewPersonShortName(caller), claims.Username, caller)
	return crewPairAdmitted{team: t, agent: a, ownerID: owner, ownerName: ownerName, senderID: caller, senderName: senderName, outsider: outsider}, 0, "", ""
}

func crewPairMacSocket(t crewTeam, project, ownerID string) *crewMacSocket {
	if ownerID == t.OwnerID {
		b, err := crewroot.ReadSync(project)
		if err != nil || b == nil || b.Side != "server" || b.Editing != "local" || b.PendingAction != "" {
			return nil
		}
		return crewMacSocketFor(ownerID, project, b.PairID)
	}
	if pair, ok := t.memberMac(ownerID); ok {
		return crewMacSocketFor(ownerID, project, pair)
	}
	return nil
}

// handleCrewTeamPairSend is POST /api/crew-teams/{project}/pair-send.
// Accepts {agent_id, message, submission_id, delivery_mode, attachments} plus # tags and one ! skill that both the
// owner and the teammate can reach (crew_team_pair_refs.go) — never model, mode, approval or setting overrides.
func (api *StreamingAPI) handleCrewTeamPairSend(w http.ResponseWriter, r *http.Request) {
	if IsLocalMode() {
		externalError(w, http.StatusConflict, "server_only", "Pair runs through your company server.")
		return
	}
	project := strings.TrimSpace(mux.Vars(r)["project"])
	var in struct {
		AgentID      string               `json:"agent_id"`
		Message      string               `json:"message"`
		SubmissionID string               `json:"submission_id,omitempty"`
		DeliveryMode string               `json:"delivery_mode,omitempty"`
		Attachments  []crewPairAttachment `json:"attachments,omitempty"`
		// # tags and one ! skill, each checked against both the chat's owner and the teammate before the turn.
		WorkflowContextRefs []workflowContextRef `json:"workflow_context_refs,omitempty"`
		AgentContextRefs    []agentContextRef    `json:"agent_context_refs,omitempty"`
		RequestedSkillID    string               `json:"requested_skill_id,omitempty"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, crewPairMaxRequestBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		externalError(w, http.StatusBadRequest, "invalid_request", "Write a message or attach a file to send in this chat.")
		return
	}
	deliveryMode := strings.TrimSpace(in.DeliveryMode)
	if !validChatDeliveryMode(deliveryMode) {
		externalError(w, http.StatusBadRequest, "invalid_request", "delivery_mode must be steer or queue.")
		return
	}
	msg := strings.TrimSpace(in.Message)
	skillID := strings.TrimSpace(in.RequestedSkillID)
	if msg == "" && len(in.Attachments) == 0 && skillID == "" {
		externalError(w, http.StatusBadRequest, "empty_message", "Write a message or attach a file first.")
		return
	}
	if len(msg) > crewPairChatMaxBytes {
		externalError(w, http.StatusBadRequest, "message_too_long", "Keep your message shorter.")
		return
	}
	if err := validateCrewPairAttachments(in.Attachments); err != nil {
		externalError(w, http.StatusBadRequest, "invalid_attachment", err.Error())
		return
	}
	admitted, status, code, reason := admitCrewPairChat(r, project, strings.TrimSpace(in.AgentID))
	if status != 0 {
		externalError(w, status, code, reason)
		return
	}
	if crewPairChatOwnerOnlySlash(msg) {
		externalError(w, http.StatusForbidden, "owner_only_action", "Only "+admitted.ownerName+" can run that command or change settings in this chat. Send a normal message or ask "+admitted.ownerName+" here.")
		return
	}
	refs, agentRefs, ok := api.crewPairRefsFromRequest(w, r, project, admitted, in.WorkflowContextRefs, in.AgentContextRefs, skillID)
	if !ok {
		return
	}
	submissionID := strings.TrimSpace(in.SubmissionID)
	if submissionID == "" {
		submissionID = "pair-" + uuid.NewString()
	}
	ownLine := crewPairOwnLine(admitted.agent, admitted.senderID)
	log.Printf("[CREW_PAIR] project=%s agent=%s sender=%s owner=%s place=%s attachments=%d has_line=%t event=send", project, admitted.agent.ID, logUsernameForUserID(admitted.senderID), logUsernameForUserID(admitted.ownerID), admitted.agent.Place, len(in.Attachments), ownLine != "")

	if admitted.agent.Place == "mac" {
		tab := admitted.agent.Tab
		if tab == macDefaultTab {
			tab = ""
		}
		call := crewChatCall{
			ID:                  uuid.NewString(),
			Operation:           "pair_send",
			Tab:                 tab,
			Message:             msg,
			DeliveryMode:        deliveryMode,
			PairAttachments:     in.Attachments,
			SubmissionID:        submissionID,
			Caller:              admitted.senderID,
			SenderName:          admitted.senderName,
			SenderLine:          ownLine,
			RequestedSkillID:    skillID,
			WorkflowContextRefs: refs,
			AgentContextRefs:    agentRefs,
		}
		sock := crewPairMacSocket(admitted.team, project, admitted.ownerID)
		if sock == nil {
			// The Mac is off: the message waits on the server and goes in when it is back (#8241, D1).
			if err := holdCrewPairSend(project, admitted, call); err != nil {
				if errors.Is(err, errCrewMacHeldFull) {
					externalError(w, http.StatusTooManyRequests, "too_many_waiting", "Too many of your messages are already waiting for "+admitted.ownerName+"'s Mac. Send more when it is back.")
					return
				}
				externalError(w, http.StatusServiceUnavailable, "not_saved", "Your message could not be saved. Please try again.")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"queued": true, "submission_id": submissionID,
				"notice": admitted.ownerName + "'s Mac is off. Your message goes in when it's back."})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 55*time.Second)
		defer cancel()
		res, _, err := sock.command(ctx, project, call)
		if err != nil {
			externalError(w, http.StatusGatewayTimeout, "mac_timeout", admitted.ownerName+"'s Mac did not respond. Check the chat before sending again.")
			return
		}
		writeCrewChatResult(w, res)
		return
	}

	// Online (server) project: dispatch against the owner's existing conversation record, stamped with verified sender.
	rec, recStatus, recCode, recReason := crewPairOnlineRecord(r.Context(), admitted)
	if recStatus != 0 {
		externalError(w, recStatus, recCode, recReason)
		return
	}
	ownerClaims := &UserClaims{UserID: admitted.ownerID, Username: admitted.ownerID}
	crewID := firstNonEmptyTrimmed(rec.ResourceID, crewResourceProjectID(admitted.agent.ChatKey), project)
	attachmentPaths, err := api.saveCrewPairAttachments(r.Context(), ownerClaims, crewID, rec.WorkspacePath, in.Attachments)
	if err != nil {
		externalError(w, http.StatusBadRequest, "attachment_failed", err.Error())
		return
	}
	ctx := context.WithValue(r.Context(), UserContextKey, ownerClaims)
	api.dispatchSharedChat(w, ctx, rec.SessionID, admitted.senderID, admitted.senderName, msg, ownLine, submissionID, attachmentPaths, AgentProfileChatRequest{
		DeliveryMode:         apicontract.ChatDeliveryMode(deliveryMode),
		ConversationKey:      admitted.agent.ChatKey,
		RequestedSkillID:     skillID,
		WorkflowContextPaths: crewPairRefPaths(refs),
		WorkflowContextRefs:  refs,
		AgentContextRefs:     agentRefs,
	})
}

// Both audiences use the same online turn. Admission, storage identity and
// permitted context are resolved by the caller, never by a client mode flag.
func (api *StreamingAPI) dispatchSharedChat(w http.ResponseWriter, ctx context.Context, session, sender, name, message, ownLine, submissionID string, paths []string, turn AgentProfileChatRequest) {
	attr := crewPairAttribution(sender, name, message, submissionID)
	if len(paths) > 0 {
		attr["uploaded_attachments"] = append([]string(nil), paths...)
	}
	ctx = context.WithValue(ctx, deliveredAgentMessageKey{}, attr)
	turn.Message = crewPairPromptWithAttachments(name, message, paths, ownLine)
	payload, _ := json.Marshal(turn)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/api/agent-profiles/work/query", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-ID", session)
	req.Header.Set("Idempotency-Key", submissionID)
	req = mux.SetURLVars(req, map[string]string{"id": crewProfileID})
	api.handleAgentProfileChatQuery(w, req)
}

type crewPairQueuedRow = apicontract.PairQueuedMessage

const (
	crewPairOfflineReadNoticePrefix = "> Teammates' agents read this chat"
	crewPairOfflineReceiptPrefix    = "> AgentWorks offline receipt:"
)

func crewPairPlaceholderSenderLabel(label string) bool {
	trimmed := strings.TrimSpace(label)
	return trimmed == "" || strings.EqualFold(trimmed, "unknown") || strings.EqualFold(trimmed, "owner")
}

func crewPairOwnerSenderLabel(ownerID string) string {
	trimmedID := strings.TrimSpace(ownerID)
	if IsLocalMode() || trimmedID == "" || strings.EqualFold(trimmedID, "default") {
		return "Owner"
	}
	name := strings.TrimSpace(crewPersonShortName(trimmedID))
	if name == "" || strings.EqualFold(name, "unknown") {
		return "Owner"
	}
	return name
}

func crewPairResolvedOwnerLabel(ownerName, ownerID string) string {
	for _, candidate := range []string{ownerName, crewPersonShortName(ownerID)} {
		trimmed := strings.TrimSpace(candidate)
		if trimmed != "" && !strings.EqualFold(trimmed, "unknown") {
			return trimmed
		}
	}
	return "Owner"
}

func isCrewOfflineHandbackQuoteLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	return strings.HasPrefix(trimmed, crewPairOfflineReadNoticePrefix) ||
		strings.HasPrefix(trimmed, crewPairOfflineReceiptPrefix)
}

// sanitizeCrewPairQueuedMessage strips internal leading wrappers that must not leak into
// teammates' Paired Queued bar: [AGENTWORKS SESSION] blocks and owner-only offline
// read-audit / receipt blockquote lines prepended by crewOfflineAppHandbackInput.
func sanitizeCrewPairQueuedMessage(text string) string {
	cur := strings.TrimSpace(text)
	for {
		prev := cur
		if stripped := strings.TrimSpace(stripSessionMode(cur)); stripped != cur {
			cur = stripped
		} else if strings.HasPrefix(cur, sessionModeOpen) {
			if _, rest, ok := strings.Cut(cur, sessionModeClose); ok {
				cur = strings.TrimSpace(rest)
			}
		}
		lines := strings.Split(cur, "\n")
		i := 0
		stripped := false
		for i < len(lines) {
			trimmed := strings.TrimSpace(lines[i])
			if isCrewOfflineHandbackQuoteLine(trimmed) {
				stripped = true
				i++
				continue
			}
			if stripped && trimmed == "" {
				i++
				continue
			}
			break
		}
		if stripped {
			cur = strings.TrimSpace(strings.Join(lines[i:], "\n"))
		}
		if cur == prev {
			break
		}
	}
	if strings.HasPrefix(cur, turnContextMarker) {
		return ""
	}
	if idx := strings.Index(cur, "\n\n"+turnContextMarker); idx >= 0 {
		cur = cur[:idx]
	}
	return strings.TrimSpace(cur)
}

func rewriteCrewPairQueueMacResult(res crewChatResult, ownerLabel string) crewChatResult {
	if res.Status != http.StatusOK || len(res.Body) == 0 {
		return res
	}
	var payload struct {
		Messages []crewPairQueuedRow `json:"messages"`
	}
	if err := json.Unmarshal(res.Body, &payload); err != nil {
		return res
	}
	resolvedOwner := firstNonEmptyTrimmed(ownerLabel, "Owner")
	if payload.Messages == nil {
		payload.Messages = []crewPairQueuedRow{}
	}
	for i := range payload.Messages {
		if crewPairPlaceholderSenderLabel(payload.Messages[i].SenderLabel) {
			payload.Messages[i].SenderLabel = resolvedOwner
		} else {
			payload.Messages[i].SenderLabel = strings.TrimSpace(payload.Messages[i].SenderLabel)
		}
		payload.Messages[i].Message = sanitizeCrewPairQueuedMessage(payload.Messages[i].Message)
	}
	if body, err := json.Marshal(payload); err == nil {
		res.Body = body
	}
	return res
}

func (api *StreamingAPI) crewPairQueuedMessages(ctx context.Context, ownerID, sessionID, viewerID string) []crewPairQueuedRow {
	turns, err := api.readConversationTurnQueue(ctx, ownerID)
	if err != nil {
		return []crewPairQueuedRow{}
	}
	out := []crewPairQueuedRow{}
	for _, turn := range turns {
		if turn.UserID != ownerID || turn.SessionID != sessionID {
			continue
		}
		meta := queuedTurnDisplayAttribution(sessionID, turn)
		src, _ := meta["source"].(string)
		senderLabel, _ := meta["sender_label"].(string)
		senderID, _ := meta["sender_user_id"].(string)
		text, _ := meta["display_content"].(string)
		if strings.TrimSpace(text) == "" {
			text = sanitizeCrewPairQueuedMessage(turn.Request.Query)
		}
		if strings.TrimSpace(senderLabel) == "" {
			senderLabel = crewPairOwnerSenderLabel(ownerID)
		} else {
			senderLabel = strings.TrimSpace(senderLabel)
		}
		canCancel := src == "team_pair" && senderID != "" && senderID == viewerID && turn.StartedAt == nil && !turn.Steering
		out = append(out, crewPairQueuedRow{
			ID:          turn.ID,
			Message:     strings.TrimSpace(text),
			SenderLabel: senderLabel,
			CanCancel:   canCancel,
			Started:     turn.StartedAt != nil,
		})
	}
	return out
}

func (api *StreamingAPI) cancelOwnPairQueuedMessage(ctx context.Context, ownerID, sessionID, callerID, messageID string) (int, error) {
	if strings.TrimSpace(callerID) == "" || strings.TrimSpace(messageID) == "" {
		return http.StatusBadRequest, fmt.Errorf("choose a queued message to cancel")
	}
	lock := productConversationRegistryMutex(conversationTurnQueuePath(ownerID))
	lock.Lock()
	defer lock.Unlock()
	turns, err := api.readConversationTurnQueue(ctx, ownerID)
	if err != nil {
		return http.StatusServiceUnavailable, fmt.Errorf("cannot read queued messages")
	}
	for i, turn := range turns {
		if turn.ID != messageID || turn.UserID != ownerID || turn.SessionID != sessionID {
			continue
		}
		meta := queuedTurnDisplayAttribution(sessionID, turn)
		if meta["source"] != "team_pair" || meta["sender_user_id"] != callerID {
			return http.StatusForbidden, fmt.Errorf("you can only cancel your own queued messages")
		}
		if turn.StartedAt != nil {
			return http.StatusConflict, fmt.Errorf("this message has already started; only the owner can stop a running turn")
		}
		turns = append(turns[:i], turns[i+1:]...)
		if err := api.writeConversationTurnQueue(ctx, ownerID, turns); err != nil {
			return http.StatusServiceUnavailable, fmt.Errorf("could not cancel queued message")
		}
		log.Printf("[CREW_PAIR] event=queued_cancelled session=%s sender=%s message=%s", sessionID, logUsernameForUserID(callerID), messageID)
		return http.StatusOK, nil
	}
	return http.StatusNotFound, fmt.Errorf("queued message not found")
}

// crewPairMacPollWait caps how long a polled pair read (queue, running tasks) waits for the chat owner's Mac. It stays
// under the pairing person's Mac proxy read timeout (6 s), so a slow owner Mac yields an empty answer instead of a
// proxy timeout (#6551).
const crewPairMacPollWait = 4 * time.Second

// handleCrewTeamPairQueue is GET /api/crew-teams/{project}/pair-queue?agent_id=<id>.
func (api *StreamingAPI) handleCrewTeamPairQueue(w http.ResponseWriter, r *http.Request) {
	if IsLocalMode() {
		externalJSON(w, map[string]any{"messages": []crewPairQueuedRow{}})
		return
	}
	project := strings.TrimSpace(mux.Vars(r)["project"])
	agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	started := time.Now()
	admitted, status, code, reason := admitCrewPairChat(r, project, agentID)
	if status != 0 {
		externalError(w, status, code, reason)
		return
	}
	admitDone, source := time.Now(), "server"
	defer func() {
		recordCrewPairTiming("pair_queue", project, agentID, admitted.agent.Place, source, admitDone.Sub(started), time.Since(admitDone), time.Since(started))
	}()
	if admitted.agent.Place == "mac" {
		source = "mac"
		sock := crewPairMacSocket(admitted.team, project, admitted.ownerID)
		if sock == nil {
			// The Mac is off: the Pair messages waiting for it (#8241).
			source = "mac_offline"
			externalJSON(w, map[string]any{"messages": crewPairHeldRows(project, admitted.agent.ID, admitted.senderID)})
			return
		}
		tab := admitted.agent.Tab
		if tab == macDefaultTab {
			tab = ""
		}
		ctx, cancel := context.WithTimeout(r.Context(), crewPairMacPollWait)
		defer cancel()
		res, _, err := sock.command(ctx, project, crewChatCall{ID: uuid.NewString(), Operation: "pair_queue", Tab: tab, Caller: admitted.senderID})
		if err != nil {
			source = "mac_timeout"
			logOnChange("pair_queue_mac|"+project+"|"+agentID, "[CREW_PAIR] event=pair_queue project=%s agent=%s owner=%s place=mac source=mac_timeout shown=0", project, agentID, logUsernameForUserID(admitted.ownerID))
			externalJSON(w, map[string]any{"messages": []crewPairQueuedRow{}})
			return
		}
		writeCrewChatResult(w, rewriteCrewPairQueueMacResult(res, crewPairResolvedOwnerLabel(admitted.ownerName, admitted.ownerID)))
		return
	}
	doc, err := defaultProductConversationRegistryStore().loadDocument(r.Context(), productConversationRegistryPath(admitted.ownerID))
	if err != nil {
		externalJSON(w, map[string]any{"messages": []crewPairQueuedRow{}})
		return
	}
	rec, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, admitted.agent.ChatKey)]
	if !ok || strings.TrimSpace(rec.SessionID) == "" {
		externalJSON(w, map[string]any{"messages": []crewPairQueuedRow{}})
		return
	}
	externalJSON(w, map[string]any{"messages": api.crewPairQueuedMessages(r.Context(), admitted.ownerID, rec.SessionID, admitted.senderID)})
}

// handleCrewTeamPairCancelQueued is DELETE /api/crew-teams/{project}/pair-queue/{message_id}?agent_id=<id>.
func (api *StreamingAPI) handleCrewTeamPairCancelQueued(w http.ResponseWriter, r *http.Request) {
	if IsLocalMode() {
		externalError(w, http.StatusConflict, "server_only", "Pair runs through your company server.")
		return
	}
	project := strings.TrimSpace(mux.Vars(r)["project"])
	messageID := strings.TrimSpace(mux.Vars(r)["message_id"])
	agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	admitted, status, code, reason := admitCrewPairChat(r, project, agentID)
	if status != 0 {
		externalError(w, status, code, reason)
		return
	}
	if admitted.agent.Place == "mac" {
		sock := crewPairMacSocket(admitted.team, project, admitted.ownerID)
		if sock == nil {
			// The Mac is off: cancel the caller's own message waiting for it (#8241).
			codeStatus, err := cancelCrewPairHeld(project, admitted.agent.ID, admitted.senderID, messageID)
			if err != nil {
				externalError(w, codeStatus, "cancel_refused", err.Error())
				return
			}
			externalJSON(w, map[string]any{"cancelled": true, "message_id": messageID})
			return
		}
		tab := admitted.agent.Tab
		if tab == macDefaultTab {
			tab = ""
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		res, _, err := sock.command(ctx, project, crewChatCall{ID: uuid.NewString(), Operation: "pair_cancel_queued", Tab: tab, Caller: admitted.senderID, Message: messageID})
		if err != nil {
			externalError(w, http.StatusGatewayTimeout, "mac_timeout", admitted.ownerName+"'s Mac did not respond.")
			return
		}
		writeCrewChatResult(w, res)
		return
	}
	doc, err := defaultProductConversationRegistryStore().loadDocument(r.Context(), productConversationRegistryPath(admitted.ownerID))
	if err != nil {
		externalError(w, http.StatusNotFound, "not_found", "Queued message not found.")
		return
	}
	rec, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, admitted.agent.ChatKey)]
	if !ok || strings.TrimSpace(rec.SessionID) == "" {
		externalError(w, http.StatusNotFound, "not_found", "Queued message not found.")
		return
	}
	codeStatus, err := api.cancelOwnPairQueuedMessage(r.Context(), admitted.ownerID, rec.SessionID, admitted.senderID, messageID)
	if err != nil {
		externalError(w, codeStatus, "cancel_refused", err.Error())
		return
	}
	externalJSON(w, map[string]any{"cancelled": true, "message_id": messageID})
}

// handleCrewTeamPairAction is POST /api/crew-teams/{project}/pair-action {agent_id, action, answer, task}. Anyone pairing
// in a chat may answer its question and approval cards (action=answer, answer = the card's answer body), stop its running
// turn (action=stop) and stop one of its running sub-agents or background commands (action=stop_task, task = the item's
// id from pair-tasks, #6280), on the owner's Mac or the server (owner, 7 Dec: "lets not over engineer security... ease
// of use is more important"). Admission is the same as Pair send; the action runs as the chat's own answer or Stop.
func (api *StreamingAPI) handleCrewTeamPairAction(w http.ResponseWriter, r *http.Request) {
	if IsLocalMode() {
		externalError(w, http.StatusConflict, "server_only", "Pair runs through your company server.")
		return
	}
	project := strings.TrimSpace(mux.Vars(r)["project"])
	var in struct {
		AgentID string          `json:"agent_id"`
		Action  string          `json:"action"`
		Answer  json.RawMessage `json:"answer,omitempty"`
		Task    string          `json:"task,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 160<<10)).Decode(&in); err != nil {
		externalError(w, http.StatusBadRequest, "invalid_request", "Send agent_id and action.")
		return
	}
	action := strings.TrimSpace(in.Action)
	if action != "answer" && action != "stop" && action != "stop_task" {
		externalError(w, http.StatusBadRequest, "invalid_action", "action must be answer, stop or stop_task.")
		return
	}
	if action == "answer" && !json.Valid(in.Answer) {
		externalError(w, http.StatusBadRequest, "invalid_answer", "Send a valid answer.")
		return
	}
	task := strings.TrimSpace(in.Task)
	if action == "stop_task" && (task == "" || len(task) > crewPairTaskIDMaxBytes) {
		externalError(w, http.StatusBadRequest, "invalid_task", "Choose a running task to stop.")
		return
	}
	admitted, status, code, reason := admitCrewPairChat(r, project, strings.TrimSpace(in.AgentID))
	if status != 0 {
		if action == "stop_task" {
			log.Printf("[CREW_PAIR] event=pair_bg_stop project=%s agent=%s teammate=%s task=%s outcome=refused reason=%s", project, strings.TrimSpace(in.AgentID), logUsernameForUserID(GetUserIDFromContext(r.Context())), task, code)
		} else {
			log.Printf("[CREW_PAIR] project=%s agent=%s sender=%s event=pair_%s_refused reason=%s", project, strings.TrimSpace(in.AgentID), logUsernameForUserID(GetUserIDFromContext(r.Context())), action, code)
		}
		externalError(w, status, code, reason)
		return
	}
	if action == "stop_task" {
		api.crewPairStopTask(w, r, project, admitted, task)
		return
	}
	log.Printf("[CREW_PAIR] project=%s agent=%s sender=%s owner=%s place=%s event=pair_%s", project, admitted.agent.ID, logUsernameForUserID(admitted.senderID), logUsernameForUserID(admitted.ownerID), admitted.agent.Place, action)
	// Every refusal after admission logs its reason too (review of #6145).
	refuse := func(status int, code, message string) {
		log.Printf("[CREW_PAIR] project=%s agent=%s sender=%s owner=%s event=pair_%s_refused reason=%s", project, admitted.agent.ID, logUsernameForUserID(admitted.senderID), logUsernameForUserID(admitted.ownerID), action, code)
		externalError(w, status, code, message)
	}
	if admitted.agent.Place == "mac" {
		sock := crewPairMacSocket(admitted.team, project, admitted.ownerID)
		if sock == nil {
			refuse(http.StatusServiceUnavailable, "mac_offline", admitted.ownerName+"'s Mac is offline. This works again when "+admitted.ownerName+"'s Mac is back online.")
			return
		}
		tab := admitted.agent.Tab
		if tab == macDefaultTab {
			tab = ""
		}
		ctx, cancel := context.WithTimeout(r.Context(), 55*time.Second)
		defer cancel()
		res, _, err := sock.command(ctx, project, crewChatCall{ID: uuid.NewString(), Operation: "pair_" + action, Tab: tab, Caller: admitted.senderID, SenderName: admitted.senderName, Answer: in.Answer})
		if err != nil {
			refuse(http.StatusGatewayTimeout, "mac_timeout", admitted.ownerName+"'s Mac did not respond. Check the chat before trying again.")
			return
		}
		writeCrewChatResult(w, res)
		return
	}
	doc, err := defaultProductConversationRegistryStore().loadDocument(r.Context(), productConversationRegistryPath(admitted.ownerID))
	if err != nil {
		refuse(http.StatusConflict, "chat_unavailable", "This chat is unavailable right now.")
		return
	}
	rec, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, admitted.agent.ChatKey)]
	if !ok || strings.TrimSpace(rec.SessionID) == "" {
		refuse(http.StatusConflict, "chat_not_started", "Ask "+admitted.ownerName+" to open this chat first.")
		return
	}
	ctx := context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: admitted.ownerID, Username: admitted.ownerID})
	if action == "stop" {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/api/session/cancel-turn", nil)
		req.Header.Set("X-Session-ID", rec.SessionID)
		api.handleCancelCurrentTurn(w, req)
		return
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/api/sessions/"+rec.SessionID+"/coding-agent-question/answer", bytes.NewReader(in.Answer))
	req.Header.Set("Content-Type", "application/json")
	req = mux.SetURLVars(req, map[string]string{"session_id": rec.SessionID})
	api.handleCodingAgentQuestionAnswer(w, req)
}
