package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// directRemotePlace summarizes one machine (This Mac or a connected SSH machine)
// covered by Mac-level Remote Control (#7423). Read-only status — no per-project
// or per-machine opt-out switches.
type directRemotePlace struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Kind           string `json:"kind"` // "local" | "ssh"
	Online         bool   `json:"online"`
	ProjectCount   int    `json:"project_count"`
	RelayedCount   int    `json:"relayed_count,omitempty"`
	ServerSignedIn *bool  `json:"server_signed_in,omitempty"`
}

type directRemoteServerRelayRequest struct {
	Enabled      bool   `json:"enabled"`
	ConnectionID string `json:"connection_id,omitempty"`
}

type localCrewProjectRef struct {
	ID    string
	Title string
}

const (
	directRemotePlacesCacheTTL     = 15 * time.Second
	directRemoteServerSyncInterval = 30 * time.Second
	directRemoteSSHCallTimeout     = 3 * time.Second
)

func remoteControlMachineDisplayName(c desktopConnection) string {
	if name := strings.TrimSpace(c.Name); name != "" {
		return name
	}
	if c.SSH != nil && strings.TrimSpace(c.SSH.Target) != "" {
		return sanitizeSSHDisplayName(c.SSH.Target, c.SSH.Target)
	}
	return c.ID
}

func remoteControlMachineOnline(c desktopConnection) bool {
	if c.Kind != desktopConnectionKindSSH {
		return false
	}
	if c.SSH != nil {
		if st, _ := sshTunnels.Status(c.ID); st == "online" {
			return true
		}
		if sshTunnels.ActiveSocket(c.ID) != "" {
			return true
		}
		if st, ok := remoteMachineRelayStatusFor(c.ID); ok && st.Online {
			return true
		}
		return false
	}
	if st, ok := remoteMachineRelayStatusFor(c.ID); ok && st.Online {
		return true
	}
	// Direct HTTP endpoint with saved token (used by local loopback/mock SSH daemons).
	return c.Token != "" && c.Server != "" && !strings.HasPrefix(c.Server, "ssh://")
}

func summarizePlacesCounts(places []directRemotePlace) (machines int, projects int) {
	machines = len(places)
	for _, p := range places {
		projects += p.ProjectCount
	}
	return machines, projects
}

func (m *directRemoteManager) logRemoteControlScopeLocked(mode string, on bool, connectionID string, places []directRemotePlace, force bool) {
	machines, projects := summarizePlacesCounts(places)
	if machines == 0 {
		machines = 1
	}
	key := fmt.Sprintf("%s|%t|%s|%d|%d", mode, on, connectionID, machines, projects)
	if !force && m.lastScopeLog == key {
		return
	}
	m.lastScopeLog = key
	if connectionID != "" {
		log.Printf("[REMOTE_CONTROL] event=scope mode=%s on=%t connection=%s machines=%d projects=%d", mode, on, connectionID, machines, projects)
		return
	}
	log.Printf("[REMOTE_CONTROL] event=scope mode=%s on=%t machines=%d projects=%d", mode, on, machines, projects)
}

func (m *directRemoteManager) effectiveServerRelayLocked() (enabled bool, connectionID string) {
	if m.serverRelayConfigured {
		return m.serverRelayEnabled, m.serverConnectionID
	}
	// First launch after upgrading to Mac-level Remote Control: if projects are
	// already relayed to a server, keep server relay ON seamlessly on that server.
	if existing := desktopRelayCrews(""); len(existing) > 0 {
		return true, existing[0].connection
	}
	return false, m.serverConnectionID
}

func (m *directRemoteManager) ServerRelayConfig() (enabled bool, connectionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadConfigLocked()
	return m.effectiveServerRelayLocked()
}

