package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

const appAgentDeliveryRoute = "app_chat"

var appDeviceGrantMu sync.Mutex

func appDeviceGrantsPath() (string, error) {
	root, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "app-device-grants.json"), nil
}

func readAppDeviceGrantsLocked() map[string]string {
	path, err := appDeviceGrantsPath()
	if err != nil {
		return map[string]string{}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return map[string]string{}
	}
	var grants map[string]string
	if json.Unmarshal(raw, &grants) != nil || grants == nil {
		return map[string]string{}
	}
	return grants
}

func writeAppDeviceGrantsLocked(grants map[string]string) error {
	path, err := appDeviceGrantsPath()
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(grants)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, encoded, 0o600)
}

// enforceAppAgentDeviceGrant binds 1 authenticated login grant (`website:<sessionID>`) to 1 device_id
// server-side so a token cannot spoof another device's identity (#7439).
func enforceAppAgentDeviceGrant(loginID, deviceID string, bind bool) (string, error) {
	loginID = strings.TrimSpace(loginID)
	deviceID = strings.TrimSpace(deviceID)
	if loginID == "" || deviceID == "" {
		return "", errors.New("Give this app's device identity.")
	}
	appDeviceGrantMu.Lock()
	defer appDeviceGrantMu.Unlock()
	grants := readAppDeviceGrantsLocked()
	if bound := strings.TrimSpace(grants[loginID]); bound != "" {
		if bound != deviceID {
			return bound, fmt.Errorf("this sign-in is already bound to another device")
		}
		return bound, nil
	}
	if bind {
		grants[loginID] = deviceID
		if err := writeAppDeviceGrantsLocked(grants); err != nil {
			return "", err
		}
	}
	return deviceID, nil
}

