package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
)

// sshAllowedDesktopProxyPath strictly allowlists the desktop-connection and
// Team-server routes that the Mac app may forward to a personal Linux SSH
// machine over its private Unix socket tunnel (#6402). Online server connections
// never enter this helper and keep blocking /api/connections and /api/desktop-connections.
func sshAllowedDesktopProxyPath(path string) bool {
	if path == "/api/desktop-connections" {
		return true
	}
	if rest, ok := strings.CutPrefix(path, "/api/desktop-connections/"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) == 2 && parts[0] == "sign-in" && crewTeamClientID(parts[1]) {
			return true
		}
		if len(parts) == 1 && crewTeamClientID(parts[0]) && parts[0] != "ssh" && parts[0] != "overview" && parts[0] != "sign-in" {
			return true
		}
		if len(parts) == 2 && crewTeamClientID(parts[0]) && parts[0] != "ssh" && parts[0] != "sign-in" && parts[1] == "token-usage" {
			return true
		}
		if len(parts) >= 3 && crewTeamClientID(parts[0]) && parts[0] != "ssh" {
			switch parts[1] {
			case "crew-sync", "member-crew":
				return len(parts) == 3 && crewTeamClientID(parts[2])
			case "phone-login":
				return len(parts) == 2 || (len(parts) == 3 && crewTeamClientID(parts[2]))
			case "crew-teams":
				if len(parts) == 3 && crewTeamClientID(parts[2]) {
					return true
				}
				if len(parts) == 4 && crewTeamClientID(parts[2]) {
					switch parts[3] {
					case "local", "sync-anyway", "switch", "join", "remove-from-mac", "add-to-mac":
						return true
					}
				}
			}
		}
		return false
	}
	if rest, ok := strings.CutPrefix(path, "/api/connections/"); ok {
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 {
			return false
		}
		serverConnID := rest[:slash]
		nested := rest[slash:]
		if !crewTeamClientID(serverConnID) || strings.HasPrefix(nested, "/api/connections") || strings.HasPrefix(nested, "/api/desktop-connections") {
			return false
		}
		switch {
		case nested == "/api/crew-teams",
			strings.HasPrefix(nested, "/api/crew-teams/"),
			strings.HasPrefix(nested, "/api/crews/"),
			strings.HasPrefix(nested, "/api/crew-sync/"),
			strings.HasPrefix(nested, "/api/crew-dashboards"),
			strings.HasPrefix(nested, "/api/agent-profiles/"),
			strings.HasPrefix(nested, "/api/users/"),
			nested == "/api/account/avatar",
			nested == "/api/account/profile",
			strings.HasPrefix(nested, "/api/account/avatars/"),
			nested == "/api/header-summary",
			nested == "/api/needs-you",
			strings.HasPrefix(nested, "/api/needs-you/"),
			nested == "/api/provider-accounts/limits":
			return true
		}
	}
	return false
}

