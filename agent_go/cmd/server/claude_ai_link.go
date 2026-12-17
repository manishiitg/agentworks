package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	agent "github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentwrapper"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	unifiedevents "github.com/manishiitg/mcpagent/events"
	llmproviders "github.com/manishiitg/multi-llm-provider-go"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/claudecode"
)

// claudeAILinkEnv carries the per-chat link state file to the Claude SDK bridge (#8241). Set only when the person
// explicitly turned on "Show on claude.ai" for this chat: the bridge starts the link helper when it sees it, and
// refuses at run time when the chat runs on an API key or a proxy instead of the person's claude.ai login.
const claudeAILinkEnv = "AGENTWORKS_CLAUDE_AI_LINK"
const claudeAILinkTitleEnv = "AGENTWORKS_CLAUDE_AI_LINK_TITLE"

const claudeAILinkFlag = "claude_ai_link"

// claudeAILinkServerFlag lets the link run on an online server too (owner, 16 Dec 2026): a person's own Claude login
// on the server, or the server's company Claude login.
const claudeAILinkServerFlag = "claude_ai_link_server"

var claudeAILinkUnsafeName = regexp.MustCompile(`[^A-Za-z0-9_-]`)

type claudeAILinkPrefStore struct {
	Chats map[string]bool `json:"chats,omitempty"`
	// Owners: who turned the link on for each chat, so a message typed on claude.ai (and the standby) acts as the
	// chat's own person on a server several people use.
	Owners map[string]string `json:"owners,omitempty"`
}

var claudeAILinkPrefMu sync.Mutex

func claudeAILinkPrefPath() string {
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return ""
	}
	return filepath.Join(base, "agentworks", "claude-ai-link-prefs.json")
}

func readClaudeAILinkPrefsFrom(path string) claudeAILinkPrefStore {
	out := claudeAILinkPrefStore{Chats: map[string]bool{}, Owners: map[string]string{}}
	if strings.TrimSpace(path) == "" {
		return out
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var loaded claudeAILinkPrefStore
	if json.Unmarshal(raw, &loaded) == nil {
		if loaded.Chats != nil {
			out.Chats = loaded.Chats
		}
		if loaded.Owners != nil {
			out.Owners = loaded.Owners
		}
	}
	return out
}

func claudeAILinkOptedInAt(path, sessionID string) bool {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || strings.TrimSpace(path) == "" {
		return false
	}
	claudeAILinkPrefMu.Lock()
	defer claudeAILinkPrefMu.Unlock()
	return readClaudeAILinkPrefsFrom(path).Chats[sessionID]
}

func claudeAILinkOptedIn(sessionID string) bool {
	return claudeAILinkOptedInAt(claudeAILinkPrefPath(), sessionID)
}

func claudeAILinkHasAnyOptIn() bool {
	path := claudeAILinkPrefPath()
	if strings.TrimSpace(path) == "" {
		return false
	}
	claudeAILinkPrefMu.Lock()
	defer claudeAILinkPrefMu.Unlock()
	for _, on := range readClaudeAILinkPrefsFrom(path).Chats {
		if on {
			return true
		}
	}
	return false
}

func setClaudeAILinkOptInAt(path, sessionID, owner string, enabled bool) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || strings.TrimSpace(path) == "" {
		return os.ErrInvalid
	}
	claudeAILinkPrefMu.Lock()
	defer claudeAILinkPrefMu.Unlock()
	store := readClaudeAILinkPrefsFrom(path)
	if enabled {
		store.Chats[sessionID] = true
		if owner = strings.TrimSpace(owner); owner != "" {
			store.Owners[sessionID] = owner
		}
	} else {
		delete(store.Chats, sessionID)
		delete(store.Owners, sessionID)
	}
	return fsutil.WriteJSONAtomic(path, store, 0o600)
}

func setClaudeAILinkOptIn(sessionID, owner string, enabled bool) error {
	return setClaudeAILinkOptInAt(claudeAILinkPrefPath(), sessionID, owner, enabled)
}

