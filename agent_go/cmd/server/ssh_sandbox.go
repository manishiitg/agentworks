package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
)

const (
	sshSandboxLevelFull    = "full"
	sshSandboxLevelReduced = "reduced"
)

// sshSandboxStatus is the backend-decided sandbox state of an SSH machine (#6557).
// UI surfaces render this directly without re-deciding level or command text.
type sshSandboxStatus struct {
	Level      string `json:"level"`                 // "full" | "reduced"
	Reason     string `json:"reason"`                // "present" | "installed" | "not_restricted" | "no_passwordless_sudo" | "failed"
	FixCommand string `json:"fix_command,omitempty"` // present only when Level == "reduced"
}

var safeLinuxHomePathRE = regexp.MustCompile(`^/[A-Za-z0-9/_.-]+$`)

// sshSandboxFixCommand builds the one-line sudo command a person can run on an Ubuntu 24.04+
// SSH machine to install the path-scoped AppArmor userns exception for AgentWorks.
func sshSandboxFixCommand(remoteUser, remoteHome string) string {
	user := strings.TrimSpace(remoteUser)
	home := strings.TrimRight(strings.TrimSpace(remoteHome), "/")
	if validateLinuxUsername(user) == nil && safeLinuxHomePathRE.MatchString(home) && !strings.Contains(home, "..") {
		base := home + "/.local/share/agentworks"
		profile := "/etc/apparmor.d/agentworks-ssh-userns-" + user
		return fmt.Sprintf(
			"printf 'abi <abi/4.0>,\\n%s/bin/video-studio-landlock-runner flags=(unconfined) {\\n  userns,\\n}\\n%s/bin/workspace-server flags=(unconfined) {\\n  userns,\\n}\\n' | sudo tee %s >/dev/null && sudo apparmor_parser -r %s",
			base, base, profile, profile,
		)
	}
	return `USER_NAME="$(id -un)" && BASE="$HOME/.local/share/agentworks" && printf 'abi <abi/4.0>,\n%s/bin/video-studio-landlock-runner flags=(unconfined) {\n  userns,\n}\n%s/bin/workspace-server flags=(unconfined) {\n  userns,\n}\n' "$BASE" "$BASE" | sudo tee "/etc/apparmor.d/agentworks-ssh-userns-$USER_NAME" >/dev/null && sudo apparmor_parser -r "/etc/apparmor.d/agentworks-ssh-userns-$USER_NAME"`
}

// sshSandboxStatusFor maps the SANDBOX_USERNS status emitted by bootstrap or recheck scripts
// to the wire sshSandboxStatus contract.
func sshSandboxStatusFor(usernsStatus, remoteUser, remoteHome string) *sshSandboxStatus {
	status := strings.TrimSpace(usernsStatus)
	if status == "" {
		return nil
	}
	switch status {
	case "present", "installed", "not_restricted":
		return &sshSandboxStatus{
			Level:  sshSandboxLevelFull,
			Reason: status,
		}
	default:
		return &sshSandboxStatus{
			Level:      sshSandboxLevelReduced,
			Reason:     status,
			FixCommand: sshSandboxFixCommand(remoteUser, remoteHome),
		}
	}
}

func sshSandboxStatusEqual(a, b *sshSandboxStatus) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.Level == b.Level && a.Reason == b.Reason && a.FixCommand == b.FixCommand
}

var sshSandboxLastLogged sync.Map

// logSSHSandboxState logs an SSH connection's sandbox level strictly on change (never on a poll timer).
func logSSHSandboxState(connID string, sb *sshSandboxStatus) {
	if strings.TrimSpace(connID) == "" || sb == nil || strings.TrimSpace(sb.Level) == "" {
		return
	}
	reason := firstNonEmptyTrimmed(sb.Reason, "unknown")
	stateKey := sb.Level + "|" + reason
	if prev, ok := sshSandboxLastLogged.Load(connID); ok && prev.(string) == stateKey {
		return
	}
	sshSandboxLastLogged.Store(connID, stateKey)
	log.Printf("[SSH_SANDBOX] event=state connection=%s level=%s reason=%s", connID, sb.Level, reason)
}

