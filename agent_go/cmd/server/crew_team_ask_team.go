package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

// Ask the team (#5143):
// On-demand specific question across the Team, answered by the viewer's own shared agent
// (viewer's model, viewer's cost). Reads team/digests/*.md, team/DECISIONS.md, and
// team/MEMORY.md first, and only opens admitted Whole-chat teammate turns when needed.
// Strictly NEVER exposes or reads Summaries-only, Private, or Only-me raw chats.

const (
	crewTeamAskMaxQuestionRunes = 1000
	crewTeamAskMaxPromptRunes   = codeChatMessageMaxRune - 1500 // one agent message (20000 runes)
	crewTeamAskRunTimeout       = 5 * time.Minute
)

type crewTeamAskTeamRun struct {
	ID                 string   `json:"id"`
	Status             string   `json:"status"` // "writing" | "done" | "refused" | "failed" | "cancelled"
	Question           string   `json:"question"`
	StartedAt          string   `json:"started_at"`
	CompletedAt        string   `json:"completed_at,omitempty"`
	DurationMs         int64    `json:"duration_ms,omitempty"`
	WriterID           string   `json:"writer_id,omitempty"`
	WriterName         string   `json:"writer_name,omitempty"`
	WriterAddress      string   `json:"writer_address,omitempty"`
	WriterTab          string   `json:"writer_tab,omitempty"`
	WriterReason       string   `json:"writer_reason,omitempty"`
	WriterBusy         bool     `json:"writer_busy,omitempty"`
	WriterOnline       bool     `json:"writer_online,omitempty"`
	InboxID            string   `json:"inbox_id,omitempty"`
	MessageID          string   `json:"message_id,omitempty"`
	DigestsIncluded    int      `json:"digests_included"`
	DigestDates        []string `json:"digest_dates,omitempty"`
	HasDecisions       bool     `json:"has_decisions,omitempty"`
	HasMemory          bool     `json:"has_memory,omitempty"`
	WholeChatAgents    int      `json:"whole_chat_agents"`
	SummariesOnlyCount int      `json:"summaries_only_count"`
	PrivateCount       int      `json:"private_count"`
	Answer             string   `json:"answer,omitempty"`
	Error              string   `json:"error,omitempty"`
	RefusalReason      string   `json:"refusal_reason,omitempty"`
	Prompt             string   `json:"prompt,omitempty"`
}

type crewTeamAskTeamView struct {
	ProjectID       string                    `json:"project_id"`
	TeamName        string                    `json:"team_name"`
	GeneratedAt     string                    `json:"generated_at"`
	PreferredWriter string                    `json:"preferred_writer,omitempty"`
	OwnAgents       []crewTeamCatchUpOwnAgent `json:"own_agents,omitempty"`
	Ask             *crewTeamAskTeamRun       `json:"ask,omitempty"`
	Next            string                    `json:"next,omitempty"`
}

type crewTeamAskTeamRequest struct {
	Action   string `json:"action,omitempty"` // "ask" (default) | "cancel"
	Question string `json:"question,omitempty"`
	Writer   string `json:"writer,omitempty"`
	Compact  bool   `json:"compact,omitempty"` // an agent's chat: leave out the writer picker and the writer prompt
}

type crewTeamAskWholeChatAgent struct {
	OwnerName string
	AgentName string
	Address   string
	Online    bool
	Branch    string
	PRNumber  int
	IssueRef  string
	Guidance  string
}

var (
	crewTeamAskCancel sync.Map // project+"\x00"+viewer -> crewTeamCatchUpCancelEntry
	// Test seam (nil in production; falls back to committedTeamFile).
	crewTeamAskFileFn func(project, rel string) (string, bool)
)

func crewTeamAskCommittedFile(project, rel string) (string, bool) {
	if crewTeamAskFileFn != nil {
		return crewTeamAskFileFn(project, rel)
	}
	return committedTeamFile(project, rel)
}

