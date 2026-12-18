package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/claudecode"
)

// Claude Mirror Bridge (#8814): lets a paired teammate show an owner's online Claude chat
// on their own claude.ai and Claude phone app while keeping a single running Claude agent on
// the owner's Claude account. Enforces exact AgentWorks pair_access ("write" / "read"),
// keeps tool approvals owner-only, and tears down immediately when Pair access is revoked.

const (
	claudeAILinkMirrorFlag    = "claude_ai_link_mirror"
	claudeAIMirrorMaxPerChat  = 5
	claudeAIMirrorMaxIdle     = 24 * time.Hour
	claudeAIMirrorBacklogMax  = 20
	claudeAIMirrorOriginTTL   = 2 * time.Minute
	claudeAIMirrorFanoutCheck = 30 * time.Second
)

type claudeAIMirrorPrefEntry struct {
	AccountID       string `json:"account_id,omitempty"`
	OwnerID         string `json:"owner_id,omitempty"`
	ProjectID       string `json:"project_id,omitempty"`
	AgentID         string `json:"agent_id,omitempty"`
	ConversationKey string `json:"conversation_key,omitempty"`
	Enabled         bool   `json:"enabled"`
	UpdatedAt       string `json:"updated_at,omitempty"`
}

type claudeAIMirrorPrefStore struct {
	Mirrors map[string]map[string]claudeAIMirrorPrefEntry `json:"mirrors,omitempty"` // chatSessionID -> viewerUserID -> entry
}

var (
	claudeAIMirrorPrefMu    sync.Mutex
	claudeAIMirrorFanouts   sync.Map // chatSessionID -> struct{}
	claudeAIMirrorOrigins   sync.Map // chatSessionID+"\x00"+submissionID -> claudeAIMirrorOriginEntry
	claudeAIMirrorPrefOverride string // test hook when non-empty
)

type claudeAIMirrorOriginEntry struct {
	viewerID string
	at       time.Time
}

func claudeAIMirrorPrefPath() string {
	if claudeAIMirrorPrefOverride != "" {
		return claudeAIMirrorPrefOverride
	}
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return ""
	}
	return filepath.Join(base, "agentworks", "claude-ai-mirror-prefs.json")
}

func claudeAIMirrorStatePath(chatSessionID, viewerID string) string {
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return ""
	}
	safeChat := claudeAILinkUnsafeName.ReplaceAllString(strings.TrimSpace(chatSessionID), "_")
	safeViewer := claudeAILinkUnsafeName.ReplaceAllString(strings.TrimSpace(viewerID), "_")
	return filepath.Join(base, "agentworks", "claude-ai-link", "mirror-"+safeChat+"_"+safeViewer+".json")
}

