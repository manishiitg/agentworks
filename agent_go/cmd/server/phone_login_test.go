package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
)

func resetPhoneLoginTestState(t *testing.T, clock *time.Time) {
	t.Helper()
	origStore := phoneLogins
	origLimiter := phoneLoginLimiter
	origShortLimiter := phoneShortCodeLimiter
	store := newPhoneLoginStore()
	if clock != nil {
		store.now = func() time.Time { return *clock }
	}
	phoneLogins = store
	phoneLoginLimiter = &loginRateLimiter{
		failures: map[string]*loginFailures{},
		limit:    10,
		window:   10 * time.Minute,
		lockout:  10 * time.Minute,
		now:      time.Now,
	}
	phoneShortCodeLimiter = &loginRateLimiter{
		failures: map[string]*loginFailures{},
		limit:    5,
		window:   10 * time.Minute,
		lockout:  10 * time.Minute,
		now:      time.Now,
	}
	t.Cleanup(func() {
		phoneLogins = origStore
		phoneLoginLimiter = origLimiter
		phoneShortCodeLimiter = origShortLimiter
	})
}

func TestPhoneLoginLifecycleSingleUseAndStatus(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_SECRET", "test-auth-secret-with-enough-entropy")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	resetPhoneLoginTestState(t, &now)

	api := &StreamingAPI{}
	router := mux.NewRouter()
	router.HandleFunc("/api/auth/phone/code", api.handlePhoneLoginCreate).Methods("POST")
	router.HandleFunc("/api/auth/phone/code/{code_id}", api.handlePhoneLoginCode).Methods("GET", "DELETE")
	router.HandleFunc("/api/auth/phone/exchange", api.handlePhoneLoginExchange).Methods("POST")
	handler := AuthMiddleware(router)

	userToken, err := GenerateJWTWithProvider("user-1", "alice", "alice@example.com", "simple")
	if err != nil {
		t.Fatalf("GenerateJWTWithProvider: %v", err)
	}

	createReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/code", strings.NewReader(`{"return_to":"/projects/crew-1?mobile_tab=needs"}`))
	createReq.Header.Set("Authorization", "Bearer "+userToken)
	createReq.Header.Set("Content-Type", "application/json")
	createRec := httptest.NewRecorder()
	handler.ServeHTTP(createRec, createReq)

	if createRec.Code != http.StatusOK {
		t.Fatalf("create status = %d, body = %s", createRec.Code, createRec.Body.String())
	}
	if got := createRec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}

	var created phoneLoginCreateResponse
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.CodeID == "" || created.TTLSeconds != 120 {
		t.Fatalf("unexpected create response: %+v", created)
	}
	if len(created.ShortCode) != 9 || created.ShortCode[4] != '-' {
		t.Fatalf("short_code = %q, want XXXX-XXXX", created.ShortCode)
	}
	if _, ok := normalizePhoneShortCode(created.ShortCode); !ok {
		t.Fatalf("short_code %q failed normalization", created.ShortCode)
	}
	if created.ReturnTo != "/projects/crew-1?mobile_tab=needs" {
		t.Fatalf("return_to = %q, want /projects/crew-1?mobile_tab=needs", created.ReturnTo)
	}
	parts := strings.SplitN(created.LoginURL, "/auth/phone#", 2)
	if len(parts) != 2 || parts[1] == "" || strings.Contains(created.LoginURL, "?code=") {
		t.Fatalf("login_url must carry secret strictly in #fragment: %q", created.LoginURL)
	}
	secretCode := parts[1]

	// Status should start pending.
	statusReq := httptest.NewRequest(http.MethodGet, "https://app.example.com/api/auth/phone/code/"+created.CodeID, nil)
	statusReq.Header.Set("Authorization", "Bearer "+userToken)
	statusRec := httptest.NewRecorder()
	handler.ServeHTTP(statusRec, statusReq)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status check = %d %s", statusRec.Code, statusRec.Body.String())
	}
	var st phoneLoginStatusResponse
	if err := json.Unmarshal(statusRec.Body.Bytes(), &st); err != nil || st.Status != "pending" {
		t.Fatalf("status = %+v, err=%v; want pending", st, err)
	}

	// Unauthenticated phone exchanges the one-time code through AuthMiddleware.
	exchBody, _ := json.Marshal(phoneLoginExchangeRequest{Code: secretCode})
	exchReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/exchange", bytes.NewReader(exchBody))
	exchReq.RemoteAddr = "203.0.113.10:4444"
	exchRec := httptest.NewRecorder()
	handler.ServeHTTP(exchRec, exchReq)
	if exchRec.Code != http.StatusOK {
		t.Fatalf("exchange status = %d, body = %s", exchRec.Code, exchRec.Body.String())
	}
	var exchanged AuthResponse
	if err := json.Unmarshal(exchRec.Body.Bytes(), &exchanged); err != nil {
		t.Fatalf("decode exchange: %v", err)
	}
	if exchanged.Token == "" || exchanged.User.ID != "user-1" || exchanged.User.Username != "alice" {
		t.Fatalf("unexpected exchanged response: %+v", exchanged)
	}
	if exchanged.ReturnTo != "/projects/crew-1?mobile_tab=needs" {
		t.Fatalf("exchange return_to = %q", exchanged.ReturnTo)
	}

	// Verify the returned JWT is valid for user-1.
	claims := &UserClaims{}
	if _, err := jwt.ParseWithClaims(exchanged.Token, claims, func(*jwt.Token) (interface{}, error) { return GetAuthSecret(), nil }); err != nil || claims.UserID != "user-1" {
		t.Fatalf("minted JWT invalid: err=%v claims=%+v", err, claims)
	}

	// Status should now report redeemed.
	statusRec2 := httptest.NewRecorder()
	handler.ServeHTTP(statusRec2, statusReq)
	if err := json.Unmarshal(statusRec2.Body.Bytes(), &st); err != nil || st.Status != "redeemed" {
		t.Fatalf("status after exchange = %+v, want redeemed", st)
	}

	// Second exchange with same code must fail (single-use).
	replayReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/exchange", bytes.NewReader(exchBody))
	replayReq.RemoteAddr = "203.0.113.10:4445"
	replayRec := httptest.NewRecorder()
	handler.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("replay status = %d, want 401", replayRec.Code)
	}
}

