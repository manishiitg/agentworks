package server

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type directTunnelContextKey struct{}

// isDirectTunnelRequest reports whether r arrived through the local Mac app's
// dedicated Remote Control tunnel loopback listener.
func isDirectTunnelRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	v, _ := r.Context().Value(directTunnelContextKey{}).(bool)
	return v
}

// wrapTunnelHandler wraps the main AgentWorks router on the dedicated
// tunnel-only loopback listener. It enforces QR-only sign-in, blocks passwordless
// local login and Mac-only control endpoints, serves relative /runtime-config.js,
// fast-paths /auth/phone QR redemption, and records remote device activity.
func (m *directRemoteManager) wrapTunnelHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), directTunnelContextKey{}, true)
		r = r.WithContext(ctx)

		p := r.URL.Path

		// 1. Relative runtime-config.js so remote phones never call http://localhost:<port>.
		if p == "/runtime-config.js" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			w.Header().Set("Content-Type", "application/javascript")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = fmt.Fprint(w, runtimeFrontendConfigJSForDirectTunnel())
			return
		}

		// 1b. Fast-path /auth/phone on direct tunnels: redeem the short-lived one-time
		// QR code immediately in a tiny self-contained page before loading the full
		// SPA bundle (prevents 90s QR expiry on slow mobile links or source-dev Vite).
		if (p == "/auth/phone" || p == "/auth/phone/") && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Robots-Tag", "none")
			_, _ = fmt.Fprint(w, directTunnelPhoneExchangeHTML)
			return
		}

		// 2. Auth mode on the tunnel listener always advertises QR-only sign-in so
		// unauthenticated browsers show "Sign in from your Mac" instead of attempting
		// passwordless local auto-login.
		if p == "/api/auth/mode" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(AuthModeResponse{
				MultiUserMode:       true,
				QROnlyMode:          true,
				RegistrationEnabled: false,
				MessagingOnly:       false,
				Providers:           []ProviderInfo{},
			})
			return
		}

		// 3. Hard-block passwordless login/registration over the tunnel listener.
		if p == "/api/auth/login" || p == "/api/auth/register" {
			log.Printf("[DIRECT_TUNNEL] event=refused path=%s reason=qr_only_tunnel", p)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, `{"error":"Direct login is disabled on this link. Scan the one-time QR code in Remote Control on your Mac."}`, http.StatusForbidden)
			return
		}

		// 4. Hard-block Mac-only control, pairing, desktop proxy, and internal routes
		// even for authenticated phone sessions.
		if directTunnelBlockedPath(p) && !directTunnelPlaceChatPath(r) {
			log.Printf("[DIRECT_TUNNEL] event=refused path=%s reason=local_only_route", p)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, `{"error":"This action is only available directly on your Mac."}`, http.StatusForbidden)
			return
		}

		// 5. Default-deny public (unauthenticated) API routes on the tunnel listener:
		// only /api/auth/phone/exchange, /api/health, and read-only /api/capabilities
		// may bypass AuthMiddleware.
		if strings.HasPrefix(p, "/api/") &&
			p != "/api/auth/phone/exchange" &&
			p != "/api/health" &&
			p != "/api/capabilities" &&
			shouldSkipAuth(p) {
			log.Printf("[DIRECT_TUNNEL] event=refused path=%s reason=public_route_blocked_on_tunnel", p)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, `{"error":"This route is not available over Remote Control."}`, http.StatusForbidden)
			return
		}

		// 6. Track last-seen timestamp for signed-in remote devices.
		m.touchDeviceFromRequest(r)

		// 7. Source-dev frontend proxy: when AGENTWORKS_CLI_BROWSER_URL points to a
		// separate local dev server (e.g. Vite on 127.0.0.1:51733), reverse-proxy
		// non-API frontend requests through a pooled transport with gzip compression
		// even if a stale static/index.html exists on disk (matching localFrontendRedirect),
		// rewriting Host/Origin so Vite never rejects tunnel domains with 403.
		if !strings.HasPrefix(p, "/api/") && !strings.HasPrefix(p, "/ws") && !strings.HasPrefix(p, "/d/") && !strings.HasPrefix(p, "/p/") {
			if devProxy := m.devFrontendProxy(); devProxy != nil {
				serveWithOptionalGzip(devProxy, w, r)
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

const directTunnelPhoneExchangeHTML = `<!doctype html>
<html lang="en" class="dark">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="dark light">
<title>Signing in — AgentWorks</title>
<style>
  :root{color-scheme:dark light;--bg:#0b0c10;--card:#14161d;--bd:#262a36;--fg:#f3f4f6;--muted:#9ca3af;--accent:#3b82f6;--err:#ef4444}
  @media (prefers-color-scheme:light){:root{--bg:#f8fafc;--card:#ffffff;--bd:#e2e8f0;--fg:#0f172a;--muted:#64748b}}
  body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:var(--bg);color:var(--fg);font:14px/1.45 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;padding:16px}
  .card{width:100%;max-width:360px;background:var(--card);border:1px solid var(--bd);border-radius:16px;padding:24px;text-align:center;box-shadow:0 4px 20px rgba(0,0,0,.2)}
  h1{margin:0 0 8px;font-size:16px;font-weight:600}
  p{margin:0;font-size:13px;color:var(--muted)}
  .spin{width:28px;height:28px;margin:0 auto 14px;border:3px solid var(--bd);border-top-color:var(--accent);border-radius:50%;animation:s .8s linear infinite}
  .err{color:var(--err);font-weight:600;margin-bottom:8px}
  @keyframes s{to{transform:rotate(360deg)}}
</style>
</head>
<body>
<main class="card" id="box">
  <div class="spin" aria-hidden="true"></div>
  <h1>Signing in on your phone…</h1>
  <p>Verifying your one-time QR code and opening Remote Control.</p>
</main>
<script>
(async function(){
  var box = document.getElementById('box');
  function fail(msg){
    box.innerHTML = '<p class="err">QR code couldn\u2019t sign you in</p><p>' + String(msg || 'This QR code expired or was already used.').replace(/[<>&]/g, '') + '</p><p style="margin-top:12px">Open Remote Control \u2192 QR for phone in AgentWorks to scan a fresh code.</p>';
  }
  try {
    var raw = (location.hash || '').replace(/^#/, '').trim();
    var code = raw.indexOf('code=') === 0 ? raw.slice(5).trim() : raw;
    if (location.hash || location.search) { history.replaceState(null, '', '/auth/phone'); }
    if (!code || code.length < 16 || code.length > 128 || !/^[A-Za-z0-9_-]+$/.test(code)) {
      fail('This QR link is missing its sign-in code or has already been cleared.');
      return;
    }
    var res = await fetch('/api/auth/phone/exchange', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ code: code })
    });
    var data = await res.json().catch(function(){ return {}; });
    if (!res.ok || !data || !data.token) {
      fail((data && data.error) || 'This QR code expired or was already used.');
      return;
    }
    localStorage.setItem('auth_token', data.token);
    var target = (typeof data.return_to === 'string' && data.return_to.charAt(0) === '/' && data.return_to.indexOf('//') !== 0) ? data.return_to : '/';
    box.innerHTML = '<div class="spin" aria-hidden="true"></div><h1>Signed in</h1><p>Opening your project…</p>';
    location.replace(target);
  } catch (e) {
    fail('Could not reach AgentWorks. Check that Remote Control is still on.');
  }
})();
</script>
</body>
</html>
`

// directTunnelPlaceChatPath: a phone signed in to this Mac's Remote Control sees the same chats as the Mac (owner, 9
// Dec, #6758), so it may use the chats its person has on a linked machine or online through this Mac's saved
// connections. Only the chats: projects, files, sharing and the connections themselves stay on the Mac.
func directTunnelPlaceChatPath(r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, "/api/connections/")
	if !ok {
		return false
	}
	connection, path, ok := strings.Cut(rest, "/")
	if !ok || !crewTeamClientID(connection) {
		return false
	}
	path = "/" + path
	for _, prefix := range []string{"/api/agent-profiles/" + crewProfileID + "/", "/api/sessions/", "/api/session/", "/api/chat-history/sessions/"} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	// Which online projects the Team uses.
	return r.Method == http.MethodGet && strings.HasPrefix(path, "/api/crew-teams/") && strings.HasSuffix(path, "/tab")
}

// directTunnelConnectionGate admits that phone to the connection proxy in place of the Mac app's own proof.
func directTunnelConnectionGate(w http.ResponseWriter, r *http.Request) bool {
	u := GetUserFromContext(r.Context())
	if u == nil || u.AccessToken != nil || !directTunnelPlaceChatPath(r) {
		log.Printf("[DIRECT_TUNNEL] event=refused path=%s reason=not_a_place_chat", r.URL.Path)
		http.Error(w, `{"error":"This action is only available directly on your Mac."}`, http.StatusForbidden)
		return false
	}
	return true
}

func directTunnelBlockedPath(p string) bool {
	blockedPrefixes := []string{
		"/api/direct-remote",
		"/api/desktop-connections",
		"/api/connections/",
		"/api/auth/phone/code",
		"/api/auth/desktop/",
		"/api/desktop-model-proxy/",
		"/api/personal-model-proxy/",
		"/api/company-server-proxy/",
		"/api/oauth/",
		"/api/downloads/",
		"/api/hooks/",
		"/api/shared/",
		"/internal/",
		"/tools/",
		"/s/",
		vaultOAuthPrefix,
	}
	for _, prefix := range blockedPrefixes {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return p == browserExtensionConnectPath ||
		p == browserPairingSetupPath ||
		p == browserPairingPeekPath ||
		p == browserPairingRedeemPath ||
		p == vaultMCPPath
}

func (m *directRemoteManager) devFrontendProxy() http.Handler {
	raw := strings.TrimSpace(os.Getenv("AGENTWORKS_CLI_BROWSER_URL"))
	if raw == "" {
		return nil
	}
	m.mu.Lock()
	backendPort := m.backendPort
	tunnelPort := m.tunnelPort
	cacheKey := fmt.Sprintf("%s|%d|%d", raw, backendPort, tunnelPort)
	if m.devProxy != nil && m.devProxyURL == cacheKey {
		cached := m.devProxy
		m.mu.Unlock()
		return cached
	}
	m.mu.Unlock()

	proxy := buildDirectTunnelDevFrontendProxy(raw, backendPort, tunnelPort)
	if proxy == nil {
		return nil
	}

	m.mu.Lock()
	m.devProxyURL = cacheKey
	m.devProxy = proxy
	m.mu.Unlock()
	return proxy
}

func buildDirectTunnelDevFrontendProxy(raw string, backendPort, tunnelPort int) *httputil.ReverseProxy {
	target, err := url.Parse(raw)
	if err != nil || target.Host == "" || (target.Scheme != "http" && target.Scheme != "https") {
		return nil
	}
	host := target.Hostname()
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return nil
	}
	// Never proxy back to this server's own HTTP or tunnel port (packaged builds
	// serve bundled static/ directly).
	targetPort := target.Port()
	if targetPort != "" {
		if (backendPort > 0 && targetPort == strconv.Itoa(backendPort)) ||
			(tunnelPort > 0 && targetPort == strconv.Itoa(tunnelPort)) {
			return nil
		}
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 128,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
	}
	defaultDirector := proxy.Director
	targetOrigin := target.Scheme + "://" + target.Host
	proxy.Director = func(req *http.Request) {
		defaultDirector(req)
		// Rewrite Host so Vite 6+ allowedHosts check accepts tunnel domains.
		req.Host = target.Host
		if req.Header.Get("Origin") != "" {
			req.Header.Set("Origin", targetOrigin)
		}
		// Let serveWithOptionalGzip handle gzip cleanly so upstream Vite returns
		// plain bytes and we compress once on the tunnel boundary.
		if req.Header.Get("Upgrade") == "" {
			req.Header.Del("Accept-Encoding")
		}
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		log.Printf("[DIRECT_TUNNEL] event=dev_frontend_proxy_error target=%s path=%s err=%v", target.Host, r.URL.Path, err)
		http.Error(w, "Local frontend preview is unavailable.", http.StatusBadGateway)
	}
	return proxy
}

func serveWithOptionalGzip(h http.Handler, w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Upgrade") != "" || !strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip") {
		h.ServeHTTP(w, r)
		return
	}
	gw := &tunnelGzipResponseWriter{ResponseWriter: w}
	defer gw.Close()
	h.ServeHTTP(gw, r)
}

type tunnelGzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	wroteHeader bool
	useGzip     bool
}

func isCompressibleTunnelContentType(ct string) bool {
	ct = strings.ToLower(ct)
	return strings.HasPrefix(ct, "text/") ||
		strings.Contains(ct, "javascript") ||
		strings.Contains(ct, "json") ||
		strings.Contains(ct, "svg+xml")
}

func (g *tunnelGzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	hdr := g.Header()
	if code == http.StatusOK && hdr.Get("Content-Encoding") == "" && isCompressibleTunnelContentType(hdr.Get("Content-Type")) {
		g.useGzip = true
		hdr.Del("Content-Length")
		hdr.Set("Content-Encoding", "gzip")
		hdr.Add("Vary", "Accept-Encoding")
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *tunnelGzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		if g.Header().Get("Content-Type") == "" {
			g.Header().Set("Content-Type", http.DetectContentType(p))
		}
		g.WriteHeader(http.StatusOK)
	}
	if !g.useGzip {
		return g.ResponseWriter.Write(p)
	}
	if g.gz == nil {
		gw, err := gzip.NewWriterLevel(g.ResponseWriter, gzip.BestSpeed)
		if err != nil {
			g.useGzip = false
			return g.ResponseWriter.Write(p)
		}
		g.gz = gw
	}
	return g.gz.Write(p)
}

