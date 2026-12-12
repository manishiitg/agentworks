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
)

const (
	unifiedHostKindServer = "server"
	unifiedHostKindDevice = "device"
)

// unifiedLinkNode identifies one endpoint in the canonical company-server link graph (#7439).
type unifiedLinkNode struct {
	HostKind  string `json:"host_kind"`            // "server" | "device"
	DeviceID  string `json:"device_id,omitempty"`  // required when host_kind == "device"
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
	log.Printf("[DIRECTORY_SYNC] event=version_bumped user=%s version=%d reason=%s", sanitizeUserIDForPath(userID), v, reason)
	return v
}

func resetUnifiedDirectoryVersionForTest() {
	unifiedDirVerMu.Lock()
	unifiedDirVersion = map[string]uint64{}
	unifiedDirVerMu.Unlock()
	unifiedLinksMirrorMu.Lock()
	unifiedLinksMirror = map[string]unifiedLinksMirrorEntry{}
	unifiedLinksMirrorMu.Unlock()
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
			log.Printf("[CREW_LINK] event=refused action=unified_link user=%s from=%s to=%s reason=same_project", sanitizeUserIDForPath(userID), from.canonicalKey(), to.canonicalKey())
			externalError(w, http.StatusBadRequest, "invalid_request", "Cannot link a project to itself.")
			return
		}
		if reqServer := normalizeCompanyServerHost(body.CompanyServer); reqServer != "" && serverOrigin != "" && reqServer != serverOrigin {
			log.Printf("[CREW_LINK] event=refused action=unified_link user=%s from=%s to=%s want_server=%q server=%q reason=different_company_server", sanitizeUserIDForPath(userID), from.canonicalKey(), to.canonicalKey(), reqServer, serverOrigin)
			externalError(w, http.StatusForbidden, "different_company_server", "Both projects must belong to this company server.")
			return
		}
		// Verify caller owns any server-hosted endpoint (strictly same-user, no Team escalation).
		for _, node := range []unifiedLinkNode{from, to} {
			if node.HostKind == unifiedHostKindServer {
				root := crewProjectRootByID(node.ProjectID)
				if root == "" || !crewProjectOwnedByCaller(userID, root) {
					log.Printf("[CREW_LINK] event=refused action=unified_link user=%s node=%s reason=not_owner", sanitizeUserIDForPath(userID), node.canonicalKey())
					externalError(w, http.StatusForbidden, "forbidden", "Only the project owner can link this project.")
					return
				}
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
	agents := make([]unifiedDirectoryAgent, 0)

	// 1. Caller's own active app_chat devices and their projects/agents (revoked grants excluded by appAgentListed).
	for _, a := range snap.Agents {
		if a.UserID != userID || a.Attachment == nil || a.Attachment.DeliveryRoute != appAgentDeliveryRoute {
			continue
		}
		if !appAgentListed(a) {
			continue
		}
		deviceID := strings.TrimSpace(a.Attachment.DeviceID)
		if deviceID == "" {
			continue
		}
		crewID := ""
		crewName := ""
		deviceTab := ""
		if a.Attachment.RuntimeInfo != nil {
			crewID = strings.TrimSpace(a.Attachment.RuntimeInfo.CrewID)
			crewName = strings.TrimSpace(a.Attachment.RuntimeInfo.CrewName)
			deviceTab = strings.TrimSpace(a.Attachment.RuntimeInfo.TeamTab)
		}
		dev := devicesByID[deviceID]
		if dev == nil {
			dev = &unifiedDirectoryDevice{DeviceID: deviceID, Online: true}
			devicesByID[deviceID] = dev
		}
		dev.AgentCount++
		if crewID != "" {
			pKey := unifiedHostKindDevice + ":" + deviceID + ":" + crewID
			proj := projectsByKey[pKey]
			if proj == nil {
				proj = &unifiedDirectoryProject{
					HostKind:      unifiedHostKindDevice,
					DeviceID:      deviceID,
					ProjectID:     crewID,
					Name:          firstNonEmptyTrimmed(crewName, crewID),
					WorkspacePath: formatLinkedMachineTarget(linkedMachineSideDevice, deviceID, crewID),
					CompanyServer: serverOrigin,
				}
				projectsByKey[pKey] = proj
			}
			proj.AgentCount++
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

	// 2. Caller's owned server-side Crew projects (same-user only; Team visibility stays separate).
	if ownersReg := defaultProjectOwners(); ownersReg != nil {
		if allOwners, allErr := ownersReg.All(); allErr == nil {
			for _, rec := range allOwners {
				if rec.Product != crewProfileID || rec.OwnerID != userID || strings.TrimSpace(rec.ProjectID) == "" {
					continue
				}
				root := crewProjectRootByID(rec.ProjectID)
				if root == "" {
					continue
				}
				pKey := unifiedHostKindServer + "::" + rec.ProjectID
				if _, exists := projectsByKey[pKey]; !exists {
					projectsByKey[pKey] = &unifiedDirectoryProject{
						HostKind:      unifiedHostKindServer,
						ProjectID:     rec.ProjectID,
						Name:          readProjectDisplayName(r.Context(), root, rec.ProjectID),
						WorkspacePath: canonicalCrewWorkspaceRoot(root),
						CompanyServer: serverOrigin,
					}
				}
			}
		}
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
