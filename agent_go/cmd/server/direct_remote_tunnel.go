package server

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
)

const (
	directRemoteMethodInstant   = "instant"
	directRemoteMethodTailscale = "tailscale"
	directRemoteMethodDomain    = "domain"

	directRemoteStatusOff         = "off"
	directRemoteStatusInstalling  = "installing"
	directRemoteStatusStarting    = "starting"
	directRemoteStatusOn          = "on"
	directRemoteStatusNeedsHelper = "needs_helper"
	directRemoteStatusError       = "error"
	directRemoteStatusRefused     = "refused"

	// Pinned official Cloudflare cloudflared release + verified GitHub asset SHA-256 digests.
	cloudflaredPinnedVersion = "2026.12.0"
)

type cloudflaredAssetSpec struct {
	Filename string
	SHA256   string
	Archive  bool // true for .tgz (darwin), false for raw binary (linux)
}

var cloudflaredAssets = map[string]cloudflaredAssetSpec{
	"darwin/arm64": {
		Filename: "cloudflared-darwin-arm64.tgz",
		SHA256:   "898c3fbb9660b56c1badc03e9cb978e9c503c206dc9ce611126da681de726d60",
		Archive:  true,
	},
	"darwin/amd64": {
		Filename: "cloudflared-darwin-amd64.tgz",
		SHA256:   "09d1bf18ac1659e14d008e4111be2e312b0227173ace39f96219c8e1fa3bf5a7",
		Archive:  true,
	},
	"linux/amd64": {
		Filename: "cloudflared-linux-amd64",
		SHA256:   "55a73f40dfac9bee4a3bde83d8e8ff9364ba35816c4921adca949dc4fb9ba3ef",
		Archive:  false,
	},
	"linux/arm64": {
		Filename: "cloudflared-linux-arm64",
		SHA256:   "113022beb797eb4bb1fa4a32f451aac7ea013dbfad1a55ee22b59c424bf2d373",
		Archive:  false,
	},
}

var tryCloudflareURLRe = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)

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

// directRemoteDevice represents a phone or browser signed in via a direct-tunnel QR code.
type directRemoteDevice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Method   string `json:"method"`
	SignedIn string `json:"signed_in_at"`
	SeenAt   string `json:"seen_at"`
}

// directRemoteStatusResponse is the JSON payload for GET /api/direct-remote/status
// and POST /api/direct-remote/{start,stop}. Never includes tunnel tokens or secrets.
type directRemoteStatusResponse struct {
	Status             string               `json:"status"`
	Method             string               `json:"method"`
	URL                string               `json:"url,omitempty"`
	Host               string               `json:"host,omitempty"`
	MacName            string               `json:"mac_name"`
	HelperInstalled    bool                 `json:"helper_installed"`
	TailscaleAvailable bool                 `json:"tailscale_available"`
	DomainURL          string               `json:"domain_url,omitempty"`
	HasDomainToken     bool                 `json:"has_domain_token"`
	Error              string               `json:"error,omitempty"`
	RefusalReason      string               `json:"refusal_reason,omitempty"`
	Devices            []directRemoteDevice `json:"devices"`
}

type directRemoteStartRequest struct {
	Method      string `json:"method,omitempty"`
	DomainURL   string `json:"domain_url,omitempty"`
	DomainToken string `json:"domain_token,omitempty"`
	AutoInstall *bool  `json:"auto_install,omitempty"`
}

type directRemotePersistedConfig struct {
	Method         string `json:"method,omitempty"`
	DomainURL      string `json:"domain_url,omitempty"`
	DomainTokenEnc string `json:"domain_token_enc,omitempty"`
}

type directRemoteManager struct {
	mu          sync.Mutex
	baseHandler http.Handler

	status   string
	method   string
	url      string
	errMsg   string
	started  time.Time
	runGen   uint64 // monotonic generation to ignore stale exit callbacks
	stopping bool

	domainURL   string
	domainToken string

	tunnelSrv      *http.Server
	tunnelListener net.Listener
	tunnelPort     int
	tunnelCmd      *exec.Cmd
	tunnelCancel   context.CancelFunc
	tailscaleUsed  bool

	devices map[string]*directRemoteDevice
	// Pending QR code IDs minted for direct remote so Stop() revokes them.
	pendingCodeIDs map[string]string // codeID -> userID

	// Test hooks (nil in production).
	downloadBaseURL string
	httpClient      *http.Client
}

var directRemote = newDirectRemoteManager()

func newDirectRemoteManager() *directRemoteManager {
	return &directRemoteManager{
		status:         directRemoteStatusOff,
		method:         directRemoteMethodInstant,
		devices:        map[string]*directRemoteDevice{},
		pendingCodeIDs: map[string]string{},
	}
}

