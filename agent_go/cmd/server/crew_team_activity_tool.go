package server

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// A chat/MCP tool posts only as its actual registered session. The model never
// selects a different agent_id, even another agent owned by the same person.
func (api *StreamingAPI) crewTeamActivityAgentForSession(ctx context.Context, caller *UserClaims, connection *desktopConnection, localProject, project, sessionID, sourceKey string) (crewTeamRegisteredAgent, error) {
	doc, key, err := crewSessionChatRecord(ctx, caller, localProject, sessionID)
	if err != nil {
		return crewTeamRegisteredAgent{}, err
	}
	// Another person's ask runs in the agent's own chat (one agent, one chat, #3469). Its source comes only from the
	// server-owned ask provenance, never from a model argument, and must be this very chat.
	if sourceKey != "" && sourceKey != key {
		return crewTeamRegisteredAgent{}, fmt.Errorf("This shared agent's own chat is not available")
	}
	actor := crewTeamRegisteredAgent{OwnerID: caller.UserID, ChatKey: key, Name: doc.Entries[productConversationRegistryEntryKey(crewProfileID, key)].Title}
	if actor.Name == "" {
		actor.Name = "Agent"
	}
	if connection == nil {
		team, err := readCrewTeam(project)
		if err != nil || !crewTeamAgentsVisible(team, caller.UserID) {
			return crewTeamRegisteredAgent{}, fmt.Errorf("This project's Team is not available to you")
		}
		for _, agent := range team.Agents {
			if agent.OwnerID == caller.UserID && agent.ChatKey == key {
				actor = agent
				break
			}
		}
	} else {
		tab := strings.TrimPrefix(key, localProject+codeChatSideMarker)
		if key == localProject || key == crewOwnerDefaultAgentKey(localProject) {
			tab = macDefaultTab
		}
		var result struct {
			People []crewTeamAgentsPerson `json:"people"`
		}
		if err := crewTeamRemoteJSON(ctx, caller.UserID, *connection, http.MethodGet, "/api/crew-teams/"+url.PathEscape(project)+"/agents", nil, &result); err != nil {
			return crewTeamRegisteredAgent{}, err
		}
		actor.ChatKey = project + codeChatSideMarker + tab
		for _, person := range result.People {
			if person.You {
				for _, agent := range person.Agents {
					// On a machine, its tab is in the Team under the Mac project's name for it (crew_machine_chats.go).
					if agent.Tab == tab || crewMachineTab(agent.Tab) && agent.Tab[len("ssh-00000000-"):] == tab {
						actor.ID, actor.ChatKey, actor.Name, actor.InTeam, actor.People, actor.Shared = agent.ID, agent.ChatKey, agent.Name, agent.InTeam, agent.People, agent.Shared
					}
				}
			}
		}
	}
	if sourceKey != "" && actor.private() {
		return crewTeamRegisteredAgent{}, fmt.Errorf("A shared ask cannot post Only-you activity. Post from your own chat")
	}
	return actor, nil
}

// Missing registry rows may post privately only after proving the caller owns
// the native chat. A paired Mac vouches only for its own owner's local chats.
func (api *StreamingAPI) crewTeamActivityActorForRequest(r *http.Request, team crewTeam, person, id, key, name string) (crewTeamRegisteredAgent, error) {
	if id != "" {
		actor, ok := team.Agents[id]
		if !ok || actor.OwnerID != person {
			return crewTeamRegisteredAgent{}, fmt.Errorf("Not your agent")
		}
		return actor, nil
	}
	if crewResourceProjectID(key) != team.ProjectID {
		return crewTeamRegisteredAgent{}, fmt.Errorf("Not this project's own chat")
	}
	if person == team.OwnerID && crewMacPairSent(r, team.ProjectID) {
		tab := strings.TrimPrefix(key, team.ProjectID+codeChatSideMarker)
		if !crewMacTabID(tab) {
			return crewTeamRegisteredAgent{}, fmt.Errorf("Invalid chat")
		}
		return crewTeamRegisteredAgent{OwnerID: person, ChatKey: key, Name: crewMacTabName(name)}, nil
	}
	path := productConversationRegistryPath(person)
	mu := productConversationRegistryMutex(path)
	mu.Lock()
	doc, err := defaultProductConversationRegistryStore().loadDocument(r.Context(), path)
	mu.Unlock()
	if err != nil {
		return crewTeamRegisteredAgent{}, err
	}
	record, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, key)]
	if !ok || record.ConversationKey != key || record.SessionID == "" || record.ProfileID != crewProfileID {
		return crewTeamRegisteredAgent{}, fmt.Errorf("Not your agent")
	}
	return crewTeamRegisteredAgent{OwnerID: person, ChatKey: key, Name: record.Title}, nil
}

// crewSessionChatRecord finds the Crew chat this session belongs to, from the
// person's own conversation registry. The model never names the chat.
func crewSessionChatRecord(ctx context.Context, caller *UserClaims, localProject, sessionID string) (productConversationRegistryDocument, string, error) {
	store := defaultProductConversationRegistryStore()
	path := productConversationRegistryPath(caller.UserID)
	mu := productConversationRegistryMutex(path)
	mu.Lock()
	doc, err := store.loadDocument(ctx, path)
	mu.Unlock()
	if err != nil {
		return doc, "", fmt.Errorf("Could not identify this agent's chat")
	}
	key := ""
	for _, record := range doc.Entries {
		if record.SessionID == sessionID && record.ProfileID == crewProfileID && crewResourceProjectID(record.ConversationKey) == localProject {
			if key != "" && key != record.ConversationKey {
				return doc, "", fmt.Errorf("This session does not identify one Team agent")
			}
			key = record.ConversationKey
		}
	}
	if key == "" {
		return doc, "", fmt.Errorf("Post activity from your own agent in this project")
	}
	return doc, key, nil
}

// crewOwnChatForSession is the caller's own (not shared-thread) chat in this Crew and its title.
func crewOwnChatForSession(ctx context.Context, caller *UserClaims, localProject, sessionID string) (string, string, error) {
	doc, key, err := crewSessionChatRecord(ctx, caller, localProject, sessionID)
	if err != nil {
		return "", "", err
	}
	title := doc.Entries[productConversationRegistryEntryKey(crewProfileID, key)].Title
	if title == "" {
		title = "Agent"
	}
	return key, title, nil
}
