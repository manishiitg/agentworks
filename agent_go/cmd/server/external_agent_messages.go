package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

func (api *StreamingAPI) externalMessagePeerForCaller(ctx context.Context, claims *UserClaims, caller triggerLinkCaller, inboxID string, send bool) (peer agentMessageEndpoint, retErr error) {
	check := "thread_identity"
	reason := "inbox_not_found"
	defer func() {
		if send && retErr != nil {
			log.Printf("[AGENT_REPLY] check=%s status=refused reason=%s inbox=%s agent=%s", check, reason, inboxID, caller.NamedAgentID)
		}
	}()
	store, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		reason = "store_error"
		return agentMessageEndpoint{}, err
	}
	for _, conversation := range store.Conversations {
		if conversation.ID != inboxID {
			continue
		}
		if !bridgeOrProductConversation(conversation) {
			reason = "not_bridge_conversation"
			continue
		}
		for side, endpoint := range conversation.Endpoints {
			if endpoint.External && messageEndpointMatches(endpoint, claims.UserID, caller) {
				check = "contact_admission"
				if err := recheckAgentConversationContact(ctx, conversation); err != nil {
					reason = "contact_refused"
					return agentMessageEndpoint{}, err
				}
				peer := conversation.Endpoints[1-side]
				peer, err = publishedAgentAuthorizationPeer(ctx, peer)
				if err != nil {
					reason = "published_peer_refused"
					return agentMessageEndpoint{}, err
				}
				peerClaims := claims
				// The hosted chat opened this inbox with this exact attached
				// agent. Answering it is mail, not a grant of product tools.
				// First sends and every other connection keep their own scopes.
				if send {
					peerClaims = hostedInboxReplyClaims(claims, conversation, side)
				}
				check = "peer_authorization"
				if err := api.externalAuthorizeConversationPeer(ctx, peerClaims, conversation, side, send && peerClaims == claims); err != nil {
					reason = "peer_refused"
					return agentMessageEndpoint{}, err
				}
				if peerClaims != claims {
					log.Printf("[AGENT_REPLY] check=hosted_peer_authorization status=allowed inbox=%s agent=%s peer_session=%s", conversation.ID, caller.NamedAgentID, peer.Session)
				}
				return peer, nil
			}
		}
		reason = "caller_mismatch"
	}
	for _, conversation := range store.Expired {
		if conversation.ID != inboxID {
			continue
		}
		if time.Since(conversation.ExpiredAt) > agentConversationIdleKeep {
			if reason == "inbox_not_found" {
				reason = "inbox_expired"
			}
			continue
		}
		for side, endpoint := range conversation.Endpoints {
			if endpoint.External && messageEndpointMatches(endpoint, claims.UserID, caller) {
				if err := api.externalAuthorizeMessagePeer(ctx, claims, conversation.Endpoints[1-side], send); err != nil {
					check = "peer_authorization"
					reason = "peer_refused"
					return agentMessageEndpoint{}, err
				}
				reason = "inbox_expired"
				return agentMessageEndpoint{}, fmt.Errorf("%w: inbox was removed by retention or capacity cleanup; start a new conversation", errCommunicationExpired)
			}
		}
		if reason == "inbox_not_found" {
			reason = "caller_mismatch"
		}
	}
	return agentMessageEndpoint{}, fmt.Errorf("conversation unavailable or access denied")
}

// ownTeamAgentByPerson: the person themself (their website or app, not an attached agent) asking their own Team agent
// that lives on their Mac (its relay twin) or in an online project that joined a Team. Team admission decides it
// (own_source); the Mac shared-agent audience and the server-chat checks below refused the owner ("conversation
// unavailable").
func ownTeamAgentByPerson(claims *UserClaims, peer agentMessageEndpoint) bool {
	if peer.UserID != claims.UserID || (claims.AccessToken != nil && claims.AccessToken.BoundAgentID != "") || IsLocalMode() {
		return false
	}
	return crewRelayTwin(peer.ID) || peer.Kind == triggerCallerCrew && len(crewTeamsJoinedByRecord(peer.ID)) > 0
}

// This authority belongs to the original inbox, not to the connection's tools.
// Use the same boundary at submission and again at queued delivery.
func hostedInboxReplyClaims(claims *UserClaims, c agentConversation, side int) *UserClaims {
	if claims == nil || claims.AccessToken == nil || side != 1 {
		return claims
	}
	agent, hosted, token := c.Endpoints[1], c.Endpoints[0], claims.AccessToken
	if !agent.External || agent.UserID != claims.UserID || token.BoundAgentID == "" || token.BoundAgentID != agent.NamedAgentID ||
		hosted.External || hosted.UserID != claims.UserID || !slices.ContainsFunc(c.Messages, func(m agentMessage) bool {
		return m.From == 0 && !serverAuthoredKind(m.Kind)
	}) {
		return claims
	}
	return messagePeerView(claims, false)
}

