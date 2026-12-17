package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Machine chat discovery and 1-click idempotent batch import (#8767).
// Runs locally on any Mac or connected SSH machine (called over the Mac's
// /api/connections/<id>/... proxy for SSH machines). Never copies Claude logins
// or tokens across hosts, and creates new projects private by default.

const (
	machineChatsDefaultWindowDays = 14
	machineChatsMaxWindowDays     = 90
	machineChatsMaxFolders        = 20
	machineChatsMaxChats          = 50
)

type machineChatItem struct {
	ID        string `json:"id"`
	NativeID  string `json:"native_id,omitempty"`
	Provider  string `json:"provider"`
	Account   string `json:"account"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updated_at"`
}

type machineChatFolder struct {
	Path            string            `json:"path"`
	Name            string            `json:"name"`
	ExistingProject bool              `json:"existing_project"`
	ProjectID       string            `json:"project_id,omitempty"`
	Repo            string            `json:"repo,omitempty"`
	AlreadyImported int               `json:"already_imported"`
	Chats           []machineChatItem `json:"chats"`
}

type machineExistingProject struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	WorkspacePath string `json:"workspace_path,omitempty"`
	Folder        string `json:"folder"`
	Repo          string `json:"repo,omitempty"`
}

type machineChatsScanResponse struct {
	WindowDays           int                      `json:"window_days"`
	TotalChats           int                      `json:"total_chats"`
	AlreadyImported      int                      `json:"already_imported"`
	Truncated            bool                     `json:"truncated,omitempty"`
	Folders              []machineChatFolder      `json:"folders"`
	ExistingProjects     []machineExistingProject `json:"existing_projects"`
	ClaudeSessionFolders map[string]string        `json:"claude_session_folders,omitempty"`
}

type machineChatImportFolderSpec struct {
	Path      string   `json:"path"`
	ProjectID string   `json:"project_id,omitempty"`
	ChatIDs   []string `json:"chat_ids,omitempty"`
}

type machineChatsImportRequest struct {
	Folders            []machineChatImportFolderSpec `json:"folders"`
	IncludeNewProjects *bool                         `json:"include_new_projects,omitempty"`
	ImportAll          bool                          `json:"import_all,omitempty"`
	WindowDays         int                           `json:"window_days,omitempty"`
}

type machineChatImportError struct {
	Folder string `json:"folder"`
	ChatID string `json:"chat_id,omitempty"`
	Title  string `json:"title,omitempty"`
	Reason string `json:"reason"`
}

type machineChatsImportResponse struct {
	CreatedProjects   int                      `json:"created_projects"`
	ImportedChats     int                      `json:"imported_chats"`
	SkippedDuplicates int                      `json:"skipped_duplicates"`
	ProjectIDs        []string                 `json:"project_ids"`
	Errors            []machineChatImportError `json:"errors"`
}

func clampMachineChatsWindowDays(days int) int {
	if days <= 0 {
		return machineChatsDefaultWindowDays
	}
	if days > machineChatsMaxWindowDays {
		return machineChatsMaxWindowDays
	}
	return days
}

