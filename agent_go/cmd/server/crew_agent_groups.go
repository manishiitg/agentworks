package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"

	"github.com/gorilla/mux"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// A person's own left-menu groups of a Crew's agents (#3288, owner 19 Nov). They are layout only: a group never
// changes who can open, message or change an agent. Members are agents by conversation key, the person's own or a
// teammate's agent shared with the Team; a fork is not a member of its own, it follows its parent in the menu.

const (
	agentGroupNameMaxRunes = 60
	agentGroupMembersMax   = 200
	agentGroupKeyMaxBytes  = 512
)

// agentGroupEdit is one change to the person's groups: new (put an agent in a new group), move (put it in an
// existing group, or take it out with an empty group), rename and ungroup.
type agentGroupEdit = apicontract.AgentGroupEdit

func agentGroupName(raw string) (string, error) {
	name := strings.Join(strings.Fields(raw), " ")
	if name == "" {
		return "", fmt.Errorf("Give the group a name.")
	}
	if len([]rune(name)) > agentGroupNameMaxRunes {
		return "", fmt.Errorf("Keep the group name under %d characters.", agentGroupNameMaxRunes)
	}
	return name, nil
}

// agentGroupFind returns the saved spelling of a group name, compared without case.
func agentGroupFind(members map[string]string, name string) (string, bool) {
	for _, group := range members {
		if strings.EqualFold(group, name) {
			return group, true
		}
	}
	return "", false
}

// agentGroups returns the person's groups of one project: conversation key → group name.
func (store productConversationRegistryStore) agentGroups(ctx context.Context, userID, profileID, projectID string) (map[string]string, error) {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	defer mutex.Unlock()
	document, err := store.directoryReadDocument(ctx, path)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for key, group := range document.AgentGroups[productConversationRegistryEntryKey(profileID, projectID)] {
		out[key] = group
	}
	return out, nil
}

// editAgentGroups applies one change and returns the project's groups after it. The server decides the names:
// a new group may not reuse a name, a move joins the existing group of that name, a rename may not take another's.
func (store productConversationRegistryStore) editAgentGroups(ctx context.Context, userID, profileID, projectID string, edit agentGroupEdit) (map[string]string, error) {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	defer mutex.Unlock()
	document, err := store.loadDocument(ctx, path)
	if err != nil {
		return nil, err
	}
	project := productConversationRegistryEntryKey(profileID, projectID)
	members := map[string]string{}
	for key, group := range document.AgentGroups[project] {
		members[key] = group
	}
	key := strings.TrimSpace(edit.Key)
	needKey := func() error {
		if key == "" || len(key) > agentGroupKeyMaxBytes {
			return fmt.Errorf("Choose the agent to move.")
		}
		if _, ok := members[key]; !ok && len(members) >= agentGroupMembersMax {
			return fmt.Errorf("You can group up to %d agents in one project.", agentGroupMembersMax)
		}
		return nil
	}
	existing := func(raw string) (string, error) {
		name, err := agentGroupName(raw)
		if err != nil {
			return "", err
		}
		saved, ok := agentGroupFind(members, name)
		if !ok {
			return "", fmt.Errorf("You have no group called %s.", name)
		}
		return saved, nil
	}
	switch strings.TrimSpace(string(edit.Op)) {
	case "new":
		if err := needKey(); err != nil {
			return nil, err
		}
		name, err := agentGroupName(edit.Name)
		if err != nil {
			return nil, err
		}
		if saved, ok := agentGroupFind(members, name); ok {
			return nil, fmt.Errorf("You already have a group called %s. Pick another name.", saved)
		}
		members[key] = name
	case "move":
		if err := needKey(); err != nil {
			return nil, err
		}
		if strings.TrimSpace(edit.Group) == "" {
			delete(members, key)
			break
		}
		group, err := existing(edit.Group)
		if err != nil {
			return nil, err
		}
		members[key] = group
	case "rename":
		group, err := existing(edit.Group)
		if err != nil {
			return nil, err
		}
		name, err := agentGroupName(edit.Name)
		if err != nil {
			return nil, err
		}
		if saved, ok := agentGroupFind(members, name); ok && !strings.EqualFold(saved, group) {
			return nil, fmt.Errorf("You already have a group called %s. Pick another name.", saved)
		}
		for member, current := range members {
			if current == group {
				members[member] = name
			}
		}
	case "ungroup":
		group, err := existing(edit.Group)
		if err != nil {
			return nil, err
		}
		for member, current := range members {
			if current == group {
				delete(members, member)
			}
		}
	default:
		return nil, fmt.Errorf("Choose new, move, move_under, rename or ungroup.")
	}
	if document.AgentGroups == nil {
		document.AgentGroups = map[string]map[string]string{}
	}
	if len(members) == 0 {
		delete(document.AgentGroups, project)
	} else {
		document.AgentGroups[project] = members
	}
	document.Version = productConversationRegistryVersion
	if err := store.writeDocument(ctx, path, document); err != nil {
		return nil, err
	}
	log.Printf("[AGENT_GROUPS] person=%s project=%s op=%s members=%d", userID, projectID, strings.TrimSpace(string(edit.Op)), len(members))
	// The menu read its groups when a new agent appeared, before a fork's group was saved here; tell it to read again.
	livefeed.Default.PublishProjectToUser(livefeed.AgentGroups, projectID, userID)
	return members, nil
}

