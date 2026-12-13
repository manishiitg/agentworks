package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

const (
	unifiedHostKindServer = "server"
	unifiedHostKindDevice = "device"
)

// unifiedLinkNode identifies one endpoint in the canonical company-server link graph (#7439).
type unifiedLinkNode struct {
	HostKind  string `json:"host_kind"`           // "server" | "device"
	DeviceID  string `json:"device_id,omitempty"` // required when host_kind == "device"
	ProjectID string `json:"project_id"`
}

// unifiedLinkEdge is a canonical same-user, agents-only bidirectional link stored on the company server.
// Cross-device edges never grant file, database, Vault, or function access.
type unifiedLinkEdge struct {
	ID            string          `json:"id"`
	From          unifiedLinkNode `json:"from"`
	To            unifiedLinkNode `json:"to"`
	Agents        []string        `json:"agents,omitempty"` // empty = all agents
	CompanyServer string          `json:"company_server"`   // server-derived canonical origin
	CreatedAt     string          `json:"created_at"`
	UpdatedAt     string          `json:"updated_at"`
}

type unifiedLinkGraphDoc struct {
	Version int               `json:"version"`
	Links   []unifiedLinkEdge `json:"links"`
}

type unifiedDirectoryDevice struct {
	DeviceID    string `json:"device_id"`
	MachineName string `json:"machine_name,omitempty"`
	Online      bool   `json:"online"`
	AgentCount  int    `json:"agent_count"`
}

type unifiedDirectoryProject struct {
	HostKind      string `json:"host_kind"` // "server" | "device"
	DeviceID      string `json:"device_id,omitempty"`
	MachineName   string `json:"machine_name,omitempty"`
	ProjectID     string `json:"project_id"`
	Name          string `json:"name"`
	WorkspacePath string `json:"workspace_path,omitempty"`
	CompanyServer string `json:"company_server"`
	AgentCount    int    `json:"agent_count"`
	// Paired names the other half when this project is a Mac project paired with its online copy on this server
	// (#7454): the two are one project, listed once, and never linked to each other.
	Paired *unifiedProjectPair `json:"paired,omitempty"`
}

// unifiedProjectPair is the other half of a paired project: where it lives and its ID there.
type unifiedProjectPair struct {
	HostKind    string `json:"host_kind"` // "server" | "device"
	DeviceID    string `json:"device_id,omitempty"`
	ProjectID   string `json:"project_id"`
	MachineName string `json:"machine_name,omitempty"`
}

type unifiedDirectoryAgent struct {
	HostKind       string `json:"host_kind"` // "server" | "device"
	DeviceID       string `json:"device_id,omitempty"`
	ProjectID      string `json:"project_id"`
	AgentID        string `json:"agent_id"`
	Name           string `json:"name"`
	Target         string `json:"target"`
	ConversationID string `json:"conversation_id,omitempty"`
	DeviceTab      string `json:"device_tab,omitempty"`
	Purpose        string `json:"purpose,omitempty"`
	Online         bool   `json:"online"`
	Yours          bool   `json:"yours"`
}

type unifiedDirectoryResponse struct {
	CompanyServer    string                    `json:"company_server"`
	DirectoryVersion uint64                    `json:"directory_version"`
	Devices          []unifiedDirectoryDevice  `json:"devices"`
	Projects         []unifiedDirectoryProject `json:"projects"`
	Agents           []unifiedDirectoryAgent   `json:"agents"`
	Links            []unifiedLinkEdge         `json:"links"`
}

var (
	unifiedLinksMu    sync.Mutex
	unifiedDirVerMu   sync.Mutex
	unifiedDirVersion = map[string]uint64{}
)

func unifiedDirectoryVersion(userID string) uint64 {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return 1
	}
	unifiedDirVerMu.Lock()
	defer unifiedDirVerMu.Unlock()
	if v := unifiedDirVersion[userID]; v > 0 {
		return v
	}
	unifiedDirVersion[userID] = 1
	return 1
}

func bumpUnifiedDirectoryVersion(userID, reason string) uint64 {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return 1
	}
	unifiedDirVerMu.Lock()
	v := unifiedDirVersion[userID]
	if v == 0 {
		v = 1
	}
	v++
	unifiedDirVersion[userID] = v
	unifiedDirVerMu.Unlock()
	if livefeed.Default != nil {
		livefeed.Default.PublishToUser(livefeed.CrewPanel, userID, "")
	}
	sanitizedUser := sanitizeUserIDForPath(userID)
	logAtMostEvery("directory_sync_bump|"+sanitizedUser+"|"+reason, logOnChangeRepeat, "[DIRECTORY_SYNC] event=version_bumped user=%s version=%d reason=%s", sanitizedUser, v, reason)
	return v
}

func resetUnifiedDirectoryVersionForTest() {
	unifiedDirVerMu.Lock()
	unifiedDirVersion = map[string]uint64{}
	unifiedDirVerMu.Unlock()
	unifiedLinksMirrorMu.Lock()
	unifiedLinksMirror = map[string]unifiedLinksMirrorEntry{}
	unifiedLinksMirrorMu.Unlock()
	sshLinkMigrationMu.Lock()
	sshLinkMigrationBackoff = map[string]time.Time{}
	sshLinkMigrationMu.Unlock()
}

func normalizeUnifiedLinkNode(in unifiedLinkNode) (unifiedLinkNode, bool) {
	in.HostKind = strings.ToLower(strings.TrimSpace(in.HostKind))
	in.DeviceID = strings.TrimSpace(in.DeviceID)
	in.ProjectID = strings.TrimSpace(in.ProjectID)
	if !validLinkedMachineSegment(in.ProjectID) {
		return unifiedLinkNode{}, false
	}
	switch in.HostKind {
	case unifiedHostKindServer:
		in.DeviceID = ""
		return in, true
	case unifiedHostKindDevice:
		if !validLinkedMachineSegment(in.DeviceID) {
			return unifiedLinkNode{}, false
		}
		return in, true
	default:
		return unifiedLinkNode{}, false
	}
}

func (n unifiedLinkNode) canonicalKey() string {
	if n.HostKind == unifiedHostKindDevice {
		return unifiedHostKindDevice + ":" + n.DeviceID + ":" + n.ProjectID
	}
	return unifiedHostKindServer + "::" + n.ProjectID
}

