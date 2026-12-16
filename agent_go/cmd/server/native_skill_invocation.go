package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/mcpagent/mcpclient"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/claudecode"
	"github.com/manishiitg/multi-llm-provider-go/pkg/projectfile"
)

type skillCommandGroup struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type nativeSkillChoice struct {
	Shortcut     string             `json:"shortcut,omitempty"`
	Group        *skillCommandGroup `json:"group,omitempty"`
	ArgumentHint string             `json:"argument_hint,omitempty"`
	pluginPath   string
	sharedID     string
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Source       string `json:"source"`
	Provider     string `json:"provider"`
	NativePath   string `json:"-"`
}

type nativeSkillCatalog struct {
	Shortcuts     map[string]*shortcutRow `json:"shortcuts,omitempty"`
	ShortcutError bool                    `json:"shortcut_error,omitempty"`
	SharedPending bool                    `json:"shared_pending,omitempty"`
	guidesOnly    int
	projected     map[string]preparedPlugin
	adapter       pluginAdapter
	Skills        []nativeSkillChoice `json:"skills"`
	Provider      string              `json:"provider"`
	Prepared      bool                `json:"prepared"`
	Supported     bool                `json:"supported"`
	Message       string              `json:"message"`
}

// Program/transport support is a server fact. Import discovery is broader and
// must never be used as this chat's invocation authority.
func nativeSkillInputSupported(provider, transport string) bool {
	return provider == "claude-code" && transport == "sdk" || provider == "codex-cli" && transport == "app-server" || provider == "muse-cli" && transport == "msp"
}

func mcpSessionSkillChoices(sessionID, provider string, listed map[string]bool) []nativeSkillChoice {
	if sessionID == "" {
		return nil
	}
	entries := mcpclient.GetSessionRegistry().GetAllSessionSkills(sessionID)
	if len(entries) == 0 {
		return nil
	}
	choices := make([]nativeSkillChoice, 0, len(entries))
	for _, item := range entries {
		if item.QualifiedName == "" || listed[item.QualifiedName] {
			continue
		}
		listed[item.QualifiedName] = true
		hash := sha256.Sum256([]byte(sessionID + "\x00mcp\x00" + item.ServerName + "\x00" + item.Entry.Name))
		choices = append(choices, nativeSkillChoice{
			ID:          "mcp:" + hex.EncodeToString(hash[:16]),
			Name:        item.QualifiedName,
			Description: item.Entry.Description,
			Source:      "MCP server: " + item.ServerAlias,
			Group:       &skillCommandGroup{ID: "mcp:" + item.ServerName, Name: item.ServerAlias},
			Provider:    provider,
		})
	}
	return choices
}

