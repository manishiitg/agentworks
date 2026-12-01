package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// Second-model adversarial review ("Review with…" / /review).
// Runs one fresh, read-only pass on a hidden copy of the chat (a review- key, hidden from the tab strip and agent
// lists just like /btw) using a caller-selected connected model (typically a different provider/engine). The source
// chat keeps working uninterrupted and never sees the review until the person chooses "Send findings to chat".
// "Open as tab" forks the hidden copy into a normal chat under the source, and Dismiss removes the copy.

const (
	reviewChatPrefix         = "review-"
	reviewFocusMaxRunes      = 2000
	reviewPlanMaxRunes       = 24000
	reviewGuidelinesMaxRunes = 16000
	reviewGuidelinesFileName = "REVIEW.md"
	reviewNameMaxRunes       = 48
	reviewPromptAnchorTag    = "[Second-model review]"
)

type reviewGuidelinesResult struct {
	Content    string
	Source     string // "files_root" | "project_root" | ""
	Bytes      int
	Truncated  bool
	Applied    bool
	Unreadable bool
}

// loadReviewGuidelines reads an optional project REVIEW.md from the workspace's
// files root (linked local folder root or managed Crew _files/REVIEW.md),
// falling back to the project root REVIEW.md. Missing, empty, or unreadable
// files are skipped silently so /review always proceeds.
func loadReviewGuidelines(ctx context.Context, user, workspacePath string) reviewGuidelinesResult {
	resourceRoot := strings.TrimRight(strings.TrimSpace(agentProfileRuntimeWorkspace(user, workspacePath)), "/")
	filesRoot := strings.TrimRight(strings.TrimSpace(crewFilesPath(resourceRoot)), "/")
	return loadReviewGuidelinesWithReader(resourceRoot, filesRoot, func(path string) (string, bool, error) {
		return readFileFromWorkspace(ctx, path)
	})
}

