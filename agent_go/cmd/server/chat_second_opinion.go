package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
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
	// PR is the pull request a "pr" review reads (#5449): any PR the person can see, not only this chat's.
	PR *chatReviewPR `json:"pr,omitempty"`
}

type chatReviewPR struct {
	Repository string `json:"repository"`
	Number     int    `json:"number"`
}

func (pr *chatReviewPR) valid() bool {
	return pr != nil && validGitHubRepo(strings.TrimSpace(pr.Repository)) && pr.Number > 0
}

func isReviewConversationKey(key string) bool {
	_, chatID, ok := strings.Cut(strings.TrimSpace(key), codeChatSideMarker)
	return ok && strings.HasPrefix(chatID, reviewChatPrefix)
}

func normalizeReviewTarget(target string) string {
	if strings.EqualFold(strings.TrimSpace(target), "plan") {
		return "plan"
	}
	if strings.EqualFold(strings.TrimSpace(target), "pr") {
		return "pr"
	}
	return "reply"
}

// reviewChatName names the hidden review copy concisely for "Open as tab".
func reviewChatName(modelLabel, target, focus string, pr *chatReviewPR) string {
	base := "Review"
	if label := strings.TrimSpace(modelLabel); label != "" {
		base = "Review (" + label + ")"
	}
	detail := strings.Join(strings.Fields(focus), " ")
	if normalizeReviewTarget(target) == "pr" && pr.valid() {
		detail = strings.TrimSpace("PR #" + strconv.Itoa(pr.Number) + " " + detail)
	}
	if detail == "" {
		if normalizeReviewTarget(target) == "plan" {
			detail = "plan"
		} else {
			detail = "chat's work"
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
	subject := "the work done in this chat (the code it changed, not only what its latest reply says)"
	if normalizeReviewTarget(target) == "plan" {
		subject = "the proposed plan"
	} else if normalizeReviewTarget(target) == "pr" {
		subject = "the pull request named in your instructions (its whole diff against its base branch)"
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
// so the frontend can anchor reliably on this exact turn when reading the copy's events. work is the chat's changed
// files and pull requests (reviewChatWork); a reply review without it still tells the reviewer to find the changes.
func reviewTurnMessage(target, focus, planText, work string) string {
	var b strings.Builder
	b.WriteString(reviewPromptAnchorTag)
	if normalizeReviewTarget(target) == "plan" {
		b.WriteString(" Review the proposed plan below for gaps, broken assumptions, risky ordering, or missing verification steps.")
	} else if normalizeReviewTarget(target) == "pr" {
		b.WriteString(" ")
		b.WriteString(strings.TrimSpace(work))
	} else {
		b.WriteString(" Review the work done in this chat: read the code it changed and the diffs, not only the latest reply's summary. Look for bugs, regressions, edge cases, missing safeguards, and claims in the reply the code does not back up.")
		if trimmed := strings.TrimSpace(work); trimmed != "" {
			b.WriteString("\n\n")
			b.WriteString(trimmed)
		} else {
			b.WriteString("\n\nNo saved file changes were recorded for this chat. Find what it changed yourself (git status, git diff and recent commits in the folders it worked in) before judging.")
		}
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

const (
	reviewWorkMaxFiles = 80
	reviewWorkMaxPRs   = 20
)

// reviewChatWork lists what the chat changed, from its saved reply change cards (newest first) and the pull requests
// linked from its replies, so the reviewer reads the actual code instead of judging the reply's summary. It returns the
// text and how many files and pull requests it named (for the [CHAT_REVIEW] log).
func reviewChatWork(history storeevents.ChatFileHistory) (string, int, int) {
	type file struct{ path, status string }
	type group struct {
		label string
		files []file
		seen  map[string]bool
	}
	var order []string
	groups := map[string]*group{}
	total := 0
	for _, event := range history.References {
		if event.Data == nil {
			continue
		}
		raw, err := json.Marshal(event.Data.Data)
		if err != nil {
			continue
		}
		var ref struct {
			Summary struct {
				Groups []struct {
					Root       string `json:"root"`
					Name       string `json:"name"`
					Branch     string `json:"branch"`
					GitHubRepo string `json:"github_repo"`
					Files      []struct {
						Path   string `json:"path"`
						Status string `json:"status"`
					} `json:"files"`
				} `json:"groups"`
			} `json:"summary"`
		}
		if json.Unmarshal(raw, &ref) != nil {
			continue
		}
		for _, g := range ref.Summary.Groups {
			key := g.Root + "\x00" + g.Name
			entry := groups[key]
			if entry == nil {
				parts := []string{"folder " + firstNonEmptyTrimmed(g.Root, ".")}
				if g.Branch != "" {
					parts = append(parts, "branch "+g.Branch)
				}
				if g.GitHubRepo != "" {
					parts = append(parts, "GitHub "+g.GitHubRepo)
				}
				entry = &group{label: firstNonEmptyTrimmed(g.Name, g.Root, "project files") + " (" + strings.Join(parts, ", ") + ")", seen: map[string]bool{}}
				groups[key] = entry
				order = append(order, key)
			}
			for _, f := range g.Files {
				if f.Path == "" || entry.seen[f.Path] || total >= reviewWorkMaxFiles {
					continue
				}
				entry.seen[f.Path] = true
				entry.files = append(entry.files, file{path: f.Path, status: f.Status})
				total++
			}
		}
	}
	var prs []string
	seenPR := map[string]bool{}
	for _, event := range history.PullRequests {
		if event.Data == nil || len(prs) >= reviewWorkMaxPRs {
			continue
		}
		raw, err := json.Marshal(event.Data.Data)
		if err != nil {
			continue
		}
		var linked struct {
			PullRequests []linkedPullRequest `json:"pull_requests"`
		}
		if json.Unmarshal(raw, &linked) != nil {
			continue
		}
		for _, pr := range linked.PullRequests {
			key := pr.Repository + "#" + strconv.Itoa(pr.Number)
			if pr.Number == 0 || seenPR[key] || len(prs) >= reviewWorkMaxPRs {
				continue
			}
			seenPR[key] = true
			line := "- " + key + " (" + firstNonEmptyTrimmed(pr.State, "open") + ")"
			if pr.Title != "" {
				line += ": " + pr.Title
			}
			prs = append(prs, line)
		}
	}
	if total == 0 && len(prs) == 0 {
		return "", 0, 0
	}
	var b strings.Builder
	if total > 0 {
		b.WriteString("Files this chat changed (newest first):\n")
		for _, key := range order {
			entry := groups[key]
			if len(entry.files) == 0 {
				continue
			}
			b.WriteString("- " + entry.label + ":\n")
			for _, f := range entry.files {
				b.WriteString("  - " + f.path)
				if f.status != "" {
					b.WriteString(" (" + f.status + ")")
				}
				b.WriteString("\n")
			}
		}
	}
	if len(prs) > 0 {
		b.WriteString("Pull requests linked from this chat:\n")
		b.WriteString(strings.Join(prs, "\n"))
		b.WriteString("\n")
	}
	b.WriteString("How to read the changes: in each folder use git status, git diff and git log -p on these files; for a merged or closed pull request use gh pr diff <number> -R <repository> or git show on its commits (its folder may be gone). Base every finding on the code you read.")
	return b.String(), total, len(prs)
}

// reviewPRWork tells a "pr" review which pull request to read and how to point
// at lines so its findings can be posted as line comments (#5449).
func reviewPRWork(pr *chatReviewPR) string {
	if !pr.valid() {
		return ""
	}
	repo, n := strings.TrimSpace(pr.Repository), strconv.Itoa(pr.Number)
	return "Review pull request #" + n + " in " + repo + ": read its description and its whole diff against its base branch " +
		"(`gh pr view " + n + " -R " + repo + "` and `gh pr diff " + n + " -R " + repo + "`; if gh is unavailable, find the PR's branch in the local checkout and diff it against its base). " +
		"Look for bugs, regressions, edge cases, missing safeguards, and claims in the description the code does not back up. " +
		"When a finding is about a changed line, set \"where\" to \"path:line\": the file path from the repository root and the line number in the pull request's new version of the file, so it can be posted as a line comment on the PR."
}
