package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Headless remote machine join + outbound multiplexed WSS tunnel + hardened owner-only proxy (#6756).
// Allows private-VPC Linux machines (e.g. AWS boxes without inbound SSH) to join a company server
// via browser-approved PKCE sign-in, hold an outbound port-443 WSS tunnel to their 0600 Unix socket,
// and be reached strictly by their owner from the Mac app or website.

const (
	remoteMachineJoinTTL         = 10 * time.Minute
	remoteMachineJoinPollSeconds = 3
	remoteMachineProxyHeaderFlag = "X-AgentWorks-Mac-Preview-Forward"
)

type remoteMachineRecord struct {
	MachineID string            `json:"machine_id"`
	DeviceID  string            `json:"device_id,omitempty"`
	OwnerID   string            `json:"owner_id"`
	Name      string            `json:"name"`
	Kind      string            `json:"kind"` // "linux"
	Arch      string            `json:"arch,omitempty"`
	Version   string            `json:"version,omitempty"`
	Sandbox   *sshSandboxStatus `json:"sandbox,omitempty"`
	SessionID string            `json:"session_id,omitempty"` // For revokeSession on DELETE
	CreatedAt string            `json:"created_at"`
	LastSeen  string            `json:"last_seen,omitempty"`
	Revoked   bool              `json:"revoked,omitempty"`
	RevokedAt string            `json:"revoked_at,omitempty"`
}

type remoteMachineView struct {
	MachineID string            `json:"machine_id"`
	DeviceID  string            `json:"device_id,omitempty"`
	Name      string            `json:"name"`
	Kind      string            `json:"kind"`
	Transport string            `json:"transport"`
	Arch      string            `json:"arch,omitempty"`
	Version   string            `json:"version,omitempty"`
	Sandbox   *sshSandboxStatus `json:"sandbox,omitempty"`
	Online    bool              `json:"online"`
	LastSeen  string            `json:"last_seen,omitempty"`
}

type pendingRemoteMachineJoin struct {
	JoinCode   string
	UserCode   string
	MachineID  string
	DeviceID   string
	Name       string
	Kind       string
	Arch       string
	Version    string
	Sandbox    *sshSandboxStatus
	Challenge  string
	ExpiresAt  time.Time
	Approved   bool
	OwnerID    string
	Token      string
	SessionID  string
	User       UserInfo
	ServerName string
}

type liveRemoteMachineTunnel struct {
	machineID   string
	ownerID     string
	mux         *wsStreamMux
	transport   *http.Transport
	connectedAt time.Time
}

var (
	remoteMachineJoinMu  sync.Mutex
	remoteMachineJoins   = map[string]*pendingRemoteMachineJoin{} // join_code -> pending
	remoteMachineByCode  = map[string]string{}                    // normalized user_code -> join_code
	remoteMachineLimiter = &loginRateLimiter{failures: map[string]*loginFailures{}, limit: 20, window: 10 * time.Minute, lockout: 10 * time.Minute, now: time.Now}

	remoteMachineStoreMu sync.Mutex

	remoteMachineHubMu sync.Mutex
	remoteMachineHub   = map[string]*liveRemoteMachineTunnel{} // ownerID + "\x00" + machineID -> live tunnel

	remoteMachineWSUpgrader = websocket.Upgrader{
		ReadBufferSize:  32 * 1024,
		WriteBufferSize: 32 * 1024,
		CheckOrigin:     func(*http.Request) bool { return true }, // Authenticated via Bearer JWT (non-browser daemon).
	}
)

func resetRemoteMachineHubForTest() {
	remoteMachineHubMu.Lock()
	for k, t := range remoteMachineHub {
		_ = t.mux.Close()
		delete(remoteMachineHub, k)
	}
	remoteMachineHubMu.Unlock()

	remoteMachineJoinMu.Lock()
	remoteMachineJoins = map[string]*pendingRemoteMachineJoin{}
	remoteMachineByCode = map[string]string{}
	remoteMachineJoinMu.Unlock()
}

func remoteMachineHubKey(ownerID, machineID string) string {
	return ownerID + "\x00" + machineID
}

func remoteMachineRecordsDir(ownerID string) (string, error) {
	root, err := crewroot.StateRoot()
	if err != nil || strings.TrimSpace(root) == "" {
		return "", fmt.Errorf("state root unavailable")
	}
	return filepath.Join(root, "remote-machines", sanitizeUserIDForPath(ownerID)), nil
}

func saveRemoteMachineRecord(rec remoteMachineRecord) error {
	if rec.OwnerID == "" || !validRemoteMachineID(rec.MachineID) {
		return fmt.Errorf("invalid remote machine record")
	}
	dir, err := remoteMachineRecordsDir(rec.OwnerID)
	if err != nil {
		return err
	}
	remoteMachineStoreMu.Lock()
	defer remoteMachineStoreMu.Unlock()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(filepath.Join(dir, rec.MachineID+".json"), raw, 0o600)
}

func touchRemoteMachineLastSeen(ownerID, machineID string) {
	if ownerID == "" || !validRemoteMachineID(machineID) {
		return
	}
	dir, err := remoteMachineRecordsDir(ownerID)
	if err != nil {
		return
	}
	path := filepath.Join(dir, machineID+".json")
	remoteMachineStoreMu.Lock()
	defer remoteMachineStoreMu.Unlock()
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var rec remoteMachineRecord
	if json.Unmarshal(raw, &rec) != nil || rec.Revoked {
		return
	}
	rec.LastSeen = time.Now().UTC().Format(time.RFC3339)
	if updated, err := json.MarshalIndent(rec, "", "  "); err == nil {
		_ = fsutil.WriteFileAtomic(path, updated, 0o600)
	}
}

func revokeRemoteMachineRecord(ownerID, machineID string) (remoteMachineRecord, bool, error) {
	if ownerID == "" || !validRemoteMachineID(machineID) {
		return remoteMachineRecord{}, false, nil
	}
	dir, err := remoteMachineRecordsDir(ownerID)
	if err != nil {
		return remoteMachineRecord{}, false, err
	}
	path := filepath.Join(dir, machineID+".json")
	remoteMachineStoreMu.Lock()
	defer remoteMachineStoreMu.Unlock()
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return remoteMachineRecord{}, false, nil
	}
	if err != nil {
		return remoteMachineRecord{}, false, err
	}
	var rec remoteMachineRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return remoteMachineRecord{}, false, err
	}
	rec.Revoked = true
	rec.RevokedAt = time.Now().UTC().Format(time.RFC3339)
	updated, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return remoteMachineRecord{}, false, err
	}
	if err := fsutil.WriteFileAtomic(path, updated, 0o600); err != nil {
		return remoteMachineRecord{}, false, err
	}
	return rec, true, nil
}

