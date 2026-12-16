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
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

const rcDiscoveryInterval = 15 * time.Second

type rcProjectTarget struct {
	projectID     string
	workspacePath string
	diskFolder    string
	repo          string
}

type rcLinkEntry struct {
	accountID       string
	claudeSessionID string
	matchedBy       string // "session_id", "dir_repo_branch", "session_sources", "manual" or "new"
	isExternal      bool   // true when driven via /browser rather than local claude_sdk_bridge
	projectID       string
	workspacePath   string
	conversationKey string
	tab             string
	awSessionID     string
	title           string
	state           apicontract.SidebarMacStateValue
	checkout        rcCheckout
	waitingSince    *time.Time
	updatedAt       time.Time
	browser         *rcBrowserSession
}

type rcPersistedLink struct {
	AccountID       string `json:"account_id"`
	ClaudeSessionID string `json:"claude_session_id"`
	MatchedBy       string `json:"matched_by"`
	ProjectID       string `json:"project_id"`
	ConversationKey string `json:"conversation_key"`
	Tab             string `json:"tab"`
}

// rcDiscoveryManager reconciles personal Mac claude.ai sessions into ordinary
// Private AgentWorks chat rows and binds external sessions to /browser relays
// and the local chat UI (#8241).
type rcDiscoveryManager struct {
	api              *StreamingAPI
	statePath        string
	triggerCh        chan struct{}
	mu               sync.Mutex
	links            map[string]*rcLinkEntry // account+"\x00"+claudeSessionID -> entry
	byAW             map[string]*rcLinkEntry // awSessionID -> entry
	byConvKey        map[string]*rcLinkEntry // conversationKey -> entry
	persisted        map[string]rcPersistedLink
	reconciledByUser map[string][]RCReconciledRow
	initialLoad      bool
}

func newRCDiscoveryManager(api *StreamingAPI) *rcDiscoveryManager {
	statePath := ""
	if base, err := os.UserConfigDir(); err == nil && strings.TrimSpace(base) != "" {
		statePath = filepath.Join(base, "agentworks", "claude-ai-rc", "links.json")
	}
	return &rcDiscoveryManager{
		api:              api,
		statePath:        statePath,
		triggerCh:        make(chan struct{}, 1),
		links:            map[string]*rcLinkEntry{},
		byAW:             map[string]*rcLinkEntry{},
		byConvKey:        map[string]*rcLinkEntry{},
		persisted:        map[string]rcPersistedLink{},
		reconciledByUser: map[string][]RCReconciledRow{},
	}
}

func (api *StreamingAPI) ensureRCManager() *rcDiscoveryManager {
	if api == nil {
		return nil
	}
	if api.rcManager == nil {
		api.rcManager = newRCDiscoveryManager(api)
	}
	return api.rcManager
}

