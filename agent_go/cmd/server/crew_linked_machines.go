package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	linkedMachinePrefix     = "machine:"
	linkedMachineSideSSH    = "ssh"
	linkedMachineSideDevice = "device"
)

// savedLinkedMachineProject stores one cross-machine agent-only link in workflow.json
// (`linked_machine_projects`). It grants agent discovery and messaging reach only —
// never file access, database access, or function execution.
type savedLinkedMachineProject struct {
	Side         string   `json:"side"`
	ConnectionID string   `json:"connection_id,omitempty"`
	DeviceID     string   `json:"device_id,omitempty"`
	MachineName  string   `json:"machine_name,omitempty"`
	ProjectID    string   `json:"project_id"`
	ProjectName  string   `json:"project_name,omitempty"`
	Workspace    string   `json:"workspace_path,omitempty"`
	Folder        string   `json:"folder,omitempty"` // where its files are on the SSH machine
	CompanyServer string   `json:"company_server,omitempty"`
	Agents        []string `json:"agents,omitempty"`
	LinkedBack    bool     `json:"linked_back,omitempty"`
	// Team is the linked Mac project's Team, on a machine's side of the link (crew_machine_team.go).
	Team *linkedMachineTeam `json:"team,omitempty"`
}

type linkedMachineSaveMeta struct {
	MachineName         string
	ProjectName         string
	RemoteWorkspacePath string
	Folder              string
	CompanyServer       string
	SkipLinkBack        bool
	Team                *linkedMachineTeam // nil: not said, keep what is saved
}

type sshRemoteCrewProject struct {
	ID            string
	Name          string
	WorkspacePath string
	Icon          string
	OwnerName     string
	Folder        string
}

func validLinkedMachineSegment(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 128 {
		return false
	}
	return !strings.ContainsAny(s, ":/\\\r\n\t \x00")
}

func formatLinkedMachineTarget(side, scopeID, projectID string) string {
	return linkedMachinePrefix + strings.TrimSpace(side) + ":" + strings.TrimSpace(scopeID) + ":" + strings.TrimSpace(projectID)
}

func parseLinkedMachineTarget(raw string) (side, scopeID, projectID string, ok bool) {
	rest, hasPrefix := strings.CutPrefix(strings.TrimSpace(raw), linkedMachinePrefix)
	if !hasPrefix {
		return "", "", "", false
	}
	side, tail, ok := strings.Cut(rest, ":")
	if !ok || (side != linkedMachineSideSSH && side != linkedMachineSideDevice) {
		return "", "", "", false
	}
	scopeID, projectID, ok = strings.Cut(tail, ":")
	if !ok || !validLinkedMachineSegment(scopeID) || !validLinkedMachineSegment(projectID) {
		return "", "", "", false
	}
	return side, scopeID, projectID, true
}

func parseLinkedDeviceAgentTarget(raw string) (deviceID, projectID, selector string, ok bool) {
	rest, hasPrefix := strings.CutPrefix(strings.TrimSpace(raw), linkedMachinePrefix+linkedMachineSideDevice+":")
	if !hasPrefix {
		return "", "", "", false
	}
	deviceID, tail, ok := strings.Cut(rest, ":")
	if !ok || !validLinkedMachineSegment(deviceID) {
		return "", "", "", false
	}
	projectID, selector, ok = strings.Cut(tail, ":")
	selector = strings.TrimSpace(selector)
	if !ok || !validLinkedMachineSegment(projectID) || selector == "" || len(selector) > 256 || strings.ContainsAny(selector, "\r\n\t\x00") {
		return "", "", "", false
	}
	return deviceID, projectID, selector, true
}

func isLinkedMachineTarget(raw string) bool {
	return strings.HasPrefix(strings.TrimSpace(raw), linkedMachinePrefix)
}

func linkedMachineReachKey(side, scopeID, projectID string) string {
	side, scopeID, projectID = strings.TrimSpace(side), strings.TrimSpace(scopeID), strings.TrimSpace(projectID)
	if (side != linkedMachineSideSSH && side != linkedMachineSideDevice) || scopeID == "" || projectID == "" {
		return ""
	}
	return side + ":" + scopeID + ":" + projectID
}

func (m savedLinkedMachineProject) scopeID() string {
	if m.Side == linkedMachineSideSSH {
		return strings.TrimSpace(m.ConnectionID)
	}
	return strings.TrimSpace(m.DeviceID)
}

func (m savedLinkedMachineProject) reachKey() string {
	return linkedMachineReachKey(m.Side, m.scopeID(), m.ProjectID)
}

func (m savedLinkedMachineProject) targetRef() string {
	return formatLinkedMachineTarget(m.Side, m.scopeID(), m.ProjectID)
}

func normalizeSavedLinkedMachineProject(in savedLinkedMachineProject) (savedLinkedMachineProject, bool) {
	in.Side = strings.TrimSpace(in.Side)
	in.ConnectionID = strings.TrimSpace(in.ConnectionID)
	in.DeviceID = strings.TrimSpace(in.DeviceID)
	in.MachineName = cleanAgentLabel(in.MachineName)
	in.ProjectID = strings.TrimSpace(in.ProjectID)
	in.ProjectName = cleanAgentLabel(in.ProjectName)
	in.Workspace = strings.TrimSpace(in.Workspace)
	in.CompanyServer = normalizeCompanyServerHost(in.CompanyServer)
	in.Agents = normalizeLinkedAgentIDs(in.Agents)
	switch in.Side {
	case linkedMachineSideSSH:
		if !validLinkedMachineSegment(in.ConnectionID) || !validLinkedMachineSegment(in.ProjectID) {
			return savedLinkedMachineProject{}, false
		}
		in.DeviceID = ""
	case linkedMachineSideDevice:
		if !validLinkedMachineSegment(in.DeviceID) || !validLinkedMachineSegment(in.ProjectID) {
			return savedLinkedMachineProject{}, false
		}
		in.ConnectionID = ""
	default:
		return savedLinkedMachineProject{}, false
	}
	return in, true
}

