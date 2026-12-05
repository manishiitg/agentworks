package server

import (
	"context"
	"fmt"
	"log"
	"strings"
)

// When a project agent is deleted (owner, 5 Dec, #5592), the agents that depended on it hear about it at once, since
// it changes who has their work or answers their questions: the chat it sat under is told any task it gave it is gone
// (unless that chat deleted it itself), and the chats under it move up to where it sat. Those that were its workers
// stop being workers and are told their questions now go to the person. Everyone else (group peers, a chat that was
// only under it) sees the change in their "Where you sit" line on their next turn (crew_agent_place.go).

const (
	chatRemovedTrigger   = "chat_removed"
	chatRemovedMessage   = "[Chat removed] %s, a chat under you, was deleted. Any task you gave it is gone: if it still matters, do it yourself or give it to another agent. Nothing else to do."
	workerRemovedDeleted = "[Worker removed] %s, your worker, was deleted. Any task you gave it is gone: if it still matters, do it yourself or give it to another agent. Nothing else to do."
	workerParentDeleted  = "[Worker mode off] %s, the chat you worked for, was deleted, so you are no longer a worker: when you need to ask something, ask the person directly. Finish any task it gave you and tell the person the result. Nothing else to do now."
)

// agentRemovedByKey marks a delete made by an agent's own tool call with that agent's conversation key, so the agent
// that deleted its own chat is not told about it.
type agentRemovedByKey struct{}

// agentRemoval is what a deleted agent leaves behind, read before its record goes.
type agentRemoval struct {
	owner, profileID, projectID, key string
	identity                         ProductAgentIdentity
	group                            string
	parent                           ProductConversationRecord
	parentFound                      bool
	children                         []chatContextTab
	removedBy                        string
}

// readAgentRemoval reads the deleted agent's place before its record is removed.
func readAgentRemoval(ctx context.Context, owner, profileID, key string) (agentRemoval, bool) {
	key = strings.TrimSpace(key)
	projectID := crewResourceProjectID(key)
	if key == "" || projectID == "" || key == projectID {
		return agentRemoval{}, false
	}
	store := defaultProductConversationRegistryStore()
	path := productConversationRegistryPath(owner)
	mutex := productConversationRegistryMutex(path)
	mutex.RLock()
	document, err := store.directoryReadDocument(ctx, path)
	mutex.RUnlock()
	if err != nil {
		log.Printf("[WORKER] event=agent_removed chat=%s outcome=skipped reason=registry_unreadable", key)
		return agentRemoval{}, false
	}
	removal := agentRemoval{owner: owner, profileID: profileID, projectID: projectID, key: key, identity: document.Agents[productConversationRegistryEntryKey(profileID, key)]}
	removal.removedBy, _ = ctx.Value(agentRemovedByKey{}).(string)
	removal.group = document.AgentGroups[productConversationRegistryEntryKey(profileID, projectID)][key]
	if parentKey := strings.TrimSpace(removal.identity.ForkedFrom); parentKey != "" {
		removal.parent, removal.parentFound = document.Entries[productConversationRegistryEntryKey(profileID, parentKey)]
	}
	prefix := strings.TrimSpace(profileID) + "/"
	for entryKey, identity := range document.Agents {
		childKey, ok := strings.CutPrefix(entryKey, prefix)
		if !ok || childKey == key || strings.TrimSpace(identity.ForkedFrom) != key {
			continue
		}
		record, found := document.Entries[entryKey]
		if !found {
			continue
		}
		removal.children = append(removal.children, chatContextTab{ProfileID: profileID, Record: record, Identity: identity})
	}
	return removal, true
}

// afterAgentRemoved tells the parent and re-files the chats under the deleted agent. It runs after the delete.
func (api *StreamingAPI) afterAgentRemoved(ctx context.Context, removal agentRemoval) {
	name := firstNonEmptyTrimmed(removal.identity.Name, "A chat")
	parentKey := strings.TrimSpace(removal.identity.ForkedFrom)
	log.Printf("[WORKER] event=agent_removed chat=%s parent=%s worker=%t children=%d group=%q removed_by=%s", removal.key, parentKey, removal.identity.workerOn(), len(removal.children), removal.group, firstNonEmptyTrimmed(removal.removedBy, "person"))
	switch {
	case parentKey == "":
	case removal.removedBy == parentKey:
		log.Printf("[WORKER] event=parent_told chat=%s parent=%s outcome=skipped reason=parent_deleted_it", removal.key, parentKey)
	case !removal.parentFound:
		log.Printf("[WORKER] event=parent_told chat=%s parent=%s outcome=skipped reason=parent_not_found", removal.key, parentKey)
	case removal.identity.workerOn():
		go api.tellChatOnce(ctx, removal.owner, removal.parent, fmt.Sprintf(workerRemovedDeleted, name), workerRemovedTrigger, "parent_told", removal.key, parentKey)
	default:
		go api.tellChatOnce(ctx, removal.owner, removal.parent, fmt.Sprintf(chatRemovedMessage, name), chatRemovedTrigger, "parent_told", removal.key, parentKey)
	}
	store := defaultProductConversationRegistryStore()
	for _, child := range removal.children {
		change := chatContextChange{ForkedFrom: &parentKey}
		wasWorker := child.Identity.workerOn()
		if wasWorker {
			off := false
			change.Worker = &off
		}
		if _, err := store.setChatContextOptions(ctx, removal.owner, removal.profileID, child.Record.ConversationKey, change, removal.owner); err != nil {
			log.Printf("[WORKER] event=child_moved chat=%s from=%s outcome=failed reason=%q", child.Record.ConversationKey, removal.key, err.Error())
			continue
		}
		// At the top, a moved chat takes the deleted agent's group, so it stays where the person filed that agent.
		if parentKey == "" && removal.group != "" {
			if _, err := store.editAgentGroups(ctx, removal.owner, removal.profileID, removal.projectID, agentGroupEdit{Op: "move", Key: child.Record.ConversationKey, Group: removal.group}); err != nil {
				log.Printf("[WORKER] event=child_grouped chat=%s group=%q outcome=failed reason=%q", child.Record.ConversationKey, removal.group, err.Error())
			}
		}
		log.Printf("[WORKER] event=child_moved chat=%s from=%s to=%q worker_before=%t", child.Record.ConversationKey, removal.key, parentKey, wasWorker)
		if wasWorker {
			go api.tellChatOnce(ctx, removal.owner, child.Record, fmt.Sprintf(workerParentDeleted, name), workerModeOffTrigger, "worker_told", child.Record.ConversationKey, removal.key)
		}
	}
}
