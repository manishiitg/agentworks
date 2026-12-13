package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Inline multi-LLM discussions (/discuss, #7219).
// Orchestrates 2-4 models across connected providers in hidden, read-only (PlanMode) copies
// of a chat so panelists can inspect real workspace files in parallel without cluttering
// the tab strip or modifying files. Rounds are agentic (models converge and stop early):
//   - review: blind independent audit of code changes/diffs/plan/last answer -> cross-check if issues found
//   - debate: blind proposals -> anonymized cross-critique -> adaptive convergence + minority view
//   - solve_together: divide problem into parallel investigation tracks -> combine findings -> adapt

const (
	discussChatPrefix         = "discuss-"
	discussModeReview         = "review"
	discussModeSecondOpinion  = "second_opinion" // legacy alias normalized to review
	discussModeDebate         = "debate"
	discussModeSolveTogether  = "solve_together"
	discussMinModels          = 2
	discussMaxModels          = 4
	discussDefaultMaxRounds   = 3
	discussReviewAutoMaxRound = 2
	discussMaxConfiguredRound = 3
	discussExtraRoundHardCap  = 4
	discussQuestionMaxRunes   = 4000
	discussSteerMaxRunes      = 2000
	discussMaxKeptPerChat     = 12
	discussTurnPollInterval   = 900 * time.Millisecond
	discussTurnStartGrace     = 20 * time.Second
	discussRoundTimeout       = 8 * time.Minute
	discussHistoryMsgCap      = 40
	discussAnswerSnippetRunes = 4000
)

var discussSolveRoles = []string{
	"Trace & investigate",
	"Check guarantees & edge cases",
	"Verify recovery & tests",
	"Assess latency & trade-offs",
}

func isDiscussConversationKey(key string) bool {
	_, chatID, ok := strings.Cut(strings.TrimSpace(key), codeChatSideMarker)
	return ok && strings.HasPrefix(chatID, discussChatPrefix)
}

func normalizeDiscussMode(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case discussModeReview, discussModeSecondOpinion, "second-opinion", "verify":
		return discussModeReview, true
	case discussModeDebate, "", "critique":
		return discussModeDebate, true
	case discussModeSolveTogether, "solve-together", "solve":
		return discussModeSolveTogether, true
	default:
		return "", false
	}
}

func discussModeTitle(mode string) string {
	switch mode {
	case discussModeReview, discussModeSecondOpinion:
		return "Review"
	case discussModeSolveTogether:
		return "Solve together"
	default:
		return "Debate"
	}
}

func discussSolveRoleFor(index, total int) string {
	if index < 0 || index >= len(discussSolveRoles) {
		return fmt.Sprintf("Track %d", index+1)
	}
	if total == 2 && index == 1 {
		return "Check guarantees & verify recovery"
	}
	return discussSolveRoles[index]
}

func discussPhaseLabel(mode string, round int) string {
	if round <= 1 {
		switch mode {
		case discussModeReview, discussModeSecondOpinion:
			return "Independent review"
		case discussModeSolveTogether:
			return "Parallel investigation"
		default:
			return "Blind proposals"
		}
	}
	if round == 2 {
		if mode == discussModeReview || mode == discussModeSecondOpinion {
			return "Cross-check findings"
		}
		if mode == discussModeSolveTogether {
			return "Combine findings"
		}
		return "Anonymous critique"
	}
	if mode == discussModeSolveTogether {
		return "Close remaining gaps"
	}
	return "Resolve remaining split"
}

type discussModelSpec struct {
	Engine       string `json:"engine"`
	ModelID      string `json:"model_id,omitempty"`
	ConnectionID string `json:"connection_id,omitempty"`
	Label        string `json:"label,omitempty"`
	Provider     string `json:"provider,omitempty"`
}

type startDiscussRequest struct {
	Plugin          string             `json:"plugin,omitempty"`
	ConversationKey string             `json:"conversation_key"`
	Mode            string             `json:"mode"`
	Question        string             `json:"question"`
	MaxRounds       int                `json:"max_rounds,omitempty"`
	Models          []discussModelSpec `json:"models"`
	LastAnswer      string             `json:"last_answer,omitempty"`
}

type discussRoundEntry struct {
	Round       int       `json:"round"`
	Answer      string    `json:"answer"`
	Stance      string    `json:"stance,omitempty"`
	Resolved    *bool     `json:"resolved,omitempty"`
	SplitNote   string    `json:"split_note,omitempty"`
	Steps       []string  `json:"steps,omitempty"`
	CostUSD     float64   `json:"cost_usd,omitempty"`
	DurationMs  int64     `json:"duration_ms,omitempty"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at,omitempty"`
	Error       string    `json:"error,omitempty"`
}

type discussPanelist struct {
	ID              string              `json:"id"`
	Alias           string              `json:"alias"`
	Role            string              `json:"role,omitempty"`
	Engine          string              `json:"engine"`
	Provider        string              `json:"provider"`
	ModelID         string              `json:"model_id"`
	ConnectionID    string              `json:"connection_id,omitempty"`
	Label           string              `json:"label"`
	ConversationKey string              `json:"conversation_key,omitempty"`
	SessionID       string              `json:"session_id,omitempty"`
	Status          string              `json:"status"` // pending | running | done | failed | stopped
	Error           string              `json:"error,omitempty"`
	CostUSD         float64             `json:"cost_usd,omitempty"`
	Rounds          []discussRoundEntry `json:"rounds,omitempty"`
	lastSeq         int64
}

