package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
)

func TestThisMacSkipsSSHConnectionsAndClearsStaleDeviceToken(t *testing.T) {
	desktopTestEnvironment(t)
	// Ensure ~/Downloads exists so linkThisMacDownloads reaches the connection check.
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "Downloads"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)

	const owner = "owner"
	const sshConnID = "ssh-box-1"
	sshConn := desktopConnection{
		ID:          sshConnID,
		Kind:        desktopConnectionKindSSH,
		Name:        "devbox",
		Server:      sshTunnelOrigin(sshConnID),
		DeviceToken: "stale-device-token",
		SSH:         &desktopSSHConfig{Target: "dev@example.com"},
	}
	if err := writeDesktopConnections(owner, []desktopConnection{sshConn}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopThisMac(sshConnID) })

	// ValidateServer must keep refusing non-loopback HTTP (including ssh-*.agentworks.invalid).
	if _, err := agentworksclient.ValidateServer(sshConn.Server); err == nil {
		t.Fatalf("ValidateServer unexpectedly allowed internal SSH tunnel URL %q", sshConn.Server)
	}

	api := &StreamingAPI{}

	// 1. linkThisMacDownloads skips SSH connections immediately without minting a token or waiting.
	linked, err := api.linkThisMacDownloads(context.Background(), owner, sshConnID, "proj-ssh")
	if err != nil || linked {
		t.Fatalf("linkThisMacDownloads(ssh) = (%v, %v), want (false, nil)", linked, err)
	}
	if status := thisMacStatus(sshConnID); status != "" {
		t.Fatalf("thisMacStatus after linkThisMacDownloads = %q, want empty", status)
	}

	// 2. ensureThisMac refuses SSH connections cleanly without starting runThisMac.
	if _, err := api.ensureThisMac(context.Background(), owner, sshConnID); !errors.Is(err, errThisMacUnsupportedSSH) {
		t.Fatalf("ensureThisMac(ssh) err = %v, want errThisMacUnsupportedSSH", err)
	}
	if status := thisMacStatus(sshConnID); status != "" {
		t.Fatalf("thisMacStatus after ensureThisMac = %q, want empty", status)
	}

	// 3. handleThisMac POST returns 400; GET returns 200 not_connected.
	postReq := desktopTestRequest(http.MethodPost, "/api/desktop-connections/"+sshConnID+"/this-mac", "", owner)
	postReq = mux.SetURLVars(postReq, map[string]string{"connection": sshConnID})
	postRec := httptest.NewRecorder()
	api.handleThisMac(postRec, postReq)
	if postRec.Code != http.StatusBadRequest {
		t.Fatalf("POST /this-mac for SSH = %d (%s), want 400", postRec.Code, postRec.Body.String())
	}

	getReq := desktopTestRequest(http.MethodGet, "/api/desktop-connections/"+sshConnID+"/this-mac", "", owner)
	getReq = mux.SetURLVars(getReq, map[string]string{"connection": sshConnID})
	getRec := httptest.NewRecorder()
	api.handleThisMac(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /this-mac for SSH = %d (%s), want 200", getRec.Code, getRec.Body.String())
	}
	var getOut map[string]string
	if err := json.Unmarshal(getRec.Body.Bytes(), &getOut); err != nil {
		t.Fatal(err)
	}
	if getOut["status"] != "not_connected" {
		t.Fatalf("GET /this-mac status = %q, want not_connected", getOut["status"])
	}

	// 4. Startup reconnection skips SSH connections and clears any stale DeviceToken on disk.
	api.reconnectSavedThisMacConnections(owner)
	if status := thisMacStatus(sshConnID); status != "" {
		t.Fatalf("thisMacStatus after reconnect = %q, want empty", status)
	}
	reloaded, err := desktopConnectionFor(owner, sshConnID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.DeviceToken != "" {
		t.Fatalf("stale DeviceToken on SSH connection was not cleared: %q", reloaded.DeviceToken)
	}
}
