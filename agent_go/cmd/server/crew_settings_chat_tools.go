package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
)

// Crew chat uses the same settings services as the website and external MCP.
// Project and conversation selectors come from the turn, never tool arguments.
func (api *StreamingAPI) registerCrewSettingsChatTools(reg definitionToolRegistrar, gate *productToolGate, profile *resolvedAgentProfile, claims *UserClaims, readOnly bool, sessionID, root, baseURL string) error {
	if profile == nil || !isProjectProfileID(profile.Definition.ID) || readOnly || claims == nil || claims.UserID == "" {
		return nil
	}
	ref, ok := parseCrewPath(claims.UserID, root)
	if !ok || ref.Rest != "" {
		return nil
	}
	requestFor := func(ctx context.Context) (*http.Request, error) {
		if current := GetUserFromContext(ctx); current != nil && current.UserID != claims.UserID {
			return nil, errors.New("Use your own project chat to change its settings.")
		}
		// The authenticated turn owns consent. A native executor can supply
		// same-user context without its token, but cannot widen this turn.
		caller := claims
		if status, _ := externalCrewAuthorGate(caller); status != 0 {
			return nil, errors.New("Open a project you can build, or ask its owner to change these settings.")
		}
		current, found := resolveCrewPath(ctx, caller.UserID, ref.Root)
		if !found || crewAccessFor(caller, current) != crewAccessOwner {
			return nil, errors.New("Open a project you can build, or ask its owner to change these settings.")
		}
		return httptest.NewRequest(http.MethodPost, strings.TrimRight(baseURL, "/")+"/", nil).WithContext(context.WithValue(ctx, UserContextKey, caller)), nil
	}
	register := func(name, description string, props map[string]any, required []string, execute func(*http.Request, map[string]any) (string, error)) error {
		gate.Declare(name)
		schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
		if len(required) > 0 {
			schema["required"] = required
		}
		return reg.RegisterCustomToolWithTimeout(name, description, schema, func(ctx context.Context, args map[string]any) (out string, err error) {
			defer func() {
				log.Printf("[CREW_SETTINGS] tool=%s user=%q workspace=%q session=%q success=%t", name, claims.UserID, ref.Root, sessionID, err == nil)
			}()
			r, err := requestFor(ctx)
			if err != nil {
				return "", err
			}
			publicName := name
			if name == "manage_crew_model" {
				publicName = "manage_crew_chats"
			}
			// Keep the public dispatcher's connection consent as well as the
			// canonical handler's action-specific checks. Native registration
			// must not turn a run-only connection into browser/cost read access.
			if !externalTokenAllows(GetUserFromContext(r.Context()), externalTool{Name: publicName}) {
				return "", errors.New("This connection does not allow this operation. Use a connection with the same access as the project's settings page.")
			}
			manifest, err := readCrewProjectManifests(r.Context(), crewProfileID, ref.Root)
			if err != nil {
				return "", errors.New("This project is unavailable. Reopen it and try again.")
			}
			crew, _, _, found := api.externalCrewResolve(r.Context(), GetUserFromContext(r.Context()), manifest.ID)
			if !found || !workspacePathsMatchForUser(claims.UserID, crew.Binding.WorkspacePath, ref.Root) {
				return "", errors.New("This project is unavailable. Reopen it and try again.")
			}
			// Project selectors and unknown fields cannot change the binding,
			// even for a caller that bypasses schema validation.
			clean := map[string]any{}
			for key := range props {
				if value, exists := args[key]; exists {
					clean[key] = value
				}
			}
			clean["crew_id"] = manifest.ID
			return execute(r, clean)
		}, time.Minute, "workspace_advanced")
	}
	responseText := func(w *httptest.ResponseRecorder) (string, error) {
		body := strings.TrimSpace(w.Body.String())
		if w.Code >= 400 {
			return "", errors.New(laptopActionErrorText(body))
		}
		return body, nil
	}
	if schedulerAdminAllowed(claims) {
		if err := register("manage_schedules", "Read the pause for all schedules (scheduler_status), pause every schedule (pause_all), or resume every schedule (resume_all). This is one company-wide switch, not a pause for this project. Administrator only; change it only when the person asks.", map[string]any{
			"action": map[string]any{"type": "string", "enum": []string{"scheduler_status", "pause_all", "resume_all"}},
		}, []string{"action"}, func(r *http.Request, args map[string]any) (string, error) {
			w := httptest.NewRecorder()
			api.externalGlobalSchedulerCall(w, r, args)
			return responseText(w)
		}); err != nil {
			return err
		}
	}
	{
		actions := []string{"terminal"}
		if _, bound, err := localCrewRoots(ref.Root); bound && err == nil {
			actions = append(actions, "project_context", "native_list", "native_preview", "native_resume", "setup_scan", "setup_import")
		}
		if IsLocalMode() && !IsMultiUserMode() {
			actions = append(actions, "machine_chats_scan", "machine_chats_import", "claude_sessions", "place_claude_session")
		}
		if err := register("manage_crew_chats", "Recognize this existing local folder (project_context), list your own native Claude/Codex conversations (native_list), preview its history (native_preview), or copy a chosen native_id into its own private tab (native_resume). setup_scan lists the folder's Claude Code, Codex and Cursor setup (rules, agents, commands, MCP servers, .env, memory, scripts); setup_import brings the chosen setup_ids into this project without changing the folder. machine_chats_scan and machine_chats_import list and idempotently import recent Claude/Codex/Cursor chats (and create new private projects) on this Mac or a named connected SSH machine. claude_sessions lists live Claude Code Remote Control sessions; place_claude_session adds one to an owned Mac or SSH machine project. Found files are not a claim that they were loaded. The original account and current permissions apply; opening never starts a model turn. terminal shows the command that opens a copy of your own Claude chat in your terminal.", map[string]any{
			"action":               map[string]any{"type": "string", "enum": actions},
			"native_id":            externalString("Opaque id from native_list; required for native_preview or native_resume."),
			"setup_ids":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "For setup_import: ids from setup_scan. Include env only when the person asks for their .env keys."},
			"chat_id":              externalString("For terminal: your own chat ID from sessions list."),
			"machine":              externalString("For machine_chats_scan, machine_chats_import, or place_claude_session: connected SSH machine name or connection ID (omit for this Mac)."),
			"folders":              map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "For machine_chats_import: optional folder paths to import; omit to import all recent unimported folders."},
			"include_new_projects": map[string]any{"type": "boolean", "description": "For machine_chats_import: create private projects for new folders without a project yet (default true)."},
			"session_id":           externalString("For place_claude_session: live Claude Code session_id from claude_sessions."),
			"project_id":           externalString("For place_claude_session: target Mac or SSH machine project ID."),
			"connection_id":        externalString("For place_claude_session: optional SSH machine connection ID when targeting an SSH machine project."),
		}, []string{"action"}, func(r *http.Request, args map[string]any) (string, error) {
			switch externalArg(args, "action") {
			case "project_context", "native_list", "native_preview", "native_resume", "setup_scan", "setup_import", "terminal",
				"machine_chats_scan", "machine_chats_import", "claude_sessions", "place_claude_session":
			default:
				return "", errors.New("Choose project_context, native_list, native_preview, native_resume, machine_chats_scan, machine_chats_import, claude_sessions or place_claude_session.")
			}
			w := httptest.NewRecorder()
			api.externalCrewChatsCall(w, r, args)
			return responseText(w)
		}); err != nil {
			return err
		}
	}
	if agentprofiles.HasFeature(profile.Definition, "browser") {
		props := map[string]any{
			"action":     map[string]any{"type": "string", "enum": []string{"list", "setup", "select", "add", "remove", "disconnect"}},
			"browser_id": externalString("A browser from list; required for select, add and remove."),
		}
		if err := register("browser_connections", "List your own saved Chrome and Edge connections, get their setup link, select this project's main one, add or remove other browsers this project also uses at the same time (each its own Chrome or profile with its own sign-ins; agents pick one by name with browser=<name>), or disconnect them all from this project. Connect the browser once on the website if needed; disconnecting this project leaves your other projects connected. No browser credentials or tabs are returned.", props, []string{"action"}, func(r *http.Request, args map[string]any) (string, error) {
			switch externalArg(args, "action") {
			case "list", "setup", "select", "add", "remove", "disconnect":
			default:
				return "", errors.New("Choose list, setup, select, add, remove or disconnect.")
			}
			w := httptest.NewRecorder()
			api.externalBrowserConnectionsCall(w, r, args)
			return responseText(w)
		}); err != nil {
			return err
		}
	}
	if agentprofiles.HasFeature(profile.Definition, "costs") {
		if err := register("get_crew_costs", "Read this project's Costs and usage: total spend, tokens and calls, by day, activity and model. Uses the app's ledger and existing project owner access, including Team members. days defaults to 30 (at most 90); before pages back by UTC date.", map[string]any{"days": externalInteger(1, 90), "before": externalString("Only spend before this UTC date (YYYY-MM-DD).")}, nil, func(r *http.Request, args map[string]any) (string, error) {
			w := httptest.NewRecorder()
			api.externalCrewCosts(w, r, args)
			return responseText(w)
		}); err != nil {
			return err
		}
	}
	if agentprofiles.HasFeature(profile.Definition, "models") {
		return register("manage_crew_model", "Read the model choices and saved model of this chat (action=list), or change this chat's model when the person asks (action=set). Changes apply from the next message; this reply still uses the current model. Pass chat=<id or name> on action=set to change the engine, model_id, reasoning_effort and connection_id of a worker sitting under you in the left menu (applies from its next turn; refused if it was moved out, is not a worker, or is currently working). Use an engine/model_id and connection_id returned by list. Choose your own personal account or a company account available to you for this tab. An empty engine uses the project's fallback: the owner's last-used model. Other chats stay unchanged; when the project's owner picks a model, it also becomes that fallback. list also shows this chat's context: tokens used of its window, its account's plan limits and the offered switches. set takes idle_compaction (without engine only it changes). compact: summarise this chat's conversation once this reply ends, so the next message costs less.", map[string]any{
			"action":           map[string]any{"type": "string", "enum": []string{"list", "set", "compact"}},
			"chat":             externalString("Optional for action=set: id or name (from sessions action=list) of a worker sitting under you in the left menu, to change its engine, model_id, reasoning_effort and connection_id. Omit to change this chat."),
			"idle_compaction":  map[string]any{"type": "boolean", "description": "For set: Auto-compact when idle. " + idleCompactHint()},
			"compact_early":    map[string]any{"type": "boolean", "description": "For set: Compact at 400K. " + compactEarlyHint()},
			"access_mode":      map[string]any{"type": "string", "enum": []string{"auto", "auto_review"}, "description": "For set, this chat's mode: auto (the agent works without asking) or auto_review (the coding app's own reviewer approves each action; Claude Code, Cursor and Antigravity on the person's Mac only). What the chat can reach is the project's access (Folders on this Mac), not the mode. A tool can turn Auto-review on but never off: only the person turns it off, from the mode menu in the message box. Applies from the next message."},
			"reply_style":      map[string]any{"type": "string", "enum": chatReplyStyles, "description": "For set, how the person's agents write their replies, in all their chats: default, concise, explanatory, learning or proactive. The person's choice, also in the mode menu in the message box; change it only when they ask. Applies from the next message."},
			"unrelated_task":   map[string]any{"type": "string", "enum": chatUnrelatedTaskChoices, "description": "For set, what the person's agents do, in all their chats, when the person asks for work unrelated to a chat's task: ask (offer a new tab or here; the default), new_tab (open a new tab for it) or here (do it in this chat). The person's choice; change it only when they ask. Applies from the next message."},
			"next_steps":       map[string]any{"type": "boolean", "description": "For set: the summary and next-steps card under replies the person sends from the app (on by default). Change it only when they ask."},
			"message_limit":    map[string]any{"type": "object", "properties": map[string]any{"usd": map[string]any{"type": "number"}, "steps": map[string]any{"type": "integer"}}, "description": "For set, this chat's limit for each message: {\"usd\": dollars, \"steps\": tool steps}, 0 for no limit. A message that reaches either stops and says so; the count starts again with each message. The person's choice, also in the mode menu (Limit for each message); set it only when they ask."},
			"goal_plan":        map[string]any{"type": "boolean", "description": "For set: Suggest Goal or Plan first, letting the next-steps card offer Start as goal and Plan first for big work (on by default). Change it only when they ask."},
			"suggest_learning": map[string]any{"type": "boolean", "description": "For set: Suggest learning, letting the next-steps card offer a one-click learn pill when a durable lesson turns up (on by default; works only while next_steps is on; /learn always works). Change it only when they ask."},
			"track_steps":      map[string]any{"type": "boolean", "description": "For set: Track steps, asking the person's agents to keep a to-do list for work with several steps, shown above the message box (on by default). Change it only when they ask."},
			"worker":           map[string]any{"type": "boolean", "description": "For set, a chat under another chat only: true (the default) sends its questions to that parent chat instead of the person; false lets it ask the person. Change it only when they ask."},
			"engine":           map[string]any{"type": "string", "description": "Provider option from list. For set, an empty string uses the project's fallback (the owner's last-used model)."},
			"connection_id":    externalString("Your personal or available company account ID from provider_connections in list."),
			"model_id":         externalString("Model from that provider's offered models."),
			"reasoning_effort": externalString("Optional reasoning level offered for that provider."),
		}, []string{"action"}, func(r *http.Request, args map[string]any) (string, error) {
			crewID := externalArg(args, "crew_id")
			project, err := api.codeChatsFor(r.Context(), claims.UserID, sessionID, ref.Root)
			if err != nil {
				return "", err
			}
			choices, err := api.agentProfiles.Resolve(crewProfileID, 0, claims.UserID)
			if err != nil {
				return "", err
			}
			choices = limitProfileModelsToAccount(r.Context(), claims.UserID, profileWithAvailableProviders(choices))
			payload := map[string]any{"crew_id": crewID, "action": "list"}
			owner := productWorkspaceUserID(r.Context())
			switches, argErr := chatContextArgs(args)
			if argErr != nil {
				return "", argErr
			}
			contextReply := func(input chatContextRequest) (string, error) {
				// The same connection consent as the MCP chat actions: changing a chat needs crews:write.
				if caller := GetUserFromContext(r.Context()); caller != nil && caller.AccessToken != nil && !caller.AccessToken.Allows(crewChatActionScope(firstNonEmptyTrimmed(input.Action, "set_model"), "")) {
					return "", errors.New("This connection does not allow changing this chat. Use a connection with the same access as the project's settings page.")
				}
				input.SessionID = project.Self.SessionID
				status, out := api.applyChatContext(r.Context(), owner, input, true)
				if status >= http.StatusBadRequest {
					message, _ := out["error"].(string)
					return "", errors.New(message)
				}
				encoded, err := json.Marshal(out)
				return string(encoded), err
			}
			targetChat := project.Self
			isChildWorker := false
			switch externalArg(args, "action") {
			case "list":
			case "compact":
				if rawChat := externalArg(args, "chat"); rawChat != "" {
					foundChat, findErr := project.find(rawChat)
					if findErr != nil || foundChat.Key != project.Self.Key {
						return "", errors.New("compact applies to this chat only.")
					}
				}
				return contextReply(chatContextRequest{Action: externalArg(args, "action")})
			case "set":
				if rawChat := externalArg(args, "chat"); rawChat != "" {
					foundChat, findErr := project.find(rawChat)
					if findErr != nil {
						log.Printf("[WORKER] event=set_model_refused parent=%s target=%q reason=not_found", project.Self.Key, rawChat)
						return "", findErr
					}
					if foundChat.Key != project.Self.Key {
						if reason, refusal := api.childWorkerModelRefusal(r.Context(), claims.UserID, project, foundChat); refusal != "" {
							log.Printf("[WORKER] event=set_model_refused parent=%s child=%s reason=%s", project.Self.Key, foundChat.Key, reason)
							return "", errors.New(refusal)
						}
						if switches.changesSwitch() {
							log.Printf("[WORKER] event=set_model_refused parent=%s child=%s reason=switches_not_allowed", project.Self.Key, foundChat.Key)
							return "", errors.New("When changing a worker's model, pass only engine, model_id, reasoning_effort and connection_id.")
						}
						targetChat = foundChat
						isChildWorker = true
					}
				}
				_, hasEngine := args["engine"]
				if !hasEngine && switches.changesSwitch() {
					return contextReply(switches)
				}
				if !hasEngine {
					return "", errors.New("Choose an engine from list, or send an empty engine to use the project's fallback (the owner's last-used model).")
				}
				if engine := externalArg(args, "engine"); engine != "" {
					option, offered := findProviderOptionByID(choices.Runtime.ProviderOptions, engine)
					if !offered || (externalArg(args, "model_id") != "" && !providerOptionOffersModel(option, externalArg(args, "model_id"))) || (externalArg(args, "reasoning_effort") != "" && !reasoningEffortOffered(option, externalArg(args, "reasoning_effort"))) {
						if isChildWorker {
							log.Printf("[WORKER] event=set_model_refused parent=%s child=%s reason=invalid_model engine=%q model=%q effort=%q", project.Self.Key, targetChat.Key, engine, externalArg(args, "model_id"), externalArg(args, "reasoning_effort"))
						}
						return "", errors.New("Choose a provider, model and reasoning level offered by action=list.")
					}
				}
				payload = map[string]any{"crew_id": crewID, "action": "set_model", "chat_id": targetChat.SessionID, "engine": externalArg(args, "engine"), "model_id": externalArg(args, "model_id"), "reasoning_effort": externalArg(args, "reasoning_effort"), "connection_id": externalArg(args, "connection_id")}
			default:
				return "", errors.New("Choose list or set.")
			}
			w := httptest.NewRecorder()
			api.externalCrewChatsCall(w, r, payload)
			if w.Code >= 400 {
				if isChildWorker {
					log.Printf("[WORKER] event=set_model_refused parent=%s child=%s reason=handler_error status=%d", project.Self.Key, targetChat.Key, w.Code)
				}
				return "", errors.New(laptopActionErrorText(w.Body.String()))
			}
			var state map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
				return "", err
			}
			accounts, err := api.listProviderAccountViews(r.Context(), claims.UserID, false, providerAccountScope{Principal: claims.UserID, WorkspacePath: ref.Root, Product: profile.Definition.Product})
			if err != nil {
				return "", err
			}
			state["provider_connections"] = accounts
			state["provider_options"] = choices.Runtime.ProviderOptions
			state["this_chat"] = project.Self.Key
			state["next"] = "A saved model change applies from the next message."
			if isChildWorker {
				log.Printf("[WORKER] event=set_model parent=%s child=%s engine=%q model=%q effort=%q connection=%q", project.Self.Key, targetChat.Key, externalArg(args, "engine"), externalArg(args, "model_id"), externalArg(args, "reasoning_effort"), externalArg(args, "connection_id"))
				state["updated_chat"] = targetChat.Key
				state["updated_chat_name"] = targetChat.Name
				state["next"] = "Saved for " + targetChat.Name + "; it applies from its next turn."
			}
			if switches.changesSwitch() {
				if _, err := contextReply(switches); err != nil {
					return "", err
				}
			}
			if tab, own := chatContextTabForSession(r.Context(), owner, targetChat.SessionID); own {
				state["context"] = api.chatContextViewFor(r.Context(), owner, tab)
			}
			encoded, err := json.Marshal(state)
			return string(encoded), err
		})
	}
	return nil
}

