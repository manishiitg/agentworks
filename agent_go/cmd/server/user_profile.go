package server

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"
)

const (
	experienceModeBasic  = "basic"
	experienceModeExpert = "expert"
)

type userProfileView struct {
	ExperienceMode string `json:"experience_mode"`
}

type userProfileUpdateRequest struct {
	ExperienceMode *string `json:"experience_mode"`
}

// normalizeExperienceMode validates an account's UI experience profile (#6607).
// Empty defaults to Expert. Legacy "standard" and "developer"/"auto" aliases map
// cleanly to "basic" and "expert" for backwards compatibility.
func normalizeExperienceMode(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case experienceModeBasic, "standard":
		return experienceModeBasic, true
	case experienceModeExpert, "developer", "auto":
		return experienceModeExpert, true
	default:
		return "", false
	}
}

// experienceModeForUser returns the account's saved UI experience mode, or "" when unset.
func experienceModeForUser(userID string) string {
	dir, err := loadUserDirectory()
	if err != nil || dir == nil {
		return ""
	}
	rec := dir.byID(userID)
	if rec == nil || rec.Disabled {
		return ""
	}
	mode, ok := normalizeExperienceMode(rec.ExperienceMode)
	if !ok {
		return ""
	}
	return mode
}

// saveOwnExperienceMode persists the caller's experience_mode on their own UserRecord.
func saveOwnExperienceMode(user, username, email, mode string) (int, string) {
	userDirectoryMutationMu.Lock()
	defer userDirectoryMutationMu.Unlock()
	dir, err := readUserDirectoryFile()
	if err != nil {
		log.Printf("[PROFILE_MODE] event=failed user=%q reason=account_read_failed", user)
		return http.StatusServiceUnavailable, "Your account could not be loaded."
	}
	rec := dir.byID(user)
	if rec == nil {
		// Mirror saveOwnAvatar: local single-user installs may not yet have a directory entry,
		// while multi-user servers never auto-create accounts on profile writes.
		if IsMultiUserMode() {
			log.Printf("[PROFILE_MODE] event=refused user=%q reason=unregistered_account", user)
			return http.StatusConflict, "Sign in to a registered account to update your profile."
		}
		now := time.Now().UTC().Format(time.RFC3339)
		dir.Users = append(dir.Users, UserRecord{
			ID:        user,
			Username:  username,
			Email:     email,
			Admin:     true,
			CanCreate: true,
			Role:      UserRoleAdmin,
			CreatedAt: now,
			UpdatedAt: now,
		})
		rec = &dir.Users[len(dir.Users)-1]
	}
	rec.ExperienceMode = mode
	rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := saveUserDirectory(dir); err != nil {
		log.Printf("[PROFILE_MODE] event=failed user=%q reason=account_write_failed", user)
		return http.StatusServiceUnavailable, "Your profile could not be saved."
	}
	return 0, ""
}

// handleUserProfile handles GET/PUT /api/account/profile for personal experience mode settings (#6607).
func (api *StreamingAPI) handleUserProfile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" {
		http.Error(w, "Sign in to change your profile.", http.StatusUnauthorized)
		return
	}
	if userAccessForClaims(claims).Disabled || claims.Scope != "" || (claims.AccessToken != nil && claims.AccessToken.FileGuard != nil) {
		log.Printf("[PROFILE_MODE] event=refused user=%q reason=account_or_file_guard", claims.UserID)
		http.Error(w, "Use your own account to change your profile.", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodGet {
		externalJSON(w, userProfileView{ExperienceMode: experienceModeForUser(claims.UserID)})
		return
	}
	if r.Method != http.MethodPut {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req userProfileUpdateRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || req.ExperienceMode == nil {
		log.Printf("[PROFILE_MODE] event=refused user=%q reason=invalid_body", claims.UserID)
		http.Error(w, "Send experience_mode: basic or expert.", http.StatusBadRequest)
		return
	}
	mode, ok := normalizeExperienceMode(*req.ExperienceMode)
	if !ok {
		log.Printf("[PROFILE_MODE] event=refused user=%q reason=invalid_mode mode=%q", claims.UserID, *req.ExperienceMode)
		http.Error(w, "experience_mode must be basic or expert.", http.StatusBadRequest)
		return
	}
	if status, msg := saveOwnExperienceMode(claims.UserID, claims.Username, claims.Email, mode); status != 0 {
		http.Error(w, msg, status)
		return
	}
	log.Printf("[PROFILE_MODE] event=updated user=%q mode=%q actor=self", claims.UserID, mode)
	externalJSON(w, userProfileView{ExperienceMode: mode})
}
