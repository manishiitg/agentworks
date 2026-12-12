package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUserProfileExperienceModeSelfServiceAndAuthMe(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	saved := withMemoryUserDirectory(t, `{"users":[{"id":"u-alice","username":"alice","email":"alice@example.com","role":"creator","can_create":true,"products":["work"]}]}`)
	api := &StreamingAPI{}
	claims := &UserClaims{UserID: "u-alice", Username: "alice", Email: "alice@example.com"}

	// Initial GET returns empty (defaults to expert in clients).
	rec := httptest.NewRecorder()
	api.handleUserProfile(rec, adminRequest(http.MethodGet, "/api/account/profile", "", claims, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("initial GET status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got userProfileView
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.ExperienceMode != "" {
		t.Fatalf("expected empty initial experience_mode, got %+v err=%v", got, err)
	}

	// Self-service PUT to "basic".
	rec = httptest.NewRecorder()
	api.handleUserProfile(rec, adminRequest(http.MethodPut, "/api/account/profile", `{"experience_mode":"basic"}`, claims, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT basic status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.ExperienceMode != "basic" {
		t.Fatalf("expected basic, got %+v err=%v", got, err)
	}

	// GET /api/auth/me exposes experience_mode.
	meRec := httptest.NewRecorder()
	api.handleGetCurrentUser(meRec, adminRequest(http.MethodGet, "/api/auth/me", "", claims, nil))
	if meRec.Code != http.StatusOK {
		t.Fatalf("/api/auth/me status=%d body=%s", meRec.Code, meRec.Body.String())
	}
	var me map[string]any
	if err := json.Unmarshal(meRec.Body.Bytes(), &me); err != nil || me["experience_mode"] != "basic" {
		t.Fatalf("expected /api/auth/me experience_mode=basic, got %v err=%v", me["experience_mode"], err)
	}

	// PUT "expert" switches back to expert; legacy "standard" alias normalizes to "basic".
	rec = httptest.NewRecorder()
	api.handleUserProfile(rec, adminRequest(http.MethodPut, "/api/account/profile", `{"experience_mode":"expert"}`, claims, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT expert status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.ExperienceMode != "expert" {
		t.Fatalf("expected expert, got %+v err=%v", got, err)
	}
	rec = httptest.NewRecorder()
	api.handleUserProfile(rec, adminRequest(http.MethodPut, "/api/account/profile", `{"experience_mode":"standard"}`, claims, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT legacy standard status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.ExperienceMode != "basic" {
		t.Fatalf("expected legacy standard to normalize to basic, got %+v err=%v", got, err)
	}

	beforeBad := *saved

	// Invalid mode refused with 400.
	rec = httptest.NewRecorder()
	api.handleUserProfile(rec, adminRequest(http.MethodPut, "/api/account/profile", `{"experience_mode":"wizard"}`, claims, nil))
	if rec.Code != http.StatusBadRequest || *saved != beforeBad {
		t.Fatalf("expected 400 for invalid mode, got %d", rec.Code)
	}

	// Unknown field (e.g. target selector) refused with 400.
	rec = httptest.NewRecorder()
	api.handleUserProfile(rec, adminRequest(http.MethodPut, "/api/account/profile", `{"experience_mode":"basic","user_id":"other"}`, claims, nil))
	if rec.Code != http.StatusBadRequest || *saved != beforeBad {
		t.Fatalf("expected 400 for unknown field, got %d", rec.Code)
	}

	// Scoped token refused with 403.
	scoped := httptest.NewRecorder()
	api.handleUserProfile(scoped, adminRequest(http.MethodPut, "/api/account/profile", `{"experience_mode":"expert"}`, &UserClaims{UserID: "u-alice", Scope: "report-preview"}, nil))
	if scoped.Code != http.StatusForbidden || *saved != beforeBad {
		t.Fatalf("expected 403 for scoped token, got %d", scoped.Code)
	}
}

func TestAdminUpdateUserExperienceMode(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"u-admin","username":"boss","email":"boss@example.com","role":"admin","admin":true,"can_create":true},{"id":"u-member","username":"alex","email":"alex@example.com","role":"editor","products":["work"]}]}`)
	api := &StreamingAPI{}
	adminClaims := &UserClaims{UserID: "u-admin", Username: "boss"}

	rec := httptest.NewRecorder()
	requireAdmin(api.handleAdminUpdateUser)(rec, adminRequest(http.MethodPut, "/api/admin/users/u-member", `{"experience_mode":"basic"}`, adminClaims, map[string]string{"id": "u-member"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("admin PUT experience_mode status=%d body=%s", rec.Code, rec.Body.String())
	}
	var view userAdminView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil || view.ExperienceMode != "basic" {
		t.Fatalf("expected experience_mode=basic in admin view, got %+v err=%v", view, err)
	}
	if got := experienceModeForUser("u-member"); got != "basic" {
		t.Fatalf("expected persisted experience_mode=basic, got %q", got)
	}

	// Invalid mode rejected.
	bad := httptest.NewRecorder()
	requireAdmin(api.handleAdminUpdateUser)(bad, adminRequest(http.MethodPut, "/api/admin/users/u-member", `{"experience_mode":"invalid"}`, adminClaims, map[string]string{"id": "u-member"}))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid admin experience_mode, got %d", bad.Code)
	}
}
