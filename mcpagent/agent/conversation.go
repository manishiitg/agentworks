// conversation.go
//
// This file contains the synchronous conversation logic for the Agent, including Ask, AskWithHistory, and generateContentWithRetry.
// These functions handle multi-turn LLM conversations, tool call execution, and error handling.
//
// Exported:
//   - Ask
//   - AskWithHistory
//   - generateContentWithRetry

package mcpagent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/mcpagent/llm"
	loggerv2 "github.com/manishiitg/mcpagent/logger/v2"
	"github.com/manishiitg/mcpagent/mcpcache"
	"github.com/manishiitg/mcpagent/observability"
	"github.com/manishiitg/mcpagent/toolerr"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/codexcli"
)

// Generic tool execution context keys
// These are injected into context for all tool executions to provide metadata
// Tools can extract these values if needed (e.g., workspace tools for event emission)
// Using string keys ensures compatibility across packages
const (
	// ToolExecutionAgentKey is the context key for the agent executing the tool
	// Tools can use this to emit events or access agent functionality
	ToolExecutionAgentKey = "tool_execution_agent"
	// ToolExecutionTurnKey is the context key for the current conversation turn
	ToolExecutionTurnKey = "tool_execution_turn"
	// ToolExecutionServerKey is the context key for the server name providing the tool
	ToolExecutionServerKey = "tool_execution_server"
	// ToolExecutionLLMConfigKey is the context key for the agent's primary LLM configuration.
	// Tools like read_image use this to create a dedicated LLM client for analysis.
	// Value type: mcpagent.LLMModel (Provider, ModelID, APIKey, Region).
	ToolExecutionLLMConfigKey = "tool_execution_llm_config"
)

// getLogger returns the agent's logger (guaranteed to be non-nil)
func getLogger(a *Agent) loggerv2.Logger {
	// Agent logger is guaranteed to be non-nil in the new architecture
	return a.logger
}

func injectSteerMessages(ctx context.Context, a *Agent, messages []llmtypes.MessageContent, steerMsgs []queuedSteer, turn int, logMessage string) []llmtypes.MessageContent {
	for _, sm := range steerMsgs {
		messages = append(messages, llmtypes.MessageContent{
			Role:  llmtypes.ChatMessageTypeHuman,
			Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: sm.Text}},
		})
		// One row, recorded where the agent takes the message; a person's message carries its identity so
		// the chat matches the bubble it already shows (no second copy).
		a.emitTypedEvent(ctx, steerUserMessageEvent(a, turn+1, sm, "sent_to_cli"))
		getLogger(a).Info(logMessage, loggerv2.Int("turn", turn+1))
	}
	return messages
}

// steerUserMessageEvent is the user row of a queued message. A person's message carries the same metadata
// the server writes for a live message (message_id, client_message_id) so the chat matches its bubble.
func steerUserMessageEvent(a *Agent, turn int, sm queuedSteer, deliveryStatus string) *events.UserMessageEvent {
	event := events.NewUserMessageEvent(turn, sm.Text, "user")
	if sm.ID == "" && sm.ClientID == "" {
		return event
	}
	event.Metadata = map[string]interface{}{"source": "coding_agent_live_input", "provider": string(a.provider), "message_id": sm.ID, "delivery_status": deliveryStatus}
	if sm.ClientID != "" {
		event.Metadata["client_message_id"] = sm.ClientID
	}
	return event
}

// reportUnsentSteers settles messages still queued when a response stops. A person's message is recorded once
// as failed (its row offers resend); only unidentified ones need the separate notice.
func reportUnsentSteers(ctx context.Context, a *Agent, pending []queuedSteer) {
	var unrecorded []string
	for _, entry := range pending {
		if entry.ID == "" && entry.ClientID == "" {
			unrecorded = append(unrecorded, entry.Text)
			continue
		}
		event := steerUserMessageEvent(a, 0, entry, "failed")
		event.Metadata["confirmation"] = "failed"
		event.Metadata["delivery_error"] = "Not sent because the response stopped. Send it again."
		a.emitTypedEvent(ctx, event)
	}
	if len(unrecorded) > 0 {
		a.emitTypedEvent(ctx, events.NewConversationErrorEvent(strings.Join(unrecorded, "\n\n"), "Queued messages were not sent because this response stopped. Please send them again.", 0, "queued_input_not_sent", 0))
	}
}

func (a *Agent) annotateUnifiedCompletionEvent(event *events.UnifiedCompletionEvent) {
	if event == nil {
		return
	}
	if event.Metadata == nil {
		event.Metadata = make(map[string]interface{})
	}
	event.Metadata["provider"] = string(a.provider)
	event.Metadata["model_id"] = a.modelID
	event.SetProviderFailureDisplay()
	if isCodingCLIProvider(a.provider, a.modelID) {
		event.Metadata["coding_agent_terminal_format"] = true
	}
}

// finalAssistantTextFromCodingTrail returns the last textual assistant message
// reconstructed from a coding CLI's sidecar transcript.  For tmux providers,
// that transcript is the authoritative record of the completed turn; the pane
// capture is only a transport fallback and can be empty or contain stale UI.
//
// The same value must drive both the returned conversation result and the
// unified_completion event.  Otherwise raw terminal mode can show the coding
// CLI's final answer while formatted mode only receives an empty lifecycle
// completion card.
func finalAssistantTextFromCodingTrail(messages []llmtypes.MessageContent) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != llmtypes.ChatMessageTypeAI {
			continue
		}
		var parts []string
		for _, part := range messages[i].Parts {
			switch text := part.(type) {
			case llmtypes.TextContent:
				if trimmed := strings.TrimSpace(text.Text); trimmed != "" {
					parts = append(parts, trimmed)
				}
			case *llmtypes.TextContent:
				if text != nil {
					if trimmed := strings.TrimSpace(text.Text); trimmed != "" {
						parts = append(parts, trimmed)
					}
				}
			}
		}
		if result := strings.TrimSpace(strings.Join(parts, "\n")); result != "" {
			return result
		}
	}
	return ""
}

// getToolExecutionTimeout returns the tool execution timeout duration.
// A return value <= 0 means no agent-level tool timeout.
func getToolExecutionTimeout(a *Agent) time.Duration {
	// First check if agent has a specific timeout configured
	if a.toolTimeout > 0 {
		return a.toolTimeout
	}

	// Fall back to environment variable
	timeoutStr := os.Getenv("TOOL_EXECUTION_TIMEOUT")
	if timeoutStr == "" {
		return 0
	}

	timeout, err := time.ParseDuration(timeoutStr)
	if err != nil {
		return 0
	}

	return timeout
}