func canonicalUnifiedEdgeID(a, b unifiedLinkNode) string {
	ka, kb := a.canonicalKey(), b.canonicalKey()
	if ka > kb {
		ka, kb = kb, ka
	}
	return ka + "<->" + kb
}

func canonicalRequestServerOrigin(r *http.Request) string {
	if r == nil {
		return ""
	}
	host := strings.TrimSpace(r.Host)
	if host == "" && r.URL != nil {
		host = strings.TrimSpace(r.URL.Host)
	}
	if host == "" {
		return ""
	}
	scheme := "https"
	if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		scheme = strings.ToLower(strings.Split(proto, ",")[0])
	} else if r.TLS == nil && (strings.HasPrefix(host, "127.0.0.1") || strings.HasPrefix(host, "localhost") || strings.HasPrefix(host, "[::1]")) {
		scheme = "http"
	}
	// Strip default ports so https://example.com:443 and https://example.com normalize identically.
	normalized := normalizeCompanyServerHost(scheme + "://" + host)
	if scheme == "https" {
		normalized = strings.TrimSuffix(normalized, ":443")
	} else if scheme == "http" {
		normalized = strings.TrimSuffix(normalized, ":80")
	}
	return normalized
}

func unifiedLinkGraphPath(userID string) (string, error) {
	root, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256([]byte(strings.TrimSpace(userID)))
	return filepath.Join(root, "unified-links", hex.EncodeToString(hash[:])+".json"), nil
}

func readUnifiedLinkGraphLocked(userID string) (unifiedLinkGraphDoc, error) {
	path, err := unifiedLinkGraphPath(userID)
	if err != nil {
		return unifiedLinkGraphDoc{Version: 1}, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return unifiedLinkGraphDoc{Version: 1, Links: []unifiedLinkEdge{}}, nil
		}
		return unifiedLinkGraphDoc{Version: 1}, err
	}
	var doc unifiedLinkGraphDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return unifiedLinkGraphDoc{Version: 1}, err
	}
	if doc.Links == nil {
		doc.Links = []unifiedLinkEdge{}
	}
	return doc, nil
}

func writeUnifiedLinkGraphLocked(userID string, doc unifiedLinkGraphDoc) error {
	path, err := unifiedLinkGraphPath(userID)
	if err != nil {
		return err
	}
	if doc.Version == 0 {
		doc.Version = 1
	}
	if doc.Links == nil {
		doc.Links = []unifiedLinkEdge{}
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, encoded, 0o600)
}

// unifiedServerTwinPeer is the Mac project a server project is the online copy of (#6952, #7028) and that Mac's name,
// or "" when the server project is a project of its own.
func unifiedServerTwinPeer(projectID string) (string, string) {
	if strings.TrimSpace(projectID) == "" {
		return "", ""
	}
	b, err := crewroot.ReadSync(projectID)
	if err != nil || b == nil || b.Side != "server" || b.Editing != "local" {
		return "", ""
	}
	return strings.TrimSpace(b.PeerProjectID), strings.TrimSpace(b.MacName)
}

// unifiedCallerAppAgents are this person's listed app chats: the devices and device projects they may name in a link.
func unifiedCallerAppAgents(snap agentMessageStore, userID string) []namedMessageAgent {
	var out []namedMessageAgent
	for _, a := range snap.Agents {
		if a.UserID != userID || a.Attachment == nil || a.Attachment.DeliveryRoute != appAgentDeliveryRoute || !appAgentListed(a) {
			continue
		}
		if strings.TrimSpace(a.Attachment.DeviceID) == "" {
			continue
		}
		out = append(out, a)
	}
	return out
}

// unifiedAgentTwinProject is the server project an app chat's Mac project is paired with, as the Mac reported it
// ("" when the Mac project is not paired).
func unifiedAgentTwinProject(a namedMessageAgent) string {
	if a.Attachment == nil || a.Attachment.RuntimeInfo == nil {
		return ""
	}
	team := strings.TrimSpace(a.Attachment.RuntimeInfo.TeamProject)
	if team == "" || team == strings.TrimSpace(a.Attachment.RuntimeInfo.CrewID) {
		return "" // an unpaired Mac project names itself as its Team
	}
	return team
}

// unifiedNodesPaired reports a server project and a device project that are the two halves of one paired project:
// the server project is the device project's online copy, by the server's pairing record or by what the Mac reported.
func unifiedNodesPaired(callerAgents []namedMessageAgent, a, b unifiedLinkNode) bool {
	server, device := a, b
	if server.HostKind != unifiedHostKindServer {
		server, device = b, a
	}
	if server.HostKind != unifiedHostKindServer || device.HostKind != unifiedHostKindDevice {
		return false
	}
	if peer, _ := unifiedServerTwinPeer(server.ProjectID); peer != "" && peer == device.ProjectID {
		return true
	}
	for _, ag := range callerAgents {
		if strings.TrimSpace(ag.Attachment.DeviceID) == device.DeviceID && ag.Attachment.RuntimeInfo != nil &&
			strings.TrimSpace(ag.Attachment.RuntimeInfo.CrewID) == device.ProjectID && unifiedAgentTwinProject(ag) == server.ProjectID {
			return true
		}
	}
	return false
}

// unifiedPairedDeviceProject is the caller's listed Mac project whose online copy is this server project, or nil.
func unifiedPairedDeviceProject(projects map[string]*unifiedDirectoryProject, twinOf map[string]string, serverProjectID, twinPeer string) *unifiedDirectoryProject {
	for _, key := range slices.Sorted(maps.Keys(projects)) {
		p := projects[key]
		if p.HostKind != unifiedHostKindDevice || p.Paired != nil {
			continue
		}
		if (twinPeer != "" && p.ProjectID == twinPeer) || twinOf[key] == serverProjectID {
			return p
		}
	}
	return nil
}

func unifiedLinkRefused(w http.ResponseWriter, userID string, from, to unifiedLinkNode, status int, reason, message string) {
	log.Printf("[UNIFIED_HUB] event=link_refused user=%s from=%s to=%s reason=%s", sanitizeUserIDForPath(userID), from.canonicalKey(), to.canonicalKey(), reason)
	externalErrorWithReason(w, status, reason, reason, message)
}