// messagePeerView is the access used to judge a chat inside AgentWorks that sent to an attached agent:
// when only receiving, the person's own access instead of the bound connection's scopes.
func messagePeerView(claims *UserClaims, send bool) *UserClaims {
	if send || claims == nil || claims.AccessToken == nil || claims.AccessToken.BoundAgentID == "" {
		return claims
	}
	person := *claims
	person.AccessToken = nil
	return &person
}

func (api *StreamingAPI) externalAuthorizeMessagePeer(ctx context.Context, claims *UserClaims, peer agentMessageEndpoint, send bool) error {
	token := claims.AccessToken
	denied := fmt.Errorf("conversation unavailable or access denied")
	// Every refusal says why (once per change, since wakes recheck on every poll).
	deny := func(reason string) error {
		logOnChange("agent_msg_peer:"+claims.UserID+":"+peer.Kind+":"+peer.ID+":"+peer.TeamAgentID, "[AGENT_MSG] event=peer_authorize outcome=refused reason=%s user=%s kind=%s peer=%s team_agent=%s send=%t", reason, logUsernameForUserID(claims.UserID), peer.Kind, peer.ID, peer.TeamAgentID, send)
		return denied
	}
	if peer.Kind == agentTeamPersonKind {
		if teamPersonPeerAllowed(claims.UserID, peer) && namedAgentOperationAllowed(claims, send) {
			return nil
		}
		return deny("team_person_not_allowed")
	}
	if peer.TeamAgentID != "" && (peer.UserID != claims.UserID || ownTeamAgentByPerson(claims, peer)) && namedAgentOperationAllowed(claims, send) {
		return crewTeamAdmitEndpoint(ctx, claims.UserID, peer)
	}

	// A published sender thread is mail to an admitted audience, not a grant of
	// Crew tools to an attached agent's messaging-only connection.
	if peer.PublishedAgent != "" && token != nil && token.BoundAgentID != "" {
		if _, err := publishedAgentAuthorizationPeer(ctx, peer); err == nil && claims.UserID == peer.PublishedAsker && namedAgentOperationAllowed(claims, send) {
			return nil
		}
		return deny("published_sender_not_allowed")
	}
	if peer.External {
		if peer.UserID != claims.UserID && peer.ShareID != "" {
			return api.externalAuthorizeSharedPeer(ctx, claims, peer, send)
		}
		if peer.UserID != claims.UserID || !namedAgentOperationAllowed(claims, send) {
			return deny("external_other_person")
		}
		if peer.NamedAgentID != "" {
			if _, err := namedAgentByID(ctx, peer.UserID, peer.NamedAgentID); err != nil {
				return deny("named_agent_missing")
			}
		}
		return nil
	}
	// An attached chat may contact a shared Mac agent, including its own person's published Mac agent.
	// Check the current audience before the own-hosted-chat receive guard: this is an explicit share,
	// and the attached connection carries messaging permissions, not general Crew tool permissions.
	if peer.Kind == triggerCallerCrew && peer.ChatKey != "" && !strings.HasPrefix(peer.ChatKey, "messages:") && !IsLocalMode() && crewRelayTwin(peer.ID) {
		if ownerOfCrewProjectID(peer.ID) != peer.UserID {
			return deny("shared_mac_owner_mismatch")
		}
		tab := macSharedAgentTab(peer.ID, peer.ChatKey)
		_, reason := macSharedAgentFor(peer.ID, tab, claims.UserID, peer.UserID)

		if reason == "" && token != nil {
			if token.BoundAgentID != "" {
				if !namedAgentOperationAllowed(claims, send) {
					reason = "messaging_not_allowed"
				}
			} else if !(token.Allows("crews:run") || !send && token.Allows("crews:read")) {
				reason = "crew_operation_not_allowed"
			}
		}
		if reason != "" {
			log.Printf("[CREW_SHARED_AGENT] project=%s tab=%s action=message_authorize refused reason=%s user=%s send=%t", peer.ID, tab, reason, logUsernameForUserID(claims.UserID), send)
			return denied
		}
		return nil
	}
	// An attached agent's connection exists only to receive its own mail: a chat inside AgentWorks that
	// wrote to it is judged by what the person can reach, not by the connection's tool scopes (which a
	// bound connection never has), or its messages would be stored and never delivered.
	if view := messagePeerView(claims, send); view != claims {
		// Only the person's OWN Builder or Crew chats may reach their attached agent.
		if peer.UserID != claims.UserID {
			log.Printf("[AGENT_MSG] refused a chat of another person: sender_user=%s kind=%s receiving_agent=%s", peer.UserID, peer.Kind, claims.AccessToken.BoundAgentName)
			return denied
		}
		claims = view
	}
	token = claims.AccessToken
	if peer.Kind == triggerCallerCrew && sharedCrewAgentPeer(ctx, claims.UserID, peer) {
		if token != nil && !(token.Allows("crews:run") || !send && token.Allows("crews:read")) {
			return deny("crew_operation_not_allowed")
		}
		if _, _, _, ok := api.externalCrewResolve(ctx, claims, peer.ID); ok {
			return nil
		}
	}
	if peer.Kind == triggerCallerCrew && peer.ChatKey != "" && isSideChatConversationKey(peer.ChatKey) {
		crew, manifest, _, ok := api.externalCrewResolve(ctx, claims, peer.ID)
		if ok && crew.OwnedByCaller {
			if send && !externalCodeRunAllowed(claims) {
				return deny("side_chat_run_not_allowed")
			}
			tab, found, e := crewTabForKey(ctx, claims.UserID, manifest.Product, peer.ChatKey, crew.Binding.WorkspacePath)
			if e == nil && found && tab.OwnerID == peer.UserID && tab.Record.SessionID == peer.Session {
				return nil
			}
		}
		return deny("side_chat_tab_mismatch")
	}
	if peer.Kind == triggerCallerCrew {
		if token != nil && !(token.Allows("crews:run") || !send && token.Allows("crews:read")) {
			return deny("crew_operation_not_allowed")
		}
		crew, _, _, ok := api.externalCrewResolve(ctx, claims, peer.ID)
		if !ok || normalizeTrackedWorkspacePath(agentProfileRuntimeWorkspace(crew.OwnerID, crew.Binding.WorkspacePath)) != normalizeTrackedWorkspacePath(peer.Path) {
			return deny("crew_not_reachable")
		}
		return nil
	}
	if peer.Kind == triggerCallerWorkflow {
		if strings.Contains(peer.ChatKey, codeChatSideMarker) {
			if token != nil && (!token.AllowsWorkflow(peer.ID) || !token.Allows("builder:chat")) {
				return deny("goal_chat_not_allowed")
			}
			if api.authorizeGoalMessageTab(ctx, peer) {
				return nil
			}
			return deny("goal_tab_not_allowed")
		}
		if token != nil && (!token.AllowsWorkflow(peer.ID) || !(token.Allows("runs:execute") || !send && token.Allows("workflows:read"))) {
			return deny("workflow_operation_not_allowed")
		}
		workflows, err := DiscoverWorkflowManifests(ctx)
		if err != nil {
			return deny("workflows_unavailable")
		}
		for _, workflow := range filterWorkflowManifestsForUser(claims, workflows) {
			if workflow.Manifest != nil && workflow.Manifest.ID == peer.ID && normalizeTrackedWorkspacePath(workflow.WorkspacePath) == normalizeTrackedWorkspacePath(peer.Path) {
				return nil
			}
		}
	}
	return deny("no_matching_peer")
}