// startRCDiscoveryLoop runs the Mac-only personal claude.ai session discovery loop.
func (api *StreamingAPI) startRCDiscoveryLoop() func() {
	if api == nil || !IsLocalMode() || IsMultiUserMode() {
		return func() {}
	}
	mgr := api.ensureRCManager()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				mgr.shutdown()
				return
			case <-timer.C:
				mgr.reconcileOnce(ctx)
				timer.Reset(rcDiscoveryInterval)
			case <-mgr.triggerCh:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				mgr.reconcileOnce(ctx)
				timer.Reset(rcDiscoveryInterval)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func (m *rcDiscoveryManager) trigger() {
	if m == nil {
		return
	}
	select {
	case m.triggerCh <- struct{}{}:
	default:
	}
}

func (m *rcDiscoveryManager) loadPersistedLocked() {
	if m.initialLoad {
		return
	}
	m.initialLoad = true
	if m.statePath == "" {
		return
	}
	raw, err := os.ReadFile(m.statePath)
	if err != nil {
		return
	}
	var items []rcPersistedLink
	if json.Unmarshal(raw, &items) != nil {
		return
	}
	for _, item := range items {
		if item.AccountID != "" && item.ClaudeSessionID != "" {
			m.persisted[item.AccountID+"\x00"+item.ClaudeSessionID] = item
		}
	}
}

func (m *rcDiscoveryManager) savePersistedLocked() {
	if m.statePath == "" {
		return
	}
	out := make([]rcPersistedLink, 0, len(m.persisted))
	for _, v := range m.persisted {
		out = append(out, v)
	}
	_ = fsutil.WriteJSONAtomic(m.statePath, out, 0o600)
}

func (m *rcDiscoveryManager) shutdown() {
	m.mu.Lock()
	var browsers []*rcBrowserSession
	for _, entry := range m.links {
		if entry.browser != nil {
			browsers = append(browsers, entry.browser)
			entry.browser = nil
		}
		if entry.state != "" {
			entry.state = ""
		}
	}
	m.mu.Unlock()
	for _, b := range browsers {
		b.Close()
	}
}

func (m *rcDiscoveryManager) markAllOffline() {
	m.mu.Lock()
	var changed bool
	var userID string
	var browsers []*rcBrowserSession
	for _, entry := range m.links {
		if entry.state != "" {
			entry.state = ""
			changed = true
			logOnChange("rc_status|"+entry.projectID+"|"+entry.tab, "[CREW_TEAM] event=rc_status project=%s agent=%s session=%s state=offline", entry.projectID, entry.tab, entry.claudeSessionID)
		}
		if entry.browser != nil {
			browsers = append(browsers, entry.browser)
			entry.browser = nil
		}
		if entry.isExternal && entry.projectID != "" && entry.tab != "" && m.api != nil {
			userID = firstNonEmptyTrimmed(userID, GetDefaultUserID())
			m.api.rcMacSessions.Delete([3]string{userID, entry.projectID, entry.tab})
		}
	}
	m.reconciledByUser = map[string][]RCReconciledRow{}
	m.mu.Unlock()
	for _, b := range browsers {
		b.Close()
	}
	if changed && userID != "" {
		m.notifyLiveFeed(userID, false)
	}
}

func (m *rcDiscoveryManager) notifyLiveFeed(userID string, needsYou bool) {
	livefeed.Default.PublishToUser(livefeed.Sessions, userID, "")
	if needsYou {
		livefeed.Default.PublishToUser(livefeed.NeedsYou, userID, "")
	}
}

// reconcileOnce queries eligible personal claude.ai accounts on this Mac,
// matches sessions against existing AgentWorks chats or local projects,
// materializes Private rows for new sessions, and updates presence + relays.
func (m *rcDiscoveryManager) reconcileOnce(ctx context.Context) {
	if m == nil || m.api == nil {
		return
	}
	if !featureflags.On(claudeAILinkFlag) || !IsLocalMode() || IsMultiUserMode() {
		m.markAllOffline()
		return
	}
	userID := GetDefaultUserID()
	if strings.TrimSpace(userID) == "" {
		return
	}
	accounts, err := m.api.listClaudeAILinkAccounts(ctx, userID)
	if err != nil {
		logOnChange("rc_accounts_err", "[CREW_TEAM] event=rc_discovery_skipped reason=accounts_error")
		return
	}
	if len(accounts) == 0 {
		logOnChange("rc_accounts_none", "[CREW_TEAM] event=rc_discovery_skipped reason=no_eligible_account")
		m.markAllOffline()
		return
	}

	projects := m.discoverLocalProjects(ctx, userID)
	placeProjects := toClaudePlaceProjects(projects)
	candidates, part1Keys, existingTabs := m.collectCandidates(ctx, userID, accounts, projects)

	reader := func(accountID string) rcPageReader {
		return func(reqCtx context.Context, path string, out any) error {
			resp, reqErr := m.api.doClaudeAILinkRequest(reqCtx, userID, accountID, http.MethodGet, path, nil)
			if reqErr != nil {
				return reqErr
			}
			defer resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return fmt.Errorf("status_%d", resp.StatusCode)
			}
			return json.NewDecoder(resp.Body).Decode(out)
		}
	}

	m.mu.Lock()
	m.loadPersistedLocked()
	m.mu.Unlock()

	seenKeys := map[string]bool{}
	seenReconciled := map[string]bool{}
	var reconciled []RCReconciledRow
	anyNeedsYou := false
	anyStateChanged := false

	for _, accountID := range accounts {
		if ctx.Err() != nil {
			return
		}
		sessions, invErr := readRCInventory(ctx, reader(accountID))
		if invErr != nil {
			logOnChange("rc_inv_err|"+accountID, "[CREW_TEAM] event=rc_inventory_failed account=%s reason=%s", accountID, rcSafeErrReason(invErr))
			continue
		}
		matches := reconcileRCSessions(accountID, sessions, candidates)
		byID := make(map[string]rcMatch, len(matches))
		for _, match := range matches {
			byID[match.Session.ID] = match
			key := accountID + "\x00" + match.Session.ID
			seenKeys[key] = true
			changed, needsYou := m.applyMatch(ctx, userID, accountID, match, projects, placeProjects, part1Keys, existingTabs)
			if changed {
				anyStateChanged = true
			}
			if needsYou {
				anyNeedsYou = true
			}
		}
		for _, s := range sessions {
			if !crewMacTabID(s.ID) || s.Status == "deleted" || seenReconciled[s.ID] {
				continue
			}
			seenReconciled[s.ID] = true
			reconciled = append(reconciled, m.buildReconciledRow(userID, accountID, s, byID[s.ID], placeProjects))
		}
	}
	m.mu.Lock()
	m.reconciledByUser[userID] = reconciled
	m.mu.Unlock()

	// Mark sessions absent from current inventories as Offline and drop removed relay bindings.
	m.mu.Lock()
	var toClose []*rcBrowserSession
	for key, entry := range m.links {
		if seenKeys[key] {
			continue
		}
		if entry.state != "" {
			entry.state = ""
			anyStateChanged = true
			logOnChange("rc_status|"+entry.projectID+"|"+entry.tab, "[CREW_TEAM] event=rc_status project=%s agent=%s session=%s state=offline", entry.projectID, entry.tab, entry.claudeSessionID)
		}
		if entry.browser != nil {
			toClose = append(toClose, entry.browser)
			entry.browser = nil
		}
		if entry.isExternal && entry.projectID != "" && entry.tab != "" {
			m.api.rcMacSessions.Delete([3]string{userID, entry.projectID, entry.tab})
		}
	}
	m.mu.Unlock()
	for _, b := range toClose {
		b.Close()
	}

	if anyStateChanged || anyNeedsYou {
		m.notifyLiveFeed(userID, anyNeedsYou)
	}
}

func rcSafeErrReason(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	for _, prefix := range []string{"status_", "missing_sessions", "repeated_session_cursor"} {
		if strings.HasPrefix(msg, prefix) {
			return msg
		}
	}
	if strings.Contains(msg, "subscription") || strings.Contains(msg, "api key") || strings.Contains(msg, "proxy") {
		return "ineligible_account"
	}
	return "request_failed"
}

