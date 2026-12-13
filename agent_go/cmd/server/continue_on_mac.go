package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Continue on this Mac (#6721 v4, part 2): from an online agent's chat, bring its branch back to the Mac checkout
// (or a new sibling worktree when the Mac checkout has uncommitted changes; never stash or switch over them),
// append its messages since the move to the Mac chat with its note, and copy other files it wrote into from-online/.
// The online agent stops when work comes back; its chat stays readable.

type continueOnlineMetaRepo struct {
	Name     string `json:"name"`
	Remote   string `json:"remote,omitempty"`
	Branch   string `json:"branch"`
	Checkout string `json:"checkout,omitempty"`
}

type continueOnlineServerMeta struct {
	MacProject       string                   `json:"mac_project,omitempty"`
	SourceKey        string                   `json:"source_key,omitempty"`
	SourceName       string                   `json:"source_name,omitempty"`
	OnlineProject    string                   `json:"online_project"`
	ChatID           string                   `json:"chat_id"`
	HistoryBaseCount int                      `json:"history_base_count"`
	Branches         []continueOnlineMetaRepo `json:"branches,omitempty"`
	MovedAt          string                   `json:"moved_at"`
	StoppedAt        string                   `json:"stopped_at,omitempty"`
}

type continueToMacBranch struct {
	Name           string `json:"name"`
	Remote         string `json:"remote,omitempty"`
	Branch         string `json:"branch"`
	CommitsAhead   int    `json:"commits_ahead,omitempty"`
	LocalCheckout  string `json:"local_checkout,omitempty"`
	DirtyCount     int    `json:"dirty_count,omitempty"`
	WorktreeNeeded bool   `json:"worktree_needed,omitempty"`
	WorktreePath   string `json:"worktree_path,omitempty"`
	WorktreeName   string `json:"worktree_name,omitempty"`
	AppliedTo      string `json:"applied_to,omitempty"`
}

type continueToMacFile struct {
	Rel           string `json:"rel"`
	Size          int64  `json:"size"`
	ContentBase64 string `json:"content_base64,omitempty"`
}

type continueToMacPayload struct {
	SourceRuntime     *agentRequirements        `json:"source_runtime,omitempty"`
	CompanySkills     []string                  `json:"source_company_skills,omitempty"`
	Destination       *returnDestinationReport  `json:"destination_check,omitempty"`
	OnlineProject     string                    `json:"online_project"`
	OnlineProjectName string                    `json:"online_project_name"`
	ChatID            string                    `json:"chat_id"`
	AgentName         string                    `json:"agent_name"`
	MacProject        string                    `json:"mac_project,omitempty"`
	SourceKey         string                    `json:"source_key,omitempty"`
	MacChatName       string                    `json:"mac_chat_name,omitempty"`
	MessageCount      int                       `json:"message_count"`
	Note              string                    `json:"note,omitempty"`
	Branches          []continueToMacBranch     `json:"branches"`
	Files             []continueToMacFile       `json:"files"`
	Messages          []llmtypes.MessageContent `json:"messages,omitempty"`
	Running           bool                      `json:"running,omitempty"`
	Stopped           bool                      `json:"stopped,omitempty"`
	WorktreeNeeded    bool                      `json:"worktree_needed,omitempty"`
	WrittenFiles      []string                  `json:"written_files,omitempty"`
	Warnings          []string                  `json:"warnings,omitempty"`
}

func continueOnlineMetaPath(privateRoot, chatID string) string {
	safe := strings.ReplaceAll(strings.TrimSpace(chatID), "/", "_")
	if privateRoot == "" || safe == "" {
		return ""
	}
	return filepath.Join(privateRoot, "continue-online", safe+".json")
}

func saveContinueOnlineMeta(privateRoot string, meta continueOnlineServerMeta) {
	path := continueOnlineMetaPath(privateRoot, meta.ChatID)
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(path, data, 0o600)
}

func loadContinueOnlineMeta(privateRoot, chatID string) *continueOnlineServerMeta {
	path := continueOnlineMetaPath(privateRoot, chatID)
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var meta continueOnlineServerMeta
	if json.Unmarshal(data, &meta) != nil {
		return nil
	}
	return &meta
}

// handleContinueToMac is GET/POST /crew-teams/{team}/continue-to-mac on the server.
// GET previews what will come back to the Mac; POST stops the online agent and exports messages, branches and files.
func (api *StreamingAPI) handleContinueToMac(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	team := mux.Vars(r)["project"]
	if IsLocalMode() {
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_server_refused team=%s reason=server_only", team)
		externalError(w, 409, "server_only", "The online agent runs on the server; this Mac asks there.")
		return
	}
	if !crewTeamClaims(claims, team, true) {
		actor := ""
		if claims != nil {
			actor = logUsernameForUserID(claims.UserID)
		}
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_server_refused team=%s actor=%s reason=team_forbidden", team, actor)
		externalError(w, 403, "team_forbidden", "Use your own account for this.")
		return
	}
	actor := logUsernameForUserID(claims.UserID)
	var project, chatID string
	if r.Method == http.MethodGet {
		project = strings.TrimSpace(r.URL.Query().Get("project"))
		chatID = strings.TrimSpace(r.URL.Query().Get("chat_id"))
	} else {
		var in struct {
			ProjectID string `json:"project_id"`
			ChatID    string `json:"chat_id"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in) != nil {
			log.Printf("[CONTINUE_ONLINE] event=back_to_mac_server_refused team=%s actor=%s reason=invalid_arguments", team, actor)
			externalError(w, 400, "invalid_arguments", "Send project_id and chat_id.")
			return
		}
		project, chatID = strings.TrimSpace(in.ProjectID), strings.TrimSpace(in.ChatID)
	}
	if project == "" || chatID == "" {
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_server_refused team=%s actor=%s project=%s chat=%s reason=missing_arguments", team, actor, project, chatID)
		externalError(w, 400, "invalid_arguments", "Send project and chat_id.")
		return
	}
	t, err := readCrewTeam(team)
	if err != nil || !t.On || !t.member(claims.UserID) || !t.hasProject(project) {
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_server_refused team=%s actor=%s project=%s chat=%s reason=project_not_in_team", team, actor, project, chatID)
		externalError(w, 404, "project_not_in_team", "That online project isn't used by this Team now.")
		return
	}
	ctx := context.WithValue(r.Context(), UserContextKey, claims)
	key := project + codeChatSideMarker + chatID
	doc, err := defaultProductConversationRegistryStore().loadDocument(ctx, productConversationRegistryPath(claims.UserID))
	if err != nil {
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_server_failed team=%s actor=%s project=%s chat=%s reason=%q", team, actor, project, chatID, err)
		externalError(w, 500, "continue_on_mac_failed", "The online agent's chat could not be read.")
		return
	}
	entryKey := productConversationRegistryEntryKey(crewProfileID, key)
	record, ok := doc.Entries[entryKey]
	if !ok || record.ConversationKey != key {
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_server_refused team=%s actor=%s project=%s chat=%s reason=chat_not_found", team, actor, project, chatID)
		externalError(w, 404, "chat_not_found", "That online agent is not one of yours in this project.")
		return
	}
	roots, found, err := crewStorageRoots(record.WorkspacePath)
	if err != nil || !found {
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_server_failed team=%s actor=%s project=%s chat=%s reason=roots_not_found", team, actor, project, chatID)
		externalError(w, 500, "continue_on_mac_failed", "The online project's files could not be read.")
		return
	}
	meta := loadContinueOnlineMeta(roots.Private, chatID)
	baseCount := 0
	sourceKey := strings.TrimSpace(doc.Agents[entryKey].ForkedFrom)
	macProject := ""
	if meta != nil {
		baseCount = meta.HistoryBaseCount
		if meta.SourceKey != "" {
			sourceKey = meta.SourceKey
		}
		macProject = meta.MacProject
	}
	var fullHistory []llmtypes.MessageContent
	if data, readErr := ReadChatHistoryConversation(claims.UserID, record.SessionID, record.WorkspacePath); readErr == nil {
		var saved struct {
			UserID  string                    `json:"user_id"`
			History []llmtypes.MessageContent `json:"conversation_history"`
		}
		if json.Unmarshal(data, &saved) == nil && saved.UserID == claims.UserID {
			fullHistory = saved.History
		}
	}
	if baseCount < 0 || baseCount > len(fullHistory) {
		baseCount = 0
	}
	newMessages := fullHistory[baseCount:]
	msgCount, note := continueToMacSummarizeMessages(newMessages)
	branches := continueToMacCollectBranches(roots.Files, meta)
	includeBytes := r.Method == http.MethodPost
	files := continueToMacCollectFiles(newMessages, roots, includeBytes)

	out := continueToMacPayload{
		OnlineProject:     project,
		OnlineProjectName: continueOnlineProjectName(ctx, record.WorkspacePath, roots),
		ChatID:            chatID,
		AgentName:         firstNonEmptyTrimmed(record.Title, "Online agent"),
		MacProject:        macProject,
		SourceKey:         sourceKey,
		MessageCount:      msgCount,
		Note:              note,
		Branches:          branches,
		Files:             files,
		Running:           api.sessionStartedBy(record.SessionID, claims.UserID),
		Stopped:           meta != nil && meta.StoppedAt != "",
	}
	if r.Method == http.MethodGet && crewTeamClaims(claims, project, false) {
		needs := requirementsFromChat(record)
		out.SourceRuntime = &needs
		for _, name := range needs.selected {
			if slug, ok := companySkillSlug(name); ok && slug != "" {
				out.CompanySkills = append(out.CompanySkills, "company:"+slug)
			}
		}
	}
	if r.Method == http.MethodPost {
		// Owner decision (9 Dec, #6721): the online agent stops when work comes back; its chat stays readable.
		if api.sessionStartedBy(record.SessionID, claims.UserID) {
			stop := func(w2 http.ResponseWriter, r2 *http.Request) {
				r2.Header.Set("X-Session-ID", record.SessionID)
				api.handleStopSession(w2, r2)
			}
			_, _ = scheduleHandler(r.WithContext(ctx), stop, http.MethodPost, "/api/session/stop", nil, nil, map[string]any{})
		}
		now := time.Now().UTC().Format(time.RFC3339)
		if meta == nil {
			meta = &continueOnlineServerMeta{
				MacProject:       macProject,
				SourceKey:        sourceKey,
				OnlineProject:    project,
				ChatID:           chatID,
				HistoryBaseCount: baseCount,
				MovedAt:          now,
			}
		}
		meta.StoppedAt = now
		saveContinueOnlineMeta(roots.Private, *meta)
		out.Stopped = true
		// Cap exported messages to continueOnlineHistoryLimit.
		exported := newMessages
		for len(exported) > 1 {
			data, _ := json.Marshal(exported)
			if len(data) <= continueOnlineHistoryLimit {
				break
			}
			exported = exported[len(exported)/4:]
		}
		out.Messages = exported
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_server_exported team=%s actor=%s project=%s chat=%s messages=%d branches=%d files=%d stopped=true", team, actor, project, chatID, msgCount, len(branches), len(files))
	} else {
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_server_checked team=%s actor=%s project=%s chat=%s messages=%d branches=%d files=%d stopped=%t", team, actor, project, chatID, msgCount, len(branches), len(files), out.Stopped)
	}
	externalJSON(w, out)
}

func continueToMacSummarizeMessages(history []llmtypes.MessageContent) (int, string) {
	count := 0
	lastAI := ""
	for _, msg := range history {
		role := string(msg.Role)
		if role != "human" && role != "user" && role != "ai" && role != "assistant" {
			continue
		}
		var text strings.Builder
		for _, part := range msg.Parts {
			if tc, ok := part.(llmtypes.TextContent); ok && strings.TrimSpace(tc.Text) != "" {
				if text.Len() > 0 {
					text.WriteString("\n")
				}
				text.WriteString(strings.TrimSpace(tc.Text))
			}
		}
		if text.Len() == 0 {
			continue
		}
		count++
		if role == "ai" || role == "assistant" {
			lastAI = text.String()
		}
	}
	if runes := []rune(lastAI); len(runes) > 600 {
		lastAI = strings.TrimSpace(string(runes[:600])) + "…"
	}
	return count, lastAI
}

func continueToMacCollectBranches(filesRoot string, meta *continueOnlineServerMeta) []continueToMacBranch {
	seen := map[string]bool{}
	out := []continueToMacBranch{}
	inspectDir := func(dir, fallbackName, fallbackRemote, fallbackBranch string) {
		top := continueOnlineGit(dir, "rev-parse", "--show-toplevel")
		if top == "" {
			if fallbackName != "" && fallbackBranch != "" && !seen[fallbackName] {
				seen[fallbackName] = true
				out = append(out, continueToMacBranch{Name: fallbackName, Remote: fallbackRemote, Branch: fallbackBranch})
			}
			return
		}
		if seen[top] {
			return
		}
		seen[top] = true
		origin := continueOnlineGit(top, "remote", "get-url", "origin")
		remote := firstNonEmptyTrimmed(continueOnlineRemoteName(origin), fallbackRemote)
		name := fallbackName
		if name == "" {
			name = strings.TrimSuffix(filepath.Base(continueOnlineHTTPS(origin)), ".git")
			if name == "" || name == "." {
				name = filepath.Base(top)
			}
		}
		branch := continueOnlineGit(top, "rev-parse", "--abbrev-ref", "HEAD")
		if branch == "" || branch == "HEAD" {
			branch = fallbackBranch
		}
		if branch == "" {
			return
		}
		commits := 0
		if base := continueOnlineGit(top, "merge-base", "HEAD", "origin/main"); base != "" {
			_, _ = fmt.Sscan(continueOnlineGit(top, "rev-list", "--count", base+"..HEAD"), &commits)
		}
		out = append(out, continueToMacBranch{Name: name, Remote: remote, Branch: branch, CommitsAhead: commits})
	}
	if meta != nil {
		for _, repo := range meta.Branches {
			checkout := repo.Checkout
			if checkout == "" {
				checkout = "code/" + repo.Name
			}
			inspectDir(filepath.Join(filesRoot, checkout), repo.Name, repo.Remote, repo.Branch)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(filesRoot, "code")); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				inspectDir(filepath.Join(filesRoot, "code", entry.Name()), "", "", "")
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func continueToMacCollectFiles(newMessages []llmtypes.MessageContent, roots crewroot.Roots, includeBytes bool) []continueToMacFile {
	written, _ := continueOnlineChatPaths(newMessages, roots)
	out := []continueToMacFile{}
	seen := map[string]bool{}
	var total int64
	for _, path := range written {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > continueOnlineFileLimit {
			continue
		}
		base, slashed := filepath.Base(path), filepath.ToSlash(path)
		if strings.HasPrefix(base, ".env") || strings.Contains(slashed, "/.git/") || strings.Contains(slashed, "/node_modules/") {
			continue
		}
		rel, err := filepath.Rel(roots.Files, path)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "code/") || strings.HasPrefix(rel, "from-mac/") || strings.HasPrefix(rel, ".") || strings.Contains(rel, "/.") {
			continue
		}
		if seen[rel] || len(out) >= continueOnlineMaxFiles || total+info.Size() > continueOnlineTotalLimit {
			continue
		}
		seen[rel] = true
		total += info.Size()
		item := continueToMacFile{Rel: rel, Size: info.Size()}
		if includeBytes {
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				continue
			}
			item.ContentBase64 = base64.StdEncoding.EncodeToString(data)
		}
		out = append(out, item)
	}
	return out
}

// handleContinueOnMac is GET/POST /crew-teams/{project}/continue-on-mac on the Mac.
// GET checks what will come back and whether any Mac checkout has uncommitted changes (needing a new worktree).
// POST fetches the online branch (checkout or new worktree), writes other files to from-online/, and appends
// the online agent's messages + note to the Mac chat.
func (api *StreamingAPI) handleContinueOnMac(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !IsLocalMode() || claims == nil || ownerOfCrewProjectID(project) != claims.UserID {
		reason := "not_owner"
		if !IsLocalMode() {
			reason = "not_local"
		} else if claims == nil {
			reason = "not_signed_in"
		}
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_refused project=%s reason=%s", project, reason)
		externalError(w, 403, "continue_on_mac_unavailable", "Continue on this Mac works from your own project on your Mac.")
		return
	}
	var onlineProject, chatID string
	if r.Method == http.MethodGet {
		onlineProject = strings.TrimSpace(r.URL.Query().Get("online_project"))
		chatID = strings.TrimSpace(r.URL.Query().Get("chat_id"))
	} else {
		var in struct {
			OnlineProject string `json:"online_project"`
			ChatID        string `json:"chat_id"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in) != nil {
			log.Printf("[CONTINUE_ONLINE] event=back_to_mac_refused project=%s reason=invalid_arguments", project)
			externalError(w, 400, "invalid_arguments", "Send online_project and chat_id.")
			return
		}
		onlineProject, chatID = strings.TrimSpace(in.OnlineProject), strings.TrimSpace(in.ChatID)
	}
	if onlineProject == "" || chatID == "" {
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_refused project=%s online_project=%s chat=%s reason=missing_arguments", project, onlineProject, chatID)
		externalError(w, 400, "invalid_arguments", "Send online_project and chat_id.")
		return
	}
	local, binding, conn, err := api.desktopCrewChatBinding(r.Context(), project)
	if err != nil {
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_refused project=%s online_project=%s chat=%s reason=no_team_binding err=%q", project, onlineProject, chatID, err)
		externalError(w, 409, "no_team_binding", "Turn on this project's Team and sign in to its server first.")
		return
	}
	macRoots, err := continueOnMacProjectRoots(r.Context(), claims.UserID, project)
	if err != nil {
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_failed project=%s online_project=%s chat=%s reason=%q", project, onlineProject, chatID, err)
		externalError(w, 409, "project_not_found", err.Error())
		return
	}

	var payload continueToMacPayload
	remotePath := "/api/crew-teams/" + url.PathEscape(binding.PeerProjectID) + "/continue-to-mac"
	if r.Method == http.MethodGet {
		err = crewTeamRemoteJSON(r.Context(), local.UserID, conn, http.MethodGet, remotePath+"?project="+url.QueryEscape(onlineProject)+"&chat_id="+url.QueryEscape(chatID), nil, &payload)
	} else {
		ctx := context.WithValue(r.Context(), crewTeamTransportKey{}, http.DefaultTransport)
		err = crewTeamRemoteJSON(ctx, local.UserID, conn, http.MethodPost, remotePath, map[string]any{"project_id": onlineProject, "chat_id": chatID}, &payload)
	}
	if err != nil {
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_failed project=%s online_project=%s chat=%s reason=%q", project, onlineProject, chatID, err)
		externalError(w, 409, "server_unreachable", conn.Name+" could not be reached: "+laptopActionErrorText(err.Error()))
		return
	}

	// Resolve target Mac chat key & title.
	targetKey := strings.TrimSpace(payload.SourceKey)
	if targetKey == "" || crewResourceProjectID(targetKey) != project {
		targetKey = project
	}
	payload.SourceKey = targetKey
	if doc, docErr := defaultProductConversationRegistryStore().loadDocument(r.Context(), productConversationRegistryPath(claims.UserID)); docErr == nil {
		if rec, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, targetKey)]; ok {
			payload.MacChatName = firstNonEmptyTrimmed(rec.Title, "Main")
		}
	}

	// Inspect Mac checkouts for each branch.
	anyWorktree := false
	for i := range payload.Branches {
		b := &payload.Branches[i]
		checkout := findMacCheckoutForRepo(macRoots.Files, b.Name, b.Remote)
		if checkout == "" {
			continue
		}
		b.LocalCheckout = checkout
		dirty := continueOnMacDirtyCount(checkout)
		b.DirtyCount = dirty
		if dirty > 0 {
			b.WorktreeNeeded = true
			b.WorktreePath = continueOnMacWorktreePath(checkout, b.Name, payload.AgentName)
			b.WorktreeName = filepath.Base(b.WorktreePath)
			anyWorktree = true
		}
	}
	payload.WorktreeNeeded = anyWorktree
	// Preview only. Never echo a remote response as our own readiness result.
	payload.Destination = nil
	if r.Method == http.MethodGet && payload.SourceRuntime != nil && payload.OnlineProject == onlineProject && payload.ChatID == chatID && crewTeamClaims(claims, project, false) && (claims.AccessToken == nil || claims.AccessToken.FileGuard == nil) {
		payload.Destination = api.returnDestinationCheck(r.Context(), claims.UserID, conn, onlineProject, macRoots.Virtual, *payload.SourceRuntime, payload.CompanySkills)
	}

	if r.Method == http.MethodGet {
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_checked project=%s online_project=%s chat=%s messages=%d branches=%d files=%d worktree_needed=%t", project, onlineProject, chatID, payload.MessageCount, len(payload.Branches), len(payload.Files), anyWorktree)
		externalJSON(w, payload)
		return
	}

	// Execute on the Mac: checkout/worktree, write from-online/ files, append messages + note to the Mac chat.
	worktrees := 0
	for i := range payload.Branches {
		b := &payload.Branches[i]
		if b.LocalCheckout == "" || b.Branch == "" {
			continue
		}
		applied, usedWT, applyErr := applyOnlineBranchOnMac(b.LocalCheckout, b.Name, b.Branch, payload.AgentName)
		if applyErr != nil {
			payload.Warnings = append(payload.Warnings, fmt.Sprintf("%s: %v", b.Name, applyErr))
			log.Printf("[CONTINUE_ONLINE] event=back_to_mac_branch_failed project=%s repo=%s branch=%s reason=%q", project, b.Name, b.Branch, applyErr)
			continue
		}
		b.AppliedTo = applied
		if usedWT {
			b.WorktreeNeeded = true
			b.WorktreePath = applied
			b.WorktreeName = filepath.Base(applied)
			worktrees++
		}
	}

	writtenFiles := writeFromOnlineFiles(macRoots.Files, payload.Files)
	payload.WrittenFiles = writtenFiles

	if err := appendOnlineMessagesToMacChat(r.Context(), claims.UserID, project, targetKey, payload); err != nil {
		payload.Warnings = append(payload.Warnings, "Could not add messages to Mac chat: "+err.Error())
		log.Printf("[CONTINUE_ONLINE] event=back_to_mac_history_failed project=%s chat=%s reason=%q", project, targetKey, err)
	}
	payload.Messages = nil // don't send full message array back to the browser
	for i := range payload.Files {
		payload.Files[i].ContentBase64 = ""
	}
	log.Printf("[CONTINUE_ONLINE] event=back_to_mac_done project=%s online_project=%s chat=%s branches=%d worktrees=%d files=%d messages=%d warnings=%d", project, onlineProject, chatID, len(payload.Branches), worktrees, len(writtenFiles), payload.MessageCount, len(payload.Warnings))
	externalJSON(w, payload)
}

