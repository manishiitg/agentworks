package server

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// testIDP is a local OpenID Connect provider: discovery, JWKS and a token endpoint that checks the PKCE
// verifier and client secret, then returns an ID token built by idToken.
type testIDP struct {
	t         *testing.T
	srv       *httptest.Server
	key       *rsa.PrivateKey
	challenge string // from the last authorize URL
	nonce     string
	idToken   func(nonce string) jwt.MapClaims
	signWith  *rsa.PrivateKey // nil: the published key
	tokenHits int
}

func newTestIDP(t *testing.T) (*testIDP, *OIDCProvider) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	idp := &testIDP{t: t, key: key}
	mux := http.NewServeMux()
	idp.srv = httptest.NewTLSServer(mux)
	t.Cleanup(idp.srv.Close)
	issuer := idp.srv.URL + "/realms/example"
	mux.HandleFunc("/realms/example/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 issuer,
			"authorization_endpoint": issuer + "/protocol/openid-connect/auth",
			"token_endpoint":         issuer + "/protocol/openid-connect/token",
			"jwks_uri":               issuer + "/protocol/openid-connect/certs",
		})
	})
	mux.HandleFunc("/realms/example/protocol/openid-connect/certs", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("/realms/example/protocol/openid-connect/token", func(w http.ResponseWriter, r *http.Request) {
		idp.tokenHits++
		id, secret, ok := r.BasicAuth()
		if !ok || id != "agentworks" || secret != "test-client-secret" {
			http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
			return
		}
		_ = r.ParseForm()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if r.PostForm.Get("grant_type") != "authorization_code" || r.PostForm.Get("code") != "good-code" ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != idp.challenge {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		signer := idp.key
		if idp.signWith != nil {
			signer = idp.signWith
		}
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, idp.idToken(idp.nonce))
		tok.Header["kid"] = "k1"
		raw, err := tok.SignedString(signer)
		if err != nil {
			t.Fatal(err)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "not-retained-access", "id_token": raw, "token_type": "Bearer"})
	})
	idp.idToken = func(nonce string) jwt.MapClaims {
		now := time.Now()
		return jwt.MapClaims{
			"iss": issuer, "aud": "agentworks", "sub": "kc-user-1", "nonce": nonce,
			"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
			"email": "Person@Example.com", "email_verified": true, "preferred_username": "person",
			"groups": []string{"/apps/Other", "/apps/AgentWorks"},
		}
	}
	prev := oidcHTTPClient
	oidcHTTPClient = idp.srv.Client()
	t.Cleanup(func() { oidcHTTPClient = prev })
	p := &OIDCProvider{Issuer: issuer, ClientID: "agentworks", ClientSecret: "test-client-secret", Scopes: "openid email profile",
		GroupsClaim: "groups", RequiredGroup: "/apps/AgentWorks", Label: "Company sign-in"}
	return idp, p
}

// start runs GetAuthURL and records what the browser would carry to the provider.
func (idp *testIDP) start(p *OIDCProvider, state string) url.Values {
	idp.t.Helper()
	authURL := p.GetAuthURL(state, "https://agents.example.com/auth/callback")
	if authURL == "" {
		idp.t.Fatal("no authorize URL")
	}
	u, err := url.Parse(authURL)
	if err != nil || !strings.HasSuffix(u.Path, "/protocol/openid-connect/auth") {
		idp.t.Fatalf("authorize URL %q", authURL)
	}
	q := u.Query()
	idp.challenge, idp.nonce = q.Get("code_challenge"), q.Get("nonce")
	return q
}

func TestOIDCSignInVerifiesTokenAndGroup(t *testing.T) {
	idp, p := newTestIDP(t)
	q := idp.start(p, "state-ok")
	if q.Get("code_challenge_method") != "S256" || q.Get("state") != "state-ok" || q.Get("nonce") == "" ||
		q.Get("client_id") != "agentworks" || q.Get("response_type") != "code" || q.Get("scope") != "openid email profile" {
		t.Fatalf("authorize parameters %v", q)
	}
	if strings.Contains(q.Encode(), "test-client-secret") {
		t.Fatal("client secret in the browser URL")
	}
	user, err := p.ExchangeCode(context.Background(), "good-code", "https://agents.example.com/auth/callback", "state-ok")
	if err != nil {
		t.Fatalf("sign-in refused: %v", err)
	}
	if user.Email != "person@example.com" || !user.EmailVerified || user.ExternalID != "kc-user-1" || user.Provider != "oidc" || user.Username != "person" {
		t.Fatalf("user %+v", user)
	}
	// The flow is single-use.
	if _, err := p.ExchangeCode(context.Background(), "good-code", "https://agents.example.com/auth/callback", "state-ok"); err == nil {
		t.Fatal("a used state signed in again")
	}
}