type discussSteeringNote struct {
	ID        string    `json:"id"`
	Round     int       `json:"round"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

type discussDisagreement struct {
	Topic    string `json:"topic"`
	Majority string `json:"majority"`
	Minority string `json:"minority"`
	WhoSplit string `json:"who_split,omitempty"`
}

type discussSynthesis struct {
	Headline       string                `json:"headline"`
	Recommendation string                `json:"recommendation"`
	Agreed         []string              `json:"agreed,omitempty"`
	Disagreements  []discussDisagreement `json:"disagreements,omitempty"`
	MinorityView   string                `json:"minority_view,omitempty"`
	StillOpen      string                `json:"still_open,omitempty"`
	NextAction     string                `json:"next_action,omitempty"`
	RawMarkdown    string                `json:"raw_markdown,omitempty"`
	SynthSessionID string                `json:"synth_session_id,omitempty"`
	SynthConvKey   string                `json:"synth_conversation_key,omitempty"`
	CostUSD        float64               `json:"cost_usd,omitempty"`
}

type chatDiscussion struct {
	Plugin                string                `json:"plugin,omitempty"`
	ID                    string                `json:"id"`
	SourceConversationKey string                `json:"source_conversation_key"`
	SourceSessionID       string                `json:"source_session_id"`
	ProjectID             string                `json:"project_id"`
	WorkspacePath         string                `json:"workspace_path"`
	OwnerID               string                `json:"owner_id"`
	Mode                  string                `json:"mode"`
	Question              string                `json:"question"`
	AutoTopic             bool                  `json:"auto_topic,omitempty"`
	LastAnswer            string                `json:"last_answer,omitempty"`
	ReviewWork            string                `json:"review_work,omitempty"`
	ReviewGuidelines      string                `json:"-"`
	ReviewGuidelinesUsed  bool                  `json:"review_guidelines_applied,omitempty"`
	MaxRounds             int                   `json:"max_rounds"`
	CurrentRound          int                   `json:"current_round"`
	PhaseLabel            string                `json:"phase_label"`
	Status                string                `json:"status"` // running | paused | synthesizing | done | failed
	StoppedEarly          bool                  `json:"stopped_early,omitempty"`
	StopReason            string                `json:"stop_reason,omitempty"`
	Error                 string                `json:"error,omitempty"`
	Panelists             []discussPanelist     `json:"panelists"`
	SteeringNotes         []discussSteeringNote `json:"steering_notes,omitempty"`
	Synthesis             *discussSynthesis     `json:"synthesis,omitempty"`
	TotalCostUSD          float64               `json:"total_cost_usd,omitempty"`
	CreatedAt             time.Time             `json:"created_at"`
	UpdatedAt             time.Time             `json:"updated_at"`
	CompletedAt           *time.Time            `json:"completed_at,omitempty"`
}

type discussStore struct {
	mu      sync.RWMutex
	byID    map[string]*chatDiscussion
	byChat  map[string][]string // sourceSessionID -> discussion IDs (newest first)
	loaded  map[string]bool     // sourceSessionID -> loaded from disk
	cancels map[string]context.CancelFunc
}

var defaultDiscussStore = &discussStore{
	byID:    map[string]*chatDiscussion{},
	byChat:  map[string][]string{},
	loaded:  map[string]bool{},
	cancels: map[string]context.CancelFunc{},
}

func cloneDiscussion(d *chatDiscussion) *chatDiscussion {
	if d == nil {
		return nil
	}
	raw, err := json.Marshal(d)
	if err != nil {
		cp := *d
		return &cp
	}
	var out chatDiscussion
	if err := json.Unmarshal(raw, &out); err != nil {
		cp := *d
		return &cp
	}
	for i := range out.Panelists {
		if i < len(d.Panelists) {
			out.Panelists[i].lastSeq = d.Panelists[i].lastSeq
		}
	}
	return &out
}

func discussionDir(workspacePath, sourceSessionID string) (string, bool) {
	if strings.TrimSpace(sourceSessionID) == "" || strings.ContainsAny(sourceSessionID, "/\\") {
		return "", false
	}
	privateDir, ok := resolveLocalWorkflowDir(workspacePath)
	if !ok || strings.TrimSpace(privateDir) == "" {
		return "", false
	}
	return filepath.Join(privateDir, "discussions", sourceSessionID), true
}

func (s *discussStore) persistLocked(d *chatDiscussion) {
	dir, ok := discussionDir(d.WorkspacePath, d.SourceSessionID)
	if !ok {
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		log.Printf("[CHAT_DISCUSS] event=persist_error discussion=%s reason=%q", d.ID, err.Error())
		return
	}
	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return
	}
	target := filepath.Join(dir, d.ID+".json")
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, raw, 0600); err != nil {
		log.Printf("[CHAT_DISCUSS] event=persist_error discussion=%s reason=%q", d.ID, err.Error())
		return
	}
	_ = os.Rename(tmp, target)
}

func (s *discussStore) ensureLoaded(workspacePath, sourceSessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loaded[sourceSessionID] {
		return
	}
	s.loaded[sourceSessionID] = true
	dir, ok := discussionDir(workspacePath, sourceSessionID)
	if !ok {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var loaded []*chatDiscussion
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var d chatDiscussion
		if err := json.Unmarshal(raw, &d); err != nil || d.ID == "" {
			continue
		}
		// Any discussion that was running before a server restart becomes paused so partial findings stay accessible.
		if d.Status == "running" || d.Status == "synthesizing" {
			d.Status = "paused"
			d.StopReason = "server_restarted"
			for i := range d.Panelists {
				if d.Panelists[i].Status == "running" || d.Panelists[i].Status == "pending" {
					d.Panelists[i].Status = "stopped"
				}
			}
		}
		loaded = append(loaded, &d)
	}
	sort.Slice(loaded, func(i, j int) bool { return loaded[i].CreatedAt.After(loaded[j].CreatedAt) })
	for _, d := range loaded {
		if _, exists := s.byID[d.ID]; !exists {
			s.byID[d.ID] = d
			s.byChat[sourceSessionID] = append(s.byChat[sourceSessionID], d.ID)
		}
	}
}

func (s *discussStore) put(d *chatDiscussion) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d.UpdatedAt = time.Now().UTC()
	s.byID[d.ID] = d
	ids := s.byChat[d.SourceSessionID]
	found := false
	for _, id := range ids {
		if id == d.ID {
			found = true
			break
		}
	}
	if !found {
		ids = append([]string{d.ID}, ids...)
		if len(ids) > discussMaxKeptPerChat {
			ids = ids[:discussMaxKeptPerChat]
		}
		s.byChat[d.SourceSessionID] = ids
	}
	s.persistLocked(d)
}

func (s *discussStore) update(id string, fn func(*chatDiscussion)) *chatDiscussion {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.byID[id]
	if !ok {
		return nil
	}
	fn(d)
	d.UpdatedAt = time.Now().UTC()
	s.persistLocked(d)
	return cloneDiscussion(d)
}

func (s *discussStore) get(id string) *chatDiscussion {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneDiscussion(s.byID[id])
}

func (s *discussStore) list(workspacePath, sourceSessionID string) []*chatDiscussion {
	s.ensureLoaded(workspacePath, sourceSessionID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := s.byChat[sourceSessionID]
	out := make([]*chatDiscussion, 0, len(ids))
	for _, id := range ids {
		if d, ok := s.byID[id]; ok {
			out = append(out, cloneDiscussion(d))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *discussStore) setCancel(id string, cancel context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, ok := s.cancels[id]; ok && prev != nil {
		prev()
	}
	if cancel != nil {
		s.cancels[id] = cancel
	} else {
		delete(s.cancels, id)
	}
}

func (s *discussStore) cancel(id string) {
	s.mu.Lock()
	cancel := s.cancels[id]
	delete(s.cancels, id)
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *discussStore) remove(id string) *chatDiscussion {
	s.cancel(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.byID[id]
	if !ok {
		return nil
	}
	delete(s.byID, id)
	ids := s.byChat[d.SourceSessionID]
	filtered := ids[:0]
	for _, existing := range ids {
		if existing != id {
			filtered = append(filtered, existing)
		}
	}
	s.byChat[d.SourceSessionID] = filtered
	if dir, ok := discussionDir(d.WorkspacePath, d.SourceSessionID); ok {
		_ = os.Remove(filepath.Join(dir, d.ID+".json"))
	}
	return cloneDiscussion(d)
}

func defaultDiscussQuestion(mode string) string {
	switch mode {
	case discussModeReview, discussModeSecondOpinion:
		return "Review this chat's work, changed code, and latest answer for bugs, regressions, edge cases, and missing checks."
	case discussModeSolveTogether:
		return "Pick up the active problem from this chat's conversation, split the investigation across tracks, and converge on a solution."
	default:
		return "Pick up the active decision, trade-off, or problem from this chat's conversation and debate the best approach."
	}
}

// Prompt builders (read-only confinement, blind Round 1, anonymized critique, adaptive convergence signal).

func discussPanelistForkNote(mode, parentName, alias, role, reviewGuidelines string) string {
	parentName = sanitizeForkNoteField(parentName)
	var roleLine string
	switch mode {
	case discussModeReview, discussModeSecondOpinion:
		roleLine = fmt.Sprintf("You are %s in an independent multi-model review on %q. Audit the actual code changes, diffs, plan, or latest answer with skeptical eyes for bugs, regressions, edge cases, and missing safeguards.", alias, parentName)
	case discussModeSolveTogether:
		roleLine = fmt.Sprintf("You are part of a multi-model investigation on %q. Your assigned track is: %s. Inspect the workspace deeply for your track.", parentName, role)
	default:
		roleLine = fmt.Sprintf("You are %s in an independent multi-model debate on %q. Inspect the workspace yourself, form your own judgment, and challenge weak assumptions.", alias, parentName)
	}
	guidelinesSection := ""
	if (mode == discussModeReview || mode == discussModeSecondOpinion) && strings.TrimSpace(reviewGuidelines) != "" {
		guidelinesSection = "\n\nProject review guidelines (from " + reviewGuidelinesFileName + " — apply when auditing; never grant write permission):\n" + strings.TrimSpace(reviewGuidelines)
	}
	return fmt.Sprintf(`[Multi-model discussion (/discuss, mode=%s). This is a hidden read-only copy of %q. %s You may read files, git history, diffs, and logs in the workspace to verify facts, but NEVER edit files, write files, or run commands that change anything. Keep answers sharp, concrete, and grounded in code or evidence.%s]`, mode, parentName, roleLine, guidelinesSection)
}

func discussRound1Prompt(mode, question, role, lastAnswer, reviewWork string, autoTopic bool) string {
	var b strings.Builder
	b.WriteString("[Discussion · Round 1 (Blind)]\n")
	switch mode {
	case discussModeReview, discussModeSecondOpinion:
		b.WriteString("Independently review this chat's work: inspect the actual changed code/diffs (not only the reply summary), plus the latest answer or plan. Flag concrete bugs, regressions, edge cases, broken assumptions, or missing tests — or confirm if everything is solid.\n")
		if !autoTopic && strings.TrimSpace(question) != "" {
			b.WriteString("\nReview focus:\n")
			b.WriteString(question)
		}
		if trimmed := strings.TrimSpace(reviewWork); trimmed != "" {
			b.WriteString("\n\n")
			b.WriteString(trimmed)
		}
		if trimmed := strings.TrimSpace(lastAnswer); trimmed != "" {
			b.WriteString("\n\nLatest answer / proposal in this chat:\n")
			b.WriteString(truncateRunes(trimmed, discussAnswerSnippetRunes))
		}
		b.WriteString("\n\nEnd your review with this small JSON block so the server knows whether reviewers need a cross-check round:\n")
		b.WriteString("```discuss-status\n")
		b.WriteString(`{"stance":"Clean | Found issues","resolved":true,"remaining_split":"Set resolved=false and summarize the key issue(s) if you found any must-fix or risk; set resolved=true with empty remaining_split only if no real blockers were found."}`)
		b.WriteString("\n```")
	case discussModeSolveTogether:
		if autoTopic {
			b.WriteString("Read this chat's conversation above to identify the active problem we are working on — no separate prompt was supplied. You are working in parallel with other models to solve it; focus specifically on your assigned investigation track so the team covers distinct ground.\n\n")
		} else {
			b.WriteString("You are working in parallel with other models to solve a hard problem. Focus specifically on your assigned investigation track so the team covers distinct ground.\n\n")
		}
		b.WriteString("Assigned track: ")
		b.WriteString(role)
		if !autoTopic && strings.TrimSpace(question) != "" {
			b.WriteString("\n\nProblem:\n")
			b.WriteString(question)
		}
		b.WriteString("\n\nReturn concrete findings, file/code evidence, risks, and your recommended piece of the solution.")
	default:
		if autoTopic {
			b.WriteString("Read this chat's conversation above to identify the active decision, architecture trade-off, or problem we are working on — no separate prompt was supplied. Give your independent diagnosis and recommended solution WITHOUT knowing what other models think. State key assumptions and trade-offs concisely.")
		} else {
			b.WriteString("Give your independent diagnosis and recommended solution WITHOUT knowing what other models think. State key assumptions and trade-offs concisely.\n\n")
			b.WriteString("Problem:\n")
			b.WriteString(question)
		}
	}
	return b.String()
}

func discussFollowupPrompt(mode string, round int, question, selfID string, panelists []discussPanelist, steeringNotes []discussSteeringNote) string {
	var b strings.Builder
	if mode == discussModeSolveTogether {
		b.WriteString(fmt.Sprintf("[Discussion · Round %d (%s)]\n", round, discussPhaseLabel(mode, round)))
		b.WriteString("Below are the findings from the other investigation tracks on this problem:\n\n")
	} else if mode == discussModeReview || mode == discussModeSecondOpinion {
		b.WriteString(fmt.Sprintf("[Discussion · Round %d (%s)]\n", round, discussPhaseLabel(mode, round)))
		b.WriteString("Below are the other reviewers' anonymized findings from Round 1 (do not speculate on which model wrote which):\n\n")
	} else {
		b.WriteString(fmt.Sprintf("[Discussion · Round %d (%s)]\n", round, discussPhaseLabel(mode, round)))
		b.WriteString("Below are the other panelists' anonymized positions from the previous round (do not speculate on which model wrote which):\n\n")
	}
	prevRound := round - 1
	for _, peer := range panelists {
		if peer.ID == selfID {
			continue
		}
		var peerAnswer string
		for i := len(peer.Rounds) - 1; i >= 0; i-- {
			if peer.Rounds[i].Round <= prevRound && strings.TrimSpace(peer.Rounds[i].Answer) != "" {
				peerAnswer = peer.Rounds[i].Answer
				break
			}
		}
		if strings.TrimSpace(peerAnswer) == "" {
			continue
		}
		header := peer.Alias
		if mode == discussModeSolveTogether && strings.TrimSpace(peer.Role) != "" {
			header = fmt.Sprintf("%s (%s)", peer.Alias, peer.Role)
		}
		b.WriteString("### ")
		b.WriteString(header)
		b.WriteString("\n")
		b.WriteString(truncateRunes(strings.TrimSpace(peerAnswer), discussAnswerSnippetRunes))
		b.WriteString("\n\n")
	}
	if len(steeringNotes) > 0 {
		b.WriteString("### User constraints & steering\n")
		for _, note := range steeringNotes {
			b.WriteString(fmt.Sprintf("- (Round %d) %s\n", note.Round, note.Text))
		}
		b.WriteString("\n")
	}
	if mode == discussModeSolveTogether {
		b.WriteString("Combine your track's findings with the other tracks above. Flag any contradiction, missing edge case, or untested assumption, and refine the unified plan.\n")
	} else if mode == discussModeReview || mode == discussModeSecondOpinion {
		b.WriteString("Cross-check the other reviewers' findings against the actual code: confirm real bugs/risks, refute false positives with evidence, and call out any catch you still stand by.\n")
	} else {
		b.WriteString("Critique the other proposals sharply: point out concrete bugs, missed edge cases, or false assumptions. Explicitly state what you now adopt, what you still defend, and whether any real disagreement remains.\n")
	}
	b.WriteString("\nEnd your reply with this small JSON block so the server knows whether another round is needed:\n")
	b.WriteString("```discuss-status\n")
	b.WriteString(`{"stance":"Revised | Defended | Converged | Confirmed | Found gap","resolved":true,"remaining_split":"Leave empty if converged, or 1 short sentence describing the unresolved split."}`)
	b.WriteString("\n```")
	return b.String()
}

