package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

var agentWakeLastSlowScanLog atomic.Int64
var agentWakeHeartbeatInterval = 10 * time.Second
var agentWakeScanCounter atomic.Int64

// agentPresenceStartedLast remembers the last logged attachment/route per agent and reason so periodic SSE
// stream reconnects don't re-emit presence_started for every open tab every 10 minutes. The open-tab and wake-stream
// paths keep separate entries: sharing one made them overwrite each other, so every scan logged again (log check 7 Dec).
var agentPresenceStartedLast sync.Map

func logAgentPresenceStartedOnce(agentID, reason, state, format string, args ...any) {
	if prev, ok := agentPresenceStartedLast.Swap(agentID+"|"+reason, state); ok && prev == state {
		return
	}
	log.Printf(format, args...)
}

func forgetAgentPresenceStarted(agentID string) {
	agentPresenceStartedLast.Delete(agentID + "|current_open_tab")
	agentPresenceStartedLast.Delete(agentID + "|wake_stream")
}

func agentWakeShouldLogSlowScan(now time.Time) bool {
	unix := now.UnixNano()
	prev := agentWakeLastSlowScanLog.Load()
	if prev != 0 && unix-prev < int64(time.Minute) {
		return false
	}
	return agentWakeLastSlowScanLog.CompareAndSwap(prev, unix)
}

// One login-level metadata stream lets a helper wake saved dormant chats without
// keeping a socket per dormant name. Bodies still require the exact attachment.
func agentWakeClaims(ctx context.Context, claims *UserClaims) (*UserClaims, error) {
	if _, err := appAgentLoginID(claims); err == nil {
		return claims, nil
	}
	if claims == nil || claims.AccessToken == nil {
		return nil, fmt.Errorf("agent connection required")
	}
	live, err := agentMessageConnectionClaims(ctx, claims.AccessToken.ID)
	if err != nil || live.UserID != claims.UserID || !namedAgentOperationAllowed(live, false) || live.AccessToken.BoundAgentID != "" || live.AccessToken.ProjectKind != "" {
		return nil, errAgentLoginUnavailable
	}
	return live, nil
}

// A fresh full sign-in may observe its own saved names without changing their
// grants. A dormant old name still needs an authorized child whose parent is
// live; a revoked family or a removed child grant cannot authorize a hint.
// This never authorizes a body read, receipt, inspect or attachment.
func agentWakeReceiver(ctx context.Context, live *UserClaims, a namedMessageAgent) *UserClaims {
	return agentWakeReceiverIn(ctx, live, a, nil)
}

// wakeConnectionLookups keeps one scan's sign-in lookups (#5327). Because each attached agent gets its
// own child OAuth family, a scan over thousands of names previously ran 4 SQLite queries + a user-directory
// read per connection. Preloading the user's live families and active PATs once per scan cuts thousands of
// queries down to 2-3 while keeping single-scan scope so revocations and sign-outs still take effect immediately.
type wakeConnectionLookups struct {
	byID           map[string]wakeConnectionLookup
	oauthPreloaded bool
	patPreloaded   bool
	checked        map[string]struct{}
}

type wakeConnectionLookup struct {
	claims *UserClaims
	err    error
}

func preloadWakeConnectionLookups(ctx context.Context, userID string, needOAuth, needPAT bool) *wakeConnectionLookups {
	return preloadWakeConnectionLookupsScoped(ctx, userID, needOAuth, nil, needPAT)
}

func preloadWakeConnectionLookupsForFamilies(ctx context.Context, userID string, oauthFamilies []string, needPAT bool) *wakeConnectionLookups {
	return preloadWakeConnectionLookupsScoped(ctx, userID, len(oauthFamilies) > 0, oauthFamilies, needPAT)
}

