package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// The "From Claude Code" section (#8241, owner go-ahead 15 Dec): claude.ai sessions whose folder and repository
// match no project, in the default window (active + 14 days, at most 20), with "Add to project". The rows come
// from remote control chats' discovery (RCReconciledRows); onboarding decides the window and the placement.

type claudeSessionView struct {
	SessionID    string    `json:"session_id"`
	Title        string    `json:"title"`
	State        string    `json:"state"` // working, waiting, idle, offline
	UpdatedAt    time.Time `json:"updated_at"`
	ProjectID    string    `json:"project_id"` // a project ID, or "from_claude_code"
	ConnectionID     string    `json:"connection_id,omitempty"`
	MachineName      string    `json:"machine_name,omitempty"`
	HostName         string    `json:"host_name,omitempty"`
	HostConnectionID string    `json:"host_connection_id,omitempty"`
	EnvironmentKind  string    `json:"environment_kind,omitempty"`
	Origin           string    `json:"origin,omitempty"`
	Surface          string    `json:"surface,omitempty"`
	Folder           string    `json:"folder,omitempty"`
	FolderHere   bool      `json:"folder_here"` // the session's folder is on this Mac, so it can become a project
	URL          string    `json:"url"`
	// Tab is the AgentWorks chat the session is in, when it sits in a project (opened with project_id).
	Tab string `json:"tab,omitempty"`
}

type claudeSessionsView struct {
	Sessions []claudeSessionView `json:"sessions"`
	Archived int                 `json:"archived"`
}

func claudeSessionState(worker, connection string) string {
	if connection == "disconnected" || connection == "offline" {
		return "offline"
	}
	switch worker {
	case "running":
		return "working"
	case "requires_action":
		return "waiting"
	case "idle":
		return "idle"
	}
	return "offline"
}

func (api *StreamingAPI) claudeSessionsFor(userID string) claudeSessionsView {
	rows := api.RCReconciledRows(userID)
	byID := make(map[string]RCReconciledRow, len(rows))
	window := make([]claudeSessionRow, 0, len(rows))
	for _, r := range rows {
		byID[r.SessionID] = r
		state := claudeSessionState(r.WorkerStatus, r.ConnectionStatus)
		window = append(window, claudeSessionRow{SessionID: r.SessionID, Title: r.Title, Status: r.Status,
			Active: state == "working" || state == "waiting", UpdatedAt: r.UpdatedAt, Dir: r.Checkout.Dir, Repo: r.Checkout.Repo})
	}
	shown, archived := claudeSessionsWindow(userID, window, time.Now())
	out := claudeSessionsView{Sessions: []claudeSessionView{}, Archived: archived}
	for _, s := range shown {
		r := byID[s.SessionID]
		v := claudeSessionView{SessionID: r.SessionID, Title: sanitizeRCTitle(r.Title), State: claudeSessionState(r.WorkerStatus, r.ConnectionStatus),
			UpdatedAt: r.UpdatedAt, ProjectID: firstNonEmptyTrimmed(r.ProjectID, claudeSessionsFromClaudeCode),
			ConnectionID: r.ConnectionID, MachineName: r.MachineName, HostName: r.HostName, HostConnectionID: r.HostConnectionID,
			EnvironmentKind: r.EnvironmentKind, Origin: r.Origin, Surface: r.Surface,
			URL: claudeCodeWebURL(r.SessionID)}
		if _, tab, ok := strings.Cut(r.TabKey, codeChatSideMarker); ok && v.ProjectID != claudeSessionsFromClaudeCode {
			v.Tab = tab
		}
		if dir := strings.TrimSpace(r.Checkout.Dir); dir != "" && filepath.IsAbs(dir) {
			v.Folder = filepath.Clean(dir)
			if r.Surface != "cloud" {
				if info, err := os.Stat(v.Folder); err == nil && info.IsDir() {
					v.FolderHere = true
				}
			}
		}
		out.Sessions = append(out.Sessions, v)
	}
	return out
}

