package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/sealbox"
)

func setupDirectRemoteTestRouter(t *testing.T) (*mux.Router, *directRemoteManager, string) {
	t.Helper()
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AUTH_SECRET", "test-direct-remote-secret-0123456789abcdef")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DISABLE_DIRECT_REMOTE", "")

	// Isolate manager & phone login store per test.
	prevManager := directRemote
	prevPhoneLogins := phoneLogins
	mgr := newDirectRemoteManager()
	directRemote = mgr
	phoneLogins = newPhoneLoginStore()
	t.Cleanup(func() {
		mgr.Stop()
		directRemote = prevManager
		phoneLogins = prevPhoneLogins
	})

	api := &StreamingAPI{}
	router := mux.NewRouter()
	router.Use(AuthMiddleware)
	apiRouter := router.PathPrefix("/api").Subrouter()
	apiRouter.HandleFunc("/auth/login", api.handleLogin).Methods("POST")
	apiRouter.HandleFunc("/auth/mode", api.handleGetAuthMode).Methods("GET")
	apiRouter.HandleFunc("/auth/me", api.handleGetCurrentUser).Methods("GET")
	apiRouter.HandleFunc("/capabilities", api.handleCapabilities).Methods("GET")
	apiRouter.HandleFunc("/auth/phone/code", api.handlePhoneLoginCreate).Methods("POST")
	apiRouter.HandleFunc("/auth/phone/code/{code_id}", api.handlePhoneLoginCode).Methods("GET", "DELETE")
	apiRouter.HandleFunc("/auth/phone/exchange", api.handlePhoneLoginExchange).Methods("POST")
	apiRouter.HandleFunc("/direct-remote/status", api.handleDirectRemoteStatus).Methods("GET")
	apiRouter.HandleFunc("/direct-remote/start", api.handleDirectRemoteStart).Methods("POST")
	apiRouter.HandleFunc("/direct-remote/stop", api.handleDirectRemoteStop).Methods("POST")
	apiRouter.HandleFunc("/direct-remote/projects", api.handleDirectRemoteProjects).Methods("PUT", "POST")
	apiRouter.HandleFunc("/direct-remote/qr", api.handleDirectRemoteQRCreate).Methods("POST")
	apiRouter.HandleFunc("/direct-remote/qr/{code_id}", api.handleDirectRemoteQRCode).Methods("GET", "DELETE")
	apiRouter.HandleFunc("/direct-remote/devices", api.handleDirectRemoteRevokeDevice).Methods("DELETE")
	apiRouter.HandleFunc("/direct-remote/devices/{session_id}", api.handleDirectRemoteRevokeDevice).Methods("DELETE")
	router.HandleFunc("/runtime-config.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		if isDirectTunnelRequest(r) {
			fmt.Fprint(w, runtimeFrontendConfigJSForDirectTunnel())
			return
		}
		fmt.Fprint(w, runtimeFrontendConfigJS(45678, "http://localhost:45679"))
	}).Methods("GET")

	mgr.setHandler(router)

	localToken, err := GenerateJWT("default", "user", "")
	if err != nil {
		t.Fatalf("GenerateJWT: %v", err)
	}
	return router, mgr, localToken
}

func TestDirectRemoteTunnelSecurityGateAndDeviceRevocation(t *testing.T) {
	router, mgr, localToken := setupDirectRemoteTestRouter(t)
	tunnelHandler := mgr.wrapTunnelHandler(router)

	// Simulate an active tunnel URL so QR creation succeeds on the local handler.
	mgr.mu.Lock()
	mgr.status = directRemoteStatusOn
	mgr.method = directRemoteMethodInstant
	mgr.url = "https://amber-cedar-4821.trycloudflare.com"
	mgr.allowedProjects["demo"] = struct{}{}
	mgr.mu.Unlock()

	// 1. Tunnel blocks passwordless POST /api/auth/login.
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for /api/auth/login over tunnel, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Tunnel /api/auth/mode advertises QR-only mode with no providers.
	req = httptest.NewRequest(http.MethodGet, "/api/auth/mode", nil)
	rec = httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /api/auth/mode over tunnel, got %d", rec.Code)
	}
	var modeResp AuthModeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &modeResp); err != nil {
		t.Fatalf("decode auth mode: %v", err)
	}
	if !modeResp.MultiUserMode || !modeResp.QROnlyMode || len(modeResp.Providers) != 0 {
		t.Fatalf("expected multi_user_mode=true qr_only_mode=true providers=[], got %+v", modeResp)
	}

	// 3. Tunnel /runtime-config.js returns relative API URLs (no localhost leak).
	req = httptest.NewRequest(http.MethodGet, "/runtime-config.js", nil)
	rec = httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /runtime-config.js, got %d", rec.Code)
	}
	cfgJS := rec.Body.String()
	if !strings.Contains(cfgJS, `apiBaseUrl: ""`) || !strings.Contains(cfgJS, `workspaceApiBaseUrl: "/api/wp"`) {
		t.Fatalf("expected relative runtime config over tunnel, got:\n%s", cfgJS)
	}
	if strings.Contains(cfgJS, "localhost:45678") {
		t.Fatalf("tunnel runtime-config.js leaked localhost port:\n%s", cfgJS)
	}

	// 4. Unauthenticated /api/auth/me over tunnel returns 401.
	req = httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	rec = httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauth /api/auth/me over tunnel, got %d", rec.Code)
	}

	// 5. Tunnel blocks Mac-only management routes even with a valid JWT.
	for _, blocked := range []struct{ method, path string }{
		{http.MethodGet, "/api/direct-remote/status"},
		{http.MethodPost, "/api/direct-remote/start"},
		{http.MethodPost, "/api/direct-remote/qr"},
		{http.MethodPost, "/api/auth/phone/code"},
	} {
		req = httptest.NewRequest(blocked.method, blocked.path, nil)
		req.Header.Set("Authorization", "Bearer "+localToken)
		rec = httptest.NewRecorder()
		tunnelHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for %s %s over tunnel, got %d", blocked.method, blocked.path, rec.Code)
		}
	}

	// 6. Mint a direct Phone QR on the local Mac handler.
	req = httptest.NewRequest(http.MethodPost, "/api/direct-remote/qr", strings.NewReader(`{"return_to":"/projects/demo?mobile_tab=needs"}`))
	req.Header.Set("Authorization", "Bearer "+localToken)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 minting direct QR locally, got %d: %s", rec.Code, rec.Body.String())
	}
	var qrResp phoneLoginCreateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &qrResp); err != nil {
		t.Fatalf("decode qr response: %v", err)
	}
	const wantPrefix = "https://amber-cedar-4821.trycloudflare.com/auth/phone#"
	if !strings.HasPrefix(qrResp.LoginURL, wantPrefix) {
		t.Fatalf("expected login_url prefix %q, got %q", wantPrefix, qrResp.LoginURL)
	}
	code := strings.TrimPrefix(qrResp.LoginURL, wantPrefix)

	// 7. Phone exchanges the one-time code OVER THE TUNNEL.
	exchBody, _ := json.Marshal(phoneLoginExchangeRequest{Code: code})
	req = httptest.NewRequest(http.MethodPost, "/api/auth/phone/exchange", bytes.NewReader(exchBody))
	req.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148 Safari/604.1")
	rec = httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 exchanging phone code over tunnel, got %d: %s", rec.Code, rec.Body.String())
	}
	var authResp AuthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &authResp); err != nil {
		t.Fatalf("decode auth response: %v", err)
	}
	if authResp.Token == "" {
		t.Fatalf("expected non-empty phone JWT")
	}

	// 8. Phone can now call authenticated endpoints over the tunnel.
	req = httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+authResp.Token)
	rec = httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for signed-in phone /api/auth/me over tunnel, got %d: %s", rec.Code, rec.Body.String())
	}

	// 9. Signed-in phone appears in local /api/direct-remote/status.
	req = httptest.NewRequest(http.MethodGet, "/api/direct-remote/status", nil)
	req.Header.Set("Authorization", "Bearer "+localToken)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for local status, got %d", rec.Code)
	}
	var statusResp directRemoteStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if len(statusResp.Devices) != 1 || statusResp.Devices[0].Name != "iPhone · Safari" {
		t.Fatalf("expected 1 iPhone · Safari device, got %+v", statusResp.Devices)
	}

	// 10. Revoking the device on the Mac immediately invalidates the phone JWT on the tunnel.
	devID := statusResp.Devices[0].ID
	req = httptest.NewRequest(http.MethodDelete, "/api/direct-remote/devices/"+devID, nil)
	req.Header.Set("Authorization", "Bearer "+localToken)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 revoking device, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+authResp.Token)
	rec = httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after device revocation, got %d", rec.Code)
	}
}

