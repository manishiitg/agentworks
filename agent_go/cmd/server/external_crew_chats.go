package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/platformtools"
)

// A person's own chats with a Crew over MCP, through the Crew screen's own
// conversation routes: list, read, start a new main chat, open or close side
// chats, delete an earlier chat, stop a running turn. Only the caller's own
// chats: the registry and chat history are per person.

// maxProjectChatsPerRequest only bounds how many tabs one request may list (reorder, share).
// A project has no limit on its number of tabs (owner, 20 Nov).
const maxProjectChatsPerRequest = 1000

// externalChatName validates the name an agent gives a new or renamed tab; a tab always has one.
func externalChatName(args map[string]any) (string, error) {
	name := strings.TrimSpace(externalArg(args, "name"))
	if name == "" {
		return "", fmt.Errorf("give the tab a name, a few words saying what this agent is for")
	}
	return normalizeChatHistoryTitle(name)
}

func externalCrewChatDefinitions(add func(string, string, bool, bool, map[string]any, ...string)) {
	add("manage_crew_chats", "Project chat tabs, as in the project screen. Owners see all owners' tabs; only the tab's owner can write, stop, rename, reset, close or change its model. Agent-to-agent messages use AgentBridge, never these chat controls. goal: set, show, pause, resume or clear a Codex goal on your own chat (goal=set|show|pause|resume|clear, objective for set); only your own chats, and a chat on another AI program is refused. list: your main chat, side chats and earlier chats. read: one chat's messages (chat_id or session_id from list). new: archive your main chat and start a fresh one. fork: copy a caller-owned chat_id into an independent tab, carrying saved history and native context where possible; optional name; optional engine, model_id, reasoning_effort, connection_id run the fork on that model (a new native session from the copied conversation; a bad choice makes no fork); no turn starts. Prefer fork for related work needing context. side_open / side_close: open (name required; optional engine, model_id, reasoning_effort, connection_id start the new agent on that model in the same call, with the checks of set_model, so a bad choice opens nothing; without them, chat_id names the chat it is opened from and the new agent starts on that chat's model) or preview removal of an agent; confirm with removal_confirmation and removal_choices only after the person approves the named effects. Conditional when_removed dependencies need a choice only when their prerequisite is removed. side_rename: give a chat a new name (chat_id, name); hand it work through its admitted AgentBridge address. set_model: give one chat (main or a side chat) its own model (engine, model_id, optional reasoning_effort), used by everything that reaches that chat; an empty engine uses the project's fallback: the owner's last-used model; when the project's owner picks a model, it also becomes that fallback; list shows each chat's own model. set_model also takes idle_compaction for that chat; without engine only it changes. list with chat_id adds that chat's context (tokens used of its window, its account's plan limits, the offered switches). compact: compact one of your chats now (summarise its conversation so the next message costs less); refused while it is busy. summary: what one of your chats kept when it was last compacted (Claude Code: its written summary; Codex: the earlier messages it kept). delete: remove an earlier chat (not the live main chat). stop: stop the turn running in one of your chats. tools: list exact native presentation/background schemas. tool: execute tool_name with arguments in an explicit chat_id from list; only your live chat can be used. project_context: names of instructions and skills found in an own existing local folder, not a loaded claim. native_list: own Claude/Codex/Cursor CLI conversations for the exact folder and available original accounts. native_preview: preview messages for a native_id from that list. native_resume: open native_id in a private tab; Claude/Codex copy independently, Cursor CLI continues the same conversation (close it in Cursor before sending here); no turn starts. terminal: show the command that opens a copy of your own Claude chat in your terminal; this chat keeps working here. Human confirmations remain in the chat.", true, false, map[string]any{
		"crew_id":              externalString("Project ID from workspace action=list. For native_list/native_preview before creation, use root_path instead."),
		"all_projects":         map[string]any{"type": "boolean", "description": "For list from a private project you own (not shared with co-owners, Users, a Team, or chat shares) only: true lists chat metadata (id, title, purpose, engine/model, activity) across all projects you own. Projects owned by others are excluded; shared projects are refused."},
		"project_id":           externalString("For list from a private project you own (not shared with co-owners, Users, a Team, or chat shares) only: optional owned project ID to inspect metadata for instead of all owned projects. Projects owned by others are refused."),
		"root_path":            externalString("For native_list/native_preview before creating a project: full existing folder path on your own Mac, instead of crew_id. Requires permission to create a project. Preview only; create the project with this folder, then native_resume to open the chosen conversation."),
		"recent_only":          map[string]any{"type": "boolean", "description": "For native_resume: explicitly import recent messages into a new provider conversation instead of copying native context. Use only when the person chooses this alternative. Older context stays in the original chat."},
		"native_id":            externalString("Opaque id from native_list, required for native_preview or native_resume. Owner-only local existing-folder projects. Opens a private chat tab (Claude/Codex: independent copy; Cursor CLI: only recent_only, its recent messages in a new chat). No model turn starts until you send a message."),
		"setup_ids":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "For setup_import: ids from setup_scan to bring in (rules, agents, commands, prompts, MCP servers, env, memory, scripts). Include env only when the person asks for their .env keys."},
		"preview_removal":      map[string]any{"type": "boolean", "description": "For side_close: inspect linked work without deleting. Always preview first."},
		"removal_confirmation": externalString("Confirmation from the removal preview, after the person confirms the listed effects."),
		"removal_choices":      map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Every preview dependency ID mapped to remove or a destination key offered by the server."},
		"action":               map[string]any{"type": "string", "enum": []any{"list", "read", "project_context", "native_list", "native_preview", "native_resume", "setup_scan", "setup_import", "terminal", "fork", "group", "new", "side_open", "side_close", "side_rename", "set_model", "compact", "summary", "delete", "stop", "goal", "tools", "tool", "machine_chats_scan", "machine_chats_import", "claude_sessions", "place_claude_session", "claude_ai_link"}},
		"enabled":              map[string]any{"type": "boolean", "description": "For claude_ai_link: true turns on Show on claude.ai (or Mirror Bridge for a paired teammate's own claude.ai), false turns it off; omit to inspect status."},
		"machine":              externalString("For machine_chats_scan, machine_chats_import, or place_claude_session: connected SSH machine name or connection ID (omit for this Mac)."),
		"folders":              map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "For machine_chats_import: optional subset of folder paths to import; omit to import all recent unimported folders."},
		"include_new_projects": map[string]any{"type": "boolean", "description": "For machine_chats_import: create private projects for new folders without an existing project yet (default true)."},
		"idle_compaction":      map[string]any{"type": "boolean", "description": "For set_model: Auto-compact when idle. " + idleCompactHint() + " On unless turned off. Omit to keep it."},
		"compact_early":        map[string]any{"type": "boolean", "description": "For set_model: Compact at 400K. " + compactEarlyHint()},
		"access_mode":          map[string]any{"type": "string", "enum": []string{"auto", "auto_review"}, "description": "For set_model, this chat's mode: auto (the agent works without asking) or auto_review (the coding app's own reviewer approves each action; Claude Code, Cursor and Antigravity on the person's Mac only). What the chat can reach is the project's access (Folders on this Mac), not the mode. A tool can turn Auto-review on but never off: only the person turns it off, from the mode menu in the message box. Applies from the next message."},
		"reply_style":          map[string]any{"type": "string", "enum": chatReplyStyles, "description": "For set_model, how the person's agents write their replies, in all their chats: default, concise, explanatory, learning or proactive. The person's choice; change it only when they ask. Applies from the next message."},
		"unrelated_task":       map[string]any{"type": "string", "enum": chatUnrelatedTaskChoices, "description": "For set_model, what the person's agents do, in all their chats, when the person asks for work unrelated to a chat's task: ask (offer a new tab or here; the default), new_tab (open a new tab for it) or here (do it in this chat). The person's choice; change it only when they ask. Applies from the next message."},
		"next_steps":           map[string]any{"type": "boolean", "description": "For set_model: the summary and next-steps card under replies the person sends from the app (on by default). Change it only when they ask."},
		"message_limit":        map[string]any{"type": "object", "properties": map[string]any{"usd": map[string]any{"type": "number"}, "steps": map[string]any{"type": "integer"}}, "description": "For set_model, this chat's limit for each message: {\"usd\": dollars, \"steps\": tool steps}, 0 for no limit. A message that reaches either stops and says so; the count starts again with each message. The person's choice, also in the mode menu (Limit for each message); set it only when they ask."},
		"goal_plan":            map[string]any{"type": "boolean", "description": "For set_model: Suggest Goal or Plan first, letting the next-steps card offer Start as goal and Plan first for big work (on by default). Change it only when they ask."},
		"track_steps":          map[string]any{"type": "boolean", "description": "For set_model: Track steps, asking the person's agents to keep a to-do list for work with several steps, shown above the message box (on by default). Change it only when they ask."},
		"worker":               map[string]any{"type": "boolean", "description": "For set_model, a chat under another chat only: true (the default) sends its questions to that parent chat instead of the person; false lets it ask the person. Change it only when they ask."},
		"engine":               externalString("For set_model, side_open and fork: a provider option of this project (e.g. claude-code, codex-cli; list shows them). set_model: empty uses the project's fallback, the owner's last-used model. side_open and fork: the new tab starts on it (fork: a new native session from the copied conversation)."),
		"model_id":             externalString("For set_model and side_open: a model of that provider."),
		"connection_id":        externalString("For set_model and side_open: your personal or available company account ID from provider_connections in the chats list. Only this chat uses it; an empty engine uses the project's fallback."),
		"reasoning_effort":     externalString("For set_model and side_open: optional reasoning level."),
		"name":                 externalString("A short tab name saying what the agent is for; required for side_open and side_rename."),
		"target_project":       externalString("For fork: optional destination project ID to fork this chat into instead of crew_id."),
		"chat_id":              externalString("main or a side chat id from list. For side_open: the chat the new agent is opened from (it starts on that chat's model)."),
		"group_op":             map[string]any{"type": "string", "enum": []any{"new", "move", "move_under", "rename", "ungroup"}, "description": "For action group, your own left-menu groups of this project's agents: new puts chat_id in a new group called name; move puts it in group (empty takes it out); move_under moves every eligible own chat in group under chat_id (removing group if empty); rename renames group to name; ungroup removes group."},
		"group":                externalString("For action group: the existing group (move, rename, ungroup, move_under)."),
		"make_worker":          map[string]any{"type": "boolean", "description": "For action group with group_op=move_under: true makes moved chats workers under chat_id (parent answers questions on parent-started turns and can manage their CLI/model/effort). Omit or false keeps each chat's current worker setting."},
		"goal":                 map[string]any{"type": "string", "enum": []any{"set", "show", "pause", "resume", "clear"}, "description": "For action goal: set a Codex goal (objective required), show it, pause, resume or clear it, on your own chat. Only your own chats; a chat on another AI program is refused."},
		"objective":            externalString("For goal=set: what the Codex goal should achieve, at most 4000 characters."),
		"tool_name":            externalString("Exact native name from tools."),
		"arguments":            map[string]any{"type": "object"},
		"session_id":           externalString("An earlier chat's session_id from list, for read or delete."),
	}, "action")
}