func etagMatches(headerValue, wantETag string) bool {
	if strings.TrimSpace(headerValue) == "" || wantETag == "" {
		return false
	}
	cleanWant := strings.TrimPrefix(strings.TrimSpace(wantETag), "W/")
	for _, part := range strings.Split(headerValue, ",") {
		part = strings.TrimPrefix(strings.TrimSpace(part), "W/")
		if part == "*" || part == cleanWant {
			return true
		}
	}
	return false
}

func (api *StreamingAPI) handleUnifiedLinks(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in required.")
		return
	}
	userID := claims.UserID
	serverOrigin := canonicalRequestServerOrigin(r)

	switch r.Method {
	case http.MethodGet:
		ver := unifiedDirectoryVersion(userID)
		etag := fmt.Sprintf(`"v%d"`, ver)
		if etagMatches(r.Header.Get("If-None-Match"), etag) {
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		unifiedLinksMu.Lock()
		doc, err := readUnifiedLinkGraphLocked(userID)
		unifiedLinksMu.Unlock()
		if err != nil {
			externalError(w, http.StatusInternalServerError, "read_failed", "Could not load unified links.")
			return
		}
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"company_server":    serverOrigin,
			"directory_version": ver,
			"links":             doc.Links,
		})

	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		var body struct {
			From          unifiedLinkNode `json:"from"`
			To            unifiedLinkNode `json:"to"`
			Agents        []string        `json:"agents"`
			CompanyServer string          `json:"company_server"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			externalError(w, http.StatusBadRequest, "invalid_request", "Invalid unified link request.")
			return
		}
		from, okFrom := normalizeUnifiedLinkNode(body.From)
		to, okTo := normalizeUnifiedLinkNode(body.To)
		if !okFrom || !okTo {
			log.Printf("[CREW_LINK] event=refused action=unified_link user=%s reason=invalid_node", sanitizeUserIDForPath(userID))
			externalError(w, http.StatusBadRequest, "invalid_request", "Both from and to project nodes are required.")
			return
		}
		if from.canonicalKey() == to.canonicalKey() {
			unifiedLinkRefused(w, userID, from, to, http.StatusBadRequest, "same_project", "A project can't be linked to itself. Pick another of your projects.")
			return
		}
		if reqServer := normalizeCompanyServerHost(body.CompanyServer); reqServer != "" && serverOrigin != "" && reqServer != serverOrigin {
			log.Printf("[UNIFIED_HUB] event=link_refused user=%s from=%s to=%s want_server=%q server=%q reason=different_company_server", sanitizeUserIDForPath(userID), from.canonicalKey(), to.canonicalKey(), reqServer, serverOrigin)
			externalErrorWithReason(w, http.StatusForbidden, "different_company_server", "different_company_server", "Both projects must belong to this company server.")
			return
		}
		// A link is strictly one person's own (#7454): a server project in it must be one the caller is the main owner
		// of. Co-owners, Users and Team members link their own projects instead, so a Team never reaches into a
		// person's link graph or, through it, their devices.
		for _, node := range []unifiedLinkNode{from, to} {
			if node.HostKind != unifiedHostKindServer {
				continue
			}
			if root := crewProjectRootByID(node.ProjectID); root == "" || !crewProjectOwnedByCallerStrict(userID, root) {
				unifiedLinkRefused(w, userID, from, to, http.StatusForbidden, "not_owner", "Only the project's owner can link it. Link one of your own projects, or ask the owner.")
				return
			}
		}
		if from.HostKind != to.HostKind {
			snap, snapErr := readAgentMessageSnapshot(r.Context())
			if snapErr != nil {
				externalError(w, http.StatusServiceUnavailable, "directory_unavailable", "Could not read your devices. Try again.")
				return
			}
			if unifiedNodesPaired(unifiedCallerAppAgents(snap, userID), from, to) {
				unifiedLinkRefused(w, userID, from, to, http.StatusBadRequest, "paired_project", "These are the same project: one is on your computer and the other is its online copy. Link it to a different project instead.")
				return
			}
		}
		edgeID := canonicalUnifiedEdgeID(from, to)
		cleanAgents := normalizeLinkedAgentIDs(body.Agents)
		now := time.Now().UTC().Format(time.RFC3339)

		unifiedLinksMu.Lock()
		doc, err := readUnifiedLinkGraphLocked(userID)
		if err != nil {
			unifiedLinksMu.Unlock()
			externalError(w, http.StatusInternalServerError, "read_failed", "Could not load unified links.")
			return
		}
		var saved unifiedLinkEdge
		idx := -1
		for i, existing := range doc.Links {
			if existing.ID == edgeID {
				idx = i
				break
			}
		}
		if idx >= 0 {
			saved = doc.Links[idx]
			saved.From = from
			saved.To = to
			saved.Agents = cleanAgents
			saved.CompanyServer = serverOrigin
			saved.UpdatedAt = now
			doc.Links[idx] = saved
		} else {
			saved = unifiedLinkEdge{
				ID:            edgeID,
				From:          from,
				To:            to,
				Agents:        cleanAgents,
				CompanyServer: serverOrigin,
				CreatedAt:     now,
				UpdatedAt:     now,
			}
			doc.Links = append(doc.Links, saved)
		}
		err = writeUnifiedLinkGraphLocked(userID, doc)
		unifiedLinksMu.Unlock()
		if err != nil {
			externalError(w, http.StatusInternalServerError, "write_failed", "Could not save unified link.")
			return
		}
		ver := bumpUnifiedDirectoryVersion(userID, "unified_link_saved")
		log.Printf("[CREW_LINK] event=unified_link_saved user=%s edge=%s agents=%d server=%q", sanitizeUserIDForPath(userID), edgeID, len(cleanAgents), serverOrigin)
		w.Header().Set("ETag", fmt.Sprintf(`"v%d"`, ver))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"company_server":    serverOrigin,
			"directory_version": ver,
			"link":              saved,
			"links":             doc.Links,
		})

	case http.MethodDelete:
		edgeID := strings.TrimSpace(r.URL.Query().Get("id"))
		if edgeID == "" && r.Body != nil {
			var body struct {
				ID   string          `json:"id"`
				From unifiedLinkNode `json:"from"`
				To   unifiedLinkNode `json:"to"`
			}
			if json.NewDecoder(r.Body).Decode(&body) == nil {
				if strings.TrimSpace(body.ID) != "" {
					edgeID = strings.TrimSpace(body.ID)
				} else if f, okF := normalizeUnifiedLinkNode(body.From); okF {
					if t, okT := normalizeUnifiedLinkNode(body.To); okT {
						edgeID = canonicalUnifiedEdgeID(f, t)
					}
				}
			}
		}
		if edgeID == "" {
			externalError(w, http.StatusBadRequest, "invalid_request", "id or from/to nodes are required.")
			return
		}
		unifiedLinksMu.Lock()
		doc, err := readUnifiedLinkGraphLocked(userID)
		if err != nil {
			unifiedLinksMu.Unlock()
			externalError(w, http.StatusInternalServerError, "read_failed", "Could not load unified links.")
			return
		}
		removed := false
		kept := make([]unifiedLinkEdge, 0, len(doc.Links))
		for _, cur := range doc.Links {
			if cur.ID == edgeID {
				removed = true
				continue
			}
			kept = append(kept, cur)
		}
		if removed {
			doc.Links = kept
			err = writeUnifiedLinkGraphLocked(userID, doc)
		}
		unifiedLinksMu.Unlock()
		if err != nil {
			externalError(w, http.StatusInternalServerError, "write_failed", "Could not remove unified link.")
			return
		}
		ver := unifiedDirectoryVersion(userID)
		if removed {
			ver = bumpUnifiedDirectoryVersion(userID, "unified_link_removed")
		}
		log.Printf("[CREW_LINK] event=unified_link_removed user=%s edge=%s removed=%v", sanitizeUserIDForPath(userID), edgeID, removed)
		w.Header().Set("ETag", fmt.Sprintf(`"v%d"`, ver))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"company_server":    serverOrigin,
			"directory_version": ver,
			"removed":           removed,
			"links":             doc.Links,
		})

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (api *StreamingAPI) handleUnifiedDirectory(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in required.")
		return
	}
	userID := claims.UserID
	ver := unifiedDirectoryVersion(userID)
	etag := fmt.Sprintf(`"v%d"`, ver)
	if sinceRaw := strings.TrimSpace(r.URL.Query().Get("since_version")); sinceRaw != "" {
		if since, err := strconv.ParseUint(sinceRaw, 10, 64); err == nil && since >= ver {
			w.Header().Set("ETag", etag)
			w.Header().Set("Cache-Control", "private, no-cache")
			w.WriteHeader(http.StatusNotModified)
			log.Printf("[DIRECTORY_SYNC] user=%s version=%d projects=0 devices=0 agents=0 links=0 bytes=0 ms=%d reason=not_modified", sanitizeUserIDForPath(userID), ver, time.Since(start).Milliseconds())
			return
		}
	}
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "private, no-cache")
		w.WriteHeader(http.StatusNotModified)
		log.Printf("[DIRECTORY_SYNC] user=%s version=%d projects=0 devices=0 agents=0 links=0 bytes=0 ms=%d reason=not_modified", sanitizeUserIDForPath(userID), ver, time.Since(start).Milliseconds())
		return
	}

	serverOrigin := canonicalRequestServerOrigin(r)
	snap, err := readAgentMessageSnapshot(r.Context())
	if err != nil {
		externalError(w, http.StatusServiceUnavailable, "directory_unavailable", "Could not read agent registrations.")
		return
	}
	unifiedLinksMu.Lock()
	linkDoc, linkErr := readUnifiedLinkGraphLocked(userID)
	unifiedLinksMu.Unlock()
	if linkErr != nil {
		linkDoc = unifiedLinkGraphDoc{Version: 1, Links: []unifiedLinkEdge{}}
	}

	devicesByID := map[string]*unifiedDirectoryDevice{}
	projectsByKey := map[string]*unifiedDirectoryProject{}
	twinOf := map[string]string{} // device project key -> the server project its Mac reported as its online copy
	agents := make([]unifiedDirectoryAgent, 0)

	// 1. Caller's own active app_chat devices and their projects/agents (revoked grants excluded by appAgentListed).
	for _, a := range unifiedCallerAppAgents(snap, userID) {
		deviceID := strings.TrimSpace(a.Attachment.DeviceID)
		crewID := ""
		crewName := ""
		deviceTab := ""
		if a.Attachment.RuntimeInfo != nil {
			crewID = strings.TrimSpace(a.Attachment.RuntimeInfo.CrewID)
			crewName = strings.TrimSpace(a.Attachment.RuntimeInfo.CrewName)
			deviceTab = strings.TrimSpace(a.Attachment.RuntimeInfo.TeamTab)
		}
		deviceName := strings.TrimSpace(a.Attachment.DeviceName)
		dev := devicesByID[deviceID]
		if dev == nil {
			dev = &unifiedDirectoryDevice{DeviceID: deviceID, MachineName: deviceName, Online: true}
			devicesByID[deviceID] = dev
		} else if dev.MachineName == "" && deviceName != "" {
			dev.MachineName = deviceName
		}
		dev.AgentCount++
		if crewID != "" {
			pKey := unifiedHostKindDevice + ":" + deviceID + ":" + crewID
			proj := projectsByKey[pKey]
			if proj == nil {
				proj = &unifiedDirectoryProject{
					HostKind:      unifiedHostKindDevice,
					DeviceID:      deviceID,
					MachineName:   deviceName,
					ProjectID:     crewID,
					Name:          firstNonEmptyTrimmed(crewName, crewID),
					WorkspacePath: formatLinkedMachineTarget(linkedMachineSideDevice, deviceID, crewID),
					CompanyServer: serverOrigin,
				}
				projectsByKey[pKey] = proj
			} else if proj.MachineName == "" && deviceName != "" {
				proj.MachineName = deviceName
			}
			proj.AgentCount++
			if twin := unifiedAgentTwinProject(a); twin != "" && twinOf[pKey] == "" {
				twinOf[pKey] = twin
			}
		}
		agents = append(agents, unifiedDirectoryAgent{
			HostKind:       unifiedHostKindDevice,
			DeviceID:       deviceID,
			ProjectID:      crewID,
			AgentID:        a.ID,
			Name:           firstNonEmptyTrimmed(a.Label, a.Name, "Agent"),
			Target:         "agent:" + a.Name,
			ConversationID: a.Attachment.SessionID,
			DeviceTab:      deviceTab,
			Purpose:        a.Purpose,
			Online:         namedAgentOnline(a),
			Yours:          true,
		})
	}

	// 2. Caller's owned server-side Crew projects (same-user only; Team visibility stays separate). A server project
	// that is the online copy of one of the caller's Mac projects is that same project (#7454): it is listed once, as
	// the Mac project, carrying the pair; while the Mac's chats are not registered it is listed as the online copy.
	var pairs []string
	if ownersReg := defaultProjectOwners(); ownersReg != nil {
		if allOwners, allErr := ownersReg.All(); allErr == nil {
			for _, rec := range allOwners {
				if rec.Product != crewProfileID || rec.OwnerID != userID || strings.TrimSpace(rec.ProjectID) == "" {
					continue
				}
				root := crewProjectRootByID(rec.ProjectID)
				if root == "" || !projectDiscoveryRootIsCurrent(root) {
					continue
				}
				pKey := unifiedHostKindServer + "::" + rec.ProjectID
				if _, exists := projectsByKey[pKey]; exists {
					continue
				}
				rawManifest, manifestExists, manifestErr := readFileFromWorkspace(r.Context(), filepath.ToSlash(filepath.Join(strings.TrimSuffix(root, "/"), "product.json")))
				if manifestErr != nil || !manifestExists {
					continue
				}
				var manifest productProjectManifest
				if json.Unmarshal([]byte(rawManifest), &manifest) != nil {
					continue
				}
				displayName := strings.TrimSpace(manifest.displayTitle())
				if displayName == "" {
					continue
				}
				peer, macName := unifiedServerTwinPeer(rec.ProjectID)
				if dev := unifiedPairedDeviceProject(projectsByKey, twinOf, rec.ProjectID, peer); dev != nil {
					dev.Paired = &unifiedProjectPair{HostKind: unifiedHostKindServer, ProjectID: rec.ProjectID}
					pairs = append(pairs, rec.ProjectID+"=device:"+dev.DeviceID+":"+dev.ProjectID)
					continue
				}
				proj := &unifiedDirectoryProject{
					HostKind:      unifiedHostKindServer,
					ProjectID:     rec.ProjectID,
					Name:          displayName,
					WorkspacePath: canonicalCrewWorkspaceRoot(root),
					CompanyServer: serverOrigin,
				}
				if peer != "" {
					proj.Paired = &unifiedProjectPair{HostKind: unifiedHostKindDevice, ProjectID: peer, MachineName: macName}
					pairs = append(pairs, rec.ProjectID+"=device_not_registered:"+peer)
				}
				projectsByKey[pKey] = proj
			}
		}
	}
	slices.Sort(pairs)
	pairLogKey := "unified_hub|paired|" + userID
	if _, logged := logOnChangeLast.Load(pairLogKey); len(pairs) > 0 || logged {
		logOnChange(pairLogKey, "[UNIFIED_HUB] event=paired_projects_listed_once user=%s pairs=%d %s", sanitizeUserIDForPath(userID), len(pairs), strings.Join(pairs, ","))
	}

	devices := make([]unifiedDirectoryDevice, 0, len(devicesByID))
	for _, d := range devicesByID {
		devices = append(devices, *d)
	}
	slices.SortFunc(devices, func(a, b unifiedDirectoryDevice) int {
		return strings.Compare(a.DeviceID, b.DeviceID)
	})
	projects := make([]unifiedDirectoryProject, 0, len(projectsByKey))
	for _, p := range projectsByKey {
		projects = append(projects, *p)
	}
	slices.SortFunc(projects, func(a, b unifiedDirectoryProject) int {
		if a.HostKind != b.HostKind {
			return strings.Compare(a.HostKind, b.HostKind)
		}
		if a.DeviceID != b.DeviceID {
			return strings.Compare(a.DeviceID, b.DeviceID)
		}
		return strings.Compare(a.ProjectID, b.ProjectID)
	})

	resp := unifiedDirectoryResponse{
		CompanyServer:    serverOrigin,
		DirectoryVersion: ver,
		Devices:          devices,
		Projects:         projects,
		Agents:           agents,
		Links:            linkDoc.Links,
	}
	payload, err := json.Marshal(resp)
	if err != nil {
		externalError(w, http.StatusInternalServerError, "encode_failed", "Could not encode unified directory.")
		return
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(payload)
	log.Printf("[DIRECTORY_SYNC] user=%s version=%d projects=%d devices=%d agents=%d links=%d bytes=%d ms=%d reason=fetched",
		sanitizeUserIDForPath(userID), ver, len(projects), len(devices), len(agents), len(linkDoc.Links), len(payload), time.Since(start).Milliseconds())
}

// Local device mirror cache for canonical server-side unified links (#7439).
type unifiedLinksMirrorEntry struct {
	etag      string
	fetchedAt time.Time
	links     []unifiedLinkEdge
}

const unifiedLinksMirrorTTL = 15 * time.Second

var (
	unifiedLinksMirrorMu sync.Mutex
	unifiedLinksMirror   = map[string]unifiedLinksMirrorEntry{}
)

// fetchUnifiedLinksMirror retrieves this user's canonical unified links from a connected
// company server using ETag / 304 Not Modified so steady-state reads avoid payload transfers.
func fetchUnifiedLinksMirror(ctx context.Context, owner string, conn desktopConnection) []unifiedLinkEdge {
	if !IsLocalMode() || conn.Kind == desktopConnectionKindSSH || normalizeCompanyServerHost(conn.Server) == "" {
		return nil
	}
	cacheKey := owner + "\x00" + conn.ID + "\x00" + conn.Server
	now := time.Now()
	unifiedLinksMirrorMu.Lock()
	cached, hasCached := unifiedLinksMirror[cacheKey]
	unifiedLinksMirrorMu.Unlock()
	if hasCached && now.Sub(cached.fetchedAt) < unifiedLinksMirrorTTL {
		return cached.links
	}

	bounded, cancel := context.WithTimeout(ctx, desktopAgentNetworkTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(bounded, http.MethodGet, strings.TrimRight(conn.Server, "/")+"/api/unified-links", nil)
	if err != nil {
		return cached.links
	}
	if cached.etag != "" {
		req.Header.Set("If-None-Match", cached.etag)
	}
	resp, err := desktopServerDo(&http.Client{Timeout: desktopAgentNetworkTimeout}, owner, conn, req)
	if err != nil {
		return cached.links
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		unifiedLinksMirrorMu.Lock()
		unifiedLinksMirror[cacheKey] = unifiedLinksMirrorEntry{
			etag:      firstNonEmptyTrimmed(resp.Header.Get("ETag"), cached.etag),
			fetchedAt: time.Now(),
			links:     cached.links,
		}
		unifiedLinksMirrorMu.Unlock()
		return cached.links
	}
	if resp.StatusCode != http.StatusOK {
		return cached.links
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return cached.links
	}
	var parsed struct {
		Links []unifiedLinkEdge `json:"links"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return cached.links
	}
	unifiedLinksMirrorMu.Lock()
	unifiedLinksMirror[cacheKey] = unifiedLinksMirrorEntry{
		etag:      strings.TrimSpace(resp.Header.Get("ETag")),
		fetchedAt: time.Now(),
		links:     parsed.Links,
	}
	unifiedLinksMirrorMu.Unlock()
	return parsed.Links
}