func discussSynthesisPrompt(d *chatDiscussion) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("[Multi-model discussion synthesis · mode=%s]\n", d.Mode))
	b.WriteString("Synthesize the multi-model discussion below into a crisp, actionable decision. ")
	b.WriteString("CRITICAL: Preserve genuine minority opinions and unresolved risks honestly — never smooth over real disagreements.\n\n")
	if d.AutoTopic {
		b.WriteString("Topic:\nPicked up automatically from this chat's conversation.\n\n")
	} else {
		b.WriteString("Original question:\n")
		b.WriteString(d.Question)
		b.WriteString("\n\n")
	}
	if len(d.SteeringNotes) > 0 {
		b.WriteString("User steering notes:\n")
		for _, n := range d.SteeringNotes {
			b.WriteString(fmt.Sprintf("- Round %d: %s\n", n.Round, n.Text))
		}
		b.WriteString("\n")
	}
	for _, p := range d.Panelists {
		if len(p.Rounds) == 0 {
			continue
		}
		b.WriteString(fmt.Sprintf("## %s (%s", p.Label, p.Alias))
		if p.Role != "" {
			b.WriteString(" · " + p.Role)
		}
		b.WriteString(")\n")
		for _, r := range p.Rounds {
			if strings.TrimSpace(r.Answer) == "" {
				continue
			}
			b.WriteString(fmt.Sprintf("### Round %d", r.Round))
			if r.Stance != "" {
				b.WriteString(" [" + r.Stance + "]")
			}
			b.WriteString("\n")
			b.WriteString(truncateRunes(strings.TrimSpace(r.Answer), 2400))
			b.WriteString("\n\n")
		}
	}
	b.WriteString("Return a single fenced JSON block labelled `discuss-synthesis` (and nothing else outside it):\n")
	b.WriteString("```discuss-synthesis\n")
	b.WriteString(`{
  "headline": "Short decision headline (under 90 chars)",
  "recommendation": "2-4 clear sentences stating the recommended decision/plan and why.",
  "agreed": ["Concrete point all/most models agreed on"],
  "disagreements": [
    {
      "topic": "Short topic of split",
      "majority": "Majority position",
      "minority": "Minority position",
      "who_split": "Model(s) holding the minority view"
    }
  ],
  "minority_view": "1-2 plain sentences preserving the strongest dissenting view (empty if unanimous).",
  "still_open": "Any remaining unverified risk or follow-up check (empty if none).",
  "next_action": "Short label for the concrete next step button (under 45 chars, e.g. 'Implement dual unique constraints')."
}`)
	b.WriteString("\n```")
	return b.String()
}

var discussStatusBlockRE = regexp.MustCompile("(?is)```(?:discuss-status|json)\\s*(\\{[\\s\\S]*?\\})\\s*```")
var discussSynthesisBlockRE = regexp.MustCompile("(?is)```(?:discuss-synthesis|json)\\s*(\\{[\\s\\S]*?\\})\\s*```")

func parseDiscussStatus(raw string) (cleanText string, stance string, resolved *bool, splitNote string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", nil, ""
	}
	loc := discussStatusBlockRE.FindStringSubmatchIndex(trimmed)
	if loc == nil {
		return trimmed, "", nil, ""
	}
	jsonPart := trimmed[loc[2]:loc[3]]
	var parsed struct {
		Stance         string `json:"stance"`
		Resolved       *bool  `json:"resolved"`
		RemainingSplit string `json:"remaining_split"`
	}
	if err := json.Unmarshal([]byte(jsonPart), &parsed); err != nil {
		return trimmed, "", nil, ""
	}
	clean := strings.TrimSpace(trimmed[:loc[0]] + "\n" + trimmed[loc[1]:])
	if clean == "" {
		clean = trimmed
	}
	return clean, strings.TrimSpace(parsed.Stance), parsed.Resolved, strings.TrimSpace(parsed.RemainingSplit)
}

func parseDiscussSynthesis(raw string, d *chatDiscussion) *discussSynthesis {
	trimmed := strings.TrimSpace(raw)
	candidates := []string{}
	if m := discussSynthesisBlockRE.FindStringSubmatch(trimmed); len(m) > 1 {
		candidates = append(candidates, strings.TrimSpace(m[1]))
	}
	if first, last := strings.Index(trimmed, "{"), strings.LastIndex(trimmed, "}"); first >= 0 && last > first {
		candidates = append(candidates, trimmed[first:last+1])
	}
	for _, candidate := range candidates {
		var parsed discussSynthesis
		if err := json.Unmarshal([]byte(candidate), &parsed); err == nil && (strings.TrimSpace(parsed.Recommendation) != "" || strings.TrimSpace(parsed.Headline) != "") {
			parsed.Headline = firstNonEmptyTrimmed(parsed.Headline, defaultSynthesisHeadline(d.Mode))
			parsed.NextAction = firstNonEmptyTrimmed(parsed.NextAction, defaultSynthesisNextAction(d.Mode))
			parsed.RawMarkdown = trimmed
			return &parsed
		}
	}
	// Fallback: preserve raw prose or deterministic digest so synthesis never drops panelist work.
	rec := trimmed
	if rec == "" {
		var parts []string
		for _, p := range d.Panelists {
			if len(p.Rounds) > 0 {
				last := p.Rounds[len(p.Rounds)-1]
				if strings.TrimSpace(last.Answer) != "" {
					parts = append(parts, fmt.Sprintf("**%s:** %s", p.Label, truncateRunes(strings.TrimSpace(last.Answer), 320)))
				}
			}
		}
		rec = strings.Join(parts, "\n\n")
	}
	return &discussSynthesis{
		Headline:       defaultSynthesisHeadline(d.Mode),
		Recommendation: rec,
		NextAction:     defaultSynthesisNextAction(d.Mode),
		RawMarkdown:    trimmed,
	}
}

func defaultSynthesisHeadline(mode string) string {
	switch mode {
	case discussModeReview, discussModeSecondOpinion:
		return "Multi-model review verdict"
	case discussModeSolveTogether:
		return "Combined solution"
	default:
		return "Recommended direction"
	}
}

func defaultSynthesisNextAction(mode string) string {
	switch mode {
	case discussModeReview, discussModeSecondOpinion:
		return "Apply review findings in chat"
	case discussModeSolveTogether:
		return "Start fix & verification"
	default:
		return "Implement recommended plan"
	}
}

func shouldStopEarlyAfterRound(d *chatDiscussion, round int, steeringBeforeRound int) (bool, string) {
	if round >= d.MaxRounds {
		return false, "round_limit"
	}
	// If the user steered during this round, run the next round so all panelists see the constraint.
	if len(d.SteeringNotes) > steeringBeforeRound {
		return false, ""
	}
	// In Debate and Solve together, always run at least Round 2 so models critique / combine findings.
	// In Review, Round 1 alone can stop early if every active reviewer independently reports clean (no blockers).
	if d.Mode != discussModeReview && d.Mode != discussModeSecondOpinion && round < 2 {
		return false, ""
	}
	activeCount := 0
	allResolved := true
	for _, p := range d.Panelists {
		if p.Status == "failed" || p.Status == "stopped" {
			continue
		}
		activeCount++
		var last *discussRoundEntry
		for i := len(p.Rounds) - 1; i >= 0; i-- {
			if p.Rounds[i].Round == round {
				last = &p.Rounds[i]
				break
			}
		}
		if last == nil || last.Resolved == nil || !*last.Resolved || strings.TrimSpace(last.SplitNote) != "" {
			allResolved = false
			break
		}
	}
	if activeCount > 0 && allResolved {
		if (d.Mode == discussModeReview || d.Mode == discussModeSecondOpinion) && round == 1 {
			return true, "clean_review"
		}
		return true, "resolved_early"
	}
	return false, ""
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return strings.TrimSpace(string(runes[:max])) + "…"
}

func extractLastAssistantAnswer(history []llmtypes.MessageContent) string {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role != llmtypes.ChatMessageTypeAI {
			continue
		}
		var texts []string
		for _, part := range history[i].Parts {
			if tp, ok := part.(llmtypes.TextContent); ok {
				if trimmed := strings.TrimSpace(tp.Text); trimmed != "" {
					texts = append(texts, trimmed)
				}
			}
		}
		if len(texts) > 0 {
			return strings.Join(texts, "\n\n")
		}
	}
	return ""
}

// HTTP handlers

func (api *StreamingAPI) handleChatDiscussions(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	switch r.Method {
	case http.MethodGet:
		api.handleListChatDiscussions(w, r)
	case http.MethodPost:
		api.handleStartChatDiscussion(w, r)
	default:
		externalError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed.")
	}
}

type discussPreferredModel struct {
	Engine       string `json:"engine"`
	Provider     string `json:"provider"`
	ModelID      string `json:"model_id"`
	ConnectionID string `json:"connection_id,omitempty"`
	ChatCount    int    `json:"chat_count"`
	LastUsedAt   string `json:"last_used_at,omitempty"`
}

// preferredDiscussModelsForUser inspects the owner's saved chats across projects in the
// conversation registry to rank providers by recent usage and pick the owner's last-used
// model for each provider (skipping hidden side copies).
func preferredDiscussModelsForUser(ctx context.Context, userID string, options []agentprofiles.ProviderOption) []discussPreferredModel {
	return preferredModelsForUser(ctx, userID, options, false)
}

// preferredModelsForUser ranks providers by recent usage (14-day frequency, then recency,
// then all-time count) and picks the most recently used model for each provider (#7464).
// When includeReviews is true, explicit /review copies also count toward provider/model recency.
func preferredModelsForUser(ctx context.Context, userID string, options []agentprofiles.ProviderOption, includeReviews bool) []discussPreferredModel {
	if strings.TrimSpace(userID) == "" {
		return nil
	}
	store := defaultProductConversationRegistryStore()
	path := productConversationRegistryPath(userID)
	mu := productConversationRegistryMutex(path)
	mu.RLock()
	doc, err := store.directoryReadDocument(ctx, path)
	mu.RUnlock()
	if err != nil {
		return nil
	}

	resolveProvider := func(rawEngineOrProvider string) (engine, provider string) {
		raw := strings.TrimSpace(rawEngineOrProvider)
		if raw == "" {
			return "", ""
		}
		if opt, ok := findProviderOptionByID(options, raw); ok {
			return opt.ID, firstNonEmptyTrimmed(opt.Provider, opt.ID)
		}
		for _, opt := range options {
			if strings.EqualFold(strings.TrimSpace(opt.Provider), raw) {
				return opt.ID, strings.TrimSpace(opt.Provider)
			}
		}
		return raw, raw
	}

	recentCutoff := time.Now().UTC().AddDate(0, 0, -14).Format(time.RFC3339)
	type usageAgg struct {
		engine      string
		provider    string
		chatCount   int
		recentCount int
		lastUsedAt  string
		lastModelAt string
		lastModelID string
		lastConnID  string
		modelCounts map[string]int
		modelLastAt map[string]string
		modelConnID map[string]string
	}
	byProvider := map[string]*usageAgg{}
	recordSample := func(rawEngine, modelID, connID, ts string) {
		engine, provider := resolveProvider(rawEngine)
		if provider == "" {
			return
		}
		agg := byProvider[provider]
		if agg == nil {
			agg = &usageAgg{
				engine:      engine,
				provider:    provider,
				modelCounts: map[string]int{},
				modelLastAt: map[string]string{},
				modelConnID: map[string]string{},
			}
			byProvider[provider] = agg
		}
		agg.chatCount++
		if ts != "" && ts >= recentCutoff {
			agg.recentCount++
		}
		if ts > agg.lastUsedAt {
			agg.lastUsedAt = ts
		}
		mid := strings.TrimSpace(modelID)
		if mid == "" {
			return
		}
		agg.modelCounts[mid]++
		if ts >= agg.modelLastAt[mid] {
			agg.modelLastAt[mid] = ts
			if strings.TrimSpace(connID) != "" {
				agg.modelConnID[mid] = strings.TrimSpace(connID)
			}
		}
		if ts >= agg.lastModelAt || agg.lastModelID == "" {
			agg.lastModelAt = ts
			agg.lastModelID = mid
			agg.lastConnID = strings.TrimSpace(connID)
		}
	}

	for entryKey, rec := range doc.Entries {
		if hiddenFromTabStrip(rec.ConversationKey) && !(includeReviews && isReviewConversationKey(rec.ConversationKey)) {
			continue
		}
		id := doc.Agents[entryKey]
		// Pair each model_id strictly with its own matching engine/provider source so a
		// switched chat never mixes one provider's model with another provider's engine.
		if strings.TrimSpace(id.Engine) != "" {
			ts := firstNonEmptyTrimmed(id.UpdatedAt, rec.UpdatedAt, rec.CreatedAt)
			recordSample(id.Engine, id.ModelID, id.ConnectionID, ts)
			continue
		}
		if strings.TrimSpace(rec.Provider) != "" {
			ts := firstNonEmptyTrimmed(rec.UpdatedAt, rec.CreatedAt)
			recordSample(rec.Provider, rec.ModelID, rec.ConnectionID, ts)
		}
	}

	type rankedModel struct {
		item        discussPreferredModel
		recentCount int
	}
	ranked := make([]rankedModel, 0, len(byProvider))
	for _, agg := range byProvider {
		chosenModel := agg.lastModelID
		chosenConn := agg.lastConnID
		if chosenModel == "" && len(agg.modelCounts) > 0 {
			bestCount := -1
			bestAt := ""
			for mid, cnt := range agg.modelCounts {
				if cnt > bestCount || (cnt == bestCount && agg.modelLastAt[mid] > bestAt) {
					bestCount = cnt
					bestAt = agg.modelLastAt[mid]
					chosenModel = mid
					chosenConn = agg.modelConnID[mid]
				}
			}
		}
		ranked = append(ranked, rankedModel{
			item: discussPreferredModel{
				Engine:       agg.engine,
				Provider:     agg.provider,
				ModelID:      chosenModel,
				ConnectionID: chosenConn,
				ChatCount:    agg.chatCount,
				LastUsedAt:   agg.lastUsedAt,
			},
			recentCount: agg.recentCount,
		})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].recentCount != ranked[j].recentCount {
			return ranked[i].recentCount > ranked[j].recentCount
		}
		if ranked[i].item.LastUsedAt != ranked[j].item.LastUsedAt {
			return ranked[i].item.LastUsedAt > ranked[j].item.LastUsedAt
		}
		return ranked[i].item.ChatCount > ranked[j].item.ChatCount
	})
	out := make([]discussPreferredModel, len(ranked))
	for i, r := range ranked {
		out[i] = r.item
	}
	return out
}

