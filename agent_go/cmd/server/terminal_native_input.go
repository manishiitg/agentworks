package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/claudecode"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/musecli"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/terminals"
	mcpagent "github.com/manishiitg/mcpagent/agent"
	unifiedevents "github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/multi-llm-provider-go/pkg/tmuxinput"
)

// One observer belongs to the provider process, not its browser viewer. It
// survives view switches and resize reconnects, and stops when tmux exits.
type nativeTerminalObserver struct {
	api                                              *StreamingAPI
	snapshot                                         terminals.Snapshot
	ready                                            chan struct{}
	pollMu                                           sync.Mutex
	mu                                               sync.Mutex
	lastAssistant                                    string
	nativeInputs                                     bool
	sessionOwnsCompletion                            bool
	primed                                           bool
	skipPrimeRead                                    bool
	initialSubmissions                               uint64
	fileStamp                                        string
	homeResolved                                     bool
	cachedNativeID                                   string
	runtime                                          claudeNativeTranscriptRuntime
	home                                             string
	provider, nativeID, workingDir, path, runtimeDir string
	users                                            []string
	nativeCounts, coveredCounts, eventCounts         map[string]int
	previous                                         []builderConversationMessage
	lastRead                                         time.Time
	nativeRecords                                    *nativeCodingRecordState
	turnSnapshot                                     string // the capture of the terminal turn now running
	done                                             chan struct{}
	stop                                             sync.Once
}

func (api *StreamingAPI) ensureNativeTerminalObserver(snapshot terminals.Snapshot) {
	if api.eventStore == nil || snapshot.SessionID == "" {
		return
	}
	api.nativeObserversMu.Lock()
	if api.nativeObservers == nil {
		api.nativeObservers = map[string]*nativeTerminalObserver{}
	}
	if existing := api.nativeObservers[snapshot.SessionID]; existing != nil {
		api.nativeObserversMu.Unlock()
		<-existing.ready
		if strings.TrimSpace(snapshot.TmuxSession) != "" {
			existing.primeOnTerminalAttach(snapshot.TmuxSession)
		}
		return
	}
	o := &nativeTerminalObserver{api: api, snapshot: snapshot, ready: make(chan struct{}), done: make(chan struct{}),
		nativeCounts: map[string]int{}, coveredCounts: map[string]int{}, eventCounts: map[string]int{}}
	api.nativeObservers[snapshot.SessionID] = o
	api.nativeObserversMu.Unlock()
	o.poll(true)
	close(o.ready)
	go o.run()
}

func (o *nativeTerminalObserver) run() {
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	defer func() {
		o.api.nativeObserversMu.Lock()
		if o.api.nativeObservers[o.snapshot.SessionID] == o {
			delete(o.api.nativeObservers, o.snapshot.SessionID)
		}
		o.api.nativeObserversMu.Unlock()
		o.pollMu.Lock()
		provider, path := o.provider, o.path
		o.pollMu.Unlock()
		if provider == "muse-cli" && path != "" {
			musecli.ReleaseNativeTranscriptCursor(path)
		}
		tmuxinput.Default.ClearInteractiveDraft(o.snapshot.TmuxSession)
	}()
	var checkedAt time.Time
	misses := 0
	for {
		select {
		case <-o.done:
			return
		case <-ticker.C:
		}
		if time.Since(checkedAt) >= 3*time.Second {
			ctx, cancel := context.WithTimeout(context.Background(), terminalTmuxActionTimeout)
			tmux := o.snapshot.TmuxSession
			_, registered := mcpagent.LookupSession(o.snapshot.SessionID)
			var err error
			if tmux != "" {
				err = runTerminalTmuxCommand(ctx, "", "has-session", "-t", tmux)
			} else if !registered {
				err = fmt.Errorf("owned runtime unavailable")
			}
			cancel()
			checkedAt = time.Now()
			if err != nil {
				misses++
			} else {
				misses = 0
			}
			if misses >= 3 {
				// Drain any committed command result before declaring it unavailable.
				// Runtime disappearance is authoritative; a normal reply end is not.
				o.poll(false)
				if o.provider == "codex-cli" {
					o.api.eventStore.EndNativeCommandsWithoutResult(o.snapshot.SessionID)
				}
				o.api.endNativeBackground(o.snapshot.SessionID, o.provider, o.nativeID)
				return
			}
		}
		o.poll(false)
		o.trackTerminalTurn()
	}
}