// claudeAILinkOwnerAt is the person who turned the link on for a chat; on a Mac, the Mac's own person.
func claudeAILinkOwnerAt(path, sessionID string) string {
	claudeAILinkPrefMu.Lock()
	owner := strings.TrimSpace(readClaudeAILinkPrefsFrom(path).Owners[strings.TrimSpace(sessionID)])
	claudeAILinkPrefMu.Unlock()
	if owner == "" {
		owner = GetDefaultUserID()
	}
	return owner
}

func claudeAILinkOwner(sessionID string) string {
	return claudeAILinkOwnerAt(claudeAILinkPrefPath(), sessionID)
}

func claudeAILinkSavedSessionID(sessionID string) string {
	path := claudeAILinkStatePath(sessionID)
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

// claudeCodeWebURL converts an API session ID (cse_...) into the claude.ai/code browser URL.
func claudeCodeWebURL(claudeSessionID string) string {
	id := strings.TrimSpace(claudeSessionID)
	if id == "" {
		return ""
	}
	if strings.HasPrefix(id, "cse_") {
		id = "session_" + strings.TrimPrefix(id, "cse_")
	}
	return "https://claude.ai/code/" + id
}

// claudeAILinkChatTitle returns the AgentWorks chat's display name (e.g. "Team Module Manager")
// so newly linked claude.ai/code sessions show up under the same name people know them by (#8241).
func claudeAILinkChatTitle(ctx context.Context, userID, sessionID string) string {
	userID = strings.TrimSpace(userID)
	sessionID = strings.TrimSpace(sessionID)
	if userID == "" || sessionID == "" {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	doc, err := defaultProductConversationRegistryStore().directoryReadDocument(ctx, productConversationRegistryPath(userID))
	if err != nil {
		return ""
	}
	for entryKey, record := range doc.Entries {
		if strings.TrimSpace(record.SessionID) != sessionID {
			continue
		}
		name := firstNonEmptyTrimmed(doc.Agents[entryKey].Name, record.Title)
		if name == "" {
			return ""
		}
		clean := strings.Join(strings.Fields(name), " ")
		if runes := []rune(clean); len(runes) > 80 {
			return string(runes[:80])
		}
		return clean
	}
	return ""
}

// applyClaudeAILink turns on the claude.ai link for a Claude chat on a claude.ai login (the person's own on their Mac;
// on an online server also the server's company login, owner 16 Dec) when they have opted this chat in ("Show on claude.ai"; owner decision 2026-12-15 12:37 IST, #8241). Off by default.
func applyClaudeAILink(cfg *agent.LLMAgentConfig, sessionID, personUser string, account *storedProviderConnection) {
	if cfg == nil || !strings.EqualFold(strings.TrimSpace(string(cfg.Provider)), "claude-code") || strings.TrimSpace(sessionID) == "" {
		return
	}
	path := claudeAILinkStatePath(sessionID)
	flagOn := featureflags.On(claudeAILinkFlag)
	var stored *StoredProviderKeys
	if flagOn && account == nil {
		stored, _ = LoadProviderKeys(context.Background())
	}
	enabled, reason := claudeAILinkDecision(flagOn, claudeAILinkAccountView(personUser, account, stored), currentClaudeAILinkHost(), claudeAILinkOptedIn(sessionID), path != "")
	event := "disabled"
	if enabled {
		event = "enabled"
	}
	// One line per chat when the decision changes, not one per turn.
	logOnChange("claude_ai_link|"+sessionID, "[CLAUDE_AI_LINK] event=%s chat=%s person=%s reason=%s", event, sessionID, personUser, reason)
	if !enabled {
		return
	}
	if cfg.CodingAgentSecretEnvironment == nil {
		cfg.CodingAgentSecretEnvironment = map[string]string{}
	}
	cfg.CodingAgentSecretEnvironment[claudeAILinkEnv] = path
	if title := claudeAILinkChatTitle(context.Background(), personUser, sessionID); title != "" {
		cfg.CodingAgentSecretEnvironment[claudeAILinkTitleEnv] = title
	}
}

// claudeAILinkDecision is the one rule for whether a chat links to claude.ai (#8241): the account rule the chip and
// the account views use (claudeAILinkEligibility), then the chat's own opt-in ("Show on claude.ai", off by default;
// owner decision 2026-12-15 12:37 IST) and a folder to save its link state.
func claudeAILinkDecision(flagOn bool, account providerAccountView, host claudeAILinkHost, optedIn, stateDir bool) (bool, string) {
	if !flagOn {
		return false, "flag_off"
	}
	if ok, why := claudeAILinkEligibility(account, host); !ok {
		return false, why
	}
	if !optedIn {
		return false, "default_off"
	}
	if !stateDir {
		return false, "no_state_dir"
	}
	return true, "opt_in"
}

// claudeAILinkAccountView is the account a chat runs on, as the eligibility rule reads it: a saved account, or the
// Mac's own Claude login when there is none (stored tells whether that login is a saved key).
func claudeAILinkAccountView(personUser string, account *storedProviderConnection, stored *StoredProviderKeys) providerAccountView {
	if account == nil {
		kind, _ := serverAccountSource("claude-code", stored)
		return providerAccountView{
			ProviderConnection: ProviderConnection{ID: "global:claude-code", Provider: "claude-code", Scope: "global", AuthMethod: "server"},
			Kind:               kind,
			Relation:           "server",
		}
	}
	relation := "shared_with_you"
	if account.OwnerUserID != "" && account.OwnerUserID == personUser {
		relation = "own"
	}
	return providerAccountView{ProviderConnection: account.ProviderConnection, Kind: "user", Relation: relation}
}

type claudeAILinkStatusView struct {
	Visible         bool   `json:"visible"`
	Eligible        bool   `json:"eligible"`
	Enabled         bool   `json:"enabled"`
	Connected       bool   `json:"connected"`
	Reason          string `json:"reason,omitempty"`
	ClaudeSessionID string `json:"claude_session_id,omitempty"`
	URL             string `json:"url,omitempty"`
	// Native: the chat is itself a claude.ai session (a Claude chat moved in from the Claude menu), so it is always
	// on claude.ai and there is nothing to turn on or off.
	Native bool `json:"native,omitempty"`
	// Mirror Bridge fields (#8814): present when a paired teammate views/controls their own mirror of an owner's
	// chat, or (MirroredViewers) when the owner sees which paired teammates are actively mirroring this chat.
	Role             string   `json:"role,omitempty"`               // "owner" or "mirror"
	Access           string   `json:"access,omitempty"`             // "write" (Can type) or "read" (View only)
	OwnerName        string   `json:"owner_name,omitempty"`         // chat owner's short name, for mirror hints
	NeedsClaudeLogin bool     `json:"needs_claude_login,omitempty"` // teammate lacks a personal Claude login on this server
	MirroredViewers  []string `json:"mirrored_viewers,omitempty"`   // viewer user IDs actively mirroring (owner view only)
}

// claudeAILinkNativeStatus reports a chat that is itself a claude.ai Remote Control session (#8241).
func (api *StreamingAPI) claudeAILinkNativeStatus(sessionID string) (claudeAILinkStatusView, bool) {
	if api == nil || api.rcManager == nil {
		return claudeAILinkStatusView{}, false
	}
	e, ok := api.rcManager.lookupByAWSession(sessionID)
	if !ok || !e.isExternal || e.claudeSessionID == "" {
		return claudeAILinkStatusView{}, false
	}
	return claudeAILinkStatusView{Visible: true, Eligible: true, Enabled: true, Connected: true, Native: true, Reason: "claude_session",
		ClaudeSessionID: e.claudeSessionID, URL: claudeCodeWebURL(e.claudeSessionID)}, true
}

func (api *StreamingAPI) claudeAILinkAccountEligibility(ctx context.Context, userID, accountID string) (bool, string) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" || accountID == "global:claude-code" {
		stored, _ := LoadProviderKeys(ctx)
		return claudeAILinkEligibility(claudeAILinkAccountView(userID, nil, stored), currentClaudeAILinkHost())
	}
	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	if err != nil {
		return false, "load_failed"
	}
	for i := range records {
		if records[i].ID == accountID {
			return claudeAILinkEligibility(claudeAILinkAccountView(userID, &records[i], nil), currentClaudeAILinkHost())
		}
	}
	return false, "account_not_found"
}