func (api *StreamingAPI) buildCrewTeamAskTeamView(t crewTeam, people []crewTeamAgentsPerson, viewer string) crewTeamAskTeamView {
	st := readCrewTeamCatchUpViewer(t.ProjectID, viewer)
	return crewTeamAskTeamView{
		ProjectID:       t.ProjectID,
		TeamName:        firstNonEmptyTrimmed(t.Name, "Team"),
		GeneratedAt:     time.Now().UTC().Format(time.RFC3339),
		PreferredWriter: st.PreferredWriter,
		OwnAgents:       crewTeamCatchUpOwnAgentsOf(t, people, viewer),
		Ask:             st.Ask,
	}
}

// GET / POST /api/crew-teams/{project}/ask-team
func (api *StreamingAPI) handleCrewTeamAskTeam(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !crewTeamClaims(claims, project, false) {
		log.Printf("[TEAM_CATCH_UP] project=%s event=ask_team_refused reason=forbidden", project)
		externalError(w, http.StatusForbidden, "team_forbidden", "Open this Team from your own AgentWorks account.")
		return
	}
	t, err := readCrewTeam(project)
	if err != nil || !crewTeamReachOpen(t, claims.UserID) {
		log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s event=ask_team_refused reason=not_member", project, claims.UserID)
		externalError(w, http.StatusNotFound, "team_not_found", "This Team isn't open to you.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	people := teamAgentsByPerson(r.Context(), t, claims.UserID)

	if r.Method == http.MethodGet {
		externalJSON(w, api.buildCrewTeamAskTeamView(t, people, claims.UserID))
		return
	}

	var req crewTeamAskTeamRequest
	if r.Body != nil {
		raw, rerr := io.ReadAll(io.LimitReader(r.Body, 32<<10))
		if rerr != nil {
			externalError(w, http.StatusBadRequest, "invalid_request", "Could not read Ask the team request.")
			return
		}
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				externalError(w, http.StatusBadRequest, "invalid_request", "Invalid Ask the team request body.")
				return
			}
		}
	}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "ask"
	}
	if req.Compact {
		cw := &crewTeamChatCompactWriter{ResponseWriter: w}
		defer cw.flush()
		w = cw
	}

	switch action {
	case "cancel":
		api.cancelCrewTeamAskTeam(r.Context(), claims, project)
		externalJSON(w, api.buildCrewTeamAskTeamView(t, people, claims.UserID))
		return

	case "ask":
		question := strings.TrimSpace(req.Question)
		if question == "" {
			// When called with empty question (e.g. polling via team_sync), return current state.
			view := api.buildCrewTeamAskTeamView(t, people, claims.UserID)
			if view.Ask == nil {
				externalError(w, http.StatusBadRequest, "missing_question", "Type a question to ask the team.")
				return
			}
			if view.Ask.Status == "writing" {
				view.Next = crewTeamAskWaitingNext(view.Ask)
			}
			externalJSON(w, view)
			return
		}
		// The same question while it is still being answered returns that ask: before 2 Dec a second call (as the
		// reply told the agent to do) started another ask to the now-busy writer.
		if view := api.buildCrewTeamAskTeamView(t, people, claims.UserID); view.Ask != nil && view.Ask.Status == "writing" && strings.EqualFold(strings.TrimSpace(view.Ask.Question), crewTeamClip(question, crewTeamAskMaxQuestionRunes)) {
			log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s ask=%s event=ask_team_returned reason=same_question_in_progress", project, claims.UserID, view.Ask.ID)
			view.Next = crewTeamAskWaitingNext(view.Ask)
			externalJSON(w, view)
			return
		}
		if claims.AccessToken != nil && !namedAgentOperationAllowed(claims, true) {
			log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s event=ask_team_refused reason=insufficient_scope", project, claims.UserID)
			externalError(w, http.StatusForbidden, "insufficient_scope", "This connection cannot send messages to your agent.")
			return
		}
		question = crewTeamClip(question, crewTeamAskMaxQuestionRunes)
		ready := api.startCrewTeamAskTeamRun(r.Context(), claims, t, people, question, strings.TrimSpace(req.Writer))
		select {
		case <-ready:
		case <-time.After(1500 * time.Millisecond):
		case <-r.Context().Done():
		}
		view := api.buildCrewTeamAskTeamView(t, people, claims.UserID)
		if view.Ask != nil {
			switch view.Ask.Status {
			case "writing":
				view.Next = crewTeamAskWaitingNext(view.Ask)
			case "refused":
				view.Next = "Share one of your own agents in Team > Agents so your agent can answer Ask the team questions."
			}
		}
		externalJSON(w, view)
		return

	default:
		externalError(w, http.StatusBadRequest, "invalid_action", "action must be ask or cancel")
	}
}

