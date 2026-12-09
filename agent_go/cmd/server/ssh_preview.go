package server

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"
)

type sshPreviewPort struct {
	Port    int    `json:"port"`
	Process string `json:"process,omitempty"`
}

// sshPreviewInternalPorts returns the local ports owned by AgentWorks itself so they are
// never listed as user dev servers or proxied by handleSSHPreviewProxy.
func sshPreviewInternalPorts() map[int]bool {
	blocked := map[int]bool{
		22:    true,
		18080: true,
		18081: true,
		18082: true,
	}
	for _, envKey := range []string{"AGENT_PORT", "WORKSPACE_PORT", "VAULT_PORT", "PORT"} {
		if p, err := strconv.Atoi(strings.TrimSpace(os.Getenv(envKey))); err == nil && p > 0 {
			blocked[p] = true
		}
	}
	if h := desktopBootstrapHost; h != "" {
		if idx := strings.LastIndex(h, ":"); idx >= 0 {
			if p, err := strconv.Atoi(h[idx+1:]); err == nil && p > 0 {
				blocked[p] = true
			}
		}
	}
	return blocked
}

func isSSHPreviewPortAllowed(port int, blocked map[int]bool) bool {
	if port < 1 || port > 65535 {
		return false
	}
	return !blocked[port]
}

// parseProcNetTCP parses Linux /proc/net/tcp or /proc/net/tcp6 lines, returning
// a map of listening port -> socket inode for loopback or wildcard binds (0A = TCP_LISTEN).
func parseProcNetTCP(content string, ipv6 bool) map[int]string {
	out := map[int]string{}
	sc := bufio.NewScanner(strings.NewReader(content))
	first := true
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if first {
			first = false
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 10 {
			continue
		}
		// Field 3 is connection state; "0A" is TCP_LISTEN.
		if !strings.EqualFold(fields[3], "0A") {
			continue
		}
		ipHex, portHex, ok := strings.Cut(fields[1], ":")
		if !ok {
			continue
		}
		if !procNetIsPreviewBind(ipHex, ipv6) {
			continue
		}
		port64, err := strconv.ParseUint(portHex, 16, 16)
		if err != nil || port64 == 0 {
			continue
		}
		port := int(port64)
		inode := fields[9]
		if _, exists := out[port]; !exists || (inode != "" && inode != "0") {
			out[port] = inode
		}
	}
	return out
}

func procNetIsPreviewBind(ipHex string, ipv6 bool) bool {
	b, err := hex.DecodeString(ipHex)
	if err != nil {
		return false
	}
	if !ipv6 {
		if len(b) != 4 {
			return false
		}
		// Little-endian IPv4 in /proc/net/tcp: 0.0.0.0 is 00000000; 127.x.x.x has b[3] == 0x7f (on little-endian) or b[0] == 0x7f.
		isZero := b[0] == 0 && b[1] == 0 && b[2] == 0 && b[3] == 0
		isLoopback := b[3] == 0x7f || b[0] == 0x7f
		return isZero || isLoopback
	}
	if len(b) != 16 {
		return false
	}
	allZero := true
	for _, x := range b {
		if x != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return true
	}
	// ::1 in Linux /proc/net/tcp6 (4 x 32-bit little-endian words): 00000000000000000000000001000000
	if strings.EqualFold(ipHex, "00000000000000000000000001000000") || strings.EqualFold(ipHex, "00000000000000000000000000000001") {
		return true
	}
	// IPv4-mapped loopback ::ffff:127.0.0.1
	return strings.HasPrefix(strings.ToUpper(ipHex), "0000000000000000FFFF0000") && (b[15] == 0x7f || b[12] == 0x7f)
}

func resolveProcInodeProcesses(wantInodes map[string]bool) map[string]string {
	out := map[string]string{}
	if runtime.GOOS != "linux" || len(wantInodes) == 0 {
		return out
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid := entry.Name()
		if _, err := strconv.Atoi(pid); err != nil {
			continue
		}
		fdDir := filepath.Join("/proc", pid, "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		var comm string
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err != nil || !strings.HasPrefix(target, "socket:[") || !strings.HasSuffix(target, "]") {
				continue
			}
			inode := target[len("socket:[") : len(target)-1]
			if !wantInodes[inode] {
				continue
			}
			if comm == "" {
				if raw, rerr := os.ReadFile(filepath.Join("/proc", pid, "comm")); rerr == nil {
					comm = strings.TrimSpace(string(raw))
				}
			}
			if comm != "" {
				out[inode] = comm
			}
		}
		if len(out) == len(wantInodes) {
			break
		}
	}
	return out
}

