package acpcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmerrors"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/internal/nativeinput"
)

// cancelWait bounds how long a cancelled turn waits for the agent to answer
// its prompt as cancelled before the process is stopped.
var cancelWait = 30 * time.Second

// silentPromptAfter is how long a turn may go without any update from the agent, with no step running and no
// question waiting, before it asks the agent's own record whether the reply is in fact finished (#44294 in T3 Code:
// agy sometimes writes its whole answer and never answers session/prompt). silentCheckEvery paces that check.
var silentPromptAfter, silentCheckEvery = 15 * time.Minute, time.Minute

// retryCheckEvery paces the check for a model request the agent is retrying by itself (RetryWatch).
var retryCheckEvery = 10 * time.Second

// maxResumableRetries caps how many times a turn automatically resends "continue" after transient
// mid-turn failures (such as agy's 404 NOT_FOUND or bare 400 INVALID_ARGUMENT).
var maxResumableRetries = 3

// agyWarningBannerRe matches the raw single-line error banner agy's ACP server emits as an
// agent_message_chunk right before ending a failed prompt (e.g. "\n⚠ NOT_FOUND (code 404): Requested entity was not found.\n").
// Suppressing it avoids leaving scary raw API errors stuck in chat text while AgentWorks shows
// a clean NativeRetry indicator or the typed failure card.
var agyWarningBannerRe = regexp.MustCompile(`^⚠ [A-Z0-9_]+ \(code [45]\d\d\):[^\r\n]*$`)

func isAgyWarningBanner(agentID, text string) bool {
	if agentID != "agy" {
		return false
	}
	return agyWarningBannerRe.MatchString(strings.TrimSpace(text))
}

// pump reads every event for the life of the process: a running turn gets
// them; between turns, requests are answered with no person attending and
// notifications are dropped (session/load replays history this way).
func (s *session) pump() {
	idle := &nativeinput.Requests{}
	defer idle.Close()
	for {
		select {
		case <-s.rpc.done:
			return
		case msg := <-s.rpc.events:
			if msg.Method == "" {
				s.rpc.deliver(msg)
				continue
			}
			if msg.Method == "session/update" {
				s.noteCommands(msg.Params)
			}
			s.mu.Lock()
			listener := s.listener
			s.mu.Unlock()
			if listener != nil {
				select {
				case listener <- msg:
				case <-s.rpc.done:
					return
				}
				continue
			}
			if msg.isRequest() {
				s.answer(context.Background(), msg, idle)
			}
		}
	}
}

func (s *session) listen() <-chan message {
	ch := make(chan message, 4096)
	s.mu.Lock()
	s.listener = ch
	s.mu.Unlock()
	return ch
}

func (s *session) stopListening() {
	s.mu.Lock()
	s.listener = nil
	s.mu.Unlock()
}

type toolCall struct {
	name, args, result string
	started            time.Time
	lastUpdate         time.Time
	open, ended        bool
	// kind and raw are the agent's tool kind and input, for Agent.ToolOutlivesPrompt.
	kind string
	raw  json.RawMessage
	// steps marks the agent's checklist tool (Agent.StepsTool): shown as the task list, never as a tool row.
	steps bool
}

type sessionUpdate struct {
	Kind       string          `json:"sessionUpdate"`
	Content    json.RawMessage `json:"content"`
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title"`
	ToolKind   string          `json:"kind"`
	Status     string          `json:"status"`
	RawInput   json.RawMessage `json:"rawInput"`
	RawOutput  json.RawMessage `json:"rawOutput"`
	Entries    json.RawMessage `json:"entries"`
	Used       *int            `json:"used"`
	Size       *int            `json:"size"`
	// ConfigOptions is set on config_option_update.
	ConfigOptions []configOption `json:"configOptions"`
	// AvailableCommands is set on available_commands_update: the agent's slash commands.
	AvailableCommands []struct {
		Name string `json:"name"`
	} `json:"availableCommands"`
}

// noteCommands keeps the slash commands the agent last advertised for its current session (it may send them between
// turns, so the pump reads them before any turn listener).
func (s *session) noteCommands(params json.RawMessage) {
	var envelope struct {
		SessionID string        `json:"sessionId"`
		Update    sessionUpdate `json:"update"`
	}
	if json.Unmarshal(params, &envelope) != nil || envelope.Update.Kind != "available_commands_update" {
		return
	}
	names := make([]string, 0, len(envelope.Update.AvailableCommands))
	for _, c := range envelope.Update.AvailableCommands {
		names = append(names, strings.TrimPrefix(strings.TrimSpace(c.Name), "/"))
	}
	s.mu.Lock()
	if envelope.SessionID == s.sessionID {
		s.commands, s.commandsKnown = names, true
	}
	s.mu.Unlock()
}

type promptResult struct {
	StopReason string `json:"stopReason"`
	Usage      *struct {
		Input       int `json:"inputTokens"`
		Output      int `json:"outputTokens"`
		CachedRead  int `json:"cachedReadTokens"`
		CachedWrite int `json:"cachedWriteTokens"`
		Thought     int `json:"thoughtTokens"`
		Total       int `json:"totalTokens"`
	} `json:"usage"`
}

