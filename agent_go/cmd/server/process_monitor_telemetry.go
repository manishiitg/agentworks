package server

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
)

const (
	processMonitorCostCacheTTL        = 5 * time.Second
	processMonitorIdleCostCacheTTL    = 2 * time.Minute
	processMonitorGitCacheTTL         = 10 * time.Second
	processMonitorGitProbeTimeout     = 400 * time.Millisecond
	processMonitorGitColdBudget       = 40 * time.Millisecond
	processMonitorStuckThreshold      = 10 * time.Minute
	processMonitorLoopTailEvents      = 40
	processMonitorLoopRepeatLimit     = 4
	processMonitorTurnCountScanEvents = 500
)

type processMonitorCostSnapshot struct {
	since       time.Time
	seq         int64
	inMemory    bool
	ledgerRev   uint64
	hasLedger   bool
	turnCount   int
	totalTokens int64
	costUSD     float64
	fetchedAt   time.Time
	// revision and settled: see cachedUserInputState. settled also needs a clean ledger read.
	revision uint64
	settled  bool
}

type processMonitorGitSnapshot struct {
	branch       string
	touchedFiles int
	fetchedAt    time.Time
}

var (
	processMonitorCostCache     sync.Map // sessionID -> processMonitorCostSnapshot
	processMonitorGitCache      sync.Map // dir -> processMonitorGitSnapshot
	processMonitorGitRefreshing sync.Map // dir -> struct{}
	processMonitorGitColdFlight singleflight.Group
)

// populateProcessMonitorTelemetry fills the live Process Monitor fields on
// ActiveSessionInfo (#4895): turns, tokens, cost, git branch / touched files,
// and stuck/looping status. Every lookup is bounded and short-TTL cached so
// polling stays cheap even with 10+ parallel agents.
func (api *StreamingAPI) populateProcessMonitorTelemetry(info *ActiveSessionInfo) {
	if api == nil || info == nil || strings.TrimSpace(info.SessionID) == "" {
		return
	}
	now := time.Now()
	live := sessionNeedsLiveProcessMetrics(info)
	api.populateSessionCostTelemetry(info, now, live)
	if live {
		populateSessionGitTelemetry(info, now)
		info.StuckReason = api.deriveSessionStuckReason(info, now)
		if info.StuckReason != "" {
			logOnChange("process_monitor|stuck|"+info.SessionID, "[PROCESS_MONITOR] event=stuck_detected session=%s reason=%q", info.SessionID, info.StuckReason)
		}
		if info.HasRunningBackgroundAgents {
			if bgStep := api.runningBackgroundAgentStep(info.SessionID); bgStep != "" && (strings.TrimSpace(info.CurrentExecutionName) == "" || isSyntheticRestartNotice(info.CurrentExecutionName)) {
				info.CurrentExecutionName = bgStep
			}
		}
		if (strings.TrimSpace(info.CurrentExecutionName) == "" || isSyntheticRestartNotice(info.CurrentExecutionName)) && api.eventStore != nil {
			info.CurrentExecutionName = api.liveTail(info.SessionID).step
		}
	}
}

func sessionNeedsLiveProcessMetrics(info *ActiveSessionInfo) bool {
	if info == nil {
		return false
	}
	if info.NeedsUserInput || info.HasRunningBackgroundAgents {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(info.DisplayStatus)) {
	case "busy":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(info.Status)) {
	case "running", "active", "in_progress", "waiting", "waiting_feedback":
		return true
	default:
		return false
	}
}

func sessionTelemetryWindowStart(info *ActiveSessionInfo, now time.Time) time.Time {
	if info != nil && info.RuntimeState != nil && !info.RuntimeState.StartedAt.IsZero() {
		return info.RuntimeState.StartedAt
	}
	local := now.In(costledger.DayLocation())
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location())
}