func currentNativeSkillChoices(snapshot runtimeSkillsResponse, requestedProvider string) nativeSkillCatalog {
	out := nativeSkillCatalog{Skills: []nativeSkillChoice{}, Provider: snapshot.Provider, Prepared: snapshot.Prepared, Supported: nativeSkillInputSupported(snapshot.Provider, snapshot.Transport), Message: snapshot.Message}
	listed := map[string]bool{}
	mcpProvider := firstNonEmptyTrimmed(requestedProvider, snapshot.Provider)
	appendMCPSkills := func() {
		mcpChoices := mcpSessionSkillChoices(snapshot.SessionID, mcpProvider, listed)
		if len(mcpChoices) == 0 {
			return
		}
		out.Skills = append(out.Skills, mcpChoices...)
		out.Prepared = true
		out.Supported = true
		if out.Message == "" || !nativeSkillInputSupported(snapshot.Provider, snapshot.Transport) || !snapshot.Prepared {
			out.Message = "Choose one skill for this message. MCP server skills load on demand via read_skill and never grant tool permissions."
		}
	}
	if !snapshot.Prepared {
		appendMCPSkills()
		return out
	}
	if requestedProvider != "" && requestedProvider != snapshot.Provider {
		out.Supported = false
		out.Message = "The selected program has not prepared skills in this chat yet. Send a message without a skill, then refresh."
		appendMCPSkills()
		return out
	}
	if !out.Supported {
		out.Message = "Explicit skill invocation is not supported by this program or transport here. You can still import project skills."
		appendMCPSkills()
		return out
	}
	// A local Claude does not load the host's private attached-instruction
	// projections as slash skills. Do not equate filesystem presence with native
	// availability, enable extra roots or fall back to generic prompting.
	projectOnly := snapshot.Provider == "claude-code" && snapshot.WorkingDirectory != "" && snapshot.Directory != snapshot.WorkingDirectory
	if projectOnly {
		inventory, err := skills.ReadRuntimeInventory(snapshot.WorkingDirectory)
		if err != nil {
			out.Supported = false
			out.Message = "This chat's native project skills are unavailable. Refresh or remove the selection."
			return out
		}
		snapshot.RuntimeInventory = inventory
		snapshot.Directory = snapshot.WorkingDirectory
	}
	prefix := ".agents/skills"
	if snapshot.Provider == "claude-code" {
		prefix = ".claude/skills"
	}
	counts := map[string]int{}
	for _, skill := range snapshot.Skills {
		name := firstNonEmptyTrimmed(skill.Frontmatter.Name, skill.FolderName)
		if path.Dir(path.Dir(skill.FilePath)) == prefix {
			counts[name]++
		}
	}
	for _, skill := range snapshot.Skills {
		name := firstNonEmptyTrimmed(skill.Frontmatter.Name, skill.FolderName)
		if path.Dir(path.Dir(skill.FilePath)) != prefix || counts[name] != 1 || skill.ValidationError != "" || skill.Frontmatter.UserInvocable != nil && !*skill.Frontmatter.UserInvocable {
			continue
		}
		native := llmtypes.NativeSkill{Name: name, Path: filepath.Join(snapshot.Directory, filepath.FromSlash(skill.FilePath))}
		if llmtypes.ValidateNativeSkill(native) != nil {
			continue
		}
		// Claude's existing launch policy disables these built-ins. Do not
		// promise an invocation that the selected native launch turns off.
		if snapshot.Provider == "claude-code" && !claudecode.NativeSkillInvocable(name) {
			continue
		}
		// A session attachment is guidance, not an action declaration. Only
		// the installed catalog may register a command for a projected plugin.
		marker := path.Join(path.Dir(skill.FilePath), projectfile.SkillMarkerFile)
		managed, validMarker := false, false
		for _, f := range skill.Files {
			if f.Path == marker {
				managed, validMarker = true, f.Error == ""
				break
			}
		}
		if skill.PluginRelease != "" {
			if !validMarker || projectOnly || !skills.PluginRuntimeDocumentsOnly(skill) {
				continue
			}
			if out.projected == nil {
				out.projected = map[string]preparedPlugin{}
				out.adapter.Transport = snapshot.Transport
			}
			out.projected[name] = preparedPlugin{release: skill.PluginRelease, body: skill.Content, file: native.Path}
			continue
		}
		if managed || skill.Builtin || skill.Managed || skills.IsBuiltinSkill(skill.FolderName) {
			out.guidesOnly++
			continue
		}
		// The remaining native files are owned by the CLI user. Explicit
		// user-invocable: false was already respected above.
		hash := sha256.Sum256([]byte(snapshot.SessionID + "\x00" + snapshot.Provider + "\x00" + snapshot.Directory + "\x00" + skill.FilePath))
		out.Skills = append(out.Skills, nativeSkillChoice{ID: hex.EncodeToString(hash[:16]), Name: name, Description: skill.Frontmatter.Description, ArgumentHint: skill.Frontmatter.ArgumentHint, Source: "Native CLI skills", Provider: snapshot.Provider, NativePath: native.Path})
	}
	for _, skill := range out.Skills {
		listed[skill.Name] = true
	}
	// On a Mac the program also loads the person's own skills: their personal
	// skills folder and, for Claude, the plugins they installed and turned on.
	if IsLocalMode() {
		for _, skill := range personalNativeSkills(snapshot.Provider, snapshot.WorkingDirectory) {
			if listed[skill.Name] || snapshot.Provider == "claude-code" && !claudecode.NativeSkillInvocable(skill.Name) || llmtypes.ValidateNativeSkill(llmtypes.NativeSkill{Name: skill.Name, Path: skill.Path}) != nil {
				continue
			}
			listed[skill.Name] = true
			var group *skillCommandGroup
			var shortcut string
			source := "Your skills"
			if skill.Plugin != "" {
				shortcut = strings.TrimPrefix(skill.Name, skill.Plugin+":")
				source = "From plugin: " + skill.Plugin
				group = &skillCommandGroup{ID: "native:" + skill.PluginKey, Name: skill.Plugin}
			}
			hash := sha256.Sum256([]byte(snapshot.SessionID + "\x00" + snapshot.Provider + "\x00personal\x00" + skill.Path))
			out.Skills = append(out.Skills, nativeSkillChoice{ID: hex.EncodeToString(hash[:16]), Shortcut: shortcut, Name: skill.Name, Description: skill.Description, Source: source, Group: group, Provider: snapshot.Provider, NativePath: skill.Path})
		}
	}
	appendMCPSkills()
	out.Message = "Choose one skill for this message. Selection requests native invocation; it is not proof the skill ran. Agent instructions do not create slash commands."
	if projectOnly {
		out.Message = "Claude can explicitly invoke project skills, your own skills and your turned-on plugins here. Private attached instructions are not native slash skills; they remain available through read_skill."
	}
	return out
}