// crewTeamAskWaitingNext tells the caller how to read the answer without asking again.
func crewTeamAskWaitingNext(a *crewTeamAskTeamRun) string {
	return firstNonEmptyTrimmed(a.WriterName, "Your agent") + " is answering. In a few seconds call ask_team with no question to read the answer."
}

func (api *StreamingAPI) cancelCrewTeamAskTeam(ctx context.Context, claims *UserClaims, project string) {
	viewer := claims.UserID
	key := project + "\x00" + viewer
	if v, ok := crewTeamAskCancel.LoadAndDelete(key); ok {
		v.(crewTeamCatchUpCancelEntry).cancel()
	}
	var inboxID, messageID, askID, writerName string
	var started time.Time
	_, _ = updateCrewTeamCatchUpViewer(project, viewer, func(st *crewTeamCatchUpViewerState) bool {
		if st.Ask == nil || st.Ask.Status != "writing" {
			return false
		}
		inboxID, messageID, askID, writerName = st.Ask.InboxID, st.Ask.MessageID, st.Ask.ID, st.Ask.WriterName
		if parsed, err := time.Parse(time.RFC3339, st.Ask.StartedAt); err == nil {
			started = parsed
		}
		now := time.Now().UTC()
		st.Ask.Status = "cancelled"
		st.Ask.CompletedAt = now.Format(time.RFC3339)
		if !started.IsZero() {
			st.Ask.DurationMs = now.Sub(started).Milliseconds()
		}
		return true
	})
	if inboxID != "" && messageID != "" {
		_, _ = api.crewTeamCatchUpMail(ctx, crewTeamCatchUpViewerClaims(claims), map[string]any{
			"action":     "stop",
			"inbox_id":   inboxID,
			"message_id": messageID,
		})
	}
	if askID != "" {
		dur := int64(0)
		if !started.IsZero() {
			dur = time.Since(started).Milliseconds()
		}
		log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s ask=%s event=ask_team_cancelled writer=%q duration_ms=%d",
			project, viewer, askID, writerName, dur)
	}
}

