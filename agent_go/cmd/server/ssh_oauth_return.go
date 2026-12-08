package server

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
)

// Sign-in for a project on an SSH machine (Slack as me, Google, GitHub). The machine has no
// address a browser can reach, so the Mac's proxy has it send the provider back to this Mac's own
// callback address (the one the Mac's own sign-ins already use), passes the machine's
// browser-binding cookie through, and hands the return to that machine here. The machine still
// checks the state and the cookie itself; the Mac only routes.

type sshOAuthReturn struct {
	owner, connID string
	created       time.Time
}

var sshOAuthReturns = struct {
	sync.Mutex
	m map[string]sshOAuthReturn
}{m: map[string]sshOAuthReturn{}}

// sshOAuthForwardedOrigin sets the forwarded host/proto so the machine builds this Mac's own
// callback address (deriveOAuthRedirectURI there honours X-Forwarded-Host).
func sshOAuthForwardedOrigin(out http.Header, r *http.Request) {
	callback, err := url.Parse(deriveOAuthRedirectURI(r))
	if err != nil || callback.Host == "" {
		return
	}
	out.Set("X-Forwarded-Host", callback.Host)
	out.Set("X-Forwarded-Proto", callback.Scheme)
}

// keepSSHOAuthBindCookie keeps only the machine's sign-in binding cookie from its response (every
// other cookie is still dropped) and remembers which machine issued it.
func keepSSHOAuthBindCookie(resp *http.Response, owner, connID string) {
	cookies := resp.Cookies()
	resp.Header.Del("Set-Cookie")
	for _, ck := range cookies {
		if ck.Name != oauthBindCookieName || len(ck.Value) < 32 || len(ck.Value) > 128 {
			continue
		}
		sshOAuthReturns.Lock()
		for nonce, ret := range sshOAuthReturns.m {
			if time.Since(ret.created) > oauthReturnTTL {
				delete(sshOAuthReturns.m, nonce)
			}
		}
		sshOAuthReturns.m[ck.Value] = sshOAuthReturn{owner: owner, connID: connID, created: time.Now()}
		sshOAuthReturns.Unlock()
		resp.Header.Add("Set-Cookie", (&http.Cookie{Name: oauthBindCookieName, Value: ck.Value, Path: "/api/", MaxAge: int(oauthReturnTTL.Seconds()), HttpOnly: true, SameSite: http.SameSiteLaxMode}).String())
		log.Printf("[SSH_OAUTH] event=sign_in_started connection=%s", connID)
	}
}

// oauthStatePendingHere reports whether this installation started the sign-in itself.
func oauthStatePendingHere(state string) bool {
	if services.HasPendingGmailOAuthState(state) {
		return true
	}
	githubPending.Lock()
	_, github := githubPending.m[state]
	githubPending.Unlock()
	if github {
		return true
	}
	oauthFlowsMu.RLock()
	_, flow := oauthFlows[state]
	oauthFlowsMu.RUnlock()
	return flow
}

// forwardSSHOAuthReturn hands a provider's return to the SSH machine that started the sign-in and
// shows its page. It reports false when the return belongs to this installation. The machine is found by
// its binding cookie, or, for sign-ins that set none (Slack as me, links an agent gives in chat), by asking
// each connected machine whether the state is its own.
func forwardSSHOAuthReturn(w http.ResponseWriter, r *http.Request, state string) bool {
	if state == "" || oauthStatePendingHere(state) {
		return false
	}
	var ret sshOAuthReturn
	matched, bindCookie := false, ""
	if ck, err := r.Cookie(oauthBindCookieName); err == nil {
		sshOAuthReturns.Lock()
		ret, matched = sshOAuthReturns.m[ck.Value]
		delete(sshOAuthReturns.m, ck.Value)
		sshOAuthReturns.Unlock()
		if matched {
			bindCookie = ck.Value
		}
	}
	if !matched {
		if ret, matched = sshOAuthReturnByState(r.Context(), state); !matched {
			return false
		}
	}
	if time.Since(ret.created) > oauthReturnTTL {
		log.Printf("[SSH_OAUTH] event=return_refused connection=%s reason=expired", ret.connID)
		writeOAuthPage(w, http.StatusBadRequest, "Sign-in expired", "Close this window and try again from the app.")
		return true
	}
	c, err := desktopConnectionFor(ret.owner, ret.connID)
	if err != nil || c.Kind != desktopConnectionKindSSH {
		log.Printf("[SSH_OAUTH] event=return_refused connection=%s reason=connection_not_found", ret.connID)
		writeOAuthPage(w, http.StatusBadGateway, "Machine not connected", "Connect to the SSH machine in the app, then try signing in again.")
		return true
	}
	target, err := url.Parse(strings.TrimRight(c.Server, "/") + "/api/oauth/callback")
	if err != nil {
		writeOAuthPage(w, http.StatusBadGateway, "Machine not connected", "Connect to the SSH machine in the app, then try signing in again.")
		return true
	}
	target.RawQuery = r.URL.RawQuery
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		writeOAuthPage(w, http.StatusBadGateway, "Sign-in could not finish", "Close this window and try again from the app.")
		return true
	}
	if bindCookie != "" {
		req.Header.Set("Cookie", (&http.Cookie{Name: oauthBindCookieName, Value: bindCookie}).String())
	}
	normal, _ := desktopProxyTransports()
	client := &http.Client{Transport: normal, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("[SSH_OAUTH] event=return_failed connection=%s reason=unreachable", ret.connID)
		writeOAuthPage(w, http.StatusBadGateway, "Machine not reachable", "The SSH machine did not answer. Check it is connected in the app, then try signing in again.")
		return true
	}
	defer resp.Body.Close()
	log.Printf("[SSH_OAUTH] event=return_forwarded connection=%s status=%d", ret.connID, resp.StatusCode)
	w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 1<<20))
	return true
}

// sshOAuthReturnByState asks each connected SSH machine whether it started the sign-in with this state.
func sshOAuthReturnByState(ctx context.Context, state string) (sshOAuthReturn, bool) {
	online := sshTunnels.Online()
	for _, t := range online {
		askCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		pending := sshMachineHasOAuthState(askCtx, t, state)
		cancel()
		if pending {
			log.Printf("[SSH_OAUTH] event=return_matched_by_state connection=%s machines_asked=%d", t.id, len(online))
			return sshOAuthReturn{owner: t.owner, connID: t.id, created: time.Now()}, true
		}
	}
	if len(online) > 0 {
		log.Printf("[SSH_OAUTH] event=return_not_matched machines_asked=%d reason=no_machine_started_it", len(online))
	}
	return sshOAuthReturn{}, false
}

func sshMachineHasOAuthState(ctx context.Context, t sshOnlineTunnel, state string) bool {
	cfg := t.cfg
	c := desktopConnection{ID: t.id, Kind: desktopConnectionKindSSH, SSH: &cfg}
	resp, err := crewTeamRemoteDo(ctx, t.owner, c, http.MethodGet, "/api/oauth/pending?state="+url.QueryEscape(state), "application/json", nil)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var out struct {
		Pending bool `json:"pending"`
	}
	return resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&out) == nil && out.Pending
}

// handleOAuthPending answers GET /api/oauth/pending?state=: whether this installation started that sign-in. The
// Mac that added this machine asks it to route a provider's return here (signed in, so only the owner's Mac asks).
func handleOAuthPending(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	writeAgentProfileJSON(w, http.StatusOK, map[string]bool{"pending": state != "" && len(state) <= 512 && oauthStatePendingHere(state)})
}