func readRemoteMachineRecord(ownerID, machineID string) (remoteMachineRecord, bool, error) {
	if ownerID == "" || !validRemoteMachineID(machineID) {
		return remoteMachineRecord{}, false, nil
	}
	dir, err := remoteMachineRecordsDir(ownerID)
	if err != nil {
		return remoteMachineRecord{}, false, err
	}
	remoteMachineStoreMu.Lock()
	defer remoteMachineStoreMu.Unlock()
	raw, err := os.ReadFile(filepath.Join(dir, machineID+".json"))
	if os.IsNotExist(err) {
		return remoteMachineRecord{}, false, nil
	}
	if err != nil {
		return remoteMachineRecord{}, false, err
	}
	var rec remoteMachineRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return remoteMachineRecord{}, false, err
	}
	return rec, true, nil
}

func listRemoteMachineRecords(ownerID string) ([]remoteMachineRecord, error) {
	if ownerID == "" {
		return nil, nil
	}
	dir, err := remoteMachineRecordsDir(ownerID)
	if err != nil {
		return nil, err
	}
	remoteMachineStoreMu.Lock()
	defer remoteMachineStoreMu.Unlock()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]remoteMachineRecord, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var rec remoteMachineRecord
		if json.Unmarshal(raw, &rec) == nil && validRemoteMachineID(rec.MachineID) && !rec.Revoked {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func registerLiveRemoteMachineTunnel(ownerID, machineID string, mux *wsStreamMux) *liveRemoteMachineTunnel {
	tr := &http.Transport{
		DialContext:           mux.DialContext,
		ResponseHeaderTimeout: 0,
		IdleConnTimeout:       60 * time.Second,
		MaxIdleConnsPerHost:   16,
	}
	entry := &liveRemoteMachineTunnel{
		machineID:   machineID,
		ownerID:     ownerID,
		mux:         mux,
		transport:   tr,
		connectedAt: time.Now(),
	}
	key := remoteMachineHubKey(ownerID, machineID)
	remoteMachineHubMu.Lock()
	prev := remoteMachineHub[key]
	remoteMachineHub[key] = entry
	remoteMachineHubMu.Unlock()
	if prev != nil {
		_ = prev.mux.Close()
	}
	return entry
}

func unregisterLiveRemoteMachineTunnel(entry *liveRemoteMachineTunnel) {
	if entry == nil {
		return
	}
	key := remoteMachineHubKey(entry.ownerID, entry.machineID)
	remoteMachineHubMu.Lock()
	if remoteMachineHub[key] == entry {
		delete(remoteMachineHub, key)
	}
	remoteMachineHubMu.Unlock()
	entry.transport.CloseIdleConnections()
}

func getLiveRemoteMachineTunnel(ownerID, machineID string) *liveRemoteMachineTunnel {
	key := remoteMachineHubKey(ownerID, machineID)
	remoteMachineHubMu.Lock()
	entry := remoteMachineHub[key]
	remoteMachineHubMu.Unlock()
	if entry == nil || entry.mux.IsClosed() {
		return nil
	}
	return entry
}

func closeLiveRemoteMachineTunnel(ownerID, machineID string) {
	key := remoteMachineHubKey(ownerID, machineID)
	remoteMachineHubMu.Lock()
	entry := remoteMachineHub[key]
	delete(remoteMachineHub, key)
	remoteMachineHubMu.Unlock()
	if entry != nil {
		_ = entry.mux.Close()
		entry.transport.CloseIdleConnections()
	}
}

func randomHexToken(numBytes int) (string, error) {
	raw := make([]byte, numBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func formatRemoteMachineUserCode(rawHex8 string) string {
	u := strings.ToUpper(strings.TrimSpace(rawHex8))
	if len(u) == 8 {
		return u[:4] + "-" + u[4:]
	}
	return u
}

func normalizeRemoteMachineUserCode(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, " ", "")
	return s
}

func sanitizeRemoteMachineName(name string) string {
	name = strings.TrimSpace(name)
	if len(name) > 64 {
		name = name[:64]
	}
	if name == "" {
		return "linux-box"
	}
	return name
}

func pruneExpiredRemoteMachineJoinsLocked(now time.Time) {
	for code, p := range remoteMachineJoins {
		if now.After(p.ExpiresAt) {
			delete(remoteMachineByCode, normalizeRemoteMachineUserCode(p.UserCode))
			delete(remoteMachineJoins, code)
		}
	}
}

// GET /api/remote-machine/install.sh — serves a pinned-version, SHA256SUMS-verifying Linux installer
// that installs the standard agentworks-linux-remote bundle from GitHub Releases and runs
// `agent-server machine join` via browser-approved PKCE sign-in (zero static tokens, #6756).
func (api *StreamingAPI) handleRemoteMachineInstallScript(w http.ResponseWriter, r *http.Request) {
	version := strings.TrimPrefix(strings.TrimSpace(r.URL.Query().Get("version")), "v")
	if version == "" {
		version = strings.TrimPrefix(strings.TrimSpace(os.Getenv("AGENTWORKS_APP_VERSION")), "v")
	}
	if !linuxRemoteAppVersionRE.MatchString(version) {
		version = ""
	}
	tag := ""
	if version != "" {
		tag = "v" + version
		if strings.Contains(version, "-nightly.") {
			tag = "nightly-" + version
		}
	}
	defaultServer := strings.TrimRight(getBaseURL(r), "/")
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, renderRemoteMachineInstallScript(defaultServer, tag))
}

func renderRemoteMachineInstallScript(defaultServer, pinnedTag string) string {
	return fmt.Sprintf(`#!/usr/bin/env sh
# AgentWorks Headless Linux Remote Machine Installer (#6756)
# Downloads the pinned static Linux bundle from GitHub Releases, verifies SHA256SUMS,
# starts the local 0600 Unix-socket daemon, and joins via browser-approved PKCE sign-in.
set -eu

SERVER_URL=%q
PINNED_TAG=%q
MACHINE_NAME=""
INSTALL_DIR="${HOME}/.local/share/agentworks"
BIN_DIR="${INSTALL_DIR}/bin"
STATE_DIR="${INSTALL_DIR}/state"
LOG_DIR="${INSTALL_DIR}/logs"
SOCK_DIR="${INSTALL_DIR}/run"
SOCK_PATH="${SOCK_DIR}/agent.sock"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --server) SERVER_URL="$2"; shift 2 ;;
    --name) MACHINE_NAME="$2"; shift 2 ;;
    --version) PINNED_TAG="$2"; shift 2 ;;
    *) shift ;;
  esac
done

if [ -z "$SERVER_URL" ]; then
  echo "ERROR: --server https://<your-company-server> is required." >&2
  exit 1
fi
if [ -z "$PINNED_TAG" ]; then
  echo "ERROR: release version tag is required (pass --version vX.Y.Z)." >&2
  exit 1
fi
case "$PINNED_TAG" in
  v*|nightly-*) ;;
  *) PINNED_TAG="v${PINNED_TAG}" ;;
esac

if [ -z "$MACHINE_NAME" ]; then
  MACHINE_NAME="$(hostname -s 2>/dev/null || hostname 2>/dev/null || echo linux-box)"
fi

ARCH_RAW="$(uname -m)"
case "$ARCH_RAW" in
  x86_64|amd64) GOARCH="amd64" ;;
  aarch64|arm64) GOARCH="arm64" ;;
  *) echo "ERROR: unsupported Linux architecture: $ARCH_RAW" >&2; exit 1 ;;
esac

TAR_NAME="agentworks-linux-remote-${GOARCH}.tar.gz"
BASE_URL="%s/download/${PINNED_TAG}"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

echo "Downloading AgentWorks ${PINNED_TAG} (${GOARCH}) from GitHub Releases..."
curl -fsSL "${BASE_URL}/${TAR_NAME}" -o "${TMP_DIR}/${TAR_NAME}"
curl -fsSL "${BASE_URL}/SHA256SUMS" -o "${TMP_DIR}/SHA256SUMS"

EXPECTED_SHA="$(awk -v f="${TAR_NAME}" '$2 == f || $2 == ("*" f) { print $1; exit }' "${TMP_DIR}/SHA256SUMS")"
if [ -z "$EXPECTED_SHA" ]; then
  echo "ERROR: ${TAR_NAME} not found in SHA256SUMS for ${PINNED_TAG}." >&2
  exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL_SHA="$(sha256sum "${TMP_DIR}/${TAR_NAME}" | awk '{print $1}')"
else
  ACTUAL_SHA="$(shasum -a 256 "${TMP_DIR}/${TAR_NAME}" | awk '{print $1}')"
fi
if [ "$ACTUAL_SHA" != "$EXPECTED_SHA" ]; then
  echo "ERROR: SHA256 mismatch for ${TAR_NAME}." >&2
  exit 1
fi

mkdir -p "$BIN_DIR" "$STATE_DIR" "$LOG_DIR" "$SOCK_DIR"
chmod 700 "$STATE_DIR" "$SOCK_DIR"
tar -xzf "${TMP_DIR}/${TAR_NAME}" -C "$INSTALL_DIR"
printf '%%s\n' "${PINNED_TAG#v}" > "${INSTALL_DIR}/VERSION"

echo "Joining ${MACHINE_NAME} to ${SERVER_URL} (browser approval required)..."
AGENTWORKS_STATE_ROOT="$STATE_DIR" \
  AGENTWORKS_APP_VERSION="${PINNED_TAG#v}" \
  AGENTWORKS_LISTEN_UNIX="$SOCK_PATH" \
  "${BIN_DIR}/agent-server" machine join --server "$SERVER_URL" --name "$MACHINE_NAME"

if command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
  UNIT_DIR="${HOME}/.config/systemd/user"
  mkdir -p "$UNIT_DIR"
  cat > "${UNIT_DIR}/agentworks-agent.service" <<EOF
[Unit]
Description=AgentWorks Remote Machine Daemon
After=network-online.target

[Service]
Type=simple
Environment=AGENTWORKS_DEPLOYMENT_MODE=local
Environment=MULTI_USER_MODE=false
Environment=AGENTWORKS_STATE_ROOT=${STATE_DIR}
Environment=AGENTWORKS_LISTEN_UNIX=${SOCK_PATH}
Environment=AGENTWORKS_APP_VERSION=${PINNED_TAG#v}
Environment=WORKSPACE_DOCS_PATH=${HOME}/AgentWorks
Environment=DOCS_DIR=${HOME}/AgentWorks
Environment=NATIVE_WORKSPACE=true
ExecStart=${BIN_DIR}/agent-server server --listen-unix ${SOCK_PATH} --port 0
Restart=always
RestartSec=3

[Install]
WantedBy=default.target
EOF
  systemctl --user daemon-reload
  systemctl --user enable --now agentworks-agent.service
  systemctl --user restart agentworks-agent.service
  echo "AgentWorks service is running under systemd --user."
else
  nohup env \
    AGENTWORKS_DEPLOYMENT_MODE=local \
    MULTI_USER_MODE=false \
    AGENTWORKS_STATE_ROOT="$STATE_DIR" \
    AGENTWORKS_LISTEN_UNIX="$SOCK_PATH" \
    AGENTWORKS_APP_VERSION="${PINNED_TAG#v}" \
    WORKSPACE_DOCS_PATH="${HOME}/AgentWorks" \
    DOCS_DIR="${HOME}/AgentWorks" \
    NATIVE_WORKSPACE=true \
    "${BIN_DIR}/agent-server" server --listen-unix "$SOCK_PATH" --port 0 \
    >> "${LOG_DIR}/agent.log" 2>&1 </dev/null &
  echo "AgentWorks daemon started in background (logs: ${LOG_DIR}/agent.log)."
fi
`, defaultServer, pinnedTag, linuxRemoteReleasesURL)
}

// POST /api/remote-machines/join/start — public, rate-limited start of PKCE headless machine join.
func (api *StreamingAPI) handleRemoteMachineJoinStart(w http.ResponseWriter, r *http.Request) {
	if !remoteMachineLimiter.allow(clientIPOf(r)) {
		writeUsersError(w, http.StatusTooManyRequests, "Too many join requests. Try again in a few minutes.")
		return
	}
	var req struct {
		MachineID string            `json:"machine_id"`
		DeviceID  string            `json:"device_id"`
		Name      string            `json:"name"`
		Kind      string            `json:"kind"`
		Arch      string            `json:"arch"`
		Version   string            `json:"version"`
		Sandbox   *sshSandboxStatus `json:"sandbox,omitempty"`
		Challenge string            `json:"challenge"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&req) != nil {
		writeUsersError(w, http.StatusBadRequest, "Invalid join request.")
		return
	}
	if !validRemoteMachineID(req.MachineID) || len(strings.TrimSpace(req.Challenge)) != 43 {
		writeUsersError(w, http.StatusBadRequest, "Valid machine_id and PKCE challenge are required.")
		return
	}
	reqDeviceID := strings.TrimSpace(req.DeviceID)
	if reqDeviceID != "" && !validLinkedMachineSegment(reqDeviceID) {
		writeUsersError(w, http.StatusBadRequest, "Invalid device_id.")
		return
	}
	joinCode, err := randomHexToken(24)
	if err != nil {
		writeUsersError(w, http.StatusInternalServerError, "Could not start machine join.")
		return
	}
	userHex, err := randomHexToken(4)
	if err != nil {
		writeUsersError(w, http.StatusInternalServerError, "Could not start machine join.")
		return
	}
	userCode := formatRemoteMachineUserCode(userHex)
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = "linux"
	}
	p := &pendingRemoteMachineJoin{
		JoinCode:  joinCode,
		UserCode:  userCode,
		MachineID: strings.TrimSpace(req.MachineID),
		DeviceID:  reqDeviceID,
		Name:      sanitizeRemoteMachineName(req.Name),
		Kind:      kind,
		Arch:      strings.TrimSpace(req.Arch),
		Version:   strings.TrimSpace(req.Version),
		Sandbox:   req.Sandbox,
		Challenge: strings.TrimSpace(req.Challenge),
		ExpiresAt: time.Now().Add(remoteMachineJoinTTL),
	}
	remoteMachineJoinMu.Lock()
	pruneExpiredRemoteMachineJoinsLocked(time.Now())
	remoteMachineJoins[joinCode] = p
	remoteMachineByCode[normalizeRemoteMachineUserCode(userCode)] = joinCode
	remoteMachineJoinMu.Unlock()

	verifyURL := strings.TrimRight(getBaseURL(r), "/") + "/remote-machines/approve?code=" + url.QueryEscape(userCode)
	log.Printf("[REMOTE_MACHINE] event=join_started device=%s kind=%s version=%s", p.MachineID, p.Kind, p.Version)
	writeUsersJSON(w, http.StatusOK, map[string]any{
		"join_code":  joinCode,
		"user_code":  userCode,
		"verify_url": verifyURL,
		"expires_in": int(remoteMachineJoinTTL.Seconds()),
		"interval":   remoteMachineJoinPollSeconds,
	})
}

// GET /remote-machines/approve?code=ABCD-1234 — browser confirmation page for headless machine join.
func (api *StreamingAPI) handleRemoteMachineApprovePage(w http.ResponseWriter, r *http.Request) {
	code := formatRemoteMachineUserCode(normalizeRemoteMachineUserCode(r.URL.Query().Get("code")))
	remoteMachineJoinMu.Lock()
	pruneExpiredRemoteMachineJoinsLocked(time.Now())
	var pending *pendingRemoteMachineJoin
	if jc, ok := remoteMachineByCode[normalizeRemoteMachineUserCode(code)]; ok {
		pending = remoteMachineJoins[jc]
	}
	remoteMachineJoinMu.Unlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")

	if pending == nil {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<!doctype html><html><body style="font-family:system-ui;max-width:480px;margin:4rem auto;padding:1rem"><h2>Code expired or not found</h2><p>Run <code>agent-server machine join</code> on your machine to start a new sign-in.</p></body></html>`)
		return
	}
	sandboxLabel := "Unknown"
	if pending.Sandbox != nil && pending.Sandbox.Level != "" {
		sandboxLabel = pending.Sandbox.Level
	}
	page := fmt.Sprintf(`<!doctype html>
<html>
<head><meta charset="utf-8"><title>Approve Remote Machine</title></head>
<body style="font-family:system-ui,-apple-system,sans-serif;max-width:520px;margin:3rem auto;padding:1.5rem;line-height:1.5;color:#111">
  <h2 style="margin-top:0">Approve remote machine</h2>
  <p>Confirm this machine should connect to your AgentWorks account. Only you can access it.</p>
  <div style="border:1px solid #d4d4d8;border-radius:10px;padding:1rem;background:#fafafa;margin:1rem 0">
    <div><strong>Name:</strong> %s</div>
    <div><strong>Machine ID:</strong> <code>%s</code></div>
    <div><strong>Platform:</strong> %s %s</div>
    <div><strong>Sandbox:</strong> %s</div>
    <div><strong>Code:</strong> <code style="font-size:1.1rem;font-weight:700">%s</code></div>
  </div>
  <button id="approveBtn" style="padding:0.65rem 1.2rem;border-radius:8px;border:0;background:#111;color:#fff;font-weight:600;cursor:pointer">Approve machine</button>
  <p id="status" style="margin-top:1rem;font-size:0.9rem"></p>
  <script>
    const code = %q;
    const btn = document.getElementById('approveBtn');
    const statusEl = document.getElementById('status');
    btn.addEventListener('click', async () => {
      const token = window.localStorage.getItem('auth_token') || '';
      if (!token) {
        statusEl.textContent = 'Sign in to AgentWorks in this browser first, then reload this page.';
        return;
      }
      btn.disabled = true;
      statusEl.textContent = 'Approving...';
      try {
        const res = await fetch('/api/remote-machines/join/approve', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', 'Authorization': 'Bearer ' + token },
          body: JSON.stringify({ user_code: code })
        });
        const data = await res.json().catch(() => ({}));
        if (!res.ok) {
          statusEl.textContent = data.error || ('Approval failed (HTTP ' + res.status + ').');
          btn.disabled = false;
          return;
        }
        statusEl.textContent = 'Approved! You can close this tab and return to your terminal.';
      } catch (e) {
        statusEl.textContent = 'Network error. Try again.';
        btn.disabled = false;
      }
    });
  </script>
</body>
</html>`,
		html.EscapeString(pending.Name),
		html.EscapeString(pending.MachineID),
		html.EscapeString(pending.Kind),
		html.EscapeString(pending.Arch),
		html.EscapeString(sandboxLabel),
		html.EscapeString(pending.UserCode),
		pending.UserCode,
	)
	_, _ = io.WriteString(w, page)
}

