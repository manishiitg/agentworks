package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// When --listen-unix is active in single-user local mode, unauthenticated
// single-user login must succeed only over the private Unix socket and be
// refused on loopback TCP so other local accounts cannot mint a JWT.
func TestSingleUserLoginRequiresUnixSocketWhenConfigured(t *testing.T) {
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "")
	t.Setenv("AUTH_SECRET", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")

	api := &StreamingAPI{requireUnixSocketForLocalLogin: true}

	// Plain TCP loopback request must be refused with 403.
	tcpReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader("{}"))
	tcpReq.RemoteAddr = "127.0.0.1:54321"
	tcpRec := httptest.NewRecorder()
	api.handleLogin(tcpRec, tcpReq)
	if tcpRec.Code != http.StatusForbidden {
		t.Fatalf("TCP login status = %d, want 403 (body=%s)", tcpRec.Code, tcpRec.Body.String())
	}

	// Request arriving over the Unix socket handler must succeed and return a JWT.
	unixReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader("{}"))
	unixReq.RemoteAddr = "@"
	unixRec := httptest.NewRecorder()
	withUnixSocketRequest(http.HandlerFunc(api.handleLogin)).ServeHTTP(unixRec, unixReq)
	if unixRec.Code != http.StatusOK {
		t.Fatalf("Unix socket login status = %d, want 200 (body=%s)", unixRec.Code, unixRec.Body.String())
	}
	var resp AuthResponse
	if err := json.Unmarshal(unixRec.Body.Bytes(), &resp); err != nil || resp.Token == "" {
		t.Fatalf("Unix socket login did not return a token: err=%v body=%s", err, unixRec.Body.String())
	}

	// Without requireUnixSocketForLocalLogin, loopback TCP login keeps working.
	api.requireUnixSocketForLocalLogin = false
	openRec := httptest.NewRecorder()
	api.handleLogin(openRec, tcpReq)
	if openRec.Code != http.StatusOK {
		t.Fatalf("unrestricted TCP login status = %d, want 200", openRec.Code)
	}
}

// /runtime-config.js must emit same-origin relative URLs ("", "/api/wp") over
// the Unix socket listener, over SSH port forwards whose local port differs
// from actualPort, or when AGENTWORKS_RELATIVE_FRONTEND_URLS=true, while
// preserving http://localhost:<actualPort> for direct matching-port requests.
func TestRuntimeFrontendConfigRelativeForUnixAndTunneledPorts(t *testing.T) {
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("WORKSPACE_API_TOKEN", "test-workspace-token")
	t.Setenv("AGENTWORKS_RELATIVE_FRONTEND_URLS", "")

	// Direct matching-port request keeps absolute localhost URL.
	directReq := httptest.NewRequest(http.MethodGet, "http://localhost:48180/runtime-config.js", nil)
	if shouldUseRelativeFrontendConfig(directReq, 48180) {
		t.Fatal("matching-port direct request unexpectedly switched to relative URLs")
	}

	// Tunneled request where ssh -L uses a different local port must use relative URLs.
	tunneledReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:51001/runtime-config.js", nil)
	if !shouldUseRelativeFrontendConfig(tunneledReq, 48180) {
		t.Fatal("tunneled mismatched-port request did not use relative URLs")
	}

	// Unix socket request always uses relative URLs and skips localFrontendRedirect.
	var unixRelative bool
	var unixRedirect string
	t.Setenv("PUBLIC_URL", "http://127.0.0.1:5173")
	withUnixSocketRequest(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		unixRelative = shouldUseRelativeFrontendConfig(r, 48180)
		unixRedirect = localFrontendRedirect(r)
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "http://localhost:48180/", nil))
	if !unixRelative {
		t.Fatal("unix socket request did not use relative runtime-config URLs")
	}
	if unixRedirect != "" {
		t.Fatalf("unix socket request triggered localFrontendRedirect = %q, want empty", unixRedirect)
	}

	// Explicit env override works even on matching port.
	t.Setenv("AGENTWORKS_RELATIVE_FRONTEND_URLS", "true")
	if !shouldUseRelativeFrontendConfig(directReq, 48180) {
		t.Fatal("AGENTWORKS_RELATIVE_FRONTEND_URLS=true did not enable relative URLs")
	}
	js := runtimeFrontendConfigJSForDirectTunnel()
	if !strings.Contains(js, `apiBaseUrl: ""`) || !strings.Contains(js, `workspaceApiBaseUrl: "/api/wp"`) {
		t.Fatalf("relative runtime-config.js missing expected URLs: %s", js)
	}
}