// moveAgentGroupUnder moves every eligible own chat in groupName under targetKey via setForkParent, then removes each
// moved chat from the group (dissolving the group once empty; skipped chats stay together in the group, #5784).
// When makeWorker is true (#5816), moved chats become workers under targetKey; otherwise their existing worker flag stays.
func (api *StreamingAPI) moveAgentGroupUnder(ctx context.Context, userID, profileID, projectID, workspacePath, groupName, targetKey string, makeWorker bool) (apicontract.AgentGroupsResponse, int, string) {
	store := defaultProductConversationRegistryStore()
	name, err := agentGroupName(groupName)
	if err != nil {
		return apicontract.AgentGroupsResponse{}, http.StatusUnprocessableEntity, err.Error()
	}
	targetKey = strings.TrimSpace(targetKey)
	if targetKey == "" || crewResourceProjectID(targetKey) != projectID {
		log.Printf("[AGENT_GROUPS] event=move_under_refused person=%s project=%s group=%q target=%q reason=invalid_target", userID, projectID, name, targetKey)
		return apicontract.AgentGroupsResponse{}, http.StatusBadRequest, "Choose one of this project's agents to move the group under."
	}
	home, ok, err := crewTabForKey(ctx, userID, profileID, targetKey, workspacePath)
	if err != nil {
		return apicontract.AgentGroupsResponse{}, http.StatusServiceUnavailable, "Couldn't read this project's agents. Try again."
	}
	if !ok || (home.OwnerID != "" && home.OwnerID != userID) {
		log.Printf("[AGENT_GROUPS] event=move_under_refused person=%s project=%s group=%q target=%s reason=target_not_owned", userID, projectID, name, targetKey)
		return apicontract.AgentGroupsResponse{}, http.StatusNotFound, "Choose one of your own agents in this project."
	}

	currentGroups, err := store.agentGroups(ctx, userID, profileID, projectID)
	if err != nil {
		return apicontract.AgentGroupsResponse{}, http.StatusServiceUnavailable, "Groups are temporarily unavailable. Try again."
	}
	savedGroup, found := agentGroupFind(currentGroups, name)
	if !found {
		return apicontract.AgentGroupsResponse{}, http.StatusUnprocessableEntity, fmt.Sprintf("You have no group called %s.", name)
	}
	memberKeys := []string{}
	for key, group := range currentGroups {
		if group == savedGroup {
			memberKeys = append(memberKeys, key)
		}
	}
	sort.Strings(memberKeys)

	moved := []string{}
	skipped := []apicontract.AgentGroupMoveSkipped{}
	movedSet := map[string]bool{}
	for _, key := range memberKeys {
		// If the destination parent itself sits in the group, leave it in place without reporting it as a skipped failure.
		if key == targetKey {
			continue
		}
		status, reason := api.setForkParent(ctx, userID, profileID, projectID, workspacePath, key, targetKey, makeWorker)
		if status != 0 {
			log.Printf("[AGENT_GROUPS] event=move_under_skipped person=%s project=%s group=%q chat=%s target=%s status=%d reason=%q", userID, projectID, savedGroup, key, targetKey, status, reason)
			skipped = append(skipped, apicontract.AgentGroupMoveSkipped{Key: key, Reason: reason})
			continue
		}
		moved = append(moved, key)
		movedSet[key] = true
	}

	// Persist group cleanup under the registry mutex: drop every moved member (dissolving the group when all moved,
	// keeping any skipped members together in savedGroup).
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	document, err := store.loadDocument(ctx, path)
	if err != nil {
		mutex.Unlock()
		return apicontract.AgentGroupsResponse{}, http.StatusServiceUnavailable, "Groups are temporarily unavailable. Try again."
	}
	project := productConversationRegistryEntryKey(profileID, projectID)
	members := map[string]string{}
	for key, group := range document.AgentGroups[project] {
		if group == savedGroup && movedSet[key] {
			continue
		}
		members[key] = group
	}
	if document.AgentGroups == nil {
		document.AgentGroups = map[string]map[string]string{}
	}
	if len(members) == 0 {
		delete(document.AgentGroups, project)
	} else {
		document.AgentGroups[project] = members
	}
	document.Version = productConversationRegistryVersion
	if err := store.writeDocument(ctx, path, document); err != nil {
		mutex.Unlock()
		return apicontract.AgentGroupsResponse{}, http.StatusInternalServerError, err.Error()
	}
	mutex.Unlock()

	log.Printf("[AGENT_GROUPS] event=move_under person=%s project=%s group=%q target=%s make_worker=%t moved=%d skipped=%d remaining_members=%d", userID, projectID, savedGroup, targetKey, makeWorker, len(moved), len(skipped), len(members))
	livefeed.Default.PublishProjectToUser(livefeed.AgentGroups, projectID, userID)
	return apicontract.AgentGroupsResponse{Groups: members, Moved: moved, Skipped: skipped}, 0, ""
}

