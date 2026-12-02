package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const appAgentDeliveryRoute = "app_chat"

// An app uses its existing website login, not a Crew pair or a CLI child grant.
// Only the non-secret session identifier is kept with the attachment.
func appAgentLoginID(claims *UserClaims) (string, error) {
	if !websiteDeviceClaims(claims) || !namedAgentOperationAllowed(claims, true) ||
		claims.ID == "" || claims.ExpiresAt == nil || !claims.ExpiresAt.After(time.Now()) || sessionRevoked(claims.ID) {
		return "", errAgentLoginUnavailable
	}
	return "website:" + claims.ID, nil
}

// The app and CLI share names, inboxes, receipts and the live notification
// stream. This endpoint registers only a message recipient: it grants no remote
// chat control, file access, Crew pairing or Team membership (PLAT-746-890).
func (api *StreamingAPI) handleAppAgentRegistration(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if _, err := appAgentLoginID(claims); err != nil {
		externalError(w, 403, "registration_refused", "Use your signed-in app account.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var args map[string]any
	if json.NewDecoder(r.Body).Decode(&args) != nil {
		externalError(w, 400, "invalid_arguments", "Agent registration is invalid.")
		return
	}
	switch externalArg(args, "action") {
	case "registrations", "remove":
		// Reconciliation of this device's registrations uses the same store,
		// not a second directory. No chat history or filesystem path is sent.
		device := externalArg(args, "device_id")
		if device == "" {
			externalError(w, 400, "invalid_arguments", "Give this app's device identity.")
			return
		}
		agentMessageMu.Lock()
		defer agentMessageMu.Unlock()
		store, err := readAgentMessageStore(r.Context())
		if err != nil {
			externalCommunicationError(w, 503, "registration_unavailable", err)
			return
		}
		rows := []map[string]string{}
		remove := externalArg(args, "action") == "remove"
		found := false
		for i, a := range store.Agents {
			if a.UserID != claims.UserID || a.Attachment == nil || a.Attachment.DeliveryRoute != appAgentDeliveryRoute || a.Attachment.DeviceID != device {
				continue
			}
			if remove {
				if a.ID != externalArg(args, "agent_id") || a.Attachment.SessionID != externalArg(args, "conversation_id") {
					continue
				}
				store.Agents = slices.Delete(store.Agents, i, i+1)
				store.revokeServerShares(a.ID, claims.UserID, time.Now().UTC())
				found = true
				break
			}
			rows = append(rows, map[string]string{"agent_id": a.ID, "agent_name": a.Name, "conversation_id": a.Attachment.SessionID})
		}
		if remove {
			if !found {
				externalError(w, 404, "registration_unavailable", "The exact app chat is no longer registered.")
				return
			}
			if err := saveAgentMessageStore(r.Context(), store); err != nil {
				externalCommunicationError(w, 503, "registration_unavailable", err)
				return
			}
		}
		externalJSON(w, map[string]any{"agents": rows, "removed": found})
	case "register":
		a, err := registerAppMessageAgent(r.Context(), claims, args)
		if err != nil {
			externalCommunicationError(w, 409, "registration_refused", err)
			return
		}
		externalJSON(w, map[string]any{"agent_id": a.ID, "agent_name": a.Name, "attachment_id": a.Attachment.ID, "delivery_route": appAgentDeliveryRoute})
	case crewTeamChatReadAction:
		// #3194: this app chat's person reads an offline teammate agent's chat. Someone else's request running in the
		// chat (a shared or public turn) may not.
		if _, _, err := currentAgentAttachment(r.Context(), claims, externalArg(args, "agent_name"), externalArg(args, "attachment_id")); err != nil {
			externalError(w, 403, "attachment_refused", "This app chat is no longer connected.")
			return
		}
		if nonOwner, _ := args["non_owner_turn"].(bool); nonOwner || args["public_only"] == true {
			externalCommunicationError(w, 403, "history_refused", admissionRefused("Another person's request can't read your teammates' chats. Ask in your own chat."))
			return
		}
		out, err := crewTeamReadChat(r.Context(), claims.UserID, externalArg(args, "target"), args)
		if err != nil {
			externalCommunicationError(w, crewTeamChatReadStatus(err), "history_refused", err)
			return
		}
		externalJSON(w, out)
	case "send", "ask", "queue", "read":
		if _, _, err := currentAgentAttachment(r.Context(), claims, externalArg(args, "agent_name"), externalArg(args, "attachment_id")); err != nil {
			externalError(w, 403, "attachment_refused", "This app chat is no longer connected.")
			return
		}
		// #2853: a request to a person in the chat's Team, or a send into such a thread,
		// goes through the request path. Its admission is the chat's own In-team row there
		// (appAgentTeamRow); someone else's request running in the chat may not ask its
		// person's teammates.
		if action := externalArg(args, "action"); action != "read" {
			nonOwner, _ := args["non_owner_turn"].(bool)
			if _, team := agentTeamTarget(externalArg(args, "target")); team && nonOwner && externalArg(args, "inbox_id") == "" {
				externalCommunicationError(w, 403, "message_refused", admissionRefused("Another person's request can't ask your teammates. Ask in your own chat."))
				return
			}
			if out, handled, err := api.externalAgentTeamSend(r, claims, args); handled {
				if err != nil {
					log.Printf("[AGENT_APP] team send refused caller=%s agent=%s", claims.UserID, externalArg(args, "agent_name"))
					externalCommunicationError(w, 400, "message_refused", err)
					return
				}
				externalJSON(w, out)
				return
			}
		}
		// Otherwise this route is message-only: never reinterpret a target as a Crew,
		// workflow, file or remote-control operation.
		target, inbox := externalArg(args, "target"), externalArg(args, "inbox_id")
		if target != "" && !strings.HasPrefix(target, "agent:") || inbox != "" && !strings.HasPrefix(inbox, "inbox-") || externalArg(args, "crew_id") != "" || externalArg(args, "workflow_id") != "" || externalArg(args, "chat_id") != "" {
			externalError(w, 400, "invalid_arguments", "Use a named agent or its reply inbox.")
			return
		}
		if target != "" {
			resolved, err := api.externalMessageTargetForOperation(r.Context(), claims, args, externalArg(args, "action") != "read")
			publicOnly, _ := args["public_only"].(bool)
			if err != nil || !appAgentPeerAllowed(r.Context(), claims.UserID, targetMessageEndpoint(claims.UserID, resolved)) || (publicOnly && !appAgentPublished(r.Context(), resolved.NamedAgentID)) {
				reason := "not_allowed"
				if err != nil {
					reason = "unresolved"
				} else if publicOnly {
					reason = "visitor_turn"
				}
				log.Printf("[AGENT_APP] send refused caller=%s team_agent=%s named_agent=%s reason=%s", claims.UserID, resolved.TeamAgentID, resolved.NamedAgentID, reason)
				externalError(w, 404, "not_found", "Named agent unavailable or access denied.")
				return
			}
		}
		if inbox != "" {
			caller, err := api.externalMessageCaller(r.Context(), claims, args)
			if err != nil {
				externalError(w, 403, "inbox_refused", "This app chat cannot use that inbox.")
				return
			}
			peer, err := api.externalMessagePeerForCaller(r.Context(), claims, caller, inbox, externalArg(args, "action") != "read")
			if err != nil || !appAgentPeerAllowed(r.Context(), claims.UserID, peer) {
				externalError(w, 403, "inbox_refused", "Use this named agent's reply inbox.")
				return
			}
		}
		if nonOwner, _ := args["non_owner_turn"].(bool); nonOwner {
			r = r.WithContext(context.WithValue(r.Context(), appNonOwnerMessageKey{}, true))
		}
		if id := externalArg(args, "automatic_for"); id != "" {
			r = r.WithContext(context.WithValue(r.Context(), agentTaskAutoKey{}, id))
		}
		api.externalAgentMessages(w, r, args)
	case "task_stalled":
		api.recordAppTaskStalled(w, r, args)
	case "inbox":
		api.readAttachedAgentInbox(w, r, args)
	case "validate":
		api.validateAgentInboxMessages(w, r, args)
	case "ack":
		// The existing receipt path verifies the exact attachment and rechecks both
		// participants before marking the message delivered.
		args["transport"] = appAgentDeliveryRoute
		api.externalAgentAttachment(w, r, args)
	default:
		externalError(w, 400, "invalid_arguments", "Choose register, send, read, inbox, validate or ack.")
	}
}

func registerAppMessageAgent(ctx context.Context, claims *UserClaims, args map[string]any) (namedMessageAgent, error) {
	empty := namedMessageAgent{}
	connection, err := appAgentLoginID(claims)
	if err != nil {
		return empty, err
	}
	name, err := normalizeMessageAgentName(externalArg(args, "agent_name"))
	if err != nil {
		return empty, err
	}
	device, session := externalArg(args, "device_id"), externalArg(args, "conversation_id")
	purpose := strings.TrimSpace(externalArg(args, "purpose"))
	examples, examplesPresent, err := agentPurposeExamples(args)
	if err != nil {
		return empty, err
	}
	validID := func(s string) bool { return s != "" && len(s) <= 128 && !strings.ContainsAny(s, "/\\\r\n\x00") }
	if !validID(device) || !validID(session) || utf8.RuneCountInString(purpose) > 512 || strings.ContainsAny(purpose, "\r\n") {
		return empty, fmt.Errorf("register an exact device and conversation with a single-line purpose of at most 512 characters")
	}
	// Only the signed-in app registration accepts this backend-generated
	// projection. Agent/MCP registration arguments do not accept these fields.
	info, err := decodeAppAgentRuntimeInfo(args["runtime_info"])
	if err != nil {
		return empty, err
	}
	open, _ := args["chat_open"].(bool)
	if info == nil && open {
		info = &agentRuntimeInfo{}
	}
	if info != nil {
		info.ChatOpen = open
	}

	agentMessageMu.Lock()
	defer agentMessageMu.Unlock()
	store, err := readAgentMessageStore(ctx)
	if err != nil {
		return empty, err
	}
	index := -1
	for i, a := range store.Agents {
		if a.UserID == claims.UserID && a.Name == name {
			index = i
			break
		}
	}
	if index < 0 {
		store.Agents = append(store.Agents, namedMessageAgent{ID: "agent-" + uuid.NewString(), UserID: claims.UserID, Name: name, CreatedAt: time.Now().UTC()})
		index = len(store.Agents) - 1
	} else {
		old := store.Agents[index].Attachment
		// Reconnecting the same app chat may renew a login, but must never claim a
		// CLI name or a name currently belonging to another app chat/device.
		if old == nil || old.DeliveryRoute != appAgentDeliveryRoute || old.DeviceID != device || old.SessionID != session {
			return empty, fmt.Errorf("this agent name already belongs to another chat; choose a different name")
		}
	}
	a := &store.Agents[index]
	// The authenticated account is the security boundary. A fresh sign-in of
	// that same person may supersede their exact chat; device IDs are routing
	// identity, not an independent device-possession credential.
	oldAttachment := ""
	if a.Attachment != nil && a.Attachment.ConnectionID != connection {
		oldAttachment = a.Attachment.ID
	}
	changed := examplesPresent && !slices.Equal(a.Examples, examples) || a.Attachment == nil || a.Attachment.ConnectionID != connection || a.Label != cleanAgentLabel(externalArg(args, "label")) || a.Purpose != cleanAgentPurpose(purpose) || (a.Attachment != nil && !reflect.DeepEqual(a.Attachment.RuntimeInfo, info))
	if a.Attachment == nil || a.Attachment.ConnectionID != connection {
		a.Attachment = &namedAgentAttachment{ID: "attach-" + uuid.NewString(), DeliveryContract: 2, DeliveryRoute: appAgentDeliveryRoute, Provider: "agentworks", DeviceID: device, SessionID: session, ConnectionID: connection}
	}
	a.Attachment.RuntimeInfo = info
	a.Label, a.Purpose = cleanAgentLabel(externalArg(args, "label")), cleanAgentPurpose(purpose)
	if examplesPresent {
		a.Examples = examples
	}
	a.EverAttached = true
	if !changed {
		return *a, nil
	}
	if err := saveAgentMessageStore(ctx, store); err != nil {
		return empty, err
	}
	// Activity and last-active time change on most registrations, so the line is written when what it shows changes
	// (PLAT-746-2041: ~8 lines/min on a busy server).
	activity, chatOpen := "", false
	if info != nil {
		activity, chatOpen = info.Activity, info.ChatOpen
	}
	logOnChange("agent_info|"+a.ID, "[AGENT_INFO] agent=%s action=stored source=app_backend present=%t activity=%s chat_open=%t", a.ID, info != nil, firstNonEmptyTrimmed(activity, "-"), chatOpen)
	if oldAttachment != "" {
		log.Printf("[AGENT_REG] superseded agent=%s old_attachment=%s new_attachment=%s", a.ID, oldAttachment, a.Attachment.ID)
	}
	return *a, nil
}

// Own named agents need no publication. Other accounts use the existing public
// AgentBridge grant or a current Team row (PLAT-746-1034), never a private Crew
// or old person-specific share.
func appAgentPeerAllowed(ctx context.Context, user string, peer agentMessageEndpoint) bool {
	if peer.Kind == agentTeamPersonKind {
		return teamPersonPeerAllowed(user, peer)
	}
	// A Team row is its own grant: the same current In-team admission as every other bridge path, never a
	// published share (a teammate's app chat agent has no named agent at all).
	if peer.TeamAgentID != "" {
		return crewTeamAdmitEndpoint(ctx, user, peer) == nil
	}
	if peer.NamedAgentID == "" {
		return false
	}
	if peer.UserID == user {
		return true
	}
	store, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		return false
	}
	if crewSeatShare(peer.ShareID) {
		_, err := store.authorizeShare(peer.ShareID, peer.ShareVersion, time.Now().UTC())
		return err == nil
	}
	for _, share := range store.Shares {
		if share.ID == peer.ShareID && share.serverScope() {
			_, err := store.authorizeShare(share.ID, peer.ShareVersion, time.Now().UTC())
			return err == nil
		}
	}
	return false
}

func appAgentPublished(ctx context.Context, agentID string) bool {
	store, err := readAgentMessageSnapshot(ctx)
	if err != nil || agentID == "" {
		return false
	}
	for _, index := range store.serverSharesOf(agentID, time.Now().UTC()) {
		share := store.Shares[index]
		if _, err := store.authorizeShare(share.ID, share.RevocationVersion, time.Now().UTC()); err == nil {
			return true
		}
	}
	return false
}

type appNonOwnerMessageKey struct{}
