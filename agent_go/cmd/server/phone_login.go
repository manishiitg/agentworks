package server

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

const (
	phoneLoginCodeExpiration  = 2 * time.Minute
	phoneLoginStatusRetention = 3 * time.Minute
	phoneLoginMaxCodesPerUser = 8
	phoneLoginMaxTotalCodes   = 10000
)

type phoneLoginCreateRequest struct {
	ReturnTo string `json:"return_to,omitempty"`
}

type phoneLoginCreateResponse struct {
	CodeID     string `json:"code_id"`
	LoginURL   string `json:"login_url"`
	ReturnTo   string `json:"return_to"`
	ExpiresAt  string `json:"expires_at"`
	TTLSeconds int    `json:"ttl_seconds"`
	Username   string `json:"username,omitempty"`
}

type phoneLoginStatusResponse struct {
	CodeID string `json:"code_id"`
	Status string `json:"status"` // "pending" | "redeemed" | "revoked" | "expired"
}

type phoneLoginExchangeRequest struct {
	Code string `json:"code"`
}

type phoneLoginEntry struct {
	CodeID       string
	Code         string
	User         UserClaims
	ReturnTo     string
	CreatedAt    time.Time
	ExpiresAt    time.Time
	DirectRemote bool
	DirectMethod string
}

type phoneLoginStatusRecord struct {
	CodeID    string
	UserID    string
	Code      string // cleared once no longer pending
	Status    string
	ExpiresAt time.Time
	RetainTo  time.Time
}

type phoneLoginStore struct {
	mu       sync.Mutex
	byCode   map[string]*phoneLoginEntry
	byCodeID map[string]*phoneLoginStatusRecord
	now      func() time.Time
	ttl      time.Duration
}

func newPhoneLoginStore() *phoneLoginStore {
	return &phoneLoginStore{
		byCode:   make(map[string]*phoneLoginEntry),
		byCodeID: make(map[string]*phoneLoginStatusRecord),
		now:      time.Now,
		ttl:      phoneLoginCodeExpiration,
	}
}

var (
	phoneLogins       = newPhoneLoginStore()
	phoneLoginLimiter = &loginRateLimiter{
		failures: map[string]*loginFailures{},
		limit:    10,
		window:   10 * time.Minute,
		lockout:  10 * time.Minute,
		now:      time.Now,
	}
)

func init() {
	go cleanupExpiredPhoneLoginCodes()
}

func cleanupExpiredPhoneLoginCodes() {
	ticker := time.NewTicker(1 * time.Minute)
	for range ticker.C {
		phoneLogins.cleanup()
	}
}

func randomPhoneLoginToken(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func validPhoneLoginCodeID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func (s *phoneLoginStore) cleanupLocked(now time.Time) {
	for code, entry := range s.byCode {
		if now.After(entry.ExpiresAt) {
			delete(s.byCode, code)
			if statusRec, ok := s.byCodeID[entry.CodeID]; ok && statusRec.Status == "pending" {
				statusRec.Status = "expired"
				statusRec.Code = ""
			}
		}
	}
	for id, rec := range s.byCodeID {
		if rec.Status == "pending" && now.After(rec.ExpiresAt) {
			delete(s.byCode, rec.Code)
			rec.Status = "expired"
			rec.Code = ""
		}
		if now.After(rec.RetainTo) {
			if rec.Code != "" {
				delete(s.byCode, rec.Code)
			}
			delete(s.byCodeID, id)
		}
	}
}

func (s *phoneLoginStore) cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(s.now())
}

func (s *phoneLoginStore) create(user *UserClaims, returnTo string) (*phoneLoginEntry, error) {
	return s.createWithOptions(user, returnTo, false, "")
}

func (s *phoneLoginStore) createDirect(user *UserClaims, returnTo, method string) (*phoneLoginEntry, error) {
	return s.createWithOptions(user, returnTo, true, method)
}