func (m *directRemoteManager) setHandler(h http.Handler) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.baseHandler = h
}

func directRemoteDisabledByPolicy() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("AGENTWORKS_DISABLE_DIRECT_REMOTE")))
	return v == "1" || v == "true" || v == "yes"
}

const directRemotePolicyRefusal = "Direct links are disabled by your workspace policy. Sign in to your company server instead."

func validDirectRemoteMethod(method string) bool {
	return method == directRemoteMethodInstant || method == directRemoteMethodTailscale || method == directRemoteMethodDomain
}

func directRemoteConfigPath() (string, error) {
	root, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "direct-remote.json"), nil
}

func directRemoteManagedBinPath() (string, error) {
	root, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	name := "cloudflared"
	if runtime.GOOS == "windows" {
		name = "cloudflared.exe"
	}
	return filepath.Join(root, "bin", name), nil
}

func encryptDirectRemoteSecret(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	secret := GetAuthSecret()
	if len(secret) == 0 {
		return "", fmt.Errorf("auth secret unavailable for token encryption")
	}
	key := sha256.Sum256(append([]byte("direct-remote-token-v1:"), secret...))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(ct), nil
}

func decryptDirectRemoteSecret(encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	secret := GetAuthSecret()
	if len(secret) == 0 {
		return "", fmt.Errorf("auth secret unavailable for token decryption")
	}
	key := sha256.Sum256(append([]byte("direct-remote-token-v1:"), secret...))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", fmt.Errorf("ciphertext too short")
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	pt, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

func (m *directRemoteManager) loadConfigLocked() {
	if m.domainURL != "" || m.domainToken != "" {
		return
	}
	cfgPath, err := directRemoteConfigPath()
	if err != nil {
		return
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return
	}
	var cfg directRemotePersistedConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return
	}
	if validDirectRemoteMethod(cfg.Method) && m.status == directRemoteStatusOff {
		m.method = cfg.Method
	}
	if cfg.DomainURL != "" {
		m.domainURL = cfg.DomainURL
	}
	if cfg.DomainTokenEnc != "" {
		if pt, err := decryptDirectRemoteSecret(cfg.DomainTokenEnc); err == nil {
			m.domainToken = pt
		}
	}
}

func (m *directRemoteManager) saveConfigLocked() error {
	cfgPath, err := directRemoteConfigPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		return err
	}
	enc, err := encryptDirectRemoteSecret(m.domainToken)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(directRemotePersistedConfig{
		Method:         m.method,
		DomainURL:      m.domainURL,
		DomainTokenEnc: enc,
	}, "", "  ")
	if err != nil {
		return err
	}
	tmp := cfgPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, cfgPath)
}

func findCloudflaredBinary() (string, bool) {
	if envBin := strings.TrimSpace(os.Getenv("AGENTWORKS_CLOUDFLARED_BIN")); envBin != "" {
		if st, err := os.Stat(envBin); err == nil && !st.IsDir() {
			return envBin, true
		}
		return "", false
	}
	if managed, err := directRemoteManagedBinPath(); err == nil {
		if st, err := os.Stat(managed); err == nil && !st.IsDir() {
			return managed, true
		}
	}
	if p, err := exec.LookPath("cloudflared"); err == nil && p != "" {
		return p, true
	}
	for _, candidate := range []string{"/opt/homebrew/bin/cloudflared", "/usr/local/bin/cloudflared"} {
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate, true
		}
	}
	return "", false
}

func findTailscaleBinary() (string, bool) {
	if envBin := strings.TrimSpace(os.Getenv("AGENTWORKS_TAILSCALE_BIN")); envBin != "" {
		if st, err := os.Stat(envBin); err == nil && !st.IsDir() {
			return envBin, true
		}
		return "", false
	}
	if p, err := exec.LookPath("tailscale"); err == nil && p != "" {
		return p, true
	}
	for _, candidate := range []string{
		"/Applications/Tailscale.app/Contents/MacOS/Tailscale",
		"/opt/homebrew/bin/tailscale",
		"/usr/local/bin/tailscale",
	} {
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate, true
		}
	}
	return "", false
}

