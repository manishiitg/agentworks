package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"
)

// sshEndpoint is one SSH login from this Mac: the target (an alias, host or user@host), its port, the -l user after a
// root handoff, and the key file the person chose in Connect SSH machine (#6304). Without a key file ssh uses the
// Mac's usual keys, ssh-agent and ~/.ssh/config.
type sshEndpoint struct {
	Target       string
	Port         int
	User         string // -l override; only used when Target has no user@
	IdentityFile string
	// NoControl skips the shared ControlMaster connection, to prove a key works on its own.
	NoControl bool
}

func (cfg desktopSSHConfig) endpoint() sshEndpoint {
	return sshEndpoint{Target: cfg.Target, Port: cfg.Port, User: sshEffectiveOverrideUser(cfg), IdentityFile: cfg.IdentityFile}
}

func (ep sshEndpoint) keySource() string {
	if ep.IdentityFile != "" {
		return "file"
	}
	return "usual"
}

// sshIdentityArgs makes ssh use exactly the chosen key file. UseKeychain lets macOS ssh read a key's passphrase from
// the keychain (saved on the first interactive sign-in), so later unattended connections work; other ssh builds ignore it.
func sshIdentityArgs(path string) []string {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	return []string{"-i", path, "-o", "IdentitiesOnly=yes", "-o", "IgnoreUnknown=UseKeychain", "-o", "UseKeychain=yes"}
}

const sshIdentityMaxBytes = 64 * 1024

var errSSHKeyTooOpen = errors.New("Other people on this Mac can read this key file, so ssh won't use it.")

// resolveSSHIdentityFile checks a key file the person chose and returns its absolute path. errSSHKeyTooOpen means
// it is fine apart from its permissions, which "Fix it" can change.
func resolveSSHIdentityFile(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", nil
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.New("Could not find your home folder to read the key file.")
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~"))
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("Choose the key file with Choose file…, or enter its full path.")
	}
	path = filepath.Clean(path)
	info, err := os.Stat(path)
	if err != nil {
		return path, fmt.Errorf("The key file %s isn't there any more. Choose it again.", path)
	}
	if info.IsDir() {
		return path, errors.New("That is a folder. Choose the key file inside it.")
	}
	if !info.Mode().IsRegular() || info.Size() > sshIdentityMaxBytes {
		return path, errors.New("That file doesn't look like an SSH key. Choose the private key file (often a .pem file).")
	}
	if !fileOwnedByCurrentUser(info) {
		return path, errors.New("This key file belongs to another user on this Mac. Copy it into your own folder first.")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return path, errSSHKeyTooOpen
	}
	return path, nil
}