func canonicalMachineFolder(folder string) string {
	clean := filepath.Clean(strings.TrimSpace(folder))
	if clean == "" || !filepath.IsAbs(clean) {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && filepath.IsAbs(resolved) {
		return filepath.Clean(resolved)
	}
	return clean
}

func machineHostnameLabel() string {
	if h, err := os.Hostname(); err == nil && strings.TrimSpace(h) != "" {
		return strings.TrimSpace(h)
	}
	return "local"
}

// discoverOwnedMachineProjects lists this host's own Crew projects and builds a set of native session keys already
// imported into any of them (both full native forks and recent-only copies such as Cursor CLI).
func (api *StreamingAPI) discoverOwnedMachineProjects(
	r *http.Request,
	userID string,
) (projects []machineExistingProject, byFolder map[string]machineExistingProject, importedByFolder map[string]map[string]bool) {
	byFolder = map[string]machineExistingProject{}
	importedByFolder = map[string]map[string]bool{}
	if api == nil || api.agentProfiles == nil {
		return nil, byFolder, importedByFolder
	}
	workProfile, err := api.agentProfiles.Resolve(crewProfileID, 0, userID)
	if err != nil {
		return nil, byFolder, importedByFolder
	}
	records, err := defaultProjectOwners().All()
	if err != nil {
		return nil, byFolder, importedByFolder
	}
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
		binding, bindErr := resolveCrewProjectBinding(r.Context(), userID, workProfile, projectID, "")
		if bindErr != nil || !binding.OwnedByCaller {
			continue
		}
		seen[projectID] = true
		disk := firstNonEmptyTrimmed(rec.LocalRoot, localProjectFolder(binding.Binding.WorkspacePath))
		canon := canonicalMachineFolder(disk)
		repo := ""
		if canon != "" {
			repo, _ = readGitCheckoutBranchAndRepo(canon)
		}
		name := firstNonEmptyTrimmed(binding.Binding.Title, filepath.Base(canon), projectID)
		proj := machineExistingProject{
			ID:            projectID,
			Name:          name,
			WorkspacePath: binding.Binding.WorkspacePath,
			Folder:        canon,
			Repo:          normalizeClaudeRepo(repo),
		}
		projects = append(projects, proj)
		if canon != "" {
			if _, exists := byFolder[canon]; !exists {
				byFolder[canon] = proj
			}
		}
		if r != nil {
			imported := importedByFolder[canon]
			if imported == nil {
				imported = map[string]bool{}
				importedByFolder[canon] = imported
			}
			for _, chat := range api.crewChats(r, userID, projectID, binding.Binding.WorkspacePath) {
				if chat.OwnerID != userID {
					continue
				}
				if _, side, ok := strings.Cut(chat.key, codeChatSideMarker); ok && strings.HasPrefix(side, "import-") {
					keyID := strings.TrimSuffix(strings.TrimPrefix(side, "import-"), "-recent")
					if keyID != "" {
						imported[keyID] = true
					}
					runtime, found, _ := ReadChatHistoryRuntimeForSession(userID, chat.SessionID, binding.Binding.WorkspacePath)
					if found && runtime != nil && runtime.AgentSessionHandle != nil && runtime.Provider != "cursor-cli" {
						h := runtime.AgentSessionHandle
						imported[localNativeSessionKey(localNativeSource{Provider: runtime.Provider, ConnectionID: h.ConnectionID}, h.Provider.NativeSessionID)] = true
					}
				}
			}
		}
	}
	return projects, byFolder, importedByFolder
}

