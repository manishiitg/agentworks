package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// Ask the team (#5143, #6033):
// On-demand specific question across the Team, answered by the viewer's own shared agent
// (viewer's model, viewer's cost). Reads team/digests/*.md first,
// and only opens admitted Whole-chat teammate turns when needed.
// Strictly NEVER exposes or reads Summaries-only, Private, or Only-me raw chats.

const (
	crewTeamAskMaxQuestionRunes = 1000
	crewTeamAskMaxPromptRunes   = codeChatMessageMaxRune - 1500 // one agent message (20000 runes)
	crewTeamAskRunTimeout       = 5 * time.Minute
)

type crewTeamAskTeamRun = apicontract.TeamAskTeamRun

type crewTeamAskTeamView struct {
	ProjectID       string                `json:"project_id"`
	TeamName        string                `json:"team_name"`
	GeneratedAt     string                `json:"generated_at"`
	PreferredWriter string                `json:"preferred_writer,omitempty"`
	OwnAgents       []crewTeamWriterAgent `json:"own_agents,omitempty"`
	Ask             *crewTeamAskTeamRun   `json:"ask,omitempty"`
	Next            string                `json:"next,omitempty"`
}

type crewTeamAskTeamRequest = apicontract.TeamAskTeamPostRequest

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
	crewTeamAskCancel sync.Map // project+"\x00"+viewer -> crewTeamRunCancelEntry
)

func (api *StreamingAPI) buildCrewTeamAskTeamView(t crewTeam, people []crewTeamAgentsPerson, viewer string) crewTeamAskTeamView {
	st := readCrewTeamAskViewer(t.ProjectID, viewer)
	own := crewTeamWriterAgentsOf(t, people, viewer)
	return crewTeamAskTeamView{
		ProjectID:       t.ProjectID,
		TeamName:        firstNonEmptyTrimmed(t.Name, "Team"),
		GeneratedAt:     time.Now().UTC().Format(time.RFC3339),
		PreferredWriter: crewTeamWriterAddress(own, st.PreferredWriter),
		OwnAgents:       own,
		Ask:             st.Ask,
	}
}