// placeClaudeSessionManually saves the project the person picked for a session (on this Mac or a connected SSH
// machine, #8767) and materializes the project chat tab immediately so the left menu shows it right away without
// waiting for the next poll.
func (api *StreamingAPI) placeClaudeSessionManually(r *http.Request, userID, sessionID, projectID, connectionID string) (int, string) {
	m := api.rcManager
	if m == nil {
		return http.StatusNotFound, "Your Claude Code sessions are not connected on this Mac."
	}
	connectionID = strings.TrimSpace(connectionID)
	if connectionID == "local" {
		connectionID = ""
	}
	projects, _, _ := m.discoverAllProjects(r.Context(), userID, connectionID != "")
	var target rcProjectTarget
	owned := false
	for _, p := range projects {
		if p.projectID == projectID && p.connectionID == connectionID {
			target = p
			owned = true
			break
		}
	}
	if !owned && connectionID != "" {
		conn, exists := resolveSSHConnectionByNameOrID(userID, connectionID)
		if !exists {
			log.Printf("[CLAUDE_SYNC] event=manual_place_refused user=%s session=%s machine=%s project=%s reason=project_not_found", userID, sessionID, connectionID, projectID)
			return http.StatusNotFound, "That SSH machine is no longer connected."
		}
		// Check whether the SSH machine is unreachable right now.
		if _, _, reachable := m.fetchSSHMachineSummary(r.Context(), userID, conn); !reachable {
			log.Printf("[CLAUDE_SYNC] event=manual_place_refused user=%s session=%s machine=%s project=%s reason=machine_offline", userID, sessionID, conn.ID, projectID)
			return http.StatusServiceUnavailable, fmt.Sprintf("%s is offline — reconnect it to place sessions there.", firstNonEmptyTrimmed(conn.Name, conn.ID))
		}
		log.Printf("[CLAUDE_SYNC] event=manual_place_refused user=%s session=%s machine=%s project=%s reason=project_not_found", userID, sessionID, conn.ID, projectID)
		return http.StatusNotFound, "That project was not found on " + firstNonEmptyTrimmed(conn.Name, conn.ID) + "."
	}
	if !owned {
		log.Printf("[CLAUDE_SYNC] event=manual_place_refused user=%s session=%s project=%s reason=not_own_project", userID, sessionID, projectID)
		return http.StatusForbidden, "Pick one of your own projects on this Mac or a connected SSH machine."
	}
	m.mu.Lock()
	m.loadPersistedLocked()
	var linkKey string
	var entry *rcLinkEntry
	for key, e := range m.links {
		if e != nil && e.claudeSessionID == sessionID {
			linkKey, entry = key, e
			break
		}
	}
	if entry == nil {
		m.mu.Unlock()
		log.Printf("[CLAUDE_SYNC] event=manual_place_refused user=%s session=%s project=%s reason=unknown_session", userID, sessionID, projectID)
		return http.StatusNotFound, "That Claude Code session isn't listed any more. Refresh and try again."
	}
	from := entry.projectID
	oldKey := entry.conversationKey
	oldAWSessionID := entry.awSessionID
	accountID := entry.accountID
	tab := entry.tab
	if !crewMacTabID(tab) {
		digest := sha256.Sum256([]byte(accountID + "\x00" + sessionID))
		tab = fmt.Sprintf("rc-%x", digest[:16])
	}
	newConvKey := projectID + codeChatSideMarker + tab
	title := sanitizeRCTitle(entry.title)
	m.mu.Unlock()

	var record ProductConversationRecord
	if target.workspacePath != "" && api.agentProfiles != nil {
		if workProfile, err := api.agentProfiles.Resolve(crewProfileID, 0, userID); err == nil {
			store := defaultProductConversationRegistryStore()
			if created, err := store.resolveOrCreate(r.Context(), userID, workProfile, productConversationBinding{
				ConversationKey: newConvKey,
				WorkspacePath:   target.workspacePath,
				ResourceID:      projectID,
				Title:           title,
			}, ""); err == nil {
				record = created
				if existingID, idErr := store.agentIdentity(r.Context(), userID, crewProfileID, newConvKey); idErr != nil || strings.TrimSpace(existingID.Name) == "" {
					_, _ = store.setAgentIdentity(r.Context(), userID, crewProfileID, newConvKey, &title, nil, "rc discovery")
				}
				ensureRCTabClaudeModel(r.Context(), store, userID, newConvKey, accountID, &workProfile)
				if target.connectionID == "" {
					go api.refreshMacSharedPurposes(context.WithoutCancel(r.Context()), projectID)
				}
			} else {
				log.Printf("[CLAUDE_SYNC] event=manual_place_create_failed user=%s session=%s project=%s reason=create_failed", userID, sessionID, projectID)
			}
		}
	}

	if oldKey != "" && oldKey != newConvKey {
		m.retireMovedRow(r.Context(), userID, sessionID, oldKey, newConvKey, projects, map[string]ProductConversationRecord{})
	}

	var staleBrowser, activeBrowser *rcBrowserSession
	m.mu.Lock()
	if live := m.links[linkKey]; live != nil {
		if oldKey != "" && oldKey != newConvKey {
			delete(m.byConvKey, oldKey)
			if oldProject, oldTab, ok := strings.Cut(oldKey, codeChatSideMarker); ok {
				api.rcMacSessions.Delete([3]string{userID, oldProject, oldTab})
			}
		}
		if oldAWSessionID != "" && oldAWSessionID != record.SessionID {
			delete(m.byAW, oldAWSessionID)
			if live.browser != nil {
				staleBrowser = live.browser
				live.browser = nil
			}
		}
		live.matchedBy = rcMatchedByManual
		live.isExternal = true
		live.projectID = projectID
		live.connectionID = target.connectionID
		live.machineName = target.machineName
		live.workspacePath = target.workspacePath
		live.conversationKey = newConvKey
		live.tab = tab
		if record.SessionID != "" {
			live.awSessionID = record.SessionID
			m.byAW[record.SessionID] = live
			if live.browser == nil {
				live.browser = newRCBrowserSession(api, userID, accountID, sessionID, record.SessionID)
			}
			activeBrowser = live.browser
		}
		m.byConvKey[newConvKey] = live
	}
	m.persisted[linkKey] = rcPersistedLink{
		AccountID:       accountID,
		ClaudeSessionID: sessionID,
		MatchedBy:       rcMatchedByManual,
		ProjectID:       projectID,
		ConnectionID:    target.connectionID,
		MachineName:     target.machineName,
		ConversationKey: newConvKey,
		Tab:             tab,
	}
	m.savePersistedLocked()
	if rows := m.reconciledByUser[userID]; len(rows) > 0 {
		for i := range rows {
			if rows[i].SessionID == sessionID {
				rows[i].ProjectID = projectID
				rows[i].ConnectionID = target.connectionID
				rows[i].MachineName = target.machineName
				if target.machineName != "" {
					rows[i].HostName = target.machineName
				}
				rows[i].TabKey = newConvKey
				rows[i].MatchedBy = rcMatchedByManual
			}
		}
		m.reconciledByUser[userID] = rows
	}
	m.mu.Unlock()

	if staleBrowser != nil {
		go staleBrowser.Close()
	}
	if activeBrowser != nil {
		api.rcMacSessions.Store([3]string{userID, projectID, tab}, &rcMacRelay{session: activeBrowser})
	}
	publishCrewPanelChanged(projectID)
	livefeed.Default.PublishToUser(livefeed.AgentGroups, userID, projectID)
	m.notifyLiveFeed(userID, false)
	m.trigger()
	if target.connectionID != "" {
		log.Printf("[CLAUDE_SYNC] event=place_machine session=%s machine=%s project=%s matched_by=manual", sessionID, target.connectionID, projectID)
	}
	log.Printf("[CLAUDE_SYNC] event=manual_place user=%s session=%s from=%s project=%s machine=%s tab=%s aw_session=%s", userID, sessionID, firstNonEmptyTrimmed(from, "none"), projectID, firstNonEmptyTrimmed(target.connectionID, "local"), tab, record.SessionID)
	return http.StatusOK, ""
}

