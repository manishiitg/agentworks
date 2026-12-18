package server

import (
	"encoding/json"
	"log"
	"strings"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// A new App agent can be in its very first turn: the local journal already
// contains the user's request, but the durable conversation is saved at turn end.
// Never invent a message from the handoff note or copy another turn's events.
func appFirstRequest(rows []storeevents.Event, pick *continuePick) []llmtypes.MessageContent {
	if pick == nil || pick.app == "" || !strings.HasPrefix(pick.ref, "pick:") {
		return nil
	}
	var request string
	for _, row := range rows {
		if row.Type != "user_message" {
			continue
		}
		if request != "" || isNonPersonUserMessageEvent(row) || row.Data == nil {
			return nil
		}
		raw, err := json.Marshal(row.Data.Data)
		var msg struct {
			Content string `json:"content"`
		}
		if err != nil || json.Unmarshal(raw, &msg) != nil {
			return nil
		}
		before, _, ok := strings.Cut(msg.Content, ` Pass server="`+pick.ref+`"`)
		if !ok || !strings.Contains(before, "Move this agent online and take the app ") {
			return nil
		}
		request = before
	}
	if request == "" {
		return nil
	}
	return []llmtypes.MessageContent{llmtypes.TextParts(llmtypes.ChatMessageTypeHuman, request)}
}

// Match only the redundant plan-click prompt, never a setup or access question.
func appMoveQuestion(question string) bool {
	q := strings.ToLower(question)
	return strings.Contains(q, "plan card") && strings.Contains(q, "click") && (strings.Contains(q, "move online") || strings.Contains(q, "move to cloud"))
}

func rememberForwardedCard(session string, card *workerNextCard) bool {
	out := workerForwardOut{PromptID: workerNextCardPromptID, Parent: card.Parent, ParentKey: card.ParentKey, Owner: card.Owner}
	if appMoveQuestion(card.Question) {
		continueOnlineCards.Lock()
		defer continueOnlineCards.Unlock()
		if p := continueOnlineCards.plans[continueOnlineCardKey(card.Owner, session)]; p != nil && p.App != "" {
			if p.Status != "proposed" && p.Status != "failed" {
				return false
			}
			out.AppPlanID = p.ID
		}
	}
	storeWorkerForward(session, out)
	return true
}

func (api *StreamingAPI) settleAppChoice(session string, plan *continueOnlinePlan) {
	if plan.App == "" {
		return
	}
	if card := api.activeNextCard(session); card != nil && card.For == "" && appMoveQuestion(card.Question) {
		api.resolveNextCard(session, card.EventID, "app_move_decided")
	}
	// Forwarded cards are already dismissed locally. Drop only this plan's
	// forwarded request; an unrelated pending question must remain answerable.
	if clearAppForward(session, plan.ID) {
		api.observeRuntimeSnapshot(session)
		api.publishSessionChanged(session)
	}
}

func clearAppForward(session, id string) bool {
	workerForwardWrite.Lock()
	defer workerForwardWrite.Unlock()
	if value, ok := workerForwardsOut.Load(session); ok {
		out := value.(workerForwardOut)
		if out.AppPlanID != "" && out.AppPlanID == id {
			if _, taken := workerForwardsOut.LoadAndDelete(session); !taken {
				return false
			}
			log.Printf("[CONTINUE_ONLINE] event=forward_resolved session=%s reason=app_move_decided", session)
			return true
		}
	}
	return false
}