// handleSSHKeyPermissions makes a key file the person chose readable only by them ("Fix it" in Connect SSH machine).
func (api *StreamingAPI) handleSSHKeyPermissions(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	var req struct {
		IdentityFile string `json:"identity_file"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil || strings.TrimSpace(req.IdentityFile) == "" {
		http.Error(w, `{"error":"Choose a key file first."}`, http.StatusBadRequest)
		return
	}
	path, err := resolveSSHIdentityFile(req.IdentityFile)
	if err != nil && !errors.Is(err, errSSHKeyTooOpen) {
		log.Printf("[SSH_BOOTSTRAP] event=key_permissions_refused key=%q reason=%q", filepath.Base(path), err.Error())
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
		return
	}
	if err := os.Chmod(path, 0o600); err != nil {
		log.Printf("[SSH_BOOTSTRAP] event=key_permissions_refused key=%q reason=chmod_failed", filepath.Base(path))
		http.Error(w, `{"error":"Could not change the key file's permissions."}`, http.StatusInternalServerError)
		return
	}
	log.Printf("[SSH_BOOTSTRAP] event=key_permissions_fixed key=%q", filepath.Base(path))
	desktopJSON(w, map[string]any{"identity_file": path, "fixed": true})
}

// --- Trusting a machine this Mac has not seen before ---

type sshHostKey struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	line        string
}

// sshResolvedHost asks ssh itself where a target goes (ssh -G), so an alias from ~/.ssh/config resolves the same way
// ssh will connect. ok is false when the host key can't be checked directly (a jump host or proxy command).
func sshResolvedHost(ctx context.Context, ep sshEndpoint) (host string, port int, ok bool) {
	sshBin := sshBinaryPath()
	if sshBin == "" {
		return "", 0, false
	}
	args := []string{"-G"}
	if ep.Port > 0 {
		args = append(args, "-p", strconv.Itoa(ep.Port))
	}
	args = append(args, "--", strings.TrimSpace(ep.Target))
	out, err := exec.CommandContext(ctx, sshBin, args...).Output()
	if err != nil {
		return "", 0, false
	}
	port = 22
	for _, line := range strings.Split(string(out), "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch strings.ToLower(key) {
		case "hostname":
			host = strings.TrimSpace(value)
		case "port":
			if n, convErr := strconv.Atoi(strings.TrimSpace(value)); convErr == nil {
				port = n
			}
		case "proxyjump", "proxycommand", "hostkeyalias":
			if v := strings.TrimSpace(value); v != "" && v != "none" {
				return "", 0, false
			}
		}
	}
	return host, port, host != "" && !strings.HasPrefix(host, "-")
}

var sshFingerprintLine = regexp.MustCompile(`^\d+\s+(SHA256:\S+)\s+.*\((\w[\w-]*)\)\s*$`)

// sshScanHostKeys reads the machine's host keys and their fingerprints, as ssh would see them on first connect.
func sshScanHostKeys(ctx context.Context, ep sshEndpoint) []sshHostKey {
	host, port, ok := sshResolvedHost(ctx, ep)
	if !ok {
		return nil
	}
	scan := exec.CommandContext(ctx, "ssh-keyscan", "-T", "5", "-p", strconv.Itoa(port), "--", host)
	out, err := scan.Output()
	if err != nil && len(out) == 0 {
		return nil
	}
	var keys []sshHostKey
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fp := exec.CommandContext(ctx, "ssh-keygen", "-lf", "-")
		fp.Stdin = strings.NewReader(line + "\n")
		fpOut, fpErr := fp.Output()
		if fpErr != nil {
			continue
		}
		m := sshFingerprintLine.FindStringSubmatch(strings.TrimSpace(string(fpOut)))
		if m == nil {
			continue
		}
		keys = append(keys, sshHostKey{Type: m[2], Fingerprint: m[1], line: line})
	}
	return keys
}

// sshHomeDir is the home folder ssh itself uses for ~/.ssh: the account's home from the user database. OpenSSH
// ignores $HOME, so known_hosts and keys written under a different $HOME would never be seen by ssh.
func sshHomeDir() (string, error) {
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		return u.HomeDir, nil
	}
	return os.UserHomeDir()
}

// appendKnownHosts adds the trusted machine's host keys to ~/.ssh/known_hosts, where ssh checks them on every
// connection and refuses if they ever change.
func appendKnownHosts(lines []string) error {
	home, err := sshHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "known_hosts"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(strings.Join(lines, "\n") + "\n")
	return err
}

// handleSSHTrustHost trusts a machine the person confirmed by its fingerprint. The keys are read again here and only
// the ones whose fingerprint the person saw are saved, so a key that changed in between is never trusted.
func (api *StreamingAPI) handleSSHTrustHost(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	var req struct {
		Target       string   `json:"target"`
		Port         int      `json:"port,omitempty"`
		Fingerprints []string `json:"fingerprints"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil || len(req.Fingerprints) == 0 {
		http.Error(w, `{"error":"Check the machine again, then trust it."}`, http.StatusBadRequest)
		return
	}
	target := strings.TrimSpace(req.Target)
	if err := validateSSHTarget(target); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
		return
	}
	if err := validateSSHPort(req.Port); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
		return
	}
	seen := map[string]bool{}
	for _, fp := range req.Fingerprints {
		seen[strings.TrimSpace(fp)] = true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	var lines []string
	for _, key := range sshScanHostKeys(ctx, sshEndpoint{Target: target, Port: req.Port}) {
		if seen[key.Fingerprint] {
			lines = append(lines, key.line)
		}
	}
	if len(lines) == 0 {
		log.Printf("[SSH_BOOTSTRAP] event=host_trust_refused target=%s reason=fingerprint_mismatch shown=%d", target, len(seen))
		http.Error(w, `{"error":"This machine's key is not the one you were shown. Check the machine again before trusting it."}`, http.StatusConflict)
		return
	}
	if err := appendKnownHosts(lines); err != nil {
		log.Printf("[SSH_BOOTSTRAP] event=host_trust_refused target=%s reason=known_hosts_write err=%v", target, err)
		http.Error(w, `{"error":"Could not save this machine in ~/.ssh/known_hosts."}`, http.StatusInternalServerError)
		return
	}
	log.Printf("[SSH_BOOTSTRAP] event=host_trusted target=%s keys=%d", target, len(lines))
	desktopJSON(w, map[string]any{"trusted": len(lines)})
}

// --- After a password sign-in: a key for this machine, so the always-on connection can reconnect ---

var sshKeyNameUnsafe = regexp.MustCompile(`[^a-z0-9]+`)

// sshMachineKeyPath is the key AgentWorks makes on this Mac for one machine: ~/.ssh/agentworks-<host>[-<port>].
func sshMachineKeyPath(host string, port int) (string, error) {
	home, err := sshHomeDir()
	if err != nil {
		return "", err
	}
	name := strings.Trim(sshKeyNameUnsafe.ReplaceAllString(strings.ToLower(host), "-"), "-")
	if name == "" {
		name = "machine"
	}
	if port > 0 && port != 22 {
		name += "-" + strconv.Itoa(port)
	}
	return filepath.Join(home, ".ssh", "agentworks-"+name), nil
}