func (api *StreamingAPI) externalMessageTarget(ctx context.Context, claims *UserClaims, args map[string]any) (triggerTarget, error) {
	return api.externalMessageTargetForOperation(ctx, claims, args, true)
}

func (api *StreamingAPI) externalMessageTargetForOperation(ctx context.Context, claims *UserClaims, args map[string]any, send bool) (triggerTarget, error) {
	name := strings.TrimSpace(externalArg(args, "target"))
	if externalArg(args, "crew_id") != "" || externalArg(args, "workflow_id") != "" || externalArg(args, "chat_id") != "" {
		log.Printf("[AGENT_MESSAGE] action=refused reason=retired_product_target")
		return triggerTarget{}, fmt.Errorf("Use an agent address from list_agents, not a product or chat target")
	}
	if !namedAgentOperationAllowed(claims, send) {
		return triggerTarget{}, fmt.Errorf("connection lacks messaging access")
	}
	sender := ""
	if label := externalArg(args, "agent_name"); label != "" {
		a, err := namedAgentForClaims(ctx, claims, label)
		if err != nil {
			return triggerTarget{}, err
		}
		sender = a.ID
	}
	return api.resolveBridgeMessageAgent(ctx, claims, name, sender)
}

// externalOwnerAuthority reports whether a message to a Crew over this connection may start the Crew owner's own turn
// (856-59): the connection is the person's own (not bound to one registered agent), may write Crews, is not narrowed to
// other Crews or to a folder guard, and the Crew is one it may use. A read-only, run-only, folder-capped, agent-bound or
// Crew-narrowed connection never qualifies; whether the person owns the Crew is checked again at delivery.
func externalOwnerAuthority(claims *UserClaims, target triggerTarget) bool {
	if claims == nil || claims.AccessToken == nil || target.Kind != triggerCallerCrew {
		return false
	}
	token := claims.AccessToken
	return strings.TrimSpace(token.BoundAgentName) == "" && strings.TrimSpace(token.BoundAgentID) == "" &&
		token.Allows("crews:write") && token.Allows("crews:run") && token.AllowsCrew(target.CrewID) && token.FileGuard == nil
}