func (m *rcDiscoveryManager) discoverLocalProjects(ctx context.Context, userID string) []rcProjectTarget {
	if m.api == nil || m.api.agentProfiles == nil {
		return nil
	}
	workProfile, err := m.api.agentProfiles.Resolve(crewProfileID, 0, userID)
	if err != nil {
		return nil
	}
	records, err := defaultProjectOwners().All()
	if err != nil {
		logOnChange("rc_projects_err", "[CLAUDE_SYNC] event=projects_skipped reason=owners_unreadable")
		return nil
	}
	var out []rcProjectTarget
	seen := map[string]bool{}
	for _, rec := range records {
		if rec.Product != crewProfileID {
			continue
		}
		if rec.OwnerID != "" && rec.OwnerID != userID {
			continue
		}
		projectID := firstNonEmptyTrimmed(rec.ProjectID, rec.Folder)
		if projectID == "" || seen[projectID] {
			continue
		}
		binding, bindErr := resolveCrewProjectBinding(ctx, userID, workProfile, projectID, "")
		if bindErr != nil || !binding.OwnedByCaller {
			// Sessions can only be placed in projects listed here; say why one is left out.
			reason := "not_owner"
			if bindErr != nil {
				reason = "binding_unavailable"
			}
			logOnChange("rc_project_skip|"+projectID, "[CLAUDE_SYNC] event=project_skipped project=%s reason=%s", projectID, reason)
			continue
		}
		seen[projectID] = true
		disk := firstNonEmptyTrimmed(rec.LocalRoot, localProjectFolder(binding.Binding.WorkspacePath))
		if disk != "" {
			disk = filepath.Clean(disk)
		}
		repo := ""
		if disk != "" {
			repo, _ = readGitCheckoutBranchAndRepo(disk)
		}
		out = append(out, rcProjectTarget{
			projectID:     projectID,
			workspacePath: binding.Binding.WorkspacePath,
			diskFolder:    disk,
			repo:          repo,
		})
	}
	return out
}

func (m *rcDiscoveryManager) collectCandidates(
	ctx context.Context,
	userID string,
	accounts []string,
	projects []rcProjectTarget,
) ([]rcCandidate, map[string]bool, map[string]ProductConversationRecord) {
	var candidates []rcCandidate
	part1Keys := map[string]bool{}
	existingTabs := map[string]ProductConversationRecord{}
	store := defaultProductConversationRegistryStore()

	accountSet := make(map[string]bool, len(accounts))
	for _, acc := range accounts {
		accountSet[acc] = true
	}

	for _, proj := range projects {
		chats, err := store.projectChats(ctx, userID, crewProfileID, proj.projectID)
		if err != nil {
			continue
		}
		for _, record := range chats {
			if record.ConversationKey == "" {
				continue
			}
			existingTabs[record.ConversationKey] = record
			statePath := claudeAILinkStatePath(record.SessionID)
			if statePath == "" {
				continue
			}
			raw, err := os.ReadFile(statePath)
			if err != nil {
				continue
			}
			var saved struct {
				SessionID string `json:"session_id"`
			}
			if json.Unmarshal(raw, &saved) != nil || strings.TrimSpace(saved.SessionID) == "" {
				continue
			}
			part1Keys[record.ConversationKey] = true
			// Only bind directly to record.ConnectionID when it is one of the eligible Claude accounts;
			// if the person switched this chat to another engine (e.g. Codex/Gemini), still match its
			// saved Claude session against the eligible Claude accounts so discovery never treats a
			// Part 1 AgentWorks chat as an external /browser session (#8241).
			if record.ConnectionID != "" && accountSet[record.ConnectionID] {
				candidates = append(candidates, rcCandidate{
					Account: record.ConnectionID,
					Session: strings.TrimSpace(saved.SessionID),
					Key:     record.ConversationKey,
				})
				continue
			}
			for _, acc := range accounts {
				candidates = append(candidates, rcCandidate{
					Account: acc,
					Session: strings.TrimSpace(saved.SessionID),
					Key:     record.ConversationKey,
				})
			}
		}
	}
	return candidates, part1Keys, existingTabs
}

func toClaudePlaceProjects(projects []rcProjectTarget) []claudePlaceProject {
	out := make([]claudePlaceProject, 0, len(projects))
	for _, p := range projects {
		out = append(out, claudePlaceProject{
			ID:     p.projectID,
			Folder: p.diskFolder,
			Repo:   p.repo,
		})
	}
	return out
}

func rcCheckoutRepo(checkout rcCheckout) string {
	if r := strings.TrimSpace(checkout.Repo); r != "" {
		return r
	}
	if strings.TrimSpace(checkout.Dir) != "" {
		if r, _ := readGitCheckoutBranchAndRepo(filepath.Clean(checkout.Dir)); r != "" {
			return r
		}
	}
	return ""
}

func placeRCSessionProject(userID string, s rcSession, state apicontract.SidebarMacStateValue, placeProjects []claudePlaceProject) string {
	updatedAt := parseRCSessionTime(s.UpdatedAt)
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	return placeClaudeSession(userID, claudeSessionRow{
		SessionID: s.ID,
		Title:     s.Title,
		Status:    s.Status,
		Active:    state == apicontract.SidebarMacStateWorking || state == apicontract.SidebarMacStateWaiting,
		UpdatedAt: updatedAt,
		Dir:       strings.TrimSpace(s.Checkout.Dir),
		Repo:      rcCheckoutRepo(s.Checkout),
	}, placeProjects)
}

func (m *rcDiscoveryManager) buildReconciledRow(
	userID, accountID string,
	s rcSession,
	match rcMatch,
	placeProjects []claudePlaceProject,
) RCReconciledRow {
	linkKey := accountID + "\x00" + s.ID
	m.mu.Lock()
	entry := m.links[linkKey]
	m.mu.Unlock()

	tabKey, matchedBy, projectID := "", "", ""
	if entry != nil {
		tabKey, matchedBy, projectID = entry.conversationKey, entry.matchedBy, entry.projectID
	} else {
		matchedBy = firstNonEmptyTrimmed(match.MatchedBy, "new")
		digest := sha256.Sum256([]byte(accountID + "\x00" + s.ID))
		tab := fmt.Sprintf("rc-%x", digest[:16])
		projectID = placeRCSessionProject(userID, s, rcPresence(s), placeProjects)
		if projectID != "" && projectID != claudeSessionsFromClaudeCode {
			tabKey = projectID + codeChatSideMarker + tab
		} else {
			tabKey = tab
		}
	}
	updatedAt := parseRCSessionTime(s.UpdatedAt)
	if updatedAt.IsZero() && entry != nil {
		updatedAt = entry.updatedAt
	}
	return RCReconciledRow{
		SessionID:        s.ID,
		Title:            sanitizeRCTitle(s.Title),
		Status:           s.Status,
		WorkerStatus:     s.Worker,
		ConnectionStatus: s.Connection,
		UpdatedAt:        updatedAt,
		Checkout:         s.Checkout,
		TabKey:           tabKey,
		MatchedBy:        matchedBy,
		ProjectID:        projectID,
		Source:           rcSourceClaudeCode,
	}
}