type externalCrewChat struct {
	OwnerID        string   `json:"owner_id,omitempty"`
	OwnerName      string   `json:"owner_name,omitempty"`
	CanWrite       bool     `json:"can_write"`
	Purpose        string   `json:"purpose,omitempty"`
	Examples       []string `json:"examples,omitempty"`
	Shared         bool     `json:"shared,omitempty"`
	IsDefaultAgent bool     `json:"is_default_agent"`
	ChatID         string   `json:"chat_id"`
	Name           string   `json:"name"`
	SessionID      string   `json:"session_id"`
	UpdatedAt      string   `json:"updated_at,omitempty"`
	key            string
}

// crewChats lists the caller's live chats with a Crew: main first.
func (api *StreamingAPI) crewChats(r *http.Request, userID, crewID, workspace string) []externalCrewChat {
	product, _, ok := projectProductForPath(workspace)
	if !ok {
		return nil
	}
	owned, err := crewViewTabs.records(r.Context(), userID, product.ProfileID, workspaceTokenProjectID(crewID), workspace, nil)
	if err != nil {
		return nil
	}
	chats := []externalCrewChat{}
	if !crewProjectOwnedByCaller(userID, workspace) {
		agents, err := crewShareAgents(r.Context(), userID, workspace, false)
		if err != nil {
			return nil
		}
		for _, agent := range agents {
			chats = append(chats, externalCrewChat{OwnerID: agent.tab.OwnerID, OwnerName: agent.OwnerName, ChatID: agent.ChatID, Name: agent.Name, Purpose: agent.Purpose, Examples: agent.Examples, Shared: true, SessionID: agent.tab.Record.SessionID, UpdatedAt: agent.tab.Record.UpdatedAt, key: agent.ChatID})
		}
	}
	for _, tab := range owned {
		record := tab.Record
		// /btw and /review copies are not tabs of the Builder tab list (as on the website).
		if hiddenFromTabStrip(record.ConversationKey) {
			continue
		}
		ownMain := tab.OwnerID == userID && (record.IsDefaultAgent || record.ConversationKey == crewOwnerDefaultChatKey(crewID, userID))
		chat := externalCrewChat{OwnerID: tab.OwnerID, OwnerName: crewOwnerDisplayName(tab.OwnerID), CanWrite: tab.OwnerID == userID, SessionID: record.SessionID, UpdatedAt: record.UpdatedAt, key: record.ConversationKey, IsDefaultAgent: ownMain}
		switch {
		case record.ConversationKey == crewID:
			chat.ChatID, chat.Name = "main", "Default agent"
		case strings.HasPrefix(record.ConversationKey, crewID+codeChatSideMarker):
			chat.ChatID = strings.TrimPrefix(record.ConversationKey, crewID+codeChatSideMarker)
			fallback := "Chat " + chat.ChatID
			if chat.IsDefaultAgent {
				fallback = "Default agent"
			}
			chat.Name = firstNonEmptyTrimmed(tab.Identity.Name, fallback)
		default:
			continue
		}
		chat.Purpose = tab.Identity.Purpose
		chat.Examples = tab.Identity.Examples
		if tab.Identity.Name != "" {
			chat.Name = tab.Identity.Name
		}
		chats = append(chats, chat)
	}
	sort.SliceStable(chats, func(i, j int) bool {
		return chats[i].UpdatedAt > chats[j].UpdatedAt
	})
	return chats
}

