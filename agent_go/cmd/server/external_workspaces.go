package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// The canonical action family reuses native project services. Origin IDs remain
// storage/routing identities, never a second set of workspace permissions.
func externalWorkspaceDefinitions(add func(string, string, bool, bool, map[string]any, ...string)) {
	add("workspace", "Your private and shared projects. list/get inspect current access; create starts Only me. Owners see every owner’s named tabs; only a tab’s owner controls it. Agent-to-agent messages use AgentBridge. ask calls the product Ask entry point; chat controls use your own tabs; update/export/import use existing Builder authority. search_messages finds readable messages in workspace_id using query and cursor, returning snippets and exact message links. open_editor resolves an admitted local Git project/file/line to the chosen editor target (and can remember the choice); it never runs a shell or opens an app by itself. git_action offers the same Source Control actions: draft_commit writes editable text only; commit uses message and optional all; push uses this project’s selected GitHub account; draft_pr returns editable title/body/base and a pinned head; open_pr requires those checked fields and expected_head and never pushes implicitly. Drafts require your own session_id in this project and use one small tool-free request on its account. add_context captures an owned project browser element or terminal selection into ordinary attachments; context_op=probe returns its current browser_session and document_token, then add uses that token with x/y. For terminal, probe terminal_tab first for actual completed command IDs; add requires command_id, selected text and start_line/end_line. Never invent a command from output. It never clicks the page or sends a chat message. Accounts, files and published actions keep the website's permissions.", true, false, map[string]any{
		"action":          map[string]any{"type": "string", "enum": []any{"list", "get", "create", "update", "export", "import", "ask", "reply_input", "chats", "read_chat", "open_chat", "rename_chat", "close_chat", "new_chat", "delete_chat", "stop", "chat_tools", "chat_tool", "agents", "open_agent", "read_saved_chat", "sync", "search_messages", "open_editor", "git_action", "add_context"}},
		"context_source":  map[string]any{"type": "string", "enum": []string{"browser", "terminal"}, "description": "add_context: source selection. Only the project owner can capture its browser or terminal."},
		"terminal_tab":    map[string]any{"type": "integer", "minimum": 1, "description": "add_context terminal: exact terminal tab number (1 or more). Probe returns only observed command metadata, never starts a shell."},
		"command_id":      externalString("add_context terminal add: exact completed command ID returned by this terminal's probe; never a command string."),
		"start_line":      map[string]any{"type": "integer", "minimum": 0, "description": "add_context terminal: selected first line in the observed terminal buffer."},
		"end_line":        map[string]any{"type": "integer", "minimum": 0, "description": "add_context terminal: selected last line in the observed terminal buffer."},
		"text":            externalString("add_context terminal add: selected untrusted terminal output, at most 16 KiB; no command inference."),
		"context_op":      map[string]any{"type": "string", "enum": []string{"probe", "add"}, "description": "add_context: probe first; add captures x/y and returns ordinary attachment references without sending."},
		"browser_session": externalString("add_context: exact source from the probe result, never an address or a new browser."),
		"document_token":  externalString("add_context: current document_token returned by probe. A changed page must be picked again."),
		"x":               map[string]any{"type": "number", "minimum": 0, "maximum": 4096, "description": "add_context: picked page x in CSS pixels."},
		"y":               map[string]any{"type": "number", "minimum": 0, "maximum": 4096, "description": "add_context: picked page y in CSS pixels."},
		"sync_action":     map[string]any{"type": "string", "enum": []string{"status", "reach_on", "reach_off"}, "description": "sync, local MCP only: status; reach_on to reach a Mac project from the phone and the web (with several networks pass network); reach_off to keep it only in the app on this Mac."},
		"network":         externalString("For sync_action=reach_on with several networks: the network's name."),
		"workspace_id":    externalString("Project workspace ID from workspace action=list."),
		"name":            externalString("Project or new chat name."), "message": externalString("Message for ask."),
		"git_op": map[string]any{"type": "string", "enum": []string{"delivery_capabilities", "draft_commit", "commit", "push", "prepare_pr", "draft_pr", "open_pr"}},
		"all":    map[string]any{"type": "boolean", "description": "git_action commit/draft_commit: include all current tracked changes; otherwise staged only. New unstaged files are read as bounded excerpts, never staged by drafting."},
		"title":  externalString("git_action open_pr: reviewed title."), "body": externalString("git_action open_pr: reviewed description."),
		"base":            externalString("git_action draft_pr/open_pr: target branch; draft_pr defaults to GitHub default branch."),
		"expected_head":   externalString("git_action open_pr: exact head from the reviewed draft_pr result."),
		"editor":          map[string]any{"type": "string", "enum": []string{"vscode", "cursor", "zed", "jetbrains"}, "description": "open_editor: chosen local editor; omit to use your saved choice. JetBrains means IntelliJ IDEA."},
		"repo":            externalString("open_editor/git_action: repository root relative to the project files root, as returned by files git_status."),
		"file":            externalString("open_editor: current file relative to repo; omit for the project folder."),
		"line":            map[string]any{"type": "integer", "minimum": 1, "maximum": 10000000, "description": "open_editor: line in the current file."},
		"remember":        map[string]any{"type": "boolean", "description": "open_editor: save the explicitly chosen editor for your next opens."},
		"cursor":          externalString("next_cursor from search_messages to continue its bounded scan."),
		"query_id":        externalString("Exact Ask turn returned by ask/read_chat. Keep it when polling or answering a pending question."),
		"request_id":      externalString("Pending question from your own Ask turn. Answer with reply_input; clients supporting MCP elicitation may show a form."),
		"answers":         map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"id": externalString("Question id."), "selected_labels": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}, "other_text": externalString("Custom answer when the question allows it.")}, "required": []any{"id"}}, "maxItems": 12},
		"session_id":      externalString("An earlier chat session from action=chats, for read/delete."),
		"agent_id":        externalString("Stable published agent ID from agents or an import receipt, for open_agent."),
		"kind":            externalString("create: goal, crew or relay. read_saved_chat: raw (default) or summary."),
		"idempotency_key": projectCreateDefinition().InputSchema["properties"].(map[string]any)["idempotency_key"],
		"offset":          externalInteger(0, 1<<30), "limit": externalInteger(0, 65536),
		"conversation_key":     externalString("Exact conversation key from this project’s tab list."),
		"preview_removal":      map[string]any{"type": "boolean", "description": "close_chat: preview linked work without deleting anything."},
		"removal_confirmation": externalString("close_chat: current server preview confirmation, supplied only after the person approves its listed effects."),
		"removal_choices":      map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "close_chat: each active dependency ID mapped to remove or an offered destination key; when_removed dependencies apply only when their prerequisite is removed."},
		"chat_id":              externalString("Tab id from chats. Product Ask and readable history keep their admission; peer messages use AgentBridge. Tab controls belong to their owner."),
		"query":                externalString("Optional list filter; search_messages: message text to find (2 to 200 characters)."), "submission_id": externalString("Stable submission ID for a retry of the same ask."),
		"wait_seconds": externalInteger(0, 25), "after": externalInteger(0, 1<<30),
		"before_seq": externalInteger(1, 1<<30),
		"tool_name":  externalString("For chat_tool: exact native name from chat_tools."),
		"arguments":  map[string]any{"type": "object"},
		"changes":    map[string]any{"type": "object"}, "spec": map[string]any{"type": "object", "description": "Creation/import settings: name, chat_instructions, llm_config, selected_skills, templates, files, functions and schedules."},
	}, "action")
}

