package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/mux"
)

func TestDesktopSignInAfterIdle(t *testing.T) {
	desktopTestEnvironment(t)
	t.Setenv("MULTI_USER_MODE", "false")
	api := &StreamingAPI{}
	remote := httptest.NewServer(http.HandlerFunc(api.handleDesktopConnectExchange))
	defer remote.Close()
	user := &UserClaims{UserID: "default", Username: "user"}
	original, proof, err := issueDesktopLogin(user, true)
	if err != nil || proof == "" {
		t.Fatal("desktop grant missing", err)
	}
	claims := &UserClaims{}
	if _, err = parseDirectSessionJWT(original, claims); err != nil {
		t.Fatal(err)
	}
	if time.Until(claims.ExpiresAt.Time) > sessionLifetime {
		t.Fatal("extended access token")
	}
	old := time.Now().Add(-30 * 24 * time.Hour)
	claims.IssuedAt, claims.NotBefore, claims.ExpiresAt = jwt.NewNumericDate(old), jwt.NewNumericDate(old), jwt.NewNumericDate(old.Add(sessionLifetime))
	expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(GetAuthSecret())
	if err != nil {
		t.Fatal(err)
	}
	c := desktopConnection{ID: "idle", Server: remote.URL, User: UserInfo{ID: user.UserID}, Token: expired, refresh: proof}
	if err := writeDesktopConnections("owner", []desktopConnection{c}); err != nil {
		t.Fatal(err)
	}
	// Exercise the sealed file, not the writer's in-memory snapshot.
	desktopConnectionsCacheMu.Lock()
	delete(desktopConnectionsCache, "owner")
	desktopConnectionsCacheMu.Unlock()
	current, err := desktopConnectionFor("owner", c.ID)
	if err != nil || current.Token == expired || current.refresh != proof {
		t.Fatal("connection did not resume", err)
	}
	got := &UserClaims{}
	if _, err := parseDirectSessionJWT(current.Token, got); err != nil || got.ID != claims.ID || got.UserID != user.UserID {
		t.Fatal("changed session or user", err)
	}
	listed := httptest.NewRecorder()
	api.handleDesktopConnections(listed, desktopTestRequest("GET", "/api/desktop-connections", "", "owner"))
	if listed.Code != 200 || strings.Contains(listed.Body.String(), proof) || strings.Contains(listed.Body.String(), current.Token) {
		t.Fatal("renderer received private credentials")
	}
	r := mux.SetURLVars(desktopTestRequest("DELETE", "/api/desktop-connections/idle", "", "owner"), map[string]string{"connection": c.ID})
	out := httptest.NewRecorder()
	api.handleDesktopConnections(out, r)
	if out.Code != 204 || !sessionRevoked(got.ID) {
		t.Fatal("disconnect did not revoke session", out.Code)
	}
	if _, status := desktopRenewalRequest(c, false); status != 401 {
		t.Fatal("disconnected proof still works", status)
	}
	if _, err := resumeDesktopSession("owner", c); err == nil {
		t.Fatal("stale reader resumed removed connection")
	}
}

func TestDesktopSignInBoundaries(t *testing.T) {
	desktopTestEnvironment(t)
	t.Setenv("MULTI_USER_MODE", "true")
	const active = `{"users":[{"id":"person","username":"reader","role":"member"}]}`
	dir := withMemoryUserDirectory(t, active)
	u := &UserClaims{UserID: "person", Username: "reader"}
	ordinary, proof, err := issueDesktopLogin(u, false)
	if err != nil || proof != "" || jwtExpiry(ordinary).After(time.Now().Add(sessionLifetime)) {
		t.Fatal("ordinary connection gained persistence")
	}
	token, proof, err := issueDesktopLogin(u, true)
	if err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{}
	renew := func(proof string, want int) {
		t.Helper()
		b, _ := json.Marshal(DesktopConnectExchangeRequest{DesktopRefresh: proof})
		rr := httptest.NewRecorder()
		api.handleDesktopConnectExchange(rr, httptest.NewRequest("POST", "/api/auth/desktop/exchange", strings.NewReader(string(b))))
		if rr.Code != want {
			t.Fatalf("renew: status %d want %d", rr.Code, want)
		}
	}
	renew(ordinary, 401)
	renew(proof, 200)
	*dir = `{"users":[{"id":"person","username":"reader","disabled":true}]}`
	invalidateUserDirectoryCache()
	renew(proof, 403)
	*dir = `{"users":[{"id":"another","username":"reader"}]}`
	invalidateUserDirectoryCache()
	renew(proof, 401)
	*dir = active
	invalidateUserDirectoryCache()
	rr := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/auth/logout", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	AuthMiddleware(http.HandlerFunc(api.handleLogout)).ServeHTTP(rr, r)
	if rr.Code != 200 {
		t.Fatal("logout refused", rr.Code)
	}
	renew(proof, 401)
	_, other, err := issueDesktopLogin(u, true)
	if err != nil {
		t.Fatal(err)
	}
	renew(other, 200)
}