func findCrewChat(chats []externalCrewChat, id string) (externalCrewChat, bool) {
	for _, chat := range chats {
		if chat.ChatID == id || chat.SessionID == id {
			return chat, true
		}
	}
	return externalCrewChat{}, false
}

func crewChatActionScope(action, tool string, inputs ...map[string]any) string {
	scope := "crews:write"
	if action == "list" || action == "read" || action == "tools" || action == "project_context" || action == "native_list" || action == "machine_chats_scan" || action == "claude_sessions" {
		scope = "crews:read"
	}
	if action == "tool" {
		var args map[string]any
		if len(inputs) > 0 {
			args = inputs[0]
		}
		identity := crewSessionToolIdentity(tool, args)
		for _, read := range []string{"list_ui_capabilities", "get_ui_state"} {
			if identity == platformtools.Identity(read) {
				scope = "crews:read"
			}
		}
	}
	return scope
}

func crewSessionToolIdentity(name string, args map[string]any) string {
	if platformtools.IsFamily(name) {
		return name + "." + externalArg(args, "action")
	}
	return platformtools.Identity(name)
}

func (api *StreamingAPI) externalCrewChatsCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	ctx := r.Context()
	claims := GetUserFromContext(ctx)
	crewID, action := externalArg(args, "crew_id"), externalArg(args, "action")
	if t := claims.AccessToken; t != nil {
		params, _ := args["arguments"].(map[string]any)
		scope := crewChatActionScope(action, externalArg(args, "tool_name"), params)
		if !t.Allows(scope) || !t.AllowsCrew(workspaceTokenProjectID(crewID)) {
			externalError(w, 403, "insufficient_scope", "This connection does not allow "+action+" on this project.")
			return
		}
	}
	if action == "machine_chats_scan" || action == "machine_chats_import" || action == "claude_sessions" || action == "place_claude_session" {
		machineChatsAction(api, w, r, args)
		return
	}
	if action == "setup_scan" || action == "setup_import" {
		folderSetupAction(api, w, r, args)
		return
	}
	if action == "project_context" || action == "native_list" || action == "native_preview" || action == "native_resume" {
		localProjectRecognitionAction(api, w, r, args)
		return
	}
	crew, manifest, _, ok := api.externalCrewResolve(ctx, claims, crewID)
	if !ok {
		externalError(w, 404, "not_found", "Project not found or not allowed for this connection.")
		return
	}
	if action == "tools" || action == "tool" {
		api.externalCrewSessionToolsCall(w, r, args, crew)
		return
	}
	crewID = manifest.ID
	workspace := crew.Binding.WorkspacePath
	chats := api.crewChats(r, claims.UserID, crewID, workspace)
	if action == "read" && !crew.OwnedByCaller {
		id := firstNonEmptyTrimmed(externalArg(args, "chat_id"), externalArg(args, "session_id"))
		if chat, found := findCrewChat(chats, id); found && chat.Shared {
			sharedArgs := make(map[string]any, len(args)+1)
			for key, value := range args {
				sharedArgs[key] = value
			}
			sharedArgs["chat_id"] = chat.key
			if api.externalSharedCrewConversation(w, r, "read_chat", sharedArgs, crew, manifest) {
				return
			}
		}
	}
	// Groups are the caller's own layout, so a teammate's shared agent may be grouped too (#3288).
	// Exception: move_under changes fork parentage (giving the parent delete rights), so only the project owner may run it.
	if action == "group" {
		groupOp := strings.TrimSpace(externalArg(args, "group_op"))
		if groupOp == string(apicontract.AgentGroupOpMoveUnder) && !crew.OwnedByCaller {
			log.Printf("[AGENT_GROUPS] event=move_under_refused person=%s project=%s group=%q reason=not_project_owner", claims.UserID, crewID, externalArg(args, "group"))
			externalError(w, 403, "not_project_owner", "only the owner of this project moves its agents")
			return
		}
		edit := map[string]any{"project_id": crewID, "op": groupOp, "group": externalArg(args, "group"), "name": externalArg(args, "name")}
		if makeWorker, ok := args["make_worker"].(bool); ok {
			edit["make_worker"] = makeWorker
		}
		if id := externalArg(args, "chat_id"); id != "" {
			chat, found := findCrewChat(chats, id)
			if !found {
				externalError(w, 404, "chat_not_found", "Choose an agent's chat_id from list.")
				return
			}
			edit["key"] = chat.key
		}
		status, body := scheduleHandler(r, api.handleAgentGroups, http.MethodPost, "/api/agent-profiles/work/side-chats/groups", map[string]string{"id": manifest.Product}, nil, edit)
		externalScheduleRespond(w, status, body)
		return
	}
	if action != "list" && action != "read" {
		if chat, found := findCrewChat(chats, externalArg(args, "chat_id")); found && !chat.CanWrite {
			externalError(w, 403, "tab_owner", crewOwnerDisplayName(chat.OwnerID)+" controls this tab. Use your own tab or send its agent a message.")
			return
		}
	}
	respond := func(status int, body []byte) { externalScheduleRespond(w, status, body) }
	vars := map[string]string{"id": manifest.Product}
	earlier := func() []map[string]any {
		status, body := scheduleHandler(r, api.handleListAgentProfileConversations, http.MethodGet, "/api/agent-profiles/work/conversations", vars, url.Values{"conversation_key": {crewID}}, nil)
		if status >= 400 {
			return nil
		}
		var page struct {
			Previous []map[string]any `json:"previous"`
		}
		_ = json.Unmarshal(body, &page)
		return page.Previous
	}
	switch action {
	case "list":
		allProjects, _ := args["all_projects"].(bool)
		targetProjectID := strings.TrimSpace(externalArg(args, "project_id"))
		if allProjects || targetProjectID != "" {
			api.handleProjectManagerListChats(w, r, claims, crew, manifest, targetProjectID)
			return
		}
		if !crew.OwnedByCaller {
			externalJSON(w, map[string]any{"crew_id": crewID, "chats": chats})
			return
		}
		var models struct {
			ChatModels []AgentProfileChatModel `json:"chat_models"`
		}
		if status, body := scheduleHandler(r, api.handleAgentProfileChatModels, http.MethodGet, "/api/agent-profiles/work/chat-models", vars, url.Values{"project_id": {crewID}}, nil); status < 400 {
			_ = json.Unmarshal(body, &models)
		}
		accounts, err := api.listProviderAccountViews(ctx, claims.UserID, false, providerAccountScope{Principal: claims.UserID, WorkspacePath: workspace, Product: manifest.Product})
		if err != nil {
			externalError(w, 500, "accounts_unavailable", "Provider accounts could not be loaded. Try again.")
			return
		}
		choices, err := api.agentProfiles.Resolve(manifest.Product, 0, claims.UserID)
		if err != nil {
			externalError(w, 500, "models_unavailable", "Models could not be loaded.")
			return
		}
		choices = limitProfileModelsToAccount(ctx, claims.UserID, profileWithAvailableProviders(choices))
		out := map[string]any{"provider_connections": accounts, "provider_options": choices.Runtime.ProviderOptions, "crew_id": crewID, "chats": chats, "chat_models": models.ChatModels, "earlier": earlier()}
		if chat, found := findCrewChat(chats, externalArg(args, "chat_id")); found && chat.CanWrite {
			if tab, own := chatContextTabForSession(ctx, productWorkspaceUserID(ctx), chat.SessionID); own {
				out["context"] = api.chatContextViewFor(ctx, productWorkspaceUserID(ctx), tab)
			}
		}
		externalJSON(w, out)
	case "set_model":
		chat, found := findCrewChat(chats, externalArg(args, "chat_id"))
		if !found {
			externalError(w, 404, "chat_not_found", "Pass main or a side chat's chat_id from list.")
			return
		}
		switches, argErr := chatContextArgs(args)
		if argErr != nil {
			externalError(w, 400, "invalid_arguments", argErr.Error())
			return
		}
		_, hasEngine := args["engine"]
		if !hasEngine && !switches.changesSwitch() {
			externalError(w, 400, "invalid_arguments", "Send an engine (empty uses the project's fallback: the owner's last-used model), or idle_compaction.")
			return
		}
		if hasEngine {
			status, body := scheduleHandler(r, api.handleAgentProfileChatModels, http.MethodPost, "/api/agent-profiles/work/chat-models", vars, nil, map[string]string{
				"project_id": crewID, "conversation_key": chat.key, "engine": externalArg(args, "engine"),
				"model_id": externalArg(args, "model_id"), "reasoning_effort": externalArg(args, "reasoning_effort"), "connection_id": externalArg(args, "connection_id"),
			})
			if status >= 400 || !switches.changesSwitch() {
				respond(status, body)
				return
			}
		}
		api.externalChatContext(w, r, chat.SessionID, switches)
	case "summary":
		chat, found := findCrewChat(chats, externalArg(args, "chat_id"))
		if !found {
			externalError(w, 404, "chat_not_found", "Pass main or a side chat's chat_id from list.")
			return
		}
		owner := productWorkspaceUserID(ctx)
		tab, own := chatContextTabForSession(ctx, owner, chat.SessionID)
		if !own {
			externalError(w, 403, "not_owner", "Only this chat's owner can see its summaries.")
			return
		}
		summary, sumErr := api.chatCompactionSummary(ctx, owner, tab, time.Time{})
		if sumErr != nil {
			externalError(w, 404, "summary_unavailable", "This chat has no saved summary: it was not compacted in its current conversation, or its AI program keeps none.")
			return
		}
		externalJSON(w, map[string]any{"summary": summary})
	case "compact":
		chat, found := findCrewChat(chats, externalArg(args, "chat_id"))
		if !found {
			externalError(w, 404, "chat_not_found", "Pass main or a side chat's chat_id from list.")
			return
		}
		api.externalChatContext(w, r, chat.SessionID, chatContextRequest{Action: action})
	case "read":
		sessionID := externalArg(args, "session_id")
		if chatID := externalArg(args, "chat_id"); chatID != "" {
			chat, found := findCrewChat(chats, chatID)
			if !found {
				externalError(w, 404, "chat_not_found", "No live chat "+chatID+"; use action list.")
				return
			}
			sessionID = chat.SessionID
		} else {
			// An earlier chat must be one of this person's chats with this Crew.
			known := false
			for _, item := range earlier() {
				if id, _ := item["session_id"].(string); id != "" && id == sessionID {
					known = true
				}
			}
			if _, live := findCrewChat(chats, sessionID); !known && !live {
				externalError(w, 404, "chat_not_found", "No chat with that session_id; use action list.")
				return
			}
		}
		if private := api.crewSessionChatLimit(r, sessionID); private != nil {
			private.refuse(w, claims.UserID)
			return
		}
		data, err := ReadChatHistoryConversation(claims.UserID, sessionID, workspace)
		if err != nil {
			externalError(w, 404, "chat_not_found", "The chat's history is unavailable.")
			return
		}
		data, err = json.Marshal(api.nativeUsageResponse(r, sessionID, json.RawMessage(data)))
		if err != nil {
			externalError(w, 500, "chat_unavailable", "This chat could not be read.")
			return
		}
		if len(data) > externalRunPageBytes {
			externalJSON(w, map[string]any{"session_id": sessionID, "truncated": true, "note": "Only the newest part is shown.", "conversation_tail": string(data[len(data)-externalRunPageBytes:])})
			return
		}
		respond(http.StatusOK, data)
	case "claude_ai_link":
		sessionID := strings.TrimSpace(externalArg(args, "session_id"))
		if sessionID == "" {
			if chat, found := findCrewChat(chats, externalArg(args, "chat_id")); found {
				sessionID = strings.TrimSpace(chat.SessionID)
			}
		}
		if sessionID == "" {
			externalError(w, 400, "session_id_required", "Choose a chat_id or session_id to show on claude.ai.")
			return
		}
		if rawEnabled, hasEnabled := args["enabled"]; hasEnabled {
			enabled, ok := rawEnabled.(bool)
			if !ok {
				externalError(w, 400, "invalid_arguments", "enabled must be true or false.")
				return
			}
			bodyBytes, _ := json.Marshal(map[string]any{"session_id": sessionID, "enabled": enabled, "project_id": crewID})
			status, body := scheduleHandler(r, api.handleClaudeAILink, http.MethodPost, "/api/chat/claude-ai-link", vars, nil, bodyBytes)
			respond(status, body)
			return
		}
		status, body := scheduleHandler(r, api.handleClaudeAILink, http.MethodGet, "/api/chat/claude-ai-link", vars, url.Values{"session_id": {sessionID}, "project_id": {crewID}}, nil)
		respond(status, body)
	case "terminal":
		chat, found := findCrewChat(chats, externalArg(args, "chat_id"))
		if !found || chat.OwnerID != claims.UserID {
			externalError(w, 403, "tab_owner", "Choose one of your own chats.")
			return
		}
		terminalHandler := func(w http.ResponseWriter, req *http.Request) {
			req.Host = r.Host // The command must name the caller's saved connection, not httptest's default origin.
			api.handleChatTerminal(w, req)
		}
		status, body := scheduleHandler(r, terminalHandler, http.MethodGet, "/api/external/v1/chats/terminal", vars, url.Values{"conversation_key": {chat.key}, "action": {"command"}}, nil)
		respond(status, body)
	case "fork":
		chat, found := findCrewChat(chats, externalArg(args, "chat_id"))
		if !found {
			externalError(w, 404, "chat_not_found", "Choose a source chat_id from list.")
			return
		}
		tabModel, modelErr := newTabModelFromArgs(args)
		if modelErr != nil {
			externalError(w, 400, "invalid_arguments", modelErr.Error())
			return
		}
		targetProject := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(externalArg(args, "target_project")), "crew:"))
		destCrewID := crewID
		if targetProject != "" && targetProject != crewID {
			destCrewID = targetProject
		}
		if status, reason := api.refuseNewTabModel(r, manifest.Product, destCrewID, tabModel); status != 0 {
			externalError(w, status, "model_refused", reason+". Choose a provider, model and reasoning level offered by models action=list; no fork was made.")
			return
		}
		payload := map[string]any{"conversation_key": chat.key, "name": externalArg(args, "name")}
		if destCrewID != crewID {
			payload["target_project"] = destCrewID
		}
		status, body := scheduleHandler(r, api.handleForkCrewChat, http.MethodPost, "/api/agent-profiles/work/conversation/fork", vars, nil, payload)
		if status < 400 {
			body = api.applyForkModel(r, manifest.Product, destCrewID, tabModel, body)
		}
		respond(status, body)
	case "new":
		respond(scheduleHandler(r, api.handleRotateAgentProfileConversation, http.MethodPost, "/api/agent-profiles/work/conversation/new", vars, nil, AgentProfileConversationRequest{ConversationKey: crewID}))
	case "side_open":
		name, nameErr := externalChatName(args)
		if nameErr != nil {
			externalError(w, 400, "invalid_name", nameErr.Error())
			return
		}
		tabModel, modelErr := newTabModelFromArgs(args)
		if modelErr != nil {
			externalError(w, 400, "invalid_arguments", modelErr.Error())
			return
		}
		if status, reason := api.refuseNewTabModel(r, manifest.Product, crewID, tabModel); status != 0 {
			externalError(w, status, "model_refused", reason+". Choose a provider, model and reasoning level offered by models action=list; no tab was opened.")
			return
		}
		raw := make([]byte, 4)
		_, _ = rand.Read(raw)
		id := hex.EncodeToString(raw)
		open := AgentProfileConversationRequest{ConversationKey: crewID + codeChatSideMarker + id, Name: name}
		if opener, found := findCrewChat(chats, externalArg(args, "chat_id")); found && !tabModel.chosen() {
			open.OpenedFrom = opener.key // no model asked for: the new tab starts on its opener's model
		}
		status, body := scheduleHandler(r, api.handleResolveAgentProfileConversation, http.MethodPost, "/api/agent-profiles/work/conversation", vars, nil, open)
		if status >= 400 {
			respond(status, body)
			return
		}
		if status, body := api.applyNewTabModel(r, manifest.Product, crewID, id, tabModel); status >= 400 {
			externalError(w, status, "model_not_applied", "The tab "+name+" (chat_id "+id+") was opened but its model was not applied: "+strings.TrimSpace(string(body))+". Set it with models action=set, or close the tab.")
			return
		}
		reply := map[string]any{"crew_id": crewID, "chat_id": id, "name": name, "next": "Talk in it with workspace action=ask chat_id=" + id + "."}
		if tabModel.chosen() {
			reply["engine"], reply["model_id"], reply["reasoning_effort"] = tabModel.engine, tabModel.modelID, tabModel.effort
		}
		externalJSON(w, reply)
	case "side_rename":
		chat, found := findCrewChat(chats, externalArg(args, "chat_id"))
		name, nameErr := externalChatName(args)
		if !found || nameErr != nil || name == "" {
			externalError(w, 404, "chat_not_found", "Pass a chat's chat_id from list and a name up to 120 characters.")
			return
		}
		if err := RenameChatHistorySession(claims.UserID, chat.SessionID, workspace, name); err != nil {
			externalError(w, 502, "rename_failed", "The chat could not be renamed.")
			return
		}
		if err := setCodeTabName(ctx, claims.UserID, chat.key, name, manifest.Product); err != nil {
			externalError(w, 502, "rename_failed", "The chat could not be renamed.")
			return
		}
		externalJSON(w, map[string]any{"crew_id": crewID, "chat_id": chat.ChatID, "name": name})
	case "goal":
		api.externalCrewChatGoal(w, r, args, chats, vars, crewID)
	case "side_close", "stop":
		chat, found := findCrewChat(chats, externalArg(args, "chat_id"))
		if !found {
			externalError(w, 404, "chat_not_found", "Pass a chat_id from list.")
			return
		}
		if action == "side_close" {
			respond(scheduleHandler(r, api.handleCloseAgentProfileSideChat, http.MethodPost, "/api/agent-profiles/work/conversation/close", vars, nil, AgentProfileConversationRequest{ConversationKey: chat.key, PreviewRemoval: args["preview_removal"] == true, RemovalConfirmation: externalArg(args, "removal_confirmation"), RemovalChoices: removalChoicesFromArgs(args["removal_choices"])}))
			return
		}
		if !api.sessionStartedBy(chat.SessionID, claims.UserID) {
			externalError(w, 409, "not_running", "Nothing is running in that chat.")
			return
		}
		stop := func(w2 http.ResponseWriter, r2 *http.Request) {
			r2.Header.Set("X-Session-ID", chat.SessionID)
			api.handleStopSession(w2, r2)
		}
		// The website's stop handler answers in plain text; MCP gets a JSON reply (PLAT-856-398).
		status, body := scheduleHandler(r, stop, http.MethodPost, "/api/session/stop", nil, nil, map[string]any{})
		if status >= 400 {
			respond(status, body)
			return
		}
		externalJSON(w, map[string]any{"crew_id": crewID, "chat_id": chat.ChatID, "stopped": true})
	case "delete":
		sessionID := externalArg(args, "session_id")
		if sessionID == "" {
			externalError(w, 400, "invalid_arguments", "delete needs the session_id of an earlier chat.")
			return
		}
		respond(scheduleHandler(r, api.handleDeleteAgentProfileConversation, http.MethodDelete, "/api/agent-profiles/work/conversations/"+url.PathEscape(sessionID), map[string]string{"id": manifest.Product, "session_id": sessionID}, url.Values{"conversation_key": {crewID}}, nil))
	default:
		externalError(w, 400, "invalid_arguments", "Unknown action.")
	}
}

func crewSideChatCount(chats []externalCrewChat) int {
	n := 0
	for _, chat := range chats {
		if !chat.IsDefaultAgent {
			n++
		}
	}
	return n
}

func removalChoicesFromArgs(value any) map[string]string {
	raw, _ := json.Marshal(value)
	var choices map[string]string
	_ = json.Unmarshal(raw, &choices)
	return choices
}