func (m *rcDiscoveryManager) applyMatch(
	ctx context.Context,
	userID, accountID string,
	match rcMatch,
	projects []rcProjectTarget,
	placeProjects []claudePlaceProject,
	part1Keys map[string]bool,
	existingTabs map[string]ProductConversationRecord,
) (stateChanged bool, becameWaiting bool) {
	s := match.Session
	linkKey := accountID + "\x00" + s.ID

	var projectID, workspacePath, convKey, tab, effectiveMatchedBy string
	if strings.Contains(match.Key, codeChatSideMarker) {
		p, t, _ := strings.Cut(match.Key, codeChatSideMarker)
		projectID, tab, convKey = p, t, match.Key
		for _, proj := range projects {
			if proj.projectID == projectID {
				workspacePath = proj.workspacePath
				break
			}
		}
		effectiveMatchedBy = match.MatchedBy
	} else if strings.HasPrefix(match.Key, codeChatSideMarker) || strings.Contains(match.Key, ":") {
		// Default chat or unexpected scoped key matched by session_id.
		convKey = match.Key
		if base, _, ok := strings.Cut(match.Key, ":"); ok {
			projectID = base
			tab = macDefaultTab
		} else {
			projectID = match.Key
			tab = macDefaultTab
		}
		effectiveMatchedBy = match.MatchedBy
	} else {
		// New external session -> stable rc-<hash> tab id; preserve previously resolved project across re-polls.
		tab = match.Key
		if !crewMacTabID(tab) {
			digest := sha256.Sum256([]byte(accountID + "\x00" + s.ID))
			tab = fmt.Sprintf("rc-%x", digest[:16])
		}
		m.mu.Lock()
		prev := m.links[linkKey]
		persisted, hasPersisted := m.persisted[linkKey]
		m.mu.Unlock()

		projectWorkspace := func(id string) string {
			for _, proj := range projects {
				if proj.projectID == id {
					return proj.workspacePath
				}
			}
			return ""
		}
		manual := hasPersisted && persisted.MatchedBy == rcMatchedByManual && persisted.ProjectID != ""
		switch {
		case manual:
			// The person's Add to project always wins over earlier or automatic placement.
			projectID, workspacePath, effectiveMatchedBy = persisted.ProjectID, projectWorkspace(persisted.ProjectID), rcMatchedByManual
			if workspacePath == "" {
				// Keep the saved choice; show the row unplaced until that project is on this Mac again.
				logOnChange("rc_manual_missing|"+linkKey, "[CLAUDE_SYNC] event=manual_place_kept session=%s project=%s reason=project_not_on_mac", s.ID, persisted.ProjectID)
				projectID, effectiveMatchedBy = "", ""
			}
		case prev != nil && prev.projectID != "" && prev.projectID != claudeSessionsFromClaudeCode:
			projectID, workspacePath, effectiveMatchedBy = prev.projectID, prev.workspacePath, prev.matchedBy
		case hasPersisted && persisted.ProjectID != "" && persisted.ProjectID != claudeSessionsFromClaudeCode:
			projectID, workspacePath, effectiveMatchedBy = persisted.ProjectID, projectWorkspace(persisted.ProjectID), persisted.MatchedBy
		}
		if projectID == "" || (workspacePath == "" && projectID != claudeSessionsFromClaudeCode) {
			placed := placeRCSessionProject(userID, s, match.State, placeProjects)
			projectID, workspacePath = placed, ""
			if placed != claudeSessionsFromClaudeCode {
				workspacePath = projectWorkspace(placed)
			}
			effectiveMatchedBy = ""
			if s.RepoFrom != "" && placed != claudeSessionsFromClaudeCode && strings.TrimSpace(s.Checkout.Dir) == "" {
				effectiveMatchedBy = rcMatchedBySessionSources
			}
		}
		if projectID == claudeSessionsFromClaudeCode {
			convKey = tab
		} else {
			convKey = projectID + codeChatSideMarker + tab
		}
		effectiveMatchedBy = firstNonEmptyTrimmed(effectiveMatchedBy, match.MatchedBy, "new")
	}

	if projectID == "" || convKey == "" || tab == "" {
		return false, false
	}

	if effectiveMatchedBy == rcMatchedByManual {
		m.mu.Lock()
		oldKey := m.persisted[linkKey].ConversationKey
		if e := m.links[linkKey]; oldKey == "" && e != nil {
			oldKey = e.conversationKey
		}
		m.mu.Unlock()
		if oldKey != "" && oldKey != convKey {
			m.retireMovedRow(ctx, userID, s.ID, oldKey, convKey, projects, existingTabs)
		}
	}

	record, exists := existingTabs[convKey]
	// A chat with its own local claude-ai-link state file is always a Part 1 AgentWorks chat, never an external /browser session.
	isPart1 := (part1Keys[convKey] && effectiveMatchedBy == "session_id") ||
		(record.SessionID != "" && claudeAILinkSavedSessionID(record.SessionID) != "")
	title := sanitizeRCTitle(s.Title)
	createdTab := false
	if !exists && !isPart1 && workspacePath != "" && m.api.agentProfiles != nil {
		workProfile, err := m.api.agentProfiles.Resolve(crewProfileID, 0, userID)
		if err != nil {
			return false, false
		}
		store := defaultProductConversationRegistryStore()
		created, err := store.resolveOrCreate(ctx, userID, workProfile, productConversationBinding{
			ConversationKey: convKey,
			WorkspacePath:   workspacePath,
			ResourceID:      projectID,
			Title:           title,
		}, "")
		if err != nil {
			logOnChange("rc_create_err|"+convKey, "[CREW_TEAM] event=rc_session_link_failed project=%s agent=%s session=%s reason=create_failed", projectID, tab, s.ID)
			return false, false
		}
		record = created
		existingTabs[convKey] = record
		createdTab = true
		// Name new rows once; never overwrite an owner's rename or emit "Remote Control".
		if existingID, idErr := store.agentIdentity(ctx, userID, crewProfileID, convKey); idErr != nil || strings.TrimSpace(existingID.Name) == "" {
			_, _ = store.setAgentIdentity(ctx, userID, crewProfileID, convKey, &title, nil, "rc discovery")
		}
		// Default rc-* tabs to claude-code so they show Claude rather than inheriting a non-Claude project default.
		ensureRCTabClaudeModel(ctx, store, userID, convKey, accountID, &workProfile)
		// Refresh Mac shared purposes roster so if the owner later enables Team/Share, sharedChatOfThisMac recognizes the tab.
		go m.api.refreshMacSharedPurposes(context.WithoutCancel(ctx), projectID)
	} else if exists && !isPart1 && strings.HasPrefix(tab, "rc-") && workspacePath != "" && m.api.agentProfiles != nil {
		// Backfill earlier rc-* tabs that were created before claude-code was saved on the tab (never overwrites a chosen model).
		store := defaultProductConversationRegistryStore()
		existingID, idErr := store.agentIdentity(ctx, userID, crewProfileID, convKey)
		if idErr == nil && strings.TrimSpace(existingID.Engine) == "" {
			if workProfile, err := m.api.agentProfiles.Resolve(crewProfileID, 0, userID); err == nil {
				ensureRCTabClaudeModel(ctx, store, userID, convKey, accountID, &workProfile)
			}
		}
		// A rename on claude.ai or in the Claude app follows here, unless the name was chosen in AgentWorks.
		if idErr == nil && existingID.UpdatedBy == "rc discovery" && s.Title != "" && strings.TrimSpace(existingID.Name) != title {
			if _, err := store.setAgentIdentity(ctx, userID, crewProfileID, convKey, &title, nil, "rc discovery"); err == nil {
				log.Printf("[CREW_TEAM] event=rc_title_synced project=%s agent=%s session=%s chars=%d", projectID, tab, s.ID, len([]rune(title)))
				publishCrewPanelChanged(projectID)
			}
		}
	}
	if record.SessionID == "" && !isPart1 && workspacePath != "" {
		return false, false
	}

	logOnChange("rc_mgr_link|"+projectID+"|"+tab+"|"+s.ID, "[CREW_TEAM] event=rc_session_linked project=%s agent=%s session=%s matched_by=%s", projectID, tab, s.ID, effectiveMatchedBy)

	updatedAt := parseRCSessionTime(s.UpdatedAt)
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}

	m.mu.Lock()
	entry := m.links[linkKey]
	prevState := apicontract.SidebarMacStateValue("")
	prevProjectID := ""
	prevConvKey := ""
	var staleBrowser *rcBrowserSession
	if entry == nil {
		entry = &rcLinkEntry{
			accountID:       accountID,
			claudeSessionID: s.ID,
			matchedBy:       effectiveMatchedBy,
			isExternal:      !isPart1,
			projectID:       projectID,
			workspacePath:   firstNonEmptyTrimmed(workspacePath, record.WorkspacePath),
			conversationKey: convKey,
			tab:             tab,
			awSessionID:     record.SessionID,
		}
		m.links[linkKey] = entry
	} else {
		prevState = entry.state
		prevProjectID = entry.projectID
		prevConvKey = entry.conversationKey
		// Moved to another project or re-keyed: clear old lookup keys and old awSessionID so an earlier
		// AgentWorks chat is never hijacked by the new row.
		if old := entry.conversationKey; old != "" && old != convKey {
			delete(m.byConvKey, old)
			if entry.awSessionID != "" && entry.awSessionID != record.SessionID {
				delete(m.byAW, entry.awSessionID)
				entry.awSessionID = ""
				if entry.browser != nil {
					staleBrowser = entry.browser
					entry.browser = nil
				}
			}
			if oldProject, oldTab, ok := strings.Cut(old, codeChatSideMarker); ok {
				m.api.rcMacSessions.Delete([3]string{userID, oldProject, oldTab})
			}
		}
	}
	entry.matchedBy = effectiveMatchedBy
	entry.isExternal = !isPart1
	entry.projectID = projectID
	if entry.workspacePath == "" || prevProjectID != projectID {
		entry.workspacePath = firstNonEmptyTrimmed(workspacePath, record.WorkspacePath)
	}
	entry.conversationKey = convKey
	entry.tab = tab
	if record.SessionID != "" {
		entry.awSessionID = record.SessionID
	}
	entry.title = title
	entry.checkout = s.Checkout
	entry.state = match.State
	entry.updatedAt = updatedAt
	if match.State == apicontract.SidebarMacStateWaiting {
		if entry.waitingSince == nil {
			now := time.Now().UTC()
			entry.waitingSince = &now
		}
	} else {
		entry.waitingSince = nil
	}

	if entry.awSessionID != "" {
		m.byAW[entry.awSessionID] = entry
	}
	m.byConvKey[entry.conversationKey] = entry

	// A manual placement is saved only by Add to project; a tick fills in its chat key but never replaces it.
	if saved := m.persisted[linkKey]; saved.MatchedBy == rcMatchedByManual && saved.ProjectID != "" {
		if effectiveMatchedBy == rcMatchedByManual && saved.ConversationKey != convKey {
			saved.ConversationKey, saved.Tab = convKey, tab
			m.persisted[linkKey] = saved
			m.savePersistedLocked()
		}
	} else if saved.ConversationKey != convKey {
		m.persisted[linkKey] = rcPersistedLink{
			AccountID:       accountID,
			ClaudeSessionID: s.ID,
			MatchedBy:       effectiveMatchedBy,
			ProjectID:       projectID,
			ConversationKey: convKey,
			Tab:             tab,
		}
		m.savePersistedLocked()
	}

	var browser *rcBrowserSession
	if entry.isExternal && entry.awSessionID != "" {
		if entry.browser == nil {
			entry.browser = newRCBrowserSession(m.api, userID, accountID, s.ID, entry.awSessionID)
		}
		browser = entry.browser
	} else if !entry.isExternal && entry.browser != nil {
		b := entry.browser
		entry.browser = nil
		go b.Close()
	}
	m.mu.Unlock()
	if staleBrowser != nil {
		go staleBrowser.Close()
	}

	if browser != nil {
		m.api.rcMacSessions.Store([3]string{userID, projectID, tab}, &rcMacRelay{session: browser})
	} else if isPart1 {
		m.api.rcMacSessions.Delete([3]string{userID, projectID, tab})
	}

	if createdTab || (projectID != "" && projectID != claudeSessionsFromClaudeCode && (prevProjectID != projectID || prevConvKey != convKey)) {
		stateChanged = true
		publishCrewPanelChanged(projectID)
		livefeed.Default.PublishToUser(livefeed.AgentGroups, userID, projectID)
	}

	stateLabel := firstNonEmptyTrimmed(string(match.State), "offline")
	logOnChange("rc_status|"+projectID+"|"+tab, "[CREW_TEAM] event=rc_status project=%s agent=%s session=%s state=%s", projectID, tab, s.ID, stateLabel)

	if prevState != match.State {
		stateChanged = true
		if match.State == apicontract.SidebarMacStateWaiting {
			becameWaiting = true
		}
	}
	return stateChanged, becameWaiting
}