// childWorkerModelRefusal says why a chat may not change another tab's model (#5792), or ("", "") when it may.
// Only a same-owner worker sitting directly under the caller in the left menu and currently idle is allowed.
func (api *StreamingAPI) childWorkerModelRefusal(ctx context.Context, userID string, project codeChatProject, chat codeChat) (string, string) {
	if chat.OwnerID != "" && chat.OwnerID != userID {
		return "other_owner", "that tab belongs to someone else"
	}
	identity, err := defaultProductConversationRegistryStore().agentIdentity(ctx, userID, project.ProfileID, chat.Key)
	if err != nil {
		return "read_failed", "could not read where " + chat.Name + " sits in the left menu"
	}
	if identity.ForkedFrom != project.Self.Key {
		if identity.ForkedFrom == "" {
			return "not_child", chat.Name + " is not under you in the left menu (or the person moved it out); ask the person to change its model in the app"
		}
		return "not_child", chat.Name + " sits under another agent in the left menu; only a worker under you can have its model changed from here"
	}
	if !identity.workerOn() {
		return "not_worker", chat.Name + " sits under you as its own agent, not your worker; ask the person to change its model or turn Worker on first"
	}
	if strings.TrimSpace(chat.SessionID) == "" {
		return "no_session", chat.Name + " has no active session yet"
	}
	if api.isSessionBusyForAutoNotification(chat.SessionID) {
		return "busy", chat.Name + " is still working; wait until its turn finishes before changing its model"
	}
	return "", ""
}
