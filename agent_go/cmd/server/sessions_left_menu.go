package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
)

// workerChangeNotifier is an optional test hook so unit tests can assert worker-toggle notifications deterministically.
var workerChangeNotifier func(api *StreamingAPI, ctx context.Context, owner string, worker chatContextTab, on, tellWorker bool)

// ownLeftMenuProject resolves the calling chat's project and enforces owner-only / own-turn-only rules for
// in-chat left-menu configuration actions (rename, order, archive/unarchive, standalone worker toggle).
func (api *StreamingAPI) ownLeftMenuProject(ctx context.Context, userID, sessionID, workspacePath, action string, requireWrite bool) (codeChatProject, error) {
	if requireWrite && api.anotherPersonsTurn(sessionID, userID) {
		log.Printf("[SESSIONS_MENU] event=%s_refused person=%s session=%s reason=another_persons_turn", action, userID, sessionID)
		return codeChatProject{}, fmt.Errorf("only this agent's own person can change left-menu tabs, from their own chat")
	}
	project, err := api.codeChatsFor(ctx, userID, sessionID, workspacePath)
	if err != nil {
		log.Printf("[SESSIONS_MENU] event=%s_refused person=%s session=%s reason=project_unavailable", action, userID, sessionID)
		return codeChatProject{}, err
	}
	if project.OwnerID != userID {
		log.Printf("[SESSIONS_MENU] event=%s_refused person=%s project=%s reason=not_project_owner", action, userID, project.ProjectID)
		return codeChatProject{}, fmt.Errorf("only the owner of this project changes its tabs")
	}
	if requireWrite {
		if claims := GetUserFromContext(ctx); claims != nil && claims.AccessToken != nil {
			if !claims.AccessToken.Allows("crews:write") || !claims.AccessToken.AllowsCrew(workspaceTokenProjectID(project.ProjectID)) {
				log.Printf("[SESSIONS_MENU] event=%s_refused person=%s project=%s reason=token_disallowed", action, userID, project.ProjectID)
				return codeChatProject{}, fmt.Errorf("this connection does not allow changing this project's tabs")
			}
		}
	}
	return project, nil
}

// renameProjectChatTool implements sessions action=rename (rename_project_chat): renames any of the person's own tabs
// in the current project, matching manage_crew_chats action=side_rename.
func (api *StreamingAPI) renameProjectChatTool(ctx context.Context, userID, sessionID, workspacePath string, args map[string]interface{}) (string, error) {
	project, err := api.ownLeftMenuProject(ctx, userID, sessionID, workspacePath, "rename", true)
	if err != nil {
		return "", err
	}
	if !IsLocalMode() && crewRelayTwin(project.ProjectID) && userID == ownerOfCrewProjectID(project.ProjectID) {
		log.Printf("[SESSIONS_MENU] event=rename_refused person=%s project=%s reason=mac_hosted_project", userID, project.ProjectID)
		return "", fmt.Errorf("%s", crewChangeOnMacLine(project.ProjectID))
	}
	chat, err := project.findOwn(strings.TrimSpace(stringToolArg(args, "chat")))
	if err != nil {
		log.Printf("[SESSIONS_MENU] event=rename_refused person=%s project=%s chat=%q reason=chat_not_owned_or_found", userID, project.ProjectID, stringToolArg(args, "chat"))
		return "", err
	}
	rawName := strings.TrimSpace(stringToolArg(args, "name"))
	if len([]rune(rawName)) > productAgentNameMaxRunes {
		log.Printf("[SESSIONS_MENU] event=rename_refused person=%s project=%s tab=%s reason=name_too_long", userID, project.ProjectID, chat.Key)
		return "", fmt.Errorf("give the tab a name of at most %d characters", productAgentNameMaxRunes)
	}
	cleanName, err := normalizeChatHistoryTitle(rawName)
	if err != nil || cleanName == "" {
		log.Printf("[SESSIONS_MENU] event=rename_refused person=%s project=%s tab=%s reason=invalid_name", userID, project.ProjectID, chat.Key)
		return "", fmt.Errorf("give the tab a short name up to %d characters", productAgentNameMaxRunes)
	}
	if strings.TrimSpace(chat.SessionID) != "" {
		if err := RenameChatHistorySession(userID, chat.SessionID, project.Workspace, cleanName); err != nil {
			log.Printf("[SESSIONS_MENU] event=rename_refused person=%s project=%s tab=%s reason=history_rename_failed err=%q", userID, project.ProjectID, chat.Key, err.Error())
			return "", fmt.Errorf("could not rename that tab: %v", err)
		}
	}
	if err := setCodeTabName(ctx, userID, chat.Key, cleanName, project.ProfileID); err != nil {
		log.Printf("[SESSIONS_MENU] event=rename_refused person=%s project=%s tab=%s reason=identity_rename_failed err=%q", userID, project.ProjectID, chat.Key, err.Error())
		return "", fmt.Errorf("could not rename that tab: %v", err)
	}
	go api.refreshMacSharedPurposes(context.WithoutCancel(ctx), project.ProjectID)
	livefeed.Default.PublishProjectToUser(livefeed.AgentGroups, project.ProjectID, userID)
	log.Printf("[SESSIONS_MENU] event=rename person=%s project=%s tab=%s old_name=%q new_name=%q", userID, project.ProjectID, chat.Key, chat.Name, cleanName)
	return marshalToolJSON(map[string]interface{}{
		"renamed":  true,
		"id":       chat.ID,
		"old_name": chat.Name,
		"name":     cleanName,
		"next":     "The person's left menu shows the new name.",
	})
}