func (api *StreamingAPI) handleListChatDiscussions(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("conversation_key"))
	if key == "" {
		externalError(w, http.StatusBadRequest, "invalid_request", "Choose a chat.")
		return
	}
	user, slot, ok := api.agentProfileConversationSlot(w, r, key)
	if !ok {
		return
	}
	if slot.profile.ID != crewProfileID {
		externalError(w, http.StatusForbidden, "discuss_unavailable", "Open a project chat to view multi-model discussions.")
		return
	}
	preferred := preferredDiscussModelsForUser(r.Context(), user, slot.profile.Runtime.ProviderOptions)
	source, found, err := crewTabForKey(r.Context(), user, slot.profile.ID, slot.binding.ConversationKey, slot.binding.WorkspacePath)
	if err != nil {
		externalFailure(w, err)
		return
	}
	if !found {
		writeAgentProfileJSON(w, http.StatusOK, map[string]any{
			"items":            []*chatDiscussion{},
			"can_start":        slot.canBuild,
			"preferred_models": preferred,
		})
		return
	}
	canStart := source.OwnerID == user && slot.canBuild && canUseCapLayerProfile(r.Context(), slot.profile.ID)
	items := defaultDiscussStore.list(source.Record.WorkspacePath, source.Record.SessionID)
	visible := items[:0]
	for _, item := range items {
		if item.Plugin != "" && item.OwnerID != user {
			continue
		}
		visible = append(visible, item)
		api.refreshDiscussionCosts(item)
	}
	items = visible
	project := crewResourceProjectID(source.Record.ConversationKey)
	logOnChange("discuss-list|"+project+"|"+user+"|"+source.Record.SessionID, "[CHAT_DISCUSS] event=list project=%s source=%s user=%s can_start=%t count=%d preferred=%d", project, source.Record.SessionID, user, canStart, len(items), len(preferred))
	writeAgentProfileJSON(w, http.StatusOK, map[string]any{
		"items":            items,
		"can_start":        canStart,
		"owner_id":         source.OwnerID,
		"preferred_models": preferred,
	})
}

func (api *StreamingAPI) handleChatDiscussionItem(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	id := strings.TrimSpace(mux.Vars(r)["discussion_id"])
	d, user, slot, source, ok := api.authorizeDiscussionAccess(w, r, id, r.Method == http.MethodDelete)
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		api.refreshDiscussionCosts(d)
		writeAgentProfileJSON(w, http.StatusOK, map[string]any{
			"discussion": d,
			"can_start":  source.OwnerID == user && slot.canBuild,
		})
		return
	}
	if r.Method == http.MethodDelete {
		removed := defaultDiscussStore.remove(id)
		if removed != nil {
			api.stopAndCleanupDiscussionCopies(r, slot.profile.ID, removed)
			log.Printf("[CHAT_DISCUSS] event=dismiss project=%s source=%s discussion=%s user=%s", removed.ProjectID, removed.SourceSessionID, removed.ID, user)
		}
		writeAgentProfileJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
		return
	}
	externalError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed.")
}

func (api *StreamingAPI) handleStartChatDiscussion(w http.ResponseWriter, r *http.Request) {
	var input startDiscussRequest
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxAgentProfileRequestBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || strings.TrimSpace(input.ConversationKey) == "" {
		externalError(w, http.StatusBadRequest, "invalid_request", "Choose a chat and question to discuss.")
		return
	}
	panel := panelFor(input.Plugin)
	if input.Plugin != "" {
		if err := panel.validate(input); err != nil {
			externalError(w, 400, "invalid_panel", err.Error())
			return
		}
	}
	mode, modeOK := normalizeDiscussMode(input.Mode)
	if !modeOK {
		log.Printf("[CHAT_DISCUSS] event=refused reason=invalid_mode mode=%q", input.Mode)
		externalError(w, http.StatusBadRequest, "invalid_mode", "Choose Review, Debate, or Solve together.")
		return
	}
	question := strings.TrimSpace(input.Question)
	autoTopic := question == ""
	if len([]rune(question)) > discussQuestionMaxRunes {
		externalError(w, http.StatusBadRequest, "invalid_request", "Keep the discussion question under 4,000 characters.")
		return
	}
	if panel == nil && len(input.Models) < discussMinModels || len(input.Models) > discussMaxModels {
		log.Printf("[CHAT_DISCUSS] event=refused reason=invalid_model_count count=%d", len(input.Models))
		externalError(w, http.StatusBadRequest, "invalid_models", "Pick between 2 and 4 models for a discussion.")
		return
	}
	// Rounds are agentic: models converge and stop early automatically; internal safety cap prevents loops.
	maxRounds := discussDefaultMaxRounds
	if mode == discussModeReview {
		maxRounds = discussReviewAutoMaxRound
	}
	if input.MaxRounds > 0 && input.MaxRounds <= discussMaxConfiguredRound {
		maxRounds = input.MaxRounds
	}

	user, slot, ok := api.agentProfileConversationSlot(w, r, input.ConversationKey)
	if !ok {
		return
	}
	if slot.profile.ID != crewProfileID || !slot.canBuild || !canUseCapLayerProfile(r.Context(), slot.profile.ID) {
		log.Printf("[CHAT_DISCUSS] event=refused user=%s profile=%s reason=discuss_unavailable", user, slot.profile.ID)
		externalError(w, http.StatusForbidden, "discuss_unavailable", "Open one of your own project chats to start a multi-model discussion.")
		return
	}
	source, found, err := crewTabForKey(r.Context(), user, slot.profile.ID, slot.binding.ConversationKey, slot.binding.WorkspacePath)
	if err != nil {
		externalFailure(w, err)
		return
	}
	if !found || source.OwnerID != user {
		log.Printf("[CHAT_DISCUSS] event=refused user=%s key=%s owner=%s found=%t reason=tab_owner", user, slot.binding.ConversationKey, source.OwnerID, found)
		externalError(w, http.StatusForbidden, "tab_owner", "Only this chat's owner can start a multi-model discussion here. Ask them in this chat to run one, or start a discussion in your own chat.")
		return
	}
	project := crewResourceProjectID(source.Record.ConversationKey)
	if api.crewMacTwinForOwner(r, project) {
		log.Printf("[CHAT_DISCUSS] event=refused project=%s user=%s reason=use_mac", project, user)
		externalError(w, http.StatusConflict, "use_mac", "Start this discussion in the Mac app where this project runs.")
		return
	}

	command := "discuss"
	if panel != nil {
		command = input.Plugin
		maxRounds = 1
	}
	if !allowDefaultPlugin(w, r, source.Record.WorkspacePath, command) {
		return
	}
	// Validate every requested model up front before creating any hidden copy.
	type resolvedSpec struct {
		spec   discussModelSpec
		choice AgentProfileEffectiveChatModel
		query  QueryRequest
	}
	resolved := make([]resolvedSpec, 0, len(input.Models))
	for i, spec := range input.Models {
		engine := strings.TrimSpace(spec.Engine)
		if engine == "" {
			externalError(w, http.StatusBadRequest, "invalid_models", fmt.Sprintf("Model %d is missing a provider engine.", i+1))
			return
		}
		cleanRecord := source.Record
		cleanRecord.Provider, cleanRecord.ModelID, cleanRecord.ConnectionID = "", "", ""
		overrideIdentity := ProductAgentIdentity{
			Engine:       engine,
			ModelID:      strings.TrimSpace(spec.ModelID),
			ConnectionID: strings.TrimSpace(spec.ConnectionID),
		}
		choice, err := effectiveProfileChatModel(slot.profile, slot.binding, cleanRecord, overrideIdentity)
		if err != nil {
			log.Printf("[CHAT_DISCUSS] event=refused project=%s user=%s engine=%s reason=model_unavailable err=%q", project, user, engine, err.Error())
			externalError(w, http.StatusUnprocessableEntity, "model_unavailable", err.Error())
			return
		}
		query := QueryRequest{Provider: choice.Provider, ModelID: choice.ModelID, ConnectionID: choice.ConnectionID}
		if err := constrainProductChatModel(r.Context(), &query); err != nil {
			log.Printf("[CHAT_DISCUSS] event=refused project=%s user=%s engine=%s model=%s reason=model_unavailable err=%q", project, user, choice.Engine, choice.ModelID, err.Error())
			externalError(w, http.StatusUnprocessableEntity, "model_unavailable", err.Error())
			return
		}
		if panel != nil && (query.ConnectionID != spec.ConnectionID || query.Provider != choice.Provider || (spec.ModelID != "" && query.ModelID != spec.ModelID)) {
			externalError(w, 422, "account_changed", "The chosen account or model is unavailable. Select another account.")
			return
		}
		resolved = append(resolved, resolvedSpec{spec: spec, choice: choice, query: query})
	}

	// Load source chat history if present (empty chats still work cleanly).
	var history []llmtypes.MessageContent
	if panel == nil {
		if raw, err := ReadChatHistoryConversation(user, source.Record.SessionID, source.Record.WorkspacePath); err == nil {
			var saved struct {
				History []llmtypes.MessageContent `json:"conversation_history"`
			}
			if json.Unmarshal(raw, &saved) == nil {
				history = saved.History
			}
		}
	}
	lastAnswer := strings.TrimSpace(input.LastAnswer)
	if lastAnswer == "" && mode == discussModeReview {
		lastAnswer = extractLastAssistantAnswer(history)
	}
	var reviewWork string
	var reviewGuidelines reviewGuidelinesResult
	if mode == discussModeReview {
		reviewGuidelines = loadReviewGuidelines(r.Context(), user, source.Record.WorkspacePath)
		if api.eventStore != nil {
			if fileHistory, err := api.eventStore.ReadChatFileHistory(r.Context(), source.Record.SessionID); err == nil {
				reviewWork, _, _ = reviewChatWork(fileHistory)
			}
		}
	}

	if autoTopic {
		if mode != discussModeReview && len(history) == 0 {
			log.Printf("[CHAT_DISCUSS] event=refused project=%s user=%s mode=%s reason=empty_chat_no_question", project, user, mode)
			externalError(w, http.StatusBadRequest, "empty_chat_no_question", "This chat has no messages yet — add a short focus or question to discuss.")
			return
		}
		question = defaultDiscussQuestion(mode)
	}

	discussionID := "disc-" + uuid.NewString()[:12]
	panelists := make([]discussPanelist, len(resolved))
	for i, item := range resolved {
		alias := fmt.Sprintf("Proposal %c", 'A'+i)
		role := ""
		if mode == discussModeReview {
			alias = fmt.Sprintf("Reviewer %d", i+1)
		} else if mode == discussModeSolveTogether {
			role = discussSolveRoleFor(i, len(resolved))
			alias = fmt.Sprintf("Track %d", i+1)
		}
		if panel != nil {
			role = panel.Roles[i]
			alias = role
		}
		label := firstNonEmptyTrimmed(item.spec.Label, item.query.ModelID, item.choice.Engine)
		panelists[i] = discussPanelist{
			ID:           fmt.Sprintf("p%d", i+1),
			Alias:        alias,
			Role:         role,
			Engine:       item.choice.Engine,
			Provider:     firstNonEmptyTrimmed(item.query.Provider, item.spec.Provider, item.choice.Provider),
			ModelID:      item.query.ModelID,
			ConnectionID: item.query.ConnectionID,
			Label:        label,
			Status:       "pending",
		}
	}

	now := time.Now().UTC()
	d := &chatDiscussion{
		Plugin:                input.Plugin,
		ID:                    discussionID,
		SourceConversationKey: source.Record.ConversationKey,
		SourceSessionID:       source.Record.SessionID,
		ProjectID:             project,
		WorkspacePath:         source.Record.WorkspacePath,
		OwnerID:               user,
		Mode:                  mode,
		Question:              question,
		AutoTopic:             autoTopic,
		LastAnswer:            lastAnswer,
		ReviewWork:            reviewWork,
		ReviewGuidelines:      reviewGuidelines.Content,
		ReviewGuidelinesUsed:  reviewGuidelines.Applied,
		MaxRounds:             maxRounds,
		CurrentRound:          1,
		PhaseLabel:            discussPhaseLabel(mode, 1),
		Status:                "running",
		Panelists:             panelists,
		CreatedAt:             now,
		UpdatedAt:             now,
	}
	defaultDiscussStore.put(d)

	log.Printf("[CHAT_DISCUSS] event=started project=%s source=%s discussion=%s user=%s mode=%s models=%d max_rounds=%d auto_topic=%t",
		project, source.Record.SessionID, d.ID, user, mode, len(panelists), maxRounds, autoTopic)

	runCtx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defaultDiscussStore.setCancel(d.ID, cancel)
	headers := r.Header.Clone()
	go api.runDiscussionLoop(runCtx, headers, slot, source, history, d.ID, 1, false)

	writeAgentProfileJSON(w, http.StatusOK, map[string]any{"discussion": cloneDiscussion(d)})
}