// downloadAndVerifyCloudflared fetches the pinned official cloudflared release,
// verifies its SHA-256 digest before extracting, and atomically installs it into
// <stateRoot>/bin/cloudflared.
func (m *directRemoteManager) downloadAndVerifyCloudflared(ctx context.Context) (string, error) {
	platformKey := runtime.GOOS + "/" + runtime.GOARCH
	spec, ok := cloudflaredAssets[platformKey]
	if !ok {
		return "", fmt.Errorf("automatic cloudflared download is not supported on %s; install cloudflared manually", platformKey)
	}
	destPath, err := directRemoteManagedBinPath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return "", fmt.Errorf("create helper directory: %w", err)
	}

	baseURL := strings.TrimRight(m.downloadBaseURL, "/")
	if baseURL == "" {
		baseURL = fmt.Sprintf("https://github.com/cloudflare/cloudflared/releases/download/%s", cloudflaredPinnedVersion)
	}
	downloadURL := baseURL + "/" + spec.Filename

	client := m.httpClient
	if client == nil {
		client = &http.Client{Timeout: 90 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "AgentWorks-DirectRemote/1.0")
	log.Printf("[DIRECT_TUNNEL] event=helper_download_start version=%s platform=%s", cloudflaredPinnedVersion, platformKey)

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download cloudflared: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download cloudflared failed (HTTP %d)", resp.StatusCode)
	}

	tmpArchive, err := os.CreateTemp(filepath.Dir(destPath), "cloudflared-dl-*")
	if err != nil {
		return "", err
	}
	tmpArchivePath := tmpArchive.Name()
	defer os.Remove(tmpArchivePath)

	hasher := sha256.New()
	// Cap download size at 150 MiB to guard against runaway responses.
	limited := io.LimitReader(resp.Body, 150<<20)
	if _, err := io.Copy(io.MultiWriter(tmpArchive, hasher), limited); err != nil {
		tmpArchive.Close()
		return "", fmt.Errorf("read cloudflared download: %w", err)
	}
	if err := tmpArchive.Close(); err != nil {
		return "", err
	}

	gotHash := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(gotHash, spec.SHA256) {
		log.Printf("[DIRECT_TUNNEL] event=helper_download_refused reason=sha256_mismatch expected=%s got=%s", spec.SHA256, gotHash)
		return "", fmt.Errorf("cloudflared download failed integrity check (SHA-256 mismatch)")
	}

	tmpBin, err := os.CreateTemp(filepath.Dir(destPath), "cloudflared-bin-*")
	if err != nil {
		return "", err
	}
	tmpBinPath := tmpBin.Name()
	defer os.Remove(tmpBinPath)

	if spec.Archive {
		if err := extractCloudflaredFromTarGz(tmpArchivePath, tmpBin); err != nil {
			tmpBin.Close()
			return "", fmt.Errorf("extract cloudflared archive: %w", err)
		}
	} else {
		src, err := os.Open(tmpArchivePath)
		if err != nil {
			tmpBin.Close()
			return "", err
		}
		_, copyErr := io.Copy(tmpBin, src)
		src.Close()
		if copyErr != nil {
			tmpBin.Close()
			return "", copyErr
		}
	}
	if err := tmpBin.Chmod(0o755); err != nil {
		tmpBin.Close()
		return "", err
	}
	if err := tmpBin.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpBinPath, destPath); err != nil {
		return "", err
	}
	if runtime.GOOS == "darwin" {
		_ = exec.Command("xattr", "-d", "com.apple.quarantine", destPath).Run()
	}
	log.Printf("[DIRECT_TUNNEL] event=helper_download_complete version=%s platform=%s", cloudflaredPinnedVersion, platformKey)
	return destPath, nil
}

func extractCloudflaredFromTarGz(archivePath string, dst io.Writer) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeReg && filepath.Base(hdr.Name) == "cloudflared" {
			_, err := io.Copy(dst, io.LimitReader(tr, 150<<20))
			return err
		}
	}
	return fmt.Errorf("cloudflared binary not found in archive")
}

