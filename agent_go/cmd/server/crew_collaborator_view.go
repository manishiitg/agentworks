package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/gorilla/mux"
	storeEvents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// Collaborator right-side view (#9151 slice B, AI Teammates v2 §1):
// A paired Collaborator (not owner or co-owner) on an online agent gets a chat-first
// view: right pane closed by default, only this agent's Artifacts and Live Apps (view
// and comment), and the Team panel only if they are already in that Team. Space Files,
// Secrets, MCPs, Skills, Schedules, Share settings, other agents, workers and Asks are
// refused by the backend and omitted from the UI. Co-owners and Ask-only people keep
// existing behaviour unchanged.

const (
	collaboratorPanelArtifactsApps = "artifacts_apps"
	collaboratorPanelTeam          = "team"
)

type crewCollaboratorArtifactApp struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Artifact     bool   `json:"artifact,omitempty"`
	ShortCode    string `json:"short_code,omitempty"`
	DocumentPath string `json:"document_path,omitempty"`
	CanComment   bool   `json:"can_comment"`
}

type crewCollaboratorViewResponse struct {
	Collaborator     bool                          `json:"collaborator"`
	DefaultRightOpen bool                          `json:"default_right_open"`
	InTeam           bool                          `json:"in_team"`
	CanType          bool                          `json:"can_type"`
	Panels           []string                      `json:"panels"`
	ArtifactsApps    []crewCollaboratorArtifactApp `json:"artifacts_apps"`
}

func logCollaboratorViewRefusal(project, agent, viewer, surface, reason string, extra ...any) {
	kv := []any{
		"project", project,
		"viewer", teamLogID(viewer),
		"surface", surface,
		"outcome", "refused",
		"reason", reason,
	}
	if strings.TrimSpace(agent) != "" {
		kv = append(kv, "agent", agent)
	}
	kv = append(kv, extra...)
	logOnlineAgent("collaborator_view", kv...)
}

// crewProjectHasDirectAccess reports whether viewer already has access to project
// through the project's People or Team (owner, co-owner, Users, company Team, linked
// Mac Team, or team.json membership), independent of per-agent pairing (#9151).
func crewProjectHasDirectAccess(project, viewer string) bool {
	project = strings.TrimSpace(project)
	viewer = strings.TrimSpace(viewer)
	if project == "" || viewer == "" {
		return false
	}
	if crewServerProjectBuilder(project, viewer) {
		return true
	}
	if root := crewProjectRootByID(project); root != "" && crewRoleOf(root, viewer) != crewRoleNone {
		return true
	}
	if crewServerProjectHasPerson(project, viewer) {
		return true
	}
	if t, err := readCrewTeam(project); err == nil && t.On && t.member(viewer) {
		return true
	}
	return false
}

// crewCollaboratorRestricted reports whether viewer's access to this online project
// comes from pairing alone (NOT through the project's People or Team) under
// online_agents_v1 (#9151). Anyone with direct People or Team access keeps everything
// they had before #9172, even when also paired on an agent: for them, the simpler
// Collaborator right pane is a display choice from /collaborator-view, not a server
// refusal.
func crewCollaboratorRestricted(project, viewer string) bool {
	project = strings.TrimSpace(project)
	viewer = strings.TrimSpace(viewer)
	if !featureflags.On("online_agents_v1") || IsLocalMode() || project == "" || viewer == "" {
		return false
	}
	if !crewLivesOnServer(project) {
		return false
	}
	if crewProjectHasDirectAccess(project, viewer) {
		return false
	}
	_, paired := crewCollaboratorPairedAgents(project, viewer)
	return len(paired) > 0
}

// crewProjectIDForWorkspace resolves the canonical project ID for a Crew workspace root.
func crewProjectIDForWorkspace(root string) string {
	if rec, ok := crewOwnerRecordAt(root); ok && strings.TrimSpace(rec.ProjectID) != "" {
		return strings.TrimSpace(rec.ProjectID)
	}
	return strings.TrimSpace(crewProjectIDOfRoot(root))
}

// crewCollaboratorInTeam reports whether viewer is already a member of project's Team
// (so the Team panel is allowed alongside this agent's Artifacts/Live Apps).
func crewCollaboratorInTeam(t crewTeam, project, viewer string) bool {
	viewer = strings.TrimSpace(viewer)
	if viewer == "" {
		return false
	}
	if t.On && t.member(viewer) {
		return true
	}
	return crewLivesOnServer(project) && crewServerOnlineTeamMember(project, viewer)
}

