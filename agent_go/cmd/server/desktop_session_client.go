package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"

	"golang.org/x/sync/singleflight"
)

// Only the sealed file uses this representation. Even an accidental
// serialization of desktopConnection cannot include its renewal proof.
type sealedDesktopConnection struct {
	desktopConnection
	Refresh string `json:"desktop_refresh,omitempty"`
}

var desktopRenewals singleflight.Group
var errDesktopRenewalUnavailable = errors.New("server sign-in check unavailable")

func desktopRenewalRequest(c desktopConnection, disconnect bool) (AuthResponse, int) {
	server, err := desktopServerURL(c.Server)
	if err != nil {
		return AuthResponse{}, 0
	}
	body, _ := json.Marshal(DesktopConnectExchangeRequest{DesktopRefresh: c.refresh, Disconnect: disconnect})
	client := desktopHTTPClient()
	client.Timeout = 5 * time.Second
	resp, err := client.Post(server.String()+"/api/auth/desktop/exchange", "application/json", bytes.NewReader(body))
	if err != nil {
		return AuthResponse{}, 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return AuthResponse{}, resp.StatusCode
	}
	var result AuthResponse
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result) != nil ||
		result.User.ID != c.User.ID || result.Token == "" || !jwtExpiry(result.Token).After(time.Now()) {
		return AuthResponse{}, 0
	}
	return result, resp.StatusCode
}

// Active use already renews the JWT. On wake after a long absence, get a
// fresh one before making the original request; never replay an operation.
func resumeDesktopSession(owner string, c desktopConnection) (desktopConnection, error) {
	if c.refresh == "" || c.Kind == desktopConnectionKindSSH || jwtExpiry(c.Token).After(time.Now().Add(time.Minute)) {
		return c, nil
	}
	result, err, _ := desktopRenewals.Do(owner+"|"+c.ID+"|"+mcpOAuthHash(c.refresh), func() (any, error) {
		// A concurrent call may already have refreshed, replaced or removed it.
		records, err := readDesktopConnections(owner)
		if err != nil {
			return nil, errDesktopRenewalUnavailable
		}
		for _, current := range records {
			if current.ID != c.ID || current.Server != c.Server || current.User.ID != c.User.ID || current.refresh != c.refresh {
				continue
			}
			if current.Token != c.Token && jwtExpiry(current.Token).After(time.Now()) {
				return current, nil
			}
			reply, status := desktopRenewalRequest(current, false)
			if status != http.StatusOK {
				logOnChange("desktop_refresh|"+c.ID, "[CREW_CONNECTION] event=desktop_resume_refused connection=%s http=%d reason=renewal_failed", c.ID, status)
				// Do not turn an outage into a sign-out. A definitive refusal
				// lets inventory report the actual 401 from the saved session.
				if status == http.StatusUnauthorized || jwtExpiry(current.Token).After(time.Now()) {
					return current, nil
				}
				return nil, errDesktopRenewalUnavailable
			}
			desktopConnectionsMu.Lock()
			defer desktopConnectionsMu.Unlock()
			latest, err := readDesktopConnections(owner)
			if err != nil {
				return nil, errDesktopRenewalUnavailable
			}
			for i, saved := range latest {
				if saved.ID != c.ID || saved.refresh != current.refresh || saved.Server != c.Server || saved.User.ID != c.User.ID {
					continue
				}
				if saved.Token != current.Token {
					return saved, nil
				}
				latest[i].Token = reply.Token
				if err := writeDesktopConnections(owner, latest); err != nil {
					return nil, errDesktopRenewalUnavailable
				}
				log.Printf("[CREW_CONNECTION] event=desktop_resumed connection=%s", c.ID)
				return latest[i], nil
			}
			break
		}
		return nil, errDesktopRenewalUnavailable
	})
	if err != nil {
		return c, err
	}
	return result.(desktopConnection), nil
}

// The local copy is already gone. A disconnected server must not block
// removal on this Mac or cause a later login to be signed out.
func endDesktopSession(c desktopConnection) {
	if c.refresh == "" || c.Kind == desktopConnectionKindSSH {
		return
	}
	_, status := desktopRenewalRequest(c, true)
	if status != http.StatusNoContent && status != http.StatusUnauthorized {
		log.Printf("[CREW_CONNECTION] event=desktop_disconnect_unconfirmed connection=%s http=%d reason=server_unavailable", c.ID, status)
	}
}