func externalWorkspaceAllowed(claims *UserClaims) bool {
	if claims == nil || claims.UserID == "" || userAccessForClaims(claims).Disabled {
		return false
	}
	if token := claims.AccessToken; token != nil && (token.BoundAgentID != "" || token.BoundAgentName != "" || !(token.Allows("crews:read") || token.Allows("crews:run") || token.Allows("crews:write"))) {
		return false
	}
	return workspaceOriginAllowed(claims, crewProfileID)
}

func (api *StreamingAPI) resolveExternalWorkspace(ctx context.Context, claims *UserClaims, raw string) (crewProjectBinding, productProjectManifest, bool) {
	return api.externalWorkspaceBinding(ctx, claims, raw, resolveCrewProjectBinding, readCrewProjectManifests)
}

func (api *StreamingAPI) readExternalWorkspace(ctx context.Context, claims *UserClaims, raw string) (crewProjectBinding, productProjectManifest, bool) {
	return api.externalWorkspaceBinding(ctx, claims, raw, readCrewProjectBinding, readCrewProjectManifests)
}

func (api *StreamingAPI) externalWorkspaceBinding(ctx context.Context, claims *UserClaims, raw string, bind func(context.Context, string, agentprofiles.Profile, string, string) (crewProjectBinding, error), read func(context.Context, string, string) (productProjectManifest, error)) (crewProjectBinding, productProjectManifest, bool) {
	if api == nil || api.agentProfiles == nil || claims == nil {
		return crewProjectBinding{}, productProjectManifest{}, false
	}
	// Listed workspace IDs read "work:<id>"; the bare Crew ID works too.
	id := workspaceTokenProjectID(strings.TrimSpace(raw))
	if !workspaceOriginAllowed(claims, crewProfileID) {
		return crewProjectBinding{}, productProjectManifest{}, false
	}
	if token := claims.AccessToken; token != nil && !workspaceDashboardTokenAllows(claims, crewProfileID, id) {
		return crewProjectBinding{}, productProjectManifest{}, false
	}
	profile, err := api.agentProfiles.Resolve(crewProfileID, 0, claims.UserID)
	if err != nil {
		return crewProjectBinding{}, productProjectManifest{}, false
	}
	binding, err := bind(ctx, claims.UserID, profile, id, "")
	if err != nil {
		return crewProjectBinding{}, productProjectManifest{}, false
	}
	doc, err := read(ctx, profile.ID, binding.Binding.WorkspacePath)
	if err != nil || doc.ID != id {
		return crewProjectBinding{}, productProjectManifest{}, false
	}
	return binding, doc, true
}

