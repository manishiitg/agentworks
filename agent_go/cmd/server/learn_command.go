package server

import (
	"context"
	"log"
	"regexp"
	"strings"
	"unicode"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/workproduct"
)

// Built-in /learn command handling and structured [LEARN] decision logging (#9152).
//
// In the web/Mac composer, product.yaml's /learn command expands commands/learn.md before
// submitting. Server-side expansion here guarantees identical behavior when raw `/learn`
// is typed by someone who may change the agent (e.g. from Mobile, API, or a coding CLI
// that has its own built-in /learn). Teammates' Asks, Slack/bot messages, schedules, and
// agent messages never trigger `/learn`.

const (
	learnCommandExpandedPrefix = "Capture a durable lesson from this conversation so it helps future work."
	learnReadOnlyRefusalPrompt = "The user ran /learn on a read-only or unauthorized turn. Do not edit MEMORY.md, any skill, or any Brain repository. Reply in one short line explaining that only the owner or a maintainer can save learnings."
)

var (
	learnLabelledPlaceholderLine = regexp.MustCompile(`^[^\n]*:[ \t]*\{\{context\}\}[ \t]*$`)
	learnBarePlaceholderLine     = regexp.MustCompile(`^[ \t]*\{\{context\}\}[ \t]*$`)
	learnLabelLine               = regexp.MustCompile(`:[ \t]*$`)
	learnTripleNewlines          = regexp.MustCompile(`\n{3,}`)
)

// logLearnDecision logs one structured [LEARN] decision line with bounded metadata only.
// Never pass user text, memory/skill/Brain content, or secrets into any argument.
func logLearnDecision(trigger, target, outcome, reason, sessionID, userID, projectID string) {
	trigger = sanitizeLearnLogToken(trigger, "unknown")
	target = sanitizeLearnLogToken(target, "none")
	outcome = sanitizeLearnLogToken(outcome, "unknown")
	reason = sanitizeLearnLogToken(reason, "none")
	log.Printf("[LEARN] trigger=%s target=%s outcome=%s reason=%s session=%s user=%s project=%s",
		trigger, target, outcome, reason,
		strings.TrimSpace(sessionID), strings.TrimSpace(userID), strings.TrimSpace(projectID))
}

func sanitizeLearnLogToken(value, fallback string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return fallback
	}
	var out strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			out.WriteRune(r)
		}
	}
	if out.Len() == 0 {
		return fallback
	}
	return out.String()
}

// parseLearnSlashCommand reports whether query is a manual `/learn` or `/learn <context>` invocation
// at the start of the message. Matches only on a word boundary so `/learning` or `/learn-more` are untouched.
func parseLearnSlashCommand(query string) (matched bool, extra string) {
	trimmed := strings.TrimSpace(query)
	if len(trimmed) < len("/learn") || !strings.EqualFold(trimmed[:len("/learn")], "/learn") {
		return false, ""
	}
	rest := trimmed[len("/learn"):]
	if rest == "" {
		return true, ""
	}
	for _, r := range rest {
		if !unicode.IsSpace(r) {
			return false, ""
		}
		break
	}
	return true, strings.TrimSpace(rest)
}

func isExpandedLearnCommand(query string) bool {
	return strings.HasPrefix(strings.TrimSpace(query), learnCommandExpandedPrefix)
}

// canTriggerLearnCommand reports whether this turn was typed in the app by someone authorized
// to change the agent (owner/co-owner). Teammates' Asks, Slack/bot messages, agent messages,
// schedules, webhooks, and automatic notifications never trigger `/learn`.
func canTriggerLearnCommand(ctx context.Context, req *QueryRequest, sessionID string, crewOwned bool, othersAsking string) (bool, string) {
	if req == nil {
		return false, "no_request"
	}
	if !crewOwned {
		return false, "not_maintainer"
	}
	if strings.TrimSpace(othersAsking) != "" || crewAskInputFromContext(ctx) != nil ||
		strings.TrimSpace(req.SharedAgentSender) != "" || strings.TrimSpace(req.CrewGuestCaller) != "" || req.PinRunMode {
		return false, "teammate_ask"
	}
	if strings.TrimSpace(req.BotPlatform) != "" {
		return false, "bot_channel"
	}
	if strings.TrimSpace(req.AgentMessageInbox) != "" || req.AgentMessageFromOtherPerson {
		return false, "agent_message"
	}
	if delivery, ok := ctx.Value(deliveredAgentMessageKey{}).(map[string]interface{}); ok && len(delivery) > 0 {
		if delivery["source"] != "queued_batch" || delivery["combined_person_input"] != true {
			return false, "agent_message"
		}
	}
	if !personTypedChatTurn(ctx, *req, sessionID, false) {
		return false, "non_interactive_source"
	}
	return true, ""
}

// renderLearnCommandPrompt fills the `{{context}}` placeholder in commands/learn.md,
// matching frontend/src/commands/commandPrompt.ts (dropping the labelled placeholder
// line when no extra text was typed).
func renderLearnCommandPrompt(template, extra string) string {
	template = strings.TrimSpace(template)
	if template == "" {
		return ""
	}
	value := strings.TrimSpace(extra)
	if value != "" {
		if !strings.Contains(template, "{{context}}") {
			return template + "\n\n" + value
		}
		return strings.TrimSpace(strings.ReplaceAll(template, "{{context}}", value))
	}
	lines := strings.Split(template, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if learnLabelledPlaceholderLine.MatchString(line) {
			continue
		}
		if learnBarePlaceholderLine.MatchString(line) {
			if len(kept) > 0 && learnLabelLine.MatchString(kept[len(kept)-1]) {
				kept = kept[:len(kept)-1]
			}
			continue
		}
		kept = append(kept, strings.ReplaceAll(line, "{{context}}", ""))
	}
	joined := strings.Join(kept, "\n")
	joined = learnTripleNewlines.ReplaceAllString(joined, "\n\n")
	return strings.TrimSpace(joined)
}

// applyLearnCommand handles manual `/learn` turns (both raw `/learn` and composer-expanded prompts)
// for the Crew/work product. Raw `/learn` only triggers when typed by someone who may change the
// agent; teammates' Asks, Slack/bot text, and automated/agent messages leave req.Query untouched.
func applyLearnCommand(ctx context.Context, req *QueryRequest, profileID, sessionID, userID, projectID string, crewOwned bool, othersAsking string) bool {
	if req == nil || profileID != workproduct.ProfileID {
		return false
	}
	if matched, extra := parseLearnSlashCommand(req.Query); matched {
		allowed, denyReason := canTriggerLearnCommand(ctx, req, sessionID, crewOwned, othersAsking)
		if !allowed {
			logLearnDecision("manual", "none", "skipped", denyReason, sessionID, userID, projectID)
			return false
		}
		if expanded := renderLearnCommandPrompt(workproduct.LearnCommandPrompt(), extra); expanded != "" {
			req.Query = expanded
		}
		reason := "slash_command"
		if extra != "" {
			reason = "slash_command_with_context"
		}
		logLearnDecision("manual", "auto", "started", reason, sessionID, userID, projectID)
		return true
	}
	if isExpandedLearnCommand(req.Query) {
		allowed, denyReason := canTriggerLearnCommand(ctx, req, sessionID, crewOwned, othersAsking)
		if !allowed {
			req.Query = learnReadOnlyRefusalPrompt
			logLearnDecision("manual", "none", "refused", denyReason, sessionID, userID, projectID)
			return true
		}
		logLearnDecision("manual", "auto", "started", "composer_command", sessionID, userID, projectID)
		return false
	}
	return false
}