func appAgentConnectionRevoked(connectionID string) bool {
	if sessionID, ok := strings.CutPrefix(strings.TrimSpace(connectionID), "website:"); ok && sessionID != "" {
		return sessionRevoked(sessionID)
	}
	return false
}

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
	loginID, err := appAgentLoginID(claims)
	if err != nil {
		reason := "login_unavailable"
		if claims != nil && claims.ID != "" && sessionRevoked(claims.ID) {
			reason = "device_revoked"
		}
		log.Printf("[APP_AGENT_REG] event=refused reason=%s", reason)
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
	case "registrations":
		// Read-only reconciliation uses the shared immutable snapshot without
		// cloning Conversations or Messages (#7050).
		device := externalArg(args, "device_id")
		if device == "" {
			externalError(w, 400, "invalid_arguments", "Give this app's device identity.")
			return
		}
		if bound, grantErr := enforceAppAgentDeviceGrant(loginID, device, false); grantErr != nil {
			log.Printf("[APP_AGENT_REG] event=refused action=registrations login=%s bound_device=%s requested_device=%s reason=device_id_mismatch", loginID, bound, device)
			externalError(w, 403, "registration_refused", grantErr.Error())
			return
		}
		store, err := readAgentMessageSnapshot(r.Context())
		if err != nil {
			externalCommunicationError(w, 503, "registration_unavailable", err)
			return
		}
		rows := []map[string]string{}
		for _, a := range store.Agents {
			if a.UserID != claims.UserID || a.Attachment == nil || a.Attachment.DeliveryRoute != appAgentDeliveryRoute || a.Attachment.DeviceID != device {
				continue
			}
			rows = append(rows, map[string]string{"agent_id": a.ID, "agent_name": a.Name, "conversation_id": a.Attachment.SessionID})
		}
		externalJSON(w, map[string]any{"agents": rows, "removed": false})
	case "remove":
		// Reconciliation of this device's registrations uses the same store,
		// not a second directory. No chat history or filesystem path is sent.
		device := externalArg(args, "device_id")
		if device == "" {
			externalError(w, 400, "invalid_arguments", "Give this app's device identity.")
			return
		}
		if bound, grantErr := enforceAppAgentDeviceGrant(loginID, device, false); grantErr != nil {
			log.Printf("[APP_AGENT_REG] event=refused action=remove login=%s bound_device=%s requested_device=%s reason=device_id_mismatch", loginID, bound, device)
			externalError(w, 403, "registration_refused", grantErr.Error())
			return
		}
		agentMessageMu.Lock()
		defer agentMessageMu.Unlock()
		store, err := readAgentMessageStore(r.Context())
		if err != nil {
			externalCommunicationError(w, 503, "registration_unavailable", err)
			return
		}
		found := false
		for i, a := range store.Agents {
			if a.UserID != claims.UserID || a.Attachment == nil || a.Attachment.DeliveryRoute != appAgentDeliveryRoute || a.Attachment.DeviceID != device {
				continue
			}
			if a.ID != externalArg(args, "agent_id") || a.Attachment.SessionID != externalArg(args, "conversation_id") {
				continue
			}
			store.Agents = slices.Delete(store.Agents, i, i+1)
			store.revokeServerShares(a.ID, claims.UserID, time.Now().UTC())
			found = true
			break
		}
		if !found {
			externalError(w, 404, "registration_unavailable", "The exact app chat is no longer registered.")
			return
		}
		if err := saveAgentMessageStore(r.Context(), store); err != nil {
			externalCommunicationError(w, 503, "registration_unavailable", err)
			return
		}
		bumpUnifiedDirectoryVersion(claims.UserID, "app_agent_removed")
		externalJSON(w, map[string]any{"agents": []map[string]string{}, "removed": true})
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
	case crewTeamBtwAction:
		// #7215: non-interrupting read-only teammate side-check (/btw). Same owner-turn fence as history.
		if _, _, err := currentAgentAttachment(r.Context(), claims, externalArg(args, "agent_name"), externalArg(args, "attachment_id")); err != nil {
			externalError(w, 403, "attachment_refused", "This app chat is no longer connected.")
			return
		}
		if nonOwner, _ := args["non_owner_turn"].(bool); nonOwner || args["public_only"] == true {
			externalCommunicationError(w, 403, "btw_refused", admissionRefused("Another person's request can't run side-checks on your teammates' chats. Ask in your own chat."))
			return
		}
		out, err := api.crewTeamBtw(r.Context(), claims.UserID, externalArg(args, "target"), args)
		if err != nil {
			externalCommunicationError(w, crewTeamBtwStatus(err), "btw_refused", err)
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
					log.Printf("[AGENT_APP] team send refused caller=%s agent=%s reason=%s", claims.UserID, externalArg(args, "agent_name"), agentAppTeamSendRefusalReason(args, err))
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
	if bound, grantErr := enforceAppAgentDeviceGrant(connection, device, true); grantErr != nil {
		log.Printf("[APP_AGENT_REG] event=refused action=register login=%s bound_device=%s requested_device=%s reason=device_id_mismatch", connection, bound, device)
		return empty, grantErr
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
	// Compare against the immutable snapshot first so no-op re-registrations
	// never clone Conversations/Messages or write to SQLite (#7050).
	snap, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		return empty, err
	}
	index := -1
	for i, a := range snap.Agents {
		if a.UserID == claims.UserID && a.Name == name {
			index = i
			break
		}
	}
	cleanLabel := cleanAgentLabel(externalArg(args, "label"))
	cleanPurpose := cleanAgentPurpose(purpose)
	cleanDeviceName := cleanAgentLabel(externalArg(args, "device_name"))
	var updated namedMessageAgent
	oldAttachment := ""
	if index < 0 {
		updated = namedMessageAgent{ID: "agent-" + uuid.NewString(), UserID: claims.UserID, Name: name, CreatedAt: time.Now().UTC()}
	} else {
		existing := snap.Agents[index]
		old := existing.Attachment
		// Reconnecting the same app chat may renew a login, but must never claim a
		// CLI name or a name currently belonging to another app chat/device.
		if old == nil || old.DeliveryRoute != appAgentDeliveryRoute || old.DeviceID != device || old.SessionID != session {
			return empty, fmt.Errorf("this agent name already belongs to another chat; choose a different name")
		}
		if old.ConnectionID != connection {
			oldAttachment = old.ID
		}
		changed := !existing.EverAttached ||
			(examplesPresent && !slices.Equal(existing.Examples, examples)) ||
			old.ConnectionID != connection ||
			(cleanDeviceName != "" && old.DeviceName != cleanDeviceName) ||
			existing.Label != cleanLabel ||
			existing.Purpose != cleanPurpose ||
			!reflect.DeepEqual(old.RuntimeInfo, info)
		if !changed {
			logAtMostEvery("app_reg_noop|"+existing.ID, logOnChangeRepeat, "[AGENT_REG] event=app_register agent=%s changed=false", existing.ID)
			return cloneNamedAgent(existing), nil
		}
		updated = cloneNamedAgent(existing)
	}
	// The authenticated account is the security boundary. A fresh sign-in of
	// that same person may supersede their exact chat; device IDs are routing
	// identity, not an independent device-possession credential.
	if updated.Attachment == nil || updated.Attachment.ConnectionID != connection {
		updated.Attachment = &namedAgentAttachment{ID: "attach-" + uuid.NewString(), DeliveryContract: 2, DeliveryRoute: appAgentDeliveryRoute, Provider: "agentworks", DeviceID: device, DeviceName: cleanDeviceName, SessionID: session, ConnectionID: connection}
	} else if cleanDeviceName != "" {
		updated.Attachment.DeviceName = cleanDeviceName
	}
	updated.Attachment.RuntimeInfo = info
	updated.Label, updated.Purpose = cleanLabel, cleanPurpose
	if examplesPresent {
		updated.Examples = examples
	}
	updated.EverAttached = true
	if err := saveAgentRegistration(ctx, updated); err != nil {
		return empty, err
	}
	bumpUnifiedDirectoryVersion(claims.UserID, "app_agent_registered")
	// Activity and last-active time change on most registrations, so the line is written when what it shows changes
	// (PLAT-746-2041: ~8 lines/min on a busy server).
	activity, chatOpen := "", false
	if info != nil {
		activity, chatOpen = info.Activity, info.ChatOpen
	}
	logOnChange("agent_info|"+updated.ID, "[AGENT_INFO] agent=%s action=stored source=app_backend present=%t activity=%s chat_open=%t", updated.ID, info != nil, firstNonEmptyTrimmed(activity, "-"), chatOpen)
	if oldAttachment != "" {
		log.Printf("[AGENT_REG] superseded agent=%s old_attachment=%s new_attachment=%s", updated.ID, oldAttachment, updated.Attachment.ID)
	}
	return updated, nil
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

// agentAppTeamSendRefusalReason maps an externalAgentTeamSend failure to a safe,
// bounded static reason code for server logs without exposing raw error text.
func agentAppTeamSendRefusalReason(args map[string]any, err error) string {
	if strings.TrimSpace(externalArg(args, "inbox_id")) != "" {
		if strings.EqualFold(strings.TrimSpace(externalArg(args, "status")), "done") {
			return "withdraw_refused"
		}
		return "thread_reply_refused"
	}
	if restricted, _ := args["public_only"].(bool); restricted {
		return "visitor_turn"
	}
	if err == nil {
		return "request_refused"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline"
	}
	msg := err.Error()
	var refusal agentAdmissionRefusal
	if errors.As(err, &refusal) {
		switch {
		case strings.Contains(msg, "isn't shared with the Team"):
			return "private_agent"
		case strings.Contains(msg, "isn't in a Team"):
			return "not_in_team"
		case strings.Contains(msg, "Another person's request"):
			return "non_owner_turn"
		case strings.Contains(msg, "Ask them in this chat instead"):
			return "ask_in_chat"
		default:
			return "admission_refused"
		}
	}
	switch {
	case strings.Contains(msg, "registered AgentBridge identity"):
		return "missing_agent_identity"
	case strings.Contains(msg, "Say which person you need"):
		return "missing_target"
	case strings.Contains(msg, "is in this Team"):
		return "target_not_found"
	case strings.Contains(msg, "More than one person matches"):
		return "ambiguous_target"
	case strings.Contains(msg, "capacity reached"):
		return "capacity_reached"
	case strings.Contains(msg, "leave status out"),
		strings.Contains(msg, "message must contain"),
		strings.Contains(msg, "button"),
		strings.Contains(msg, "expires_in"),
		strings.Contains(msg, "submission_id"):
		return "invalid_request"
	default:
		return "request_refused"
	}
}
