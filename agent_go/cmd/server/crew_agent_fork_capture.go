package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Server-run chats are captured under the maker's authenticated registry and
// account. The request selects an owned registry agent, never a history path,
// session ID or native directory. Only the portable conversation travels.
func (api *StreamingAPI) captureCrewAgentFork(ctx context.Context, claims *UserClaims, offer crewAgentFork) (crewAgentForkPayload, error) {
	return api.captureCrewAgentForkAtKey(ctx, claims, offer, offer.Project, offer.Agent.ChatKey)
}

func (api *StreamingAPI) captureCrewAgentForkAtKey(ctx context.Context, claims *UserClaims, offer crewAgentFork, localProject, key string) (crewAgentForkPayload, error) {
	var payload crewAgentForkPayload
	if claims == nil || claims.UserID != offer.Sender {
		return payload, fmt.Errorf("send one of your own agents")
	}
	doc, err := defaultProductConversationRegistryStore().loadDocument(ctx, productConversationRegistryPath(claims.UserID))
	if err != nil {
		return payload, err
	}
	record, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, key)]
	if !ok || record.ProfileID != crewProfileID || record.ConversationKey != key || crewResourceProjectID(record.ConversationKey) != localProject {
		return payload, fmt.Errorf("this agent has no saved conversation on this computer")
	}
	roots, found, err := crewStorageRoots(record.WorkspacePath)
	if err != nil {
		return payload, err
	}
	if !found {
		return payload, fmt.Errorf("this agent's project is unavailable")
	}
	payload.Conversation, err = api.captureCrewHandoffConversation(ctx, claims, roots, record)
	if err != nil {
		return payload, err
	}
	if payload.Conversation.Native != nil {
		store, err := crewAgentForkChunkStore(offer)
		if err != nil {
			return payload, err
		}
		payload.NativeFiles, _, err = crewNativeFiles(payload.Conversation.Native.Root, payload.Conversation.Native, false, func(id string, data []byte) error {
			return putChunk(store, id, data)
		})
		if err != nil {
			return payload, err
		}
	}
	log.Printf("[AGENT_FORK] project=%s fork=%s source=%s event=captured native=%t", offer.Project, offer.ID, offer.Agent.ID, payload.Conversation.Native != nil)
	return payload, validateCrewAgentForkPayload(payload)
}

// #8182: the server-approved tab includes the linked project prefix. Resolve
// against current writable rows only, never a cached or same-named Mac chat.
func (api *StreamingAPI) captureMachineFork(ctx context.Context, user, project, tab string) (crewAgentForkPayload, error) {
	machines := readCrewMachineProjects(ctx, user, project, nil)
	return machineForkSnapshot(machines, tab, func(m crewMachineProject, c crewMachineChat) crewChatResult {
		result := api.callCrewMachine(ctx, user, project, "", m, c, crewChatCall{Operation: crewMachineHistoryOperation})
		log.Printf("[AGENT_FORK] project=%s event=source_read source=ssh target_project=%s tab=%s status=%d", project, m.ProjectID, tab, result.Status)
		return result
	})
}

func machineForkSnapshot(machines []crewMachineProject, tab string, read func(crewMachineProject, crewMachineChat) crewChatResult) (crewAgentForkPayload, error) {
	var machine crewMachineProject
	var chat crewMachineChat
	for _, m := range machines {
		for _, c := range m.Chats {
			if m.prefix()+c.Tab != tab {
				continue
			}
			if chat.Tab != "" {
				return crewAgentForkPayload{}, fmt.Errorf("this machine chat is ambiguous; reopen it before sending")
			}
			machine, chat = m, c
		}
	}
	if chat.Tab == "" || chat.SessionID == "" || chat.ConversationID == "" {
		return crewAgentForkPayload{}, fmt.Errorf("open the linked machine chat and try again")
	}
	result := read(machine, chat)
	var saved struct {
		Session string                    `json:"session_id"`
		History []llmtypes.MessageContent `json:"conversation_history"`
	}
	if result.Status != http.StatusOK || json.Unmarshal(result.Body, &saved) != nil || saved.Session != chat.SessionID || len(saved.History) == 0 {
		return crewAgentForkPayload{}, fmt.Errorf("could not confirm the saved chat on the SSH machine; reopen it and try again")
	}
	payload := crewAgentForkPayload{Conversation: &crewHandoffConversation{ConversationID: chat.ConversationID, History: saved.History}}
	return payload, validateCrewAgentForkPayload(payload)
}