// turn sends one prompt and streams the agent's updates until it answers.
func (s *session) turn(ctx context.Context, prompt, rawPrompt string, recordAnswers, planTurn bool, emit func(llmtypes.StreamChunk), images turnImages) (turnResp *llmtypes.ContentResponse, turnErr error) {
	ctx, cancelTurn := context.WithCancel(ctx)
	s.mu.Lock()
	s.cancelTurn = cancelTurn
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.cancelTurn = nil
		s.mu.Unlock()
		cancelTurn()
	}()
	sessionID := s.currentSessionID()
	meta := map[string]any{"acp_agent": s.agent.ID, s.agent.metaKey("session_id"): sessionID, s.agent.metaKey("stream_source"): "acp"}
	events := s.listen()
	defer s.stopListening()
	questions := &nativeinput.Requests{}
	defer questions.Close()
	input := []any{}
	if prompt != "" {
		input = append(input, map[string]any{"type": "text", "text": prompt})
	}
	params, cleanup, err := paramsWithImages(ctx, s.agent.providerID(), images.owner, map[string]any{"sessionId": sessionID, "prompt": input}, images.messages, s.caps.PromptCapabilities)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	activeMedia, _ := params.(*imageParams)
	s.mu.Lock()
	label := s.handleModel()
	s.mu.Unlock()
	genImages := newGeneratedImagePromoter(ctx, s.agent.providerID(), s.rpc.owner, sessionID, s.generatedImageRoot, s.fullTools)
	planArtifacts := newPlanArtifactTracker(planTurn, s.agent.providerID(), s.rpc.owner)
	var outcome func(model, stopReason string) error
	if s.outcome != nil {
		outcome = s.outcome.BeginTurn(sessionID)
	}
	var replyFinished func() bool
	var silence <-chan time.Time
	if check, ok := s.outcome.(FinishedCheck); ok {
		replyFinished = check.BeginFinished(sessionID)
		ticker := time.NewTicker(silentCheckEvery)
		defer ticker.Stop()
		silence = ticker.C
	}
	lastProgress := time.Now()
	// Every prompt of this turn answers here; a steer adds one (seq counts them) and only the latest ends the turn.
	complete := make(chan promptDone, 16)
	seq := 1
	sendPrompt := func(n int, params any) {
		go func() {
			// The prompt's own lifetime, not ctx: on Stop it is cancelled and waits for the agent's answer.
			var result promptResult
			err := s.rpc.call(context.Background(), "session/prompt", params, &result)
			complete <- promptDone{seq: n, err: err, result: result}
		}()
	}
	sendPrompt(seq, params)
	var steers chan steerRequest
	if s.steersWithPrompt {
		steers = make(chan steerRequest)
		s.mu.Lock()
		s.steer, s.steerDone = steers, make(chan struct{})
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			close(s.steerDone)
			s.steer, s.steerDone = nil, nil
			s.mu.Unlock()
		}()
	}
	var steeredUsage *llmtypes.Usage
	if image, ok := params.(*imageParams); ok {
		if err := <-image.wrote; err != nil {
			return nil, err
		}
	}
	emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypePromptAccepted, Metadata: meta})
	var text strings.Builder
	// Reply text is framed in blocks that a steer closes: text written before a
	// message sent mid-turn stays above that message, and the rest goes below it.
	// If a steer arrives while the current reply is still mid-stream (before its
	// closing usage_update), keep that block open until the reply finishes so its
	// trailing chunks (e.g. the closing ``` of a ```next block) stay in the
	// earlier block above the steered message instead of bleeding into the new reply.
	blockN, blockOpen, blockFinished, answered := 1, false, false, false
	answering := rawPrompt
	splitAfterReply, pendingAnswering := false, ""
	blockID := func() string { return fmt.Sprintf("acp:%s:%s:%d", s.agent.ID, sessionID, blockN) }
	recordAnswer := func(id, content, promptText string) {
		if !recordAnswers || strings.TrimSpace(content) == "" {
			return
		}
		notifyTurnAnswer(TurnAnswer{
			Owner:   s.rpc.owner,
			BlockID: id,
			Text:    content,
			Answers: promptText,
			At:      time.Now(),
		})
	}
	turnEmit := emit
	emit = func(chunk llmtypes.StreamChunk) {
		if chunk.Type == llmtypes.StreamChunkTypeContent && chunk.Content != "" {
			if !blockOpen {
				blockOpen = true
				turnEmit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeAssistantBlock, Metadata: map[string]any{llmtypes.AssistantBlockIDMetadataKey: blockID(), llmtypes.AssistantBlockPhaseMetadataKey: "start"}})
			}
			if chunk.Metadata == nil {
				chunk.Metadata = map[string]any{}
			}
			chunk.Metadata[llmtypes.AssistantBlockIDMetadataKey] = blockID()
			blockFinished = false
			answered = true
		}
		turnEmit(chunk)
	}
	emitContentDelta := func(delta string) {
		if delta == "" {
			return
		}
		chunkMeta := map[string]any{llmtypes.ContentDeltaMetadataKey: true}
		for k, v := range meta {
			chunkMeta[k] = v
		}
		emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeContent, Content: delta, Metadata: chunkMeta})
	}
	endBlock := func(record bool) {
		if leftover := genImages.flushStream(); leftover != "" {
			text.WriteString(leftover)
			emitContentDelta(leftover)
		}
		if blockOpen {
			blockOpen = false
			blockText := text.String()
			if record {
				recordAnswer(blockID(), blockText, answering)
			}
			turnEmit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeAssistantBlock, Content: blockText, Metadata: map[string]any{llmtypes.AssistantBlockIDMetadataKey: blockID(), llmtypes.AssistantBlockPhaseMetadataKey: "end"}})
			blockN++
			// Like a native reply split by a steer, the final answer is the text after the last steer.
			text.Reset()
		}
		blockFinished = false
	}
	closeSteeredReply := func(reason string) {
		if !splitAfterReply {
			return
		}
		closedID := blockID()
		splitAfterReply = false
		endBlock(true)
		answering = pendingAnswering
		pendingAnswering = ""
		answered = false
		log.Printf("[ACP_CLI] session=%s agent=%s action=steer_block_closed block=%s reason=%s", s.rpc.owner, s.agent.ID, closedID, reason)
	}
	finishAnswer := func(answer string) string {
		if leftover := genImages.flushStream(); leftover != "" {
			text.WriteString(leftover)
			answer += leftover
			emitContentDelta(leftover)
		}
		final := genImages.finalize(answer, func(extra string) {
			text.WriteString(extra)
			emitContentDelta(extra)
		})
		final = planArtifacts.finalize(final, func(extra string) {
			text.WriteString(extra)
			emitContentDelta(extra)
		})
		if blockOpen && final != text.String() {
			text.Reset()
			text.WriteString(final)
		}
		return final
	}
	defer func() {
		record := turnErr == nil || (blockOpen && (blockFinished || (replyFinished != nil && replyFinished())))
		endBlock(record)
	}()
	tools := map[string]*toolCall{}
	// A step the agent never reports finished (agy leaves some open) must not stay "running" once the turn is over.
	defer func() {
		for id, t := range tools {
			if t.open && !t.ended {
				t.ended = true
				unfinished := map[string]any{"tool_unfinished": true}
				for k, v := range meta {
					unfinished[k] = v
				}
				emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeToolCallEnd, ToolCallID: id, ToolName: t.name, ToolArgs: t.args, ToolResult: t.result, ToolDuration: time.Since(t.started), Metadata: unfinished})
			}
		}
	}()
	turnCtx := ctx
	// handle returns the kind of session update it applied ("" for anything else).
	handle := func(msg message) string {
		if msg.isRequest() {
			s.answer(turnCtx, msg, questions)
			return ""
		}
		if msg.Method != "session/update" {
			return ""
		}
		var envelope struct {
			SessionID string        `json:"sessionId"`
			Update    sessionUpdate `json:"update"`
		}
		if json.Unmarshal(msg.Params, &envelope) != nil || envelope.SessionID != sessionID {
			return ""
		}
		// While a deferred steer split is pending, a new thought or tool call marks
		// the end of the previous reply's prose even if usage_update was omitted.
		if splitAfterReply && (envelope.Update.Kind == "agent_thought_chunk" || envelope.Update.Kind == "tool_call") {
			closeSteeredReply(envelope.Update.Kind)
		}
		if !s.handleUpdateWithImages(envelope.Update, meta, tools, &text, genImages, planArtifacts, emit) {
			return ""
		}
		return envelope.Update.Kind
	}
	// After the latest prompt has answered, the turn may be held open while the agent's work goes on (hold.go).
	pending, _ := s.outcome.(PendingWorkCheck)
	canHold := s.agent.ToolOutlivesPrompt != nil || pending != nil
	settled, replyOpen := false, false
	var settledText string
	var settledUsage *llmtypes.Usage
	var holdTick <-chan time.Time
	var heldCutoffNote string
	var liveChildCheckedAt time.Time
	var lastLiveChild bool
	var liveChildExtendedLogged bool
	checkCommandChildAlive := func() bool {
		if !liveChildCheckedAt.IsZero() && time.Since(liveChildCheckedAt) < holdLiveChildCheckEvery {
			return lastLiveChild
		}
		liveChildCheckedAt = time.Now()
		lastLiveChild = hasLiveCommandChild(s.rpc.pid(), s.rpc.ignoredMCPCommands)
		return lastLiveChild
	}
	// commandSilenceExceeded decides whether an open background command has been silent past its allowed window:
	// holdCommandQuiet when no command child process is alive, or up to holdCommandLiveMax while a live command
	// child process is still running (e.g. long silent builds/tests redirected to a log file).
	commandSilenceExceeded := func(silent, cmdSilent time.Duration) (exceeded, liveChild bool) {
		replyQuiet := min(holdReplyQuiet, holdCommandQuiet)
		if silent < replyQuiet || cmdSilent < holdCommandQuiet {
			return false, false
		}
		liveChild = checkCommandChildAlive()
		if liveChild && holdCommandLiveMax > holdCommandQuiet && cmdSilent < holdCommandLiveMax {
			if !liveChildExtendedLogged {
				liveChildExtendedLogged = true
				log.Printf("[ACP_CLI] session=%s agent=%s action=hold_extended reason=live_command_child silent_for=%s command_silent_for=%s max_wait=%s", s.rpc.owner, s.agent.ID, silent.Round(time.Second), cmdSilent.Round(time.Second), holdCommandLiveMax)
			}
			return false, true
		}
		return true, liveChild
	}
	appendCutoffNote := func(answer, note string) string {
		if note == "" {
			return answer
		}
		sep := "\n\n"
		if strings.TrimSpace(answer) == "" {
			sep = ""
		}
		if blockOpen {
			text.WriteString(sep + note)
			emitContentDelta(sep + note)
		} else {
			text.WriteString(note)
			emitContentDelta(note)
		}
		return answer + sep + note
	}
	// holdReason says what still keeps a settled turn open, "" when nothing does.
	holdReason := func() string {
		if questions.Waiting() {
			return "question"
		}
		silent := time.Since(lastProgress)
		if replyOpen && silent < holdReplyQuiet {
			return "reply"
		}
		commands := false
		var newestCmdUpdate time.Time
		ids := make([]string, 0, len(tools))
		for id, t := range tools {
			ids = append(ids, id)
			if !t.open || t.ended || s.agent.ToolOutlivesPrompt == nil {
				continue
			}
			if outlives, command := s.agent.ToolOutlivesPrompt(t.name, t.kind, t.raw); outlives {
				if !command {
					return "schedule"
				}
				commands = true
				if t.lastUpdate.After(newestCmdUpdate) {
					newestCmdUpdate = t.lastUpdate
				}
			}
		}
		if pending != nil {
			wake, children := pending.PendingWork(sessionID, ids)
			if children {
				return "subagent"
			}
			if wake && silent < holdReplyQuiet {
				return "wake"
			}
		}
		if commands {
			cmdSilent := time.Since(newestCmdUpdate)
			exceeded, liveChild := commandSilenceExceeded(silent, cmdSilent)
			if !exceeded {
				return "command"
			}
			heldCutoffNote = silentCommandCutoffNote(cmdSilent, liveChild)
			log.Printf("[ACP_CLI] session=%s agent=%s action=hold_ended reason=command_silent silent_for=%s command_silent_for=%s live_child=%t", s.rpc.owner, s.agent.ID, silent.Round(time.Second), cmdSilent.Round(time.Second), liveChild)
		}
		return ""
	}
	// finishHeld ends a held turn with the agent's last reply: the one it gave by itself, else the prompt's own.
	finishHeld := func() *llmtypes.ContentResponse {
		answer := text.String()
		if strings.TrimSpace(answer) == "" {
			answer = settledText
		}
		answer = finishAnswer(answer)
		if heldCutoffNote != "" {
			answer = appendCutoffNote(answer, heldCutoffNote)
		}
		log.Printf("[ACP_CLI] session=%s agent=%s action=completed reason=hold_settled", s.rpc.owner, s.agent.ID)
		return s.response(answer, settledUsage)
	}
	// A model request the agent retries by itself shows in the chat like Claude's own retries, until its output
	// resumes or the turn ends.
	var retryTick <-chan time.Time
	var nextRetry func() (int, string)
	var retry *llmtypes.NativeRetry
	if watch, ok := s.outcome.(RetryWatch); ok {
		nextRetry = watch.BeginRetries(sessionID)
		ticker := time.NewTicker(retryCheckEvery)
		defer ticker.Stop()
		retryTick = ticker.C
	}
	endRetry := func(success bool) {
		if retry == nil {
			return
		}
		end := *retry
		end.Phase, end.Success = "end", success
		retry = nil
		turnEmit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeNativeRetry, NativeRetry: &end})
	}
	defer func() { endRetry(turnErr == nil && turnResp != nil) }()
	applyEvent := func(msg message) string {
		kind := handle(msg)
		switch kind {
		case "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update":
			endRetry(true)
		}
		switch kind {
		case "tool_call":
			blockFinished = false
		case "usage_update":
			// Every agy reply ends with usage_update: record the block immediately so a later
			// cancel/restart cannot lose a completed reply even if the turn is still held open.
			if splitAfterReply {
				closeSteeredReply("usage_update")
			} else if blockOpen && strings.TrimSpace(text.String()) != "" {
				blockFinished = true
				recordAnswer(blockID(), text.String(), answering)
			}
		}
		return kind
	}
	cancelled := false
	resumed := 0
	for {
		select {
		case <-retryTick:
			if cancelled {
				continue
			}
			if n, detail := nextRetry(); n > 0 {
				endRetry(false)
				retry = &llmtypes.NativeRetry{Provider: s.agent.providerID(), NativeSessionID: sessionID, Phase: "start", Attempt: n, Error: detail}
				log.Printf("[ACP_CLI] session=%s agent=%s action=native_retry attempt=%d error=%q", s.rpc.owner, s.agent.ID, n, detail)
				turnEmit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeNativeRetry, NativeRetry: retry})
			}
		case msg := <-events:
			lastProgress = time.Now()
			liveChildCheckedAt = time.Time{}
			liveChildExtendedLogged = false
			kind := applyEvent(msg)
			if !settled {
				continue
			}
			switch kind {
			case "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update":
				replyOpen = true
			case "usage_update":
				// Every agy reply ends with usage_update, also one it started with no prompt open (T3 Code #38864).
				replyOpen = false
				if holdReason() == "" {
					return finishHeld(), nil
				}
			}
		case <-holdTick:
			if !settled || cancelled {
				continue
			}
			if replyOpen && time.Since(lastProgress) >= holdReplyQuiet {
				replyOpen = false
			}
			if holdReason() == "" {
				return finishHeld(), nil
			}
		case <-silence:
			if settled || cancelled || questions.Waiting() {
				continue
			}
			silent := time.Since(lastProgress)
			var nonCmdOpen, cmdOpen bool
			var newestCmdUpdate time.Time
			ids := make([]string, 0, len(tools))
			for id, t := range tools {
				ids = append(ids, id)
				if !t.open || t.ended {
					continue
				}
				if s.agent.ToolOutlivesPrompt != nil {
					if outlives, command := s.agent.ToolOutlivesPrompt(t.name, t.kind, t.raw); outlives && command {
						cmdOpen = true
						if t.lastUpdate.After(newestCmdUpdate) {
							newestCmdUpdate = t.lastUpdate
						}
						continue
					}
				}
				nonCmdOpen = true
			}
			if nonCmdOpen {
				continue
			}
			reason := ""
			var cmdSilent time.Duration
			var liveChild bool
			if !cmdOpen {
				if silent < silentPromptAfter {
					continue
				}
				reason = "silent_prompt_reply_finished"
			} else {
				cmdSilent = time.Since(newestCmdUpdate)
				var exceeded bool
				exceeded, liveChild = commandSilenceExceeded(silent, cmdSilent)
				if !exceeded {
					continue
				}
				if pending != nil {
					wake, children := pending.PendingWork(sessionID, ids)
					if children || (wake && silent < holdReplyQuiet) {
						continue
					}
				}
				reason = "silent_command_reply_finished"
			}
			if !answered || !replyFinished() {
				continue
			}
			for len(events) > 0 {
				applyEvent(<-events)
			}
			// The agent's record shows the reply done, but its prompt never answered (or stayed held open only by
			// a silent background command): end the turn with that reply, and stop the process so the stuck command
			// is cleaned up and the next message starts cleanly on the same conversation.
			answer := finishAnswer(text.String())
			if cmdOpen {
				answer = appendCutoffNote(answer, silentCommandCutoffNote(cmdSilent, liveChild))
				log.Printf("[ACP_CLI] session=%s agent=%s action=completed reason=%s silent_for=%s command_silent_for=%s live_child=%t", s.rpc.owner, s.agent.ID, reason, silent.Round(time.Second), cmdSilent.Round(time.Second), liveChild)
			} else {
				log.Printf("[ACP_CLI] session=%s agent=%s action=completed reason=%s silent_for=%s", s.rpc.owner, s.agent.ID, reason, silent.Round(time.Second))
			}
			s.rpc.finish(errors.New("agent finished its reply but never ended its prompt"))
			return s.response(answer, steeredUsage), nil
		case req := <-steers:
			if cancelled {
				req.reply <- errSteerNotTaken("the turn is stopping")
				continue
			}
			for len(events) > 0 {
				applyEvent(<-events)
			}
			prevSplit, prevPending := splitAfterReply, pendingAnswering
			deferred := false
			if blockOpen && !blockFinished {
				// Prompt 1 is still mid-stream; keep its block open until its closing
				// usage_update (or next thought/tool) so trailing chunks don't bleed into block 2.
				splitAfterReply = true
				pendingAnswering = req.text
				deferred = true
			} else {
				endBlock(true)
				answering = req.text
				answered = false
			}
			lastProgress = time.Now()
			// A message sent while the turn is held steers into it: the new prompt owns the turn (T3 Code #39767).
			settled, replyOpen = false, false
			heldCutoffNote = ""
			liveChildCheckedAt = time.Time{}
			liveChildExtendedLogged = false
			seq++
			params := req.params
			if params == nil {
				params = map[string]any{"sessionId": sessionID, "prompt": []any{map[string]any{"type": "text", "text": req.text}}}
			}
			activeMedia, _ = params.(*imageParams)
			sendPrompt(seq, params)
			if image, ok := params.(*imageParams); ok {
				if err := <-image.wrote; err != nil {
					if deferred {
						splitAfterReply, pendingAnswering = prevSplit, prevPending
					}
					req.reply <- err
					continue
				}
			}
			if deferred {
				log.Printf("[ACP_CLI] session=%s agent=%s action=steer_block_deferred block=%s prompt=%d", s.rpc.owner, s.agent.ID, blockID(), seq)
			}
			log.Printf("[ACP_CLI] session=%s agent=%s action=steered prompt=%d", s.rpc.owner, s.agent.ID, seq)
			req.reply <- nil
		case done := <-complete:
			if done.seq != seq {
				// A steer took over this prompt: the agent answered it end_turn and carries the turn on.
				steeredUsage = addUsage(steeredUsage, promptUsage(done.result))
				if done.err != nil {
					log.Printf("[ACP_CLI] session=%s agent=%s action=steered_prompt_failed prompt=%d err=%v", s.rpc.owner, s.agent.ID, done.seq, done.err)
				}
				continue
			}
			err, result := done.err, done.result
			for len(events) > 0 {
				applyEvent(<-events)
			}
			if cancelled || result.StopReason == "cancelled" {
				return nil, context.Canceled
			}
			if err != nil {
				if activeMedia != nil && isInvalidMediaPromptError(err) && activeMedia.hasTextPrompt() {
					fallback := activeMedia.base
					activeMedia.notifySkipped("invalid_prompt_media")
					activeMedia = nil
					log.Printf("[CHAT_MEDIA] session=%s provider=%s action=fallback_text_only reason=invalid_prompt_media err=%q", s.rpc.owner, s.agent.providerID(), err)
					seq++
					sendPrompt(seq, fallback)
					continue
				}
				if mapped := s.setupError(err); llmtypes.IsCodingAgentAuthRequiredError(mapped) {
					return nil, mapped
				}
				log.Printf("[ACP_CLI] session=%s agent=%s action=failed reason=prompt_failed last_error=%q", s.rpc.owner, s.agent.ID, s.rpc.stderrLine())
				if s.outcome != nil {
					return nil, s.outcome.RPCFailure(label, sessionID, err)
				}
				return nil, err
			}
			if outcome != nil {
				if failure := outcome(label, result.StopReason); failure != nil {
					// A failure the conversation can carry on from is resent into the same turn (up to maxResumableRetries)
					// with a NativeRetry indicator so transient 404/400 hiccups recover cleanly without failing the turn.
					var resumable ResumableFailure
					if errors.As(failure, &resumable) && resumable.ResumeWith() != "" && s.steersWithPrompt && resumed < maxResumableRetries {
						endRetry(false)
						resumed++
						retry = &llmtypes.NativeRetry{
							Provider:        s.agent.providerID(),
							NativeSessionID: sessionID,
							Phase:           "start",
							Attempt:         resumed,
							Error:           failure.Error(),
						}
						turnEmit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeNativeRetry, NativeRetry: retry})
						endBlock(blockFinished)
						if splitAfterReply {
							splitAfterReply = false
							answering = pendingAnswering
							pendingAnswering = ""
						}
						answered = false
						lastProgress = time.Now()
						steeredUsage = addUsage(steeredUsage, promptUsage(result))
						seq++
						sendPrompt(seq, map[string]any{"sessionId": sessionID, "prompt": []any{map[string]any{"type": "text", "text": resumable.ResumeWith()}}})
						log.Printf("[ACP_CLI] session=%s agent=%s action=resent reason=resumable_failure attempt=%d/%d prompt=%d err=%q", s.rpc.owner, s.agent.ID, resumed, maxResumableRetries, seq, failure.Error())
						continue
					}
					return nil, failure
				}
			}
			if failure := s.stopFailure(result.StopReason); failure != nil {
				return nil, failure
			}
			usage := addUsage(steeredUsage, promptUsage(result))
			if canHold {
				// The prompt has ended; the agent's work may not have (T3 Code #38916).
				if reason := holdReason(); reason != "" {
					settled, replyOpen = true, false
					settledText, settledUsage = text.String(), usage
					endBlock(true)
					if splitAfterReply {
						splitAfterReply = false
						answering = pendingAnswering
						pendingAnswering = ""
					}
					log.Printf("[ACP_CLI] session=%s agent=%s action=held reason=%s", s.rpc.owner, s.agent.ID, reason)
					if holdTick == nil {
						ticker := time.NewTicker(holdCheckEvery)
						defer ticker.Stop()
						holdTick = ticker.C
					}
					continue
				}
			}
			if !answered && len(tools) == 0 {
				return nil, fmt.Errorf("%s returned no answer (stop reason: %s)", s.agent.Label, result.StopReason)
			}
			return s.response(finishAnswer(text.String()), usage), nil
		case <-ctx.Done():
			if !cancelled {
				cancelled = true
				params := map[string]any{"sessionId": sessionID}
				if len(s.agent.CancelMeta) > 0 {
					params["_meta"] = s.agent.CancelMeta
				}
				_ = s.rpc.notify("session/cancel", params)
				questions.Close() // Pending permission requests are answered "cancelled".
				if settled {
					// Stop on a held turn: no prompt is left to answer; session/cancel ends agy's running commands,
					// and the process stays for the next message (T3 Code #38916).
					return nil, context.Canceled
				}
				if reporter, ok := s.outcome.(StallReporter); ok {
					// What the agent's own record shows at the stop, kept in our log: a hung turn leaves no other trace.
					log.Printf("[ACP_CLI] session=%s agent=%s action=cancel_requested record=%q", s.rpc.owner, s.agent.ID, reporter.DescribeRecord(sessionID))
				}
				// The kill is for this turn only: once the turn has ended (the agent answered the cancel), a later turn
				// on the same process must not be killed by it.
				turnOver := make(chan struct{})
				defer close(turnOver)
				go func() {
					select {
					case <-time.After(cancelWait):
						log.Printf("[ACP_CLI] session=%s agent=%s action=killed reason=cancel_timeout", s.rpc.owner, s.agent.ID)
						s.rpc.finish(errors.New("agent did not stop in time"))
					case <-s.rpc.done:
					case <-turnOver:
					}
				}()
			}
			ctx = context.Background()
		case <-s.rpc.done:
			if cancelled {
				return nil, context.Canceled
			}
			return nil, s.rpc.failure()
		}
	}
}