func continueOnMacProjectRoots(ctx context.Context, userID, project string) (crewroot.Roots, error) {
	doc, err := defaultProductConversationRegistryStore().loadDocument(ctx, productConversationRegistryPath(userID))
	if err != nil {
		return crewroot.Roots{}, err
	}
	for _, rec := range doc.Entries {
		if crewResourceProjectID(rec.ConversationKey) == project && rec.WorkspacePath != "" {
			if roots, found, rootErr := crewStorageRoots(rec.WorkspacePath); rootErr == nil && found && roots.Owner == userID {
				return roots, nil
			}
		}
	}
	return crewroot.Roots{}, fmt.Errorf("this Mac project's folder could not be found")
}

// findMacCheckoutForRepo finds the local git checkout matching repo name or remote inside the Mac project folder.
func findMacCheckoutForRepo(filesRoot, repoName, remote string) string {
	candidates := []string{filesRoot}
	if entries, err := os.ReadDir(filesRoot); err == nil {
		for _, entry := range entries {
			if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
				candidates = append(candidates, filepath.Join(filesRoot, entry.Name()))
			}
		}
	}
	wantRemote := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(remote)), ".git")
	wantName := strings.ToLower(strings.TrimSpace(repoName))
	fallback := ""
	for _, dir := range candidates {
		top := continueOnlineGit(dir, "rev-parse", "--show-toplevel")
		if top == "" {
			continue
		}
		origin := continueOnlineGit(top, "remote", "get-url", "origin")
		gotRemote := strings.TrimSuffix(strings.ToLower(continueOnlineRemoteName(origin)), ".git")
		if wantRemote != "" && gotRemote == wantRemote {
			return top
		}
		base := strings.ToLower(strings.TrimSuffix(filepath.Base(continueOnlineHTTPS(origin)), ".git"))
		if wantName != "" && (base == wantName || strings.ToLower(filepath.Base(top)) == wantName) && fallback == "" {
			fallback = top
		}
	}
	return fallback
}