// directTunnelMiddleware wraps the main AgentWorks router on the dedicated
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

		// 7. Source-dev fallback: when running from source without built static/index.html,
		// reverse-proxy non-API frontend requests to the local dev server (never redirect
		// the phone to http://127.0.0.1:<vitePort>).
		if !strings.HasPrefix(p, "/api/") && !strings.HasPrefix(p, "/ws") && !strings.HasPrefix(p, "/d/") && !strings.HasPrefix(p, "/p/") {
			if devProxy := directTunnelDevFrontendProxy(); devProxy != nil {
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

func directTunnelDevFrontendProxy() http.Handler {
	indexPath := filepath.Join(staticFrontendDir(), "index.html")
	if _, err := os.Stat(indexPath); err == nil {
		return nil
	}
	raw := strings.TrimSpace(os.Getenv("AGENTWORKS_CLI_BROWSER_URL"))
	if raw == "" {
		return nil
	}
	target, err := url.Parse(raw)
	if err != nil || target.Host == "" {
		return nil
	}
	host := target.Hostname()
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return nil
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) {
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

func (m *directRemoteManager) recordDevice(sessionID, userAgent, method string) {
	if sessionID == "" {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	name := friendlyDeviceNameFromUA(userAgent)
	if method == "" {
		method = directRemoteMethodInstant
	}
	m.mu.Lock()
	m.devices[sessionID] = &directRemoteDevice{
		ID:       sessionID,
		Name:     name,
		Method:   method,
		SignedIn: now,
		SeenAt:   now,
	}
	m.mu.Unlock()
	log.Printf("[DIRECT_TUNNEL] event=device_signed_in session_id=%s device=%q method=%s", sessionID, name, method)
}

func (m *directRemoteManager) revokeDevice(sessionID string) bool {
	if strings.TrimSpace(sessionID) == "" {
		return false
	}
	m.mu.Lock()
	dev, ok := m.devices[sessionID]
	delete(m.devices, sessionID)
	m.mu.Unlock()
	if !ok {
		return false
	}
	revokeSession(sessionID)
	log.Printf("[DIRECT_TUNNEL] event=device_revoked session_id=%s device=%q", sessionID, dev.Name)
	return true
}

func (m *directRemoteManager) revokeAllDevices() int {
	m.mu.Lock()
	ids := make([]string, 0, len(m.devices))
	for id := range m.devices {
		ids = append(ids, id)
	}
	m.devices = map[string]*directRemoteDevice{}
	m.mu.Unlock()
	for _, id := range ids {
		revokeSession(id)
	}
	if len(ids) > 0 {
		log.Printf("[DIRECT_TUNNEL] event=all_devices_revoked count=%d", len(ids))
	}
	return len(ids)
}

func (m *directRemoteManager) snapshotLocked() directRemoteStatusResponse {
	m.loadConfigLocked()
	_, helperOK := findCloudflaredBinary()
	_, tsOK := findTailscaleBinary()

	status := m.status
	refusal := ""
	if directRemoteDisabledByPolicy() {
		status = directRemoteStatusRefused
		refusal = directRemotePolicyRefusal
	}

	host := ""
	if m.url != "" {
		if parsed, err := url.Parse(m.url); err == nil {
			host = parsed.Host
		}
	}

	devices := make([]directRemoteDevice, 0, len(m.devices))
	for _, d := range m.devices {
		if sessionRevoked(d.ID) {
			continue
		}
		devices = append(devices, *d)
	}

	return directRemoteStatusResponse{
		Status:             status,
		Method:             m.method,
		URL:                m.url,
		Host:               host,
		MacName:            desktopMacDisplayName(),
		HelperInstalled:    helperOK,
		TailscaleAvailable: tsOK,
		DomainURL:          m.domainURL,
		HasDomainToken:     m.domainToken != "",
		Error:              m.errMsg,
		RefusalReason:      refusal,
		Devices:            devices,
	}
}

func (m *directRemoteManager) Status() directRemoteStatusResponse {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

func (m *directRemoteManager) ActiveURL() (string, string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.status != directRemoteStatusOn || m.url == "" {
		return "", "", false
	}
	return m.url, m.method, true
}

func (m *directRemoteManager) startLoopbackServerLocked() (int, error) {
	if m.baseHandler == nil {
		return 0, fmt.Errorf("server handler is not initialized")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("listen loopback tunnel port: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	srv := &http.Server{
		WriteTimeout: 0,
		ReadTimeout:  30 * time.Second,
		IdleTimeout:  300 * time.Second,
		Handler:      m.wrapTunnelHandler(m.baseHandler),
	}
	m.tunnelListener = ln
	m.tunnelSrv = srv
	m.tunnelPort = port
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[DIRECT_TUNNEL] event=loopback_error err=%v", err)
		}
	}()
	log.Printf("[DIRECT_TUNNEL] event=loopback_started port=%d", port)
	return port, nil
}

func (m *directRemoteManager) stopResourcesLocked() {
	m.runGen++
	m.stopping = true

	if m.tunnelCancel != nil {
		m.tunnelCancel()
		m.tunnelCancel = nil
	}
	if m.tunnelCmd != nil && m.tunnelCmd.Process != nil {
		_ = m.tunnelCmd.Process.Kill()
		m.tunnelCmd = nil
	}
	if m.tailscaleUsed {
		m.tailscaleUsed = false
		if tsBin, ok := findTailscaleBinary(); ok {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = exec.CommandContext(ctx, tsBin, "serve", "--https=443", "off").Run()
			cancel()
		}
	}
	if m.tunnelSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = m.tunnelSrv.Shutdown(ctx)
		cancel()
		m.tunnelSrv = nil
	}
	if m.tunnelListener != nil {
		_ = m.tunnelListener.Close()
		m.tunnelListener = nil
	}
	m.tunnelPort = 0

	// Revoke any pending direct QR codes so nothing stale can be redeemed after stop.
	for codeID, userID := range m.pendingCodeIDs {
		phoneLogins.revoke(userID, codeID)
	}
	m.pendingCodeIDs = map[string]string{}
	m.url = ""
	m.errMsg = ""
	m.status = directRemoteStatusOff
	m.stopping = false
}

// Stop terminates any running direct tunnel, closes its loopback listener, and
// revokes pending QR codes. Safe to call during server shutdown.
func (m *directRemoteManager) Stop() directRemoteStatusResponse {
	m.mu.Lock()
	defer m.mu.Unlock()
	wasOn := m.status != directRemoteStatusOff
	m.stopResourcesLocked()
	if wasOn {
		log.Printf("[DIRECT_TUNNEL] event=stopped method=%s", m.method)
	}
	return m.snapshotLocked()
}

// Start brings up Direct Remote Control in the requested mode (instant, tailscale,
// or domain). Auto-downloads cloudflared on first click when autoInstall is true.
func (m *directRemoteManager) Start(ctx context.Context, req directRemoteStartRequest) (directRemoteStatusResponse, int) {
	if directRemoteDisabledByPolicy() {
		log.Printf("[DIRECT_TUNNEL] event=start_refused reason=workspace_policy")
		return m.Status(), http.StatusForbidden
	}

	autoInstall := true
	if req.AutoInstall != nil {
		autoInstall = *req.AutoInstall
	}

	m.mu.Lock()
	m.loadConfigLocked()

	method := strings.TrimSpace(req.Method)
	if method == "" {
		method = m.method
	}
	if !validDirectRemoteMethod(method) {
		m.mu.Unlock()
		return directRemoteStatusResponse{Status: directRemoteStatusError, Method: m.method, Error: "Choose Instant link, Tailscale, or Your own domain.", Devices: []directRemoteDevice{}}, http.StatusBadRequest
	}

	if method == directRemoteMethodDomain {
		if rawURL := strings.TrimSpace(req.DomainURL); rawURL != "" {
			parsed, err := url.Parse(rawURL)
			if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
				m.mu.Unlock()
				return directRemoteStatusResponse{Status: directRemoteStatusError, Method: method, Error: "Enter a valid public URL such as https://mac.example.com.", Devices: []directRemoteDevice{}}, http.StatusBadRequest
			}
			m.domainURL = strings.TrimRight(rawURL, "/")
		}
		if tok := strings.TrimSpace(req.DomainToken); tok != "" {
			m.domainToken = tok
		}
		if m.domainURL == "" || m.domainToken == "" {
			m.mu.Unlock()
			return directRemoteStatusResponse{Status: directRemoteStatusError, Method: method, Error: "Enter both your public URL and your Cloudflare tunnel token.", Devices: []directRemoteDevice{}}, http.StatusBadRequest
		}
	}

	// Cleanly stop any prior tunnel before starting/switching methods.
	m.stopResourcesLocked()
	m.method = method
	if err := m.saveConfigLocked(); err != nil {
		log.Printf("[DIRECT_TUNNEL] event=config_save_warning err=%v", err)
	}
	gen := m.runGen

	// Resolve required helper binary before starting the loopback listener.
	var helperBin string
	if method == directRemoteMethodInstant || method == directRemoteMethodDomain {
		bin, ok := findCloudflaredBinary()
		if !ok {
			if !autoInstall {
				m.status = directRemoteStatusNeedsHelper
				m.errMsg = "Install the cloudflared helper to open a direct link."
				snap := m.snapshotLocked()
				m.mu.Unlock()
				log.Printf("[DIRECT_TUNNEL] event=start_needs_helper method=%s reason=cloudflared_missing", method)
				return snap, http.StatusOK
			}
			m.status = directRemoteStatusInstalling
			m.mu.Unlock()
			dlBin, dlErr := m.downloadAndVerifyCloudflared(ctx)
			m.mu.Lock()
			if m.runGen != gen {
				snap := m.snapshotLocked()
				m.mu.Unlock()
				return snap, http.StatusOK
			}
			if dlErr != nil {
				m.status = directRemoteStatusNeedsHelper
				m.errMsg = fmt.Sprintf("Could not download cloudflared automatically (%v). Install it with Homebrew or try Tailscale.", dlErr)
				snap := m.snapshotLocked()
				m.mu.Unlock()
				log.Printf("[DIRECT_TUNNEL] event=start_failed method=%s reason=helper_download_failed err=%v", method, dlErr)
				return snap, http.StatusOK
			}
			bin = dlBin
		}
		helperBin = bin
	} else {
		bin, ok := findTailscaleBinary()
		if !ok {
			m.status = directRemoteStatusError
			m.errMsg = "Tailscale isn't installed on this Mac. Open Tailscale or use Instant link instead."
			snap := m.snapshotLocked()
			m.mu.Unlock()
			log.Printf("[DIRECT_TUNNEL] event=start_failed method=tailscale reason=tailscale_missing")
			return snap, http.StatusOK
		}
		helperBin = bin
	}

	m.status = directRemoteStatusStarting
	port, err := m.startLoopbackServerLocked()
	if err != nil {
		m.status = directRemoteStatusError
		m.errMsg = "Could not open local tunnel port."
		snap := m.snapshotLocked()
		m.mu.Unlock()
		log.Printf("[DIRECT_TUNNEL] event=start_failed method=%s reason=loopback_listen_failed err=%v", method, err)
		return snap, http.StatusInternalServerError
	}

	domainURL := m.domainURL
	domainToken := m.domainToken
	m.mu.Unlock()

	var publicURL string
	var startErr error
	switch method {
	case directRemoteMethodInstant:
		publicURL, startErr = m.launchCloudflareQuickTunnel(ctx, gen, helperBin, port)
	case directRemoteMethodDomain:
		publicURL, startErr = m.launchCloudflareNamedTunnel(ctx, gen, helperBin, port, domainURL, domainToken)
	case directRemoteMethodTailscale:
		publicURL, startErr = m.launchTailscaleServe(ctx, gen, helperBin, port)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.runGen != gen {
		// Stopped or superseded while starting.
		return m.snapshotLocked(), http.StatusOK
	}
	if startErr != nil {
		m.stopResourcesLocked()
		m.status = directRemoteStatusError
		m.errMsg = startErr.Error()
		log.Printf("[DIRECT_TUNNEL] event=start_failed method=%s reason=%q", method, startErr.Error())
		return m.snapshotLocked(), http.StatusOK
	}

	m.status = directRemoteStatusOn
	m.url = strings.TrimRight(publicURL, "/")
	m.errMsg = ""
	m.started = time.Now()
	log.Printf("[DIRECT_TUNNEL] event=started method=%s host=%s loopback_port=%d", method, hostOfURL(m.url), port)
	return m.snapshotLocked(), http.StatusOK
}

func hostOfURL(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return ""
}

func (m *directRemoteManager) launchCloudflareQuickTunnel(ctx context.Context, gen uint64, bin string, port int) (string, error) {
	runCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(runCtx, bin, "tunnel", "--no-autoupdate", "--url", fmt.Sprintf("http://127.0.0.1:%d", port))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return "", fmt.Errorf("could not start cloudflared")
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return "", fmt.Errorf("could not start cloudflared")
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return "", fmt.Errorf("could not start cloudflared: %v", err)
	}

	m.mu.Lock()
	if m.runGen != gen {
		m.mu.Unlock()
		cancel()
		_ = cmd.Process.Kill()
		return "", fmt.Errorf("canceled")
	}
	m.tunnelCmd = cmd
	m.tunnelCancel = cancel
	m.mu.Unlock()

	urlCh := make(chan string, 1)
	scanPipe := func(r io.Reader) {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			line := sc.Text()
			if match := tryCloudflareURLRe.FindString(line); match != "" {
				select {
				case urlCh <- match:
				default:
				}
			}
		}
	}
	go scanPipe(stdout)
	go scanPipe(stderr)

	exitCh := make(chan error, 1)
	go func() {
		waitErr := cmd.Wait()
		exitCh <- waitErr
		m.onTunnelProcessExit(gen, waitErr)
	}()

	waitCtx, waitCancel := context.WithTimeout(ctx, 25*time.Second)
	defer waitCancel()

	select {
	case u := <-urlCh:
		return u, nil
	case waitErr := <-exitCh:
		cancel()
		if waitErr != nil {
			return "", fmt.Errorf("Couldn't open a secure link right now. Check your internet connection, then try again.")
		}
		return "", fmt.Errorf("cloudflared stopped before assigning a link")
	case <-waitCtx.Done():
		cancel()
		_ = cmd.Process.Kill()
		return "", fmt.Errorf("Timed out waiting for Cloudflare link. Check your internet connection, then try again.")
	}
}

func (m *directRemoteManager) launchCloudflareNamedTunnel(ctx context.Context, gen uint64, bin string, port int, domainURL, token string) (string, error) {
	runCtx, cancel := context.WithCancel(context.Background())
	// Pass TUNNEL_TOKEN via environment rather than argv so process listings never expose it.
	cmd := exec.CommandContext(runCtx, bin, "tunnel", "--no-autoupdate", "run", "--url", fmt.Sprintf("http://127.0.0.1:%d", port))
	cmd.Env = append(os.Environ(), "TUNNEL_TOKEN="+token)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return "", fmt.Errorf("could not start cloudflared")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return "", fmt.Errorf("could not start cloudflared")
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return "", fmt.Errorf("could not start cloudflared: %v", err)
	}

	m.mu.Lock()
	if m.runGen != gen {
		m.mu.Unlock()
		cancel()
		_ = cmd.Process.Kill()
		return "", fmt.Errorf("canceled")
	}
	m.tunnelCmd = cmd
	m.tunnelCancel = cancel
	m.mu.Unlock()

	readyCh := make(chan struct{}, 1)
	drain := func(r io.Reader) {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			line := strings.ToLower(sc.Text())
			if strings.Contains(line, "registered tunnel connection") {
				select {
				case readyCh <- struct{}{}:
				default:
				}
			}
		}
	}
	go drain(stdout)
	go drain(stderr)

	exitCh := make(chan error, 1)
	go func() {
		waitErr := cmd.Wait()
		exitCh <- waitErr
		m.onTunnelProcessExit(gen, waitErr)
	}()

	waitCtx, waitCancel := context.WithTimeout(ctx, 12*time.Second)
	defer waitCancel()
	// Named tunnels usually register within 1-3s; if still running cleanly after 3s we treat as active.
	grace := time.NewTimer(3 * time.Second)
	defer grace.Stop()

	select {
	case <-readyCh:
		return domainURL, nil
	case <-grace.C:
		return domainURL, nil
	case <-exitCh:
		cancel()
		return "", fmt.Errorf("Cloudflare rejected this tunnel token or could not connect. Check the token and try again.")
	case <-waitCtx.Done():
		cancel()
		_ = cmd.Process.Kill()
		return "", fmt.Errorf("Timed out connecting to Cloudflare.")
	}
}

