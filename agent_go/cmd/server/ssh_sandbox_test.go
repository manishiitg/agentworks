package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
)

func TestSSHSandboxStatusMappingAndFixCommand(t *testing.T) {
	if got := sshSandboxStatusFor("", "dev", "/home/dev"); got != nil {
		t.Fatalf("empty status = %+v, want nil", got)
	}
	for _, reason := range []string{"present", "installed", "not_restricted"} {
		got := sshSandboxStatusFor(reason, "dev", "/home/dev")
		if got == nil || got.Level != sshSandboxLevelFull || got.Reason != reason || got.FixCommand != "" {
			t.Fatalf("sshSandboxStatusFor(%q) = %+v, want full with empty fix_command", reason, got)
		}
	}
	for _, reason := range []string{"no_passwordless_sudo", "failed"} {
		got := sshSandboxStatusFor(reason, "dev", "/home/dev")
		if got == nil || got.Level != sshSandboxLevelReduced || got.Reason != reason {
			t.Fatalf("sshSandboxStatusFor(%q) = %+v, want reduced", reason, got)
		}
		if !strings.Contains(got.FixCommand, "/home/dev/.local/share/agentworks/bin/video-studio-landlock-runner") ||
			!strings.Contains(got.FixCommand, "/home/dev/.local/share/agentworks/bin/workspace-server") ||
			!strings.Contains(got.FixCommand, "/etc/apparmor.d/agentworks-ssh-userns-dev") ||
			!strings.Contains(got.FixCommand, "sudo apparmor_parser -r") {
			t.Fatalf("unexpected fix_command for %q: %s", reason, got.FixCommand)
		}
	}

	// Unsafe remote user or home path must fall back to dynamic $HOME / $(id -un) without shell injection.
	unsafe := sshSandboxStatusFor("no_passwordless_sudo", "dev;rm -rf /", "/home/dev'$(evil)")
	if unsafe == nil || strings.Contains(unsafe.FixCommand, "rm -rf") || strings.Contains(unsafe.FixCommand, "evil") {
		t.Fatalf("unsafe user/home leaked into fix_command: %+v", unsafe)
	}
	if !strings.Contains(unsafe.FixCommand, `$(id -un)`) || !strings.Contains(unsafe.FixCommand, `$HOME/.local/share/agentworks`) {
		t.Fatalf("fallback fix_command missing dynamic home/user: %s", unsafe.FixCommand)
	}

	// Both bootstrap and recheck scripts must emit SANDBOX_USERNS=not_restricted on unrestricted kernels
	// and match user-installed profiles via grep -Fq rather than brittle exact comment equality.
	for name, script := range map[string]string{
		"bootstrap": sshNormalConfigureAndStartScript,
		"recheck":   sshSandboxCheckScript,
	} {
		if !strings.Contains(script, "SANDBOX_USERNS=not_restricted") {
			t.Fatalf("%s script must emit SANDBOX_USERNS=not_restricted when userns is unrestricted", name)
		}
		if !strings.Contains(script, `grep -Fq "$BASE/bin/video-studio-landlock-runner"`) ||
			!strings.Contains(script, `grep -Fq "$BASE/bin/workspace-server"`) {
			t.Fatalf("%s script must detect AppArmor profile via grep -Fq for both binaries", name)
		}
	}
}