// trackTerminalTurn captures the files of a turn the person started by typing in a Claude terminal (the
// mod reports its turns): before when the turn starts, after when Claude is back at its prompt, so Changes
// and the reply's file card count terminal edits. A turn sent from the chat captures its own.
func (o *nativeTerminalObserver) trackTerminalTurn() {
	idle, known := claudecode.ClaudeModIdle(o.snapshot.TmuxSession)
	if !known {
		return
	}
	sessionID := o.snapshot.SessionID
	switch {
	case !idle && o.turnSnapshot == "":
		if o.api.chatTurnSnapshotActive(sessionID) {
			return
		}
		id := fmt.Sprintf("%s%s-%d", terminalTurnSnapshotPrefix, sessionID, time.Now().UnixNano())
		o.api.prepareCrewTurnSnapshot(id, sessionID, QueryRequest{})
		if _, ok := o.api.crewTurnSnapshots.Load(id); ok {
			o.turnSnapshot = id
			log.Printf("[FILE_SNAPSHOT] phase=terminal_turn_start session=%s execution=%s", sessionID, id)
		}
	case idle && o.turnSnapshot != "":
		id := o.turnSnapshot
		o.turnSnapshot = ""
		if value, ok := o.api.crewTurnSnapshots.Load(id); ok {
			snapshot := value.(*crewTurnSnapshot)
			snapshot.outputDone.Store(true)
			log.Printf("[FILE_SNAPSHOT] phase=terminal_turn_end session=%s execution=%s", sessionID, id)
			go o.api.finishCrewTurnSnapshot(snapshot)
		}
	}
}

func (o *nativeTerminalObserver) read() ([]builderConversationMessage, string, bool) {
	// The live Session handle wins over persisted runtime, including native
	// session replacements. A cold server can observe its owned saved runtime.
	owner := o.api.eventStore.GetSessionOwner(o.snapshot.SessionID)
	o.api.sessionWorkspaceMu.RLock()
	workspace := o.api.sessionWorkspaceFolders[o.snapshot.SessionID]
	o.api.sessionWorkspaceMu.RUnlock()
	if session, ok := mcpagent.LookupSession(o.snapshot.SessionID); ok {
		h := session.Snapshot()
		if h != nil {
			if h.Provider.TmuxSession != "" {
				o.api.nativeObserversMu.Lock()
				o.snapshot.TmuxSession = h.Provider.TmuxSession
				o.api.nativeObserversMu.Unlock()
			}
			o.provider, o.nativeID, o.workingDir, o.runtimeDir = string(h.Provider.Provider), h.Provider.NativeSessionID, h.Provider.WorkingDir, h.Provider.RuntimeDir
			if !o.homeResolved && h.ConnectionID != "" && owner != "" {
				if keys, err := o.api.connectionAPIKeys(context.Background(), providerAccountScope{Principal: owner, WorkspacePath: workspace}, o.provider, h.ConnectionID); err == nil {
					o.home = keys.RuntimeEnvironment["HOME"]
					o.homeResolved = true
				}
			}
		}
	}
	if o.nativeID == "" && owner != "" {
		raw, err := ReadChatHistoryConversation(owner, o.snapshot.SessionID, workspace)
		if err == nil {
			var record struct {
				UserID    string                        `json:"user_id"`
				SessionID string                        `json:"session_id"`
				Runtime   claudeNativeTranscriptRuntime `json:"runtime"`
			}
			if json.Unmarshal(raw, &record) == nil && record.UserID == owner && record.SessionID == o.snapshot.SessionID {
				o.runtime = record.Runtime
				o.provider, o.nativeID = record.Runtime.Provider, record.Runtime.ExternalSessionID
				if h := record.Runtime.AgentSessionHandle; h != nil && h.Provider != nil {
					if o.provider == "" {
						o.provider = h.Provider.Provider
					}
					if o.nativeID == "" {
						o.nativeID = h.Provider.NativeSessionID
					}
					o.workingDir = h.Provider.WorkingDir
					o.runtimeDir = h.Provider.RuntimeDir
					if h.ConnectionID != "" {
						if keys, err := o.api.connectionAPIKeys(context.Background(), providerAccountScope{Principal: owner, WorkspacePath: workspace}, o.provider, h.ConnectionID); err == nil {
							o.home = keys.RuntimeEnvironment["HOME"]
						}
					}
				}
			}
		}
	}
	// /clear, /resume or /branch typed in a Claude terminal moved it to another
	// session; its mod names the current one.
	if current := claudecode.ClaudeModCurrentSessionID(o.snapshot.TmuxSession); current != "" && current != o.nativeID {
		if current != o.cachedNativeID {
			log.Printf("[CLAUDE_MOD] terminal observer session=%s follows native session %s -> %s", o.snapshot.SessionID, o.nativeID, current)
		}
		o.nativeID = current
	}
	if o.nativeID == "" {
		return nil, "", false
	}
	var beforeStamp string
	if o.path != "" && o.cachedNativeID == o.nativeID {
		stamp := nativeTerminalFileStamp(o.path)
		beforeStamp = stamp
		if stamp != "" && stamp == o.fileStamp {
			return nil, o.path, false
		}
	}
	messages, _, path, ok, err := nativeTranscriptMessagesForBinding(o.provider, o.nativeID, o.workingDir, o.runtimeDir, o.home)
	if ok && err == nil {
		afterStamp := nativeTerminalFileStamp(path)
		o.fileStamp = ""
		if path == o.path && beforeStamp == afterStamp {
			o.fileStamp = afterStamp
		}
		o.cachedNativeID = o.nativeID
	}
	return messages, path, ok && err == nil
}

