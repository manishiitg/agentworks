package codexcli

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/internal/nativeinput"
)

// codexSteerFollowupWait is how long a finished turn waits for Codex to start
// the next turn for a steer the finished turn did not consume.
var codexSteerFollowupWait = 3 * time.Second

func (c *CodexCLIAdapter) consumeAppTurn(ctx context.Context, s *codexAppSession, r *codexRPC, thread, turn string, emit func(llmtypes.StreamChunk)) (response *llmtypes.ContentResponse, err error) {
	var questions nativeinput.Requests
	defer questions.Close()
	var fileChanges codexFileChanges
	imagePromoter := newCodexGeneratedImagePromoter(ctx, s.owner, thread, turn)
	completed := false
	defer func() {
		if err != nil || !completed || response == nil {
			return
		}
		if codexGoalActive(s) {
			llmtypes.NextPromptFor(ctx, "codex-cli", s.owner).Finish(llmtypes.NextPromptResult{Reason: "native_goal_running"})
			return
		}
		s.mu.Lock()
		nativeTurn := s.turnID
		s.mu.Unlock()
		sampleCodexNextPrompt(ctx, s, r, thread, nativeTurn)
	}()
	// Protocol/read errors must not leave an unobserved native turn running.
	defer func() {
		if err != nil && !completed {
			r.close()
		}
	}()
	var final string
	var usage, baseline codexAppUsage
	baselineSet := false
	// Compaction counters belong to this native item, not cumulative billing.
	var compact *llmtypes.ContextCompaction
	lastContext := 0
	s.mu.Lock()
	if s.status != nil {
		lastContext, _ = s.status.Metadata[llmtypes.ContextUsedTokensMetaKey].(int)
	}
	s.mu.Unlock()
	toolStarts := map[string]time.Time{}
	streamed := map[string]bool{}
	seenUserItems := map[string]bool{}
	retryDetails := ""
	blocksStarted := map[string]bool{}
	blocksCompleted := map[string]bool{}
	blockID := func(id string) string {
		if id == "" {
			return ""
		}
		return "codex:" + thread + ":" + turn + ":" + id
	}
	startBlock := func(id string) {
		id = blockID(id)
		if id == "" || blocksStarted[id] {
			return
		}
		blocksStarted[id] = true
		emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeAssistantBlock, Metadata: map[string]any{llmtypes.AssistantBlockIDMetadataKey: id, llmtypes.AssistantBlockPhaseMetadataKey: "start"}})
	}
	lastContentItem := ""
	trailingNewlines := 0
	emitContent := func(id, text string, metadata map[string]any) {
		if text == "" {
			return
		}
		metadata[llmtypes.ContentDeltaMetadataKey] = true
		metadata["codex_item_id"] = id
		startBlock(id)
		metadata[llmtypes.AssistantBlockIDMetadataKey] = blockID(id)
		// Native messages are separate paragraphs. Token deltas within one
		// message must stay byte-exact (PLAT-872-19 agentic streaming failure).
		if lastContentItem != "" && lastContentItem != id && trailingNewlines < 2 {
			emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeContent, Content: strings.Repeat("\n", 2-trailingNewlines), Metadata: metadata})
		}
		lastContentItem = id
		streamed[id] = true
		emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeContent, Content: text, Metadata: metadata})
		for _, ch := range text {
			if ch == '\n' {
				trailingNewlines++
			} else {
				trailingNewlines = 0
			}
		}
	}
	// A steer Codex accepted after the turn's last model step is not lost: it
	// runs as the next turn on the same thread. Keep this call (and so the
	// session's turn id, Stop and queue) on that turn until it ends.
	var followupC <-chan time.Time
	waitingForGoal := false
	var finishedResponse *llmtypes.ContentResponse
	// Replies of the turns already finished in this call; the returned text keeps them all.
	var carried string
	joined := func() string {
		if carried == "" {
			return final
		}
		if final == "" {
			return carried
		}
		return carried + "\n\n" + final
	}
	s.mu.Lock()
	if s.goalStateChanged == nil {
		s.goalStateChanged = make(chan struct{}, 1)
	}
	goalStateChanged := s.goalStateChanged
	s.mu.Unlock()
	for _, kept := range r.takeStartupNotices() {
		rows, _ := codexStartupNoticeRows(kept, thread, map[string]any{"codex_thread_id": thread, "codex_turn_id": turn})
		for _, chunk := range rows {
			emit(chunk)
		}
	}

	for {
		select {
		case <-goalStateChanged:
			// A confirmed control RPC may race ahead of (or after) its native
			// notification. Once the turn ended, observe that pause immediately.
			if waitingForGoal && !codexGoalActive(s) {
				s.mu.Lock()
				status := "cleared"
				if s.goal != nil {
					status = s.goal.Status
				}
				s.mu.Unlock()
				log.Printf("[AGENT_GOAL] session=%s native=%s action=done status=%s reason=confirmed_control_observed", s.owner, thread, status)
				completed = true
				return codexAppResponse(s, joined(), usage), nil
			}

		case <-followupC:
			if waitingForGoal {
				pauseCtx, pauseCancel := context.WithTimeout(ctx, 10*time.Second)
				_, pauseErr := setCodexGoalStatus(pauseCtx, s, r, thread, "paused", emit, "native_continuation_not_started")
				pauseCancel()
				if pauseErr != nil {
					return nil, pauseErr
				}
				// A native turn can start while the pause RPC is in flight.
				// End this process before releasing ownership; the paused
				// native thread can reopen normally on the next input.
				r.close()
				log.Printf("[AGENT_GOAL] session=%s native=%s action=done status=paused reason=native_gap_process_closed", s.owner, thread)
				completed = true
				return codexAppResponse(s, joined(), usage), nil
			}
			completed = true
			if c.logger != nil {
				c.logger.Infof("codex app-server steered input: no follow-up turn within %s thread=%s turn=%s", codexSteerFollowupWait, thread, turn)
			}
			return finishedResponse, nil
		case <-ctx.Done():
			// Do not let cancellation leave an unobserved turn executing. The persisted
			// native thread can be resumed even when the process needs termination.
			cancelCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if codexGoalActive(s) {
				_, _ = setCodexGoalStatus(cancelCtx, s, r, thread, "paused", emit, "turn_canceled")
			}
			_ = r.call(cancelCtx, "turn/interrupt", map[string]any{"threadId": thread, "turnId": turn}, nil)
			cancel()
			r.close()
			return nil, ctx.Err()
		case <-r.done:
			return nil, r.failure()
		case msg := <-r.events:
			if len(msg.ID) > 0 {
				questions.Start(ctx, string(msg.ID), func(questionCtx context.Context) {
					result, requestErr := codexNativeQuestion(questionCtx, msg.Method, msg.Params, thread, turn, &fileChanges)
					reply := map[string]any{"id": msg.ID, "result": result}
					if requestErr != nil {
						delete(reply, "result")
						reply["error"] = map[string]any{"code": -32602, "message": requestErr.Error()}
					}
					if questionCtx.Err() == nil {
						if err := r.write(reply); err != nil {
							r.finish(err)
						}
					}
				})
				continue
			}
			if msg.Method == "serverRequest/resolved" {
				var resolved struct {
					ThreadID  string          `json:"threadId"`
					RequestID json.RawMessage `json:"requestId"`
				}
				if json.Unmarshal(msg.Params, &resolved) == nil && resolved.ThreadID == thread {
					questions.Cancel(string(resolved.RequestID))
				}
				continue
			}

			if handled, goalErr := handleCodexGoalNotification(s, msg.Method, msg.Params, thread, emit); handled {
				if goalErr != nil {
					return nil, goalErr
				}
				if waitingForGoal && !codexGoalActive(s) {
					completed = true
					return codexAppResponse(s, joined(), usage), nil
				}
				continue
			}

			if msg.Method == "account/rateLimits/updated" {
				var payload struct {
					RateLimits json.RawMessage `json:"rateLimits"`
				}
				if json.Unmarshal(msg.Params, &payload) == nil {
					s.mu.Lock()
					s.rateLimits = codexAppRateLimits(payload.RateLimits)
					// Account updates can arrive without another token event. Emit
					// immediately, retaining context/tokens and cloning the metadata
					// so later updates cannot mutate an already delivered snapshot.
					status := &llmtypes.StatusLine{Provider: "codex-cli", Model: s.model}
					if s.status != nil {
						*status = *s.status
					}
					status.Metadata = map[string]any{}
					if s.status != nil {
						for key, value := range s.status.Metadata {
							status.Metadata[key] = value
						}
					}
					windows := codexStructuredRateLimitWindows(s.rateLimits)
					status.SetRateLimitWindows(windows)
					s.status = status
					s.mu.Unlock()
					if len(windows) > 0 {
						emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeStatusLine, StatusLine: status})
					}
				}
				continue
			}
			var event codexAppEvent
			if err := json.Unmarshal(msg.Params, &event); err != nil {
				return nil, fmt.Errorf("decode codex %s: %w", msg.Method, err)
			}
			if c.logger != nil && (msg.Method == "turn/started" || msg.Method == "turn/completed") {
				c.logger.Debugf("codex app-server event method=%s thread=%s turn=%s nested_turn=%s", msg.Method, event.ThreadID, event.TurnID, event.Turn.ID)
			}
			// #4602: a failed MCP server start, a Codex warning and a config
			// or deprecation notice name no turn (often no thread); a hook run
			// may name no turn.
			if rows, handled := codexStartupNoticeRows(msg, thread, map[string]any{"codex_thread_id": thread, "codex_turn_id": turn}); handled {
				for _, chunk := range rows {
					emit(chunk)
				}
				continue
			}
			if event.ThreadID != thread {
				continue
			}
			if msg.Method == "guardianWarning" {
				var warning struct {
					Message string `json:"message"`
				}
				if json.Unmarshal(msg.Params, &warning) == nil {
					for _, chunk := range codexGuardianRow(warning.Message, map[string]any{"codex_thread_id": thread, "codex_turn_id": turn}) {
						emit(chunk)
					}
				}
				continue
			}
			if msg.Method == "model/rerouted" {
				for _, chunk := range codexRerouteRow(msg.Params, turn, map[string]any{"codex_thread_id": thread, "codex_turn_id": turn}) {
					emit(chunk)
				}
				continue
			}
			if msg.Method == "hook/completed" {
				if event.TurnID == "" || event.TurnID == turn {
					for _, chunk := range codexHookRow(msg.Params, map[string]any{"codex_thread_id": thread, "codex_turn_id": turn}) {
						emit(chunk)
					}
				}
				continue
			}
			// #3131: command items and output deltas of any turn of this
			// thread feed the command's live output; deltas need nothing else.
			if observeCodexCommandEvent(s, r, msg.Method, msg.Params) && msg.Method == "item/commandExecution/outputDelta" {
				continue
			}
			if followupC != nil && msg.Method == "turn/started" {
				next := event.Turn.ID
				if next == "" {
					next = event.TurnID
				}
				if next != "" && next != turn {
					if waitingForGoal {
						log.Printf("[AGENT_GOAL] session=%s native=%s turn=%s action=started status=active reason=native_continuation", s.owner, thread, next)
					}
					carried = joined()
					compact = nil
					turn, followupC, finishedResponse, final = next, nil, nil, ""
					imagePromoter.resetForNextTurn(next)
					waitingForGoal = false
					s.mu.Lock()
					if s.turnID != next {
						s.promptEpoch++
					}
					s.turnID = next
					s.turnEnded = false
					s.mu.Unlock()
					emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypePromptAccepted, Metadata: map[string]any{"codex_thread_id": thread, "codex_turn_id": next}})
					if c.logger != nil {
						c.logger.Infof("codex app-server steered input runs as its own turn thread=%s turn=%s", thread, next)
					}
					continue
				}
			}
			if msg.Method == "turn/completed" {
				event.TurnID = event.Turn.ID
			}
			if event.TurnID != turn {
				if msg.Method == "turn/completed" && c.logger != nil {
					c.logger.Infof("[CODEX_TURN] owner=%s thread=%s turn=%s event_turn=%s action=ignored reason=other_turn", s.owner, thread, turn, event.TurnID)
				}
				continue
			}
			llmtypes.AgentTurnStage(s.owner, "codex-cli", "cli_output")
			if msg.Method == "item/agentMessage/delta" || msg.Method == "item/reasoning/summaryTextDelta" || msg.Method == "item/reasoning/textDelta" {
				llmtypes.AgentTurnStage(s.owner, "codex-cli", "first_delta")
			}
			metadata := map[string]any{"codex_thread_id": thread, "codex_turn_id": turn, "codex_stream_source": "app-server"}
			switch msg.Method {
			case "turn/plan/updated":
				if plan, ok := llmtypes.ParseCodingAgentPlan(msg.Params, "plan"); ok {
					plan.Provider, plan.NativeTurnID, plan.PlanID = "codex-cli", turn, thread+":"+turn
					emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeCodingAgentPlan, CodingAgentPlan: plan, Metadata: metadata})
				}
			case "item/agentMessage/delta":
				if filtered := imagePromoter.filterStreamChunk(event.ItemID, event.Delta); filtered != "" {
					emitContent(event.ItemID, filtered, metadata)
				}
			case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
				emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeReasoning, Content: event.Delta, Metadata: metadata})
			case "thread/tokenUsage/updated":
				current := event.TokenUsage.Total
				// Codex reports the installed compacted context as zero-input last usage
				// with totalTokens carrying the new context size (same as rollout reader).
				if compact != nil && compact.TokensAfter == 0 && event.TokenUsage.Last.Input == 0 && event.TokenUsage.Last.Total > 0 {
					compact.TokensAfter = event.TokenUsage.Last.Total
					if compact.Phase == llmtypes.ContextCompactionPhaseEnd {
						emit(llmtypes.ContextCompactionChunk(*compact))
					}
				}
				if event.TokenUsage.Last.Total > 0 {
					lastContext = event.TokenUsage.Last.Total
				}
				if !baselineSet {
					baseline = codexAppUsage{Input: current.Input - event.TokenUsage.Last.Input, Cached: current.Cached - event.TokenUsage.Last.Cached, CacheWrite: current.CacheWrite - event.TokenUsage.Last.CacheWrite, Output: current.Output - event.TokenUsage.Last.Output, Reasoning: current.Reasoning - event.TokenUsage.Last.Reasoning, Total: current.Total - event.TokenUsage.Last.Total}
					baselineSet = true
				}
				usage = codexAppUsage{Input: current.Input - baseline.Input, Cached: current.Cached - baseline.Cached, CacheWrite: current.CacheWrite - baseline.CacheWrite, Output: current.Output - baseline.Output, Reasoning: current.Reasoning - baseline.Reasoning, Total: current.Total - baseline.Total}
				s.mu.Lock()
				status := &llmtypes.StatusLine{Provider: "codex-cli", Model: s.model, InputTokens: usage.Input - usage.Cached, OutputTokens: usage.Output, CacheReadInputTokens: usage.Cached, CacheCreationInputTokens: usage.CacheWrite, TotalInputTokens: current.Input, TotalOutputTokens: current.Output, Metadata: metadata}
				if event.TokenUsage.Window > 0 {
					status.SetContextUsage(event.TokenUsage.Last.Total, event.TokenUsage.Window)
				}
				if windows := codexStructuredRateLimitWindows(s.rateLimits); len(windows) > 0 {
					status.Metadata[llmtypes.RateLimitWindowsMetaKey] = windows
				}
				s.status = status
				s.mu.Unlock()
				emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeStatusLine, StatusLine: status, Metadata: metadata})
			case "item/started", "item/completed":
				var item struct {
					ClientID string `json:"clientId"`
					ID       string `json:"id"`
					Type     string `json:"type"`
					Text     string `json:"text"`
					Phase    string `json:"phase"`
					Delivery string `json:"delivery"`
					// Questions of an async question (request_user_input_async): the agent asked and carried on.
					Questions []json.RawMessage `json:"questions"`
					Content   []struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"content"`
				}
				if err := json.Unmarshal(event.Item, &item); err != nil {
					return nil, err
				}
				if item.Type == "fileChange" && msg.Method == "item/started" {
					fileChanges.observe(event.Item)
				}
				if item.Type == "collabAgentToolCall" || item.Type == "subAgentActivity" {
					rememberCodexChild(s.owner, event.Item)
				}
				if item.Type == "contextCompaction" {
					phase := llmtypes.ContextCompactionPhaseStart
					outcome := ""
					if msg.Method == "item/completed" {
						phase = llmtypes.ContextCompactionPhaseEnd
						outcome = llmtypes.ContextCompactionOutcomeSuccess
						if !codexCompactionKeepsTurnContext(r) {
							s.instructions.Compacted()
						}
					}
					if compact == nil || compact.ID != item.ID || phase == llmtypes.ContextCompactionPhaseStart {
						compact = &llmtypes.ContextCompaction{Provider: "codex-cli", ID: item.ID, TokensBefore: lastContext}
					}
					compact.Phase, compact.Outcome = phase, outcome
					emit(llmtypes.ContextCompactionChunk(*compact))
				}
				if (item.Type == "agentMessage" || item.Type == "plan") && msg.Method == "item/started" {
					startBlock(item.ID)
				}
				if item.Type == "plan" && msg.Method == "item/completed" && strings.TrimSpace(item.Text) != "" {
					// /plan: Codex's plan mode returns its plan as this item, not in the agent message. It is marked as a
					// plan so the chat folds it to one line (#3711).
					planText := llmtypes.MarkNativePlan(item.Text)
					final = strings.TrimSpace(strings.TrimSpace(final) + "\n\n" + planText)
					if !streamed[item.ID] {
						emitContent(item.ID, planText, metadata)
					}
					if id := blockID(item.ID); id != "" && !blocksCompleted[id] {
						blocksCompleted[id] = true
						emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeAssistantBlock, Content: planText, Metadata: map[string]any{llmtypes.AssistantBlockIDMetadataKey: id, llmtypes.AssistantBlockPhaseMetadataKey: "end"}})
					}
				}
				if item.Type == "agentMessage" && msg.Method == "item/completed" {
					if leftover := imagePromoter.flushStream(item.ID); leftover != "" {
						emitContent(item.ID, leftover, metadata)
					}
					rewrittenText := imagePromoter.rewriteText(item.Text)
					if item.Phase == "final_answer" || item.Phase == "" {
						final = rewrittenText
					}
					// An async question is shown as its card the moment Codex asks, not only after the turn ends;
					// its text is the same question, so it is not repeated as a reply.
					card := false
					if item.Delivery == "async" && len(item.Questions) > 0 {
						asked, _ := json.Marshal(map[string]any{"questions": item.Questions})
						card = llmtypes.ShowNativeAsyncQuestion(ctx, llmtypes.NativeRecord{
							Provider: "codex-cli", SessionID: thread, TurnID: turn, ID: item.ID, Kind: "question", State: "requested",
							Name: "request_user_input_async", Text: string(asked), Timestamp: time.Now(),
						})
					}
					if !streamed[item.ID] && !card {
						emitContent(item.ID, rewrittenText, metadata)
					}
					id := blockID(item.ID)
					if id != "" && !blocksCompleted[id] {
						blocksCompleted[id] = true
						emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeAssistantBlock, Content: rewrittenText, Metadata: map[string]any{llmtypes.AssistantBlockIDMetadataKey: id, llmtypes.AssistantBlockPhaseMetadataKey: "end"}})
					}
				}
				if item.Type == "userMessage" && !seenUserItems[item.ID] {
					seenUserItems[item.ID] = true
					var texts []string
					for _, part := range item.Content {
						if part.Type == "text" {
							texts = append(texts, part.Text)
						}
					}
					text := strings.Join(texts, "\n")
					s.mu.Lock()
					for id, steered := range s.steers {
						if (item.ClientID != "" && id == item.ClientID) || (item.ClientID == "" && steered == text) {
							delete(s.steers, id)
							break
						}
					}
					for _, receipt := range s.receipts {
						if !receipt.confirmed && ((item.ClientID != "" && receipt.id == item.ClientID) || (item.ClientID == "" && receipt.text == text)) {
							receipt.confirmed = true
							close(receipt.durable)
							break
						}
					}
					s.mu.Unlock()
				}
				var promotedImage *codexPromotedImage
				if item.Type == "imageGeneration" && msg.Method == "item/completed" {
					promotedImage, _ = imagePromoter.handleCompletedItem(event.Item)
				}
				tool := codexAppToolItem(event.Item)
				if tool != nil {
					if promotedImage != nil && tool.Type == "image_generation" {
						tool.WorkspacePath = promotedImage.workspacePath
						tool.SavedPath = promotedImage.savedAbsPath
					}
					kind := llmtypes.StreamChunkTypeToolCallStart
					duration := time.Duration(0)
					if msg.Method == "item/started" {
						toolStarts[tool.ID] = time.Now()
					} else {
						kind = llmtypes.StreamChunkTypeToolCallEnd
						if started, ok := toolStarts[tool.ID]; ok {
							duration = time.Since(started)
							delete(toolStarts, tool.ID)
						}
					}
					emit(llmtypes.StreamChunk{Type: kind, Content: codexToolItemLabel(tool), ToolName: codexToolItemName(tool), ToolCallID: tool.ID, ToolArgs: codexToolItemArgs(tool), ToolResult: codexToolItemResult(tool), ToolDuration: duration, Metadata: metadata})
				}
			case "error":
				// Retried request errors carry Codex's fuller reason
				// (additionalDetails); the final failure often has only a status text.
				var notice struct {
					Error struct {
						Message string `json:"message"`
						Details string `json:"additionalDetails"`
					} `json:"error"`
				}
				if json.Unmarshal(msg.Params, &notice) == nil {
					if detail := strings.TrimSpace(notice.Error.Details); detail != "" {
						retryDetails = detail
					} else if detail := strings.TrimSpace(notice.Error.Message); detail != "" {
						retryDetails = detail
					}
				}
			case "turn/completed":
				s.mu.Lock()
				s.turnEnded = true
				s.mu.Unlock()
				// Commands still running now outlived their turn (#3131).
				s.commandTracker().detachTurn(turn)
				if event.Turn.Status == "completed" {
					final = imagePromoter.finalizeTurn(final, carried, func(extra string) {
						if extra == "" {
							return
						}
						imgID := "generated_images:" + turn
						emitContent(imgID, extra, metadata)
						if id := blockID(imgID); id != "" && !blocksCompleted[id] {
							blocksCompleted[id] = true
							emit(llmtypes.StreamChunk{
								Type:     llmtypes.StreamChunkTypeAssistantBlock,
								Content:  strings.TrimLeft(extra, "\n"),
								Metadata: map[string]any{llmtypes.AssistantBlockIDMetadataKey: id, llmtypes.AssistantBlockPhaseMetadataKey: "end"},
							})
						}
					})
				}
				if event.Turn.Status == "completed" && codexGoalActive(s) {
					finishedResponse = codexAppResponse(s, joined(), usage)
					followup := time.NewTimer(codexGoalFollowupWait)
					defer followup.Stop()
					followupC = followup.C
					waitingForGoal = true
					continue
				}
				if event.Turn.Status == "completed" {
					s.mu.Lock()
					steered := len(s.steers) > 0
					s.mu.Unlock()
					if steered && followupC == nil {
						finishedResponse = codexAppResponse(s, joined(), usage)
						followup := time.NewTimer(codexSteerFollowupWait)
						defer followup.Stop()
						followupC = followup.C
						continue
					}
				}
				completed = true
				switch event.Turn.Status {
				case "completed":
					return codexAppResponse(s, joined(), usage), nil
				case "interrupted":
					// Codex can take turn/start and be stopped before it records
					// the person's message; that message never reached it.
					if len(seenUserItems) == 0 {
						return nil, errCodexStoppedUnseen
					}
					return nil, context.Canceled
				default:
					failure := &CodexTurnError{Message: "Codex turn failed", Model: s.model, Version: r.version}
					if event.Turn.Error != nil {
						failure.Message = event.Turn.Error.Message
						failure.Info, failure.Status = codexAppErrorInfo(event.Turn.Error.Info)
						failure.Details = event.Turn.Error.Details
					}
					if failure.Details == "" {
						failure.Details = retryDetails
					}
					c.classifyCodexTurnError(ctx, r, s.owner, thread, turn, failure)
					return nil, failure
				}
			}
		}
	}
}

// Normalize protocol camelCase into the existing semantic tool representation.
func codexAppToolItem(raw json.RawMessage) *codexExecItem {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	var kind string
	_ = json.Unmarshal(fields["type"], &kind)
	// Codex 0.170+ reports a spawned helper as a subAgentActivity item; its
	// start is the spawn step (the helper's own chat opens from it, #3132).
	if kind == "subAgentActivity" {
		var activity struct {
			Kind     string `json:"kind"`
			ThreadID string `json:"agentThreadId"`
		}
		if json.Unmarshal(raw, &activity) != nil || activity.Kind != "started" || activity.ThreadID == "" {
			return nil
		}
		kind = "collabAgentToolCall"
		fields["tool"], _ = json.Marshal("spawnAgent")
		fields["receiverThreadIds"], _ = json.Marshal([]string{activity.ThreadID})
		if _, ok := fields["status"]; !ok {
			fields["status"], _ = json.Marshal("completed")
		}
	}
	types := map[string]string{"commandExecution": "command_execution", "mcpToolCall": "mcp_tool_call", "webSearch": "web_search", "fileChange": "file_change", "collabAgentToolCall": "collab_tool_call", "imageGeneration": "image_generation"}
	converted, ok := types[kind]
	if !ok {
		return nil
	}
	if kind == "imageGeneration" {
		// Never stream raw base64 image bytes in ToolResult chunks.
		delete(fields, "result")
	}
	fields["type"], _ = json.Marshal(converted)
	for camel, snake := range map[string]string{"aggregatedOutput": "aggregated_output", "exitCode": "exit_code", "receiverThreadIds": "receiver_thread_ids", "senderThreadId": "sender_thread_id", "agentPath": "agent_path", "agentsStates": "agents_states", "revisedPrompt": "revised_prompt", "savedPath": "saved_path"} {
		if v, ok := fields[camel]; ok {
			fields[snake] = v
		}
	}
	data, _ := json.Marshal(fields)
	var item codexExecItem
	if json.Unmarshal(data, &item) != nil {
		return nil
	}
	return &item
}

func awaitCodexAppInputDurable(ctx context.Context, owner, message string, timeout time.Duration) (CodexDurableAck, error) {
	s := codexAppSessionForOwner(owner)
	if s == nil {
		return CodexDurableAck{}, fmt.Errorf("no Codex app-server session")
	}
	s.mu.Lock()
	var receipt *codexAppReceipt
	for i, v := range s.receipts {
		if v.text == message {
			receipt = v
			_ = i
			break
		}
	}
	r := s.rpc
	thread := s.threadID
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for i, v := range s.receipts {
			if v == receipt {
				s.receipts = append(s.receipts[:i], s.receipts[i+1:]...)
				break
			}
		}
	}()
	if receipt == nil {
		return CodexDurableAck{}, fmt.Errorf("no Codex app-server send receipt")
	}
	if timeout <= 0 {
		timeout = codexDurableAckBudget()
	}
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case <-receipt.durable:
		return CodexDurableAck{Outcome: CodexDurableAckConfirmed, Latency: time.Since(receipt.accepted), ProofPath: "app-server/thread/" + thread, RowTimestamp: receipt.accepted}, nil
	case <-wait.Done():
		return CodexDurableAck{Outcome: CodexDurableAckUnflushed, Latency: time.Since(receipt.accepted)}, wait.Err()
	case <-r.done:
		return CodexDurableAck{}, r.failure()
	}
}

func codexAppRateLimits(raw json.RawMessage) *codexRateLimits {
	var v struct {
		Primary, Secondary *struct {
			UsedPercent   float64 `json:"usedPercent"`
			WindowMinutes int     `json:"windowDurationMins"`
			ResetsAt      int64   `json:"resetsAt"`
		}
		PlanType string `json:"planType"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	r := &codexRateLimits{PlanType: v.PlanType}
	if v.Primary != nil {
		r.Primary = &codexRateLimitWindow{UsedPercent: v.Primary.UsedPercent, WindowMinutes: v.Primary.WindowMinutes, ResetsAt: v.Primary.ResetsAt}
	}
	if v.Secondary != nil {
		r.Secondary = &codexRateLimitWindow{UsedPercent: v.Secondary.UsedPercent, WindowMinutes: v.Secondary.WindowMinutes, ResetsAt: v.Secondary.ResetsAt}
	}
	return r
}