// ensureSystemPrompt ensures that the system prompt is included in the messages
func ensureSystemPrompt(a *Agent, messages []llmtypes.MessageContent) []llmtypes.MessageContent {
	return ensureSystemPromptForContext(context.Background(), a, messages)
}

func ensureSystemPromptForContext(ctx context.Context, a *Agent, messages []llmtypes.MessageContent) []llmtypes.MessageContent {
	// Always use the agent's current system prompt — it reflects the latest mode
	// (for example code execution) which may differ from a stale system
	// message carried over in conversation history from a previous turn.
	systemPrompt := a.outgoingSystemPromptForContext(ctx)

	systemMessage := llmtypes.MessageContent{
		Role:  llmtypes.ChatMessageTypeSystem,
		Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: systemPrompt}},
	}

	// If the first message is already a system message, replace it
	if len(messages) > 0 && messages[0].Role == llmtypes.ChatMessageTypeSystem {
		messages[0] = systemMessage
		return messages
	}

	// If a system message exists elsewhere in the conversation, replace it
	for i, msg := range messages {
		if msg.Role == llmtypes.ChatMessageTypeSystem {
			messages[i] = systemMessage
			return messages
		}
	}

	// No system message found — prepend one
	return append([]llmtypes.MessageContent{systemMessage}, messages...)
}