// GET / POST /api/crew-teams/{project}/ask-team
func (api *StreamingAPI) handleCrewTeamAskTeam(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !crewTeamClaims(claims, project, false) {
		log.Printf("[TEAM_ASK] project=%s event=ask_team_refused reason=forbidden", project)
		externalError(w, http.StatusForbidden, "team_forbidden", "Open this Team from your own AgentWorks account.")
		return
	}
	t, err := readCrewTeam(project)
	if err != nil || !crewTeamReachOpen(t, claims.UserID) {
		log.Printf("[TEAM_ASK] project=%s viewer=%s event=ask_team_refused reason=not_member", project, claims.UserID)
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
			log.Printf("[TEAM_ASK] project=%s viewer=%s ask=%s event=ask_team_returned reason=same_question_in_progress", project, claims.UserID, view.Ask.ID)
			view.Next = crewTeamAskWaitingNext(view.Ask)
			externalJSON(w, view)
			return
		}
		if claims.AccessToken != nil && !namedAgentOperationAllowed(claims, true) {
			log.Printf("[TEAM_ASK] project=%s viewer=%s event=ask_team_refused reason=insufficient_scope", project, claims.UserID)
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
		v.(crewTeamRunCancelEntry).cancel()
	}
	var inboxID, messageID, askID, writerName string
	var started time.Time
	_, _ = updateCrewTeamAskViewer(project, viewer, func(st *crewTeamAskViewerState) bool {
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
		_, _ = api.crewTeamAgentMail(ctx, crewTeamViewerClaims(claims), map[string]any{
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
		log.Printf("[TEAM_ASK] project=%s viewer=%s ask=%s event=ask_team_cancelled writer=%q duration_ms=%d",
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
					address = crewTeamAgentAddressIn(t, reg.ID)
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
	wholeAgents []crewTeamAskWholeChatAgent,
) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Answer this question for Team %q:\n> %s\n\n", firstNonEmptyTrimmed(t.Name, "Team"), question)
	b.WriteString("Strict rules:\n")
	b.WriteString("- Read the Daily team digests below FIRST.\n")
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

	if len(wholeAgents) > 0 {
		b.WriteString("\n### Admitted Whole-chat agents (open ONLY if the digests above aren't enough)\n")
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

	digests := crewTeamAskDigests(t.ProjectID, now.Add(-7*24*time.Hour), 7)
	digestDates := make([]string, 0, len(digests))
	for _, d := range digests {
		digestDates = append(digestDates, d.Date)
	}
	wholeAgents, summariesOnlyCount, privateCount, skippedOnlyMe := collectAskTeamWholeChatAgents(ctx, t, people, viewer)

	prompt := buildAskTeamPrompt(t, question, digests, wholeAgents)

	ownAgents := crewTeamWriterAgentsOf(t, people, viewer)
	curState := readCrewTeamAskViewer(t.ProjectID, viewer)
	writer, writerReason := crewTeamPickWriter(ownAgents, explicitWriter, curState.PreferredWriter)

	ready := make(chan struct{})
	closeReady := sync.OnceFunc(func() { close(ready) })

	baseAsk := &crewTeamAskTeamRun{
		ID:                 askID,
		Status:             "writing",
		Question:           question,
		StartedAt:          now.Format(time.RFC3339),
		DigestsIncluded:    len(digests),
		DigestDates:        digestDates,
		WholeChatAgents:    len(wholeAgents),
		SummariesOnlyCount: summariesOnlyCount,
		PrivateCount:       privateCount,
		Prompt:             prompt,
	}

	if writer == nil {
		baseAsk.Status = "refused"
		baseAsk.RefusalReason = "no_own_agent"
		baseAsk.CompletedAt = now.Format(time.RFC3339)
		_, _ = updateCrewTeamAskViewer(t.ProjectID, viewer, func(st *crewTeamAskViewerState) bool {
			st.Ask = baseAsk
			return true
		})
		log.Printf("[TEAM_ASK] project=%s viewer=%s ask=%s event=ask_team_refused reason=no_own_agent digests=%d whole_chat=%d summaries_only=%d private=%d skipped_only_me=%d",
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

	_, _ = updateCrewTeamAskViewer(t.ProjectID, viewer, func(st *crewTeamAskViewerState) bool {
		if explicitWriter != "" {
			st.PreferredWriter = writer.ID
		}
		st.Ask = baseAsk
		return true
	})

	log.Printf("[TEAM_ASK] project=%s viewer=%s ask=%s event=ask_team_start writer=%s reason=%s digests=%d whole_chat=%d summaries_only=%d private=%d skipped_only_me=%d",
		t.ProjectID, viewer, askID, writer.ID, writerReason, len(digests), len(wholeAgents), summariesOnlyCount, privateCount, skippedOnlyMe)

	viewerClaims := crewTeamViewerClaims(claims)
	runCtx, cancel := context.WithTimeout(context.WithValue(context.WithoutCancel(ctx), UserContextKey, viewerClaims), crewTeamAskRunTimeout)
	cancelKey := t.ProjectID + "\x00" + viewer
	crewTeamAskCancel.Store(cancelKey, crewTeamRunCancelEntry{runID: askID, cancel: cancel})

	go func() {
		defer closeReady()
		defer func() {
			if v, ok := crewTeamAskCancel.Load(cancelKey); ok && v.(crewTeamRunCancelEntry).runID == askID {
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
	writer *crewTeamWriterAgent,
	prompt string,
	started time.Time,
	signalReady func(),
) {
	viewer := claims.UserID
	saveAsk := func(mutate func(*crewTeamAskTeamRun)) bool {
		stillMine := false
		_, _ = updateCrewTeamAskViewer(project, viewer, func(st *crewTeamAskViewerState) bool {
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
	queued, err := api.crewTeamAgentMail(ctx, claims, queueArgs)
	if err != nil {
		doneAt := time.Now().UTC()
		durMs := doneAt.Sub(started).Milliseconds()
		saveAsk(func(a *crewTeamAskTeamRun) {
			a.Status = "failed"
			a.Error = err.Error()
			a.CompletedAt = doneAt.Format(time.RFC3339)
			a.DurationMs = durMs
		})
		log.Printf("[TEAM_ASK] project=%s viewer=%s ask=%s event=ask_team_failed writer=%s reason=queue_failed duration_ms=%d",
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
		log.Printf("[TEAM_ASK] project=%s viewer=%s ask=%s event=ask_team_failed writer=%s reason=missing_inbox duration_ms=%d",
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
				log.Printf("[TEAM_ASK] project=%s viewer=%s ask=%s event=ask_team_failed writer=%s reason=timeout duration_ms=%d",
					project, viewer, askID, writer.ID, durMs)
			}
			return
		}
		readRes, err := api.crewTeamAgentMail(ctx, claims, map[string]any{
			"action":       "read",
			"inbox_id":     inboxID,
			"after":        cursor,
			"limit":        20,
			"wait_seconds": int(crewTeamWriterPollWait.Seconds()),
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
			log.Printf("[TEAM_ASK] project=%s viewer=%s ask=%s event=ask_team_failed writer=%s reason=read_reply_failed duration_ms=%d",
				project, viewer, askID, writer.ID, durMs)
			return
		}
		if next, ok := crewTeamIntField(readRes["next_cursor"]); ok && next > cursor {
			cursor = next
		}
		replyText, notDelivered := extractCrewTeamWriterReply(readRes["messages"])
		if replyText == "" && notDelivered != "" {
			doneAt := time.Now().UTC()
			durMs := doneAt.Sub(started).Milliseconds()
			saveAsk(func(a *crewTeamAskTeamRun) {
				a.Status = "failed"
				a.Error = notDelivered
				a.CompletedAt = doneAt.Format(time.RFC3339)
				a.DurationMs = durMs
			})
			log.Printf("[TEAM_ASK] project=%s viewer=%s ask=%s event=ask_team_failed writer=%s reason=writer_not_delivered duration_ms=%d",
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
			log.Printf("[TEAM_ASK] project=%s viewer=%s ask=%s event=ask_team_done writer=%s duration_ms=%d answer_bytes=%d",
				project, viewer, askID, writer.ID, durMs, len(replyText))
			return
		}
	}
}

// --- Per-viewer Ask the team state: the latest ask and the chosen writer, per Team ---

const crewTeamAskStateFile = "ask-team-state.json"

type crewTeamAskViewerState struct {
	PreferredWriter string              `json:"preferred_writer,omitempty"`
	Ask             *crewTeamAskTeamRun `json:"ask,omitempty"`
}

type crewTeamAskStore struct {
	Viewers map[string]*crewTeamAskViewerState `json:"viewers"`
}

var (
	crewTeamAskMuMap sync.Map // project -> *sync.Mutex
	crewTeamAskCache sync.Map // project -> crewTeamAskStore
	// crewTeamAskDigestsFn is a test seam (nil in production).
	crewTeamAskDigestsFn func(project string, since time.Time, maxDays int) []committedTeamDigestItem
)

func crewTeamAskDigests(project string, since time.Time, maxDays int) []committedTeamDigestItem {
	if crewTeamAskDigestsFn != nil {
		return crewTeamAskDigestsFn(project, since, maxDays)
	}
	return committedTeamDigestsSince(project, since, maxDays)
}

// crewTeamWriterAddress is the saved writer choice as the view shows it: the chosen agent's current address.
// The choice is saved by the agent's Team row ID, so it survives a rename (8 Dec).
func crewTeamWriterAddress(own []crewTeamWriterAgent, saved string) string {
	if picked, _ := crewTeamPickWriter(own, saved, ""); picked != nil && saved != "" {
		return picked.Address
	}
	return saved
}

func crewTeamAskMutex(project string) *sync.Mutex {
	v, _ := crewTeamAskMuMap.LoadOrStore(project, &sync.Mutex{})
	return v.(*sync.Mutex)
}

func cloneCrewTeamAskViewer(v *crewTeamAskViewerState) *crewTeamAskViewerState {
	if v == nil {
		return &crewTeamAskViewerState{}
	}
	cp := *v
	if v.Ask != nil {
		ask := *v.Ask
		if len(v.Ask.DigestDates) > 0 {
			ask.DigestDates = append([]string(nil), v.Ask.DigestDates...)
		}
		cp.Ask = &ask
	}
	return &cp
}

func readCrewTeamAskStoreLocked(project string) crewTeamAskStore {
	if cached, ok := crewTeamAskCache.Load(project); ok {
		return cached.(crewTeamAskStore)
	}
	store := crewTeamAskStore{Viewers: map[string]*crewTeamAskViewerState{}}
	dir, err := crewTeamDir(project)
	if err == nil {
		if raw, rerr := os.ReadFile(filepath.Join(dir, crewTeamAskStateFile)); rerr == nil {
			var parsed crewTeamAskStore
			if json.Unmarshal(raw, &parsed) == nil && parsed.Viewers != nil {
				store = parsed
			}
		}
	}
	crewTeamAskCache.Store(project, store)
	return store
}

func writeCrewTeamAskStoreLocked(project string, store crewTeamAskStore) error {
	if store.Viewers == nil {
		store.Viewers = map[string]*crewTeamAskViewerState{}
	}
	crewTeamAskCache.Store(project, store)
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return fsutil.WriteJSONAtomic(filepath.Join(dir, crewTeamAskStateFile), store, 0600)
}

func readCrewTeamAskViewer(project, viewer string) *crewTeamAskViewerState {
	mu := crewTeamAskMutex(project)
	mu.Lock()
	defer mu.Unlock()
	store := readCrewTeamAskStoreLocked(project)
	return cloneCrewTeamAskViewer(store.Viewers[viewer])
}

func updateCrewTeamAskViewer(project, viewer string, fn func(*crewTeamAskViewerState) bool) (*crewTeamAskViewerState, error) {
	mu := crewTeamAskMutex(project)
	mu.Lock()
	defer mu.Unlock()
	store := readCrewTeamAskStoreLocked(project)
	if store.Viewers == nil {
		store.Viewers = map[string]*crewTeamAskViewerState{}
	}
	cur := cloneCrewTeamAskViewer(store.Viewers[viewer])
	changed := fn(cur)
	if !changed {
		return cloneCrewTeamAskViewer(cur), nil
	}
	store.Viewers[viewer] = cur
	if err := writeCrewTeamAskStoreLocked(project, store); err != nil {
		return cloneCrewTeamAskViewer(cur), err
	}
	return cloneCrewTeamAskViewer(cur), nil
}