// agentGroupNames lists the groups' names in the order the menu shows them.
func agentGroupNames(members map[string]string) []string {
	seen := map[string]bool{}
	names := []string{}
	for _, group := range members {
		if !seen[group] {
			seen[group] = true
			names = append(names, group)
		}
	}
	sort.Slice(names, func(i, j int) bool { return strings.ToLower(names[i]) < strings.ToLower(names[j]) })
	return names
}

// handleAgentGroups reads (GET ?project_id=) or changes (POST agentGroupEdit + project_id) the caller's own groups
// of one Crew's agents: /api/agent-profiles/{id}/side-chats/groups. Both answer {"groups": {conversation key: name}}.
func (api *StreamingAPI) handleAgentGroups(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var input apicontract.AgentGroupEditRequest
	if r.Method == http.MethodPost {
		if err := json.NewDecoder(io.LimitReader(r.Body, maxAgentProfileRequestBytes)).Decode(&input); err != nil {
			writeAgentProfileError(w, http.StatusBadRequest, "send the project and the change to its groups")
			return
		}
	} else {
		input.ProjectID = r.URL.Query().Get("project_id")
	}
	projectID := strings.TrimSpace(input.ProjectID)
	caller := GetUserIDFromContext(r.Context())
	ownerRelay := api.crewMacTwinForOwner(r, projectID)
	memberPair, memberRelay := "", false
	if !ownerRelay && !IsLocalMode() && crewChatWebsiteClaims(GetUserFromContext(r.Context())) {
		memberPair, memberRelay = crewTeamMemberMacPair(projectID, caller)
	}
	if ownerRelay || memberRelay || (r.Method == http.MethodPost && strings.TrimSpace(string(input.AgentGroupEdit.Op)) == string(apicontract.AgentGroupOpMoveUnder) && crewTeamMemberOnMac(projectID, caller)) {
		if r.Method == http.MethodPost {
			writeAgentProfileError(w, http.StatusConflict, "Arrange this project's agents on your Mac.")
			return
		}
		groups := map[string]string{}
		if b, err := api.crewChatPair(r, projectID, memberPair); err == nil && b.Mode == "relay" && crewMacSocketFor(caller, projectID, b.PairID) != nil {
			result := api.callCrewMac(r, projectID, crewChatCall{Operation: "agent_groups"})
			var payload struct {
				Groups    map[string]string `json:"groups"`
				TabGroups map[string]string `json:"tab_groups"`
			}
			if result.Status == http.StatusOK && json.Unmarshal(result.Body, &payload) == nil {
				if len(payload.TabGroups) > 0 {
					for tabKey, group := range payload.TabGroups {
						if strings.HasPrefix(tabKey, "team:") {
							serverKey := strings.TrimPrefix(tabKey, "team:")
							if strings.HasPrefix(serverKey, projectID+codeChatSideMarker) {
								groups[serverKey] = group
							}
							continue
						}
						if ownerRelay {
							if tabKey == macDefaultTab {
								groups[projectID] = group
							} else if crewMacTabID(tabKey) {
								groups[projectID+codeChatSideMarker+tabKey] = group
							}
						} else if tabKey == macDefaultTab || crewMacTabID(tabKey) {
							row := crewMacTabRow(projectID, crewMacTeamTab{Person: caller, Tab: tabKey})
							groups[row.ConversationKey] = group
						}
					}
				} else {
					for rawKey, group := range payload.Groups {
						if ownerRelay && b.PeerProjectID != "" {
							if rawKey == b.PeerProjectID {
								groups[projectID] = group
							} else if base, id, ok := strings.Cut(rawKey, codeChatSideMarker); ok && base == b.PeerProjectID && crewMacTabID(id) {
								groups[projectID+codeChatSideMarker+id] = group
							} else if base, serverKey, ok := strings.Cut(rawKey, ":team:"); ok && base == b.PeerProjectID && strings.HasPrefix(serverKey, projectID+codeChatSideMarker) {
								groups[serverKey] = group
							}
						} else if memberRelay {
							if _, serverKey, ok := strings.Cut(rawKey, ":team:"); ok && strings.HasPrefix(serverKey, projectID+codeChatSideMarker) {
								groups[serverKey] = group
							} else if _, id, ok := strings.Cut(rawKey, codeChatSideMarker); ok && crewMacTabID(id) {
								row := crewMacTabRow(projectID, crewMacTeamTab{Person: caller, Tab: id})
								groups[row.ConversationKey] = group
							} else if rawKey != "" && !strings.Contains(rawKey, ":") {
								row := crewMacTabRow(projectID, crewMacTeamTab{Person: caller, Tab: macDefaultTab})
								groups[row.ConversationKey] = group
							}
						}
					}
				}
			}
		}
		writeAgentProfileJSON(w, http.StatusOK, apicontract.AgentGroupsResponse{Groups: groups})
		return
	}
	userID, slot, ok := api.agentProfileConversationSlot(w, r, projectID)
	if !ok {
		return
	}
	if mux.Vars(r)["id"] != crewProfileID || !limitsSideChats(slot.profile.ID) {
		writeAgentProfileError(w, http.StatusBadRequest, "only a project's agents can be grouped")
		return
	}
	store := defaultProductConversationRegistryStore()
	var groups map[string]string
	var err error
	if r.Method == http.MethodPost {
		if strings.TrimSpace(string(input.AgentGroupEdit.Op)) == string(apicontract.AgentGroupOpMoveUnder) {
			resp, status, reason := api.moveAgentGroupUnder(r.Context(), userID, slot.profile.ID, projectID, slot.binding.WorkspacePath, input.AgentGroupEdit.Group, input.AgentGroupEdit.Key, input.AgentGroupEdit.MakeWorker)
			if status != 0 {
				writeAgentProfileError(w, status, reason)
				return
			}
			writeAgentProfileJSON(w, http.StatusOK, resp)
			return
		}
		groups, err = store.editAgentGroups(r.Context(), userID, slot.profile.ID, projectID, input.AgentGroupEdit)
		if err != nil {
			writeAgentProfileError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
	} else if groups, err = store.agentGroups(r.Context(), userID, slot.profile.ID, projectID); err != nil {
		writeAgentProfileError(w, http.StatusServiceUnavailable, "Groups are temporarily unavailable. Try again.")
		return
	}
	writeAgentProfileJSON(w, http.StatusOK, apicontract.AgentGroupsResponse{Groups: groups})
}