func TestOIDCSignInRefusals(t *testing.T) {
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	for _, tc := range []struct {
		name    string
		edit    func(c jwt.MapClaims)
		badKey  bool
		refusal string // "" = verification error
	}{
		{name: "wrong audience", edit: func(c jwt.MapClaims) { c["aud"] = "another-app" }},
		{name: "wrong issuer", edit: func(c jwt.MapClaims) { c["iss"] = "https://evil.example.com/realms/example" }},
		{name: "expired", edit: func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-10 * time.Minute).Unix() }},
		{name: "no expiry", edit: func(c jwt.MapClaims) { delete(c, "exp") }},
		{name: "wrong nonce", edit: func(c jwt.MapClaims) { c["nonce"] = "replayed" }},
		{name: "other client's token", edit: func(c jwt.MapClaims) { c["aud"] = []string{"agentworks", "x"}; c["azp"] = "x" }},
		{name: "bad signature", badKey: true},
		{name: "unverified email", edit: func(c jwt.MapClaims) { c["email_verified"] = false }, refusal: "email_not_verified"},
		{name: "no email", edit: func(c jwt.MapClaims) { delete(c, "email") }, refusal: "no_email"},
		{name: "not in group", edit: func(c jwt.MapClaims) { c["groups"] = []string{"/apps/Other"} }, refusal: "not_in_group"},
		{name: "group name without path", edit: func(c jwt.MapClaims) { c["groups"] = []string{"AgentWorks"} }, refusal: "not_in_group"},
		{name: "groups claim missing", edit: func(c jwt.MapClaims) { delete(c, "groups") }, refusal: "groups_claim_missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			idp, p := newTestIDP(t)
			base := idp.idToken
			idp.idToken = func(nonce string) jwt.MapClaims {
				c := base(nonce)
				if tc.edit != nil {
					tc.edit(c)
				}
				return c
			}
			if tc.badKey {
				idp.signWith = other
			}
			state := "state-" + strings.ReplaceAll(tc.name, " ", "-")
			idp.start(p, state)
			user, err := p.ExchangeCode(context.Background(), "good-code", "https://agents.example.com/auth/callback", state)
			if err == nil || user != nil {
				t.Fatalf("signed in: %+v", user)
			}
			var refusal *oidcRefusal
			if got := errors.As(err, &refusal); got != (tc.refusal != "") || (got && refusal.Reason != tc.refusal) {
				t.Fatalf("error %v, want refusal %q", err, tc.refusal)
			}
		})
	}
}

func TestOIDCWithoutRequiredGroupSkipsGroupCheck(t *testing.T) {
	idp, p := newTestIDP(t)
	p.RequiredGroup = ""
	base := idp.idToken
	idp.idToken = func(nonce string) jwt.MapClaims { c := base(nonce); delete(c, "groups"); return c }
	idp.start(p, "state-nogroup")
	if _, err := p.ExchangeCode(context.Background(), "good-code", "https://agents.example.com/auth/callback", "state-nogroup"); err != nil {
		t.Fatalf("refused: %v", err)
	}
}

func TestOIDCNeedsHTTPSIssuerAndSecret(t *testing.T) {
	for _, p := range []*OIDCProvider{
		{Issuer: "http://idp.example.com/realms/x", ClientID: "a", ClientSecret: "s"},
		{Issuer: "https://idp.example.com/realms/x", ClientID: "a"},
		{Issuer: "https://idp.example.com/realms/x", ClientSecret: "s"},
	} {
		if p.IsConfigured() || p.GetAuthURL("s", "https://agents.example.com/auth/callback") != "" {
			t.Fatalf("configured: %+v", p.Issuer)
		}
	}
}

// The callback answers a refused identity with 403 and the reason's message, and admits a directory account.
func TestOIDCCallbackRefusesOutsideGroupAndSignsInMember(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_PROVIDERS", "oidc")
	t.Setenv("AUTH_SECRET", "test-auth-secret-with-enough-entropy")
	idp, p := newTestIDP(t)
	original := GetAuthProviders()
	authProviders = map[string]AuthProvider{"oidc": p}
	t.Cleanup(func() { authProviders = original })
	initial := `{"users":[{"id":"existing-account","username":"person","email":"person@example.com","products":["code"]}]}`
	content := withMemoryUserDirectory(t, initial)

	callback := func(state string) *httptest.ResponseRecorder {
		storeState(state, "oidc", "https://agents.example.com/auth/callback", "")
		idp.start(p, state)
		w := httptest.NewRecorder()
		(&StreamingAPI{}).handleAuthCallback(w, httptest.NewRequest("GET", "/api/auth/callback?state="+state+"&code=good-code", nil))
		return w
	}

	base := idp.idToken
	idp.idToken = func(nonce string) jwt.MapClaims { c := base(nonce); c["groups"] = []string{"/apps/Other"}; return c }
	if w := callback("cb-outside"); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "not in the group") || *content != initial {
		t.Fatalf("outside the group: status=%d body=%s", w.Code, w.Body.String())
	}

	// Without a required group the provider vouches for nobody, so a stranger still needs an account.
	p.RequiredGroup = ""
	idp.idToken = func(nonce string) jwt.MapClaims { c := base(nonce); c["email"] = "stranger@example.com"; return c }
	if w := callback("cb-stranger"); w.Code != http.StatusForbidden || *content != initial {
		t.Fatalf("a stranger without an account got in: status=%d", w.Code)
	}
	p.RequiredGroup = "/apps/AgentWorks"

	idp.idToken = base
	w := callback("cb-member")
	if w.Code != http.StatusOK {
		t.Fatalf("member refused: status=%d body=%s", w.Code, w.Body.String())
	}
	var result AuthResponse
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.User.ID != "existing-account" || result.Token == "" {
		t.Fatalf("response %s", w.Body.String())
	}
	if strings.Contains(*content, "not-retained-") || !strings.Contains(*content, "kc-user-1") {
		t.Fatalf("directory after sign-in: %s", *content)
	}
}