const sshAddAuthorizedKeyScript = `umask 077
mkdir -p "$HOME/.ssh" && touch "$HOME/.ssh/authorized_keys" && chmod 700 "$HOME/.ssh" && chmod 600 "$HOME/.ssh/authorized_keys" || exit 1
grep -qxF "$1" "$HOME/.ssh/authorized_keys" || printf '%s\n' "$1" >> "$HOME/.ssh/authorized_keys"`

// addSSHKeyForMachine makes (or reuses) this Mac's key for the machine, adds it to the machine over the sign-in that
// just succeeded, and proves the key works on its own. It returns the key file to save on the connection.
func addSSHKeyForMachine(ctx context.Context, ep sshEndpoint) (string, error) {
	host, port, ok := sshResolvedHost(ctx, ep)
	if !ok {
		host = ep.Target
		if _, h, hasAt := strings.Cut(host, "@"); hasAt {
			host = h
		}
		port = ep.Port
	}
	path, err := sshMachineKeyPath(host, port)
	if err != nil {
		return "", errors.New("Could not find your home folder to save a key.")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", errors.New("Could not create ~/.ssh on this Mac.")
	}
	if _, statErr := os.Stat(path); statErr != nil {
		comment := "agentworks"
		if mac, hostErr := os.Hostname(); hostErr == nil && mac != "" {
			comment += "@" + mac
		}
		if out, genErr := exec.CommandContext(ctx, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", comment, "-f", path).CombinedOutput(); genErr != nil {
			return "", fmt.Errorf("Could not make a key on this Mac: %s", strings.TrimSpace(string(out)))
		}
	}
	pub, err := os.ReadFile(path + ".pub")
	if err != nil {
		return "", errors.New("Could not read the new key's public part.")
	}
	if _, stderr, runErr := runSSHCommand(ctx, ep, nil, "sh", "-c", sshAddAuthorizedKeyScript, "sh", strings.TrimSpace(string(pub))); runErr != nil {
		return "", fmt.Errorf("Could not add the key to the machine: %s", summarizeSSHStderr(stderr, runErr))
	}
	check := ep
	check.IdentityFile = path
	check.NoControl = true
	if _, stderr, runErr := runSSHCommand(ctx, check, nil, "true"); runErr != nil {
		return path, fmt.Errorf("Added the key, but the machine still doesn't accept it (%s). It may only allow passwords.", summarizeSSHStderr(stderr, runErr))
	}
	return path, nil
}

// sshAuthPrompt names what the interactive sign-in is waiting for, from the end of ssh's output.
func sshAuthPrompt(output string) string {
	tail := strings.ToLower(output)
	if len(tail) > 400 {
		tail = tail[len(tail)-400:]
	}
	idx := func(s string) int { return strings.LastIndex(tail, s) }
	best, prompt := -1, ""
	for _, c := range []struct{ needle, prompt string }{
		{"continue connecting", "host_key"},
		{"enter passphrase", "passphrase"},
		{"password:", "password"},
		{"password for", "password"},
		{"verification code", "code"},
		{"one-time", "code"},
	} {
		if i := idx(c.needle); i > best {
			best, prompt = i, c.prompt
		}
	}
	return prompt
}

// --- Changing a saved machine's key file (it moved, or the person picked another) ---

func (api *StreamingAPI) handleSSHConnectionKey(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	owner := GetUserFromContext(r.Context()).UserID
	id := mux.Vars(r)["id"]
	var req struct {
		IdentityFile string `json:"identity_file"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		http.Error(w, `{"error":"Choose a key file."}`, http.StatusBadRequest)
		return
	}
	path, err := resolveSSHIdentityFile(req.IdentityFile)
	if err != nil {
		reason := "invalid"
		if errors.Is(err, errSSHKeyTooOpen) {
			reason = "too_open"
		}
		log.Printf("[SSH_TUNNEL] event=key_change_refused connection=%s reason=%s", id, reason)
		http.Error(w, fmt.Sprintf(`{"error":%q,"reason":%q}`, err.Error(), reason), http.StatusBadRequest)
		return
	}
	desktopConnectionsMu.Lock()
	records, readErr := readDesktopConnections(owner)
	var updated *desktopConnection
	if readErr == nil {
		for i := range records {
			if records[i].ID == id && records[i].Kind == desktopConnectionKindSSH && records[i].SSH != nil {
				records[i].SSH.IdentityFile = path
				updated = &records[i]
				break
			}
		}
		if updated != nil {
			readErr = writeDesktopConnections(owner, records)
		}
	}
	desktopConnectionsMu.Unlock()
	if readErr != nil || updated == nil {
		log.Printf("[SSH_TUNNEL] event=key_change_refused connection=%s reason=not_found", id)
		http.Error(w, `{"error":"This SSH machine isn't saved on this Mac."}`, http.StatusNotFound)
		return
	}
	sshTunnels.Stop(id)
	sshTunnels.EnsureStarted(owner, *updated)
	invalidateDesktopProxyCache(owner, id)
	log.Printf("[SSH_TUNNEL] event=key_changed connection=%s key_source=%s", id, updated.SSH.endpoint().keySource())
	desktopJSON(w, map[string]any{"ok": true})
}