// crewCollaboratorPairedAgents returns every agent in project where viewer currently has
// active paired read access (both Team members and online_agents_v1 chosen outsiders).
func crewCollaboratorPairedAgents(project, viewer string) (crewTeam, []crewTeamRegisteredAgent) {
	project = strings.TrimSpace(project)
	viewer = strings.TrimSpace(viewer)
	if project == "" || viewer == "" {
		return crewTeam{}, nil
	}
	t, err := readCrewTeam(project)
	if err != nil {
		return crewTeam{}, nil
	}
	now := crewPairNow()
	var paired []crewTeamRegisteredAgent
	for _, raw := range t.Agents {
		if raw.ID == "" {
			continue
		}
		a := t.withProjectRecord(raw)
		if t.pairAllows(a.ID, viewer, now) {
			paired = append(paired, a)
		}
	}
	return t, paired
}

// crewAgentOwnedDashboardIDs returns the exact set of managed Artifacts (from artifact_agents)
// and Live Apps (from appLinks.Agents) that belong to one specific agent in project.
func crewAgentOwnedDashboardIDs(ctx context.Context, project, root, ownerID, chatKey string) map[string]bool {
	out := map[string]bool{}
	project = strings.TrimSpace(project)
	root = strings.TrimSpace(root)
	chatKey = strings.TrimSpace(chatKey)
	if project == "" || root == "" || chatKey == "" {
		return out
	}
	makers := map[string]bool{}
	if owner := strings.TrimSpace(ownerID); owner != "" {
		makers[owner] = true
		if maker := crewTeamProjectMaker(owner); maker != "" {
			makers[maker] = true
		}
	}
	if store, err := openArtifactCommentStore(); err == nil {
		rows, qErr := store.db.QueryContext(ctx, `SELECT dashboard, owner FROM artifact_agents WHERE root=? AND chat_key=?`, root, chatKey)
		if qErr == nil {
			for rows.Next() {
				var dashID, rowOwner string
				if rows.Scan(&dashID, &rowOwner) == nil && dashID != "" {
					if len(makers) == 0 || makers[strings.TrimSpace(rowOwner)] {
						out[dashID] = true
					}
				}
			}
			rows.Close()
		}
		store.Close()
	}
	tab, hasTab := strings.CutPrefix(chatKey, project+codeChatSideMarker)
	if hasTab && tab != "" {
		if list, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: root, Action: "list"}); err == nil {
			for _, app := range list.Dashboards {
				if app.Artifact {
					continue
				}
				links, _, linkErr := readAppLinks(project, app.ID)
				if linkErr == nil && appSelected(links.Agents, tab) {
					out[app.ID] = true
				}
			}
		}
	}
	return out
}

// crewCollaboratorAllowedDashboardIDs returns the union of Artifacts and Live Apps owned by
// the agent(s) viewer is actively paired with in project. The boolean reports whether viewer
// is a paired Collaborator in project (false for Ask-only or non-paired Run-mode viewers).
func crewCollaboratorAllowedDashboardIDs(ctx context.Context, project, root, viewer string) (map[string]bool, bool) {
	_, paired := crewCollaboratorPairedAgents(project, viewer)
	if len(paired) == 0 {
		return nil, false
	}
	allowed := map[string]bool{}
	for _, a := range paired {
		for id := range crewAgentOwnedDashboardIDs(ctx, project, root, a.OwnerID, a.ChatKey) {
			allowed[id] = true
		}
	}
	return allowed, true
}

func crewCollaboratorArtifactItems(ctx context.Context, project, root string, allowedIDs map[string]bool) []crewCollaboratorArtifactApp {
	items := []crewCollaboratorArtifactApp{}
	if root == "" || len(allowedIDs) == 0 {
		return items
	}
	list, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: root, Action: "list"})
	if err != nil {
		return items
	}
	target := dashboardTarget{Root: root, Kind: "crew", ID: project, PageOnly: true}
	for _, d := range list.Dashboards {
		if !allowedIDs[d.ID] {
			continue
		}
		code := ""
		if d.Managed {
			row := map[string]any{}
			addDashboardQuestionResource(ctx, target, d, row)
			if shortPath, _ := row["short_path"].(string); strings.HasPrefix(shortPath, "/d/") {
				code = strings.TrimPrefix(shortPath, "/d/")
			}
		}
		items = append(items, crewCollaboratorArtifactApp{
			ID:           d.ID,
			Title:        d.Title,
			Artifact:     d.Artifact,
			ShortCode:    code,
			DocumentPath: d.DocumentPath,
			CanComment:   d.Artifact && !d.Motion,
		})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Title < items[j].Title })
	return items
}