// AskWithHistory runs an interaction using the provided message history (multi-turn conversation).
func askWithHistory(a *Agent, ctx context.Context, messages []llmtypes.MessageContent) (string, []llmtypes.MessageContent, error) {
	a.openSteerQueue()
	defer func() {
		reportUnsentSteers(context.WithoutCancel(ctx), a, a.closeSteerQueue())

	}()

	// Use agent's logger if available, otherwise use default
	v2Logger := a.logger
	v2Logger.Debug("Entered AskWithHistory", loggerv2.Int("message_count", len(messages)))
	if len(a.tracers) == 0 {
		a.tracers = []observability.Tracer{observability.NoopTracer{}}
	}
	if a.maxTurns == 0 {
		// Get default from environment variable, fallback to 500
		if envVal := os.Getenv("MAX_TURNS"); envVal != "" {
			if maxTurns, err := strconv.Atoi(envVal); err == nil && maxTurns > 0 {
				a.maxTurns = maxTurns
			} else {
				// Fallback to 500 if env var is invalid
				a.maxTurns = 500
			}
		} else {
			// Fallback to 500 if env var not set
			a.maxTurns = 500
		}
	}

	// Use the passed context for cancellation checks (not the agent's internal context)
	// This ensures we use the context that the caller wants us to respect
	agentCtx := ctx

	// Track conversation start time for duration calculation
	conversationStartTime := time.Now()
	log.Printf("[LATENCY_DEBUG] AskWithHistory started | messages=%d provider=%s model=%s",
		len(messages), a.provider, a.modelID)

	// ✅ CONTEXT-AWARE HIERARCHY: Initialize based on calling context
	// This ensures hierarchy reflects the actual calling context
	a.initializeHierarchyForContext(ctx)

	// Ensure system prompt is included in messages
	messages = ensureSystemPromptForContext(ctx, a, messages)

	// Log prompts to disk when LOG_AGENT_PROMPTS is enabled:
	// - Start: system prompt + user message (written now)
	// - End: tool calls + responses (written when function returns via defer)
	var promptLog *promptLogInfo
	startMsgCount := len(messages)
	if os.Getenv("LOG_AGENT_PROMPTS") == "true" {
		// Clear tool call log from previous turns
		a.toolCallLogMu.Lock()
		a.toolCallLog = nil
		a.toolCallLogMu.Unlock()

		promptLog = logFinalPrompts(a, messages)
		defer func() {
			a.toolCallLogMu.Lock()
			toolLog := make([]string, len(a.toolCallLog))
			copy(toolLog, a.toolCallLog)
			a.toolCallLogMu.Unlock()
			logConversationEnd(promptLog, messages, startMsgCount, toolLog)
		}()
	}

	// NEW: Set current query for hierarchy tracking (will be set later when lastUserMessage is extracted)

	// Add cache validation AFTER the agent is fully initialized
	if len(a.tracers) > 0 && len(a.clients) > 0 {
		// Debug: Log what's in the clients map
		clientKeys := make([]string, 0, len(a.clients))
		for k := range a.clients {
			clientKeys = append(clientKeys, k)
		}

		// Get actual server information for better cache events
		serverNames := make([]string, 0, len(a.clients))
		for serverName := range a.clients {
			serverNames = append(serverNames, serverName)
		}

		// Emit comprehensive cache validation event for all servers
		serverStatus := make(map[string]mcpcache.ServerCacheStatus)
		for serverName := range a.clients {
			serverStatus[serverName] = mcpcache.ServerCacheStatus{
				ServerName: serverName,
				Status:     "validation",
				ToolsCount: len(a.tools),
			}
		}

		// Emit cache operation start event through agent event system (frontend visible)
		cacheStartEvent := events.NewCacheOperationStartEvent("all-servers", "conversation_cache_validation")
		a.emitTypedEvent(ctx, cacheStartEvent)

		// Also emit to tracers for observability
		mcpcache.EmitComprehensiveCacheEvent(
			a.tracers,
			"validation",
			"conversation_cache_validation",
			serverNames,
			nil, // No result available here
			serverStatus,
			time.Duration(0), // No connection time available
			time.Duration(0), // No cache time available
			nil,              // No errors
		)

		// Debug: Log the comprehensive cache event structure
		v2Logger.Debug("Comprehensive cache event emitted")

	}

	// Emit user message event for the current conversation
	// Extract the last user message (latest turn) - this is the message from the current turn
	// In multi-turn conversations, we want the latest user message, not the first one
	var lastUserMessage string

	// CRITICAL: The last message in the array should be the current user query
	// Check if the last message is a user message first (most common case)
	if len(messages) > 0 {
		lastMsg := messages[len(messages)-1]
		if lastMsg.Role == llmtypes.ChatMessageTypeHuman {
			// Get the text content from the last message (current query)
			for _, part := range lastMsg.Parts {
				if textPart, ok := part.(llmtypes.TextContent); ok {
					lastUserMessage = textPart.Text
					break
				}
			}
		}
	}

	// Fallback: If last message is not a user message, iterate backwards to find the most recent user message
	// This handles edge cases where there might be system messages or other message types at the end
	if lastUserMessage == "" {
		for i := len(messages) - 1; i >= 0; i-- {
			if messages[i].Role == llmtypes.ChatMessageTypeHuman {
				// Get the text content from the message
				for _, part := range messages[i].Parts {
					if textPart, ok := part.(llmtypes.TextContent); ok {
						lastUserMessage = textPart.Text
						break
					}
				}
				break
			}
		}
	}

	// Use last user message (latest turn) if available, otherwise use default
	var userMessageForEvent string
	if lastUserMessage != "" {
		userMessageForEvent = lastUserMessage
	} else {
		userMessageForEvent = "conversation_with_history"
	}

	// Start the agent session event.
	a.startAgentSession(ctx)

	// Emit user message event - this will appear in basic events (user_message is not in ADVANCED_MODE_EVENTS)
	userMessageEvent := events.NewUserMessageEvent(0, userMessageForEvent, "user")
	a.emitTypedEvent(ctx, userMessageEvent)
	v2Logger.Debug("🔄 Emitted user_message event for first user message",
		loggerv2.String("content", userMessageForEvent),
		loggerv2.Int("content_length", len(userMessageForEvent)))

	serverList := strings.Join(a.servers, ",")
	log.Printf("[LATENCY_DEBUG] T+%dms | Pre-conversation setup done (cache validation, system prompt, user message) | servers=%s",
		time.Since(conversationStartTime).Milliseconds(), serverList)

	// Events are now emitted directly to tracers (no event dispatcher)

	// Generate trace ID for this conversation
	traceID := events.GenerateEventID()

	// Store trace ID for correlation
	agentStartEventID := traceID
	effectivePrompt := a.outgoingSystemPromptForContext(ctx)

	// Metadata for conversation tracking (used in events)
	conversationMetadata := map[string]interface{}{
		"system_prompt":   effectivePrompt,
		"tools_count":     len(a.tools),
		"agent_mode":      string(a.agentMode),
		"model_id":        a.modelID,
		"provider":        string(a.provider),
		"max_turns":       a.maxTurns,
		"temperature":     a.temperature,
		"tool_choice":     a.toolChoice,
		"servers":         serverList,
		"conversation_id": fmt.Sprintf("conv_%d", time.Now().Unix()),
		"start_time":      conversationStartTime.Format(time.RFC3339),
	}

	// Use conversationMetadata to avoid unused variable error
	_ = conversationMetadata

	// Emit conversation start event with correlation (child of agent start)
	conversationStartEvent := events.NewConversationStartEventWithCorrelation(lastUserMessage, effectivePrompt, len(a.tools), serverList, traceID, agentStartEventID)
	a.emitTypedEvent(ctx, conversationStartEvent)

	// Store conversation start event ID for correlation
	// conversationStartEventID := conversationStartEvent.EventID
	// Metadata for processing tracking

	// Reset filtered tools at the start of each conversation to apply the current allow list.
	a.filteredTools = a.applyToolAllowList(a.tools)
	v2Logger.Debug("🔧 Using registered tools after allow-list filtering",
		loggerv2.Int("tools_count", len(a.tools)),
		loggerv2.Int("filtered_count", len(a.filteredTools)))
	toolNames := make([]string, 0, len(a.filteredTools))
	for _, t := range a.filteredTools {
		if t.Function != nil {
			toolNames = append(toolNames, t.Function.Name)
		}
	}
	v2Logger.Debug("🔧 Available tools", loggerv2.Any("tools", toolNames))

	// The filtered set selected during pre-call setup is what the LLM will see.

	systemPromptEvent := events.NewSystemPromptEventWithTokens(effectivePrompt, 0, 0)
	a.emitTypedEvent(ctx, systemPromptEvent)

	var lastResponse string
	for turn := 0; ; turn++ {
		if a.maxTurns > 0 && turn >= a.maxTurns {
			break
		}

		// Extract the last message from the conversation (could be user, assistant, or tool)
		var lastMessage string

		if len(messages) > 0 {
			lastMsg := messages[len(messages)-1]

			for _, part := range lastMsg.Parts {
				if textPart, ok := part.(llmtypes.TextContent); ok {
					lastMessage = textPart.Text
					break
				} else if toolResp, ok := part.(llmtypes.ToolCallResponse); ok {
					lastMessage = toolResp.Content
					break
				} else if toolCall, ok := part.(llmtypes.ToolCall); ok {
					lastMessage = fmt.Sprintf("Tool call: %s", toolCall.FunctionCall.Name)
					break
				}
			}
		}

		// If no message found, use the last user message as fallback
		if lastMessage == "" {
			lastMessage = lastUserMessage
		}

		// Check for context cancellation at the start of each turn
		if agentCtx.Err() != nil {
			v2Logger.Debug("Context cancelled at start of turn",
				loggerv2.Int("turn", turn+1),
				loggerv2.Error(agentCtx.Err()),
				loggerv2.String("duration", time.Since(conversationStartTime).String()))
			return "", messages, fmt.Errorf("conversation cancelled: %w", agentCtx.Err())
		}

		// Use the current messages that include tool results from previous turns
		llmMessages := messages

		// Track start time for duration calculation
		llmStartTime := time.Now()
		log.Printf("[LATENCY_DEBUG] Turn %d | T+%dms | Preparing LLM call | messages=%d tools=%d",
			turn+1, time.Since(conversationStartTime).Milliseconds(), len(llmMessages), len(a.filteredTools))

		opts := []llmtypes.CallOption{}
		if key := strings.TrimSpace(a.sessionID); key != "" {
			opts = append(opts, llmtypes.WithPromptCacheKey(key))
		}
		if !llm.IsO3O4Model(a.modelID) {
			opts = append(opts, llmtypes.WithTemperature(a.temperature))
		}
		// The bridge-only shell disable belongs to mcp_only. In Full CLI the Codex
		// integration options keep the shell on; disabling it here as well made the
		// adapter union both lists, so native mode never got its shell or subagents.
		if a.provider == "codex-cli" && !a.nativeCodingToolsEnabled() {
			opts = append(opts, codexcli.WithDisableShellTool())
		}
		opts = a.appendCodingAgentInteractiveOptions(opts)

		// Use proper LLM function calling via llmtypes.WithTools()
		// Use the pre-filtered tools that were determined at conversation start
		if len(a.filteredTools) > 0 {
			// Tools are already normalized during conversion in ToolsAsLLM() and cache loading
			// No need for extra normalization here since langchaingo bug is fixed
			opts = append(opts, llmtypes.WithTools(a.filteredTools))
			if toolChoiceOpt := ConvertToolChoice(a.toolChoice); toolChoiceOpt != nil {
				opts = append(opts, llmtypes.WithToolChoice(toolChoiceOpt))
			}
		}
		toolNames := make([]string, len(a.filteredTools))
		for i, tool := range a.filteredTools {
			toolNames[i] = tool.Function.Name
		}

		// Emit conversation turn event RIGHT BEFORE LLM call to show exactly what's being sent to the LLM
		// This happens right before the LLM call, so it reflects the actual messages sent

		// Debug: Verify compacted messages are in llmMessages
		compactedInLLMMessages := 0
		for _, msg := range llmMessages {
			if msg.Role == llmtypes.ChatMessageTypeTool {
				for _, part := range msg.Parts {
					if tr, ok := part.(llmtypes.ToolCallResponse); ok {
						if strings.Contains(tr.Content, "has been saved to:") || strings.Contains(tr.Content, "tool_output_folder") {
							compactedInLLMMessages++
							// Log first compacted message as sample
							if compactedInLLMMessages == 1 {
								contentPreview := tr.Content
								if len(contentPreview) > 200 {
									contentPreview = contentPreview[:200] + "..."
								}
								v2Logger.Info("🔍 [CONVERSATION_TURN] Sample compacted message in llmMessages",
									loggerv2.String("tool_name", tr.Name),
									loggerv2.String("content_preview", contentPreview))
							}
						}
					}
				}
			}
		}
		v2Logger.Info("🔍 [CONVERSATION_TURN] Messages being sent to LLM and event",
			loggerv2.Int("total_messages", len(llmMessages)),
			loggerv2.Int("compacted_messages_found", compactedInLLMMessages))

		tools := events.ConvertToolsToToolInfo(a.filteredTools, a.toolToServer)
		conversationTurnEvent := events.NewConversationTurnEvent(turn+1, lastMessage, len(llmMessages), false, 0, tools, llmMessages)
		a.emitTypedEvent(ctx, conversationTurnEvent)

		// NEW: Start LLM generation for hierarchy tracking
		a.startLLMGeneration(ctx)

		// Use GenerateContentWithRetry for bounded same-model retry handling
		log.Printf("[LATENCY_DEBUG] Turn %d | T+%dms | Sending to LLM API | provider=%s model=%s",
			turn+1, time.Since(conversationStartTime).Milliseconds(), a.provider, a.modelID)
		resp, usage, genErr := generateContentWithRetry(a, ctx, llmMessages, opts, turn)
		log.Printf("[LATENCY_DEBUG] Turn %d | T+%dms | LLM API responded | llm_duration=%dms err=%v",
			turn+1, time.Since(conversationStartTime).Milliseconds(), time.Since(llmStartTime).Milliseconds(), genErr)

		// Capture provider-specific session IDs for --resume on next turn
		extractCodingAgentSessionIDs(a, resp)

		// NEW: End LLM generation for hierarchy tracking
		if resp != nil && len(resp.Choices) > 0 {
			// 🔧 DEBUG: Log token usage for this LLM call
			// Use unified extraction from multi-llm-provider-go
			cacheTokens, thoughtsTokens, reasoningTokens := extractAllTokenTypes(resp)
			// Note: We no longer estimate tokens - we only use actual values from LLM responses
			// The actual token count is in usage.InputTokens (from LLM response)

			v2Logger.Info("🔧 [TOKEN_USAGE] LLM call token usage",
				loggerv2.Int("turn", turn+1),
				loggerv2.String("model", a.modelID),
				loggerv2.Int("input_tokens", usage.InputTokens),
				loggerv2.Int("output_tokens", usage.OutputTokens),
				loggerv2.Int("total_tokens", usage.TotalTokens),
				loggerv2.Int("cache_tokens", cacheTokens),
				loggerv2.Int("thoughts_tokens", thoughtsTokens),
				loggerv2.Int("reasoning_tokens", reasoningTokens),
				loggerv2.Int("tool_calls", len(resp.Choices[0].ToolCalls)),
				loggerv2.String("duration", time.Since(llmStartTime).String()))

			a.endLLMGeneration(ctx, resp.Choices[0].Content, turn+1, len(resp.Choices[0].ToolCalls), time.Since(llmStartTime), events.UsageMetrics{
				PromptTokens:     usage.InputTokens,
				CompletionTokens: usage.OutputTokens,
				TotalTokens:      usage.TotalTokens,
			}, resp)

			// No-op unless a caller opted in via withConversationSink. Builds
			// its own history-plus-this-reply copy rather than reading
			// `messages` directly: at this point in the control flow the
			// assistant's reply has NOT yet been appended to `messages` on
			// every branch below (tool-call loops append it much later, in
			// several different places) — recording the pre-append slice
			// silently dropped the very last (and often only new) exchange,
			// so a resumed conversation had the question but never the
			// answer. Real bug, caught by the resume half of
			// TestConversationRecordingWritesRealTurnData actually failing.
			if a.conversationSink != nil {
				recordMessages := messages
				if resp.Choices[0].Content != "" {
					recordMessages = append(append([]llmtypes.MessageContent{}, messages...), llmtypes.MessageContent{
						Role:  llmtypes.ChatMessageTypeAI,
						Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: resp.Choices[0].Content}},
					})
				}
				a.recordConversationTurn(turn+1, time.Since(llmStartTime), recordMessages, usage.InputTokens, usage.OutputTokens, usage.TotalTokens, cacheTokens, reasoningTokens)
			}
		}

		// Check for context cancellation after LLM generation
		if agentCtx.Err() != nil {
			v2Logger.Debug("Context cancelled after LLM generation",
				loggerv2.Int("turn", turn+1),
				loggerv2.Error(agentCtx.Err()),
				loggerv2.String("duration", time.Since(conversationStartTime).String()))
			cancellationEvent := events.NewContextCancelledEvent(
				turn+1,
				agentCtx.Err().Error(),
				time.Since(conversationStartTime),
			)
			a.emitTypedEvent(ctx, cancellationEvent)
			return "", messages, fmt.Errorf("conversation cancelled after LLM generation: %w", agentCtx.Err())
		}

		if genErr != nil {
			if genErr != nil {
				// Check for context cancellation FIRST - distinguish cancellations from errors
				if isContextCanceledError(genErr) || ctx.Err() != nil {
					v2Logger.Debug("Context cancelled during LLM generation",
						loggerv2.Int("turn", turn+1),
						loggerv2.Error(genErr),
						loggerv2.String("duration", time.Since(conversationStartTime).String()))
					// Emit context cancellation event instead of error events
					cancellationEvent := events.NewContextCancelledEvent(
						turn+1,
						genErr.Error(),
						time.Since(conversationStartTime),
					)
					a.emitTypedEvent(ctx, cancellationEvent)
					return "", messages, fmt.Errorf("conversation cancelled: %w", genErr)
				}

				// Tmux-loss continuation errors are infrastructure failures; the session
				// may still be alive (observable as state=completed). Suppress user-visible
				// error events and let the orchestrator decide based on final session state.
				if !isTmuxLossContinuationError(genErr) {
					llmErrorEvent := events.NewLLMGenerationErrorEvent(turn+1, a.modelID, genErr.Error(), time.Since(llmStartTime))
					a.emitTypedEvent(ctx, llmErrorEvent)

					// The person sees plain words for a rejected API key; the raw provider text stays in the
					// generation-error event above and in the returned error.
					shown := genErr.Error()
					if plain := plainAuthFailureMessage(string(a.provider), a.sessionID, genErr); plain != "" {
						shown = plain
					}
					conversationErrorEvent := events.NewConversationErrorEvent(lastUserMessage, shown, turn+1, "conversation_error", time.Since(conversationStartTime))
					conversationErrorEvent.Metadata = events.ProviderFailureMetadata(genErr)
					a.emitTypedEvent(ctx, conversationErrorEvent)
				}

				return "", messages, fmt.Errorf("llm error: %w", genErr)
			}
		}
		if resp == nil || resp.Choices == nil || len(resp.Choices) == 0 {

			// 🎯 FIX: End the trace for error cases - replaced with event emission
			conversationErrorEvent := events.NewConversationErrorEvent(lastUserMessage, "no response choices returned", turn+1, "no_choices", time.Since(conversationStartTime))
			a.emitTypedEvent(ctx, conversationErrorEvent)

			return "", messages, fmt.Errorf("no response choices returned")
		}

		choice := resp.Choices[0]
		lastResponse = choice.Content

		// Log empty response as warning
		if len(choice.Content) == 0 && len(choice.ToolCalls) == 0 {
			v2Logger.Warn("LLM Response is empty", loggerv2.Int("turn", turn+1))
		}

		// LLM generation end event is already emitted by EndLLMGeneration() method above

		// For ReAct agents, reasoning is finalized in ProcessChunk when completion patterns are detected
		// No need to call FinalizeReasoning as it's handled automatically

		// Token usage is already included in the LLMGenerationEndEvent above

		if len(choice.ToolCalls) > 0 {
			// Agents run only on coding-agent CLIs, which run their own tools and never
			// return tool calls here (llmguard.RequireCodingAgentProvider, #6700).
			err := fmt.Errorf("model %s/%s returned %d tool calls; agents run only on coding-agent CLIs", a.provider, a.modelID, len(choice.ToolCalls))
			log.Printf("[AGENT_LOOP] event=refused reason=api_tool_calls provider=%s model=%s tool_calls=%d", a.provider, a.modelID, len(choice.ToolCalls))
			a.emitTypedEvent(ctx, events.NewConversationErrorEvent(lastUserMessage, err.Error(), turn+1, "api_tool_calls", time.Since(conversationStartTime)))
			return "", messages, err
		}
		// No tool calls - add the assistant response to conversation history
		// This is CRITICAL to prevent conversation loops.
		//
		// Also handle a race where the user sends a steer while the model is already
		// streaming its final answer: keep the assistant message we just produced,
		// inject the steer as a follow-up user turn, and continue instead of
		// dropping the steer on conversation exit.

		// For CLI providers (Claude Code, Codex CLI): tool calls happen
		// inside the subprocess and are not returned as ToolCalls in the response.
		// GenerateContentWithRetry attaches completed StreamChunkTypeToolCallEnd chunks
		// (collected by processChunks via streamingManager.CLIToolCalls) to
		// GenerationInfo.Additional["cli_tool_call_chunks"]. Reconstruct synthetic
		// messages here so the saved conversation history reflects what actually ran.
		if choice.GenerationInfo != nil {
			if chunksJSON, ok := choice.GenerationInfo.Additional["cli_tool_call_chunks"].(string); ok && chunksJSON != "" {
				var chunks []llmtypes.StreamChunk
				if err := json.Unmarshal([]byte(chunksJSON), &chunks); err == nil {
					for _, c := range chunks {
						// Skip flushed-but-incomplete tool calls (subprocess exited mid-flight)
						if c.ToolResult == "" {
							continue
						}
						// AI message: one ToolCall part per completed tool invocation
						messages = append(messages, llmtypes.MessageContent{
							Role: llmtypes.ChatMessageTypeAI,
							Parts: []llmtypes.ContentPart{llmtypes.ToolCall{
								ID:   c.ToolCallID,
								Type: "function",
								FunctionCall: &llmtypes.FunctionCall{
									Name:      c.ToolName,
									Arguments: c.ToolArgs,
								},
							}},
						})
						// Tool result message
						messages = append(messages, llmtypes.MessageContent{
							Role: llmtypes.ChatMessageTypeTool,
							Parts: []llmtypes.ContentPart{llmtypes.ToolCallResponse{
								ToolCallID: c.ToolCallID,
								Name:       c.ToolName,
								Content:    c.ToolResult,
								IsError:    cliToolResultIsError(c.ToolName, c.ToolResult),
							}},
						})
					}
				}
			}
		}

		// Splice the coding-agent's internal turn trail (text +
		// tool_use + tool_result) BEFORE the final assistant text,
		// so the persisted conversation_history captures what
		// happened inside the CLI's hidden loop in the same shape
		// as outer-loop messages. Tmux transports (claude-code,
		// codex and cursor CLIs) populate this from their
		// sidecar transcript; structured/API transports typically
		// don't populate it because the agent layer already sees
		// those turns directly. Empty/missing is a no-op.
		intermediate, hasIntermediate := llmtypes.ExtractCodingProviderIntermediateMessages(choice.GenerationInfo)
		finalResult := choice.Content
		if hasIntermediate && len(intermediate.Messages) > 0 {
			// Trust the sidecar splice as the complete trail
			// (text + tool_use + tool_result + final answer).
			// Skip choice.Content entirely — it can be corrupted
			// for tmux CLIs whose pane-capture grabs stale user
			// inputs alongside the final answer (observed in
			// cursor's multi-input pane). The splice is built
			// from the CLI's structured sidecar, not the pane.
			messages = append(messages, intermediate.Messages...)
			if sidecarFinal := finalAssistantTextFromCodingTrail(intermediate.Messages); sidecarFinal != "" {
				finalResult = sidecarFinal
			}
		} else if choice.Content != "" {
			assistantMessage := llmtypes.MessageContent{
				Role:  llmtypes.ChatMessageTypeAI,
				Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: choice.Content}},
			}
			messages = append(messages, assistantMessage)
		}
		if steerMsgs := a.drainFinalSteerMessages(); len(steerMsgs) > 0 {
			messages = injectSteerMessages(ctx, a, messages, steerMsgs, turn, "Injected steer message after final assistant response")
			continue
		}

		// Simple agent - return immediately when no tool calls
		v2Logger.Debug("No tool calls detected, returning final answer", loggerv2.Int("turn", turn+1))

		// Emit unified completion event for simple agent
		unifiedCompletionEvent := events.NewUnifiedCompletionEvent(
			"simple",                          // agentType
			string(a.agentMode),               // agentMode
			lastUserMessage,                   // question
			finalResult,                       // finalResult
			"completed",                       // status
			time.Since(conversationStartTime), // duration
			turn+1,                            // turns
		)
		a.annotateUnifiedCompletionEvent(unifiedCompletionEvent)
		a.emitTypedEvent(ctx, unifiedCompletionEvent)

		// NEW: End agent session for hierarchy tracking
		a.endAgentSession(ctx, time.Since(conversationStartTime))

		return finalResult, messages, nil
	}

	// Max turns reached - give agent one final chance to provide a proper answer
	v2Logger.Debug("Max turns reached, giving agent final chance to provide answer",
		loggerv2.Int("max_turns", a.maxTurns))

	// Emit max turns reached event
	maxTurnsEvent := events.NewMaxTurnsReachedEvent(a.maxTurns, a.maxTurns, lastUserMessage, "You are out of turns, you need to generate final now. Please provide your final answer based on what you have accomplished so far. If your task is not complete, please provide a summary of what you have accomplished so far and what is missing.", string(a.agentMode), time.Since(conversationStartTime))
	a.emitTypedEvent(ctx, maxTurnsEvent)

	// Add a user message asking for final answer
	finalUserMessage := llmtypes.MessageContent{
		Role: llmtypes.ChatMessageTypeHuman,
		Parts: []llmtypes.ContentPart{
			llmtypes.TextContent{
				Text: "You are out of turns, you need to generate a final answer now. Please provide your final answer based on what you have accomplished so far.",
			},
		},
	}

	// Add the final user message to the conversation
	messages = append(messages, finalUserMessage)

	// Emit user message event for the final request
	finalUserMessageEvent := events.NewUserMessageEvent(a.maxTurns+1, "You are out of turns, you need to generate final now. Please provide your final answer based on what you have accomplished so far.", "user")
	a.emitTypedEvent(ctx, finalUserMessageEvent)

	// Make one final LLM call to get the final answer
	var finalResp *llmtypes.ContentResponse
	var err error

	finalOpts := []llmtypes.CallOption{}
	if !llm.IsO3O4Model(a.modelID) {
		finalOpts = append(finalOpts, llmtypes.WithTemperature(a.temperature))
	}
	finalOpts = a.appendCodingAgentInteractiveOptions(finalOpts)

	finalResp, finalUsage, err := generateContentWithRetry(a, ctx, messages, finalOpts, a.maxTurns+1)

	// Log finalUsage for debugging
	v2Logger.Info(fmt.Sprintf("🔍 [FINAL LLM CALL DEBUG] finalUsage from GenerateContentWithRetry:"))
	v2Logger.Info(fmt.Sprintf("   InputTokens: %d, OutputTokens: %d, TotalTokens: %d, Unit: %s",
		finalUsage.InputTokens, finalUsage.OutputTokens, finalUsage.TotalTokens, finalUsage.Unit))
	if finalResp != nil && len(finalResp.Choices) > 0 {
		if finalResp.Choices[0].GenerationInfo != nil {
			genInfo := finalResp.Choices[0].GenerationInfo
			v2Logger.Info(fmt.Sprintf("   GenerationInfo available:"))
			if genInfo.InputTokens != nil {
				v2Logger.Info(fmt.Sprintf("      InputTokens: %d", *genInfo.InputTokens))
			}
			if genInfo.OutputTokens != nil {
				v2Logger.Info(fmt.Sprintf("      OutputTokens: %d", *genInfo.OutputTokens))
			}
			if genInfo.TotalTokens != nil {
				v2Logger.Info(fmt.Sprintf("      TotalTokens: %d", *genInfo.TotalTokens))
			}
			if genInfo.CachedContentTokens != nil {
				v2Logger.Info(fmt.Sprintf("      CachedContentTokens: %d", *genInfo.CachedContentTokens))
			}
			if genInfo.ReasoningTokens != nil {
				v2Logger.Info(fmt.Sprintf("      ReasoningTokens: %d", *genInfo.ReasoningTokens))
			}
			if genInfo.CacheDiscount != nil {
				v2Logger.Info(fmt.Sprintf("      CacheDiscount: %.2f%%", *genInfo.CacheDiscount*100))
			}
			if len(genInfo.Additional) > 0 {
				v2Logger.Info(fmt.Sprintf("      Additional fields:"))
				for key, value := range genInfo.Additional {
					if strings.Contains(strings.ToLower(key), "cache") || strings.Contains(strings.ToLower(key), "token") {
						v2Logger.Info(fmt.Sprintf("         %s: %v", key, value))
					}
				}
			}
		} else {
			v2Logger.Info(fmt.Sprintf("   GenerationInfo is nil"))
		}
	} else {
		v2Logger.Info(fmt.Sprintf("   finalResp is nil or has no choices"))
	}

	// Accumulate token usage from final LLM call
	if finalResp != nil && len(finalResp.Choices) > 0 && finalUsage.TotalTokens > 0 {
		a.accumulateTokenUsage(ctx, events.UsageMetrics{
			PromptTokens:     finalUsage.InputTokens,
			CompletionTokens: finalUsage.OutputTokens,
			TotalTokens:      finalUsage.TotalTokens,
		}, finalResp, a.maxTurns+1)
	} else {
		choicesCount := 0
		if finalResp != nil {
			choicesCount = len(finalResp.Choices)
		}
		v2Logger.Warn("Skipping token accumulation",
			loggerv2.Any("final_resp_exists", finalResp != nil),
			loggerv2.Int("choices", choicesCount),
			loggerv2.Int("total_tokens", finalUsage.TotalTokens))
	}

	if err != nil {
		// If the final call also fails, emit error event
		conversationErrorEvent := &events.ConversationErrorEvent{
			BaseEventData: events.BaseEventData{
				Timestamp: time.Now(),
			},
			Question: lastUserMessage,
			Error:    "max turns reached and final attempt failed",
			Turn:     a.maxTurns + 1,
			Context:  "conversation",
			Duration: time.Since(conversationStartTime),
		}
		a.emitTypedEvent(ctx, conversationErrorEvent)

		if lastResponse != "" {
			v2Logger.Debug("Forced FINAL_ANSWER due to max turns")

			// Agent end event removed - no longer needed

			// 🎯 FIX: End the trace for fallback completion - replaced with event emission
			// Note: This was a successful completion, so we emit a completion event instead of error
			unifiedCompletionEvent := events.NewUnifiedCompletionEvent(
				"react",                           // agentType
				string(a.agentMode),               // agentMode
				lastUserMessage,                   // question
				lastResponse,                      // finalResult
				"completed",                       // status
				time.Since(conversationStartTime), // duration
				a.maxTurns+1,                      // turns (+1 for the final turn)
			)
			a.annotateUnifiedCompletionEvent(unifiedCompletionEvent)
			a.emitTypedEvent(ctx, unifiedCompletionEvent)

			// NEW: End agent session for hierarchy tracking
			a.endAgentSession(ctx, time.Since(conversationStartTime))

			// Append the final response to messages array for consistency
			if lastResponse != "" {
				assistantMessage := llmtypes.MessageContent{
					Role:  llmtypes.ChatMessageTypeAI,
					Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: lastResponse}},
				}
				messages = append(messages, assistantMessage)
			}

			return lastResponse, messages, nil
		}
		v2Logger.Warn("Exiting with no final answer after max turns",
			loggerv2.Int("max_turns", a.maxTurns))

		// 🎯 FIX: End the trace for max turns error - replaced with event emission
		maxTurnsErrorEvent := events.NewConversationErrorEvent(lastUserMessage, fmt.Sprintf("max turns (%d) reached without final answer", a.maxTurns), a.maxTurns+1, "max_turns_exceeded", time.Since(conversationStartTime))
		a.emitTypedEvent(ctx, maxTurnsErrorEvent)

		return "", messages, fmt.Errorf("max turns (%d) reached without final answer", a.maxTurns)
	}

	if finalResp == nil || finalResp.Choices == nil || len(finalResp.Choices) == 0 {
		v2Logger.Warn("Final call returned no response choices")

		// 🎯 FIX: End the trace for final call error - replaced with event emission
		finalCallErrorEvent := events.NewConversationErrorEvent(lastUserMessage, "final call returned no response choices", a.maxTurns+1, "no_final_choices", time.Since(conversationStartTime))
		a.emitTypedEvent(ctx, finalCallErrorEvent)

		return "", messages, fmt.Errorf("final call returned no response choices")
	}

	finalChoice := finalResp.Choices[0]

	// Token usage is already included in the LLMGenerationEndEvent above

	// Note: LLM generation end event is already emitted in the main conversation flow
	// No need to emit it again here to avoid duplication

	// Simple agent - use final choice content directly
	v2Logger.Debug("Final answer provided after max turns")

	// Emit unified completion event
	unifiedCompletionEvent := events.NewUnifiedCompletionEvent(
		"simple",                          // agentType
		string(a.agentMode),               // agentMode
		lastUserMessage,                   // question
		finalChoice.Content,               // finalResult
		"completed",                       // status
		time.Since(conversationStartTime), // duration
		a.maxTurns+1,                      // turns (+1 for the final turn)
	)
	a.annotateUnifiedCompletionEvent(unifiedCompletionEvent)
	a.emitTypedEvent(ctx, unifiedCompletionEvent)

	// NEW: End agent session for hierarchy tracking
	a.endAgentSession(ctx, time.Since(conversationStartTime))

	// Append the final response to messages array for consistency
	if finalChoice.Content != "" {
		assistantMessage := llmtypes.MessageContent{
			Role:  llmtypes.ChatMessageTypeAI,
			Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: finalChoice.Content}},
		}
		messages = append(messages, assistantMessage)
	}

	return finalChoice.Content, messages, nil
}