// SQLite writers can change WAL without touching the main database. Compare
// both before reparsing a complete history; idle sessions cost only stat calls.
func nativeTerminalFileStamp(path string) string {
	var stamp strings.Builder
	for _, suffix := range []string{"", "-wal"} {
		if info, err := os.Stat(path + suffix); err == nil {
			fmt.Fprintf(&stamp, "%s:%d:%d;", suffix, info.Size(), info.ModTime().UnixNano())
		}
	}
	return stamp.String()
}

type nativeTerminalPollStats struct {
	filesRead int
	bytesRead int64
	skipped   bool
}

// shouldSkipTranscriptOnPrime reports whether priming can skip reading the
// native transcript from disk: either the observer was restored at server
// startup without a live terminal viewer, or the chat has no tmux terminal.
func (o *nativeTerminalObserver) shouldSkipTranscriptOnPrime() bool {
	o.api.nativeObserversMu.Lock()
	tmux := strings.TrimSpace(o.snapshot.TmuxSession)
	o.api.nativeObserversMu.Unlock()
	return o.skipPrimeRead || tmux == ""
}

// primeOnTerminalAttach establishes the transcript baseline once a live terminal
// viewer attaches to an observer that started headless (for example after a
// server restart), before the person can submit terminal input.
func (o *nativeTerminalObserver) primeOnTerminalAttach(tmuxSession string) {
	tmuxSession = strings.TrimSpace(tmuxSession)
	if tmuxSession == "" {
		return
	}
	o.pollMu.Lock()
	defer o.pollMu.Unlock()
	o.api.nativeObserversMu.Lock()
	if o.snapshot.TmuxSession == "" {
		o.snapshot.TmuxSession = tmuxSession
	}
	o.api.nativeObserversMu.Unlock()
	o.skipPrimeRead = false
	if o.path != "" {
		return
	}
	messages, path, ok := o.read()
	if !ok {
		return
	}
	o.consume(messages, path, true)
}

func (o *nativeTerminalObserver) poll(prime bool) {
	_ = o.pollWithStats(prime)
}

