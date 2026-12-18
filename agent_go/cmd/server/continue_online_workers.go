package server

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Online Agents v1 §8 (#9057): the main agent's active workers move with it and sit under the new online main agent.

const workerActiveWindow = 14 * 24 * time.Hour

type movingWorker struct {
	Key, Name string
	record    ProductConversationRecord
}

// activeWorkersOf lists the chats under chatKey that work for it (worker not turned off) and were active in the last
// 14 days.
func activeWorkersOf(doc productConversationRegistryDocument, chatKey string, now time.Time, lastActive func(ProductConversationRecord) time.Time) []movingWorker {
	out := []movingWorker{}
	for entry, rec := range doc.Entries {
		identity := doc.Agents[entry]
		if chatKey == "" || identity.ForkedFrom != chatKey || (identity.Worker != nil && !*identity.Worker) || rec.ConversationKey == "" {
			continue
		}
		if at := lastActive(rec); at.IsZero() || now.Sub(at) > workerActiveWindow {
			continue
		}
		out = append(out, movingWorker{Key: rec.ConversationKey, Name: firstNonEmptyTrimmed(identity.Name, "Worker"), record: rec})
	}
	return out
}

// chatLastActive is when the chat last had a message, from its saved conversation header.
func chatLastActive(userID string) func(ProductConversationRecord) time.Time {
	return func(rec ProductConversationRecord) time.Time {
		raw, err := ReadChatHistoryConversationHeader(userID, rec.SessionID, rec.WorkspacePath)
		if err != nil {
			return time.Time{}
		}
		var head struct {
			UpdatedAt     string `json:"updated_at"`
			LastMessageAt string `json:"last_message_at"`
		}
		if json.Unmarshal(raw, &head) != nil {
			return time.Time{}
		}
		at, _ := time.Parse(time.RFC3339Nano, firstNonEmptyTrimmed(head.LastMessageAt, head.UpdatedAt))
		return at
	}
}

// continuedWorkerParent accepts a moved worker's parent only when it is the person's own chat in the same online
// project (the online main agent the same move just started).
func continuedWorkerParent(doc productConversationRegistryDocument, project, forkedFrom string) (string, bool) {
	forkedFrom = strings.TrimSpace(forkedFrom)
	if project == "" || !strings.HasPrefix(forkedFrom, project+codeChatSideMarker) || strings.TrimPrefix(forkedFrom, project+codeChatSideMarker) == "" {
		return "", false
	}
	if _, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, forkedFrom)]; !ok {
		return "", false
	}
	return forkedFrom, true
}

// moveWorkers starts each active worker online under the new main chat. A worker that cannot start stays on the Mac
// and is reported; the move itself has already succeeded.
func (api *StreamingAPI) moveWorkers(ctx context.Context, userID string, conn desktopConnection, plan *continueOnlinePlan, mainChat string, branches []continueOnlineMetaRepo) (moved int, problems []string) {
	doc, err := defaultProductConversationRegistryStore().loadDocument(ctx, productConversationRegistryPath(userID))
	if err != nil {
		return 0, nil
	}
	for _, w := range activeWorkersOf(doc, plan.sourceKey, time.Now(), chatLastActive(userID)) {
		history := continuationHistory(userID, w.record)
		note := "You are a worker of the agent you sit under, moved online with it from the Mac. Your conversation is above: carry on with your part, and send questions to the agent you sit under."
		var reply continueOnlineReply
		in := continuationInput{ProjectID: plan.ProjectID, Name: w.Name, Source: plan.macName, SourceKey: w.Key, MacProject: plan.macProject, Branches: branches, Message: note, History: history, AI: plan.model, ForkedFrom: plan.ProjectID + codeChatSideMarker + mainChat}
		if err := api.continueOnlineRemote(ctx, userID, conn, plan.team, in, &reply); err != nil || reply.ChatID == "" {
			problems = append(problems, w.Name+" (worker) stayed on this Mac")
			logOnlineAgent("worker_moved", "project", plan.macProject, "agent", w.Key, "outcome", "failed", "reason", "start_failed")
			continue
		}
		markContinuedOnlineSibling(ctx, userID, w.Key, reply)
		logOnlineAgent("worker_moved", "project", plan.macProject, "agent", w.Key, "online_project", plan.ProjectID, "online_chat", reply.ChatID, "parent", mainChat, "outcome", "moved")
		moved++
	}
	return moved, problems
}