func isOwnHostedCrewAgent(ctx context.Context, userID, namedAgentID string) bool {
	if userID == "" || namedAgentID == "" {
		return false
	}
	s, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		return false
	}
	for _, a := range s.Agents {
		if a.ID == namedAgentID && a.UserID == userID && a.Hosted != nil && a.Hosted.Profile == crewProfileID {
			return true
		}
	}
	return false
}

func (api *StreamingAPI) externalSendMessage(w http.ResponseWriter, r *http.Request, args map[string]any, target triggerTarget) {
	if target.NamedAgentID != "" {
		if err := authorizeAgentMailRequest(r, map[string]any{"action": "send", "target": "agent:resolved"}); err != nil {
			externalError(w, 403, "cli_required", err.Error())
			return
		}
	}
	if externalArg(args, "inbox_id") == "" && target.Kind != "" {
		var err error
		target, err = api.resolveAgentChatTarget(r.Context(), target, externalArg(args, "chat_id"))
		if err != nil {
			externalCommunicationError(w, 404, "chat_unavailable", err)
			return
		}
	}
	claims := GetUserFromContext(r.Context())
	caller, err := api.externalMessageCaller(r.Context(), claims, args)
	if err != nil {
		externalCommunicationError(w, 404, "not_found", err)
		return
	}
	productAskChannel, _ := r.Context().Value(productAskChannelKey{}).(bool)
	// A person asks a Team agent as themselves (the Ask box under a teammate's agent): Team admission below is the
	// check. Every other unnamed send is refused (#2762).
	teamAsk := false
	refuseUnnamed := func() bool {
		if productAskChannel || caller.NamedAgentID != "" || teamAsk {
			return false
		}
		log.Printf("[AGENT_MESSAGE] action=refused actor=%s target=%s team_agent=%q hosted=%t reason=named_sender_required", logUsernameForUserID(claims.UserID), firstNonEmptyTrimmed(target.NamedAgentID, target.TeamAgentID, target.CrewID), target.TeamAgentID, target.Hosted != nil)
		externalError(w, 403, "named_sender_required", "Use your registered AgentBridge identity to send messages.")
		return true
	}
	if (externalArg(args, "action") == "ask" || agentMessageQueueArgs(args)) && externalArg(args, "inbox_id") == "" {
		target, err = crewTeamAskTarget(r.Context(), claims.UserID, target, externalArg(args, "offline"))
		var choice crewTeamOfflineChoiceNeeded
		if errors.As(err, &choice) {
			if out, ok := tryAsleepMacCopyAnswer(r.Context(), claims.UserID, choice, externalArg(args, "message")); ok {
				externalJSON(w, out)
				return
			}
			writeCrewTeamOfflineChoice(w, choice)
			return
		}
		if err != nil {
			externalCommunicationError(w, 409, "ask_unavailable", err)
			return
		}
		// Quick answer in a server project asks the signed-in person's own hosted Crew agent from the app (#5051).
		ownHostedCrewAsk := claims.AccessToken == nil && target.Hosted != nil && target.ShareOwnerUserID == "" && target.Hosted.Profile == crewProfileID
		teamAsk = target.TeamAgentID != "" || crewSeatShare(target.ShareID) || ownHostedCrewAsk
	}
	if externalArg(args, "inbox_id") == "" && refuseUnnamed() {
		return
	}
	productAsk, _ := r.Context().Value(productAskChannelKey{}).(bool)
	caller.OwnerAuthority = !productAsk && caller.NamedAgentID == "" && externalOwnerAuthority(claims, target)
	inbox := strings.TrimSpace(externalArg(args, "inbox_id"))
	if inbox != "" {
		peer, err := api.externalMessagePeerForCaller(r.Context(), claims, caller, inbox, true)
		if err != nil {
			externalCommunicationError(w, 404, "not_found", err)
			return
		}
		if caller.NamedAgentID == "" && !productAskChannel {
			if crewSeatShare(peer.ShareID) || (claims.AccessToken == nil && peer.NamedAgentID != "" && peer.UserID == claims.UserID && isOwnHostedCrewAgent(r.Context(), claims.UserID, peer.NamedAgentID)) {
				teamAsk = true
			} else if address, err := crewTeamEndpointAddress(r.Context(), peer); err == nil {
				_, _, err = crewTeamAdmitAddress(r.Context(), claims.UserID, address)
				teamAsk = err == nil
			}
		}
		if refuseUnnamed() {
			return
		}
		if target.Kind != "" && (target.NamedAgentID != "" && peer.NamedAgentID != target.NamedAgentID || target.NamedAgentID == "" && (peer.Kind != target.Kind || peer.ID != target.stampID() || peer.Profile != normalizeInternalProfileID(target.CrewProfile) || target.Chat != nil && peer.Session != target.Chat.SessionID)) {
			externalError(w, 400, "invalid_arguments", "inbox_id belongs to another target conversation")
			return
		}
	} else if err := api.externalAuthorizeMessagePeer(r.Context(), claims, targetMessageEndpoint(claims.UserID, target), true); err != nil {
		externalCommunicationError(w, 404, "not_found", err)
		return
	}
	// The person themself asking from their own Ask box (no agent identity) is their own screen, like their Team panel:
	// Quick answer asks their own In team agent on their Mac (crewOwnTeamAgentMessage).
	caller.TeamPanel = teamAsk && caller.NamedAgentID == "" && !productAskChannel
	files, err := prepareMessageFiles(args)
	if err != nil {
		externalError(w, 400, "message_refused", err.Error())
		return
	}
	taskCtx, err := agentTaskArgsContext(context.WithoutCancel(r.Context()), args)
	if err != nil {
		externalError(w, 400, "message_refused", err.Error())
		return
	}
	out, err := api.sendAgentMessage(taskCtx, claims.UserID, caller, target, externalArg(args, "message"), inbox, externalArg(args, "submission_id"), files...)
	if err != nil {
		externalCommunicationError(w, 400, "message_refused", err)
		return
	}
	api.linkAskToAutopilotTask(r.Context(), claims.UserID, args, out)
	if agentMessageQueueArgs(args) {
		log.Printf("[AGENTBRIDGE] event=queue_saved owner=%s message=%v inbox=%v", claims.UserID, out["message_id"], out["inbox_id"])
	}
	if caller.NamedAgentID != "" {
		recordNamedAgentActivity(r.Context(), caller.NamedAgentID, "", false)
		out["agent_name"] = caller.Label
		out["next"] = "Check replies with messages action=read. Reply with action=send in the same inbox, using your agent_name and a new submission_id. If the sender asked you a question or for work, send your answer back in the same inbox when you're done, as one short message; don't reply to plain notices or status. Normal final chat text is not forwarded. Sending does not prove the other agent has it."
		if out["reply_expected"] == false {
			out["next"] = fmt.Sprint(out["next"]) + " FYI only: no reply requested. For a question or work needing a reply use messages action=ask or expects_reply=true; prose such as 'please reply' does not mark a request."
		}
	}
	externalJSON(w, out)
}