// scanMachineNativeSessions discovers recent CLI conversations across Claude Code, Codex, and Cursor on this host
// within the cutoff window. Also returns a map of Claude native session IDs to their canonical folders for exact
// cross-machine disambiguation.
func scanMachineNativeSessions(
	ctx context.Context,
	sources []localNativeSource,
	existingFolders []string,
	cutoff time.Time,
) (sessions []localProjectNativeSession, claudeSessionFolders map[string]string, partial bool) {
	claudeSessionFolders = map[string]string{}
	seen := map[string]bool{}
	visited := 0
	discoveredFolders := map[string]bool{}
	for _, f := range existingFolders {
		if canon := canonicalMachineFolder(f); canon != "" {
			discoveredFolders[canon] = true
		}
	}
	var cursorSources []localNativeSource
	for _, source := range sources {
		if source.Provider == "cursor-cli" {
			cursorSources = append(cursorSources, source)
			continue
		}
		_ = filepath.WalkDir(source.Root, func(path string, entry fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				partial = true
				return fs.SkipAll
			}
			if err != nil {
				if !os.IsNotExist(err) {
					partial = true
				}
				return nil
			}
			visited++
			if visited > 20000 {
				partial = true
				return fs.SkipAll
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return nil
			}
			if entry.IsDir() {
				rel, _ := filepath.Rel(source.Root, path)
				if len(strings.Split(rel, string(filepath.Separator))) > 3 {
					return fs.SkipDir
				}
				return nil
			}
			if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".jsonl") {
				return nil
			}
			if source.Provider == "claude-code" && filepath.Dir(filepath.Dir(path)) != source.Root {
				return nil
			}
			if source.Provider == "codex-cli" && !strings.HasPrefix(entry.Name(), "rollout-") {
				return nil
			}
			// Fast pre-filter: skip files untouched well before the window (24h slack for timestamp drift).
			if info, statErr := entry.Info(); statErr == nil && info.ModTime().Before(cutoff.Add(-24*time.Hour)) {
				return nil
			}
			session, ok := localNativeSessionAt(path, "", source)
			if !ok {
				return nil
			}
			canon := canonicalMachineFolder(session.Folder)
			if canon == "" {
				return nil
			}
			session.Folder = canon
			if source.Provider == "claude-code" && session.NativeID != "" {
				claudeSessionFolders[session.NativeID] = canon
			}
			updatedAt, parseErr := time.Parse(time.RFC3339, session.UpdatedAt)
			if parseErr == nil && updatedAt.Before(cutoff) {
				return nil
			}
			if !seen[session.ID] {
				seen[session.ID] = true
				discoveredFolders[canon] = true
				sessions = append(sessions, session)
			}
			return nil
		})
	}
	// Cursor keeps chats keyed per folder; scan all known project folders and folders discovered above.
	for _, source := range cursorSources {
		for folder := range discoveredFolders {
			if ctx.Err() != nil {
				partial = true
				break
			}
			found, inc := listLocalCursorSessions(ctx, folder, source)
			partial = partial || inc
			for _, session := range found {
				session.Folder = folder
				updatedAt, parseErr := time.Parse(time.RFC3339, session.UpdatedAt)
				if parseErr == nil && updatedAt.Before(cutoff) {
					continue
				}
				if !seen[session.ID] {
					seen[session.ID] = true
					sessions = append(sessions, session)
				}
			}
		}
	}
	sessions = withoutAgentWorksFolders(sessions)
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].UpdatedAt > sessions[j].UpdatedAt })
	return sessions, claudeSessionFolders, partial
}