func cliToolResultIsError(toolName, result string) bool {
	_, failed := toolerr.CanonicalFailureForTool(toolName, result)
	return failed
}

// promptLogCounter is a global counter for ordering prompt log files within a session.
var promptLogCounter uint64
var promptLogCounterMu sync.Mutex
var promptLogPruneMu sync.Mutex

const defaultAgentPromptLogMaxSessions = 10

func nextPromptLogCounter() uint64 {
	promptLogCounterMu.Lock()
	defer promptLogCounterMu.Unlock()
	promptLogCounter++
	return promptLogCounter
}

func agentPromptLogRoot() string {
	return filepath.Join("logs", "agent_prompts")
}

func agentPromptLogSessionDirName(sessionID string) string {
	sessionDir := strings.TrimSpace(sessionID)
	if sessionDir == "" {
		sessionDir = "no-session"
	}
	sessionDir = strings.ReplaceAll(sessionDir, "/", "_")
	sessionDir = strings.ReplaceAll(sessionDir, string(os.PathSeparator), "_")
	return sessionDir
}

func agentPromptLogSessionDir(sessionID string) string {
	return filepath.Join(agentPromptLogRoot(), agentPromptLogSessionDirName(sessionID))
}

func agentPromptLogMaxSessions() int {
	raw := strings.TrimSpace(os.Getenv("LOG_AGENT_PROMPTS_MAX_SESSIONS"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("AGENT_PROMPTS_MAX_SESSIONS"))
	}
	if raw == "" {
		return defaultAgentPromptLogMaxSessions
	}
	maxSessions, err := strconv.Atoi(raw)
	if err != nil {
		return defaultAgentPromptLogMaxSessions
	}
	return maxSessions
}

