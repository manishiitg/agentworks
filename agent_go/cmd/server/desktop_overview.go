package server

// The Mac app's "Where your AI programs run" overview (PLAT-856-441): one box per program and place (this Mac and
// each connected server) saying what a chat there will use. The backend decides every box; the page only shows it.
import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
)

// overviewCell is one box: State is ready, sign_in, off or absent; Use says what a chat will use there.
type overviewCell struct {
	State  string `json:"state"`
	Use    string `json:"use,omitempty"`
	Detail string `json:"detail,omitempty"`
	// Action is the one next step: sign_in (this Mac), add_mine (copy your Mac account there), ask_admin.
	Action string `json:"action,omitempty"`
}

type overviewPlace struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Kind          string `json:"kind,omitempty"`
	MachineID     string `json:"machine_id,omitempty"`
	Transport     string `json:"transport,omitempty"`
	RelayServerID string `json:"relay_server_id,omitempty"`
	Target        string `json:"target,omitempty"`
	SignedInAs    string `json:"signed_in_as,omitempty"`
	// Server is the server's address, so a signed-out card can start Sign in again in one click.
	Server      string `json:"server,omitempty"`
	AccentColor string `json:"accent_color,omitempty"`
	// Reachable is true when the server answered at all (any HTTP status). Status says what the card shows:
	// connected, sign_in (the server refused this Mac's sign-in), status_unavailable (the server answers but its
	// AI account list did not load) or unreachable (no answer).
	Reachable bool              `json:"reachable"`
	Status    string            `json:"status"`
	Sandbox   *sshSandboxStatus `json:"sandbox,omitempty"`
}