// buildMachineChatsScan groups discovered recent CLI sessions into existing projects vs new folders,
// skipping already-imported chats and capping at machineChatsMaxFolders / machineChatsMaxChats.
func buildMachineChatsScan(
	existingProjects []machineExistingProject,
	byFolder map[string]machineExistingProject,
	importedByFolder map[string]map[string]bool,
	sessions []localProjectNativeSession,
	claudeSessionFolders map[string]string,
	windowDays int,
) (machineChatsScanResponse, map[string][]localProjectNativeSession) {
	// Also count global imported keys across all projects so a session imported into any project is skipped.
	allImported := map[string]bool{}
	for _, set := range importedByFolder {
		for id := range set {
			allImported[id] = true
		}
	}

	type folderBucket struct {
		folder   machineChatFolder
		sessions []localProjectNativeSession
		latest   string
	}
	buckets := map[string]*folderBucket{}
	var order []string
	totalAlreadyImported := 0

	for _, s := range sessions {
		canon := canonicalMachineFolder(s.Folder)
		if canon == "" {
			continue
		}
		if allImported[s.ID] {
			totalAlreadyImported++
			if b := buckets[canon]; b != nil {
				b.folder.AlreadyImported++
			}
			continue
		}
		b := buckets[canon]
		if b == nil {
			existing, isExisting := byFolder[canon]
			name := filepath.Base(canon)
			projectID := ""
			repo := ""
			if isExisting {
				name = existing.Name
				projectID = existing.ID
				repo = existing.Repo
			} else if r, _ := readGitCheckoutBranchAndRepo(canon); r != "" {
				repo = normalizeClaudeRepo(r)
			}
			b = &folderBucket{
				folder: machineChatFolder{
					Path:            canon,
					Name:            name,
					ExistingProject: isExisting,
					ProjectID:       projectID,
					Repo:            repo,
					Chats:           []machineChatItem{},
				},
				latest: s.UpdatedAt,
			}
			buckets[canon] = b
			order = append(order, canon)
		}
		if s.UpdatedAt > b.latest {
			b.latest = s.UpdatedAt
		}
		b.sessions = append(b.sessions, s)
		b.folder.Chats = append(b.folder.Chats, machineChatItem{
			ID:        s.ID,
			NativeID:  s.NativeID,
			Provider:  s.Provider,
			Account:   s.Account,
			Title:     s.Title,
			UpdatedAt: s.UpdatedAt,
		})
	}

	// Count already-imported chats per folder bucket too.
	for _, s := range sessions {
		if !allImported[s.ID] {
			continue
		}
		canon := canonicalMachineFolder(s.Folder)
		if b := buckets[canon]; b != nil {
			// Avoid double counting if counted inline above; recount cleanly below.
			b.folder.AlreadyImported = 0
		}
	}
	for _, s := range sessions {
		if !allImported[s.ID] {
			continue
		}
		canon := canonicalMachineFolder(s.Folder)
		if b := buckets[canon]; b != nil {
			b.folder.AlreadyImported++
		}
	}

	// Sort existing projects first, then newest activity.
	sort.Slice(order, func(i, j int) bool {
		bi, bj := buckets[order[i]], buckets[order[j]]
		if bi.folder.ExistingProject != bj.folder.ExistingProject {
			return bi.folder.ExistingProject
		}
		return bi.latest > bj.latest
	})

	resp := machineChatsScanResponse{
		WindowDays:           windowDays,
		AlreadyImported:      totalAlreadyImported,
		Folders:              []machineChatFolder{},
		ExistingProjects:     existingProjects,
		ClaudeSessionFolders: claudeSessionFolders,
	}
	if resp.ExistingProjects == nil {
		resp.ExistingProjects = []machineExistingProject{}
	}
	sessionsByFolder := map[string][]localProjectNativeSession{}

	chatTotal := 0
	for _, path := range order {
		if len(resp.Folders) >= machineChatsMaxFolders || chatTotal >= machineChatsMaxChats {
			resp.Truncated = true
			break
		}
		b := buckets[path]
		remaining := machineChatsMaxChats - chatTotal
		if len(b.folder.Chats) > remaining {
			b.folder.Chats = b.folder.Chats[:remaining]
			b.sessions = b.sessions[:remaining]
			resp.Truncated = true
		}
		if len(b.folder.Chats) == 0 {
			continue
		}
		chatTotal += len(b.folder.Chats)
		resp.Folders = append(resp.Folders, b.folder)
		sessionsByFolder[path] = b.sessions
	}
	resp.TotalChats = chatTotal
	return resp, sessionsByFolder
}

func (api *StreamingAPI) handleMachineChats(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	if !localDesktopImportAllowed() {
		log.Printf("[MACHINE_IMPORT] event=scan_refused reason=local_desktop_required")
		externalError(w, http.StatusNotFound, "not_found", "Machine chat import is available on your own computer or connected SSH machine.")
		return
	}
	if status, message := projectCreationGate(claims, crewProfileID); status != 0 {
		log.Printf("[MACHINE_IMPORT] event=scan_refused reason=not_owner")
		externalError(w, status, "forbidden", message)
		return
	}
	if claims == nil || (claims.AccessToken != nil && claims.AccessToken.FileGuard != nil) {
		log.Printf("[MACHINE_IMPORT] event=scan_refused reason=not_owner")
		externalError(w, http.StatusForbidden, "insufficient_scope", "Use a connection with full access to your local conversations.")
		return
	}

	if r.Method == http.MethodPost {
		api.handleMachineChatsImport(w, r, claims)
		return
	}

	windowDays := machineChatsDefaultWindowDays
	if raw := strings.TrimSpace(r.URL.Query().Get("window_days")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			windowDays = clampMachineChatsWindowDays(parsed)
		}
	}
	summaryOnly := r.URL.Query().Get("summary_only") == "1" || r.URL.Query().Get("summary_only") == "true"

	existingProjects, byFolder, importedByFolder := api.discoverOwnedMachineProjects(r, claims.UserID)
	existingFolders := make([]string, 0, len(existingProjects))
	for _, p := range existingProjects {
		if p.Folder != "" {
			existingFolders = append(existingFolders, p.Folder)
		}
	}

	sources, err := api.localNativeSources(r.Context(), claims.UserID, "")
	if err != nil {
		log.Printf("[MACHINE_IMPORT] event=scan_failed reason=sources_unavailable")
		externalError(w, http.StatusServiceUnavailable, "sessions_unavailable", "Conversations on this machine could not be checked. Try again.")
		return
	}

	cutoff := time.Now().UTC().AddDate(0, 0, -windowDays)
	sessions, claudeSessionFolders, _ := scanMachineNativeSessions(r.Context(), sources, existingFolders, cutoff)

	if summaryOnly {
		if existingProjects == nil {
			existingProjects = []machineExistingProject{}
		}
		writeAgentProfileJSON(w, http.StatusOK, machineChatsScanResponse{
			WindowDays:           windowDays,
			Folders:              []machineChatFolder{},
			ExistingProjects:     existingProjects,
			ClaudeSessionFolders: claudeSessionFolders,
		})
		return
	}

	resp, _ := buildMachineChatsScan(existingProjects, byFolder, importedByFolder, sessions, claudeSessionFolders, windowDays)
	existingCount, newCount := 0, 0
	for _, f := range resp.Folders {
		if f.ExistingProject {
			existingCount++
		} else {
			newCount++
		}
	}
	logOnChange(
		"machine_import_scan|"+claims.UserID,
		"[MACHINE_IMPORT] event=scan machine=%s folders=%d existing_projects=%d new_folders=%d chats=%d window_days=%d",
		machineHostnameLabel(), len(resp.Folders), existingCount, newCount, resp.TotalChats, windowDays,
	)
	writeAgentProfileJSON(w, http.StatusOK, resp)
}