// POST /api/remote-machines/join/approve — requires the owner's website sign-in (crewChatWebsiteClaims).
func (api *StreamingAPI) handleRemoteMachineJoinApprove(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if !crewChatWebsiteClaims(claims) {
		log.Printf("[REMOTE_MACHINE] event=join_approve_refused reason=not_website_signin")
		writeUsersError(w, http.StatusForbidden, "Approve remote machines using your own website sign-in.")
		return
	}
	var req struct {
		UserCode string `json:"user_code"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req) != nil {
		writeUsersError(w, http.StatusBadRequest, "user_code is required.")
		return
	}
	norm := normalizeRemoteMachineUserCode(req.UserCode)
	if norm == "" {
		writeUsersError(w, http.StatusBadRequest, "user_code is required.")
		return
	}

	remoteMachineJoinMu.Lock()
	pruneExpiredRemoteMachineJoinsLocked(time.Now())
	jc, ok := remoteMachineByCode[norm]
	pending := remoteMachineJoins[jc]
	if !ok || pending == nil {
		remoteMachineJoinMu.Unlock()
		writeUsersError(w, http.StatusNotFound, "Join code expired or not found.")
		return
	}
	if pending.Approved {
		remoteMachineJoinMu.Unlock()
		writeUsersError(w, http.StatusConflict, "Join code was already approved.")
		return
	}
	token, err := GenerateJWTWithProvider(claims.UserID, claims.Username, claims.Email, claims.Provider)
	if err != nil {
		remoteMachineJoinMu.Unlock()
		writeUsersError(w, http.StatusInternalServerError, "Failed to issue machine session.")
		return
	}
	var mintedClaims UserClaims
	_, _ = parseDirectSessionJWT(token, &mintedClaims)
	sid := sessionRevocationID(&mintedClaims, token)
	rec := remoteMachineRecord{
		MachineID: pending.MachineID,
		DeviceID:  pending.DeviceID,
		OwnerID:   claims.UserID,
		Name:      pending.Name,
		Kind:      pending.Kind,
		Arch:      pending.Arch,
		Version:   pending.Version,
		Sandbox:   pending.Sandbox,
		SessionID: sid,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if err := saveRemoteMachineRecord(rec); err != nil {
		remoteMachineJoinMu.Unlock()
		writeUsersError(w, http.StatusInternalServerError, "Failed to save remote machine.")
		return
	}
	// Bind the newly minted machine login grant 1:1 to its device_id immediately (#7453).
	if pending.DeviceID != "" && mintedClaims.ID != "" {
		if _, bindErr := enforceAppAgentDeviceGrant("website:"+mintedClaims.ID, pending.DeviceID, true); bindErr != nil {
			log.Printf("[APP_AGENT_REG] event=bind_on_join_failed login=website:%s device=%s machine=%s err=%v", mintedClaims.ID, pending.DeviceID, pending.MachineID, bindErr)
		} else {
			log.Printf("[APP_AGENT_REG] event=bound_on_join login=website:%s device=%s machine=%s", mintedClaims.ID, pending.DeviceID, pending.MachineID)
		}
	}
	pending.Approved = true
	pending.OwnerID = claims.UserID
	pending.Token = token
	pending.SessionID = sid
	pending.ServerName = strings.TrimSpace(os.Getenv("AGENTWORKS_APP_NAME"))
	pending.User = userInfoWithWorkflowPermissions(UserInfo{
		ID:       claims.UserID,
		Username: claims.Username,
		Email:    claims.Email,
		Provider: claims.Provider,
	})
	delete(remoteMachineByCode, norm)
	deviceID, kind, name := pending.MachineID, pending.Kind, pending.Name
	remoteMachineJoinMu.Unlock()

	log.Printf("[REMOTE_MACHINE] event=join_approved device=%s owner=%s kind=%s", deviceID, logUsernameForUserID(claims.UserID), kind)
	writeUsersJSON(w, http.StatusOK, map[string]any{
		"approved":   true,
		"machine_id": deviceID,
		"name":       name,
	})
}

// POST /api/remote-machines/join/poll — public, rate-limited PKCE verifier check + one-time token delivery.
func (api *StreamingAPI) handleRemoteMachineJoinPoll(w http.ResponseWriter, r *http.Request) {
	if !remoteMachineLimiter.allow(clientIPOf(r)) {
		writeUsersError(w, http.StatusTooManyRequests, "Too many poll attempts.")
		return
	}
	var req struct {
		JoinCode string `json:"join_code"`
		Verifier string `json:"verifier"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req) != nil || strings.TrimSpace(req.JoinCode) == "" || strings.TrimSpace(req.Verifier) == "" {
		writeUsersError(w, http.StatusBadRequest, "join_code and verifier are required.")
		return
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(req.Verifier)))
	gotChallenge := base64.RawURLEncoding.EncodeToString(sum[:])

	remoteMachineJoinMu.Lock()
	pruneExpiredRemoteMachineJoinsLocked(time.Now())
	pending := remoteMachineJoins[strings.TrimSpace(req.JoinCode)]
	if pending == nil {
		remoteMachineJoinMu.Unlock()
		writeUsersError(w, http.StatusGone, "Join session expired.")
		return
	}
	if subtle.ConstantTimeCompare([]byte(gotChallenge), []byte(pending.Challenge)) != 1 {
		remoteMachineJoinMu.Unlock()
		remoteMachineLimiter.fail(clientIPOf(r))
		writeUsersError(w, http.StatusUnauthorized, "Invalid join verifier.")
		return
	}
	if !pending.Approved {
		remoteMachineJoinMu.Unlock()
		writeUsersJSON(w, http.StatusAccepted, map[string]any{"status": "pending"})
		return
	}
	resp := map[string]any{
		"status":      "approved",
		"machine_id":  pending.MachineID,
		"name":        pending.Name,
		"token":       pending.Token,
		"user":        pending.User,
		"server_name": pending.ServerName,
	}
	delete(remoteMachineJoins, pending.JoinCode)
	remoteMachineJoinMu.Unlock()

	writeUsersJSON(w, http.StatusOK, resp)
}

