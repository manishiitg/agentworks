package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
)

type sshMachineHealth struct {
	MachineID       string `json:"machine_id,omitempty"`
	DeviceID        string `json:"device_id,omitempty"`
	CPUPercent      int    `json:"cpu_percent"`
	MemUsedBytes    uint64 `json:"mem_used_bytes"`
	MemTotalBytes   uint64 `json:"mem_total_bytes"`
	DiskUsedPercent int    `json:"disk_used_percent"`
	DiskFreeBytes   uint64 `json:"disk_free_bytes"`
	DiskTotalBytes  uint64 `json:"disk_total_bytes"`
	ActiveChats     int    `json:"active_chats"`
	ServiceMgr      string `json:"service_mgr,omitempty"`
	UptimeSeconds   int64  `json:"uptime_seconds"`
	Version         string `json:"version,omitempty"`
}

var (
	procCPUMu        sync.Mutex
	procCPULastIdle  uint64
	procCPULastTotal uint64
	procCPUHasPrev   bool
)

func parseProcCPUStat(raw string) (idle, total uint64, ok bool) {
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			return 0, 0, false
		}
		var sum uint64
		vals := make([]uint64, 0, len(fields)-1)
		for _, f := range fields[1:] {
			v, err := strconv.ParseUint(f, 10, 64)
			if err != nil {
				return 0, 0, false
			}
			vals = append(vals, v)
			sum += v
		}
		idleVal := vals[3]
		if len(vals) > 4 {
			idleVal += vals[4] // iowait
		}
		return idleVal, sum, true
	}
	return 0, 0, false
}

func sampleLinuxCPUPercent() int {
	if runtime.GOOS != "linux" {
		return 0
	}
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	idle, total, ok := parseProcCPUStat(string(raw))
	if !ok {
		return 0
	}
	procCPUMu.Lock()
	defer procCPUMu.Unlock()
	if !procCPUHasPrev || total <= procCPULastTotal {
		// Short 100ms sample on first request so the initial meter shows real CPU load.
		time.Sleep(100 * time.Millisecond)
		raw2, err2 := os.ReadFile("/proc/stat")
		if err2 != nil {
			procCPULastIdle, procCPULastTotal, procCPUHasPrev = idle, total, true
			return 0
		}
		idle2, total2, ok2 := parseProcCPUStat(string(raw2))
		procCPULastIdle, procCPULastTotal, procCPUHasPrev = idle2, total2, ok2
		if !ok2 || total2 <= total {
			return 0
		}
		dTotal := float64(total2 - total)
		dIdle := float64(idle2 - idle)
		pct := int(math.Round((1.0 - dIdle/dTotal) * 100.0))
		return clampPercent(pct)
	}
	dTotal := float64(total - procCPULastTotal)
	dIdle := float64(idle - procCPULastIdle)
	procCPULastIdle, procCPULastTotal = idle, total
	pct := int(math.Round((1.0 - dIdle/dTotal) * 100.0))
	return clampPercent(pct)
}

func clampPercent(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func parseProcMeminfo(raw string) (usedBytes, totalBytes uint64, ok bool) {
	var totalKB, availKB, freeKB, buffersKB, cachedKB uint64
	var hasTotal, hasAvail bool
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			totalKB, hasTotal = v, true
		case "MemAvailable:":
			availKB, hasAvail = v, true
		case "MemFree:":
			freeKB = v
		case "Buffers:":
			buffersKB = v
		case "Cached:":
			cachedKB = v
		}
	}
	if !hasTotal || totalKB == 0 {
		return 0, 0, false
	}
	if !hasAvail {
		availKB = freeKB + buffersKB + cachedKB
	}
	if availKB > totalKB {
		availKB = totalKB
	}
	return (totalKB - availKB) * 1024, totalKB * 1024, true
}

func parseProcUptime(raw string) int64 {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return 0
	}
	sec, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || sec < 0 {
		return 0
	}
	return int64(sec)
}

func (api *StreamingAPI) collectMachineHealth() sshMachineHealth {
	var procs []machineProcess
	if runtime.GOOS == "darwin" {
		procs, _ = readMachineProcesses()
	}
	return api.collectMachineHealthWith(procs)
}