func continueOnMacDirtyCount(checkout string) int {
	out, err := continueOnlineGitRaw(checkout, 15*time.Second, nil, "status", "--porcelain=v1", "-z")
	if err != nil || out == "" {
		return 0
	}
	n := 0
	for _, entry := range strings.Split(out, "\x00") {
		if len(entry) >= 4 {
			n++
		}
	}
	return n
}

func continueOnMacWorktreePath(checkout, repoName, label string) string {
	parent := filepath.Dir(checkout)
	base := firstNonEmptyTrimmed(repoName, filepath.Base(checkout)) + "-" + continueOnlineSlug(label)
	path := filepath.Join(parent, base)
	for n := 2; ; n++ {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return path
		}
		path = filepath.Join(parent, fmt.Sprintf("%s-%d", base, n))
	}
}

// applyOnlineBranchOnMac fetches branch from origin and checks it out: in place if the checkout is clean,
// or in a new sibling worktree if the checkout has uncommitted changes. Never stashes or switches over dirty files.
func applyOnlineBranchOnMac(checkout, repoName, branch, label string) (appliedTo string, usedWorktree bool, err error) {
	if _, err := continueOnlineGitErr(checkout, 2*time.Minute, "fetch", "origin", branch); err != nil {
		return "", false, fmt.Errorf("fetch %s failed: %w", branch, err)
	}
	if continueOnMacDirtyCount(checkout) > 0 {
		wtPath := continueOnMacWorktreePath(checkout, repoName, label)
		if _, err := continueOnlineGitErr(checkout, 60*time.Second, "worktree", "add", "-B", branch, wtPath, "origin/"+branch); err != nil {
			return "", true, fmt.Errorf("new worktree failed: %w", err)
		}
		return wtPath, true, nil
	}
	if _, err := continueOnlineGitErr(checkout, 60*time.Second, "checkout", "-B", branch, "origin/"+branch); err != nil {
		return "", false, fmt.Errorf("checkout %s failed: %w", branch, err)
	}
	return checkout, false, nil
}