func (api *StreamingAPI) listLocalOwnedCrewProjects(ctx context.Context, owner string) []localCrewProjectRef {
	if api == nil || api.agentProfiles == nil || strings.TrimSpace(owner) == "" {
		return nil
	}
	profile, err := api.agentProfiles.Resolve(crewProfileID, 0, owner)
	if err != nil {
		return nil
	}
	claims := &UserClaims{UserID: owner, Username: owner}
	out := []localCrewProjectRef{}
	forEachProjectOfOwner(ctx, claims, profile, owner, false, readCrewProjectMetadata, func(_ string, manifest productProjectManifest) {
		if strings.TrimSpace(manifest.ID) == "" {
			return
		}
		out = append(out, localCrewProjectRef{
			ID:    strings.TrimSpace(manifest.ID),
			Title: firstNonEmptyTrimmed(manifest.Title, manifest.ID),
		})
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

type sshOwnSharedProjectsReply struct {
	Projects []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	} `json:"projects"`
}

type sshDesktopConnectionsReply struct {
	Connections []desktopConnection `json:"connections"`
}

func findMatchingServerConnectionID(conns []desktopConnection, serverURL string) string {
	want := strings.TrimRight(strings.TrimSpace(serverURL), "/")
	if want == "" {
		return ""
	}
	for _, c := range conns {
		if c.Kind == desktopConnectionKindSSH {
			continue
		}
		if strings.TrimRight(strings.TrimSpace(c.Server), "/") == want && strings.TrimSpace(c.ID) != "" {
			return strings.TrimSpace(c.ID)
		}
	}
	return ""
}

func (api *StreamingAPI) fetchSSHMachineProjects(ctx context.Context, owner string, sshConn desktopConnection) ([]localCrewProjectRef, error) {
	bounded, cancel := context.WithTimeout(ctx, directRemoteSSHCallTimeout)
	defer cancel()
	var reply sshOwnSharedProjectsReply
	if err := crewTeamRemoteJSON(bounded, owner, sshConn, http.MethodGet, "/api/agent-profiles/"+crewProfileID+"/own-shared-projects", nil, &reply); err != nil {
		return nil, err
	}
	out := make([]localCrewProjectRef, 0, len(reply.Projects))
	for _, p := range reply.Projects {
		id := strings.TrimSpace(p.ID)
		if id == "" {
			continue
		}
		out = append(out, localCrewProjectRef{ID: id, Title: firstNonEmptyTrimmed(p.Title, id)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (api *StreamingAPI) fetchSSHMachineServerConnectionID(ctx context.Context, owner string, sshConn desktopConnection, targetServerURL string) (string, error) {
	bounded, cancel := context.WithTimeout(ctx, directRemoteSSHCallTimeout)
	defer cancel()
	var reply sshDesktopConnectionsReply
	if err := crewTeamRemoteJSON(bounded, owner, sshConn, http.MethodGet, "/api/desktop-connections", nil, &reply); err != nil {
		return "", err
	}
	return findMatchingServerConnectionID(reply.Connections, targetServerURL), nil
}

func (api *StreamingAPI) collectDirectRemotePlaces(ctx context.Context, owner, targetServerURL string, prev []directRemotePlace) []directRemotePlace {
	prevByID := map[string]directRemotePlace{}
	for _, p := range prev {
		prevByID[p.ID] = p
	}

	localProjects := api.listLocalOwnedCrewProjects(ctx, owner)
	localRelayed := 0
	for _, p := range localProjects {
		if b, err := crewroot.ReadSync(p.ID); err == nil && b != nil && b.Side == "local" && b.Editing == "local" {
			if targetServerURL == "" || strings.TrimRight(b.PeerServer, "/") == strings.TrimRight(targetServerURL, "/") {
				localRelayed++
			}
		}
	}
	places := []directRemotePlace{{
		ID:           "local",
		Name:         desktopMacDisplayName(),
		Kind:         "local",
		Online:       true,
		ProjectCount: len(localProjects),
		RelayedCount: localRelayed,
	}}

	conns, err := readDesktopConnections(owner)
	if err != nil {
		return places
	}
	for _, c := range conns {
		if c.Kind != desktopConnectionKindSSH {
			continue
		}
		place := directRemotePlace{
			ID:     c.ID,
			Name:   remoteControlMachineDisplayName(c),
			Kind:   "ssh",
			Online: remoteControlMachineOnline(c),
		}
		if old, ok := prevByID[c.ID]; ok {
			place.ProjectCount = old.ProjectCount
			place.RelayedCount = old.RelayedCount
			place.ServerSignedIn = old.ServerSignedIn
		}
		if place.Online {
			if sshProjects, projErr := api.fetchSSHMachineProjects(ctx, owner, c); projErr == nil {
				place.ProjectCount = len(sshProjects)
			}
			if targetServerURL != "" {
				if sshServerID, connErr := api.fetchSSHMachineServerConnectionID(ctx, owner, c, targetServerURL); connErr == nil {
					signedIn := sshServerID != ""
					place.ServerSignedIn = &signedIn
				}
			}
		}
		places = append(places, place)
	}
	return places
}

func resolveServerConnectionForRemoteControl(owner, requestedID string) (desktopConnection, bool) {
	conns, err := readDesktopConnections(owner)
	if err != nil {
		return desktopConnection{}, false
	}
	requestedID = strings.TrimSpace(requestedID)
	var firstServer *desktopConnection
	for i := range conns {
		c := conns[i]
		if c.Kind == desktopConnectionKindSSH || strings.TrimSpace(c.Server) == "" {
			continue
		}
		if firstServer == nil {
			cp := c
			firstServer = &cp
		}
		if requestedID != "" && c.ID == requestedID {
			return c, true
		}
	}
	if requestedID == "" && firstServer != nil {
		return *firstServer, true
	}
	return desktopConnection{}, false
}

// StatusWithPlaces returns the Mac-level Remote Control status enriched with
// coverage for This Mac and every saved SSH machine (#7423).
func (m *directRemoteManager) StatusWithPlaces(ctx context.Context, api *StreamingAPI, owner string, forceRefresh bool) directRemoteStatusResponse {
	m.mu.Lock()
	m.loadConfigLocked()
	enabled, connID := m.effectiveServerRelayLocked()
	cached := append([]directRemotePlace(nil), m.cachedPlaces...)
	fresh := !forceRefresh && len(cached) > 0 && time.Since(m.cachedPlacesAt) < directRemotePlacesCacheTTL
	m.mu.Unlock()

	if !fresh && api != nil && strings.TrimSpace(owner) != "" {
		targetServerURL := ""
		if srv, ok := resolveServerConnectionForRemoteControl(owner, connID); ok {
			targetServerURL = srv.Server
		}
		places := api.collectDirectRemotePlaces(ctx, owner, targetServerURL, cached)
		m.mu.Lock()
		m.cachedPlaces = append([]directRemotePlace(nil), places...)
		m.cachedPlacesAt = time.Now()
		snap := m.snapshotLocked()
		snap.Places = append([]directRemotePlace(nil), places...)
		if enabled {
			m.logRemoteControlScopeLocked("server", true, connID, places, false)
		} else if m.status == directRemoteStatusOn {
			m.logRemoteControlScopeLocked("local", true, "", places, false)
		}
		m.mu.Unlock()
		return snap
	}

	m.mu.Lock()
	snap := m.snapshotLocked()
	if len(cached) > 0 {
		snap.Places = cached
	}
	m.mu.Unlock()
	return snap
}

// SetServerRelay turns Mac-level Via server Remote Control on or off and
// synchronizes all projects on This Mac and connected SSH machines (#7423).
func (m *directRemoteManager) SetServerRelay(ctx context.Context, api *StreamingAPI, owner string, req directRemoteServerRelayRequest) (directRemoteStatusResponse, int) {
	if !IsLocalMode() {
		return directRemoteStatusResponse{
			Status:  directRemoteStatusError,
			Error:   "Remote Control is only available in the local app.",
			Devices: []directRemoteDevice{},
		}, http.StatusNotFound
	}
	owner = strings.TrimSpace(owner)
	if owner == "" {
		owner = GetDefaultUserID()
	}

	var serverConn desktopConnection
	var targetConnID string
	if req.Enabled {
		c, ok := resolveServerConnectionForRemoteControl(owner, req.ConnectionID)
		if !ok {
			log.Printf("[REMOTE_CONTROL] event=server_relay_refused connection=%q reason=server_not_connected", strings.TrimSpace(req.ConnectionID))
			snap := m.StatusWithPlaces(ctx, api, owner, false)
			snap.ServerRelayError = "Sign in to a server first to use Via server Remote Control."
			return snap, http.StatusBadRequest
		}
		serverConn = c
		targetConnID = c.ID
	}

	m.mu.Lock()
	m.loadConfigLocked()
	prevEnabled, prevConnID := m.effectiveServerRelayLocked()
	if !req.Enabled {
		targetConnID = firstNonEmptyTrimmed(strings.TrimSpace(req.ConnectionID), prevConnID)
	}
	enabledVal := req.Enabled
	if err := m.saveConfigFullCandidateLocked(
		m.autoStart,
		m.method,
		m.domainURL,
		m.domainToken,
		m.effectiveScopeLocked(),
		m.allowedProjects,
		&enabledVal,
		targetConnID,
	); err != nil {
		log.Printf("[REMOTE_CONTROL] event=server_relay_save_failed enabled=%t connection=%s err=%v", req.Enabled, targetConnID, err)
		snap := m.snapshotLocked()
		snap.ServerRelayError = "Could not save Remote Control settings. Try again."
		m.mu.Unlock()
		return snap, http.StatusInternalServerError
	}
	m.serverRelayConfigured = true
	m.serverRelayEnabled = req.Enabled
	m.serverConnectionID = targetConnID
	m.serverRelaySyncing = true
	m.serverRelayErr = ""
	m.mu.Unlock()

	var syncErr error
	var places []directRemotePlace
	if req.Enabled {
		places, syncErr = api.syncMacRemoteServerRelay(ctx, owner, serverConn)
	} else {
		var prevConn desktopConnection
		var hasPrev bool
		if prevEnabled || targetConnID != "" {
			prevConn, hasPrev = resolveServerConnectionForRemoteControl(owner, targetConnID)
		}
		places, syncErr = api.disableMacRemoteServerRelay(ctx, owner, prevConn, hasPrev)
	}

	m.mu.Lock()
	m.serverRelaySyncing = false
	if syncErr != nil {
		m.serverRelayErr = syncErr.Error()
	} else {
		m.serverRelayErr = ""
	}
	if len(places) > 0 {
		m.cachedPlaces = append([]directRemotePlace(nil), places...)
		m.cachedPlacesAt = time.Now()
	}
	m.lastServerSyncAt = time.Now()
	m.logRemoteControlScopeLocked("server", req.Enabled, targetConnID, places, true)
	snap := m.snapshotLocked()
	snap.Places = append([]directRemotePlace(nil), places...)
	m.mu.Unlock()

	notifyDirectRemoteStateChanged()
	return snap, http.StatusOK
}

// syncMacRemoteServerRelay relays every owned project on This Mac and every
// online connected SSH machine to serverConn (#7423).
func (api *StreamingAPI) syncMacRemoteServerRelay(ctx context.Context, owner string, serverConn desktopConnection) ([]directRemotePlace, error) {
	if api == nil || !IsLocalMode() {
		return nil, nil
	}
	if !desktopServerSupportsRelay(ctx, owner, serverConn) {
		log.Printf("[REMOTE_CONTROL] event=server_relay_refused connection=%s reason=server_unsupported", serverConn.ID)
		places := api.collectDirectRemotePlaces(ctx, owner, serverConn.Server, nil)
		return places, fmt.Errorf("This server needs an update before Remote Control can sync projects.")
	}

	localProjects := api.listLocalOwnedCrewProjects(ctx, owner)
	localRelayed := 0
	var firstErr error
	for _, p := range localProjects {
		b, err := crewroot.ReadSync(p.ID)
		if err == nil && b != nil && b.Side == "local" {
			if strings.TrimRight(b.PeerServer, "/") == strings.TrimRight(serverConn.Server, "/") {
				localRelayed++
			}
			continue
		}
		if err := api.createDesktopCrewRelayTwin(ctx, owner, serverConn, p.ID, p.Title); err != nil {
			log.Printf("[REMOTE_CONTROL] event=local_relay_failed project=%s connection=%s err=%v", p.ID, serverConn.ID, err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		localRelayed++
	}

	places := []directRemotePlace{{
		ID:           "local",
		Name:         desktopMacDisplayName(),
		Kind:         "local",
		Online:       true,
		ProjectCount: len(localProjects),
		RelayedCount: localRelayed,
	}}

	conns, err := readDesktopConnections(owner)
	if err != nil {
		return places, firstErr
	}
	for _, c := range conns {
		if c.Kind != desktopConnectionKindSSH {
			continue
		}
		place := directRemotePlace{
			ID:     c.ID,
			Name:   remoteControlMachineDisplayName(c),
			Kind:   "ssh",
			Online: remoteControlMachineOnline(c),
		}
		if !place.Online {
			logOnChange("rc_ssh_offline|"+c.ID, "[REMOTE_CONTROL] event=ssh_relay_skipped machine=%s connection=%s reason=offline", c.ID, serverConn.ID)
			places = append(places, place)
			continue
		}
		sshProjects, projErr := api.fetchSSHMachineProjects(ctx, owner, c)
		if projErr != nil {
			logOnChange("rc_ssh_projerr|"+c.ID, "[REMOTE_CONTROL] event=ssh_relay_skipped machine=%s connection=%s reason=projects_unavailable err=%v", c.ID, serverConn.ID, projErr)
			places = append(places, place)
			continue
		}
		place.ProjectCount = len(sshProjects)

		sshServerConnID, connErr := api.fetchSSHMachineServerConnectionID(ctx, owner, c, serverConn.Server)
		if connErr != nil {
			logOnChange("rc_ssh_connerr|"+c.ID, "[REMOTE_CONTROL] event=ssh_relay_skipped machine=%s connection=%s reason=connections_unavailable err=%v", c.ID, serverConn.ID, connErr)
			places = append(places, place)
			continue
		}
		if sshServerConnID == "" {
			signedIn := false
			place.ServerSignedIn = &signedIn
			logOnChange("rc_ssh_nosignin|"+c.ID+"|"+serverConn.ID, "[REMOTE_CONTROL] event=ssh_relay_skipped machine=%s connection=%s reason=not_signed_in_to_server", c.ID, serverConn.ID)
			places = append(places, place)
			continue
		}
		signedIn := true
		place.ServerSignedIn = &signedIn

		relayed := 0
		for _, sp := range sshProjects {
			bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
			route := "/api/desktop-connections/" + url.PathEscape(sshServerConnID) + "/crew-sync/" + url.PathEscape(sp.ID)
			err := crewTeamRemoteJSON(bounded, owner, c, http.MethodPost, route, map[string]string{"action": "relay"}, nil)
			cancel()
			if err != nil {
				log.Printf("[REMOTE_CONTROL] event=ssh_project_relay_failed machine=%s project=%s connection=%s err=%v", c.ID, sp.ID, serverConn.ID, err)
				continue
			}
			relayed++
		}
		place.RelayedCount = relayed
		places = append(places, place)
	}
	return places, firstErr
}

// disableMacRemoteServerRelay turns off non-Team relay twins on This Mac and
// online connected SSH machines when Mac-level Via server Remote Control is switched off.
func (api *StreamingAPI) disableMacRemoteServerRelay(ctx context.Context, owner string, serverConn desktopConnection, hasServer bool) ([]directRemotePlace, error) {
	if api == nil || !IsLocalMode() {
		return nil, nil
	}
	localProjects := api.listLocalOwnedCrewProjects(ctx, owner)
	var firstErr error
	if hasServer {
		for _, p := range localProjects {
			b, err := crewroot.ReadSync(p.ID)
			if err != nil || b == nil || b.Side != "local" || b.Mode != "relay" || b.Editing != "local" || b.PendingAction != "" {
				continue
			}
			if b.ConnectionID != serverConn.ID && strings.TrimRight(b.PeerServer, "/") != strings.TrimRight(serverConn.Server, "/") {
				continue
			}
			if crewTeamKeepsMacOnline(p.ID) {
				log.Printf("[REMOTE_CONTROL] event=local_offline_skipped project=%s reason=team_on", p.ID)
				continue
			}
			_ = writeCrewTeamState(p.ID, func(s *crewTeamLocalState) { s.PreviousProject = b.PeerProjectID })
			if _, err := desktopCrewSyncCall(ctx, owner, &serverConn, b.PeerProjectID, crewSyncRequest{Action: "unpair", PairID: b.PairID}); err != nil {
				log.Printf("[REMOTE_CONTROL] event=local_offline_failed project=%s err=%v", p.ID, err)
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			shared := readMacSharedAgents(p.ID)
			_ = removeCrewSyncFiles(p.ID)
			if len(shared) > 0 {
				_ = writeMacSharedAgents(p.ID, shared)
			}
		}

		if conns, err := readDesktopConnections(owner); err == nil {
			for _, c := range conns {
				if c.Kind != desktopConnectionKindSSH || !remoteControlMachineOnline(c) {
					continue
				}
				sshServerConnID, connErr := api.fetchSSHMachineServerConnectionID(ctx, owner, c, serverConn.Server)
				if connErr != nil || sshServerConnID == "" {
					continue
				}
				sshProjects, projErr := api.fetchSSHMachineProjects(ctx, owner, c)
				if projErr != nil {
					continue
				}
				for _, sp := range sshProjects {
					bounded, cancel := context.WithTimeout(ctx, 8*time.Second)
					route := "/api/desktop-connections/" + url.PathEscape(sshServerConnID) + "/crew-sync/" + url.PathEscape(sp.ID)
					_ = crewTeamRemoteJSON(bounded, owner, c, http.MethodPost, route, map[string]string{"action": "offline"}, nil)
					cancel()
				}
			}
		}
	}

	targetServerURL := ""
	if hasServer {
		targetServerURL = serverConn.Server
	}
	places := api.collectDirectRemotePlaces(ctx, owner, targetServerURL, nil)
	return places, firstErr
}

// syncMacRemoteServerRelayPeriodic ensures newly created local projects and newly
// added SSH machines are picked up automatically while Mac-level Via server
// Remote Control is enabled (#7423).
func (api *StreamingAPI) syncMacRemoteServerRelayPeriodic(ctx context.Context, owner string) {
	if api == nil || !IsLocalMode() {
		return
	}
	directRemote.mu.Lock()
	directRemote.loadConfigLocked()
	enabled, connID := directRemote.effectiveServerRelayLocked()
	if !enabled || directRemote.serverRelaySyncing || time.Since(directRemote.lastServerSyncAt) < directRemoteServerSyncInterval {
		directRemote.mu.Unlock()
		return
	}
	directRemote.serverRelaySyncing = true
	directRemote.mu.Unlock()

	defer func() {
		directRemote.mu.Lock()
		directRemote.serverRelaySyncing = false
		directRemote.lastServerSyncAt = time.Now()
		directRemote.mu.Unlock()
	}()

	serverConn, ok := resolveServerConnectionForRemoteControl(owner, connID)
	if !ok {
		return
	}
	syncCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	places, err := api.syncMacRemoteServerRelay(syncCtx, owner, serverConn)
	directRemote.mu.Lock()
	if err != nil {
		directRemote.serverRelayErr = err.Error()
	} else {
		directRemote.serverRelayErr = ""
	}
	if len(places) > 0 {
		directRemote.cachedPlaces = append([]directRemotePlace(nil), places...)
		directRemote.cachedPlacesAt = time.Now()
	}
	directRemote.logRemoteControlScopeLocked("server", true, serverConn.ID, places, false)
	directRemote.mu.Unlock()
}