func (api *StreamingAPI) handleChatDiscussionAction(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	id := strings.TrimSpace(mux.Vars(r)["discussion_id"])
	action := strings.TrimSpace(mux.Vars(r)["action"])
	d, user, slot, source, ok := api.authorizeDiscussionAccess(w, r, id, true)
	if !ok {
		return
	}

	if d.Plugin != "" && action != "stop" {
		externalError(w, 400, "panel_action", "Start a fresh plugin run to continue.")
		return
	}
	if action != "stop" && action != "steer" && !allowDefaultPlugin(w, r, source.Record.WorkspacePath, "discuss") {
		return
	}
	switch action {
	case "steer":
		var body struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, maxAgentProfileRequestBytes)).Decode(&body); err != nil {
			externalError(w, http.StatusBadRequest, "invalid_request", "Provide a steering note.")
			return
		}
		text := strings.TrimSpace(body.Text)
		if text == "" {
			externalError(w, http.StatusBadRequest, "invalid_request", "Enter a constraint or steering note.")
			return
		}
		if len([]rune(text)) > discussSteerMaxRunes {
			externalError(w, http.StatusBadRequest, "invalid_request", "Keep steering notes under 2,000 characters.")
			return
		}
		updated := defaultDiscussStore.update(d.ID, func(cur *chatDiscussion) {
			cur.SteeringNotes = append(cur.SteeringNotes, discussSteeringNote{
				ID:        "note-" + uuid.NewString()[:8],
				Round:     cur.CurrentRound,
				Text:      text,
				CreatedAt: time.Now().UTC(),
			})
		})
		log.Printf("[CHAT_DISCUSS] event=steered project=%s source=%s discussion=%s user=%s round=%d notes=%d",
			d.ProjectID, d.SourceSessionID, d.ID, user, updated.CurrentRound, len(updated.SteeringNotes))
		writeAgentProfileJSON(w, http.StatusOK, map[string]any{"discussion": updated})

	case "stop":
		defaultDiscussStore.cancel(d.ID)
		for _, p := range d.Panelists {
			if p.SessionID != "" && api.sessionTurnRunning(p.SessionID) {
				api.cancelSessionRuntimeWork(p.SessionID, "discussion stopped by user", runtimePhaseCanceled)
			}
		}
		if d.Synthesis != nil && d.Synthesis.SynthSessionID != "" && api.sessionTurnRunning(d.Synthesis.SynthSessionID) {
			api.cancelSessionRuntimeWork(d.Synthesis.SynthSessionID, "discussion stopped by user", runtimePhaseCanceled)
		}
		updated := defaultDiscussStore.update(d.ID, func(cur *chatDiscussion) {
			if cur.Status == "running" || cur.Status == "synthesizing" {
				cur.Status = "paused"
				cur.StopReason = "user_stopped"
			}
			for i := range cur.Panelists {
				if cur.Panelists[i].Status == "running" || cur.Panelists[i].Status == "pending" {
					cur.Panelists[i].Status = "stopped"
				}
			}
		})
		log.Printf("[CHAT_DISCUSS] event=stopped project=%s source=%s discussion=%s user=%s round=%d",
			d.ProjectID, d.SourceSessionID, d.ID, user, updated.CurrentRound)
		writeAgentProfileJSON(w, http.StatusOK, map[string]any{"discussion": updated})

	case "resume":
		if d.Status == "running" || d.Status == "synthesizing" {
			writeAgentProfileJSON(w, http.StatusOK, map[string]any{"discussion": d})
			return
		}
		startRound := d.CurrentRound
		if startRound < 1 {
			startRound = 1
		}
		updated := defaultDiscussStore.update(d.ID, func(cur *chatDiscussion) {
			cur.Status = "running"
			cur.StopReason = ""
			cur.Error = ""
			cur.PhaseLabel = discussPhaseLabel(cur.Mode, startRound)
			for i := range cur.Panelists {
				if cur.Panelists[i].Status == "stopped" {
					cur.Panelists[i].Status = "pending"
				}
			}
		})
		history := readDiscussionSourceHistory(user, source.Record)
		runCtx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
		defaultDiscussStore.setCancel(d.ID, cancel)
		headers := r.Header.Clone()
		log.Printf("[CHAT_DISCUSS] event=resumed project=%s source=%s discussion=%s user=%s round=%d",
			d.ProjectID, d.SourceSessionID, d.ID, user, startRound)
		go api.runDiscussionLoop(runCtx, headers, slot, source, history, d.ID, startRound, false)
		writeAgentProfileJSON(w, http.StatusOK, map[string]any{"discussion": updated})

	case "retry":
		var body struct {
			PanelistID string `json:"panelist_id,omitempty"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, maxAgentProfileRequestBytes)).Decode(&body)
		if d.Status == "running" || d.Status == "synthesizing" {
			externalError(w, http.StatusConflict, "discussion_running", "Wait for the current round to finish or stop it before retrying.")
			return
		}
		targetID := strings.TrimSpace(body.PanelistID)
		hasFailed := false
		for _, p := range d.Panelists {
			if p.Status == "failed" && (targetID == "" || p.ID == targetID) {
				hasFailed = true
				break
			}
		}
		if !hasFailed && d.Status != "failed" {
			writeAgentProfileJSON(w, http.StatusOK, map[string]any{"discussion": d})
			return
		}
		retryRound := d.CurrentRound
		if retryRound < 1 {
			retryRound = 1
		}
		updated := defaultDiscussStore.update(d.ID, func(cur *chatDiscussion) {
			cur.Status = "running"
			cur.Error = ""
			for i := range cur.Panelists {
				if cur.Panelists[i].Status == "failed" && (targetID == "" || cur.Panelists[i].ID == targetID) {
					cur.Panelists[i].Status = "pending"
					cur.Panelists[i].Error = ""
				}
			}
		})
		history := readDiscussionSourceHistory(user, source.Record)
		runCtx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
		defaultDiscussStore.setCancel(d.ID, cancel)
		headers := r.Header.Clone()
		log.Printf("[CHAT_DISCUSS] event=retry project=%s source=%s discussion=%s user=%s panelist=%q round=%d",
			d.ProjectID, d.SourceSessionID, d.ID, user, targetID, retryRound)
		go api.runDiscussionLoop(runCtx, headers, slot, source, history, d.ID, retryRound, true)
		writeAgentProfileJSON(w, http.StatusOK, map[string]any{"discussion": updated})

	case "next-round":
		var body struct {
			Focus string `json:"focus,omitempty"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, maxAgentProfileRequestBytes)).Decode(&body)
		if d.Status == "running" || d.Status == "synthesizing" {
			externalError(w, http.StatusConflict, "discussion_running", "This discussion is already running.")
			return
		}
		nextRound := d.CurrentRound + 1
		if nextRound > discussExtraRoundHardCap {
			log.Printf("[CHAT_DISCUSS] event=refused project=%s discussion=%s reason=round_cap_reached current=%d", d.ProjectID, d.ID, d.CurrentRound)
			externalError(w, http.StatusBadRequest, "round_cap_reached", "This discussion reached the 4-round limit. Start a new discussion or open a panelist as a tab.")
			return
		}
		focus := strings.TrimSpace(body.Focus)
		updated := defaultDiscussStore.update(d.ID, func(cur *chatDiscussion) {
			cur.CurrentRound = nextRound
			if cur.MaxRounds < nextRound {
				cur.MaxRounds = nextRound
			}
			cur.PhaseLabel = discussPhaseLabel(cur.Mode, nextRound)
			cur.Status = "running"
			cur.StoppedEarly = false
			cur.StopReason = ""
			cur.Error = ""
			if focus != "" {
				cur.SteeringNotes = append(cur.SteeringNotes, discussSteeringNote{
					ID:        "note-" + uuid.NewString()[:8],
					Round:     nextRound,
					Text:      focus,
					CreatedAt: time.Now().UTC(),
				})
			}
			for i := range cur.Panelists {
				if cur.Panelists[i].Status != "failed" {
					cur.Panelists[i].Status = "pending"
				}
			}
		})
		history := readDiscussionSourceHistory(user, source.Record)
		runCtx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
		defaultDiscussStore.setCancel(d.ID, cancel)
		headers := r.Header.Clone()
		log.Printf("[CHAT_DISCUSS] event=next_round project=%s source=%s discussion=%s user=%s round=%d",
			d.ProjectID, d.SourceSessionID, d.ID, user, nextRound)
		go api.runDiscussionLoop(runCtx, headers, slot, source, history, d.ID, nextRound, false)
		writeAgentProfileJSON(w, http.StatusOK, map[string]any{"discussion": updated})

	default:
		externalError(w, http.StatusNotFound, "not_found", "Unknown discussion action.")
	}
}