func (s *session) handleUpdate(u sessionUpdate, meta map[string]any, tools map[string]*toolCall, text *strings.Builder, emit func(llmtypes.StreamChunk)) {
	s.handleUpdateWithImages(u, meta, tools, text, nil, nil, emit)
}

func (s *session) handleUpdateWithImages(u sessionUpdate, meta map[string]any, tools map[string]*toolCall, text *strings.Builder, genImages *generatedImagePromoter, planArtifacts *planArtifactTracker, emit func(llmtypes.StreamChunk)) bool {
	switch u.Kind {
	case "agent_message_chunk", "agent_thought_chunk":
		var content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(u.Content, &content) != nil || content.Type != "text" || content.Text == "" {
			return false
		}
		kind := llmtypes.StreamChunkTypeContent
		outText := content.Text
		if u.Kind == "agent_thought_chunk" {
			kind = llmtypes.StreamChunkTypeReasoning
		} else {
			if isAgyWarningBanner(s.agent.ID, outText) {
				log.Printf("[ACP_CLI] session=%s agent=%s action=suppressed_warning text=%q", s.rpc.owner, s.agent.ID, strings.TrimSpace(outText))
				return false
			}
			if genImages != nil {
				outText = genImages.filterStreamChunk(outText)
				if outText == "" {
					return false
				}
			}
			text.WriteString(outText)
		}
		chunkMeta := map[string]any{llmtypes.ContentDeltaMetadataKey: true}
		for k, v := range meta {
			chunkMeta[k] = v
		}
		emit(llmtypes.StreamChunk{Type: kind, Content: outText, Metadata: chunkMeta})
		return true
	case "tool_call", "tool_call_update":
		t := tools[u.ToolCallID]
		if t == nil && s.agent.StepsTool != "" && u.Title == "Run "+s.agent.StepsTool && (u.ToolKind == "" || u.ToolKind == "other") {
			t = &toolCall{started: time.Now(), steps: true}
			tools[u.ToolCallID] = t
		}
		if t != nil && t.steps {
			if plan, ok := stepsPlan(u.RawInput); ok {
				plan.Provider, plan.PlanID = s.agent.providerID(), s.currentSessionID()
				emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeCodingAgentPlan, CodingAgentPlan: plan, Metadata: meta})
			}
			return true
		}
		if t == nil {
			now := time.Now()
			t = &toolCall{started: now, lastUpdate: now}
			tools[u.ToolCallID] = t
		} else {
			t.lastUpdate = time.Now()
		}
		if u.Title != "" {
			t.name = u.Title
		} else if t.name == "" && u.ToolKind != "" {
			t.name = u.ToolKind
		}
		if u.ToolKind != "" {
			t.kind = u.ToolKind
		}
		if len(u.RawInput) > 0 && string(u.RawInput) != "{}" && string(u.RawInput) != "null" {
			t.args = string(u.RawInput)
			t.raw = u.RawInput
		}
		if !t.open {
			t.open = true
			if t.args == "" {
				t.args = "{}"
			}
			emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeToolCallStart, ToolCallID: u.ToolCallID, ToolName: t.name, ToolArgs: t.args, Metadata: meta})
		}
		if summary := toolContentText(u.Content); summary != "" {
			t.result = summary
		} else if len(u.RawOutput) > 0 && string(u.RawOutput) != "null" {
			t.result = string(u.RawOutput)
		}
		if !t.ended && (u.Status == "completed" || u.Status == "failed") {
			t.ended = true
			if genImages != nil && u.Status == "completed" {
				genImages.sync(t.result)
			}
			if planArtifacts != nil && u.Status == "completed" {
				planArtifacts.observeToolCompleted(t.kind, t.raw)
			}
			emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeToolCallEnd, ToolCallID: u.ToolCallID, ToolName: t.name, ToolArgs: t.args, ToolResult: t.result, ToolDuration: time.Since(t.started), Metadata: meta})
		}
	case "plan":
		raw, _ := json.Marshal(map[string]json.RawMessage{"entries": u.Entries})
		if plan, ok := llmtypes.ParseCodingAgentPlan(raw, "entries"); ok {
			plan.Provider, plan.PlanID = s.agent.providerID(), s.currentSessionID()
			emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeCodingAgentPlan, CodingAgentPlan: plan, Metadata: meta})
		}
	case "usage_update":
		if u.Used == nil || *u.Used < 0 {
			return true
		}
		s.mu.Lock()
		status := &llmtypes.StatusLine{Provider: s.agent.providerID(), Model: s.handleModel(), Metadata: map[string]interface{}{"acp_agent": s.agent.ID, s.agent.metaKey("session_id"): s.sessionID}}
		s.mu.Unlock()
		size := 0
		if u.Size != nil && *u.Size > 0 {
			size = *u.Size
		}
		status.SetContextUsage(*u.Used, size)
		if *u.Used == 0 {
			status.Metadata[llmtypes.ContextUsedTokensMetaKey] = 0
			if size > 0 {
				status.Metadata[llmtypes.ContextWindowTokensMetaKey] = size
			}
		}
		s.mu.Lock()
		s.status = status
		s.mu.Unlock()
		emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeStatusLine, StatusLine: status, Metadata: meta})
	case "config_option_update":
		if u.ConfigOptions != nil {
			s.mu.Lock()
			s.options = u.ConfigOptions
			s.mu.Unlock()
		}
	default:
		// user_message_chunk, available_commands_update, current_mode_update,
		// session_info_update and agent extensions carry nothing for the turn.
	}
	return true
}