// scanSSHPreviewPorts scans listening loopback/wildcard TCP ports on this Linux machine,
// excluding AgentWorks' own ports.
func scanSSHPreviewPorts() []sshPreviewPort {
	if runtime.GOOS != "linux" {
		return []sshPreviewPort{}
	}
	blocked := sshPreviewInternalPorts()
	portInodes := map[int]string{}
	if raw4, err := os.ReadFile("/proc/net/tcp"); err == nil {
		for p, inode := range parseProcNetTCP(string(raw4), false) {
			if isSSHPreviewPortAllowed(p, blocked) {
				portInodes[p] = inode
			}
		}
	}
	if raw6, err := os.ReadFile("/proc/net/tcp6"); err == nil {
		for p, inode := range parseProcNetTCP(string(raw6), true) {
			if isSSHPreviewPortAllowed(p, blocked) {
				if _, exists := portInodes[p]; !exists {
					portInodes[p] = inode
				}
			}
		}
	}
	wantInodes := map[string]bool{}
	for _, inode := range portInodes {
		if inode != "" && inode != "0" {
			wantInodes[inode] = true
		}
	}
	inodeProc := resolveProcInodeProcesses(wantInodes)
	ports := make([]sshPreviewPort, 0, len(portInodes))
	for p, inode := range portInodes {
		ports = append(ports, sshPreviewPort{
			Port:    p,
			Process: inodeProc[inode],
		})
	}
	sort.Slice(ports, func(i, j int) bool { return ports[i].Port < ports[j].Port })
	return ports
}

// GET /api/ssh-preview/ports — lists user dev-server ports listening on this SSH machine.
func (api *StreamingAPI) handleSSHPreviewPorts(w http.ResponseWriter, r *http.Request) {
	if !IsLocalMode() || IsMultiUserMode() {
		http.Error(w, `{"error":"Dev-server port scanning is only available on personal machines."}`, http.StatusForbidden)
		return
	}
	started := time.Now()
	ports := scanSSHPreviewPorts()
	logOnChange("ssh_preview_ports", "[SSH_PREVIEW] event=ports_scanned count=%d ms=%d", len(ports), time.Since(started).Milliseconds())
	desktopJSON(w, map[string]any{"ports": ports})
}

// ANY /api/ssh-preview/proxy/{port} and /api/ssh-preview/proxy/{port}/{path:.*}
// Proxies HTTP and WebSocket traffic strictly to 127.0.0.1:<port> on this personal SSH machine.
func (api *StreamingAPI) handleSSHPreviewProxy(w http.ResponseWriter, r *http.Request) {
	if !IsLocalMode() || IsMultiUserMode() {
		log.Printf("[SSH_PREVIEW] event=proxy_refused reason=not_local_mode")
		http.Error(w, `{"error":"Dev-server preview proxy is only available on personal machines."}`, http.StatusForbidden)
		return
	}
	vars := mux.Vars(r)
	port, err := strconv.Atoi(strings.TrimSpace(vars["port"]))
	blocked := sshPreviewInternalPorts()
	if err != nil || !isSSHPreviewPortAllowed(port, blocked) {
		log.Printf("[SSH_PREVIEW] event=proxy_refused port=%d reason=port_not_allowed", port)
		http.Error(w, `{"error":"This port cannot be previewed."}`, http.StatusForbidden)
		return
	}
	target, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	subPath := "/" + strings.TrimLeft(vars["path"], "/")
	proxy := &httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = subPath
			pr.Out.URL.RawPath = ""
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery
			pr.Out.Host = fmt.Sprintf("127.0.0.1:%d", port)
			// Never forward AgentWorks session credentials to a user dev server.
			pr.Out.Header.Del("Authorization")
			pr.Out.Header.Del("X-AgentWorks-Desktop")
		},
		ErrorHandler: func(rw http.ResponseWriter, req *http.Request, perr error) {
			rw.Header().Set("Content-Type", "application/json")
			rw.WriteHeader(http.StatusBadGateway)
			_, _ = fmt.Fprintf(rw, `{"error":"Nothing is listening on port %d.","reason":"port_unreachable"}`, port)
		},
	}
	proxy.ServeHTTP(w, r)
}
