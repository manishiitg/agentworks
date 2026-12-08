package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	agent "github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentwrapper"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator"
	mcpagent "github.com/manishiitg/mcpagent/agent"
	llmproviders "github.com/manishiitg/multi-llm-provider-go"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/nativeusage"
)

// Context options of one chat tab (PLAT-872-71), shown in the composer's model menu and offered to the chat's
// own models/sessions tools and MCP: how full the context is, the account's plan windows,
// "Auto-compact when idle", "Compact now" and "New chat". The server decides every value and what is
// offered; the browser only shows it. Only the tab's owner reads or changes them.

// chatContextTab is a chat tab as its owner's conversation registry records it.
type chatContextTab struct {
	ProfileID string
	Record    ProductConversationRecord
	Identity  ProductAgentIdentity
}

// chatContextTabForSession finds the caller's own tab for a chat session. Another owner's tab is not in the
// caller's registry, so it is never found.
func chatContextTabForSession(ctx context.Context, owner, sessionID string) (chatContextTab, bool) {
	owner, sessionID = strings.TrimSpace(owner), strings.TrimSpace(sessionID)
	if owner == "" || sessionID == "" {
		return chatContextTab{}, false
	}
	path := productConversationRegistryPath(owner)
	mutex := productConversationRegistryMutex(path)
	mutex.RLock()
	doc, err := defaultProductConversationRegistryStore().directoryReadDocument(ctx, path)
	mutex.RUnlock()
	if err != nil {
		log.Printf("[CHAT_CONTEXT] session=%s owner=%s chat settings unreadable: %v", sessionID, owner, err)
		return chatContextTab{}, false
	}
	for key, record := range doc.Entries {
		if record.SessionID == sessionID {
			return chatContextTab{ProfileID: record.ProfileID, Record: copyDirectoryConversation(record), Identity: copyDirectoryIdentity(doc.Agents[key])}, true
		}
	}
	return chatContextTab{}, false
}

// idleCompactEnabledFor is false when the chat's owner turned "Auto-compact when idle" off for their chats.
func idleCompactEnabledFor(owner string) bool {
	return !loadCompactionPreferences(context.Background(), owner).IdleOff
}

type chatUsageLimit = apicontract.ChatUsageLimit
type chatContextSwitch = apicontract.ChatContextSwitch

type chatContextView struct {
	SessionID string `json:"session_id"`
	// UsedTokens and WindowTokens are the context at the chat's last model call; 0 means not reported yet.
	UsedTokens   int `json:"used_tokens,omitempty"`
	WindowTokens int `json:"window_tokens,omitempty"`
	// Limits are the plan windows of this chat's own account: as its session reported them, else as its
	// provider answered a direct quota request for that account (chat_usage_probe.go); empty when unknown.
	Limits []chatUsageLimit `json:"limits,omitempty"`
	// LimitsNote says why Limits is empty when the account's provider gave a reason (chatUsageProbeNote).
	LimitsNote string `json:"limits_note,omitempty"`
	// A switch is present only when this chat's model and provider offer it.
	IdleCompaction *chatContextSwitch `json:"idle_compaction,omitempty"`
	// ClaudeTerminal: on runs Claude Code as the native terminal, off as the chat view. Claude chats only.
	ClaudeTerminal *chatContextSwitch `json:"claude_terminal,omitempty"`
	// Access is the chat's access mode menu (chat_access_mode.go); absent for a chat no coding app runs.
	Access *chatAccessView `json:"access,omitempty"`
	// Replies is the chat's reply style and summary card (chat_reply_style.go); absent where Access is.
	Replies *chatRepliesView `json:"replies,omitempty"`
	// MessageLimit is the chat's limit for each message and what the current message used (message_limit.go).
	MessageLimit *chatMessageLimitView `json:"message_limit,omitempty"`
	// Worker is shown on a chat that sits under another: its questions go to that parent (worker_chats.go).
	Worker     *chatWorkerView `json:"worker,omitempty"`
	CanCompact bool            `json:"can_compact"`
	// CanNewChat offers "New chat": this tab starts a new conversation and the current one moves to its earlier chats.
	CanNewChat bool   `json:"can_new_chat"`
	Hint       string `json:"idle_compaction_hint,omitempty"`
	// CompactEarly compacts the chat when a reply ends with its conversation over compactEarlyTokens. On by default.
	CompactEarly     *chatContextSwitch `json:"compact_early,omitempty"`
	CompactEarlyHint string             `json:"compact_early_hint,omitempty"`
	// SwitchNote is shown when the person picks another model in a long chat (owner, 10 Nov, approved mockup "Model
	// Switch Choice"): each model keeps its own saved copy of a chat, so the new one re-reads all of it once. ""
	// for a short chat or one that cannot be compacted now: the model then switches at once.
	SwitchNote string `json:"switch_note,omitempty"`
	// ModelSwitch is a model change waiting for this chat's reply to finish (chat_model_switch_after_reply.go).
	ModelSwitch *chatModelSwitchView `json:"model_switch,omitempty"`
	// Cost is what this chat (and the helper agents it started) has cost so far; absent when the ledger has
	// nothing for it or cannot be read.
	Cost *costledger.SessionCost `json:"cost,omitempty"`
	// TotalOnly is set for a chat run by a coding agent's own CLI (Claude Code, Codex...): it reports its total
	// context but not what fills it, so the panel says so instead of showing made-up parts.
	TotalOnly bool `json:"total_only,omitempty"`
	// Parts is an estimate of what fills the context (instructions, tools, skills, conversation): for a chat
	// AgentWorks builds the prompt for, from that prompt; for a Claude Code chat, from its own transcript.
	Parts []chatContextPart `json:"parts,omitempty"`
}

// switchNoteTokens is the chat size from which picking another model offers to compact first.
const switchNoteTokens = 100_000

// idleCompactHint says when "Auto-compact when idle" acts, from the idle sweep's own setting.
func idleCompactHint() string {
	cfg := idleCompactConfigFromEnv()
	return fmt.Sprintf("Long chats are summarised after about %d minutes idle or after a %d-hour break, so the next message costs less. For all your chats.", int(cfg.IdleFrom.Minutes()), int(cfg.LongIdle.Hours()))
}

// chatContextRuntime is the provider, model and transport the chat last ran with, and whether a native
// conversation is saved to resume.
func chatContextRuntime(owner string, tab chatContextTab) (provider, model, transport string, hasHandle bool) {
	provider, model = strings.TrimSpace(tab.Record.Provider), strings.TrimSpace(tab.Record.ModelID)
	if runtime := chatContextRuntimeMetadata(owner, tab.Record); runtime != nil {
		provider = firstNonEmptyTrimmed(runtime.Provider, provider)
		model = firstNonEmptyTrimmed(runtime.ModelID, model)
		transport = strings.TrimSpace(runtime.Transport)
		hasHandle = strings.TrimSpace(runtime.ExternalSessionID) != ""
		if handle := runtime.AgentSessionHandle; handle != nil && !handle.Provider.Empty() {
			transport = firstNonEmptyTrimmed(handle.Provider.Transport, transport)
			hasHandle = hasHandle || strings.TrimSpace(handle.Provider.NativeSessionID) != ""
		}
	}
	return provider, model, transport, hasHandle
}