func (api *StreamingAPI) externalWorkspaceCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if externalArg(args, "action") == "create" {
		input := map[string]any{}
		for _, key := range []string{"kind", "spec", "idempotency_key"} {
			if value, ok := args[key]; ok {
				input[key] = value
			}
		}
		api.externalCreateProject(w, r, input)
		return
	}
	if !externalWorkspaceAllowed(claims) {
		externalError(w, 403, "forbidden", "This account cannot use these projects.")
		return
	}
	action := externalArg(args, "action")
	if t := claims.AccessToken; t != nil && t.ProjectKind != "" && action != "list" && action != "get" && action != "chats" && action != "read_chat" {
		externalError(w, 403, "insufficient_scope", "Project connections use published functions; Builder and project chat changes are excluded.")
		return
	}
	if action == "read_saved_chat" {
		api.externalPublicationHistory(w, r, args)
		return
	}

	if action == "add_context" {
		api.externalWorkspaceAddContext(w, r, args)
		return
	}
	if action == "git_action" {
		api.externalWorkspaceGitAction(w, r, args)
		return
	}
	if action == "open_editor" {
		api.externalWorkspaceEditor(w, r, args)
		return
	}
	if action == "search_messages" {
		api.externalSearchChatMessages(w, r, args)
		return
	}

	if action == "sync" {
		api.pairedCrewSyncAction(w, r, externalArg(args, "workspace_id"), externalArg(args, "sync_action"), externalArg(args, "network"))
		return
	}
	if action == "list" {
		api.listExternalWorkspaces(w, r, args, false)
		return
	}
	if action == "import" {
		spec := crewSpec{Name: strings.TrimSpace(externalArg(args, "name"))}
		if args["spec"] != nil {
			if err := remarshalExternalArgs(args["spec"], &spec); err != nil {
				externalError(w, 400, "invalid_arguments", "Send the project's creation settings or exported spec.")
				return
			}
		}
		if name := strings.TrimSpace(externalArg(args, "name")); name != "" {
			spec.Name = name
		}
		origin := crewProfileID
		if !workspaceOriginAllowed(claims, origin) || !userAccessForClaims(claims).CanCreateIn(origin) || !userAccessForClaims(claims).CanEdit {
			externalError(w, 403, "forbidden", "This account cannot create that project. An administrator can change its create permissions.")
			return
		}
		if !workspaceCreateTokenAllowed(claims) {
			externalError(w, 403, "insufficient_scope", "Creating a project needs your existing Builder access.")
			return
		}
		id, setupErr := api.createWorkspaceFromSpec(r.Context(), claims, origin, spec, false)
		if setupErr != nil && id == "" {
			externalError(w, 400, "creation_failed", externalCrewCreateError(id, setupErr))
			return
		}
		_, _, ok := api.resolveExternalWorkspace(r.Context(), claims, id)
		if !ok {
			externalError(w, 502, "workspace_unavailable", "The project was created but could not be opened; use action=list.")
			return
		}

		out := map[string]any{"workspace_id": origin + ":" + id, "id": id, "profile_id": origin, "name": spec.Name, "share": map[string]any{"mode": "private"}}
		if setupErr != nil {
			out["warnings"] = []string{projectCreationWarning(setupErr)}
		}
		externalJSON(w, out)
		return
	}
	binding, manifest, ok := api.resolveExternalWorkspace(r.Context(), claims, externalArg(args, "workspace_id"))
	if !ok {
		if api.externalMacSharedAgentByID(w, r, action, args) {
			return
		}
		externalError(w, 404, "not_found", "Project unavailable; use workspace action=list to choose one you can use.")
		return
	}
	if api.relayTeamMemberWorkspace(w, r, manifest.ID, args) {
		return
	}
	if action == "agents" || action == "open_agent" {
		api.externalPublishedAgents(w, r, args, binding, manifest)
		return
	}

	if action == "get" {
		target, err := api.dashboardTarget(r.Context(), claims, binding.Binding.WorkspacePath)
		if err != nil {
			externalFailure(w, err)
			return
		}
		share, _ := api.readRunShare(r.Context(), claims, target)
		share.CanShare = api.dashboardShareOwner(r.Context(), claims, target) && !crewRelayTwin(target.ID)
		if crewRelayTwin(target.ID) {
			share.ShareBlocked = macCrewShareBlocked
		}
		panels := []string{"dashboard"}
		if binding.OwnedByCaller {
			panels = api.workspaceEffectivePanels(r.Context(), claims.UserID, manifest.Product, binding.Binding.WorkspacePath)
		}
		published, err := publicationSourceSummaries(r.Context(), agentProfileRuntimeWorkspace(binding.OwnerID, binding.Binding.WorkspacePath))
		if err != nil {
			externalFailure(w, err)
			return
		}
		externalJSON(w, map[string]any{"workspace_id": manifest.Product + ":" + manifest.ID, "published_agents": published, "id": manifest.ID, "profile_id": manifest.Product, "name": manifest.displayTitle(), "mode": map[bool]string{true: "builder", false: "run"}[binding.OwnedByCaller], "share": share, "ui_panels": panels, "purpose": manifest.purpose()})
		return
	}
	memberArgs := map[string]any{}
	for key, value := range args {
		if key != "action" && key != "workspace_id" && key != "profile_id" {
			memberArgs[key] = value
		}
	}
	if action == "update" {
		if changes, ok := args["changes"].(map[string]any); ok {
			for key, value := range changes {
				memberArgs[key] = value
			}
			delete(memberArgs, "changes")
		}
	}
	memberArgs["crew_id"] = manifest.ID

	if action == "ask" || action == "reply_input" || action == "read_chat" && externalArg(args, "session_id") == "" {
		api.externalWorkspaceConversation(w, r, action, args, binding, manifest)
		return
	}

	member := map[string]string{"update": "update_crew", "export": "export_crew", "import": "import_crew"}[action]
	if chatAction := map[string]string{"chats": "list", "read_chat": "read", "open_chat": "side_open", "rename_chat": "side_rename", "close_chat": "side_close", "new_chat": "new", "delete_chat": "delete", "stop": "stop", "chat_tools": "tools", "chat_tool": "tool"}[action]; chatAction != "" {
		memberArgs["action"] = chatAction
		member = "manage_crew_chats"
	}
	if member == "" {
		externalError(w, 400, "invalid_arguments", fmt.Sprintf("Unsupported workspace action %q", action))
		return
	}
	tool, exists := externalCatalogTool(member)
	if !exists || !externalTokenAllows(claims, tool) {
		externalError(w, 403, "forbidden", "This connection does not allow that action.")
		return
	}
	if member == "manage_crew_chats" {
		api.externalCrewChatsCall(w, r, memberArgs)
		return
	}
	api.externalCrewCall(w, r, member, memberArgs)
}

