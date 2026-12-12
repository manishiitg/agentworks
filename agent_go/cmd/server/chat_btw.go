package server

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// /btw side questions. The person asks something on the side while a chat may still be working. The server forks the
// chat into a hidden copy (a btw- key, hidden from the tab strip and agent lists) and runs one
// read-only turn there. The source chat never sees the question. The app shows the answer above the message box;
// "Open as tab" forks the copy into a normal chat under the source, and Dismiss removes the copy.

const (
	btwChatPrefix       = "btw-"
	btwQuestionMaxRunes = 4000
	btwNameMaxRunes     = 48
	// btwStartGrace is how long a copy may sit without its question recorded before the panel calls it failed.
	btwStartGrace = 2 * time.Minute
	// btwAnswerMessages bounds the messages read after the copy's fork marker (the question and its reply blocks).
	btwAnswerMessages = 40
)

func isBtwConversationKey(key string) bool {
	_, chatID, ok := strings.Cut(strings.TrimSpace(key), codeChatSideMarker)
	return ok && strings.HasPrefix(chatID, btwChatPrefix)
}

// btwChatName names the copy after its question: "btw: <first words>".
func btwChatName(question string) string {
	words := strings.Join(strings.Fields(question), " ")
	runes := []rune(words)
	if len(runes) > btwNameMaxRunes {
		words = strings.TrimSpace(string(runes[:btwNameMaxRunes])) + "…"
	}
	return "btw: " + words
}

// btwFirstTurnNote is shown to the copy's agent with the question (the fork note, hidden from the person's bubble).
func btwFirstTurnNote(parentName string) string {
	return fmt.Sprintf("[Side question (/btw). This is a hidden copy of %q, made so the person can ask something on the side while %q keeps working; %q does not see this question or your answer. Answer the question below directly and briefly from the conversation so far. You may read files to check a detail, but do not edit files, run commands that change anything, or carry on %q's work.]", parentName, parentName, parentName, parentName)
}

// startBtwTurn sends the question to the copy as one plan-mode (read-only) turn. The query handler returns as soon
// as the turn starts; the app follows the copy's session for the answer.
func (api *StreamingAPI) startBtwTurn(r *http.Request, profileID, conversationKey, question string) error {
	vars := map[string]string{"id": profileID}
	status, body := scheduleHandler(r, api.handleAgentProfileChatQuery, http.MethodPost, "/api/agent-profiles/"+profileID+"/query", vars, nil,
		AgentProfileChatRequest{Message: question, ConversationKey: conversationKey, PlanMode: true})
	if status >= 400 {
		return fmt.Errorf("the side question could not start: %s", firstNonEmptyTrimmed(strings.TrimSpace(string(body)), http.StatusText(status)))
	}
	return nil
}

// btwQuestion is one side question as the panel shows it. The server decides its state from the copy's saved
// messages after the fork marker, so the panel shows the same thing after a reload (#5351).
type btwQuestion struct {
	ConversationKey string    `json:"conversation_key"`
	SessionID       string    `json:"session_id"`
	Name            string    `json:"name"`
	Question        string    `json:"question"`
	Status          string    `json:"status"` // answering | done | failed
	Answer          string    `json:"answer,omitempty"`
	Error           string    `json:"error,omitempty"`
	AskedAt         time.Time `json:"asked_at"`
	// Provider and ModelID are the model the copy ran on, so a review rebuilt after a reload names its reviewer.
	Provider string `json:"provider,omitempty"`
	ModelID  string `json:"model_id,omitempty"`
	// AskedBy and AskedByName are set for teammate side-check (/btw) copies (#7215), so the owner sees who asked.
	AskedBy     string `json:"asked_by,omitempty"`
	AskedByName string `json:"asked_by_name,omitempty"`
}