func claudeAIMirrorSavedSessionID(chatSessionID, viewerID string) string {
	path := claudeAIMirrorStatePath(chatSessionID, viewerID)
	if strings.TrimSpace(path) == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var saved struct {
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(raw, &saved) != nil {
		return ""
	}
	return strings.TrimSpace(saved.SessionID)
}

func readClaudeAIMirrorPrefsFrom(path string) claudeAIMirrorPrefStore {
	out := claudeAIMirrorPrefStore{Mirrors: map[string]map[string]claudeAIMirrorPrefEntry{}}
	if strings.TrimSpace(path) == "" {
		return out
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var loaded claudeAIMirrorPrefStore
	if json.Unmarshal(raw, &loaded) == nil && loaded.Mirrors != nil {
		out.Mirrors = loaded.Mirrors
	}
	return out
}

func getClaudeAIMirrorPref(chatSessionID, viewerID string) (claudeAIMirrorPrefEntry, bool) {
	chatSessionID, viewerID = strings.TrimSpace(chatSessionID), strings.TrimSpace(viewerID)
	if chatSessionID == "" || viewerID == "" {
		return claudeAIMirrorPrefEntry{}, false
	}
	claudeAIMirrorPrefMu.Lock()
	defer claudeAIMirrorPrefMu.Unlock()
	store := readClaudeAIMirrorPrefsFrom(claudeAIMirrorPrefPath())
	entry, ok := store.Mirrors[chatSessionID][viewerID]
	return entry, ok && entry.Enabled
}

func setClaudeAIMirrorPref(chatSessionID, viewerID string, entry claudeAIMirrorPrefEntry, enabled bool) error {
	chatSessionID, viewerID = strings.TrimSpace(chatSessionID), strings.TrimSpace(viewerID)
	path := claudeAIMirrorPrefPath()
	if chatSessionID == "" || viewerID == "" || strings.TrimSpace(path) == "" {
		return os.ErrInvalid
	}
	claudeAIMirrorPrefMu.Lock()
	defer claudeAIMirrorPrefMu.Unlock()
	store := readClaudeAIMirrorPrefsFrom(path)
	if enabled {
		entry.Enabled = true
		entry.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		if store.Mirrors[chatSessionID] == nil {
			store.Mirrors[chatSessionID] = map[string]claudeAIMirrorPrefEntry{}
		}
		store.Mirrors[chatSessionID][viewerID] = entry
	} else {
		if viewers := store.Mirrors[chatSessionID]; viewers != nil {
			delete(viewers, viewerID)
			if len(viewers) == 0 {
				delete(store.Mirrors, chatSessionID)
			}
		}
	}
	return fsutil.WriteJSONAtomic(path, store, 0o600)
}

func clearClaudeAIMirrorPrefsForChat(chatSessionID string) {
	chatSessionID = strings.TrimSpace(chatSessionID)
	path := claudeAIMirrorPrefPath()
	if chatSessionID == "" || strings.TrimSpace(path) == "" {
		return
	}
	claudeAIMirrorPrefMu.Lock()
	defer claudeAIMirrorPrefMu.Unlock()
	store := readClaudeAIMirrorPrefsFrom(path)
	if _, ok := store.Mirrors[chatSessionID]; !ok {
		return
	}
	delete(store.Mirrors, chatSessionID)
	_ = fsutil.WriteJSONAtomic(path, store, 0o600)
}

func listClaudeAIMirrorPrefViewers(chatSessionID string) []string {
	chatSessionID = strings.TrimSpace(chatSessionID)
	if chatSessionID == "" {
		return nil
	}
	claudeAIMirrorPrefMu.Lock()
	defer claudeAIMirrorPrefMu.Unlock()
	store := readClaudeAIMirrorPrefsFrom(claudeAIMirrorPrefPath())
	var out []string
	for viewerID, entry := range store.Mirrors[chatSessionID] {
		if entry.Enabled {
			out = append(out, viewerID)
		}
	}
	return out
}

// claudeMirrorResolvedChat holds the resolved online paired chat context for a mirror viewer.
type claudeMirrorResolvedChat struct {
	Found     bool
	Paired    bool
	Access    string // "write" (Can type) or "read" (View only)
	Reason    string
	IsClaude  bool
	OwnerID   string
	OwnerName string
	ProjectID string
	Agent     crewTeamRegisteredAgent
	Record    ProductConversationRecord
	Identity  ProductAgentIdentity
	Title     string
}

// claudeMirrorAccessFromPairReason converts projectAgentTypeAccess's reason string into
// mirror pairing state ("write" / "read" / not paired). One rule shared with Pair chat.
func claudeMirrorAccessFromPairReason(canType bool, reason string) (paired bool, access string) {
	if canType || reason == "can_type" {
		return true, "write"
	}
	if reason == "view_only" {
		return true, "read"
	}
	return false, ""
}

// claudeMirrorChatIsClaude checks whether the owner's chat runs on Claude Code.
func (api *StreamingAPI) claudeMirrorChatIsClaude(ctx context.Context, ownerID string, record ProductConversationRecord, identity ProductAgentIdentity) bool {
	engine := strings.TrimSpace(identity.Engine)
	if engine == "" || api == nil || api.agentProfiles == nil {
		return true
	}
	profile, err := api.agentProfiles.Resolve(firstNonEmptyTrimmed(record.ProfileID, crewProfileID), 0, ownerID)
	if err != nil {
		return true
	}
	if option, found := findProviderOptionByID(profile.Runtime.ProviderOptions, engine); found {
		return strings.EqualFold(strings.TrimSpace(option.Provider), "claude-code")
	}
	return true
}

// resolveClaudeMirrorChat locates the online paired chat bound to sessionID and evaluates
// viewerID's live Pair access via projectAgentTypeAccess.
func (api *StreamingAPI) resolveClaudeMirrorChat(ctx context.Context, sessionID, viewerID, projectHint string) claudeMirrorResolvedChat {
	sessionID = strings.TrimSpace(sessionID)
	viewerID = strings.TrimSpace(viewerID)
	projectHint = strings.TrimSpace(projectHint)
	if sessionID == "" || viewerID == "" {
		return claudeMirrorResolvedChat{Reason: "missing_ids"}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// Fast path: check projectHint or a previously saved mirror pref's ProjectID first.
	candidateProjects := make([]string, 0, 2)
	if projectHint != "" {
		candidateProjects = append(candidateProjects, projectHint)
	}
	if pref, ok := getClaudeAIMirrorPref(sessionID, viewerID); ok && strings.TrimSpace(pref.ProjectID) != "" && pref.ProjectID != projectHint {
		candidateProjects = append(candidateProjects, strings.TrimSpace(pref.ProjectID))
	}

	inspectProject := func(projectID string) (claudeMirrorResolvedChat, bool) {
		if projectID == "" || !crewLivesOnServer(projectID) {
			return claudeMirrorResolvedChat{}, false
		}
		t, err := readCrewTeamReadOnly(projectID)
		if err != nil || t.ProjectID == "" {
			return claudeMirrorResolvedChat{}, false
		}
		store := defaultProductConversationRegistryStore()
		for _, a := range t.Agents {
			if a.ID == "" || a.Kind == "terminal" || strings.TrimSpace(a.ChatKey) == "" {
				continue
			}
			owner := strings.TrimSpace(a.OwnerID)
			if maker := crewTeamProjectMaker(owner); maker != "" {
				owner = maker
			}
			if owner == "" || owner == viewerID {
				continue
			}
			rec, identity, found, err := store.lookupEntryWithIdentity(ctx, owner, crewProfileID, a.ChatKey)
			if err != nil || !found || strings.TrimSpace(rec.SessionID) != sessionID {
				continue
			}
			canType, pairReason := projectAgentTypeAccess(t, projectID, a.ID, viewerID)
			paired, access := claudeMirrorAccessFromPairReason(canType, pairReason)
			isClaude := api.claudeMirrorChatIsClaude(ctx, owner, rec, identity)
			ownerName := crewPairResolvedOwnerLabel("", owner)
			title := firstNonEmptyTrimmed(identity.Name, a.Name, rec.Title, "Paired chat")
			if clean := strings.Join(strings.Fields(title), " "); clean != "" {
				if runes := []rune(clean); len(runes) > 80 {
					title = string(runes[:80])
				} else {
					title = clean
				}
			}
			return claudeMirrorResolvedChat{
				Found:     true,
				Paired:    paired,
				Access:    access,
				Reason:    pairReason,
				IsClaude:  isClaude,
				OwnerID:   owner,
				OwnerName: ownerName,
				ProjectID: projectID,
				Agent:     a,
				Record:    rec,
				Identity:  identity,
				Title:     title,
			}, true
		}
		return claudeMirrorResolvedChat{}, false
	}

	seen := map[string]bool{}
	for _, proj := range candidateProjects {
		if seen[proj] {
			continue
		}
		seen[proj] = true
		if res, ok := inspectProject(proj); ok {
			return res
		}
	}

	// Fallback: scan server team-folders to find the project hosting this sessionID.
	state, err := crewroot.StateRoot()
	if err != nil {
		return claudeMirrorResolvedChat{Reason: "chat_not_found"}
	}
	entries, err := os.ReadDir(filepath.Join(state, "team-folders"))
	if err != nil {
		return claudeMirrorResolvedChat{Reason: "chat_not_found"}
	}
	for _, entry := range entries {
		if !entry.IsDir() || seen[entry.Name()] {
			continue
		}
		seen[entry.Name()] = true
		if res, ok := inspectProject(entry.Name()); ok {
			return res
		}
	}
	return claudeMirrorResolvedChat{Reason: "chat_not_found"}
}

// findViewerPersonalClaudeAccount returns viewerID's own signed-in personal Claude subscription
// login on this server (cli_login, non-proxy, with a readable OAuth token).
func findViewerPersonalClaudeAccount(ctx context.Context, viewerID string) (accountID, configDir string, ok bool) {
	viewerID = strings.TrimSpace(viewerID)
	if viewerID == "" {
		return "", "", false
	}
	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	if err != nil {
		return "", "", false
	}
	for _, rec := range records {
		if rec.Provider != "claude-code" || rec.OwnerUserID != viewerID {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(rec.AuthMethod), "cli_login") || strings.TrimSpace(rec.ViaConnection) != "" {
			continue
		}
		dir, err := claudeAILinkConfigDir(rec)
		if err != nil || strings.TrimSpace(dir) == "" {
			continue
		}
		if _, err := readClaudeOAuthTokenFromFile(dir); err != nil {
			continue
		}
		return rec.ID, dir, true
	}
	return "", "", false
}

// claudeAIMirrorStatus computes the Mirror Bridge status view for a paired teammate on a server.
func (api *StreamingAPI) claudeAIMirrorStatus(ctx context.Context, viewerID, sessionID, projectHint string) claudeAILinkStatusView {
	host := currentClaudeAILinkHost()
	if !featureflags.On(claudeAILinkMirrorFlag) || !host.onServer() {
		return claudeAILinkStatusView{Visible: false, Reason: "not_chat_owner"}
	}
	resolved := api.resolveClaudeMirrorChat(ctx, sessionID, viewerID, projectHint)
	if !resolved.Found || !resolved.Paired {
		reason := resolved.Reason
		if reason == "" {
			reason = "not_paired"
		}
		logOnChange("claude_mirror_status|"+sessionID+"|"+viewerID, "[CLAUDE_MIRROR] event=status chat=%s viewer=%s visible=false reason=%s", sessionID, logUsernameForUserID(viewerID), reason)
		return claudeAILinkStatusView{Visible: false, Reason: reason}
	}
	if !resolved.IsClaude {
		logOnChange("claude_mirror_status|"+sessionID+"|"+viewerID, "[CLAUDE_MIRROR] event=status chat=%s viewer=%s visible=false reason=not_claude", sessionID, logUsernameForUserID(viewerID))
		return claudeAILinkStatusView{Visible: false, Reason: "not_claude"}
	}

	_, _, hasLogin := findViewerPersonalClaudeAccount(ctx, viewerID)
	_, optedIn := getClaudeAIMirrorPref(sessionID, viewerID)
	running, connected, liveSessionID := claudecode.ClaudeAIMirrorStatus(sessionID, viewerID)
	savedID := firstNonEmptyTrimmed(liveSessionID, claudeAIMirrorSavedSessionID(sessionID, viewerID))

	reason := ""
	if !hasLogin {
		reason = "needs_claude_login"
	} else if !optedIn {
		reason = "default_off"
	}
	return claudeAILinkStatusView{
		Visible:          true,
		Eligible:         hasLogin,
		Enabled:          optedIn && hasLogin && (running || savedID != ""),
		Connected:        optedIn && hasLogin && connected,
		Reason:           reason,
		ClaudeSessionID:  savedID,
		URL:              claudeCodeWebURL(savedID),
		Role:             "mirror",
		Access:           resolved.Access,
		OwnerName:        resolved.OwnerName,
		NeedsClaudeLogin: !hasLogin,
	}
}

// handleClaudeAIMirrorToggle handles POST /api/chat/claude-ai-link when called by a paired teammate.
func (api *StreamingAPI) handleClaudeAIMirrorToggle(w http.ResponseWriter, r *http.Request, viewerID, sessionID, projectHint string, enabled bool) {
	host := currentClaudeAILinkHost()
	if !featureflags.On(claudeAILinkMirrorFlag) || !host.onServer() {
		log.Printf("[CLAUDE_MIRROR] event=toggle_refused chat=%s viewer=%s enabled=%t reason=flag_off", sessionID, logUsernameForUserID(viewerID), enabled)
		externalError(w, http.StatusForbidden, "not_chat_owner", "Only the person whose chat this is can show it on claude.ai.")
		return
	}

	if !enabled {
		_ = setClaudeAIMirrorPref(sessionID, viewerID, claudeAIMirrorPrefEntry{}, false)
		claudecode.StopClaudeAIMirror(sessionID, viewerID, "toggle_off")
		log.Printf("[CLAUDE_MIRROR] event=toggle chat=%s viewer=%s enabled=false result=stopped", sessionID, logUsernameForUserID(viewerID))
		writeAgentProfileJSON(w, http.StatusOK, api.claudeAIMirrorStatus(r.Context(), viewerID, sessionID, projectHint))
		return
	}

	resolved := api.resolveClaudeMirrorChat(r.Context(), sessionID, viewerID, projectHint)
	if !resolved.Found || !resolved.Paired {
		reason := firstNonEmptyTrimmed(resolved.Reason, "not_paired")
		log.Printf("[CLAUDE_MIRROR] event=toggle_refused chat=%s viewer=%s enabled=true reason=%s", sessionID, logUsernameForUserID(viewerID), reason)
		externalError(w, http.StatusForbidden, "not_paired", "You need Pair access to this chat to show it on your claude.ai.")
		return
	}
	if !resolved.IsClaude {
		log.Printf("[CLAUDE_MIRROR] event=toggle_refused chat=%s viewer=%s enabled=true reason=not_claude", sessionID, logUsernameForUserID(viewerID))
		externalError(w, http.StatusForbidden, "not_claude", "Only Claude chats can be shown on claude.ai.")
		return
	}

	activeViewers := claudecode.ActiveClaudeAIMirrorViewers(sessionID)
	alreadyActive := false
	for _, v := range activeViewers {
		if v == viewerID {
			alreadyActive = true
			break
		}
	}
	if !alreadyActive && len(activeViewers) >= claudeAIMirrorMaxPerChat {
		log.Printf("[CLAUDE_MIRROR] event=toggle_refused chat=%s viewer=%s enabled=true reason=mirror_cap active=%d", sessionID, logUsernameForUserID(viewerID), len(activeViewers))
		externalError(w, http.StatusTooManyRequests, "mirror_cap", "Up to 5 teammates can show this chat on claude.ai at the same time.")
		return
	}

	accountID, configDir, hasLogin := findViewerPersonalClaudeAccount(r.Context(), viewerID)
	if !hasLogin {
		log.Printf("[CLAUDE_MIRROR] event=toggle_refused chat=%s viewer=%s enabled=true reason=needs_claude_login", sessionID, logUsernameForUserID(viewerID))
		externalError(w, http.StatusConflict, "needs_claude_login", "Connect your personal Claude login first to show this chat on your claude.ai.")
		return
	}

	statePath := claudeAIMirrorStatePath(sessionID, viewerID)
	if strings.TrimSpace(statePath) == "" {
		log.Printf("[CLAUDE_MIRROR] event=toggle_refused chat=%s viewer=%s enabled=true reason=no_state_dir", sessionID, logUsernameForUserID(viewerID))
		externalError(w, http.StatusInternalServerError, "no_state_dir", "Could not prepare claude.ai mirror state folder.")
		return
	}

	hadSavedSession := claudeAIMirrorSavedSessionID(sessionID, viewerID) != ""
	prefEntry := claudeAIMirrorPrefEntry{
		AccountID:       accountID,
		OwnerID:         resolved.OwnerID,
		ProjectID:       resolved.ProjectID,
		AgentID:         resolved.Agent.ID,
		ConversationKey: resolved.Agent.ChatKey,
		Enabled:         true,
	}
	if err := setClaudeAIMirrorPref(sessionID, viewerID, prefEntry, true); err != nil {
		log.Printf("[CLAUDE_MIRROR] event=toggle_refused chat=%s viewer=%s enabled=true reason=save_failed", sessionID, logUsernameForUserID(viewerID))
		externalError(w, http.StatusInternalServerError, "save_failed", "Could not save claude.ai mirror preference.")
		return
	}

	title := resolved.Title
	if resolved.OwnerName != "" {
		title = resolved.Title + " (" + resolved.OwnerName + "'s chat)"
	}
	if err := claudecode.StartClaudeAIMirror(sessionID, viewerID, statePath, resolved.Record.WorkspacePath, title, configDir); err != nil {
		log.Printf("[CLAUDE_MIRROR] event=toggle_refused chat=%s viewer=%s enabled=true reason=start_failed err=%q", sessionID, logUsernameForUserID(viewerID), oneLine(err.Error(), 160))
		externalError(w, http.StatusInternalServerError, "start_failed", "Could not start claude.ai mirror.")
		return
	}

	if !hadSavedSession {
		api.seedClaudeAIMirrorBacklog(sessionID, viewerID, resolved.OwnerName)
	}
	api.ensureClaudeMirrorFanout(sessionID, resolved.OwnerName)

	log.Printf("[CLAUDE_MIRROR] event=toggle chat=%s viewer=%s owner=%s access=%s enabled=true result=started", sessionID, logUsernameForUserID(viewerID), logUsernameForUserID(resolved.OwnerID), resolved.Access)
	writeAgentProfileJSON(w, http.StatusOK, api.claudeAIMirrorStatus(r.Context(), viewerID, sessionID, projectHint))
}

// seedClaudeAIMirrorBacklog writes up to the last 20 user/assistant messages into a newly started
// mirror so the teammate has immediate context on claude.ai and their phone.
func (api *StreamingAPI) seedClaudeAIMirrorBacklog(chatSessionID, viewerID, ownerName string) {
	if api == nil || api.eventStore == nil {
		return
	}
	res := api.eventStore.GetEvents(chatSessionID, storeevents.GetEventsOptions{Limit: 120})
	if len(res.Events) == 0 {
		return
	}
	type msg struct {
		role string
		text string
	}
	var history []msg
	for _, ev := range res.Events {
		switch ev.Type {
		case "user_message":
			if isNonPersonUserMessageEvent(ev) {
				continue
			}
			text, senderLabel := extractClaudeMirrorUserMessage(ev, ownerName)
			if text == "" {
				continue
			}
			history = append(history, msg{role: "user", text: formatClaudeMirrorAttributedUser(senderLabel, text)})
		case "unified_completion", "agent_end":
			text := extractClaudeMirrorAssistantMessage(ev)
			if text == "" {
				continue
			}
			if len(history) > 0 && history[len(history)-1].role == "assistant" && history[len(history)-1].text == text {
				continue
			}
			history = append(history, msg{role: "assistant", text: text})
		}
	}
	if len(history) > claudeAIMirrorBacklogMax {
		history = history[len(history)-claudeAIMirrorBacklogMax:]
	}
	for _, item := range history {
		claudecode.WriteClaudeAIMirrorMessage(chatSessionID, viewerID, item.role, item.text)
	}
}

func formatClaudeMirrorAttributedUser(senderLabel, text string) string {
	text = strings.TrimSpace(text)
	senderLabel = strings.TrimSpace(senderLabel)
	if text == "" {
		return ""
	}
	if senderLabel == "" {
		return text
	}
	return senderLabel + ": " + text
}

func extractClaudeMirrorUserMessage(ev storeevents.Event, ownerName string) (text, senderLabel string) {
	meta := userMessageEventMetadata(ev)
	if dc, _ := meta["display_content"].(string); strings.TrimSpace(dc) != "" {
		text = strings.TrimSpace(dc)
	}
	if sl, _ := meta["sender_label"].(string); strings.TrimSpace(sl) != "" {
		senderLabel = strings.TrimSpace(sl)
	} else if ownerName != "" {
		senderLabel = ownerName
	}
	if text == "" && ev.Data != nil && ev.Data.Data != nil {
		if raw, err := json.Marshal(ev.Data.Data); err == nil {
			var decoded any
			if json.Unmarshal(raw, &decoded) == nil {
				text = strings.TrimSpace(crewEventText(decoded, 0))
			}
		}
	}
	return text, senderLabel
}

func extractClaudeMirrorAssistantMessage(ev storeevents.Event) string {
	if text := strings.TrimSpace(completionEventText(ev)); text != "" {
		return text
	}
	if ev.Data == nil || ev.Data.Data == nil {
		return ""
	}
	raw, err := json.Marshal(ev.Data.Data)
	if err != nil {
		return ""
	}
	var decoded any
	if json.Unmarshal(raw, &decoded) != nil {
		return ""
	}
	return strings.TrimSpace(crewEventText(decoded, 0))
}

func recordClaudeMirrorOrigin(chatSessionID, submissionID, viewerID string) {
	if chatSessionID == "" || submissionID == "" || viewerID == "" {
		return
	}
	key := chatSessionID + "\x00" + submissionID
	claudeAIMirrorOrigins.Store(key, claudeAIMirrorOriginEntry{viewerID: viewerID, at: time.Now()})
	// Prune stale entries opportunistically.
	cutoff := time.Now().Add(-claudeAIMirrorOriginTTL)
	claudeAIMirrorOrigins.Range(func(k, v any) bool {
		if entry, ok := v.(claudeAIMirrorOriginEntry); ok && entry.at.Before(cutoff) {
			claudeAIMirrorOrigins.Delete(k)
		}
		return true
	})
}

func consumeClaudeMirrorOrigin(chatSessionID, submissionID string) string {
	if chatSessionID == "" || submissionID == "" {
		return ""
	}
	key := chatSessionID + "\x00" + submissionID
	if v, ok := claudeAIMirrorOrigins.LoadAndDelete(key); ok {
		if entry, ok := v.(claudeAIMirrorOriginEntry); ok {
			return entry.viewerID
		}
	}
	return ""
}

// pruneRevokedClaudeMirrors re-evaluates live Pair access (including pair_expires_at) for
// every active mirror viewer of chatSessionID and disconnects expired/revoked viewers before
// broadcasting any new chat events.
func (api *StreamingAPI) pruneRevokedClaudeMirrors(chatSessionID string) bool {
	viewers := claudecode.ActiveClaudeAIMirrorViewers(chatSessionID)
	if len(viewers) == 0 {
		return false
	}
	ctx := context.Background()
	remaining := 0
	for _, viewerID := range viewers {
		resolved := api.resolveClaudeMirrorChat(ctx, chatSessionID, viewerID, "")
		if !resolved.Found || !resolved.Paired {
			trigger := "pair_revoked"
			if resolved.Reason == "pair_expired" {
				trigger = "pair_expired"
			}
			_ = setClaudeAIMirrorPref(chatSessionID, viewerID, claudeAIMirrorPrefEntry{}, false)
			claudecode.StopClaudeAIMirror(chatSessionID, viewerID, trigger)
			log.Printf("[CLAUDE_MIRROR] event=revoked chat=%s viewer=%s project=%s agent=%s trigger=%s", chatSessionID, teamLogID(viewerID), resolved.ProjectID, resolved.Agent.ID, trigger)
			continue
		}
		remaining++
	}
	return remaining > 0
}

// ensureClaudeMirrorFanout attaches a single EventStore subscriber to chatSessionID while one or
// more teammate mirrors are active, streaming attributed user messages, assistant replies, turn
// state, and quiet approval-waiting notices without touching event_store.go.
func (api *StreamingAPI) ensureClaudeMirrorFanout(chatSessionID, ownerName string) {
	chatSessionID = strings.TrimSpace(chatSessionID)
	if api == nil || api.eventStore == nil || chatSessionID == "" {
		return
	}
	if _, loaded := claudeAIMirrorFanouts.LoadOrStore(chatSessionID, struct{}{}); loaded {
		return
	}
	sub := api.eventStore.Subscribe(chatSessionID)
	go func() {
		defer func() {
			api.eventStore.Unsubscribe(chatSessionID, sub)
			claudeAIMirrorFanouts.Delete(chatSessionID)
		}()
		ticker := time.NewTicker(claudeAIMirrorFanoutCheck)
		defer ticker.Stop()
		lastAssistantText := ""
		for {
			select {
			case ev, ok := <-sub.Ch:
				if !ok {
					return
				}
				if !claudecode.HasActiveClaudeAIMirrors(chatSessionID) {
					return
				}
				switch ev.Type {
				case "user_message":
					if isNonPersonUserMessageEvent(ev) {
						continue
					}
					if !api.pruneRevokedClaudeMirrors(chatSessionID) {
						return
					}
					lastAssistantText = ""
					meta := userMessageEventMetadata(ev)
					clientMsgID, _ := meta["client_message_id"].(string)
					excludeViewer := consumeClaudeMirrorOrigin(chatSessionID, strings.TrimSpace(clientMsgID))
					text, senderLabel := extractClaudeMirrorUserMessage(ev, ownerName)
					if text != "" {
						claudecode.BroadcastClaudeAIMirrorMessage(chatSessionID, excludeViewer, "user", formatClaudeMirrorAttributedUser(senderLabel, text))
						claudecode.BroadcastClaudeAIMirrorState(chatSessionID, "running")
					}
				case "unified_completion", "agent_end":
					if !api.pruneRevokedClaudeMirrors(chatSessionID) {
						return
					}
					text := extractClaudeMirrorAssistantMessage(ev)
					if text != "" && text != lastAssistantText {
						lastAssistantText = text
						claudecode.BroadcastClaudeAIMirrorMessage(chatSessionID, "", "assistant", text)
					}
					claudecode.BroadcastClaudeAIMirrorResult(chatSessionID)
					claudecode.BroadcastClaudeAIMirrorState(chatSessionID, "idle")
				case "agent_error", "batch_execution_canceled":
					claudecode.BroadcastClaudeAIMirrorState(chatSessionID, "idle")
				case "blocking_human_feedback", "request_human_feedback", "coding_agent_question":
					if !api.pruneRevokedClaudeMirrors(chatSessionID) {
						return
					}
					// Owner-only tool approvals (#8814 D4): mirrors never receive can_use_tool
					// prompts; they see a quiet read-only status line instead.
					label := firstNonEmptyTrimmed(ownerName, "the chat owner")
					claudecode.BroadcastClaudeAIMirrorMessage(chatSessionID, "", "assistant", "Waiting for "+label+"'s approval…")
				}
			case <-ticker.C:
				if !api.pruneRevokedClaudeMirrors(chatSessionID) {
					return
				}
			}
		}
	}()
}

// handleClaudeAIMirrorInbound handles messages typed by a paired teammate in their own claude.ai
// or Claude phone app. Re-checks live Pair access on every message; View-only viewers get a quiet
// notice, revoked viewers disconnect immediately, and Can-type messages relay into the owner's
// single running Claude agent through dispatchSharedChat.
func (api *StreamingAPI) handleClaudeAIMirrorInbound(in claudecode.ClaudeAIMirrorInbound) {
	chatSessionID := strings.TrimSpace(in.ChatSessionID)
	viewerID := strings.TrimSpace(in.ViewerID)
	text := strings.TrimSpace(in.Text)
	if chatSessionID == "" || viewerID == "" || text == "" {
		return
	}

	ctx := context.Background()
	resolved := api.resolveClaudeMirrorChat(ctx, chatSessionID, viewerID, "")
	if !resolved.Found || !resolved.Paired {
		trigger := "pair_revoked"
		if resolved.Reason == "pair_expired" {
			trigger = "pair_expired"
		}
		log.Printf("[CLAUDE_MIRROR] event=inbound chat=%s viewer=%s action=refused reason=%s", chatSessionID, teamLogID(viewerID), trigger)
		_ = setClaudeAIMirrorPref(chatSessionID, viewerID, claudeAIMirrorPrefEntry{}, false)
		claudecode.StopClaudeAIMirror(chatSessionID, viewerID, trigger)
		return
	}
	if resolved.Access != "write" {
		log.Printf("[CLAUDE_MIRROR] event=inbound chat=%s viewer=%s owner=%s action=refused reason=view_only", chatSessionID, logUsernameForUserID(viewerID), logUsernameForUserID(resolved.OwnerID))
		ownerLabel := firstNonEmptyTrimmed(resolved.OwnerName, "the chat owner")
		claudecode.WriteClaudeAIMirrorMessage(chatSessionID, viewerID, "assistant", "You have View only access to this chat — ask "+ownerLabel+" for Can type.")
		claudecode.FinishClaudeAIMirrorTurn(chatSessionID, viewerID)
		return
	}
	if crewPairChatOwnerOnlySlash(text) {
		log.Printf("[CLAUDE_MIRROR] event=inbound chat=%s viewer=%s owner=%s action=refused reason=owner_only_command", chatSessionID, logUsernameForUserID(viewerID), logUsernameForUserID(resolved.OwnerID))
		ownerLabel := firstNonEmptyTrimmed(resolved.OwnerName, "the chat owner")
		claudecode.WriteClaudeAIMirrorMessage(chatSessionID, viewerID, "assistant", "Only "+ownerLabel+" can run that command in this chat.")
		claudecode.FinishClaudeAIMirrorTurn(chatSessionID, viewerID)
		return
	}

	submissionID := "claude-mirror:" + chatSessionID + ":" + uuid.NewString()
	recordClaudeMirrorOrigin(chatSessionID, submissionID, viewerID)
	api.ensureClaudeMirrorFanout(chatSessionID, resolved.OwnerName)

	ownerClaims := &UserClaims{UserID: resolved.OwnerID, Username: resolved.OwnerID}
	senderName := firstNonEmptyTrimmed(crewPersonShortName(viewerID), viewerID)
	dispatchCtx := context.WithValue(ctx, UserContextKey, ownerClaims)
	capture := &internalResponseCapture{}
	api.dispatchSharedChat(capture, dispatchCtx, resolved.Record.SessionID, viewerID, senderName, text, "", submissionID, nil, AgentProfileChatRequest{
		ConversationKey: resolved.Agent.ChatKey,
	})
	if capture.status >= 300 {
		reason := capture.Header().Get("X-Query-Refusal-Reason")
		if reason == "" {
			reason = "dispatch_failed"
		}
		log.Printf("[CLAUDE_MIRROR] event=inbound chat=%s viewer=%s owner=%s action=refused reason=%s status=%d", chatSessionID, logUsernameForUserID(viewerID), logUsernameForUserID(resolved.OwnerID), reason, capture.status)
		claudecode.WriteClaudeAIMirrorMessage(chatSessionID, viewerID, "assistant", "Could not send that message right now. Open AgentWorks to check the chat.")
		claudecode.FinishClaudeAIMirrorTurn(chatSessionID, viewerID)
		return
	}
	log.Printf("[CLAUDE_MIRROR] event=inbound chat=%s viewer=%s owner=%s action=relayed chars=%d", chatSessionID, logUsernameForUserID(viewerID), logUsernameForUserID(resolved.OwnerID), len([]rune(text)))
}

// reconcileClaudeMirrorsForTeamAgent immediately tears down any active mirror whose viewer lost
// Pair access when the owner updates Pair settings, and logs downgrades to View only.
func reconcileClaudeMirrorsForTeamAgent(ctx context.Context, projectID, ownerID, storedAgentKey string) {
	if IsLocalMode() || strings.TrimSpace(projectID) == "" || strings.TrimSpace(storedAgentKey) == "" {
		return
	}
	t, err := readCrewTeamReadOnly(projectID)
	if err != nil {
		return
	}
	reg, ok := t.Agents[storedAgentKey]
	if !ok || strings.TrimSpace(reg.ChatKey) == "" {
		return
	}
	owner := strings.TrimSpace(firstNonEmptyTrimmed(ownerID, reg.OwnerID))
	if maker := crewTeamProjectMaker(owner); maker != "" {
		owner = maker
	}
	rec, _, found, err := defaultProductConversationRegistryStore().lookupEntryWithIdentity(ctx, owner, crewProfileID, reg.ChatKey)
	if err != nil || !found || strings.TrimSpace(rec.SessionID) == "" {
		return
	}
	chatSessionID := strings.TrimSpace(rec.SessionID)
	viewers := map[string]bool{}
	for _, v := range claudecode.ActiveClaudeAIMirrorViewers(chatSessionID) {
		viewers[v] = true
	}
	for _, v := range listClaudeAIMirrorPrefViewers(chatSessionID) {
		viewers[v] = true
	}
	for viewerID := range viewers {
		canType, reason := projectAgentTypeAccess(t, projectID, reg.ID, viewerID)
		paired, access := claudeMirrorAccessFromPairReason(canType, reason)
		if !paired {
			trigger := "pair_removed"
			if reason == "pair_expired" {
				trigger = "pair_expired"
			}
			_ = setClaudeAIMirrorPref(chatSessionID, viewerID, claudeAIMirrorPrefEntry{}, false)
			claudecode.StopClaudeAIMirror(chatSessionID, viewerID, trigger)
			log.Printf("[CLAUDE_MIRROR] event=revoked chat=%s viewer=%s project=%s agent=%s trigger=%s", chatSessionID, teamLogID(viewerID), projectID, reg.ID, trigger)
			continue
		}
		if access == "read" {
			log.Printf("[CLAUDE_MIRROR] event=access_changed chat=%s viewer=%s project=%s agent=%s access=read trigger=pair_updated", chatSessionID, logUsernameForUserID(viewerID), projectID, reg.ID)
		}
	}
}

// stopClaudeMirrorsForChat tears down all active mirrors and saved preferences for a chat
// (called when a chat is deleted or archived).
func stopClaudeMirrorsForChat(chatSessionID, trigger string) {
	chatSessionID = strings.TrimSpace(chatSessionID)
	if chatSessionID == "" {
		return
	}
	if claudecode.HasActiveClaudeAIMirrors(chatSessionID) {
		claudecode.StopAllClaudeAIMirrors(chatSessionID, trigger)
		log.Printf("[CLAUDE_MIRROR] event=stopped_all chat=%s trigger=%s", chatSessionID, trigger)
	}
	clearClaudeAIMirrorPrefsForChat(chatSessionID)
}

// claudeAIMirrorNamesForOwner returns short display names of teammates currently mirroring
// chatSessionID, for the subtle "On claude.ai" badge in the owner's Pair list.
func claudeAIMirrorViewerIDsForOwner(chatSessionID string) []string {
	if !featureflags.On(claudeAILinkMirrorFlag) || IsLocalMode() {
		return nil
	}
	return claudecode.ActiveClaudeAIMirrorViewers(chatSessionID)
}