// Navigation adds app-only routing metadata to the same admitted workspace list.
// Origin, canonical root and audience remain decided by the existing resolvers.
func (api *StreamingAPI) listExternalWorkspaces(w http.ResponseWriter, r *http.Request, args map[string]any, navigation bool) {
	claims := GetUserFromContext(r.Context())
	items := []apicontract.WorkspaceNavigationItem{}
	seen := map[string]bool{}
	liveReads := map[string]map[string]apicontract.TeamLiveView{}
	// #2965/#6932 speed: track live summaries and single-pass Team membership scan.
	start, liveTime, teams := time.Now(), time.Duration(0), 0
	var callerTeamSet *crewCallerTeamProjectSet
	teamScans := 0
	defer func() {
		totalMS := time.Since(start).Milliseconds()
		teamScanMS := int64(0)
		teamsChecked := 0
		if callerTeamSet != nil {
			teamScanMS = callerTeamSet.scanMS
			teamsChecked = callerTeamSet.teamsScanned
		}
		if totalMS >= 200 {
			log.Printf("[WORKSPACES_LIST] user=%s event=slow items=%d teams=%d team_scans=%d teams_checked=%d team_scan_ms=%d team_live_ms=%d total_ms=%d", claims.UserID, len(items), teams, teamScans, teamsChecked, teamScanMS, liveTime.Milliseconds(), totalMS)
		} else if teamScans > 0 {
			logAtMostEvery("workspaces_list_summary|"+claims.UserID, logOnChangeRepeat, "[WORKSPACES_LIST] user=%s event=summary items=%d teams=%d team_scans=%d teams_checked=%d team_scan_ms=%d total_ms=%d", claims.UserID, len(items), teams, teamScans, teamsChecked, teamScanMS, totalMS)
		}
	}()
	product := crewProduct
	if !workspaceOriginAllowed(claims, product.ProfileID) {
		externalJSON(w, apicontract.WorkspaceNavigationResponse{Workspaces: items})
		return
	}
	profile, err := api.agentProfiles.Resolve(product.ProfileID, 0, claims.UserID)
	if err != nil {
		externalJSON(w, apicontract.WorkspaceNavigationResponse{Workspaces: items})
		return
	}
	if !IsLocalMode() {
		callerTeamSet = buildCrewCallerTeamProjectSet(claims.UserID)
		teamScans = 1
	}
	owners := append([]string{claims.UserID}, crewProjectOwnerCandidates(claims.UserID)...)
	for _, owner := range owners {
		// Navigation keeps only work the caller builds; another owner's Crew qualifies only when the caller
		// co-owns it. Skipping the other owners here (registry only) avoids reading and resolving every Crew
		// shared with the caller on each sidebar refresh; the kept rows are still resolved below.
		if navigation && owner != claims.UserID && !ownerHasCrewCoOwnedByWithTeamSet(r.Context(), profile, owner, claims.UserID, callerTeamSet) {
			continue
		}
		// The list shows only IDs, names and access, so neither read below loads settings, functions or schedules.
		type discoveredProject struct {
			root     string
			manifest productProjectManifest
		}
		rows := []discoveredProject{}
		forEachProjectOfOwnerWithTeamSet(r.Context(), claims, profile, owner, owner != claims.UserID, callerTeamSet, readCrewProjectMetadata, func(root string, row productProjectManifest) {
			rows = append(rows, discoveredProject{root: root, manifest: row})
		})
		callerOwnerID := sanitizeUserIDForPath(claims.UserID)
		ownerPathID := sanitizeUserIDForPath(owner)
		for _, entry := range rows {
			row := entry.manifest
			projectRoot := entry.root
			if q := strings.ToLower(strings.TrimSpace(externalArg(args, "query"))); q != "" && !strings.Contains(strings.ToLower(row.Title), q) {
				continue
			}
			key := product.ProfileID + ":" + row.ID
			if seen[key] {
				continue
			}
			if token := claims.AccessToken; token != nil && !workspaceDashboardTokenAllows(claims, crewProfileID, row.ID) {
				continue
			}
			if strings.TrimSpace(row.Title) == "" {
				continue
			}
			// Admit directly from the manifest already read for this owner instead of
			// re-scanning the full registry and re-reading product.json/workflow.json
			// per project via resolveCrewProjectBinding (O(N^2) on project switches).
			var binding crewProjectBinding
			if owner == claims.UserID {
				if id, ok := projectIdentityOf(projectRoot); ok {
					if registered, conflict := registeredOwnerConflict(id, claims.UserID); conflict {
						log.Printf("[OWNER_MISMATCH] %s: %s/%s is registered to %q, not %q; refusing to open it as theirs", projectRoot, id.Product, id.Folder, registered, claims.UserID)
						continue
					}
				}
				binding = crewProjectBinding{
					OwnerID:       callerOwnerID,
					OwnedByCaller: true,
					Binding:       productConversationBinding{WorkspacePath: projectRoot, ResourceID: row.ID, Title: row.Title},
				}
			} else {
				if !projectSharingEnabled() {
					continue
				}
				coOwner := crewIsCoOwnerWithTeamSet(projectRoot, claims.UserID, callerTeamSet)
				if !coOwner && !crewBotAdmitsAny(projectRoot, callerOwnerID) {
					continue
				}
				binding = crewProjectBinding{
					OwnerID:       ownerPathID,
					OwnedByCaller: coOwner,
					CoOwner:       coOwner,
					Binding:       productConversationBinding{WorkspacePath: projectRoot, ResourceID: row.ID, Title: row.Title},
				}
			}
			doc := row
			// The Builder sidebar lists work this person builds. Run-only
			// shares are discovered through Dashboards and ordinary MCP lists.
			if navigation && !binding.OwnedByCaller {
				continue
			}
			// Read doc.ID's team.json at most once per project (live uncached header first),
			// skipping projects absent from callerTeamSet.knownTeamDirs (#7004).
			var (
				docTeamLoaded bool
				docTeamHdr    crewTeam
				docTeamRaw    []byte
				docTeamPath   string
				docTeamErr    error
			)
			loadDocTeamHeader := func() (crewTeam, []byte, string, error) {
				if docTeamLoaded {
					return docTeamHdr, docTeamRaw, docTeamPath, docTeamErr
				}
				docTeamLoaded = true
				if callerTeamSet != nil && !callerTeamSet.knownTeamDirs[doc.ID] {
					docTeamErr = os.ErrNotExist
					return crewTeam{}, nil, "", docTeamErr
				}
				docTeamHdr, docTeamRaw, docTeamPath, docTeamErr = readCrewTeamHeaderRaw(doc.ID)
				return docTeamHdr, docTeamRaw, docTeamPath, docTeamErr
			}
			// A Crew that lives on its owner's Mac is listed online for its owner and for the people who joined its
			// Team (owner, 5 Nov: "we only have crews"); no Run person (PLAT-856-509). Once moved
			// online it is an ordinary server Crew.
			relay, _ := crewroot.ReadSync(doc.ID)
			if relay != nil && (relay.Side != "server" || relay.Editing != "local") {
				relay = nil
			}
			if relay != nil && binding.OwnerID != claims.UserID {
				if hdr, _, _, err := loadDocTeamHeader(); err != nil || !hdr.member(claims.UserID) {
					continue
				}
				relay = nil // its Mac is the owner's: the member's row is an ordinary Crew row
			}
			seen[key] = true
			mode := apicontract.SidebarProjectModeRun
			if binding.OwnedByCaller {
				mode = apicontract.SidebarProjectModeBuilder
			}
			item := apicontract.WorkspaceNavigationItem{
				WorkspaceID:   key,
				ID:            doc.ID,
				ProfileID:     apicontract.SidebarProfileID(product.ProfileID),
				Name:          doc.displayTitle(),
				OwnedByCaller: binding.OwnerID == claims.UserID,
				OwnerName:     strings.SplitN(logUsernameForUserID(binding.OwnerID), "@", 2)[0],
				Mode:          mode,
				Location:      apicontract.SidebarProjectLocationServer,
			}
			if navigation {
				root := binding.Binding.WorkspacePath
				item.WorkspacePath = canonicalChatHistoryWorkspacePath(claims.UserID, root)
			} else if item.OwnedByCaller {
				item.Folder = localProjectFolder(binding.Binding.WorkspacePath)
			}
			if !IsLocalMode() {
				// The caller's role, for the Mac app's project list (#4331): owner, co_owner or user.
				item.Role = crewRoleOfWithTeamSet(binding.Binding.WorkspacePath, claims.UserID, callerTeamSet)
			}
			if IsLocalMode() {
				if live := crewTeamLocalNavigationLive(r.Context(), claims.UserID, doc.ID, liveReads); live != nil {
					item.TeamLive = live
				}
			} else if hdr, raw, path, err := loadDocTeamHeader(); err == nil {
				if crewTeamAgentsVisible(hdr, claims.UserID) {
					if team, err := decodeCrewTeamFull(doc.ID, path, raw); err == nil {
						began := time.Now()
						item.TeamLive = crewTeamLiveFor(r.Context(), team, teamAgentsByPerson(r.Context(), team, claims.UserID), claims.UserID).toWire()
						liveTime += time.Since(began)
						teams++
					}
				} else {
					crewTeamRecordHeaderOnly.Add(1)
				}
			}
			// A Team member's working copy on this Mac says whose Crew it is (owner, 10 Nov).
			if IsLocalMode() {
				if line := readCrewTeamState(doc.ID).sharedLine(); line != "" {
					item.SharedLine = line
				}

			}
			// A Team member's row says where their own agents here work (owner, 5 Nov: one working copy).
			// Someone else's Crew says whose it is in the same one line as a Team copy on a Mac.
			if binding.OwnerID != claims.UserID {
				line := "Shared by " + firstNonEmptyTrimmed(item.OwnerName, "a teammate")
				if where := crewTeamWhereFor(doc.ID, claims.UserID); where != "" {
					item.Where = apicontract.SidebarProjectWhere(where)
					suffix := map[string]string{"mac": " · On your Mac", "web": " · On the web"}[where]
					if where == "mac" && relay != nil {
						// Another person's Mac Crew: the Mac in this row is theirs, not yours (owner, 12 Nov).
						suffix = " · On their Mac"
					}
					line += suffix
				}
				item.SharedLine = line
			}
			// The owner sees how many of this Crew's agents others can message (PLAT-856-509).
			if n := len(readMacSharedAgents(doc.ID)); n > 0 && binding.OwnerID == claims.UserID {
				item.SharedAgents = n
			}
			if relay != nil {
				lastSeen, seenAt := crewMacLastSeen(binding.OwnerID, doc.ID, relay.PairID), ""
				if !lastSeen.IsZero() {
					seenAt = lastSeen.UTC().Format(time.RFC3339)
				}
				item.Location = apicontract.SidebarProjectLocationMac
				device, name := crewMacDisplayIdentity(binding.OwnerID, doc.ID, relay.PairID, relay.MacID, relay.MacName)
				machineKind, _ := crewMachineForProject(doc.ID)
				item.Mac = &apicontract.SidebarMacInfo{
					DeviceID:    device,
					Name:        name,
					MachineKind: machineKind,
					Online:      !lastSeen.IsZero() && time.Since(lastSeen) <= crewRelayDropAfter,
					LastSeen:    seenAt,
				}
				if state := readCrewMacState(doc.ID); state != nil {
					item.State = state
				}
			}
			items = append(items, item)
		}
	}
	// The caller's Remote Routes (#7963): their Mac and machine projects reached through this server. Only their own
	// phone and browser list them, under the machine's name; they are not online projects, so no other list has them
	// and an app or agent signed in with a token (the Mac app lists its own machines itself) does not get them.
	if navigation && !IsLocalMode() && claims.AccessToken == nil {
		query := strings.ToLower(strings.TrimSpace(externalArg(args, "query")))
		for _, row := range remoteRouteNavigationItems(claims, query) {
			route, relay := row.route, row.binding
			key := product.ProfileID + ":" + route.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			lastSeen, seenAt := crewMacLastSeen(claims.UserID, route.ID, relay.PairID), ""
			if !lastSeen.IsZero() {
				seenAt = lastSeen.UTC().Format(time.RFC3339)
			}
			device, name := crewMacDisplayIdentity(claims.UserID, route.ID, relay.PairID, relay.MacID, firstNonEmptyTrimmed(route.MachineName, relay.MacName))
			machineKind, _ := crewMachineForProject(route.ID)
			item := apicontract.WorkspaceNavigationItem{
				WorkspaceID:   key,
				ID:            route.ID,
				ProfileID:     apicontract.SidebarProfileID(product.ProfileID),
				Name:          firstNonEmptyTrimmed(route.Title, "Mac project"),
				OwnedByCaller: true,
				OwnerName:     strings.SplitN(logUsernameForUserID(claims.UserID), "@", 2)[0],
				Mode:          apicontract.SidebarProjectModeBuilder,
				Location:      apicontract.SidebarProjectLocationMac,
				WorkspacePath: remoteRouteWorkspacePrefix + route.ID,
				Role:          "owner",
				Mac: &apicontract.SidebarMacInfo{
					DeviceID:    device,
					Name:        name,
					MachineKind: firstNonEmptyTrimmed(machineKind, route.MachineKind),
					Online:      !lastSeen.IsZero() && time.Since(lastSeen) <= crewRelayDropAfter,
					LastSeen:    seenAt,
				},
			}
			if state := readCrewMacState(route.ID); state != nil {
				item.State = state
			}
			items = append(items, item)
		}
	}
	if navigation {
		macRelays := 0
		for _, item := range items {
			if item.Location == apicontract.SidebarProjectLocationMac {
				macRelays++
			}
		}
		device := clientDeviceClass(r.UserAgent())
		directTunnel := isDirectTunnelRequest(r)
		logOnChange("workspaces_nav|"+claims.UserID+"|"+device+"|"+strconv.FormatBool(directTunnel),
			"[WORKSPACES_LIST] event=navigation user=%s device=%s direct_tunnel=%t items=%d mac_relays=%d",
			sanitizeUserIDForPath(claims.UserID), device, directTunnel, len(items), macRelays)
	}
	externalJSON(w, apicontract.WorkspaceNavigationResponse{Workspaces: items})
}