func preloadWakeConnectionLookupsScoped(ctx context.Context, userID string, needOAuth bool, oauthFamilies []string, needPAT bool) *wakeConnectionLookups {
	m := &wakeConnectionLookups{
		byID:    map[string]wakeConnectionLookup{},
		checked: map[string]struct{}{},
	}
	if !needOAuth && !needPAT {
		return m
	}
	var dir *userDirectory
	if IsMultiUserMode() {
		loaded, err := loadUserDirectory()
		if err != nil {
			return m
		}
		dir = loaded
	}
	if needOAuth {
		if store, err := openMCPOAuthStore(); err == nil {
			defer store.Close()
			var (
				grants map[string]mcpOAuthGrant
				err    error
			)
			if oauthFamilies != nil {
				grants, err = store.LiveFamiliesByIDs(ctx, userID, oauthFamilies, dir)
			} else {
				grants, err = store.LiveFamiliesForUser(ctx, userID, dir)
			}
			if err == nil {
				for familyID, grant := range grants {
					c, cerr := accessTokenClaimsWithDirectory(mcpOAuthTokenForGrant(grant), dir)
					m.byID["oauth-"+familyID] = wakeConnectionLookup{claims: c, err: cerr}
				}
				m.oauthPreloaded = true
			}
		}
	}
	if needPAT {
		if store, err := openAccessTokens(); err == nil {
			defer store.Close()
			if tokens, err := store.ActiveForUser(ctx, userID, time.Now()); err == nil {
				for _, tok := range tokens {
					c, cerr := accessTokenClaimsWithDirectory(tok, dir)
					m.byID[tok.ID] = wakeConnectionLookup{claims: c, err: cerr}
				}
				m.patPreloaded = true
			}
		}
	}
	return m
}

func (m *wakeConnectionLookups) claims(ctx context.Context, id string) (*UserClaims, error) {
	if m == nil {
		return agentMessageConnectionClaims(ctx, id)
	}
	m.checked[id] = struct{}{}
	if got, ok := m.byID[id]; ok {
		return got.claims, got.err
	}
	if strings.HasPrefix(id, "oauth-") && m.oauthPreloaded {
		return nil, errAgentLoginUnavailable
	}
	if !strings.HasPrefix(id, "oauth-") && m.patPreloaded {
		return nil, accesstokens.ErrInvalid
	}
	c, err := agentMessageConnectionClaims(ctx, id)
	m.byID[id] = wakeConnectionLookup{claims: c, err: err}
	return c, err
}

func agentWakeReceiverIn(ctx context.Context, live *UserClaims, a namedMessageAgent, lookups *wakeConnectionLookups) *UserClaims {
	if a.UserID != live.UserID {
		return nil
	}
	if a.Attachment != nil && a.Attachment.DeliveryRoute == appAgentDeliveryRoute {
		connection, err := appAgentLoginID(live)
		if err == nil && a.Attachment.ConnectionID == connection {
			return live
		}
		return nil
	}
	if live.AccessToken == nil {
		return nil
	}
	if a.Attachment != nil {
		receiver, err := lookups.claims(ctx, a.Attachment.ConnectionID)
		if err == nil && namedAgentConnectionAllowed(a, receiver) && namedAgentOperationAllowed(receiver, false) {
			return receiver
		}
		return nil
	}
	if namedAgentConnectionAllowed(a, live) {
		return live
	}
	for _, id := range a.Connections {
		if !strings.HasPrefix(id, "oauth-") {
			continue
		}
		receiver, err := lookups.claims(ctx, id)
		if err == nil && receiver.AccessToken.BoundAgentID == a.ID && receiver.AccessToken.BoundAgentName == a.Name && namedAgentConnectionAllowed(a, receiver) && namedAgentOperationAllowed(receiver, false) {
			return receiver
		}
	}
	return nil
}