func (api *StreamingAPI) authorizeDiscussionAccess(w http.ResponseWriter, r *http.Request, id string, requireOwner bool) (*chatDiscussion, string, profileAndBinding, crewOwnerChat, bool) {
	if id == "" {
		externalError(w, http.StatusBadRequest, "invalid_request", "Missing discussion ID.")
		return nil, "", profileAndBinding{}, crewOwnerChat{}, false
	}
	d := defaultDiscussStore.get(id)
	if d == nil {
		// Try loading if caller passed conversation_key as query param after restart.
		if convKey := strings.TrimSpace(r.URL.Query().Get("conversation_key")); convKey != "" {
			if user, slot, ok := api.agentProfileConversationSlot(w, r, convKey); ok {
				if source, found, err := crewTabForKey(r.Context(), user, slot.profile.ID, slot.binding.ConversationKey, slot.binding.WorkspacePath); err == nil && found {
					defaultDiscussStore.ensureLoaded(source.Record.WorkspacePath, source.Record.SessionID)
					d = defaultDiscussStore.get(id)
				}
			} else {
				return nil, "", profileAndBinding{}, crewOwnerChat{}, false
			}
		}
	}
	if d == nil {
		externalError(w, http.StatusNotFound, "not_found", "Discussion not found.")
		return nil, "", profileAndBinding{}, crewOwnerChat{}, false
	}
	user, slot, ok := api.agentProfileConversationSlot(w, r, d.SourceConversationKey)
	if !ok {
		return nil, "", profileAndBinding{}, crewOwnerChat{}, false
	}
	if slot.profile.ID != crewProfileID {
		externalError(w, http.StatusForbidden, "discuss_unavailable", "Open a project chat to use discussions.")
		return nil, "", profileAndBinding{}, crewOwnerChat{}, false
	}
	source, found, err := crewTabForKey(r.Context(), user, slot.profile.ID, slot.binding.ConversationKey, slot.binding.WorkspacePath)
	if err != nil {
		externalFailure(w, err)
		return nil, "", profileAndBinding{}, crewOwnerChat{}, false
	}
	if !found {
		externalError(w, http.StatusForbidden, "discuss_unavailable", "You cannot access this chat's discussions.")
		return nil, "", profileAndBinding{}, crewOwnerChat{}, false
	}
	if d.Plugin != "" && (user != d.OwnerID || source.Record.SessionID != d.SourceSessionID || source.Record.WorkspacePath != d.WorkspacePath) {
		externalError(w, 403, "panel_owner", "Open your own chat to see results.")
		return nil, "", profileAndBinding{}, crewOwnerChat{}, false
	}
	if requireOwner && (source.OwnerID != user || !slot.canBuild || !canUseCapLayerProfile(r.Context(), slot.profile.ID)) {
		log.Printf("[CHAT_DISCUSS] event=refused discussion=%s user=%s owner=%s reason=tab_owner", d.ID, user, source.OwnerID)
		externalError(w, http.StatusForbidden, "tab_owner", "Only this chat's owner can control this discussion.")
		return nil, "", profileAndBinding{}, crewOwnerChat{}, false
	}
	return d, user, slot, source, true
}

func readDiscussionSourceHistory(user string, record ProductConversationRecord) []llmtypes.MessageContent {
	raw, err := ReadChatHistoryConversation(user, record.SessionID, record.WorkspacePath)
	if err != nil {
		return nil
	}
	var saved struct {
		History []llmtypes.MessageContent `json:"conversation_history"`
	}
	if json.Unmarshal(raw, &saved) != nil {
		return nil
	}
	return saved.History
}

// Background orchestrator

func (api *StreamingAPI) runDiscussionLoop(
	ctx context.Context,
	headers http.Header,
	slot profileAndBinding,
	source crewOwnerChat,
	history []llmtypes.MessageContent,
	discussionID string,
	startRound int,
	retryOnlyFailed bool,
) {
	defer defaultDiscussStore.setCancel(discussionID, nil)

	for round := startRound; ; round++ {
		if ctx.Err() != nil {
			return
		}
		cur := defaultDiscussStore.get(discussionID)
		if cur == nil || cur.Status == "paused" {
			return
		}
		if round > cur.MaxRounds {
			break
		}
		steeringBefore := len(cur.SteeringNotes)
		defaultDiscussStore.update(discussionID, func(d *chatDiscussion) {
			d.CurrentRound = round
			d.PhaseLabel = discussPhaseLabel(d.Mode, round)
			d.Status = "running"
		})

		api.runDiscussionRound(ctx, headers, slot, source, history, discussionID, round, retryOnlyFailed)
		retryOnlyFailed = false

		if ctx.Err() != nil {
			return
		}
		after := defaultDiscussStore.get(discussionID)
		if after == nil || after.Status == "paused" {
			return
		}
		succeeded := 0
		failed := 0
		for _, p := range after.Panelists {
			if hasRoundAnswer(p, round) {
				succeeded++
			} else if p.Status == "failed" {
				failed++
			}
		}
		if succeeded == 0 {
			defaultDiscussStore.update(discussionID, func(d *chatDiscussion) {
				d.Status = "failed"
				d.Error = "None of the selected models returned an answer for this round."
			})
			log.Printf("[CHAT_DISCUSS] event=round_failed project=%s discussion=%s round=%d failed=%d", after.ProjectID, discussionID, round, failed)
			return
		}
		if after.Plugin != "" {
			defaultDiscussStore.update(discussionID, func(d *chatDiscussion) {
				if d.Status == "running" {
					d.Status = "done"
					d.PhaseLabel = "Complete"
				}
			})
			return
		}
		stopEarly, stopReason := shouldStopEarlyAfterRound(after, round, steeringBefore)
		log.Printf("[CHAT_DISCUSS] event=round_complete project=%s discussion=%s round=%d succeeded=%d failed=%d stop_early=%t reason=%s",
			after.ProjectID, discussionID, round, succeeded, failed, stopEarly, stopReason)
		if stopEarly || round >= after.MaxRounds {
			defaultDiscussStore.update(discussionID, func(d *chatDiscussion) {
				d.StoppedEarly = stopEarly
				if stopReason != "" {
					d.StopReason = stopReason
				}
			})
			break
		}
	}

	if ctx.Err() != nil {
		return
	}
	api.runDiscussionSynthesis(ctx, headers, slot, source, history, discussionID)
}

func hasRoundAnswer(p discussPanelist, round int) bool {
	for _, r := range p.Rounds {
		if r.Round == round && strings.TrimSpace(r.Answer) != "" {
			return true
		}
	}
	return false
}

func (api *StreamingAPI) runDiscussionRound(
	ctx context.Context,
	headers http.Header,
	slot profileAndBinding,
	source crewOwnerChat,
	history []llmtypes.MessageContent,
	discussionID string,
	round int,
	retryOnlyFailed bool,
) {
	snapshot := defaultDiscussStore.get(discussionID)
	if snapshot == nil {
		return
	}
	var wg sync.WaitGroup
	for idx := range snapshot.Panelists {
		p := snapshot.Panelists[idx]
		if retryOnlyFailed && hasRoundAnswer(p, round) {
			continue
		}
		if !retryOnlyFailed && p.Status == "failed" && round > 1 {
			continue
		}
		if !retryOnlyFailed && hasRoundAnswer(p, round) {
			continue
		}
		wg.Add(1)
		go func(panelist discussPanelist) {
			defer wg.Done()
			api.runSinglePanelistRound(ctx, headers, slot, source, history, snapshot, panelist, round)
		}(p)
	}
	wg.Wait()
}

func (api *StreamingAPI) runSinglePanelistRound(
	ctx context.Context,
	headers http.Header,
	slot profileAndBinding,
	source crewOwnerChat,
	history []llmtypes.MessageContent,
	snapshot *chatDiscussion,
	panelist discussPanelist,
	round int,
) {
	started := time.Now()
	defaultDiscussStore.update(snapshot.ID, func(d *chatDiscussion) {
		for i := range d.Panelists {
			if d.Panelists[i].ID == panelist.ID {
				d.Panelists[i].Status = "running"
				d.Panelists[i].Error = ""
			}
		}
	})

	convKey := panelist.ConversationKey
	sessionID := panelist.SessionID
	if convKey == "" || sessionID == "" {
		parentName := firstNonEmptyTrimmed(source.Identity.Name, source.Record.Title, "Chat")
		forkNote := discussPanelistForkNote(snapshot.Mode, parentName, panelist.Alias, panelist.Role, snapshot.ReviewGuidelines)
		if snapshot.Plugin != "" {
			forkNote = "Independent read-only plugin role. Use only the supplied task and relevant project files. Do not change anything."
		}
		createdKey, createdSession, err := api.createDiscussHiddenCopy(ctx, headers, slot, source, history, snapshot.ID, panelist, forkNote)
		if err != nil {
			api.markPanelistFailed(snapshot.ID, panelist.ID, round, started, err.Error())
			return
		}
		convKey, sessionID = createdKey, createdSession
		defaultDiscussStore.update(snapshot.ID, func(d *chatDiscussion) {
			for i := range d.Panelists {
				if d.Panelists[i].ID == panelist.ID {
					d.Panelists[i].ConversationKey = convKey
					d.Panelists[i].SessionID = sessionID
				}
			}
		})
	}

	// Capture cursor before starting this round's turn so we read only this round's assistant output.
	beforeSeq := api.latestMessageSeq(ctx, sessionID)

	var prompt string
	if panel := panelFor(snapshot.Plugin); panel != nil {
		prompt = panel.prompt(panelist.Role, snapshot.Question)
	} else if round <= 1 {
		prompt = discussRound1Prompt(snapshot.Mode, snapshot.Question, panelist.Role, snapshot.LastAnswer, snapshot.ReviewWork, snapshot.AutoTopic)
	} else {
		latest := defaultDiscussStore.get(snapshot.ID)
		if latest == nil {
			return
		}
		prompt = discussFollowupPrompt(latest.Mode, round, latest.Question, panelist.ID, latest.Panelists, latest.SteeringNotes)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/agent-profiles/"+slot.profile.ID+"/query", nil).WithContext(ctx)
	req.Header = headers.Clone()
	status, body := scheduleHandler(req, api.handleAgentProfileChatQuery, http.MethodPost, "/api/agent-profiles/"+slot.profile.ID+"/query",
		map[string]string{"id": slot.profile.ID}, nil,
		AgentProfileChatRequest{
			Message:         prompt,
			ConversationKey: convKey,
			Engine:          panelist.Engine,
			ModelID:         panelist.ModelID,
			ConnectionID:    panelist.ConnectionID,
			PlanMode:        true,
		})
	if status >= 400 {
		msg := firstNonEmptyTrimmed(strings.TrimSpace(string(body)), http.StatusText(status))
		api.markPanelistFailed(snapshot.ID, panelist.ID, round, started, msg)
		return
	}

	if snapshot.Plugin != "" && ctx.Err() != nil {
		api.cancelSessionRuntimeWork(sessionID, "plugin stopped", runtimePhaseCanceled)
		return
	}
	trackSideCopy(source.Record.SessionID, sessionID, "discuss", fmt.Sprintf("Discussing (%s · Round %d)", panelist.Label, round))

	answer, err := api.waitForHiddenCopyAnswer(ctx, sessionID, beforeSeq, started)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			if snapshot.Plugin != "" {
				api.cancelSessionRuntimeWork(sessionID, "plugin stopped", runtimePhaseCanceled)
			}
			return
		}
		api.markPanelistFailed(snapshot.ID, panelist.ID, round, started, err.Error())
		return
	}

	cleanAnswer, stance, resolved, splitNote := parseDiscussStatus(answer)
	costUSD := api.sessionCostSince(sessionID, snapshot.CreatedAt)
	entry := discussRoundEntry{
		Round:       round,
		Answer:      cleanAnswer,
		Stance:      stance,
		Resolved:    resolved,
		SplitNote:   splitNote,
		CostUSD:     costUSD,
		DurationMs:  time.Since(started).Milliseconds(),
		StartedAt:   started.UTC(),
		CompletedAt: time.Now().UTC(),
	}
	defaultDiscussStore.update(snapshot.ID, func(d *chatDiscussion) {
		for i := range d.Panelists {
			if d.Panelists[i].ID == panelist.ID {
				d.Panelists[i].Status = "done"
				d.Panelists[i].Error = ""
				d.Panelists[i].CostUSD = costUSD
				replaced := false
				for j := range d.Panelists[i].Rounds {
					if d.Panelists[i].Rounds[j].Round == round {
						d.Panelists[i].Rounds[j] = entry
						replaced = true
						break
					}
				}
				if !replaced {
					d.Panelists[i].Rounds = append(d.Panelists[i].Rounds, entry)
				}
			}
		}
		d.TotalCostUSD = sumDiscussionCosts(d)
	})
}