func collectAskTeamWholeChatAgents(
	ctx context.Context,
	t crewTeam,
	people []crewTeamAgentsPerson,
	viewer string,
) (whole []crewTeamAskWholeChatAgent, summariesOnlyCount, privateCount, skippedOnlyMe int) {
	reachRows := crewTeamReachableFrom(ctx, t, viewer, people)
	live := crewTeamLiveFrom(ctx, t, people, viewer, reachRows)
	reachByID := map[string]crewTeamReachableAgent{}
	for _, r := range reachRows {
		if r.Kind == "agent" {
			reachByID[r.ID] = r
		}
	}
	liveByID := map[string]crewTeamLiveAgent{}
	for _, list := range [][]crewTeamLiveAgent{live.Agents, live.Idle} {
		for _, row := range list {
			liveByID[row.ID] = row
		}
	}
	labels := crewTeamPersonLabels(t)
	for _, p := range people {
		if p.UserID != "" && strings.TrimSpace(p.Name) != "" && labels[p.UserID] == "" {
			labels[p.UserID] = strings.TrimSpace(p.Name)
		}
	}

	for _, p := range people {
		if p.UserID == "" || p.UserID == viewer {
			continue
		}
		ownerName := firstNonEmptyTrimmed(labels[p.UserID], shareOwnerLabel(p.UserID))
		for _, a := range p.Agents {
			rRow, inReach := reachByID[a.ID]
			if !a.InTeam || !inReach {
				skippedOnlyMe++
				continue
			}
			chatShare := rRow.ChatShare
			address := rRow.Address
			guidance := ""
			if reg, ok := t.Agents[a.ID]; ok {
				if chatShare == "" {
					chatShare = reg.Rule.ChatShare
				}
				if address == "" {
					address = crewTeamAgentAddress(t.ProjectID, reg.ID)
				}
				guidance = strings.TrimSpace(reg.Rule.WhenOthersAsk)
			}
			if address == "" {
				address = a.Address
			}
			// Strictly exclude Summaries-only and Private agents from the Whole-chat lookup list.
			if !rRow.ChatReadable && !crewChatShareReadable(chatShare) {
				if crewChatShareSummariesOnly(chatShare) {
					summariesOnlyCount++
				} else {
					privateCount++
				}
				continue
			}
			liveRow := liveByID[a.ID]
			wc := liveRow.WorkContext
			if wc == nil {
				wc = a.WorkContext
			}
			item := crewTeamAskWholeChatAgent{
				OwnerName: ownerName,
				AgentName: a.Name,
				Address:   address,
				Online:    liveRow.Online || rRow.Online || a.Place == "server" || p.MacOn,
				Guidance:  guidance,
			}
			if wc != nil {
				item.Branch = wc.Branch
				item.PRNumber = wc.PRNumber
				item.IssueRef = wc.IssueRef
			}
			whole = append(whole, item)
		}
	}
	return whole, summariesOnlyCount, privateCount, skippedOnlyMe
}

func buildAskTeamPrompt(
	t crewTeam,
	question string,
	digests []committedTeamDigestItem,
	decisionsText, memoryText string,
	wholeAgents []crewTeamAskWholeChatAgent,
) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Answer this question for Team %q:\n> %s\n\n", firstNonEmptyTrimmed(t.Name, "Team"), question)
	b.WriteString("Strict rules:\n")
	b.WriteString("- Read the Daily team digests, team/DECISIONS.md, and team/MEMORY.md below FIRST.\n")
	b.WriteString("- If those answer the question, reply immediately without reading any agent chat.\n")
	b.WriteString("- ONLY if you need more detail, you may read turns from the admitted Whole-chat agents listed below using `messages` (`action=\"history\"`, bounded `from`/`limit`).\n")
	b.WriteString("- NEVER read or try to open Summaries-only, Private, or Only-me chats; use only their summary lines from the digests.\n")
	b.WriteString("- Follow any agent's owner_guidance strictly.\n")
	b.WriteString("- Keep the answer short, direct, and grounded in concrete facts (cite PRs, issues, or dates).\n")
	b.WriteString("- End with ONE short italic source line describing what you read, e.g.: `_Read 3 digests and 4 turns from Dev's QA agent (Whole chat)._`\n")

	if inst := readCrewTeamDigestInstructions(t.ProjectID); inst.Exists {
		b.WriteString("\n")
		appendCrewTeamDigestInstructions(&b, inst, false)
	}

	if len(digests) > 0 {
		b.WriteString("\n### Daily team digests (newest first)\n")
		budget := 11000
		for _, d := range digests {
			if budget <= 200 {
				break
			}
			chunk := fmt.Sprintf("\n#### %s (%s)\n%s\n", d.Date, d.Path, strings.TrimSpace(d.Content))
			if len([]rune(chunk)) > budget {
				chunk = crewTeamClip(chunk, budget) + "\n[truncated]\n"
			}
			b.WriteString(chunk)
			budget -= len([]rune(chunk))
		}
	}

	if strings.TrimSpace(decisionsText) != "" {
		b.WriteString("\n### team/DECISIONS.md\n")
		b.WriteString(crewTeamClip(strings.TrimSpace(decisionsText), 6000))
		b.WriteString("\n")
	}

	if strings.TrimSpace(memoryText) != "" {
		b.WriteString("\n### team/MEMORY.md\n")
		b.WriteString(crewTeamClip(strings.TrimSpace(memoryText), 6000))
		b.WriteString("\n")
	}

	if len(wholeAgents) > 0 {
		b.WriteString("\n### Admitted Whole-chat agents (open ONLY if the digests, decisions, and memory above aren't enough)\n")
		for _, a := range wholeAgents {
			status := "Mac off / server copy"
			if a.Online {
				status = "online"
			}
			fmt.Fprintf(&b, "- %s · %s (`%s`, %s)", a.OwnerName, a.AgentName, a.Address, status)
			var meta []string
			if a.Branch != "" {
				meta = append(meta, "branch "+a.Branch)
			}
			if a.PRNumber > 0 {
				meta = append(meta, fmt.Sprintf("PR #%d", a.PRNumber))
			}
			if a.IssueRef != "" {
				meta = append(meta, a.IssueRef)
			}
			if len(meta) > 0 {
				fmt.Fprintf(&b, " [%s]", strings.Join(meta, ", "))
			}
			if a.Guidance != "" {
				fmt.Fprintf(&b, " — owner_guidance: %s", crewTeamClip(a.Guidance, 180))
			}
			b.WriteString("\n")
		}
	}

	return crewTeamFitOneMessage(b.String(), crewTeamAskMaxPromptRunes)
}