func sanitizeRCTitle(raw string) string {
	clean := strings.Join(strings.Fields(raw), " ")
	if clean == "" {
		return "Claude chat"
	}
	if runes := []rune(clean); len(runes) > 64 {
		clean = string(runes[:61]) + "..."
	}
	return clean
}

// ensureRCTabClaudeModel saves claude-code on an external rc-* tab when it has no saved model yet,
// so From Claude Code chats display Claude instead of inheriting a project's non-Claude default (#8241).
// Never overwrites a model the person already chose for the tab.
func ensureRCTabClaudeModel(ctx context.Context, store productConversationRegistryStore, userID, convKey, accountID string, workProfile *agentprofiles.Profile) {
	if strings.TrimSpace(convKey) == "" {
		return
	}
	if existingID, err := store.agentIdentity(ctx, userID, crewProfileID, convKey); err == nil && strings.TrimSpace(existingID.Engine) != "" {
		return
	}
	engine, model := "claude-code", ""
	if workProfile != nil {
		for _, option := range workProfile.Runtime.ProviderOptions {
			if strings.EqualFold(option.Provider, "claude-code") {
				engine, model = option.ID, option.ModelID
				break
			}
		}
	}
	if model == "" {
		q := QueryRequest{Provider: "claude-code", ConnectionID: accountID}
		if constrainProductChatModel(ctx, &q) == nil {
			model = strings.TrimSpace(q.ModelID)
		}
	}
	if model != "" {
		_, _ = store.setAgentModel(ctx, userID, crewProfileID, convKey, engine, model, "", accountID, "rc discovery")
	}
}