// mirroredUnifiedMachineLinksFor returns savedLinkedMachineProject entries derived from the
// company server's canonical link graph for this local device project (agents-only, same-user).
func mirroredUnifiedMachineLinksFor(ctx context.Context, owner, hereProjectID string) []savedLinkedMachineProject {
	if !IsLocalMode() || strings.TrimSpace(owner) == "" || strings.TrimSpace(hereProjectID) == "" {
		return nil
	}
	localDevice := desktopMachineID()
	if localDevice == "" {
		return nil
	}
	var out []savedLinkedMachineProject
	seen := map[string]bool{}
	for _, srvConn := range localCompanyServerConnections(owner) {
		srvHost := normalizeCompanyServerHost(srvConn.Server)
		if srvHost == "" {
			continue
		}
		edges := fetchUnifiedLinksMirror(ctx, owner, srvConn)
		for _, edge := range edges {
			var peer unifiedLinkNode
			switch {
			case edge.From.HostKind == unifiedHostKindDevice && edge.From.DeviceID == localDevice && edge.From.ProjectID == hereProjectID:
				peer = edge.To
			case edge.To.HostKind == unifiedHostKindDevice && edge.To.DeviceID == localDevice && edge.To.ProjectID == hereProjectID:
				peer = edge.From
			default:
				continue
			}
			if peer.HostKind != unifiedHostKindDevice || peer.DeviceID == "" || peer.ProjectID == "" || peer.DeviceID == localDevice {
				continue
			}
			entry := savedLinkedMachineProject{
				Side:          linkedMachineSideDevice,
				DeviceID:      peer.DeviceID,
				ProjectID:     peer.ProjectID,
				CompanyServer: srvHost,
				Agents:        normalizeLinkedAgentIDs(edge.Agents),
				LinkedBack:    true,
			}
			key := entry.reachKey()
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, entry)
		}
	}
	return out
}

