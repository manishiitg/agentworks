package server

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const directTunnelProjectNotAllowedMessage = "This project isn't on Remote Control. Open it on your Mac and turn on Remote Control to reach it here."

type directTunnelContextKey struct{}

// isDirectTunnelContext reports whether ctx came from the local Mac app's
// dedicated Remote Control tunnel loopback listener.
func isDirectTunnelContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(directTunnelContextKey{}).(bool)
	return v
}

// isDirectTunnelRequest reports whether r arrived through the local Mac app's
// dedicated Remote Control tunnel loopback listener.
func isDirectTunnelRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	return isDirectTunnelContext(r.Context())
}

func writeDirectTunnelProjectForbidden(w http.ResponseWriter, r *http.Request, projectID string) {
	pathStr := ""
	if r != nil && r.URL != nil {
		pathStr = r.URL.Path
	}
	log.Printf("[DIRECT_TUNNEL] event=refused path=%s project=%q reason=project_not_allowed", pathStr, projectID)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": directTunnelProjectNotAllowedMessage,
		"code":  "direct_project_not_allowed",
	})
}

func directTunnelProjectIDFromReturnTo(returnTo string) string {
	clean := strings.TrimSpace(returnTo)
	if idx := strings.IndexAny(clean, "?#"); idx >= 0 {
		clean = clean[:idx]
	}
	rest, ok := strings.CutPrefix(clean, "/projects/")
	if !ok || rest == "" {
		return ""
	}
	seg, _, _ := strings.Cut(rest, "/")
	if decoded, err := url.PathUnescape(seg); err == nil {
		seg = decoded
	}
	return strings.TrimSpace(seg)
}

func (api *StreamingAPI) directTunnelSessionWorkspacePath(sessionID string) (string, string, bool) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || api == nil {
		return "", "", false
	}
	if s, ok := api.getActiveSession(sid); ok && s != nil {
		ws := strings.TrimSpace(s.WorkspacePath)
		pid, _ := directTunnelProjectIDForWorkspacePath(ws)
		return ws, pid, true
	}
	return "", "", false
}

// checkDirectTunnelProjectScope enforces the per-project Direct Remote Control
// allowlist on URL paths, query parameters, and live session routes at the tunnel boundary.
func (m *directRemoteManager) checkDirectTunnelProjectScope(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	if !strings.HasPrefix(p, "/api/") {
		return true
	}
	// /api/crews/{project}/...
	if rest, ok := strings.CutPrefix(p, "/api/crews/"); ok {
		seg, _, _ := strings.Cut(rest, "/")
		if decoded, err := url.PathUnescape(seg); err == nil {
			seg = decoded
		}
		if seg != "" && !m.AllowsProject(seg) {
			writeDirectTunnelProjectForbidden(w, r, seg)
			return false
		}
	}
	// /api/agent-profiles/{id}/projects/{project_id}/...
	if rest, ok := strings.CutPrefix(p, "/api/agent-profiles/"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) >= 3 && parts[1] == "projects" && parts[2] != "" && parts[2] != "reserve" {
			pid := parts[2]
			if decoded, err := url.PathUnescape(pid); err == nil {
				pid = decoded
			}
			if !m.AllowsProject(pid) {
				writeDirectTunnelProjectForbidden(w, r, pid)
				return false
			}
		}
	}
	// /api/sessions/{session_id}/... (skip /api/sessions/active which filters per-session)
	if rest, ok := strings.CutPrefix(p, "/api/sessions/"); ok {
		seg, _, _ := strings.Cut(rest, "/")
		if seg != "" && seg != "active" {
			m.mu.Lock()
			resolver := m.sessionWorkspaceResolver
			m.mu.Unlock()
			if resolver != nil {
				if wsPath, pid, known := resolver(seg); known {
					if pid != "" {
						if !m.AllowsProject(pid) {
							writeDirectTunnelProjectForbidden(w, r, pid)
							return false
						}
					} else if wsPath != "" && !m.AllowsWorkspacePath(wsPath) {
						writeDirectTunnelProjectForbidden(w, r, wsPath)
						return false
					}
				}
			}
		}
	}
	q := r.URL.Query()
	for _, key := range []string{"project_id", "crew_id", "mac_project"} {
		if val := strings.TrimSpace(q.Get(key)); val != "" {
			if !m.AllowsProject(val) {
				writeDirectTunnelProjectForbidden(w, r, val)
				return false
			}
		}
	}
	for _, key := range []string{"workspace_path", "folder"} {
		if val := strings.TrimSpace(q.Get(key)); val != "" {
			if pid, isScoped := directTunnelProjectIDForWorkspacePath(val); isScoped {
				if pid == "" || !m.AllowsProject(pid) {
					writeDirectTunnelProjectForbidden(w, r, pid)
					return false
				}
			}
		}
	}
	return true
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

		// 5b. Enforce per-project Direct Remote Control allowlist on URL/query/session routes.
		if !m.checkDirectTunnelProjectScope(w, r) {
			return
		}

		// 6. Track last-seen timestamp for signed-in remote devices.
		m.touchDeviceFromRequest(r)

		// 7. Source-dev frontend proxy: when AGENTWORKS_CLI_BROWSER_URL points to a
		// separate local dev server (e.g. Vite on 127.0.0.1:51733), reverse-proxy
		// non-API frontend requests through a pooled transport with cache-header
		// normalization and gzip compression even if a stale static/index.html exists
		// on disk (matching localFrontendRedirect), rewriting Host/Origin so Vite
		// never rejects tunnel domains with 403.
		if !strings.HasPrefix(p, "/api/") && !strings.HasPrefix(p, "/ws") && !strings.HasPrefix(p, "/d/") && !strings.HasPrefix(p, "/p/") {
			if devProxy := m.devFrontendProxy(); devProxy != nil {
				serveWithOptionalGzip(devProxy, w, r, &m.perf, true)
				return
			}
		}

		// 8. Packaged static assets and compressible JSON API responses over the
		// tunnel also get gzip compression (skipping WebSockets, SSE/no-transform,
		// HEAD, and Range requests).
		serveWithOptionalGzip(next, w, r, &m.perf, false)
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
	for _, prefix := range []string{"/api/agent-profiles/" + crewProfileID + "/", "/api/sessions/", "/api/session/", "/api/chat-history/sessions/", "/api/needs-you/"} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	if r.Method == http.MethodGet && (path == "/api/header-summary" || path == "/api/needs-you") {
		return true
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

	proxy := buildDirectTunnelDevFrontendProxy(raw, backendPort, tunnelPort, &m.perf)
	if proxy == nil {
		return nil
	}

	m.mu.Lock()
	m.devProxyURL = cacheKey
	m.devProxy = proxy
	m.mu.Unlock()
	return proxy
}