// GET /api/desktop-connections/overview?providers=a,b -> {"places": [...], "cells": {"<program>": {"<place>": cell}}}
func (api *StreamingAPI) handleDesktopOverview(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	owner := GetUserFromContext(r.Context()).UserID
	providers := []string{}
	for _, provider := range strings.Split(r.URL.Query().Get("providers"), ",") {
		if provider = strings.TrimSpace(provider); provider != "" && providerEnabled(provider) {
			providers = append(providers, provider)
		}
	}
	api.syncCompanyAccounts(r.Context(), owner)
	records, _ := loadProviderConnections(r.Context())
	desktopConnectionsMu.Lock()
	connections, _ := readDesktopConnections(owner)
	desktopConnectionsMu.Unlock()

	// The connected servers only (the Servers page); this Mac's own logins are shown on each program's page.
	places := []overviewPlace{}
	cells := map[string]map[string]overviewCell{}
	for _, provider := range providers {
		cells[provider] = map[string]overviewCell{}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	// Each server: the company account it lends you, and your own account there.
	for _, c := range connections {
		if c.Kind == desktopConnectionKindSSH {
			name := strings.TrimSpace(c.Name)
			target := ""
			if c.SSH != nil {
				target = c.SSH.Target
				if name == "" {
					name = sanitizeSSHDisplayName(c.SSH.Target, c.SSH.Target)
				}
			}
			if name == "" {
				name = friendlyServerName(c.Name, c.Server)
			}
			places = append(places, overviewPlace{
				ID:            c.ID,
				Name:          name,
				Kind:          desktopConnectionKindSSH,
				MachineID:     c.MachineID,
				Transport:     desktopConnectionTransport(c),
				RelayServerID: c.RelayServerID,
				Target:        target,
				AccentColor:   c.AccentColor,
				Sandbox:       c.Sandbox,
			})
			continue
		}
		places = append(places, overviewPlace{ID: c.ID, Name: friendlyServerName(c.Name, c.Server), SignedInAs: firstNonEmptyTrimmed(c.User.Email, c.User.Username), Server: c.Server, AccentColor: c.AccentColor})
	}
	for index, c := range connections {
		wg.Add(1)
		go func(c desktopConnection, index int) {
			defer wg.Done()
			own, code, err := remoteAccountViews(ctx, owner, c)
			status, reason := overviewServerStatus(owner, c, code, err)
			logOnChange("desktop_overview|"+owner+"|"+c.ID, "[DESKTOP_OVERVIEW] event=server_status owner=%s connection=%s kind=%s status=%s http=%d reason=%s", owner, c.ID, firstNonEmptyTrimmed(c.Kind, "server"), status, code, reason)
			mu.Lock()
			defer mu.Unlock()
			places[index].Status = status
			places[index].Reachable = status != overviewUnreachable
			for _, provider := range providers {
				cells[provider][c.ID] = overviewCellForPlace(c, provider, own, records, owner, status)
			}
		}(c, index)
	}
	wg.Wait()
	desktopJSON(w, map[string]any{"places": places, "cells": cells})
}

const (
	overviewConnected         = "connected"
	overviewSignIn            = "sign_in"
	overviewStatusUnavailable = "status_unavailable"
	overviewUnreachable       = "unreachable"
)

// overviewServerStatus tells apart a server that does not answer from one that refuses this Mac's sign-in and one
// that answers but could not list AI accounts. Before, all three showed "Cannot reach" (a fresh Mac saw its projects
// from a server the Servers page called unreachable). When the account list fails without an HTTP answer (timeout,
// connection error), a short health check decides whether the server itself is up.
func overviewServerStatus(owner string, c desktopConnection, code int, err error) (status, reason string) {
	switch {
	case err == nil && code == http.StatusOK:
		return overviewConnected, "ok"
	case err == nil && code == http.StatusUnauthorized:
		// The saved sign-in expired or was revoked: signing in again fixes it.
		return overviewSignIn, "accounts_http_401"
	case err == nil && code == http.StatusForbidden:
		// Signed in but not allowed to list accounts: signing in again would not help, so no Sign in again (no loop).
		return overviewStatusUnavailable, "accounts_http_403"
	case err == nil:
		return overviewStatusUnavailable, "accounts_http_error"
	}
	reason = "accounts_request_failed"
	if errors.Is(err, context.DeadlineExceeded) {
		reason = "accounts_timeout"
	} else if errors.Is(err, errSSHConnectionNotReady) {
		return overviewUnreachable, "ssh_not_ready"
	}
	probeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, reqErr := http.NewRequestWithContext(probeCtx, http.MethodGet, c.Server+"/api/health", nil)
	if reqErr != nil {
		return overviewUnreachable, reason
	}
	resp, probeErr := desktopServerDo(desktopHTTPClient(), owner, c, req)
	if probeErr != nil {
		log.Printf("[DESKTOP_OVERVIEW] event=health_probe owner=%s connection=%s result=failed err=%q", owner, c.ID, oneLine(probeErr.Error(), 160))
		return overviewUnreachable, reason + "+health_failed"
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return overviewStatusUnavailable, reason + "+health_ok"
	}
	return overviewUnreachable, reason + "+health_http_error"
}

// overviewCellForPlace decides one program's box on one server; status is the server's overviewServerStatus.
func overviewCellForPlace(c desktopConnection, provider string, own []providerAccountView, records []storedProviderConnection, owner string, status string) overviewCell {
	company := false
	for _, record := range records {
		if record.OwnerUserID == owner && record.ViaConnection == c.ID && record.Provider == provider {
			company = true
		}
	}
	offered, mine, mineReady := false, false, false
	isSSH := c.Kind == desktopConnectionKindSSH
	for _, view := range own {
		if view.Provider != provider {
			continue
		}
		configured := view.Configured == nil || *view.Configured
		if isSSH && view.ViaConnection != "" {
			if view.OwnOnServer {
				mine = true
				mineReady = mineReady || configured
			} else if configured {
				company = true
			}
			continue
		}
		switch view.Relation {
		case "server":
			if isSSH {
				// On an SSH machine, global:<provider> is that machine's own default CLI login.
				if configured {
					mine = true
					mineReady = true
				}
			} else {
				// The server has the program only when its own account is set up there.
				offered = offered || configured
			}
		case "own":
			mine = true
			mineReady = mineReady || configured
		}
	}
	cell := overviewCell{State: "absent", Detail: "Not on " + c.Name}
	switch {
	case status == overviewSignIn:
		// The Mac's saved sign-in expired (7 days unused): no account there works, a company one included, until the
		// person signs in again. A stale "company" box here made the card look half-working.
		cell = overviewCell{State: "sign_in", Detail: "Sign in to " + c.Name + " again", Action: "sign_in_server"}
	case status == overviewUnreachable && !company:
		cell = overviewCell{State: "absent", Detail: "Cannot reach " + c.Name}
	case status == overviewStatusUnavailable && !company:
		cell = overviewCell{State: "absent", Detail: "Account status unavailable on " + c.Name}
	case company && mineReady:
		cell = overviewCell{State: "ready", Use: "Company + yours", Detail: "Uses the company account"}
	case company:
		detail := c.Name + "'s account"
		if isSSH {
			detail = "Company server's account"
		}
		cell = overviewCell{State: "ready", Use: "Company", Detail: detail}
	case mineReady:
		cell = overviewCell{State: "ready", Use: "Yours", Detail: "Your own account there"}
	case mine:
		cell = overviewCell{State: "sign_in", Use: "Yours", Detail: "Sign in needed", Action: "sign_in_there"}
	case offered:
		cell = overviewCell{State: "off", Use: "Company: off", Action: "add_mine"}
	}
	return cell
}

// remoteAccountViews lists every account the person sees on a connected server (metadata only).
func remoteAccountViews(ctx context.Context, owner string, c desktopConnection) ([]providerAccountView, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Server+"/api/provider-connections", nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := desktopServerDo(desktopHTTPClient(), owner, c, req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	var list struct {
		Connections []providerAccountView `json:"connections"`
	}
	if resp.StatusCode == http.StatusOK {
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list)
	}
	return list.Connections, resp.StatusCode, nil
}

// friendlyServerName turns an address like agents.example.com into "Example"; a name that is not an address stays.
func friendlyServerName(name, server string) string {
	host := strings.TrimSpace(name)
	if host == "" || strings.Contains(host, ".") {
		if host == "" {
			host = strings.TrimPrefix(strings.TrimPrefix(server, "https://"), "http://")
		}
		hostPort := strings.Split(host, "/")[0]
		bareHost := hostPort
		if h, _, err := net.SplitHostPort(hostPort); err == nil {
			bareHost = h
		}
		if net.ParseIP(bareHost) != nil {
			return bareHost
		}
		labels := strings.Split(bareHost, ".")
		for _, label := range labels {
			switch strings.ToLower(label) {
			case "agents", "video", "www", "app", "ai":
				continue
			}
			if label != "" {
				return strings.ToUpper(label[:1]) + label[1:]
			}
		}
	}
	return host
}

// GET /api/desktop-connections/{connection}/token-usage — your token usage and limits on a connected server, for a
// company account from that server (its limits apply there).
func (api *StreamingAPI) handleDesktopTokenUsage(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	c, err := desktopConnectionFor(GetUserFromContext(r.Context()).UserID, mux.Vars(r)["connection"])
	if err != nil {
		desktopJSONError(w, 404, "Connection is unavailable.")
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, c.Server+"/api/me/token-usage", nil)
	if err != nil {
		desktopJSONError(w, 500, "Cannot reach the server.")
		return
	}
	resp, err := desktopServerDo(desktopHTTPClient(), GetUserFromContext(r.Context()).UserID, c, req)
	if err != nil {
		desktopJSONError(w, 502, "Cannot reach "+c.Name+".")
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 1<<20))
}