func (api *StreamingAPI) populateSessionCostTelemetry(info *ActiveSessionInfo, now time.Time, live bool) {
	sessionID := strings.TrimSpace(info.SessionID)
	since := sessionTelemetryWindowStart(info, now)
	var seq int64
	var inMemory bool
	if api.eventStore != nil {
		seq, inMemory = api.eventStore.LastSequenceNoHydrate(sessionID)
	}
	var ledgerRev uint64
	hasLedger := api.costLedger != nil
	if hasLedger {
		ledgerRev = api.costLedger.SessionRevision(sessionID)
	}
	ttl := processMonitorCostCacheTTL
	if !live {
		ttl = processMonitorIdleCostCacheTTL
	}
	if cached, ok := processMonitorCostCache.Load(sessionID); ok {
		snap := cached.(processMonitorCostSnapshot)
		// When the cost ledger is active and already tracks calls, key freshness on
		// ledgerRev (bumped only on cost writes) rather than streaming event seq,
		// which advances dozens of times per second during an active turn and used
		// to bust the cache on every header-summary poll.
		ledgerFresh := hasLedger && snap.hasLedger && snap.ledgerRev == ledgerRev && (snap.turnCount > 0 || now.Sub(snap.fetchedAt) < ttl || api.turnScanStillHolds(sessionID, snap, seq, inMemory))
		seqFresh := !hasLedger && !snap.hasLedger && snap.seq == seq && snap.inMemory == inMemory && now.Sub(snap.fetchedAt) < ttl
		if snap.since.Equal(since) && (ledgerFresh || seqFresh) {
			info.TurnCount = snap.turnCount
			info.TotalTokens = snap.totalTokens
			info.CostUSD = snap.costUSD
			return
		}
	}

	var snap processMonitorCostSnapshot
	snap.since = since
	snap.seq = seq
	snap.inMemory = inMemory
	snap.ledgerRev = ledgerRev
	snap.hasLedger = hasLedger
	snap.fetchedAt = now

	ledgerRead := true
	if api.costLedger != nil {
		activity, err := api.costLedger.SessionActivitySince(sessionID, since)
		ledgerRead = err == nil
		if ledgerRead {
			snap.costUSD = activity.TotalUSD
			snap.totalTokens = activity.TotalTokens
			snap.turnCount = activity.Calls
		}
	}

	if snap.turnCount == 0 && api.eventStore != nil {
		// Scan bounded tail without hydrating evicted sessions from SQLite.
		turns := 0
		revision, hasRevision := api.eventStore.DurableRevision(sessionID)
		_, _, err := api.eventStore.VisitLastEventsNoHydrateChecked(sessionID, processMonitorTurnCountScanEvents, func(ev events.Event) bool {
			if !since.IsZero() && !ev.Timestamp.IsZero() && ev.Timestamp.Before(since) {
				return false
			}
			switch strings.ToLower(strings.TrimSpace(ev.Type)) {
			case "user_message", "llm_generation_end":
				turns++
			}
			return true
		})
		snap.turnCount = turns
		snap.revision = revision
		snap.settled = hasRevision && err == nil && ledgerRead
	}

	processMonitorCostCache.Store(sessionID, snap)
	info.TurnCount = snap.turnCount
	info.TotalTokens = snap.totalTokens
	info.CostUSD = snap.costUSD
}

// turnScanStillHolds reports whether a zero turn count still stands because the chat's events have not changed. Without
// it every idle chat with no turns today had 500 saved events read again each time the count expired (#8700).
func (api *StreamingAPI) turnScanStillHolds(sessionID string, snap processMonitorCostSnapshot, seq int64, inMemory bool) bool {
	if !snap.settled || snap.inMemory != inMemory {
		return false
	}
	if inMemory {
		return snap.seq == seq
	}
	return api.eventStore.DiskTailUnchanged(sessionID, snap.revision)
}

func countSessionTurnsFromEvents(raw []events.Event, since time.Time) int {
	turns := 0
	for _, ev := range raw {
		if !since.IsZero() && !ev.Timestamp.IsZero() && ev.Timestamp.Before(since) {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(ev.Type)) {
		case "user_message", "llm_generation_end":
			turns++
		}
	}
	return turns
}

func resolveSessionGitDir(info *ActiveSessionInfo) string {
	if info == nil {
		return ""
	}
	if cfg := common.GetSessionShellConfig(info.SessionID); cfg != nil {
		if dir := strings.TrimSpace(cfg.WorkingDir); dir != "" {
			if st, err := os.Stat(dir); err == nil && st.IsDir() {
				return dir
			}
		}
	}
	if dir := strings.TrimSpace(info.WorkspacePath); dir != "" {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir
		}
	}
	return ""
}

func probeSessionGitTelemetry(dir string, now time.Time) processMonitorGitSnapshot {
	snap := processMonitorGitSnapshot{fetchedAt: now}
	ctx, cancel := context.WithTimeout(context.Background(), processMonitorGitProbeTimeout)
	defer cancel()
	if out, err := workspaceGitCommand(ctx, dir, "status", "--porcelain=v2", "--branch", "-z").Output(); err == nil {
		repo := parseWorkspaceGitStatus(out)
		branch := strings.TrimSpace(repo.Branch)
		if branch == "(detached)" && len(repo.oid) >= 7 {
			branch = repo.oid[:7]
		}
		if branch != "" && branch != "(detached)" {
			snap.branch = branch
		}
		snap.touchedFiles = len(repo.Files)
	}
	processMonitorGitCache.Store(dir, snap)
	return snap
}