func (s *phoneLoginStore) createWithOptions(user *UserClaims, returnTo string, directRemote bool, directMethod string) (*phoneLoginEntry, error) {
	code, err := randomPhoneLoginToken(32)
	if err != nil {
		return nil, err
	}
	codeID, err := randomPhoneLoginToken(16)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.cleanupLocked(now)

	// Cap active pending codes per user by evicting the oldest pending code(s).
	for {
		var oldest *phoneLoginEntry
		count := 0
		for _, existing := range s.byCode {
			if existing.User.UserID == user.UserID {
				count++
				if oldest == nil || existing.CreatedAt.Before(oldest.CreatedAt) {
					oldest = existing
				}
			}
		}
		if count < phoneLoginMaxCodesPerUser || oldest == nil {
			break
		}
		delete(s.byCode, oldest.Code)
		if rec, ok := s.byCodeID[oldest.CodeID]; ok && rec.Status == "pending" {
			rec.Status = "revoked"
			rec.Code = ""
		}
	}

	if len(s.byCode) >= phoneLoginMaxTotalCodes {
		return nil, fmt.Errorf("too many active phone login codes")
	}

	expiresAt := now.Add(s.ttl)
	entry := &phoneLoginEntry{
		CodeID:       codeID,
		Code:         code,
		User:         *user,
		ReturnTo:     returnTo,
		CreatedAt:    now,
		ExpiresAt:    expiresAt,
		DirectRemote: directRemote,
		DirectMethod: directMethod,
	}
	s.byCode[code] = entry
	s.byCodeID[codeID] = &phoneLoginStatusRecord{
		CodeID:    codeID,
		UserID:    user.UserID,
		Code:      code,
		Status:    "pending",
		ExpiresAt: expiresAt,
		RetainTo:  expiresAt.Add(phoneLoginStatusRetention),
	}
	return entry, nil
}

// consume atomically removes the code on first touch.
func (s *phoneLoginStore) consume(code string) (*phoneLoginEntry, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	entry, ok := s.byCode[code]
	if !ok {
		return nil, "missing_or_used"
	}
	delete(s.byCode, code)
	if now.After(entry.ExpiresAt) {
		if rec, ok := s.byCodeID[entry.CodeID]; ok {
			rec.Status = "expired"
			rec.Code = ""
		}
		return nil, "expired"
	}
	if rec, ok := s.byCodeID[entry.CodeID]; ok {
		rec.Status = "redeemed"
		rec.Code = ""
		rec.RetainTo = now.Add(phoneLoginStatusRetention)
	}
	return entry, ""
}

func (s *phoneLoginStore) revoke(userID, codeID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	rec, ok := s.byCodeID[codeID]
	if !ok || rec.UserID != userID {
		return false
	}
	if rec.Status != "pending" {
		return false
	}
	if rec.Code != "" {
		delete(s.byCode, rec.Code)
		rec.Code = ""
	}
	if now.After(rec.ExpiresAt) {
		rec.Status = "expired"
		return false
	}
	rec.Status = "revoked"
	rec.RetainTo = now.Add(phoneLoginStatusRetention)
	return true
}

func (s *phoneLoginStore) status(userID, codeID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	rec, ok := s.byCodeID[codeID]
	if !ok || rec.UserID != userID {
		return "expired"
	}
	if rec.Status == "pending" && now.After(rec.ExpiresAt) {
		if rec.Code != "" {
			delete(s.byCode, rec.Code)
			rec.Code = ""
		}
		rec.Status = "expired"
	}
	return rec.Status
}