// collectMachineHealthWith takes one ps snapshot (darwin only) so the This Mac view reads processes once (#8617).
func (api *StreamingAPI) collectMachineHealthWith(procs []machineProcess) sshMachineHealth {
	h := sshMachineHealth{
		MachineID: remoteMachineID(),
		DeviceID:  desktopMachineID(),
		Version:   strings.TrimSpace(os.Getenv("AGENTWORKS_APP_VERSION")),
	}
	if api != nil {
		api.activeSessionsMux.RLock()
		h.ActiveChats = len(api.activeSessions)
		api.activeSessionsMux.RUnlock()
	}
	if runtime.GOOS == "linux" {
		h.CPUPercent = sampleLinuxCPUPercent()
		if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
			if used, total, ok := parseProcMeminfo(string(raw)); ok {
				h.MemUsedBytes = used
				h.MemTotalBytes = total
			}
		}
		if raw, err := os.ReadFile("/proc/uptime"); err == nil {
			h.UptimeSeconds = parseProcUptime(string(raw))
		}
		if os.Getenv("INVOCATION_ID") != "" {
			h.ServiceMgr = "systemd"
		} else if os.Getenv("TMUX") != "" {
			h.ServiceMgr = "tmux"
		}
	} else if runtime.GOOS == "darwin" {
		fillDarwinMachineHealth(&h, procs)
	}
	diskPath := "/"
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		diskPath = home
	}
	if used, free, total, ok := machineDiskUsage(diskPath); ok && total > 0 {
		h.DiskFreeBytes = free
		h.DiskTotalBytes = total
		h.DiskUsedPercent = clampPercent(int(math.Round((float64(used) / float64(total)) * 100.0)))
	}
	if h.Version == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if raw, err := os.ReadFile(filepath.Join(home, ".local", "share", "agentworks", "VERSION")); err == nil {
				h.Version = strings.TrimSpace(strings.Split(string(raw), "\n")[0])
			}
		}
	}
	return h
}

// GET /api/machine/health — returns live CPU, memory, disk, active chat count, and version on a personal SSH machine.
func (api *StreamingAPI) handleMachineHealth(w http.ResponseWriter, r *http.Request) {
	if !IsLocalMode() || IsMultiUserMode() {
		http.Error(w, `{"error":"Machine health is only available on personal machines."}`, http.StatusForbidden)
		return
	}
	desktopJSON(w, api.collectMachineHealth())
}

var sshLogRedactPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._~+/=-]+`),
	regexp.MustCompile(`(?i)((?:access_token|refresh_token|auth_secret|api_key|token|password|secret)\s*[=:]\s*)[^\s,"'&]+`),
	regexp.MustCompile(`(SECRET_[A-Z0-9_]+\s*=\s*)[^\s,"']+`),
}

func redactSSHLogLines(text string) string {
	out := text
	for _, re := range sshLogRedactPatterns {
		out = re.ReplaceAllString(out, `${1}[REDACTED]`)
	}
	return out
}

func sshLogDirForMachine() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".local", "share", "agentworks", "logs")
	}
	return ""
}

func readSSHLogTail(logDir, service string, maxLines int) (string, error) {
	var fileName string
	switch strings.TrimSpace(service) {
	case "", "agent":
		fileName = "agent.log"
	case "workspace":
		fileName = "workspace.log"
	case "vault":
		fileName = "vault.log"
	default:
		return "", fmt.Errorf("unsupported log service %q", service)
	}
	if maxLines <= 0 {
		maxLines = 120
	}
	if maxLines > 300 {
		maxLines = 300
	}
	path := filepath.Join(logDir, fileName)
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	const maxBytes int64 = 64 * 1024
	start := info.Size() - maxBytes
	if start < 0 {
		start = 0
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return "", err
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return "", err
	}
	text := string(raw)
	if start > 0 {
		// Drop partial first line when seeking mid-file.
		if idx := strings.IndexByte(text, '\n'); idx >= 0 {
			text = text[idx+1:]
		}
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return redactSSHLogLines(strings.Join(lines, "\n")), nil
}

// GET /api/machine/logs?service=agent|workspace|vault&lines=120
func (api *StreamingAPI) handleMachineLogs(w http.ResponseWriter, r *http.Request) {
	if !IsLocalMode() || IsMultiUserMode() {
		http.Error(w, `{"error":"Machine logs are only available on personal machines."}`, http.StatusForbidden)
		return
	}
	service := strings.TrimSpace(r.URL.Query().Get("service"))
	if service == "" {
		service = "agent"
	}
	lines := 120
	if raw := strings.TrimSpace(r.URL.Query().Get("lines")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			lines = n
		}
	}
	logDir := sshLogDirForMachine()
	if logDir == "" {
		http.Error(w, `{"error":"Log folder not found."}`, http.StatusNotFound)
		return
	}
	text, err := readSSHLogTail(logDir, service, lines)
	if err != nil {
		if os.IsNotExist(err) {
			desktopJSON(w, map[string]any{"service": service, "lines": 0, "text": ""})
			return
		}
		http.Error(w, `{"error":"Could not read that log file."}`, http.StatusBadRequest)
		return
	}
	lineCount := 0
	if text != "" {
		lineCount = strings.Count(text, "\n") + 1
	}
	desktopJSON(w, map[string]any{
		"service": service,
		"lines":   lineCount,
		"text":    text,
	})
}

// Test hook; production uses startLinuxRemoteService directly.
var sshMachineRestartService = startLinuxRemoteService