func TestSSHSandboxRecheckRouteAndLogging(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", stateRoot)
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	t.Setenv("AUTH_SECRET", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")

	oldSecret, oldHost, oldKey := desktopBootstrapSecret, desktopBootstrapHost, desktopSocketKey
	desktopBootstrapSecret, desktopBootstrapHost, desktopSocketKey = "desktop-secret", "127.0.0.1:18080", nil
	t.Cleanup(func() {
		desktopBootstrapSecret, desktopBootstrapHost, desktopSocketKey = oldSecret, oldHost, oldKey
	})

	owner := "default"
	sshID := sshConnectionID(owner, "dev@box.example.com", 22)
	sshSandboxLastLogged.Delete(sshID)
	t.Cleanup(func() { sshSandboxLastLogged.Delete(sshID) })
	serverID := "srv-company-1"
	initial := []desktopConnection{
		{
			ID:     sshID,
			Name:   "devbox",
			Kind:   desktopConnectionKindSSH,
			Server: sshTunnelOrigin(sshID),
			SSH: &desktopSSHConfig{
				Target:     "dev@box.example.com",
				Port:       22,
				RemoteUser: "dev",
				RemoteHome: "/home/dev",
				RemoteArch: "amd64",
				ServiceMgr: "systemd",
			},
			Sandbox: sshSandboxStatusFor("no_passwordless_sudo", "dev", "/home/dev"),
		},
		{
			ID:     serverID,
			Name:   "Example Server",
			Server: "https://agents.example.com",
		},
	}
	if err := writeDesktopConnections(owner, initial); err != nil {
		t.Fatalf("seed desktop connections: %v", err)
	}

	var logBuf bytes.Buffer
	oldWriter := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(oldWriter) })

	origRun := sshSandboxRunCommand
	origRestart := sshSandboxRestartService
	t.Cleanup(func() {
		sshSandboxRunCommand = origRun
		sshSandboxRestartService = origRestart
	})

	api := &StreamingAPI{}
	makeDesktopReq := func(method, target string) *http.Request {
		req := httptest.NewRequest(method, target, nil)
		req.Host = desktopBootstrapHost
		req.Header.Set("Authorization", "Bearer local-session")
		req.Header.Set("X-AgentWorks-Desktop", desktopBootstrapSecret)
		ctx := context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: owner, Username: owner})
		return req.WithContext(ctx)
	}

	// 1. Missing desktop proof is refused by desktopConnectionGate (403).
	unauthReq := httptest.NewRequest(http.MethodPost, "/api/desktop-connections/ssh/connections/"+sshID+"/sandbox-recheck", nil)
	unauthReq = mux.SetURLVars(unauthReq, map[string]string{"id": sshID})
	unauthRec := httptest.NewRecorder()
	api.handleSSHSandboxRecheck(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated recheck = %d, want 403", unauthRec.Code)
	}

	// 2. Unknown and non-SSH connections are refused with reason=not_found.
	for _, badID := range []string{"does-not-exist", serverID} {
		req := mux.SetURLVars(makeDesktopReq(http.MethodPost, "/api/desktop-connections/ssh/connections/"+badID+"/sandbox-recheck"), map[string]string{"id": badID})
		rec := httptest.NewRecorder()
		api.handleSSHSandboxRecheck(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("bad id %q = %d, want 404 (%s)", badID, rec.Code, rec.Body.String())
		}
		if !strings.Contains(logBuf.String(), "[SSH_SANDBOX] event=recheck_refused connection="+badID+" reason=not_found") {
			t.Fatalf("expected recheck_refused log for %q, got:\n%s", badID, logBuf.String())
		}
	}

	// 3. Unreachable SSH machine is refused with 502 and reason=unreachable.
	sshSandboxRunCommand = func(context.Context, sshEndpoint, io.Reader, ...string) (string, string, error) {
		return "", "ssh: connect to host box.example.com port 22: Operation timed out", errors.New("exit status 255")
	}
	restarts := 0
	sshSandboxRestartService = func(context.Context, sshEndpoint, bool) (linuxRemoteService, error) {
		restarts++
		return linuxRemoteService{Manager: "systemd"}, nil
	}
	{
		req := mux.SetURLVars(makeDesktopReq(http.MethodPost, "/api/desktop-connections/ssh/connections/"+sshID+"/sandbox-recheck"), map[string]string{"id": sshID})
		rec := httptest.NewRecorder()
		api.handleSSHSandboxRecheck(rec, req)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("unreachable recheck = %d, want 502 (%s)", rec.Code, rec.Body.String())
		}
		if !strings.Contains(logBuf.String(), "[SSH_SANDBOX] event=recheck_refused connection="+sshID+" reason=unreachable") {
			t.Fatalf("expected unreachable refusal log, got:\n%s", logBuf.String())
		}
		if restarts != 0 {
			t.Fatalf("unreachable recheck must not restart service, restarts=%d", restarts)
		}
	}

	// 4. Still reduced: returns reduced with fix_command, does NOT restart service, logs state once via logOnChange.
	sshSandboxRunCommand = func(context.Context, sshEndpoint, io.Reader, ...string) (string, string, error) {
		return "USER=dev\nHOME=/home/dev\nSANDBOX_USERNS=no_passwordless_sudo\n", "", nil
	}
	for i := 0; i < 2; i++ {
		req := mux.SetURLVars(makeDesktopReq(http.MethodPost, "/api/desktop-connections/ssh/connections/"+sshID+"/sandbox-recheck"), map[string]string{"id": sshID})
		rec := httptest.NewRecorder()
		api.handleSSHSandboxRecheck(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("still-reduced recheck #%d = %d (%s)", i, rec.Code, rec.Body.String())
		}
		var out struct {
			ConnectionID string           `json:"connection_id"`
			Sandbox      sshSandboxStatus `json:"sandbox"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode reply: %v", err)
		}
		if out.Sandbox.Level != sshSandboxLevelReduced || out.Sandbox.Reason != "no_passwordless_sudo" || out.Sandbox.FixCommand == "" {
			t.Fatalf("unexpected still-reduced reply: %+v", out)
		}
	}
	if restarts != 0 {
		t.Fatalf("still-reduced recheck must not restart service, restarts=%d", restarts)
	}
	reducedLine := "[SSH_SANDBOX] event=state connection=" + sshID + " level=reduced reason=no_passwordless_sudo"
	if count := strings.Count(logBuf.String(), reducedLine); count != 1 {
		t.Fatalf("expected exactly 1 deduplicated reduced state log line, got %d:\n%s", count, logBuf.String())
	}

	// 5. Rule installed manually -> transitions reduced -> full, restarts remote service once, persists full.
	sshSandboxRunCommand = func(context.Context, sshEndpoint, io.Reader, ...string) (string, string, error) {
		return "USER=dev\nHOME=/home/dev\nSANDBOX_USERNS=present\n", "", nil
	}
	{
		req := mux.SetURLVars(makeDesktopReq(http.MethodPost, "/api/desktop-connections/ssh/connections/"+sshID+"/sandbox-recheck"), map[string]string{"id": sshID})
		rec := httptest.NewRecorder()
		api.handleSSHSandboxRecheck(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("upgraded recheck = %d (%s)", rec.Code, rec.Body.String())
		}
		var out struct {
			Sandbox sshSandboxStatus `json:"sandbox"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode reply: %v", err)
		}
		if out.Sandbox.Level != sshSandboxLevelFull || out.Sandbox.Reason != "present" || out.Sandbox.FixCommand != "" {
			t.Fatalf("unexpected upgraded reply: %+v", out)
		}
		if restarts != 1 {
			t.Fatalf("transition reduced->full must restart remote service once, restarts=%d", restarts)
		}
	}
	fullLine := "[SSH_SANDBOX] event=state connection=" + sshID + " level=full reason=present"
	if count := strings.Count(logBuf.String(), fullLine); count != 1 {
		t.Fatalf("expected exactly 1 full state log line, got %d:\n%s", count, logBuf.String())
	}

	// 6. Verify persisted sandbox is saved on the connection record and subsequent recheck while already full does not restart.
	saved, err := readDesktopConnections(owner)
	if err != nil {
		t.Fatalf("read saved connections: %v", err)
	}
	found := false
	for _, c := range saved {
		if c.ID == sshID {
			found = true
			if c.Sandbox == nil || c.Sandbox.Level != sshSandboxLevelFull || c.Sandbox.Reason != "present" {
				t.Fatalf("persisted sandbox = %+v, want full/present", c.Sandbox)
			}
		}
	}
	if !found {
		t.Fatalf("saved SSH connection %s not found", sshID)
	}
	{
		req := mux.SetURLVars(makeDesktopReq(http.MethodPost, "/api/desktop-connections/ssh/connections/"+sshID+"/sandbox-recheck"), map[string]string{"id": sshID})
		rec := httptest.NewRecorder()
		api.handleSSHSandboxRecheck(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("already-full recheck = %d", rec.Code)
		}
		if restarts != 1 {
			t.Fatalf("already-full recheck must not restart service again, restarts=%d", restarts)
		}
	}
}

