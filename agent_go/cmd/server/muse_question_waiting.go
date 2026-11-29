package server

import (
	"encoding/json"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

// museQuestionEvent reads a Muse question card's record. A Muse chat's
// question comes from Muse's own journal (requested, then settled when it is
// answered), not from the server's pending questions, so the chat "needs you"
// while its newest requested card has no settled one (#4701).
func museQuestionEvent(event storeevents.Event) (unifiedevents.CodingAgentQuestionEvent, bool) {
	var question unifiedevents.CodingAgentQuestionEvent
	if event.Type != "coding_agent_question" || event.Data == nil || event.Data.Data == nil {
		return question, false
	}
	raw, err := json.Marshal(event.Data.Data)
	if err != nil || json.Unmarshal(raw, &question) != nil {
		return question, false
	}
	return question, question.Provider == "muse-cli" && question.PromptID != ""
}

func museQuestionText(question unifiedevents.CodingAgentQuestionEvent) string {
	for _, prompt := range question.Questions {
		if prompt.Question != "" {
			return prompt.Question
		}
	}
	return "Muse is asking a question"
}