// POST /api/desktop-connections/ssh/connections/{id}/restart
// Restarts the remote AgentWorks background service on a saved SSH machine and cycles its tunnel.
func (api *StreamingAPI) handleSSHMachineRestart(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	owner := GetUserFromContext(r.Context()).UserID
	id := strings.TrimSpace(mux.Vars(r)["id"])

	desktopConnectionsMu.Lock()
	records, readErr := readDesktopConnections(owner)
	desktopConnectionsMu.Unlock()
	if readErr != nil {
		log.Printf("[SSH_MACHINE] event=restart_refused connection=%s reason=read_failed", id)
		http.Error(w, `{"error":"Could not read saved connections.","reason":"read_failed"}`, http.StatusInternalServerError)
		return
	}
	var conn *desktopConnection
	for i := range records {
		if records[i].ID == id && records[i].Kind == desktopConnectionKindSSH {
			c := records[i]
			conn = &c
			break
		}
	}
	if conn == nil {
		log.Printf("[SSH_MACHINE] event=restart_refused connection=%s reason=not_found", id)
		http.Error(w, `{"error":"This SSH machine isn't saved on this Mac.","reason":"not_found"}`, http.StatusNotFound)
		return
	}
	if srvConn, machineID, useRelay := resolveRemoteMachineRelay(owner, *conn); useRelay {
		started := time.Now()
		reqCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		rReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, strings.TrimRight(srvConn.Server, "/")+"/api/remote-machines/"+machineID+"/proxy/api/machine/restart", nil)
		if err != nil {
			http.Error(w, `{"error":"Could not restart remote machine.","reason":"relay_error"}`, http.StatusBadGateway)
			return
		}
		resp, err := desktopServerDo(crewTeamHTTPClient(reqCtx), owner, srvConn, rReq)
		if err != nil || resp.StatusCode >= 300 {
			if resp != nil && resp.Body != nil {
				resp.Body.Close()
			}
			log.Printf("[SSH_MACHINE] event=restart_refused connection=%s reason=relay_failed ms=%d", id, time.Since(started).Milliseconds())
			http.Error(w, `{"error":"Could not reach this remote machine over server relay.","reason":"relay_failed"}`, http.StatusBadGateway)
			return
		}
		resp.Body.Close()
		invalidateDesktopProxyCache(owner, id)
		clearDesktopProxyUnreachable(id)
		log.Printf("[SSH_MACHINE] event=service_restarted connection=%s via=server_relay ms=%d", id, time.Since(started).Milliseconds())
		desktopJSON(w, map[string]any{"ok": true, "connection_id": id, "via": "server"})
		return
	}
	if conn.SSH == nil {
		log.Printf("[SSH_MACHINE] event=restart_refused connection=%s reason=no_ssh_config", id)
		http.Error(w, `{"error":"This remote machine is offline.","reason":"no_ssh_config"}`, http.StatusBadGateway)
		return
	}
	if err := validateSSHTarget(conn.SSH.Target); err != nil {
		log.Printf("[SSH_MACHINE] event=restart_refused connection=%s reason=invalid_config", id)
		http.Error(w, `{"error":"This SSH machine has an invalid address.","reason":"invalid_config"}`, http.StatusBadRequest)
		return
	}
	if err := validateSSHPort(conn.SSH.Port); err != nil {
		log.Printf("[SSH_MACHINE] event=restart_refused connection=%s reason=invalid_config", id)
		http.Error(w, `{"error":"This SSH machine has an invalid port.","reason":"invalid_config"}`, http.StatusBadRequest)
		return
	}
	if conn.SSH.IdentityFile != "" {
		if _, keyErr := resolveSSHIdentityFile(conn.SSH.IdentityFile); keyErr != nil {
			log.Printf("[SSH_MACHINE] event=restart_refused connection=%s reason=key_file_unusable", id)
			http.Error(w, fmt.Sprintf(`{"error":%q,"reason":"key_file_unusable"}`, keyErr.Error()), http.StatusBadRequest)
			return
		}
	}

	started := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	svc, err := sshMachineRestartService(ctx, conn.SSH.endpoint(), true)
	if err != nil {
		log.Printf("[SSH_MACHINE] event=restart_refused connection=%s reason=ssh_failed ms=%d err=%q", id, time.Since(started).Milliseconds(), err.Error())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = fmt.Fprintf(w, `{"error":%q,"reason":"ssh_failed"}`, fmt.Sprintf("Could not restart AgentWorks on %s: %s", firstNonEmptyTrimmed(conn.Name, "this machine"), err.Error()))
		return
	}

	if sb := sshSandboxStatusFor(svc.SandboxUserns, conn.SSH.RemoteUser, conn.SSH.RemoteHome); sb != nil {
		if _, _, saveErr := saveSSHSandboxStatus(owner, id, sb); saveErr == nil {
			logSSHSandboxState(id, sb)
		}
	}
	if state, _ := sshTunnels.Status(id); state != "offline" {
		sshTunnels.Stop(id)
		sshTunnels.EnsureStarted(owner, *conn)
	}
	invalidateDesktopProxyCache(owner, id)
	clearDesktopProxyUnreachable(id)
	log.Printf("[SSH_MACHINE] event=service_restarted connection=%s service=%s survives_reboot=%t ms=%d", id, svc.Manager, svc.SurvivesReboot, time.Since(started).Milliseconds())
	desktopJSON(w, map[string]any{
		"ok":              true,
		"connection_id":   id,
		"service_mgr":     svc.Manager,
		"survives_reboot": svc.SurvivesReboot,
	})
}
