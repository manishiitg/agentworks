package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	remoteMachineTransportSSH    = "ssh"
	remoteMachineTransportServer = "server"
	remoteMachineIDFilename      = "remote-machine-id"
)

var (
	remoteMachineIDMu       sync.Mutex
	remoteMachineIDCached   string
	remoteMachineIDRootUsed string
	remoteMachineIDPattern  = regexp.MustCompile(`^m-[0-9a-f]{16,64}$`)
	sshMachineIDProbed      sync.Map // connID -> true
)

func validRemoteMachineID(id string) bool {
	return remoteMachineIDPattern.MatchString(strings.TrimSpace(id))
}

func generateRemoteMachineID() (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "m-" + hex.EncodeToString(raw[:]), nil
}

// remoteMachineID returns this installation's canonical machine_id, minting and persisting
// a fresh random ID under the state root when none exists. Never hashes /etc/machine-id,
// so cloned cloud images (e.g. AWS AMIs) do not collide (#6756).
func remoteMachineID() string {
	root, err := workflowCLIStateRoot()
	if err != nil || strings.TrimSpace(root) == "" {
		return ""
	}
	remoteMachineIDMu.Lock()
	defer remoteMachineIDMu.Unlock()
	if remoteMachineIDCached != "" && remoteMachineIDRootUsed == root {
		return remoteMachineIDCached
	}
	file := filepath.Join(root, remoteMachineIDFilename)
	if data, err := os.ReadFile(file); err == nil {
		if id := strings.TrimSpace(string(data)); validRemoteMachineID(id) {
			remoteMachineIDCached = id
			remoteMachineIDRootUsed = root
			return id
		}
	}
	id, err := generateRemoteMachineID()
	if err != nil {
		return ""
	}
	if os.MkdirAll(root, 0o700) == nil {
		_ = os.WriteFile(file, []byte(id+"\n"), 0o600)
	}
	remoteMachineIDCached = id
	remoteMachineIDRootUsed = root
	return id
}

// mintRemoteMachineID always generates and persists a brand-new random machine_id.
// Called during headless machine join so boxes cloned from an existing disk image get
// distinct identities on the company server (#6756).
func mintRemoteMachineID() (string, error) {
	root, err := workflowCLIStateRoot()
	if err != nil || strings.TrimSpace(root) == "" {
		return "", fmt.Errorf("state root unavailable: %w", err)
	}
	id, err := generateRemoteMachineID()
	if err != nil {
		return "", err
	}
	remoteMachineIDMu.Lock()
	defer remoteMachineIDMu.Unlock()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(root, remoteMachineIDFilename), []byte(id+"\n"), 0o600); err != nil {
		return "", err
	}
	remoteMachineIDCached = id
	remoteMachineIDRootUsed = root
	return id, nil
}

func resetRemoteMachineIDCacheForTest() {
	remoteMachineIDMu.Lock()
	remoteMachineIDCached = ""
	remoteMachineIDRootUsed = ""
	remoteMachineIDMu.Unlock()
	sshMachineIDProbed.Range(func(k, _ any) bool {
		sshMachineIDProbed.Delete(k)
		return true
	})
}

// desktopConnectionTransport returns "ssh" or "server" for remote machine connections
// (Kind == "ssh"), and "" for ordinary company server connections (#6756).
func desktopConnectionTransport(c desktopConnection) string {
	if c.Kind != desktopConnectionKindSSH {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(c.Transport)) {
	case remoteMachineTransportServer:
		return remoteMachineTransportServer
	case remoteMachineTransportSSH:
		return remoteMachineTransportSSH
	default:
		if c.SSH == nil {
			return remoteMachineTransportServer
		}
		return remoteMachineTransportSSH
	}
}

// findDesktopConnectionByMachineID returns the index of a saved remote machine connection
// matching machineID, or -1 if none exists.
func findDesktopConnectionByMachineID(records []desktopConnection, machineID string) int {
	machineID = strings.TrimSpace(machineID)
	if machineID == "" {
		return -1
	}
	for i := range records {
		if records[i].Kind == desktopConnectionKindSSH && strings.TrimSpace(records[i].MachineID) == machineID {
			return i
		}
	}
	return -1
}

type sshRelayDeviceRef struct {
	ConnectionID  string
	RelayDeviceID string
}

func savedSSHRelayDevices(owner string) []sshRelayDeviceRef {
	if strings.TrimSpace(owner) == "" {
		return nil
	}
	desktopConnectionsMu.Lock()
	records, err := readDesktopConnections(owner)
	desktopConnectionsMu.Unlock()
	if err != nil {
		return nil
	}
	var out []sshRelayDeviceRef
	for _, c := range records {
		if c.Kind == desktopConnectionKindSSH && strings.TrimSpace(c.RelayDeviceID) != "" {
			out = append(out, sshRelayDeviceRef{
				ConnectionID:  c.ID,
				RelayDeviceID: strings.TrimSpace(c.RelayDeviceID),
			})
		}
	}
	return out
}