// chatProviderKey reduces the names one provider goes by ("claude-code", "claudecode", "codex-cli") to one key,
// so usage is matched to the provider that reported it.
func chatProviderKey(provider string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(provider) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	key := b.String()
	for _, suffix := range []string{"cli", "code"} {
		key = strings.TrimSuffix(key, suffix)
	}
	return key
}

func sameChatProvider(a, b string) bool {
	return chatProviderKey(a) != "" && chatProviderKey(a) == chatProviderKey(b)
}

// chatTmuxProvider is the provider a coding CLI's tmux session belongs to ("mlp-claude-code-…"); "" when unknown.
func chatTmuxProvider(tmux string) string {
	for _, provider := range []string{"claude-code", "codex-cli", "cursor-cli", "pi-cli", "muse-cli", "agy-cli", "gemini-cli"} {
		if strings.HasPrefix(tmux, "mlp-"+provider+"-") {
			return provider
		}
	}
	return ""
}

// chatContextUsage is what a provider reported for a chat: the context at its last model call and the plan
// windows of its account. Callers that show a chat's figures use chatUsage, which applies the current-provider
// rule; this is its source (and the compaction's size check for the provider a chat last ran on). Figures come // from the native transcript reader (Codex, Pi), else from the chat's main coding terminal (the CLI's
// statusline and stream usage, Claude). A window the CLI did not report stays unknown.
// Only figures reported by this provider count: after a switch, the previous provider's numbers stay hidden
// until the new one reports its own.
func (api *StreamingAPI) chatContextUsage(sessionID, provider, model string, withLimits bool) (used, window int, limits []chatUsageLimit) {
	api.nativeCostsMu.Lock()
	a := api.nativeCosts[sessionID]
	api.nativeCostsMu.Unlock()
	if a != nil {
		a.mu.Lock()
		usage, source := a.usage, a.state.Provider
		a.mu.Unlock()
		if !sameChatProvider(source, provider) {
			usage = nativeusage.PrivateUsage{}
		}
		used, window = int(usage.ContextUsed), int(usage.ContextWindow)
		if withLimits {
			for _, limit := range usage.Limits {
				name := limit.Name
				if limit.WindowMinutes > 0 {
					name = "window_" + strconv.FormatInt(limit.WindowMinutes, 10) + "m"
				}
				var resets time.Time
				if limit.ResetsAt > 0 {
					resets = time.Unix(limit.ResetsAt, 0)
				}
				limits = appendChatUsageLimit(limits, name, limit.UsedPercent, resets)
			}
		}
	}
	// Since chats run as a person's slot (2 Nov) the server cannot read Claude's own files, so a structured chat's
	// size comes from what its CLI reported live; without it idle compaction saw 0 tokens and skipped every Claude chat.
	if api.terminalStore != nil && used == 0 {
		if live, ok := api.terminalStore.MainContext(sessionID); ok && sameChatProvider(live.Provider, provider) {
			used = live.Used
			if window == 0 {
				window = live.Window
			}
		}
	}
	if api.terminalStore != nil && (used == 0 || window == 0 || (withLimits && len(limits) == 0)) {
		if meta, tmux, source, ok := api.terminalStore.MainAgentStatusMeta(sessionID); ok {
			merged := map[string]interface{}{}
			if sameChatProvider(source, provider) {
				for key, value := range meta {
					merged[key] = value
				}
			}
			if tmux != "" && sameChatProvider(chatTmuxProvider(tmux), provider) {
				for key, value := range cachedTerminalCLIUsage(tmux, time.Now()).meta {
					merged[key] = value
				}
			}
			if used == 0 {
				used = chatMetaInt(merged[llmtypes.ContextUsedTokensMetaKey])
			}
			if window == 0 {
				window = chatMetaInt(merged[llmtypes.ContextWindowTokensMetaKey])
			}
			if withLimits && len(limits) == 0 {
				for _, w := range (&llmtypes.StatusLine{Metadata: merged}).RateLimitWindows() {
					limits = appendChatUsageLimit(limits, w.Name, w.UsedPercent, w.ResetsAt)
				}
			}
		}
	}
	return used, window, limits
}

func chatMetaInt(value interface{}) int {
	n, err := strconv.ParseFloat(fmt.Sprint(value), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return 0
	}
	return int(n)
}

// appendChatUsageLimit keeps the 5-hour, 7-day and monthly windows under short labels. Other windows are left
// out rather than named by a guess.
func appendChatUsageLimit(limits []chatUsageLimit, name string, percent float64, resets time.Time) []chatUsageLimit {
	label := ""
	switch name {
	case "five_hour", "window_300m":
		label = "5h"
	case "seven_day", "window_10080m":
		label = "7d"
	case "month":
		label = "month"
	}
	if label == "" || math.IsNaN(percent) {
		return limits
	}
	for _, existing := range limits {
		if existing.Label == label {
			return limits
		}
	}
	limit := chatUsageLimit{Label: label, UsedPercent: math.Round(math.Max(0, math.Min(percent, 100)))}
	if !resets.IsZero() {
		limit.ResetsAt = resets.UTC().Format(time.RFC3339)
	}
	return append(limits, limit)
}

// productChatTab reports whether a tab's turns run through the product chat path (Crew and Code tabs), where
// the per-tab model and "New chat" apply.
func productChatTab(tab chatContextTab) bool {
	return limitsSideChats(tab.ProfileID)
}

// chatEngineProvider is the provider of a chat's own engine choice on the Crew's Models page.
func (api *StreamingAPI) chatEngineProvider(owner, profileID, engine string) string {
	if api.agentProfiles != nil {
		if profile, err := api.agentProfiles.Resolve(profileID, 0, owner); err == nil {
			if option, ok := findProviderOptionByID(profile.Runtime.ProviderOptions, engine); ok && strings.TrimSpace(option.Provider) != "" {
				return strings.TrimSpace(option.Provider)
			}
		}
	}
	return strings.TrimSpace(engine) // the product's engine ids are its provider ids
}

// chatNextModel is the provider, model and account the chat's next message will use. A Crew/Code tab resolves it
// exactly as its model chip and Models page do (effectiveProfileChatModel): its own choice, else the Crew's model.
// Other chats only know their own choice. ok is false when nothing is known beyond the last run.
func (api *StreamingAPI) chatNextModel(owner string, tab chatContextTab) (AgentProfileEffectiveChatModel, bool) {
	own := tab.Identity
	if productChatTab(tab) && api.agentProfiles != nil {
		if profile, err := api.agentProfiles.Resolve(tab.ProfileID, 0, owner); err == nil {
			projectID, _, _ := strings.Cut(strings.TrimSpace(tab.Record.ConversationKey), ":")
			if binding, _, err := resolveConversationBindingForUser(context.Background(), owner, profile, projectID); err == nil {
				if next, err := effectiveProfileChatModel(profile, binding, tab.Record, own); err == nil && strings.TrimSpace(next.Provider) != "" {
					return next, true
				}
			}
		}
	}
	if own.Engine != "" && own.ModelID != "" {
		return AgentProfileEffectiveChatModel{Provider: api.chatEngineProvider(owner, tab.ProfileID, own.Engine),
			AgentProfileChatModel: AgentProfileChatModel{Engine: own.Engine, ModelID: own.ModelID, ConnectionID: own.ConnectionID}}, true
	}
	return AgentProfileEffectiveChatModel{}, false
}

