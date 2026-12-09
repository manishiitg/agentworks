package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/mux"
)

func TestSSHMachineHealthParsersAndLogRedaction(t *testing.T) {
	idle, total, ok := parseProcCPUStat("cpu  100 10 50 800 40 0 0 0 0 0\ncpu0 50 5 25 400 20 0 0 0 0 0\n")
	if !ok || idle != 840 || total != 1000 {
		t.Fatalf("parseProcCPUStat = (%d, %d, %v), want (840, 1000, true)", idle, total, ok)
	}

	memRaw := "MemTotal:       16000000 kB\nMemFree:         2000000 kB\nMemAvailable:   12000000 kB\n"
	used, tot, ok := parseProcMeminfo(memRaw)
	if !ok || used != 4000000*1024 || tot != 16000000*1024 {
		t.Fatalf("parseProcMeminfo = (%d, %d, %v)", used, tot, ok)
	}

	if up := parseProcUptime("367200.42 123456.78\n"); up != 367200 {
		t.Fatalf("parseProcUptime = %d, want 367200", up)
	}

	dir := t.TempDir()
	sample := "line1 Bearer eyJhbGciOiJIUzI1NiJ9.secret\nline2 token=abc123def\nline3 SECRET_GITHUB_TOKEN=ghp_supersecret\nline4 ok\n"
	if err := os.WriteFile(filepath.Join(dir, "agent.log"), []byte(sample), 0600); err != nil {
		t.Fatalf("write agent.log: %v", err)
	}
	tail, err := readSSHLogTail(dir, "agent", 3)
	if err != nil {
		t.Fatalf("readSSHLogTail: %v", err)
	}
	if strings.Contains(tail, "eyJhbGciOiJIUzI1NiJ9") || strings.Contains(tail, "abc123def") || strings.Contains(tail, "ghp_supersecret") {
		t.Fatalf("secrets leaked in log tail:\n%s", tail)
	}
	if !strings.Contains(tail, "[REDACTED]") || !strings.Contains(tail, "line4 ok") {
		t.Fatalf("unexpected log tail:\n%s", tail)
	}
	// Path traversal or unknown service must be refused.
	if _, err := readSSHLogTail(dir, "../env", 50); err == nil {
		t.Fatal("expected error for invalid log service ../env")
	}
}

func TestSSHMachineRestartRouteAndLogging(t *testing.T) {
	desktopTestEnvironment(t)
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")

	owner := "owner"
	sshID := sshConnectionID(owner, "dev@box.example.com", 22)
	if err := writeDesktopConnections(owner, []desktopConnection{
		{
			ID:     sshID,
			Name:   "devbox",
			Kind:   desktopConnectionKindSSH,
			Server: sshTunnelOrigin(sshID),
			SSH:    &desktopSSHConfig{Target: "dev@box.example.com", Port: 22, RemoteUser: "dev", RemoteHome: "/home/dev"},
		},
		{
			ID:     "srv-online-1",
			Name:   "Online",
			Server: "https://agents.example.com",
		},
	}); err != nil {
		t.Fatalf("writeDesktopConnections: %v", err)
	}

	var logBuf bytes.Buffer
	oldOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(oldOut) })

	origRestart := sshMachineRestartService
	t.Cleanup(func() { sshMachineRestartService = origRestart })

	api := &StreamingAPI{}

	// 1. Unauthenticated request is refused (403).
	unauth := mux.SetURLVars(httptest.NewRequest(http.MethodPost, "/api/desktop-connections/ssh/connections/"+sshID+"/restart", nil), map[string]string{"id": sshID})
	unauthRec := httptest.NewRecorder()
	api.handleSSHMachineRestart(unauthRec, unauth)
	if unauthRec.Code != http.StatusForbidden {
		t.Fatalf("unauth restart = %d, want 403", unauthRec.Code)
	}

	// 2. Unknown / non-SSH ID is refused with reason=not_found.
	for _, bad := range []string{"missing", "srv-online-1"} {
		req := mux.SetURLVars(desktopTestRequest(http.MethodPost, "/api/desktop-connections/ssh/connections/"+bad+"/restart", "", owner), map[string]string{"id": bad})
		rec := httptest.NewRecorder()
		api.handleSSHMachineRestart(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("bad id %q = %d, want 404", bad, rec.Code)
		}
		if !strings.Contains(logBuf.String(), "[SSH_MACHINE] event=restart_refused connection="+bad+" reason=not_found") {
			t.Fatalf("missing not_found log for %q:\n%s", bad, logBuf.String())
		}
	}

	// 3. SSH restart failure returns 502 with reason=ssh_failed.
	sshMachineRestartService = func(context.Context, sshEndpoint, bool) (linuxRemoteService, error) {
		return linuxRemoteService{}, errors.New("connection refused")
	}
	{
		req := mux.SetURLVars(desktopTestRequest(http.MethodPost, "/api/desktop-connections/ssh/connections/"+sshID+"/restart", "", owner), map[string]string{"id": sshID})
		rec := httptest.NewRecorder()
		api.handleSSHMachineRestart(rec, req)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("failed restart = %d, want 502 (%s)", rec.Code, rec.Body.String())
		}
		if !strings.Contains(logBuf.String(), "[SSH_MACHINE] event=restart_refused connection="+sshID+" reason=ssh_failed") {
			t.Fatalf("missing ssh_failed log:\n%s", logBuf.String())
		}
	}

	// 4. Successful restart returns 200 and logs event=service_restarted.
	sshMachineRestartService = func(_ context.Context, _ sshEndpoint, restart bool) (linuxRemoteService, error) {
		if !restart {
			t.Error("expected restart=true")
		}
		return linuxRemoteService{Manager: "systemd", SurvivesReboot: true, SandboxUserns: "present"}, nil
	}
	{
		req := mux.SetURLVars(desktopTestRequest(http.MethodPost, "/api/desktop-connections/ssh/connections/"+sshID+"/restart", "", owner), map[string]string{"id": sshID})
		rec := httptest.NewRecorder()
		api.handleSSHMachineRestart(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("ok restart = %d (%s)", rec.Code, rec.Body.String())
		}
		var out struct {
			OK             bool   `json:"ok"`
			ServiceMgr     string `json:"service_mgr"`
			SurvivesReboot bool   `json:"survives_reboot"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || !out.OK || out.ServiceMgr != "systemd" || !out.SurvivesReboot {
			t.Fatalf("unexpected restart reply: %+v (%v)", out, err)
		}
		if !strings.Contains(logBuf.String(), "[SSH_MACHINE] event=service_restarted connection="+sshID) {
			t.Fatalf("missing service_restarted log:\n%s", logBuf.String())
		}
	}
}