func (m *directRemoteManager) launchTailscaleServe(ctx context.Context, gen uint64, bin string, port int) (string, error) {
	statusCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(statusCtx, bin, "status", "--json").Output()
	if err != nil {
		return "", fmt.Errorf("Tailscale isn't signed in or running on this Mac. Open Tailscale or use Instant link instead.")
	}
	var tsStatus struct {
		BackendState string `json:"BackendState"`
		Self         struct {
			DNSName string `json:"DNSName"`
		} `json:"Self"`
	}
	if err := json.Unmarshal(out, &tsStatus); err != nil {
		return "", fmt.Errorf("Could not read Tailscale status on this Mac.")
	}
	if tsStatus.BackendState != "Running" {
		return "", fmt.Errorf("Tailscale isn't connected right now. Connect Tailscale or use Instant link instead.")
	}
	dnsName := strings.TrimSuffix(strings.TrimSpace(tsStatus.Self.DNSName), ".")
	if dnsName == "" {
		return "", fmt.Errorf("Enable MagicDNS and HTTPS in Tailscale to get a *.ts.net link, or use Instant link instead.")
	}

	serveCtx, serveCancel := context.WithTimeout(ctx, 10*time.Second)
	defer serveCancel()
	serveCmd := exec.CommandContext(serveCtx, bin, "serve", "--bg", "--https=443", fmt.Sprintf("http://127.0.0.1:%d", port))
	if outBytes, err := serveCmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(outBytes))
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("Could not enable Tailscale Serve: %s", msg)
	}

	m.mu.Lock()
	if m.runGen != gen {
		m.mu.Unlock()
		return "", fmt.Errorf("canceled")
	}
	m.tailscaleUsed = true
	m.mu.Unlock()
	return "https://" + dnsName, nil
}