// GET /api/remote-machines — returns the signed-in owner's non-revoked remote machines + live tunnel state.
func (api *StreamingAPI) handleListRemoteMachines(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if !crewChatWebsiteClaims(claims) {
		writeUsersError(w, http.StatusForbidden, "Website sign-in required.")
		return
	}
	records, err := listRemoteMachineRecords(claims.UserID)
	if err != nil {
		writeUsersError(w, http.StatusInternalServerError, "Could not list remote machines.")
		return
	}
	views := make([]remoteMachineView, 0, len(records))
	for _, rec := range records {
		online := getLiveRemoteMachineTunnel(claims.UserID, rec.MachineID) != nil
		views = append(views, remoteMachineView{
			MachineID: rec.MachineID,
			DeviceID:  rec.DeviceID,
			Name:      rec.Name,
			Kind:      rec.Kind,
			Transport: remoteMachineTransportServer,
			Arch:      rec.Arch,
			Version:   rec.Version,
			Sandbox:   rec.Sandbox,
			Online:    online,
			LastSeen:  rec.LastSeen,
		})
	}
	writeUsersJSON(w, http.StatusOK, map[string]any{"machines": views})
}

// DELETE /api/remote-machines/{machine_id} — revokes the machine's session and drops its live tunnel immediately.
func (api *StreamingAPI) handleRevokeRemoteMachine(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if !crewChatWebsiteClaims(claims) {
		writeUsersError(w, http.StatusForbidden, "Website sign-in required.")
		return
	}
	machineID := strings.TrimSpace(mux.Vars(r)["machine_id"])
	rec, ok, err := revokeRemoteMachineRecord(claims.UserID, machineID)
	if err != nil {
		writeUsersError(w, http.StatusInternalServerError, "Could not revoke remote machine.")
		return
	}
	if !ok {
		writeUsersError(w, http.StatusNotFound, "Remote machine not found.")
		return
	}
	if rec.SessionID != "" {
		revokeSession(rec.SessionID)
	}
	closeLiveRemoteMachineTunnel(claims.UserID, machineID)
	bumpUnifiedDirectoryVersion(claims.UserID, "remote_machine_revoked")
	log.Printf("[REMOTE_MACHINE] event=revoked device=%s owner=%s reason=user_revoked", machineID, logUsernameForUserID(claims.UserID))
	writeUsersJSON(w, http.StatusOK, map[string]any{"revoked": true, "machine_id": machineID})
}