// orderProjectChatsTool implements sessions action=order (order_project_chats): reads (when order is omitted) or
// writes (when order is provided) the person's left-menu row and group order via handleSidebarAgentOrder, and syncs
// own-tab Position order via handleOrderAgentProfileSideChats so ungrouped and within-group order also take effect.
func (api *StreamingAPI) orderProjectChatsTool(ctx context.Context, userID, sessionID, workspacePath string, args map[string]interface{}) (string, error) {
	rawOrder, hasOrder := args["order"]
	hasOrder = hasOrder && rawOrder != nil
	project, err := api.ownLeftMenuProject(ctx, userID, sessionID, workspacePath, "order", hasOrder)
	if err != nil {
		return "", err
	}
	project.addMacTeammates(ctx, userID)
	store := defaultProductConversationRegistryStore()
	groups, _ := store.agentGroups(ctx, userID, project.ProfileID, project.ProjectID)
	groupNames := agentGroupNames(groups)
	chatByKey := map[string]codeChat{}
	for _, c := range project.Chats {
		chatByKey[c.Key] = c
	}
	for _, c := range project.OwnChats {
		chatByKey[c.Key] = c
	}
	describeOrder := func(entries []string) []map[string]interface{} {
		items := make([]map[string]interface{}, 0, len(entries))
		for _, entry := range entries {
			if name, ok := strings.CutPrefix(entry, "group:"); ok {
				items = append(items, map[string]interface{}{"entry": entry, "type": "group", "name": name})
				continue
			}
			if key, ok := strings.CutPrefix(entry, "agent:"); ok {
				item := map[string]interface{}{"entry": entry, "type": "agent"}
				if chat, found := chatByKey[key]; found {
					item["id"] = chat.ID
					item["name"] = chat.Name
				}
				items = append(items, item)
				continue
			}
			items = append(items, map[string]interface{}{"entry": entry, "type": "other"})
		}
		return items
	}
	request := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
	if !hasOrder {
		status, body := scheduleHandler(request, api.handleSidebarAgentOrder, http.MethodGet, "/api/agent-profiles/work/side-chats/sidebar-order", map[string]string{"id": project.ProfileID}, url.Values{"project_id": {project.ProjectID}}, nil)
		if status >= 400 {
			log.Printf("[SESSIONS_MENU] event=order_read_failed person=%s project=%s status=%d", userID, project.ProjectID, status)
			return "", fmt.Errorf("%s", laptopActionErrorText(string(body)))
		}
		var payload struct {
			Order []string `json:"order"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return "", err
		}
		if payload.Order == nil {
			payload.Order = []string{}
		}
		identities, _ := store.agentIdentities(ctx, userID, project.ProfileID, project.ProjectID)
		type tabPos struct {
			chat codeChat
			pos  int
		}
		ownTabs := make([]tabPos, 0, len(project.OwnChats))
		for _, c := range project.OwnChats {
			if c.Hidden {
				continue
			}
			ownTabs = append(ownTabs, tabPos{chat: c, pos: identities[c.Key].Position})
		}
		sort.SliceStable(ownTabs, func(i, j int) bool {
			a, b := ownTabs[i].pos, ownTabs[j].pos
			if (a > 0) != (b > 0) {
				return a > 0
			}
			if a != b {
				return a < b
			}
			return ownTabs[i].chat.Key < ownTabs[j].chat.Key
		})
		positions := make([]map[string]interface{}, 0, len(ownTabs))
		for _, t := range ownTabs {
			row := map[string]interface{}{"id": t.chat.ID, "name": t.chat.Name, "entry": "agent:" + t.chat.Key}
			if t.pos > 0 {
				row["position"] = t.pos
			}
			if t.chat.Group != "" {
				row["group"] = t.chat.Group
			}
			if t.chat.ForkedFrom != "" {
				row["parent"] = t.chat.ForkedFrom
			}
			positions = append(positions, row)
		}
		log.Printf("[SESSIONS_MENU] event=order_read person=%s project=%s entries=%d groups=%d", userID, project.ProjectID, len(payload.Order), len(groupNames))
		return marshalToolJSON(map[string]interface{}{
			"order":         payload.Order,
			"items":         describeOrder(payload.Order),
			"groups":        groupNames,
			"tab_positions": positions,
		})
	}

	entries, err := stringSliceToolArg(rawOrder)
	if err != nil {
		log.Printf("[SESSIONS_MENU] event=order_refused person=%s project=%s reason=invalid_order_arg", userID, project.ProjectID)
		return "", err
	}
	if len(entries) > sidebarOrderMaxEntries {
		log.Printf("[SESSIONS_MENU] event=order_refused person=%s project=%s reason=too_many_entries count=%d", userID, project.ProjectID, len(entries))
		return "", fmt.Errorf("at most %d order entries may be saved", sidebarOrderMaxEntries)
	}
	groupByLower := map[string]string{}
	for _, g := range groupNames {
		groupByLower[strings.ToLower(g)] = g
	}
	resolved := make([]string, 0, len(entries))
	seen := map[string]struct{}{}
	ownKeys := make([]string, 0, len(entries))
	seenOwn := map[string]struct{}{}
	for _, raw := range entries {
		item := strings.TrimSpace(raw)
		if item == "" {
			return "", fmt.Errorf("each order entry must be a non-empty group:<name> or agent id/name")
		}
		if groupRaw, isGroup := strings.CutPrefix(item, "group:"); isGroup {
			g := strings.TrimSpace(groupRaw)
			if g == "" {
				return "", fmt.Errorf("group entry is missing a group name")
			}
			canonical, ok := groupByLower[strings.ToLower(g)]
			if !ok {
				if len(groupNames) == 0 {
					return "", fmt.Errorf("no group %q in this project (this project has no groups yet)", g)
				}
				return "", fmt.Errorf("no group %q in this project (available groups: %s)", g, strings.Join(groupNames, ", "))
			}
			token := "group:" + canonical
			if _, dup := seen[token]; !dup {
				seen[token] = struct{}{}
				resolved = append(resolved, token)
			}
			continue
		}
		ref := strings.TrimSpace(strings.TrimPrefix(item, "agent:"))
		chat, findErr := project.findOwn(ref)
		if findErr != nil {
			chat, findErr = project.find(ref)
		}
		if findErr != nil {
			log.Printf("[SESSIONS_MENU] event=order_refused person=%s project=%s entry=%q reason=unknown_agent", userID, project.ProjectID, item)
			return "", findErr
		}
		token := "agent:" + chat.Key
		if _, dup := seen[token]; !dup {
			seen[token] = struct{}{}
			resolved = append(resolved, token)
		}
		if chat.OwnerID == userID && !chat.Teammate {
			if _, dup := seenOwn[chat.Key]; !dup {
				seenOwn[chat.Key] = struct{}{}
				ownKeys = append(ownKeys, chat.Key)
			}
		}
	}

	status, body := scheduleHandler(request, api.handleSidebarAgentOrder, http.MethodPost, "/api/agent-profiles/work/side-chats/sidebar-order", map[string]string{"id": project.ProfileID}, nil, map[string]any{
		"project_id": project.ProjectID,
		"order":      resolved,
	})
	if status >= 400 {
		log.Printf("[SESSIONS_MENU] event=order_refused person=%s project=%s status=%d reason=handler_error", userID, project.ProjectID, status)
		return "", fmt.Errorf("%s", laptopActionErrorText(string(body)))
	}
	var savedPayload struct {
		Order []string `json:"order"`
	}
	_ = json.Unmarshal(body, &savedPayload)
	if savedPayload.Order == nil {
		savedPayload.Order = []string{}
	}

	// Keep side-chat Positions aligned with the explicit agent order so both ungrouped top-level lists and
	// within-group / nested-child lists follow the new order. Preserve existing positioned tabs not named in this
	// call after the named ones; an explicit empty list clears both SidebarOrder and Positions.
	if len(resolved) == 0 || len(ownKeys) > 0 {
		mergedKeys := append([]string(nil), ownKeys...)
		if len(resolved) > 0 {
			identities, _ := store.agentIdentities(ctx, userID, project.ProfileID, project.ProjectID)
			type extra struct {
				key string
				pos int
			}
			var rest []extra
			for _, c := range project.OwnChats {
				if _, listed := seenOwn[c.Key]; listed {
					continue
				}
				if pos := identities[c.Key].Position; pos > 0 {
					rest = append(rest, extra{key: c.Key, pos: pos})
				}
			}
			sort.SliceStable(rest, func(i, j int) bool {
				if rest[i].pos != rest[j].pos {
					return rest[i].pos < rest[j].pos
				}
				return rest[i].key < rest[j].key
			})
			for _, r := range rest {
				mergedKeys = append(mergedKeys, r.key)
			}
		}
		if posStatus, posBody := scheduleHandler(request, api.handleOrderAgentProfileSideChats, http.MethodPost, "/api/agent-profiles/work/side-chats/order", map[string]string{"id": project.ProfileID}, nil, map[string]any{
			"project_id":        project.ProjectID,
			"conversation_keys": mergedKeys,
		}); posStatus >= 400 {
			log.Printf("[SESSIONS_MENU] event=order_positions_skipped person=%s project=%s status=%d reason=%q", userID, project.ProjectID, posStatus, laptopActionErrorText(string(posBody)))
		} else {
			livefeed.Default.PublishProjectToUser(livefeed.AgentGroups, project.ProjectID, userID)
		}
	}

	log.Printf("[SESSIONS_MENU] event=order_set person=%s project=%s entries=%d own_tabs=%d", userID, project.ProjectID, len(savedPayload.Order), len(ownKeys))
	next := "The person's left menu shows the new order."
	if len(savedPayload.Order) == 0 {
		next = "Cleared custom left-menu order; the menu returned to its default order."
	}
	return marshalToolJSON(map[string]interface{}{
		"order": savedPayload.Order,
		"items": describeOrder(savedPayload.Order),
		"next":  next,
	})
}

// archiveProjectChatTool implements sessions action=archive (pinned=false) and sessions action=unarchive (pinned=true)
// by wrapping handlePinAgentProfileSideChat for an own tab.
func (api *StreamingAPI) archiveProjectChatTool(ctx context.Context, userID, sessionID, workspacePath string, args map[string]interface{}, pinned bool) (string, error) {
	action := "archive"
	if pinned {
		action = "unarchive"
	}
	project, err := api.ownLeftMenuProject(ctx, userID, sessionID, workspacePath, action, true)
	if err != nil {
		return "", err
	}
	chat, err := project.findOwn(strings.TrimSpace(stringToolArg(args, "chat")))
	if err != nil {
		log.Printf("[SESSIONS_MENU] event=%s_refused person=%s project=%s chat=%q reason=chat_not_owned_or_found", action, userID, project.ProjectID, stringToolArg(args, "chat"))
		return "", err
	}
	request := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	status, body := scheduleHandler(request, api.handlePinAgentProfileSideChat, http.MethodPost, "/api/agent-profiles/work/side-chats/pin", map[string]string{"id": project.ProfileID}, nil, map[string]any{
		"project_id":       project.ProjectID,
		"conversation_key": chat.Key,
		"pinned":           pinned,
	})
	if status >= 400 {
		log.Printf("[SESSIONS_MENU] event=%s_refused person=%s project=%s tab=%s status=%d reason=handler_error", action, userID, project.ProjectID, chat.Key, status)
		return "", fmt.Errorf("%s", laptopActionErrorText(string(body)))
	}
	livefeed.Default.PublishProjectToUser(livefeed.AgentGroups, project.ProjectID, userID)
	log.Printf("[SESSIONS_MENU] event=%s person=%s project=%s tab=%s pinned=%t", action, userID, project.ProjectID, chat.Key, pinned)
	next := chat.Name + " is archived in the left menu (and removed from Team sharing if it was shared)."
	if pinned {
		next = chat.Name + " is back in the person's left menu (unarchiving does not re-share it with the Team)."
	}
	return marshalToolJSON(map[string]interface{}{
		"archived": !pinned,
		"id":       chat.ID,
		"name":     chat.Name,
		"next":     next,
	})
}

// setProjectChatWorkerTool implements sessions action=worker (set_project_chat_worker): toggles Worker mode on/off
// (and optional on_question) for an already-nested own child without reparenting it, notifying both parent and worker
// via tellWorkerChange whenever Worker mode changes (consistent with fork_parent.go and chat_context_options.go).
func (api *StreamingAPI) setProjectChatWorkerTool(ctx context.Context, userID, sessionID, workspacePath string, args map[string]interface{}) (string, error) {
	project, err := api.ownLeftMenuProject(ctx, userID, sessionID, workspacePath, "worker", true)
	if err != nil {
		return "", err
	}
	if !IsLocalMode() && crewRelayTwin(project.ProjectID) && userID == ownerOfCrewProjectID(project.ProjectID) {
		log.Printf("[SESSIONS_MENU] event=worker_refused person=%s project=%s reason=mac_hosted_project", userID, project.ProjectID)
		return "", fmt.Errorf("%s", crewChangeOnMacLine(project.ProjectID))
	}
	chat, err := project.findOwn(strings.TrimSpace(stringToolArg(args, "chat")))
	if err != nil {
		log.Printf("[SESSIONS_MENU] event=worker_refused person=%s project=%s chat=%q reason=chat_not_owned_or_found", userID, project.ProjectID, stringToolArg(args, "chat"))
		return "", err
	}
	workerVal, ok := args["worker"].(bool)
	if !ok {
		log.Printf("[SESSIONS_MENU] event=worker_refused person=%s project=%s tab=%s reason=missing_worker_bool", userID, project.ProjectID, chat.Key)
		return "", fmt.Errorf("worker (true or false) is required")
	}
	change := chatContextChange{Worker: &workerVal}
	if rawOnQ, hasOnQ := args["on_question"]; hasOnQ && rawOnQ != nil {
		mode := strings.TrimSpace(stringToolArg(args, "on_question"))
		if mode != "" {
			if !workerVal {
				return "", fmt.Errorf("on_question applies only when worker is true")
			}
			switch mode {
			case "wait":
				empty := ""
				change.OnQuestion = &empty
			case workerOnQuestionAssume:
				assume := workerOnQuestionAssume
				change.OnQuestion = &assume
			default:
				return "", fmt.Errorf("on_question must be wait or assume")
			}
		}
	}
	tab, found, err := crewTabForKey(ctx, userID, project.ProfileID, chat.Key, project.Workspace)
	if err != nil {
		return "", fmt.Errorf("couldn't read this project's agents; try again")
	}
	if !found || (tab.OwnerID != "" && tab.OwnerID != userID) {
		log.Printf("[SESSIONS_MENU] event=worker_refused person=%s project=%s tab=%s reason=tab_not_found", userID, project.ProjectID, chat.Key)
		return "", fmt.Errorf("that agent no longer exists or is not yours")
	}
	parentKey := strings.TrimSpace(tab.Identity.ForkedFrom)
	if parentKey == "" {
		log.Printf("[SESSIONS_MENU] event=worker_refused person=%s project=%s tab=%s reason=not_nested", userID, project.ProjectID, chat.Key)
		return "", fmt.Errorf("%s is not nested under another agent; nest it first with sessions action=move_out under=<parent> or sessions action=group op=move_under (a nested chat is always a worker)", chat.Name)
	}
	parentTab, parentFound, err := crewTabForKey(ctx, userID, project.ProfileID, parentKey, project.Workspace)
	if err != nil {
		return "", fmt.Errorf("couldn't read this project's agents; try again")
	}
	if !parentFound || (parentTab.OwnerID != "" && parentTab.OwnerID != userID) {
		log.Printf("[SESSIONS_MENU] event=worker_refused person=%s project=%s tab=%s parent=%s reason=parent_not_found", userID, project.ProjectID, chat.Key, parentKey)
		return "", fmt.Errorf("the agent %s sits under is no longer yours or no longer exists", chat.Name)
	}
	wasWorker := tab.Identity.workerOn()
	identity, err := defaultProductConversationRegistryStore().setChatContextOptions(ctx, userID, project.ProfileID, chat.Key, change, userID)
	if err != nil {
		return "", err
	}
	workerAfter := identity.workerOn()
	livefeed.Default.PublishProjectToUser(livefeed.AgentGroups, project.ProjectID, userID)
	if wasWorker != workerAfter {
		log.Printf("[WORKER] event=toggled chat=%s parent=%s worker_before=%t worker_after=%t", chat.Key, parentKey, wasWorker, workerAfter)
		updated := chatContextTab{ProfileID: project.ProfileID, Record: tab.Record, Identity: identity}
		if notify := workerChangeNotifier; notify != nil {
			go notify(api, context.WithoutCancel(ctx), userID, updated, workerAfter, true)
		} else {
			go api.tellWorkerChange(context.WithoutCancel(ctx), userID, updated, workerAfter, true)
		}
	}
	parentName := firstNonEmptyTrimmed(parentTab.Identity.Name, chat.ForkedFrom, "its parent")
	onQuestionOut := "wait"
	if identity.workerAssumes() {
		onQuestionOut = workerOnQuestionAssume
	}
	log.Printf("[SESSIONS_MENU] event=worker person=%s project=%s tab=%s parent=%s worker_before=%t worker_after=%t on_question=%q", userID, project.ProjectID, chat.Key, parentKey, wasWorker, workerAfter, identity.WorkerOnQuestion)
	next := fmt.Sprintf("%s is now a worker for %s; both chats have been notified.", chat.Name, parentName)
	if !workerAfter {
		next = fmt.Sprintf("%s is no longer a worker for %s and now sits at the top of the left menu; both chats have been notified.", chat.Name, parentName)
	} else if wasWorker == workerAfter {
		next = fmt.Sprintf("%s is already a worker for %s (on_question=%s).", chat.Name, parentName, onQuestionOut)
	}
	if !workerAfter && wasWorker == workerAfter {
		next = fmt.Sprintf("%s already has Worker mode off under %s.", chat.Name, parentName)
	}
	out := map[string]interface{}{
		"id":      chat.ID,
		"name":    chat.Name,
		"parent":  parentName,
		"worker":  workerAfter,
		"changed": wasWorker != workerAfter,
		"next":    next,
	}
	if workerAfter {
		out["on_question"] = onQuestionOut
	}
	return marshalToolJSON(out)
}

func marshalToolJSON(value interface{}) (string, error) {
	encoded, err := json.MarshalIndent(value, "", "  ")
	return string(encoded), err
}

func stringSliceToolArg(raw interface{}) ([]string, error) {
	switch list := raw.(type) {
	case []string:
		out := make([]string, len(list))
		copy(out, list)
		return out, nil
	case []interface{}:
		out := make([]string, 0, len(list))
		for _, item := range list {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("order must be a list of strings (group:<name> or agent id/name)")
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("order must be a list of strings (group:<name> or agent id/name)")
	}
}