func TestPhoneLoginExpiryAndRevocation(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_SECRET", "test-auth-secret-with-enough-entropy")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	resetPhoneLoginTestState(t, &now)

	api := &StreamingAPI{}
	router := mux.NewRouter()
	router.HandleFunc("/api/auth/phone/code", api.handlePhoneLoginCreate).Methods("POST")
	router.HandleFunc("/api/auth/phone/code/{code_id}", api.handlePhoneLoginCode).Methods("GET", "DELETE")
	router.HandleFunc("/api/auth/phone/exchange", api.handlePhoneLoginExchange).Methods("POST")
	handler := AuthMiddleware(router)

	aliceToken, _ := GenerateJWTWithProvider("alice-id", "alice", "", "simple")
	bobToken, _ := GenerateJWTWithProvider("bob-id", "bob", "", "simple")

	mint := func() (string, string) {
		req := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/code", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+aliceToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("mint failed: %d %s", rec.Code, rec.Body.String())
		}
		var out phoneLoginCreateResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.CodeID, strings.SplitN(out.LoginURL, "/auth/phone#", 2)[1]
	}

	// 1) Expiry after 2 minutes.
	expiredID, expiredCode := mint()
	now = now.Add(2*time.Minute + time.Second)

	stReq := httptest.NewRequest(http.MethodGet, "https://app.example.com/api/auth/phone/code/"+expiredID, nil)
	stReq.Header.Set("Authorization", "Bearer "+aliceToken)
	stRec := httptest.NewRecorder()
	handler.ServeHTTP(stRec, stReq)
	var st phoneLoginStatusResponse
	_ = json.Unmarshal(stRec.Body.Bytes(), &st)
	if st.Status != "expired" {
		t.Fatalf("expired status = %q, want expired", st.Status)
	}

	exchBody, _ := json.Marshal(phoneLoginExchangeRequest{Code: expiredCode})
	exchReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/exchange", bytes.NewReader(exchBody))
	exchReq.RemoteAddr = "203.0.113.11:4444"
	exchRec := httptest.NewRecorder()
	handler.ServeHTTP(exchRec, exchReq)
	if exchRec.Code != http.StatusUnauthorized {
		t.Fatalf("expired exchange status = %d, want 401", exchRec.Code)
	}

	// 2) Another user cannot revoke Alice's code; Alice can revoke it.
	revokedID, revokedCode := mint()
	bobDel := httptest.NewRequest(http.MethodDelete, "https://app.example.com/api/auth/phone/code/"+revokedID, nil)
	bobDel.Header.Set("Authorization", "Bearer "+bobToken)
	bobDelRec := httptest.NewRecorder()
	handler.ServeHTTP(bobDelRec, bobDel)
	if phoneLogins.status("alice-id", revokedID) != "pending" {
		t.Fatalf("other user revoked Alice's code")
	}

	aliceDel := httptest.NewRequest(http.MethodDelete, "https://app.example.com/api/auth/phone/code/"+revokedID, nil)
	aliceDel.Header.Set("Authorization", "Bearer "+aliceToken)
	aliceDelRec := httptest.NewRecorder()
	handler.ServeHTTP(aliceDelRec, aliceDel)
	if aliceDelRec.Code != http.StatusNoContent {
		t.Fatalf("owner revoke status = %d, want 204", aliceDelRec.Code)
	}
	if phoneLogins.status("alice-id", revokedID) != "revoked" {
		t.Fatalf("status after owner revoke = %q, want revoked", phoneLogins.status("alice-id", revokedID))
	}

	exchRevBody, _ := json.Marshal(phoneLoginExchangeRequest{Code: revokedCode})
	exchRevReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/exchange", bytes.NewReader(exchRevBody))
	exchRevReq.RemoteAddr = "203.0.113.11:4445"
	exchRevRec := httptest.NewRecorder()
	handler.ServeHTTP(exchRevRec, exchRevReq)
	if exchRevRec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked exchange status = %d, want 401", exchRevRec.Code)
	}
}