func TestOIDCProviderListedWithLabel(t *testing.T) {
	t.Setenv("AUTH_PROVIDERS", "oidc")
	_, p := newTestIDP(t)
	original := GetAuthProviders()
	authProviders = map[string]AuthProvider{"oidc": p}
	t.Cleanup(func() { authProviders = original })
	infos := GetProviderInfoList("https://agents.example.com")
	if len(infos) != 1 || infos[0].Name != "oidc" || infos[0].Type != "oauth" || infos[0].Label != "Company sign-in" {
		t.Fatalf("providers %+v", infos)
	}
}

// Decision 2026-12-12: a member of the required group gets an account at first sign-in (creator, work by
// default, never admin); the second sign-in reuses it; the email domain limit and a bad role setting still refuse.
func TestOIDCGroupMemberGetsAccountAtFirstSignIn(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_PROVIDERS", "oidc")
	t.Setenv("AUTH_SECRET", "test-auth-secret-with-enough-entropy")
	idp, p := newTestIDP(t)
	original := GetAuthProviders()
	authProviders = map[string]AuthProvider{"oidc": p}
	t.Cleanup(func() { authProviders = original })
	initial := `{"users":[{"id":"existing-account","username":"person","email":"person@example.com","products":["code"]}]}`
	content := withMemoryUserDirectory(t, initial)
	base := idp.idToken
	idp.idToken = func(nonce string) jwt.MapClaims {
		c := base(nonce)
		c["sub"], c["email"], c["preferred_username"] = "kc-new-1", "New.Member@example.com", "new.member"
		return c
	}
	callback := func(state string) *httptest.ResponseRecorder {
		storeState(state, "oidc", "https://agents.example.com/auth/callback", "")
		idp.start(p, state)
		w := httptest.NewRecorder()
		(&StreamingAPI{}).handleAuthCallback(w, httptest.NewRequest("GET", "/api/auth/callback?state="+state+"&code=good-code", nil))
		return w
	}

	t.Setenv("OIDC_NEW_ACCOUNT_ROLE", "admin")
	if w := callback("new-admin-role"); w.Code != http.StatusForbidden || *content != initial {
		t.Fatalf("admin role setting made an account: status=%d", w.Code)
	}
	t.Setenv("OIDC_NEW_ACCOUNT_ROLE", "")
	t.Setenv("AUTH_ALLOWED_EMAIL_DOMAINS", "other.example.org")
	if w := callback("new-wrong-domain"); w.Code != http.StatusForbidden || *content != initial {
		t.Fatalf("email outside the allowed domains made an account: status=%d", w.Code)
	}
	t.Setenv("AUTH_ALLOWED_EMAIL_DOMAINS", "")

	w := callback("new-member")
	if w.Code != http.StatusOK {
		t.Fatalf("group member refused: status=%d body=%s", w.Code, w.Body.String())
	}
	var first AuthResponse
	if json.Unmarshal(w.Body.Bytes(), &first) != nil || first.User.ID != "kc-new-1" || first.Token == "" {
		t.Fatalf("response %s", w.Body.String())
	}
	dir, err := readUserDirectoryFile()
	if err != nil {
		t.Fatal(err)
	}
	rec := dir.byEmail("new.member@example.com")
	if rec == nil || rec.ID != "kc-new-1" || rec.Username != "new.member" || rec.Admin || roleForRecord(rec) != UserRoleCreator ||
		strings.Join(rec.Products, ",") != "work" || rec.SSO == nil || rec.SSO.Provider != "oidc" || rec.SSO.ExternalID != "kc-new-1" {
		t.Fatalf("new account %+v", rec)
	}

	w = callback("new-member-again")
	var second AuthResponse
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &second) != nil || second.User.ID != "kc-new-1" {
		t.Fatalf("second sign-in: status=%d body=%s", w.Code, w.Body.String())
	}
	if strings.Count(*content, "new.member@example.com") != 1 {
		t.Fatalf("second sign-in duplicated the account: %s", *content)
	}
}