func buildDirectTunnelDevFrontendProxy(raw string, backendPort, tunnelPort int, perf *directTunnelPerfTracker) *httputil.ReverseProxy {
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
	proxy.ModifyResponse = func(res *http.Response) error {
		if res == nil || res.Request == nil || res.Request.URL == nil {
			return nil
		}
		if directTunnelApplyDevCacheHeaders(res.Request.URL.Path, res.Request.URL.RawQuery, res.StatusCode, res.Header) && perf != nil {
			perf.cacheRewritten.Add(1)
		}
		return nil
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		log.Printf("[DIRECT_TUNNEL] event=dev_frontend_proxy_error target=%s path=%s err=%v", target.Host, r.URL.Path, err)
		http.Error(w, "Local frontend preview is unavailable.", http.StatusBadGateway)
	}
	return proxy
}

// directTunnelApplyDevCacheHeaders upgrades Vite dev-server Cache-Control headers
// on the remote tunnel boundary so mobile browsers don't revalidate hundreds of
// unbundled modules with 304 round-trips on every reload, while keeping HTML,
// runtime config, PWA manifests, and the push service worker uncached.
func directTunnelApplyDevCacheHeaders(urlPath, rawQuery string, statusCode int, hdr http.Header) bool {
	if statusCode != http.StatusOK && statusCode != http.StatusNotModified {
		return false
	}
	ct := strings.ToLower(hdr.Get("Content-Type"))
	if strings.Contains(ct, "text/html") {
		return false
	}
	switch urlPath {
	case "", "/", "/index.html", "/runtime-config.js", "/caplayer-config.js", "/manifest.json", "/manifest.webmanifest", "/notify-sw.js", "/auth/phone", "/auth/phone/":
		return false
	}
	setIfDifferent := func(val string) bool {
		if hdr.Get("Cache-Control") == val {
			return false
		}
		hdr.Set("Cache-Control", val)
		return true
	}
	if strings.HasPrefix(urlPath, "/node_modules/.vite/deps/") && strings.Contains(rawQuery, "v=") {
		return setIfDifferent("public, max-age=31536000, immutable")
	}
	if strings.HasPrefix(urlPath, "/src/") ||
		strings.HasPrefix(urlPath, "/@vite/") ||
		strings.HasPrefix(urlPath, "/@fs/") ||
		strings.HasPrefix(urlPath, "/@id/") ||
		urlPath == "/@react-refresh" ||
		strings.HasPrefix(urlPath, "/node_modules/") {
		return setIfDifferent("private, max-age=120, stale-while-revalidate=86400")
	}
	switch strings.ToLower(path.Ext(urlPath)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".svg", ".ico", ".woff", ".woff2", ".ttf", ".otf":
		existing := strings.ToLower(strings.TrimSpace(hdr.Get("Cache-Control")))
		if existing == "" || existing == "no-cache" {
			return setIfDifferent("public, max-age=86400, stale-while-revalidate=604800")
		}
	}
	return false
}