func pruneAgentPromptLogSessions(activeSessionDir string) {
	maxSessions := agentPromptLogMaxSessions()
	if maxSessions <= 0 {
		return
	}

	promptLogPruneMu.Lock()
	defer promptLogPruneMu.Unlock()

	entries, err := os.ReadDir(agentPromptLogRoot())
	if err != nil {
		return
	}

	type sessionDirInfo struct {
		name    string
		modTime time.Time
	}
	sessionDirs := make([]sessionDirInfo, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		sessionDirs = append(sessionDirs, sessionDirInfo{name: entry.Name(), modTime: info.ModTime()})
	}
	if len(sessionDirs) <= maxSessions {
		return
	}

	sort.Slice(sessionDirs, func(i, j int) bool {
		if sessionDirs[i].modTime.Equal(sessionDirs[j].modTime) {
			return sessionDirs[i].name > sessionDirs[j].name
		}
		return sessionDirs[i].modTime.After(sessionDirs[j].modTime)
	})

	keep := make(map[string]bool, maxSessions)
	if activeSessionDir != "" {
		keep[activeSessionDir] = true
	}
	for _, dir := range sessionDirs {
		if len(keep) >= maxSessions {
			break
		}
		keep[dir.name] = true
	}

	for _, dir := range sessionDirs {
		if keep[dir.name] {
			continue
		}
		_ = os.RemoveAll(filepath.Join(agentPromptLogRoot(), dir.name))
	}
}