var errUnifiedDeviceGrantMismatch = errors.New("this sign-in is already bound to another device")

const sshLinkMigrationBackoffTTL = 60 * time.Second

var (
	sshLinkMigrationMu      sync.Mutex
	sshLinkMigrationBackoff = map[string]time.Time{}
)

func invalidateUnifiedLinksMirror(owner, connID, server string) {
	cacheKey := owner + "\x00" + connID + "\x00" + server
	unifiedLinksMirrorMu.Lock()
	delete(unifiedLinksMirror, cacheKey)
	unifiedLinksMirrorMu.Unlock()
}

func invalidateSSHLinkMigrationCache(connID string) {
	connID = strings.TrimSpace(connID)
	sshLinkMigrationMu.Lock()
	if connID == "" {
		sshLinkMigrationBackoff = map[string]time.Time{}
	} else {
		needle := "|ssh:" + connID + ":"
		for k := range sshLinkMigrationBackoff {
			if strings.Contains(k, needle) {
				delete(sshLinkMigrationBackoff, k)
			}
		}
	}
	sshLinkMigrationMu.Unlock()
}

func sshConnectionForDeviceID(owner, deviceID string) (desktopConnection, bool) {
	if !IsLocalMode() || strings.TrimSpace(owner) == "" || strings.TrimSpace(deviceID) == "" {
		return desktopConnection{}, false
	}
	records, err := readDesktopConnections(owner)
	if err != nil {
		return desktopConnection{}, false
	}
	deviceID = strings.TrimSpace(deviceID)
	for _, c := range records {
		if c.Kind == desktopConnectionKindSSH && strings.TrimSpace(c.RelayDeviceID) == deviceID {
			return c, true
		}
	}
	return desktopConnection{}, false
}

