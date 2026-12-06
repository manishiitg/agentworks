package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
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
// and records remote device activity.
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
		if directTunnelBlockedPath(p) {
			log.Printf("[DIRECT_TUNNEL] event=refused path=%s reason=local_only_route", p)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, `{"error":"This action is only available directly on your Mac."}`, http.StatusForbidden)
			return
		}

		// 5. Default-deny public (unauthenticated) API routes on the tunnel listener:
		// only /api/auth/phone/exchange and /api/health may bypass AuthMiddleware.
		if strings.HasPrefix(p, "/api/") && p != "/api/auth/phone/exchange" && p != "/api/health" && shouldSkipAuth(p) {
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
		// non-API frontend requests to it even if a stale static/index.html exists
		// on disk (matching localFrontendRedirect), rewriting Host/Origin so Vite
		// never rejects tunnel domains with 403.
		if !strings.HasPrefix(p, "/api/") && !strings.HasPrefix(p, "/ws") && !strings.HasPrefix(p, "/d/") && !strings.HasPrefix(p, "/p/") {
			if devProxy := m.devFrontendProxy(); devProxy != nil {
				devProxy.ServeHTTP(w, r)
				return
			}
		}

		next.ServeHTTP(w, r)
	})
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
	m.mu.Lock()
	backendPort := m.backendPort
	tunnelPort := m.tunnelPort
	m.mu.Unlock()
	return directTunnelDevFrontendProxy(backendPort, tunnelPort)
}

func directTunnelDevFrontendProxy(backendPort, tunnelPort int) http.Handler {
	raw := strings.TrimSpace(os.Getenv("AGENTWORKS_CLI_BROWSER_URL"))
	if raw == "" {
		return nil
	}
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
	defaultDirector := proxy.Director
	targetOrigin := target.Scheme + "://" + target.Host
	proxy.Director = func(req *http.Request) {
		defaultDirector(req)
		// Rewrite Host so Vite 6's allowedHosts check accepts tunnel domains.
		req.Host = target.Host
		if req.Header.Get("Origin") != "" {
			req.Header.Set("Origin", targetOrigin)
		}
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		log.Printf("[DIRECT_TUNNEL] event=dev_frontend_proxy_error target=%s path=%s err=%v", target.Host, r.URL.Path, err)
		http.Error(w, "Local frontend preview is unavailable.", http.StatusBadGateway)
	}
	return proxy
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
	now := time.Now().UTC().Format(time.RFC3339)
	m.mu.Lock()
	if dev, ok := m.devices[claims.ID]; ok {
		dev.SeenAt = now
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