func decodeLinkedMachineProjectsRaw(raw any) []savedLinkedMachineProject {
	if raw == nil {
		return nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var parsed []savedLinkedMachineProject
	if err := json.Unmarshal(encoded, &parsed); err != nil {
		return nil
	}
	seen := map[string]bool{}
	out := make([]savedLinkedMachineProject, 0, len(parsed))
	for _, entry := range parsed {
		clean, ok := normalizeSavedLinkedMachineProject(entry)
		if !ok {
			continue
		}
		key := clean.reachKey()
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	return out
}

func readSavedLinkedMachineProjects(ctx context.Context, workspacePath string) ([]savedLinkedMachineProject, error) {
	workspacePath = strings.TrimSpace(workspacePath)
	if workspacePath == "" {
		return nil, nil
	}
	raw, exists, err := readProjectRuntimeManifest(ctx, crewProfileID, workspacePath)
	if err != nil {
		return nil, err
	}
	if !exists || strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var doc struct {
		LinkedMachineProjects []savedLinkedMachineProject `json:"linked_machine_projects"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, fmt.Errorf("decode linked_machine_projects: %w", err)
	}
	if len(doc.LinkedMachineProjects) == 0 {
		return nil, nil
	}
	seen := map[string]bool{}
	out := make([]savedLinkedMachineProject, 0, len(doc.LinkedMachineProjects))
	for _, entry := range doc.LinkedMachineProjects {
		clean, ok := normalizeSavedLinkedMachineProject(entry)
		if !ok {
			continue
		}
		key := clean.reachKey()
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	return out, nil
}

func savedLinkedMachineProjectAccessible(ctx context.Context, sourceRoot string, m savedLinkedMachineProject) (bool, string) {
	clean, ok := normalizeSavedLinkedMachineProject(m)
	if !ok {
		return false, "invalid_target"
	}
	if clean.Side == linkedMachineSideDevice {
		if clean.CompanyServer != "" {
			if !IsLocalMode() {
				return false, "not_local_mode"
			}
			owner := ""
			if claims := GetUserFromContext(ctx); claims != nil && strings.TrimSpace(claims.UserID) != "" {
				owner = claims.UserID
			} else if crewOwner, ok := crewProjectOwnerID(sourceRoot); ok && crewOwner != "" {
				owner = crewOwner
			} else {
				owner = GetDefaultUserID()
			}
			if owner == "" || !slices.Contains(localCompanyServerHosts(owner), clean.CompanyServer) {
				return false, "different_company_server"
			}
		}
		return true, ""
	}
	if !IsLocalMode() {
		return false, "not_local_mode"
	}
	owner := ""
	if claims := GetUserFromContext(ctx); claims != nil && strings.TrimSpace(claims.UserID) != "" {
		owner = claims.UserID
	} else if crewOwner, ok := crewProjectOwnerID(sourceRoot); ok && crewOwner != "" {
		owner = crewOwner
	} else {
		owner = GetDefaultUserID()
	}
	if owner == "" {
		return false, "no_viewer"
	}
	conn, err := desktopConnectionFor(owner, clean.ConnectionID)
	if err != nil {
		return false, "connection_missing"
	}
	if conn.Kind != desktopConnectionKindSSH {
		return false, "not_ssh_connection"
	}
	return true, ""
}

func desktopMachineDisplayName() string {
	host, err := os.Hostname()
	if err != nil {
		return "This Mac"
	}
	host = strings.TrimSpace(strings.TrimSuffix(host, ".local"))
	if host == "" {
		return "This Mac"
	}
	return cleanAgentLabel(host)
}

func readProjectDisplayName(ctx context.Context, workspacePath, fallback string) string {
	if raw, exists, err := readFileFromWorkspace(ctx, filepath.ToSlash(filepath.Join(strings.TrimSuffix(workspacePath, "/"), "product.json"))); err == nil && exists {
		var manifest productProjectManifest
		if json.Unmarshal([]byte(raw), &manifest) == nil {
			if title := strings.TrimSpace(manifest.displayTitle()); title != "" {
				return title
			}
		}
	}
	return firstNonEmptyTrimmed(fallback, filepath.Base(workspacePath))
}

func sshConnectionDisplayName(conn desktopConnection) string {
	target := ""
	if conn.SSH != nil {
		target = sanitizeSSHDisplayName(conn.SSH.Target, conn.SSH.Target)
	}
	return firstNonEmptyTrimmed(conn.Name, target, "SSH machine")
}

func fetchSSHConnectionProjects(ctx context.Context, owner string, conn desktopConnection) ([]sshRemoteCrewProject, error) {
	if conn.Kind != desktopConnectionKindSSH {
		return nil, fmt.Errorf("not an SSH connection")
	}
	bounded, cancel := context.WithTimeout(ctx, desktopAgentNetworkTimeout)
	defer cancel()
	var resp struct {
		Workspaces []struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			WorkspacePath string `json:"workspace_path"`
			Icon          string `json:"icon"`
			OwnerName     string `json:"owner_name"`
			Folder        string `json:"folder"`
		} `json:"workspaces"`
	}
	if err := crewTeamRemoteJSON(bounded, owner, conn, http.MethodPost, "/api/workspaces", map[string]any{"action": "list"}, &resp); err != nil {
		return nil, err
	}
	out := make([]sshRemoteCrewProject, 0, len(resp.Workspaces))
	for _, w := range resp.Workspaces {
		id := strings.TrimSpace(w.ID)
		if id == "" {
			continue
		}
		out = append(out, sshRemoteCrewProject{
			ID:            id,
			Name:          firstNonEmptyTrimmed(w.Name, id),
			WorkspacePath: strings.TrimSpace(w.WorkspacePath),
			Icon:          strings.TrimSpace(w.Icon),
			OwnerName:     strings.TrimSpace(w.OwnerName),
			Folder:        strings.TrimSpace(w.Folder),
		})
	}
	return out, nil
}

func machineDeviceAgentCandidates(owner, crewID, deviceTab, sessionID string) []string {
	var out []string
	if sessionID = strings.TrimSpace(sessionID); sessionID != "" {
		out = append(out, sessionID)
	}
	crewID = strings.TrimSpace(crewID)
	deviceTab = strings.TrimSpace(deviceTab)
	if crewID == "" || deviceTab == "" {
		return out
	}
	out = append(out, deviceTab)
	if deviceTab == macDefaultTab {
		out = append(out, crewID, crewOwnerDefaultAgentKey(crewID), crewID+":default")
		if owner != "" {
			out = append(out, crewOwnerDefaultChatKey(crewID, owner))
		}
	} else {
		out = append(out, crewAgentTabKey(crewID, deviceTab))
	}
	return out
}

func machineSelectorMatchesAllowSet(allow map[string]bool, crewID string, candidates []string) bool {
	if len(allow) == 0 {
		return false
	}
	for _, c := range candidates {
		clean := strings.ToLower(strings.TrimSpace(c))
		if clean == "" {
			continue
		}
		if allow[clean] {
			return true
		}
		if tab := crewAgentKeyTab(c); tab != "" && allow[strings.ToLower(tab)] {
			return true
		}
	}
	// Also match selectors saved as Mac conversation keys (e.g. "<crewID>:chat:<tab>" or "<crewID>:user:<owner>")
	// when a candidate only carries the normalized tab key.
	if crewID != "" {
		candSet := map[string]bool{}
		for _, c := range candidates {
			if clean := strings.ToLower(strings.TrimSpace(c)); clean != "" {
				candSet[clean] = true
			}
		}
		crewPrefix := strings.ToLower(crewID) + ":user:"
		for sel := range allow {
			if tab := crewAgentKeyTab(sel); tab != "" && candSet[strings.ToLower(tab)] {
				return true
			}
			if strings.HasPrefix(sel, crewPrefix) && candSet[macDefaultTab] {
				return true
			}
		}
	}
	return false
}

func saveLinkedMachineProject(ctx context.Context, userID, sourceProjectID, sourceWorkspace, targetRef string, meta linkedMachineSaveMeta, agents []string, mergeAgents bool) (crewLinkedProjectItem, bool, error) {
	if !crewProjectOwnedByCaller(userID, sourceWorkspace) {
		log.Printf("[CREW_LINK] event=refused action=link_machine source=%s target=%s by=%s reason=not_owner", canonicalCrewWorkspaceRoot(sourceWorkspace), strings.TrimSpace(targetRef), sanitizeUserIDForPath(userID))
		return crewLinkedProjectItem{}, false, errors.New("only the project owner or a co-owner can change linked projects")
	}
	if claims := GetUserFromContext(ctx); claims != nil && claims.AccessToken != nil {
		if !claims.AccessToken.Allows("crews:read") || !claims.AccessToken.Allows("crews:write") {
			return crewLinkedProjectItem{}, false, errors.New("this connection does not allow linking that project")
		}
	}
	side, scopeID, targetProjectID, ok := parseLinkedMachineTarget(targetRef)
	if !ok {
		return crewLinkedProjectItem{}, false, errors.New("invalid machine project link target")
	}

	var (
		conn            desktopConnection
		entry           savedLinkedMachineProject
		targetItem      crewLinkedProjectItem
		upgradedFromSSH bool
		legacySSHKey    string
		upgradedSrvConn desktopConnection
		upgradedSrvHost string
		upgradedDevID   string
	)
	switch side {
	case linkedMachineSideSSH:
		if !IsLocalMode() {
			return crewLinkedProjectItem{}, false, errors.New("SSH machine links are only available in the desktop app")
		}
		var err error
		conn, err = desktopConnectionFor(userID, scopeID)
		if err != nil || conn.Kind != desktopConnectionKindSSH {
			log.Printf("[CREW_LINK] event=refused action=link_machine source=%s target=%s by=%s reason=connection_missing", canonicalCrewWorkspaceRoot(sourceWorkspace), targetRef, sanitizeUserIDForPath(userID))
			return crewLinkedProjectItem{}, false, errors.New("SSH machine not found or disconnected")
		}
		projects, err := fetchSSHConnectionProjects(ctx, userID, conn)
		if err != nil {
			log.Printf("[CREW_LINK] event=refused action=link_machine source=%s target=%s by=%s reason=machine_unreachable", canonicalCrewWorkspaceRoot(sourceWorkspace), targetRef, sanitizeUserIDForPath(userID))
			return crewLinkedProjectItem{}, false, fmt.Errorf("could not reach %s to verify project: %w", sshConnectionDisplayName(conn), err)
		}
		var matched *sshRemoteCrewProject
		for i := range projects {
			if projects[i].ID == targetProjectID {
				matched = &projects[i]
				break
			}
		}
		if matched == nil {
			log.Printf("[CREW_LINK] event=refused action=link_machine source=%s target=%s by=%s reason=project_not_found", canonicalCrewWorkspaceRoot(sourceWorkspace), targetRef, sanitizeUserIDForPath(userID))
			return crewLinkedProjectItem{}, false, errors.New("project not found or not accessible on SSH machine")
		}
		machineName := sshConnectionDisplayName(conn)
		entry = savedLinkedMachineProject{
			Side:         linkedMachineSideSSH,
			ConnectionID: conn.ID,
			MachineName:  machineName,
			ProjectID:    matched.ID,
			ProjectName:  matched.Name,
			Workspace:    matched.WorkspacePath,
			Folder:       firstNonEmptyTrimmed(matched.Folder, meta.Folder),
		}
		targetItem = crewLinkedProjectItem{
			ID:                  matched.ID,
			Name:                matched.Name,
			WorkspacePath:       formatLinkedMachineTarget(linkedMachineSideSSH, conn.ID, matched.ID),
			Owner:               firstNonEmptyTrimmed(matched.OwnerName, machineName),
			Access:              "owner",
			Icon:                matched.Icon,
			ConnectionID:        conn.ID,
			MachineName:         machineName,
			RemoteWorkspacePath: matched.WorkspacePath,
			Folder:              entry.Folder,
			CanLinkBack:         true,
		}
		// D2 (#7453): if both sides share a company server, upgrade to canonical machine:device:<deviceID>:
		// and upsert into POST /api/unified-links; keep machine:ssh: strictly for offline/no-server fallback.
		if srvConn, srvHost, remoteDevID, fallbackReason := resolveSharedCompanyServerForSSH(ctx, userID, sourceWorkspace, conn, matched.ID, true); fallbackReason == "" {
			upgradedSrvConn = srvConn
			upgradedSrvHost = srvHost
			upgradedDevID = remoteDevID
			legacySSHKey = linkedMachineReachKey(linkedMachineSideSSH, conn.ID, matched.ID)
		}
	case linkedMachineSideDevice:
		if localDevice := desktopMachineID(); localDevice != "" && scopeID == localDevice {
			log.Printf("[CREW_LINK] event=refused action=link_machine side=device source=%s target=%s by=%s reason=same_machine", canonicalCrewWorkspaceRoot(sourceWorkspace), targetRef, sanitizeUserIDForPath(userID))
			return crewLinkedProjectItem{}, false, errors.New("cannot cross-machine link a project to the same machine")
		}
		wantServer := normalizeCompanyServerHost(meta.CompanyServer)
		verifiedMachineName := ""
		verifiedProjectName := ""
		if wantServer != "" {
			localServers := localCompanyServerHosts(userID)
			if !slices.Contains(localServers, wantServer) {
				log.Printf("[CREW_LINK] event=refused action=link_machine side=device source=%s target=%s by=%s reason=different_company_server want_server=%q local_servers=%q", canonicalCrewWorkspaceRoot(sourceWorkspace), targetRef, sanitizeUserIDForPath(userID), wantServer, localServers)
				return crewLinkedProjectItem{}, false, errors.New("both machines must be signed in to the same company server")
			}
			vHost, vMachine, vProject, verified := verifyCompanyServerDeviceProject(ctx, userID, scopeID, targetProjectID, wantServer)
			if !verified {
				log.Printf("[CREW_LINK] event=refused action=link_machine side=device source=%s target=%s by=%s reason=different_company_server want_server=%q verified_in_directory=false", canonicalCrewWorkspaceRoot(sourceWorkspace), targetRef, sanitizeUserIDForPath(userID), wantServer)
				return crewLinkedProjectItem{}, false, errors.New("target project was not found on the shared company server")
			}
			wantServer = vHost
			verifiedMachineName = vMachine
			verifiedProjectName = vProject
		} else if !meta.SkipLinkBack && len(localCompanyServerConnections(userID)) > 0 && !isDirectLocalMacDevice(ctx, userID, scopeID) {
			vHost, vMachine, vProject, verified := verifyCompanyServerDeviceProject(ctx, userID, scopeID, targetProjectID, "")
			if !verified {
				log.Printf("[CREW_LINK] event=refused action=link_machine side=device source=%s target=%s by=%s reason=different_company_server verified_in_directory=false", canonicalCrewWorkspaceRoot(sourceWorkspace), targetRef, sanitizeUserIDForPath(userID))
				return crewLinkedProjectItem{}, false, errors.New("target project was not found on the shared company server")
			}
			wantServer = vHost
			verifiedMachineName = vMachine
			verifiedProjectName = vProject
		}
		machineName := firstNonEmptyTrimmed(cleanAgentLabel(meta.MachineName), cleanAgentLabel(verifiedMachineName), "Mac")
		projectName := firstNonEmptyTrimmed(cleanAgentLabel(meta.ProjectName), cleanAgentLabel(verifiedProjectName), targetProjectID)
		entry = savedLinkedMachineProject{
			Side:          linkedMachineSideDevice,
			DeviceID:      scopeID,
			MachineName:   machineName,
			ProjectID:     targetProjectID,
			ProjectName:   projectName,
			Workspace:     strings.TrimSpace(meta.RemoteWorkspacePath),
			CompanyServer: wantServer,
			LinkedBack:    true,
			Team:          meta.Team,
		}
		targetItem = crewLinkedProjectItem{
			ID:                  targetProjectID,
			Name:                projectName,
			WorkspacePath:       formatLinkedMachineTarget(linkedMachineSideDevice, scopeID, targetProjectID),
			Owner:               machineName,
			Access:              "owner",
			DeviceID:            scopeID,
			MachineName:         machineName,
			CompanyServer:       wantServer,
			RemoteWorkspacePath: entry.Workspace,
			CanLinkBack:         true,
			LinkedBack:          true,
		}
	}

	cleanAgents := normalizeLinkedAgentIDs(agents)
	srcProjID := firstNonEmptyTrimmed(sourceProjectID, crewProjectIDOfRoot(sourceWorkspace))
	// If saving an SSH link whose sides share a company server, upsert into POST /api/unified-links first.
	// Only switch the persisted entry to machine:device: when the canonical upsert succeeds; otherwise
	// fall back cleanly to machine:ssh: with reason=offline_fallback (#7453).
	if side == linkedMachineSideSSH && upgradedDevID != "" && upgradedSrvHost != "" && srcProjID != "" && desktopMachineID() != "" {
		upsertAgents := cleanAgents
		if mergeAgents {
			if prevSaved, readErr := readSavedLinkedMachineProjects(ctx, sourceWorkspace); readErr == nil {
				targetDevKey := linkedMachineReachKey(linkedMachineSideDevice, upgradedDevID, targetProjectID)
				for _, cur := range prevSaved {
					if cur.reachKey() == targetDevKey || cur.reachKey() == legacySSHKey {
						upsertAgents = mergeMigratedAgentScopes(cur.Agents, upsertAgents)
					}
				}
			}
		}
		if upsertErr := upsertUnifiedDeviceLink(ctx, userID, upgradedSrvConn, desktopMachineID(), srcProjID, upgradedDevID, targetProjectID, upsertAgents); upsertErr == nil {
			upgradedFromSSH = true
			entry = savedLinkedMachineProject{
				Side:          linkedMachineSideDevice,
				DeviceID:      upgradedDevID,
				MachineName:   entry.MachineName,
				ProjectID:     entry.ProjectID,
				ProjectName:   entry.ProjectName,
				Workspace:     entry.Workspace,
				Folder:        entry.Folder,
				CompanyServer: upgradedSrvHost,
				LinkedBack:    true,
			}
			targetItem.WorkspacePath = formatLinkedMachineTarget(linkedMachineSideDevice, upgradedDevID, entry.ProjectID)
			targetItem.DeviceID = upgradedDevID
			targetItem.CompanyServer = upgradedSrvHost
			targetItem.LinkedBack = true
		} else {
			log.Printf("[CREW_LINK] event=ssh_migration_deferred source=%s target=%s server=%q reason=offline_fallback err=%q", canonicalCrewWorkspaceRoot(sourceWorkspace), legacySSHKey, upgradedSrvHost, upsertErr.Error())
		}
	}

	alreadyLinked := false
	finalAgents := cleanAgents
	err := mutateProjectRuntimeManifest(ctx, crewProfileID, sourceWorkspace, func(manifest, _ map[string]any) (bool, error) {
		existing := decodeLinkedMachineProjectsRaw(manifest["linked_machine_projects"])
		if upgradedFromSSH && legacySSHKey != "" {
			filtered := make([]savedLinkedMachineProject, 0, len(existing))
			for _, cur := range existing {
				if cur.reachKey() == legacySSHKey {
					alreadyLinked = true
					if mergeAgents {
						cleanAgents = mergeMigratedAgentScopes(cur.Agents, cleanAgents)
					}
					entry.Folder = firstNonEmptyTrimmed(entry.Folder, cur.Folder)
					if entry.Team == nil {
						entry.Team = cur.Team
					}
					continue
				}
				filtered = append(filtered, cur)
			}
			existing = filtered
		}
		idx := -1
		for i, cur := range existing {
			if cur.reachKey() == entry.reachKey() {
				idx = i
				alreadyLinked = true
				break
			}
		}
		nextAgents := cleanAgents
		if mergeAgents && idx >= 0 {
			prevAgents := existing[idx].Agents
			if len(prevAgents) == 0 {
				nextAgents = nil
			} else {
				nextAgents = normalizeLinkedAgentIDs(append(append([]string{}, prevAgents...), cleanAgents...))
			}
		}
		finalAgents = nextAgents
		entry.Agents = nextAgents
		if idx >= 0 {
			if entry.Side == linkedMachineSideSSH {
				entry.LinkedBack = existing[idx].LinkedBack
				entry.Folder = firstNonEmptyTrimmed(entry.Folder, existing[idx].Folder)
			}
			if entry.Team == nil {
				entry.Team = existing[idx].Team
			}
			if entry.CompanyServer == "" {
				entry.CompanyServer = existing[idx].CompanyServer
			}
			if !upgradedFromSSH &&
				existing[idx].MachineName == entry.MachineName &&
				existing[idx].ProjectName == entry.ProjectName &&
				existing[idx].Workspace == entry.Workspace &&
				existing[idx].Folder == entry.Folder &&
				existing[idx].CompanyServer == entry.CompanyServer &&
				existing[idx].LinkedBack == entry.LinkedBack &&
				reflect.DeepEqual(existing[idx].Team, entry.Team) &&
				sameStringSet(existing[idx].Agents, entry.Agents) {
				return false, nil
			}
			existing[idx] = entry
		} else {
			existing = append(existing, entry)
		}
		manifest["linked_machine_projects"] = existing
		return true, nil
	})
	if err != nil {
		return crewLinkedProjectItem{}, false, err
	}

	mode := "all"
	if len(finalAgents) > 0 {
		mode = "specific"
		targetItem.SelectedAgents = finalAgents
	}
	targetItem.AgentMode = mode
	switch {
	case upgradedFromSSH:
		log.Printf("[CREW_LINK] event=migrated_ssh_to_device source=%s from=%s to=%s server=%q agents=%d", canonicalCrewWorkspaceRoot(sourceWorkspace), legacySSHKey, entry.reachKey(), upgradedSrvHost, len(finalAgents))
		invalidateSSHLinkMigrationCache(conn.ID)
	case entry.Side == linkedMachineSideSSH:
		log.Printf("[CREW_LINK] event=linked_machine side=ssh source=%s target=%s by=%s already=%v mode=%s agents=%d reason=offline_fallback", canonicalCrewWorkspaceRoot(sourceWorkspace), entry.reachKey(), sanitizeUserIDForPath(userID), alreadyLinked, mode, len(finalAgents))
	default:
		log.Printf("[CREW_LINK] event=linked_machine side=%s source=%s target=%s by=%s already=%v mode=%s agents=%d", entry.Side, canonicalCrewWorkspaceRoot(sourceWorkspace), entry.reachKey(), sanitizeUserIDForPath(userID), alreadyLinked, mode, len(finalAgents))
	}

	// Best-effort sync of direct machine:device: links into the canonical company-server graph (#7453).
	if side == linkedMachineSideDevice && !meta.SkipLinkBack && entry.CompanyServer != "" && srcProjID != "" && desktopMachineID() != "" {
		if srvConn, ok := companyServerConnectionByHost(userID, entry.CompanyServer); ok {
			if upsertErr := upsertUnifiedDeviceLink(ctx, userID, srvConn, desktopMachineID(), srcProjID, entry.DeviceID, entry.ProjectID, finalAgents); upsertErr != nil {
				log.Printf("[CREW_LINK] event=unified_link_sync_failed source=%s target=%s server=%q err=%q", canonicalCrewWorkspaceRoot(sourceWorkspace), entry.reachKey(), entry.CompanyServer, upsertErr.Error())
			}
		}
	}

	if side == linkedMachineSideSSH {
		invalidateDesktopAgentNetworkCache(userID, conn.ID)
		if !meta.SkipLinkBack {
			if desktopMachineID() != "" && strings.TrimSpace(sourceProjectID) != "" {
				revErr := linkMachineBack(ctx, userID, conn, sourceProjectID, sourceWorkspace, targetProjectID)
				linkedBack := revErr == nil
				if revErr != nil {
					log.Printf("[CREW_LINK] event=link_machine_back_failed conn=%s target_project=%s source_project=%s err=%q", conn.ID, targetProjectID, sourceProjectID, revErr.Error())
				} else {
					log.Printf("[CREW_LINK] event=linked_machine_back conn=%s target_project=%s source_project=%s", conn.ID, targetProjectID, sourceProjectID)
				}
				targetItem.LinkedBack = linkedBack || upgradedFromSSH
				if !upgradedFromSSH {
					_ = mutateProjectRuntimeManifest(ctx, crewProfileID, sourceWorkspace, func(manifest, _ map[string]any) (bool, error) {
						existing := decodeLinkedMachineProjectsRaw(manifest["linked_machine_projects"])
						for i := range existing {
							if existing[i].reachKey() == entry.reachKey() {
								if existing[i].LinkedBack == linkedBack {
									return false, nil
								}
								existing[i].LinkedBack = linkedBack
								manifest["linked_machine_projects"] = existing
								return true, nil
							}
						}
						return false, nil
					})
				}
			}
		}
	}

	return targetItem, alreadyLinked, nil
}

func removeLinkedMachineProject(ctx context.Context, userID, sourceProjectID, sourceWorkspace, targetRef string, skipLinkBack bool) (bool, error) {
	if !crewProjectOwnedByCaller(userID, sourceWorkspace) {
		log.Printf("[CREW_LINK] event=refused action=unlink_machine source=%s target=%s by=%s reason=not_owner", canonicalCrewWorkspaceRoot(sourceWorkspace), strings.TrimSpace(targetRef), sanitizeUserIDForPath(userID))
		return false, errors.New("only the project owner or a co-owner can change linked projects")
	}
	side, scopeID, targetProjectID, ok := parseLinkedMachineTarget(targetRef)
	if !ok {
		return false, errors.New("invalid machine project link target")
	}
	wantKey := linkedMachineReachKey(side, scopeID, targetProjectID)
	altDeviceKey := ""
	if side == linkedMachineSideSSH && IsLocalMode() {
		if conn, connErr := desktopConnectionFor(userID, scopeID); connErr == nil && conn.Kind == desktopConnectionKindSSH && strings.TrimSpace(conn.RelayDeviceID) != "" {
			altDeviceKey = linkedMachineReachKey(linkedMachineSideDevice, conn.RelayDeviceID, targetProjectID)
		}
	}
	removed := false
	var removedEntries []savedLinkedMachineProject
	err := mutateProjectRuntimeManifest(ctx, crewProfileID, sourceWorkspace, func(manifest, _ map[string]any) (bool, error) {
		existing := decodeLinkedMachineProjectsRaw(manifest["linked_machine_projects"])
		kept := make([]savedLinkedMachineProject, 0, len(existing))
		for _, cur := range existing {
			k := cur.reachKey()
			if k == wantKey || (altDeviceKey != "" && k == altDeviceKey) {
				removed = true
				removedEntries = append(removedEntries, cur)
				continue
			}
			kept = append(kept, cur)
		}
		if !removed {
			return false, nil
		}
		if len(kept) == 0 {
			delete(manifest, "linked_machine_projects")
		} else {
			manifest["linked_machine_projects"] = kept
		}
		return true, nil
	})
	if err != nil {
		return false, err
	}
	log.Printf("[CREW_LINK] event=unlinked_machine side=%s source=%s target=%s by=%s removed=%v", side, canonicalCrewWorkspaceRoot(sourceWorkspace), wantKey, sanitizeUserIDForPath(userID), removed)

	// Keep the canonical server link graph in sync when removing a device link (#7453).
	srcProjID := firstNonEmptyTrimmed(sourceProjectID, crewProjectIDOfRoot(sourceWorkspace))
	localDevice := desktopMachineID()
	if !skipLinkBack && IsLocalMode() && localDevice != "" && srcProjID != "" {
		deletedDeviceID := ""
		deletedServerHost := ""
		for _, rem := range removedEntries {
			if rem.Side == linkedMachineSideDevice && rem.DeviceID != "" {
				deletedDeviceID = rem.DeviceID
				deletedServerHost = rem.CompanyServer
				break
			}
		}
		if deletedDeviceID == "" && side == linkedMachineSideDevice {
			deletedDeviceID = scopeID
		}
		if deletedDeviceID != "" {
			var servers []desktopConnection
			if deletedServerHost != "" {
				if srvConn, ok := companyServerConnectionByHost(userID, deletedServerHost); ok {
					servers = []desktopConnection{srvConn}
				}
			} else {
				servers = localCompanyServerConnections(userID)
			}
			for _, srvConn := range servers {
				if delErr := deleteUnifiedDeviceLink(ctx, userID, srvConn, localDevice, srcProjID, deletedDeviceID, targetProjectID); delErr != nil {
					log.Printf("[CREW_LINK] event=unified_link_delete_failed source=%s target=device:%s:%s server=%q err=%q", canonicalCrewWorkspaceRoot(sourceWorkspace), deletedDeviceID, targetProjectID, normalizeCompanyServerHost(srvConn.Server), delErr.Error())
				}
			}
			if conn, ok := sshConnectionForDeviceID(userID, deletedDeviceID); ok {
				invalidateDesktopAgentNetworkCache(userID, conn.ID)
				revTarget := formatLinkedMachineTarget(linkedMachineSideDevice, localDevice, srcProjID)
				bounded, cancel := context.WithTimeout(ctx, 8*time.Second)
				revErr := crewTeamRemoteJSON(bounded, userID, conn, http.MethodDelete, "/api/crews/"+url.PathEscape(targetProjectID)+"/linked-projects?workspace_path="+url.QueryEscape(revTarget)+"&skip_link_back=1", nil, nil)
				cancel()
				if revErr != nil {
					log.Printf("[CREW_LINK] event=unlink_machine_back_failed conn=%s target_project=%s source_project=%s err=%q", conn.ID, targetProjectID, srcProjID, revErr.Error())
				} else {
					log.Printf("[CREW_LINK] event=unlinked_machine_back conn=%s target_project=%s source_project=%s", conn.ID, targetProjectID, srcProjID)
				}
			}
		}
	}

	if side == linkedMachineSideSSH {
		invalidateDesktopAgentNetworkCache(userID, scopeID)
		if !skipLinkBack {
			if conn, connErr := desktopConnectionFor(userID, scopeID); connErr == nil && conn.Kind == desktopConnectionKindSSH {
				if localDevice != "" && srcProjID != "" {
					revTarget := formatLinkedMachineTarget(linkedMachineSideDevice, localDevice, srcProjID)
					bounded, cancel := context.WithTimeout(ctx, 8*time.Second)
					revErr := crewTeamRemoteJSON(bounded, userID, conn, http.MethodDelete, "/api/crews/"+url.PathEscape(targetProjectID)+"/linked-projects?workspace_path="+url.QueryEscape(revTarget)+"&skip_link_back=1", nil, nil)
					cancel()
					if revErr != nil {
						log.Printf("[CREW_LINK] event=unlink_machine_back_failed conn=%s target_project=%s source_project=%s err=%q", conn.ID, targetProjectID, srcProjID, revErr.Error())
					} else {
						log.Printf("[CREW_LINK] event=unlinked_machine_back conn=%s target_project=%s source_project=%s", conn.ID, targetProjectID, srcProjID)
					}
				}
			}
		}
	}
	return removed, nil
}

func summarizeRemoteMachineAgents(rows []map[string]interface{}, side, scopeID, projectID, owner string, selected []string) (int, []string) {
	allow := make(map[string]bool, len(selected))
	for _, id := range selected {
		if clean := strings.ToLower(strings.TrimSpace(id)); clean != "" {
			allow[clean] = true
		}
	}
	count := 0
	var names []string
	seen := map[string]bool{}
	for _, row := range rows {
		kind := stringField(row["kind"])
		if kind == "crew" || kind == "goal" || kind == "crew_agent" {
			continue
		}
		if row["hidden"] == true || row["yours"] != true {
			continue
		}
		if stringField(row["crew_id"]) != projectID {
			continue
		}
		target := firstNonEmptyTrimmed(stringField(row["target"]), stringField(row["id"]))
		if target == "" {
			continue
		}
		candidates := directoryRowAgentCandidates(row)
		if side == linkedMachineSideSSH {
			if connID, inner, ok := splitDesktopAgentNetworkAddress(target); !ok || connID != scopeID {
				continue
			} else {
				candidates = append(candidates, inner)
			}
			// Exclude Mac's own chats echoed back by the SSH machine.
			if stringField(row["provider"]) == "agentworks" && stringField(row["device_id"]) != "" {
				continue
			}
		} else {
			if stringField(row["device_id"]) != scopeID {
				continue
			}
			if _, inner, isNet := splitDesktopAgentNetworkAddress(target); isNet {
				candidates = append(candidates, inner)
			}
			candidates = append(candidates, machineDeviceAgentCandidates(owner, projectID, stringField(row["device_tab"]), stringField(row["conversation_id"]))...)
		}
		dedupeKey := strings.ToLower(firstNonEmptyTrimmed(stringField(row["chat_id"]), stringField(row["conversation_id"]), target))
		if seen[dedupeKey] {
			continue
		}
		seen[dedupeKey] = true
		count++
		if len(allow) > 0 && machineSelectorMatchesAllowSet(allow, projectID, candidates) {
			label := firstNonEmptyTrimmed(stringField(row["name"]), stringField(row["label"]), stringField(row["agent_name"]), "Agent")
			names = append(names, label)
		}
	}
	return count, names
}

// appendSavedLinkedMachineProjects builds linked machine entries purely from
// saved manifest state on disk without live SSH/network fan-out. Used by
// GET /api/crews/{project}/linked-projects?saved_only=1 (#6834).
func appendSavedLinkedMachineProjects(ctx context.Context, userID, sourceWorkspace string, linked []crewLinkedProjectItem) []crewLinkedProjectItem {
	saved, err := readSavedLinkedMachineProjects(ctx, sourceWorkspace)
	if err != nil {
		log.Printf("[CREW_LINK] event=read_machine_links_failed source=%s err=%q", canonicalCrewWorkspaceRoot(sourceWorkspace), err.Error())
		return linked
	}
	if len(saved) == 0 {
		return linked
	}
	for _, m := range saved {
		switch m.Side {
		case linkedMachineSideSSH:
			if !IsLocalMode() {
				continue
			}
			machineName := firstNonEmptyTrimmed(m.MachineName, "SSH machine")
			if c, cErr := desktopConnectionFor(userID, m.ConnectionID); cErr == nil && c.Kind == desktopConnectionKindSSH {
				machineName = sshConnectionDisplayName(c)
			}
			item := crewLinkedProjectItem{
				ID:                  m.ProjectID,
				Name:                firstNonEmptyTrimmed(m.ProjectName, m.ProjectID),
				WorkspacePath:       m.targetRef(),
				Owner:               machineName,
				Access:              "owner",
				ConnectionID:        m.ConnectionID,
				MachineName:         machineName,
				RemoteWorkspacePath: m.Workspace,
				Folder:              m.Folder,
				TeamTabPrefix:       crewMachineTabPrefix(m.ConnectionID, m.ProjectID),
				CanLinkBack:         true,
				LinkedBack:          m.LinkedBack,
				AgentMode:           "all",
			}
			if len(m.Agents) > 0 {
				item.AgentMode = "specific"
				item.SelectedAgents = m.Agents
			}
			linked = append(linked, item)
		case linkedMachineSideDevice:
			machineName := firstNonEmptyTrimmed(m.MachineName, "Mac")
			item := crewLinkedProjectItem{
				ID:                  m.ProjectID,
				Name:                firstNonEmptyTrimmed(m.ProjectName, m.ProjectID),
				WorkspacePath:       m.targetRef(),
				Owner:               machineName,
				Access:              "owner",
				DeviceID:            m.DeviceID,
				MachineName:         machineName,
				CompanyServer:       m.CompanyServer,
				RemoteWorkspacePath: m.Workspace,
				Folder:              m.Folder,
				CanLinkBack:         true,
				LinkedBack:          m.LinkedBack,
				AgentMode:           "all",
			}
			if c, ok := sshConnectionForDeviceID(userID, m.DeviceID); ok {
				item.ConnectionID = c.ID
				item.TeamTabPrefix = crewMachineTabPrefix(c.ID, m.ProjectID)
				item.MachineName = firstNonEmptyTrimmed(m.MachineName, sshConnectionDisplayName(c))
				item.Owner = item.MachineName
			}
			if len(m.Agents) > 0 {
				item.AgentMode = "specific"
				item.SelectedAgents = m.Agents
			}
			linked = append(linked, item)
		}
	}
	return linked
}

func appendLinkedMachineProjects(ctx context.Context, userID, sourceWorkspace string, linked, available []crewLinkedProjectItem) ([]crewLinkedProjectItem, []crewLinkedProjectItem) {
	l, a, _ := appendLinkedMachineProjectsWithStats(ctx, userID, sourceWorkspace, linked, available)
	return l, a
}

func appendLinkedMachineProjectsWithStats(ctx context.Context, userID, sourceWorkspace string, linked, available []crewLinkedProjectItem) ([]crewLinkedProjectItem, []crewLinkedProjectItem, int) {
	saved, err := readSavedLinkedMachineProjects(ctx, sourceWorkspace)
	if err != nil {
		log.Printf("[CREW_LINK] event=read_machine_links_failed source=%s err=%q", canonicalCrewWorkspaceRoot(sourceWorkspace), err.Error())
		saved = nil
	}
	if IsLocalMode() && len(saved) > 0 {
		saved = maybeAutoMigrateSSHLinks(ctx, userID, sourceWorkspace, saved, true)
	}
	savedSSH := map[string]savedLinkedMachineProject{}
	savedDeviceByKey := map[string]bool{}
	var savedDevice []savedLinkedMachineProject
	for _, m := range saved {
		if m.Side == linkedMachineSideSSH {
			savedSSH[m.reachKey()] = m
		} else if m.Side == linkedMachineSideDevice {
			savedDevice = append(savedDevice, m)
			savedDeviceByKey[m.reachKey()] = true
		}
	}
	sshCalls := 0
	type sshDeviceProjectMeta struct {
		connID        string
		machineName   string
		icon          string
		workspacePath string
		folder        string
	}
	sshMetaByDeviceKey := map[string]sshDeviceProjectMeta{}
	availableSSHDeviceKeys := map[string]bool{}

	// 1. On desktop/Mac: list projects from connected SSH machines.
	if IsLocalMode() {
		connections, connErr := readDesktopConnections(userID)
		var sshConns []desktopConnection
		if connErr == nil {
			for _, c := range connections {
				if c.Kind == desktopConnectionKindSSH {
					sshConns = append(sshConns, c)
				}
			}
		}
		sshCalls = len(sshConns)
		type sshFetchResult struct {
			conn     desktopConnection
			projects []sshRemoteCrewProject
			agents   []map[string]interface{}
			ok       bool
		}
		results := make([]sshFetchResult, len(sshConns))
		var wg sync.WaitGroup
		for i, c := range sshConns {
			wg.Add(1)
			go func(idx int, conn desktopConnection) {
				defer wg.Done()
				projects, fetchErr := fetchSSHConnectionProjects(ctx, userID, conn)
				if fetchErr != nil {
					results[idx] = sshFetchResult{conn: conn, ok: false}
					return
				}
				agentRows, _ := desktopAgentNetworkRowsForConnection(ctx, userID, conn)
				results[idx] = sshFetchResult{conn: conn, projects: projects, agents: agentRows, ok: true}
			}(i, c)
		}
		wg.Wait()

		seenSavedSSH := map[string]bool{}
		for _, res := range results {
			if !res.ok {
				continue
			}
			machineName := sshConnectionDisplayName(res.conn)
			relayDev := strings.TrimSpace(res.conn.RelayDeviceID)
			for _, p := range res.projects {
				if relayDev != "" {
					devKey := linkedMachineReachKey(linkedMachineSideDevice, relayDev, p.ID)
					sshMetaByDeviceKey[devKey] = sshDeviceProjectMeta{
						connID:        res.conn.ID,
						machineName:   machineName,
						icon:          p.Icon,
						workspacePath: p.WorkspacePath,
						folder:        p.Folder,
					}
					// Already linked via canonical machine:device:<deviceID>:<projectID> (migrated or direct):
					// do not list a duplicate machine:ssh: row in available (#7453).
					if savedDeviceByKey[devKey] {
						continue
					}
					availableSSHDeviceKeys[devKey] = true
				}
				key := linkedMachineReachKey(linkedMachineSideSSH, res.conn.ID, p.ID)
				item := crewLinkedProjectItem{
					ID:                  p.ID,
					Name:                p.Name,
					WorkspacePath:       formatLinkedMachineTarget(linkedMachineSideSSH, res.conn.ID, p.ID),
					Owner:               firstNonEmptyTrimmed(p.OwnerName, machineName),
					Access:              "owner",
					Icon:                p.Icon,
					ConnectionID:        res.conn.ID,
					MachineName:         machineName,
					RemoteWorkspacePath: p.WorkspacePath,
					Folder:              p.Folder,
					TeamTabPrefix:       crewMachineTabPrefix(res.conn.ID, p.ID),
					CanLinkBack:         true,
				}
				if cfg, isSaved := savedSSH[key]; isSaved {
					item.Folder = firstNonEmptyTrimmed(item.Folder, cfg.Folder)
					seenSavedSSH[key] = true
					item.LinkedBack = cfg.LinkedBack
					if len(cfg.Agents) > 0 {
						item.AgentMode = "specific"
						item.SelectedAgents = cfg.Agents
					} else {
						item.AgentMode = "all"
					}
					item.AgentCount, item.SelectedAgentNames = summarizeRemoteMachineAgents(res.agents, linkedMachineSideSSH, res.conn.ID, p.ID, userID, cfg.Agents)
					linked = append(linked, item)
				} else {
					available = append(available, item)
				}
			}
		}
		// Keep saved links for offline/disconnected SSH machines visible so the owner can still remove them.
		for _, m := range saved {
			if m.Side != linkedMachineSideSSH || seenSavedSSH[m.reachKey()] {
				continue
			}
			machineName := firstNonEmptyTrimmed(m.MachineName, "SSH machine")
			if c, cErr := desktopConnectionFor(userID, m.ConnectionID); cErr == nil && c.Kind == desktopConnectionKindSSH {
				machineName = sshConnectionDisplayName(c)
			}
			item := crewLinkedProjectItem{
				ID:                  m.ProjectID,
				Name:                firstNonEmptyTrimmed(m.ProjectName, m.ProjectID),
				WorkspacePath:       m.targetRef(),
				Owner:               machineName,
				Access:              "owner",
				ConnectionID:        m.ConnectionID,
				MachineName:         machineName,
				MachineOffline:      true,
				RemoteWorkspacePath: m.Workspace,
				Folder:              m.Folder,
				TeamTabPrefix:       crewMachineTabPrefix(m.ConnectionID, m.ProjectID),
				CanLinkBack:         true,
				LinkedBack:          m.LinkedBack,
				AgentMode:           "all",
			}
			if len(m.Agents) > 0 {
				item.AgentMode = "specific"
				item.SelectedAgents = m.Agents
			}
			linked = append(linked, item)
		}
	}

	// 2. On SSH machine (or any host with saved device links or a company server):
	// show saved device links (Mac or sibling SSH machine) and discover sibling
	// machines signed in to the same company server (#7411).
	localServers := localCompanyServerHosts(userID)
	var serverRows []map[string]interface{}
	serverRowHost := map[int]string{}
	if IsLocalMode() {
		for _, srvConn := range localCompanyServerConnections(userID) {
			srvHost := normalizeCompanyServerHost(srvConn.Server)
			if srvHost == "" {
				continue
			}
			if rows, ok := desktopAgentNetworkRowsForConnection(ctx, userID, srvConn); ok {
				for _, row := range rows {
					serverRowHost[len(serverRows)] = srvHost
					serverRows = append(serverRows, row)
				}
			}
		}
	}
	savedDeviceKeys := map[string]bool{}
	if len(savedDevice) > 0 {
		var namedRows []map[string]interface{}
		if connected, err := listNamedMessageAgents(ctx, userID); err == nil {
			namedRows, _ = connected["agents"].([]map[string]interface{})
		}
		deviceRows := make([]map[string]interface{}, 0, len(namedRows)+len(serverRows))
		deviceRows = append(deviceRows, namedRows...)
		deviceRows = append(deviceRows, serverRows...)
		for _, m := range savedDevice {
			savedDeviceKeys[m.reachKey()] = true
			machineName := firstNonEmptyTrimmed(m.MachineName, "Mac")
			offline := m.CompanyServer != "" && !slices.Contains(localServers, m.CompanyServer)
			item := crewLinkedProjectItem{
				ID:                  m.ProjectID,
				Name:                firstNonEmptyTrimmed(m.ProjectName, m.ProjectID),
				WorkspacePath:       m.targetRef(),
				Owner:               machineName,
				Access:              "owner",
				DeviceID:            m.DeviceID,
				MachineName:         machineName,
				MachineOffline:      offline,
				CompanyServer:       m.CompanyServer,
				RemoteWorkspacePath: m.Workspace,
				Folder:              m.Folder,
				CanLinkBack:         true,
				LinkedBack:          true,
				AgentMode:           "all",
			}
			if sshMeta, hasMeta := sshMetaByDeviceKey[m.reachKey()]; hasMeta {
				item.ConnectionID = sshMeta.connID
				item.TeamTabPrefix = crewMachineTabPrefix(sshMeta.connID, m.ProjectID)
				item.Icon = firstNonEmptyTrimmed(item.Icon, sshMeta.icon)
				item.RemoteWorkspacePath = firstNonEmptyTrimmed(item.RemoteWorkspacePath, sshMeta.workspacePath)
				item.Folder = firstNonEmptyTrimmed(item.Folder, sshMeta.folder)
				if item.MachineName == "Mac" && sshMeta.machineName != "" {
					item.MachineName = sshMeta.machineName
					item.Owner = sshMeta.machineName
				}
			} else if c, ok := sshConnectionForDeviceID(userID, m.DeviceID); ok {
				item.ConnectionID = c.ID
				item.TeamTabPrefix = crewMachineTabPrefix(c.ID, m.ProjectID)
			}
			if len(m.Agents) > 0 {
				item.AgentMode = "specific"
				item.SelectedAgents = m.Agents
			}
			if !offline {
				item.AgentCount, item.SelectedAgentNames = summarizeRemoteMachineAgents(deviceRows, linkedMachineSideDevice, m.DeviceID, m.ProjectID, userID, m.Agents)
			}
			linked = append(linked, item)
		}
	}
	if len(serverRows) > 0 {
		localDevice := desktopMachineID()
		seenSiblings := map[string]bool{}
		for idx, row := range serverRows {
			if row["yours"] != true || row["hidden"] == true {
				continue
			}
			deviceID := stringField(row["device_id"])
			crewID := stringField(row["crew_id"])
			if deviceID == "" || crewID == "" || (localDevice != "" && deviceID == localDevice) {
				continue
			}
			key := linkedMachineReachKey(linkedMachineSideDevice, deviceID, crewID)
			if key == "" || savedDeviceKeys[key] || availableSSHDeviceKeys[key] || seenSiblings[key] {
				continue
			}
			seenSiblings[key] = true
			machineName := firstNonEmptyTrimmed(stringField(row["device_name"]), stringField(row["machine_name"]), "Other machine")
			srvHost := serverRowHost[idx]
			available = append(available, crewLinkedProjectItem{
				ID:            crewID,
				Name:          firstNonEmptyTrimmed(stringField(row["crew_name"]), crewID),
				WorkspacePath: formatLinkedMachineTarget(linkedMachineSideDevice, deviceID, crewID),
				Owner:         machineName,
				Access:        "owner",
				DeviceID:      deviceID,
				MachineName:   machineName,
				CompanyServer: srvHost,
				CanLinkBack:   true,
			})
		}
	}

	return linked, available, sshCalls
}

// crewSSHMachine is one of the owner's SSH machines, as a place for a project's new agent.
type crewSSHMachine struct {
	ConnectionID string `json:"connection_id"`
	// Unreachable: its company server could not be read, so it cannot be used right now.
	Unreachable bool `json:"unreachable,omitempty"`
}

// crewSSHMachinesFor lists the SSH machines a new agent of this project may run on (owner, 9 Dec, #6730): an SSH machine
// belongs to one company server, so a project on a company server (its Team's) uses only that company's machines, never
// another company's AI accounts. A project or machine with no company server has nothing to keep apart.
func crewSSHMachinesFor(ctx context.Context, userID, projectID, workspace string) []crewSSHMachine {
	if !IsLocalMode() {
		return nil
	}
	connections, err := readDesktopConnections(userID)
	if err != nil {
		log.Printf("[CREW_PLACE] event=ssh_machines_failed project=%s reason=%q", projectID, err.Error())
		return nil
	}
	projectServer := ""
	paired, isPaired, err := pairedServerCrewFor(userID, workspace)
	if err != nil {
		logOnChange("crew_place_ssh|"+projectID, "[CREW_PLACE] event=ssh_machines_refused project=%s reason=%q", projectID, err.Error())
		return nil
	}
	if isPaired {
		projectServer = paired.conn.Server
	}
	return crewSSHMachinesOf(ctx, userID, projectID, projectServer, connections)
}

// crewSSHMachinesOf is the same for a project on that company server.
func crewSSHMachinesOf(ctx context.Context, userID, projectID, projectServer string, connections []desktopConnection) []crewSSHMachine {
	var machines []desktopConnection
	for _, c := range connections {
		if c.Kind == desktopConnectionKindSSH {
			machines = append(machines, c)
		}
	}
	places := make([]*crewSSHMachine, len(machines))
	var wg sync.WaitGroup
	for i, machine := range machines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			bounded, cancel := context.WithTimeout(ctx, desktopAgentNetworkTimeout)
			defer cancel()
			var reply struct {
				Connections []desktopConnection `json:"connections"`
			}
			readErr := crewTeamRemoteJSON(bounded, userID, machine, http.MethodGet, "/api/desktop-connections", nil, &reply)
			same := readErr == nil && sameCompanyMachine(projectServer, reply.Connections)
			if readErr != nil || same {
				places[i] = &crewSSHMachine{ConnectionID: machine.ID, Unreachable: readErr != nil}
			}
			logOnChange("crew_place_ssh|"+projectID+"|"+machine.ID, "[CREW_PLACE] event=ssh_machine project=%s connection=%s reachable=%t same_company=%t project_server=%q machine_servers=%q",
				projectID, machine.ID, readErr == nil, same, projectServer, companyServersOf(reply.Connections))
		}()
	}
	wg.Wait()
	out := []crewSSHMachine{}
	for _, place := range places {
		if place != nil {
			out = append(out, *place)
		}
	}
	return out
}

// sameCompanyMachine: the machine uses the project's company server, or one of them has none.
func sameCompanyMachine(projectServer string, machineConnections []desktopConnection) bool {
	servers := companyServersOf(machineConnections)
	want := companyServerHost(projectServer)
	return want == "" || len(servers) == 0 || slices.Contains(servers, want)
}

func companyServersOf(connections []desktopConnection) []string {
	var out []string
	for _, c := range connections {
		if host := companyServerHost(c.Server); host != "" && c.Kind != desktopConnectionKindSSH {
			out = append(out, host)
		}
	}
	return out
}

func companyServerHost(server string) string {
	u, err := url.Parse(strings.TrimSpace(server))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

func normalizeCompanyServerHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if host := companyServerHost(raw); host != "" {
		return host
	}
	if !strings.Contains(raw, "://") {
		return companyServerHost("https://" + raw)
	}
	return ""
}

func localCompanyServerConnections(userID string) []desktopConnection {
	if !IsLocalMode() || strings.TrimSpace(userID) == "" {
		return nil
	}
	connections, err := readDesktopConnections(userID)
	if err != nil {
		return nil
	}
	var out []desktopConnection
	for _, c := range connections {
		if c.Kind != desktopConnectionKindSSH && normalizeCompanyServerHost(c.Server) != "" {
			out = append(out, c)
		}
	}
	return out
}

func localCompanyServerHosts(userID string) []string {
	conns := localCompanyServerConnections(userID)
	if len(conns) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(conns))
	for _, c := range conns {
		host := normalizeCompanyServerHost(c.Server)
		if host != "" && !seen[host] {
			seen[host] = true
			out = append(out, host)
		}
	}
	return out
}

func isDirectLocalMacDevice(ctx context.Context, userID, deviceID string) bool {
	if deviceID == "" {
		return false
	}
	if connected, err := listNamedMessageAgents(ctx, userID); err == nil {
		if rows, ok := connected["agents"].([]map[string]interface{}); ok {
			for _, row := range rows {
				if row["yours"] == true && stringField(row["device_id"]) == deviceID {
					return true
				}
			}
		}
	}
	return false
}

// verifyCompanyServerDeviceProject resolves (deviceID, projectID) through this machine's
// authenticated company-server directory and verifies that the caller owns it (`yours=true`),
// the device and project match, and the company server matches wantServer (when specified).
func verifyCompanyServerDeviceProject(ctx context.Context, userID, deviceID, projectID, wantServer string) (verifiedHost, machineName, projectName string, ok bool) {
	if deviceID == "" || projectID == "" {
		return "", "", "", false
	}
	wantServer = normalizeCompanyServerHost(wantServer)
	for _, srvConn := range localCompanyServerConnections(userID) {
		srvHost := normalizeCompanyServerHost(srvConn.Server)
		if srvHost == "" || (wantServer != "" && srvHost != wantServer) {
			continue
		}
		rows, fetched := desktopAgentNetworkRowsForConnection(ctx, userID, srvConn)
		if !fetched {
			continue
		}
		for _, row := range rows {
			if row["yours"] != true || row["hidden"] == true {
				continue
			}
			if stringField(row["device_id"]) == deviceID && stringField(row["crew_id"]) == projectID {
				return srvHost, firstNonEmptyTrimmed(stringField(row["device_name"]), stringField(row["machine_name"])), stringField(row["crew_name"]), true
			}
		}
	}
	return "", "", "", false
}

// deviceReachableForTurnRef checks whether a remote device_id is reachable from this machine,
// either via a connected Mac's direct app_chat registration or via a shared company server (#7411).
func deviceReachableForTurnRef(ctx context.Context, userID, deviceID string) bool {
	if deviceID == "" {
		return false
	}
	if connected, err := listNamedMessageAgents(ctx, userID); err == nil {
		if rows, ok := connected["agents"].([]map[string]interface{}); ok {
			for _, row := range rows {
				if row["yours"] == true && stringField(row["device_id"]) == deviceID {
					return true
				}
			}
		}
	}
	for _, srvConn := range localCompanyServerConnections(userID) {
		rows, ok := desktopAgentNetworkRowsForConnection(ctx, userID, srvConn)
		if !ok {
			continue
		}
		for _, row := range rows {
			if row["yours"] == true && stringField(row["device_id"]) == deviceID {
				return true
			}
		}
	}
	return false
}

// findCompanyServerDeviceAgentRow resolves a sibling-machine #agent drill-down target
// (`machine:device:<deviceID>:<projectID>:<selector>`) against this machine's company-server
// connections (and local Mac app_chat agents), returning the row whose target is already
// rewritten to this machine's company-server connection (`network:<srvConn>:agent:...`).
func findCompanyServerDeviceAgentRow(ctx context.Context, userID, deviceID, projectID, selector string) (map[string]interface{}, bool) {
	allow := map[string]bool{strings.ToLower(strings.TrimSpace(selector)): true}
	matchRows := func(rows []map[string]interface{}) (map[string]interface{}, bool) {
		for _, row := range rows {
			if row["yours"] != true || row["hidden"] == true {
				continue
			}
			if stringField(row["device_id"]) != deviceID || stringField(row["crew_id"]) != projectID {
				continue
			}
			target := firstNonEmptyTrimmed(stringField(row["target"]), stringField(row["id"]))
			if target == "" {
				continue
			}
			candidates := directoryRowAgentCandidates(row)
			if _, inner, isNet := splitDesktopAgentNetworkAddress(target); isNet {
				candidates = append(candidates, inner)
			}
			candidates = append(candidates, machineDeviceAgentCandidates(userID, projectID, stringField(row["device_tab"]), stringField(row["conversation_id"]))...)
			if machineSelectorMatchesAllowSet(allow, projectID, candidates) {
				return row, true
			}
		}
		return nil, false
	}
	for _, srvConn := range localCompanyServerConnections(userID) {
		rows, ok := desktopAgentNetworkRowsForConnection(ctx, userID, srvConn)
		if !ok {
			continue
		}
		if row, found := matchRows(rows); found {
			return row, true
		}
	}
	if connected, err := listNamedMessageAgents(ctx, userID); err == nil {
		if rows, ok := connected["agents"].([]map[string]interface{}); ok {
			if row, found := matchRows(rows); found {
				return row, true
			}
		}
	}
	return nil, false
}

// linkedMachineProjectRows lists, for a chat's project list, the projects on this Mac's SSH machines (and, on a machine,
// the Mac projects linked to it), each with the workspace_path link_project takes. Same source as the Linked Projects
// panel, so chat and panel offer the same projects.
func linkedMachineProjectRows(ctx context.Context, userID, sourceWorkspace, query string) []map[string]interface{} {
	if strings.TrimSpace(sourceWorkspace) == "" {
		return nil
	}
	linked, available := appendLinkedMachineProjects(ctx, userID, sourceWorkspace, nil, nil)
	query = strings.ToLower(strings.TrimSpace(query))
	rows := make([]map[string]interface{}, 0, len(linked)+len(available))
	add := func(items []crewLinkedProjectItem, isLinked bool) {
		for _, item := range items {
			if query != "" && !strings.Contains(strings.ToLower(item.Name+"\n"+item.MachineName+"\n"+item.ID), query) {
				continue
			}
			row := map[string]interface{}{
				"id": item.ID, "name": item.Name, "workspace_path": item.WorkspacePath, "owner": item.Owner,
				"access": item.Access, "machine": item.MachineName, "linked": isLinked,
			}
			if item.MachineOffline {
				row["machine_offline"] = true
			}
			rows = append(rows, row)
		}
	}
	add(linked, true)
	add(available, false)
	log.Printf("[CREW_LINK] event=chat_list_machine_projects source=%s linked=%d available=%d shown=%d", canonicalCrewWorkspaceRoot(sourceWorkspace), len(linked), len(available), len(rows))
	return rows
}
