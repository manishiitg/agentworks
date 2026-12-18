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
	"sort"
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

const (
	rcDiscoveryInterval = 15 * time.Second
	rcSSHCacheTTL       = 30 * time.Second
)

type rcProjectTarget struct {
	projectID     string
	workspacePath string
	diskFolder    string
	repo          string
	connectionID  string // empty for this Mac; SSH connection ID for a connected SSH machine (#8767)
	machineName   string
}

type rcSSHHostHint struct {
	connectionID string
	machineName  string
	folder       string
}

type rcSSHCacheEntry struct {
	fetchedAt            time.Time
	projects             []rcProjectTarget
	claudeSessionFolders map[string]string
}

type rcLinkEntry struct {
	accountID       string
	claudeSessionID string
	matchedBy       string // "session_id", "dir_repo_branch", "session_sources", "manual" or "new"
	isExternal      bool   // true when driven via /browser rather than local claude_sdk_bridge
	projectID       string
	connectionID    string // empty for this Mac; SSH connection ID when placed in an SSH machine project (#8767)
	machineName     string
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
	ConnectionID    string `json:"connection_id,omitempty"`
	MachineName     string `json:"machine_name,omitempty"`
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
	sshCache         map[string]rcSSHCacheEntry // connectionID -> cached SSH project/session discovery (#8767)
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
		sshCache:         map[string]rcSSHCacheEntry{},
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
			logOnChangeEvery("rc_status|"+entry.projectID+"|"+entry.tab, logOnChangeSteady, "[CREW_TEAM] event=rc_status project=%s agent=%s session=%s state=offline", entry.projectID, entry.tab, entry.claudeSessionID)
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

	projects, sessionHostByID, folderHostByPath := m.discoverAllProjects(ctx, userID, false)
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
			changed, needsYou := m.applyMatch(ctx, userID, accountID, match, projects, placeProjects, sessionHostByID, part1Keys, existingTabs)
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
			reconciled = append(reconciled, m.buildReconciledRow(userID, accountID, s, byID[s.ID], placeProjects, sessionHostByID, folderHostByPath))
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
			logOnChangeEvery("rc_status|"+entry.projectID+"|"+entry.tab, logOnChangeSteady, "[CREW_TEAM] event=rc_status project=%s agent=%s session=%s state=offline", entry.projectID, entry.tab, entry.claudeSessionID)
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

// discoverAllProjects returns owned Crew projects on this Mac plus all reachable connected SSH machines (#8767),
// along with on-machine Claude session ID hints and unique folder-to-machine hints for host attribution.
func (m *rcDiscoveryManager) discoverAllProjects(
	ctx context.Context,
	userID string,
	forceSSH bool,
) ([]rcProjectTarget, map[string]rcSSHHostHint, map[string]rcSSHHostHint) {
	localProjects := m.discoverLocalProjects(ctx, userID)
	sshProjects, sessionHosts, folderHosts := m.discoverSSHProjects(ctx, userID, forceSSH)
	all := make([]rcProjectTarget, 0, len(localProjects)+len(sshProjects))
	all = append(all, localProjects...)
	all = append(all, sshProjects...)
	return all, sessionHosts, folderHosts
}

func (m *rcDiscoveryManager) discoverSSHProjects(
	ctx context.Context,
	userID string,
	force bool,
) ([]rcProjectTarget, map[string]rcSSHHostHint, map[string]rcSSHHostHint) {
	sessionHosts := map[string]rcSSHHostHint{}
	folderHosts := map[string]rcSSHHostHint{}
	if m == nil || m.api == nil || !IsLocalMode() || IsMultiUserMode() {
		return nil, sessionHosts, folderHosts
	}
	records, err := readDesktopConnections(userID)
	if err != nil {
		return nil, sessionHosts, folderHosts
	}
	var sshConns []desktopConnection
	for _, c := range records {
		if c.Kind == desktopConnectionKindSSH && strings.TrimSpace(c.ID) != "" {
			sshConns = append(sshConns, c)
		}
	}
	if len(sshConns) == 0 {
		return nil, sessionHosts, folderHosts
	}

	type connResult struct {
		connID   string
		name     string
		projects []rcProjectTarget
		sessions map[string]string
	}
	results := make([]connResult, len(sshConns))
	var wg sync.WaitGroup
	for i, c := range sshConns {
		wg.Add(1)
		go func(idx int, conn desktopConnection) {
			defer wg.Done()
			name := firstNonEmptyTrimmed(conn.Name, conn.ID)
			if !force {
				m.mu.Lock()
				cached, ok := m.sshCache[conn.ID]
				m.mu.Unlock()
				if ok && time.Since(cached.fetchedAt) < rcSSHCacheTTL {
					results[idx] = connResult{connID: conn.ID, name: name, projects: cached.projects, sessions: cached.claudeSessionFolders}
					return
				}
			}
			projs, sessFolders, ok := m.fetchSSHMachineSummary(ctx, userID, conn)
			if !ok {
				// Fall back to the Mac's cached project inventory for this SSH machine (e.g. older SSH binary
				// without /machine-chats, or temporary blip) so manual placement still sees known SSH projects.
				projs = cachedSSHInventoryTargets(userID, conn)
			}
			m.mu.Lock()
			if m.sshCache == nil {
				m.sshCache = map[string]rcSSHCacheEntry{}
			}
			m.sshCache[conn.ID] = rcSSHCacheEntry{
				fetchedAt:            time.Now(),
				projects:             projs,
				claudeSessionFolders: sessFolders,
			}
			m.mu.Unlock()
			results[idx] = connResult{connID: conn.ID, name: name, projects: projs, sessions: sessFolders}
		}(i, c)
	}
	wg.Wait()

	var out []rcProjectTarget
	folderConns := map[string]map[string]bool{}
	for _, res := range results {
		out = append(out, res.projects...)
		for _, p := range res.projects {
			if p.diskFolder != "" {
				if folderConns[p.diskFolder] == nil {
					folderConns[p.diskFolder] = map[string]bool{}
				}
				folderConns[p.diskFolder][res.connID] = true
				folderHosts[p.diskFolder] = rcSSHHostHint{connectionID: res.connID, machineName: res.name, folder: p.diskFolder}
			}
		}
		for nativeID, folder := range res.sessions {
			if nativeID == "" {
				continue
			}
			sessionHosts[nativeID] = rcSSHHostHint{
				connectionID: res.connID,
				machineName:  res.name,
				folder:       folder,
			}
			if folder != "" {
				if folderConns[folder] == nil {
					folderConns[folder] = map[string]bool{}
				}
				folderConns[folder][res.connID] = true
				folderHosts[folder] = rcSSHHostHint{connectionID: res.connID, machineName: res.name, folder: folder}
			}
		}
	}
	// Drop ambiguous folder->host hints when two different SSH machines share the same path.
	for folder, conns := range folderConns {
		if len(conns) > 1 {
			delete(folderHosts, folder)
		}
	}
	return out, sessionHosts, folderHosts
}

func (m *rcDiscoveryManager) fetchSSHMachineSummary(
	ctx context.Context,
	userID string,
	conn desktopConnection,
) ([]rcProjectTarget, map[string]string, bool) {
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(conn.Server, "/")+"/api/agent-profiles/work/machine-chats?summary_only=1", nil)
	if err != nil {
		return nil, nil, false
	}
	resp, err := desktopServerDo(desktopHTTPClient(), userID, conn, req)
	if err != nil {
		return nil, nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, false
	}
	var body machineChatsScanResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, nil, false
	}
	machineName := firstNonEmptyTrimmed(conn.Name, conn.ID)
	out := make([]rcProjectTarget, 0, len(body.ExistingProjects))
	for _, p := range body.ExistingProjects {
		if strings.TrimSpace(p.ID) == "" {
			continue
		}
		out = append(out, rcProjectTarget{
			projectID:     p.ID,
			workspacePath: "Crew/rc-ssh/" + conn.ID + "/" + p.ID,
			diskFolder:    strings.TrimSpace(p.Folder),
			repo:          strings.TrimSpace(p.Repo),
			connectionID:  conn.ID,
			machineName:   machineName,
		})
	}
	return out, body.ClaudeSessionFolders, true
}