// logFinalPrompts writes the final system prompt and user message to logs/agent_prompts/
// as both JSON and Markdown files. This captures the true source-of-truth prompts right
// before the LLM call, after all instruction processing (SetInstructions, AddInstructions,
// tool structure resolution) is complete.
//
// Files are organized by session:
//
//	logs/agent_prompts/{session_id}/001_{timestamp}_{provider}_{model}.{json,md}
//
// Runs in a goroutine to avoid blocking.
// promptLogInfo holds the file path info computed at start, shared with the end logger.
type promptLogInfo struct {
	Dir      string
	BaseName string
	Seq      uint64
}

// logFinalPrompts writes the system prompt + user message to disk at LLM call start.
// Returns path info so logConversationEnd can append tool calls to the same directory.
func logFinalPrompts(a *Agent, messages []llmtypes.MessageContent) *promptLogInfo {
	// Extract system prompt and last user message from the finalized messages
	var systemPrompt, userMessage string
	for _, msg := range messages {
		if msg.Role == llmtypes.ChatMessageTypeSystem {
			for _, part := range msg.Parts {
				if tc, ok := part.(llmtypes.TextContent); ok {
					systemPrompt = tc.Text
				}
			}
		}
	}
	// Find last user message
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == llmtypes.ChatMessageTypeHuman {
			for _, part := range messages[i].Parts {
				if tc, ok := part.(llmtypes.TextContent); ok {
					userMessage = tc.Text
					break
				}
			}
			break
		}
	}

	seq := nextPromptLogCounter()

	// Compute dir + baseName synchronously so the caller can pass them to the end logger
	sessionDir := agentPromptLogSessionDirName(a.sessionID)
	dir := filepath.Join(agentPromptLogRoot(), sessionDir)

	ts := time.Now()
	sanitize := func(s string) string {
		s = strings.ReplaceAll(s, "/", "_")
		s = strings.ReplaceAll(s, ":", "_")
		s = strings.ReplaceAll(s, " ", "-")
		s = strings.ToLower(s)
		return s
	}
	agentMode := a.promptLogLabel
	if agentMode == "" {
		agentMode = "agent"
		if idx := strings.Index(systemPrompt, "\n"); idx > 0 && strings.HasPrefix(systemPrompt, "# ") {
			header := strings.TrimPrefix(systemPrompt[:idx], "# ")
			header = strings.ToLower(strings.TrimSpace(header))
			header = strings.ReplaceAll(header, " ", "-")
			if len(header) > 30 {
				header = header[:30]
			}
			agentMode = header
		}
	}
	if a.useCodeExecutionMode {
		agentMode += "_code-exec"
	}

	baseName := fmt.Sprintf("%03d_%s_%s_%s_%s",
		seq,
		ts.Format("15-04-05"),
		sanitize(agentMode),
		sanitize(string(a.provider)),
		sanitize(a.modelID),
	)

	info := &promptLogInfo{Dir: dir, BaseName: baseName, Seq: seq}

	go func() {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return
		}

		// Write Markdown (system prompt + user message only — logged at start)
		var md strings.Builder
		md.WriteString(fmt.Sprintf("# Prompt #%d\n\n", seq))
		md.WriteString(fmt.Sprintf("- **Timestamp**: %s\n", ts.Format(time.RFC3339)))
		md.WriteString(fmt.Sprintf("- **Session**: %s\n", a.sessionID))
		md.WriteString(fmt.Sprintf("- **Provider**: %s\n", a.provider))
		md.WriteString(fmt.Sprintf("- **Model**: %s\n", a.modelID))
		md.WriteString(fmt.Sprintf("- **Messages**: %d\n\n", len(messages)))
		md.WriteString("---\n\n## System Prompt\n\n")
		md.WriteString(systemPrompt)
		md.WriteString("\n\n---\n\n## User Message\n\n")
		md.WriteString(userMessage)
		md.WriteString("\n")
		_ = os.WriteFile(filepath.Join(dir, baseName+".md"), []byte(md.String()), 0600)
		pruneAgentPromptLogSessions(sessionDir)
	}()

	return info
}