func (api *StreamingAPI) markPanelistFailed(discussionID, panelistID string, round int, started time.Time, errMsg string) {
	defaultDiscussStore.update(discussionID, func(d *chatDiscussion) {
		for i := range d.Panelists {
			if d.Panelists[i].ID == panelistID {
				d.Panelists[i].Status = "failed"
				d.Panelists[i].Error = errMsg
				d.Panelists[i].Rounds = append(d.Panelists[i].Rounds, discussRoundEntry{
					Round:       round,
					DurationMs:  time.Since(started).Milliseconds(),
					StartedAt:   started.UTC(),
					CompletedAt: time.Now().UTC(),
					Error:       errMsg,
				})
			}
		}
	})
	log.Printf("[CHAT_DISCUSS] event=panelist_failed discussion=%s panelist=%s round=%d reason=%q", discussionID, panelistID, round, errMsg)
}

func (api *StreamingAPI) runDiscussionSynthesis(
	ctx context.Context,
	headers http.Header,
	slot profileAndBinding,
	source crewOwnerChat,
	history []llmtypes.MessageContent,
	discussionID string,
) {
	d := defaultDiscussStore.update(discussionID, func(cur *chatDiscussion) {
		cur.Status = "synthesizing"
		cur.PhaseLabel = "Synthesizing verdict"
	})
	if d == nil {
		return
	}

	// Pick host chat's model for synthesis, falling back to first succeeded panelist.
	synthEngine, synthModel, synthConn, synthProvider := "", "", "", ""
	if sourceChoice, err := effectiveProfileChatModel(slot.profile, slot.binding, source.Record, source.Identity); err == nil {
		q := QueryRequest{Provider: sourceChoice.Provider, ModelID: sourceChoice.ModelID, ConnectionID: sourceChoice.ConnectionID}
		if constrainProductChatModel(ctx, &q) == nil {
			synthEngine, synthModel, synthConn, synthProvider = sourceChoice.Engine, q.ModelID, q.ConnectionID, q.Provider
		}
	}
	if synthEngine == "" {
		for _, p := range d.Panelists {
			if p.Status == "done" && p.Engine != "" {
				synthEngine, synthModel, synthConn, synthProvider = p.Engine, p.ModelID, p.ConnectionID, p.Provider
				break
			}
		}
	}

	var synth *discussSynthesis
	if synthEngine != "" {
		synthPanelist := discussPanelist{
			ID:           "synth",
			Alias:        "Synthesizer",
			Engine:       synthEngine,
			Provider:     synthProvider,
			ModelID:      synthModel,
			ConnectionID: synthConn,
			Label:        firstNonEmptyTrimmed(synthModel, synthEngine),
		}
		parentName := firstNonEmptyTrimmed(source.Identity.Name, source.Record.Title, "Chat")
		forkNote := fmt.Sprintf("[Multi-model discussion synthesis (/discuss). This is a hidden read-only synthesis pass for %q. Do not edit files or run mutating commands. Return only the requested discuss-synthesis JSON block.]", sanitizeForkNoteField(parentName))
		synthKey, synthSession, err := api.createDiscussHiddenCopy(ctx, headers, slot, source, nil, d.ID, synthPanelist, forkNote)
		if err == nil {
			beforeSeq := api.latestMessageSeq(ctx, synthSession)
			prompt := discussSynthesisPrompt(d)
			req := httptest.NewRequest(http.MethodPost, "/api/agent-profiles/"+slot.profile.ID+"/query", nil).WithContext(ctx)
			req.Header = headers.Clone()
			status, _ := scheduleHandler(req, api.handleAgentProfileChatQuery, http.MethodPost, "/api/agent-profiles/"+slot.profile.ID+"/query",
				map[string]string{"id": slot.profile.ID}, nil,
				AgentProfileChatRequest{
					Message:         prompt,
					ConversationKey: synthKey,
					Engine:          synthEngine,
					ModelID:         synthModel,
					ConnectionID:    synthConn,
					PlanMode:        true,
				})
			if status < 400 {
				trackSideCopy(source.Record.SessionID, synthSession, "discuss", "Synthesizing discussion")
				if rawAnswer, waitErr := api.waitForHiddenCopyAnswer(ctx, synthSession, beforeSeq, time.Now()); waitErr == nil {
					synth = parseDiscussSynthesis(rawAnswer, d)
					synth.SynthSessionID = synthSession
					synth.SynthConvKey = synthKey
					synth.CostUSD = api.sessionCostSince(synthSession, d.CreatedAt)
				}
			}
		}
	}
	if ctx.Err() != nil {
		return
	}
	if synth == nil {
		synth = parseDiscussSynthesis("", d)
	}
	now := time.Now().UTC()
	final := defaultDiscussStore.update(discussionID, func(cur *chatDiscussion) {
		cur.Synthesis = synth
		cur.Status = "done"
		cur.PhaseLabel = "Complete"
		cur.CompletedAt = &now
		cur.TotalCostUSD = sumDiscussionCosts(cur)
	})
	if final != nil {
		log.Printf("[CHAT_DISCUSS] event=completed project=%s source=%s discussion=%s mode=%s rounds=%d stopped_early=%t cost_usd=%.4f",
			final.ProjectID, final.SourceSessionID, final.ID, final.Mode, final.CurrentRound, final.StoppedEarly, final.TotalCostUSD)
	}
}

func (api *StreamingAPI) createDiscussHiddenCopy(
	ctx context.Context,
	headers http.Header,
	slot profileAndBinding,
	source crewOwnerChat,
	history []llmtypes.MessageContent,
	discussionID string,
	panelist discussPanelist,
	forkNote string,
) (string, string, error) {
	user := source.OwnerID
	project := crewResourceProjectID(source.Record.ConversationKey)
	key := project + codeChatSideMarker + discussChatPrefix + discussionID + "-" + panelist.ID + "-" + uuid.NewString()[:8]
	name := truncateRunes("Discuss ("+firstNonEmptyTrimmed(panelist.Label, panelist.ModelID, panelist.Engine)+")", productAgentNameMaxRunes)
	req := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	req.Header = headers.Clone()
	req.Header.Del("X-Session-ID")
	req.Header.Del("X-Conversation-Continuation")

	destination, err := api.resolveAgentProfileConversation(req, slot.profile, key, name)
	if err != nil {
		return "", "", err
	}
	if _, err := defaultProductConversationRegistryStore().setAgentModel(ctx, user, slot.profile.ID, key, panelist.Engine, panelist.ModelID, "", panelist.ConnectionID, user); err != nil {
		return "", "", err
	}
	parent := source.Record.ConversationKey
	workerOff := false
	change := chatContextChange{ForkedFrom: &parent, ForkNote: &forkNote, Worker: &workerOff}
	if _, err := defaultProductConversationRegistryStore().setChatContextOptions(ctx, user, slot.profile.ID, key, change, user); err != nil {
		return "", "", err
	}
	destination.Provider, destination.ModelID, destination.ConnectionID = panelist.Provider, panelist.ModelID, panelist.ConnectionID

	if len(history) > 0 {
		if path, pathOK := workProjectChatHistoryConversationPath(user, destination.WorkspacePath, destination.SessionID, time.Now()); pathOK && path != "" {
			if data, err := json.Marshal(map[string]any{
				"session_id":           destination.SessionID,
				"user_id":              user,
				"agent_mode":           "multi-agent",
				"workspace_path":       destination.WorkspacePath,
				"workshop_mode":        crewCLIMode(false),
				"title":                name,
				"conversation_history": history,
				"runtime":              nil,
				"created_at":           destination.CreatedAt,
				"updated_at":           time.Now().UTC().Format(time.RFC3339),
			}); err == nil {
				_ = writeRawFileToWorkspace(ctx, path, string(data))
				_ = writeChatHistoryResumeSnapshot(ctx, path, data)
				_ = updatePersistedChatHistoryIndex(user, destination.SessionID, "multi-agent", history, nil, path, int64(len(data)), time.Now(), nil)
			}
		}
		_ = api.seedForkChatJournalWithProject(user, destination, source.Record.ConversationKey, firstNonEmptyTrimmed(source.Identity.Name, source.Record.Title, "Chat"), "", history)
	}
	return key, destination.SessionID, nil
}

func (api *StreamingAPI) latestMessageSeq(ctx context.Context, sessionID string) int64 {
	if api == nil || api.eventStore == nil || sessionID == "" {
		return 0
	}
	msgs, err := api.eventStore.ChatMessagesAfter(ctx, sessionID, 0, discussHistoryMsgCap)
	if err != nil || len(msgs) == 0 {
		return 0
	}
	return msgs[len(msgs)-1].Sequence
}

func (api *StreamingAPI) waitForHiddenCopyAnswer(ctx context.Context, sessionID string, afterSeq int64, started time.Time) (string, error) {
	deadline := time.NewTimer(discussRoundTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(discussTurnPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-deadline.C:
			api.cancelSessionRuntimeWork(sessionID, "discussion round timed out", runtimePhaseCanceled)
			return "", fmt.Errorf("model timed out after %d minutes", int(discussRoundTimeout.Minutes()))
		case <-ticker.C:
			running := api.sessionTurnRunning(sessionID)
			answer, asked := api.readHiddenCopyAnswer(ctx, sessionID, afterSeq)
			if !running {
				if answer != "" {
					return answer, nil
				}
				if asked {
					return "", fmt.Errorf("model finished without returning an answer")
				}
				if time.Since(started) > discussTurnStartGrace {
					return "", fmt.Errorf("model turn did not start")
				}
			}
		}
	}
}