// sshSandboxCheckScript inspects whether the SSH machine restricts unprivileged user namespaces
// and whether the path-scoped AppArmor exception for AgentWorks is installed.
//
//	$1 = "1" to try installing automatically via passwordless sudo if missing (manual Re-check),
//	     "0" for read-only check (background probe for legacy saved connections).
const sshSandboxCheckScript = `set -u
TRY_INSTALL="${1:-0}"
BASE="$HOME/.local/share/agentworks"
printf 'USER=%s\nHOME=%s\n' "$(id -un 2>/dev/null || true)" "${HOME:-}"
if [ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2>/dev/null || echo 0)" = "1" ]; then
  USERNS_PROFILE="/etc/apparmor.d/agentworks-ssh-userns-$(id -un)"
  if [ -r "$USERNS_PROFILE" ] \
    && grep -Fq "$BASE/bin/video-studio-landlock-runner" "$USERNS_PROFILE" 2>/dev/null \
    && grep -Fq "$BASE/bin/workspace-server" "$USERNS_PROFILE" 2>/dev/null \
    && grep -Fq "userns," "$USERNS_PROFILE" 2>/dev/null; then
    echo "SANDBOX_USERNS=present"
  elif [ "$TRY_INSTALL" = "1" ] && sudo -n true >/dev/null 2>&1 && sudo -n sh -c 'command -v apparmor_parser' >/dev/null 2>&1; then
    USERNS_BODY="abi <abi/4.0>,

# AgentWorks for $(id -un): its sandbox launcher and workspace server need user namespaces for the
# terminal and command sandbox. Path-scoped; every other program keeps the restriction.
$BASE/bin/video-studio-landlock-runner flags=(unconfined) {
  userns,
}

$BASE/bin/workspace-server flags=(unconfined) {
  userns,
}"
    printf '%s\n' "$USERNS_BODY" | sudo -n tee "$USERNS_PROFILE" >/dev/null && sudo -n apparmor_parser -r "$USERNS_PROFILE" \
      && echo "SANDBOX_USERNS=installed" \
      || echo "SANDBOX_USERNS=failed"
  else
    echo "SANDBOX_USERNS=no_passwordless_sudo"
  fi
else
  echo "SANDBOX_USERNS=not_restricted"
fi
`

func parseSSHSandboxCheckOutput(raw string) (status, user, home string) {
	for _, line := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || v == "" {
			continue
		}
		switch k {
		case "SANDBOX_USERNS":
			status = v
		case "USER":
			user = v
		case "HOME":
			home = v
		}
	}
	return status, user, home
}

// Test hooks; production uses runSSHCommand and startLinuxRemoteService directly.
var (
	sshSandboxRunCommand     = runSSHCommand
	sshSandboxRestartService = startLinuxRemoteService
	sshSandboxProbed         sync.Map
)

// saveSSHSandboxStatus persists an SSH connection's sandbox status when it changed.
func saveSSHSandboxStatus(owner, connID string, sb *sshSandboxStatus) (desktopConnection, bool, error) {
	if owner == "" || connID == "" || sb == nil {
		return desktopConnection{}, false, nil
	}
	desktopConnectionsMu.Lock()
	defer desktopConnectionsMu.Unlock()
	records, err := readDesktopConnections(owner)
	if err != nil {
		return desktopConnection{}, false, err
	}
	var updated *desktopConnection
	changed := false
	for i := range records {
		if records[i].ID == connID && records[i].Kind == desktopConnectionKindSSH && records[i].SSH != nil {
			if !sshSandboxStatusEqual(records[i].Sandbox, sb) {
				copyVal := *sb
				records[i].Sandbox = &copyVal
				changed = true
			}
			c := records[i]
			updated = &c
			break
		}
	}
	if updated == nil {
		return desktopConnection{}, false, fmt.Errorf("connection not found")
	}
	if changed {
		if err := writeDesktopConnections(owner, records); err != nil {
			return desktopConnection{}, false, err
		}
	}
	return *updated, changed, nil
}