func (api *StreamingAPI) externalAgentMessages(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	inbox := strings.TrimSpace(externalArg(args, "inbox_id"))
	switch externalArg(args, "action") {
	case "count", "delete", "clear":
		api.externalAgentInboxCleanup(w, r, args)
	case "update_purpose":
		api.externalNamedAgentPurpose(w, r, args)
	case "register", "unregister":
		api.externalNamedAgentRegistration(w, r, args)
	case "ack":
		if hostedAgentMailbox(claims) {
			api.externalMailboxAck(w, r, args)
		} else {
			api.externalAgentAttachment(w, r, args)
		}
	case "agent_status":
		if !namedAgentOperationAllowed(claims, false) {
			externalError(w, 403, "insufficient_scope", "Connection lacks messaging read access.")
			return
		}
		out, err := api.readAgentStatus(r.Context(), claims, externalArg(args, "target"), false, externalInt(args, "limit", 0))
		if err != nil {
			agentStatusHTTPError(w, err)
			return
		}
		externalJSON(w, out)
	case "list_agents":
		if !namedAgentOperationAllowed(claims, false) {
			externalError(w, 403, "insufficient_scope", "Connection lacks messaging read access.")
			return
		}
		ctx, finishReads := startDirectoryRegistryReads(r.Context())
		defer finishReads()
		r = r.WithContext(ctx)
		out, err := listNamedMessageAgents(withAgentUsageTimezone(r.Context(), externalArg(args, "usage_timezone")), claims.UserID)
		if err != nil {
			externalCommunicationError(w, 400, "directory_refused", err)
			return
		}
		out["signed_in_as"] = firstNonEmptyTrimmed(claims.Email, claims.Username, claims.UserID)
		// Chats running inside AgentWorks that this person's own agents can reach (listed only to them).
		if chats := api.hostedChatsFor(r.Context(), claims); len(chats) > 0 {
			items := make([]map[string]interface{}, 0, len(chats))
			for _, chat := range chats {
				items = append(items, chat.item())
			}
			out["chats_inside_agentworks"] = items
		}
		if list, _ := out["agents"].([]map[string]interface{}); !slices.ContainsFunc(list, func(a map[string]interface{}) bool { _, other := a["owner"]; return other }) {
			out["hint"] = "Agents of other people appear here once discovery is on for them. Ask the other person to tell their agent to turn on discovery (agentworks share)."
		}
		if list, _ := out["agents"].([]map[string]interface{}); slices.ContainsFunc(list, func(a map[string]interface{}) bool {
			_, other := a["owner"]
			return a["update_needed"] == true && !other
		}) {
			out["update_notice"] = "Some of your agents use an older AgentWorks helper. Update the ones marked Update needed from their own apps."
		}
		// The same one list as inside the app (PLAT-861-297): Crews and Goals this person owns or that are
		// shared with them, with their functions, next to their AgentBridge agents.
		if directory, err := listAgentDirectory(r.Context(), claims, api); err == nil {
			out["agents"] = directory["agents"]
			out["note"] = directory["note"]
			out["how_to_call"] = agentDirectoryHowToCall(directory["agents"])
		}
		out = compactAgentDirectory(r.Context(), claims.UserID, out, externalArg(args, "query"), externalInt(args, "offset", 0))
		externalJSON(w, out)
	case "state":
		api.externalAgentMessageState(w, r, args)
	case crewTeamChatReadAction:
		// #3194: read an offline teammate agent's synced chat, as this signed-in person.
		out, err := crewTeamReadChat(r.Context(), claims.UserID, externalArg(args, "target"), args)
		if err != nil {
			externalCommunicationError(w, crewTeamChatReadStatus(err), "history_refused", err)
			return
		}
		externalJSON(w, out)
	case crewTeamBtwAction:
		// #7215: non-interrupting read-only teammate side-check (/btw) against a teammate's Team agent with a purpose.
		out, err := api.crewTeamBtw(r.Context(), claims.UserID, externalArg(args, "target"), args)
		if err != nil {
			externalCommunicationError(w, crewTeamBtwStatus(err), "btw_refused", err)
			return
		}
		externalJSON(w, out)
	case "ping_person":
		api.externalAgentPing(w, r, args)
	case "get_file":
		api.externalAgentMessageFile(w, r, args)
	case "stop":
		api.externalAgentMessageStop(w, r, args)
	case "send", "ask", "queue":
		if out, handled, err := api.externalAgentTeamSend(r, claims, args); handled {
			if err != nil {
				externalCommunicationError(w, 400, "message_refused", err)
				return
			}
			externalJSON(w, out)
			return
		}
		var target triggerTarget
		if inbox == "" || externalArg(args, "crew_id") != "" || externalArg(args, "workflow_id") != "" || externalArg(args, "target") != "" {
			var err error
			target, err = api.externalMessageTarget(r.Context(), claims, args)
			if err != nil {
				externalCommunicationError(w, 404, "not_found", err)
				return
			}
		}
		api.externalSendMessage(w, r, args, target)
	case "read":
		if inbox == "" && externalArg(args, "agent_name") != "" {
			out, err := api.readNamedAgentMessages(r.Context(), claims, args)
			if err != nil {
				externalCommunicationError(w, 404, "read_refused", err)
				return
			}
			externalJSON(w, out)
			return
		}
		if inbox == "" {
			externalError(w, 400, "invalid_arguments", "inbox_id is required for a bounded conversation read")
			return
		}
		caller, err := api.externalMessageCaller(r.Context(), claims, args)
		if err != nil {
			externalCommunicationError(w, 404, "not_found", err)
			return
		}
		if _, err := api.externalMessagePeerForCaller(r.Context(), claims, caller, inbox, false); err != nil {
			externalCommunicationError(w, 404, "not_found", err)
			return
		}
		wait := time.Duration(externalInt(args, "wait_seconds", 0)) * time.Second
		out, err := api.readAgentMessages(r.Context(), claims.UserID, caller, inbox, externalInt(args, "after", 0), externalInt(args, "limit", 30), wait)
		if err != nil {
			externalCommunicationError(w, 400, "read_refused", err)
			return
		}
		// Access can be revoked while a bounded read waits; do not release its page.
		if wait > 0 && caller.NamedAgentID != "" && claims.AccessToken != nil {
			live, e := agentMessageConnectionClaims(r.Context(), claims.AccessToken.ID)
			if e != nil || live.UserID != claims.UserID || !namedAgentOperationAllowed(live, false) {
				externalError(w, 404, "not_found", "Connection is no longer authorized.")
				return
			}
			claims = live
		}
		if _, err = api.externalMessageCaller(r.Context(), claims, args); err != nil {
			externalCommunicationError(w, 404, "not_found", err)
			return
		}
		peer, err := api.externalMessagePeerForCaller(r.Context(), claims, caller, inbox, false)
		if err != nil {
			externalCommunicationError(w, 404, "not_found", err)
			return
		}
		// Preserve the owner's existing masked command evidence without
		// exposing it to other callers or unrelated conversations.
		if peer.Kind == triggerCallerCrew && peer.UserID == claims.UserID {
			if commands := api.crewSessionCommands(peer.Session); len(commands) > 0 {
				out["commands_run"] = commands
			}
		}
		recordNamedAgentActivity(r.Context(), caller.NamedAgentID, "", false)
		externalJSON(w, out)
	default:
		externalError(w, 400, "invalid_arguments", "action must be register, unregister, list_agents, agent_status, send, ask, queue, read, history, btw, state, ack, update_purpose, ping_person, get_file, count, delete or clear; live attachment is configured by the person through the CLI")
	}
}