func resolveCollaboratorAgent(t crewTeam, agentRef string) (crewTeamRegisteredAgent, bool) {
	agentRef = strings.TrimSpace(agentRef)
	if agentRef == "" {
		return crewTeamRegisteredAgent{}, false
	}
	if a, ok := t.Agents[agentRef]; ok {
		return t.withProjectRecord(a), true
	}
	for _, a := range t.Agents {
		if a.ChatKey == agentRef || a.Tab == agentRef {
			return t.withProjectRecord(a), true
		}
	}
	return crewTeamRegisteredAgent{}, false
}

// handleCrewCollaboratorView is GET /api/crew-teams/{project}/collaborator-view?agent_id=<id_or_chat_key>.
// Backend source of truth for what a paired Collaborator's right pane may show (#9151 slice B).
func (api *StreamingAPI) handleCrewCollaboratorView(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "authentication_required", "Sign in to open this chat.")
		return
	}
	viewer := strings.TrimSpace(claims.UserID)
	project := strings.TrimSpace(mux.Vars(r)["project"])
	agentRef := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	if project == "" || agentRef == "" {
		externalError(w, http.StatusBadRequest, "invalid_agent", "Choose an agent first.")
		return
	}
	if !crewTeamAccountActive(viewer) {
		logCollaboratorViewRefusal(project, agentRef, viewer, "view", "account_inactive")
		externalError(w, http.StatusForbidden, "account_inactive", "Your account is inactive.")
		return
	}
	// Owners and co-owners keep the full Space workbench unchanged.
	if crewServerProjectBuilder(project, viewer) || (!crewLivesOnServer(project) && ownerOfCrewProjectID(project) == viewer) {
		externalJSON(w, crewCollaboratorViewResponse{
			Collaborator:     false,
			DefaultRightOpen: true,
			InTeam:           true,
			CanType:          true,
			Panels:           []string{},
			ArtifactsApps:    []crewCollaboratorArtifactApp{},
		})
		return
	}
	t, err := readCrewTeam(project)
	if err != nil {
		logCollaboratorViewRefusal(project, agentRef, viewer, "view", "team_unavailable")
		externalError(w, http.StatusForbidden, "not_paired", "This agent is not shared with you.")
		return
	}
	reg, found := resolveCollaboratorAgent(t, agentRef)
	if !found {
		logCollaboratorViewRefusal(project, agentRef, viewer, "view", "agent_not_found")
		externalError(w, http.StatusForbidden, "not_paired", "This agent is not shared with you.")
		return
	}
	// Agent's own maker keeps normal owner behaviour.
	if viewer == reg.OwnerID || viewer == crewTeamProjectMaker(reg.OwnerID) {
		externalJSON(w, crewCollaboratorViewResponse{
			Collaborator:     false,
			DefaultRightOpen: true,
			InTeam:           true,
			CanType:          true,
			Panels:           []string{},
			ArtifactsApps:    []crewCollaboratorArtifactApp{},
		})
		return
	}
	now := crewPairNow()
	if !t.pairAllows(reg.ID, viewer, now) {
		reason := "not_paired"
		if reg.hadTimedPairExpiredAt(now) {
			reason = "pair_expired"
		}
		logCollaboratorViewRefusal(project, reg.ID, viewer, "view", reason)
		externalError(w, http.StatusForbidden, reason, "This agent is not shared with you.")
		return
	}
	inTeam := crewCollaboratorInTeam(t, project, viewer)
	canType := t.canWrite(reg.ID, viewer, now)
	panels := []string{collaboratorPanelArtifactsApps}
	if inTeam {
		panels = append(panels, collaboratorPanelTeam)
	}
	root := crewProjectRootByID(project)
	allowedIDs := crewAgentOwnedDashboardIDs(r.Context(), project, root, reg.OwnerID, reg.ChatKey)
	items := crewCollaboratorArtifactItems(r.Context(), project, root, allowedIDs)
	logOnChange(
		"collab_view|"+project+"|"+reg.ID+"|"+viewer,
		"%s",
		onlineAgentLine("collaborator_view",
			"project", project,
			"agent", reg.ID,
			"viewer", teamLogID(viewer),
			"surface", "view",
			"outcome", "allowed",
			"in_team", inTeam,
			"can_type", canType,
			"items", len(items),
		),
	)
	externalJSON(w, crewCollaboratorViewResponse{
		Collaborator:     true,
		DefaultRightOpen: false,
		InTeam:           inTeam,
		CanType:          canType,
		Panels:           panels,
		ArtifactsApps:    items,
	})
}