// compactAppThread runs Codex's own compaction on the resumed thread (idle
// compaction, PLAT-872): thread/compact/start starts it as a native turn, which
// is then followed like any turn (its contextCompaction item, token usage and
// turn/completed). No person message is sent.
func (c *CodexCLIAdapter) compactAppThread(ctx context.Context, s *codexAppSession, r *codexRPC, thread string, emit func(llmtypes.StreamChunk)) (*llmtypes.ContentResponse, error) {
	s.mu.Lock()
	s.compacting = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.compacting = false; s.mu.Unlock() }()
	r.attachEvents()
	if err := r.call(ctx, "thread/compact/start", map[string]any{"threadId": thread}, nil); err != nil {
		r.close()
		return nil, err
	}
	turn := ""
	for turn == "" {
		select {
		case <-ctx.Done():
			r.close()
			return nil, ctx.Err()
		case <-r.done:
			return nil, r.failure()
		case msg := <-r.events:
			if msg.Method != "turn/started" {
				continue
			}
			var event codexAppEvent
			if json.Unmarshal(msg.Params, &event) != nil || event.ThreadID != thread {
				continue
			}
			turn = event.Turn.ID
			if turn == "" {
				turn = event.TurnID
			}
		}
	}
	s.mu.Lock()
	if s.turnID != turn {
		s.promptEpoch++
	}
	s.turnID = turn
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.turnID = ""; s.mu.Unlock() }()
	if c.logger != nil {
		c.logger.Infof("codex app-server idle compaction started thread=%s turn=%s", thread, turn)
	}
	compacted := false
	var before, after int
	resp, err := c.consumeAppTurn(ctx, s, r, thread, turn, func(chunk llmtypes.StreamChunk) {
		if chunk.Type == llmtypes.StreamChunkTypeContextCompaction && chunk.ContextCompaction != nil {
			compaction := *chunk.ContextCompaction
			compaction.Trigger = "idle"
			chunk.ContextCompaction = &compaction
			if compaction.Phase == llmtypes.ContextCompactionPhaseEnd {
				compacted = true
				before, after = compaction.TokensBefore, compaction.TokensAfter
			}
		}
		emit(chunk)
	})
	if err != nil {
		return nil, err
	}
	result := llmtypes.IdleCompactResult{Compacted: compacted, TokensBefore: before, TokensAfter: after, Reason: llmtypes.IdleCompactReasonCompacted}
	if !compacted {
		result.Reason = llmtypes.IdleCompactReasonNothing
	}
	if len(resp.Choices) > 0 && resp.Choices[0].GenerationInfo != nil {
		info := resp.Choices[0].GenerationInfo
		result.CacheReadTokens, _ = info.Additional["cache_read_input_tokens"].(int)
		result.CacheWriteTokens, _ = info.Additional["cache_creation_input_tokens"].(int)
		llmtypes.AttachIdleCompactResult(info, result)
	}
	return resp, nil
}
