package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
)

const crewMacMaxReportBytes = 5 << 20

type crewMacSelfTarget struct {
	ownerID     string
	pairID      string
	peerProjID  string
	ownerRelay  bool
	memberRelay bool
}

// crewMacSelfRelay authorizes a website caller to relay to their own paired Mac for projectID:
// either as the project's owner (crewMacTwinForOwner) or as a Team member whose own agents work
// on their Mac (crewTeamMemberMacPair). Never authorizes reaching another person's Mac.
func (api *StreamingAPI) crewMacSelfRelay(r *http.Request, projectID string) (crewMacSelfTarget, bool) {
	if IsLocalMode() || !crewChatWebsiteClaims(GetUserFromContext(r.Context())) {
		return crewMacSelfTarget{}, false
	}
	caller := GetUserIDFromContext(r.Context())
	projectID = strings.TrimSpace(projectID)
	if caller == "" || projectID == "" {
		return crewMacSelfTarget{}, false
	}
	ownerRelay := api.crewMacTwinForOwner(r, projectID)
	memberPair := ""
	memberRelay := false
	if !ownerRelay {
		memberPair, memberRelay = crewTeamMemberMacPair(projectID, caller)
	}
	if !ownerRelay && !memberRelay {
		return crewMacSelfTarget{}, false
	}
	b, err := api.crewChatPair(r, projectID, memberPair)
	if err != nil || b.Mode != "relay" {
		return crewMacSelfTarget{}, false
	}
	return crewMacSelfTarget{
		ownerID:     caller,
		pairID:      b.PairID,
		peerProjID:  b.PeerProjectID,
		ownerRelay:  ownerRelay,
		memberRelay: memberRelay,
	}, true
}

func macTabIDFromMacConversationKey(macProject, rawKey string) (string, bool) {
	rawKey = strings.TrimSpace(rawKey)
	if rawKey == "" || macProject == "" {
		return "", false
	}
	if rawKey == macProject {
		return macDefaultTab, true
	}
	if base, id, ok := strings.Cut(rawKey, codeChatSideMarker); ok && base == macProject && crewMacTabID(id) {
		return id, true
	}
	return "", false
}

// mapMacConversationKeyForTarget translates a Mac project's conversation key into the server key
// expected by the calling user (owner keys for owners; mac-<user>-* keys for Team members).
func mapMacConversationKeyForTarget(target crewMacSelfTarget, macProject, serverProject, rawKey string) (string, bool) {
	tabID, ok := macTabIDFromMacConversationKey(macProject, rawKey)
	if !ok || serverProject == "" {
		return "", false
	}
	if target.ownerRelay {
		if tabID == macDefaultTab {
			return serverProject, true
		}
		return serverProject + codeChatSideMarker + tabID, true
	}
	row := crewMacTabRow(serverProject, crewMacTeamTab{Person: target.ownerID, Tab: tabID})
	return row.ConversationKey, true
}

// macTabIDForServerConversationKey extracts the portable Mac tab ID ("main" or side tab ID)
// from a server conversation key belonging to the caller. Refuses another person's Team tab.
func macTabIDForServerConversationKey(target crewMacSelfTarget, serverProject, rawKey string) (string, bool) {
	rawKey = strings.TrimSpace(rawKey)
	if rawKey == "" || serverProject == "" {
		return "", false
	}
	if target.ownerRelay {
		if rawKey == serverProject {
			return macDefaultTab, true
		}
		if base, id, ok := strings.Cut(rawKey, codeChatSideMarker); ok && base == serverProject && crewMacTabID(id) {
			return id, true
		}
		return "", false
	}
	if person, tab, ok := crewMemberMacTarget(serverProject, rawKey); ok {
		if person != target.ownerID {
			return "", false
		}
		if tab == macDefaultTab || crewMacTabID(tab) {
			return tab, true
		}
		return "", false
	}
	if rawKey == serverProject {
		return macDefaultTab, true
	}
	if base, side, ok := strings.Cut(rawKey, codeChatSideMarker); ok && base == serverProject && !strings.HasPrefix(side, "mac-") && crewMacTabID(side) {
		return side, true
	}
	return "", false
}