// checkSSHSandboxIfMissing populates sandbox status once per app run for SSH machines
// saved before sandbox status tracking existed.
func checkSSHSandboxIfMissing(owner, connID string, cfg desktopSSHConfig) {
	if owner == "" || connID == "" {
		return
	}
	if _, already := sshSandboxProbed.LoadOrStore(connID, true); already {
		return
	}
	desktopConnectionsMu.Lock()
	records, err := readDesktopConnections(owner)
	desktopConnectionsMu.Unlock()
	if err != nil {
		return
	}
	found := false
	for _, c := range records {
		if c.ID == connID && c.Kind == desktopConnectionKindSSH {
			if c.Sandbox != nil {
				logSSHSandboxState(connID, c.Sandbox)
				return
			}
			found = true
			break
		}
	}
	if !found {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	stdout, _, runErr := sshSandboxRunCommand(ctx, cfg.endpoint(), strings.NewReader(sshSandboxCheckScript), "sh", "-s", "--", "0")
	if runErr != nil {
		return
	}
	status, user, home := parseSSHSandboxCheckOutput(stdout)
	sb := sshSandboxStatusFor(status, firstNonEmptyTrimmed(user, cfg.RemoteUser), firstNonEmptyTrimmed(home, cfg.RemoteHome))
	if sb == nil {
		return
	}
	if _, _, saveErr := saveSSHSandboxStatus(owner, connID, sb); saveErr == nil {
		logSSHSandboxState(connID, sb)
	}
}

// POST /api/desktop-connections/ssh/connections/{id}/sandbox-recheck
// Re-checks the SSH machine's AppArmor userns sandbox status, restarts the remote service
// when transitioning from reduced to full so workspace-server picks up the rule, persists
// the backend-decided sandbox object, and logs state changes and any refusal reason.
func (api *StreamingAPI) handleSSHSandboxRecheck(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	owner := GetUserFromContext(r.Context()).UserID
	id := strings.TrimSpace(mux.Vars(r)["id"])

	desktopConnectionsMu.Lock()
	records, readErr := readDesktopConnections(owner)
	desktopConnectionsMu.Unlock()
	if readErr != nil {
		log.Printf("[SSH_SANDBOX] event=recheck_refused connection=%s reason=read_failed", id)
		http.Error(w, `{"error":"Could not read saved connections.","reason":"read_failed"}`, http.StatusInternalServerError)
		return
	}

	var conn *desktopConnection
	for i := range records {
		if records[i].ID == id && records[i].Kind == desktopConnectionKindSSH && records[i].SSH != nil {
			c := records[i]
			conn = &c
			break
		}
	}
	if conn == nil {
		log.Printf("[SSH_SANDBOX] event=recheck_refused connection=%s reason=not_found", id)
		http.Error(w, `{"error":"This SSH machine isn't saved on this Mac.","reason":"not_found"}`, http.StatusNotFound)
		return
	}
	if err := validateSSHTarget(conn.SSH.Target); err != nil {
		log.Printf("[SSH_SANDBOX] event=recheck_refused connection=%s reason=invalid_config", id)
		http.Error(w, `{"error":"This SSH machine has an invalid address.","reason":"invalid_config"}`, http.StatusBadRequest)
		return
	}
	if err := validateSSHPort(conn.SSH.Port); err != nil {
		log.Printf("[SSH_SANDBOX] event=recheck_refused connection=%s reason=invalid_config", id)
		http.Error(w, `{"error":"This SSH machine has an invalid port.","reason":"invalid_config"}`, http.StatusBadRequest)
		return
	}
	if conn.SSH.IdentityFile != "" {
		if _, keyErr := resolveSSHIdentityFile(conn.SSH.IdentityFile); keyErr != nil {
			log.Printf("[SSH_SANDBOX] event=recheck_refused connection=%s reason=key_file_unusable", id)
			http.Error(w, fmt.Sprintf(`{"error":%q,"reason":"key_file_unusable"}`, keyErr.Error()), http.StatusBadRequest)
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ep := conn.SSH.endpoint()
	stdout, stderr, runErr := sshSandboxRunCommand(ctx, ep, strings.NewReader(sshSandboxCheckScript), "sh", "-s", "--", "1")
	if runErr != nil {
		reason := "unreachable"
		statusCode := http.StatusBadGateway
		msg := fmt.Sprintf("Couldn't reach %s to check its sandbox. Make sure it's online and try Re-check again.", firstNonEmptyTrimmed(conn.Name, "this machine"))
		if strings.Contains(runErr.Error(), "OpenSSH (/usr/bin/ssh) is not installed") {
			reason = "ssh_missing"
			statusCode = http.StatusServiceUnavailable
			msg = "OpenSSH (/usr/bin/ssh) is not installed on this computer."
		} else {
			probeErr := classifySSHProbeError(stderr, runErr)
			switch probeErr.Status {
			case "auth_required":
				reason = "auth_required"
				msg = fmt.Sprintf("Couldn't sign in to %s over SSH to check its sandbox.", firstNonEmptyTrimmed(conn.Name, "this machine"))
			case "host_key_changed":
				reason = "host_key_changed"
				msg = probeErr.Error
			default:
				if errors.Is(runErr, context.DeadlineExceeded) {
					reason = "timeout"
				}
			}
		}
		log.Printf("[SSH_SANDBOX] event=recheck_refused connection=%s reason=%s", id, reason)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusCode)
		_, _ = fmt.Fprintf(w, `{"error":%q,"reason":%q}`, msg, reason)
		return
	}

	usernsStatus, user, home := parseSSHSandboxCheckOutput(stdout)
	remoteUser := firstNonEmptyTrimmed(user, conn.SSH.RemoteUser)
	remoteHome := firstNonEmptyTrimmed(home, conn.SSH.RemoteHome)
	next := sshSandboxStatusFor(usernsStatus, remoteUser, remoteHome)
	if next == nil {
		log.Printf("[SSH_SANDBOX] event=recheck_refused connection=%s reason=unknown_status", id)
		http.Error(w, `{"error":"Could not read sandbox status from this SSH machine.","reason":"unknown_status"}`, http.StatusBadGateway)
		return
	}

	wasReduced := conn.Sandbox == nil || conn.Sandbox.Level != sshSandboxLevelFull
	if (wasReduced && next.Level == sshSandboxLevelFull) || usernsStatus == "installed" {
		restartCtx, restartCancel := context.WithTimeout(r.Context(), 60*time.Second)
		_, restartErr := sshSandboxRestartService(restartCtx, ep, true)
		restartCancel()
		if restartErr != nil {
			log.Printf("[SSH_SANDBOX] event=recheck_restart_failed connection=%s reason=%q", id, restartErr.Error())
		} else if state, _ := sshTunnels.Status(id); state != "offline" {
			sshTunnels.Stop(id)
			sshTunnels.EnsureStarted(owner, *conn)
		}
	}

	if _, _, saveErr := saveSSHSandboxStatus(owner, id, next); saveErr != nil {
		log.Printf("[SSH_SANDBOX] event=recheck_refused connection=%s reason=save_failed", id)
		http.Error(w, `{"error":"Checked sandbox, but could not save its status.","reason":"save_failed"}`, http.StatusInternalServerError)
		return
	}

	logSSHSandboxState(id, next)
	desktopJSON(w, map[string]any{
		"connection_id": id,
		"sandbox":       next,
	})
}