// handleSSHServerSignInStart starts a browser sign-in to a Team server on behalf
// of a saved SSH machine (POST /api/desktop-connections/ssh/connections/{id}/server-sign-in).
// The SSH machine generates its own PKCE verifier and performs /api/auth/desktop/exchange
// directly, so the Mac never sees the verifier or the resulting Team server JWT.
func (api *StreamingAPI) handleSSHServerSignInStart(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	owner := GetUserFromContext(r.Context()).UserID
	connID := mux.Vars(r)["id"]
	sshConn, err := desktopConnectionFor(owner, connID)
	if err != nil || sshConn.Kind != desktopConnectionKindSSH {
		http.Error(w, `{"error":"SSH machine not found."}`, http.StatusNotFound)
		return
	}
	var input struct {
		Server string `json:"server"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&input) != nil {
		http.Error(w, `{"error":"Enter the server address."}`, http.StatusBadRequest)
		return
	}
	serverURL, err := desktopServerURL(input.Server)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	reqBody, _ := json.Marshal(map[string]string{
		"server":        serverURL.String(),
		"callback_mode": "relay",
	})
	startReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, strings.TrimRight(sshConn.Server, "/")+"/api/desktop-connections", bytes.NewReader(reqBody))
	if err != nil {
		http.Error(w, `{"error":"Cannot start sign-in."}`, http.StatusInternalServerError)
		return
	}
	startReq.Header.Set("Content-Type", "application/json")
	startResp, err := desktopServerDo(desktopHTTPClient(), owner, sshConn, startReq)
	if err != nil {
		log.Printf("[SSH_TEAM_SIGNIN] event=start_failed connection=%s reason=unreachable err=%v", sshConn.ID, err)
		http.Error(w, `{"error":"Could not reach the SSH machine. Check it is connected, then try again."}`, http.StatusBadGateway)
		return
	}
	defer startResp.Body.Close()
	if startResp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(startResp.Body, 4096))
		log.Printf("[SSH_TEAM_SIGNIN] event=start_failed connection=%s status=%d reason=remote_status", sshConn.ID, startResp.StatusCode)
		msg := strings.TrimSpace(string(raw))
		if msg == "" {
			msg = `{"error":"The SSH machine could not start server sign-in. Update the machine and try again."}`
		}
		http.Error(w, msg, startResp.StatusCode)
		return
	}
	var started struct {
		State     string `json:"state"`
		Challenge string `json:"challenge"`
		Server    string `json:"server"`
	}
	if err := json.NewDecoder(io.LimitReader(startResp.Body, 16<<10)).Decode(&started); err != nil || started.State == "" || started.Challenge == "" {
		http.Error(w, `{"error":"The SSH machine returned an invalid sign-in response."}`, http.StatusBadGateway)
		return
	}

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		http.Error(w, `{"error":"Cannot open local sign-in callback."}`, http.StatusInternalServerError)
		return
	}
	callback := "http://" + listener.Addr().String() + "/connected"
	var once sync.Once
	callbackServer := &http.Server{ReadHeaderTimeout: 5 * time.Second}
	callbackServer.Handler = http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		out.Header().Set("Referrer-Policy", "no-referrer")
		out.Header().Set("Cache-Control", "no-store")
		if req.Method != http.MethodGet || req.Host != listener.Addr().String() || req.URL.Path != "/connected" || req.URL.Query().Get("state") != started.State {
			http.Error(out, "Sign-in does not match this app.", http.StatusBadRequest)
			return
		}
		used := true
		once.Do(func() {
			used = false
			defer func() { go callbackServer.Shutdown(context.Background()) }()
			code := strings.TrimSpace(req.URL.Query().Get("code"))
			completeBody, _ := json.Marshal(map[string]string{"code": code})
			liveConn, resolveErr := desktopConnectionFor(owner, sshConn.ID)
			if resolveErr != nil || liveConn.Kind != desktopConnectionKindSSH {
				log.Printf("[SSH_TEAM_SIGNIN] event=complete_failed connection=%s reason=connection_missing", sshConn.ID)
				http.Error(out, "SSH machine is disconnected. Reconnect it in AgentWorks and try again.", http.StatusBadGateway)
				return
			}
			ctx, cancel := context.WithTimeout(req.Context(), 30*time.Second)
			defer cancel()
			completeReq, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(liveConn.Server, "/")+"/api/desktop-connections/sign-in/"+url.PathEscape(started.State)+"/complete", bytes.NewReader(completeBody))
			if reqErr != nil {
				http.Error(out, "Sign-in could not finish. Return to the app and try again.", http.StatusInternalServerError)
				return
			}
			completeReq.Header.Set("Content-Type", "application/json")
			completeResp, doErr := desktopServerDo(desktopHTTPClient(), owner, liveConn, completeReq)
			if doErr != nil {
				log.Printf("[SSH_TEAM_SIGNIN] event=complete_failed connection=%s reason=unreachable err=%v", sshConn.ID, doErr)
				http.Error(out, "Could not reach the SSH machine to finish sign-in. Return to the app and try again.", http.StatusBadGateway)
				return
			}
			defer completeResp.Body.Close()
			if completeResp.StatusCode != http.StatusOK {
				log.Printf("[SSH_TEAM_SIGNIN] event=complete_failed connection=%s status=%d reason=remote_status", sshConn.ID, completeResp.StatusCode)
				http.Error(out, "Sign-in could not finish. Return to the app and try again.", http.StatusBadRequest)
				return
			}
			log.Printf("[SSH_TEAM_SIGNIN] event=completed connection=%s ok=true", sshConn.ID)
			out.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = io.WriteString(out, fmt.Sprintf("Connected %s. You can close this tab and return to AgentWorks.", sshConnectionDisplayName(liveConn)))
		})
		if used {
			http.Error(out, "This sign-in has already been used.", http.StatusBadRequest)
		}
	})
	go func() { _ = callbackServer.Serve(listener) }()
	time.AfterFunc(5*time.Minute, func() { _ = callbackServer.Close() })

	log.Printf("[SSH_TEAM_SIGNIN] event=started connection=%s server=%s", sshConn.ID, serverURL.Host)
	query := url.Values{"state": {started.State}, "callback": {callback}, "challenge": {started.Challenge}}
	desktopJSON(w, map[string]string{
		"state": started.State,
		"url":   serverURL.String() + "/desktop/connect?" + query.Encode(),
	})
}
