package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// OIDCProvider signs people in with any OpenID Connect identity provider (Keycloak, Okta, Entra ID…), #7299.
// Endpoints come from the issuer's discovery document; the flow is authorization code with PKCE, state and
// nonce; the ID token is verified against the issuer's JWKS. When OIDC_REQUIRED_GROUP is set, only members of
// that group (read from the ID token's groups claim) get through. Signing in still needs an account in the
// user directory, unless a required group is set: then a group member without one gets an account at first
// sign-in (OIDC_NEW_ACCOUNT_ROLE, default creator, never admin; OIDC_NEW_ACCOUNT_PRODUCTS, default work).
// Decision 2026-12-12 "the Keycloak group decides, accounts made at first sign-in".
//
// Configuration (server environment): OIDC_ISSUER_URL, OIDC_CLIENT_ID, OIDC_CLIENT_SECRET (never logged),
// OIDC_SCOPES (default "openid email profile"), OIDC_GROUPS_CLAIM (default "groups"), OIDC_REQUIRED_GROUP
// (exactly as the token carries it, e.g. "/apps/AgentWorks" for a Keycloak full group path) and
// OIDC_DISPLAY_NAME (button text, default "Company sign-in"). Enable with AUTH_PROVIDERS=oidc.
type OIDCProvider struct {
	Issuer        string
	ClientID      string
	ClientSecret  string
	Scopes        string
	GroupsClaim   string
	RequiredGroup string
	Label         string

	mu     sync.Mutex
	meta   *oidcMetadata
	metaAt time.Time
	keys   map[string]any // kid -> *rsa.PublicKey | *ecdsa.PublicKey
	keysAt time.Time
}

const oidcProviderName = "oidc"

// The discovery document and keys change rarely; an unknown key id refetches the keys at most once a minute.
const (
	oidcMetadataTTL  = time.Hour
	oidcKeysMinFetch = time.Minute
)

// oidcHTTPClient is a var so tests can point it at a local identity provider.
var oidcHTTPClient = &http.Client{Timeout: 15 * time.Second}

type oidcMetadata struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

// oidcRefusal is a sign-in the identity provider allowed but this server refuses (unverified email, not in
// the group). The callback answers it with 403 and Message instead of a generic failure.
type oidcRefusal struct {
	Reason  string
	Message string
}

func (e *oidcRefusal) Error() string { return "oidc sign-in refused: " + e.Reason }

func NewOIDCProvider() *OIDCProvider {
	env := func(name, def string) string {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			return v
		}
		return def
	}
	return &OIDCProvider{
		Issuer:        strings.TrimSuffix(env("OIDC_ISSUER_URL", ""), "/"),
		ClientID:      env("OIDC_CLIENT_ID", ""),
		ClientSecret:  os.Getenv("OIDC_CLIENT_SECRET"),
		Scopes:        env("OIDC_SCOPES", "openid email profile"),
		GroupsClaim:   env("OIDC_GROUPS_CLAIM", "groups"),
		RequiredGroup: env("OIDC_REQUIRED_GROUP", ""),
		Label:         env("OIDC_DISPLAY_NAME", "Company sign-in"),
	}
}

func (p *OIDCProvider) Name() string         { return oidcProviderName }
func (p *OIDCProvider) Type() string         { return "oauth" }
func (p *OIDCProvider) DisplayLabel() string { return p.Label }

// IsConfigured needs an https issuer, a client ID and a client secret.
func (p *OIDCProvider) IsConfigured() bool {
	return strings.HasPrefix(p.Issuer, "https://") && p.ClientID != "" && p.ClientSecret != ""
}

func (p *OIDCProvider) ValidateCredentials(username, password string) (*ExternalUser, error) {
	return nil, fmt.Errorf("oidc provider uses OAuth flow, not direct credentials")
}