func (o *nativeTerminalObserver) pollWithStats(prime bool) nativeTerminalPollStats {
	o.pollMu.Lock()
	defer o.pollMu.Unlock()
	o.api.nativeObserversMu.Lock()
	tmux := o.snapshot.TmuxSession
	o.api.nativeObserversMu.Unlock()
	hasTerminalInput := tmuxinput.Default.HasInteractiveSubmissions(tmux)
	if !hasTerminalInput && !o.hasNativeInputs() {
		if prime && o.shouldSkipTranscriptOnPrime() {
			// #7048: startup-restored and non-tmux sessions have no live
			// terminal viewer or interactive input, so skip reading transcripts
			// at prime while keeping structured coding-record polling active.
			o.pollNativeCodingRecords()
			o.primed, o.lastRead = true, time.Now()
			o.initialSubmissions = tmuxinput.Default.InteractiveSubmissionCount(tmux)
			o.eventCounts = nativeTerminalEventUserCounts(o.api.eventStore, o.snapshot.SessionID)
			for text, count := range o.eventCounts {
				o.coveredCounts[text] = count
			}
			return nativeTerminalPollStats{skipped: true}
		}
		if !prime {
			// #6831: when no interactive terminal submission has occurred, chat-initiated
			// turns already stream through the live path and consume() ignores transcript rows.
			// Skip the 400ms ReadNativeTranscript poll once primed (and for cold record-backed
			// sessions) while keeping structured coding-record polling active.
			if o.primed {
				if o.path != "" {
					logOnChangeEvery("native_obs_skip:"+o.snapshot.SessionID, logOnChangeSteady, "[NATIVE_TERMINAL] event=transcript_poll_skipped session=%s provider=%s reason=no_terminal_input", o.snapshot.SessionID, o.provider)
				}
				o.pollNativeCodingRecords()
				return nativeTerminalPollStats{skipped: true}
			}
			if _, warm := mcpagent.LookupSession(o.snapshot.SessionID); !warm && o.nativeRecords != nil {
				o.pollNativeCodingRecords()
				return nativeTerminalPollStats{skipped: true}
			}
		}
	}
	messages, path, ok := o.read()
	o.pollNativeCodingRecords()
	var stats nativeTerminalPollStats
	if ok && path != "" {
		stats.filesRead = 1
		if info, err := os.Stat(path); err == nil {
			stats.bytesRead = info.Size()
		}
	}
	if !ok {
		if prime {
			o.primed, o.lastRead = true, time.Now()
			o.initialSubmissions = tmuxinput.Default.InteractiveSubmissionCount(tmux)
			o.eventCounts = nativeTerminalEventUserCounts(o.api.eventStore, o.snapshot.SessionID)
			for text, count := range o.eventCounts {
				o.coveredCounts[text] = count
			}
		}
		return stats
	} // A missing/partially flushed transcript never advances the cursor.
	o.consume(messages, path, prime)
	return stats
}

func (o *nativeTerminalObserver) consume(messages []builderConversationMessage, path string, prime bool) {
	now := time.Now()
	users := nativeTerminalUsers(messages)
	counts := nativeTerminalEventUserCounts(o.api.eventStore, o.snapshot.SessionID)
	if prime || !o.primed || (o.path != "" && o.path != path) {
		o.primed = true
		o.initialSubmissions = tmuxinput.Default.InteractiveSubmissionCount(o.snapshot.TmuxSession)
		o.path, o.users, o.previous, o.lastRead = path, users, messages, now
		o.nativeCounts = map[string]int{}
		for _, message := range messages {
			if message.Role == "human" || message.Role == "user" {
				text := strings.TrimSpace(nativeTranscriptMessageText(path, o.provider, message))
				o.nativeCounts[text]++
			}
		}
		o.coveredCounts = map[string]int{}
		for text, count := range o.nativeCounts {
			o.coveredCounts[text] = count
		}
		for text, count := range counts {
			if !nativeMessagesHaveOccurrenceIDs(messages) && count > o.coveredCounts[text] {
				o.coveredCounts[text] = count
			}
		}
		o.eventCounts = counts
		return
	}
	// An API send can be waiting in EventStore's deferred-user hold. Count it
	// before considering native rows, so the same accepted prompt has one bubble.
	for text, count := range counts {
		if delta := count - o.eventCounts[text]; delta > 0 {
			o.coveredCounts[text] += delta
		}
	}
	newUsers := nativeTerminalNewUserOccurrences(o.previous, messages)
	if o.path == "" {
		// A log can appear after attach. Only Enter attempts made since the
		// baseline can belong to this viewer; older recovered history is baseline.
		attempts := int(tmuxinput.Default.InteractiveSubmissionCount(o.snapshot.TmuxSession) - o.initialSubmissions)
		if len(newUsers) > attempts {
			for _, message := range newUsers[:len(newUsers)-attempts] {
				text := strings.TrimSpace(nativeTranscriptMessageText(path, o.provider, message))
				o.nativeCounts[text]++
				if o.coveredCounts[text] < o.nativeCounts[text] {
					o.coveredCounts[text] = o.nativeCounts[text]
				}
			}
			newUsers = newUsers[len(newUsers)-attempts:]
		}
	}
	for _, message := range newUsers {
		text := strings.TrimSpace(nativeTranscriptMessageText(path, o.provider, message))
		o.nativeCounts[text]++
		if o.nativeCounts[text] <= o.coveredCounts[text] {
			continue
		}
		// User rows first observed without terminal input belong to the normal
		// Chat path. It owns their lifecycle and will publish its own user event.
		if !tmuxinput.Default.HasInteractiveSubmissions(o.snapshot.TmuxSession) && !o.hasNativeInputs() {
			o.coveredCounts[text]++
			continue
		}
		o.coveredCounts[text]++
		acceptedAt := nativeTerminalPromptTime(path, o.provider, text, o.lastRead)
		o.accept(text, acceptedAt, message.NativeID)
	}
	if o.hasNativeInputs() {
		o.mu.Lock()
		ownsCompletion := o.sessionOwnsCompletion
		o.mu.Unlock()
		_, warm := mcpagent.LookupSession(o.snapshot.SessionID)
		if !ownsCompletion || !warm {
			// Only new replies cross the persistence boundary. Keep previous and
			// the shared history cache as bounded display windows.
			recovered := append([]builderConversationMessage(nil), messages...)
			known := make(map[string]bool, len(o.previous))
			for _, message := range o.previous {
				if message.NativeID != "" {
					known[message.NativeID] = true
				}
			}
			for i, message := range recovered {
				if builderConversationRoleIsAssistant(message.Role) && !known[message.NativeID] {
					recovered[i].Parts = []builderConversationPart{{Text: nativeTranscriptMessageText(path, o.provider, message)}}
				}
			}
			o.api.publishNativeTranscriptRecoveredAssistantMessages(o.snapshot.SessionID, o.previous, recovered, nil)
		}
		o.mu.Lock()
		for i := len(messages) - 1; i >= 0; i-- {
			if builderConversationRoleIsAssistant(messages[i].Role) {
				o.lastAssistant = nativeTranscriptMessageText(path, o.provider, messages[i])
				break
			}
			if messages[i].Role == "human" {
				break
			}
		}
		o.mu.Unlock()
	}
	o.path, o.users, o.previous, o.lastRead = path, users, messages, now
	o.eventCounts = nativeTerminalEventUserCounts(o.api.eventStore, o.snapshot.SessionID)
}