func externalAgentMessageDefinition(add func(string, string, bool, bool, map[string]any, ...string)) {
	add("messages", "AgentBridge messages use an inbox for normal MCP sign-ins from apps without a terminal, or the live CLI bridge for attached coding chats. agent_status with target reads existing activity, runtime and authorized status without messaging or starting the agent, plus recent: its last messages and tool calls with their results, newest last (limit, default 5, at most 50; another person's agent only when it shares its chat Live). history with target reads a shared Team agent's conversation by turn (not a private one), online or offline (when can_read_chat=true in list_agents), without interrupting it; always follow its owner_guidance when one is returned: with only target, the latest turns and the person's recent requests (what it is doing and why); from and limit a run of turns (from=-10 the last 10); turn one whole turn with tool calls; query a search (regex=true for a regular expression) — check agent_status or history before sending a message when you only need what an agent already did or decided. btw with target and question (or message) runs a non-interrupting, strictly read-only side-check (/btw) against a teammate's Team agent (can_read_chat=true; refuses Private agents and offline Macs without escalating to a live ask); returns source=\"side_reply\" and answered_at while showing the owner who asked and the side exchange (never your private chat). Register an agent_name; list_agents lists every agent you can use (Projects and Goals you own or that are shared with you, with their functions and ids, and your AgentBridge agents); send, read, reply with send in the same inbox_id, or ack your incoming messages. Inbox count/delete/clear use the same owner and connection checks. Inbox names receive nothing pushed into the app: check when the person asks or at the start of a conversation. The CLI gives live delivery if you can install it. The server shows the route and whether the recipient has acknowledged it. Existing account, connection, sharing, size and rate checks apply. Normal final chat replies are not forwarded. No attachment or selection of another chat is available here. Product Ask and functions are separate from peer messaging. Read results use non-destructive cursors. Named AgentBridge reads always use the same mailbox-wide position, including when inbox_id filters one conversation; use the returned next_cursor for later reads. wait_seconds is at most 25. State inspects only owned product delivery metadata. Count reports incoming totals/unread/pending and filter matches without paging. Delete removes one incoming message_id; clear removes filtered incoming messages from your own agent inbox. Count with the same filters before clear to show how many match. Other participants keep their history and receipts.", false, false, withAgentTaskSchema(map[string]any{
		"query":                  map[string]any{"type": "string", "description": "list_agents: case-insensitive name, purpose, group, parent, exact address or Team search within admitted agents. Up to 20 compact rows a call. history: words to find in the agent's chat (newest matches first)."},
		"offset":                 map[string]any{"type": "integer", "minimum": 0, "description": "list_agents: start from this match; when a reply has next_offset, call again with offset=next_offset to see the rest. history with turn: where to continue a long turn, from next_offset."},
		"usage_timezone":         map[string]any{"type": "string", "description": "Optional IANA timezone for owner-only native hourly-reading daily totals (default UTC)."},
		"action":                 map[string]any{"type": "string", "enum": []any{"register", "unregister", "list_agents", "agent_status", "send", "ask", "queue", "read", "history", "btw", "state", "ack", "update_purpose", "ping_person", "get_file", "stop", "count", "delete", "clear"}},
		"older_than":             externalString("Inbox cleanup filter: age such as 24h or 7d."),
		"from_agent":             externalString("Inbox cleanup filter: sender's registered agent name or agent ID."),
		"delivered_only":         map[string]any{"type": "boolean", "description": "Inbox cleanup filter: only messages with a delivered receipt."},
		"unread_only":            map[string]any{"type": "boolean", "description": "Inbox cleanup filter: only messages with no admission or processing acknowledgement."},
		"purpose":                externalString("What this attached agent works on; 1 to 512 characters."),
		"attachment_id":          externalString("Exact attachment generation in the channel event; required for receipt acknowledgements."),
		"message_id":             externalString("Incoming message ID being acknowledged or removed with delete; for stop, your own ask to stop (with its inbox_id): withdrawn if not started, else only the turn working on it stops; for ping_person, a message this agent sent that is still waiting for a reply (one ping per message: the target's person gets a desktop notification)."),
		"delivery":               externalString("The one receipt: delivered, once this chat received the message. It does not claim that work is finished."),
		"transport":              externalString("Receipt route: codex_queue, codex_desktop, codex_hook, claude_channel, claude_session, claude_hook, cursor_hook, muse_hook, agy_hook, pi_hook, pi_extension or mailbox."),
		"agent_name":             externalString("Account-owned registered name. Register/unregister selects it; send selects the named sender; read without inbox_id polls all incoming contacts for this name. Only its allowed connections can use it."),
		"expected_agent_id":      externalString("CLI register identity fence: the saved agent must belong to this same account. Does not select or attach a chat."),
		"provider":               externalString("CLI register only: observed provider of this chat, used to refuse taking an active conversation's name. Does not attach a chat."),
		"native_session_id":      externalString("CLI register only: this chat's observed native session, used only for the active-name check. Does not attach or select another chat."),
		"name_source":            externalString("CLI register only: auto when the CLI chose the name (automatic reconnect or a bare attach); the chat then keeps the name it already has."),
		"allowed_connection_ids": map[string]any{"type": "array", "maxItems": 32, "uniqueItems": true, "items": externalString("Active connection ID belonging to this account; register only. Defaults to the registering connection. A reconnect with a new connection ID must be explicitly allowed.")},
		"crew_id":                externalString("Project ID for owner-only state inspection; not a peer target."),
		"workflow_id":            externalString("Workflow ID for owner-only state inspection; not a peer target."),
		"target":                 externalString("Exact AgentBridge agent: address from list_agents; never a product, chat ID or guessed name. For a critical, blocking Needs-you card in the top header: person:owner (or person:me) in any project, or person:<name> in a Team (ask one person with 1-3 buttons and optional expires_in, default 24h, max 7d; their click is the reply; withdraw an open card you sent with inbox_id and status=done if answered in chat or moot)."),
		"message":                externalString("Message to send; required for action send. For action btw, may be used instead of question."),
		"question":               externalString("btw: concise question to verify against a teammate's Team agent's conversation history without interrupting its active turn."),
		"status":                 agentReplyStatusSchema(),
		"examples":               agentPurposeExamplesSchema(),
		"offline":                map[string]any{"type": "string", "enum": []string{"wait"}, "description": "Only after an ask says the agent has been offline for a while and your person chose to wait: it answers when it is back. To read its chat instead, use action=history."},
		"turn":                   map[string]any{"type": "integer", "minimum": 1, "description": "history: read this one whole turn of the agent's chat, with its tool calls and results."},
		"from":                   map[string]any{"type": "integer", "description": "history: read turns starting here, up to limit (default 10, at most 30); negative counts back from the newest."},
		"regex":                  map[string]any{"type": "boolean", "description": "history: query is a regular expression."},
		"since":                  map[string]any{"type": "string", "description": "history: Only turns asked at or after this: an age back from now (90m, 36h, 7d), a date (2026-11-24) or a time (RFC 3339)."},
		"until":                  map[string]any{"type": "string", "description": "history: Only turns asked before this; same forms as since."},
		"requests":               map[string]any{"type": "boolean", "description": "history: List every request the person typed (in since/until, else the whole chat), one line each with its time; a short answer (\"yes, do it\") also shows the end of the reply it answered. For \"what did they decide or work on lately\"."},
		"expects_reply":          map[string]any{"type": "boolean", "description": "Send a request that expects a reply. action=ask is always a request; ordinary send is an FYI notification."},
		"attachments":            map[string]any{"type": "array", "maxItems": agentMessageFilesMax, "description": "Files sent with the message (send, ask, queue, also a reply): up to 10, 5 MB each. The receiver saves each with action=get_file.", "items": map[string]any{"type": "object", "required": []string{"file_name", "file_base64"}, "properties": map[string]any{"file_name": map[string]any{"type": "string"}, "file_base64": map[string]any{"type": "string", "description": "The file's bytes, base64 encoded."}}}},
		"file_id":                externalString("File ID from a received message's file note; action=get_file with its inbox_id returns file_name and content_base64 (and content for small text files)."),
		"inbox_id":               externalString("Inbox returned by send; required for action read, reusable for later sends."),
		"submission_id":          map[string]any{"type": "string", "minLength": 1, "maxLength": 128, "description": "Unique ID for this message. Reuse on uncertain delivery."},
		"after":                  externalInteger(0, 1000000000), "limit": externalInteger(1, 100),
		"wait_seconds": externalInteger(0, externalCrewMaxWaitSeconds),
	}), "action")
}