func (g *tunnelGzipResponseWriter) Flush() {
	if g.gz != nil {
		_ = g.gz.Flush()
	}
	if fl, ok := g.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (g *tunnelGzipResponseWriter) Close() {
	if g.gz != nil {
		_ = g.gz.Close()
		g.gz = nil
	}
}

func (m *directRemoteManager) touchDeviceFromRequest(r *http.Request) {
	authHeader := r.Header.Get("Authorization")
	if !strings.HasPrefix(authHeader, "Bearer ") {
		return
	}
	tokenStr := strings.TrimPrefix(authHeader, "Bearer ")
	claims := &UserClaims{}
	parsed, err := parseJWTClaimsForDeviceTouch(tokenStr, claims)
	if err != nil || !parsed || claims.ID == "" {
		return
	}
	nowTime := time.Now().UTC()
	now := nowTime.Format(time.RFC3339)
	m.mu.Lock()
	m.loadConfigLocked()
	if dev, ok := m.devices[claims.ID]; ok {
		dev.SeenAt = now
		if nowTime.Sub(m.deviceLastSaved[claims.ID]) >= directRemoteDevicePersistInterval {
			m.deviceLastSaved[claims.ID] = nowTime
			if err := m.saveConfigLocked(); err != nil {
				log.Printf("[DIRECT_TUNNEL] event=device_save_warning err=%v", err)
			}
		}
	}
	m.mu.Unlock()
}

func parseJWTClaimsForDeviceTouch(tokenString string, claims *UserClaims) (bool, error) {
	tok, err := parseDirectSessionJWT(tokenString, claims)
	if err != nil || tok == nil || !tok.Valid {
		return false, err
	}
	return true, nil
}

func friendlyDeviceNameFromUA(ua string) string {
	lower := strings.ToLower(ua)
	device := "Browser"
	switch {
	case strings.Contains(lower, "iphone"):
		device = "iPhone"
	case strings.Contains(lower, "ipad"):
		device = "iPad"
	case strings.Contains(lower, "android"):
		device = "Android phone"
	case strings.Contains(lower, "macintosh") || strings.Contains(lower, "mac os x"):
		device = "Mac"
	case strings.Contains(lower, "windows"):
		device = "Windows PC"
	case strings.Contains(lower, "linux"):
		device = "Linux"
	}
	browser := ""
	switch {
	case strings.Contains(lower, "edg/") || strings.Contains(lower, "edgios"):
		browser = "Edge"
	case strings.Contains(lower, "crios") || (strings.Contains(lower, "chrome") && !strings.Contains(lower, "edg")):
		browser = "Chrome"
	case strings.Contains(lower, "fxios") || strings.Contains(lower, "firefox"):
		browser = "Firefox"
	case strings.Contains(lower, "safari"):
		browser = "Safari"
	}
	if browser != "" && device != "Browser" {
		return device + " · " + browser
	}
	if browser != "" {
		return browser
	}
	return device
}