// chatUsageTarget is the provider and model whose usage the chat shows: the ones its next message will use.
// switched is true when that provider, or its account, is not the one the chat last ran on; nothing has been
// reported for it yet, so no figures are shown rather than the previous provider's or account's.
func chatUsageTarget(lastProvider, lastModel, lastConnection string, next AgentProfileEffectiveChatModel, known bool) (provider, model string, switched bool) {
	if !known {
		return lastProvider, lastModel, false
	}
	provider, model = lastProvider, firstNonEmptyTrimmed(next.ModelID, lastModel)
	if !sameChatProvider(next.Provider, lastProvider) {
		return strings.TrimSpace(next.Provider), model, true
	}
	connection, last := strings.TrimSpace(next.ConnectionID), strings.TrimSpace(lastConnection)
	return provider, model, connection != "" && last != "" && connection != last
}

// chatUsageConnection is the account the chat's next message uses: its own choice, else the one it last ran on.
// After a switch to another provider with no account named, it is unknown ("").
func chatUsageConnection(lastConnection string, next AgentProfileEffectiveChatModel, known, switched bool) string {
	if known {
		if connection := strings.TrimSpace(next.ConnectionID); connection != "" {
			return connection
		}
		if switched {
			return ""
		}
	}
	return strings.TrimSpace(lastConnection)
}

// chatUsageSubject is whose figures a chat shows: the provider, model and account its next message uses.
type chatUsageSubject struct {
	owner, provider, model, connection string
	// switched: that provider or account has not reported for this chat yet, so its own figures are unknown.
	switched bool
}

// chatUsageSubjectForTab resolves the subject of an owner's tab, and the transport the chat last ran with.
func (api *StreamingAPI) chatUsageSubjectForTab(owner string, tab chatContextTab) (chatUsageSubject, string) {
	provider, model, transport, _ := chatContextRuntime(owner, tab)
	next, known := api.chatNextModel(owner, tab)
	provider, model, switched := chatUsageTarget(provider, model, tab.Record.ConnectionID, next, known)
	return chatUsageSubject{owner: owner, provider: provider, model: model, switched: switched,
		connection: chatUsageConnection(tab.Record.ConnectionID, next, known, switched)}, transport
}

const chatUsageSubjectTTL = 15 * time.Second

var chatUsageSubjects = struct {
	sync.Mutex
	bySession map[string]cachedChatUsageSubject
}{bySession: map[string]cachedChatUsageSubject{}}

type cachedChatUsageSubject struct {
	subject chatUsageSubject
	expires time.Time
}

// chatUsageSubjectForSession is the subject for callers that know only the session (terminal status, polled
// often, so it is kept for a few seconds). A chat with no tab in its owner's registry (a workflow chat) shows
// the provider that reported last.
func (api *StreamingAPI) chatUsageSubjectForSession(sessionID string) chatUsageSubject {
	chatUsageSubjects.Lock()
	cached, found := chatUsageSubjects.bySession[sessionID]
	chatUsageSubjects.Unlock()
	if found && time.Now().Before(cached.expires) {
		return cached.subject
	}
	owner := GetDefaultUserID()
	if IsMultiUserMode() {
		owner = api.idleCompactOwner(sessionID, "") // the chat's tab owner, as for its compaction
	}
	subject := chatUsageSubject{owner: owner, provider: api.chatReportedProvider(sessionID)}
	if tab, found := chatContextTabForSession(context.Background(), owner, sessionID); found {
		subject, _ = api.chatUsageSubjectForTab(owner, tab)
	}
	chatUsageSubjects.Lock()
	chatUsageSubjects.bySession[sessionID] = cachedChatUsageSubject{subject: subject, expires: time.Now().Add(chatUsageSubjectTTL)}
	chatUsageSubjects.Unlock()
	return subject
}

// chatReportedProvider is the provider that last reported usage for a chat; "" when none did.
func (api *StreamingAPI) chatReportedProvider(sessionID string) string {
	api.nativeCostsMu.Lock()
	a := api.nativeCosts[sessionID]
	api.nativeCostsMu.Unlock()
	if a != nil {
		a.mu.Lock()
		provider := a.state.Provider
		a.mu.Unlock()
		if strings.TrimSpace(provider) != "" {
			return provider
		}
	}
	if api.terminalStore != nil {
		if _, tmux, source, ok := api.terminalStore.MainAgentStatusMeta(sessionID); ok {
			return firstNonEmptyTrimmed(source, chatTmuxProvider(tmux))
		}
	}
	return ""
}

// chatUsage is the one reader of a chat's context and plan use, for every place that shows them (the chat's
// usage chip and model menu, its terminal status). Only the subject's provider and account count: after a
// switch nothing is shown until the new one reports. Plan limits are read only withLimits, which only the
// chat's owner gets (/api/chat-context); when the chat has reported none, its provider is asked directly.
func (api *StreamingAPI) chatUsage(sessionID string, subject chatUsageSubject, withLimits bool) (used, window int, limits []chatUsageLimit) {
	if !subject.switched {
		used, window, limits = api.chatContextUsage(sessionID, subject.provider, subject.model, withLimits)
	}
	if withLimits && len(limits) == 0 {
		limits = api.probedChatLimits(subject.owner, subject.provider, subject.connection)
	}
	return used, window, limits
}

// chatCompactRefusal is why a chat cannot be compacted from here ("" when it can), apart from it being busy
// right now: the one check behind both offering "Compact now" and doing it.
func chatCompactRefusal(sessionID string) (idleCompactChat, int, string) {
	idleCompacts.mu.Lock()
	followed := idleCompacts.chats[sessionID]
	var chat idleCompactChat
	if followed != nil {
		chat = *followed
	}
	idleCompacts.mu.Unlock()
	switch {
	case followed == nil || chat.lastPerson.IsZero() || chat.lastTurnEnd.IsZero():
		return chat, http.StatusConflict, "Send a message in this chat first; then it can be compacted."
	case !llmproviders.IdleCompactSupported(llmproviders.Provider(strings.ToLower(chat.provider)), chat.transport):
		return chat, http.StatusConflict, "This chat's model cannot be compacted from here."
	case !chat.hasHandle:
		return chat, http.StatusConflict, "This chat has no saved conversation to compact yet."
	}
	return chat, 0, ""
}

