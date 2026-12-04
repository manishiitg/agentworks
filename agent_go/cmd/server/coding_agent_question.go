package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/musecli"
)

func (api *StreamingAPI) handleCodingAgentQuestionAnswer(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	sessionID := strings.TrimSpace(mux.Vars(r)["session_id"])
	if sessionID == "" || !api.canAccessTerminalSession(r, sessionID) {
		http.Error(w, "Session not found", http.StatusNotFound)
		return
	}
	var req apicontract.CodingAgentQuestionAnswerRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&req); err != nil {
		http.Error(w, "Invalid question answer", http.StatusBadRequest)
		return
	}
	if req.PromptID == "" || (!req.Auto && len(req.Answers) == 0) || len(req.Answers) > 12 {
		http.Error(w, "Prompt and answers are required", http.StatusBadRequest)
		return
	}
	// Each checkbox toggle waits for the widget to redraw, so a multi-select
	// answer takes longer than a single choice.
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	provider := strings.TrimSpace(req.Provider)
	if provider == "" && strings.HasSuffix(r.URL.Path, "/muse-question/answer") {
		provider = "muse-cli"
	}
	if strings.HasPrefix(req.PromptID, clarificationPromptPrefix) {
		// A card this process never loaded is reloaded (answerable) or closed now, never left open and refused.
		api.restoreQuestionsOnce(sessionID)
		recovered, restoreErr := api.recoveredQuestionRequest(r, sessionID, req.PromptID)
		if restoreErr != nil {
			http.Error(w, restoreErr.Error(), http.StatusForbidden)
			return
		}
		outcome, err := api.submitCodingAgentClarificationOutcome(sessionID, provider, req.PromptID, req.Auto, req.Answers)
		if err != nil {
			// A refused answer was a blind step (#5573): the person's text was lost with no line saying why.
			log.Printf("[HUMAN_INPUT] prompt=%s session=%s provider=%s action=refused reason=%s answers=%d other_len=%d", req.PromptID, sessionID, provider, clarificationRefusalReason(err), len(req.Answers), clarificationOtherLen(req.Answers))
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		// The agent that asked is gone: its waiting tool call cannot pass the answer on, so continue the chat.
		if outcome.askingTurnEnded {
			if recovered != nil {
				api.startClarificationFollowUp(r, sessionID, req.PromptID, outcome.message, *recovered)
			} else {
				api.startClarificationFollowUp(r, sessionID, req.PromptID, outcome.message)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(apicontract.CodingAgentQuestionAnswerResponse{Success: true, PromptID: req.PromptID})
		return
	}
	if provider != "muse-cli" {
		http.Error(w, "Question choice delivery is not available for this provider", http.StatusNotImplemented)
		return
	}
	answers, err := museQuestionAnswers(sessionID, req.PromptID, req.Auto, req.Answers)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err := musecli.SubmitQuestionAnswers(ctx, sessionID, req.PromptID, answers); err != nil {
		log.Printf("[MUSE_QUESTION] session=%s prompt=%s auto=%v answer delivery failed: %v", sessionID, req.PromptID, req.Auto, err)
		// If the first options cannot be submitted, interrupt the native
		// question rather than leave the chat waiting.
		if req.Auto && !strings.Contains(err.Error(), "no longer pending") {
			if interruptErr := musecli.InterruptPendingQuestion(ctx, sessionID); interruptErr == nil {
				http.Error(w, "The first options could not be submitted, so the run was stopped. Send your message again.", http.StatusConflict)
				return
			}
		}
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(apicontract.CodingAgentQuestionAnswerResponse{Success: true, PromptID: req.PromptID})
}

type codingAgentQuestionAnswerInput = apicontract.CodingAgentQuestionAnswerInput

// museQuestionAnswers shapes the request for the prompt's own question kinds:
// one label for a single choice, a label list for a multi-select question, or
// the person's typed answer.
// musecli validates the labels against the structured prompt.
func museQuestionAnswers(sessionID, promptID string, auto bool, input []codingAgentQuestionAnswerInput) ([]musecli.QuestionAnswer, error) {
	prompt, err := musecli.PendingQuestion(sessionID)
	if err != nil {
		return nil, err
	}
	if prompt == nil || prompt.PromptID != promptID {
		return nil, fmt.Errorf("Muse question is no longer pending")
	}
	if auto {
		return musecli.FirstOptionAnswers(prompt.Questions), nil
	}
	if len(input) != len(prompt.Questions) {
		return nil, fmt.Errorf("answer every question")
	}
	answers := make([]musecli.QuestionAnswer, 0, len(input))
	for i, answer := range input {
		labels := answer.SelectedLabels
		if len(labels) == 0 && answer.SelectedLabel != "" {
			labels = []string{answer.SelectedLabel}
		}
		// The person's own words instead of an option (#5230).
		if other := strings.TrimSpace(answer.OtherText); other != "" && len(labels) == 0 && answer.ID != "" {
			answers = append(answers, musecli.QuestionAnswer{ID: answer.ID, FreeText: other})
			continue
		}
		if answer.ID == "" || len(labels) == 0 {
			return nil, fmt.Errorf("choose an option or type an answer for every question")
		}
		if prompt.Questions[i].Multiple() {
			answers = append(answers, musecli.QuestionAnswer{ID: answer.ID, SelectedLabels: labels})
			continue
		}
		if len(labels) != 1 {
			return nil, fmt.Errorf("choose one option for %s", answer.ID)
		}
		answers = append(answers, musecli.QuestionAnswer{ID: answer.ID, SelectedLabel: labels[0]})
	}
	return answers, nil
}

// clarificationRefusalReason names a refused answer for the log, without its text.
func clarificationRefusalReason(err error) string {
	text := err.Error()
	for _, r := range []struct{ match, reason string }{
		{"no longer pending", "no_longer_pending"},
		{"too long", "too_long_or_not_allowed"},
		{"Ask connection", "external_ask"},
		{"send a message in this chat", "not_admitted"},
		{"answer every question", "missing_answers"},
		{"question order changed", "order_changed"},
		{"invalid option", "invalid_option"},
		{"choose ", "wrong_count"},
		{"type an answer", "needs_text"},
	} {
		if strings.Contains(text, r.match) {
			return r.reason
		}
	}
	return "other"
}

func clarificationOtherLen(answers []codingAgentQuestionAnswerInput) int {
	total := 0
	for _, answer := range answers {
		total += len(answer.OtherText)
	}
	return total
}