var (
	chatPublicFileURLRe = regexp.MustCompile(`(?i)(?:https?://[^\s)"'\]<>]+)?(?:/api/public)?/file\?[^\s)"'\]<>]+`)
	chatMarkdownLinkRe  = regexp.MustCompile(`\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	chatUUIDUploadRe    = regexp.MustCompile(`^(?:uploads|shared/[^/]+)/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}-.+`)
)

// crewCollaboratorChatFileAllowed reports whether crewRelative under crewRoot is
// referenced in an agent reply, an explicit owner/co-owner message, or a real chat
// upload of a paired chat viewer currently has read access to in project (#9151).
func (api *StreamingAPI) crewCollaboratorChatFileAllowed(ctx context.Context, project, crewRoot, crewRelative, viewer string) bool {
	if api == nil || api.eventStore == nil {
		return false
	}
	cleanTarget, err := wf.CleanRelative(crewRelative)
	if err != nil || cleanTarget == "" || cleanTarget == "." {
		return false
	}
	_, paired := crewCollaboratorPairedAgents(project, viewer)
	if len(paired) == 0 {
		return false
	}
	canonicalRoot := canonicalCrewWorkspaceRoot(crewRoot)
	store := defaultProductConversationRegistryStore()
	seenSessions := map[string]bool{}
	for _, a := range paired {
		makers := []string{strings.TrimSpace(a.OwnerID)}
		if m := strings.TrimSpace(crewTeamProjectMaker(a.OwnerID)); m != "" && m != makers[0] {
			makers = append(makers, m)
		}
		for _, maker := range makers {
			if maker == "" {
				continue
			}
			rec, ok, lookupErr := store.lookupEntry(ctx, maker, crewProfileID, a.ChatKey)
			if lookupErr != nil || !ok || strings.TrimSpace(rec.SessionID) == "" {
				continue
			}
			if canonicalCrewWorkspaceRoot(rec.WorkspacePath) != canonicalRoot {
				continue
			}
			sid := strings.TrimSpace(rec.SessionID)
			if seenSessions[sid] {
				continue
			}
			seenSessions[sid] = true
			if api.crewSessionReferencesFile(project, sid, crewRoot, cleanTarget) {
				return true
			}
		}
	}
	return false
}

func (api *StreamingAPI) crewSessionReferencesFile(project, sessionID, crewRoot, cleanTarget string) bool {
	if api == nil || api.eventStore == nil || sessionID == "" {
		return false
	}
	// Check active / in-memory events first (covers newly attached or streamed turns).
	active := api.eventStore.GetEvents(sessionID, storeEvents.GetEventsOptions{SinceIndex: -1, IncludeStreaming: true}).Events
	for i := len(active) - 1; i >= 0; i-- {
		if crewChatEventReferencesFile(project, active[i], crewRoot, cleanTarget) {
			return true
		}
	}
	// Walk durable SQLite chat pages for older turns not currently in memory.
	const (
		pageSize = 500
		maxPages = 50
	)
	var beforeSeq int64
	for pageNum := 0; pageNum < maxPages; pageNum++ {
		page, err := api.eventStore.ReadDurableChatPage(sessionID, storeEvents.DurableEventPageOptions{
			Limit:          pageSize,
			BeforeSequence: beforeSeq,
		})
		if err != nil || !page.Exists || len(page.Events) == 0 {
			break
		}
		for i := len(page.Events) - 1; i >= 0; i-- {
			if crewChatEventReferencesFile(project, page.Events[i], crewRoot, cleanTarget) {
				return true
			}
		}
		if !page.HasOlder || page.OldestSequence <= 1 || (beforeSeq > 0 && page.OldestSequence >= beforeSeq) {
			break
		}
		beforeSeq = page.OldestSequence
	}
	return false
}

func crewChatEventPayload(ev storeEvents.Event) map[string]any {
	if ev.Data == nil || ev.Data.Data == nil {
		return nil
	}
	raw, err := json.Marshal(ev.Data.Data)
	if err != nil {
		return nil
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	if nested, ok := out["data"].(map[string]any); ok {
		for k, v := range nested {
			if _, exists := out[k]; !exists {
				out[k] = v
			}
		}
	}
	return out
}

func crewCollaboratorEventFromMaintainer(project string, meta map[string]any) bool {
	if len(meta) == 0 {
		return false
	}
	sender, _ := meta["sender_user_id"].(string)
	sender = strings.TrimSpace(sender)
	if sender == "" {
		return false
	}
	if crewServerProjectBuilder(project, sender) {
		return true
	}
	return !crewLivesOnServer(project) && ownerOfCrewProjectID(project) == sender
}

func crewUploadedAttachmentMatches(items []any, crewRoot, cleanTarget string, requireUUID bool, rejectTypedIn string) bool {
	if _, ok := crewSharedChatAttachmentPath(cleanTarget); !ok {
		return false
	}
	if requireUUID && !chatUUIDUploadRe.MatchString(cleanTarget) {
		return false
	}
	for _, item := range items {
		var raw string
		switch v := item.(type) {
		case string:
			raw = v
		case map[string]any:
			raw, _ = v["path"].(string)
		}
		if normalizeChatFileRef(raw, crewRoot) != cleanTarget {
			continue
		}
		if rejectTypedIn != "" && (strings.Contains(rejectTypedIn, cleanTarget) || (raw != "" && strings.Contains(rejectTypedIn, raw))) {
			continue
		}
		return true
	}
	return false
}

func crewChatEventReferencesFile(project string, ev storeEvents.Event, crewRoot, cleanTarget string) bool {
	// Only inspect user-facing messages and replies — never raw tool execution stdout.
	assistantUpdateOnly := false
	switch ev.Type {
	case "user_message", "unified_completion", "conversation_end", "agent_end", "orchestrator_end", "llm_generation_end", "product_interaction":
	case "conversation_thinking":
		assistantUpdateOnly = true
	default:
		return false
	}
	payload := crewChatEventPayload(ev)
	if len(payload) == 0 {
		return false
	}
	meta, _ := payload["metadata"].(map[string]any)
	if assistantUpdateOnly {
		if pres, _ := meta["presentation"].(string); pres != "assistant_update" {
			return false
		}
		if s, _ := payload["thinking"].(string); s != "" && crewTextReferencesFile(s, crewRoot, cleanTarget) {
			return true
		}
		return false
	}
	if ev.Type == "user_message" {
		// Never let a pair-only Collaborator unlock arbitrary Space files by typing a
		// link or forged "Files in context:" line into chat (#9151). Count only:
		//  1. real uploads saved through this chat (server-stamped uploaded_attachments,
		//     or chat upload paths under uploads/ / shared/<user>/ not typed in text), and
		//  2. links/attachments in messages explicitly attributed to an owner or co-owner.
		if crewCollaboratorEventFromMaintainer(project, meta) {
			if attachments, ok := meta["attachments"].([]any); ok {
				for _, item := range attachments {
					switch v := item.(type) {
					case string:
						if normalizeChatFileRef(v, crewRoot) == cleanTarget {
							return true
						}
					case map[string]any:
						if p, _ := v["path"].(string); normalizeChatFileRef(p, crewRoot) == cleanTarget {
							return true
						}
					}
				}
			}
			for _, key := range []string{"content", "message", "text"} {
				if s, _ := payload[key].(string); s != "" && crewTextReferencesFile(s, crewRoot, cleanTarget) {
					return true
				}
			}
			return false
		}
		if uploaded, ok := meta["uploaded_attachments"].([]any); ok {
			return crewUploadedAttachmentMatches(uploaded, crewRoot, cleanTarget, false, "")
		}
		attachments, ok := meta["attachments"].([]any)
		if !ok || len(attachments) == 0 {
			return false
		}
		src, _ := meta["source"].(string)
		if src == "team_pair" {
			// Legacy team_pair message without uploaded_attachments: require a server-generated
			// UUID upload path that was NOT typed inside display_content.
			typed, _ := meta["display_content"].(string)
			return crewUploadedAttachmentMatches(attachments, crewRoot, cleanTarget, true, typed)
		}
		return crewUploadedAttachmentMatches(attachments, crewRoot, cleanTarget, false, "")
	}
	// Agent reply events: count links, images, and paths the agent wrote in its reply.
	for _, key := range []string{"content", "final_result", "result", "message", "response", "final_response", "text"} {
		if s, _ := payload[key].(string); s != "" && crewTextReferencesFile(s, crewRoot, cleanTarget) {
			return true
		}
	}
	return false
}

func crewTextReferencesFile(text, crewRoot, cleanTarget string) bool {
	if text == "" {
		return false
	}
	// 1. [Files in context]: attachment lines.
	if strings.Contains(text, filesInContextMarker) {
		for _, att := range userMessageAttachments(text) {
			if normalizeChatFileRef(att["path"], crewRoot) == cleanTarget {
				return true
			}
		}
	}
	// 2. Authenticated /file?path=<base64> or /api/public/file?path=<base64> links.
	if strings.Contains(text, "/file?") {
		for _, rawURL := range chatPublicFileURLRe.FindAllString(text, -1) {
			if normalizeChatFileRef(rawURL, crewRoot) == cleanTarget {
				return true
			}
		}
	}
	// 3. Markdown image / file links: ![alt](target) or [label](target).
	if strings.Contains(text, "](") {
		for _, m := range chatMarkdownLinkRe.FindAllStringSubmatch(text, -1) {
			if len(m) >= 2 && normalizeChatFileRef(m[1], crewRoot) == cleanTarget {
				return true
			}
		}
	}
	// 4. Explicit workspace-prefixed paths (Crew/<id>/<rel>).
	prefix := strings.TrimSuffix(crewRoot, "/") + "/"
	search := text
	for {
		idx := strings.Index(search, prefix)
		if idx < 0 {
			break
		}
		rest := search[idx:]
		end := strings.IndexAny(rest, " \t\n\r\"'`),;]>")
		tok := rest
		if end >= 0 {
			tok = rest[:end]
		}
		if normalizeChatFileRef(tok, crewRoot) == cleanTarget || normalizeChatFileRef(strings.TrimRight(tok, ".,:;!?"), crewRoot) == cleanTarget {
			return true
		}
		advance := len(prefix)
		if end > advance {
			advance = end
		}
		if advance >= len(rest) {
			break
		}
		search = rest[advance:]
	}
	return false
}

