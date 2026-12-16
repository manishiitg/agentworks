package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Company apps on the Mac (#6340 follow-up, 8 Dec 2026). An administrator picks the company's apps on the company
// server, so the Mac's own list is empty. Two cases:
//
//   - A Mac project linked to a server project (paired) shows exactly what that server project shows: the list and
//     Connect go to the server with the paired project's id, as the signed-in person. The person's server Vault and
//     that project's selection decide each app's state, and sign-ins run on the server, the same place the paired
//     project's other Vault apps already come from (server_vault_remote.go).
//   - An unlinked Mac project lists the apps of the one server this Mac is signed in to, with states from this Mac's
//     own Vault, and Connect signs in on the Mac.
//
// Minimize choices (fold, hide) stay on the Mac. Nothing from the server is stored. With no server, several servers,
// or the server out of reach, the Mac shows its own (usually empty) list.

// companyAppsServerTimeout bounds one request to the company server; Connect may register an OAuth client there.
var companyAppsServerTimeout = 10 * time.Second

// companyAppsFailBackoff avoids repeating 10s timeouts against an unreachable
// company server (#6839). No response caching: successful reads remain live.
const companyAppsFailBackoff = 30 * time.Second

var companyAppsCooldown = struct {
	sync.Mutex
	failUntil map[string]time.Time
	// notOnServer remembers paired projects whose server project is not on that server (404 unknown_project), keyed
	// like failUntil, with the Mac project they belong to. The Mac answers from its own list without asking again
	// until that project's panel changes (pairing rewritten, moved online) or the person signs in again. Team health
	// 16 Dec: the server still got 315 unknown_project asks a day after #8333, one per panel open.
	notOnServer map[string]string
}{
	failUntil:   map[string]time.Time{},
	notOnServer: map[string]string{},
}

func companyAppsCooldownKey(person, connID, crewID string) string {
	return person + "\x00" + connID + "\x00" + crewID
}

func clearCompanyAppsCooldown(person, connID string) {
	companyAppsCooldown.Lock()
	defer companyAppsCooldown.Unlock()
	prefix := person + "\x00" + connID + "\x00"
	for k := range companyAppsCooldown.failUntil {
		if strings.HasPrefix(k, prefix) {
			delete(companyAppsCooldown.failUntil, k)
		}
	}
	for k := range companyAppsCooldown.notOnServer {
		if strings.HasPrefix(k, prefix) {
			delete(companyAppsCooldown.notOnServer, k)
		}
	}
}

// forgetCompanyAppsNotOnServer drops what was remembered for a Mac project when its panel changes, so the next
// panel open asks the server again.
func forgetCompanyAppsNotOnServer(project string) {
	if project == "" {
		return
	}
	companyAppsCooldown.Lock()
	removed := 0
	for k, p := range companyAppsCooldown.notOnServer {
		if p == project {
			delete(companyAppsCooldown.notOnServer, k)
			removed++
		}
	}
	companyAppsCooldown.Unlock()
	if removed > 0 {
		log.Printf("[COMPANY_APPS] event=not_on_server_forgotten project=%s entries=%d reason=crew_panel", project, removed)
	}
}

func resetCompanyAppsCooldownForTest() {
	companyAppsCooldown.Lock()
	companyAppsCooldown.failUntil = map[string]time.Time{}
	companyAppsCooldown.notOnServer = map[string]string{}
	companyAppsCooldown.Unlock()
}

// companyAppsServer is, on the Mac, the company server a project's company apps come from.
type companyAppsServer struct {
	conn   desktopConnection
	crewID string // the paired server project; empty for an unlinked Mac project
}

// companyAppsServerFor picks that server: the paired project's server, else the one server this Mac is signed in to.
// reason says why there is none (or which kind was picked) for the log.
func companyAppsServerFor(person, workspace string) (companyAppsServer, bool, string) {
	if !IsLocalMode() || person == "" {
		return companyAppsServer{}, false, "not_mac"
	}
	if strings.TrimSpace(workspace) != "" {
		p, paired, err := pairedServerCrewFor(person, workspace)
		if err != nil {
			return companyAppsServer{}, false, "server_sign_in_missing"
		}
		if paired {
			return companyAppsServer{conn: p.conn, crewID: p.crewID}, true, "paired"
		}
	}
	conns, err := desktopConnectionsOf(person)
	switch {
	case err != nil || len(conns) == 0:
		return companyAppsServer{}, false, "no_server"
	case len(conns) > 1:
		return companyAppsServer{}, false, "several_servers"
	}
	return companyAppsServer{conn: conns[0]}, true, "signed_in_server"
}

// do sends one company-apps request to the server as the person and returns its status and body.
func (s companyAppsServer) do(ctx context.Context, person, method, route string, payload any) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, companyAppsServerTimeout)
	defer cancel()
	var reader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(s.conn.Server, "/")+route, reader)
	if err != nil {
		return 0, nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := desktopServerDo(crewTeamHTTPClient(ctx), person, s.conn, req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, body, err
}

// logListRefused records, once per change, why the server did not give a list: its HTTP status and the reason the
// Mac took from it. The 15 Dec check could not tell a 404 from a 403 on the Mac side (it logged only result=refused).
func (s companyAppsServer) logListRefused(person string, status int, result, reason string) {
	logOnChange("company_apps_refused|"+person+"|"+s.conn.ID+"|"+s.crewID, "[COMPANY_APPS] event=server_list_refused person=%s crew=%s server=%s status=%d result=%s reason=%s", logUsernameForUserID(person), s.crewID, s.conn.Name, status, result, reason)
}

// companyAppsListRoute is the server's list route for this source.
func (s companyAppsServer) listRoute() string {
	if s.crewID == "" {
		return "/api/company-apps"
	}
	return "/api/company-apps?crew_id=" + url.QueryEscape(s.crewID)
}

// fetchList reads the server's list. result is ok, unreachable, sign_in, not_on_server or refused.
//
// not_on_server: the server answered 404 for a paired project's id (reason=unknown_project, e.g. the server project
// was deleted or the pairing points at another server). That project has no company apps on the server, so the Mac
// answers with its own list instead of a 502 on every panel open (team health 15 Dec: 96 502s a day for two projects).
func (s companyAppsServer) fetchList(ctx context.Context, person string) (personCompanyAppsView, string) {
	var view personCompanyAppsView
	status, body, err := s.do(ctx, person, http.MethodGet, s.listRoute(), nil)
	switch {
	case err != nil:
		return view, "unreachable"
	case status == http.StatusUnauthorized:
		s.logListRefused(person, status, "sign_in", "unauthorized")
		return view, "sign_in"
	case status == http.StatusNotFound:
		reason := "no_list_route"
		if s.crewID != "" {
			reason = "unknown_project"
		}
		s.logListRefused(person, status, "not_on_server", reason)
		return view, "not_on_server"
	case status != http.StatusOK:
		s.logListRefused(person, status, "refused", "server_status")
		return view, "refused"
	}
	if json.Unmarshal(body, &view) != nil {
		s.logListRefused(person, status, "refused", "bad_json")
		return view, "refused"
	}
	if view.Apps == nil {
		view.Apps = []personCompanyApp{}
	}
	return view, "ok"
}

// fetchListWithCooldown reads the server's list live while short-circuiting
// when the server is in unreachable cooldown so outages do not stall for 10s (#6839).
func (s companyAppsServer) fetchListWithCooldown(ctx context.Context, person string) (personCompanyAppsView, string, bool) {
	key := companyAppsCooldownKey(person, s.conn.ID, s.crewID)
	now := time.Now()
	companyAppsCooldown.Lock()
	inBackoff := now.Before(companyAppsCooldown.failUntil[key])
	companyAppsCooldown.Unlock()
	if desktopProxyInCooldown(s.conn.ID) || inBackoff {
		return personCompanyAppsView{}, "unreachable", true
	}
	view, result := s.fetchList(ctx, person)
	companyAppsCooldown.Lock()
	if result == "unreachable" {
		companyAppsCooldown.failUntil[key] = time.Now().Add(companyAppsFailBackoff)
	} else {
		delete(companyAppsCooldown.failUntil, key)
	}
	companyAppsCooldown.Unlock()
	return view, result, false
}

// pairedCompanyApps answers the list for a paired Mac project from its server. handled is false when the project is
// not paired, or when its server project is not on that server (not_on_server), so the caller answers from the Mac.
func (api *StreamingAPI) pairedCompanyApps(ctx context.Context, person, workspace string) (personCompanyAppsView, bool, string) {
	src, ok, _ := companyAppsServerFor(person, workspace)
	if !ok || src.crewID == "" {
		return personCompanyAppsView{}, false, ""
	}
	key := companyAppsCooldownKey(person, src.conn.ID, src.crewID)
	companyAppsCooldown.Lock()
	_, remembered := companyAppsCooldown.notOnServer[key]
	companyAppsCooldown.Unlock()
	if remembered {
		logOnChange("company_apps_nos|"+person+"|"+src.crewID, "[COMPANY_APPS] event=list_skipped source=paired_server person=%s crew=%s server=%s reason=not_on_server_remembered asked_server=false", logUsernameForUserID(person), src.crewID, src.conn.Name)
		return personCompanyAppsView{}, false, "not_on_server"
	}
	started := time.Now()
	view, result, skippedCooldown := src.fetchListWithCooldown(ctx, person)
	elapsedMS := time.Since(started).Milliseconds()
	if skippedCooldown {
		logOnChange("company_apps_cd|"+person+"|"+src.crewID, "[COMPANY_APPS] event=list_skipped source=paired_server person=%s crew=%s server=%s reason=cooldown ms=%d", logUsernameForUserID(person), src.crewID, src.conn.Name, elapsedMS)
		return personCompanyAppsView{}, true, result
	}
	if result == "not_on_server" {
		// The paired server project doesn't exist there: answer from the Mac (handled=false), not with a 502, and
		// don't ask again until this Mac project's panel changes.
		if roots, found, err := crewStorageRoots(workspace); err == nil && found && roots.ID != "" {
			companyAppsCooldown.Lock()
			companyAppsCooldown.notOnServer[key] = roots.ID
			companyAppsCooldown.Unlock()
		}
		logOnChange("company_apps_paired|"+person+"|"+src.crewID, "[COMPANY_APPS] event=list source=paired_server person=%s crew=%s server=%s result=not_on_server fallback=mac_list", logUsernameForUserID(person), src.crewID, src.conn.Name)
		return personCompanyAppsView{}, false, result
	}
	log.Printf("[COMPANY_APPS] event=list source=paired_server person=%s crew=%s server=%s result=%s count=%d ms=%d", logUsernameForUserID(person), src.crewID, src.conn.Name, result, len(view.Apps), elapsedMS)
	if result != "ok" {
		return personCompanyAppsView{}, true, result
	}
	return view.withPrefs(loadCompanyAppsView(ctx, person)), true, "ok"
}

// macServerCompanyApps adds, for an unlinked Mac project, the apps of the server this Mac is signed in to. The Mac's
// own entries come first; names it already has are skipped.
func (api *StreamingAPI) macServerCompanyApps(ctx context.Context, person, workspace string, apps []companyApp) []companyApp {
	src, ok, reason := companyAppsServerFor(person, workspace)
	if reason == "not_mac" {
		return apps
	}
	if !ok || src.crewID != "" {
		logOnChange("company_apps|"+person+"|"+workspace, "[COMPANY_APPS] event=server_list_skipped person=%s workspace=%q reason=%s", logUsernameForUserID(person), workspace, reason)
		return apps
	}
	started := time.Now()
	view, result, skippedCooldown := src.fetchListWithCooldown(ctx, person)
	if skippedCooldown {
		logOnChange("company_apps_signed_cd|"+person+"|"+src.conn.ID, "[COMPANY_APPS] event=list_skipped source=signed_in_server person=%s server=%s reason=cooldown ms=%d", logUsernameForUserID(person), src.conn.Name, time.Since(started).Milliseconds())
		return apps
	}
	added := 0
	for _, app := range view.Apps {
		name := strings.TrimSpace(app.Name)
		if name == "" || slices.ContainsFunc(apps, func(have companyApp) bool { return strings.EqualFold(have.Name, name) }) {
			continue
		}
		apps = append(apps, companyApp{Name: name, AddedBy: "server"})
		added++
	}
	log.Printf("[COMPANY_APPS] event=list source=signed_in_server person=%s server=%s result=%s added=%d ms=%d", logUsernameForUserID(person), src.conn.Name, result, added, time.Since(started).Milliseconds())
	return apps
}

// forwardCompanyAppConnect sends a paired Mac project's Connect to its server and copies the answer back. handled is
// false when the project is not paired.
func (api *StreamingAPI) forwardCompanyAppConnect(w http.ResponseWriter, ctx context.Context, person, workspace, name string) bool {
	src, ok, _ := companyAppsServerFor(person, workspace)
	if !ok || src.crewID == "" {
		return false
	}
	status, body, err := src.do(ctx, person, http.MethodPost, "/api/company-apps/connect", map[string]string{"crew_id": src.crewID, "name": name})
	log.Printf("[COMPANY_APPS] event=connect_forwarded name=%q person=%s crew=%s server=%s status=%d ok=%t", name, logUsernameForUserID(person), src.crewID, src.conn.Name, status, err == nil && status == http.StatusOK)
	if err != nil {
		writeUsersError(w, http.StatusBadGateway, "Your company server could not be reached. Try again in a moment.")
		return true
	}
	if status == http.StatusUnauthorized {
		writeUsersError(w, http.StatusBadGateway, "Sign in to "+src.conn.Name+" again from Settings, then try again.")
		return true
	}
	if status == http.StatusOK {
		// The new account is a server Vault app of this project; list it on the next look instead of the cached list.
		clearCompanyAppsCooldown(person, src.conn.ID)
		serverVaultToolsCache.Lock()
		delete(serverVaultToolsCache.entries, serverVaultToolsCacheKey(person, src.conn.ID))
		serverVaultToolsCache.Unlock()
		publishCrewPanelForPerson(person)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
	return true
}