func TestDirectRemoteTunnelLifecycleWithFakeCloudflared(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake helper is POSIX-only")
	}
	router, mgr, localToken := setupDirectRemoteTestRouter(t)

	fakeBin := filepath.Join(t.TempDir(), "cloudflared")
	script := "#!/bin/sh\necho 'INF +------------------------------------------------------------+' >&2\necho 'INF |  https://fake-unit-test.trycloudflare.com                  |' >&2\necho 'INF Registered tunnel connection connIndex=0' >&2\nsleep 30\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake cloudflared: %v", err)
	}
	t.Setenv("AGENTWORKS_CLOUDFLARED_BIN", fakeBin)
	mgr.resolveQuickHost = func(context.Context, string) error { return nil }

	// Start Instant link.
	req := httptest.NewRequest(http.MethodPost, "/api/direct-remote/start", strings.NewReader(`{"method":"instant"}`))
	req.Header.Set("Authorization", "Bearer "+localToken)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("start returned %d: %s", rec.Code, rec.Body.String())
	}
	var started directRemoteStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil {
		t.Fatalf("decode start response: %v", err)
	}
	if started.Status != directRemoteStatusOn || started.URL != "https://fake-unit-test.trycloudflare.com" || started.Host != "fake-unit-test.trycloudflare.com" {
		t.Fatalf("unexpected started status: %+v", started)
	}

	// Verify the live loopback listener enforces QR-only mode over real TCP.
	mgr.mu.Lock()
	port := mgr.tunnelPort
	mgr.mu.Unlock()
	if port == 0 {
		t.Fatalf("expected non-zero loopback tunnel port")
	}
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/api/auth/mode", port))
	if err != nil {
		t.Fatalf("GET loopback /api/auth/mode: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"qr_only_mode":true`) {
		t.Fatalf("expected qr_only_mode:true on live loopback listener, got %d %s", resp.StatusCode, string(body))
	}

	// Stop cleans up process and closes loopback listener.
	req = httptest.NewRequest(http.MethodPost, "/api/direct-remote/stop", nil)
	req.Header.Set("Authorization", "Bearer "+localToken)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop returned %d", rec.Code)
	}
	var stopped directRemoteStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &stopped); err != nil {
		t.Fatalf("decode stop: %v", err)
	}
	if stopped.Status != directRemoteStatusOff || stopped.URL != "" {
		t.Fatalf("expected off after stop, got %+v", stopped)
	}
}