// retireMovedRow removes the row a session had before Add to project moved it, so it never shows twice. A row
// in "From Claude Code" has no saved chat; a row in another project goes like a closed chat.
func (m *rcDiscoveryManager) retireMovedRow(ctx context.Context, userID, sessionID, oldKey, newKey string, projects []rcProjectTarget, existingTabs map[string]ProductConversationRecord) {
	from, to := claudeSessionsFromClaudeCode, claudeSessionsFromClaudeCode
	if p, _, ok := strings.Cut(newKey, codeChatSideMarker); ok {
		to = p
	}
	oldProject, _, inProject := strings.Cut(oldKey, codeChatSideMarker)
	if !inProject {
		log.Printf("[CLAUDE_SYNC] event=manual_place_moved session=%s from=%s to=%s removed=false", sessionID, from, to)
		return
	}
	from = oldProject
	if m.api == nil || m.api.agentProfiles == nil {
		log.Printf("[CLAUDE_SYNC] event=manual_place_move_failed session=%s from=%s to=%s reason=no_profiles", sessionID, from, to)
		return
	}
	profile, err := m.api.agentProfiles.Resolve(crewProfileID, 0, userID)
	if err != nil {
		log.Printf("[CLAUDE_SYNC] event=manual_place_move_failed session=%s from=%s to=%s reason=profile", sessionID, from, to)
		return
	}
	for _, proj := range projects {
		if proj.projectID == oldProject && proj.workspacePath != "" {
			_ = removeCrewSharedAgent(proj.workspacePath, oldKey)
		}
	}
	_ = removeCrewAgentListing(oldProject, userID, oldKey)
	if _, err := defaultProductConversationRegistryStore().removeSlot(ctx, userID, profile, productConversationBinding{ConversationKey: oldKey, ResourceID: oldProject}); err != nil {
		log.Printf("[CLAUDE_SYNC] event=manual_place_move_failed session=%s from=%s to=%s reason=remove_failed", sessionID, from, to)
		return
	}
	delete(existingTabs, oldKey)
	publishCrewPanelChanged(oldProject)
	log.Printf("[CLAUDE_SYNC] event=manual_place_moved session=%s from=%s to=%s removed=true", sessionID, from, to)
}