func (api *StreamingAPI) handleAgentWakeEvents(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if _, err := agentWakeClaims(r.Context(), claims); err != nil {
		reason := "login_unavailable"
		if claims != nil && claims.ID != "" && sessionRevoked(claims.ID) {
			reason = "device_revoked"
		}
		log.Printf("[APP_AGENT_REG] event=refused action=events reason=%s", reason)
		externalError(w, 403, "attachment_refused", "Account messaging connection unavailable.")
		return
	}
	appDevice := ""
	if claims.AccessToken == nil {
		appDevice = strings.TrimSpace(r.URL.Query().Get("device_id"))
		if appDevice == "" || len(appDevice) > 128 {
			externalError(w, 400, "invalid_arguments", "Give this app's device identity.")
			return
		}
		if loginID, err := appAgentLoginID(claims); err == nil {
			if bound, grantErr := enforceAppAgentDeviceGrant(loginID, appDevice, true); grantErr != nil {
				log.Printf("[APP_AGENT_REG] event=refused action=events login=%s bound_device=%s requested_device=%s reason=device_id_mismatch", loginID, bound, appDevice)
				externalError(w, 403, "registration_refused", grantErr.Error())
				return
			}
		}
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		externalError(w, 500, "stream_unavailable", "Streaming is unavailable.")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	write := func(frame any) error {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Second))
		raw, err := json.Marshal(frame)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "data: %s\n\n", raw)
		flusher.Flush()
		return err
	}
	if write(map[string]any{"type": "connected"}) != nil {
		return
	}
	var shared sharedSubscription
	if appDevice != "" && liveSharedSkills() && !IsLocalMode() {
		if shared.update(r.Context(), claims, "", write) != nil {
			return
		}
	}
	appPresence := map[string]*agentLiveStream{}
	wakePresence := map[string]*agentLiveStream{}
	streamCtx, stop := context.WithCancel(crewroot.WithoutReadResolver(r.Context()))
	defer stop()
	r = r.WithContext(streamCtx)
	defer func() {
		agentLiveEvents.Lock()
		for id, stream := range appPresence {
			if agentLiveEvents.online[id] == stream {
				delete(agentLiveEvents.online, id)
			}
		}
		closedWake := 0
		for id, stream := range wakePresence {
			if agentLiveEvents.wakeable[id] == stream {
				delete(agentLiveEvents.wakeable, id)
				closedWake++
			}
		}
		agentLiveEvents.Unlock()
		if closedWake > 0 {
			log.Printf("[AGENTBRIDGE] event=presence_ended user=%s agents=%d reason=wake_stream_closed", logUsernameForUserID(claims.UserID), closedWake)
		}
	}()
	heartbeat := time.NewTicker(agentWakeHeartbeatInterval)
	defer heartbeat.Stop()
	sent := map[string]int{}
	for {
		changed := agentLiveChanged()
		userChanged := agentLiveChangedForUser(claims.UserID)
		agentWakeScanCounter.Add(1)
		scanStarted := time.Now()
		live, err := agentWakeClaims(r.Context(), claims)
		if err != nil {
			if appDevice != "" && claims != nil && claims.ID != "" && sessionRevoked(claims.ID) {
				log.Printf("[APP_AGENT_REG] event=stream_closed device=%s reason=device_revoked", appDevice)
			}
			_ = write(map[string]any{"type": "login_changed"})
			return
		}
		store, err := readAgentMessageSnapshot(r.Context())
		if err != nil {
			return
		}
		agents := map[string]namedMessageAgent{}
		for _, a := range store.Agents {
			if a.UserID != live.UserID || (appDevice != "" && (a.Attachment == nil || a.Attachment.DeviceID != appDevice || a.Attachment.DeliveryRoute != appAgentDeliveryRoute)) {
				continue
			}
			agents[a.ID] = a
		}
		now := time.Now().UTC()
		type wakePendingCandidate struct {
			conversation agentConversation
			message      agentMessage
			agent        namedMessageAgent
		}
		candidates := make([]wakePendingCandidate, 0)
		candidateAgents := map[string]bool{}
		for _, conversation := range store.Conversations {
			ours := false
			for _, endpoint := range conversation.Endpoints {
				if _, ok := agents[endpoint.NamedAgentID]; ok && endpoint.UserID == live.UserID {
					ours = true
					break
				}
			}
			if !ours {
				continue
			}
			for _, message := range conversation.Messages {
				dest := conversation.Endpoints[1-message.From]
				a, ok := agents[dest.NamedAgentID]
				if !ok || quietAgentAttachedMessage(message, a) || dest.UserID != live.UserID || message.Kind == "ping" || message.Delivery != "stored" || !message.InboxRemovedAt.IsZero() || agentMessagePendingExpired(message, now) {
					continue
				}
				attachment := ""
				if a.Attachment != nil {
					attachment = a.Attachment.ID
				}
				// Already-announced positions cannot produce another hint in
				// this attachment. New hints and every body read still recheck
				// current sender/recipient authority below and at read time.
				if message.AgentSequence <= sent[a.ID+"|"+attachment] {
					continue
				}
				candidates = append(candidates, wakePendingCandidate{conversation: conversation, message: message, agent: a})
				candidateAgents[a.ID] = true
			}
		}
		oauthFamilySet := map[string]struct{}{}
		needPAT := false
		collectLookup := func(a namedMessageAgent) {
			if live.AccessToken == nil || a.UserID != live.UserID {
				return
			}
			if a.Attachment != nil && a.Attachment.DeliveryRoute != appAgentDeliveryRoute {
				if strings.HasPrefix(a.Attachment.ConnectionID, "oauth-") {
					oauthFamilySet[strings.TrimPrefix(a.Attachment.ConnectionID, "oauth-")] = struct{}{}
				} else if a.Attachment.ConnectionID != "" {
					needPAT = true
				}
				return
			}
			if a.Attachment == nil && !namedAgentConnectionAllowed(a, live) {
				for _, id := range a.Connections {
					if strings.HasPrefix(id, "oauth-") {
						oauthFamilySet[strings.TrimPrefix(id, "oauth-")] = struct{}{}
					}
				}
			}
		}
		if appDevice == "" {
			for _, a := range store.Agents {
				if a.UserID == live.UserID && a.Hosted == nil && a.Attachment != nil && agentWakeStreamRoute(a.Attachment.DeliveryRoute) {
					collectLookup(a)
				}
			}
		}
		for id := range candidateAgents {
			collectLookup(agents[id])
		}
		oauthFamilies := make([]string, 0, len(oauthFamilySet))
		for fam := range oauthFamilySet {
			oauthFamilies = append(oauthFamilies, fam)
		}
		lookups := preloadWakeConnectionLookupsForFamilies(r.Context(), live.UserID, oauthFamilies, needPAT)
		if connection, e := appAgentLoginID(live); e == nil {
			current := map[string]bool{}
			for _, a := range store.Agents {
				if a.UserID != live.UserID || a.Attachment == nil || a.Attachment.DeliveryRoute != appAgentDeliveryRoute || a.Attachment.ConnectionID != connection || a.Attachment.DeviceID != appDevice || !appAgentChatOpen(a) {
					continue
				}
				current[a.ID] = true
				stream := appPresence[a.ID]
				if stream == nil || stream.attachmentID != a.Attachment.ID {
					stream = &agentLiveStream{attachmentID: a.Attachment.ID, cancel: stop}
					agentLiveEvents.Lock()
					old := agentLiveEvents.online[a.ID]
					agentLiveEvents.online[a.ID] = stream
					agentLiveEvents.Unlock()
					if old != nil && old != appPresence[a.ID] && old.cancel != nil {
						old.cancel()
					}
					appPresence[a.ID] = stream
					recordNamedAgentActivity(r.Context(), a.ID, a.Attachment.ID, true)
					// Every reconnect of the app's event stream starts each open tab again; log a start once per attachment.
					logAgentPresenceStartedOnce(a.ID, "current_open_tab", a.Attachment.ID, "[AGENTBRIDGE] event=presence_started agent=%s attachment=%s reason=current_open_tab", a.ID, a.Attachment.ID)
				}
			}
			for id, stream := range appPresence {
				if !current[id] {
					agentLiveEvents.Lock()
					if agentLiveEvents.online[id] == stream {
						delete(agentLiveEvents.online, id)
					}
					agentLiveEvents.Unlock()
					delete(appPresence, id)
					forgetAgentPresenceStarted(id)
					log.Printf("[AGENTBRIDGE] event=presence_ended agent=%s reason=chat_not_live", id)
				}
			}
		}
		if appDevice == "" {
			// A helper's wake stream reaches its attached Claude Code / Codex desktop chats now: list them as
			// reachable ("Wakes now") instead of Offline while this stream is open (#5194).
			current := map[string]bool{}
			freshLogs := make([]namedMessageAgent, 0)
			for _, a := range store.Agents {
				if a.UserID != live.UserID || a.Hosted != nil || a.Attachment == nil || !agentWakeStreamRoute(a.Attachment.DeliveryRoute) || agentWakeReceiverIn(r.Context(), live, a, lookups) == nil {
					continue
				}
				current[a.ID] = true
				stream := wakePresence[a.ID]
				fresh := stream == nil || stream.attachmentID != a.Attachment.ID
				if fresh {
					stream = &agentLiveStream{attachmentID: a.Attachment.ID}
					wakePresence[a.ID] = stream
					freshLogs = append(freshLogs, a)
				}
			}
			// Re-claim each scan and prune departed entries under a single mutex acquisition.
			ended := make([]string, 0)
			agentLiveEvents.Lock()
			for id := range current {
				agentLiveEvents.wakeable[id] = wakePresence[id]
			}
			for id, stream := range wakePresence {
				if !current[id] {
					if agentLiveEvents.wakeable[id] == stream {
						delete(agentLiveEvents.wakeable, id)
					}
					delete(wakePresence, id)
					ended = append(ended, id)
				}
			}
			agentLiveEvents.Unlock()
			for _, a := range freshLogs {
				logAgentPresenceStartedOnce(a.ID, "wake_stream", a.Attachment.ID+"|"+a.Attachment.DeliveryRoute, "[AGENTBRIDGE] event=presence_started agent=%s attachment=%s route=%s reason=wake_stream", a.ID, a.Attachment.ID, a.Attachment.DeliveryRoute)
			}
			for _, id := range ended {
				forgetAgentPresenceStarted(id)
				log.Printf("[AGENTBRIDGE] event=presence_ended agent=%s reason=not_wakeable", id)
			}
		}
		scanCtx, scanScope := withTerminalCrewScanScope(r.Context())
		receivers := map[string]*UserClaims{}
		peerChecked := map[string]error{}
		candidateConvs := map[string]struct{}{}
		latest := map[string]int{}
		for _, cand := range candidates {
			a := cand.agent
			message := cand.message
			conversation := cand.conversation
			candidateConvs[conversation.ID] = struct{}{}
			receiver, checked := receivers[a.ID]
			if !checked {
				receiver = agentWakeReceiverIn(r.Context(), live, a, lookups)
				receivers[a.ID] = receiver
			}
			if receiver == nil {
				continue
			}
			if !serverAuthoredKind(message.Kind) {
				if !store.shareSenderAllowed(conversation, message.From, a.UserID, now) {
					continue
				}
				if api.recheckAgentMessageAdmission(scanCtx, conversation, message) != nil {
					continue
				}
				peerKey := fmt.Sprintf("%s|%s|%d", a.ID, conversation.ID, message.From)
				peerErr, seenPeer := peerChecked[peerKey]
				if !seenPeer {
					peerErr = api.externalAuthorizeMessagePeer(scanCtx, receiver, conversation.Endpoints[message.From], false)
					peerChecked[peerKey] = peerErr
				}
				if peerErr != nil {
					continue
				}
			}
			latest[a.ID] = max(latest[a.ID], message.AgentSequence)
		}
		if admissions, scans, hintHits, hintMisses, hintStale, contactDeduped := scanScope.stats(); admissions > 0 || scans > 0 {
			logOnChange(
				"agent_wake_admit|"+live.UserID,
				"[AGENT_WAKE] event=admission_scans user=%s messages=%d conversations=%d admissions=%d scans=%d hint_hits=%d hint_misses=%d hint_stale=%d contact_deduped=%d",
				logUsernameForUserID(live.UserID), len(candidates), len(candidateConvs), admissions, scans, hintHits, hintMisses, hintStale, contactDeduped,
			)
		}
		for id, sequence := range latest {
			a := agents[id]
			attachment := ""
			var wireAttachment any
			if a.Attachment != nil {
				attachment = a.Attachment.ID
				wireAttachment = attachment
			}
			key := id + "|" + attachment
			if sequence <= sent[key] {
				continue
			}
			// Recheck the login and current name immediately before releasing metadata.
			current, err := agentWakeClaims(r.Context(), claims)
			if err != nil {
				_ = write(map[string]any{"type": "login_changed"})
				return
			}
			fresh, err := namedAgentByID(r.Context(), current.UserID, id)
			if err != nil || fresh.Name != a.Name || agentWakeReceiver(r.Context(), current, fresh) == nil {
				continue
			}
			currentAttachment := ""
			if fresh.Attachment != nil {
				currentAttachment = fresh.Attachment.ID
			}
			if currentAttachment != attachment {
				continue
			}
			if write(map[string]any{"type": "inbox_changed", "agent_id": id, "attachment_id": wireAttachment, "sequence": sequence}) != nil {
				return
			}
			sent[key] = sequence
			log.Printf("[AGENT_WAKE] agent=%s attachment=%s sequence=%d", id, attachment, sequence)
		}
		if time.Since(scanStarted) >= 250*time.Millisecond && agentWakeShouldLogSlowScan(time.Now()) {
			log.Printf("[AGENT_WAKE] event=slow_scan agents=%d conversations=%d connections=%d elapsed=%s", len(agents), len(store.Conversations), len(lookups.checked), time.Since(scanStarted))
		}
	wait:
		for {
			select {
			case <-r.Context().Done():
				return
			case <-shared.changed:
				current, e := agentWakeClaims(r.Context(), claims)
				if e != nil || shared.update(r.Context(), current, "", write) != nil {
					return
				}
			case <-changed:
				break wait
			case <-userChanged:
				break wait
			case <-heartbeat.C:
				if _, err := agentWakeClaims(r.Context(), claims); err != nil {
					_ = write(map[string]any{"type": "login_changed"})
					return
				}
				if write(map[string]any{"type": "heartbeat"}) != nil {
					return
				}
			}
		}
	}
}