func (m *directRemoteManager) onTunnelProcessExit(gen uint64, waitErr error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.runGen != gen || m.stopping || m.status != directRemoteStatusOn {
		return
	}
	log.Printf("[DIRECT_TUNNEL] event=process_exited_unexpectedly method=%s err=%v", m.method, waitErr)
	m.stopResourcesLocked()
	m.status = directRemoteStatusError
	m.errMsg = "The secure link closed unexpectedly. Turn Remote Control back on to reconnect."
}

// directRemoteLocalOnlyGate ensures only the local Mac app (never a remote phone
// over the tunnel or a server deployment) can control Direct Remote Control.
func directRemoteLocalOnlyGate(w http.ResponseWriter, r *http.Request) bool {
	if !IsLocalMode() {
		http.Error(w, `{"error":"Direct Remote Control is only available in the Mac app."}`, http.StatusNotFound)
		return false
	}
	if isDirectTunnelRequest(r) {
		log.Printf("[DIRECT_TUNNEL] event=refused path=%s reason=tunnel_cannot_manage_self", r.URL.Path)
		http.Error(w, `{"error":"Manage Remote Control directly on your Mac."}`, http.StatusForbidden)
		return false
	}
	user := GetUserFromContext(r.Context())
	if user == nil || user.AccessToken != nil || !plainSessionClaims(user) {
		http.Error(w, `{"error":"Local Mac sign-in required."}`, http.StatusUnauthorized)
		return false
	}
	return true
}