func matchSSHRelayDevice(refs []sshRelayDeviceRef, relayDeviceID string) string {
	relayDeviceID = strings.TrimSpace(relayDeviceID)
	if relayDeviceID == "" {
		return ""
	}
	for _, ref := range refs {
		if relayDeviceID == ref.RelayDeviceID || strings.HasSuffix(relayDeviceID, "."+ref.RelayDeviceID) {
			return ref.ConnectionID
		}
	}
	return ""
}

func persistSSHConnectionMachineID(owner, connID, machineID string) (bool, error) {
	return persistSSHConnectionIdentity(owner, connID, machineID, "")
}

func persistSSHConnectionIdentity(owner, connID, machineID, relayDeviceID string) (bool, error) {
	if owner == "" || connID == "" {
		return false, nil
	}
	machineID = strings.TrimSpace(machineID)
	if !validRemoteMachineID(machineID) {
		machineID = ""
	}
	relayDeviceID = strings.TrimSpace(relayDeviceID)
	if machineID == "" && relayDeviceID == "" {
		return false, nil
	}
	desktopConnectionsMu.Lock()
	defer desktopConnectionsMu.Unlock()
	records, err := readDesktopConnections(owner)
	if err != nil {
		return false, err
	}
	changed := false
	for i := range records {
		if records[i].ID == connID && records[i].Kind == desktopConnectionKindSSH {
			if machineID != "" && records[i].MachineID != machineID {
				records[i].MachineID = machineID
				changed = true
			}
			if relayDeviceID != "" && records[i].RelayDeviceID != relayDeviceID {
				records[i].RelayDeviceID = relayDeviceID
				changed = true
			}
			break
		}
	}
	if !changed {
		return false, nil
	}
	return true, writeDesktopConnections(owner, records)
}

// syncSSHMachineIDIfMissing reads machine_id and device_id once over a ready SSH Unix socket and
// persists them on the Mac's desktopConnection so SSH and server-relay routes share one canonical
// identity (#6756) and duplicate server relay twins can be skipped (#7236).
func syncSSHMachineIDIfMissing(owner, connID, localSock, token string) {
	if owner == "" || connID == "" || localSock == "" || token == "" {
		return
	}
	if _, already := sshMachineIDProbed.LoadOrStore(connID, true); already {
		return
	}
	desktopConnectionsMu.Lock()
	records, err := readDesktopConnections(owner)
	desktopConnectionsMu.Unlock()
	if err != nil {
		return
	}
	found := false
	needMachineID := true
	needRelayDeviceID := true
	for _, c := range records {
		if c.ID == connID && c.Kind == desktopConnectionKindSSH {
			found = true
			needMachineID = !validRemoteMachineID(c.MachineID)
			needRelayDeviceID = strings.TrimSpace(c.RelayDeviceID) == ""
			break
		}
	}
	if !found || (!needMachineID && !needRelayDeviceID) {
		return
	}
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", localSock)
			},
		},
	}
	var machineID, deviceID string
	if req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://unix/api/machine/health", nil); err == nil {
		req.Header.Set("Authorization", "Bearer "+token)
		if resp, err := client.Do(req); err == nil {
			if resp.StatusCode == http.StatusOK {
				var health struct {
					MachineID string `json:"machine_id"`
					DeviceID  string `json:"device_id"`
				}
				if json.NewDecoder(resp.Body).Decode(&health) == nil {
					machineID = strings.TrimSpace(health.MachineID)
					deviceID = strings.TrimSpace(health.DeviceID)
				}
			}
			resp.Body.Close()
		}
	}
	// Older SSH machine binaries expose device_id on GET /api/desktop-connections before /api/machine/health includes it.
	if needRelayDeviceID && deviceID == "" {
		if req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://unix/api/desktop-connections", nil); err == nil {
			req.Header.Set("Authorization", "Bearer "+token)
			if resp, err := client.Do(req); err == nil {
				if resp.StatusCode == http.StatusOK {
					var payload struct {
						MachineID string `json:"machine_id"`
						DeviceID  string `json:"device_id"`
					}
					if json.NewDecoder(resp.Body).Decode(&payload) == nil {
						if machineID == "" {
							machineID = strings.TrimSpace(payload.MachineID)
						}
						deviceID = strings.TrimSpace(payload.DeviceID)
					}
				}
				resp.Body.Close()
			}
		}
	}
	if changed, err := persistSSHConnectionIdentity(owner, connID, machineID, deviceID); err == nil && changed {
		invalidateSSHLinkMigrationCache(connID)
		log.Printf("[REMOTE_MACHINE] event=machine_id_synced connection=%s machine=%s device=%s", connID, machineID, deviceID)
	}
}