func appendCompanySkillChoices(r *http.Request, out *nativeSkillCatalog, requestedProvider string) {
	_, _ = appendCompanySkillChoicesWithMode(r, out, requestedProvider, true)
}

func appendCompanySkillChoicesWithMode(r *http.Request, out *nativeSkillCatalog, requestedProvider string, allowBlocking bool) (string, bool) {
	if out == nil || r == nil {
		return "skipped", false
	}
	actor := companySkillActor(r.Context(), currentUserIsAdmin(r))
	var items []companyskills.SkillSummary
	source := "server"
	if IsLocalMode() {
		conn, ok, reason := companySkillsRemoteServerFor(actor.UserID, r.URL.Query().Get("workspace_path"))
		if !ok {
			return firstNonEmptyTrimmed(reason, "no_server"), false
		}
		var resp remoteCompanySkillsListResponse
		var ready bool
		resp, _, ready, source = remoteCompanySkillsListCachedSource(r.Context(), actor.UserID, conn, allowBlocking)
		if source == "cold_async" {
			return source, true
		}
		if !ready || len(resp.Skills) == 0 {
			return source, false
		}
		items = resp.Skills
	} else {
		store, err := companySkillsStore()
		if err != nil {
			return "unavailable", false
		}
		var err2 error
		items, err2 = store.ListFor(actor, "")
		if err2 != nil || len(items) == 0 {
			return source, false
		}
	}
	listed := make(map[string]bool, len(out.Skills))
	for _, existing := range out.Skills {
		listed[strings.ToLower(strings.TrimSpace(existing.Name))] = true
	}
	provider := firstNonEmptyTrimmed(requestedProvider, out.Provider)
	added := 0
	for _, item := range items {
		if item.IsPlugin() || item.Slug == "" || listed[strings.ToLower(item.Slug)] || (item.Name != "" && listed[strings.ToLower(item.Name)]) {
			continue
		}
		listed[strings.ToLower(item.Slug)] = true
		itemSource := "Company skill"
		if pub := firstNonEmptyTrimmed(item.PublishedByName, item.UpdatedByName); pub != "" {
			itemSource = "Company · by " + pub
		}
		out.Skills = append(out.Skills, nativeSkillChoice{
			ID:          companySkillSourcePrefix + item.Slug,
			Name:        item.Slug,
			Description: item.Description,
			Source:      itemSource,
			Provider:    provider,
		})
		added++
	}
	if added > 0 {
		out.Prepared = true
		out.Supported = true
		if out.Message == "" {
			out.Message = "Choose one skill for this message. Company skills sync automatically and follow your access permissions."
		}
	}
	return source, false
}

const projectSkillSourcePrefix = "project:"