func (api *StreamingAPI) handleDirectRemoteStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !directRemoteLocalOnlyGate(w, r) {
		return
	}
	_ = json.NewEncoder(w).Encode(directRemote.Status())
}

func (api *StreamingAPI) handleDirectRemoteStart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !directRemoteLocalOnlyGate(w, r) {
		return
	}
	var req directRemoteStartRequest
	if r.Body != nil {
		body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024))
		if err != nil {
			http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
				return
			}
		}
	}
	resp, code := directRemote.Start(r.Context(), req)
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(resp)
}

func (api *StreamingAPI) handleDirectRemoteStop(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !directRemoteLocalOnlyGate(w, r) {
		return
	}
	_ = json.NewEncoder(w).Encode(directRemote.Stop())
}

func (api *StreamingAPI) handleDirectRemoteQRCreate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	if !directRemoteLocalOnlyGate(w, r) {
		return
	}
	activeURL, method, ok := directRemote.ActiveURL()
	if !ok {
		http.Error(w, `{"error":"Turn on Remote Control first to generate a phone QR code."}`, http.StatusConflict)
		return
	}

	var req phoneLoginCreateRequest
	if r.Body != nil {
		body, err := io.ReadAll(io.LimitReader(r.Body, 8192))
		if err != nil {
			http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				http.Error(w, `{"error":"Invalid request body"}`, http.StatusBadRequest)
				return
			}
		}
	}

	returnTo := "/"
	if strings.TrimSpace(req.ReturnTo) != "" {
		safe := safeProductAuthReturn(strings.TrimSpace(req.ReturnTo))
		if safe == "" {
			http.Error(w, `{"error":"Invalid return destination"}`, http.StatusBadRequest)
			return
		}
		returnTo = safe
	}

	user := GetUserFromContext(r.Context())
	entry, err := phoneLogins.createDirect(user, returnTo, method)
	if err != nil {
		http.Error(w, `{"error":"Could not generate sign-in QR code"}`, http.StatusServiceUnavailable)
		return
	}

	directRemote.mu.Lock()
	directRemote.pendingCodeIDs[entry.CodeID] = user.UserID
	directRemote.mu.Unlock()

	ttlSeconds := int(phoneLogins.ttl.Seconds())
	if ttlSeconds <= 0 {
		ttlSeconds = int(phoneLoginCodeExpiration.Seconds())
	}
	loginURL := strings.TrimRight(activeURL, "/") + "/auth/phone#" + entry.Code
	log.Printf("[DIRECT_TUNNEL] event=qr_issued code_id=%s method=%s host=%s return_to=%q", entry.CodeID, method, hostOfURL(activeURL), returnTo)
	_ = json.NewEncoder(w).Encode(phoneLoginCreateResponse{
		CodeID:     entry.CodeID,
		LoginURL:   loginURL,
		ReturnTo:   returnTo,
		ExpiresAt:  entry.ExpiresAt.UTC().Format(time.RFC3339),
		TTLSeconds: ttlSeconds,
		Username:   user.Username,
	})
}