func (api *StreamingAPI) handleClaudeSessions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	if claims == nil || !featureflags.On(claudeAILinkFlag) || !IsLocalMode() || IsMultiUserMode() {
		if r.URL.Query().Get("side_chats") == "1" {
			writeAgentProfileJSON(w, 200, map[string]any{"chats": []AgentProfileSideChat{}})
			return
		}
		writeAgentProfileJSON(w, 200, claudeSessionsView{Sessions: []claudeSessionView{}})
		return
	}
	if r.Method == http.MethodGet {
		if r.URL.Query().Get("side_chats") == "1" {
			projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
			connectionID := strings.TrimSpace(r.URL.Query().Get("connection_id"))
			chats := []AgentProfileSideChat{}
			if api.rcManager != nil && projectID != "" {
				chats = api.rcManager.sshProjectSideChats(claims.UserID, projectID, connectionID)
			}
			writeAgentProfileJSON(w, 200, map[string]any{"chats": chats})
			return
		}
		writeAgentProfileJSON(w, 200, api.claudeSessionsFor(claims.UserID))
		return
	}
	var in struct {
		SessionID    string `json:"session_id"`
		ProjectID    string `json:"project_id"`
		ConnectionID string `json:"connection_id,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || strings.TrimSpace(in.SessionID) == "" || strings.TrimSpace(in.ProjectID) == "" {
		externalError(w, 400, "bad_request", "Choose a session and a project.")
		return
	}
	if status, msg := api.placeClaudeSessionManually(r, claims.UserID, strings.TrimSpace(in.SessionID), strings.TrimSpace(in.ProjectID), strings.TrimSpace(in.ConnectionID)); status != http.StatusOK {
		externalError(w, status, "refused", msg)
		return
	}
	writeAgentProfileJSON(w, 200, api.claudeSessionsFor(claims.UserID))
}