// compactChatState resolves compaction readiness for a chat tab. In addition to
// idleCompacts (populated on direct person turns), it recovers state from
// lastQueryRequests plus the saved or live native session handle so compact_early
// and Compact now still work after an agent-started, person-steered, or cancelled turn.
func (api *StreamingAPI) compactChatState(owner string, tab chatContextTab) (idleCompactChat, int, string) {
	sessionID := tab.Record.SessionID
	chat, status, refusal := chatCompactRefusal(sessionID)
	if refusal == "" || api == nil {
		return chat, status, refusal
	}
	api.lastQueryMu.RLock()
	lastReq, hasLastReq := api.lastQueryRequests[sessionID]
	api.lastQueryMu.RUnlock()
	if !hasLastReq || isScheduledSessionIdentity(sessionID, lastReq.TriggeredBy) {
		return chat, status, refusal
	}
	provider, _, transport, hasHandle := chatContextRuntime(owner, tab)
	if !hasHandle {
		api.sessionAgentsMux.RLock()
		wrapper := api.sessionAgents[sessionID]
		api.sessionAgentsMux.RUnlock()
		if wrapper != nil {
			if underlying := wrapper.GetUnderlyingAgent(); underlying != nil {
				if handle := mcpagent.SnapshotAgentSession(underlying); handle != nil && !handle.Empty() {
					provider = firstNonEmptyTrimmed(handle.Provider.Provider, provider)
					transport = firstNonEmptyTrimmed(handle.Provider.Transport, transport)
					hasHandle = strings.TrimSpace(handle.Provider.NativeSessionID) != ""
				}
			}
		}
	}
	provider = firstNonEmptyTrimmed(provider, chat.provider, lastReq.Provider)
	transport = firstNonEmptyTrimmed(transport, chat.transport)
	hasHandle = hasHandle || chat.hasHandle
	if provider == "" {
		return chat, status, refusal
	}
	chat.personReq = queryRequestForRetention(lastReq)
	chat.personUser = firstNonEmptyTrimmed(chat.personUser, lastReq.userID, owner)
	chat.provider = provider
	chat.transport = transport
	chat.hasHandle = hasHandle
	switch {
	case !llmproviders.IdleCompactSupported(llmproviders.Provider(strings.ToLower(chat.provider)), chat.transport):
		return chat, http.StatusConflict, "This chat's model cannot be compacted from here."
	case !chat.hasHandle:
		return chat, http.StatusConflict, "This chat has no saved conversation to compact yet."
	}
	return chat, 0, ""
}

func (api *StreamingAPI) chatContextViewFor(ctx context.Context, owner string, tab chatContextTab) chatContextView {
	sessionID := tab.Record.SessionID
	subject, transport := api.chatUsageSubjectForTab(owner, tab)
	view := chatContextView{SessionID: sessionID}
	view.UsedTokens, view.WindowTokens, view.Limits = api.chatUsage(sessionID, subject, true)
	if len(view.Limits) == 0 {
		view.LimitsNote = probedChatLimitsNote(subject.provider, subject.connection)
	}
	view.TotalOnly = isCodingAgentProvider(subject.provider, subject.model)
	var breakdown nativeBreakdown
	transcript := false
	if view.TotalOnly && !subject.switched {
		// After a restart the chat has not reported its size yet: Claude Code's transcript's last reply has it
		// (Muse's trace is a byte estimate, never a reported size).
		if breakdown, transcript = api.nativeChatBreakdown(ctx, owner, tab); transcript && view.UsedTokens <= 0 && breakdown.app == claudeCodeApp {
			view.UsedTokens = breakdown.Total
		}
	}
	if view.UsedTokens > 0 && view.WindowTokens <= 0 && !subject.switched {
		// A coding agent's own app reports what it uses but not its limit: take the limit from the model catalog.
		view.WindowTokens = orchestrator.ModelContextWindow(subject.provider, subject.model)
	}
	if llmproviders.IdleCompactSupported(llmproviders.Provider(strings.ToLower(subject.provider)), transport) {
		pref := loadCompactionPreferences(ctx, owner)
		view.IdleCompaction = &chatContextSwitch{On: !pref.IdleOff}
		view.Hint = idleCompactHint()
		view.CompactEarly = &chatContextSwitch{On: pref.compactEarly()}
		view.CompactEarlyHint = compactEarlyHint()
	}
	if strings.EqualFold(strings.TrimSpace(subject.provider), string(llmproviders.ProviderClaudeCode)) {
		view.ClaudeTerminal = &chatContextSwitch{On: tab.Identity.ClaudeTerminal}
	}
	if isCodingAgentProvider(subject.provider, subject.model) && productChatTab(tab) {
		view.Access = chatAccessViewFor(tab.Identity.AccessMode, subject.provider, cliPersonalMac())
		view.Replies = chatRepliesViewFor(chatRepliesFor(ctx, owner, tab.Identity))
	}
	if productChatTab(tab) {
		// A subscription chat (one with plan windows) costs nothing extra: only its steps count.
		view.MessageLimit = chatMessageLimitViewFor(sessionID, tab.Identity, len(view.Limits) > 0)
		view.Worker = chatWorkerViewFor(ctx, owner, tab)
	}
	if api.costLedger != nil {
		if cost, err := api.costLedger.SessionCost(sessionID); err == nil && (cost.TotalUSD > 0 || cost.UnpricedCalls > 0) {
			labelChatCost(cost)
			view.Cost = cost
		}
	}
	if !view.TotalOnly {
		if sizes, ok := api.promptParts.Load(sessionID); ok {
			view.Parts = chatContextParts(sizes.(mcpagent.PromptPartSizes), view.UsedTokens)
		}
	} else if transcript && view.UsedTokens > 0 {
		view.Parts = api.nativeChatContextParts(sessionID, breakdown, view.UsedTokens)
	}
	_, _, refusal := api.compactChatState(owner, tab)
	view.CanCompact = refusal == ""
	view.CanNewChat = productChatTab(tab)
	view.ModelSwitch = chatModelSwitchViewFor(sessionID)
	if view.CanCompact && view.UsedTokens >= switchNoteTokens {
		view.SwitchNote = fmt.Sprintf("This chat is long (%dk). A new model re-reads all of it once before it answers.", view.UsedTokens/1000)
	}
	return view
}

// chatContextBusy explains why a chat cannot be compacted or started fresh right now; "" when it can.
func (api *StreamingAPI) chatContextBusy(owner, sessionID string) string {
	switch {
	case api.sessionTurnRunning(sessionID), api.conversationTurnHasBacklog(owner, sessionID):
		return "This chat is busy. Try again when its reply has finished."
	case idleCompacts.running(sessionID) != nil:
		return "This chat is already being compacted."
	case api.sessionAwaitsBackgroundResults(sessionID) || len(claudeBackgroundTasks(sessionID)) > 0:
		return "This chat still has background work running. Try again when it has finished."
	}
	return ""
}