// logConversationEnd writes tool calls and responses to a separate file after the LLM turn completes.
// Uses the same directory and naming as logFinalPrompts with a "_conversation" suffix.
// toolLog contains tool call entries collected via EmitTypedEvent across providers.
func logConversationEnd(info *promptLogInfo, messages []llmtypes.MessageContent, startMsgCount int, toolLog []string) {
	if info == nil {
		return
	}
	go func() {
		_ = os.MkdirAll(info.Dir, 0700)

		var md strings.Builder
		md.WriteString(fmt.Sprintf("# Conversation #%d — Tool Calls & Responses\n\n", info.Seq))
		md.WriteString(fmt.Sprintf("- **Messages at start**: %d\n", startMsgCount))
		md.WriteString(fmt.Sprintf("- **Messages at end**: %d\n", len(messages)))
		md.WriteString(fmt.Sprintf("- **New messages**: %d\n", len(messages)-startMsgCount))
		md.WriteString(fmt.Sprintf("- **Tool events**: %d\n\n", len(toolLog)))
		md.WriteString("---\n\n")

		// Write tool call events (collected via EmitTypedEvent — works for ALL providers)
		if len(toolLog) > 0 {
			for _, entry := range toolLog {
				md.WriteString(entry)
				md.WriteString("\n")
			}
		} else {
			md.WriteString("*(no tool calls recorded)*\n")
		}

		_ = os.WriteFile(filepath.Join(info.Dir, info.BaseName+"_conversation.md"), []byte(md.String()), 0600)
		pruneAgentPromptLogSessions(filepath.Base(info.Dir))
	}()
}