// handlePhoneLoginCreate mints a short-lived, single-use phone sign-in QR link
// carrying the one-time code strictly in the URL #fragment.
func (api *StreamingAPI) handlePhoneLoginCreate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")

	user := GetUserFromContext(r.Context())
	if user == nil || user.AccessToken != nil || !plainSessionClaims(user) {
		reason := "unauthenticated"
		userID := ""
		if user != nil {
			userID = user.UserID
			if user.AccessToken != nil {
				reason = "access_token_not_allowed"
			} else {
				reason = "scoped_session_not_allowed"
			}
		}
		log.Printf("[AUTH_PHONE] event=refused op=create user_id=%q reason=%s", userID, reason)
		http.Error(w, `{"error":"Interactive sign-in required"}`, http.StatusUnauthorized)
		return
	}
	if directoryUserIsDisabled(user) {
		log.Printf("[AUTH_PHONE] event=refused op=create user_id=%q reason=user_disabled", user.UserID)
		http.Error(w, `{"error":"This account is disabled"}`, http.StatusForbidden)
		return
	}

	var req phoneLoginCreateRequest
	if r.Body != nil {
		body, err := io.ReadAll(io.LimitReader(r.Body, 8192))
		if err != nil {
			http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
			return
		}
		if len(bytes.TrimSpace(body)) > 0 {
			dec := json.NewDecoder(bytes.NewReader(body))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil {
				http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
				return
			}
		}
	}

	returnTo := "/"
	if strings.TrimSpace(req.ReturnTo) != "" {
		safe := safeProductAuthReturn(strings.TrimSpace(req.ReturnTo))
		if safe == "" {
			log.Printf("[AUTH_PHONE] event=refused op=create user_id=%q reason=invalid_return_to", user.UserID)
			http.Error(w, `{"error":"Invalid return destination"}`, http.StatusBadRequest)
			return
		}
		returnTo = safe
	}

	entry, err := phoneLogins.create(user, returnTo)
	if err != nil {
		log.Printf("[AUTH_PHONE] event=refused op=create user_id=%q reason=store_error err=%v", user.UserID, err)
		http.Error(w, `{"error":"Could not generate sign-in QR code"}`, http.StatusServiceUnavailable)
		return
	}

	baseURL := getBaseURL(r)
	loginURL := baseURL + "/auth/phone#" + entry.Code
	ttlSeconds := int(phoneLogins.ttl.Seconds())
	if ttlSeconds <= 0 {
		ttlSeconds = int(phoneLoginCodeExpiration.Seconds())
	}

	log.Printf("[AUTH_PHONE] event=issued user_id=%q code_id=%s return_to=%q ttl_s=%d", user.UserID, entry.CodeID, returnTo, ttlSeconds)
	_ = json.NewEncoder(w).Encode(phoneLoginCreateResponse{
		CodeID:     entry.CodeID,
		LoginURL:   loginURL,
		ReturnTo:   returnTo,
		ExpiresAt:  entry.ExpiresAt.UTC().Format(time.RFC3339),
		TTLSeconds: ttlSeconds,
		Username:   user.Username,
	})
}

// handlePhoneLoginCode handles status polling (GET) and explicit revocation (DELETE)
// for a previously issued phone login QR code owned by the caller.
func (api *StreamingAPI) handlePhoneLoginCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")

	user := GetUserFromContext(r.Context())
	if user == nil || user.AccessToken != nil || !plainSessionClaims(user) {
		http.Error(w, `{"error":"Interactive sign-in required"}`, http.StatusUnauthorized)
		return
	}
	codeID := mux.Vars(r)["code_id"]
	if !validPhoneLoginCodeID(codeID) {
		http.Error(w, `{"error":"Invalid code id"}`, http.StatusBadRequest)
		return
	}

	if r.Method == http.MethodDelete {
		revoked := phoneLogins.revoke(user.UserID, codeID)
		if revoked {
			log.Printf("[AUTH_PHONE] event=revoked user_id=%q code_id=%s", user.UserID, codeID)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	status := phoneLogins.status(user.UserID, codeID)
	_ = json.NewEncoder(w).Encode(phoneLoginStatusResponse{
		CodeID: codeID,
		Status: status,
	})
}

// handlePhoneLoginExchange exchanges a single-use phone QR code for a normal browser JWT.
// Public allowlisted endpoint; rate-limited per client IP.
func (api *StreamingAPI) handlePhoneLoginExchange(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")

	clientIP := clientIPOf(r)
	if !phoneLoginLimiter.allow(clientIP) {
		log.Printf("[AUTH_PHONE] event=refused op=exchange reason=rate_limited")
		http.Error(w, `{"error":"Too many sign-in attempts. Try again later."}`, http.StatusTooManyRequests)
		return
	}

	var req phoneLoginExchangeRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		phoneLoginLimiter.fail(clientIP)
		log.Printf("[AUTH_PHONE] event=refused op=exchange reason=invalid_body")
		http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
		return
	}

	code := strings.TrimSpace(req.Code)
	if len(code) < 16 || len(code) > 128 {
		phoneLoginLimiter.fail(clientIP)
		log.Printf("[AUTH_PHONE] event=refused op=exchange reason=invalid_code_format")
		http.Error(w, `{"error":"This QR code expired or was already used."}`, http.StatusUnauthorized)
		return
	}

	entry, failReason := phoneLogins.consume(code)
	if entry == nil {
		phoneLoginLimiter.fail(clientIP)
		log.Printf("[AUTH_PHONE] event=refused op=exchange reason=%s", failReason)
		http.Error(w, `{"error":"This QR code expired or was already used."}`, http.StatusUnauthorized)
		return
	}

	user := entry.User
	if directoryUserIsDisabled(&user) {
		log.Printf("[AUTH_PHONE] event=refused op=exchange user_id=%q code_id=%s reason=user_disabled", user.UserID, entry.CodeID)
		http.Error(w, `{"error":"This account is disabled"}`, http.StatusForbidden)
		return
	}

	sessionID := uuid.NewString()
	token, err := generateSessionJWT(user.UserID, user.Username, user.Email, user.Provider, sessionID)
	if err != nil {
		log.Printf("[AUTH_PHONE] event=refused op=exchange user_id=%q code_id=%s reason=token_error err=%v", user.UserID, entry.CodeID, err)
		http.Error(w, `{"error":"Failed to complete sign-in"}`, http.StatusInternalServerError)
		return
	}

	if entry.DirectRemote {
		directRemote.recordDevice(sessionID, r.UserAgent(), entry.DirectMethod)
		directRemote.mu.Lock()
		delete(directRemote.pendingCodeIDs, entry.CodeID)
		directRemote.mu.Unlock()
	}

	phoneLoginLimiter.reset(clientIP)
	log.Printf("[AUTH_PHONE] event=exchanged user_id=%q code_id=%s return_to=%q", user.UserID, entry.CodeID, entry.ReturnTo)
	_ = json.NewEncoder(w).Encode(AuthResponse{
		Token:    token,
		ReturnTo: entry.ReturnTo,
		User: userInfoWithWorkflowPermissions(UserInfo{
			ID:       user.UserID,
			Username: user.Username,
			Email:    user.Email,
			Provider: user.Provider,
		}),
	})
}