func TestDirectRemotePolicyRefusalAndEncryptedTokenPersistence(t *testing.T) {
	router, mgr, localToken := setupDirectRemoteTestRouter(t)

	// Verify encrypted domain token persistence never writes cleartext or returns it in status.
	const secretToken = "eyJhIjoiZXhhbXBsZS1zZWNyZXQtdHVubmVsLXRva2VuIn0="
	mgr.mu.Lock()
	mgr.method = directRemoteMethodDomain
	mgr.domainURL = "https://mac.example.com"
	mgr.domainToken = secretToken
	if err := mgr.saveConfigLocked(); err != nil {
		mgr.mu.Unlock()
		t.Fatalf("saveConfigLocked: %v", err)
	}
	mgr.mu.Unlock()

	cfgPath, err := directRemoteConfigPath()
	if err != nil {
		t.Fatalf("directRemoteConfigPath: %v", err)
	}
	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if strings.Contains(string(rawCfg), secretToken) {
		t.Fatalf("persisted config stored domain token in cleartext")
	}

	// Reload into a fresh manager and verify status redacts token.
	reloaded := newDirectRemoteManager()
	reloaded.mu.Lock()
	reloaded.loadConfigLocked()
	gotToken := reloaded.domainToken
	reloaded.mu.Unlock()
	if gotToken != secretToken {
		t.Fatalf("decrypted token mismatch")
	}

	// Legacy tokens sealed without AAD must still decrypt cleanly via sealbox fallback.
	key, err := directRemoteSecretKey()
	if err != nil {
		t.Fatalf("directRemoteSecretKey: %v", err)
	}
	legacyEnc, err := sealbox.Seal(key, secretToken, nil)
	if err != nil {
		t.Fatalf("sealbox.Seal legacy: %v", err)
	}
	legacyDec, err := decryptDirectRemoteSecret(legacyEnc)
	if err != nil || legacyDec != secretToken {
		t.Fatalf("expected legacy nil-AAD ciphertext to decrypt, got %q err=%v", legacyDec, err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/direct-remote/status", nil)
	req.Header.Set("Authorization", "Bearer "+localToken)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), secretToken) {
		t.Fatalf("status endpoint leaked domain token")
	}
	if !strings.Contains(rec.Body.String(), `"has_domain_token":true`) {
		t.Fatalf("expected has_domain_token:true, got %s", rec.Body.String())
	}

	// Workspace policy refusal.
	t.Setenv("AGENTWORKS_DISABLE_DIRECT_REMOTE", "true")
	req = httptest.NewRequest(http.MethodPost, "/api/direct-remote/start", strings.NewReader(`{"method":"instant"}`))
	req.Header.Set("Authorization", "Bearer "+localToken)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when disabled by policy, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"status":"refused"`) {
		t.Fatalf("expected status=refused, got %s", rec.Body.String())
	}
}

func TestDirectRemoteCloudflaredDownloadChecksumVerification(t *testing.T) {
	platformKey := runtime.GOOS + "/" + runtime.GOARCH
	origSpec, supported := cloudflaredAssets[platformKey]
	if !supported {
		t.Skipf("platform %s not in cloudflaredAssets", platformKey)
	}

	_, mgr, _ := setupDirectRemoteTestRouter(t)

	// Build payload matching platform archive/raw format.
	fakeBinaryBytes := []byte("#!/bin/sh\necho ok\n")
	var payload []byte
	if origSpec.Archive {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		_ = tw.WriteHeader(&tar.Header{Name: "cloudflared", Mode: 0o755, Size: int64(len(fakeBinaryBytes)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(fakeBinaryBytes)
		_ = tw.Close()
		_ = gz.Close()
		payload = buf.Bytes()
	} else {
		payload = fakeBinaryBytes
	}
	sum := sha256.Sum256(payload)
	goodHash := hex.EncodeToString(sum[:])

	var serveTampered bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveTampered {
			_, _ = w.Write([]byte("tampered-bytes"))
			return
		}
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	cloudflaredAssets[platformKey] = cloudflaredAssetSpec{
		Filename: origSpec.Filename,
		SHA256:   goodHash,
		Archive:  origSpec.Archive,
	}
	t.Cleanup(func() {
		cloudflaredAssets[platformKey] = origSpec
	})
	mgr.downloadBaseURL = srv.URL
	mgr.httpClient = srv.Client()

	// 1. Tampered payload MUST fail integrity check and leave no binary.
	serveTampered = true
	if _, err := mgr.downloadAndVerifyCloudflared(context.Background()); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}
	dest, _ := directRemoteManagedBinPath()
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("expected no binary after failed checksum, stat err=%v", err)
	}

	// 2. Valid payload passes SHA-256 verification and installs executable binary.
	serveTampered = false
	installedPath, err := mgr.downloadAndVerifyCloudflared(context.Background())
	if err != nil {
		t.Fatalf("expected valid download to succeed, got %v", err)
	}
	gotBytes, err := os.ReadFile(installedPath)
	if err != nil {
		t.Fatalf("read installed binary: %v", err)
	}
	if !bytes.Equal(gotBytes, fakeBinaryBytes) {
		t.Fatalf("installed binary content mismatch")
	}
}

func TestDirectRemoteDevFrontendProxyOverridesStaleStaticAndRewritesHost(t *testing.T) {
	router, mgr, _ := setupDirectRemoteTestRouter(t)

	// Simulate a stale static/index.html on disk (without assets/) as found in source checkouts.
	staleStaticDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(staleStaticDir, "index.html"), []byte("<html>stale-static</html>"), 0o644); err != nil {
		t.Fatalf("write stale index.html: %v", err)
	}
	t.Setenv("STATIC_DIR", staleStaticDir)
	t.Setenv("CAPLAYER_SERVICE_URL", "http://127.0.0.1:18745")

	// Mock Vite 6 dev server that enforces Host == target.Host (403 on tunnel hosts).
	var expectedHost string
	mockVite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != expectedHost {
			http.Error(w, "Blocked request. This host is not allowed.", http.StatusForbidden)
			return
		}
		if r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+expectedHost {
			http.Error(w, "Unexpected origin: "+r.Header.Get("Origin"), http.StatusForbidden)
			return
		}
		if r.URL.Path == "/src/main.tsx" {
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = w.Write([]byte("console.log('vite-dev-ok')"))
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><script type=\"module\" src=\"/src/main.tsx\"></script></html>"))
	}))
	defer mockVite.Close()
	parsedVite, err := url.Parse(mockVite.URL)
	if err != nil {
		t.Fatalf("parse mockVite URL: %v", err)
	}
	expectedHost = parsedVite.Host
	t.Setenv("AGENTWORKS_CLI_BROWSER_URL", mockVite.URL)

	tunnelHandler := mgr.wrapTunnelHandler(router)

	// 1. Root page proxies to Vite even though stale static/index.html exists, with Host/Origin rewritten.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "amber-cedar-4821.trycloudflare.com"
	req.Header.Set("Origin", "https://amber-cedar-4821.trycloudflare.com")
	rec := httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "/src/main.tsx") {
		t.Fatalf("expected proxied Vite index.html (200), got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Vite JS module loads with 200 text/javascript, and gzip-compresses when Accept-Encoding: gzip is sent.
	req = httptest.NewRequest(http.MethodGet, "/src/main.tsx", nil)
	req.Host = "amber-cedar-4821.trycloudflare.com"
	req.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzipped proxied Vite JS module (200), got %d encoding=%q", rec.Code, rec.Header().Get("Content-Encoding"))
	}
	gzReader, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	unzipped, err := io.ReadAll(gzReader)
	_ = gzReader.Close()
	if err != nil || !strings.Contains(string(unzipped), "vite-dev-ok") {
		t.Fatalf("expected unzipped vite-dev-ok payload, got %q err=%v", string(unzipped), err)
	}

	// 2b. Cached pooled ReverseProxy is reused across requests (no per-request socket churn).
	if p1, p2 := mgr.devFrontendProxy(), mgr.devFrontendProxy(); p1 == nil || p1 != p2 {
		t.Fatalf("expected pooled devFrontendProxy to be cached and reused")
	}

	// 2c. GET /auth/phone is fast-pathed directly on the tunnel (never waits on Vite dev waterfall).
	req = httptest.NewRequest(http.MethodGet, "/auth/phone", nil)
	req.Host = "amber-cedar-4821.trycloudflare.com"
	rec = httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "/api/auth/phone/exchange") || !strings.Contains(rec.Body.String(), "auth_token") {
		t.Fatalf("expected fast-path /auth/phone exchange HTML, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2d. GET /api/capabilities is allowed on the tunnel (no 403 boot retry loop).
	req = httptest.NewRequest(http.MethodGet, "/api/capabilities", nil)
	req.Host = "amber-cedar-4821.trycloudflare.com"
	rec = httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /api/capabilities over tunnel, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. /runtime-config.js is still intercepted by tunnel middleware with relative URLs and no loopback gatewayUrl.
	req = httptest.NewRequest(http.MethodGet, "/runtime-config.js", nil)
	req.Host = "amber-cedar-4821.trycloudflare.com"
	rec = httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `apiBaseUrl: ""`) {
		t.Fatalf("expected relative runtime-config.js, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "127.0.0.1:18745") {
		t.Fatalf("tunnel runtime-config.js leaked loopback gatewayUrl:\n%s", rec.Body.String())
	}

	// 4. Self-proxy guard: if backendPort matches AGENTWORKS_CLI_BROWSER_URL's port, never proxy back to self.
	vitePort, err := strconv.Atoi(parsedVite.Port())
	if err != nil {
		t.Fatalf("parse mockVite port: %v", err)
	}
	mgr.setBackendPort(vitePort)
	if proxy := mgr.devFrontendProxy(); proxy != nil {
		t.Fatalf("expected nil devFrontendProxy when backendPort equals AGENTWORKS_CLI_BROWSER_URL port")
	}
}

func TestDirectRemoteMethodFromNetwork(t *testing.T) {
	cases := []struct {
		in     string
		method string
		ok     bool
	}{
		{"local", directRemoteMethodInstant, true},
		{"direct", directRemoteMethodInstant, true},
		{"Just this Mac", directRemoteMethodInstant, true},
		{"instant", directRemoteMethodInstant, true},
		{"tailscale", directRemoteMethodTailscale, true},
		{"domain", directRemoteMethodDomain, true},
		{"agents.example.com", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := directRemoteMethodFromNetwork(tc.in)
		if ok != tc.ok || got != tc.method {
			t.Fatalf("directRemoteMethodFromNetwork(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.method, tc.ok)
		}
	}
}

func TestDirectRemotePersistsEnabledAndDevicesAcrossRestart(t *testing.T) {
	_, mgr, _ := setupDirectRemoteTestRouter(t)

	// Simulate an active tunnel with one active device and one expired device.
	oldTime := time.Now().UTC().Add(-(sessionLifetime + 24*time.Hour)).Format(time.RFC3339)
	mgr.mu.Lock()
	mgr.loadConfigLocked()
	mgr.status = directRemoteStatusOn
	mgr.autoStart = true
	mgr.method = directRemoteMethodTailscale
	mgr.url = "https://mac.tailnet.ts.net"
	mgr.devices["sess-expired"] = &directRemoteDevice{
		ID:       "sess-expired",
		Name:     "Old iPad · Safari",
		Method:   directRemoteMethodTailscale,
		SignedIn: oldTime,
		SeenAt:   oldTime,
	}
	if err := mgr.saveConfigLocked(); err != nil {
		mgr.mu.Unlock()
		t.Fatalf("saveConfigLocked: %v", err)
	}
	mgr.mu.Unlock()

	mgr.recordDevice("sess-active", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) CriOS/130.0 Safari/604.1", directRemoteMethodTailscale)
	mgr.recordDevice("sess-revoked", "Mozilla/5.0 (Macintosh) Chrome/130.0", directRemoteMethodTailscale)
	revokeSession("sess-revoked")

	// Server Shutdown preserves enabled=true and non-revoked active devices.
	mgr.Shutdown()

	reloaded := newDirectRemoteManager()
	snap := reloaded.Status()
	reloaded.mu.Lock()
	autoStartAfterShutdown := reloaded.autoStart
	reloaded.mu.Unlock()
	if !autoStartAfterShutdown {
		t.Fatalf("expected autoStart=true preserved across Shutdown(), got false")
	}
	if snap.Method != directRemoteMethodTailscale {
		t.Fatalf("expected method=%q after restart, got %q", directRemoteMethodTailscale, snap.Method)
	}
	if len(snap.Devices) != 1 || snap.Devices[0].ID != "sess-active" {
		t.Fatalf("expected only sess-active after restart (revoked & expired pruned), got %+v", snap.Devices)
	}

	// Explicit Stop clears enabled=false on disk so the next launch stays off.
	reloaded.Stop()
	afterStop := newDirectRemoteManager()
	_ = afterStop.Status()
	afterStop.mu.Lock()
	autoStartAfterStop := afterStop.autoStart
	afterStop.mu.Unlock()
	if autoStartAfterStop {
		t.Fatalf("expected autoStart=false after explicit Stop(), got true")
	}
}

func TestDirectRemoteCrewPlaceLightsUpWhenActive(t *testing.T) {
	_, mgr, _ := setupDirectRemoteTestRouter(t)

	if got := crewPlace("default", "proj-1", nil); got != "offline" {
		t.Fatalf("expected crewPlace=offline when direct remote is off, got %q", got)
	}

	mgr.mu.Lock()
	mgr.status = directRemoteStatusOn
	mgr.url = "https://amber-cedar-4821.trycloudflare.com"
	mgr.mu.Unlock()

	// Default scope is "all": every local project lights up when direct remote is active.
	if got := crewPlace("default", "proj-1", nil); got != "mac" {
		t.Fatalf("expected crewPlace=mac by default when direct remote is active, got %q", got)
	}

	// Switching to "selected" scope with no allowed projects denies by default.
	mgr.mu.Lock()
	mgr.scope = directRemoteScopeSelected
	mgr.mu.Unlock()
	if got := crewPlace("default", "proj-1", nil); got != "offline" {
		t.Fatalf("expected crewPlace=offline when scope=selected and project is not in allowed_projects, got %q", got)
	}

	// Allowing proj-1 lights up only proj-1; proj-2 stays offline.
	mgr.mu.Lock()
	mgr.allowedProjects["proj-1"] = struct{}{}
	mgr.mu.Unlock()

	if got := crewPlace("default", "proj-1", nil); got != "mac" {
		t.Fatalf("expected crewPlace=mac when direct remote is active and project is allowed, got %q", got)
	}
	if got := crewPlace("default", "proj-2", nil); got != "offline" {
		t.Fatalf("expected crewPlace=offline for unallowed proj-2, got %q", got)
	}

	// Full Mac app scope lights up all local projects again.
	mgr.mu.Lock()
	mgr.scope = directRemoteScopeAll
	mgr.mu.Unlock()
	if got := crewPlace("default", "proj-2", nil); got != "mac" {
		t.Fatalf("expected crewPlace=mac for proj-2 when scope=all, got %q", got)
	}

	mgr.Stop()
	if got := crewPlace("default", "proj-1", nil); got != "offline" {
		t.Fatalf("expected crewPlace=offline after direct remote stops, got %q", got)
	}
	if _, dirty := crewPanelAccessDirtyTime(); !dirty {
		t.Fatalf("expected crewPanelAccessDirtyTime to be marked after direct remote stop")
	}
}

func TestDirectRemoteAutoStartSkippedWhenDisabledOrPolicyBlocked(t *testing.T) {
	_, mgr, _ := setupDirectRemoteTestRouter(t)

	// Disabled by default -> no-op.
	mgr.AutoStartIfEnabled(context.Background())
	if got := mgr.Status().Status; got != directRemoteStatusOff {
		t.Fatalf("expected status=off when autoStart disabled, got %q", got)
	}

	// Enabled on disk, but blocked by workspace policy -> stays refused/off without starting.
	mgr.mu.Lock()
	mgr.loadConfigLocked()
	mgr.autoStart = true
	mgr.method = directRemoteMethodInstant
	_ = mgr.saveConfigLocked()
	mgr.mu.Unlock()

	t.Setenv("AGENTWORKS_DISABLE_DIRECT_REMOTE", "1")
	reloaded := newDirectRemoteManager()
	reloaded.AutoStartIfEnabled(context.Background())
	if got := reloaded.Status().Status; got != directRemoteStatusRefused {
		t.Fatalf("expected status=refused under workspace policy, got %q", got)
	}
}

func TestDirectRemoteHeadlessRequiresStaticFrontend(t *testing.T) {
	_, mgr, _ := setupDirectRemoteTestRouter(t)
	t.Setenv("AGENTWORKS_LISTEN_UNIX", filepath.Join(t.TempDir(), "agent.sock"))
	t.Setenv("AGENTWORKS_CLI_BROWSER_URL", "")
	emptyStatic := t.TempDir()
	t.Setenv("STATIC_DIR", emptyStatic)

	autoInstall := false
	snap, code := mgr.Start(context.Background(), directRemoteStartRequest{
		Method:      directRemoteMethodInstant,
		AutoInstall: &autoInstall,
	})
	if code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when headless SSH host lacks static/index.html, got %d (%+v)", code, snap)
	}
	if !strings.Contains(snap.Error, "Web UI assets") {
		t.Fatalf("expected clear missing static UI error, got %q", snap.Error)
	}
}

type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func remoteTunnelLogLines(logs string) []string {
	var lines []string
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(line, "[REMOTE_TUNNEL]") {
			lines = append(lines, line)
		}
	}
	return lines
}

func setQuickTunnelTimeoutsForTest(t *testing.T, registerTimeout, dnsTimeout, dnsPoll time.Duration) {
	t.Helper()
	origReg, origDNS, origPoll := quickTunnelRegisterTimeout, quickTunnelDNSTimeout, quickTunnelDNSPollInterval
	if registerTimeout > 0 {
		quickTunnelRegisterTimeout = registerTimeout
	}
	if dnsTimeout > 0 {
		quickTunnelDNSTimeout = dnsTimeout
	}
	if dnsPoll > 0 {
		quickTunnelDNSPollInterval = dnsPoll
	}
	t.Cleanup(func() {
		quickTunnelRegisterTimeout = origReg
		quickTunnelDNSTimeout = origDNS
		quickTunnelDNSPollInterval = origPoll
	})
}

func TestDirectRemoteQuickTunnelReadinessWait(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake helper is POSIX-only")
	}

	t.Run("waits_for_registration_and_dns_before_online", func(t *testing.T) {
		router, mgr, localToken := setupDirectRemoteTestRouter(t)

		fakeBin := filepath.Join(t.TempDir(), "cloudflared")
		script := "#!/bin/sh\necho 'INF |  https://fake-ready-test.trycloudflare.com                 |' >&2\nsleep 0.1\necho 'INF Registered tunnel connection connIndex=0' >&2\nsleep 30\n"
		if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake cloudflared: %v", err)
		}
		t.Setenv("AGENTWORKS_CLOUDFLARED_BIN", fakeBin)

		var attempts atomic.Int32
		var sawStartingWhileResolving atomic.Bool
		var sawInactiveURLWhileResolving atomic.Bool
		setQuickTunnelTimeoutsForTest(t, 0, 0, 25*time.Millisecond)
		mgr.resolveQuickHost = func(_ context.Context, host string) error {
			n := attempts.Add(1)
			if n == 1 {
				if mgr.Status().Status == directRemoteStatusStarting {
					sawStartingWhileResolving.Store(true)
				}
				if _, _, active := mgr.ActiveURL(); !active {
					sawInactiveURLWhileResolving.Store(true)
				}
			}
			if n < 3 {
				return &net.DNSError{Name: host, Err: "no such host", IsNotFound: true}
			}
			return nil
		}

		var logBuf syncLogBuffer
		prevOut := log.Writer()
		log.SetOutput(&logBuf)
		defer log.SetOutput(prevOut)

		req := httptest.NewRequest(http.MethodPost, "/api/direct-remote/start", strings.NewReader(`{"method":"instant"}`))
		req.Header.Set("Authorization", "Bearer "+localToken)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("start returned %d: %s", rec.Code, rec.Body.String())
		}

		var started directRemoteStatusResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil {
			t.Fatalf("decode start response: %v", err)
		}
		if started.Status != directRemoteStatusOn || started.URL != "https://fake-ready-test.trycloudflare.com" {
			t.Fatalf("expected status=on with ready URL, got %+v", started)
		}
		if got := attempts.Load(); got != 3 {
			t.Fatalf("expected 3 DNS resolution attempts, got %d", got)
		}
		if !sawStartingWhileResolving.Load() || !sawInactiveURLWhileResolving.Load() {
			t.Fatalf("expected tunnel to stay starting with no active URL/QR while waiting for DNS")
		}

		lines := remoteTunnelLogLines(logBuf.String())
		if len(lines) != 1 || !strings.Contains(lines[0], "event=ready wait_ms=") || !strings.Contains(lines[0], "dns_attempts=3") {
			t.Fatalf("expected single [REMOTE_TUNNEL] event=ready log line, got %q", lines)
		}
		if strings.Contains(lines[0], "trycloudflare") || strings.Contains(lines[0], "fake-ready-test") || strings.Contains(lines[0], "127.0.0.1") {
			t.Fatalf("log line must not include hostnames or IPs: %q", lines[0])
		}
	})

	t.Run("register_timeout_returns_error_without_qr", func(t *testing.T) {
		router, mgr, localToken := setupDirectRemoteTestRouter(t)

		fakeBin := filepath.Join(t.TempDir(), "cloudflared")
		script := "#!/bin/sh\necho 'INF |  https://fake-reg-timeout.trycloudflare.com               |' >&2\nsleep 30\n"
		if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake cloudflared: %v", err)
		}
		t.Setenv("AGENTWORKS_CLOUDFLARED_BIN", fakeBin)
		setQuickTunnelTimeoutsForTest(t, 200*time.Millisecond, 0, 0)
		mgr.resolveQuickHost = func(context.Context, string) error {
			t.Errorf("DNS resolver must not be called before tunnel registration")
			return nil
		}

		var logBuf syncLogBuffer
		prevOut := log.Writer()
		log.SetOutput(&logBuf)
		defer log.SetOutput(prevOut)

		req := httptest.NewRequest(http.MethodPost, "/api/direct-remote/start", strings.NewReader(`{"method":"instant"}`))
		req.Header.Set("Authorization", "Bearer "+localToken)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("start returned %d: %s", rec.Code, rec.Body.String())
		}

		var snap directRemoteStatusResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
			t.Fatalf("decode start response: %v", err)
		}
		if snap.Status != directRemoteStatusError || snap.URL != "" || !strings.Contains(snap.Error, "register") {
			t.Fatalf("expected status=error with empty URL and register timeout message, got %+v", snap)
		}
		if _, _, active := mgr.ActiveURL(); active {
			t.Fatalf("expected no active URL after register timeout")
		}

		lines := remoteTunnelLogLines(logBuf.String())
		if len(lines) != 1 || !strings.Contains(lines[0], "event=not_ready reason=register_timeout wait_ms=") || !strings.Contains(lines[0], "dns_attempts=0") {
			t.Fatalf("expected [REMOTE_TUNNEL] register_timeout log line, got %q", lines)
		}
		if strings.Contains(lines[0], "trycloudflare") || strings.Contains(lines[0], "fake-reg-timeout") {
			t.Fatalf("log line must not include hostnames or IPs: %q", lines[0])
		}
	})

	t.Run("dns_timeout_returns_error_without_qr", func(t *testing.T) {
		router, mgr, localToken := setupDirectRemoteTestRouter(t)

		fakeBin := filepath.Join(t.TempDir(), "cloudflared")
		script := "#!/bin/sh\necho 'INF |  https://fake-dns-timeout.trycloudflare.com               |' >&2\necho 'INF Registered tunnel connection connIndex=0' >&2\nsleep 30\n"
		if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake cloudflared: %v", err)
		}
		t.Setenv("AGENTWORKS_CLOUDFLARED_BIN", fakeBin)
		setQuickTunnelTimeoutsForTest(t, 0, 220*time.Millisecond, 40*time.Millisecond)
		var attempts atomic.Int32
		mgr.resolveQuickHost = func(_ context.Context, host string) error {
			attempts.Add(1)
			return &net.DNSError{Name: host, Err: "no such host", IsNotFound: true}
		}

		var logBuf syncLogBuffer
		prevOut := log.Writer()
		log.SetOutput(&logBuf)
		defer log.SetOutput(prevOut)

		req := httptest.NewRequest(http.MethodPost, "/api/direct-remote/start", strings.NewReader(`{"method":"instant"}`))
		req.Header.Set("Authorization", "Bearer "+localToken)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("start returned %d: %s", rec.Code, rec.Body.String())
		}

		var snap directRemoteStatusResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
			t.Fatalf("decode start response: %v", err)
		}
		if snap.Status != directRemoteStatusError || snap.URL != "" || !strings.Contains(snap.Error, "DNS") {
			t.Fatalf("expected status=error with empty URL and DNS error message, got %+v", snap)
		}
		if _, _, active := mgr.ActiveURL(); active {
			t.Fatalf("expected no active URL after DNS timeout")
		}
		if got := attempts.Load(); got < 2 {
			t.Fatalf("expected multiple DNS attempts before timeout, got %d", got)
		}

		lines := remoteTunnelLogLines(logBuf.String())
		if len(lines) != 1 || !strings.Contains(lines[0], "event=not_ready reason=dns_timeout wait_ms=") || !strings.Contains(lines[0], "dns_attempts=") {
			t.Fatalf("expected [REMOTE_TUNNEL] dns_timeout log line, got %q", lines)
		}
		if strings.Contains(lines[0], "trycloudflare") || strings.Contains(lines[0], "fake-dns-timeout") {
			t.Fatalf("log line must not include hostnames or IPs: %q", lines[0])
		}
	})

	t.Run("process_exited_during_register_logs_not_ready", func(t *testing.T) {
		router, mgr, localToken := setupDirectRemoteTestRouter(t)

		fakeBin := filepath.Join(t.TempDir(), "cloudflared")
		script := "#!/bin/sh\necho 'INF |  https://fake-exit-test.trycloudflare.com                 |' >&2\nexit 1\n"
		if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake cloudflared: %v", err)
		}
		t.Setenv("AGENTWORKS_CLOUDFLARED_BIN", fakeBin)
		mgr.resolveQuickHost = func(context.Context, string) error {
			t.Errorf("DNS resolver must not be called when cloudflared exits during register")
			return nil
		}

		var logBuf syncLogBuffer
		prevOut := log.Writer()
		log.SetOutput(&logBuf)
		defer log.SetOutput(prevOut)

		req := httptest.NewRequest(http.MethodPost, "/api/direct-remote/start", strings.NewReader(`{"method":"instant"}`))
		req.Header.Set("Authorization", "Bearer "+localToken)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("start returned %d: %s", rec.Code, rec.Body.String())
		}

		var snap directRemoteStatusResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
			t.Fatalf("decode start response: %v", err)
		}
		if snap.Status != directRemoteStatusError || snap.URL != "" || snap.Error == "" || snap.Error == "canceled" {
			t.Fatalf("expected status=error with empty URL and non-canceled message after process exit, got %+v", snap)
		}
		if _, _, active := mgr.ActiveURL(); active {
			t.Fatalf("expected no active URL after process exit")
		}

		lines := remoteTunnelLogLines(logBuf.String())
		if len(lines) != 1 || !strings.Contains(lines[0], "event=not_ready reason=process_exited phase=register wait_ms=") {
			t.Fatalf("expected [REMOTE_TUNNEL] process_exited log line, got %q", lines)
		}
		if strings.Contains(lines[0], "trycloudflare") || strings.Contains(lines[0], "fake-exit-test") {
			t.Fatalf("log line must not include hostnames or IPs: %q", lines[0])
		}
	})
}

func TestDirectTunnelGzipStaticAndAPISkipsSSEAndRewritesViteCache(t *testing.T) {
	t.Setenv("AGENTWORKS_CLI_BROWSER_URL", "")
	mgr := newDirectRemoteManager()

	bigJS := strings.Repeat("export const hello = 'agentworks-tunnel-compression-test';\n", 400)
	bigJSON := `{"items":[` + strings.Repeat(`{"id":"item","title":"example-project-title"},`, 200) + `{"id":"end"}]}`

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/assets/index-abc123.js":
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			w.Header().Set("ETag", `"js-etag-1"`)
			_, _ = w.Write([]byte(bigJS))
		case "/api/capabilities":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(bigJSON))
		case "/api/live":
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache, no-transform")
			_, _ = w.Write([]byte("data: ping\n\n"))
		case "/assets/not-modified.js":
			w.Header().Set("ETag", `"nm-1"`)
			w.WriteHeader(http.StatusNotModified)
		default:
			http.NotFound(w, r)
		}
	})

	tunnelHandler := mgr.wrapTunnelHandler(inner)

	// 1. Packaged static JS is gzipped, strong ETag weakened, wire bytes << raw bytes.
	req := httptest.NewRequest(http.MethodGet, "/assets/index-abc123.js", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzipped static JS, got status=%d encoding=%q", rec.Code, rec.Header().Get("Content-Encoding"))
	}
	if got := rec.Header().Get("ETag"); got != `W/"js-etag-1"` {
		t.Fatalf("expected weak ETag after gzip, got %q", got)
	}
	if rec.Body.Len() >= len(bigJS)/4 {
		t.Fatalf("expected high gzip compression on JS: wire=%d raw=%d", rec.Body.Len(), len(bigJS))
	}
	gzr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	unzipped, err := io.ReadAll(gzr)
	_ = gzr.Close()
	if err != nil || string(unzipped) != bigJS {
		t.Fatalf("unzipped static JS mismatch: len=%d want=%d err=%v", len(unzipped), len(bigJS), err)
	}

	// 2. JSON API response over the tunnel is gzipped.
	req = httptest.NewRequest(http.MethodGet, "/api/capabilities", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzipped JSON API, got status=%d encoding=%q", rec.Code, rec.Header().Get("Content-Encoding"))
	}
	if rec.Body.Len() >= len(bigJSON)/4 {
		t.Fatalf("expected high gzip compression on JSON: wire=%d raw=%d", rec.Body.Len(), len(bigJSON))
	}

	// 3. SSE (text/event-stream / no-transform) is NEVER gzipped.
	req = httptest.NewRequest(http.MethodGet, "/api/live", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "" || rec.Body.String() != "data: ping\n\n" {
		t.Fatalf("SSE must bypass gzip: status=%d encoding=%q body=%q", rec.Code, rec.Header().Get("Content-Encoding"), rec.Body.String())
	}

	// 4. HEAD, Range, and 304 Not Modified bypass gzip.
	headReq := httptest.NewRequest(http.MethodHead, "/assets/index-abc123.js", nil)
	headReq.Header.Set("Accept-Encoding", "gzip")
	headRec := httptest.NewRecorder()
	tunnelHandler.ServeHTTP(headRec, headReq)
	if headRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("HEAD must not set Content-Encoding=gzip, got %q", headRec.Header().Get("Content-Encoding"))
	}

	rangeReq := httptest.NewRequest(http.MethodGet, "/assets/index-abc123.js", nil)
	rangeReq.Header.Set("Accept-Encoding", "gzip")
	rangeReq.Header.Set("Range", "bytes=0-15")
	rangeRec := httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rangeRec, rangeReq)
	if rangeRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("Range request must not gzip, got %q", rangeRec.Header().Get("Content-Encoding"))
	}

	nmReq := httptest.NewRequest(http.MethodGet, "/assets/not-modified.js", nil)
	nmReq.Header.Set("Accept-Encoding", "gzip")
	nmRec := httptest.NewRecorder()
	tunnelHandler.ServeHTTP(nmRec, nmReq)
	if nmRec.Code != http.StatusNotModified || nmRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("304 must not gzip: status=%d encoding=%q", nmRec.Code, nmRec.Header().Get("Content-Encoding"))
	}

	// 5. Vite dev proxy cache-header rewrites: modules & deps become browser-cacheable while HTML/manifests stay no-cache.
	mockVite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/src/App.tsx":
			w.Header().Set("Content-Type", "text/javascript")
			w.Header().Set("Cache-Control", "no-cache")
			if r.Header.Get("If-None-Match") == `W/"app-1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `W/"app-1"`)
			_, _ = w.Write([]byte("export default function App() {}"))
		case "/node_modules/.vite/deps/react.js":
			w.Header().Set("Content-Type", "text/javascript")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write([]byte("export const version = '19';"))
		case "/icon-192.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("pngbytes"))
		case "/manifest.json":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write([]byte(`{"name":"AgentWorks"}`))
		default:
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write([]byte("<!doctype html><html></html>"))
		}
	}))
	defer mockVite.Close()
	t.Setenv("AGENTWORKS_CLI_BROWSER_URL", mockVite.URL)

	checkViteCache := func(path, wantCC string, headers map[string]string, wantCode int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Accept-Encoding", "gzip")
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		tunnelHandler.ServeHTTP(w, r)
		if w.Code != wantCode {
			t.Fatalf("%s: status=%d want %d", path, w.Code, wantCode)
		}
		if got := w.Header().Get("Cache-Control"); got != wantCC {
			t.Fatalf("%s: Cache-Control=%q want %q", path, got, wantCC)
		}
	}

	checkViteCache("/src/App.tsx", "private, max-age=120, stale-while-revalidate=86400", nil, http.StatusOK)
	checkViteCache("/src/App.tsx", "private, max-age=120, stale-while-revalidate=86400", map[string]string{"If-None-Match": `W/"app-1"`}, http.StatusNotModified)
	checkViteCache("/node_modules/.vite/deps/react.js?v=deadbeef", "public, max-age=31536000, immutable", nil, http.StatusOK)
	checkViteCache("/icon-192.png", "public, max-age=86400, stale-while-revalidate=604800", nil, http.StatusOK)
	checkViteCache("/manifest.json", "no-cache", nil, http.StatusOK)
	checkViteCache("/", "no-cache", nil, http.StatusOK)

	// 6. Periodic [DIRECT_TUNNEL_PERF] log emits before/after byte savings & counts.
	var logBuf syncLogBuffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(prevOut)

	mgr.perf.windowStartNano.Store(time.Now().Add(-2 * directTunnelPerfSummaryInterval).UnixNano())
	mgr.perf.flushSummary(time.Now().UnixNano())
	logged := logBuf.String()
	for _, want := range []string{"[DIRECT_TUNNEL_PERF]", "gzip_responses=", "raw_bytes=", "wire_bytes=", "saved_pct=", "cache_rewritten=4", "sse_skipped=1", "not_modified=2"} {
		if !strings.Contains(logged, want) {
			t.Fatalf("expected %q in [DIRECT_TUNNEL_PERF] log, got:\n%s", want, logged)
		}
	}
}