// mapMacConversationKeyToServer translates a Mac project's conversation key into the paired server project's key.
func mapMacConversationKeyToServer(macProject, serverProject, rawKey string) (string, bool) {
	rawKey = strings.TrimSpace(rawKey)
	if rawKey == "" || macProject == "" || serverProject == "" {
		return "", false
	}
	if rawKey == macProject {
		return serverProject, true
	}
	if base, id, ok := strings.Cut(rawKey, codeChatSideMarker); ok && base == macProject && crewMacTabID(id) {
		return serverProject + codeChatSideMarker + id, true
	}
	return "", false
}

// mapServerConversationKeyToMac translates a server project's conversation key into the paired Mac project's key.
func mapServerConversationKeyToMac(serverProject, macProject, rawKey string) (string, bool) {
	rawKey = strings.TrimSpace(rawKey)
	if rawKey == "" || macProject == "" || serverProject == "" {
		return "", false
	}
	if rawKey == serverProject {
		return macProject, true
	}
	if base, id, ok := strings.Cut(rawKey, codeChatSideMarker); ok && base == serverProject && crewMacTabID(id) {
		return macProject + codeChatSideMarker + id, true
	}
	return "", false
}

// routeCrewMacChatModels relays GET/POST /api/agent-profiles/work/chat-models for an owner's or Team member's own Mac-hosted project (#6517, #6543).
func (api *StreamingAPI) routeCrewMacChatModels(w http.ResponseWriter, r *http.Request, projectID string, input AgentProfileChatModel) bool {
	target, ok := api.crewMacSelfRelay(r, projectID)
	if !ok {
		return false
	}
	if r.Method == http.MethodGet && r.URL.Query().Get("access_only") == "1" {
		writeAgentProfileJSON(w, http.StatusOK, map[string]any{"can_open_models": crewMacSocketFor(target.ownerID, projectID, target.pairID) != nil})
		return true
	}
	if crewMacSocketFor(target.ownerID, projectID, target.pairID) == nil {
		if r.Method == http.MethodPost {
			log.Printf("[CREW_MAC_MODELS] event=set_refused project=%s reason=mac_offline", projectID)
			writeAgentProfileError(w, http.StatusServiceUnavailable, "Your Mac is offline. Open AgentWorks on your Mac to change models.")
			return true
		}
		writeAgentProfileJSON(w, http.StatusOK, map[string]any{"chat_models": []AgentProfileChatModel{}, "effective_chat_models": []AgentProfileEffectiveChatModel{}, "can_open_models": false})
		return true
	}

	var call crewChatCall
	if r.Method == http.MethodPost {
		tabID, ok := macTabIDForServerConversationKey(target, projectID, input.ConversationKey)
		if !ok {
			log.Printf("[CREW_MAC_MODELS] event=set_refused project=%s reason=invalid_conversation_key", projectID)
			writeAgentProfileError(w, http.StatusBadRequest, "that chat is not part of this project")
			return true
		}
		payload := struct {
			AgentProfileChatModel
			TabID string `json:"tab_id,omitempty"`
		}{AgentProfileChatModel: input, TabID: tabID}
		if target.ownerRelay && target.peerProjID != "" {
			if macKey, ok := mapServerConversationKeyToMac(projectID, target.peerProjID, input.ConversationKey); ok {
				payload.ConversationKey = macKey
			}
		} else {
			payload.ConversationKey = ""
		}
		raw, _ := json.Marshal(payload)
		call = crewChatCall{Operation: "set_chat_model", Args: raw}
	} else {
		call = crewChatCall{Operation: "chat_models"}
	}

	result := api.callCrewMac(r, projectID, call)
	if result.Status != http.StatusOK {
		reason := crewChatRelayReason(result)
		log.Printf("[CREW_MAC_MODELS] event=relay_failed method=%s project=%s status=%d reason=%q", r.Method, projectID, result.Status, reason)
		if r.Method == http.MethodGet {
			writeAgentProfileJSON(w, http.StatusOK, map[string]any{"chat_models": []AgentProfileChatModel{}, "effective_chat_models": []AgentProfileEffectiveChatModel{}, "can_open_models": false})
			return true
		}
		status := result.Status
		if status < 400 || status >= 600 {
			status = http.StatusServiceUnavailable
		}
		msg := reason
		if strings.Contains(strings.ToLower(msg), "unknown") || msg == "" || msg == "no error given" {
			msg = "Restart or update AgentWorks on your Mac to change models from your phone."
			status = http.StatusServiceUnavailable
		}
		writeAgentProfileError(w, status, msg)
		return true
	}

	var rawResp struct {
		MacProjectID        string                           `json:"mac_project_id,omitempty"`
		ChatModels          []AgentProfileChatModel          `json:"chat_models"`
		EffectiveChatModels []AgentProfileEffectiveChatModel `json:"effective_chat_models"`
		CanOpenModels       bool                             `json:"can_open_models"`
		NewChatModel        map[string]string                `json:"new_chat_model,omitempty"`
		MacModels           json.RawMessage                  `json:"mac_models,omitempty"`
	}
	if err := json.Unmarshal(result.Body, &rawResp); err != nil {
		log.Printf("[CREW_MAC_MODELS] event=decode_failed method=%s project=%s", r.Method, projectID)
		if r.Method == http.MethodGet {
			writeAgentProfileJSON(w, http.StatusOK, map[string]any{"chat_models": []AgentProfileChatModel{}, "effective_chat_models": []AgentProfileEffectiveChatModel{}, "can_open_models": false})
			return true
		}
		writeAgentProfileError(w, http.StatusBadGateway, "Your Mac returned an unreadable model list.")
		return true
	}

	macProject := strings.TrimSpace(rawResp.MacProjectID)
	if macProject == "" && target.ownerRelay {
		macProject = target.peerProjID
	}
	mappedModels := make([]AgentProfileChatModel, 0, len(rawResp.ChatModels))
	for _, item := range rawResp.ChatModels {
		if serverKey, ok := mapMacConversationKeyForTarget(target, macProject, projectID, item.ConversationKey); ok {
			item.ConversationKey = serverKey
			mappedModels = append(mappedModels, item)
		}
	}
	mappedEffective := make([]AgentProfileEffectiveChatModel, 0, len(rawResp.EffectiveChatModels))
	for _, item := range rawResp.EffectiveChatModels {
		if serverKey, ok := mapMacConversationKeyForTarget(target, macProject, projectID, item.ConversationKey); ok {
			item.ConversationKey = serverKey
			mappedEffective = append(mappedEffective, item)
		}
	}

	out := map[string]any{
		"chat_models":           mappedModels,
		"effective_chat_models": mappedEffective,
		"can_open_models":       rawResp.CanOpenModels,
	}
	if len(rawResp.NewChatModel) > 0 {
		out["new_chat_model"] = rawResp.NewChatModel
	}
	if len(rawResp.MacModels) > 0 {
		out["mac_models"] = rawResp.MacModels
	}
	log.Printf("[CREW_MAC_MODELS] event=ok method=%s project=%s member=%t effective=%d can_open=%t", r.Method, projectID, target.memberRelay, len(mappedEffective), rawResp.CanOpenModels)
	writeAgentProfileJSON(w, http.StatusOK, out)
	return true
}