// compactChatNow runs the idle compaction for one chat now, whatever its idle time and size: the same turn,
// owner, lock and chat row as the idle sweep. It answers at once; the chat shows the compaction.
func (api *StreamingAPI) compactChatNow(owner string, tab chatContextTab, afterTurn bool) (int, string) {
	sessionID := tab.Record.SessionID
	chat, status, refusal := api.compactChatState(owner, tab)
	if refusal != "" && chat.lastPerson.IsZero() && chat.personUser == "" {
		return status, refusal
	}
	// The compaction turn runs, and is charged, as the chat's tab owner: only that person may ask for it.
	runAs := api.idleCompactOwner(sessionID, chat.personUser)
	if runAs != strings.TrimSpace(owner) {
		log.Printf("[IDLE_COMPACT] session=%s owner=%s caller=%s action=refuse reason=compact_now_not_owner", sessionID, runAs, owner)
		return http.StatusForbidden, "Only this chat's owner can compact it."
	}
	if refusal != "" {
		return status, refusal
	}
	if busy := api.chatContextBusy(owner, sessionID); busy != "" {
		if afterTurn && api.sessionTurnRunning(sessionID) && idleCompacts.running(sessionID) == nil {
			// Asked from inside a reply (the chat's own tool): compact once this reply and anything queued behind it end.
			go api.compactChatAfterTurn(owner, tab)
			return http.StatusAccepted, "This chat will be compacted when this reply finishes."
		}
		return http.StatusConflict, busy
	}
	tokens, _, _ := api.chatContextUsage(sessionID, chat.provider, "", false)
	run := newIdleCompactRun()
	run.manual = true
	// A person asked: only the chat's own lock applies, not the sweep's concurrency cap.
	if !idleCompacts.start(sessionID, run, math.MaxInt, time.Now()) {
		return http.StatusConflict, "This chat is already being compacted."
	}
	// The turn runs exactly as the sweep's: as the chat's tab owner, the caller.
	log.Printf("[IDLE_COMPACT] session=%s provider=%s owner=%s tokens=%d action=compact reason=compact_now", sessionID, chat.provider, runAs, tokens)
	go api.runIdleCompaction(sessionID, runAs, chat, tokens, 0, run)
	return http.StatusAccepted, "Compacting this chat now."
}

// startClaudeTerminalNow starts the chat's Claude Code terminal at once when the person turns it on: the same
// internal turn as "Compact now", built as for the next message, which starts Claude in the terminal instead of
// compacting. A chat with no message since the server started has no turn to build from; its terminal starts
// with the next message, as before.
// It reports needsStarter when the chat has no turn to start the terminal from (the screen then sends a short
// message for the person); never for someone else's chat or one that is busy.
func (api *StreamingAPI) startClaudeTerminalNow(owner string, tab chatContextTab) (message string, needsStarter bool) {
	sessionID := tab.Record.SessionID
	chat, _, refusal := chatCompactRefusal(sessionID)
	if refusal != "" || chat.lastPerson.IsZero() {
		log.Printf("[CLAUDE_TERMINAL] session=%s owner=%s action=start result=deferred reason=%q", sessionID, owner, "no message to start from since the server started; the next message starts it")
		// Only a chat with no conversation to start from gets the starter; a busy chat's next message starts it.
		return "The terminal starts with your next message.", chat.lastPerson.IsZero() || (!chat.hasHandle && !chat.lastTurnEnd.Before(chat.lastPerson))
	}
	runAs := api.idleCompactOwner(sessionID, chat.personUser)
	if runAs != strings.TrimSpace(owner) {
		return "The terminal starts with the next message.", false
	}
	run := newIdleCompactRun()
	run.manual, run.startTerminal = true, true
	if !idleCompacts.start(sessionID, run, math.MaxInt, time.Now()) {
		return "The terminal starts with your next message.", false
	}
	log.Printf("[CLAUDE_TERMINAL] session=%s owner=%s action=start reason=switched_on", sessionID, owner)
	go api.runIdleCompaction(sessionID, runAs, chat, 0, 0, run)
	return "Starting Claude Code in the terminal.", false
}

// compactEarlyTokens is the conversation size at which "Compact at 400K" compacts a chat after a reply. A busy chat
// otherwise grew until the CLI's own limit (about 1M for Claude) and re-read all of it on every step: one turn,
// 43 steps at 290-390K each, 14.8M input tokens (4 Nov).
const compactEarlyTokens = 400_000

// compactEarlyQuiet is how long a chat must stay quiet after a reply before "Compact at 400K" compacts it.
const compactEarlyQuiet = time.Minute

func compactEarlyHint() string {
	return fmt.Sprintf("About a minute after a reply ends with a chat over %dK tokens, it is summarised, so each next step reads less. For all your chats; off by default.", compactEarlyTokens/1000)
}

// compactEarlyAfterTurn compacts a chat whose person turned "Compact at 400K" on, once its reply has ended with the
// conversation over compactEarlyTokens. The same compaction as "Compact now", by every CLI that can compact.
func (api *StreamingAPI) compactEarlyAfterTurn(sessionID, personUser string) {
	if api == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	owner := api.idleCompactOwner(sessionID, personUser)
	if !loadCompactionPreferences(context.Background(), owner).compactEarly() {
		return
	}
	tab, found := chatContextTabForSession(context.Background(), owner, sessionID)
	if !found {
		// Every give-up says why: chats grew 19K -> 419K with no compact_early line at all (PLAT-746-855).
		log.Printf("[IDLE_COMPACT] session=%s owner=%s action=skip reason=compact_early_no_tab", sessionID, owner)
		return
	}
	followed := func() (provider string, lastPerson time.Time) {
		idleCompacts.mu.Lock()
		defer idleCompacts.mu.Unlock()
		if c := idleCompacts.chats[sessionID]; c != nil {
			return c.provider, c.lastPerson
		}
		return "", time.Time{}
	}
	provider, person := followed()
	if provider == "" {
		// The idle tracker is empty after an app restart; a blank provider read the chat as 0 tokens and skipped a
		// 360K chat (27 Nov, compact_early_below_mark tokens=0). The chat's saved runtime knows its provider.
		provider, _, _, _ = chatContextRuntime(owner, tab)
	}
	tokens, _, _ := api.chatContextUsage(sessionID, provider, "", false)
	if tokens < compactEarlyTokens {
		log.Printf("[IDLE_COMPACT] session=%s provider=%s owner=%s tokens=%d action=skip reason=compact_early_below_mark", sessionID, provider, owner, tokens)
		return
	}
	// Wait for a quiet chat: the person is often still reading the reply or typing the next message, and a
	// compaction then makes them wait (4 Nov: 20 s after a reply, the next message waited behind it).
	time.Sleep(compactEarlyQuiet)
	if _, latest := followed(); !latest.Equal(person) || api.chatContextBusy(owner, sessionID) != "" {
		log.Printf("[IDLE_COMPACT] session=%s provider=%s owner=%s tokens=%d action=skip reason=compact_early_chat_active", sessionID, provider, owner, tokens)
		return // the next reply's end checks again
	}
	log.Printf("[IDLE_COMPACT] session=%s provider=%s owner=%s tokens=%d action=compact reason=compact_early", sessionID, provider, owner, tokens)
	api.compactChatAfterTurn(owner, tab)
}