// GET /api/remote-machines/tunnel (WSS) — outbound multiplexed stream tunnel from a remote Linux machine.
func (api *StreamingAPI) handleRemoteMachineTunnel(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if !crewChatWebsiteClaims(claims) {
		log.Printf("[REMOTE_MACHINE] event=tunnel_refused reason=not_website_signin")
		writeUsersError(w, http.StatusUnauthorized, "Authentication required.")
		return
	}
	machineID := strings.TrimSpace(r.Header.Get("X-AgentWorks-Machine-ID"))
	if machineID == "" {
		machineID = strings.TrimSpace(r.URL.Query().Get("machine_id"))
	}
	if !validRemoteMachineID(machineID) {
		log.Printf("[REMOTE_MACHINE] event=tunnel_refused owner=%s reason=invalid_machine_id", logUsernameForUserID(claims.UserID))
		writeUsersError(w, http.StatusBadRequest, "Valid machine_id is required.")
		return
	}
	rec, ok, err := readRemoteMachineRecord(claims.UserID, machineID)
	if err != nil {
		writeUsersError(w, http.StatusInternalServerError, "Could not verify remote machine.")
		return
	}
	if !ok {
		log.Printf("[REMOTE_MACHINE] event=tunnel_refused device=%s owner=%s reason=machine_not_registered", machineID, logUsernameForUserID(claims.UserID))
		writeUsersError(w, http.StatusNotFound, "Remote machine is not registered.")
		return
	}
	if rec.Revoked {
		log.Printf("[REMOTE_MACHINE] event=tunnel_refused device=%s owner=%s reason=machine_revoked", machineID, logUsernameForUserID(claims.UserID))
		writeUsersError(w, http.StatusUnauthorized, "Remote machine was revoked.")
		return
	}
	if devID := strings.TrimSpace(r.Header.Get("X-AgentWorks-Device-ID")); devID != "" {
		if !validLinkedMachineSegment(devID) {
			log.Printf("[REMOTE_MACHINE] event=tunnel_refused device=%s owner=%s reason=invalid_device_id", machineID, logUsernameForUserID(claims.UserID))
			writeUsersError(w, http.StatusBadRequest, "Invalid device_id.")
			return
		}
		if claims.ID != "" {
			if bound, grantErr := enforceAppAgentDeviceGrant("website:"+claims.ID, devID, true); grantErr != nil {
				log.Printf("[REMOTE_MACHINE] event=tunnel_refused device=%s login=website:%s bound_device=%s requested_device=%s reason=device_id_mismatch", machineID, claims.ID, bound, devID)
				writeUsersError(w, http.StatusForbidden, grantErr.Error())
				return
			}
		}
		if rec.DeviceID != "" && rec.DeviceID != devID {
			log.Printf("[REMOTE_MACHINE] event=tunnel_refused device=%s bound_device=%s requested_device=%s reason=device_id_mismatch", machineID, rec.DeviceID, devID)
			writeUsersError(w, http.StatusForbidden, "This machine registration is bound to another device.")
			return
		}
		rec.DeviceID = devID
	}
	if name := strings.TrimSpace(r.Header.Get("X-AgentWorks-Machine-Name")); name != "" {
		rec.Name = sanitizeRemoteMachineName(name)
	}
	if arch := strings.TrimSpace(r.Header.Get("X-AgentWorks-Machine-Arch")); arch != "" {
		rec.Arch = arch
	}
	if ver := strings.TrimSpace(r.Header.Get("X-AgentWorks-Machine-Version")); ver != "" {
		rec.Version = ver
	}
	if rawSandbox := strings.TrimSpace(r.Header.Get("X-AgentWorks-Machine-Sandbox")); rawSandbox != "" {
		var sb sshSandboxStatus
		if json.Unmarshal([]byte(rawSandbox), &sb) == nil && sb.Level != "" {
			rec.Sandbox = &sb
		}
	}
	rec.LastSeen = time.Now().UTC().Format(time.RFC3339)
	_ = saveRemoteMachineRecord(rec)

	ws, err := remoteMachineWSUpgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("[REMOTE_MACHINE] event=tunnel_upgrade_failed device=%s owner=%s err=%v", machineID, logUsernameForUserID(claims.UserID), err)
		return
	}
	mux := newWSStreamMux(ws, true)
	entry := registerLiveRemoteMachineTunnel(claims.UserID, machineID, mux)
	started := time.Now()
	log.Printf("[REMOTE_MACHINE] event=tunnel_connected device=%s owner=%s kind=%s version=%s", machineID, logUsernameForUserID(claims.UserID), rec.Kind, rec.Version)
	<-mux.Done()
	unregisterLiveRemoteMachineTunnel(entry)
	touchRemoteMachineLastSeen(claims.UserID, machineID)
	log.Printf("[REMOTE_MACHINE] event=tunnel_disconnected device=%s owner=%s duration_s=%d", machineID, logUsernameForUserID(claims.UserID), int(time.Since(started).Seconds()))
}

