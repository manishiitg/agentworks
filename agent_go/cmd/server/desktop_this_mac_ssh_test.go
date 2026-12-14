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
	"time"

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

// #8114: the CLI and desktop used different IDs for the same Mac. A second
// laptop with the same hostname must keep its own folder selection.
func TestThisMacReconnectsAndRepairsOnlyOwnCLISelection(t *testing.T) {
	desktopTestEnvironment(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	config, err := agentworksclient.DefaultConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(config), "computer-id"), []byte("laptop-11111111"), 0600); err != nil {
		t.Fatal(err)
	}
	const owner, id = "owner", "test-server-8114"
	writes := make(chan crewLaptopSettings, 2)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/external/v1/devices/connect":
			// Hold the socket probe so its retry loop cannot overwrite the
			// simulated online state during the settings round trip.
			<-release
		case "/api/auth/access-tokens":
			var in struct{ Scopes []string }
			if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Scopes) != 1 || in.Scopes[0] != "devices:connect" {
				t.Error("unexpected device scope")
			}
			json.NewEncoder(w).Encode(map[string]string{"token": "test-device"})
		case "/api/agent-profiles/work/projects/same/laptop", "/api/agent-profiles/work/projects/other/laptop":
			if r.Method == http.MethodPut {
				var settings crewLaptopSettings
				if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
					t.Error(err)
				}
				writes <- settings
				json.NewEncoder(w).Encode(settings)
				return
			}
			device := "laptop-11111111"
			if r.URL.Path == "/api/agent-profiles/work/projects/other/laptop" {
				device = "laptop-22222222"
			}
			json.NewEncoder(w).Encode(map[string]any{"device_id": device, "commands": true, "folders": []map[string]string{{"id": "src", "path": "/project", "access": "write"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer close(release)
	if err := writeDesktopConnections(owner, []desktopConnection{{ID: id, Server: srv.URL, Token: "test-login", User: UserInfo{ID: owner}}}); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{}
	api.reconnectSavedThisMacConnections(owner)
	defer stopThisMac(id)
	c, err := desktopConnectionFor(owner, id)
	if err != nil || c.DeviceToken == "" {
		t.Fatal("startup did not save the computer connection")
	}
	setThisMacStatus(id, "online")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, project := range []string{"other", "same"} {
		linked, err := api.linkThisMacDownloads(ctx, owner, id, project)
		if err != nil || linked != (project == "same") {
			t.Fatalf("%s: linked=%t err=%v", project, linked, err)
		}
	}
	if len(writes) != 1 {
		t.Fatal("expected one device change")
	}
	got := <-writes
	device, err := thisMacDeviceID()
	if err != nil || got.DeviceID != device || !got.Commands || len(got.Folders) != 1 || got.Folders[0].ID != "src" || got.Folders[0].Path != "/project" || got.Folders[0].Access != "write" {
		t.Fatal("did not preserve existing folder and command selection")
	}
}