func TestDesktopOverviewIncludesSSHSandbox(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", stateRoot)
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	t.Setenv("AUTH_SECRET", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")

	oldSecret, oldHost, oldKey := desktopBootstrapSecret, desktopBootstrapHost, desktopSocketKey
	desktopBootstrapSecret, desktopBootstrapHost, desktopSocketKey = "desktop-secret", "127.0.0.1:18080", nil
	t.Cleanup(func() {
		desktopBootstrapSecret, desktopBootstrapHost, desktopSocketKey = oldSecret, oldHost, oldKey
	})

	owner := "default"
	sshID := sshConnectionID(owner, "dev@box.example.com", 22)
	if err := writeDesktopConnections(owner, []desktopConnection{{
		ID:     sshID,
		Name:   "devbox",
		Kind:   desktopConnectionKindSSH,
		Server: sshTunnelOrigin(sshID),
		SSH: &desktopSSHConfig{
			Target:     "dev@box.example.com",
			Port:       22,
			RemoteUser: "dev",
			RemoteHome: "/home/dev",
		},
		Sandbox: sshSandboxStatusFor("no_passwordless_sudo", "dev", "/home/dev"),
	}}); err != nil {
		t.Fatalf("seed ssh connection: %v", err)
	}

	// Ensure no live tunnel entry spawns real ssh during test: pre-register an offline entry.
	sshTunnels.mu.Lock()
	origEntry := sshTunnels.entries[sshID]
	closedReady := make(chan struct{})
	close(closedReady)
	sshTunnels.entries[sshID] = &sshTunnelEntry{
		id:      sshID,
		owner:   owner,
		state:   "offline",
		lastErr: "offline in test",
		readyCh: closedReady,
	}
	sshTunnels.mu.Unlock()
	t.Cleanup(func() {
		sshTunnels.mu.Lock()
		if origEntry != nil {
			sshTunnels.entries[sshID] = origEntry
		} else {
			delete(sshTunnels.entries, sshID)
		}
		sshTunnels.mu.Unlock()
	})

	var overviewLogs bytes.Buffer
	oldWriter := log.Writer()
	log.SetOutput(&overviewLogs)
	t.Cleanup(func() { log.SetOutput(oldWriter) })
	sshSandboxLastLogged.Delete(sshID)
	t.Cleanup(func() { sshSandboxLastLogged.Delete(sshID) })

	api := &StreamingAPI{}
	req := httptest.NewRequest(http.MethodGet, "/api/desktop-connections/overview", nil)
	req.Host = desktopBootstrapHost
	req.Header.Set("Authorization", "Bearer local-session")
	req.Header.Set("X-AgentWorks-Desktop", desktopBootstrapSecret)
	req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: owner, Username: owner}))
	rec := httptest.NewRecorder()
	api.handleDesktopOverview(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status = %d (%s)", rec.Code, rec.Body.String())
	}
	// Polled overview reads must stay quiet and not emit [SSH_SANDBOX] event=state lines.
	if strings.Contains(overviewLogs.String(), "[SSH_SANDBOX] event=state") {
		t.Fatalf("polled overview must not emit [SSH_SANDBOX] event=state:\n%s", overviewLogs.String())
	}
	var out struct {
		Places []overviewPlace `json:"places"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if len(out.Places) != 1 {
		t.Fatalf("places len = %d, want 1", len(out.Places))
	}
	p := out.Places[0]
	if p.ID != sshID || p.Name != "devbox" || p.Kind != desktopConnectionKindSSH || p.Target != "dev@box.example.com" {
		t.Fatalf("unexpected overview place: %+v", p)
	}
	if p.Sandbox == nil || p.Sandbox.Level != sshSandboxLevelReduced || p.Sandbox.Reason != "no_passwordless_sudo" || p.Sandbox.FixCommand == "" {
		t.Fatalf("unexpected overview sandbox: %+v", p.Sandbox)
	}
}