// compactChatAfterTurn waits (up to 15 minutes) for the chat's turns to end, then compacts it once.
func (api *StreamingAPI) compactChatAfterTurn(owner string, tab chatContextTab) {
	sessionID := tab.Record.SessionID
	deadline := time.Now().Add(15 * time.Minute)
	for time.Now().Before(deadline) {
		time.Sleep(3 * time.Second)
		if api.chatContextBusy(owner, sessionID) == "" {
			status, message := api.compactChatNow(owner, tab, false)
			log.Printf("[IDLE_COMPACT] session=%s owner=%s compact_now after turn status=%d %s", sessionID, owner, status, message)
			return
		}
	}
	log.Printf("[IDLE_COMPACT] session=%s owner=%s action=skip reason=compact_now_wait_exceeded", sessionID, owner)
}

// chatContextRequest is the body of POST /api/chat-context. Each field is optional; action runs after the
// switches are saved.
type chatContextRequest struct {
	SessionID      string `json:"session_id"`
	IdleCompaction *bool  `json:"idle_compaction,omitempty"`
	CompactEarly   *bool  `json:"compact_early,omitempty"`
	ClaudeTerminal *bool  `json:"claude_terminal,omitempty"`
	// AccessMode: project, auto_review or full_access (chat_access_mode.go).
	AccessMode *string `json:"access_mode,omitempty"`
	// ReplyStyle and NextSteps: chat_reply_style.go.
	ReplyStyle *string `json:"reply_style,omitempty"`
	NextSteps  *bool   `json:"next_steps,omitempty"`
	// UnrelatedTask: ask, new_tab or here (chat_reply_style.go).
	UnrelatedTask *string `json:"unrelated_task,omitempty"`
	// GoalPlan is Suggest Goal or Plan first on the next-steps card; like the other Replies settings it is the
	// person's for all their chats.
	GoalPlan *bool `json:"goal_plan,omitempty"`
	// TrackSteps asks the agent to keep a to-do list for longer work (chat_reply_style.go); the person's, for all chats.
	TrackSteps *bool `json:"track_steps,omitempty"`
	// MessageLimit is this chat's limit for each message (message_limit.go); 0 is no limit.
	MessageLimit *chatMessageLimitRequest `json:"message_limit,omitempty"`
	// Worker sends this chat's questions to its parent chat instead of the person (worker_chats.go).
	Worker *bool `json:"worker,omitempty"`
	// WorkerForwardMinutes is how long the worker's questions wait on the person before going to its parent:
	// 0 (off), 5, 10 or 15 (worker_forward.go).
	WorkerForwardMinutes *int `json:"worker_forward_minutes,omitempty"`
	// NextMessageLimit is ⌥↵: a limit for the next message only, which replaces the chat's own for that message.
	NextMessageLimit *chatMessageLimitRequest `json:"next_message_limit,omitempty"`
	Action           string                   `json:"action,omitempty"` // "compact", "switch_after_reply", "cancel_switch", "switch_and_continue"
	// Switch is the model for action switch_after_reply or switch_and_continue.
	Switch *chatModelSwitchRequest `json:"switch,omitempty"`
	// fromTool marks an agent tool's call (chatContextArgs): it can lower the chat's access, never raise it.
	fromTool bool
}

// applyChatContext changes one of the caller's own chats and answers with its view. The status is the HTTP status.
// afterTurn is set for the chat's own tool, called from inside the reply it would otherwise wait for.
func (api *StreamingAPI) applyChatContext(ctx context.Context, owner string, input chatContextRequest, afterTurn bool) (int, map[string]any) {
	tab, found := chatContextTabForSession(ctx, owner, input.SessionID)
	if !found {
		return http.StatusNotFound, map[string]any{"error": "Only this chat's owner can change its context options."}
	}
	runtimeChanged := input.ClaudeTerminal != nil && *input.ClaudeTerminal != tab.Identity.ClaudeTerminal
	if runtimeChanged {
		// The running Claude keeps its transport until it is relaunched; switch between turns only.
		if busy := api.chatContextBusy(owner, tab.Record.SessionID); busy != "" && !afterTurn {
			return http.StatusConflict, map[string]any{"error": busy}
		}
	}
	if input.IdleCompaction != nil || input.CompactEarly != nil {
		// The person's own setting, for all their chats in every Crew.
		if _, err := saveCompactionPreferences(ctx, owner, input.IdleCompaction, input.CompactEarly); err != nil {
			return http.StatusServiceUnavailable, map[string]any{"error": "Could not save your compaction setting. Try again."}
		}
	}
	if input.ClaudeTerminal != nil {
		identity, err := defaultProductConversationRegistryStore().setChatContextOptions(ctx, owner, tab.ProfileID, tab.Record.ConversationKey, chatContextChange{ClaudeTerminal: input.ClaudeTerminal}, owner)
		if err != nil {
			return http.StatusUnprocessableEntity, map[string]any{"error": err.Error()}
		}
		tab.Identity = identity
	}
	if input.AccessMode != nil {
		changed, err := setChatAccessMode(ctx, owner, tab, *input.AccessMode, input.fromTool)
		if err != nil {
			return http.StatusUnprocessableEntity, map[string]any{"error": err.Error()}
		}
		tab = changed
	}
	if input.ReplyStyle != nil || input.NextSteps != nil || input.UnrelatedTask != nil || input.GoalPlan != nil || input.TrackSteps != nil {
		changed, err := setChatReplies(ctx, owner, tab, chatRepliesChange{ReplyStyle: input.ReplyStyle, NextSteps: input.NextSteps, UnrelatedTask: input.UnrelatedTask, GoalPlan: input.GoalPlan, TrackSteps: input.TrackSteps})
		if err != nil {
			return http.StatusUnprocessableEntity, map[string]any{"error": err.Error()}
		}
		tab = changed
	}
	if input.Worker != nil {
		wasWorker := tab.Identity.workerOn()
		identity, err := defaultProductConversationRegistryStore().setChatContextOptions(ctx, owner, tab.ProfileID, tab.Record.ConversationKey, chatContextChange{Worker: input.Worker}, owner)
		if err != nil {
			return http.StatusUnprocessableEntity, map[string]any{"error": err.Error()}
		}
		tab.Identity = identity
		if wasWorker != identity.workerOn() {
			go api.tellWorkerChange(context.WithoutCancel(ctx), owner, tab, identity.workerOn(), true)
		}
	}
	if input.WorkerForwardMinutes != nil {
		if strings.TrimSpace(tab.Identity.ForkedFrom) == "" {
			log.Printf("[WORKER_FORWARD] event=setting_refused chat=%s reason=no_parent", tab.Record.ConversationKey)
			return http.StatusUnprocessableEntity, map[string]any{"error": "Only a chat under another agent can send its questions there."}
		}
		identity, err := defaultProductConversationRegistryStore().setChatContextOptions(ctx, owner, tab.ProfileID, tab.Record.ConversationKey, chatContextChange{ForwardMinutes: input.WorkerForwardMinutes}, owner)
		if err != nil {
			return http.StatusUnprocessableEntity, map[string]any{"error": err.Error()}
		}
		tab.Identity = identity
		log.Printf("[WORKER_FORWARD] event=setting chat=%s minutes=%d", tab.Record.ConversationKey, workerForwardMinutes(identity))
	}
	if input.MessageLimit != nil {
		changed, err := setChatMessageLimit(ctx, owner, tab, *input.MessageLimit)
		if err != nil {
			return http.StatusUnprocessableEntity, map[string]any{"error": err.Error()}
		}
		tab = changed
	}
	if input.NextMessageLimit != nil {
		if err := setNextMessageLimit(owner, tab.Record.SessionID, *input.NextMessageLimit); err != nil {
			return http.StatusUnprocessableEntity, map[string]any{"error": err.Error()}
		}
	}
	if runtimeChanged && !afterTurn {
		// The next message launches Claude on the chosen transport and resumes the same conversation; a change
		// made from inside a reply is relaunched by that next message (prepareProductConversationTurn).
		retireProductCodingCLI(tab.Record.SessionID, "claude runtime changed")
		// The old pane belongs to the other transport: hide it so the terminal view says it starts with the
		// next message instead of showing a closed pane as this chat's terminal. A new pane shows again.
		api.hideMainTerminals(tab.Record.SessionID)
	}
	status, message, starter := http.StatusOK, "", ""
	if runtimeChanged && !afterTurn && tab.Identity.ClaudeTerminal {
		var needsStarter bool
		message, needsStarter = api.startClaudeTerminalNow(owner, tab)
		if needsStarter {
			// Nothing to start the terminal from yet (a new chat, or none since the server started): the
			// screen sends this short message for the person, and that turn opens Claude in the terminal.
			starter = claudeTerminalStarterMessage
			message = ""
		}
	}
	switch strings.TrimSpace(input.Action) {
	case "":
	case "compact":
		status, message = api.compactChatNow(owner, tab, afterTurn)
	case "switch_after_reply", "cancel_switch", "switch_and_continue":
		if input.fromTool {
			return http.StatusBadRequest, map[string]any{"error": "Choose compact."}
		}
		if input.Action == "cancel_switch" {
			cancelChatModelSwitch(tab.Record.SessionID)
		} else if input.Switch == nil {
			return http.StatusBadRequest, map[string]any{"error": "Choose the model to switch to."}
		} else if input.Action == "switch_and_continue" {
			status, message, starter = api.switchChatAccountAndContinue(ctx, owner, tab, *input.Switch)
			if status < http.StatusBadRequest {
				if updated, ok := chatContextTabForSession(ctx, owner, tab.Record.SessionID); ok {
					tab = updated
				}
			}
		} else {
			status, message = api.switchModelAfterReply(ctx, owner, tab, *input.Switch)
		}
	default:
		return http.StatusBadRequest, map[string]any{"error": "Choose compact."}
	}
	out := map[string]any{"context": api.chatContextViewFor(ctx, owner, tab)}
	if status >= http.StatusBadRequest {
		out["error"] = message
	} else if message != "" {
		out["message"] = message
	}
	if starter != "" {
		out["starter_message"] = starter
	}
	return status, out
}