func (o *nativeTerminalObserver) hasNativeInputs() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.nativeInputs
}

func (o *nativeTerminalObserver) accept(text string, acceptedAt time.Time, occurrenceID string) {
	identity := fmt.Sprintf("%s:%s:%d:%s", o.snapshot.SessionID, o.nativeID, o.nativeCounts[text], text)
	if occurrenceID != "" {
		identity = o.snapshot.SessionID + ":" + o.nativeID + ":" + occurrenceID
	}
	key := sha256.Sum256([]byte(identity))
	id := fmt.Sprintf("user-message-native-%x", key[:12])
	event := unifiedevents.NewUserMessageEvent(0, text, "user")
	event.Timestamp = acceptedAt
	event.Metadata = map[string]interface{}{"source": "native_terminal", "provider": o.provider, "client_message_id": id, "message_id": id, "delivery_status": "sent_to_cli"}
	wrapped := unifiedevents.NewAgentEvent(event)
	wrapped.SessionID = o.snapshot.SessionID
	wrapped.Component = "coding_agent_native_input"
	o.api.eventStore.AddEvent(o.snapshot.SessionID, storeevents.Event{ID: id, Type: "user_message", Timestamp: acceptedAt, SessionID: o.snapshot.SessionID, ExecutionKind: "main_agent", TerminalOwnerID: "main:" + o.snapshot.SessionID, Data: wrapped})
	o.mu.Lock()
	o.nativeInputs, o.lastAssistant = true, ""
	o.mu.Unlock()
	tmuxinput.Default.ConfirmInteractiveSubmission(o.snapshot.TmuxSession)
	if session, ok := mcpagent.LookupSession(o.snapshot.SessionID); ok {
		turnID, err := session.ObserveNativeInput(context.Background(), text, acceptedAt)
		if err == nil {
			o.mu.Lock()
			o.sessionOwnsCompletion = true
			o.mu.Unlock()
			o.api.markMCPAgentSessionTurnRunningWithNativeID(o.snapshot.SessionID, turnID, turnID, acceptedAt)
		} else {
			o.mu.Lock()
			o.sessionOwnsCompletion = false
			o.mu.Unlock()
			log.Printf("[NATIVE_TERMINAL] Cannot adopt accepted input session=%s provider=%s: %v", o.snapshot.SessionID, o.provider, err)
			o.api.markRetainedMainCodingTurnRunning(o.snapshot.SessionID, id)
		}
	} else {
		o.api.markRetainedMainCodingTurnRunning(o.snapshot.SessionID, id)
	}
	start := unifiedevents.NewAgentEvent(&unifiedevents.StreamingStartEvent{BaseEventData: unifiedevents.BaseEventData{Timestamp: acceptedAt}, Provider: o.provider})
	start.SessionID = o.snapshot.SessionID
	o.api.eventStore.AddEvent(o.snapshot.SessionID, storeevents.Event{ID: id + ":start", Type: "streaming_start", Timestamp: acceptedAt, SessionID: o.snapshot.SessionID, Data: start})
	owner := o.api.eventStore.GetSessionOwner(o.snapshot.SessionID)
	o.api.sessionWorkspaceMu.RLock()
	workspace := o.api.sessionWorkspaceFolders[o.snapshot.SessionID]
	o.api.sessionWorkspaceMu.RUnlock()
	if owner != "" {
		o.api.appendLiveInputToPersistedChatHistory(owner, o.snapshot.SessionID, workspace, text)
	}
}

