package server

// Desktop connections use renewable server sessions. The local server
// owns the credentials; Electron proves that the caller is its top-level app.
import (
	"bytes"
	"context"
	"crypto/hmac"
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
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Read once before startup can launch children. Never put these credentials in
// the initial process environment: macOS exposes it even after os.Unsetenv.
var desktopStartup = consumeDesktopBootstrap()
var desktopBootstrapSecret, desktopBootstrapHost = desktopStartup.Secret, desktopStartup.Host

type desktopBootstrap struct {
	Secret     string `json:"secret"`
	Host       string `json:"host"`
	AuthSecret string `json:"auth_secret"`
	AppOrigin  string `json:"app_origin"`
	// NotifySecret admits the Mac app's own notification stream (notifications.go).
	NotifySecret string `json:"notify_secret,omitempty"`
	// ManageCLILogin: the packaged Mac app keeps the CLI's default login on its own account (desktop_cli_login.go).
	ManageCLILogin bool `json:"manage_cli_login,omitempty"`
}

func consumeDesktopBootstrap() desktopBootstrap {
	var pipe *os.File
	switch os.Getenv("AGENTWORKS_BOOTSTRAP_FD") {
	case "3":
		pipe = os.NewFile(3, "desktop-bootstrap")
	case "stdin": // Windows: an inherited fd 3 is not a Go file there.
		pipe = os.Stdin
	default:
		return desktopBootstrap{}
	}
	_ = os.Unsetenv("AGENTWORKS_BOOTSTRAP_FD")
	if pipe == nil {
		panic("Desktop bootstrap pipe unavailable")
	}
	defer pipe.Close()
	var value desktopBootstrap
	if json.NewDecoder(io.LimitReader(pipe, 16384)).Decode(&value) != nil || value.Secret == "" || value.Host == "" || ValidateAuthSecretValue(value.AuthSecret) != nil {
		panic("Invalid desktop bootstrap")
	}
	if value.AppOrigin != "" {
		origin, err := url.Parse(value.AppOrigin)
		if err != nil || origin.Scheme != "http" || origin.User != nil || origin.RawQuery != "" || origin.Fragment != "" || origin.Path != "" || (origin.Hostname() != "127.0.0.1" && origin.Hostname() != "localhost" && origin.Hostname() != "::1") {
			panic("Invalid desktop app origin")
		}
	}
	value.AuthSecret = strings.TrimSpace(value.AuthSecret)
	return value
}

type desktopConnection struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Server        string            `json:"server"`
	Kind          string            `json:"kind,omitempty"` // "" / "server" (online) or "ssh" (personal Linux remote machine)
	MachineID     string            `json:"machine_id,omitempty"`
	RelayDeviceID string            `json:"relay_device_id,omitempty"` // Remote machine's desktopMachineID(), used to skip duplicate server relay twins (#7236)
	Transport     string            `json:"transport,omitempty"`       // "ssh" (direct SSH tunnel) or "server" (outbound server relay)
	RelayServerID string            `json:"relay_server_id,omitempty"`
	RemoteTunnel  bool              `json:"remote_tunnel,omitempty"` // On a Linux remote box: keep an outbound WSS tunnel to this server (#6756)
	SSH           *desktopSSHConfig `json:"ssh,omitempty"`
	AccentColor   string            `json:"accent_color,omitempty"`
	// Runtime-only tunnel state returned on GET; never persisted in the sealed file.
	SSHState string `json:"ssh_state,omitempty"`
	SSHError string `json:"ssh_error,omitempty"`
	// CompanyOnline: this machine keeps its own connection to the company server, so its agents answer with this Mac off.
	CompanyOnline bool              `json:"company_online,omitempty"`
	Sandbox       *sshSandboxStatus `json:"sandbox,omitempty"`
	User          UserInfo          `json:"user"`
	Token         string            `json:"token,omitempty"` // Only in the encrypted file, never in a response.
	// DeviceToken connects this Mac to the server as the person's computer (desktop_this_mac.go). Encrypted file only.
	DeviceToken string `json:"device_token,omitempty"`
	refresh     string // Only serialized through sealedDesktopConnection.
}

var desktopConnectionsMu sync.Mutex
var desktopSignIns = struct {
	sync.Mutex
	pending map[string]*desktopSignIn
}{pending: make(map[string]*desktopSignIn)}

type desktopSignIn struct {
	ReconnectID  string
	Owner        string
	Expires      time.Time
	ConnectionID string
	Error        string
	Server       string
	Verifier     string
	Relay        bool
	Used         bool
}

// Query credentials are already verified by AuthMiddleware. Only the streams a server project opens in place, its
// Terminal and its live browser view (#3383), and an account's sign-in window may use them, with the normal app proof.
func desktopProjectStreamUpgrade(r *http.Request) bool {
	parts := strings.Split(mux.Vars(r)["path"], "/")
	if !websocket.IsWebSocketUpgrade(r) || len(parts) < 1 || parts[0] != "api" {
		return false
	}
	terminal := len(parts) == 7 && parts[1] == "agent-profiles" && parts[2] != "" && parts[3] == "projects" &&
		parts[4] != "" && parts[5] == "shell" && parts[6] == "stream"
	browser := len(parts) == 5 && parts[1] == "browser" && parts[2] == "live" && parts[3] != "" && parts[4] == "stream"
	// The sign-in window of your own AI account on that server, added from the Mac app (#3807).
	signIn := len(parts) == 5 && parts[1] == "provider-setup" && parts[2] == "sessions" && parts[3] != "" && parts[4] == "stream"
	return terminal || browser || signIn
}