func TestPhoneLoginSecurityBoundaries(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_SECRET", "test-auth-secret-with-enough-entropy")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	resetPhoneLoginTestState(t, &now)

	api := &StreamingAPI{}

	// 1) Access token refused on create.
	patReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/code", strings.NewReader(`{}`))
	patReq = patReq.WithContext(context.WithValue(patReq.Context(), UserContextKey, &UserClaims{
		UserID:      "u1",
		Username:    "alice",
		AccessToken: &accesstokens.Token{ID: "pat-1"},
	}))
	patRec := httptest.NewRecorder()
	api.handlePhoneLoginCreate(patRec, patReq)
	if patRec.Code != http.StatusUnauthorized {
		t.Fatalf("PAT create status = %d, want 401", patRec.Code)
	}

	// 2) Scoped preview token refused on create.
	scopedReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/code", strings.NewReader(`{}`))
	scopedReq = scopedReq.WithContext(context.WithValue(scopedReq.Context(), UserContextKey, &UserClaims{
		UserID:   "u1",
		Username: "alice",
		Scope:    "report-preview",
	}))
	scopedRec := httptest.NewRecorder()
	api.handlePhoneLoginCreate(scopedRec, scopedReq)
	if scopedRec.Code != http.StatusUnauthorized {
		t.Fatalf("scoped create status = %d, want 401", scopedRec.Code)
	}

	// 3) Open redirect return_to refused.
	for _, bad := range []string{"https://evil.example/phish", "//evil.example", "/projects/../admin", "/login"} {
		badBody, _ := json.Marshal(phoneLoginCreateRequest{ReturnTo: bad})
		req := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/code", bytes.NewReader(badBody))
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: "u1", Username: "alice"}))
		rec := httptest.NewRecorder()
		api.handlePhoneLoginCreate(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("bad return_to %q status = %d, want 400", bad, rec.Code)
		}
	}

	// 4) Per-user active code cap evicts oldest pending code.
	var firstCode string
	for i := 0; i < phoneLoginMaxCodesPerUser+1; i++ {
		now = now.Add(time.Second)
		entry, err := phoneLogins.create(&UserClaims{UserID: "cap-user", Username: "cap"}, "/")
		if err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
		if i == 0 {
			firstCode = entry.Code
		}
	}
	if entry, _ := phoneLogins.consume(firstCode); entry != nil {
		t.Fatalf("oldest code should have been evicted once per-user cap was exceeded")
	}

	// 5) Rate limit locks out repeated bad guesses from the same IP.
	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/exchange", strings.NewReader(`{"code":"not-a-real-code-0123456789abcdef"}`))
		req.RemoteAddr = "198.51.100.42:9000"
		rec := httptest.NewRecorder()
		api.handlePhoneLoginExchange(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, rec.Code)
		}
	}
	lockedReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/exchange", strings.NewReader(`{"code":"not-a-real-code-0123456789abcdef"}`))
	lockedReq.RemoteAddr = "198.51.100.42:9001"
	lockedRec := httptest.NewRecorder()
	api.handlePhoneLoginExchange(lockedRec, lockedReq)
	if lockedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("11th attempt status = %d, want 429", lockedRec.Code)
	}

	// 6) Disabled directory user is refused both on create and on exchange.
	disabledDir, _ := json.Marshal(userDirectoryFile{Users: []UserRecord{
		{ID: "disabled-u", Username: "disabled-user", Disabled: true},
	}})
	withMemoryUserDirectory(t, string(disabledDir))

	disCreateReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/code", strings.NewReader(`{}`))
	disCreateReq = disCreateReq.WithContext(context.WithValue(disCreateReq.Context(), UserContextKey, &UserClaims{UserID: "disabled-u", Username: "disabled-user"}))
	disCreateRec := httptest.NewRecorder()
	api.handlePhoneLoginCreate(disCreateRec, disCreateReq)
	if disCreateRec.Code != http.StatusForbidden {
		t.Fatalf("disabled user create status = %d, want 403", disCreateRec.Code)
	}

	preIssued, err := phoneLogins.create(&UserClaims{UserID: "disabled-u", Username: "disabled-user"}, "/")
	if err != nil {
		t.Fatalf("create pre-issued entry: %v", err)
	}
	disExchBody, _ := json.Marshal(phoneLoginExchangeRequest{Code: preIssued.Code})
	disExchReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/exchange", bytes.NewReader(disExchBody))
	disExchReq.RemoteAddr = "198.51.100.43:9002"
	disExchRec := httptest.NewRecorder()
	api.handlePhoneLoginExchange(disExchRec, disExchReq)
	if disExchRec.Code != http.StatusForbidden {
		t.Fatalf("disabled user exchange status = %d, want 403", disExchRec.Code)
	}
}

