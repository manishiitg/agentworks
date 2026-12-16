package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/google/uuid"
)

// Only the desktop's completed, one-use browser handoff can create a persistent
// sign-in. Ordinary requests still use the same bounded session JWT. The
// renewal proof never authenticates an API call or leaves the encrypted
// connection file except for a POST back to this server's exchange endpoint.
func issueDesktopLogin(user *UserClaims, stay bool) (string, string, error) {
	id := uuid.NewString()
	token, err := generateSessionJWT(user.UserID, user.Username, user.Email, user.Provider, id)
	if err != nil || !stay {
		return token, "", err
	}
	proof, err := mcpOAuthRandom("desktop_")
	if err != nil {
		return "", "", err
	}
	store, err := openMCPOAuthStore()
	if err != nil {
		return "", "", err
	}
	defer store.Close()
	_, err = store.db.Exec(`INSERT INTO desktop_session_grants
		(session_id,proof_hash,user_id,username,email,provider) VALUES (?,?,?,?,?,?)`,
		id, mcpOAuthHash(proof), user.UserID, user.Username, user.Email, user.Provider)
	if err != nil {
		return "", "", err
	}
	log.Printf("[AUTH] event=desktop_sign_in user=%s persistent=true", user.UserID)
	return token, proof, nil
}

// A refresh can only reissue the original sign-in, never create another
// identity, scope or session. Logout removes the proof (including across
// restarts) and refuses outstanding tokens for the full access lifetime.
func handleDesktopRenewal(w http.ResponseWriter, req DesktopConnectExchangeRequest) {
	refuse := func(status int, reason string) {
		log.Printf("[AUTH] event=desktop_renewal_refused reason=%s", reason)
		http.Error(w, "Cannot renew this desktop sign-in", status)
	}
	if req.Code != "" || req.Verifier != "" || req.StaySignedIn {
		refuse(http.StatusBadRequest, "mixed_exchange")
		return
	}
	store, err := openMCPOAuthStore()
	if err != nil {
		refuse(http.StatusServiceUnavailable, "store")
		return
	}
	defer store.Close()
	var u UserInfo
	var id string
	err = store.db.QueryRow(`SELECT session_id,user_id,username,email,provider FROM desktop_session_grants WHERE proof_hash=?`,
		mcpOAuthHash(req.DesktopRefresh)).Scan(&id, &u.ID, &u.Username, &u.Email, &u.Provider)
	if errors.Is(err, sql.ErrNoRows) {
		refuse(http.StatusUnauthorized, "unknown_grant")
		return
	}
	if err != nil {
		refuse(http.StatusServiceUnavailable, "read")
		return
	}
	if req.Disconnect {
		if revokeSession(id) != nil {
			refuse(http.StatusServiceUnavailable, "revoke")
			return
		}
		log.Printf("[AUTH] event=desktop_disconnect user=%s", u.ID)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if sessionRevoked(id) {
		refuse(http.StatusUnauthorized, "revoked")
		return
	}
	// Match by immutable ID, never by a recycled email or username.
	if IsMultiUserMode() {
		dir, err := loadUserDirectory()
		if err != nil || dir == nil {
			refuse(http.StatusServiceUnavailable, "directory")
			return
		}
		if rec := dir.byID(u.ID); rec != nil {
			if rec.Disabled {
				refuse(http.StatusForbidden, "disabled")
				return
			}
			u.Username, u.Email = rec.Username, rec.Email
		} else if !IsHardcodedUserMode() || GetHardcodedUsers()[u.Username] == nil || GetHardcodedUsers()[u.Username].UserID != u.ID {
			refuse(http.StatusUnauthorized, "removed")
			return
		}
	}
	token, err := generateSessionJWT(u.ID, u.Username, u.Email, u.Provider, id)
	if err != nil {
		refuse(http.StatusServiceUnavailable, "issue")
		return
	}
	log.Printf("[AUTH] event=desktop_renewed user=%s", u.ID)
	json.NewEncoder(w).Encode(AuthResponse{Token: token, User: u})
}