// routeCrewMacChatContext relays GET/POST /api/chat-context for paired-mac-* sessions to the caller's own Mac (#6543).
func (api *StreamingAPI) routeCrewMacChatContext(w http.ResponseWriter, r *http.Request, sessionID string, rawBody []byte) bool {
	projectID, convID := crewChatSessionParts(sessionID)
	if projectID == "" || convID == "" {
		return false
	}
	// A screen re-asks on every refresh; a refusal repeating for the same person and chat is logged once (logOnChange).
	logKey := "crew_mac_context|" + GetUserIDFromContext(r.Context()) + "|" + projectID + "|" + convID + "|" + r.Method
	target, ok := api.crewMacSelfRelay(r, projectID)
	if !ok {
		logOnChange(logKey, "[CREW_MAC_CONTEXT] event=refused method=%s project=%s reason=not_self_mac", r.Method, projectID)
		writeAgentProfileError(w, http.StatusNotFound, "Only this chat's owner can see its context options.")
		return true
	}
	if crewMacSocketFor(target.ownerID, projectID, target.pairID) == nil {
		logOnChange(logKey, "[CREW_MAC_CONTEXT] event=refused method=%s project=%s reason=mac_offline", r.Method, projectID)
		if r.Method == http.MethodPost {
			writeAgentProfileError(w, http.StatusServiceUnavailable, "Your Mac is offline. Open AgentWorks on your Mac to change chat settings.")
		} else {
			writeAgentProfileError(w, http.StatusNotFound, "Your Mac is offline.")
		}
		return true
	}
	call := crewChatCall{Operation: "chat_context_get", ConversationID: convID}
	if r.Method == http.MethodPost {
		call = crewChatCall{Operation: "chat_context_set", ConversationID: convID, Args: rawBody}
	}
	result := api.callCrewMac(r, projectID, call)
	if result.Status >= 400 {
		reason := crewChatRelayReason(result)
		logOnChange(logKey, "[CREW_MAC_CONTEXT] event=relay_failed method=%s project=%s status=%d reason=%q", r.Method, projectID, result.Status, reason)
		status := result.Status
		if status < 400 || status >= 600 {
			status = http.StatusServiceUnavailable
		}
		msg := reason
		if strings.Contains(strings.ToLower(msg), "unknown") || msg == "" || msg == "no error given" {
			if r.Method == http.MethodPost {
				msg = "Restart or update AgentWorks on your Mac to change chat settings from your phone."
				status = http.StatusServiceUnavailable
			} else {
				msg = "Only this chat's owner can see its context options."
				status = http.StatusNotFound
			}
		}
		writeAgentProfileError(w, status, msg)
		return true
	}
	var out map[string]any
	if err := json.Unmarshal(result.Body, &out); err != nil || out == nil {
		writeAgentProfileError(w, http.StatusBadGateway, "Your Mac returned unreadable chat settings.")
		return true
	}
	if ctxObj, ok := out["context"].(map[string]any); ok {
		ctxObj["session_id"] = sessionID
	}
	status := result.Status
	if status == 0 {
		status = http.StatusOK
	}
	writeAgentProfileJSON(w, status, out)
	return true
}