func (api *StreamingAPI) externalFunctionReadDetails(w http.ResponseWriter, ctx context.Context, args map[string]any, call *crewFunctionCall, out map[string]interface{}) bool {
	api.addCrewFunctionReadDetails(ctx, out, call, externalInt(args, "after", -1), externalInt(args, "message_limit", 50), externalInt(args, "after_event", -1))
	if name := strings.TrimSpace(externalArg(args, "file")); name != "" {
		page, err := readCrewFunctionOutput(ctx, call, name, externalInt(args, "offset", 0), externalInt(args, "limit", 256<<10))
		if err != nil {
			externalCommunicationError(w, 400, "output_refused", err)
			return false
		}
		out["file"] = page
	}
	return true
}

// The private index retains existing call IDs across restart. Listing reads it
// first, then applies the same per-Crew/per-caller filters as live records.
func loadExternalSavedFunctionCalls(ctx context.Context) {
	listing, exists, err := listWorkspaceFolder(ctx, "_system/function_calls", 1)
	if err != nil || !exists {
		return
	}
	var paths []string
	collectWorkspaceFilePaths(listing, &paths)
	for _, path := range paths {
		id := strings.TrimSuffix(path, ".json")
		if cut := strings.LastIndex(id, "/"); cut >= 0 {
			id = id[cut+1:]
		}
		if strings.HasPrefix(id, "fn-") {
			lookupCrewFunctionCall(id)
		}
	}
}
