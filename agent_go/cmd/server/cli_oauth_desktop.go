package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// cliOAuthDesktopPath lets the Mac app, signed in to this server as a person, keep the CLI's default login on that same
// person without a browser round trip (#6242). Native Claude Code and Codex chats and the agent's own `agentworks`
// calls use the CLI's default login, so it must be the person the app is signed in as.
const cliOAuthDesktopPath = "/api/oauth/cli/desktop"

// handleCLIOAuthDesktop: GET returns this server's CLI address, so the Mac can tell whether its saved default login
// is for this server before sending anything. POST issues the same CLI grant a browser approval gives
// (CreateCLIDevice, DecideCLIDevice, PollCLIDevice), always for the caller's own account. With current_refresh_token
// (the default login's own credential for this server) it first answers "current" when that login is already this
// person's, and otherwise names the previous person so the Mac keeps that login under their name.
func (api *StreamingAPI) handleCLIOAuthDesktop(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	// A signed-in session only (the Mac app's sign-in), never an access token or another CLI/MCP grant.
	if claims == nil || claims.UserID == "" || claims.AccessToken != nil || claims.Scope != "" {
		log.Printf("[CLI-OAUTH] event=desktop_login outcome=refused reason=not_session")
		mcpOAuthError(w, http.StatusForbidden, "access_denied")
		return
	}
	origin, resource, ok := cliOAuthResource(r)
	if !ok {
		log.Printf("[CLI-OAUTH] event=desktop_login user=%s outcome=refused reason=no_public_url", claims.UserID)
		mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
		return
	}
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"server": origin, "user_id": claims.UserID})
		return
	}
	var in struct {
		CurrentRefreshToken string `json:"current_refresh_token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil && err != io.EOF {
		mcpOAuthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	store, err := openMCPOAuthStore()
	if err != nil {
		mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
		return
	}
	defer store.Close()
	previous := ""
	if in.CurrentRefreshToken != "" {
		previous = store.cliRefreshTokenUser(r.Context(), in.CurrentRefreshToken, resource)
		if previous == claims.UserID {
			log.Printf("[CLI-OAUTH] event=desktop_login user=%s outcome=current", claims.UserID)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"outcome": "current", "server": origin, "user_id": claims.UserID})
			return
		}
	}
	device, verify, err := store.CreateCLIDevice(r.Context())
	if err == nil {
		err = store.DecideCLIDevice(r.Context(), verify, claims, true)
	}
	var access, refresh string
	if err == nil {
		_, access, refresh, err = store.PollCLIDevice(r.Context(), device, resource)
	}
	if err != nil {
		log.Printf("[CLI-OAUTH] event=desktop_login user=%s outcome=failed reason=issue_failed", claims.UserID)
		mcpOAuthError(w, http.StatusServiceUnavailable, "server_error")
		return
	}
	out := map[string]any{"outcome": "issued", "server": origin, "user_id": claims.UserID, "access_token": access, "refresh_token": refresh, "expires_in": 3600}
	if previous != "" {
		out["previous_user_id"], out["previous_username"] = previous, logUsernameForUserID(previous)
	}
	log.Printf("[CLI-OAUTH] event=desktop_login user=%s outcome=issued previous=%s", claims.UserID, previous)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// cliRefreshTokenUser is whose live CLI login this refresh token is on this server ("" when unknown, revoked or
// expired). It reads; it never rotates or revokes the token.
func (s *mcpOAuthStore) cliRefreshTokenUser(ctx context.Context, raw, resource string) string {
	if !strings.HasPrefix(raw, cliOAuthRefreshPrefix) {
		return ""
	}
	var user string
	err := s.db.QueryRowContext(ctx, `SELECT user_id FROM tokens WHERE hash=? AND kind='refresh' AND client_id=? AND resource=? AND revoked_at IS NULL AND expires_at>?`, mcpOAuthHash(raw), cliOAuthClientID, resource, time.Now().Unix()).Scan(&user)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.Printf("[CLI-OAUTH] event=desktop_login outcome=lookup_failed")
	}
	return user
}