// routeCrewMacProviderModels relays GET /api/llm-config/providers/{provider}/models?mac_project=... for the caller's Mac (#6517, #6543).
func (api *StreamingAPI) routeCrewMacProviderModels(w http.ResponseWriter, r *http.Request, provider, macProject string) bool {
	macProject = strings.TrimSpace(macProject)
	if macProject == "" {
		return false
	}
	if _, ok := api.crewMacSelfRelay(r, macProject); !ok {
		log.Printf("[CREW_MAC_MODELS] event=provider_models_refused project=%s provider=%s reason=not_allowed", macProject, provider)
		http.Error(w, "Only this project's owner can read its Mac models.", http.StatusForbidden)
		return true
	}
	args, _ := json.Marshal(map[string]any{
		"provider":       provider,
		"latest":         r.URL.Query().Get("latest") == "true",
		"full":           r.URL.Query().Get("full") == "true",
		"available_only": r.URL.Query().Get("available_only") == "true",
		"connection_id":  strings.TrimSpace(r.URL.Query().Get("connection_id")),
		"product":        strings.TrimSpace(r.URL.Query().Get("product")),
	})
	result := api.callCrewMac(r, macProject, crewChatCall{Operation: "provider_models", Args: args})
	if result.Status != http.StatusOK {
		log.Printf("[CREW_MAC_MODELS] event=provider_models_failed project=%s provider=%s status=%d reason=%q", macProject, provider, result.Status, crewChatRelayReason(result))
		status := result.Status
		if status < 400 || status >= 600 {
			status = http.StatusServiceUnavailable
		}
		http.Error(w, crewChatRelayReason(result), status)
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(result.Body)
	return true
}

// routeCrewMacDashboardByCode relays GET /api/dashboards/by-code/{code}?mac_project=... for the caller's own Mac project (#6517,
// #6543). False when the Mac has no answer: a Team copy may still open.
func (api *StreamingAPI) routeCrewMacDashboardByCode(w http.ResponseWriter, r *http.Request, code, macProject string) bool {
	macProject = strings.TrimSpace(macProject)
	if macProject == "" {
		return false
	}
	if _, ok := api.crewMacSelfRelay(r, macProject); !ok {
		log.Printf("[CREW_MAC_REPORT] event=by_code_refused project=%s code=%s reason=not_allowed", macProject, code)
		return false
	}
	args, _ := json.Marshal(map[string]string{"code": code})
	result := api.callCrewMac(r, macProject, crewChatCall{Operation: "dashboard_by_code", Args: args})
	if result.Status != http.StatusOK {
		log.Printf("[CREW_MAC_REPORT] event=by_code_failed project=%s code=%s status=%d reason=%q", macProject, code, result.Status, crewChatRelayReason(result))
		if result.Status == http.StatusGone {
			externalError(w, http.StatusGone, "dashboard_removed", dashboardRemovedMessage)
			return true
		}
		return false
	}
	var resolved map[string]any
	if err := json.Unmarshal(result.Body, &resolved); err != nil {
		externalError(w, http.StatusNotFound, "not_found", "dashboard unavailable")
		return true
	}
	resolved["mac_project"] = macProject
	log.Printf("[CREW_MAC_REPORT] event=by_code_opened project=%s code=%s", macProject, code)
	externalJSON(w, resolved)
	return true
}

// routeCrewMacReportFile relays GET /api/workflow/report-preview/file?mac_project=...&path=... for the caller's Mac project (#6517, #6543).
func (api *StreamingAPI) routeCrewMacReportFile(w http.ResponseWriter, r *http.Request, macProject string) bool {
	macProject = strings.TrimSpace(macProject)
	if macProject == "" {
		return false
	}
	if _, ok := api.crewMacSelfRelay(r, macProject); !ok {
		log.Printf("[CREW_MAC_REPORT] event=file_refused project=%s reason=not_allowed", macProject)
		http.Error(w, "Only this project's owner can view its Mac dashboards.", http.StatusForbidden)
		return true
	}
	relative, ok := reportPreviewAllowedPath(r.URL.Query().Get("path"))
	if !ok {
		http.Error(w, "Choose a file in the dashboard data folders, or the project MEMORY.md or workflow.json.", http.StatusBadRequest)
		return true
	}
	args, _ := json.Marshal(map[string]string{"path": relative})
	result := api.callCrewMac(r, macProject, crewChatCall{Operation: "report_file", Args: args})
	if result.Status != http.StatusOK {
		log.Printf("[CREW_MAC_REPORT] event=file_failed project=%s path=%s status=%d reason=%q", macProject, relative, result.Status, crewChatRelayReason(result))
		status := result.Status
		if status < 400 || status >= 600 {
			status = http.StatusServiceUnavailable
		}
		http.Error(w, crewChatRelayReason(result), status)
		return true
	}
	var payload struct {
		ContentType string `json:"content_type"`
		BodyBase64  string `json:"body_base64"`
	}
	if err := json.Unmarshal(result.Body, &payload); err != nil || payload.BodyBase64 == "" {
		http.Error(w, "Could not decode Mac dashboard file.", http.StatusBadGateway)
		return true
	}
	raw, err := base64.StdEncoding.DecodeString(payload.BodyBase64)
	if err != nil {
		http.Error(w, "Could not decode Mac dashboard file.", http.StatusBadGateway)
		return true
	}
	contentType := strings.TrimSpace(payload.ContentType)
	if contentType == "" {
		contentType = http.DetectContentType(raw)
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(raw)
	return true
}

// --- Mac-side relay handlers (called from desktop_crew_chat.go inside the paired Mac app) ---

func (api *StreamingAPI) desktopCrewChatModels(ctx context.Context, claims *UserClaims, project string, call crewChatCall) crewChatResult {
	fail := func(status int, msg string) crewChatResult {
		body, _ := json.Marshal(map[string]string{"error": msg})
		return crewChatResult{ID: call.ID, Status: status, Body: body}
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/api/agent-profiles/work/chat-models?project_id="+url.QueryEscape(project), nil)
	req = mux.SetURLVars(req, map[string]string{"id": crewProfileID})
	capture := &internalResponseCapture{}
	api.handleAgentProfileChatModels(capture, req)
	if capture.status >= 300 {
		return crewChatResult{ID: call.ID, Status: capture.status, Body: append(json.RawMessage(nil), capture.body.Bytes()...)}
	}
	var body map[string]any
	if err := json.Unmarshal(capture.body.Bytes(), &body); err != nil {
		return fail(http.StatusInternalServerError, "Could not read chat models on your Mac.")
	}

	// Attach the Mac's non-secret model catalog (options, sanitized accounts, provider manifest) so mobile can pick
	// CLI, model, and reasoning effort directly without extra round trips.
	macModels := map[string]any{}
	if api.agentProfiles != nil {
		if resolved, err := api.agentProfiles.Resolve(crewProfileID, 0, claims.UserID); err == nil {
			macModels["options"] = resolved.Runtime.ProviderOptions
		}
	}
	workspacePath := ""
	if roots, err := api.crewSyncRoots(ctx, claims, project); err == nil {
		workspacePath = roots.Virtual
	}
	connURL := "http://localhost/api/provider-connections?product=" + url.QueryEscape(crewProfileID)
	if workspacePath != "" {
		connURL += "&workspace_path=" + url.QueryEscape(workspacePath)
	}
	connReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, connURL, nil)
	connCap := &internalResponseCapture{}
	api.handleProviderConnections(connCap, connReq)
	if connCap.status < 300 {
		var connResp struct {
			Connections json.RawMessage `json:"connections"`
		}
		if json.Unmarshal(connCap.body.Bytes(), &connResp) == nil && len(connResp.Connections) > 0 {
			macModels["accounts"] = connResp.Connections
		} else {
			var rawAccounts json.RawMessage
			if json.Unmarshal(connCap.body.Bytes(), &rawAccounts) == nil {
				macModels["accounts"] = rawAccounts
			}
		}
	}
	manifestReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/api/llm-config/providers", nil)
	manifestCap := &internalResponseCapture{}
	api.handleGetProviderManifest(manifestCap, manifestReq)
	if manifestCap.status < 300 {
		var manifestResp struct {
			Providers json.RawMessage `json:"providers"`
		}
		if json.Unmarshal(manifestCap.body.Bytes(), &manifestResp) == nil && len(manifestResp.Providers) > 0 {
			macModels["provider_manifest"] = manifestResp.Providers
		}
	}
	body["mac_project_id"] = project
	body["mac_models"] = macModels
	encoded, _ := json.Marshal(body)
	return crewChatResult{ID: call.ID, Status: http.StatusOK, Body: encoded}
}

func (api *StreamingAPI) desktopCrewSetChatModel(ctx context.Context, project string, call crewChatCall) crewChatResult {
	fail := func(status int, msg string) crewChatResult {
		body, _ := json.Marshal(map[string]string{"error": msg})
		return crewChatResult{ID: call.ID, Status: status, Body: body}
	}
	var input struct {
		AgentProfileChatModel
		TabID string `json:"tab_id,omitempty"`
	}
	if err := json.Unmarshal(call.Args, &input); err != nil {
		return fail(http.StatusBadRequest, "Invalid model selection.")
	}
	if input.TabID == macDefaultTab {
		input.ConversationKey = project
	} else if input.TabID != "" && crewMacTabID(input.TabID) {
		input.ConversationKey = project + codeChatSideMarker + input.TabID
	}
	payload, _ := json.Marshal(struct {
		ProjectID string `json:"project_id"`
		AgentProfileChatModel
	}{ProjectID: project, AgentProfileChatModel: input.AgentProfileChatModel})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/api/agent-profiles/work/chat-models", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req = mux.SetURLVars(req, map[string]string{"id": crewProfileID})
	capture := &internalResponseCapture{}
	api.handleAgentProfileChatModels(capture, req)
	status := capture.status
	if status == 0 {
		status = http.StatusOK
	}
	if status < 300 {
		var resp map[string]any
		if json.Unmarshal(capture.body.Bytes(), &resp) == nil && resp != nil {
			resp["mac_project_id"] = project
			if encoded, err := json.Marshal(resp); err == nil {
				return crewChatResult{ID: call.ID, Status: status, Body: encoded}
			}
		}
	}
	return crewChatResult{ID: call.ID, Status: status, Body: append(json.RawMessage(nil), capture.body.Bytes()...)}
}

func (api *StreamingAPI) desktopCrewChatContext(ctx context.Context, claims *UserClaims, profile agentprofiles.Profile, project string, call crewChatCall, write bool) crewChatResult {
	fail := func(status int, msg string) crewChatResult {
		body, _ := json.Marshal(map[string]string{"error": msg})
		return crewChatResult{ID: call.ID, Status: status, Body: body}
	}
	convID := strings.TrimSpace(call.ConversationID)
	if convID == "" {
		return fail(http.StatusNotFound, "Only this chat's owner can see its context options.")
	}
	tabs, status := desktopCrewOwnTabs(ctx, claims, profile, project)
	if status != 0 {
		return fail(status, "This chat is unavailable on your Mac.")
	}
	sessionID := ""
	for _, tab := range tabs {
		if tab.Record.ConversationID == convID {
			sessionID = tab.Record.SessionID
			break
		}
	}
	if sessionID == "" {
		return fail(http.StatusNotFound, "Only this chat's owner can see its context options.")
	}
	if !write {
		tab, found := chatContextTabForSession(ctx, claims.UserID, sessionID)
		if !found {
			return fail(http.StatusNotFound, "Only this chat's owner can see its context options.")
		}
		data, _ := json.Marshal(map[string]any{"context": api.chatContextViewFor(ctx, claims.UserID, tab)})
		return crewChatResult{ID: call.ID, Status: http.StatusOK, Body: data}
	}
	var input chatContextRequest
	if err := json.Unmarshal(call.Args, &input); err != nil {
		return fail(http.StatusBadRequest, "send the chat's session_id and what to change")
	}
	input.SessionID = sessionID
	applyStatus, out := api.applyChatContext(ctx, claims.UserID, input, false)
	data, _ := json.Marshal(out)
	return crewChatResult{ID: call.ID, Status: applyStatus, Body: data}
}

func (api *StreamingAPI) desktopCrewProviderModels(ctx context.Context, claims *UserClaims, project string, call crewChatCall) crewChatResult {
	fail := func(status int, msg string) crewChatResult {
		body, _ := json.Marshal(map[string]string{"error": msg})
		return crewChatResult{ID: call.ID, Status: status, Body: body}
	}
	var in struct {
		Provider      string `json:"provider"`
		Latest        bool   `json:"latest"`
		Full          bool   `json:"full"`
		AvailableOnly bool   `json:"available_only"`
		ConnectionID  string `json:"connection_id"`
		Product       string `json:"product"`
	}
	if err := json.Unmarshal(call.Args, &in); err != nil || strings.TrimSpace(in.Provider) == "" {
		return fail(http.StatusBadRequest, "provider is required")
	}
	q := url.Values{}
	if in.Latest {
		q.Set("latest", "true")
	}
	if in.Full {
		q.Set("full", "true")
	}
	if in.AvailableOnly {
		q.Set("available_only", "true")
	}
	if strings.TrimSpace(in.ConnectionID) != "" {
		q.Set("connection_id", strings.TrimSpace(in.ConnectionID))
	}
	if strings.TrimSpace(in.Product) != "" {
		q.Set("product", strings.TrimSpace(in.Product))
	}
	if roots, err := api.crewSyncRoots(ctx, claims, project); err == nil && roots.Virtual != "" {
		q.Set("workspace_path", roots.Virtual)
	}
	target := "http://localhost/api/llm-config/providers/" + url.PathEscape(strings.TrimSpace(in.Provider)) + "/models"
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	req = mux.SetURLVars(req, map[string]string{"provider": strings.TrimSpace(in.Provider)})
	capture := &internalResponseCapture{}
	api.handleGetProviderModels(capture, req)
	status := capture.status
	if status == 0 {
		status = http.StatusOK
	}
	if status >= 300 {
		msg := strings.TrimSpace(capture.body.String())
		if msg == "" {
			msg = "Could not load models on your Mac."
		}
		return fail(status, msg)
	}
	return crewChatResult{ID: call.ID, Status: http.StatusOK, Body: append(json.RawMessage(nil), capture.body.Bytes()...)}
}

func (api *StreamingAPI) desktopCrewDashboardByCode(ctx context.Context, project string, call crewChatCall) crewChatResult {
	fail := func(status int, msg string) crewChatResult {
		body, _ := json.Marshal(map[string]string{"error": msg})
		return crewChatResult{ID: call.ID, Status: status, Body: body}
	}
	var in struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(call.Args, &in); err != nil || !validDashboardShortCode(strings.TrimSpace(in.Code)) {
		return fail(http.StatusNotFound, "dashboard unavailable")
	}
	code := strings.TrimSpace(in.Code)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/api/dashboards/by-code/"+url.PathEscape(code), nil)
	req = mux.SetURLVars(req, map[string]string{"code": code})
	capture := &internalResponseCapture{}
	api.handleDashboardByCode(capture, req)
	status := capture.status
	if status == 0 {
		status = http.StatusOK
	}
	if status >= 300 {
		return crewChatResult{ID: call.ID, Status: status, Body: append(json.RawMessage(nil), capture.body.Bytes()...)}
	}
	var resolved struct {
		ProjectID string `json:"project_id"`
	}
	if err := json.Unmarshal(capture.body.Bytes(), &resolved); err != nil {
		return fail(http.StatusNotFound, "dashboard unavailable")
	}
	// Only dashboards belonging to this paired Mac project may be resolved through its relay.
	if resolved.ProjectID != "" && resolved.ProjectID != project {
		log.Printf("[CREW_MAC_REPORT] event=mac_by_code_refused project=%s target_project=%s code=%s reason=project_mismatch", project, resolved.ProjectID, code)
		return fail(http.StatusNotFound, "dashboard unavailable")
	}
	return crewChatResult{ID: call.ID, Status: http.StatusOK, Body: append(json.RawMessage(nil), capture.body.Bytes()...)}
}

func (api *StreamingAPI) desktopCrewReportFile(ctx context.Context, claims *UserClaims, project string, call crewChatCall) crewChatResult {
	fail := func(status int, msg string) crewChatResult {
		body, _ := json.Marshal(map[string]string{"error": msg})
		return crewChatResult{ID: call.ID, Status: status, Body: body}
	}
	var in struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(call.Args, &in); err != nil {
		return fail(http.StatusBadRequest, "path is required")
	}
	relative, ok := reportPreviewAllowedPath(in.Path)
	if !ok {
		return fail(http.StatusBadRequest, "Choose a file in the dashboard data folders.")
	}
	roots, err := api.crewSyncRoots(ctx, claims, project)
	if err != nil || strings.TrimSpace(roots.Virtual) == "" {
		return fail(http.StatusNotFound, "The local project is unavailable.")
	}
	q := url.Values{}
	q.Set("workspace", roots.Virtual)
	q.Set("path", relative)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/api/workflow/report-preview/file?"+q.Encode(), nil)
	capture := &internalResponseCapture{}
	api.handleReportPreviewFile(capture, req)
	status := capture.status
	if status == 0 {
		status = http.StatusOK
	}
	if status >= 300 {
		msg := strings.TrimSpace(capture.body.String())
		if msg == "" {
			msg = "Dashboard file unavailable on your Mac."
		}
		return fail(status, msg)
	}
	raw, _ := io.ReadAll(io.LimitReader(&capture.body, crewMacMaxReportBytes+1))
	if len(raw) > crewMacMaxReportBytes {
		return fail(http.StatusRequestEntityTooLarge, "This dashboard page is too large to stream over Remote Control.")
	}
	contentType := ""
	if capture.header != nil {
		contentType = capture.header.Get("Content-Type")
	}
	encoded, _ := json.Marshal(map[string]string{
		"content_type": contentType,
		"body_base64":  base64.StdEncoding.EncodeToString(raw),
	})
	return crewChatResult{ID: call.ID, Status: http.StatusOK, Body: encoded}
}
