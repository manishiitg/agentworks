package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"

	"github.com/gorilla/mux"
)

type sshPreviewForwarder struct {
	owner      string
	connID     string
	remotePort int
	localPort  int
	ln         net.Listener
	srv        *http.Server
}

var (
	sshPreviewForwardMu sync.Mutex
	sshPreviewForwards  = map[string]*sshPreviewForwarder{} // key: owner|connID|remotePort
)

func sshPreviewForwardKey(owner, connID string, remotePort int) string {
	return fmt.Sprintf("%s|%s|%d", owner, connID, remotePort)
}

func stopSSHPreviewForwarders(connID string) {
	sshPreviewForwardMu.Lock()
	var toClose []*sshPreviewForwarder
	for key, f := range sshPreviewForwards {
		if f.connID == connID {
			toClose = append(toClose, f)
			delete(sshPreviewForwards, key)
		}
	}
	sshPreviewForwardMu.Unlock()
	for _, f := range toClose {
		_ = f.srv.Close()
		_ = f.ln.Close()
	}
}

func stopAllSSHPreviewForwarders() {
	sshPreviewForwardMu.Lock()
	toClose := make([]*sshPreviewForwarder, 0, len(sshPreviewForwards))
	for key, f := range sshPreviewForwards {
		toClose = append(toClose, f)
		delete(sshPreviewForwards, key)
	}
	sshPreviewForwardMu.Unlock()
	for _, f := range toClose {
		_ = f.srv.Close()
		_ = f.ln.Close()
	}
}