func appendProjectSkillChoices(r *http.Request, out *nativeSkillCatalog, requestedProvider string) {
	if out == nil || r == nil {
		return
	}
	workspacePath := strings.TrimSpace(r.URL.Query().Get("workspace_path"))
	if workspacePath == "" {
		return
	}
	inv, err := skills.DiscoverSkillsFor(withCatalogReader(r.Context(), personalPluginActor(r.Context(), workspacePath), workspacePath), getWorkspaceAPIURL(), workspacePath)
	if err != nil || inv == nil || len(inv.Skills) == 0 {
		return
	}
	listed := make(map[string]bool, len(out.Skills)*2)
	for _, existing := range out.Skills {
		if n := strings.ToLower(strings.TrimSpace(existing.Name)); n != "" {
			listed[n] = true
		}
		if strings.HasPrefix(existing.ID, companySkillSourcePrefix) {
			listed[strings.ToLower(strings.TrimPrefix(existing.ID, companySkillSourcePrefix))] = true
		}
	}
	provider := firstNonEmptyTrimmed(requestedProvider, out.Provider)
	if len(out.projected) > 0 && provider == out.Provider {
		versions := probeCodingCLIVersions(r.Context(), []string{provider})
		out.adapter = pluginAdapterFor(provider, out.adapter.Transport, versions[provider])
	}
	added := 0
	for _, sk := range inv.Skills {
		if sk.Builtin || sk.Managed || sk.ValidationError != "" {
			continue
		}
		if sk.Frontmatter.UserInvocable != nil && !*sk.Frontmatter.UserInvocable {
			continue
		}
		folder := strings.TrimSpace(sk.FolderName)
		if folder == "" || strings.ContainsAny(folder, "/\\") || folder == "." || folder == ".." {
			continue
		}
		name := firstNonEmptyTrimmed(sk.Frontmatter.Name, folder)
		if listed[strings.ToLower(name)] || listed[strings.ToLower(folder)] {
			continue
		}
		listed[strings.ToLower(name)] = true
		listed[strings.ToLower(folder)] = true
		source := "Project skill"
		selector := projectSkillSourcePrefix + folder
		if sk.SourceType == "plugin" {
			out.Skills = append(out.Skills, out.pluginChoice(sk, provider))
			added++
			continue
		}
		out.Skills = append(out.Skills, nativeSkillChoice{
			ID:           selector,
			Name:         name,
			Description:  sk.Frontmatter.Description,
			ArgumentHint: sk.Frontmatter.ArgumentHint,
			Source:       source,
			Provider:     provider,
		})
		added++
	}
	if added > 0 {
		out.Prepared = true
		out.Supported = true
		if out.Message == "" {
			out.Message = "Choose one skill for this message."
		}
	}
}

func (api *StreamingAPI) nativeSkillCatalogHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	api.invocationWithShortcuts(w, r, false)
}

func (api *StreamingAPI) saveShortcutHandler(w http.ResponseWriter, r *http.Request) {
	api.invocationWithShortcuts(w, r, true)
}

func prefetchRemoteSkillCatalogsForPicker(r *http.Request) {
	if !IsLocalMode() || r == nil {
		return
	}
	root := r.URL.Query().Get("workspace_path")
	actor := companySkillActor(r.Context(), currentUserIsAdmin(r))
	companyConn, hasCompanyConn, _ := companySkillsRemoteServerFor(actor.UserID, root)
	sharedPerson := ""
	var sharedConn desktopConnection
	hasSharedConn := false
	if liveSharedSkills() {
		sharedPerson = personalPluginActor(r.Context(), root)
		if sharedPerson != "" {
			sharedConn, hasSharedConn, _ = companySkillsRemoteServerFor(sharedPerson, root)
		}
	}
	if !hasCompanyConn && !hasSharedConn {
		return
	}
	var wg sync.WaitGroup
	if hasCompanyConn {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _, _ = remoteCompanySkillsListCachedSource(r.Context(), actor.UserID, companyConn, true)
		}()
	}
	if hasSharedConn {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _ = remoteSharedGuidanceListCached(r.Context(), sharedPerson, sharedConn, true)
		}()
	}
	wg.Wait()
}

func (api *StreamingAPI) invocationWithShortcuts(w http.ResponseWriter, r *http.Request, change bool) {
	totalStart := time.Now()
	waitShared := change || r.URL.Query().Get("wait_shared") == "1"
	runtimeStart := time.Now()
	snapshot, status, err := api.loadRuntimeSkillInventory(r)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	requestedProvider := r.URL.Query().Get("provider")
	catalog := currentNativeSkillChoices(snapshot, requestedProvider)
	runtimeMs := time.Since(runtimeStart).Milliseconds()
	var prefetchDone chan struct{}
	if waitShared && IsLocalMode() {
		prefetchDone = make(chan struct{})
		go func() {
			defer close(prefetchDone)
			prefetchRemoteSkillCatalogsForPicker(r)
		}()
	}
	if prefetchDone != nil {
		<-prefetchDone
	}
	companyStart := time.Now()
	companySource, companyPending := appendCompanySkillChoicesWithMode(r, &catalog, requestedProvider, waitShared)
	companyMs := time.Since(companyStart).Milliseconds()
	projectStart := time.Now()
	appendProjectSkillChoices(r, &catalog, requestedProvider)
	projectMs := time.Since(projectStart).Milliseconds()
	sharedStart := time.Now()
	sharedSource, sharedPending := appendSharedChoicesForPicker(r, &catalog, requestedProvider, waitShared)
	sharedMs := time.Since(sharedStart).Milliseconds()
	catalog.SharedPending = companyPending || sharedPending
	shortcutsStart := time.Now()
	if err := catalog.shortcuts(r, change); err != nil {
		logOnChange("shortcut_refused|"+snapshot.SessionID, "[PLUGINS] event=shortcut_refused session=%s reason=%q", snapshot.SessionID, err)
		if change {
			http.Error(w, "Refresh your commands and choose an available plugin.", 409)
			return
		}
		catalog.ShortcutError = true
	}
	shortcutsMs := time.Since(shortcutsStart).Milliseconds()
	plugins, hints := 0, 0
	for _, choice := range catalog.Skills {
		if choice.pluginPath != "" {
			plugins++
		}
		if choice.ArgumentHint != "" {
			hints++
		}
	}
	log.Printf("[PLUGINS] event=slash_catalog session=%s choices=%d plugin_commands=%d hints=%d guides_only=%d ms=%d runtime_ms=%d company_ms=%d project_ms=%d shared_ms=%d shortcuts_ms=%d company_source=%s shared_source=%s shared_pending=%t",
		snapshot.SessionID, len(catalog.Skills), plugins, hints, catalog.guidesOnly,
		time.Since(totalStart).Milliseconds(), runtimeMs, companyMs, projectMs, sharedMs, shortcutsMs,
		companySource, sharedSource, catalog.SharedPending)
	writeUsersJSON(w, 200, catalog)
}