func TestDirectRemoteAllowedProjectsScopeAndAutoStop(t *testing.T) {
	router, mgr, localToken := setupDirectRemoteTestRouter(t)
	// Add stub project & session endpoints behind the router so we can assert
	// allowed vs blocked behavior directly on wrapTunnelHandler.
	router.HandleFunc("/api/crews/{project}/panel", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}).Methods("GET")
	router.HandleFunc("/api/agent-profiles/work/side-chats", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`[]`))
	}).Methods("GET")
	router.HandleFunc("/api/sessions/{session_id}/events", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"events":[]}`))
	}).Methods("GET")

	mgr.setSessionWorkspaceResolver(func(sessionID string) (string, string, bool) {
		switch sessionID {
		case "sess-a":
			return "Crew/proj-a", "proj-a", true
		case "sess-b":
			return "Crew/proj-b", "proj-b", true
		default:
			return "", "", false
		}
	})

	tunnelHandler := mgr.wrapTunnelHandler(router)

	// Simulate an active tunnel in selected scope with empty allowlist (default-deny).
	mgr.mu.Lock()
	mgr.status = directRemoteStatusOn
	mgr.method = directRemoteMethodInstant
	mgr.url = "https://amber-cedar-4821.trycloudflare.com"
	mgr.scope = directRemoteScopeSelected
	mgr.autoStart = true
	mgr.mu.Unlock()

	callTunnel := func(method, target string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, target, nil)
		req.Header.Set("Authorization", "Bearer "+localToken)
		rec := httptest.NewRecorder()
		tunnelHandler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Default-deny when allowed_projects is empty.
	for _, target := range []string{
		"/api/crews/proj-a/panel",
		"/api/agent-profiles/work/side-chats?project_id=proj-a",
		"/api/sessions/sess-a/events",
		"/api/crew-dashboards?workspace_path=Crew/proj-a",
	} {
		rec := callTunnel(http.MethodGet, target)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "direct_project_not_allowed") {
			t.Fatalf("empty allowlist must block %s with 403 direct_project_not_allowed, got %d: %s", target, rec.Code, rec.Body.String())
		}
	}
	if reason := mgr.WorkspaceProxyRefusal("Crew/proj-a/product.json"); reason == "" {
		t.Fatalf("expected WorkspaceProxyRefusal for unallowed project path")
	}
	for _, root := range []string{"", "Crew", "Chats/Work/projects", "Workflow/demo", "_users/default/chat_history/s1.json"} {
		if reason := mgr.WorkspaceProxyRefusal(root); reason == "" {
			t.Fatalf("expected WorkspaceProxyRefusal for root/non-project path %q", root)
		}
	}

	// 2. Tunnel cannot mutate allowed projects itself.
	req := httptest.NewRequest(http.MethodPut, "/api/direct-remote/projects", strings.NewReader(`{"add_project_id":"proj-a"}`))
	req.Header.Set("Authorization", "Bearer "+localToken)
	rec := httptest.NewRecorder()
	tunnelHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 mutating direct-remote projects over tunnel, got %d", rec.Code)
	}

	// 3. Add proj-a and proj-b locally via PUT /api/direct-remote/projects.
	req = httptest.NewRequest(http.MethodPut, "/api/direct-remote/projects", strings.NewReader(`{"allowed_projects":["proj-a"]}`))
	req.Header.Set("Authorization", "Bearer "+localToken)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 setting allowed_projects, got %d: %s", rec.Code, rec.Body.String())
	}
	var st directRemoteStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if len(st.AllowedProjects) != 1 || st.AllowedProjects[0] != "proj-a" {
		t.Fatalf("expected allowed_projects=[proj-a], got %+v", st.AllowedProjects)
	}

	// 4. proj-a is now reachable over the tunnel; proj-b stays 403 everywhere.
	for _, allowedPath := range []string{
		"/api/crews/proj-a/panel",
		"/api/agent-profiles/work/side-chats?project_id=proj-a",
		"/api/sessions/sess-a/events",
	} {
		if got := callTunnel(http.MethodGet, allowedPath); got.Code != http.StatusOK {
			t.Fatalf("expected 200 for allowed %s, got %d: %s", allowedPath, got.Code, got.Body.String())
		}
	}
	if reason := mgr.WorkspaceProxyRefusal("Crew/proj-a/product.json"); reason != "" {
		t.Fatalf("expected allowed Crew/proj-a/product.json, got refusal %q", reason)
	}
	for _, blockedPath := range []string{
		"/api/crews/proj-b/panel",
		"/api/agent-profiles/work/side-chats?project_id=proj-b",
		"/api/sessions/sess-b/events",
		"/api/crew-dashboards?workspace_path=Crew/proj-b",
	} {
		if got := callTunnel(http.MethodGet, blockedPath); got.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for blocked %s, got %d: %s", blockedPath, got.Code, got.Body.String())
		}
	}
	if reason := mgr.WorkspaceProxyRefusal("Crew/proj-b/product.json"); reason == "" {
		t.Fatalf("expected WorkspaceProxyRefusal for blocked Crew/proj-b/product.json")
	}

	// 5. QR minting refuses blocked projects and allows enabled projects.
	req = httptest.NewRequest(http.MethodPost, "/api/direct-remote/qr", strings.NewReader(`{"return_to":"/projects/proj-b?mobile_tab=needs"}`))
	req.Header.Set("Authorization", "Bearer "+localToken)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 minting QR for unallowed project, got %d: %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/api/direct-remote/qr", strings.NewReader(`{"return_to":"/projects/proj-a?mobile_tab=needs"}`))
	req.Header.Set("Authorization", "Bearer "+localToken)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 minting QR for allowed project, got %d: %s", rec.Code, rec.Body.String())
	}

	// 6. Persisted allowlist survives a fresh manager reload.
	reloaded := newDirectRemoteManager()
	if !reloaded.AllowsProject("proj-a") || reloaded.AllowsProject("proj-b") {
		t.Fatalf("reloaded manager did not restore persisted allowed_projects: %+v", reloaded.AllowedProjects())
	}

	// 7. Removing the last allowed project automatically stops the running tunnel.
	req = httptest.NewRequest(http.MethodPut, "/api/direct-remote/projects", strings.NewReader(`{"remove_project_id":"proj-a"}`))
	req.Header.Set("Authorization", "Bearer "+localToken)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 removing last project, got %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode final status: %v", err)
	}
	if st.Status != directRemoteStatusOff || len(st.AllowedProjects) != 0 {
		t.Fatalf("expected tunnel auto-stopped with 0 allowed projects, got status=%q allowed=%+v", st.Status, st.AllowedProjects)
	}
}

func TestDirectRemoteFullMacAppScope(t *testing.T) {
	router, mgr, localToken := setupDirectRemoteTestRouter(t)
	router.HandleFunc("/api/crews/{project}/panel", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}).Methods("GET")
	tunnelHandler := mgr.wrapTunnelHandler(router)

	mgr.mu.Lock()
	mgr.status = directRemoteStatusOn
	mgr.method = directRemoteMethodInstant
	mgr.url = "https://amber-cedar-4821.trycloudflare.com"
	mgr.allowedProjects["proj-a"] = struct{}{}
	mgr.mu.Unlock()

	callTunnel := func(target string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer "+localToken)
		rec := httptest.NewRecorder()
		tunnelHandler.ServeHTTP(rec, req)
		return rec.Code
	}

	// Default scope is "all": both proj-a and proj-b, workspace paths, and root "/" QR work immediately.
	if st := mgr.Status(); st.Scope != directRemoteScopeAll {
		t.Fatalf("expected default scope=%q, got %q", directRemoteScopeAll, st.Scope)
	}
	if code := callTunnel("/api/crews/proj-b/panel"); code != http.StatusOK {
		t.Fatalf("expected 200 for proj-b in default full Mac app scope, got %d", code)
	}
	if reason := mgr.WorkspaceProxyRefusal("Crew/proj-b/product.json"); reason != "" {
		t.Fatalf("expected empty WorkspaceProxyRefusal in all scope, got %q", reason)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/direct-remote/qr", strings.NewReader(`{"return_to":"/"}`))
	req.Header.Set("Authorization", "Bearer "+localToken)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 minting full Mac app QR (/), got %d: %s", rec.Code, rec.Body.String())
	}

	// Switching to selected scope immediately blocks proj-b while keeping proj-a allowed, and survives reload.
	req = httptest.NewRequest(http.MethodPut, "/api/direct-remote/projects", strings.NewReader(`{"scope":"selected"}`))
	req.Header.Set("Authorization", "Bearer "+localToken)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 switching to selected scope, got %d: %s", rec.Code, rec.Body.String())
	}
	var st directRemoteStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if st.Scope != directRemoteScopeSelected {
		t.Fatalf("expected scope=selected, got %q", st.Scope)
	}
	if code := callTunnel("/api/crews/proj-a/panel"); code != http.StatusOK {
		t.Fatalf("expected 200 for proj-a after switching to selected, got %d", code)
	}
	if code := callTunnel("/api/crews/proj-b/panel"); code != http.StatusForbidden {
		t.Fatalf("expected 403 for proj-b after switching to selected, got %d", code)
	}

	reloaded := newDirectRemoteManager()
	if reloaded.AllowsProject("proj-b") || !reloaded.AllowsProject("proj-a") {
		t.Fatalf("expected reloaded manager to restore persisted scope=selected")
	}

	// Switching back to "all" re-enables all projects.
	req = httptest.NewRequest(http.MethodPut, "/api/direct-remote/projects", strings.NewReader(`{"scope":"all"}`))
	req.Header.Set("Authorization", "Bearer "+localToken)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 switching back to all scope, got %d: %s", rec.Code, rec.Body.String())
	}
	if code := callTunnel("/api/crews/proj-b/panel"); code != http.StatusOK {
		t.Fatalf("expected 200 for proj-b after switching back to all, got %d", code)
	}
}

func TestDirectRemoteDevicePWADetection(t *testing.T) {
	_, mgr, _ := setupDirectRemoteTestRouter(t)

	// 1. Device recorded directly from a Home Screen PWA carries pwa=true.
	mgr.recordDevice("sess-pwa-direct", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148", directRemoteMethodTailscale, true)
	// 2. Device recorded from regular mobile Safari starts with pwa=false.
	mgr.recordDevice("sess-browser-upgrade", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Safari/604.1", directRemoteMethodTailscale, false)

	st := mgr.Status()
	byID := map[string]directRemoteDevice{}
	for _, d := range st.Devices {
		byID[d.ID] = d
	}
	if !byID["sess-pwa-direct"].PWA {
		t.Fatalf("expected sess-pwa-direct to have PWA=true, got %+v", byID["sess-pwa-direct"])
	}
	if byID["sess-browser-upgrade"].PWA {
		t.Fatalf("expected sess-browser-upgrade to start with PWA=false, got %+v", byID["sess-browser-upgrade"])
	}

	// 3. Subsequent authenticated request with X-AgentWorks-Display: standalone promotes PWA=true and persists immediately.
	tok, err := generateSessionJWT("default", "user", "", "local", "sess-browser-upgrade")
	if err != nil {
		t.Fatalf("generateSessionJWT: %v", err)
	}
	reqStandalone := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	reqStandalone.Header.Set("Authorization", "Bearer "+tok)
	reqStandalone.Header.Set(directRemoteDisplayHeader, "standalone")
	mgr.touchDeviceFromRequest(reqStandalone)

	// Reload from disk right away (within 5-min throttle window) to prove immediate persistence.
	reloaded := newDirectRemoteManager()
	reloadedByID := map[string]directRemoteDevice{}
	for _, d := range reloaded.Status().Devices {
		reloadedByID[d.ID] = d
	}
	if !reloadedByID["sess-browser-upgrade"].PWA {
		t.Fatalf("expected promoted PWA=true to persist immediately across reload, got %+v", reloadedByID["sess-browser-upgrade"])
	}

	// 4. A later request without the header must not downgrade PWA back to false.
	reqPlain := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	reqPlain.Header.Set("Authorization", "Bearer "+tok)
	reloaded.touchDeviceFromRequest(reqPlain)
	for _, d := range reloaded.Status().Devices {
		if d.ID == "sess-browser-upgrade" && !d.PWA {
			t.Fatalf("expected PWA=true to remain sticky when header is omitted")
		}
	}
}

func TestDirectRemoteLegacyConfigPreservesSelectedScope(t *testing.T) {
	_, _, _ = setupDirectRemoteTestRouter(t)

	// 1. Genuinely new configuration (no direct-remote.json yet) defaults to "all".
	fresh := newDirectRemoteManager()
	if st := fresh.Status(); st.Scope != directRemoteScopeAll {
		t.Fatalf("expected fresh config scope=%q, got %q", directRemoteScopeAll, st.Scope)
	}
	if !fresh.AllowsProject("proj-b") {
		t.Fatalf("expected fresh config to allow all projects")
	}

	// 2. Legacy direct-remote.json containing allowed_projects without a scope field must
	// preserve restricted selected-project access rather than silently exposing all projects.
	cfgPath, err := directRemoteConfigPath()
	if err != nil {
		t.Fatalf("directRemoteConfigPath: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	legacyJSON := `{"enabled":true,"method":"instant","allowed_projects":["proj-a"]}`
	if err := os.WriteFile(cfgPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatalf("WriteFile legacy config: %v", err)
	}

	upgraded := newDirectRemoteManager()
	st := upgraded.Status()
	if st.Scope != directRemoteScopeSelected {
		t.Fatalf("expected legacy allowlist config to preserve scope=%q, got %q", directRemoteScopeSelected, st.Scope)
	}
	if !upgraded.AllowsProject("proj-a") {
		t.Fatalf("expected proj-a to remain allowed after upgrade")
	}
	if upgraded.AllowsProject("proj-b") {
		t.Fatalf("expected proj-b to remain blocked after upgrade from legacy allowlist config")
	}
}

func TestDirectRemoteRejectedRequestsPreserveAccess(t *testing.T) {
	_, mgr, _ := setupDirectRemoteTestRouter(t)

	// Start in restricted selected scope with only proj-a allowed.
	allowA := []string{"proj-a"}
	if _, code := mgr.SetAllowedProjects(directRemoteProjectsRequest{
		Scope:           directRemoteScopeSelected,
		AllowedProjects: &allowA,
	}); code != http.StatusOK {
		t.Fatalf("setup SetAllowedProjects failed with %d", code)
	}

	// 1. SetAllowedProjects with scope=all + invalid add_project_id must reject AND keep scope=selected.
	if _, code := mgr.SetAllowedProjects(directRemoteProjectsRequest{
		Scope:        directRemoteScopeAll,
		AddProjectID: "../escape",
	}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid add_project_id, got %d", code)
	}
	if st := mgr.Status(); st.Scope != directRemoteScopeSelected || mgr.AllowsProject("proj-b") {
		t.Fatalf("rejected SetAllowedProjects widened access: scope=%q allowed=%v", st.Scope, st.AllowedProjects)
	}

	// 2. SetAllowedProjects with scope=all + invalid allowed_projects entry must reject AND keep scope=selected.
	badList := []string{"proj-a", "bad/id"}
	if _, code := mgr.SetAllowedProjects(directRemoteProjectsRequest{
		Scope:           directRemoteScopeAll,
		AllowedProjects: &badList,
	}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid allowed_projects entry, got %d", code)
	}
	if st := mgr.Status(); st.Scope != directRemoteScopeSelected || mgr.AllowsProject("proj-b") {
		t.Fatalf("rejected SetAllowedProjects(allowed_projects) widened access: scope=%q allowed=%v", st.Scope, st.AllowedProjects)
	}

	// 3. Start with scope=all + invalid project_id must reject AND keep scope=selected.
	if _, code := mgr.Start(context.Background(), directRemoteStartRequest{
		Method:    directRemoteMethodInstant,
		Scope:     directRemoteScopeAll,
		ProjectID: "../escape",
	}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid Start project_id, got %d", code)
	}
	if st := mgr.Status(); st.Scope != directRemoteScopeSelected || mgr.AllowsProject("proj-b") {
		t.Fatalf("rejected Start(invalid project_id) widened access: scope=%q allowed=%v", st.Scope, st.AllowedProjects)
	}

	// 4. Start with method=domain + scope=all + valid project_id + invalid domain_url must reject AND keep scope=selected + original allowlist.
	if _, code := mgr.Start(context.Background(), directRemoteStartRequest{
		Method:    directRemoteMethodDomain,
		Scope:     directRemoteScopeAll,
		ProjectID: "proj-b",
		DomainURL: "not-a-url",
	}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid domain_url, got %d", code)
	}
	if st := mgr.Status(); st.Scope != directRemoteScopeSelected || mgr.AllowsProject("proj-b") || len(st.AllowedProjects) != 1 || st.AllowedProjects[0] != "proj-a" {
		t.Fatalf("rejected Start(invalid domain_url) widened access: scope=%q allowed=%v", st.Scope, st.AllowedProjects)
	}
}

func TestDirectRemoteFailedSaveReturnsErrorAndPreventsStaleAutoStart(t *testing.T) {
	_, mgr, _ := setupDirectRemoteTestRouter(t)

	cfgPath, err := directRemoteConfigPath()
	if err != nil {
		t.Fatalf("directRemoteConfigPath: %v", err)
	}

	// Block temp-file writes deterministically (even when tests run as root) by placing
	// a non-empty directory at direct-remote.json.tmp.
	blockSaves := func() func() {
		tmpDir := cfgPath + ".tmp"
		if err := os.MkdirAll(filepath.Join(tmpDir, "blocker"), 0o700); err != nil {
			t.Fatalf("create save blocker dir: %v", err)
		}
		return func() { _ = os.RemoveAll(tmpDir) }
	}

	// 1. Widening fails visibly with 500 and keeps restricted scope unchanged.
	allowA := []string{"proj-a"}
	if _, code := mgr.SetAllowedProjects(directRemoteProjectsRequest{
		Scope:           directRemoteScopeSelected,
		AllowedProjects: &allowA,
	}); code != http.StatusOK {
		t.Fatalf("setup selected scope failed: %d", code)
	}
	unblock := blockSaves()
	resp, code := mgr.SetAllowedProjects(directRemoteProjectsRequest{Scope: directRemoteScopeAll})
	unblock()
	if code != http.StatusInternalServerError || resp.Error == "" {
		t.Fatalf("expected 500 with visible error on failed widening save, got code=%d err=%q", code, resp.Error)
	}
	if mgr.Status().Scope != directRemoteScopeSelected || mgr.AllowsProject("proj-b") {
		t.Fatalf("failed widening save must not widen live access: scope=%q", mgr.Status().Scope)
	}

	// 2. Restriction failure while live with autoStart=true persisted on disk:
	//    must return 500, immediately stop live tunnel, apply stricter in-memory scope,
	//    and neutralize stale on-disk auto-start so restart cannot reopen wider access.
	mgr.mu.Lock()
	mgr.scope = directRemoteScopeAll
	mgr.status = directRemoteStatusOn
	mgr.autoStart = true
	mgr.method = directRemoteMethodInstant
	mgr.url = "https://stale-guard.trycloudflare.com"
	if err := mgr.saveConfigLocked(); err != nil {
		mgr.mu.Unlock()
		t.Fatalf("saveConfigLocked setup: %v", err)
	}
	mgr.mu.Unlock()

	unblock = blockSaves()
	resp, code = mgr.SetAllowedProjects(directRemoteProjectsRequest{
		Scope:           directRemoteScopeSelected,
		AllowedProjects: &allowA,
	})
	unblock()

	if code != http.StatusInternalServerError || resp.Error == "" {
		t.Fatalf("expected 500 with visible error on failed restriction save, got code=%d err=%q", code, resp.Error)
	}
	if resp.Status != directRemoteStatusOff {
		t.Fatalf("expected live tunnel to stop when restriction save fails, got status=%q", resp.Status)
	}
	if mgr.AllowsProject("proj-b") {
		t.Fatalf("expected proj-b to be blocked in memory after failed restriction save")
	}

	reloaded := newDirectRemoteManager()
	reloaded.mu.Lock()
	reloaded.loadConfigLocked()
	reloadedAutoStart := reloaded.autoStart
	reloaded.mu.Unlock()
	if reloadedAutoStart {
		t.Fatalf("expected stale autoStart=true on disk to be neutralized when restriction save fails")
	}
}
