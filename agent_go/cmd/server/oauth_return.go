package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// A provider's sign-in page can be finished in anyone's browser. On a server with several people, a sign-in link
// started by one person and finished by another would put the second person's account (their Slack, their Google
// mailbox) into the first person's connection. So on such a server the provider's return only keeps the one-time
// code under a fresh random completion nonce (never reusing the authorize state) and sends the browser into the app,
// which finishes the sign-in signed in, and only for the person who started it. Browser-initiated starts also bind
// an HttpOnly SameSite=Lax cookie checked at the callback. A single-person installation finishes at the callback.

const (
	oauthReturnParam    = "oauth_connect"
	oauthReturnTTL      = 15 * time.Minute
	oauthBindCookieName = "aw_oauth_bind"

	oauthReturnMCP   = "mcp"
	oauthReturnGmail = "gmail"
)

type oauthReturn struct {
	state   string
	person  string
	kind    string
	code    string
	created time.Time
	timer   *time.Timer
}

var oauthReturns = struct {
	sync.Mutex
	m map[string]*oauthReturn
}{m: make(map[string]*oauthReturn)}

type oauthBrowserBinding struct {
	nonce   string
	created time.Time
}

var oauthBrowserBindings = struct {
	sync.Mutex
	m map[string]oauthBrowserBinding
}{m: make(map[string]oauthBrowserBinding)}

func oauthURLStateParam(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(u.Query().Get("state"))
}

func isHTTPSRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
		return strings.EqualFold(strings.TrimSpace(strings.Split(proto, ",")[0]), "https")
	}
	return false
}

// bindOAuthStartBrowser ties a browser-initiated OAuth state to an HttpOnly
// SameSite=Lax cookie so a callback arriving in a different browser is rejected
// before holding or exchanging any authorization code.
func bindOAuthStartBrowser(w http.ResponseWriter, r *http.Request, state string) {
	if w == nil || r == nil || strings.TrimSpace(state) == "" {
		return
	}
	nonce := ""
	if existing, err := r.Cookie(oauthBindCookieName); err == nil && len(existing.Value) >= 32 && len(existing.Value) <= 128 {
		nonce = existing.Value
	}
	if nonce == "" {
		buf := make([]byte, 24)
		if _, err := rand.Read(buf); err != nil {
			return
		}
		nonce = hex.EncodeToString(buf)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     oauthBindCookieName,
		Value:    nonce,
		Path:     "/api/",
		MaxAge:   int(oauthReturnTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r),
	})
	oauthBrowserBindings.Lock()
	for k, b := range oauthBrowserBindings.m {
		if time.Since(b.created) > oauthReturnTTL {
			delete(oauthBrowserBindings.m, k)
		}
	}
	oauthBrowserBindings.m[state] = oauthBrowserBinding{nonce: nonce, created: time.Now()}
	oauthBrowserBindings.Unlock()
}

// verifyOAuthCallbackBrowser enforces the browser-binding cookie for flows that
// were started from an HTTP browser endpoint. Headless (chat-tool) starts have
// no binding entry and rely on the fresh completion nonce + user check.
func verifyOAuthCallbackBrowser(r *http.Request, state string) bool {
	oauthBrowserBindings.Lock()
	binding, bound := oauthBrowserBindings.m[state]
	delete(oauthBrowserBindings.m, state)
	oauthBrowserBindings.Unlock()
	if !bound {
		return true
	}
	if time.Since(binding.created) > oauthReturnTTL {
		return false
	}
	if r == nil {
		return false
	}
	cookie, err := r.Cookie(oauthBindCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(binding.nonce)) == 1
}

func oauthReturnPerson(person string) string {
	person = strings.TrimSpace(person)
	if person == "" {
		return ""
	}
	return sanitizeUserIDForPath(person)
}

// oauthReturnBound reports whether a sign-in started by person must be finished by them in the app.
func oauthReturnBound(person string) bool {
	return IsMultiUserMode() && oauthReturnPerson(person) != ""
}