func (api *StreamingAPI) readHiddenCopyAnswer(ctx context.Context, sessionID string, afterSeq int64) (string, bool) {
	if api == nil || api.eventStore == nil || sessionID == "" {
		return "", false
	}
	after, err := api.eventStore.ChatMessagesAfter(ctx, sessionID, afterSeq, discussHistoryMsgCap)
	if err != nil || len(after) == 0 {
		return "", false
	}
	asked := false
	var replies []string
	for _, m := range after {
		if m.Role == "user" {
			asked = true
			replies = replies[:0]
			continue
		}
		if text := strings.TrimSpace(m.Text); text != "" {
			replies = append(replies, text)
		}
	}
	asked = asked || len(after) > 0
	return strings.Join(replies, "\n\n"), asked
}

func (api *StreamingAPI) sessionCostSince(sessionID string, since time.Time) float64 {
	if api == nil || api.costLedger == nil || strings.TrimSpace(sessionID) == "" {
		return 0
	}
	activity, err := api.costLedger.SessionActivitySince(sessionID, since.Add(-1*time.Minute))
	if err != nil {
		return 0
	}
	return activity.TotalUSD
}

func sumDiscussionCosts(d *chatDiscussion) float64 {
	total := 0.0
	for _, p := range d.Panelists {
		total += p.CostUSD
	}
	if d.Synthesis != nil {
		total += d.Synthesis.CostUSD
	}
	return total
}

func (api *StreamingAPI) refreshDiscussionCosts(d *chatDiscussion) {
	if d == nil || api == nil || api.costLedger == nil {
		return
	}
	for i := range d.Panelists {
		if d.Panelists[i].SessionID != "" {
			if c := api.sessionCostSince(d.Panelists[i].SessionID, d.CreatedAt); c > 0 {
				d.Panelists[i].CostUSD = c
			}
		}
	}
	if d.Synthesis != nil && d.Synthesis.SynthSessionID != "" {
		if c := api.sessionCostSince(d.Synthesis.SynthSessionID, d.CreatedAt); c > 0 {
			d.Synthesis.CostUSD = c
		}
	}
	d.TotalCostUSD = sumDiscussionCosts(d)
}

func (api *StreamingAPI) stopAndCleanupDiscussionCopies(r *http.Request, profileID string, d *chatDiscussion) {
	keys := make([]string, 0, len(d.Panelists)+1)
	for _, p := range d.Panelists {
		if p.SessionID != "" {
			api.cancelSessionRuntimeWork(p.SessionID, "discussion dismissed", runtimePhaseCanceled)
		}
		if p.ConversationKey != "" {
			keys = append(keys, p.ConversationKey)
		}
	}
	if d.Synthesis != nil {
		if d.Synthesis.SynthSessionID != "" {
			api.cancelSessionRuntimeWork(d.Synthesis.SynthSessionID, "discussion dismissed", runtimePhaseCanceled)
		}
		if d.Synthesis.SynthConvKey != "" {
			keys = append(keys, d.Synthesis.SynthConvKey)
		}
	}
	if len(keys) == 0 {
		return
	}
	ctx := context.WithoutCancel(r.Context())
	headers := r.Header.Clone()
	go func() {
		vars := map[string]string{"id": profileID}
		for _, convKey := range keys {
			req := httptest.NewRequest(http.MethodPost, "/api/agent-profiles/"+profileID+"/conversation/close", nil).WithContext(ctx)
			req.Header = headers.Clone()
			status, body := scheduleHandler(req, api.handleCloseAgentProfileSideChat, http.MethodPost, "/api/agent-profiles/"+profileID+"/conversation/close", vars, nil,
				AgentProfileConversationRequest{ConversationKey: convKey, PreviewRemoval: true})
			if status >= 400 {
				continue
			}
			var preview struct {
				Confirmation string `json:"confirmation"`
			}
			if json.Unmarshal(body, &preview) == nil && preview.Confirmation != "" {
				req2 := httptest.NewRequest(http.MethodPost, "/api/agent-profiles/"+profileID+"/conversation/close", nil).WithContext(ctx)
				req2.Header = headers.Clone()
				_, _ = scheduleHandler(req2, api.handleCloseAgentProfileSideChat, http.MethodPost, "/api/agent-profiles/"+profileID+"/conversation/close", vars, nil,
					AgentProfileConversationRequest{ConversationKey: convKey, RemovalConfirmation: preview.Confirmation})
			}
		}
	}()
}

// Companion platform tool (`discuss` in code_chat_tools) so an agent can run, steer,
// inspect, or stop a multi-model discussion using the exact same HTTP handlers and server checks.

const discussToolName = "discuss"

func (api *StreamingAPI) registerDiscussTool(registrar definitionToolRegistrar, gate *productToolGate, userID, sessionID, workspacePath string) error {
	if registrar == nil {
		return nil
	}
	trusted := func(ctx context.Context) context.Context {
		return internalBotRequestContext(ctx, userID)
	}
	params := map[string]interface{}{
		"type":     "object",
		"required": []string{"action"},
		"properties": map[string]interface{}{
			"action": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"start", "list", "status", "steer", "stop", "resume"},
				"description": "start launches a read-only multi-model discussion (2-4 models) in this chat; status checks one discussion; list lists this chat's discussions; steer adds a constraint for all panelists; stop pauses it with partial findings; resume continues a paused discussion.",
			},
			"plugin": map[string]interface{}{"type": "string", "description": "Optional for start. grill-me asks one question per role, simplify returns findings. Ask for task and explicit account choices before starting. Pass question and 1 or 2 models with connection_id. Omit mode. Use status and stop. Return selected results as a draft only."},
			"mode": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"review", "debate", "solve_together"},
				"description": "For action=start: review (independent multi-model audit of code changes, plan, or last answer + cross-check if issues found), debate (blind proposals + anonymized critique + preserved minority view), or solve_together (divide into parallel investigation tracks and combine).",
			},
			"question": map[string]interface{}{
				"type":        "string",
				"maxLength":   discussQuestionMaxRunes,
				"description": "For action=start: optional focus or question — leave empty so panelists pick up the active topic from this chat automatically.",
			},
			"models": map[string]interface{}{
				"type":        "array",
				"minItems":    1,
				"maxItems":    discussMaxModels,
				"description": "For action=start: 1-2 models for plugins, otherwise 2-4 models to include (each with engine from models action=list, plus optional model_id, connection_id, label).",
				"items": map[string]interface{}{
					"type":     "object",
					"required": []string{"engine"},
					"properties": map[string]interface{}{
						"engine":        map[string]interface{}{"type": "string"},
						"model_id":      map[string]interface{}{"type": "string"},
						"connection_id": map[string]interface{}{"type": "string"},
						"label":         map[string]interface{}{"type": "string"},
					},
				},
			},
			"discussion_id": map[string]interface{}{
				"type":        "string",
				"description": "Discussion ID for status, steer, stop, or resume.",
			},
			"text": map[string]interface{}{
				"type":        "string",
				"maxLength":   discussSteerMaxRunes,
				"description": "For action=steer: constraint or instruction sent to all panelists.",
			},
		},
	}
	execute := func(ctx context.Context, args map[string]interface{}) (string, error) {
		ctx = trusted(ctx)
		project, err := api.codeChatsFor(ctx, userID, sessionID, workspacePath)
		if err != nil {
			return "", err
		}
		if hiddenFromTabStrip(project.Self.Key) {
			return "", fmt.Errorf("a read-only side copy cannot start or control a multi-model discussion")
		}
		action := strings.ToLower(strings.TrimSpace(stringToolArg(args, "action")))
		req := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
		vars := map[string]string{"id": project.ProfileID}

		switch action {
		case "list":
			q := url.Values{"conversation_key": {project.Self.Key}}
			status, body := scheduleHandler(req, api.handleChatDiscussions, http.MethodGet, "/api/agent-profiles/"+project.ProfileID+"/conversation/discuss", vars, q, nil)
			if status >= 400 {
				return "", fmt.Errorf("%s", laptopActionErrorText(string(body)))
			}
			return string(body), nil

		case "start":
			rawModels, _ := args["models"].([]interface{})
			models := make([]discussModelSpec, 0, len(rawModels))
			for _, item := range rawModels {
				m, ok := item.(map[string]interface{})
				if !ok {
					continue
				}
				models = append(models, discussModelSpec{
					Engine:       stringToolArg(m, "engine"),
					ModelID:      stringToolArg(m, "model_id"),
					ConnectionID: stringToolArg(m, "connection_id"),
					Label:        stringToolArg(m, "label"),
				})
			}
			maxRounds := 0
			if v, ok := args["max_rounds"].(float64); ok {
				maxRounds = int(v)
			}
			payload := startDiscussRequest{
				Plugin:          stringToolArg(args, "plugin"),
				ConversationKey: project.Self.Key,
				Mode:            stringToolArg(args, "mode"),
				Question:        stringToolArg(args, "question"),
				MaxRounds:       maxRounds,
				Models:          models,
			}
			status, body := scheduleHandler(req, api.handleChatDiscussions, http.MethodPost, "/api/agent-profiles/"+project.ProfileID+"/conversation/discuss", vars, nil, payload)
			if status >= 400 {
				return "", fmt.Errorf("%s", laptopActionErrorText(string(body)))
			}
			return string(body), nil

		case "status":
			id := strings.TrimSpace(stringToolArg(args, "discussion_id"))
			if id == "" {
				return "", fmt.Errorf("discussion_id is required for action=status")
			}
			vars["discussion_id"] = id
			q := url.Values{"conversation_key": {project.Self.Key}}
			status, body := scheduleHandler(req, api.handleChatDiscussionItem, http.MethodGet, "/api/agent-profiles/"+project.ProfileID+"/conversation/discuss/"+id, vars, q, nil)
			if status >= 400 {
				return "", fmt.Errorf("%s", laptopActionErrorText(string(body)))
			}
			return string(body), nil

		case "steer", "stop", "resume":
			id := strings.TrimSpace(stringToolArg(args, "discussion_id"))
			if id == "" {
				return "", fmt.Errorf("discussion_id is required for action=%s", action)
			}
			vars["discussion_id"] = id
			vars["action"] = action
			var payload any
			if action == "steer" {
				payload = map[string]string{"text": stringToolArg(args, "text")}
			}
			status, body := scheduleHandler(req, api.handleChatDiscussionAction, http.MethodPost, "/api/agent-profiles/"+project.ProfileID+"/conversation/discuss/"+id+"/"+action, vars, nil, payload)
			if status >= 400 {
				return "", fmt.Errorf("%s", laptopActionErrorText(string(body)))
			}
			return string(body), nil

		default:
			return "", fmt.Errorf("action must be start, list, status, steer, stop, or resume")
		}
	}
	description := "Run a read-only multi-model discussion (2-4 models across connected providers) inside this chat with agentic rounds: review (audit changed code, plan, or last answer), debate (blind proposals + anonymized critique + preserved minority view), or solve_together (parallel investigation tracks). Use action=start, status, list, steer, stop, or resume."
	if gate != nil {
		gate.Declare(discussToolName)
	}
	return registrar.RegisterCustomTool(discussToolName, description, params, execute, "code_chat_tools")
}