func orderedLocalCompanyServers(owner, sourceWorkspace string, preferredConnID string) []desktopConnection {
	localServers := localCompanyServerConnections(owner)
	if len(localServers) <= 1 {
		return localServers
	}
	pairedConnID := ""
	if strings.TrimSpace(sourceWorkspace) != "" {
		if paired, isPaired, err := pairedServerCrewFor(owner, sourceWorkspace); err == nil && isPaired {
			pairedConnID = paired.conn.ID
		}
	}
	ordered := make([]desktopConnection, 0, len(localServers))
	used := make([]bool, len(localServers))
	pick := func(id string) {
		if id == "" {
			return
		}
		for i, c := range localServers {
			if !used[i] && c.ID == id {
				used[i] = true
				ordered = append(ordered, c)
			}
		}
	}
	pick(pairedConnID)
	pick(preferredConnID)
	for i, c := range localServers {
		if !used[i] {
			ordered = append(ordered, c)
		}
	}
	return ordered
}

// resolveSharedCompanyServerForSSH determines whether this local host and an SSH/headless
// machine share an authenticated company server, returning that company-server connection
// and the remote machine's stable device_id (#7453 D2).
func resolveSharedCompanyServerForSSH(ctx context.Context, owner, sourceWorkspace string, conn desktopConnection, targetProjectID string, allowSSHProbe bool) (desktopConnection, string, string, string) {
	if !IsLocalMode() {
		return desktopConnection{}, "", "", "not_local_mode"
	}
	localDevice := desktopMachineID()
	if localDevice == "" {
		return desktopConnection{}, "", "", "no_local_device"
	}
	if conn.Kind != desktopConnectionKindSSH {
		return desktopConnection{}, "", "", "not_ssh_connection"
	}
	localServers := orderedLocalCompanyServers(owner, sourceWorkspace, conn.RelayServerID)
	if len(localServers) == 0 {
		return desktopConnection{}, "", "", "no_company_server"
	}

	// Fast path: use persisted RelayDeviceID against the shared company server(s) without an SSH hop.
	remoteDev := strings.TrimSpace(conn.RelayDeviceID)
	if remoteDev != "" {
		if remoteDev == localDevice {
			return desktopConnection{}, "", "", "same_machine"
		}
		for _, srvConn := range localServers {
			srvHost := normalizeCompanyServerHost(srvConn.Server)
			if srvHost == "" {
				continue
			}
			if conn.RelayServerID != "" && conn.RelayServerID == srvConn.ID {
				return srvConn, srvHost, remoteDev, ""
			}
			if rows, ok := desktopAgentNetworkRowsForConnection(ctx, owner, srvConn); ok {
				for _, row := range rows {
					if row["yours"] == true && row["hidden"] != true && stringField(row["device_id"]) == remoteDev {
						return srvConn, srvHost, remoteDev, ""
					}
				}
			}
		}
	}

	if !allowSSHProbe {
		return desktopConnection{}, "", "", "no_shared_company_server"
	}
	// Never stall hot paths waiting on an offline real SSH tunnel.
	if _, isVirtualSSH := sshTunnelConnIDFromAddr(companyServerHost(conn.Server)); isVirtualSSH {
		if skipReason, _ := desktopAgentNetworkConnSkipReason(owner, conn); skipReason != "" {
			return desktopConnection{}, "", "", skipReason
		}
	}

	bounded, cancel := context.WithTimeout(ctx, desktopAgentNetworkTimeout)
	defer cancel()
	var reply struct {
		Connections []desktopConnection `json:"connections"`
		DeviceID    string              `json:"device_id"`
		MachineID   string              `json:"machine_id"`
	}
	if err := crewTeamRemoteJSON(bounded, owner, conn, http.MethodGet, "/api/desktop-connections", nil, &reply); err != nil {
		return desktopConnection{}, "", "", "remote_unreachable"
	}
	if reply.DeviceID != "" || reply.MachineID != "" {
		_, _ = persistSSHConnectionIdentity(owner, conn.ID, reply.MachineID, reply.DeviceID)
	}
	remoteDev = firstNonEmptyTrimmed(reply.DeviceID, remoteDev)
	if remoteDev == "" {
		return desktopConnection{}, "", "", "missing_remote_device_id"
	}
	if remoteDev == localDevice {
		return desktopConnection{}, "", "", "same_machine"
	}
	remoteHosts := companyServersOf(reply.Connections)
	if len(remoteHosts) == 0 {
		return desktopConnection{}, "", "", "no_shared_company_server"
	}
	for _, srvConn := range localServers {
		srvHost := normalizeCompanyServerHost(srvConn.Server)
		if srvHost != "" && slices.Contains(remoteHosts, srvHost) {
			return srvConn, srvHost, remoteDev, ""
		}
	}
	return desktopConnection{}, "", "", "no_shared_company_server"
}