// holdOAuthReturn keeps the provider's code under a fresh random completion nonce
// (never reusing state, which the starter already knows) and sends the browser into the app.
func holdOAuthReturn(w http.ResponseWriter, r *http.Request, state, person, kind, code string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	nonceBuf := make([]byte, 24)
	if _, err := rand.Read(nonceBuf); err != nil {
		writeOAuthPage(w, http.StatusInternalServerError, "Sign-in could not finish", "Start the sign-in again.")
		return
	}
	completionNonce := "ret_" + hex.EncodeToString(nonceBuf)
	oauthReturns.Lock()
	for key, held := range oauthReturns.m {
		if time.Since(held.created) > oauthReturnTTL {
			if held.timer != nil {
				held.timer.Stop()
			}
			delete(oauthReturns.m, key)
			log.Printf("[OAUTH_RETURN] kind=%s event=expired reason=never_completed", held.kind)
			continue
		}
		if held.state == state {
			oauthReturns.Unlock()
			writeOAuthPage(w, http.StatusConflict, "Sign-in already received", "Return to AgentWorks to finish it.")
			return
		}
	}
	entry := &oauthReturn{state: state, person: oauthReturnPerson(person), kind: kind, code: code, created: time.Now()}
	entry.timer = time.AfterFunc(oauthReturnTTL, func() {
		oauthReturns.Lock()
		if oauthReturns.m[completionNonce] == entry {
			delete(oauthReturns.m, completionNonce)
			oauthReturns.Unlock()
			log.Printf("[OAUTH_RETURN] kind=%s event=expired reason=never_completed", entry.kind)
			return
		}
		oauthReturns.Unlock()
	})
	oauthReturns.m[completionNonce] = entry
	oauthReturns.Unlock()
	log.Printf("[OAUTH_RETURN] kind=%s event=held", kind)
	http.Redirect(w, r, "/?"+oauthReturnParam+"="+url.QueryEscape(completionNonce), http.StatusFound)
}

// takeOAuthReturn hands the held code to the person who started the sign-in.
// Any mismatch immediately discards the held authorization code so a victim's
// code can never be redeemed afterwards.
func takeOAuthReturn(token, person string) (*oauthReturn, error) {
	person = oauthReturnPerson(person)
	oauthReturns.Lock()
	defer oauthReturns.Unlock()
	held := oauthReturns.m[token]
	if held != nil && time.Since(held.created) > oauthReturnTTL {
		if held.timer != nil {
			held.timer.Stop()
		}
		delete(oauthReturns.m, token)
		log.Printf("[OAUTH_RETURN] kind=%s event=expired reason=never_completed", held.kind)
		held = nil
	}
	if held == nil {
		log.Printf("[OAUTH_RETURN] event=refused reason=expired_or_unknown")
		return nil, errors.New("This sign-in has expired or was already finished. Start it again.")
	}
	if held.timer != nil {
		held.timer.Stop()
	}
	delete(oauthReturns.m, token)
	if person == "" || held.person != person {
		name := held.person
		if claims := userClaimsForDirectoryID(held.person); claims != nil && claims.Username != "" {
			name = claims.Username
		}
		log.Printf("[OAUTH_RETURN] kind=%s event=refused reason=other_person", held.kind)
		return nil, fmt.Errorf("This sign-in was started by %s. Sign in to AgentWorks as %s in this browser and start it again.", name, name)
	}
	return held, nil
}