func (api *StreamingAPI) claudeAILinkStatus(ctx context.Context, userID, sessionID, accountID string) claudeAILinkStatusView {
	return api.claudeAILinkStatusWithProject(ctx, userID, sessionID, accountID, "")
}

func (api *StreamingAPI) claudeAILinkStatusWithProject(ctx context.Context, userID, sessionID, accountID, projectHint string) claudeAILinkStatusView {
	host := currentClaudeAILinkHost()
	if !featureflags.On(claudeAILinkFlag) || !host.allowed() {
		return claudeAILinkStatusView{Visible: false}
	}
	if native, ok := api.claudeAILinkNativeStatus(sessionID); ok {
		return native
	}
	// On a server, a paired teammate gets their own Mirror Bridge status when claude_ai_link_mirror is on (#8814);
	// otherwise only the chat's own person turns it on or off.
	if host.onServer() && !claudeAILinkChatOwnedBy(ctx, userID, sessionID) {
		if featureflags.On(claudeAILinkMirrorFlag) {
			return api.claudeAIMirrorStatus(ctx, userID, sessionID, projectHint)
		}
		logOnChange("claude_ai_link_status|"+sessionID+"|"+userID, "[CLAUDE_AI_LINK] event=status chat=%s person=%s visible=false reason=not_chat_owner", sessionID, userID)
		return claudeAILinkStatusView{Visible: false, Reason: "not_chat_owner"}
	}
	eligible, reason := api.claudeAILinkAccountEligibility(ctx, userID, accountID)
	enabled := claudeAILinkOptedIn(sessionID)
	savedID := claudeAILinkSavedSessionID(sessionID)
	return claudeAILinkStatusView{
		Visible:         true,
		Eligible:        eligible,
		Enabled:         enabled && eligible,
		Connected:       enabled && eligible && claudecode.IsClaudeAILinkConnected(sessionID),
		Reason:          reason,
		ClaudeSessionID: savedID,
		URL:             claudeCodeWebURL(savedID),
		Role:            "owner",
		MirroredViewers: claudeAIMirrorViewerIDsForOwner(sessionID),
	}
}

