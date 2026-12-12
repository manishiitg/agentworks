package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Decision 2026-12-12 (#7299): with AUTH_ADMIN_ONLY_PROVIDERS=supabase-google, only administrators sign in with
// Google; everyone else is sent to the company sign-in, and nothing is linked or created for them.
func TestAdminOnlyProviderAdmitsOnlyAdministrators(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_PROVIDERS", "oidc,supabase-google")
	t.Setenv("AUTH_SECRET", "test-auth-secret-with-enough-entropy")
	t.Setenv("AUTH_ADMIN_ONLY_PROVIDERS", "supabase-google")
	t.Setenv("ADMIN_USERS", "owner@example.net")
	google := stubbedGoogleProvider()
	company := &OIDCProvider{Issuer: "https://sso.example.com/realms/example", ClientID: "agentworks", ClientSecret: "s", Label: "Example sign-in"}
	original := GetAuthProviders()
	authProviders = map[string]AuthProvider{"supabase-google": google, "oidc": company}
	t.Cleanup(func() { authProviders = original })
	initial := `{"users":[{"id":"boss","username":"boss","email":"boss@example.com","role":"admin","products":[]},` +
		`{"id":"member","username":"member","email":"member@example.com","role":"creator","products":["work"]}]}`
	content := withMemoryUserDirectory(t, initial)

	signIn := func(state, googleID, email string) *httptest.ResponseRecorder {
		var captured map[string]string
		withStubSupabasePKCE(t, http.StatusOK, googleUserBody(googleID, email, "Name", ""), &captured)
		storeState(state, google.Name(), "https://agents.example.com/auth/callback", "")
		google.GetAuthURL(state, "https://agents.example.com/auth/callback")
		w := httptest.NewRecorder()
		(&StreamingAPI{}).handleAuthCallback(w, httptest.NewRequest("GET", "/api/auth/callback?state="+state+"&code=c", nil))
		return w
	}

	w := signIn("member-google", "g-member", "member@example.com")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Use Example sign-in instead") || *content != initial {
		t.Fatalf("member signed in with Google: status=%d body=%s", w.Code, w.Body.String())
	}

	w = signIn("admin-google", "g-boss", "boss@example.com")
	var result AuthResponse
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.User.ID != "boss" {
		t.Fatalf("admin refused: status=%d body=%s", w.Code, w.Body.String())
	}

	// A configured administrator without a record yet bootstraps it, as before.
	if w = signIn("owner-google", "g-owner", "owner@example.net"); w.Code != http.StatusOK {
		t.Fatalf("configured admin refused: status=%d body=%s", w.Code, w.Body.String())
	}

	// Without the setting Google admits the member again.
	t.Setenv("AUTH_ADMIN_ONLY_PROVIDERS", "")
	if w = signIn("member-google-open", "g-member", "member@example.com"); w.Code != http.StatusOK {
		t.Fatalf("member refused without the setting: status=%d", w.Code)
	}
}

func TestAdminOnlySignInRefusedDecision(t *testing.T) {
	t.Setenv("AUTH_ADMIN_ONLY_PROVIDERS", " Supabase-Google , simple")
	t.Setenv("ADMIN_USERS", "owner@example.net")
	admin := &UserRecord{ID: "a", Role: UserRoleAdmin}
	legacyAdmin := &UserRecord{ID: "l", Admin: true}
	member := &UserRecord{ID: "m", Role: UserRoleCreator}
	for _, tc := range []struct {
		provider string
		rec      *UserRecord
		email    string
		refused  bool
	}{
		{"supabase-google", admin, "a@example.com", false},
		{"supabase-google", legacyAdmin, "l@example.com", false},
		{"supabase-google", member, "m@example.com", true},
		{"supabase-google", member, "owner@example.net", true}, // ADMIN_USERS only covers a first, record-less sign-in
		{"supabase-google", nil, "owner@example.net", false},
		{"supabase-google", nil, "x@example.com", true},
		{"simple", member, "", true},
		{"oidc", member, "m@example.com", false},
	} {
		if got := adminOnlySignInRefused(tc.provider, tc.rec, tc.email); got != tc.refused {
			t.Errorf("%s %+v %s: refused=%t, want %t", tc.provider, tc.rec, tc.email, got, tc.refused)
		}
	}
}

func TestAdminOnlyPasswordSignIn(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_PROVIDERS", "simple")
	t.Setenv("AUTH_SECRET", "test-auth-secret-with-enough-entropy")
	t.Setenv("AUTH_ADMIN_ONLY_PROVIDERS", "simple")
	hash, err := hashPassword("correct-horse-battery")
	if err != nil {
		t.Fatal(err)
	}
	withMemoryUserDirectory(t, `{"users":[{"id":"boss","username":"boss","role":"admin","password_hash":"`+hash+`","products":[]},`+
		`{"id":"member","username":"member","role":"creator","password_hash":"`+hash+`","products":["work"]}]}`)
	login := func(username string) *httptest.ResponseRecorder {
		body := `{"username":"` + username + `","password":"correct-horse-battery","provider":"simple"}`
		w := httptest.NewRecorder()
		(&StreamingAPI{}).handleLogin(w, httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(body)))
		return w
	}
	if w := login("member"); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "only for administrators") {
		t.Fatalf("member signed in with an admins-only password provider: status=%d body=%s", w.Code, w.Body.String())
	}
	if w := login("boss"); w.Code != http.StatusOK {
		t.Fatalf("admin refused: status=%d body=%s", w.Code, w.Body.String())
	}
}
