package server

import (
	"bufio"
	"context"
	"crypto/sha256"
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
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/sealbox"
)

const (
	directRemoteMethodInstant   = "instant"
	directRemoteMethodTailscale = "tailscale"
	directRemoteMethodDomain    = "domain"

	directRemoteScopeSelected = "selected"
	directRemoteScopeAll      = "all"

	directRemoteStatusOff         = "off"
	directRemoteStatusInstalling  = "installing"
	directRemoteStatusStarting    = "starting"
	directRemoteStatusOn          = "on"
	directRemoteStatusNeedsHelper = "needs_helper"
	directRemoteStatusError       = "error"
	directRemoteStatusRefused     = "refused"

	directRemotePolicyRefusal = "Direct links are disabled by your workspace policy. Sign in to your company server instead."

	directRemoteDevicePersistInterval = 5 * time.Minute
)

var (
	tryCloudflareURLRe   = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)
	directRemoteTokenAAD = []byte("direct-remote-domain-token-v1")

	quickTunnelRegisterTimeout = 25 * time.Second
	quickTunnelDNSTimeout      = 25 * time.Second
	quickTunnelDNSPollInterval = 500 * time.Millisecond
)

// directRemoteDevice represents a phone or browser signed in via a direct-tunnel QR code.
type directRemoteDevice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Method   string `json:"method"`
	SignedIn string `json:"signed_in_at"`
	SeenAt   string `json:"seen_at"`
	PWA      bool   `json:"pwa,omitempty"`
}

const directRemoteDisplayHeader = "X-AgentWorks-Display"

// requestHasStandaloneDisplay reports whether the caller identified itself as an
// installed Home Screen Web App (PWA) via X-AgentWorks-Display: standalone.
func requestHasStandaloneDisplay(r *http.Request) bool {
	if r == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get(directRemoteDisplayHeader)), "standalone")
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
	AllowedProjects    []string             `json:"allowed_projects"`
	Scope              string               `json:"scope"`
	ServerRelayEnabled bool                 `json:"server_relay_enabled"`
	ServerConnectionID string               `json:"server_connection_id,omitempty"`
	ServerRelaySyncing bool                 `json:"server_relay_syncing,omitempty"`
	ServerRelayError   string               `json:"server_relay_error,omitempty"`
	Places             []directRemotePlace  `json:"places,omitempty"`
}