// handleDesktopPhoneLogin proxies Mac-app phone QR creation/status/revocation
// to the paired server using the owner's saved server session token so the
// remote JWT never enters the Mac renderer.
func (api *StreamingAPI) handleDesktopPhoneLogin(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")

	owner := GetUserFromContext(r.Context()).UserID
	connID := mux.Vars(r)["connection"]
	c, err := desktopConnectionFor(owner, connID)
	if err != nil || strings.TrimSpace(c.Server) == "" || strings.TrimSpace(c.Token) == "" {
		log.Printf("[CREW_CONNECTION] event=phone_login_proxy connection=%q op=%s reason=connection_not_found", connID, r.Method)
		http.Error(w, `{"error":"Connected server not found. Sign in to the server and try again."}`, http.StatusNotFound)
		return
	}

	codeID := mux.Vars(r)["code_id"]
	remotePath := "/api/auth/phone/code"
	op := "create"
	var bodyReader io.Reader

	switch r.Method {
	case http.MethodPost:
		raw, readErr := io.ReadAll(io.LimitReader(r.Body, 8192))
		if readErr != nil {
			http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
			return
		}
		bodyReader = bytes.NewReader(raw)
	case http.MethodGet:
		op = "status"
		if !validPhoneLoginCodeID(codeID) {
			http.Error(w, `{"error":"Invalid code id"}`, http.StatusBadRequest)
			return
		}
		remotePath = "/api/auth/phone/code/" + codeID
	case http.MethodDelete:
		op = "revoke"
		if !validPhoneLoginCodeID(codeID) {
			http.Error(w, `{"error":"Invalid code id"}`, http.StatusBadRequest)
			return
		}
		remotePath = "/api/auth/phone/code/" + codeID
	default:
		http.Error(w, `{"error":"Method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}

	targetURL := strings.TrimRight(c.Server, "/") + remotePath
	outReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, bodyReader)
	if err != nil {
		http.Error(w, `{"error":"Could not reach server"}`, http.StatusBadGateway)
		return
	}
	if r.Method == http.MethodPost {
		outReq.Header.Set("Content-Type", "application/json")
	}

	resp, err := desktopServerDo(desktopHTTPClient(), owner, c, outReq)
	if err != nil {
		log.Printf("[CREW_CONNECTION] event=phone_login_proxy connection=%q op=%s reason=upstream_unreachable err=%v", c.ID, op, err)
		http.Error(w, `{"error":"Could not reach the paired server."}`, http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		http.Error(w, `{"error":"Could not read server response"}`, http.StatusBadGateway)
		return
	}
	if op != "status" || resp.StatusCode >= 400 {
		log.Printf("[CREW_CONNECTION] event=phone_login_proxy connection=%q op=%s status=%d", c.ID, op, resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else if resp.StatusCode != http.StatusNoContent {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(resp.StatusCode)
	if resp.StatusCode != http.StatusNoContent {
		_, _ = w.Write(respBody)
	}
}