// POST /api/desktop-connections/ssh/connections/{id}/preview-forward
// Opens (or reuses) a Mac loopback listener 127.0.0.1:<localPort> that proxies HTTP + WebSocket
// requests over the existing private 0600 SSH Unix tunnel to remote 127.0.0.1:<remotePort>.
func (api *StreamingAPI) handleSSHPreviewForward(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	owner := GetUserFromContext(r.Context()).UserID
	connID := strings.TrimSpace(mux.Vars(r)["id"])

	var req struct {
		Port int `json:"port"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		log.Printf("[SSH_PREVIEW] event=forward_refused connection=%s reason=invalid_body", connID)
		http.Error(w, `{"error":"Enter a port number to preview.","reason":"invalid_body"}`, http.StatusBadRequest)
		return
	}
	if !isSSHPreviewPortAllowed(req.Port, sshPreviewInternalPorts()) {
		log.Printf("[SSH_PREVIEW] event=forward_refused connection=%s remote_port=%d reason=port_not_allowed", connID, req.Port)
		http.Error(w, `{"error":"This port cannot be previewed.","reason":"port_not_allowed"}`, http.StatusForbidden)
		return
	}

	desktopConnectionsMu.Lock()
	records, readErr := readDesktopConnections(owner)
	desktopConnectionsMu.Unlock()
	if readErr != nil {
		log.Printf("[SSH_PREVIEW] event=forward_refused connection=%s reason=read_failed", connID)
		http.Error(w, `{"error":"Could not read saved connections.","reason":"read_failed"}`, http.StatusInternalServerError)
		return
	}
	var conn *desktopConnection
	for i := range records {
		if records[i].ID == connID && records[i].Kind == desktopConnectionKindSSH {
			c := records[i]
			conn = &c
			break
		}
	}
	if conn == nil {
		log.Printf("[SSH_PREVIEW] event=forward_refused connection=%s reason=not_found", connID)
		http.Error(w, `{"error":"This SSH machine isn't saved on this Mac.","reason":"not_found"}`, http.StatusNotFound)
		return
	}

	key := sshPreviewForwardKey(owner, connID, req.Port)
	sshPreviewForwardMu.Lock()
	if existing := sshPreviewForwards[key]; existing != nil {
		localPort := existing.localPort
		sshPreviewForwardMu.Unlock()
		desktopJSON(w, map[string]any{
			"connection_id": connID,
			"remote_port":   req.Port,
			"local_port":    localPort,
			"url":           fmt.Sprintf("http://127.0.0.1:%d/", localPort),
		})
		return
	}
	sshPreviewForwardMu.Unlock()

	// Prefer the same port on Mac loopback when free, otherwise let the OS assign an ephemeral port.
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", req.Port))
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			log.Printf("[SSH_PREVIEW] event=forward_refused connection=%s remote_port=%d reason=listen_failed", connID, req.Port)
			http.Error(w, `{"error":"Could not open a local preview port on this Mac.","reason":"listen_failed"}`, http.StatusInternalServerError)
			return
		}
	}
	localPort := ln.Addr().(*net.TCPAddr).Port

	_, streamTransport := desktopProxyTransports()
	remoteOrigin, _ := url.Parse(sshTunnelOrigin(connID))
	remotePrefix := fmt.Sprintf("/api/ssh-preview/proxy/%d", req.Port)

	proxy := &httputil.ReverseProxy{
		Transport:     streamTransport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			inPath := pr.In.URL.Path
			subPath := remotePrefix + "/"
			if inPath != "" && inPath != "/" {
				subPath = remotePrefix + "/" + strings.TrimLeft(inPath, "/")
			}
			if srvConn, machineID, useRelay := resolveRemoteMachineRelay(owner, *conn); useRelay {
				if srvTarget, err := url.Parse(strings.TrimRight(srvConn.Server, "/")); err == nil {
					pr.SetURL(srvTarget)
					pr.Out.Host = srvTarget.Host
					pr.Out.URL.Path = "/api/remote-machines/" + url.PathEscape(machineID) + "/proxy" + subPath
					pr.Out.URL.RawPath = ""
					pr.Out.URL.RawQuery = pr.In.URL.RawQuery
					pr.Out.Header.Set("Authorization", "Bearer "+srvConn.Token)
					pr.Out.Header.Set(remoteMachineProxyHeaderFlag, "1")
					pr.Out.Header.Del("Origin")
					pr.Out.Header.Del("Sec-Fetch-Site")
					return
				}
			}
			pr.SetURL(remoteOrigin)
			pr.Out.URL.Path = subPath
			pr.Out.URL.RawPath = ""
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery
			// Authenticate to the SSH machine's Unix-socket backend using its in-memory session JWT.
			live := resolveSSHConnection(owner, *conn)
			if live.Token != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+live.Token)
			}
			pr.Out.Header.Del("Origin")
			pr.Out.Header.Del("Sec-Fetch-Site")
		},
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode == http.StatusUnauthorized {
				sshTunnels.ClearToken(connID)
			}
			// Allow embedding in AgentWorks' own local Preview iframe cleanly.
			resp.Header.Del("X-Frame-Options")
			return nil
		},
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, perr error) {
			rw.Header().Set("Content-Type", "text/html; charset=utf-8")
			rw.WriteHeader(http.StatusBadGateway)
			_, _ = fmt.Fprintf(rw, `<!doctype html><html><body style="font-family:-apple-system,sans-serif;padding:24px;color:#525d6d"><h3>Cannot reach port %d on %s</h3><p>Make sure the dev server is running and the SSH machine is online.</p></body></html>`, req.Port, conn.Name)
		},
	}

	srv := &http.Server{Handler: proxy}
	fwd := &sshPreviewForwarder{
		owner:      owner,
		connID:     connID,
		remotePort: req.Port,
		localPort:  localPort,
		ln:         ln,
		srv:        srv,
	}

	sshPreviewForwardMu.Lock()
	if existing := sshPreviewForwards[key]; existing != nil {
		// Another request won the race; close our duplicate listener and reuse theirs.
		existingPort := existing.localPort
		sshPreviewForwardMu.Unlock()
		_ = ln.Close()
		desktopJSON(w, map[string]any{
			"connection_id": connID,
			"remote_port":   req.Port,
			"local_port":    existingPort,
			"url":           fmt.Sprintf("http://127.0.0.1:%d/", existingPort),
		})
		return
	}
	sshPreviewForwards[key] = fwd
	sshPreviewForwardMu.Unlock()

	go func() {
		defer recoverDetachedGoroutine("ssh_preview_forward", connID)
		if serveErr := srv.Serve(ln); serveErr != nil && serveErr != http.ErrServerClosed {
			log.Printf("[SSH_PREVIEW] event=forward_stopped connection=%s remote_port=%d err=%v", connID, req.Port, serveErr)
		}
	}()

	log.Printf("[SSH_PREVIEW] event=forward_ready connection=%s remote_port=%d local_port=%d", connID, req.Port, localPort)
	desktopJSON(w, map[string]any{
		"connection_id": connID,
		"remote_port":   req.Port,
		"local_port":    localPort,
		"url":           fmt.Sprintf("http://127.0.0.1:%d/", localPort),
	})
}