type directRemoteStartRequest struct {
	Method      string `json:"method,omitempty"`
	DomainURL   string `json:"domain_url,omitempty"`
	DomainToken string `json:"domain_token,omitempty"`
	AutoInstall *bool  `json:"auto_install,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	Scope       string `json:"scope,omitempty"`
}

type directRemoteStopRequest struct {
	ClearProjects bool `json:"clear_projects,omitempty"`
}

type directRemoteProjectsRequest struct {
	AllowedProjects *[]string `json:"allowed_projects,omitempty"`
	AddProjectID    string    `json:"add_project_id,omitempty"`
	RemoveProjectID string    `json:"remove_project_id,omitempty"`
	Scope           string    `json:"scope,omitempty"`
}

type directRemotePersistedConfig struct {
	Enabled         bool                 `json:"enabled,omitempty"`
	Method          string               `json:"method,omitempty"`
	DomainURL       string               `json:"domain_url,omitempty"`
	DomainTokenEnc  string               `json:"domain_token_enc,omitempty"`
	Devices            []directRemoteDevice `json:"devices,omitempty"`
	AllowedProjects    []string             `json:"allowed_projects,omitempty"`
	Scope              string               `json:"scope,omitempty"`
	ServerRelayEnabled *bool                `json:"server_relay_enabled,omitempty"`
	ServerConnectionID string               `json:"server_connection_id,omitempty"`
}

type directRemoteManager struct {
	mu          sync.Mutex
	baseHandler http.Handler
	backendPort int

	configLoaded bool
	autoStart    bool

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

	devices         map[string]*directRemoteDevice
	deviceLastSaved map[string]time.Time
	// Projects explicitly enabled for Direct Remote Control (default-deny when scope == "selected").
	allowedProjects map[string]struct{}
	scope           string
	// Mac-level Via server Remote Control preference and coverage cache (#7423).
	serverRelayConfigured bool
	serverRelayEnabled    bool
	serverConnectionID    string
	serverRelaySyncing    bool
	serverRelayErr        string
	lastServerSyncAt      time.Time
	cachedPlaces          []directRemotePlace
	cachedPlacesAt        time.Time
	lastScopeLog          string
	// Pending QR code IDs minted for direct remote so Stop() revokes them.
	pendingCodeIDs map[string]string // codeID -> userID

	// Optional resolver for mapping live session IDs to their workspace path/project ID.
	sessionWorkspaceResolver func(sessionID string) (wsPath string, projectID string, known bool)

	// Cached pooled reverse proxy for source-dev Vite server (guarded by mu).
	devProxyURL string
	devProxy    *httputil.ReverseProxy

	// Bounded periodic throughput/compression/cache telemetry for tunnel requests.
	perf directTunnelPerfTracker

	// Test hooks (nil/zero in production).
	downloadBaseURL  string
	httpClient       *http.Client
	resolveQuickHost func(ctx context.Context, host string) error
}

var directRemote = newDirectRemoteManager()

func newDirectRemoteManager() *directRemoteManager {
	return &directRemoteManager{
		status:          directRemoteStatusOff,
		method:          directRemoteMethodInstant,
		devices:         map[string]*directRemoteDevice{},
		deviceLastSaved: map[string]time.Time{},
		allowedProjects: map[string]struct{}{},
		scope:           directRemoteScopeAll,
		pendingCodeIDs:  map[string]string{},
	}
}

func validDirectRemoteScope(scope string) bool {
	return scope == directRemoteScopeSelected || scope == directRemoteScopeAll
}

func (m *directRemoteManager) effectiveScopeLocked() string {
	if m.scope == directRemoteScopeSelected {
		return directRemoteScopeSelected
	}
	return directRemoteScopeAll
}

func (m *directRemoteManager) setHandler(h http.Handler) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.baseHandler = h
}

func (m *directRemoteManager) setBackendPort(port int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.backendPort = port
}

func (m *directRemoteManager) setSessionWorkspaceResolver(fn func(sessionID string) (string, string, bool)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessionWorkspaceResolver = fn
}

func validDirectRemoteProjectID(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 128 || id == "." || id == ".." {
		return false
	}
	return !strings.ContainsAny(id, "/\\\r\n\t ")
}

func directRemoteAllowedList(allowed map[string]struct{}) []string {
	out := make([]string, 0, len(allowed))
	for id := range allowed {
		if validDirectRemoteProjectID(id) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func directRemoteCopyAllowed(src map[string]struct{}) map[string]struct{} {
	dst := make(map[string]struct{}, len(src))
	for id := range src {
		dst[id] = struct{}{}
	}
	return dst
}

func directRemoteIsRestriction(prevScope string, prevAllowed map[string]struct{}, nextScope string, nextAllowed map[string]struct{}, autoStopped bool) bool {
	if autoStopped {
		return true
	}
	if prevScope == directRemoteScopeAll && nextScope == directRemoteScopeSelected {
		return true
	}
	if prevScope == directRemoteScopeSelected && nextScope == directRemoteScopeSelected {
		for id := range prevAllowed {
			if _, ok := nextAllowed[id]; !ok {
				return true
			}
		}
	}
	return false
}

func (m *directRemoteManager) allowedProjectsListLocked() []string {
	return directRemoteAllowedList(m.allowedProjects)
}

func (m *directRemoteManager) AllowedProjects() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadConfigLocked()
	return m.allowedProjectsListLocked()
}

// AllowsProject reports whether projectID is enabled on Direct Remote Control.
// Default-deny when scope == "selected"; allows all valid local projects when scope == "all".
func (m *directRemoteManager) AllowsProject(projectID string) bool {
	id := strings.TrimSpace(projectID)
	if !validDirectRemoteProjectID(id) {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadConfigLocked()
	if m.effectiveScopeLocked() == directRemoteScopeAll {
		return true
	}
	_, ok := m.allowedProjects[id]
	return ok
}

// directTunnelProjectIDForWorkspacePath maps a workspace path inside a Crew project
// (Crew/<folder>/..., Chats/Work/projects/<folder>/..., or _users/<user>/Chats/Work/projects/<folder>/...)
// to its project ID. It returns ("", false) when wsPath is not a project path, and
// ("", true) when wsPath is a project/parent path whose project cannot be identified.
func directTunnelProjectIDForWorkspacePath(wsPath string) (projectID string, isProjectScoped bool) {
	clean := strings.Trim(filepath.ToSlash(strings.TrimSpace(wsPath)), "/")
	if clean == "" || clean == "." {
		return "", true
	}
	parts := strings.Split(clean, "/")
	if len(parts) >= 2 && parts[0] == "_users" {
		if len(parts) == 2 {
			return "", true
		}
		parts = parts[2:]
		clean = strings.Join(parts, "/")
	}
	switch {
	case clean == "Crew" || clean == "Chats" || clean == "Chats/Work" || clean == "Chats/Work/projects" || clean == "Workflow" || strings.HasPrefix(clean, "Workflow/") || clean == "chat_history" || strings.HasPrefix(clean, "chat_history/"):
		return "", true
	case strings.HasPrefix(clean, "Crew/"):
		if len(parts) < 2 || parts[1] == "" {
			return "", true
		}
		root := "Crew/" + parts[1]
		if pid := strings.TrimSpace(crewProjectIDOfRoot(root)); pid != "" {
			return pid, true
		}
		return parts[1], true
	case strings.HasPrefix(clean, "Chats/Work/projects/"):
		if len(parts) < 4 || parts[3] == "" {
			return "", true
		}
		root := "Chats/Work/projects/" + parts[3]
		if pid := strings.TrimSpace(crewProjectIDOfRoot(root)); pid != "" {
			return pid, true
		}
		return parts[3], true
	case strings.HasPrefix(clean, "Chats/"):
		return "", true
	default:
		return "", false
	}
}

// AllowsWorkspacePath reports whether a workspace path belongs to an enabled Direct Remote project.
func (m *directRemoteManager) AllowsWorkspacePath(wsPath string) bool {
	m.mu.Lock()
	m.loadConfigLocked()
	all := m.effectiveScopeLocked() == directRemoteScopeAll
	m.mu.Unlock()
	if all {
		return strings.TrimSpace(wsPath) != ""
	}
	pid, isScoped := directTunnelProjectIDForWorkspacePath(wsPath)
	if !isScoped || pid == "" {
		return false
	}
	return m.AllowsProject(pid)
}

// WorkspaceProxyRefusal checks a cleaned /api/wp path for Direct Remote Control requests.
// Returns "" when allowed, or a user-facing refusal reason when blocked.
func (m *directRemoteManager) WorkspaceProxyRefusal(clean string) string {
	m.mu.Lock()
	m.loadConfigLocked()
	all := m.effectiveScopeLocked() == directRemoteScopeAll
	m.mu.Unlock()
	if all {
		return ""
	}
	pid, isScoped := directTunnelProjectIDForWorkspacePath(clean)
	if !isScoped {
		return ""
	}
	if pid == "" {
		return "This workspace area isn't on Remote Control."
	}
	if !m.AllowsProject(pid) {
		return directTunnelProjectNotAllowedMessage
	}
	return ""
}

// SetAllowedProjects updates the Direct Remote Control project allowlist and/or scope.
// Removing the last project in "selected" scope automatically stops the running tunnel.
func (m *directRemoteManager) SetAllowedProjects(req directRemoteProjectsRequest) (directRemoteStatusResponse, int) {
	m.mu.Lock()
	m.loadConfigLocked()

	prevScope := m.effectiveScopeLocked()
	nextScope := prevScope
	if scopeReq := strings.TrimSpace(req.Scope); scopeReq != "" {
		if !validDirectRemoteScope(scopeReq) {
			allowed := m.allowedProjectsListLocked()
			m.mu.Unlock()
			return directRemoteStatusResponse{
				Status:          directRemoteStatusError,
				Method:          m.method,
				Error:           "Invalid Remote Control scope.",
				Devices:         []directRemoteDevice{},
				AllowedProjects: allowed,
				Scope:           prevScope,
			}, http.StatusBadRequest
		}
		nextScope = scopeReq
	}

	next := make(map[string]struct{}, len(m.allowedProjects))
	if req.AllowedProjects != nil {
		for _, raw := range *req.AllowedProjects {
			id := strings.TrimSpace(raw)
			if !validDirectRemoteProjectID(id) {
				allowed := m.allowedProjectsListLocked()
				m.mu.Unlock()
				return directRemoteStatusResponse{
					Status:          directRemoteStatusError,
					Method:          m.method,
					Error:           "Invalid project ID.",
					Devices:         []directRemoteDevice{},
					AllowedProjects: allowed,
					Scope:           prevScope,
				}, http.StatusBadRequest
			}
			next[id] = struct{}{}
		}
	} else {
		for id := range m.allowedProjects {
			next[id] = struct{}{}
		}
	}

	if addID := strings.TrimSpace(req.AddProjectID); addID != "" {
		if !validDirectRemoteProjectID(addID) {
			allowed := m.allowedProjectsListLocked()
			m.mu.Unlock()
			return directRemoteStatusResponse{
				Status:          directRemoteStatusError,
				Method:          m.method,
				Error:           "Invalid project ID.",
				Devices:         []directRemoteDevice{},
				AllowedProjects: allowed,
				Scope:           prevScope,
			}, http.StatusBadRequest
		}
		next[addID] = struct{}{}
	}

	if removeID := strings.TrimSpace(req.RemoveProjectID); removeID != "" {
		delete(next, removeID)
	}

	autoStopped := false
	explicitProjectChange := req.AllowedProjects != nil || strings.TrimSpace(req.RemoveProjectID) != ""
	if nextScope != directRemoteScopeAll && explicitProjectChange && len(next) == 0 && (m.status != directRemoteStatusOff || m.autoStart) {
		autoStopped = true
	}
	nextAutoStart := m.autoStart
	if autoStopped {
		nextAutoStart = false
	}
	isRestriction := directRemoteIsRestriction(prevScope, m.allowedProjects, nextScope, next, autoStopped)

	if err := m.saveConfigCandidateLocked(nextAutoStart, m.method, m.domainURL, m.domainToken, nextScope, next); err != nil {
		log.Printf("[DIRECT_TUNNEL] event=config_save_failed scope=%s restricting=%t err=%v", nextScope, isRestriction, err)
		if isRestriction {
			m.preventStaleAutoStartLocked(nextScope, next)
			snap := m.snapshotLocked()
			snap.Error = "Could not save Remote Control permissions. Remote Control was stopped so stale access won't stay on."
			m.mu.Unlock()
			notifyDirectRemoteStateChanged()
			return snap, http.StatusInternalServerError
		}
		snap := m.snapshotLocked()
		snap.Error = "Could not save Remote Control settings. Try again."
		m.mu.Unlock()
		return snap, http.StatusInternalServerError
	}

	m.scope = nextScope
	m.allowedProjects = next
	if autoStopped {
		m.autoStart = false
		m.stopResourcesLocked()
	}
	count := len(m.allowedProjects)
	scope := m.effectiveScopeLocked()
	snap := m.snapshotLocked()
	m.mu.Unlock()

	log.Printf("[DIRECT_TUNNEL] event=projects_updated scope=%s count=%d auto_stopped=%t", scope, count, autoStopped)
	notifyDirectRemoteStateChanged()
	return snap, http.StatusOK
}

// RemoveProject removes one project from the Direct Remote Control allowlist and
// auto-stops the tunnel if it was the last enabled project.
func (m *directRemoteManager) RemoveProject(projectID string) directRemoteStatusResponse {
	snap, _ := m.SetAllowedProjects(directRemoteProjectsRequest{RemoveProjectID: projectID})
	return snap
}

func directRemoteDisabledByPolicy() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("AGENTWORKS_DISABLE_DIRECT_REMOTE")))
	return v == "1" || v == "true" || v == "yes"
}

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

func directRemoteSecretKey() ([]byte, error) {
	secret := GetAuthSecret()
	if len(secret) == 0 {
		return nil, fmt.Errorf("auth secret unavailable for token encryption")
	}
	sum := sha256.Sum256(append([]byte("direct-remote-token-v1:"), secret...))
	return sum[:], nil
}

func encryptDirectRemoteSecret(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	key, err := directRemoteSecretKey()
	if err != nil {
		return "", err
	}
	return sealbox.Seal(key, plaintext, directRemoteTokenAAD)
}

func decryptDirectRemoteSecret(encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	key, err := directRemoteSecretKey()
	if err != nil {
		return "", err
	}
	if pt, err := sealbox.Open(key, encoded, directRemoteTokenAAD); err == nil {
		return pt, nil
	}
	// Backwards-compatible fallback for tokens persisted before AAD binding was added.
	return sealbox.Open(key, encoded, nil)
}

func directRemoteDeviceExpired(d directRemoteDevice, now time.Time) bool {
	ts := strings.TrimSpace(d.SeenAt)
	if ts == "" {
		ts = strings.TrimSpace(d.SignedIn)
	}
	if ts == "" {
		return false
	}
	parsed, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return false
	}
	return now.Sub(parsed) > sessionLifetime
}

func (m *directRemoteManager) loadConfigLocked() {
	if m.configLoaded {
		return
	}
	m.configLoaded = true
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
	m.autoStart = cfg.Enabled
	if validDirectRemoteMethod(cfg.Method) && m.status == directRemoteStatusOff {
		m.method = cfg.Method
	}
	if cfg.DomainURL != "" && m.domainURL == "" {
		m.domainURL = cfg.DomainURL
	}
	if cfg.DomainTokenEnc != "" && m.domainToken == "" {
		if pt, err := decryptDirectRemoteSecret(cfg.DomainTokenEnc); err == nil {
			m.domainToken = pt
		}
	}
	now := time.Now().UTC()
	for _, d := range cfg.Devices {
		if strings.TrimSpace(d.ID) == "" || sessionRevoked(d.ID) || directRemoteDeviceExpired(d, now) {
			continue
		}
		if _, exists := m.devices[d.ID]; !exists {
			copyDev := d
			m.devices[d.ID] = &copyDev
			if parsed, err := time.Parse(time.RFC3339, d.SeenAt); err == nil {
				m.deviceLastSaved[d.ID] = parsed
			}
		}
	}
	for _, rawID := range cfg.AllowedProjects {
		id := strings.TrimSpace(rawID)
		if validDirectRemoteProjectID(id) {
			m.allowedProjects[id] = struct{}{}
		}
	}
	if validDirectRemoteScope(cfg.Scope) {
		m.scope = cfg.Scope
	} else if len(cfg.AllowedProjects) > 0 {
		// Legacy config persisted an explicit allowlist before Scope existed:
		// preserve restricted selected-project access rather than silently widening to "all".
		m.scope = directRemoteScopeSelected
	}
	if cfg.ServerRelayEnabled != nil {
		m.serverRelayConfigured = true
		m.serverRelayEnabled = *cfg.ServerRelayEnabled
	}
	if strings.TrimSpace(cfg.ServerConnectionID) != "" {
		m.serverConnectionID = strings.TrimSpace(cfg.ServerConnectionID)
	}
}

func (m *directRemoteManager) saveConfigLocked() error {
	return m.saveConfigCandidateLocked(m.autoStart, m.method, m.domainURL, m.domainToken, m.effectiveScopeLocked(), m.allowedProjects)
}

func (m *directRemoteManager) saveConfigCandidateLocked(enabled bool, method, domainURL, domainToken, scope string, allowed map[string]struct{}) error {
	var relayPtr *bool
	if m.serverRelayConfigured {
		v := m.serverRelayEnabled
		relayPtr = &v
	}
	return m.saveConfigFullCandidateLocked(enabled, method, domainURL, domainToken, scope, allowed, relayPtr, m.serverConnectionID)
}

func (m *directRemoteManager) saveConfigFullCandidateLocked(enabled bool, method, domainURL, domainToken, scope string, allowed map[string]struct{}, serverRelayEnabled *bool, serverConnectionID string) error {
	cfgPath, err := directRemoteConfigPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		return err
	}
	enc, err := encryptDirectRemoteSecret(domainToken)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	devices := make([]directRemoteDevice, 0, len(m.devices))
	for _, d := range m.devices {
		if d == nil || strings.TrimSpace(d.ID) == "" || sessionRevoked(d.ID) || directRemoteDeviceExpired(*d, now) {
			continue
		}
		devices = append(devices, *d)
	}
	sort.Slice(devices, func(i, j int) bool {
		if devices[i].SignedIn != devices[j].SignedIn {
			return devices[i].SignedIn < devices[j].SignedIn
		}
		return devices[i].ID < devices[j].ID
	})
	if !validDirectRemoteScope(scope) {
		scope = directRemoteScopeAll
	}
	data, err := json.MarshalIndent(directRemotePersistedConfig{
		Enabled:            enabled,
		Method:             method,
		DomainURL:          domainURL,
		DomainTokenEnc:     enc,
		Devices:            devices,
		AllowedProjects:    directRemoteAllowedList(allowed),
		Scope:              scope,
		ServerRelayEnabled: serverRelayEnabled,
		ServerConnectionID: strings.TrimSpace(serverConnectionID),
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

// preventStaleAutoStartLocked stops live tunnel access and clears any stale persisted
// auto-start configuration when a permission restriction cannot be saved.
func (m *directRemoteManager) preventStaleAutoStartLocked(nextScope string, nextAllowed map[string]struct{}) {
	m.scope = nextScope
	m.allowedProjects = nextAllowed
	m.autoStart = false
	m.stopResourcesLocked()
	// Try persisting disabled state without secret encryption first; if disk writes
	// still fail (e.g. blocked temp path), remove the stale config file so restart
	// cannot auto-start with older wider permissions.
	if err := m.saveConfigCandidateLocked(false, m.method, m.domainURL, "", nextScope, nextAllowed); err != nil {
		removed := false
		if cfgPath, pathErr := directRemoteConfigPath(); pathErr == nil && cfgPath != "" {
			if rmErr := os.Remove(cfgPath); rmErr == nil {
				removed = true
			}
		}
		log.Printf("[DIRECT_TUNNEL] event=restriction_save_failed scope=%s removed_stale_config=%t err=%v", nextScope, removed, err)
	}
}

func (m *directRemoteManager) recordDevice(sessionID, userAgent, method string, pwa ...bool) {
	if sessionID == "" {
		return
	}
	nowTime := time.Now().UTC()
	now := nowTime.Format(time.RFC3339)
	name := friendlyDeviceNameFromUA(userAgent)
	if method == "" {
		method = directRemoteMethodInstant
	}
	isPWA := len(pwa) > 0 && pwa[0]
	m.mu.Lock()
	m.loadConfigLocked()
	m.devices[sessionID] = &directRemoteDevice{
		ID:       sessionID,
		Name:     name,
		Method:   method,
		SignedIn: now,
		SeenAt:   now,
		PWA:      isPWA,
	}
	m.deviceLastSaved[sessionID] = nowTime
	if err := m.saveConfigLocked(); err != nil {
		log.Printf("[DIRECT_TUNNEL] event=device_save_warning err=%v", err)
	}
	m.mu.Unlock()
	log.Printf("[DIRECT_TUNNEL] event=device_signed_in session_id=%s device=%q method=%s pwa=%t", sessionID, name, method, isPWA)
}

func (m *directRemoteManager) revokeDevice(sessionID string) bool {
	if strings.TrimSpace(sessionID) == "" {
		return false
	}
	m.mu.Lock()
	m.loadConfigLocked()
	dev, ok := m.devices[sessionID]
	delete(m.devices, sessionID)
	delete(m.deviceLastSaved, sessionID)
	if ok {
		if err := m.saveConfigLocked(); err != nil {
			log.Printf("[DIRECT_TUNNEL] event=device_save_warning err=%v", err)
		}
	}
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
	m.loadConfigLocked()
	ids := make([]string, 0, len(m.devices))
	for id := range m.devices {
		ids = append(ids, id)
	}
	m.devices = map[string]*directRemoteDevice{}
	m.deviceLastSaved = map[string]time.Time{}
	if len(ids) > 0 {
		if err := m.saveConfigLocked(); err != nil {
			log.Printf("[DIRECT_TUNNEL] event=device_save_warning err=%v", err)
		}
	}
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

	relayEnabled, relayConnID := m.effectiveServerRelayLocked()
	var places []directRemotePlace
	if len(m.cachedPlaces) > 0 {
		places = append([]directRemotePlace(nil), m.cachedPlaces...)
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
		AllowedProjects:    m.allowedProjectsListLocked(),
		Scope:              m.effectiveScopeLocked(),
		ServerRelayEnabled: relayEnabled,
		ServerConnectionID: relayConnID,
		ServerRelaySyncing: m.serverRelaySyncing,
		ServerRelayError:   m.serverRelayErr,
		Places:             places,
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

// Stop terminates any running direct tunnel, closes its loopback listener,
// revokes pending QR codes, and clears the persisted auto-start preference so
// the next Mac app launch stays off until the user turns it back on.
func (m *directRemoteManager) Stop() directRemoteStatusResponse {
	return m.StopWithOptions(false)
}

func (m *directRemoteManager) StopWithOptions(clearProjects bool) directRemoteStatusResponse {
	m.mu.Lock()
	m.loadConfigLocked()
	wasOn := m.status != directRemoteStatusOff
	wasEnabled := m.autoStart
	hadProjects := len(m.allowedProjects) > 0
	m.autoStart = false
	if clearProjects {
		m.allowedProjects = map[string]struct{}{}
	}
	m.stopResourcesLocked()
	if wasEnabled || (clearProjects && hadProjects) {
		if err := m.saveConfigLocked(); err != nil {
			log.Printf("[DIRECT_TUNNEL] event=config_save_warning err=%v", err)
		}
	}
	if wasOn || (clearProjects && hadProjects) {
		log.Printf("[DIRECT_TUNNEL] event=stopped method=%s clear_projects=%t", m.method, clearProjects)
		m.logRemoteControlScopeLocked("local", false, "", m.cachedPlaces, true)
	}
	snap := m.snapshotLocked()
	m.mu.Unlock()
	if wasOn || (clearProjects && hadProjects) {
		notifyDirectRemoteStateChanged()
	}
	return snap
}

// Shutdown terminates the tunnel child process and loopback listener on server
// exit while preserving the persisted enabled preference and signed-in devices
// for the next Mac app launch.
func (m *directRemoteManager) Shutdown() {
	m.mu.Lock()
	wasOn := m.status != directRemoteStatusOff
	preserved := m.autoStart
	method := m.method
	m.stopResourcesLocked()
	m.mu.Unlock()
	if wasOn {
		log.Printf("[DIRECT_TUNNEL] event=shutdown method=%s preserved_enabled=%t", method, preserved)
	}
}

// AutoStartIfEnabled restores Direct Remote Control on local-mode Mac startup
// when the user previously left it turned on.
func (m *directRemoteManager) AutoStartIfEnabled(ctx context.Context) {
	if !IsLocalMode() {
		return
	}
	m.mu.Lock()
	m.loadConfigLocked()
	enabled := m.autoStart
	method := m.method
	status := m.status
	m.mu.Unlock()
	if !enabled || status != directRemoteStatusOff {
		return
	}
	if directRemoteDisabledByPolicy() {
		log.Printf("[DIRECT_TUNNEL] event=auto_start_skipped reason=workspace_policy")
		return
	}
	log.Printf("[DIRECT_TUNNEL] event=auto_start method=%s", method)
	autoInstall := false
	_, _ = m.Start(ctx, directRemoteStartRequest{
		Method:      method,
		AutoInstall: &autoInstall,
	})
}

func notifyDirectRemoteStateChanged() {
	markCrewPanelAccessDirty()
	publishCrewPanelForPerson("default")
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
		allowed := m.allowedProjectsListLocked()
		m.mu.Unlock()
		return directRemoteStatusResponse{Status: directRemoteStatusError, Method: m.method, Error: "Choose Instant link, Tailscale, or Your own domain.", Devices: []directRemoteDevice{}, AllowedProjects: allowed}, http.StatusBadRequest
	}

	prevScope := m.effectiveScopeLocked()
	nextScope := prevScope
	if scopeReq := strings.TrimSpace(req.Scope); scopeReq != "" {
		if !validDirectRemoteScope(scopeReq) {
			allowed := m.allowedProjectsListLocked()
			m.mu.Unlock()
			return directRemoteStatusResponse{Status: directRemoteStatusError, Method: m.method, Error: "Invalid Remote Control scope.", Devices: []directRemoteDevice{}, AllowedProjects: allowed, Scope: prevScope}, http.StatusBadRequest
		}
		nextScope = scopeReq
	}

	nextAllowed := directRemoteCopyAllowed(m.allowedProjects)
	if pid := strings.TrimSpace(req.ProjectID); pid != "" {
		if !validDirectRemoteProjectID(pid) {
			allowed := m.allowedProjectsListLocked()
			m.mu.Unlock()
			return directRemoteStatusResponse{Status: directRemoteStatusError, Method: m.method, Error: "Invalid project ID.", Devices: []directRemoteDevice{}, AllowedProjects: allowed, Scope: prevScope}, http.StatusBadRequest
		}
		nextAllowed[pid] = struct{}{}
	}

	nextDomainURL := m.domainURL
	nextDomainToken := m.domainToken
	if method == directRemoteMethodDomain {
		if rawURL := strings.TrimSpace(req.DomainURL); rawURL != "" {
			parsed, err := url.Parse(rawURL)
			if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
				allowed := m.allowedProjectsListLocked()
				m.mu.Unlock()
				return directRemoteStatusResponse{Status: directRemoteStatusError, Method: method, Error: "Enter a valid public URL such as https://mac.example.com.", Devices: []directRemoteDevice{}, AllowedProjects: allowed, Scope: prevScope}, http.StatusBadRequest
			}
			nextDomainURL = strings.TrimRight(rawURL, "/")
		}
		if tok := strings.TrimSpace(req.DomainToken); tok != "" {
			nextDomainToken = tok
		}
		if nextDomainURL == "" || nextDomainToken == "" {
			allowed := m.allowedProjectsListLocked()
			m.mu.Unlock()
			return directRemoteStatusResponse{Status: directRemoteStatusError, Method: method, Error: "Enter both your public URL and your Cloudflare tunnel token.", Devices: []directRemoteDevice{}, AllowedProjects: allowed, Scope: prevScope}, http.StatusBadRequest
		}
	}

	isRestriction := directRemoteIsRestriction(prevScope, m.allowedProjects, nextScope, nextAllowed, false)

	if strings.TrimSpace(req.ProjectID) != "" || strings.TrimSpace(req.Scope) != "" {
		// If the tunnel is already running with the same method and no domain change,
		// admit this project or update scope in place without tearing down the live link.
		sameDomain := method != directRemoteMethodDomain ||
			(nextDomainURL == m.domainURL && strings.TrimSpace(req.DomainToken) == "")
		if m.status == directRemoteStatusOn && m.method == method && sameDomain {
			if err := m.saveConfigCandidateLocked(m.autoStart, m.method, nextDomainURL, nextDomainToken, nextScope, nextAllowed); err != nil {
				log.Printf("[DIRECT_TUNNEL] event=config_save_failed scope=%s restricting=%t err=%v", nextScope, isRestriction, err)
				if isRestriction {
					m.preventStaleAutoStartLocked(nextScope, nextAllowed)
					snap := m.snapshotLocked()
					snap.Error = "Could not save Remote Control permissions. Remote Control was stopped so stale access won't stay on."
					m.mu.Unlock()
					notifyDirectRemoteStateChanged()
					return snap, http.StatusInternalServerError
				}
				snap := m.snapshotLocked()
				snap.Error = "Could not save Remote Control settings. Try again."
				m.mu.Unlock()
				return snap, http.StatusInternalServerError
			}
			m.scope = nextScope
			m.allowedProjects = nextAllowed
			count := len(m.allowedProjects)
			scope := m.effectiveScopeLocked()
			snap := m.snapshotLocked()
			m.mu.Unlock()
			log.Printf("[DIRECT_TUNNEL] event=project_allowed project=%q scope=%s count=%d", strings.TrimSpace(req.ProjectID), scope, count)
			notifyDirectRemoteStateChanged()
			return snap, http.StatusOK
		}
	}

	// On headless Unix-socket SSH hosts (no local dev frontend server), Direct Remote
	// Control requires the bundled static frontend so phones can load the web UI.
	if strings.TrimSpace(os.Getenv("AGENTWORKS_LISTEN_UNIX")) != "" && strings.TrimSpace(os.Getenv("AGENTWORKS_CLI_BROWSER_URL")) == "" {
		staticDir := staticFrontendDir()
		if _, err := os.Stat(filepath.Join(staticDir, "index.html")); err != nil {
			allowed := m.allowedProjectsListLocked()
			m.mu.Unlock()
			log.Printf("[DIRECT_TUNNEL] event=start_refused method=%s reason=static_frontend_missing static_dir=%s", method, staticDir)
			return directRemoteStatusResponse{
				Status:          directRemoteStatusError,
				Method:          method,
				Error:           "Web UI assets are not installed on this machine yet. Update AgentWorks on the machine to enable Remote Control.",
				Devices:         []directRemoteDevice{},
				AllowedProjects: allowed,
				Scope:           prevScope,
			}, http.StatusConflict
		}
	}

	if err := m.saveConfigCandidateLocked(m.autoStart, method, nextDomainURL, nextDomainToken, nextScope, nextAllowed); err != nil {
		log.Printf("[DIRECT_TUNNEL] event=config_save_failed scope=%s restricting=%t err=%v", nextScope, isRestriction, err)
		if isRestriction {
			m.preventStaleAutoStartLocked(nextScope, nextAllowed)
			snap := m.snapshotLocked()
			snap.Error = "Could not save Remote Control permissions. Remote Control was stopped so stale access won't stay on."
			m.mu.Unlock()
			notifyDirectRemoteStateChanged()
			return snap, http.StatusInternalServerError
		}
		snap := m.snapshotLocked()
		snap.Error = "Could not save Remote Control settings. Try again."
		m.mu.Unlock()
		return snap, http.StatusInternalServerError
	}

	// Cleanly stop any prior tunnel before starting/switching methods.
	m.scope = nextScope
	m.allowedProjects = nextAllowed
	m.domainURL = nextDomainURL
	m.domainToken = nextDomainToken
	m.stopResourcesLocked()
	m.method = method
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
	if m.runGen != gen {
		// Stopped or superseded while starting.
		snap := m.snapshotLocked()
		m.mu.Unlock()
		return snap, http.StatusOK
	}
	if startErr != nil {
		m.stopResourcesLocked()
		m.status = directRemoteStatusError
		m.errMsg = startErr.Error()
		log.Printf("[DIRECT_TUNNEL] event=start_failed method=%s reason=%q", method, startErr.Error())
		snap := m.snapshotLocked()
		m.mu.Unlock()
		return snap, http.StatusOK
	}

	m.status = directRemoteStatusOn
	m.autoStart = true
	m.url = strings.TrimRight(publicURL, "/")
	m.errMsg = ""
	m.started = time.Now()
	if err := m.saveConfigLocked(); err != nil {
		log.Printf("[DIRECT_TUNNEL] event=config_save_warning err=%v", err)
	}
	log.Printf("[DIRECT_TUNNEL] event=started method=%s host=%s loopback_port=%d", method, hostOfURL(m.url), port)
	m.logRemoteControlScopeLocked("local", true, "", m.cachedPlaces, true)
	snap := m.snapshotLocked()
	m.mu.Unlock()
	notifyDirectRemoteStateChanged()
	return snap, http.StatusOK
}

func hostOfURL(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return ""
}

func isDNSNotFound(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

func quickTunnelResolver(serverAddr string) *net.Resolver {
	if serverAddr == "" {
		return net.DefaultResolver
	}
	return &net.Resolver{
		PreferGo: true,
		Dial: func(dialCtx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(dialCtx, network, serverAddr)
		},
	}
}

// defaultResolveQuickTunnelHost queries public DNS resolvers before falling back
// to the OS resolver so the local router never caches an early 60s NXDOMAIN for
// *.trycloudflare.com.
func defaultResolveQuickTunnelHost(ctx context.Context, host string) error {
	var lastErr error
	for _, serverAddr := range []string{"1.1.1.1:53", "8.8.8.8:53", ""} {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		addrs, err := quickTunnelResolver(serverAddr).LookupHost(lookupCtx, host)
		cancel()
		if err == nil && len(addrs) > 0 {
			return nil
		}
		if isDNSNotFound(err) {
			return err
		}
		if err != nil {
			lastErr = err
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return fmt.Errorf("quick tunnel dns returned no addresses")
}

func (m *directRemoteManager) launchCloudflareQuickTunnel(ctx context.Context, gen uint64, bin string, port int) (string, error) {
	startTime := time.Now()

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
	registeredCh := make(chan struct{}, 1)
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
			if strings.Contains(strings.ToLower(line), "registered tunnel connection") {
				select {
				case registeredCh <- struct{}{}:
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

	// Cancel readiness waits immediately if either the caller cancels or Stop() cancels runCtx.
	opCtx, opCancel := context.WithCancel(ctx)
	defer opCancel()
	stopWatch := context.AfterFunc(runCtx, opCancel)
	defer stopWatch()

	onProcessExit := func(phase string, waitErr error) error {
		wasCanceled := ctx.Err() != nil || runCtx.Err() != nil
		cancel()
		if wasCanceled {
			return fmt.Errorf("canceled")
		}
		log.Printf("[REMOTE_TUNNEL] event=not_ready reason=process_exited phase=%s wait_ms=%d", phase, time.Since(startTime).Milliseconds())
		if waitErr != nil {
			return fmt.Errorf("Couldn't open a secure link right now. Check your internet connection, then try again.")
		}
		if phase == "register" {
			return fmt.Errorf("cloudflared stopped before assigning a link")
		}
		return fmt.Errorf("cloudflared stopped before the link became ready")
	}

	// Phase 1: wait until cloudflared assigns the *.trycloudflare.com URL AND
	// reports a registered tunnel connection at Cloudflare's edge.
	regCtx, regCancel := context.WithTimeout(opCtx, quickTunnelRegisterTimeout)
	defer regCancel()

	var assignedURL string
	var registered bool
	for assignedURL == "" || !registered {
		var curURLCh <-chan string
		if assignedURL == "" {
			curURLCh = urlCh
		}
		var curRegCh <-chan struct{}
		if !registered {
			curRegCh = registeredCh
		}
		select {
		case u := <-curURLCh:
			assignedURL = u
		case <-curRegCh:
			registered = true
		case waitErr := <-exitCh:
			return "", onProcessExit("register", waitErr)
		case <-regCtx.Done():
			timedOut := errors.Is(regCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil
			wasCanceled := ctx.Err() != nil || runCtx.Err() != nil
			cancel()
			_ = cmd.Process.Kill()
			if !timedOut && wasCanceled {
				return "", fmt.Errorf("canceled")
			}
			log.Printf("[REMOTE_TUNNEL] event=not_ready reason=register_timeout wait_ms=%d dns_attempts=0", time.Since(startTime).Milliseconds())
			return "", fmt.Errorf("Timed out waiting for Cloudflare tunnel to register. Check your internet connection, then try again.")
		}
	}

	// Phase 2: wait until the assigned *.trycloudflare.com hostname resolves in DNS
	// so phones scanning the QR code do not hit a cached NXDOMAIN.
	host := hostOfURL(assignedURL)
	if host == "" {
		cancel()
		_ = cmd.Process.Kill()
		log.Printf("[REMOTE_TUNNEL] event=not_ready reason=invalid_url wait_ms=%d dns_attempts=0", time.Since(startTime).Milliseconds())
		return "", fmt.Errorf("Cloudflare returned an invalid link. Try again.")
	}
	resolver := m.resolveQuickHost
	if resolver == nil {
		resolver = defaultResolveQuickTunnelHost
	}

	dnsCtx, dnsCancel := context.WithTimeout(opCtx, quickTunnelDNSTimeout)
	defer dnsCancel()

	dnsAttempts := 0
	retryTimer := time.NewTimer(0)
	defer retryTimer.Stop()
	for {
		select {
		case waitErr := <-exitCh:
			return "", onProcessExit("dns", waitErr)
		case <-dnsCtx.Done():
			timedOut := errors.Is(dnsCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil
			wasCanceled := ctx.Err() != nil || runCtx.Err() != nil
			cancel()
			_ = cmd.Process.Kill()
			if !timedOut && wasCanceled {
				return "", fmt.Errorf("canceled")
			}
			log.Printf("[REMOTE_TUNNEL] event=not_ready reason=dns_timeout wait_ms=%d dns_attempts=%d", time.Since(startTime).Milliseconds(), dnsAttempts)
			return "", fmt.Errorf("Cloudflare link didn't finish DNS setup in time. Try again, or use Tailscale or Your own domain.")
		case <-retryTimer.C:
			if dnsCtx.Err() != nil {
				continue
			}
		}

		dnsAttempts++
		if err := resolver(dnsCtx, host); err == nil {
			select {
			case waitErr := <-exitCh:
				return "", onProcessExit("dns", waitErr)
			default:
			}
			log.Printf("[REMOTE_TUNNEL] event=ready wait_ms=%d dns_attempts=%d", time.Since(startTime).Milliseconds(), dnsAttempts)
			return assignedURL, nil
		}
		if dnsCtx.Err() != nil {
			continue
		}
		retryTimer.Reset(quickTunnelDNSPollInterval)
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
	if m.runGen != gen || m.stopping || m.status != directRemoteStatusOn {
		m.mu.Unlock()
		return
	}
	log.Printf("[DIRECT_TUNNEL] event=process_exited_unexpectedly method=%s err=%v", m.method, waitErr)
	m.stopResourcesLocked()
	m.status = directRemoteStatusError
	m.errMsg = "The secure link closed unexpectedly. Turn Remote Control back on to reconnect."
	m.mu.Unlock()
	notifyDirectRemoteStateChanged()
}