func desktopConnectionGate(w http.ResponseWriter, r *http.Request) bool {
	u := GetUserFromContext(r.Context())
	// Personal single-user Linux SSH backend over its private 0600 Unix domain socket
	// (0700 dir + SO_PEERCRED UID check). Still requires an interactive session JWT
	// (never PAT/MCP) and refuses cross-origin browser requests; TCP loopback stays gated below.
	if IsLocalMode() && !IsMultiUserMode() && isUnixSocketRequest(r) {
		if u == nil || u.AccessToken != nil || (r.Header.Get("Authorization") == "" && !(desktopProjectStreamUpgrade(r) && r.URL.Query().Get("token") != "")) {
			logOnChange("desktop_gate_unix|"+r.URL.Path, "[CREW_CONNECTION] event=gate_refused path=%s reason=missing_unix_session", r.URL.Path)
			http.Error(w, `{"error":"Open this connection in the AgentWorks app."}`, http.StatusForbidden)
			return false
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			logOnChange("desktop_gate_unix|"+r.URL.Path, "[CREW_CONNECTION] event=gate_refused path=%s reason=unix_origin_disallowed", r.URL.Path)
			http.Error(w, `{"error":"Use the app window."}`, http.StatusForbidden)
			return false
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			logOnChange("desktop_gate_unix|"+r.URL.Path, "[CREW_CONNECTION] event=gate_refused path=%s reason=unix_fetch_site_mismatch", r.URL.Path)
			http.Error(w, `{"error":"Use the app window."}`, http.StatusForbidden)
			return false
		}
		return true
	}
	secret, host := desktopBootstrapSecret, desktopBootstrapHost
	appOrigin := desktopStartup.AppOrigin
	if len(desktopSocketKey) != 0 {
		appOrigin = r.Header.Get("Origin")
		secret = desktopSocketProof(appOrigin)
	}
	// Single-user JWTs alone aren't a desktop proof: localhost login issues them
	// without a password. Never admit PAT/MCP callers to these saved web sessions.
	if secret == "" || host == "" || r.Host != host || u == nil || u.AccessToken != nil || (r.Header.Get("Authorization") == "" && !(desktopProjectStreamUpgrade(r) && r.URL.Query().Get("token") != "")) ||
		!hmac.Equal([]byte(secret), []byte(r.Header.Get("X-AgentWorks-Desktop"))) {
		logOnChange("desktop_gate|"+r.URL.Path, "[CREW_CONNECTION] event=gate_refused path=%s reason=missing_desktop_proof", r.URL.Path)
		http.Error(w, `{"error":"Open this connection in the Mac app."}`, http.StatusForbidden)
		return false
	}
	if appOrigin == "" {
		appOrigin = "http://" + host
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != appOrigin {
		logOnChange("desktop_gate|"+r.URL.Path, "[CREW_CONNECTION] event=gate_refused path=%s reason=origin_mismatch", r.URL.Path)
		http.Error(w, `{"error":"Use the app window."}`, http.StatusForbidden)
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" && r.Header.Get("Origin") != appOrigin {
		logOnChange("desktop_gate|"+r.URL.Path, "[CREW_CONNECTION] event=gate_refused path=%s reason=fetch_site_mismatch", r.URL.Path)
		http.Error(w, `{"error":"Use the app window."}`, http.StatusForbidden)
		return false
	}
	return true
}

func desktopConnectionFile(owner string) (string, error) {
	root, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256([]byte(owner))
	return filepath.Join(root, "desktop-connections", hex.EncodeToString(hash[:])+".sealed"), nil
}

type desktopConnectionsCacheEntry struct {
	path        string
	size        int64
	modTimeNano int64
	records     []desktopConnection
}

var (
	desktopConnectionsCacheMu sync.Mutex
	desktopConnectionsCache   = map[string]desktopConnectionsCacheEntry{}
)

func readDesktopConnections(owner string) ([]desktopConnection, error) {
	path, err := desktopConnectionFile(owner)
	if err != nil {
		return nil, err
	}
	info, statErr := os.Stat(path)
	if os.IsNotExist(statErr) {
		desktopConnectionsCacheMu.Lock()
		delete(desktopConnectionsCache, owner)
		desktopConnectionsCacheMu.Unlock()
		return []desktopConnection{}, nil
	}
	if statErr == nil {
		desktopConnectionsCacheMu.Lock()
		if cached, ok := desktopConnectionsCache[owner]; ok &&
			cached.path == path &&
			cached.size == info.Size() &&
			cached.modTimeNano == info.ModTime().UnixNano() {
			out := slices.Clone(cached.records)
			desktopConnectionsCacheMu.Unlock()
			return out, nil
		}
		desktopConnectionsCacheMu.Unlock()
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		desktopConnectionsCacheMu.Lock()
		delete(desktopConnectionsCache, owner)
		desktopConnectionsCacheMu.Unlock()
		return []desktopConnection{}, nil
	}
	if err != nil {
		return nil, err
	}
	plain, err := decryptSecretValueWithAAD(string(raw), []byte("desktop-connections:"+owner))
	if err != nil {
		return nil, err
	}
	var sealed []sealedDesktopConnection
	if err = json.Unmarshal([]byte(plain), &sealed); err != nil {
		return nil, err
	}
	records := make([]desktopConnection, len(sealed))
	for i, entry := range sealed {
		records[i] = entry.desktopConnection
		records[i].refresh = entry.Refresh
	}
	if afterInfo, err2 := os.Stat(path); err2 == nil {
		desktopConnectionsCacheMu.Lock()
		desktopConnectionsCache[owner] = desktopConnectionsCacheEntry{
			path:        path,
			size:        afterInfo.Size(),
			modTimeNano: afterInfo.ModTime().UnixNano(),
			records:     slices.Clone(records),
		}
		desktopConnectionsCacheMu.Unlock()
	}
	return records, nil
}
func writeDesktopConnections(owner string, records []desktopConnection) error {
	defer forgetCompanySync(owner)
	defer invalidateServerVaultCachesForOwner(owner)
	path, err := desktopConnectionFile(owner)
	if err != nil {
		return err
	}
	stored := make([]sealedDesktopConnection, len(records))
	for i, c := range records {
		stored[i] = sealedDesktopConnection{desktopConnection: c, Refresh: c.refresh}
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	sealed, err := encryptSecretValueWithAAD(string(raw), []byte("desktop-connections:"+owner))
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if err = fsutil.WriteFileAtomic(path, []byte(sealed), 0600); err != nil {
		return err
	}
	desktopConnectionsCacheMu.Lock()
	if info, statErr := os.Stat(path); statErr == nil {
		desktopConnectionsCache[owner] = desktopConnectionsCacheEntry{
			path:        path,
			size:        info.Size(),
			modTimeNano: info.ModTime().UnixNano(),
			records:     slices.Clone(records),
		}
	} else {
		delete(desktopConnectionsCache, owner)
	}
	desktopConnectionsCacheMu.Unlock()
	return nil
}
func desktopConnectionFor(owner, id string) (desktopConnection, error) {
	desktopConnectionsMu.Lock()
	records, err := readDesktopConnections(owner)
	desktopConnectionsMu.Unlock()
	if err != nil {
		return desktopConnection{}, err
	}
	for _, c := range records {
		if c.ID == id {
			// Resolve SSH tunnels outside desktopConnectionsMu so one slow machine
			// never stalls other connection reads (nightly review S4).
			return resumeDesktopSession(owner, resolveSSHConnection(owner, c))
		}
	}
	return desktopConnection{}, fmt.Errorf("connection not found")
}

// teamServerConnections returns saved server connections that can host multi-user Teams,
// skipping single-user personal SSH machines (#6360).
func teamServerConnections(owner string) ([]desktopConnection, error) {
	records, err := readDesktopConnections(owner)
	if err != nil {
		return nil, err
	}
	out := make([]desktopConnection, 0, len(records))
	for _, c := range records {
		if c.Kind == desktopConnectionKindSSH {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// saveRenewedDesktopToken keeps the server's renewed sign-in for this saved connection (X-Renewed-Token); "" is a no-op.
// SSH remote session JWTs stay in memory only and are never written to disk (#6256, #6360).
func saveRenewedDesktopToken(owner string, c desktopConnection, token string) error {
	if token == "" {
		return nil
	}
	if c.Kind == desktopConnectionKindSSH {
		if c.ID != "" {
			sshTunnels.SetToken(c.ID, token)
		}
		return nil
	}
	desktopConnectionsMu.Lock()
	defer desktopConnectionsMu.Unlock()
	records, err := readDesktopConnections(owner)
	if err != nil {
		return err
	}
	for i := range records {
		if records[i].ID == c.ID && records[i].Token == c.Token {
			records[i].Token = token
		}
	}
	return writeDesktopConnections(owner, records)
}

var errSSHConnectionNotReady = errors.New("SSH machine is connecting; retrying")

// desktopServerDo sends one request to a connected server with the connection's saved sign-in and keeps the renewed
// sign-in the server returns, so a Mac in daily use is never signed out after the session's 7 days. A failed save is
// only logged: the current sign-in still works. owner is the local person who saved the connection.
func desktopServerDo(client *http.Client, owner string, c desktopConnection, req *http.Request) (*http.Response, error) {
	if srvConn, machineID, useRelay := resolveRemoteMachineRelay(owner, c); useRelay {
		if u, err := url.Parse(strings.TrimRight(srvConn.Server, "/")); err == nil && req.URL != nil {
			origPath := req.URL.Path
			if !strings.HasPrefix(origPath, "/") {
				origPath = "/" + origPath
			}
			req.URL.Scheme = u.Scheme
			req.URL.Host = u.Host
			req.URL.User = nil
			req.URL.Path = "/api/remote-machines/" + url.PathEscape(machineID) + "/proxy" + origPath
			req.URL.RawPath = ""
			req.Host = u.Host
		}
		return desktopServerDo(client, owner, srvConn, req)
	}
	if c.Kind == desktopConnectionKindSSH && (c.Token == "" || c.Server == "" || strings.HasPrefix(c.Server, "ssh://")) {
		c = resolveSSHConnection(owner, c)
		if c.Token == "" {
			return nil, errSSHConnectionNotReady
		}
		if c.Server != "" && req.URL != nil && (req.URL.Host == "" || req.URL.Scheme == "" || req.URL.Scheme == "ssh") {
			if u, err := url.Parse(c.Server); err == nil {
				req.URL.Scheme = u.Scheme
				req.URL.Host = u.Host
				req.URL.User = nil
				req.Host = u.Host
			}
		}
	}
	if req.URL.Path != "/api/health" {
		fresh, err := resumeDesktopSession(owner, c)
		if err != nil {
			return nil, err
		}
		c = fresh
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized && c.Kind == desktopConnectionKindSSH {
		sshTunnels.ClearToken(c.ID)
	}
	keepRenewedDesktopToken(owner, c, resp.Header)
	return resp, nil
}

// keepRenewedDesktopToken saves a renewed sign-in from a server's reply headers and removes it from them, so a
// proxied reply never hands it on.
func keepRenewedDesktopToken(owner string, c desktopConnection, header http.Header) {
	renewed := header.Get(renewedTokenHeader)
	if renewed == "" {
		return
	}
	header.Del(renewedTokenHeader)
	if owner == "" {
		log.Printf("[CREW_CONNECTION] event=renewed_sign_in_not_kept connection=%s reason=no_owner", c.ID)
		return
	}
	if err := saveRenewedDesktopToken(owner, c, renewed); err != nil {
		log.Printf("[CREW_CONNECTION] event=renewed_sign_in_not_kept connection=%s err=%v", c.ID, err)
	}
}

func desktopJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func (api *StreamingAPI) handleDesktopConnections(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	owner := GetUserFromContext(r.Context()).UserID
	if r.Method == http.MethodPost {
		api.beginDesktopSignIn(w, r, owner)
		return
	}
	var removed desktopConnection
	defer func() { endDesktopSession(removed) }()
	desktopConnectionsMu.Lock()
	defer desktopConnectionsMu.Unlock()
	records, err := readDesktopConnections(owner)
	if err != nil {
		http.Error(w, `{"error":"Cannot read saved connections."}`, 500)
		return
	}
	if r.Method == http.MethodPatch {
		id := mux.Vars(r)["connection"]
		var body struct {
			AccentColor *string `json:"accent_color"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil || body.AccentColor == nil {
			desktopJSONError(w, http.StatusBadRequest, "accent_color is required")
			return
		}
		color, err := validProviderAccentColor(body.AccentColor)
		if err != nil {
			desktopJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		idx := -1
		for i := range records {
			if records[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			desktopJSONError(w, http.StatusNotFound, "Connection not found.")
			return
		}
		records[idx].AccentColor = color
		if err := writeDesktopConnections(owner, records); err != nil {
			log.Printf("[DESKTOP_CONNECTION] event=accent_color_failed connection=%s err=%v", id, err)
			desktopJSONError(w, http.StatusInternalServerError, "Cannot save connection colour.")
			return
		}
		log.Printf("[DESKTOP_CONNECTION] event=accent_color connection=%s kind=%s color=%q", id, firstNonEmptyTrimmed(records[idx].Kind, "server"), color)
		updated := records[idx]
		updated.Token, updated.DeviceToken = "", ""
		desktopJSON(w, updated)
		return
	}
	if r.Method == http.MethodDelete {
		id := mux.Vars(r)["connection"]
		next := make([]desktopConnection, 0, len(records))
		for _, c := range records {
			if c.ID != id {
				next = append(next, c)
			}
		}
		if err := writeDesktopConnections(owner, next); err != nil {
			log.Printf("[CREW_CONNECTION] event=disconnect_failed connection=%s err=%v", id, err)
			http.Error(w, `{"error":"Cannot remove connection."}`, 500)
			return
		}
		for _, old := range records {
			if old.ID == id {
				removed = old
				break
			}
		}
		stopThisMac(id)
		stopSSHPreviewForwarders(id)
		sshTunnels.Stop(id)
		invalidateDesktopProxyCache(owner, id)
		forgetDesktopInventory(owner, id)
		log.Printf("[CREW_CONNECTION] event=disconnected connection=%s", id)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	go syncServerRelayedMachines(context.Background(), owner, false)
	for i := range records {
		records[i].Token, records[i].DeviceToken = "", ""
		if records[i].Kind == desktopConnectionKindSSH {
			records[i].Transport = desktopConnectionTransport(records[i])
			if records[i].SSH != nil {
				sshTunnels.EnsureStarted(owner, records[i])
				records[i].SSHState, records[i].SSHError = sshTunnels.Status(records[i].ID)
				if strings.TrimSpace(records[i].Name) == "" {
					records[i].Name = sanitizeSSHDisplayName(records[i].SSH.Target, records[i].SSH.Target)
				}
				if records[i].SSHState != "online" {
					if st, ok := remoteMachineRelayStatusFor(records[i].ID); ok && st.Online {
						records[i].SSHState = "online"
						records[i].SSHError = ""
						records[i].Transport = remoteMachineTransportServer
					}
				}
			} else {
				if st, ok := remoteMachineRelayStatusFor(records[i].ID); ok && st.Online {
					records[i].SSHState = "online"
				} else {
					records[i].SSHState = "offline"
				}
			}
			st, known := remoteMachineRelayStatusFor(records[i].ID)
			records[i].CompanyOnline = known && st.Online
			logOnChange("ssh_reach|"+owner+"|"+records[i].ID, "[REMOTE_MACHINE] event=reach_shown connection=%s company_online=%t known=%t transport=%s", records[i].ID, records[i].CompanyOnline, known, records[i].Transport)
			records[i].Server = sshTunnelOrigin(records[i].ID)
			continue
		}
		// Every screen names a server the same way, as the Servers page does (owner, 10 Nov: the menu showed two
		// servers as "Agentworkshq" from their web address).
		records[i].Name = friendlyServerName(records[i].Name, records[i].Server)
	}
	desktopJSON(w, map[string]any{
		"connections":   records,
		"device_id":     desktopMachineID(),
		"machine_id":    remoteMachineID(),
		"machine_name":  desktopMachineDisplayName(),
		"machine_kind":  currentMachineKind(),
		"online_places": shownOnlinePlaces(owner, records),
	})
}

func desktopServerURL(value string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(value), "/"))
	if err != nil || u == nil || u.Hostname() == "" || u.User != nil ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost"))) {
		return nil, fmt.Errorf("Paste an HTTPS link from the server you want to connect.")
	}
	// Browser links may include a project, query or fragment. Connections use only the origin.
	return &url.URL{Scheme: u.Scheme, Host: u.Host}, nil
}
func desktopHTTPClient() *http.Client {
	_, stream := desktopProxyTransports()
	return &http.Client{
		Timeout:       20 * time.Second,
		Transport:     stream,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
func (api *StreamingAPI) beginDesktopSignIn(w http.ResponseWriter, r *http.Request, owner string) {
	var input struct {
		Server       string `json:"server"`
		CallbackMode string `json:"callback_mode,omitempty"`
		ReconnectID  string `json:"reconnect_id,omitempty"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&input) != nil {
		http.Error(w, `{"error":"Enter the server address."}`, 400)
		return
	}
	server, err := desktopServerURL(input.Server)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	state, err := generateDesktopConnectCode()
	if err != nil {
		http.Error(w, "Cannot start sign-in", 500)
		return
	}
	verifier, err := generateDesktopConnectCode()
	if err != nil {
		http.Error(w, "Cannot start sign-in", 500)
		return
	}
	hash := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(hash[:])
	if input.CallbackMode == "relay" {
		if !isUnixSocketRequest(r) {
			http.Error(w, `{"error":"Relayed sign-in requires the machine's private socket."}`, http.StatusForbidden)
			return
		}
		pending := &desktopSignIn{Owner: owner, Expires: time.Now().Add(5 * time.Minute), Server: server.String(), Verifier: verifier, Relay: true}
		desktopSignIns.Lock()
		for key, p := range desktopSignIns.pending {
			if time.Now().After(p.Expires) {
				delete(desktopSignIns.pending, key)
			}
		}
		desktopSignIns.pending[state] = pending
		desktopSignIns.Unlock()
		log.Printf("[CREW_CONNECTION] event=sign_in_started server=%s machine_kind=%s via=ssh_relay", server.Host, currentMachineKind())
		desktopJSON(w, map[string]string{"state": state, "challenge": challenge, "server": server.String()})
		return
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		http.Error(w, "Cannot start sign-in", 500)
		return
	}
	callback := "http://" + listener.Addr().String() + "/connected"
	pending := &desktopSignIn{Owner: owner, Expires: time.Now().Add(5 * time.Minute), Server: server.String(), Verifier: verifier, ReconnectID: input.ReconnectID}
	desktopSignIns.Lock()
	for key, p := range desktopSignIns.pending {
		if time.Now().After(p.Expires) {
			delete(desktopSignIns.pending, key)
		}
	}
	desktopSignIns.pending[state] = pending
	desktopSignIns.Unlock()
	var once sync.Once
	callbackServer := &http.Server{ReadHeaderTimeout: 5 * time.Second}
	callbackServer.Handler = http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		out.Header().Set("Referrer-Policy", "no-referrer")
		out.Header().Set("Cache-Control", "no-store")
		if req.Method != "GET" || req.Host != listener.Addr().String() || req.URL.Path != "/connected" || req.URL.Query().Get("state") != state {
			http.Error(out, "Sign-in does not match this app.", 400)
			return
		}
		used := true
		once.Do(func() {
			used = false
			defer func() { go callbackServer.Shutdown(context.Background()) }()
			if _, e := api.completeDesktopSignInExchange(owner, server, verifier, req.URL.Query().Get("code"), pending, "local"); e != nil {
				http.Error(out, "Sign-in could not finish. Return to the app and try again.", 400)
				return
			}
			out.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = io.WriteString(out, "Connected. You can close this tab and return to AgentWorks.")
		})
		if used {
			http.Error(out, "This sign-in has already been used.", 400)
		}
	})
	go func() { _ = callbackServer.Serve(listener) }()
	time.AfterFunc(5*time.Minute, func() { _ = callbackServer.Close() })
	query := url.Values{"state": {state}, "callback": {callback}, "challenge": {challenge}}
	desktopJSON(w, map[string]string{"state": state, "url": server.String() + "/desktop/connect?" + query.Encode()})
}

var errDesktopAccountMismatch = errors.New("sign in with the account already connected to this server")

func (api *StreamingAPI) completeDesktopSignInExchange(owner string, server *url.URL, verifier, code string, pending *desktopSignIn, via string) (string, error) {
	body, _ := json.Marshal(DesktopConnectExchangeRequest{Code: code, Verifier: verifier, StaySignedIn: via == "local" && !pending.Relay})
	response, e := desktopHTTPClient().Post(server.String()+"/api/auth/desktop/exchange", "application/json", bytes.NewReader(body))
	var auth DesktopConnectExchangeResponse
	if e == nil {
		defer response.Body.Close()
		if response.StatusCode != 200 {
			e = fmt.Errorf("exchange refused")
		} else {
			e = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&auth)
		}
	}
	if e == nil && (auth.Token == "" || auth.User.ID == "") {
		e = fmt.Errorf("missing account")
	}
	id := ""
	if e == nil {
		digest := sha256.Sum256([]byte(owner + "\x00" + server.String() + "\x00" + auth.User.ID))
		id = hex.EncodeToString(digest[:16])
		nameRunes := []rune(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, auth.ServerName))
		if len(nameRunes) > 80 {
			nameRunes = nameRunes[:80]
		}
		name := strings.TrimSpace(string(nameRunes))
		if name == "" {
			name = server.Hostname()
		}
		c := desktopConnection{ID: id, Name: name, Server: server.String(), User: auth.User, Token: auth.Token}
		if via == "local" && !pending.Relay {
			c.refresh = auth.DesktopRefresh
		}
		var previous desktopConnection
		desktopConnectionsMu.Lock()
		records, readErr := readDesktopConnections(owner)
		e = readErr
		if e == nil {
			next := make([]desktopConnection, 0, len(records)+1)
			for _, old := range records {
				if old.ID != id {
					next = append(next, old)
				} else {
					previous = old
					c.AccentColor = old.AccentColor
				}
			}
			if pending.ReconnectID != "" && (pending.ReconnectID != id || previous.ID == "") {
				e = errDesktopAccountMismatch
			} else {
				e = writeDesktopConnections(owner, append(next, c))
			}
		}
		desktopConnectionsMu.Unlock()
		if e != nil {
			endDesktopSession(c)
		} else {
			if previous.refresh != c.refresh {
				endDesktopSession(previous)
			}
			invalidateDesktopProxyCache(owner, id)
			forgetDesktopInventory(owner, id)
		}
	}
	desktopSignIns.Lock()
	if e != nil {
		pending.Error = "Sign-in could not finish. Return to the app and try again."
		if errors.Is(e, errDesktopAccountMismatch) {
			pending.Error = "Choose the account shown in the sidebar and try again."
		}
	} else {
		pending.ConnectionID = id
	}
	desktopSignIns.Unlock()
	if e != nil {
		log.Printf("[CREW_CONNECTION] event=sign_in_failed server=%s machine_kind=%s via=%s err=%v", server.Host, currentMachineKind(), via, e)
		return "", e
	}
	log.Printf("[CREW_CONNECTION] event=sign_in_complete connection=%s server=%s user=%s machine_kind=%s via=%s", id, server.Host, auth.User.ID, currentMachineKind(), via)
	go api.syncDesktopCLILogin(context.Background(), "sign_in", id)
	if companyAccountProxyHost() != "" {
		go api.syncCompanyAccounts(context.Background(), owner)
	}
	return id, nil
}

func (api *StreamingAPI) handleDesktopSignInComplete(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	if !isUnixSocketRequest(r) {
		http.Error(w, `{"error":"Relayed sign-in completion requires the machine's private socket."}`, http.StatusForbidden)
		return
	}
	owner := GetUserFromContext(r.Context()).UserID
	state := mux.Vars(r)["state"]
	var input struct {
		Code string `json:"code"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&input) != nil || strings.TrimSpace(input.Code) == "" {
		http.Error(w, `{"error":"Sign-in code is required."}`, http.StatusBadRequest)
		return
	}
	desktopSignIns.Lock()
	p := desktopSignIns.pending[state]
	if p == nil || !p.Relay || p.Owner != owner || time.Now().After(p.Expires) {
		desktopSignIns.Unlock()
		http.Error(w, `{"error":"Sign-in expired. Try connecting again."}`, http.StatusGone)
		return
	}
	if p.Used {
		desktopSignIns.Unlock()
		http.Error(w, `{"error":"This sign-in has already been used."}`, http.StatusBadRequest)
		return
	}
	p.Used = true
	serverRaw, verifier := p.Server, p.Verifier
	desktopSignIns.Unlock()
	serverURL, err := desktopServerURL(serverRaw)
	if err != nil {
		http.Error(w, `{"error":"Invalid server address."}`, http.StatusBadRequest)
		return
	}
	id, err := api.completeDesktopSignInExchange(owner, serverURL, verifier, strings.TrimSpace(input.Code), p, "ssh_relay")
	if err != nil {
		http.Error(w, `{"error":"Sign-in could not finish. Return to the app and try again."}`, http.StatusBadRequest)
		return
	}
	desktopJSON(w, map[string]string{"connection_id": id, "message": "Connected. You can close this tab and return to AgentWorks."})
}
func (api *StreamingAPI) handleDesktopSignInStatus(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	desktopSignIns.Lock()
	defer desktopSignIns.Unlock()
	p := desktopSignIns.pending[mux.Vars(r)["state"]]
	if p == nil || p.Owner != GetUserFromContext(r.Context()).UserID || time.Now().After(p.Expires) {
		http.Error(w, `{"error":"Sign-in expired. Try connecting again."}`, 410)
		return
	}
	desktopJSON(w, map[string]string{"connection_id": p.ConnectionID, "error": p.Error})
}

var (
	desktopProxyDialTimeout           = 5 * time.Second
	desktopProxyResponseHeaderTimeout = 6 * time.Second
	desktopProxyCooldown              = 15 * time.Second
	desktopProxyMaxCooldown           = 60 * time.Second

	desktopProxyTransportMu sync.Mutex
	desktopProxyTransport   *http.Transport
	desktopProxyStreamTrans *http.Transport

	desktopProxyCooldownMu sync.Mutex
	desktopProxyUnreach    = map[string]time.Time{}
	desktopProxyFailures   = map[string]int{}
	desktopProxyProbing    = map[string]bool{}
	// When each server last answered, so a slow reply is not mistaken for a server that went away.
	desktopProxyLastOK = map[string]time.Time{}
)

// desktopProxyAliveWindow: a read that times out waiting for headers while the same server answered another request
// this recently is a slow reply (for example a pair read waiting on a teammate's Mac), not an outage.
const desktopProxyAliveWindow = 30 * time.Second

// desktopProxySlowNotDown reports whether a failed read only timed out waiting for the reply while the server is
// still answering other requests. Such a failure must not pause every request to that server: the cooldown made one
// slow pair read refuse the teammate's sends and every other screen with "Cannot reach this server" (#6551).
func desktopProxySlowNotDown(connID string, err error) bool {
	if err == nil || connID == "" || !strings.Contains(err.Error(), "timeout awaiting response headers") {
		return false
	}
	// If this is an SSH connection whose tunnel already went offline/reconnecting,
	// never suppress cooldown with a stale pre-drop reply timestamp (#7112).
	if sshTunnels.HasEntry(connID) && sshTunnels.ActiveSocket(connID) == "" {
		return false
	}
	desktopProxyCooldownMu.Lock()
	last := desktopProxyLastOK[connID]
	desktopProxyCooldownMu.Unlock()
	return !last.IsZero() && time.Since(last) < desktopProxyAliveWindow
}

// markDesktopProxyFailed records a failed proxied read: a slow reply from a server that is still answering is logged
// and left alone; anything else starts the unreachable cooldown. For SSH connections, also send a rate-limited
// failure nudge so a half-open tunnel is probed and recycled immediately instead of waiting for ServerAlive (#7112).
func markDesktopProxyFailed(connID, path string, err error) {
	if sshTunnels.NotifyProxyFailure(connID, "proxy_failure") {
		log.Printf("[SSH_TUNNEL] event=proxy_failure_nudge connection=%s path=%q", connID, path)
	}
	if desktopProxySlowNotDown(connID, err) {
		logOnChange("proxy_slow|"+connID+"|"+path, "[CREW_CONNECTION] event=proxy_slow connection=%s path=%q reason=slow_reply_server_alive cooldown=false", connID, path)
		return
	}
	markDesktopProxyUnreachable(connID)
}

// closeIdleDesktopProxyConns evicts pooled keep-alive sockets (including Unix
// sockets bound to an exited/recycled SSH tunnel) so subsequent requests dial
// the fresh socket instead of stalling on a dead fd (#7112).
func closeIdleDesktopProxyConns() {
	desktopProxyTransportMu.Lock()
	normal := desktopProxyTransport
	stream := desktopProxyStreamTrans
	desktopProxyTransportMu.Unlock()
	if normal != nil {
		normal.CloseIdleConnections()
	}
	if stream != nil {
		stream.CloseIdleConnections()
	}
}

func desktopProxyTransports() (normal, stream *http.Transport) {
	desktopProxyTransportMu.Lock()
	defer desktopProxyTransportMu.Unlock()
	if desktopProxyTransport != nil && desktopProxyStreamTrans != nil &&
		desktopProxyTransport.ResponseHeaderTimeout == desktopProxyResponseHeaderTimeout {
		return desktopProxyTransport, desktopProxyStreamTrans
	}
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok || base == nil {
		base = &http.Transport{}
	}
	dialer := &net.Dialer{Timeout: desktopProxyDialTimeout, KeepAlive: 30 * time.Second}
	sshDial := sshAwareDialContext(dialer.DialContext)

	t := base.Clone()
	t.DialContext = sshDial
	t.TLSHandshakeTimeout = desktopProxyDialTimeout
	t.ResponseHeaderTimeout = desktopProxyResponseHeaderTimeout
	t.MaxIdleConnsPerHost = 32
	desktopProxyTransport = t

	s := base.Clone()
	s.DialContext = sshDial
	s.TLSHandshakeTimeout = desktopProxyDialTimeout
	s.ResponseHeaderTimeout = 0
	s.MaxIdleConnsPerHost = 32
	desktopProxyStreamTrans = s
	return desktopProxyTransport, desktopProxyStreamTrans
}

// isDesktopProxyStreamingRequest identifies genuine long-lived streams
// (WebSockets, SSE, /stream, /api/events, /api/external/v1/agents/events).
// Ordinary JSON polling endpoints like /api/sessions/{id}/events and
// /api/crew-teams/{project}/events are NOT streams and must keep the read
// header timeout and unreachable cooldown (#7049).
func isDesktopProxyStreamingRequest(r *http.Request, path string, streamUpgrade bool) bool {
	if streamUpgrade {
		return true
	}
	if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") {
		return true
	}
	return path == "/api/events" || path == "/api/external/v1/agents/events" || strings.HasSuffix(path, "/stream")
}

func desktopProxyInCooldown(connID string) bool {
	if desktopProxyCooldown <= 0 || connID == "" {
		return false
	}
	desktopProxyCooldownMu.Lock()
	defer desktopProxyCooldownMu.Unlock()
	until, ok := desktopProxyUnreach[connID]
	if !ok {
		return false
	}
	if time.Now().After(until) {
		delete(desktopProxyUnreach, connID)
		return false
	}
	return true
}

// desktopProxyTryAcquire enforces per-connection unreachable cooldown and
// half-open single-probe gating: after cooldown expires on a previously
// unreachable connection, only one caller probes at a time while concurrent
// callers fail fast instead of stampeding into full timeouts (#4515).
func desktopProxyTryAcquire(connID string) (bool, func()) {
	if desktopProxyCooldown <= 0 || connID == "" {
		return true, nil
	}
	desktopProxyCooldownMu.Lock()
	defer desktopProxyCooldownMu.Unlock()
	if until, ok := desktopProxyUnreach[connID]; ok {
		if time.Now().Before(until) {
			return false, nil
		}
		delete(desktopProxyUnreach, connID)
	}
	if desktopProxyFailures[connID] > 0 {
		if desktopProxyProbing[connID] {
			return false, nil
		}
		desktopProxyProbing[connID] = true
		return true, func() {
			desktopProxyCooldownMu.Lock()
			delete(desktopProxyProbing, connID)
			desktopProxyCooldownMu.Unlock()
		}
	}
	return true, nil
}

func markDesktopProxyUnreachable(connID string) {
	if desktopProxyCooldown <= 0 || connID == "" {
		return
	}
	desktopProxyCooldownMu.Lock()
	failures := desktopProxyFailures[connID] + 1
	desktopProxyFailures[connID] = failures
	shift := failures - 1
	if shift > 2 {
		shift = 2
	}
	backoff := desktopProxyCooldown << shift
	maxBackoff := desktopProxyMaxCooldown
	if maxBackoff < desktopProxyCooldown {
		maxBackoff = desktopProxyCooldown
	}
	if backoff > maxBackoff {
		backoff = maxBackoff
	}
	desktopProxyUnreach[connID] = time.Now().Add(backoff)
	delete(desktopProxyProbing, connID)
	desktopProxyCooldownMu.Unlock()
}

func clearDesktopProxyUnreachable(connID string) {
	desktopProxyCooldownMu.Lock()
	delete(desktopProxyUnreach, connID)
	delete(desktopProxyFailures, connID)
	delete(desktopProxyProbing, connID)
	desktopProxyLastOK[connID] = time.Now()
	desktopProxyCooldownMu.Unlock()
}

// isDesktopProjectInventoryMutation reports whether a proxied non-read request
// creates, removes, or renames a project so the Mac's cached project inventory
// for that connection is dropped immediately (#7242).
func isDesktopProjectInventoryMutation(method, path string) bool {
	if method == http.MethodGet || method == http.MethodHead {
		return false
	}
	if strings.HasPrefix(path, "/api/agent-profiles/") {
		rest := strings.TrimPrefix(path, "/api/agent-profiles/")
		parts := strings.Split(strings.Trim(rest, "/"), "/")
		// POST /api/agent-profiles/{id}/projects or /machine-chats (which may create projects)
		if method == http.MethodPost && len(parts) == 2 && (parts[1] == "projects" || parts[1] == "machine-chats") {
			return true
		}
		// DELETE /api/agent-profiles/{id}/projects/{project_id}
		if method == http.MethodDelete && len(parts) == 3 && parts[1] == "projects" {
			return true
		}
	}
	return strings.HasSuffix(path, "/product.json")
}

// A failed request and its cooldown must explain the same connection problem.
// Never echo a transport error: it can include SSH output, paths or a URL.
func desktopConnectionFailure(w http.ResponseWriter, c desktopConnection, cause error) {
	name := firstNonEmptyTrimmed(c.Name, "this server")
	reason := "unreachable"
	message := "No response from " + name + " right now. Other connections are unaffected."
	switch {
	case errors.Is(cause, errDesktopProxyRedirectRefused):
		reason = "redirect_refused"
		message = "Unexpected redirect from " + name + ". Check the server address."
	case c.SSH != nil && sshLoginWasRefused(c.ID):
		reason = "ssh_auth_refused"
		message = name + " needs a working SSH key. Other connections are unaffected. Choose a key under New → Runs on → Manage SSH machines."
	case desktopProxySlowNotDown(c.ID, cause):
		reason = "slow_reply"
		message = name + " is taking too long to respond. Try again."
	}
	logOnChange("connection_failure|"+c.ID, "[CREW_CONNECTION] event=connection_failure connection=%s reason=%s", c.ID, reason)
	desktopJSONError(w, http.StatusBadGateway, message)
}

func (api *StreamingAPI) handleDesktopConnectionProxy(w http.ResponseWriter, r *http.Request) {
	if isDirectTunnelRequest(r) {
		if !directTunnelConnectionGate(w, r) {
			return
		}
	} else if !desktopConnectionGate(w, r) {
		return
	}
	owner := GetUserFromContext(r.Context()).UserID
	connID := mux.Vars(r)["connection"]
	path := "/" + mux.Vars(r)["path"]
	c, err := desktopConnectionFor(owner, connID)
	if errors.Is(err, errDesktopRenewalUnavailable) {
		desktopJSONError(w, http.StatusServiceUnavailable, "Cannot check the server sign-in right now. Try again.")
		return
	}
	if err != nil {
		logOnChange("proxy_not_found|"+connID+"|"+path, "[CREW_CONNECTION] event=proxy_refused connection=%s path=%q reason=connection_not_found", connID, path)
		http.Error(w, `{"error":"Connection is unavailable. Connect to the server again.","reason":"connection_removed"}`, 404)
		return
	}
	// A saved origin plus API-only clean paths. Never forward local auth, cookies,
	// app credentials, identity assertions or URL credentials to a remote host.
	if !strings.HasPrefix(path, "/api/") || strings.ContainsAny(path, "\\%") || strings.Contains(path, "//") {
		log.Printf("[CREW_CONNECTION] event=proxy_refused connection=%s path=%q reason=invalid_path", c.ID, path)
		http.Error(w, "Invalid server path", 400)
		return
	}
	for _, part := range strings.Split(path, "/") {
		if part == "." || part == ".." {
			log.Printf("[CREW_CONNECTION] event=proxy_refused connection=%s path=%q reason=invalid_path", c.ID, path)
			http.Error(w, "Invalid server path", 400)
			return
		}
	}
	// Never hop SSH -> SSH from an incoming Unix-socket request.
	if isUnixSocketRequest(r) && c.Kind == desktopConnectionKindSSH {
		log.Printf("[CREW_CONNECTION] event=proxy_refused connection=%s path=%q reason=nested_ssh_disallowed", c.ID, path)
		http.Error(w, "Invalid server path", 400)
		return
	}
	streamUpgrade := desktopProjectStreamUpgrade(r)
	isNestedDesktopPath := strings.HasPrefix(path, "/api/connections") || strings.HasPrefix(path, "/api/desktop-connections")
	if (isNestedDesktopPath && !(c.Kind == desktopConnectionKindSSH && sshAllowedDesktopProxyPath(path))) || (r.URL.Query().Has("token") && !streamUpgrade) {
		log.Printf("[CREW_CONNECTION] event=proxy_refused connection=%s path=%q reason=disallowed_path", c.ID, path)
		http.Error(w, "Invalid server path", 400)
		return
	}
	isStream := isDesktopProxyStreamingRequest(r, path, streamUpgrade)
	normalTransport, streamTransport := desktopProxyTransports()
	if cacheable, isAvatar := isDesktopProxyCacheableGET(r, path, isStream); cacheable {
		serveDesktopProxyCachedGET(w, r, owner, c, path, isAvatar, normalTransport)
		return
	}
	isRead := r.Method == http.MethodGet || r.Method == http.MethodHead
	isUIControl := isDesktopProxyUIControlPath(path)
	projectInventoryMutation := isDesktopProjectInventoryMutation(r.Method, path)
	if !isRead && !isUIControl {
		invalidateDesktopProxyCache(owner, c.ID)
		defer invalidateDesktopProxyCache(owner, c.ID)
		if projectInventoryMutation {
			forgetDesktopInventory(owner, c.ID)
			defer forgetDesktopInventory(owner, c.ID)
		}
	}
	// The cooldown only spares background reads and UI-control lease heartbeats. A user write is something a person just
	// did: one slow poll must not refuse it unsent, so it tries the server (bounded by the dial timeout), and an answer
	// ends the cooldown for everyone.
	if !isStream && !isRead && !isUIControl && desktopProxyInCooldown(c.ID) {
		log.Printf("[CREW_CONNECTION] event=proxy_cooldown_bypassed connection=%s method=%s path=%q reason=change_tries_server", c.ID, r.Method, path)
	}
	if !isStream && (isRead || isUIControl) {
		allowed, releaseProbe := desktopProxyTryAcquire(c.ID)
		if !allowed {
			logOnChange("proxy_cooldown|"+c.ID, "[CREW_CONNECTION] event=proxy_cooldown connection=%s reason=unreachable_cooldown", c.ID)
			desktopConnectionFailure(w, c, nil)
			return
		}
		if releaseProbe != nil {
			defer releaseProbe()
		}
	}
	transport := normalTransport
	// A change (saving MCP servers, creating a project) may take longer than the read check's header timeout; cutting
	// it off midway left half-done work and a false "Cannot reach this server" (owner, 8 Dec). Reads and background
	// UI-control lease heartbeats (#7640) keep the bounded header timeout so a Wi-Fi stall never hangs them for minutes.
	if isStream || (!isRead && !isUIControl) {
		transport = streamTransport
	}
	if isUIControl {
		uiCtx, uiCancel := context.WithTimeout(r.Context(), desktopProxyUIControlTimeout)
		defer uiCancel()
		r = r.WithContext(uiCtx)
	}
	relaySrv, relayMachineID, useRelay := resolveRemoteMachineRelay(owner, c)
	target, _ := url.Parse(c.Server)
	upstreamPath := path
	upstreamToken := c.Token
	if useRelay {
		target, _ = url.Parse(strings.TrimRight(relaySrv.Server, "/"))
		upstreamPath = "/api/remote-machines/" + url.PathEscape(relayMachineID) + "/proxy" + path
		upstreamToken = relaySrv.Token
	}
	proxyStarted := time.Now()
	sshProxyOp := ""
	if c.Kind == desktopConnectionKindSSH && !isSSHProxyLongLivedStream(r, path, streamUpgrade) {
		sshProxyOp = classifySSHProxyOp(r.Method, path)
	}
	sshProxyRecorded := false
	var proxySteps *desktopProxySteps
	proxy := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			if !isStream {
				var traceCtx context.Context
				traceCtx, proxySteps = traceDesktopProxy(pr.Out.Context())
				pr.Out = pr.Out.WithContext(traceCtx)
			}
			pr.SetURL(target)
			pr.Out.URL.Path = upstreamPath
			pr.Out.URL.RawPath = ""
			pr.Out.Host = target.Host
			if streamUpgrade {
				// The renderer's token is for the local backend, never the server.
				query := pr.Out.URL.Query()
				query.Del("token")
				pr.Out.URL.RawQuery = query.Encode()
			}
			for key := range pr.Out.Header {
				lower := strings.ToLower(key)
				if lower == "cookie" || lower == "origin" || lower == "referer" || strings.HasPrefix(lower, "x-") || strings.HasPrefix(lower, "sec-") {
					pr.Out.Header.Del(key)
				}
			}
			if streamUpgrade {
				// Strip local/security headers above, then restore only the two
				// mandatory WebSocket handshake fields. No subprotocol credentials.
				pr.Out.Header.Set("Sec-WebSocket-Key", r.Header.Get("Sec-WebSocket-Key"))
				pr.Out.Header.Set("Sec-WebSocket-Version", r.Header.Get("Sec-WebSocket-Version"))
			}
			if c.Kind == desktopConnectionKindSSH && !useRelay {
				sshOAuthForwardedOrigin(pr.Out.Header, r)
			}
			pr.Out.Header.Set("Authorization", "Bearer "+upstreamToken)
			setCrewMacPair(pr.Out.Header, owner, c, path)
			// Session id is a request selector, validated against the remote user.
			for _, key := range []string{"X-Chat-Input", "X-Chat-Dictated", "X-Session-ID", "X-Client-Submitted-At", "X-Conversation-Continuation", "X-Queued-Chat-Delivery"} {
				if value := r.Header.Get(key); value != "" {
					pr.Out.Header.Set(key, value)
				}
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			proxySteps.logIfSlow(c.ID, path, resp.StatusCode, nil)
			clearDesktopProxyUnreachable(c.ID)
			if projectInventoryMutation {
				forgetDesktopInventory(owner, c.ID)
				log.Printf("[CREW_PROJECT] event=proxy_mutation connection=%s kind=%s method=%s path=%q status=%d ms=%d", c.ID, logContextValue(c.Kind), r.Method, path, resp.StatusCode, time.Since(proxyStarted).Milliseconds())
			}
			if sshProxyOp != "" && !sshProxyRecorded {
				sshProxyRecorded = true
				sshProxyLatency.record(c.ID, sshProxyOp, resp.StatusCode, time.Since(proxyStarted), isSSHProxyTimeout(nil, resp.StatusCode))
			}
			if useRelay {
				keepRenewedDesktopToken(owner, relaySrv, resp.Header)
			} else {
				keepRenewedDesktopToken(owner, c, resp.Header)
			}
			if c.Kind == desktopConnectionKindSSH {
				keepSSHOAuthBindCookie(resp, owner, c.ID)
			} else {
				resp.Header.Del("Set-Cookie")
			}
			resp.Header.Del("X-AgentWorks-Login")
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				if resp.StatusCode == http.StatusUnauthorized && c.Kind == desktopConnectionKindSSH {
					sshTunnels.ClearToken(c.ID)
				}
				invalidateDesktopProxyCacheOnAuthStatus(owner, c.ID, path, resp.StatusCode)
			}
			// Redirect responses are not followed with a saved credential; 304 Not Modified is an ETag cache hit, not a redirect (#5998).
			if resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.StatusCode != http.StatusNotModified {
				log.Printf("[CREW_CONNECTION] event=proxy_refused connection=%s path=%q status=%d reason=redirect_refused", c.ID, path, resp.StatusCode)
				return errDesktopProxyRedirectRefused
			}
			return nil
		},
		ErrorHandler: func(out http.ResponseWriter, req *http.Request, proxyErr error) {
			proxySteps.logIfSlow(c.ID, path, 0, proxyErr)
			if projectInventoryMutation {
				log.Printf("[CREW_PROJECT] event=proxy_mutation_failed connection=%s kind=%s method=%s path=%q ms=%d err=%v", c.ID, logContextValue(c.Kind), r.Method, path, time.Since(proxyStarted).Milliseconds(), proxyErr)
			}
			if sshProxyOp != "" && !sshProxyRecorded && req.Context().Err() == nil && !errors.Is(proxyErr, context.Canceled) {
				sshProxyRecorded = true
				sshProxyLatency.record(c.ID, sshProxyOp, http.StatusBadGateway, time.Since(proxyStarted), isSSHProxyTimeout(proxyErr, 0))
			}
			if isUIControl && (errors.Is(proxyErr, context.DeadlineExceeded) || errors.Is(req.Context().Err(), context.DeadlineExceeded)) {
				log.Printf("[CREW_CONNECTION] event=proxy_ui_control_timeout connection=%s path=%q ms=%d reason=timeout", c.ID, path, time.Since(proxyStarted).Milliseconds())
				http.Error(out, `{"error":"UI control request timed out."}`, http.StatusGatewayTimeout)
				return
			}
			if !isStream && proxyErr != nil && req.Context().Err() == nil && !errors.Is(proxyErr, context.Canceled) && !errors.Is(proxyErr, errDesktopProxyRedirectRefused) {
				markDesktopProxyFailed(c.ID, path, proxyErr)
				logOnChange("proxy_err|"+c.ID, "[CREW_CONNECTION] event=proxy_failed connection=%s path=%q ms=%d err=%v", c.ID, path, time.Since(proxyStarted).Milliseconds(), proxyErr)
			}
			desktopConnectionFailure(out, c, proxyErr)
		},
	}
	outWriter := w
	if isStream && path == "/api/live" {
		outWriter = &desktopLiveInvalidatingWriter{ResponseWriter: w, owner: owner, connID: c.ID}
	}
	proxy.ServeHTTP(outWriter, r)
}

var desktopProxyUIControlTimeout = 10 * time.Second

func isDesktopProxyUIControlPath(path string) bool {
	return strings.HasPrefix(path, "/api/sessions/") && strings.HasSuffix(path, "/ui-control")
}

// desktopProject mirrors apicontract.DesktopProject while keeping TeamLive typed
// as *crewTeamLiveView until Phase 2 migrates TeamLiveView into pkg/apicontract.
type desktopProject = apicontract.DesktopProject

type desktopInventoryResponse = apicontract.DesktopInventoryResponse

// desktopMemberCrew resolves only this person's active member copy on the named
// connection. The Team lookup remains the single source of the local Crew ID.
func desktopMemberCrew(owner, connection, project string) string {
	local := crewTeamMemberCopy(project)
	if local == "" || ownerOfCrewProjectID(local) != owner {
		return ""
	}
	b, err := crewroot.ReadSync(local)
	if err != nil || b == nil || b.Editing != "local" || (connection != "local" && b.ConnectionID != connection) {
		return ""
	}
	if _, err := desktopConnectionFor(owner, b.ConnectionID); err != nil {
		return ""
	}
	return local
}

// teamOnlineProjects are the online projects among a Team's people rows.
func teamOnlineProjects(live *apicontract.TeamLiveView) []string {
	if live == nil {
		return nil
	}
	var out []string
	for _, person := range live.People {
		if project, ok := crewTeamMemberProjectID(person.UserID); ok {
			out = append(out, project)
		}
	}
	return out
}

// markLinkedMachineProjects marks an SSH machine's projects that one of this person's own projects links, so their
// chats already show in that project's list (#6751). Read per response, never cached: a link or unlink shows at once.
func markLinkedMachineProjects(ctx context.Context, user, connection string, projects []desktopProject) {
	records, err := defaultProjectOwners().All()
	if err != nil {
		return
	}
	relayDeviceID := ""
	if c, cErr := desktopConnectionFor(user, connection); cErr == nil && c.Kind == desktopConnectionKindSSH {
		relayDeviceID = strings.TrimSpace(c.RelayDeviceID)
	}
	for _, rec := range records {
		if rec.Product != crewProfileID || rec.OwnerID != user || validateProjectStorageRecord(rec) != nil {
			continue
		}
		links, err := readSavedLinkedMachineProjects(ctx, projectStorageRoot(rec))
		if err != nil {
			continue
		}
		for _, link := range links {
			matchesSSH := link.Side == linkedMachineSideSSH && link.ConnectionID == connection
			matchesDevice := link.Side == linkedMachineSideDevice && relayDeviceID != "" && link.DeviceID == relayDeviceID
			if !matchesSSH && !matchesDevice {
				continue
			}
			for i := range projects {
				if projects[i].ID == link.ProjectID && projects[i].ListedIn == "" {
					projects[i].ListedIn = rec.ProjectID
				}
			}
		}
	}
}

// logDesktopProjectsListedIn says which rows the left menu leaves out, when that changes.
func logDesktopProjectsListedIn(connection string, projects []desktopProject) {
	var marked []string
	for _, p := range projects {
		if p.ListedIn != "" {
			marked = append(marked, p.ID+":"+p.ListedIn)
		}
	}
	logOnChange("desktop_listed_in|"+connection, "[CREW_CONNECTION] event=inventory_listed_in connection=%s count=%d rows=%s", connection, len(marked), strings.Join(marked, ","))
}

func (api *StreamingAPI) handleDesktopMemberCrew(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	local := desktopMemberCrew(GetUserFromContext(r.Context()).UserID, mux.Vars(r)["connection"], mux.Vars(r)["project"])
	desktopJSON(w, map[string]string{"project_id": local})
}

var (
	desktopInventoryFreshTTL = 30 * time.Second
	desktopInventoryStaleTTL = 5 * time.Minute
	desktopInventoryTimeout  = 5 * time.Second
	sshInventoryTunnelWait   = 10 * time.Second

	desktopInventoryCacheMu    sync.Mutex
	desktopInventoryCache      = map[string]desktopInventoryCacheEntry{}
	desktopInventoryRefreshing = map[string]bool{}
)

type desktopInventoryCacheEntry struct {
	rejectedSession [sha256.Size]byte // only for sign_in; never block a replacement login
	projects        []desktopProject
	status          apicontract.DesktopInventoryStatus
	freshUntil      time.Time
	staleUntil      time.Time
}

func cloneDesktopProjects(projects []desktopProject) []desktopProject {
	if projects == nil {
		return []desktopProject{}
	}
	out := make([]desktopProject, len(projects))
	copy(out, projects)
	return out
}

func desktopInventoryHTTPClient() *http.Client {
	normal, _ := desktopProxyTransports()
	return &http.Client{
		Timeout:       desktopInventoryTimeout,
		Transport:     normal,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (api *StreamingAPI) handleDesktopConnectionInventory(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	if r.URL.Query().Get("refresh") == "true" {
		api.readDesktopConnectionInventory(w, r)
		return
	}
	writeSharedRead(w, r, "inventory\x00"+GetUserFromContext(r.Context()).UserID+"\x00"+mux.Vars(r)["connection"], api.readDesktopConnectionInventory)
}

func (api *StreamingAPI) readDesktopConnectionInventory(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["connection"]
	user := GetUserFromContext(r.Context()).UserID
	var selfConnection desktopConnection
	base, token := "http://"+desktopBootstrapHost, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if id != "local" {
		c, err := desktopConnectionFor(user, id)
		if errors.Is(err, errDesktopRenewalUnavailable) {
			desktopJSON(w, desktopInventoryResponse{Projects: []desktopProject{}, Status: apicontract.DesktopInventoryUnavailable})
			return
		}
		if err != nil {
			http.Error(w, `{"error":"Connection is unavailable."}`, 404)
			return
		}
		// An SSH machine's tunnel starts with the app: wait for it briefly only during initial connect,
		// not when the tunnel is already offline/errored or in unreachable cooldown (#6839).
		if c.Kind == desktopConnectionKindSSH && sshTunnels.ActiveSocket(id) == "" {
			tunnelState, tunnelErr := sshTunnels.Status(id)
			inCooldown := desktopProxyInCooldown(id)
			if tunnelState == "connecting" && tunnelErr == "" && !inCooldown {
				waitCtx, cancel := context.WithTimeout(r.Context(), sshInventoryTunnelWait)
				_, waitErr := sshTunnels.WaitReady(waitCtx, id)
				cancel()
				logOnChange("ssh_inventory_wait|"+id, "[CREW_CONNECTION] event=inventory_waited_for_tunnel connection=%s ready=%t", id, waitErr == nil)
				if waitErr == nil {
					if fresh, err := desktopConnectionFor(user, id); err == nil {
						c = fresh
					}
				}
			} else {
				logOnChange("ssh_inventory_wait_skip|"+id, "[CREW_CONNECTION] event=inventory_tunnel_wait_skipped connection=%s state=%s has_err=%t cooldown=%t", id, tunnelState, tunnelErr != "", inCooldown)
			}
		}
		base, token = c.Server, c.Token
		selfConnection = c
	}
	if id != "local" {
		cacheKey := user + "\x00" + id + "\x00" + base
		forceRefresh := r.URL.Query().Get("refresh") == "true"
		now := time.Now()
		if !forceRefresh {
			desktopInventoryCacheMu.Lock()
			entry, ok := desktopInventoryCache[cacheKey]
			if ok && entry.status == apicontract.DesktopInventorySignIn && entry.rejectedSession != sha256.Sum256([]byte(token)) {
				ok = false
			}
			if ok && now.Before(entry.staleUntil) {
				projects := cloneDesktopProjects(entry.projects)
				status := entry.status
				needRefresh := !now.Before(entry.freshUntil) && !desktopInventoryRefreshing[cacheKey] && !desktopProxyInCooldown(id)
				if needRefresh {
					desktopInventoryRefreshing[cacheKey] = true
				}
				desktopInventoryCacheMu.Unlock()
				logOnChange("desktop_inventory_shown|"+id, "[CREW_CONNECTION] event=inventory_shown connection=%s source=saved status=%s projects=%d", id, status, len(projects))
				if needRefresh {
					go func() {
						defer func() {
							desktopInventoryCacheMu.Lock()
							delete(desktopInventoryRefreshing, cacheKey)
							desktopInventoryCacheMu.Unlock()
						}()
						defer recoverDetachedGoroutine("desktop_inventory_refresh", cacheKey)
						refreshCtx, cancel := context.WithTimeout(context.Background(), desktopInventoryTimeout)
						defer cancel()
						refreshedProjects, refreshedStatus, _ := api.fetchDesktopConnectionInventory(refreshCtx, id, user, base, token, selfConnection, "")
						api.storeDesktopInventoryCache(cacheKey, selfConnection, refreshedProjects, refreshedStatus)
					}()
				}
				if selfConnection.Kind == desktopConnectionKindSSH {
					sshProxyLatency.recordCacheHit(id, sshProxyOpProjectList)
					markLinkedMachineProjects(r.Context(), user, id, projects)
				}
				logDesktopProjectsListedIn(id, projects)
				desktopJSON(w, desktopInventoryResponse{Projects: projects, Status: status})
				return
			}
			desktopInventoryCacheMu.Unlock()
		}
		if !forceRefresh && desktopProxyInCooldown(id) {
			desktopJSON(w, desktopInventoryResponse{Projects: []desktopProject{}, Status: apicontract.DesktopInventoryUnavailable})
			return
		}
		if forceRefresh && desktopProxyInCooldown(id) {
			log.Printf("[CREW_CONNECTION] event=inventory_cooldown_bypassed connection=%s reason=force_refresh", id)
		}
		fetchCtx, cancel := context.WithTimeout(r.Context(), desktopInventoryTimeout)
		defer cancel()
		projects, status, reason := api.fetchDesktopConnectionInventory(fetchCtx, id, user, base, token, selfConnection, clientSwitchID(r))
		// SSH connections authenticate via the private 0600 Unix socket tunnel; if
		// the remote single-user JWT rotated, re-mint it in memory once automatically.
		if status == apicontract.DesktopInventorySignIn && selfConnection.Kind == desktopConnectionKindSSH {
			if freshToken, _, loginErr := sshTunnels.RefreshToken(fetchCtx, selfConnection.ID); loginErr == nil && freshToken != "" {
				selfConnection.Token = freshToken
				projects, status, reason = api.fetchDesktopConnectionInventory(fetchCtx, id, user, base, freshToken, selfConnection, clientSwitchID(r))
			}
		}
		api.storeDesktopInventoryCache(cacheKey, selfConnection, projects, status)
		detail := ""
		if reason != "" {
			detail = " reason=" + reason
		} else if forceRefresh {
			detail = " force=true"
		}
		logOnChange("desktop_inventory_shown|"+id, "[CREW_CONNECTION] event=inventory_shown connection=%s source=fresh status=%s projects=%d%s", id, status, len(projects), detail)
		if selfConnection.Kind == desktopConnectionKindSSH {
			markLinkedMachineProjects(r.Context(), user, id, projects)
		}
		logDesktopProjectsListedIn(id, projects)
		desktopJSON(w, desktopInventoryResponse{Projects: projects, Status: status})
		return
	}
	if api != nil && api.agentProfiles != nil {
		projects, status := api.fetchLocalDesktopInventory(r, clientSwitchID(r))
		desktopJSON(w, desktopInventoryResponse{Projects: projects, Status: status})
		return
	}
	projects, status, _ := api.fetchDesktopConnectionInventory(r.Context(), id, user, base, token, selfConnection, clientSwitchID(r))
	desktopJSON(w, desktopInventoryResponse{Projects: projects, Status: status})
}

// fetchLocalDesktopInventory serves GET /api/desktop-connections/local/inventory
// directly in-process instead of making two loopback HTTP requests to itself.
// Calling handleWorkspaces reuses writeSharedRead so concurrent sidebar calls
// coalesce into one list, and workflowManifests.discover avoids JSON encoding
// and decoding every workflow manifest on localhost.
func (api *StreamingAPI) fetchLocalDesktopInventory(r *http.Request, switchID string) ([]desktopProject, apicontract.DesktopInventoryStatus) {
	type result struct {
		projects []desktopProject
		status   int
	}
	results := make(chan result, 2)
	ctx := r.Context()
	claims := GetUserFromContext(ctx)
	failed := func(kind string, status int, reason string, err error) {
		if err != nil {
			logOnChange("desktop_inventory|local|"+kind, "[CREW_CONNECTION] event=inventory_failed connection=local list=%s status=%d reason=%s err=%v", kind, status, reason, err)
			return
		}
		logOnChange("desktop_inventory|local|"+kind, "[CREW_CONNECTION] event=inventory_failed connection=local list=%s status=%d reason=%s", kind, status, reason)
	}
	go func() {
		started := time.Now()
		defer func() {
			if switchID != "" {
				log.Printf("[SWITCH_INVENTORY] switch=%q kind=crew duration=%s", switchID, time.Since(started).Round(time.Millisecond))
			}
		}()
		subReq := httptest.NewRequest(http.MethodPost, "/api/workspaces", strings.NewReader(`{"action":"list","detail":"navigation"}`)).WithContext(ctx)
		subReq.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		api.handleWorkspaces(rec, subReq)
		if rec.Code != http.StatusOK {
			failed("crew", rec.Code, "http_status", nil)
			results <- result{status: rec.Code}
			return
		}
		var inventory struct {
			Workspaces []struct {
				TeamLive      *apicontract.TeamLiveView      `json:"team_live"`
				OwnedByCaller *bool                          `json:"owned_by_caller"`
				OwnerName     string                         `json:"owner_name"`
				SharedLine    string                         `json:"shared_line"`
				ID            string                         `json:"id"`
				Name          string                         `json:"name"`
				Mode          apicontract.SidebarProjectMode `json:"mode"`
				Role          string                         `json:"role"`
			} `json:"workspaces"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &inventory); err != nil {
			failed("crew", http.StatusBadGateway, "decode_failed", err)
			results <- result{status: http.StatusBadGateway}
			return
		}
		projects := make([]desktopProject, 0, len(inventory.Workspaces))
		for _, p := range inventory.Workspaces {
			projects = append(projects, desktopProject{TeamLive: p.TeamLive, ID: p.ID, Name: p.Name, Kind: "crew", Mode: p.Mode, Role: p.Role, OwnedByCaller: p.OwnedByCaller, OwnerName: p.OwnerName, SharedLine: p.SharedLine})
		}
		results <- result{projects: projects, status: http.StatusOK}
	}()
	go func() {
		started := time.Now()
		defer func() {
			if switchID != "" {
				log.Printf("[SWITCH_INVENTORY] switch=%q kind=goal duration=%s", switchID, time.Since(started).Round(time.Millisecond))
			}
		}()
		discovered, err := workflowManifests.discover(ctx, 5*time.Second)
		if err != nil {
			failed("goal", http.StatusInternalServerError, "discover_failed", err)
			results <- result{status: http.StatusInternalServerError}
			return
		}
		discovered = filterWorkflowManifestsForUser(claims, discovered)
		projects := make([]desktopProject, 0, len(discovered))
		for _, dw := range discovered {
			if dw.Manifest != nil {
				projects = append(projects, desktopProject{ID: dw.Manifest.ID, Name: dw.Manifest.Label, Kind: "goal", Icon: dw.Manifest.Icon})
			}
		}
		results <- result{projects: projects, status: http.StatusOK}
	}()
	projects := []desktopProject{}
	status := apicontract.DesktopInventoryConnected
	for range 2 {
		res := <-results
		projects = append(projects, res.projects...)
		if res.status == http.StatusUnauthorized {
			status = apicontract.DesktopInventorySignIn
		} else if res.status != http.StatusOK && status != apicontract.DesktopInventorySignIn {
			status = apicontract.DesktopInventoryUnavailable
		}
	}
	return projects, status
}

func (api *StreamingAPI) storeDesktopInventoryCache(cacheKey string, conn desktopConnection, projects []desktopProject, status apicontract.DesktopInventoryStatus) {
	now := time.Now()
	switch status {
	case apicontract.DesktopInventoryConnected:
		clearDesktopProxyUnreachable(conn.ID)
		desktopInventoryCacheMu.Lock()
		desktopInventoryCache[cacheKey] = desktopInventoryCacheEntry{
			projects:   cloneDesktopProjects(projects),
			status:     status,
			freshUntil: now.Add(desktopInventoryFreshTTL),
			staleUntil: now.Add(desktopInventoryStaleTTL),
		}
		desktopInventoryCacheMu.Unlock()
	case apicontract.DesktopInventorySignIn:
		// #8599: only back off after the server actually refused an expired
		// session. Never retain project rows on refusal. Explicit refresh,
		// sign-in and SSH's own reconnect path must not wait for this timer.
		desktopInventoryCacheMu.Lock()
		delete(desktopInventoryCache, cacheKey)
		if exp := jwtExpiry(conn.Token); conn.Kind != desktopConnectionKindSSH && !exp.IsZero() && !exp.After(now) {
			until := now.Add(desktopInventoryStaleTTL)
			desktopInventoryCache[cacheKey] = desktopInventoryCacheEntry{
				status: status, freshUntil: until, staleUntil: until, rejectedSession: sha256.Sum256([]byte(conn.Token)),
			}
		}
		desktopInventoryCacheMu.Unlock()
	case apicontract.DesktopInventoryUnavailable:
		markDesktopProxyUnreachable(conn.ID)
	}
}

func (api *StreamingAPI) fetchDesktopConnectionInventory(ctx context.Context, id, user, base, token string, selfConnection desktopConnection, switchID string) ([]desktopProject, apicontract.DesktopInventoryStatus, string) {
	invStart := time.Now()
	type result struct {
		projects []desktopProject
		status   int
		timedOut bool
		reason   string
	}
	results := make(chan result, 2)
	failed := func(kind string, status int, reason string, timedOut bool) {
		logOnChange("desktop_inventory|"+id+"|"+kind, "[CREW_CONNECTION] event=inventory_failed connection=%s list=%s status=%d reason=%s", id, kind, status, reason)
		results <- result{status: status, reason: reason, timedOut: timedOut}
	}
	client := desktopHTTPClient()
	if id != "local" {
		client = desktopInventoryHTTPClient()
	}
	for _, kind := range []string{"crew", "goal"} {
		go func(kind string) {
			started := time.Now()
			defer func() {
				if switchID != "" {
					log.Printf("[SWITCH_INVENTORY] switch=%q kind=%s duration=%s", switchID, kind, time.Since(started).Round(time.Millisecond))
				}
			}()
			path, method, body := "/api/workflows/manifests", "GET", ""
			if kind == "crew" {
				path, method, body = "/api/workspaces", "POST", `{"action":"list","detail":"navigation"}`
				if id != "local" {
					body = `{"action":"list"}`
				}
			}
			req, err := http.NewRequestWithContext(ctx, method, base+path, strings.NewReader(body))
			if err != nil {
				failed(kind, 502, "request_build", false)
				return
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				failed(kind, 502, "request_failed", isSSHProxyTimeout(err, 0))
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				failed(kind, resp.StatusCode, "http_status", isSSHProxyTimeout(nil, resp.StatusCode))
				return
			}
			if id != "local" && selfConnection.Kind != desktopConnectionKindSSH {
				// Both the foreground list and the background refresh can renew a sign-in.
				keepRenewedDesktopToken(user, selfConnection, resp.Header)
			}
			var inventory struct {
				Workspaces []struct {
					TeamLive      *apicontract.TeamLiveView          `json:"team_live"`
					OwnedByCaller *bool                              `json:"owned_by_caller"`
					OwnerName     string                             `json:"owner_name"`
					SharedLine    string                             `json:"shared_line"`
					ID            string                             `json:"id"`
					Name          string                             `json:"name"`
					Mode          apicontract.SidebarProjectMode     `json:"mode"`
					Location      apicontract.SidebarProjectLocation `json:"location"`
					Mac           *apicontract.SidebarMacInfo        `json:"mac"`
					Role          string                             `json:"role"`
				} `json:"workspaces"`
				Workflows []struct {
					Manifest struct {
						ID    string `json:"id"`
						Label string `json:"label"`
						Icon  string `json:"icon"`
						Kind  string `json:"kind"`
					} `json:"manifest"`
				} `json:"workflows"`
			}
			if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&inventory); err != nil {
				failed(kind, 502, "decode_failed", false)
				return
			}
			projects := []desktopProject{}
			// A Team's online projects list their agents in this person's own copy of the Team's project (#6751).
			listedIn := map[string]string{}
			var sshRelayDevices []sshRelayDeviceRef
			if id != "local" && selfConnection.Kind != desktopConnectionKindSSH {
				sshRelayDevices = savedSSHRelayDevices(user)
			}
			for _, p := range inventory.Workspaces {
				if id != "local" {
					if local := desktopMemberCrew(user, id, p.ID); local != "" {
						for _, online := range teamOnlineProjects(p.TeamLive) {
							listedIn[online] = local
						}
						continue
					}
				}
				// One row per Crew: skip the online copy of one of this person's own Mac Crews paired with this connection.
				if id != "local" {
					if local := crewLocalCopyOf(p.ID); local != "" && ownerOfCrewProjectID(local) == user {
						if b, err := crewroot.ReadSync(local); err == nil && b != nil && b.Side == "local" && b.ConnectionID == id {
							for _, online := range teamOnlineProjects(p.TeamLive) {
								listedIn[online] = local
							}
							continue
						}
					}
				}
				// One row per Crew for SSH machines too (#7236): when a saved SSH machine pairs its project to
				// this company server, skip the server's relay twin so the Mac opens the direct SSH project
				// instead of a paired-mac relay shell.
				if len(sshRelayDevices) > 0 && p.Location == apicontract.SidebarProjectLocationMac && p.Mac != nil {
					if sshConnID := matchSSHRelayDevice(sshRelayDevices, p.Mac.DeviceID); sshConnID != "" {
						logOnChange("desktop_ssh_twin_skipped|"+id+"|"+p.ID,
							"[CREW_CONNECTION] event=inventory_skipped_ssh_twin connection=%s project=%s ssh_connection=%s device=%s",
							id, p.ID, sshConnID, p.Mac.DeviceID)
						continue
					}
				}
				if id != "local" {
					crewTeamLiveLocalSelfWire(p.TeamLive, selfConnection)
				}
				projects = append(projects, desktopProject{TeamLive: p.TeamLive, ID: p.ID, Name: p.Name, Kind: "crew", Mode: p.Mode, Location: p.Location, Mac: p.Mac, Role: p.Role, OwnedByCaller: p.OwnedByCaller, OwnerName: p.OwnerName, SharedLine: p.SharedLine})
			}
			for i := range projects {
				projects[i].ListedIn = listedIn[projects[i].ID]
			}
			for _, p := range inventory.Workflows {
				if p.Manifest.Kind != "relay" {
					projects = append(projects, desktopProject{ID: p.Manifest.ID, Name: p.Manifest.Label, Kind: "goal", Icon: p.Manifest.Icon})
				}
			}
			results <- result{projects: projects, status: 200}
		}(kind)
	}
	projects := []desktopProject{}
	status := apicontract.DesktopInventoryConnected
	reason := ""
	anyTimeout := false
	for range 2 {
		result := <-results
		projects = append(projects, result.projects...)
		if result.timedOut {
			anyTimeout = true
		}
		if result.status == 401 {
			reason = result.reason
			status = apicontract.DesktopInventorySignIn
		} else if result.status != 200 && status != apicontract.DesktopInventorySignIn {
			// Keep mixed failures stable regardless of which list finished first.
			if reason == "" || result.reason < reason {
				reason = result.reason
			}
			status = apicontract.DesktopInventoryUnavailable
		}
	}
	if id != "local" && selfConnection.Kind == desktopConnectionKindSSH {
		httpStatus := http.StatusOK
		if status == apicontract.DesktopInventorySignIn {
			httpStatus = http.StatusUnauthorized
		} else if anyTimeout {
			httpStatus = http.StatusGatewayTimeout
		} else if status != apicontract.DesktopInventoryConnected {
			httpStatus = http.StatusBadGateway
		}
		sshProxyLatency.record(id, sshProxyOpProjectList, httpStatus, time.Since(invStart), anyTimeout)
	}
	if id != "local" && status == apicontract.DesktopInventoryConnected && selfConnection.ID != "" && selfConnection.Kind != desktopConnectionKindSSH {
		api.syncAvatarSoon(user, selfConnection, "reachable")
	}
	return projects, status, reason
}