func nativeTerminalUsers(messages []builderConversationMessage) []string {
	var out []string
	for _, message := range messages {
		if message.Role == "human" || message.Role == "user" {
			if text := strings.TrimSpace(builderConversationMessageText(message)); text != "" {
				out = append(out, text)
			}
		}
	}
	return out
}

// Journal IDs carry absolute occurrence identity even when a full window of
// identical prompts slides. Other adapters retain their existing sequence contract.
func nativeMessagesHaveOccurrenceIDs(messages []builderConversationMessage) bool {
	for _, message := range messages {
		if message.NativeID != "" {
			return true
		}
	}
	return false
}

func nativeTerminalNewUserOccurrences(previous, current []builderConversationMessage) []builderConversationMessage {
	if !nativeMessagesHaveOccurrenceIDs(current) {
		var out []builderConversationMessage
		for _, text := range nativeTerminalNewUsers(nativeTerminalUsers(previous), nativeTerminalUsers(current)) {
			out = append(out, builderConversationMessage{Role: "human", Parts: []builderConversationPart{{Text: text}}})
		}
		return out
	}
	seen := make(map[string]bool, len(previous))
	for _, message := range previous {
		seen[message.NativeID] = true
	}
	var out []builderConversationMessage
	for _, message := range current {
		if (message.Role == "human" || message.Role == "user") && !seen[message.NativeID] {
			if text := strings.TrimSpace(builderConversationMessageText(message)); text != "" {
				out = append(out, message)
			}
		}
	}
	return out
}

// Match the longest retained suffix when a capped transcript drops its prefix.
// Prefix equality preserves intentional repetitions rather than text-deduping.
func nativeTerminalNewUsers(previous, current []string) []string {
	for overlap := min(len(previous), len(current)); overlap >= 0; overlap-- {
		match := true
		for i := 0; i < overlap; i++ {
			if previous[len(previous)-overlap+i] != current[i] {
				match = false
				break
			}
		}
		if match {
			return current[overlap:]
		}
	}
	return nil
}

func nativeTerminalEventUserCounts(store *storeevents.EventStore, sessionID string) map[string]int {
	counts := map[string]int{}
	if store == nil || strings.TrimSpace(sessionID) == "" {
		return counts
	}
	seen := map[string]bool{}
	rows, _, _ := store.UserMessagesNoHydrate(sessionID)
	for _, row := range rows {
		if seen[row.ID] {
			continue
		}
		seen[row.ID] = true
		counts[strings.TrimSpace(row.Content)]++
	}
	for _, row := range store.PendingUserMessages(sessionID) {
		if row.Type != "user_message" || seen[row.ID] {
			continue
		}
		seen[row.ID] = true
		if text, ok := eventPayloadMap(row)["content"].(string); ok {
			counts[strings.TrimSpace(text)]++
		}
	}
	return counts
}

// JSONL providers have real acceptance timestamps. A previous poll time is the
// conservative boundary for SQLite providers, whose adapter pins native refs.
func nativeTerminalPromptTime(path, provider, text string, fallback time.Time) time.Time {
	if strings.HasSuffix(path, ".db") {
		return fallback
	}
	return recentNativePromptTime(path, provider, text, fallback)
}

func (api *StreamingAPI) nativeTerminalFinalResponse(tmuxSession string) string {
	api.nativeObserversMu.Lock()
	var o *nativeTerminalObserver
	for _, candidate := range api.nativeObservers {
		if candidate.snapshot.TmuxSession == tmuxSession {
			o = candidate
			break
		}
	}
	api.nativeObserversMu.Unlock()
	if o == nil {
		return ""
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.lastAssistant
}