// ownerHasCrewCoOwnedBy reports whether any of owner's projects of profile has callerID as a joined Team member. A listing
// failure answers true so the full path decides.
func ownerHasCrewCoOwnedBy(ctx context.Context, profile agentprofiles.Profile, owner, callerID string) bool {
	return ownerHasCrewCoOwnedByWithTeamSet(ctx, profile, owner, callerID, nil)
}

func ownerHasCrewCoOwnedByWithTeamSet(ctx context.Context, profile agentprofiles.Profile, owner, callerID string, teamSet *crewCallerTeamProjectSet) bool {
	paths, _, err := listProjectManifestPaths(ctx, defaultProductProjectStore(), owner, profile)
	if err != nil {
		return true
	}
	for _, candidate := range paths {
		if crewIsCoOwnerWithTeamSet(strings.TrimSuffix(candidate, "/product.json"), callerID, teamSet) {
			return true
		}
	}
	return false
}

func (api *StreamingAPI) handleWorkspaces(w http.ResponseWriter, r *http.Request) {
	var args map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&args); err != nil {
		externalError(w, 400, "invalid_arguments", "Send a workspace action.")
		return
	}
	if externalArg(args, "action") == "list" {
		claims := GetUserFromContext(r.Context())
		isStandardUser := claims != nil && strings.TrimSpace(claims.UserID) != "" && claims.AccessToken == nil && claims.Scope == "" &&
			claims.ExecutionPrincipal == nil && claims.BotRouteGrant == "" &&
			claims.Provider != "bot_owner" && claims.Provider != "bot_route" && claims.Provider != slackDMProvider && externalWorkspaceAllowed(claims)
		if externalArg(args, "detail") == "navigation" {
			if !isStandardUser {
				externalError(w, http.StatusForbidden, "forbidden", "Sign in to browse projects.")
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			encoded, _ := json.Marshal(args)
			writeSharedRead(w, r, "workspaces\x00"+claims.UserID+"\x00"+string(encoded), func(w http.ResponseWriter, r *http.Request) {
				api.listExternalWorkspaces(w, r, args, true)
			})
			return
		}
		if isStandardUser {
			encoded, _ := json.Marshal(args)
			writeSharedRead(w, r, "workspaces\x00"+claims.UserID+"\x00"+string(encoded), func(w http.ResponseWriter, r *http.Request) {
				api.listExternalWorkspaces(w, r, args, false)
			})
			return
		}
	}
	api.externalWorkspaceCall(w, r, args)
}

func workspaceTokenProjectID(id string) string {
	return strings.TrimPrefix(id, "work:")
}

func workspaceCreateTokenAllowed(claims *UserClaims) bool {
	if claims == nil {
		return false
	}
	if token := claims.AccessToken; token != nil {
		return token.AllCrews && token.Allows("crews:write") && token.BoundAgentID == "" && token.BoundAgentName == ""
	}
	return true
}

func workspaceOriginAllowed(claims *UserClaims, profileID string) bool {
	return productEnabled(profileID) && userAllowedProduct(claims, profileID)
}