const directTunnelPerfSummaryInterval = 60 * time.Second

type directTunnelPerfTracker struct {
	requests        atomic.Int64
	devProxy        atomic.Int64
	gzipResponses   atomic.Int64
	rawBytes        atomic.Int64
	wireBytes       atomic.Int64
	cacheRewritten  atomic.Int64
	notModified     atomic.Int64
	sseSkipped      atomic.Int64
	totalMs         atomic.Int64
	windowStartNano atomic.Int64
	flushMu         sync.Mutex
}

func (p *directTunnelPerfTracker) record(devProxy, gzipped, sseSkipped, notModified bool, rawBytes, wireBytes, elapsedMs int64) {
	if p == nil {
		return
	}
	now := time.Now().UnixNano()
	if p.windowStartNano.Load() == 0 {
		p.windowStartNano.CompareAndSwap(0, now)
	}
	p.requests.Add(1)
	if devProxy {
		p.devProxy.Add(1)
	}
	if gzipped {
		p.gzipResponses.Add(1)
	}
	if sseSkipped {
		p.sseSkipped.Add(1)
	}
	if notModified {
		p.notModified.Add(1)
	}
	if rawBytes > 0 {
		p.rawBytes.Add(rawBytes)
	}
	if wireBytes > 0 {
		p.wireBytes.Add(wireBytes)
	}
	if elapsedMs > 0 {
		p.totalMs.Add(elapsedMs)
	}
	start := p.windowStartNano.Load()
	if start > 0 && time.Duration(now-start) >= directTunnelPerfSummaryInterval {
		p.flushSummary(now)
	}
}

func (p *directTunnelPerfTracker) flushSummary(nowNano int64) {
	p.flushMu.Lock()
	defer p.flushMu.Unlock()
	start := p.windowStartNano.Load()
	if start == 0 || time.Duration(nowNano-start) < directTunnelPerfSummaryInterval {
		return
	}
	p.windowStartNano.Store(nowNano)
	reqs := p.requests.Swap(0)
	if reqs == 0 {
		return
	}
	dev := p.devProxy.Swap(0)
	gz := p.gzipResponses.Swap(0)
	raw := p.rawBytes.Swap(0)
	wire := p.wireBytes.Swap(0)
	rewritten := p.cacheRewritten.Swap(0)
	notMod := p.notModified.Swap(0)
	sse := p.sseSkipped.Swap(0)
	totalMs := p.totalMs.Swap(0)
	windowSec := max(int64(1), int64(time.Duration(nowNano-start)/time.Second))
	savedPct := int64(0)
	if raw > 0 && raw >= wire {
		savedPct = ((raw - wire) * 100) / raw
	}
	avgMs := totalMs / reqs
	log.Printf("[DIRECT_TUNNEL_PERF] window_s=%d requests=%d dev_proxy=%d gzip_responses=%d raw_bytes=%d wire_bytes=%d saved_pct=%d cache_rewritten=%d not_modified=%d sse_skipped=%d avg_ms=%d",
		windowSec, reqs, dev, gz, raw, wire, savedPct, rewritten, notMod, sse, avgMs)
}

var tunnelGzipWriterPool = sync.Pool{
	New: func() any {
		gw, err := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		if err != nil {
			return nil
		}
		return gw
	},
}

func serveWithOptionalGzip(h http.Handler, w http.ResponseWriter, r *http.Request, perf *directTunnelPerfTracker, isDevProxy bool) {
	start := time.Now()
	// Bypass wrapper completely for WebSocket upgrades so http.Hijacker works untouched.
	if r.Header.Get("Upgrade") != "" {
		h.ServeHTTP(w, r)
		perf.record(isDevProxy, false, false, false, 0, 0, time.Since(start).Milliseconds())
		return
	}
	acceptGzip := r.Method != http.MethodHead &&
		r.Header.Get("Range") == "" &&
		strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip")
	cw := &tunnelCountingResponseWriter{ResponseWriter: w}
	gw := &tunnelGzipResponseWriter{
		ResponseWriter: cw,
		acceptGzip:     acceptGzip,
	}
	defer func() {
		gw.Close()
		perf.record(isDevProxy, gw.useGzip, gw.sseSkipped, gw.statusCode == http.StatusNotModified, gw.rawBytes, cw.bytesWritten, time.Since(start).Milliseconds())
	}()
	h.ServeHTTP(gw, r)
}