func populateSessionGitTelemetry(info *ActiveSessionInfo, now time.Time) {
	dir := resolveSessionGitDir(info)
	if dir == "" {
		return
	}
	if cached, ok := processMonitorGitCache.Load(dir); ok {
		snap := cached.(processMonitorGitSnapshot)
		info.GitBranch = snap.branch
		info.TouchedFilesCount = snap.touchedFiles
		if now.Sub(snap.fetchedAt) >= processMonitorGitCacheTTL {
			if _, loaded := processMonitorGitRefreshing.LoadOrStore(dir, struct{}{}); !loaded {
				go func(d string) {
					defer processMonitorGitRefreshing.Delete(d)
					probeSessionGitTelemetry(d, time.Now())
				}(dir)
			}
		}
		return
	}

	ch := processMonitorGitColdFlight.DoChan(dir, func() (any, error) {
		return probeSessionGitTelemetry(dir, now), nil
	})
	timer := time.NewTimer(processMonitorGitColdBudget)
	defer timer.Stop()
	select {
	case res := <-ch:
		if res.Val != nil {
			snap := res.Val.(processMonitorGitSnapshot)
			info.GitBranch = snap.branch
			info.TouchedFilesCount = snap.touchedFiles
		}
	case <-timer.C:
		// Slow cold git probe continues in background and populates processMonitorGitCache
		// for the next poll without stalling GET /api/header-summary.
	}
}

func (api *StreamingAPI) deriveSessionStuckReason(info *ActiveSessionInfo, now time.Time) string {
	if info == nil || info.NeedsUserInput {
		return ""
	}
	running := strings.EqualFold(info.DisplayStatus, "busy") ||
		strings.EqualFold(info.Status, "running") ||
		strings.EqualFold(info.Status, "active") ||
		strings.EqualFold(info.Status, "in_progress")
	if !running {
		return ""
	}

	if api.eventStore != nil {
		if api.liveTail(info.SessionID).looping {
			return "Looping"
		}
	}

	// Sessions intentionally waiting on a running background agent/watcher (e.g. a
	// deploy watcher) are not stuck just because the parent turn is idle (#5067).
	if info.HasRunningBackgroundAgents {
		return ""
	}

	var lastProgress time.Time
	switch {
	case info.RuntimeState != nil && !info.RuntimeState.LastProgressAt.IsZero():
		lastProgress = info.RuntimeState.LastProgressAt
	case !info.LastWorkedAt.IsZero():
		lastProgress = info.LastWorkedAt
	case !info.LastActivity.IsZero():
		lastProgress = info.LastActivity
	}
	if !lastProgress.IsZero() && now.Sub(lastProgress) >= processMonitorStuckThreshold {
		return "No progress >10m"
	}
	return ""
}

// liveTailState is what the newest events of a live chat say: the same tool failing over and over, and the current step.
type liveTailState struct {
	looping  bool
	step     string
	revision uint64
}

// processMonitorLiveTails holds the answer for live chats whose events are only on disk, until their journal changes.
// Both callers run on every poll, so each poll read and decoded the same 40 saved events twice (#8700).
var processMonitorLiveTails sync.Map // sessionUserInputCacheKey -> liveTailState

func (api *StreamingAPI) liveTail(sessionID string) liveTailState {
	key := sessionUserInputCacheKey{store: api.eventStore, sessionID: sessionID}
	if _, inMemory := api.eventStore.LastSequenceNoHydrate(sessionID); inMemory {
		processMonitorLiveTails.Delete(key)
	} else if cached, ok := processMonitorLiveTails.Load(key); ok {
		if state := cached.(liveTailState); api.eventStore.DiskTailUnchanged(sessionID, state.revision) {
			return state
		}
	}
	revision, hasRevision := api.eventStore.DurableRevision(sessionID)
	tail := make([]events.Event, 0, processMonitorLoopTailEvents)
	inMemory, _, err := api.eventStore.VisitLastEventsNoHydrateChecked(sessionID, processMonitorLoopTailEvents, func(ev events.Event) bool {
		tail = append(tail, ev)
		return true
	})
	slices.Reverse(tail)
	state := liveTailState{looping: detectToolCallLoop(tail), step: deriveLiveExecutionStep(tail), revision: revision}
	if !inMemory && hasRevision && err == nil {
		processMonitorLiveTails.Store(key, state)
	}
	return state
}