// claudeTerminalStarterMessage is sent for the person when they switch the terminal on and it has no turn to
// start from, so the terminal opens at once instead of waiting for a message.
const claudeTerminalStarterMessage = "Hi"

// handleChatContext reads (GET ?session_id=) or changes (POST) the context options of the caller's own chat.
func (api *StreamingAPI) handleChatContext(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	owner := productWorkspaceUserID(r.Context())
	if r.Method == http.MethodGet {
		sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
		if strings.HasPrefix(sessionID, pairedMacSessionPrefix) && api.routeCrewMacChatContext(w, r, sessionID, nil) {
			return
		}
		tab, found := chatContextTabForSession(r.Context(), owner, sessionID)
		if !found {
			writeAgentProfileError(w, http.StatusNotFound, "Only this chat's owner can see its context options.")
			return
		}
		writeAgentProfileJSON(w, http.StatusOK, map[string]any{"context": api.chatContextViewFor(r.Context(), owner, tab)})
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxAgentProfileRequestBytes))
	var input chatContextRequest
	if err != nil || json.Unmarshal(rawBody, &input) != nil || strings.TrimSpace(input.SessionID) == "" {
		writeAgentProfileError(w, http.StatusBadRequest, "send the chat's session_id and what to change")
		return
	}
	if strings.HasPrefix(strings.TrimSpace(input.SessionID), pairedMacSessionPrefix) && api.routeCrewMacChatContext(w, r, strings.TrimSpace(input.SessionID), rawBody) {
		return
	}
	status, out := api.applyChatContext(r.Context(), owner, input, false)
	writeAgentProfileJSON(w, status, out)
}

// chatContextArgs reads the switches of a models/sessions tool call (idle_compaction, claude_terminal): a
// boolean, or "true"/"false" text from callers that pass every argument as a string.
func chatContextArgs(args map[string]any) (chatContextRequest, error) {
	out := chatContextRequest{fromTool: true}
	if value, exists := args["access_mode"]; exists && value != nil {
		mode, ok := value.(string)
		if !ok {
			return out, fmt.Errorf("access_mode must be auto or auto_review")
		}
		if strings.TrimSpace(mode) != "" {
			out.AccessMode = &mode
		}
	}
	if value, exists := args["reply_style"]; exists && value != nil {
		style, ok := value.(string)
		if !ok {
			return out, fmt.Errorf("reply_style must be one of %s", strings.Join(chatReplyStyles, ", "))
		}
		out.ReplyStyle = &style
	}
	if value, exists := args["unrelated_task"]; exists && value != nil {
		choice, ok := value.(string)
		if !ok {
			return out, fmt.Errorf("unrelated_task must be one of %s", strings.Join(chatUnrelatedTaskChoices, ", "))
		}
		if strings.TrimSpace(choice) != "" {
			out.UnrelatedTask = &choice
		}
	}
	if value, exists := args["message_limit"]; exists && value != nil {
		raw, err := json.Marshal(value)
		var limit chatMessageLimitRequest
		if err != nil || json.Unmarshal(raw, &limit) != nil {
			return out, fmt.Errorf("message_limit must be {\"usd\": dollars, \"steps\": count}; 0 is no limit")
		}
		out.MessageLimit = &limit
	}
	if value, exists := args["worker_forward_minutes"]; exists && value != nil {
		var minutes int
		switch v := value.(type) {
		case float64:
			minutes = int(v)
		case int:
			minutes = v
		case string:
			parsed, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return out, fmt.Errorf("worker_forward_minutes must be 0, 5, 10 or 15")
			}
			minutes = parsed
		default:
			return out, fmt.Errorf("worker_forward_minutes must be 0, 5, 10 or 15")
		}
		out.WorkerForwardMinutes = &minutes
	}
	for name, target := range map[string]**bool{"idle_compaction": &out.IdleCompaction, "compact_early": &out.CompactEarly, "claude_terminal": &out.ClaudeTerminal, "next_steps": &out.NextSteps, "goal_plan": &out.GoalPlan, "track_steps": &out.TrackSteps, "worker": &out.Worker} {
		value, exists := args[name]
		if !exists || value == nil {
			continue
		}
		switch v := value.(type) {
		case bool:
			*target = &v
		case string:
			if strings.TrimSpace(v) == "" {
				continue
			}
			parsed, perr := strconv.ParseBool(strings.TrimSpace(v))
			if perr != nil {
				return out, fmt.Errorf("%s must be true or false", name)
			}
			*target = &parsed
		default:
			return out, fmt.Errorf("%s must be true or false", name)
		}
	}
	return out, nil
}