func upsertUnifiedDeviceLink(ctx context.Context, owner string, srvConn desktopConnection, localDevice, sourceProjectID, remoteDeviceID, targetProjectID string, agents []string) error {
	srvHost := normalizeCompanyServerHost(srvConn.Server)
	if srvHost == "" || localDevice == "" || sourceProjectID == "" || remoteDeviceID == "" || targetProjectID == "" {
		return errors.New("incomplete unified link endpoints")
	}
	bounded, cancel := context.WithTimeout(ctx, desktopAgentNetworkTimeout)
	defer cancel()
	payload := map[string]any{
		"from":           unifiedLinkNode{HostKind: unifiedHostKindDevice, DeviceID: localDevice, ProjectID: sourceProjectID},
		"to":             unifiedLinkNode{HostKind: unifiedHostKindDevice, DeviceID: remoteDeviceID, ProjectID: targetProjectID},
		"agents":         normalizeLinkedAgentIDs(agents),
		"company_server": srvHost,
	}
	if err := crewTeamRemoteJSON(bounded, owner, srvConn, http.MethodPost, "/api/unified-links", payload, nil); err != nil {
		return err
	}
	invalidateUnifiedLinksMirror(owner, srvConn.ID, srvConn.Server)
	return nil
}

func deleteUnifiedDeviceLink(ctx context.Context, owner string, srvConn desktopConnection, localDevice, sourceProjectID, remoteDeviceID, targetProjectID string) error {
	if localDevice == "" || sourceProjectID == "" || remoteDeviceID == "" || targetProjectID == "" {
		return nil
	}
	bounded, cancel := context.WithTimeout(ctx, desktopAgentNetworkTimeout)
	defer cancel()
	payload := map[string]any{
		"from": unifiedLinkNode{HostKind: unifiedHostKindDevice, DeviceID: localDevice, ProjectID: sourceProjectID},
		"to":   unifiedLinkNode{HostKind: unifiedHostKindDevice, DeviceID: remoteDeviceID, ProjectID: targetProjectID},
	}
	if err := crewTeamRemoteJSON(bounded, owner, srvConn, http.MethodDelete, "/api/unified-links", payload, nil); err != nil {
		return err
	}
	invalidateUnifiedLinksMirror(owner, srvConn.ID, srvConn.Server)
	return nil
}

func mergeMigratedAgentScopes(a, b []string) []string {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	return normalizeLinkedAgentIDs(append(append([]string{}, a...), b...))
}

func companyServerConnectionByHost(owner, host string) (desktopConnection, bool) {
	want := normalizeCompanyServerHost(host)
	if want == "" {
		return desktopConnection{}, false
	}
	for _, c := range localCompanyServerConnections(owner) {
		if normalizeCompanyServerHost(c.Server) == want {
			return c, true
		}
	}
	return desktopConnection{}, false
}