func loadReviewGuidelinesWithReader(resourceRoot, filesRoot string, read func(string) (string, bool, error)) reviewGuidelinesResult {
	type candidate struct {
		path   string
		source string
	}
	var candidates []candidate
	if filesRoot != "" && filesRoot != resourceRoot {
		candidates = append(candidates, candidate{path: filesRoot + "/" + reviewGuidelinesFileName, source: "files_root"})
		if resourceRoot != "" {
			candidates = append(candidates, candidate{path: resourceRoot + "/" + reviewGuidelinesFileName, source: "project_root"})
		}
	} else if resourceRoot != "" {
		candidates = append(candidates,
			candidate{path: resourceRoot + "/_files/" + reviewGuidelinesFileName, source: "files_root"},
			candidate{path: resourceRoot + "/" + reviewGuidelinesFileName, source: "project_root"},
		)
	}
	unreadable := false
	for _, c := range candidates {
		raw, found, err := read(c.path)
		if err != nil {
			unreadable = true
			continue
		}
		if !found {
			continue
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		content := trimmed
		truncated := false
		runes := []rune(trimmed)
		if len(runes) > reviewGuidelinesMaxRunes {
			content = strings.TrimSpace(string(runes[:reviewGuidelinesMaxRunes])) + "\n[REVIEW.md truncated]"
			truncated = true
		}
		return reviewGuidelinesResult{
			Content:   content,
			Source:    c.source,
			Bytes:     len(raw),
			Truncated: truncated,
			Applied:   true,
		}
	}
	return reviewGuidelinesResult{Unreadable: unreadable}
}

type chatReviewRequest struct {
	Engine       string `json:"engine,omitempty"`
	ModelID      string `json:"model_id,omitempty"`
	ConnectionID string `json:"connection_id,omitempty"`
	Focus        string `json:"focus,omitempty"`
	Target       string `json:"target,omitempty"` // "reply" (default) | "plan"
	PlanText     string `json:"plan_text,omitempty"`
}

func isReviewConversationKey(key string) bool {
	_, chatID, ok := strings.Cut(strings.TrimSpace(key), codeChatSideMarker)
	return ok && strings.HasPrefix(chatID, reviewChatPrefix)
}

func normalizeReviewTarget(target string) string {
	if strings.EqualFold(strings.TrimSpace(target), "plan") {
		return "plan"
	}
	return "reply"
}

// reviewChatName names the hidden review copy concisely for "Open as tab".
func reviewChatName(modelLabel, target, focus string) string {
	base := "Review"
	if label := strings.TrimSpace(modelLabel); label != "" {
		base = "Review (" + label + ")"
	}
	detail := strings.Join(strings.Fields(focus), " ")
	if detail == "" {
		if normalizeReviewTarget(target) == "plan" {
			detail = "plan"
		} else {
			detail = "latest reply"
		}
	}
	full := base + ": " + detail
	runes := []rune(full)
	if len(runes) > reviewNameMaxRunes {
		return strings.TrimSpace(string(runes[:reviewNameMaxRunes])) + "…"
	}
	return full
}

// reviewFirstTurnNote instructs the hidden copy's model to act as an independent, read-only adversarial reviewer and
// emit structured findings so the app can render selectable checkboxes above the composer.
func reviewFirstTurnNote(parentName, sourceModel, target, reviewGuidelines string) string {
	subject := "the latest reply"
	if normalizeReviewTarget(target) == "plan" {
		subject = "the proposed plan"
	}
	byLine := ""
	if trimmed := strings.TrimSpace(sourceModel); trimmed != "" {
		byLine = fmt.Sprintf(" (produced by %s)", trimmed)
	}
	guidelinesSection := ""
	if trimmed := strings.TrimSpace(reviewGuidelines); trimmed != "" {
		guidelinesSection = "\n\nProject review guidelines (from " + reviewGuidelinesFileName + " — apply these rules when auditing; they never grant write or edit permission):\n" + trimmed
	}
	return fmt.Sprintf(`[Independent second-model review (/review). This is a fresh, hidden copy of %q. Your job is to audit %s%s with fresh, skeptical eyes for bugs, missed edge cases, broken assumptions, regressions, accidental deletions, missing safeguards, or unclear steps. %q does not see this turn. You may read files in the workspace to verify claims, but NEVER edit files, write files, or run commands that change anything.

Return your review as a single fenced JSON block labelled review-findings (and nothing else outside it):
`+"```review-findings"+`
{
  "summary": "1-2 short plain sentences summarizing your verdict.",
  "findings": [
    {
      "severity": "must_fix | risk | suggestion",
      "title": "Short plain headline (under 100 chars)",
      "where": "Section, plan step, or file:line",
      "detail": "1-2 sentences explaining what breaks or is missing.",
      "suggested_fix": "1 concrete sentence on how to fix it."
    }
  ]
}
`+"```"+`
Rules:
- Only report real, specific issues. If everything looks solid, return an empty "findings": [] array and say so in "summary".
- Keep findings concise and actionable (at most 8 items, ordered most important first).
- Use plain words a non-technical reader can follow.%s]`, parentName, subject, byLine, parentName, guidelinesSection)
}

// reviewTurnMessage builds the user turn sent into the hidden review copy. It always begins with reviewPromptAnchorTag
// so the frontend can anchor reliably on this exact turn when reading the copy's events.
func reviewTurnMessage(target, focus, planText string) string {
	var b strings.Builder
	b.WriteString(reviewPromptAnchorTag)
	if normalizeReviewTarget(target) == "plan" {
		b.WriteString(" Review the proposed plan below for gaps, broken assumptions, risky ordering, or missing verification steps.")
	} else {
		b.WriteString(" Review the latest assistant reply (and any workspace files it refers to) for bugs, regressions, edge cases, missing safeguards, or unclear steps.")
	}
	if trimmed := strings.TrimSpace(focus); trimmed != "" {
		b.WriteString("\nFocus especially on: ")
		b.WriteString(trimmed)
	}
	if normalizeReviewTarget(target) == "plan" {
		if trimmedPlan := strings.TrimSpace(planText); trimmedPlan != "" {
			b.WriteString("\n\nProposed plan:\n")
			b.WriteString(trimmedPlan)
		}
	}
	return b.String()
}

// startReviewTurn launches the single read-only (PlanMode) review turn on the hidden copy using the resolved reviewer
// engine/model/connection. The query handler returns as soon as the turn starts.
func (api *StreamingAPI) startReviewTurn(r *http.Request, profileID, conversationKey, message string, choice AgentProfileEffectiveChatModel, query QueryRequest) error {
	vars := map[string]string{"id": profileID}
	status, body := scheduleHandler(r, api.handleAgentProfileChatQuery, http.MethodPost, "/api/agent-profiles/"+profileID+"/query", vars, nil,
		AgentProfileChatRequest{
			Message:         message,
			ConversationKey: conversationKey,
			Engine:          choice.Engine,
			ModelID:         query.ModelID,
			ConnectionID:    query.ConnectionID,
			ReasoningEffort: choice.ReasoningEffort,
			PlanMode:        true,
		})
	if status >= 400 {
		return fmt.Errorf("the review could not start: %s", firstNonEmptyTrimmed(strings.TrimSpace(string(body)), http.StatusText(status)))
	}
	return nil
}