func (p *OIDCProvider) GetAuthURL(state, redirectURI string) string {
	if !p.IsConfigured() {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	meta, err := p.metadata(ctx)
	if err != nil {
		log.Printf("[AUTH_OIDC] event=refused reason=discovery_failed error=%q", err.Error())
		return ""
	}
	verifier, challenge := newSupabasePKCEPair()
	nonce := oidcRandom()
	storePKCEFlow(state, verifier, nonce)

	params := url.Values{}
	params.Set("response_type", "code")
	params.Set("client_id", p.ClientID)
	params.Set("redirect_uri", redirectURI)
	params.Set("scope", p.Scopes)
	params.Set("state", state)
	params.Set("nonce", nonce)
	params.Set("code_challenge", challenge)
	params.Set("code_challenge_method", "S256")
	sep := "?"
	if strings.Contains(meta.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	return meta.AuthorizationEndpoint + sep + params.Encode()
}

func (p *OIDCProvider) ExchangeCode(ctx context.Context, code, redirectURI, state string) (*ExternalUser, error) {
	if !p.IsConfigured() {
		return nil, fmt.Errorf("oidc provider not configured")
	}
	verifier, nonce, ok := consumePKCEFlow(state)
	if !ok || nonce == "" {
		return nil, fmt.Errorf("login session expired or already used; please sign in again")
	}
	meta, err := p.metadata(ctx)
	if err != nil {
		return nil, err
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("code_verifier", verifier)
	form.Set("client_id", p.ClientID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, meta.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("failed to create token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(url.QueryEscape(p.ClientID), url.QueryEscape(p.ClientSecret))
	resp, err := oidcHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to exchange code: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &e)
		log.Printf("[AUTH_OIDC] event=refused reason=token_exchange_failed status=%d error=%q", resp.StatusCode, e.Error)
		return nil, fmt.Errorf("token exchange failed: %s", resp.Status)
	}
	var tokens struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &tokens); err != nil || tokens.IDToken == "" {
		log.Printf("[AUTH_OIDC] event=refused reason=no_id_token")
		return nil, fmt.Errorf("the identity provider returned no ID token")
	}

	claims, err := p.verifyIDToken(ctx, meta, tokens.IDToken, nonce)
	if err != nil {
		log.Printf("[AUTH_OIDC] event=refused reason=id_token_invalid error=%q", err.Error())
		return nil, fmt.Errorf("the ID token could not be verified")
	}
	sub, _ := claims["sub"].(string)
	email := strings.ToLower(strings.TrimSpace(claimString(claims["email"])))
	domain := emailDomain(email)
	if sub == "" || email == "" {
		log.Printf("[AUTH_OIDC] event=refused reason=no_email sub_present=%t", sub != "")
		return nil, &oidcRefusal{Reason: "no_email", Message: "Your company sign-in did not share an email address."}
	}
	if !claimBool(claims["email_verified"]) {
		log.Printf("[AUTH_OIDC] event=refused reason=email_not_verified email_domain=%s", domain)
		return nil, &oidcRefusal{Reason: "email_not_verified", Message: "Your company sign-in has not verified this email address."}
	}
	groups, hasGroups := claimStrings(claims[p.GroupsClaim])
	if p.RequiredGroup != "" {
		if !hasGroups {
			log.Printf("[AUTH_OIDC] event=refused reason=groups_claim_missing claim=%s email_domain=%s", p.GroupsClaim, domain)
			return nil, &oidcRefusal{Reason: "groups_claim_missing", Message: "Your company sign-in did not say which groups you are in. Ask your administrator to add the groups claim to the ID token."}
		}
		if !slices.Contains(groups, p.RequiredGroup) {
			log.Printf("[AUTH_OIDC] event=refused reason=not_in_group email_domain=%s groups=%d group_match=false", domain, len(groups))
			return nil, &oidcRefusal{Reason: "not_in_group", Message: "You are not in the group that may use this workspace. Ask your administrator for access."}
		}
	}
	username := claimString(claims["preferred_username"])
	if username == "" {
		username = claimString(claims["name"])
	}
	if username == "" {
		username = email
	}
	log.Printf("[AUTH_OIDC] event=identity_verified email_domain=%s groups=%d group_required=%t group_match=%t",
		domain, len(groups), p.RequiredGroup != "", p.RequiredGroup == "" || slices.Contains(groups, p.RequiredGroup))
	return &ExternalUser{
		EmailVerified: true,
		ExternalID:    sub,
		Email:         email,
		Username:      username,
		Provider:      oidcProviderName,
		CreateAccount: p.RequiredGroup != "",
	}, nil
}

// oidcNewAccountSettings is the role and products of an account made at first sign-in. A role that is not
// creator, editor or viewer (admin included) makes no account: ok=false.
func oidcNewAccountSettings() (role string, products []string, ok bool) {
	role = strings.TrimSpace(os.Getenv("OIDC_NEW_ACCOUNT_ROLE"))
	if role == "" {
		role = UserRoleCreator
	}
	if role, ok = normalizeUserRole(role); !ok || role == UserRoleAdmin {
		return "", nil, false
	}
	raw := os.Getenv("OIDC_NEW_ACCOUNT_PRODUCTS")
	if strings.TrimSpace(raw) == "" {
		raw = "work"
	}
	return role, normalizeProducts(strings.Split(raw, ",")), true
}

// verifyIDToken checks the signature against the issuer's keys and the iss, aud, azp, exp and nonce claims.
func (p *OIDCProvider) verifyIDToken(ctx context.Context, meta *oidcMetadata, raw, nonce string) (jwt.MapClaims, error) {
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return p.key(ctx, meta, kid)
	},
		jwt.WithValidMethods([]string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512"}),
		jwt.WithIssuer(meta.Issuer),
		jwt.WithAudience(p.ClientID),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(time.Minute),
	)
	if err != nil {
		return nil, err
	}
	if aud, _ := claims.GetAudience(); len(aud) > 1 && claimString(claims["azp"]) != p.ClientID {
		return nil, errors.New("azp does not name this client")
	}
	if claimString(claims["nonce"]) != nonce {
		return nil, errors.New("nonce mismatch")
	}
	return claims, nil
}

func (p *OIDCProvider) metadata(ctx context.Context) (*oidcMetadata, error) {
	p.mu.Lock()
	if p.meta != nil && time.Since(p.metaAt) < oidcMetadataTTL {
		m := p.meta
		p.mu.Unlock()
		return m, nil
	}
	p.mu.Unlock()

	var m oidcMetadata
	if err := oidcGetJSON(ctx, p.Issuer+"/.well-known/openid-configuration", &m); err != nil {
		return nil, fmt.Errorf("discovery: %w", err)
	}
	if strings.TrimSuffix(m.Issuer, "/") != p.Issuer {
		return nil, fmt.Errorf("discovery: issuer %q does not match the configured issuer", m.Issuer)
	}
	for _, endpoint := range []string{m.AuthorizationEndpoint, m.TokenEndpoint, m.JWKSURI} {
		if !strings.HasPrefix(endpoint, "https://") {
			return nil, errors.New("discovery: an endpoint is missing or not https")
		}
	}
	p.mu.Lock()
	p.meta, p.metaAt = &m, time.Now()
	p.mu.Unlock()
	return &m, nil
}

// key returns the issuer's public key for kid, refetching the key set when kid is unknown (key rotation).
func (p *OIDCProvider) key(ctx context.Context, meta *oidcMetadata, kid string) (any, error) {
	p.mu.Lock()
	k, ok := p.keyLocked(kid)
	fresh := time.Since(p.keysAt) < oidcKeysMinFetch
	p.mu.Unlock()
	if ok {
		return k, nil
	}
	if fresh {
		return nil, fmt.Errorf("unknown signing key %q", kid)
	}
	var set struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			Use string `json:"use"`
			N   string `json:"n"`
			E   string `json:"e"`
			Crv string `json:"crv"`
			X   string `json:"x"`
			Y   string `json:"y"`
		} `json:"keys"`
	}
	if err := oidcGetJSON(ctx, meta.JWKSURI, &set); err != nil {
		return nil, fmt.Errorf("jwks: %w", err)
	}
	keys := map[string]any{}
	for _, jk := range set.Keys {
		if jk.Use != "" && jk.Use != "sig" {
			continue
		}
		switch jk.Kty {
		case "RSA":
			n, errN := base64.RawURLEncoding.DecodeString(jk.N)
			e, errE := base64.RawURLEncoding.DecodeString(jk.E)
			if errN != nil || errE != nil || len(e) == 0 || len(e) > 4 {
				continue
			}
			keys[jk.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		case "EC":
			curve := map[string]elliptic.Curve{"P-256": elliptic.P256(), "P-384": elliptic.P384(), "P-521": elliptic.P521()}[jk.Crv]
			x, errX := base64.RawURLEncoding.DecodeString(jk.X)
			y, errY := base64.RawURLEncoding.DecodeString(jk.Y)
			if curve == nil || errX != nil || errY != nil {
				continue
			}
			keys[jk.Kid] = &ecdsa.PublicKey{Curve: curve, X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
		}
	}
	p.mu.Lock()
	p.keys, p.keysAt = keys, time.Now()
	k, ok = p.keyLocked(kid)
	p.mu.Unlock()
	log.Printf("[AUTH_OIDC] event=keys_loaded count=%d", len(keys))
	if !ok {
		return nil, fmt.Errorf("unknown signing key %q", kid)
	}
	return k, nil
}

// keyLocked finds kid; a token without kid may use the issuer's only key.
func (p *OIDCProvider) keyLocked(kid string) (any, bool) {
	if k, ok := p.keys[kid]; ok && kid != "" {
		return k, true
	}
	if kid == "" && len(p.keys) == 1 {
		for _, k := range p.keys {
			return k, true
		}
	}
	return nil, false
}

func oidcGetJSON(ctx context.Context, target string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := oidcHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

func oidcRandom() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("oidc: crypto/rand failed: %v", err))
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func claimString(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

// claimBool accepts true or "true" (some providers send email_verified as a string).
func claimBool(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case string:
		return strings.EqualFold(strings.TrimSpace(b), "true")
	}
	return false
}

// claimStrings reads a list claim (or a single string); present=false when the claim is absent.
func claimStrings(v any) (values []string, present bool) {
	switch c := v.(type) {
	case []any:
		for _, item := range c {
			if s, ok := item.(string); ok {
				values = append(values, s)
			}
		}
		return values, true
	case string:
		return []string{c}, true
	}
	return nil, false
}

func emailDomain(email string) string {
	if at := strings.LastIndex(email, "@"); at >= 0 {
		return email[at+1:]
	}
	return ""
}
