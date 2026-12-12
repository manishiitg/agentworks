package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestRemoteMachineIDAndTransportContract(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	resetRemoteMachineIDCacheForTest()
	t.Cleanup(resetRemoteMachineIDCacheForTest)

	// 1. remoteMachineID mints once and persists across calls; mintRemoteMachineID rotates cleanly (cloned AMI safety).
	id1 := remoteMachineID()
	if !validRemoteMachineID(id1) {
		t.Fatalf("invalid remoteMachineID %q", id1)
	}
	if id2 := remoteMachineID(); id2 != id1 {
		t.Fatalf("remoteMachineID not stable: %q != %q", id2, id1)
	}
	fresh, err := mintRemoteMachineID()
	if err != nil || !validRemoteMachineID(fresh) || fresh == id1 {
		t.Fatalf("mintRemoteMachineID failed: fresh=%q prev=%q err=%v", fresh, id1, err)
	}
	if got := remoteMachineID(); got != fresh {
		t.Fatalf("remoteMachineID after mint = %q, want %q", got, fresh)
	}

	// 2. desktopConnectionTransport defaults legacy SSH records to "ssh", server-relay records to "server", and ordinary servers to "".
	legacySSH := desktopConnection{ID: "c1", Name: "devbox", Kind: desktopConnectionKindSSH, SSH: &desktopSSHConfig{Target: "dev@example.com"}}
	if got := desktopConnectionTransport(legacySSH); got != remoteMachineTransportSSH {
		t.Fatalf("legacy SSH transport = %q, want ssh", got)
	}
	serverRelay := desktopConnection{ID: "c2", Name: "awsbox", Kind: desktopConnectionKindSSH, MachineID: fresh, Transport: remoteMachineTransportServer, RelayServerID: "srv-1"}
	if got := desktopConnectionTransport(serverRelay); got != remoteMachineTransportServer {
		t.Fatalf("server relay transport = %q, want server", got)
	}
	companySrv := desktopConnection{ID: "srv-1", Name: "Example Corp", Server: "https://example.com"}
	if got := desktopConnectionTransport(companySrv); got != "" {
		t.Fatalf("company server transport = %q, want empty", got)
	}

	// 3. findDesktopConnectionByMachineID matches canonical machine_id across local connection_ids.
	records := []desktopConnection{companySrv, legacySSH, serverRelay}
	if idx := findDesktopConnectionByMachineID(records, fresh); idx != 2 {
		t.Fatalf("findDesktopConnectionByMachineID = %d, want 2", idx)
	}
	if idx := findDesktopConnectionByMachineID(records, "m-000000000000000000000000"); idx != -1 {
		t.Fatalf("findDesktopConnectionByMachineID unknown = %d, want -1", idx)
	}

	// 4. syncSSHMachineIDIfMissing reads machine_id over the Unix socket and persists it on the Mac's connection record.
	if err := writeDesktopConnections("default", []desktopConnection{legacySSH, serverRelay}); err != nil {
		t.Fatalf("writeDesktopConnections: %v", err)
	}
	sockPath := filepath.Join(t.TempDir(), "remote.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()
	wantID := "m-112233445566778899aabbcc"
	mux := http.NewServeMux()
	mux.HandleFunc("/api/machine/health", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer unix-jwt" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(sshMachineHealth{MachineID: wantID})
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	syncSSHMachineIDIfMissing("default", "c1", sockPath, "unix-jwt")
	updated, err := readDesktopConnections("default")
	if err != nil {
		t.Fatalf("readDesktopConnections: %v", err)
	}
	if idx := findDesktopConnectionByMachineID(updated, wantID); idx != 0 {
		t.Fatalf("expected c1 backfilled with machine_id %s, records=%+v", wantID, updated)
	}

	// 5. GET /api/desktop-connections exposes machine_id and normalized transport ("ssh" and "server") without crashing on SSH==nil.
	oldBootstrapHost := desktopBootstrapHost
	desktopBootstrapHost = ""
	t.Cleanup(func() {
		desktopBootstrapHost = oldBootstrapHost
		sshTunnels.Stop("c1")
	})

	api := &StreamingAPI{}
	req := httptest.NewRequest(http.MethodGet, "/api/desktop-connections", nil)
	req.Header.Set("Authorization", "Bearer unix-session-jwt")
	req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: "default", Username: "default"}))
	req = req.WithContext(context.WithValue(req.Context(), unixSocketRequestContextKey{}, true))
	rec := httptest.NewRecorder()
	api.handleDesktopConnections(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/desktop-connections status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		MachineID   string              `json:"machine_id"`
		Connections []desktopConnection `json:"connections"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if payload.MachineID != fresh {
		t.Fatalf("response machine_id = %q, want %q", payload.MachineID, fresh)
	}
	if len(payload.Connections) != 2 {
		t.Fatalf("connections count = %d, want 2", len(payload.Connections))
	}
	if payload.Connections[0].Transport != remoteMachineTransportSSH || payload.Connections[0].MachineID != wantID {
		t.Fatalf("conn[0] = %+v, want transport=ssh machine_id=%s", payload.Connections[0], wantID)
	}
	if payload.Connections[1].Transport != remoteMachineTransportServer || payload.Connections[1].MachineID != fresh || payload.Connections[1].RelayServerID != "srv-1" {
		t.Fatalf("conn[1] = %+v, want transport=server machine_id=%s relay_server_id=srv-1", payload.Connections[1], fresh)
	}
}

func TestSyncSSHMachineIDFallsBackToDesktopConnectionsDeviceID(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	resetRemoteMachineIDCacheForTest()
	t.Cleanup(resetRemoteMachineIDCacheForTest)

	sshConn := desktopConnection{ID: "ssh-1", Name: "devbox", Kind: desktopConnectionKindSSH, SSH: &desktopSSHConfig{Target: "dev@example.com"}}
	if err := writeDesktopConnections("default", []desktopConnection{sshConn}); err != nil {
		t.Fatalf("writeDesktopConnections: %v", err)
	}
	sockPath := filepath.Join(t.TempDir(), "legacy-remote.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()
	wantMachineID := "m-aabbccddeeff001122334455"
	wantDeviceID := "legacy-linux-device-99"
	mux := http.NewServeMux()
	mux.HandleFunc("/api/machine/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"machine_id": wantMachineID})
	})
	mux.HandleFunc("/api/desktop-connections", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"device_id": wantDeviceID, "machine_id": wantMachineID})
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	syncSSHMachineIDIfMissing("default", "ssh-1", sockPath, "unix-jwt")
	updated, err := readDesktopConnections("default")
	if err != nil {
		t.Fatalf("readDesktopConnections: %v", err)
	}
	if len(updated) != 1 || updated[0].MachineID != wantMachineID || updated[0].RelayDeviceID != wantDeviceID {
		t.Fatalf("expected machine_id=%q relay_device_id=%q, got %+v", wantMachineID, wantDeviceID, updated)
	}
}