func (api *StreamingAPI) startCrewTeamAskTeamRun(
	ctx context.Context,
	claims *UserClaims,
	t crewTeam,
	people []crewTeamAgentsPerson,
	question, explicitWriter string,
) <-chan struct{} {
	viewer := claims.UserID
	now := time.Now().UTC()
	askID := "ask-" + uuid.NewString()[:8]

	api.cancelCrewTeamAskTeam(ctx, claims, t.ProjectID)

	digests := crewTeamCatchUpDigests(t.ProjectID, now.Add(-7*24*time.Hour), 7)
	digestDates := make([]string, 0, len(digests))
	for _, d := range digests {
		digestDates = append(digestDates, d.Date)
	}
	decisionsText, _ := crewTeamAskCommittedFile(t.ProjectID, crewTeamDecisionsFile)
	memoryText, _ := crewTeamAskCommittedFile(t.ProjectID, crewTeamMemoryFile)
	wholeAgents, summariesOnlyCount, privateCount, skippedOnlyMe := collectAskTeamWholeChatAgents(ctx, t, people, viewer)

	prompt := buildAskTeamPrompt(t, question, digests, decisionsText, memoryText, wholeAgents)

	ownAgents := crewTeamCatchUpOwnAgentsOf(t, people, viewer)
	curState := readCrewTeamCatchUpViewer(t.ProjectID, viewer)
	writer, writerReason := crewTeamCatchUpPickWriter(ownAgents, explicitWriter, curState.PreferredWriter)

	ready := make(chan struct{})
	closeReady := sync.OnceFunc(func() { close(ready) })

	baseAsk := &crewTeamAskTeamRun{
		ID:                 askID,
		Status:             "writing",
		Question:           question,
		StartedAt:          now.Format(time.RFC3339),
		DigestsIncluded:    len(digests),
		DigestDates:        digestDates,
		HasDecisions:       strings.TrimSpace(decisionsText) != "",
		HasMemory:          strings.TrimSpace(memoryText) != "",
		WholeChatAgents:    len(wholeAgents),
		SummariesOnlyCount: summariesOnlyCount,
		PrivateCount:       privateCount,
		Prompt:             prompt,
	}

	if writer == nil {
		baseAsk.Status = "refused"
		baseAsk.RefusalReason = "no_own_agent"
		baseAsk.CompletedAt = now.Format(time.RFC3339)
		_, _ = updateCrewTeamCatchUpViewer(t.ProjectID, viewer, func(st *crewTeamCatchUpViewerState) bool {
			st.Ask = baseAsk
			return true
		})
		log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s ask=%s event=ask_team_refused reason=no_own_agent digests=%d whole_chat=%d summaries_only=%d private=%d skipped_only_me=%d",
			t.ProjectID, viewer, askID, len(digests), len(wholeAgents), summariesOnlyCount, privateCount, skippedOnlyMe)
		closeReady()
		return ready
	}

	baseAsk.WriterID = writer.ID
	baseAsk.WriterName = writer.Name
	baseAsk.WriterAddress = writer.Address
	baseAsk.WriterTab = writer.Tab
	baseAsk.WriterReason = writerReason
	baseAsk.WriterBusy = writer.Busy
	baseAsk.WriterOnline = writer.Online

	_, _ = updateCrewTeamCatchUpViewer(t.ProjectID, viewer, func(st *crewTeamCatchUpViewerState) bool {
		if explicitWriter != "" {
			st.PreferredWriter = writer.Address
		}
		st.Ask = baseAsk
		return true
	})

	log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s ask=%s event=ask_team_start writer=%s reason=%s digests=%d decisions=%t memory=%t whole_chat=%d summaries_only=%d private=%d skipped_only_me=%d",
		t.ProjectID, viewer, askID, writer.ID, writerReason, len(digests), baseAsk.HasDecisions, baseAsk.HasMemory, len(wholeAgents), summariesOnlyCount, privateCount, skippedOnlyMe)

	viewerClaims := crewTeamCatchUpViewerClaims(claims)
	runCtx, cancel := context.WithTimeout(context.WithValue(context.WithoutCancel(ctx), UserContextKey, viewerClaims), crewTeamAskRunTimeout)
	cancelKey := t.ProjectID + "\x00" + viewer
	crewTeamAskCancel.Store(cancelKey, crewTeamCatchUpCancelEntry{runID: askID, cancel: cancel})

	go func() {
		defer closeReady()
		defer func() {
			if v, ok := crewTeamAskCancel.Load(cancelKey); ok && v.(crewTeamCatchUpCancelEntry).runID == askID {
				crewTeamAskCancel.Delete(cancelKey)
			}
			cancel()
		}()
		api.executeCrewTeamAskTeamRun(runCtx, viewerClaims, t.ProjectID, askID, writer, prompt, now, closeReady)
	}()

	return ready
}

