package server

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// The "From Claude Code" section (#8241, owner go-ahead 15 Dec): claude.ai sessions whose folder and repository
// match no project, in the default window (active + 14 days, at most 20), with "Add to project". The rows come
// from remote control chats' discovery (RCReconciledRows); onboarding decides the window and the placement.

type claudeSessionView struct {
	SessionID  string    `json:"session_id"`
	Title      string    `json:"title"`
	State      string    `json:"state"` // working, waiting, idle, offline
	UpdatedAt  time.Time `json:"updated_at"`
	ProjectID  string    `json:"project_id"` // a project ID, or "from_claude_code"
	Folder     string    `json:"folder,omitempty"`
	FolderHere bool      `json:"folder_here"` // the session's folder is on this Mac, so it can become a project
	URL        string    `json:"url"`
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
			URL: claudeCodeWebURL(r.SessionID)}
		if dir := strings.TrimSpace(r.Checkout.Dir); dir != "" && filepath.IsAbs(dir) {
			v.Folder = filepath.Clean(dir)
			if info, err := os.Stat(v.Folder); err == nil && info.IsDir() {
				v.FolderHere = true
			}
		}
		out.Sessions = append(out.Sessions, v)
	}
	return out
}

// placeClaudeSessionManually saves the project the person picked for a session; discovery reads it on its next
// pass (links.json), so the session becomes an ordinary chat in that project.
func (api *StreamingAPI) placeClaudeSessionManually(r *http.Request, userID, sessionID, projectID string) (int, string) {
	m := api.rcManager
	if m == nil {
		return http.StatusNotFound, "Your Claude Code sessions are not connected on this Mac."
	}
	owned := false
	for _, p := range m.discoverLocalProjects(r.Context(), userID) {
		if p.projectID == projectID {
			owned = true
			break
		}
	}
	if !owned {
		log.Printf("[CLAUDE_SYNC] event=manual_place_refused user=%s session=%s project=%s reason=not_own_project", userID, sessionID, projectID)
		return http.StatusForbidden, "Pick one of your own projects on this Mac."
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
	entry.projectID = "" // the next pass takes the saved project instead of the earlier placement and retires the old row
	entry.workspacePath = ""
	m.persisted[linkKey] = rcPersistedLink{AccountID: entry.accountID, ClaudeSessionID: sessionID, MatchedBy: rcMatchedByManual, ProjectID: projectID, ConversationKey: entry.conversationKey, Tab: entry.tab}
	m.savePersistedLocked()
	m.mu.Unlock()
	m.trigger()
	log.Printf("[CLAUDE_SYNC] event=manual_place user=%s session=%s from=%s project=%s", userID, sessionID, firstNonEmptyTrimmed(from, "none"), projectID)
	return http.StatusOK, ""
}

func (api *StreamingAPI) handleClaudeSessions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	if claims == nil || !featureflags.On(claudeAILinkFlag) || !IsLocalMode() || IsMultiUserMode() {
		writeAgentProfileJSON(w, 200, claudeSessionsView{Sessions: []claudeSessionView{}})
		return
	}
	if r.Method == http.MethodGet {
		writeAgentProfileJSON(w, 200, api.claudeSessionsFor(claims.UserID))
		return
	}
	var in struct {
		SessionID string `json:"session_id"`
		ProjectID string `json:"project_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || strings.TrimSpace(in.SessionID) == "" || strings.TrimSpace(in.ProjectID) == "" {
		externalError(w, 400, "bad_request", "Choose a session and a project.")
		return
	}
	if status, msg := api.placeClaudeSessionManually(r, claims.UserID, strings.TrimSpace(in.SessionID), strings.TrimSpace(in.ProjectID)); status != http.StatusOK {
		externalError(w, status, "refused", msg)
		return
	}
	writeAgentProfileJSON(w, 200, api.claudeSessionsFor(claims.UserID))
}