// handleOAuthReturnComplete finishes a held sign-in for the signed-in person: POST /api/oauth/complete {state}.
func (api *StreamingAPI) handleOAuthReturnComplete(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || claims.AccessToken != nil {
		log.Printf("[OAUTH_RETURN] event=refused reason=unauthenticated")
		writeAgentProfileError(w, http.StatusForbidden, "Sign in to AgentWorks in this browser to finish connecting.")
		return
	}
	var body struct {
		State string `json:"state"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body) != nil || strings.TrimSpace(body.State) == "" {
		log.Printf("[OAUTH_RETURN] event=refused reason=invalid_state")
		writeAgentProfileError(w, http.StatusBadRequest, "This sign-in link is not valid. Start it again.")
		return
	}
	held, err := takeOAuthReturn(body.State, claims.UserID)
	if err != nil {
		writeAgentProfileError(w, http.StatusForbidden, err.Error())
		return
	}
	switch held.kind {
	case oauthReturnGmail:
		email, err := api.finishGmailOAuth(r.Context(), r, held.state, held.code)
		if err != nil {
			log.Printf("[OAUTH_RETURN] kind=%s event=failed reason=gmail_finish err=%v", held.kind, err)
			writeAgentProfileError(w, http.StatusBadRequest, "Google sign-in could not finish: "+err.Error())
			return
		}
		message := "Google account connected."
		if email != "" {
			message = "Google account " + email + " connected."
		}
		log.Printf("[OAUTH_RETURN] kind=%s event=completed", held.kind)
		writeAgentProfileJSON(w, http.StatusOK, map[string]any{"connected": true, "message": message})
	default:
		oauthFlowsMu.RLock()
		flow := oauthFlows[held.state]
		oauthFlowsMu.RUnlock()
		if flow == nil {
			log.Printf("[OAUTH_RETURN] kind=%s event=refused reason=flow_expired", held.kind)
			writeAgentProfileError(w, http.StatusGone, "This sign-in took too long and expired. Start it again.")
			return
		}
		result := deliverOAuthFlowCode(r.Context(), flow, held.code)
		switch {
		case result.failure != "":
			log.Printf("[OAUTH_RETURN] kind=%s event=failed reason=identity_check", held.kind)
			writeAgentProfileError(w, http.StatusBadRequest, "Sign-in could not finish: "+result.failure)
		case !result.accepted:
			log.Printf("[OAUTH_RETURN] kind=%s event=refused reason=already_finished", held.kind)
			writeAgentProfileError(w, http.StatusConflict, "This sign-in was already finished. Start it again if the app still needs a sign-in.")
		case result.checking:
			log.Printf("[OAUTH_RETURN] kind=%s event=completed status=checking", held.kind)
			writeAgentProfileJSON(w, http.StatusAccepted, map[string]any{"connected": false, "message": "Still checking this account. Its status updates in the app when it is done."})
		default:
			log.Printf("[OAUTH_RETURN] kind=%s event=completed", held.kind)
			writeAgentProfileJSON(w, http.StatusOK, map[string]any{"connected": true, "message": "Signed in. The app's tools are being set up."})
		}
	}
}

type oauthFlowDelivery struct {
	accepted bool   // the flow took the code
	checking bool   // the account check was still running when we stopped waiting
	failure  string // the account check refused the sign-in
}

// deliverOAuthFlowCode gives the waiting flow its code. A flow that checks the account (ValidatesIdentity) is waited
// for briefly, so a refused account is reported where the person is looking.
func deliverOAuthFlowCode(ctx context.Context, flow *OAuthFlowState, code string) oauthFlowDelivery {
	select {
	case flow.CodeChan <- code:
	default:
		return oauthFlowDelivery{}
	}
	if !flow.ValidatesIdentity {
		return oauthFlowDelivery{accepted: true}
	}
	select {
	case <-flow.Done:
		oauthFlowsMu.RLock()
		failure := flow.Failure
		oauthFlowsMu.RUnlock()
		return oauthFlowDelivery{accepted: true, failure: failure}
	case <-time.After(45 * time.Second):
	case <-ctx.Done():
	}
	return oauthFlowDelivery{accepted: true, checking: true}
}

// writeOAuthPage renders the small page a person lands on after a provider sign-in. Title and detail are text:
// both are escaped, and the page runs no script.
func writeOAuthPage(w http.ResponseWriter, status int, title, detail string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>%s</title></head>
<body style="font-family: system-ui, -apple-system, sans-serif; text-align: center; padding: 48px;">
	<h1 style="font-size: 1.25rem;">%s</h1>
	<p>%s</p>
</body></html>`, html.EscapeString(title), html.EscapeString(title), html.EscapeString(detail))
}