func (api *StreamingAPI) executeCrewTeamAskTeamRun(
	ctx context.Context,
	claims *UserClaims,
	project, askID string,
	writer *crewTeamCatchUpOwnAgent,
	prompt string,
	started time.Time,
	signalReady func(),
) {
	viewer := claims.UserID
	saveAsk := func(mutate func(*crewTeamAskTeamRun)) bool {
		stillMine := false
		_, _ = updateCrewTeamCatchUpViewer(project, viewer, func(st *crewTeamCatchUpViewerState) bool {
			if st.Ask == nil || st.Ask.ID != askID || st.Ask.Status == "cancelled" {
				return false
			}
			stillMine = true
			mutate(st.Ask)
			return true
		})
		return stillMine
	}

	queueArgs := map[string]any{
		"action":        "queue",
		"target":        writer.Address,
		"message":       prompt,
		"submission_id": uuid.NewString(),
		"title":         "Ask the team",
	}
	if !writer.Online {
		queueArgs["offline"] = "wait"
	}
	queued, err := api.crewTeamCatchUpMail(ctx, claims, queueArgs)
	if err != nil {
		doneAt := time.Now().UTC()
		durMs := doneAt.Sub(started).Milliseconds()
		saveAsk(func(a *crewTeamAskTeamRun) {
			a.Status = "failed"
			a.Error = err.Error()
			a.CompletedAt = doneAt.Format(time.RFC3339)
			a.DurationMs = durMs
		})
		log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s ask=%s event=ask_team_failed writer=%s reason=queue_failed duration_ms=%d",
			project, viewer, askID, writer.ID, durMs)
		signalReady()
		return
	}

	inboxID, _ := queued["inbox_id"].(string)
	messageID, _ := queued["message_id"].(string)
	if inboxID == "" {
		doneAt := time.Now().UTC()
		durMs := doneAt.Sub(started).Milliseconds()
		saveAsk(func(a *crewTeamAskTeamRun) {
			a.Status = "failed"
			a.Error = "Your agent did not return a reply thread."
			a.CompletedAt = doneAt.Format(time.RFC3339)
			a.DurationMs = durMs
		})
		log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s ask=%s event=ask_team_failed writer=%s reason=missing_inbox duration_ms=%d",
			project, viewer, askID, writer.ID, durMs)
		signalReady()
		return
	}

	if !saveAsk(func(a *crewTeamAskTeamRun) {
		a.InboxID = inboxID
		a.MessageID = messageID
	}) {
		return
	}
	signalReady()

	cursor := 0
	for {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				doneAt := time.Now().UTC()
				durMs := doneAt.Sub(started).Milliseconds()
				saveAsk(func(a *crewTeamAskTeamRun) {
					a.Status = "failed"
					a.Error = "Timed out waiting for your agent's reply."
					a.CompletedAt = doneAt.Format(time.RFC3339)
					a.DurationMs = durMs
				})
				log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s ask=%s event=ask_team_failed writer=%s reason=timeout duration_ms=%d",
					project, viewer, askID, writer.ID, durMs)
			}
			return
		}
		readRes, err := api.crewTeamCatchUpMail(ctx, claims, map[string]any{
			"action":       "read",
			"inbox_id":     inboxID,
			"after":        cursor,
			"limit":        20,
			"wait_seconds": int(crewTeamCatchUpPollWait.Seconds()),
		})
		if err != nil {
			if ctx.Err() != nil {
				continue
			}
			doneAt := time.Now().UTC()
			durMs := doneAt.Sub(started).Milliseconds()
			saveAsk(func(a *crewTeamAskTeamRun) {
				a.Status = "failed"
				a.Error = "Could not read your agent's reply."
				a.CompletedAt = doneAt.Format(time.RFC3339)
				a.DurationMs = durMs
			})
			log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s ask=%s event=ask_team_failed writer=%s reason=read_reply_failed duration_ms=%d",
				project, viewer, askID, writer.ID, durMs)
			return
		}
		if next, ok := catchUpIntField(readRes["next_cursor"]); ok && next > cursor {
			cursor = next
		}
		replyText, notDelivered := extractCatchUpReply(readRes["messages"])
		if replyText == "" && notDelivered != "" {
			doneAt := time.Now().UTC()
			durMs := doneAt.Sub(started).Milliseconds()
			saveAsk(func(a *crewTeamAskTeamRun) {
				a.Status = "failed"
				a.Error = notDelivered
				a.CompletedAt = doneAt.Format(time.RFC3339)
				a.DurationMs = durMs
			})
			log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s ask=%s event=ask_team_failed writer=%s reason=writer_not_delivered duration_ms=%d",
				project, viewer, askID, writer.ID, durMs)
			return
		}
		if replyText != "" {
			doneAt := time.Now().UTC()
			durMs := doneAt.Sub(started).Milliseconds()
			saveAsk(func(a *crewTeamAskTeamRun) {
				a.Status = "done"
				a.Answer = replyText
				a.Prompt = ""
				a.CompletedAt = doneAt.Format(time.RFC3339)
				a.DurationMs = durMs
			})
			log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s ask=%s event=ask_team_done writer=%s duration_ms=%d answer_bytes=%d",
				project, viewer, askID, writer.ID, durMs, len(replyText))
			return
		}
	}
}
