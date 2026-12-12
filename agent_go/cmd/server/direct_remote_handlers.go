package server

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/mux"
)

// directRemoteLocalOnlyGate ensures only the local Mac app (never a remote phone
// over the tunnel or a server deployment) can control Direct Remote Control.
func directRemoteLocalOnlyGate(w http.ResponseWriter, r *http.Request) bool {
	if !IsLocalMode() {
		http.Error(w, `{"error":"Direct Remote Control is only available in the Mac app."}`, http.StatusNotFound)
		return false
	}
	if isDirectTunnelRequest(r) {
		log.Printf("[DIRECT_TUNNEL] event=refused path=%s reason=tunnel_cannot_manage_self", r.URL.Path)
		http.Error(w, `{"error":"Manage Remote Control directly on your Mac."}`, http.StatusForbidden)
		return false
	}
	user := GetUserFromContext(r.Context())
	if user == nil || user.AccessToken != nil || !plainSessionClaims(user) {
		http.Error(w, `{"error":"Local Mac sign-in required."}`, http.StatusUnauthorized)
		return false
	}
	return true
}

func (api *StreamingAPI) handleDirectRemoteStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !directRemoteLocalOnlyGate(w, r) {
		return
	}
	user := GetUserFromContext(r.Context())
	owner := ""
	if user != nil {
		owner = user.UserID
	}
	forceRefresh := r.URL.Query().Get("refresh") == "true"
	_ = json.NewEncoder(w).Encode(directRemote.StatusWithPlaces(r.Context(), api, owner, forceRefresh))
}

func (api *StreamingAPI) handleDirectRemoteServerRelay(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !directRemoteLocalOnlyGate(w, r) {
		return
	}
	var req directRemoteServerRelayRequest
	if r.Body == nil {
		http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8192))
	if err != nil || len(strings.TrimSpace(string(body))) == 0 {
		http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
		return
	}
	user := GetUserFromContext(r.Context())
	owner := ""
	if user != nil {
		owner = user.UserID
	}
	resp, code := directRemote.SetServerRelay(r.Context(), api, owner, req)
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(resp)
}

func (api *StreamingAPI) handleDirectRemoteStart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !directRemoteLocalOnlyGate(w, r) {
		return
	}
	var req directRemoteStartRequest
	if r.Body != nil {
		body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024))
		if err != nil {
			http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
				return
			}
		}
	}
	resp, code := directRemote.Start(r.Context(), req)
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(resp)
}

func (api *StreamingAPI) handleDirectRemoteStop(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !directRemoteLocalOnlyGate(w, r) {
		return
	}
	var req directRemoteStopRequest
	if r.Body != nil {
		body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err == nil && len(strings.TrimSpace(string(body))) > 0 {
			_ = json.Unmarshal(body, &req)
		}
	}
	_ = json.NewEncoder(w).Encode(directRemote.StopWithOptions(req.ClearProjects))
}

func (api *StreamingAPI) handleDirectRemoteProjects(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !directRemoteLocalOnlyGate(w, r) {
		return
	}
	var req directRemoteProjectsRequest
	if r.Body == nil {
		http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	if err != nil || len(strings.TrimSpace(string(body))) == 0 {
		http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
		return
	}
	resp, code := directRemote.SetAllowedProjects(req)
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(resp)
}

func (api *StreamingAPI) handleDirectRemoteQRCreate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	if !directRemoteLocalOnlyGate(w, r) {
		return
	}
	activeURL, method, ok := directRemote.ActiveURL()
	if !ok {
		http.Error(w, `{"error":"Turn on Remote Control first to generate a phone QR code."}`, http.StatusConflict)
		return
	}

	var req phoneLoginCreateRequest
	if r.Body != nil {
		body, err := io.ReadAll(io.LimitReader(r.Body, 8192))
		if err != nil {
			http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
				return
			}
		}
	}

	returnTo := "/"
	if strings.TrimSpace(req.ReturnTo) != "" {
		safe := safeProductAuthReturn(strings.TrimSpace(req.ReturnTo))
		if safe == "" {
			http.Error(w, `{"error":"Invalid return destination"}`, http.StatusBadRequest)
			return
		}
		returnTo = safe
	}
	if pid := directTunnelProjectIDFromReturnTo(returnTo); pid != "" && !directRemote.AllowsProject(pid) {
		log.Printf("[DIRECT_TUNNEL] event=qr_refused project=%s reason=project_not_allowed", pid)
		http.Error(w, `{"error":"Turn on Remote Control for this project before creating a phone QR code."}`, http.StatusForbidden)
		return
	}

	user := GetUserFromContext(r.Context())
	entry, err := phoneLogins.createDirect(user, returnTo, method)
	if err != nil {
		http.Error(w, `{"error":"Could not generate sign-in QR code"}`, http.StatusServiceUnavailable)
		return
	}

	directRemote.mu.Lock()
	directRemote.pendingCodeIDs[entry.CodeID] = user.UserID
	directRemote.mu.Unlock()

	ttlSeconds := int(phoneLogins.ttl.Seconds())
	if ttlSeconds <= 0 {
		ttlSeconds = int(phoneLoginCodeExpiration.Seconds())
	}
	loginURL := strings.TrimRight(activeURL, "/") + "/auth/phone#" + entry.Code
	log.Printf("[DIRECT_TUNNEL] event=qr_issued code_id=%s method=%s host=%s return_to=%q", entry.CodeID, method, hostOfURL(activeURL), returnTo)
	_ = json.NewEncoder(w).Encode(phoneLoginCreateResponse{
		CodeID:     entry.CodeID,
		LoginURL:   loginURL,
		ShortCode:  formatPhoneShortCode(entry.ShortCode),
		ReturnTo:   returnTo,
		ExpiresAt:  entry.ExpiresAt.UTC().Format(time.RFC3339),
		TTLSeconds: ttlSeconds,
		Username:   user.Username,
	})
}

func (api *StreamingAPI) handleDirectRemoteQRCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	if !directRemoteLocalOnlyGate(w, r) {
		return
	}
	user := GetUserFromContext(r.Context())
	codeID := mux.Vars(r)["code_id"]
	if !validPhoneLoginCodeID(codeID) {
		http.Error(w, `{"error":"Invalid code id"}`, http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodDelete {
		if phoneLogins.revoke(user.UserID, codeID) {
			log.Printf("[DIRECT_TUNNEL] event=qr_revoked code_id=%s", codeID)
		}
		directRemote.mu.Lock()
		delete(directRemote.pendingCodeIDs, codeID)
		directRemote.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	status := phoneLogins.status(user.UserID, codeID)
	_ = json.NewEncoder(w).Encode(phoneLoginStatusResponse{
		CodeID: codeID,
		Status: status,
	})
}

func (api *StreamingAPI) handleDirectRemoteRevokeDevice(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !directRemoteLocalOnlyGate(w, r) {
		return
	}
	sessionID := strings.TrimSpace(mux.Vars(r)["session_id"])
	if sessionID == "" {
		directRemote.revokeAllDevices()
	} else {
		directRemote.revokeDevice(sessionID)
	}
	_ = json.NewEncoder(w).Encode(directRemote.Status())
}