// detectToolCallLoop returns true when the tail of a session's events shows the
// same tool failing consecutively without a successful tool_call_end or turn reset.
func detectToolCallLoop(raw []events.Event) bool {
	if len(raw) == 0 {
		return false
	}
	start := len(raw) - processMonitorLoopTailEvents
	if start < 0 {
		start = 0
	}
	lastTool := ""
	streak := 0
	for _, ev := range raw[start:] {
		evType := strings.ToLower(strings.TrimSpace(ev.Type))
		if evType == "tool_call_end" || evType == "user_message" || evType == "turn_complete" || evType == "agent_end" {
			lastTool = ""
			streak = 0
			continue
		}
		if evType != "tool_call_error" {
			continue
		}
		name := extractToolNameFromEvent(ev)
		if name == "" {
			name = strings.TrimSpace(ev.Error)
		}
		if name == "" {
			name = "tool"
		}
		if name == lastTool {
			streak++
		} else {
			lastTool = name
			streak = 1
		}
	}
	return streak >= processMonitorLoopRepeatLimit
}

func isSyntheticRestartNotice(text string) bool {
	trimmed := strings.TrimSpace(text)
	return strings.HasPrefix(trimmed, "[Background command stopped]") ||
		strings.HasPrefix(trimmed, "[App restarted")
}

func (api *StreamingAPI) runningBackgroundAgentStep(sessionID string) string {
	if api == nil || api.bgAgentRegistry == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	var bestName string
	var bestStarted time.Time
	for _, agent := range api.bgAgentRegistry.GetAll(sessionID) {
		if agent == nil {
			continue
		}
		snap := agent.GetSnapshot()
		if !strings.EqualFold(strings.TrimSpace(string(snap.Status)), "running") {
			continue
		}
		name := strings.TrimSpace(snap.Name)
		if name == "" {
			continue
		}
		if bestName == "" || snap.CreatedAt.After(bestStarted) {
			bestName = name
			bestStarted = snap.CreatedAt
		}
	}
	return bestName
}

// deriveLiveExecutionStep extracts a short single-line label of what an active
// session is currently doing (latest tool call or current turn prompt) from the
// tail of its in-memory event stream.
func deriveLiveExecutionStep(raw []events.Event) string {
	if len(raw) == 0 {
		return ""
	}
	start := len(raw) - processMonitorLoopTailEvents
	if start < 0 {
		start = 0
	}
	for i := len(raw) - 1; i >= start; i-- {
		ev := raw[i]
		evType := strings.ToLower(strings.TrimSpace(ev.Type))
		switch evType {
		case "turn_complete", "agent_end":
			return ""
		case "tool_call_start":
			if name := extractToolNameFromEvent(ev); name != "" {
				return "Running " + name + "…"
			}
		case "user_message":
			if snippet := extractContentSnippetFromEvent(ev, 72); snippet != "" && !isSyntheticRestartNotice(snippet) {
				return snippet
			}
		}
	}
	return ""
}

func extractToolNameFromEvent(ev events.Event) string {
	if ev.Data != nil && ev.Data.Data != nil {
		if b, err := json.Marshal(ev.Data.Data); err == nil {
			var payload struct {
				ToolName string `json:"tool_name"`
				Name     string `json:"name"`
			}
			if json.Unmarshal(b, &payload) == nil {
				if s := strings.TrimSpace(payload.ToolName); s != "" {
					return s
				}
				if s := strings.TrimSpace(payload.Name); s != "" {
					return s
				}
			}
		}
	}
	if ev.Data != nil {
		return strings.TrimSpace(ev.Data.Component)
	}
	return ""
}

func extractContentSnippetFromEvent(ev events.Event, maxLen int) string {
	if ev.Data == nil || ev.Data.Data == nil {
		return ""
	}
	b, err := json.Marshal(ev.Data.Data)
	if err != nil {
		return ""
	}
	var payload struct {
		Content string `json:"content"`
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &payload) != nil {
		return ""
	}
	text := strings.TrimSpace(payload.Content)
	if text == "" {
		text = strings.TrimSpace(payload.Message)
	}
	if text == "" {
		return ""
	}
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > maxLen {
		return string(runes[:maxLen-1]) + "…"
	}
	return text
}