func remoteMachineProxyNeedsSandboxCSP(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	if ct == "" {
		return false
	}
	switch ct {
	case "text/html", "application/xhtml+xml", "image/svg+xml", "text/xml", "application/xml":
		return true
	}
	return strings.Contains(ct, "html") || strings.Contains(ct, "svg")
}

// ANY /api/remote-machines/{machine_id}/proxy/{path:.*} — strictly owner-only hardened proxy into a
// connected remote machine's outbound multiplexed WSS tunnel (#6756).
func (api *StreamingAPI) handleRemoteMachineProxy(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	machineID := strings.TrimSpace(mux.Vars(r)["machine_id"])
	if !crewChatWebsiteClaims(claims) {
		log.Printf("[REMOTE_MACHINE] event=proxy_refused device=%s reason=not_website_signin", machineID)
		writeUsersError(w, http.StatusForbidden, "Website sign-in required.")
		return
	}
	if !validRemoteMachineID(machineID) {
		log.Printf("[REMOTE_MACHINE] event=proxy_refused device=%s owner=%s reason=invalid_machine_id", machineID, logUsernameForUserID(claims.UserID))
		writeUsersError(w, http.StatusBadRequest, "Invalid machine_id.")
		return
	}
	rec, ok, err := readRemoteMachineRecord(claims.UserID, machineID)
	if err != nil {
		writeUsersError(w, http.StatusInternalServerError, "Could not verify remote machine.")
		return
	}
	if !ok || rec.OwnerID != claims.UserID {
		log.Printf("[REMOTE_MACHINE] event=proxy_refused device=%s owner=%s reason=not_owner", machineID, logUsernameForUserID(claims.UserID))
		writeUsersError(w, http.StatusForbidden, "You do not have access to this remote machine.")
		return
	}
	if rec.Revoked {
		log.Printf("[REMOTE_MACHINE] event=proxy_refused device=%s owner=%s reason=machine_revoked", machineID, logUsernameForUserID(claims.UserID))
		writeUsersError(w, http.StatusForbidden, "This remote machine has been revoked.")
		return
	}

	subPath := "/" + mux.Vars(r)["path"]
	if !strings.HasPrefix(subPath, "/api/") || strings.ContainsAny(subPath, "\\%") || strings.Contains(subPath, "//") {
		log.Printf("[REMOTE_MACHINE] event=proxy_refused device=%s owner=%s path=%q reason=invalid_path", machineID, logUsernameForUserID(claims.UserID), subPath)
		writeUsersError(w, http.StatusBadRequest, "Invalid remote machine path.")
		return
	}
	for _, part := range strings.Split(subPath, "/") {
		if part == "." || part == ".." {
			log.Printf("[REMOTE_MACHINE] event=proxy_refused device=%s owner=%s path=%q reason=invalid_path", machineID, logUsernameForUserID(claims.UserID), subPath)
			writeUsersError(w, http.StatusBadRequest, "Invalid remote machine path.")
			return
		}
	}
	streamUpgrade := desktopProjectStreamUpgrade(r)
	isNestedDesktop := strings.HasPrefix(subPath, "/api/connections") || strings.HasPrefix(subPath, "/api/desktop-connections")
	if (isNestedDesktop && !sshAllowedDesktopProxyPath(subPath)) || (r.URL.Query().Has("token") && !streamUpgrade) {
		log.Printf("[REMOTE_MACHINE] event=proxy_refused device=%s owner=%s path=%q reason=disallowed_path", machineID, logUsernameForUserID(claims.UserID), subPath)
		writeUsersError(w, http.StatusForbidden, "Disallowed remote machine path.")
		return
	}

	// Previews origin isolation (#6756): never serve remote dev-server HTML from the company server's
	// browser origin. Only the Mac app's isolated 127.0.0.1 loopback forwarder may tunnel preview bytes.
	if strings.HasPrefix(subPath, "/api/ssh-preview/proxy/") {
		if r.Header.Get(remoteMachineProxyHeaderFlag) != "1" || r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
			log.Printf("[REMOTE_MACHINE] event=proxy_refused device=%s owner=%s path=%q reason=preview_requires_mac_loopback", machineID, logUsernameForUserID(claims.UserID), subPath)
			writeUsersError(w, http.StatusForbidden, "Previews from a remote machine require the AgentWorks Mac app.")
			return
		}
	}

	live := getLiveRemoteMachineTunnel(claims.UserID, machineID)
	if live == nil {
		log.Printf("[REMOTE_MACHINE] event=proxy_refused device=%s owner=%s reason=machine_offline", machineID, logUsernameForUserID(claims.UserID))
		writeUsersError(w, http.StatusBadGateway, "Remote machine is offline.")
		return
	}

	target, _ := url.Parse("http://remote-machine.internal")
	proxy := &httputil.ReverseProxy{
		Transport:     live.transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = subPath
			pr.Out.URL.RawPath = ""
			pr.Out.Host = target.Host
			if streamUpgrade {
				q := pr.Out.URL.Query()
				q.Del("token")
				pr.Out.URL.RawQuery = q.Encode()
			}
			for key := range pr.Out.Header {
				lower := strings.ToLower(key)
				if lower == "cookie" || lower == "authorization" || lower == "origin" || lower == "referer" || strings.HasPrefix(lower, "x-") || strings.HasPrefix(lower, "sec-") {
					pr.Out.Header.Del(key)
				}
			}
			if streamUpgrade {
				pr.Out.Header.Set("Sec-WebSocket-Key", r.Header.Get("Sec-WebSocket-Key"))
				pr.Out.Header.Set("Sec-WebSocket-Version", r.Header.Get("Sec-WebSocket-Version"))
			}
			for _, key := range []string{"X-Chat-Input", "X-Chat-Dictated", "X-Session-ID", "X-Client-Submitted-At", "X-Conversation-Continuation", "X-Queued-Chat-Delivery"} {
				if value := r.Header.Get(key); value != "" {
					pr.Out.Header.Set(key, value)
				}
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			// Defense in depth (#6756): never allow a remote machine to set cookies on the company
			// server origin or run active HTML/SVG/artifact/dashboard scripts on the company server origin.
			resp.Header.Del("Set-Cookie")
			resp.Header.Set("X-Content-Type-Options", "nosniff")
			if remoteMachineProxyNeedsSandboxCSP(resp.Header.Get("Content-Type")) {
				resp.Header.Set("Content-Security-Policy", "sandbox; default-src 'none'")
			}
			return nil
		},
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, perr error) {
			log.Printf("[REMOTE_MACHINE] event=proxy_error device=%s owner=%s path=%q err=%v", machineID, logUsernameForUserID(claims.UserID), subPath, perr)
			writeUsersError(rw, http.StatusBadGateway, "Remote machine tunnel disconnected.")
		},
	}
	proxy.ServeHTTP(w, r)
}