func (api *StreamingAPI) handleDirectRemoteQRCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	if !directRemoteLocalOnlyGate(w, r) {
		return
	}
	user := GetUserFromContext(r.Context())
	codeID := mux.Vars(r)["code_id"]
	if !validPhoneLoginCodeID(codeID) {
		http.Error(w, `{"error":"Invalid code id"}`, http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodDelete {
		if phoneLogins.revoke(user.UserID, codeID) {
			log.Printf("[DIRECT_TUNNEL] event=qr_revoked code_id=%s", codeID)
		}
		directRemote.mu.Lock()
		delete(directRemote.pendingCodeIDs, codeID)
		directRemote.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	status := phoneLogins.status(user.UserID, codeID)
	_ = json.NewEncoder(w).Encode(phoneLoginStatusResponse{
		CodeID: codeID,
		Status: status,
	})
}

func (api *StreamingAPI) handleDirectRemoteRevokeDevice(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !directRemoteLocalOnlyGate(w, r) {
		return
	}
	sessionID := strings.TrimSpace(mux.Vars(r)["session_id"])
	if sessionID == "" {
		directRemote.revokeAllDevices()
	} else {
		directRemote.revokeDevice(sessionID)
	}
	_ = json.NewEncoder(w).Encode(directRemote.Status())
}