func (api *StreamingAPI) handleClaudeAILink(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" || claims.AccessToken != nil || claims.Scope != "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in to manage claude.ai link.")
		return
	}
	host := currentClaudeAILinkHost()
	if !featureflags.On(claudeAILinkFlag) || !host.allowed() {
		writeAgentProfileJSON(w, http.StatusOK, claudeAILinkStatusView{Visible: false})
		return
	}
	if r.Method == http.MethodGet {
		sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
		accountID := strings.TrimSpace(r.URL.Query().Get("account_id"))
		projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
		writeAgentProfileJSON(w, http.StatusOK, api.claudeAILinkStatusWithProject(r.Context(), claims.UserID, sessionID, accountID, projectID))
		return
	}
	var in struct {
		SessionID string `json:"session_id"`
		Enabled   bool   `json:"enabled"`
		AccountID string `json:"account_id"`
		ProjectID string `json:"project_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || strings.TrimSpace(in.SessionID) == "" {
		externalError(w, http.StatusBadRequest, "bad_request", "session_id is required.")
		return
	}
	sessionID := strings.TrimSpace(in.SessionID)
	accountID := strings.TrimSpace(in.AccountID)
	projectID := strings.TrimSpace(in.ProjectID)
	if native, ok := api.claudeAILinkNativeStatus(sessionID); ok {
		log.Printf("[CLAUDE_AI_LINK] event=toggle chat=%s person=%s enabled=%t result=ignored reason=claude_session", sessionID, claims.UserID, in.Enabled)
		writeAgentProfileJSON(w, http.StatusOK, native)
		return
	}
	if host.onServer() && !claudeAILinkChatOwnedBy(r.Context(), claims.UserID, sessionID) {
		if featureflags.On(claudeAILinkMirrorFlag) {
			api.handleClaudeAIMirrorToggle(w, r, claims.UserID, sessionID, projectID, in.Enabled)
			return
		}
		log.Printf("[CLAUDE_AI_LINK] event=toggle chat=%s person=%s enabled=%t result=refused reason=not_chat_owner", sessionID, claims.UserID, in.Enabled)
		externalError(w, http.StatusForbidden, "not_chat_owner", "Only the person whose chat this is can show it on claude.ai.")
		return
	}
	if in.Enabled {
		eligible, reason := api.claudeAILinkAccountEligibility(r.Context(), claims.UserID, accountID)
		if !eligible {
			log.Printf("[CLAUDE_AI_LINK] event=toggle chat=%s person=%s enabled=true result=refused reason=%s on_server=%t", sessionID, claims.UserID, reason, host.onServer())
			externalError(w, http.StatusForbidden, "ineligible", "Switch this chat to a Claude account signed in with a claude.ai subscription to show it on claude.ai.")
			return
		}
	}
	if err := setClaudeAILinkOptIn(sessionID, claims.UserID, in.Enabled); err != nil {
		log.Printf("[CLAUDE_AI_LINK] event=toggle chat=%s person=%s enabled=%t result=error reason=write_failed", sessionID, claims.UserID, in.Enabled)
		externalError(w, http.StatusInternalServerError, "save_failed", "Could not save claude.ai link preference.")
		return
	}
	// Apply live to an already-running or parked warm Claude bridge so mid-turn toggles attach/detach immediately
	// without interrupting the active reply. If no live bridge exists and the chat is idle, recycle any stale session.
	title := ""
	if in.Enabled {
		title = claudeAILinkChatTitle(r.Context(), claims.UserID, sessionID)
	}
	liveApplied := claudecode.SetClaudeAILinkForOwner(sessionID, in.Enabled, claudeAILinkStatePath(sessionID), title)
	if !in.Enabled {
		claudecode.StopClaudeAILinkStandby(sessionID)
	}
	recycledIdle := false
	if !liveApplied {
		api.agentCancelMux.RLock()
		active := api.agentCancelFuncs[sessionID] != nil
		api.agentCancelMux.RUnlock()
		if !active {
			llmproviders.CloseClaudeCodeInteractiveSessionForOwner(sessionID, "claude.ai link toggled")
			recycledIdle = true
		}
	}
	log.Printf("[CLAUDE_AI_LINK] event=toggle chat=%s person=%s enabled=%t live=%t recycled_idle=%t on_server=%t", sessionID, claims.UserID, in.Enabled, liveApplied, recycledIdle, host.onServer())
	writeAgentProfileJSON(w, http.StatusOK, api.claudeAILinkStatus(r.Context(), claims.UserID, sessionID, accountID))
}

func claudeAILinkStatePath(sessionID string) string {
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return ""
	}
	name := claudeAILinkUnsafeName.ReplaceAllString(strings.TrimSpace(sessionID), "_")
	return filepath.Join(base, "agentworks", "claude-ai-link", name+".json")
}

// handleClaudeAILinkInbound takes input the person gave on claude.ai or in the Claude app for a linked chat. A
// message goes the same way as one typed in the chat, so the backend decides as usual: a new turn when the chat is
// idle, a steer or a queued message while a turn runs. With no Claude process for the chat (the standby held the
// session after a restart or an idle close), the message starts the chat through its normal chat route (#8241).
func (api *StreamingAPI) handleClaudeAILinkInbound(in claudecode.ClaudeAILinkInbound) {
	if in.Kind != "message" && in.Kind != "set_model" && in.Kind != "rename" {
		return
	}
	sessionID := strings.TrimSpace(in.Owner)
	api.lastQueryMu.RLock()
	prior, known := api.lastQueryRequests[sessionID]
	api.lastQueryMu.RUnlock()
	if !known || prior.userID == "" {
		// No turn since the server started: the chat is the person's who turned the link on (the Mac's own person on
		// a Mac).
		prior, known = QueryRequest{}, false
		prior.userID = claudeAILinkOwner(sessionID)
	}
	switch in.Kind {
	case "set_model":
		api.claudeAILinkSetModel(prior, sessionID, in.Model)
		return
	case "rename":
		api.claudeAILinkRename(prior.userID, sessionID, in.Title)
		return
	}
	if !known || !claudecode.ClaudeSDKSessionActive(sessionID) {
		api.claudeAILinkStartTurn(prior.userID, sessionID, in.Text, in.Images)
		return
	}
	req := claudeAILinkMessageRequest(prior, in.Text)
	reqMap, err := queryRequestToMap(req)
	if err != nil {
		log.Printf("[CLAUDE_AI_LINK] event=inbound kind=message chat=%s result=refused reason=request_encode", sessionID)
		return
	}
	attachTrustedResumeTarget(reqMap, req)
	if err := api.sendFollowUpInternal(context.Background(), reqMap, sessionID, prior.userID); err != nil {
		log.Printf("[CLAUDE_AI_LINK] event=inbound kind=message chat=%s person=%s result=refused reason=query_refused err=%q", sessionID, prior.userID, oneLine(err.Error(), 160))
		return
	}
	log.Printf("[CLAUDE_AI_LINK] event=inbound kind=message chat=%s person=%s result=submitted chars=%d images=%d", sessionID, prior.userID, len([]rune(in.Text)), in.Images)
}

// claudeAILinkStartTurn sends text typed on claude.ai to the chat the way the chat box does (the chat's own model,
// account and resume target), for a chat whose Claude process is not running.
func (api *StreamingAPI) claudeAILinkStartTurn(owner, sessionID, text string, images int) {
	ctx := context.Background()
	record, _, ok := claudeAILinkChat(ctx, owner, sessionID)
	if !ok {
		log.Printf("[CLAUDE_AI_LINK] event=inbound kind=message chat=%s result=refused reason=no_chat", sessionID)
		return
	}
	ctx = context.WithValue(ctx, UserContextKey, &UserClaims{UserID: owner, Username: owner})
	body, _ := json.Marshal(AgentProfileChatRequest{Message: text, ConversationKey: record.ConversationKey})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/api/agent-profiles/"+record.ProfileID+"/query", bytes.NewReader(body))
	req = mux.SetURLVars(req, map[string]string{"id": record.ProfileID})
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "claude-ai:"+sessionID+":"+uuid.NewString())
	capture := &internalResponseCapture{}
	api.handleAgentProfileChatQuery(capture, req)
	if capture.status >= 300 {
		reason := capture.Header().Get("X-Query-Refusal-Reason")
		if reason == "" {
			reason = "unspecified"
		}
		log.Printf("[CLAUDE_AI_LINK] event=inbound kind=message chat=%s person=%s result=refused route=chat status=%d reason=%s", sessionID, owner, capture.status, reason)
		return
	}
	log.Printf("[CLAUDE_AI_LINK] event=inbound kind=message chat=%s person=%s result=submitted route=chat chars=%d images=%d", sessionID, owner, len([]rune(text)), images)
}

// claudeAILinkChat finds the person's AgentWorks chat that runs this session.
func claudeAILinkChat(ctx context.Context, userID, sessionID string) (ProductConversationRecord, ProductAgentIdentity, bool) {
	doc, err := defaultProductConversationRegistryStore().directoryReadDocument(ctx, productConversationRegistryPath(userID))
	if err != nil {
		return ProductConversationRecord{}, ProductAgentIdentity{}, false
	}
	for entryKey, record := range doc.Entries {
		if strings.TrimSpace(record.SessionID) == sessionID {
			return record, doc.Agents[entryKey], true
		}
	}
	return ProductConversationRecord{}, ProductAgentIdentity{}, false
}

// claudeAILinkChatOwnedBy: the chat is one of this person's own chats (it is in their chat list).
func claudeAILinkChatOwnedBy(ctx context.Context, userID, sessionID string) bool {
	userID, sessionID = strings.TrimSpace(userID), strings.TrimSpace(sessionID)
	if userID == "" || sessionID == "" {
		return false
	}
	_, _, ok := claudeAILinkChat(ctx, userID, sessionID)
	return ok
}

// claudeAILinkSetModel saves a model picked on claude.ai or in the Claude app as this chat's model, the same as
// picking it in the chat's model menu: the chat's next turn runs on it, wherever it is typed (#8241).
func (api *StreamingAPI) claudeAILinkSetModel(prior QueryRequest, sessionID, model string) {
	ctx := context.Background()
	record, identity, ok := claudeAILinkChat(ctx, prior.userID, sessionID)
	if !ok {
		log.Printf("[CLAUDE_AI_LINK] event=inbound kind=set_model chat=%s result=refused reason=no_chat", sessionID)
		return
	}
	engine, connection := strings.TrimSpace(identity.Engine), strings.TrimSpace(identity.ConnectionID)
	label := func(engine, model string) string { return model }
	if api.agentProfiles != nil {
		if profile, err := api.agentProfiles.Resolve(record.ProfileID, 0, prior.userID); err == nil {
			label = func(engine, model string) string { return chatModelDisplayLabel(profile.Runtime, engine, model) }
			if engine == "" {
				for _, option := range profile.Runtime.ProviderOptions {
					if strings.EqualFold(option.Provider, "claude-code") {
						engine = option.ID
						break
					}
				}
			}
		}
	}
	if engine == "" {
		engine = "claude-code"
	}
	if strings.TrimSpace(identity.Engine) == "" {
		connection = strings.TrimSpace(prior.ConnectionID)
	}
	model = strings.TrimSpace(model)
	if _, err := defaultProductConversationRegistryStore().setAgentModel(ctx, prior.userID, record.ProfileID, record.ConversationKey, engine, model, identity.ReasoningEffort, connection, "claude.ai"); err != nil {
		log.Printf("[CLAUDE_AI_LINK] event=inbound kind=set_model chat=%s model=%q result=refused reason=save_failed", sessionID, model)
		return
	}
	log.Printf("[CLAUDE_AI_LINK] event=inbound kind=set_model chat=%s person=%s engine=%s model=%q result=saved", sessionID, prior.userID, engine, model)
	// The chat shows "Model changed" and its model menu re-reads, the same as a change made in AgentWorks.
	if api.eventStore != nil {
		fields := map[string]interface{}{"previous_model": label(identity.Engine, identity.ModelID), "model": label(engine, model), "previous_effort": identity.ReasoningEffort, "effort": identity.ReasoningEffort}
		event := unifiedevents.NewAgentEvent(storeevents.NewGenericEventData("chat_model_changed", fields))
		event.SessionID = sessionID
		if err := api.eventStore.AddEventChecked(sessionID, storeevents.Event{ID: "model-change:" + uuid.NewString(), Type: "chat_model_changed", Timestamp: time.Now(), SessionID: sessionID, Data: event}); err != nil {
			log.Printf("[CLAUDE_AI_LINK] event=inbound kind=set_model chat=%s notice=failed", sessionID)
		}
	}
	if project, _, _ := strings.Cut(record.ConversationKey, codeChatSideMarker); project != "" {
		publishCrewPanelChanged(project)
	}
}

// claudeAILinkRename renames the chat from claude.ai or the Claude app, the same as renaming it in AgentWorks.
func (api *StreamingAPI) claudeAILinkRename(userID, sessionID, title string) {
	title = strings.Join(strings.Fields(title), " ")
	if runes := []rune(title); len(runes) > 80 {
		title = string(runes[:80])
	}
	record, identity, ok := claudeAILinkChat(context.Background(), userID, sessionID)
	if title == "" || !ok {
		log.Printf("[CLAUDE_AI_LINK] event=inbound kind=rename chat=%s result=refused reason=%s", sessionID, map[bool]string{true: "no_chat", false: "empty_title"}[title != ""])
		return
	}
	// The menu shows the agent's name when it has one, so that is renamed too (#8241).
	if strings.TrimSpace(identity.Name) != "" && identity.Name != title {
		if _, err := defaultProductConversationRegistryStore().setAgentIdentity(context.Background(), userID, record.ProfileID, record.ConversationKey, &title, nil, claudeAILinkActor); err != nil {
			log.Printf("[CLAUDE_AI_LINK] event=inbound kind=rename chat=%s result=refused reason=agent_rename", sessionID)
			return
		}
	}
	if err := RenameChatHistorySession(userID, sessionID, record.WorkspacePath, title); err != nil {
		log.Printf("[CLAUDE_AI_LINK] event=inbound kind=rename chat=%s result=refused reason=history_rename", sessionID)
		return
	}
	project, err := defaultProductConversationRegistryStore().renameCurrentSideChat(context.Background(), userID, sessionID, title)
	if err != nil {
		log.Printf("[CLAUDE_AI_LINK] event=inbound kind=rename chat=%s result=refused reason=tab_rename", sessionID)
		return
	}
	log.Printf("[CLAUDE_AI_LINK] event=inbound kind=rename chat=%s person=%s chars=%d result=saved", sessionID, userID, len([]rune(title)))
	if project != "" {
		go api.refreshMacSharedPurposes(context.Background(), project)
		publishCrewPanelChanged(project)
	}
}

// claudeAILinkActor marks changes that came from claude.ai or the Claude app, so they are not sent back there.
const claudeAILinkActor = "claude.ai"

// claudeAILinkPushTitle sends a chat renamed in AgentWorks to claude.ai and the Claude app (#8241): through the
// chat's own Claude process when it holds the link, else through the standby. A chat with neither sends its name
// when it next links.
func claudeAILinkPushTitle(sessionID, title string) {
	sessionID, title = strings.TrimSpace(sessionID), strings.TrimSpace(title)
	if sessionID == "" || title == "" || !claudeAILinkOptedIn(sessionID) {
		return
	}
	via := "next_link"
	switch {
	case claudecode.ClaudeAILinkHeldByChat(sessionID) && claudecode.SetClaudeAILinkForOwner(sessionID, true, claudeAILinkStatePath(sessionID), title):
		via = "chat"
	case claudecode.RetitleClaudeAILinkStandby(sessionID, title):
		via = "standby"
	}
	log.Printf("[CLAUDE_AI_LINK] event=title_push chat=%s chars=%d via=%s", sessionID, len([]rune(title)), via)
}

// claudeAILinkMessageRequest is the chat's last request with the person's claude.ai text as a new message typed by
// them: none of the earlier turn's agent-message, bot, notification or one-off fields carry over.
func claudeAILinkMessageRequest(prior QueryRequest, text string) QueryRequest {
	req := prior
	req.Query, req.Message = text, ""
	req.RequestedSkillID, req.requestedSkillName = "", ""
	req.PendingAttachments, req.admittedAttachments = nil, nil
	req.DeliveryMode = ""
	req.TriggeredBy, req.TriggeredByLabel = "", ""
	req.IsAutoNotification, req.DisableLiveInputDelivery = false, false
	req.AgentMessageInbox, req.AgentMessageID, req.AgentMessageFromOtherPerson, req.AskedBy = "", "", false, ""
	req.BotPlatform, req.BotChannelID, req.BotThreadTS, req.BotConnectionID, req.BotUserID, req.BotUserName, req.BotUserEmail = "", "", "", "", "", "", ""
	req.SharedAgentSender, req.CrewGuestCaller, req.TeammateBtw = "", "", false
	req.RestartCodingCLI = false
	return req
}