type tunnelCountingResponseWriter struct {
	http.ResponseWriter
	bytesWritten int64
}

func (c *tunnelCountingResponseWriter) Write(p []byte) (int, error) {
	n, err := c.ResponseWriter.Write(p)
	c.bytesWritten += int64(n)
	return n, err
}

func (c *tunnelCountingResponseWriter) Flush() {
	if fl, ok := c.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (c *tunnelCountingResponseWriter) Unwrap() http.ResponseWriter {
	return c.ResponseWriter
}

type tunnelGzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	acceptGzip  bool
	wroteHeader bool
	useGzip     bool
	sseSkipped  bool
	statusCode  int
	rawBytes    int64
}

func isCompressibleTunnelContentType(ct string) bool {
	ct = strings.ToLower(ct)
	if strings.HasPrefix(ct, "text/event-stream") {
		return false
	}
	return strings.HasPrefix(ct, "text/") ||
		strings.Contains(ct, "javascript") ||
		strings.Contains(ct, "json") ||
		strings.Contains(ct, "svg+xml") ||
		strings.Contains(ct, "xml") ||
		strings.Contains(ct, "wasm")
}

func (g *tunnelGzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	g.statusCode = code
	hdr := g.Header()
	ct := hdr.Get("Content-Type")
	cc := strings.ToLower(hdr.Get("Cache-Control"))
	if strings.HasPrefix(strings.ToLower(ct), "text/event-stream") || strings.Contains(cc, "no-transform") {
		g.sseSkipped = true
	} else if g.acceptGzip && code == http.StatusOK && hdr.Get("Content-Encoding") == "" && isCompressibleTunnelContentType(ct) {
		g.useGzip = true
		hdr.Del("Content-Length")
		hdr.Set("Content-Encoding", "gzip")
		if !strings.Contains(strings.ToLower(strings.Join(hdr.Values("Vary"), ",")), "accept-encoding") {
			hdr.Add("Vary", "Accept-Encoding")
		}
		// RFC 9110 §8.8.3.3: weaken strong ETag when content-coding is applied on the fly.
		if etag := strings.TrimSpace(hdr.Get("ETag")); strings.HasPrefix(etag, `"`) {
			hdr.Set("ETag", "W/"+etag)
		}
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
	g.rawBytes += int64(len(p))
	if !g.useGzip {
		return g.ResponseWriter.Write(p)
	}
	if g.gz == nil {
		if pooled, ok := tunnelGzipWriterPool.Get().(*gzip.Writer); ok && pooled != nil {
			pooled.Reset(g.ResponseWriter)
			g.gz = pooled
		} else {
			gw, err := gzip.NewWriterLevel(g.ResponseWriter, gzip.BestSpeed)
			if err != nil {
				g.useGzip = false
				return g.ResponseWriter.Write(p)
			}
			g.gz = gw
		}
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

func (g *tunnelGzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}

func (g *tunnelGzipResponseWriter) Close() {
	if g.gz != nil {
		_ = g.gz.Close()
		g.gz.Reset(io.Discard)
		tunnelGzipWriterPool.Put(g.gz)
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
	isPWA := requestHasStandaloneDisplay(r)
	var detectedDevice string
	m.mu.Lock()
	m.loadConfigLocked()
	if dev, ok := m.devices[claims.ID]; ok {
		dev.SeenAt = now
		promotedPWA := isPWA && !dev.PWA
		if promotedPWA {
			dev.PWA = true
			detectedDevice = dev.Name
		}
		if promotedPWA || nowTime.Sub(m.deviceLastSaved[claims.ID]) >= directRemoteDevicePersistInterval {
			m.deviceLastSaved[claims.ID] = nowTime
			if err := m.saveConfigLocked(); err != nil {
				log.Printf("[DIRECT_TUNNEL] event=device_save_warning err=%v", err)
			}
		}
	}
	m.mu.Unlock()
	if detectedDevice != "" {
		log.Printf("[DIRECT_TUNNEL] event=device_pwa_detected session_id=%s device=%q", claims.ID, detectedDevice)
	}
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