// Called after the existing project/tab/account admission, again when a queued
// row is claimed. Request JSON supplies only an opaque selector, never a path.
func (api *StreamingAPI) prepareRequestedSkill(r *http.Request, req *QueryRequest, session, provider string) (*http.Request, error) {
	if req.RequestedSkillID == "" {
		req.requestedSkillName = ""
		return r, nil
	}
	if req.IsAutoNotification {
		return r, fmt.Errorf("Choose a skill in an explicit chat message, not an automatic follow-up.")
	}
	request := r.Clone(r.Context())
	copiedURL := *r.URL
	request.URL = &copiedURL
	query := request.URL.Query()
	query.Set("workspace_path", req.SelectedFolder)
	query.Set("session_id", session)
	query.Del("file")
	request.URL.RawQuery = query.Encode()
	if _, err := api.ownNativeSkillScope(request, true); err != nil {
		return r, err
	}
	snapshot, _, err := api.loadRuntimeSkillInventory(request)
	if err != nil {
		return r, err
	}
	catalog := currentNativeSkillChoices(snapshot, provider)
	appendCompanySkillChoices(request, &catalog, provider)
	appendProjectSkillChoices(request, &catalog, provider)
	if strings.HasPrefix(req.RequestedSkillID, "shared:") {
		appendSharedChoices(request, &catalog, provider)
	}
	if !catalog.Prepared || !catalog.Supported {
		return r, fmt.Errorf("%s", firstNonEmptyTrimmed(catalog.Message, "Send a message without a skill to prepare this chat's native skills."))
	}
	for _, skill := range catalog.Skills {
		if skill.ID != req.RequestedSkillID {
			continue
		}
		if id, ok := strings.CutPrefix(skill.ID, "shared:"); ok {
			req.requestedSkillName = skill.Name
			note := fmt.Sprintf("%s Shared skill /%s. Load %q with read_skill now. Read its supporting files through the same skill. Use the current release, not an earlier copy.", agentOnlyMarker, skill.Name, sharedReaderName(id))
			if !strings.HasSuffix(req.Query, note) {
				req.Query += note
			}
			log.Printf("[SKILLS] event=requested session=%s provider=%s source=%s reason=shared", session, provider, id)
			return r, nil
		}
		if strings.HasPrefix(skill.ID, companySkillSourcePrefix) {
			slug := strings.TrimPrefix(skill.ID, companySkillSourcePrefix)
			actor := companySkillActor(request.Context(), currentUserIsAdmin(request))
			ws := strings.TrimSpace(req.SelectedFolder)
			pkg, err := fetchCompanySkillPackage(request.Context(), actor, ws, slug)
			if pkg != nil && pkg.IsPlugin() {
				return r, fmt.Errorf("install the reviewed plugin before selecting its guides")
			}
			if err != nil {
				return r, fmt.Errorf("You no longer have access to company skill %s.", slug)
			}
			if ws != "" {
				_, _ = installFetchedCompanySkillPackage(actor, getWorkspaceAPIURL(), ws, pkg, false)
			}
			log.Printf("[COMPANY_SKILLS] event=skill_invoked_from_picker session=%s provider=%s slug=%s actor=%s", session, provider, slug, actor.UserID)
			req.requestedSkillName = skill.Name
			directive := fmt.Sprintf("[Company skill requested: %s (company:%s) — load and follow its instructions via skills/%s/SKILL.md or company_skills(action=\"get\", slug=%q) before acting.]", skill.Name, slug, slug, slug)
			if strings.TrimSpace(req.Query) == "" {
				req.Query = directive
			} else {
				req.Query = directive + "\n\n" + req.Query
			}
			return r, nil
		}
		if strings.HasPrefix(skill.ID, "plugin:") {
			name := skill.Name
			if skill.NativePath != "" && !skills.VerifyPluginProjection(skills.WithPluginActor(request.Context(), personalPluginActor(request.Context(), req.SelectedFolder)), getWorkspaceAPIURL(), req.SelectedFolder, name, skill.pluginPath, snapshot.Directory, skill.NativePath) {
				log.Printf("[PLUGINS] event=dispatch_refused session=%s provider=%s reason=unverified_projection", session, provider)
				return r, fmt.Errorf("This plugin's prepared files no longer match its release. Refresh the chat's skills and select it again.")
			}
			req.pluginTurn.file = skill.pluginPath
			req.pluginTurn.attempted = newPluginAttempt()
			req.requestedSkillName = name
			// Native adapters supply their own slash command. Keep the selection
			// in agent-only context so it is not sent twice or shown as user prose.
			note := agentOnlyMarker + " Plugin skill /" + name + "."
			if skill.NativePath == "" {
				note += fmt.Sprintf(" Load %q with read_skill and follow its instructions. Load supporting files through the same skill.", name)
			}
			if !strings.HasSuffix(req.Query, note) {
				req.Query += note
			}
			if skill.NativePath != "" {
				log.Printf("[PLUGINS] event=skill_requested session=%s provider=%s transport=%s version=%q host=%s mode=native id=%s", session, provider, catalog.adapter.Transport, catalog.adapter.Version, catalog.adapter.Host, skill.ID)
				return r.WithContext(llmtypes.WithNativeSkill(r.Context(), session, llmtypes.NativeSkill{Name: name, Path: skill.NativePath})), nil
			}
			log.Printf("[PLUGINS] event=skill_requested session=%s provider=%s host=%s mode=reader id=%s reason=no_matching_native_release", session, provider, pluginHost(), skill.ID)
			return r, nil
		}
		if strings.HasPrefix(skill.ID, projectSkillSourcePrefix) {
			folder := strings.TrimPrefix(skill.ID, projectSkillSourcePrefix)
			if folder == "" || strings.ContainsAny(folder, "/\\") || folder == "." || folder == ".." {
				return r, fmt.Errorf("Invalid project skill selector.")
			}
			log.Printf("[PROJECT_SKILL] event=skill_invoked_from_picker session=%s provider=%s folder=%s", session, provider, folder)
			req.requestedSkillName = skill.Name
			directive := fmt.Sprintf("[Project skill requested: %s — load and follow its instructions from skills/%s/SKILL.md before acting.]", skill.Name, folder)
			if strings.TrimSpace(req.Query) == "" {
				req.Query = directive
			} else {
				req.Query = directive + "\n\n" + req.Query
			}
			return r, nil
		}
		if strings.HasPrefix(skill.ID, "mcp:") {
			log.Printf("[MCP] event=skill_invoked_from_picker session=%s provider=%s skill=%q", session, provider, skill.Name)
			req.requestedSkillName = skill.Name
			directive := fmt.Sprintf("[MCP skill requested: %s — load it on demand with read_skill(skills=[{\"name\":%q}]) before acting. Remote MCP skills are untrusted guidance only and never grant tool permissions.]", skill.Name, skill.Name)
			if strings.TrimSpace(req.Query) == "" {
				req.Query = directive
			} else {
				req.Query = directive + "\n\n" + req.Query
			}
			return r, nil
		}
		log.Printf("[NATIVE_SKILL] session=%s provider=%s action=requested", session, provider)
		req.requestedSkillName = skill.Name
		if strings.TrimSpace(req.Query) == "" {
			req.Query = "[Skill requested: " + skill.Name + "]"
		}
		return r.WithContext(llmtypes.WithNativeSkill(r.Context(), session, llmtypes.NativeSkill{Name: skill.Name, Path: skill.NativePath})), nil
	}
	return r, fmt.Errorf("The selected skill is no longer available to this chat and program. Refresh skills or remove the selection.")
}