// toolContentText summarizes a tool call's content blocks: text as is, a
// diff as its path and changed line counts, a terminal by its id.
// stepsPlan reads a checklist tool's input ({"steps":[{"title","status"}]}, status pending, in_progress or done) as
// the task list. Anything else leaves the last list in place.
func stepsPlan(raw json.RawMessage) (*llmtypes.CodingAgentPlan, bool) {
	var input struct {
		Steps []struct {
			Title  string `json:"title"`
			Status string `json:"status"`
		} `json:"steps"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &input) != nil || input.Steps == nil {
		return nil, false
	}
	entries := make([]map[string]string, 0, len(input.Steps))
	for _, step := range input.Steps {
		status := step.Status
		switch status {
		case "done":
			status = "completed"
		case "":
			status = "pending"
		}
		entries = append(entries, map[string]string{"content": step.Title, "status": status})
	}
	body, _ := json.Marshal(map[string]any{"entries": entries})
	return llmtypes.ParseCodingAgentPlan(body, "entries")
}

func toolContentText(raw json.RawMessage) string {
	var blocks []struct {
		Type    string `json:"type"`
		Content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Path       string  `json:"path"`
		OldText    *string `json:"oldText"`
		NewText    string  `json:"newText"`
		TerminalID string  `json:"terminalId"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var out []string
	for _, b := range blocks {
		switch b.Type {
		case "content":
			if b.Content.Text != "" {
				out = append(out, b.Content.Text)
			}
		case "diff":
			old := ""
			if b.OldText != nil {
				old = *b.OldText
			}
			verb := "edited"
			if b.OldText == nil {
				verb = "created"
			}
			out = append(out, fmt.Sprintf("%s %s (+%d -%d lines)", verb, b.Path, lineCount(b.NewText), lineCount(old)))
		case "terminal":
			out = append(out, "terminal "+b.TerminalID)
		}
	}
	return strings.Join(out, "\n")
}

func lineCount(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(strings.TrimSuffix(s, "\n"), "\n") + 1
}

// stopFailure maps a stop reason that is not a finished answer to a clear error.
func (s *session) stopFailure(reason string) error {
	switch reason {
	case "", "end_turn":
		return nil
	case "max_tokens", "max_turn_requests":
		return &llmerrors.Error{Provider: s.agent.providerID(), Model: s.agent.ID, Kind: llmerrors.KindInvalidRequest,
			Err: fmt.Errorf("%s stopped this turn: it reached its output or step limit.", s.agent.Label)}
	case "refusal":
		return &llmerrors.Error{Provider: s.agent.providerID(), Model: s.agent.ID, Kind: llmerrors.KindUnknown,
			Err: fmt.Errorf("%s refused to continue this turn.", s.agent.Label)}
	default:
		log.Printf("[ACP_CLI] session=%s agent=%s action=unknown_stop_reason reason=%s", s.rpc.owner, s.agent.ID, reason)
		return nil
	}
}

func (s *session) response(text string, usage *llmtypes.Usage) *llmtypes.ContentResponse {
	s.mu.Lock()
	sessionID, model, status := s.sessionID, s.handleModel(), s.status
	s.mu.Unlock()
	gi := &llmtypes.GenerationInfo{Additional: map[string]interface{}{"provider": s.agent.providerID(), "acp_agent": s.agent.ID, s.agent.metaKey("session_id"): sessionID}}
	for k, v := range s.agent.ResponseMeta {
		gi.Additional[k] = v
	}
	if reader, ok := s.outcome.(ExecutedModelReader); ok && sessionID != "" {
		if executed := strings.TrimSpace(reader.ExecutedModel(sessionID)); executed != "" {
			gi.Additional["cost_model_id"] = executed
			gi.Additional[s.agent.metaKey("executed_model")] = executed
		}
	}
	if usage != nil {
		prompt := usage.InputTokens
		gi.PromptTokens, gi.CompletionTokens, gi.TotalTokens = &prompt, &usage.OutputTokens, &usage.TotalTokens
		gi.CachedContentTokens = usage.CacheTokens
		gi.ReasoningTokens = usage.ReasoningTokens
		// ACP leaves open whether inputTokens counts cached input. agy reports
		// fresh input apart from cache (its total is input + output + cache);
		// pricing would otherwise subtract the cache again and bill fresh
		// input as nothing. The total tells the two shapes apart.
		if inclusive, known := promptIncludesCache(usage); known {
			gi.Additional["prompt_tokens_include_cache"] = inclusive
		}
	}
	if status != nil {
		for _, key := range []string{llmtypes.ContextUsedTokensMetaKey, llmtypes.ContextWindowTokensMetaKey} {
			if value, ok := status.Metadata[key]; ok {
				gi.Additional[key] = value
			}
		}
	}
	llmtypes.AttachCodingProviderSessionHandle(gi, llmtypes.CodingProviderSessionHandle{
		Provider: s.agent.providerID(), Transport: llmtypes.CodingProviderTransportACP, NativeSessionID: sessionID,
		WorkingDir: s.workdir, Model: model, Status: llmtypes.CodingProviderSessionStatusIdle,
	})
	return &llmtypes.ContentResponse{Choices: []*llmtypes.ContentChoice{{Content: text, StopReason: "stop", GenerationInfo: gi}}, Usage: usage}
}

// promptIncludesCache reports whether usage.InputTokens already counts cached
// input; known is false when the turn read nothing from cache.
func promptIncludesCache(usage *llmtypes.Usage) (inclusive, known bool) {
	if usage == nil || usage.CacheTokens == nil || *usage.CacheTokens <= 0 {
		return false, false
	}
	return usage.TotalTokens < usage.InputTokens+usage.OutputTokens+*usage.CacheTokens, true
}