func (r chatContextRequest) changesSwitch() bool {
	return r.IdleCompaction != nil || r.CompactEarly != nil || r.ClaudeTerminal != nil || r.AccessMode != nil || r.ReplyStyle != nil || r.NextSteps != nil || r.UnrelatedTask != nil || r.GoalPlan != nil || r.TrackSteps != nil || r.MessageLimit != nil || r.Worker != nil || r.WorkerForwardMinutes != nil
}

// externalChatContext answers an MCP call that changes one of the caller's chats, with the same checks as the screen.
func (api *StreamingAPI) externalChatContext(w http.ResponseWriter, r *http.Request, sessionID string, input chatContextRequest) {
	input.SessionID = sessionID
	status, out := api.applyChatContext(r.Context(), productWorkspaceUserID(r.Context()), input, false)
	if status >= http.StatusBadRequest {
		message, _ := out["error"].(string)
		externalError(w, status, "chat_context", message)
		return
	}
	externalJSON(w, out)
}

// hideMainTerminals hides the chat's main-agent panes from the terminal view (presentation only; the
// terminal store shows a pane again when it has new activity).
func (api *StreamingAPI) hideMainTerminals(sessionID string) {
	if api.terminalStore == nil {
		return
	}
	for _, snapshot := range api.terminalStore.List(sessionID) {
		if terminalSnapshotIsMainAgent(snapshot) {
			api.terminalStore.Dismiss(snapshot.TerminalID)
		}
	}
}

// compactEarlyClaudeWindow is Claude Code's own auto-compact window for a chat with "Compact at 400K" on. Claude then
// compacts by itself when the conversation nears it (the window less its summary buffer), also in the middle of a
// turn and in a chat that is never quiet. The after-reply check above waits for a quiet minute, and a chat with
// messages queued back to back never had one: it grew to 678K (5 Nov, 0 automatic compactions in 300-678K).
const compactEarlyClaudeWindow = 445_000

// claudeAutoCompactWindowEnv is the Claude Code variable that carries compactEarlyClaudeWindow.
const claudeAutoCompactWindowEnv = "CLAUDE_CODE_AUTO_COMPACT_WINDOW"

// applyCompactEarlyToClaude starts Claude Code with that window when the chat's owner has "Compact at 400K" on. The
// setting takes effect when Claude next starts for this chat.
func (api *StreamingAPI) applyCompactEarlyToClaude(cfg *agent.LLMAgentConfig, sessionID, personUser string) {
	if cfg == nil || !strings.EqualFold(strings.TrimSpace(string(cfg.Provider)), "claude-code") || strings.TrimSpace(sessionID) == "" {
		return
	}
	owner := api.idleCompactOwner(sessionID, personUser)
	if !loadCompactionPreferences(context.Background(), owner).compactEarly() {
		return
	}
	if cfg.CodingAgentSecretEnvironment == nil {
		cfg.CodingAgentSecretEnvironment = map[string]string{}
	}
	cfg.CodingAgentSecretEnvironment[claudeAutoCompactWindowEnv] = strconv.Itoa(compactEarlyClaudeWindow)
	log.Printf("[IDLE_COMPACT] session=%s owner=%s action=claude_auto_compact_window window=%d", sessionID, owner, compactEarlyClaudeWindow)
}

// compactBeforeQueuedAttempts remembers when a chat last compacted between queued messages, so a failed or skipped
// compaction is not retried before every message.
var compactBeforeQueuedAttempts sync.Map

// compactBeforeQueuedTurn starts "Compact at 400K"'s compaction ahead of the next queued message when the chat is
// over the mark: the after-reply check waits for a quiet minute, which a chat with messages back to back never has.
// Every coding CLI; Claude Code also compacts by itself near the mark (applyCompactEarlyToClaude). It reports true
// when the compaction holds the chat; its turn's end kicks the queue again.
func (api *StreamingAPI) compactBeforeQueuedTurn(sessionID string) bool {
	if api == nil {
		return false
	}
	if last, ok := compactBeforeQueuedAttempts.Load(sessionID); ok && time.Since(last.(time.Time)) < 10*time.Minute {
		return false
	}
	chat, _, refusal := chatCompactRefusal(sessionID)
	owner := api.idleCompactOwner(sessionID, chat.personUser)
	if refusal != "" {
		if tab, found := chatContextTabForSession(context.Background(), owner, sessionID); found {
			chat, _, refusal = api.compactChatState(owner, tab)
			owner = api.idleCompactOwner(sessionID, chat.personUser)
		}
	}
	if refusal != "" || idleCompacts.running(sessionID) != nil {
		return false
	}
	if !loadCompactionPreferences(context.Background(), owner).compactEarly() {
		return false
	}
	if api.sessionAwaitsBackgroundResults(sessionID) || len(claudeBackgroundTasks(sessionID)) > 0 {
		return false // background work would lose its results
	}
	tokens, _, _ := api.chatContextUsage(sessionID, chat.provider, "", false)
	if tokens < compactEarlyTokens {
		return false
	}
	run := newIdleCompactRun()
	run.beforeQueued = true
	if !api.reserveQueuedCompaction(sessionID, run) {
		return false
	}
	log.Printf("[IDLE_COMPACT] session=%s provider=%s owner=%s tokens=%d action=compact reason=compact_early_before_queued", sessionID, chat.provider, owner, tokens)
	go func() {
		api.runIdleCompaction(sessionID, owner, chat, tokens, 0, run)
		api.kickConversationTurnQueue(sessionID) // the queued messages go on after it
	}()
	return true
}

// reserveQueuedCompaction transfers the queue reservation to compaction before
// any request can observe dispatch_pending as a competing turn.
func (api *StreamingAPI) reserveQueuedCompaction(sessionID string, run *idleCompactRun) bool {
	if !idleCompacts.start(sessionID, run, math.MaxInt, time.Now()) {
		return false
	}
	compactBeforeQueuedAttempts.Store(sessionID, time.Now())
	api.conversationTurnQueueMu.Lock()
	delete(api.conversationTurnQueueDraining, sessionID)
	api.conversationTurnQueueMu.Unlock()
	return true
}

// A reserved pre-queue compaction must precede the backlog, not yield to it.
// All other new turns preserve the existing queued-message ordering.
func shouldYieldToConversationBacklog(ctx context.Context) bool {
	if conversationTurnQueueExecution(ctx) {
		return false
	}
	run := idleCompactRunFromContext(ctx)
	return run == nil || !run.beforeQueued
}