// writeFromOnlineFiles writes non-repo files from the online agent into <filesRoot>/from-online/.
// Refuses .env files and any path traversal outside from-online/.
func writeFromOnlineFiles(filesRoot string, files []continueToMacFile) []string {
	written := []string{}
	baseDir := filepath.Join(filesRoot, "from-online")
	for _, f := range files {
		if f.ContentBase64 == "" || f.Rel == "" {
			continue
		}
		cleanRel := filepath.Clean(filepath.FromSlash(f.Rel))
		if filepath.IsAbs(cleanRel) || strings.HasPrefix(cleanRel, "..") || strings.HasPrefix(filepath.Base(cleanRel), ".env") {
			continue
		}
		dst := filepath.Join(baseDir, cleanRel)
		if relCheck, err := filepath.Rel(baseDir, dst); err != nil || strings.HasPrefix(relCheck, "..") {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(f.ContentBase64)
		if err != nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			continue
		}
		if err := os.WriteFile(dst, raw, 0o644); err != nil {
			continue
		}
		written = append(written, "from-online/"+filepath.ToSlash(cleanRel))
	}
	return written
}

func appendOnlineMessagesToMacChat(ctx context.Context, userID, project, targetKey string, payload continueToMacPayload) error {
	doc, err := defaultProductConversationRegistryStore().loadDocument(ctx, productConversationRegistryPath(userID))
	if err != nil {
		return err
	}
	record, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, targetKey)]
	if !ok {
		record, ok = doc.Entries[productConversationRegistryEntryKey(crewProfileID, project)]
		if !ok {
			return fmt.Errorf("Mac chat not found")
		}
	}
	var existing []llmtypes.MessageContent
	if data, readErr := ReadChatHistoryConversation(userID, record.SessionID, record.WorkspacePath); readErr == nil {
		var saved struct {
			UserID  string                    `json:"user_id"`
			History []llmtypes.MessageContent `json:"conversation_history"`
		}
		if json.Unmarshal(data, &saved) == nil && saved.UserID == userID {
			existing = saved.History
		}
	}
	var banner strings.Builder
	fmt.Fprintf(&banner, "— Back from %s · %s added —", firstNonEmptyTrimmed(payload.OnlineProjectName, "online"), continueOnlineCount(payload.MessageCount, "message"))
	if strings.TrimSpace(payload.Note) != "" {
		fmt.Fprintf(&banner, "\nOnline agent's note: %s", strings.TrimSpace(payload.Note))
	}
	for _, b := range payload.Branches {
		if b.AppliedTo != "" {
			if b.WorktreeNeeded {
				fmt.Fprintf(&banner, "\n%s branch %s is in new worktree %s", b.Name, b.Branch, b.WorktreeName)
			} else {
				fmt.Fprintf(&banner, "\n%s is on %s", b.Name, b.Branch)
			}
		}
	}
	if len(payload.WrittenFiles) > 0 {
		fmt.Fprintf(&banner, "\n%s saved in from-online/", continueOnlineCount(len(payload.WrittenFiles), "file"))
	}
	combined := append([]llmtypes.MessageContent{}, existing...)
	combined = append(combined, llmtypes.MessageContent{
		Role:  llmtypes.ChatMessageTypeAI,
		Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: banner.String()}},
	})
	combined = append(combined, payload.Messages...)
	return writeCopiedChatHistory(ctx, userID, record, combined, nil)
}