func (api *StreamingAPI) handleMachineChatsImport(w http.ResponseWriter, r *http.Request, claims *UserClaims) {
	var req machineChatsImportRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxAgentProfileRequestBytes)).Decode(&req); err != nil {
		log.Printf("[MACHINE_IMPORT] event=import_refused reason=invalid_body")
		externalError(w, http.StatusBadRequest, "invalid_request", "Choose folders to import from this machine.")
		return
	}
	includeNew := true
	if req.IncludeNewProjects != nil {
		includeNew = *req.IncludeNewProjects
	}
	windowDays := clampMachineChatsWindowDays(req.WindowDays)

	existingProjects, byFolder, importedByFolder := api.discoverOwnedMachineProjects(r, claims.UserID)
	existingByID := make(map[string]machineExistingProject, len(existingProjects))
	existingFolders := make([]string, 0, len(existingProjects))
	for _, p := range existingProjects {
		existingByID[p.ID] = p
		if p.Folder != "" {
			existingFolders = append(existingFolders, p.Folder)
		}
	}

	sources, err := api.localNativeSources(r.Context(), claims.UserID, "")
	if err != nil {
		log.Printf("[MACHINE_IMPORT] event=import_refused reason=sources_unavailable")
		externalError(w, http.StatusServiceUnavailable, "sessions_unavailable", "Conversations on this machine could not be checked. Try again.")
		return
	}

	cutoff := time.Now().UTC().AddDate(0, 0, -windowDays)
	allSessions, claudeSessionFolders, _ := scanMachineNativeSessions(r.Context(), sources, existingFolders, cutoff)
	scan, sessionsByFolder := buildMachineChatsScan(existingProjects, byFolder, importedByFolder, allSessions, claudeSessionFolders, windowDays)

	// Build folder import plan.
	targets := req.Folders
	if len(targets) == 0 && req.ImportAll {
		for _, f := range scan.Folders {
			if !f.ExistingProject && !includeNew {
				continue
			}
			targets = append(targets, machineChatImportFolderSpec{
				Path:      f.Path,
				ProjectID: f.ProjectID,
			})
		}
	}
	if len(targets) == 0 {
		writeAgentProfileJSON(w, http.StatusOK, machineChatsImportResponse{
			ProjectIDs: []string{},
			Errors:     []machineChatImportError{},
		})
		return
	}

	// Build a lookup of all sessions by canonical folder (including ones already imported, so re-running reports
	// skipped_duplicates cleanly even when a caller submits an already-imported folder path).
	allByFolder := map[string][]localProjectNativeSession{}
	for _, s := range allSessions {
		canon := canonicalMachineFolder(s.Folder)
		if canon != "" {
			allByFolder[canon] = append(allByFolder[canon], s)
		}
	}

	resp := machineChatsImportResponse{
		ProjectIDs: []string{},
		Errors:     []machineChatImportError{},
	}
	seenProjects := map[string]bool{}
	seenFolders := map[string]bool{}

	for _, spec := range targets {
		canon := canonicalMachineFolder(spec.Path)
		if canon == "" && strings.TrimSpace(spec.ProjectID) != "" {
			if existing, ok := existingByID[strings.TrimSpace(spec.ProjectID)]; ok {
				canon = existing.Folder
			}
		}
		if canon == "" || seenFolders[canon] {
			continue
		}
		seenFolders[canon] = true

		// Resolve or create the target project on this machine.
		projectID := ""
		if pid := strings.TrimSpace(spec.ProjectID); pid != "" {
			if _, ok := existingByID[pid]; ok {
				projectID = pid
			} else {
				log.Printf("[MACHINE_IMPORT] event=import_folder_refused folder=%q project=%s reason=project_not_found", filepath.Base(canon), pid)
				resp.Errors = append(resp.Errors, machineChatImportError{Folder: canon, Reason: "project_not_found"})
				continue
			}
		}
		if projectID == "" {
			if existing, ok := byFolder[canon]; ok {
				projectID = existing.ID
			}
		}
		if projectID == "" {
			if existing, ok := api.existingProjectInFolder(r.Context(), claims, crewProfileID, canon); ok {
				if id, _ := existing["id"].(string); id != "" {
					projectID = id
				}
			}
		}
		if projectID == "" {
			if !includeNew {
				continue
			}
			validated, valErr := validateNewLocalCrewRoot(canon)
			if valErr != nil {
				log.Printf("[MACHINE_IMPORT] event=import_folder_refused folder=%q reason=invalid_folder", filepath.Base(canon))
				resp.Errors = append(resp.Errors, machineChatImportError{Folder: canon, Reason: valErr.Error()})
				continue
			}
			createSpec := crewSpec{
				Name:     startProjectName("", validated, ""),
				RootPath: validated,
			}
			createdID, createErr := api.createWorkspaceFromSpec(r.Context(), claims, crewProfileID, createSpec, false)
			if createErr != nil && createdID == "" {
				log.Printf("[MACHINE_IMPORT] event=import_folder_failed folder=%q reason=create_failed", filepath.Base(validated))
				resp.Errors = append(resp.Errors, machineChatImportError{Folder: validated, Reason: externalCrewCreateError(createdID, createErr)})
				continue
			}
			projectID = createdID
			resp.CreatedProjects++
		}

		if !seenProjects[projectID] {
			seenProjects[projectID] = true
			resp.ProjectIDs = append(resp.ProjectIDs, projectID)
		}

		crew, _, _, ok := api.externalCrewResolve(r.Context(), claims, projectID)
		if !ok || crew.OwnerID != claims.UserID {
			resp.Errors = append(resp.Errors, machineChatImportError{Folder: canon, Reason: "not_owner"})
			continue
		}
		roots, bound, rootErr := localCrewRoots(crew.Binding.WorkspacePath)
		if rootErr != nil || !bound {
			resp.Errors = append(resp.Errors, machineChatImportError{Folder: canon, Reason: "no_local_folder"})
			continue
		}

		// Choose chats to import for this folder.
		candidates := sessionsByFolder[canon]
		if len(candidates) == 0 && len(allByFolder[canon]) > 0 {
			// All chats in this folder were already imported in an earlier run.
			candidates = allByFolder[canon]
		}
		filterIDs := map[string]bool{}
		for _, cid := range spec.ChatIDs {
			if trimmed := strings.TrimSpace(cid); trimmed != "" {
				filterIDs[trimmed] = true
			}
		}

		for _, chat := range candidates {
			if len(filterIDs) > 0 && !filterIDs[chat.ID] {
				continue
			}
			// Cursor CLI chats only support recent-only copy (#6722); fall back to recent-only when native copy is unavailable.
			recentOnly := chat.Provider == "cursor-cli" || localNativeCopyUnavailable(chat, roots.Private) != ""
			_, already, status, _, errMsg := api.importLocalNativeSession(r, crew, roots, projectID, canon, chat, recentOnly)
			if status != http.StatusOK {
				resp.Errors = append(resp.Errors, machineChatImportError{
					Folder: canon,
					ChatID: chat.ID,
					Title:  chat.Title,
					Reason: firstNonEmptyTrimmed(errMsg, "import_failed"),
				})
				continue
			}
			if already {
				resp.SkippedDuplicates++
			} else {
				resp.ImportedChats++
			}
		}
		publishCrewPanelChanged(projectID)
	}

	log.Printf(
		"[MACHINE_IMPORT] event=import_done machine=%s created_projects=%d imported=%d skipped=%d failed=%d",
		machineHostnameLabel(), resp.CreatedProjects, resp.ImportedChats, resp.SkippedDuplicates, len(resp.Errors),
	)
	writeAgentProfileJSON(w, http.StatusOK, resp)
}

