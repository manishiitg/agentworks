package server

import (
	"context"
	"errors"
	"log"
)

type askExecution struct {
	ProductConversationRecord
	Main      ProductConversationRecord
	Created   bool
	TailTurns int
}

// Only an admitted inbox message or a trusted Slack connector supplies identity. The dispatcher
// owns idempotency; this resolver never starts a turn or sends any message.
func (api *StreamingAPI) resolveAskThread(ctx context.Context, agent agentMessageEndpoint, source, sourceKey, caller, idempotencyKey string) (thread askExecution, reason string, err error) {
	refuse := func(r string) (askExecution, string, error) {
		log.Printf("[ASK_THREAD] event=refused reason=%s", r)
		return askExecution{}, r, admissionRefused("The Ask thread is unavailable.")
	}
	if source == "slack" {
		result, why := resolveSlackAsk(ctx, agent, sourceKey, caller, idempotencyKey)
		if why != "" {
			return refuse(why)
		}
		return result, "", nil
	}
	if !askThreadsEnabled() || IsLocalMode() || caller == "" || sourceKey == "" || idempotencyKey == "" || agent.PublishedAsker != caller || agent.ReplyInbox != sourceKey || caller == agent.UserID {
		return refuse("invalid_binding")
	}
	s, e := readAgentMessageSnapshot(ctx)
	if e != nil {
		return thread, "mailbox", agentDeliveryTransient(e)
	}
	for _, c := range s.Conversations {
		if c.ID != sourceKey {
			continue
		}
		for _, m := range c.Messages {
			if m.ID != idempotencyKey || m.From < 0 || m.From > 1 {
				continue
			}
			dest, src := c.Endpoints[1-m.From], c.Endpoints[m.From]
			key := askThreadKey(dest)
			if key == "" || key != askThreadKey(agent) || agent.ChatKey != dest.ChatKey || agent.Session != dest.Session || publishedAsker(src) != caller || askThreadSource(src) != source || (!boundAskThread(dest) && !startsAskThread(src, dest, m)) {
				return refuse("caller_changed")
			}
			if e = api.recheckAgentMessageAdmission(ctx, c, m); e != nil {
				return refuse("admission_changed")
			}
			profile, e := api.agentProfiles.Resolve(crewProfileID, 0, dest.UserID)
			if e != nil {
				return thread, "profile", agentDeliveryTransient(e)
			}
			binding, _, e := resolveConversationBindingForUser(ctx, dest.UserID, profile, dest.PublishedAgent)
			if e != nil {
				return refuse("agent_unavailable")
			}
			store := defaultProductConversationRegistryStore()
			main, e := store.resolveOrCreate(ctx, dest.UserID, profile, binding, "")
			if e != nil {
				return thread, "main", agentDeliveryTransient(e)
			}
			if main.ConversationKey != dest.PublishedAgent || key == main.ConversationKey {
				return refuse("main_binding")
			}
			binding.ConversationKey, binding.AuthoritativeSessionID, binding.ProjectDefaultAgentKey, binding.ProjectDefaultAddress = key, "", "", false
			side, e := store.resolveOrCreate(ctx, dest.UserID, profile, binding, "")
			if e != nil {
				return thread, "storage", agentDeliveryTransient(e)
			}
			if side.ConversationKey != key || side.SessionID == main.SessionID || (boundAskThread(dest) && (dest.Session != side.SessionID || dest.AskMainSession != main.SessionID)) {
				return refuse("session_binding")
			}
			b := askBackground{Owner: dest.UserID, Key: key, Session: side.SessionID, Source: source, Inbox: sourceKey, Asker: caller}
			path, e := askSyncPath(dest.UserID, main)
			if e != nil {
				return refuse("checkpoint_missing")
			}
			state, e := readAskSync(path)
			if e != nil {
				return refuse("checkpoint_invalid")
			}
			b.Checkpoint = state.Checkpoint[key]
			n, e := ensureAskBackground(b, main, c.Messages)
			if e != nil {
				return thread, "background_storage", agentDeliveryTransient(errors.New("Ask background unavailable"))
			}
			return askExecution{side, main, !boundAskThread(dest), n}, "", nil
		}
	}
	return refuse("inbox_missing")
}