func cachedSSHInventoryTargets(userID string, conn desktopConnection) []rcProjectTarget {
	machineName := firstNonEmptyTrimmed(conn.Name, conn.ID)
	desktopInventoryCacheMu.Lock()
	defer desktopInventoryCacheMu.Unlock()
	for k, entry := range desktopInventoryCache {
		if !strings.Contains(k, conn.ID) || len(entry.projects) == 0 {
			continue
		}
		var out []rcProjectTarget
		for _, p := range entry.projects {
			if p.Kind != "crew" || p.ID == "" {
				continue
			}
			if p.OwnedByCaller != nil && !*p.OwnedByCaller {
				continue
			}
			out = append(out, rcProjectTarget{
				projectID:     p.ID,
				workspacePath: "Crew/rc-ssh/" + conn.ID + "/" + p.ID,
				connectionID:  conn.ID,
				machineName:   machineName,
			})
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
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
			ID:           p.projectID,
			Folder:       p.diskFolder,
			Repo:         p.repo,
			ConnectionID: p.connectionID,
			MachineName:  p.machineName,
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

func rcSessionHostHint(s rcSession, sessionHostByID map[string]rcSSHHostHint) (string, string) {
	if len(sessionHostByID) == 0 {
		return "", ""
	}
	if h, ok := sessionHostByID[s.ID]; ok {
		return h.connectionID, h.machineName
	}
	if trimmed := strings.TrimPrefix(strings.TrimPrefix(s.ID, "cse_"), "session_"); trimmed != s.ID {
		if h, ok := sessionHostByID[trimmed]; ok {
			return h.connectionID, h.machineName
		}
	}
	return "", ""
}

func placeRCSessionProjectTarget(
	userID string,
	s rcSession,
	state apicontract.SidebarMacStateValue,
	placeProjects []claudePlaceProject,
	sessionHostByID map[string]rcSSHHostHint,
) claudePlaceProject {
	updatedAt := parseRCSessionTime(s.UpdatedAt)
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	hostConnID, _ := rcSessionHostHint(s, sessionHostByID)
	target, _ := placeClaudeSessionTarget(userID, claudeSessionRow{
		SessionID:        s.ID,
		Title:            s.Title,
		Status:           s.Status,
		Active:           state == apicontract.SidebarMacStateWorking || state == apicontract.SidebarMacStateWaiting,
		UpdatedAt:        updatedAt,
		Dir:              strings.TrimSpace(s.Checkout.Dir),
		Repo:             rcCheckoutRepo(s.Checkout),
		HostConnectionID: hostConnID,
	}, placeProjects)
	return target
}

func placeRCSessionProject(userID string, s rcSession, state apicontract.SidebarMacStateValue, placeProjects []claudePlaceProject) string {
	return placeRCSessionProjectTarget(userID, s, state, placeProjects, nil).ID
}

func (m *rcDiscoveryManager) buildReconciledRow(
	userID, accountID string,
	s rcSession,
	match rcMatch,
	placeProjects []claudePlaceProject,
	sessionHostByID map[string]rcSSHHostHint,
	folderHostByPath map[string]rcSSHHostHint,
) RCReconciledRow {
	linkKey := accountID + "\x00" + s.ID
	m.mu.Lock()
	entry := m.links[linkKey]
	m.mu.Unlock()

	tabKey, matchedBy, projectID, connID, machineName := "", "", "", "", ""
	if entry != nil {
		tabKey, matchedBy, projectID, connID, machineName = entry.conversationKey, entry.matchedBy, entry.projectID, entry.connectionID, entry.machineName
	} else {
		matchedBy = firstNonEmptyTrimmed(match.MatchedBy, "new")
		digest := sha256.Sum256([]byte(accountID + "\x00" + s.ID))
		tab := fmt.Sprintf("rc-%x", digest[:16])
		placed := placeRCSessionProjectTarget(userID, s, rcPresence(s), placeProjects, sessionHostByID)
		projectID, connID, machineName = placed.ID, placed.ConnectionID, placed.MachineName
		if projectID != "" && projectID != claudeSessionsFromClaudeCode {
			tabKey = projectID + codeChatSideMarker + tab
		} else {
			tabKey = tab
		}
	}
	surface := rcSessionSurface(s)
	hostConnID, hostName := connID, machineName
	if surface != "cloud" {
		if hostName == "" {
			hostConnID, hostName = rcSessionHostHint(s, sessionHostByID)
		}
		if hostName == "" && strings.TrimSpace(s.Checkout.Dir) != "" {
			if hint, ok := folderHostByPath[filepath.Clean(strings.TrimSpace(s.Checkout.Dir))]; ok {
				hostConnID, hostName = hint.connectionID, hint.machineName
			}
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
		ConnectionID:     connID,
		MachineName:      machineName,
		HostName:         hostName,
		HostConnectionID: hostConnID,
		EnvironmentKind:  strings.TrimSpace(s.EnvironmentKind),
		Origin:           strings.TrimSpace(s.Config.Origin),
		Surface:          surface,
		Source:           rcSourceClaudeCode,
	}
}

func (m *rcDiscoveryManager) applyMatch(
	ctx context.Context,
	userID, accountID string,
	match rcMatch,
	projects []rcProjectTarget,
	placeProjects []claudePlaceProject,
	sessionHostByID map[string]rcSSHHostHint,
	part1Keys map[string]bool,
	existingTabs map[string]ProductConversationRecord,
) (stateChanged bool, becameWaiting bool) {
	s := match.Session
	linkKey := accountID + "\x00" + s.ID

	findTarget := func(id, connID string) (rcProjectTarget, bool) {
		for _, proj := range projects {
			if proj.projectID == id && (connID == "" || proj.connectionID == connID) {
				return proj, true
			}
		}
		return rcProjectTarget{}, false
	}

	var projectID, connectionID, machineName, workspacePath, convKey, tab, effectiveMatchedBy string
	if strings.Contains(match.Key, codeChatSideMarker) {
		p, t, _ := strings.Cut(match.Key, codeChatSideMarker)
		projectID, tab, convKey = p, t, match.Key
		if proj, ok := findTarget(projectID, ""); ok {
			workspacePath, connectionID, machineName = proj.workspacePath, proj.connectionID, proj.machineName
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

		manual := hasPersisted && persisted.MatchedBy == rcMatchedByManual && persisted.ProjectID != ""
		switch {
		case manual:
			// The person's Add to project always wins over earlier or automatic placement.
			projectID, connectionID, machineName, effectiveMatchedBy = persisted.ProjectID, persisted.ConnectionID, persisted.MachineName, rcMatchedByManual
			if proj, ok := findTarget(persisted.ProjectID, persisted.ConnectionID); ok {
				workspacePath, connectionID, machineName = proj.workspacePath, proj.connectionID, proj.machineName
			} else if persisted.ConnectionID != "" {
				// Keep the saved SSH machine project placement even while the SSH machine is briefly offline (#8767).
				workspacePath = "Crew/rc-ssh/" + persisted.ConnectionID + "/" + persisted.ProjectID
			} else {
				// Keep the saved choice; show the row unplaced until that project is on this Mac again.
				logOnChange("rc_manual_missing|"+linkKey, "[CLAUDE_SYNC] event=manual_place_kept session=%s project=%s reason=project_not_on_mac", s.ID, persisted.ProjectID)
				projectID, effectiveMatchedBy = "", ""
			}
		case prev != nil && prev.projectID != "" && prev.projectID != claudeSessionsFromClaudeCode:
			projectID, connectionID, machineName, workspacePath, effectiveMatchedBy = prev.projectID, prev.connectionID, prev.machineName, prev.workspacePath, prev.matchedBy
		case hasPersisted && persisted.ProjectID != "" && persisted.ProjectID != claudeSessionsFromClaudeCode:
			projectID, connectionID, machineName, effectiveMatchedBy = persisted.ProjectID, persisted.ConnectionID, persisted.MachineName, persisted.MatchedBy
			if proj, ok := findTarget(persisted.ProjectID, persisted.ConnectionID); ok {
				workspacePath, connectionID, machineName = proj.workspacePath, proj.connectionID, proj.machineName
			} else if persisted.ConnectionID != "" {
				workspacePath = "Crew/rc-ssh/" + persisted.ConnectionID + "/" + persisted.ProjectID
			}
		}
		if projectID == "" || (workspacePath == "" && projectID != claudeSessionsFromClaudeCode) {
			placed := placeRCSessionProjectTarget(userID, s, match.State, placeProjects, sessionHostByID)
			projectID, connectionID, machineName, workspacePath = placed.ID, placed.ConnectionID, placed.MachineName, ""
			if placed.ID != claudeSessionsFromClaudeCode {
				if proj, ok := findTarget(placed.ID, placed.ConnectionID); ok {
					workspacePath, connectionID, machineName = proj.workspacePath, proj.connectionID, proj.machineName
				}
			}
			effectiveMatchedBy = ""
			if s.RepoFrom != "" && placed.ID != claudeSessionsFromClaudeCode && strings.TrimSpace(s.Checkout.Dir) == "" {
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
		// Refresh Mac shared purposes roster for Mac Crew projects (never for SSH machine projects).
		if connectionID == "" {
			go m.api.refreshMacSharedPurposes(context.WithoutCancel(ctx), projectID)
		}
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
			connectionID:    connectionID,
			machineName:     machineName,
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
	entry.connectionID = connectionID
	entry.machineName = machineName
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
		if effectiveMatchedBy == rcMatchedByManual && (saved.ConversationKey != convKey || saved.ConnectionID != connectionID) {
			saved.ConversationKey, saved.Tab, saved.ConnectionID, saved.MachineName = convKey, tab, connectionID, machineName
			m.persisted[linkKey] = saved
			m.savePersistedLocked()
		}
	} else if saved.ConversationKey != convKey || saved.ConnectionID != connectionID {
		m.persisted[linkKey] = rcPersistedLink{
			AccountID:       accountID,
			ClaudeSessionID: s.ID,
			MatchedBy:       effectiveMatchedBy,
			ProjectID:       projectID,
			ConnectionID:    connectionID,
			MachineName:     machineName,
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
	logOnChangeEvery("rc_status|"+projectID+"|"+tab, logOnChangeSteady, "[CREW_TEAM] event=rc_status project=%s agent=%s session=%s state=%s", projectID, tab, s.ID, stateLabel)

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

// resolveSSHExternalConversation resolves a Mac-held claude.ai Remote Control tab that lives inside a connected SSH
// machine project (#8767, Decision 4A) so handleAgentProfileQuery can dispatch directly to rcHandleChatQuery without
// requiring a local Mac Crew project folder.
func (m *rcDiscoveryManager) resolveSSHExternalConversation(userID, convKey string) (ProductConversationRecord, bool) {
	if m == nil || strings.TrimSpace(convKey) == "" || !IsLocalMode() || IsMultiUserMode() {
		return ProductConversationRecord{}, false
	}
	if strings.TrimSpace(userID) == "" || userID != GetDefaultUserID() {
		return ProductConversationRecord{}, false
	}
	m.mu.Lock()
	e := m.byConvKey[convKey]
	if e == nil || !e.isExternal || e.connectionID == "" || e.awSessionID == "" {
		m.mu.Unlock()
		return ProductConversationRecord{}, false
	}
	rec := ProductConversationRecord{
		ProfileID:       crewProfileID,
		ConversationKey: e.conversationKey,
		WorkspacePath:   e.workspacePath,
		ResourceID:      e.projectID,
		SessionID:       e.awSessionID,
		Title:           e.title,
	}
	m.mu.Unlock()
	return rec, true
}

// sshProjectSideChats returns the Mac-held claude.ai Remote Control tabs placed into an SSH machine project so the
// Mac UI can display them right inside that SSH machine project (Decision 4A, #8767).
func (m *rcDiscoveryManager) sshProjectSideChats(userID, projectID, connectionID string) []AgentProfileSideChat {
	if m == nil || strings.TrimSpace(projectID) == "" || !IsLocalMode() || IsMultiUserMode() {
		return []AgentProfileSideChat{}
	}
	if strings.TrimSpace(userID) == "" || userID != GetDefaultUserID() {
		return []AgentProfileSideChat{}
	}
	m.mu.Lock()
	type snapshot struct {
		convKey, sessionID, title, projectID, connectionID string
	}
	var snaps []snapshot
	for _, e := range m.links {
		if e == nil || !e.isExternal || e.connectionID == "" || e.awSessionID == "" {
			continue
		}
		if e.projectID != projectID {
			continue
		}
		if connectionID != "" && e.connectionID != connectionID {
			continue
		}
		snaps = append(snaps, snapshot{
			convKey:      e.conversationKey,
			sessionID:    e.awSessionID,
			title:        firstNonEmptyTrimmed(e.title, "Claude chat"),
			projectID:    e.projectID,
			connectionID: e.connectionID,
		})
	}
	m.mu.Unlock()

	inTeam := false
	out := make([]AgentProfileSideChat, 0, len(snaps))
	for _, s := range snaps {
		out = append(out, AgentProfileSideChat{
			ConversationKey: s.convKey,
			SessionID:       s.sessionID,
			Name:            s.title,
			CanWrite:        true,
			Pinned:          true,
			Source:          rcSourceClaudeCode,
			Provider:        "claude-code",
			TeamNewInTeam:   &inTeam,
			WorkContext:     m.workContextFor(s.convKey),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ConversationKey < out[j].ConversationKey })
	return out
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