// handleListBtwQuestions lists the side questions asked in one of the caller's chats (its hidden btw copies that
// still exist), newest first, each with its answer or state. kind=review lists the chat's review copies the same way,
// so the review panel follows the server too instead of searching the copy's events for its prompt (#5392).
func (api *StreamingAPI) handleListBtwQuestions(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("conversation_key"))
	kind, isCopy := "btw", isBtwConversationKey
	if strings.TrimSpace(r.URL.Query().Get("kind")) == "review" {
		kind, isCopy = "review", isReviewConversationKey
	}
	if key == "" {
		externalError(w, http.StatusBadRequest, "invalid_request", "Choose a chat.")
		return
	}
	user, slot, ok := api.agentProfileConversationSlot(w, r, key)
	if !ok {
		return
	}
	if slot.profile.ID != crewProfileID {
		externalError(w, http.StatusForbidden, "btw_unavailable", "Open one of your own project chats to see its side questions.")
		return
	}
	source := slot.binding.ConversationKey
	project := crewResourceProjectID(source)
	tabs, err := crewOwnerChatRecords(r.Context(), user, slot.profile.ID, project, slot.binding.WorkspacePath)
	if err != nil {
		externalFailure(w, err)
		return
	}
	items := []btwQuestion{}
	for _, tab := range tabs {
		parent := strings.TrimSpace(tab.Identity.ForkedFrom)
		if tab.OwnerID != user || !isCopy(tab.Record.ConversationKey) || (parent != source && parent != key) {
			continue
		}
		item := api.btwQuestionState(r.Context(), tab, kind)
		items = append(items, item)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].AskedAt.After(items[j].AskedAt) })
	logOnChange(kind+"-list|"+project+"|"+user+"|"+source, "[CHAT_BTW] event=list kind=%s project=%s source=%s user=%s copies=%d", kind, project, source, user, len(items))
	if kind == "review" {
		preferred := preferredModelsForUser(r.Context(), user, slot.profile.Runtime.ProviderOptions, true)
		writeAgentProfileJSON(w, http.StatusOK, map[string]any{"items": items, "preferred_models": preferred})
		return
	}
	writeAgentProfileJSON(w, http.StatusOK, map[string]any{"items": items})
}

// btwQuestionState decides one copy's state: asked (a message after the fork marker), the answer (the replies after
// the question), and whether its turn still runs. Logged when it changes.
func (api *StreamingAPI) btwQuestionState(ctx context.Context, tab crewOwnerChat, kind string) btwQuestion {
	record := tab.Record
	item := btwQuestion{Provider: record.Provider, ModelID: record.ModelID, ConversationKey: record.ConversationKey, SessionID: record.SessionID, Name: tab.Identity.Name, Question: strings.TrimSpace(strings.TrimPrefix(tab.Identity.Name, "btw:")), Status: "answering", AskedBy: tab.Identity.AskedBy, AskedByName: tab.Identity.AskedByName}
	running := api.sessionTurnRunning(record.SessionID)
	marker, asked := false, false
	messages, replies := 0, []string{}
	if api.eventStore != nil {
		if forks, _, err := api.eventStore.ReadDurableChatEventsByType(record.SessionID, "chat_forked"); err == nil && len(forks) > 0 {
			fork := forks[len(forks)-1]
			marker, item.AskedAt = true, fork.Timestamp
			if after, err := api.eventStore.ChatMessagesAfter(ctx, record.SessionID, fork.Sequence, btwAnswerMessages); err == nil {
				messages = len(after)
				for _, message := range after {
					if message.Role == "user" {
						if kind == "btw" && !asked && strings.TrimSpace(message.Text) != "" {
							item.Question = strings.TrimSpace(message.Text)
						}
						asked, replies = true, replies[:0]
						continue
					}
					if text := strings.TrimSpace(message.Text); text != "" {
						replies = append(replies, text)
					}
				}
				// A long answer can push the question out of the bounded read; its replies still count.
				asked = asked || messages > 0
			}
		}
	}
	item.Answer = strings.Join(replies, "\n\n")
	switch {
	case running:
		item.Status = "answering"
	case asked && item.Answer != "":
		item.Status = "done"
	case asked:
		item.Status, item.Error = "failed", btwCopyNoun(kind)+" ended without an answer."
	case marker && time.Since(item.AskedAt) < btwStartGrace:
		item.Status = "answering"
	default:
		item.Status, item.Error = "failed", btwCopyNoun(kind)+" did not start. Try again."
	}
	if kind == "review" {
		item.Question = "" // the review prompt is long and the panel keeps its own label
	}
	logOnChange(kind+"|"+record.SessionID, "[CHAT_BTW] event=status kind=%s session=%s marker=%t asked=%t answer_found=%t running=%t messages=%d status=%s", kind, record.SessionID, marker, asked, item.Answer != "", running, messages, item.Status)
	return item
}

func btwCopyNoun(kind string) string {
	if kind == "review" {
		return "The review"
	}
	return "The side question"
}