func TestDesktopPhoneLoginProxyForwardsWithSavedToken(t *testing.T) {
	desktopTestEnvironment(t)
	owner := "mac-owner"
	var sawAuth, sawMethod, sawPath string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		sawMethod = r.Method
		sawPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(renewedTokenHeader, "renewed-remote-jwt")
		switch r.Method {
		case http.MethodPost:
			_, _ = io.WriteString(w, `{"code_id":"codeid_12345678","login_url":"https://remote.example/auth/phone#secret","return_to":"/projects/p1?mobile_tab=needs","expires_at":"2026-12-04T09:02:00Z","ttl_seconds":120,"username":"alice"}`)
		case http.MethodGet:
			_, _ = io.WriteString(w, `{"code_id":"codeid_12345678","status":"pending"}`)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer remote.Close()

	if err := writeDesktopConnections(owner, []desktopConnection{{ID: "saved", Server: remote.URL, Token: "remote-session"}}); err != nil {
		t.Fatal(err)
	}

	api := &StreamingAPI{}

	// POST create
	postReq := desktopTestRequest(http.MethodPost, "/api/desktop-connections/saved/phone-login", `{"return_to":"/projects/p1?mobile_tab=needs"}`, owner)
	postReq = mux.SetURLVars(postReq, map[string]string{"connection": "saved"})
	postRec := httptest.NewRecorder()
	api.handleDesktopPhoneLogin(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("proxy create status = %d %s", postRec.Code, postRec.Body.String())
	}
	if sawAuth != "Bearer remote-session" || sawMethod != http.MethodPost || sawPath != "/api/auth/phone/code" {
		t.Fatalf("unexpected upstream call: auth=%q method=%q path=%q", sawAuth, sawMethod, sawPath)
	}
	if postRec.Header().Get(renewedTokenHeader) != "" {
		t.Fatalf("renewed server token leaked to renderer")
	}

	// Saved connection should now hold renewed token.
	conn, err := desktopConnectionFor(owner, "saved")
	if err != nil || conn.Token != "renewed-remote-jwt" {
		t.Fatalf("renewed token not saved: conn=%+v err=%v", conn, err)
	}

	// GET status
	getReq := desktopTestRequest(http.MethodGet, "/api/desktop-connections/saved/phone-login/codeid_12345678", "", owner)
	getReq = mux.SetURLVars(getReq, map[string]string{"connection": "saved", "code_id": "codeid_12345678"})
	getRec := httptest.NewRecorder()
	api.handleDesktopPhoneLogin(getRec, getReq)
	if getRec.Code != http.StatusOK || sawPath != "/api/auth/phone/code/codeid_12345678" {
		t.Fatalf("proxy status failed: code=%d path=%q", getRec.Code, sawPath)
	}

	// DELETE revoke
	delReq := desktopTestRequest(http.MethodDelete, "/api/desktop-connections/saved/phone-login/codeid_12345678", "", owner)
	delReq = mux.SetURLVars(delReq, map[string]string{"connection": "saved", "code_id": "codeid_12345678"})
	delRec := httptest.NewRecorder()
	api.handleDesktopPhoneLogin(delRec, delReq)
	if delRec.Code != http.StatusNoContent || sawMethod != http.MethodDelete {
		t.Fatalf("proxy revoke failed: code=%d method=%q", delRec.Code, sawMethod)
	}

	// Invalid code_id rejected before upstream call.
	badReq := desktopTestRequest(http.MethodDelete, "/api/desktop-connections/saved/phone-login/..%2Fbad", "", owner)
	badReq = mux.SetURLVars(badReq, map[string]string{"connection": "saved", "code_id": "../bad"})
	badRec := httptest.NewRecorder()
	api.handleDesktopPhoneLogin(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid code_id status = %d, want 400", badRec.Code)
	}
}

func TestPhoneLoginShortCodeExchangeMutualInvalidationAndRateLimit(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_SECRET", "test-auth-secret-with-enough-entropy")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	resetPhoneLoginTestState(t, &now)

	api := &StreamingAPI{}
	router := mux.NewRouter()
	router.HandleFunc("/api/auth/phone/code", api.handlePhoneLoginCreate).Methods("POST")
	router.HandleFunc("/api/auth/phone/code/{code_id}", api.handlePhoneLoginCode).Methods("GET", "DELETE")
	router.HandleFunc("/api/auth/phone/exchange", api.handlePhoneLoginExchange).Methods("POST")
	handler := AuthMiddleware(router)

	aliceToken, err := GenerateJWTWithProvider("alice-short", "alice", "alice@example.com", "simple")
	if err != nil {
		t.Fatalf("GenerateJWTWithProvider: %v", err)
	}

	mint := func(returnTo string) phoneLoginCreateResponse {
		body, _ := json.Marshal(phoneLoginCreateRequest{ReturnTo: returnTo})
		req := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/code", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+aliceToken)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("mint failed: %d %s", rec.Code, rec.Body.String())
		}
		var out phoneLoginCreateResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode mint: %v", err)
		}
		return out
	}

	// 1) Redeem using lowercase + space-separated short code -> valid JWT and invalidates QR token.
	first := mint("/projects/crew-9?mobile_tab=needs")
	firstQRSecret := strings.SplitN(first.LoginURL, "/auth/phone#", 2)[1]
	spacedLower := " " + strings.ToLower(strings.ReplaceAll(first.ShortCode, "-", " ")) + " "
	exchBody, _ := json.Marshal(phoneLoginExchangeRequest{Code: spacedLower})
	exchReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/exchange", bytes.NewReader(exchBody))
	exchReq.RemoteAddr = "203.0.113.50:4000"
	exchRec := httptest.NewRecorder()
	handler.ServeHTTP(exchRec, exchReq)
	if exchRec.Code != http.StatusOK {
		t.Fatalf("short code exchange status = %d, body = %s", exchRec.Code, exchRec.Body.String())
	}
	var authResp AuthResponse
	if err := json.Unmarshal(exchRec.Body.Bytes(), &authResp); err != nil {
		t.Fatalf("decode short code exchange: %v", err)
	}
	if authResp.Token == "" || authResp.User.ID != "alice-short" || authResp.ReturnTo != "/projects/crew-9?mobile_tab=needs" {
		t.Fatalf("unexpected short code auth response: %+v", authResp)
	}
	if got := phoneLogins.status("alice-short", first.CodeID); got != "redeemed" {
		t.Fatalf("status after short code exchange = %q, want redeemed", got)
	}

	// Paired QR secret must now be rejected.
	qrReplayBody, _ := json.Marshal(phoneLoginExchangeRequest{Code: firstQRSecret})
	qrReplayReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/exchange", bytes.NewReader(qrReplayBody))
	qrReplayReq.RemoteAddr = "203.0.113.51:4001"
	qrReplayRec := httptest.NewRecorder()
	handler.ServeHTTP(qrReplayRec, qrReplayReq)
	if qrReplayRec.Code != http.StatusUnauthorized {
		t.Fatalf("QR replay after short code status = %d, want 401", qrReplayRec.Code)
	}

	// 2) Redeem QR token -> paired short code must now be rejected.
	second := mint("/")
	secondQRSecret := strings.SplitN(second.LoginURL, "/auth/phone#", 2)[1]
	qrBody, _ := json.Marshal(phoneLoginExchangeRequest{Code: secondQRSecret})
	qrReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/exchange", bytes.NewReader(qrBody))
	qrReq.RemoteAddr = "203.0.113.52:4002"
	qrRec := httptest.NewRecorder()
	handler.ServeHTTP(qrRec, qrReq)
	if qrRec.Code != http.StatusOK {
		t.Fatalf("QR exchange status = %d, want 200", qrRec.Code)
	}
	shortReplayBody, _ := json.Marshal(phoneLoginExchangeRequest{Code: second.ShortCode})
	shortReplayReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/exchange", bytes.NewReader(shortReplayBody))
	shortReplayReq.RemoteAddr = "203.0.113.53:4003"
	shortReplayRec := httptest.NewRecorder()
	handler.ServeHTTP(shortReplayRec, shortReplayReq)
	if shortReplayRec.Code != http.StatusUnauthorized {
		t.Fatalf("short code replay after QR status = %d, want 401", shortReplayRec.Code)
	}

	// 3) Revocation removes the short code as well.
	revoked := mint("/")
	if !phoneLogins.revoke("alice-short", revoked.CodeID) {
		t.Fatalf("expected revoke to succeed")
	}
	if entry, _ := phoneLogins.consumeShortCode(strings.ReplaceAll(revoked.ShortCode, "-", "")); entry != nil {
		t.Fatalf("revoked short code was still redeemable")
	}

	// 4) Per-user cap eviction removes the oldest short code too.
	var oldestShort string
	for i := 0; i < phoneLoginMaxCodesPerUser+1; i++ {
		now = now.Add(time.Second)
		entry, err := phoneLogins.create(&UserClaims{UserID: "cap-short-user", Username: "cap"}, "/")
		if err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
		if i == 0 {
			oldestShort = entry.ShortCode
		}
	}
	if entry, _ := phoneLogins.consumeShortCode(oldestShort); entry != nil {
		t.Fatalf("oldest short code should have been evicted once per-user cap was exceeded")
	}

	// 5) Expiry removes the short code.
	expiring := mint("/")
	now = now.Add(phoneLoginCodeExpiration + time.Second)
	expBody, _ := json.Marshal(phoneLoginExchangeRequest{Code: expiring.ShortCode})
	expReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/exchange", bytes.NewReader(expBody))
	expReq.RemoteAddr = "203.0.113.54:4004"
	expRec := httptest.NewRecorder()
	handler.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusUnauthorized {
		t.Fatalf("expired short code status = %d, want 401", expRec.Code)
	}

	// 6) Stricter short-code rate limit locks out after 5 bad guesses from one IP.
	for i := 0; i < 5; i++ {
		badReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/exchange", strings.NewReader(`{"code":"ABCD-EFGH"}`))
		badReq.RemoteAddr = "198.51.100.88:5000"
		badRec := httptest.NewRecorder()
		api.handlePhoneLoginExchange(badRec, badReq)
		if badRec.Code != http.StatusUnauthorized {
			t.Fatalf("short-code attempt %d status = %d, want 401", i+1, badRec.Code)
		}
	}
	lockedReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/auth/phone/exchange", strings.NewReader(`{"code":"ABCD-EFGH"}`))
	lockedReq.RemoteAddr = "198.51.100.88:5001"
	lockedRec := httptest.NewRecorder()
	api.handlePhoneLoginExchange(lockedRec, lockedReq)
	if lockedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("6th short-code attempt status = %d, want 429", lockedRec.Code)
	}
}