func (m *rcDiscoveryManager) lookupByAWSession(awSessionID string) (*rcLinkEntry, bool) {
	if m == nil || strings.TrimSpace(awSessionID) == "" {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.byAW[awSessionID]
	if e == nil {
		return nil, false
	}
	copy := *e
	return &copy, true
}

func (m *rcDiscoveryManager) isExternalTab(convKey string) bool {
	if m == nil || strings.TrimSpace(convKey) == "" {
		return false
	}
	m.mu.Lock()
	e := m.byConvKey[convKey]
	m.mu.Unlock()
	return e != nil && e.isExternal
}

// RCReconciledRows returns a snapshot of userID's reconciled personal claude.ai
// session rows (active, idle, and archived), marked source="claude_code" and
// placed via placeClaudeSession (#8241).
func (api *StreamingAPI) RCReconciledRows(userID string) []RCReconciledRow {
	if api == nil || api.rcManager == nil || !featureflags.On(claudeAILinkFlag) {
		return nil
	}
	uid := firstNonEmptyTrimmed(userID, GetDefaultUserID())
	if uid == "" {
		return nil
	}
	api.rcManager.mu.Lock()
	rows := api.rcManager.reconciledByUser[uid]
	out := make([]RCReconciledRow, len(rows))
	copy(out, rows)
	api.rcManager.mu.Unlock()
	return out
}

func (m *rcDiscoveryManager) workContextFor(convKey string) *apicontract.SidebarWorkContext {
	if m == nil || strings.TrimSpace(convKey) == "" {
		return nil
	}
	m.mu.Lock()
	e := m.byConvKey[convKey]
	if e == nil {
		m.mu.Unlock()
		return nil
	}
	repo := normalizeClaudeRepo(e.checkout.Repo)
	if repo == "" {
		repo = strings.TrimSpace(e.checkout.Repo)
	}
	branch := strings.TrimSpace(e.checkout.Branch)
	updatedAt := e.updatedAt
	m.mu.Unlock()
	if repo == "" && branch == "" {
		return nil
	}
	ts := ""
	if !updatedAt.IsZero() {
		ts = updatedAt.Format(time.RFC3339)
	}
	return &apicontract.SidebarWorkContext{
		Repo:      repo,
		Branch:    branch,
		UpdatedAt: ts,
	}
}

func (m *rcDiscoveryManager) rcMetaFor(convKey string) (claudeSession, matchedBy string, wc *crewTeamWorkContext, ok bool) {
	if m == nil || strings.TrimSpace(convKey) == "" {
		return "", "", nil, false
	}
	m.mu.Lock()
	e := m.byConvKey[convKey]
	if e == nil {
		m.mu.Unlock()
		return "", "", nil, false
	}
	claudeSession = e.claudeSessionID
	matchedBy = e.matchedBy
	repo := normalizeClaudeRepo(e.checkout.Repo)
	if repo == "" {
		repo = strings.TrimSpace(e.checkout.Repo)
	}
	branch := strings.TrimSpace(e.checkout.Branch)
	updatedAt := e.updatedAt
	m.mu.Unlock()
	if repo != "" || branch != "" {
		wc = &crewTeamWorkContext{
			Repo:   repo,
			Branch: branch,
		}
		if !updatedAt.IsZero() {
			wc.UpdatedAt = updatedAt.Format(time.RFC3339)
		}
	}
	return claudeSession, matchedBy, wc, true
}

func (m *rcDiscoveryManager) buildActiveSessionInfo(userID string, e *rcLinkEntry) *ActiveSessionInfo {
	if e == nil || e.awSessionID == "" {
		return nil
	}
	var status, displayStatus string
	var phase RuntimePhase
	var needsInput bool
	var waitingMsg string
	var waitingSince *time.Time

	switch e.state {
	case apicontract.SidebarMacStateWorking:
		status = "running"
		displayStatus = "Working"
		phase = runtimePhaseRunning
	case apicontract.SidebarMacStateWaiting:
		status = "paused"
		displayStatus = "Waiting"
		phase = runtimePhaseWaiting
		needsInput = true
		waitingMsg = "Waiting for approval in Claude"
		waitingSince = e.waitingSince
	case apicontract.SidebarMacStateIdle:
		status = "completed"
		displayStatus = "Idle"
		phase = runtimePhaseIdle
	default:
		return nil
	}

	if m.api != nil {
		if askedAt, msg, pending := m.api.pendingCodingAgentQuestion(e.awSessionID); pending {
			status = "paused"
			displayStatus = "Waiting"
			phase = runtimePhaseWaiting
			needsInput = true
			if msg != "" {
				waitingMsg = msg
			}
			t := askedAt
			waitingSince = &t
		}
	}

	activity := e.updatedAt
	if activity.IsZero() {
		activity = time.Now().UTC()
	}
	var completedAt *time.Time
	if phase == runtimePhaseIdle {
		t := activity
		completedAt = &t
	}
	return &ActiveSessionInfo{
		SessionID:      e.awSessionID,
		UserID:         userID,
		AgentMode:      "coding-agent",
		Status:         status,
		DisplayStatus:  displayStatus,
		Title:          e.title,
		WorkspacePath:  e.workspacePath,
		CrewProjectID:  e.projectID,
		CreatedAt:      activity,
		LastActivity:   activity,
		NeedsUserInput: needsInput,
		WaitingMessage: waitingMsg,
		WaitingSince:   waitingSince,
		RuntimeState: &RuntimeSnapshot{
			SessionID:      e.awSessionID,
			Phase:          phase,
			WaitingForUser: needsInput,
			WaitingMessage: waitingMsg,
			LastProgressAt: activity,
			StartedAt:      activity,
			CompletedAt:    completedAt,
			ObservedAt:     activity,
		},
	}
}

func (api *StreamingAPI) rcActiveSessionInfos(userID string) []*ActiveSessionInfo {
	if api == nil || api.rcManager == nil {
		return nil
	}
	if !featureflags.On(claudeAILinkFlag) {
		return nil
	}
	api.rcManager.mu.Lock()
	entries := make([]*rcLinkEntry, 0, len(api.rcManager.byAW))
	for _, e := range api.rcManager.byAW {
		if e != nil && e.state != "" {
			cp := *e
			entries = append(entries, &cp)
		}
	}
	api.rcManager.mu.Unlock()
	var out []*ActiveSessionInfo
	for _, e := range entries {
		if info := api.rcManager.buildActiveSessionInfo(userID, e); info != nil {
			out = append(out, info)
		}
	}
	return out
}

func (api *StreamingAPI) rcSessionStatus(userID, awSessionID string) (*ActiveSessionInfo, bool) {
	if api == nil || api.rcManager == nil || !featureflags.On(claudeAILinkFlag) {
		return nil, false
	}
	e, ok := api.rcManager.lookupByAWSession(awSessionID)
	if !ok {
		return nil, false
	}
	info := api.rcManager.buildActiveSessionInfo(userID, e)
	if info == nil {
		return nil, false
	}
	return info, true
}

func (api *StreamingAPI) rcNoteSessionViewed(ctx context.Context, awSessionID string) {
	if api == nil || api.rcManager == nil || !featureflags.On(claudeAILinkFlag) {
		return
	}
	e, ok := api.rcManager.lookupByAWSession(awSessionID)
	if !ok || !e.isExternal || e.browser == nil {
		return
	}
	e.browser.NoteViewed(ctx)
}

func (api *StreamingAPI) rcHandleChatQuery(w http.ResponseWriter, r *http.Request, conversation ProductConversationRecord, input AgentProfileChatRequest) bool {
	if api == nil || api.rcManager == nil || !featureflags.On(claudeAILinkFlag) {
		return false
	}
	// Never intercept a Part 1 AgentWorks chat (it has its own local claude-ai-link state) or a turn
	// explicitly routed to a non-Claude engine (e.g. Codex/Gemini).
	if engine := strings.TrimSpace(input.Engine); engine != "" && !strings.EqualFold(engine, "claude-code") {
		return false
	}
	if claudeAILinkSavedSessionID(conversation.SessionID) != "" {
		return false
	}
	e, ok := api.rcManager.lookupByAWSession(conversation.SessionID)
	if !ok || !e.isExternal || e.browser == nil || !strings.HasPrefix(e.tab, "rc-") {
		return false
	}
	if len(input.PendingAttachments) > 0 || len(input.AgentContextRefs) > 0 || len(input.WorkflowContextRefs) > 0 || len(input.WorkflowContextPaths) > 0 || strings.TrimSpace(input.RequestedSkillID) != "" {
		log.Printf("[CREW_TEAM] event=rc_delivery_failed session=%s operation=owner_send reason=unsupported_attachment", conversation.SessionID)
		writeAgentProfileError(w, http.StatusBadRequest, "Send text only to this Claude session.")
		return true
	}
	queryID := uuid.NewString()
	browser := e.browser
	claudeSessionID := e.claudeSessionID
	projectID := e.projectID
	tab := e.tab
	err := browser.Send(r.Context(), queryID, input.Message, func(d rcDelivery) {
		api.rcManager.mu.Lock()
		if live := api.rcManager.byAW[conversation.SessionID]; live != nil {
			switch {
			case d.Waiting:
				live.state = apicontract.SidebarMacStateWaiting
			case d.Final != "" || d.State == "processed":
				live.state = apicontract.SidebarMacStateIdle
			case d.State == "processing":
				live.state = apicontract.SidebarMacStateWorking
			}
			live.updatedAt = time.Now().UTC()
		}
		api.rcManager.mu.Unlock()
		logOnChange("rc_owner_delivery|"+queryID+"|"+d.State, "[CREW_TEAM] event=rc_owner_delivery project=%s agent=%s session=%s submission=%s state=%s", projectID, tab, claudeSessionID, queryID, firstNonEmptyTrimmed(d.State, "sent"))
	})
	if err != nil {
		log.Printf("[CREW_TEAM] event=rc_delivery_failed session=%s operation=owner_send reason=unreachable", conversation.SessionID)
		writeAgentProfileError(w, http.StatusConflict, "Claude isn't reachable. Check the session on its computer.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(QueryResponse{
		QueryID:   queryID,
		SessionID: conversation.SessionID,
		Status:    "started",
		Message:   "Query processing started. Use polling API to get real-time updates.",
	})
	return true
}

func (api *StreamingAPI) rcHandleCancelTurn(w http.ResponseWriter, r *http.Request, awSessionID string) bool {
	if api == nil || api.rcManager == nil || !featureflags.On(claudeAILinkFlag) {
		return false
	}
	if claudeAILinkSavedSessionID(awSessionID) != "" {
		return false
	}
	e, ok := api.rcManager.lookupByAWSession(awSessionID)
	if !ok || !e.isExternal || e.browser == nil || !strings.HasPrefix(e.tab, "rc-") {
		return false
	}
	if !api.crewSessionCanControl(r, awSessionID) {
		log.Printf("[CREW_TEAM] event=rc_stop_refused session=%s reason=not_owner", awSessionID)
		http.Error(w, "Only this tab's owner can control it", http.StatusForbidden)
		return true
	}
	if err := e.browser.Stop(r.Context()); err != nil {
		log.Printf("[CREW_TEAM] event=rc_delivery_failed session=%s operation=owner_stop reason=unreachable", awSessionID)
		http.Error(w, "Claude isn't reachable. Check the session on its computer.", http.StatusConflict)
		return true
	}
	w.WriteHeader(http.StatusNoContent)
	return true
}