// resolveSSHConnectionByNameOrID finds a saved SSH desktop connection owned by userID by ID or case-insensitive name.
func resolveSSHConnectionByNameOrID(userID, query string) (desktopConnection, bool) {
	q := strings.TrimSpace(query)
	if q == "" {
		return desktopConnection{}, false
	}
	records, err := readDesktopConnections(userID)
	if err != nil {
		return desktopConnection{}, false
	}
	for _, c := range records {
		if c.Kind != desktopConnectionKindSSH {
			continue
		}
		if c.ID == q {
			return c, true
		}
	}
	lower := strings.ToLower(q)
	for _, c := range records {
		if c.Kind != desktopConnectionKindSSH {
			continue
		}
		if strings.ToLower(strings.TrimSpace(c.Name)) == lower {
			return c, true
		}
	}
	return desktopConnection{}, false
}

// proxyMachineChatsRequest forwards a machine-chats scan or import request from the Mac to a named SSH machine over
// its authenticated tunnel. Used for chat tool parity (#8767).
func (api *StreamingAPI) proxyMachineChatsRequest(
	ctx context.Context,
	userID, machineQuery, method string,
	query string,
	payload any,
) (int, []byte, string) {
	conn, ok := resolveSSHConnectionByNameOrID(userID, machineQuery)
	if !ok {
		log.Printf("[MACHINE_IMPORT] event=proxy_refused machine=%q reason=project_not_found", machineQuery)
		return http.StatusNotFound, nil, fmt.Sprintf("No connected SSH machine named %q was found.", machineQuery)
	}
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return http.StatusBadRequest, nil, "Invalid import request."
		}
		bodyReader = bytes.NewReader(raw)
	}
	path := "/api/agent-profiles/work/machine-chats"
	if query != "" {
		path += "?" + query
	}
	reqCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, strings.TrimRight(conn.Server, "/")+path, bodyReader)
	if err != nil {
		return http.StatusBadGateway, nil, fmt.Sprintf("%s is offline — reconnect it to check for chats.", firstNonEmptyTrimmed(conn.Name, conn.ID))
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := desktopServerDo(desktopHTTPClient(), userID, conn, req)
	if err != nil {
		reason := "machine_offline"
		if errors.Is(err, errSSHConnectionNotReady) {
			reason = "machine_offline"
		}
		log.Printf("[MACHINE_IMPORT] event=proxy_refused machine=%s reason=%s", conn.ID, reason)
		return http.StatusServiceUnavailable, nil, fmt.Sprintf("%s is offline — reconnect it to check for chats.", firstNonEmptyTrimmed(conn.Name, conn.ID))
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && method == http.MethodPost {
		// New projects may have been created on the SSH machine: drop its cached inventory immediately.
		desktopInventoryCacheMu.Lock()
		for k := range desktopInventoryCache {
			if strings.Contains(k, "|"+conn.ID) || strings.HasPrefix(k, conn.ID+"|") {
				delete(desktopInventoryCache, k)
			}
		}
		desktopInventoryCacheMu.Unlock()
	}
	return resp.StatusCode, data, ""
}

// machineChatsAction backs chat/MCP tool parity (#8767):
//   - machine_chats_scan: list unimported recent CLI chats on this machine or a named SSH machine
//   - machine_chats_import: idempotently import chats (and create new projects if requested) on this machine or a named SSH machine
//   - claude_sessions: list live Claude Code Remote Control sessions on this Mac
//   - place_claude_session: place a live Claude Code session into an owned Mac or SSH machine project
func machineChatsAction(api *StreamingAPI, w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if claims == nil {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in to manage machine chats.")
		return
	}
	action := externalArg(args, "action")
	switch action {
	case "claude_sessions":
		req := r.Clone(r.Context())
		req.Method = http.MethodGet
		u := *r.URL
		u.Path = "/api/agent-profiles/work/claude-sessions"
		u.RawQuery = ""
		req.URL = &u
		api.handleClaudeSessions(w, req)
		return
	case "place_claude_session":
		sessionID := externalArg(args, "session_id")
		projectID := firstNonEmptyTrimmed(externalArg(args, "project_id"), externalArg(args, "target_project"), externalArg(args, "crew_id"))
		connID := externalArg(args, "connection_id")
		if connID == "" {
			if machine := externalArg(args, "machine"); machine != "" {
				if conn, ok := resolveSSHConnectionByNameOrID(claims.UserID, machine); ok {
					connID = conn.ID
				} else {
					externalError(w, http.StatusNotFound, "not_found", fmt.Sprintf("No connected SSH machine named %q was found.", machine))
					return
				}
			}
		}
		status, body := scheduleHandler(r, api.handleClaudeSessions, http.MethodPost, "/api/agent-profiles/work/claude-sessions", nil, nil, map[string]any{
			"session_id":    sessionID,
			"project_id":    projectID,
			"connection_id": connID,
		})
		externalScheduleRespond(w, status, body)
		return
	case "machine_chats_scan":
		machine := externalArg(args, "machine")
		if machine != "" && !strings.EqualFold(machine, "local") && !strings.EqualFold(machine, "this mac") {
			status, data, errMsg := api.proxyMachineChatsRequest(r.Context(), claims.UserID, machine, http.MethodGet, "", nil)
			if errMsg != "" {
				externalError(w, status, "machine_offline", errMsg)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(data)
			return
		}
		req := r.Clone(r.Context())
		req.Method = http.MethodGet
		u := *r.URL
		u.Path = "/api/agent-profiles/work/machine-chats"
		u.RawQuery = ""
		req.URL = &u
		api.handleMachineChats(w, req)
		return
	case "machine_chats_import":
		payload := map[string]any{
			"import_all":           true,
			"include_new_projects": true,
		}
		if inc, ok := args["include_new_projects"].(bool); ok {
			payload["include_new_projects"] = inc
		}
		if rawFolders, ok := args["folders"].([]any); ok && len(rawFolders) > 0 {
			specs := make([]map[string]any, 0, len(rawFolders))
			for _, item := range rawFolders {
				switch v := item.(type) {
				case string:
					if trimmed := strings.TrimSpace(v); trimmed != "" {
						specs = append(specs, map[string]any{"path": trimmed})
					}
				case map[string]any:
					specs = append(specs, v)
				}
			}
			if len(specs) > 0 {
				payload["folders"] = specs
				payload["import_all"] = false
			}
		}
		machine := externalArg(args, "machine")
		if machine != "" && !strings.EqualFold(machine, "local") && !strings.EqualFold(machine, "this mac") {
			status, data, errMsg := api.proxyMachineChatsRequest(r.Context(), claims.UserID, machine, http.MethodPost, "", payload)
			if errMsg != "" {
				externalError(w, status, "machine_offline", errMsg)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(data)
			return
		}
		status, body := scheduleHandler(r, api.handleMachineChats, http.MethodPost, "/api/agent-profiles/work/machine-chats", nil, nil, payload)
		externalScheduleRespond(w, status, body)
		return
	default:
		externalFailure(w, fmt.Errorf("unknown machine chats action"))
	}
}