func normalizeChatFileRef(raw, crewRoot string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, "<>\"'`")
	if s == "" {
		return ""
	}
	// Unwrap /file?path=<base64> or /api/public/file?path=<base64> URLs.
	if idx := strings.Index(s, "/file?"); idx >= 0 {
		if parsed, err := url.Parse(s[idx:]); err == nil {
			encoded := strings.TrimSpace(parsed.Query().Get("path"))
			if encoded != "" {
				decoded, decErr := base64.StdEncoding.DecodeString(encoded)
				if decErr != nil {
					decoded, decErr = base64.RawURLEncoding.DecodeString(encoded)
				}
				if decErr != nil {
					decoded, decErr = base64.URLEncoding.DecodeString(encoded)
				}
				if decErr == nil && len(decoded) > 0 {
					return normalizeChatFileRef(string(decoded), crewRoot)
				}
			}
		}
		return ""
	}
	// Ignore external http(s) links that are not /file?.
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "data:") {
		return ""
	}
	s = strings.TrimPrefix(s, "file://")
	if q := strings.IndexAny(s, "?#"); q >= 0 {
		s = s[:q]
	}
	if unescaped, err := url.PathUnescape(s); err == nil {
		s = unescaped
	}
	if filepath.IsAbs(s) {
		docs := fsutil.WorkspaceDocsRoot()
		if mapped, _, bound, err := crewroot.Reverse(docs, s); bound && err == nil {
			s = mapped
		} else if crewroot.Within(docs, s) {
			rel, relErr := filepath.Rel(docs, s)
			if relErr != nil {
				return ""
			}
			s = filepath.ToSlash(rel)
		} else {
			return ""
		}
	}
	s = filepath.ToSlash(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "./")
	prefix := strings.TrimSuffix(filepath.ToSlash(crewRoot), "/") + "/"
	if strings.HasPrefix(s, prefix) {
		s = strings.TrimPrefix(s, prefix)
	} else if strings.HasPrefix(s, "Crew/") || strings.HasPrefix(s, "Workflow/") || strings.HasPrefix(s, "_users/") {
		return ""
	}
	clean, err := wf.CleanRelative(s)
	if err != nil || clean == "" || clean == "." {
		return ""
	}
	return clean
}