// maybeAutoMigrateSSHLinks upgrades legacy machine:ssh:<connID>:<projectID> links to
// machine:device:<deviceID>:<projectID> and upserts them into POST /api/unified-links
// whenever both sides share a company server (#7453 D2). Links without a shared reachable
// company server remain intact as offline fallback and log reason=offline_fallback.
func maybeAutoMigrateSSHLinks(ctx context.Context, owner, sourceWorkspace string, saved []savedLinkedMachineProject, forceProbe bool) []savedLinkedMachineProject {
	if !IsLocalMode() || strings.TrimSpace(owner) == "" || strings.TrimSpace(sourceWorkspace) == "" || len(saved) == 0 {
		return saved
	}
	hasSSH := false
	for _, m := range saved {
		if m.Side == linkedMachineSideSSH {
			hasSSH = true
			break
		}
	}
	if !hasSSH {
		return saved
	}
	localDevice := desktopMachineID()
	sourceProjectID := crewProjectIDOfRoot(sourceWorkspace)
	if localDevice == "" || sourceProjectID == "" {
		return saved
	}
	canonicalRoot := canonicalCrewWorkspaceRoot(sourceWorkspace)
	existingDeviceByKey := map[string]savedLinkedMachineProject{}
	for _, m := range saved {
		if m.Side == linkedMachineSideDevice {
			existingDeviceByKey[m.reachKey()] = m
		}
	}

	now := time.Now()
	replacements := map[string]savedLinkedMachineProject{}
	for _, m := range saved {
		if m.Side != linkedMachineSideSSH {
			continue
		}
		sshKey := m.reachKey()
		backoffKey := canonicalRoot + "|" + sshKey
		if !forceProbe {
			sshLinkMigrationMu.Lock()
			until, backedOff := sshLinkMigrationBackoff[backoffKey]
			sshLinkMigrationMu.Unlock()
			if backedOff && now.Before(until) {
				logOnChange("ssh_mig_fallback|"+backoffKey, "[CREW_LINK] event=ssh_link_kept source=%s target=%s reason=offline_fallback", canonicalRoot, sshKey)
				continue
			}
		}
		conn, err := desktopConnectionFor(owner, m.ConnectionID)
		if err != nil || conn.Kind != desktopConnectionKindSSH {
			continue
		}
		srvConn, srvHost, remoteDeviceID, reason := resolveSharedCompanyServerForSSH(ctx, owner, sourceWorkspace, conn, m.ProjectID, true)
		if reason != "" {
			sshLinkMigrationMu.Lock()
			sshLinkMigrationBackoff[backoffKey] = time.Now().Add(sshLinkMigrationBackoffTTL)
			sshLinkMigrationMu.Unlock()
			logOnChange("ssh_mig_fallback|"+backoffKey+"|"+reason, "[CREW_LINK] event=ssh_link_kept source=%s target=%s reason=offline_fallback detail=%s", canonicalRoot, sshKey, reason)
			continue
		}
		targetDevKey := linkedMachineReachKey(linkedMachineSideDevice, remoteDeviceID, m.ProjectID)
		mergedAgents := normalizeLinkedAgentIDs(m.Agents)
		if existingDev, exists := existingDeviceByKey[targetDevKey]; exists {
			mergedAgents = mergeMigratedAgentScopes(existingDev.Agents, mergedAgents)
		}
		if upsertErr := upsertUnifiedDeviceLink(ctx, owner, srvConn, localDevice, sourceProjectID, remoteDeviceID, m.ProjectID, mergedAgents); upsertErr != nil {
			sshLinkMigrationMu.Lock()
			sshLinkMigrationBackoff[backoffKey] = time.Now().Add(sshLinkMigrationBackoffTTL)
			sshLinkMigrationMu.Unlock()
			logOnChange("ssh_mig_defer|"+backoffKey, "[CREW_LINK] event=ssh_migration_deferred source=%s target=%s server=%q reason=offline_fallback err=%q", canonicalRoot, sshKey, srvHost, upsertErr.Error())
			continue
		}
		upgraded := savedLinkedMachineProject{
			Side:          linkedMachineSideDevice,
			DeviceID:      remoteDeviceID,
			MachineName:   firstNonEmptyTrimmed(m.MachineName, sshConnectionDisplayName(conn)),
			ProjectID:     m.ProjectID,
			ProjectName:   m.ProjectName,
			Workspace:     m.Workspace,
			Folder:        m.Folder,
			CompanyServer: srvHost,
			Agents:        mergedAgents,
			LinkedBack:    true,
			Team:          m.Team,
		}
		replacements[sshKey] = upgraded
		sshLinkMigrationMu.Lock()
		delete(sshLinkMigrationBackoff, backoffKey)
		sshLinkMigrationMu.Unlock()
		log.Printf("[CREW_LINK] event=migrated_ssh_to_device source=%s from=%s to=%s server=%q agents=%d", canonicalRoot, sshKey, upgraded.reachKey(), srvHost, len(mergedAgents))
	}
	if len(replacements) == 0 {
		return saved
	}

	var updated []savedLinkedMachineProject
	err := mutateProjectRuntimeManifest(ctx, crewProfileID, sourceWorkspace, func(manifest, _ map[string]any) (bool, error) {
		existing := decodeLinkedMachineProjectsRaw(manifest["linked_machine_projects"])
		byKey := make(map[string]savedLinkedMachineProject, len(existing))
		order := make([]string, 0, len(existing))
		changed := false
		put := func(entry savedLinkedMachineProject) {
			k := entry.reachKey()
			if k == "" {
				return
			}
			if prev, exists := byKey[k]; exists {
				entry.Agents = mergeMigratedAgentScopes(prev.Agents, entry.Agents)
				entry.MachineName = firstNonEmptyTrimmed(entry.MachineName, prev.MachineName)
				entry.ProjectName = firstNonEmptyTrimmed(entry.ProjectName, prev.ProjectName)
				entry.Workspace = firstNonEmptyTrimmed(entry.Workspace, prev.Workspace)
				entry.Folder = firstNonEmptyTrimmed(entry.Folder, prev.Folder)
				entry.CompanyServer = firstNonEmptyTrimmed(entry.CompanyServer, prev.CompanyServer)
				if entry.Team == nil {
					entry.Team = prev.Team
				}
				entry.LinkedBack = entry.LinkedBack || prev.LinkedBack
				byKey[k] = entry
				return
			}
			byKey[k] = entry
			order = append(order, k)
		}
		for _, cur := range existing {
			if upgraded, ok := replacements[cur.reachKey()]; ok {
				put(upgraded)
				changed = true
				continue
			}
			put(cur)
		}
		if !changed {
			updated = existing
			return false, nil
		}
		next := make([]savedLinkedMachineProject, 0, len(order))
		for _, k := range order {
			next = append(next, byKey[k])
		}
		manifest["linked_machine_projects"] = next
		updated = next
		return true, nil
	})
	if err != nil {
		log.Printf("[CREW_LINK] event=migrate_ssh_write_failed source=%s err=%q", canonicalRoot, err.Error())
		return saved
	}
	if len(updated) > 0 {
		return updated
	}
	return saved
}
