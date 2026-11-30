package events

import (
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/manishiitg/mcpagent/events"
)

// Bounding what the event store keeps in memory (2026-10-16, the owner's laptop: a server up 12 hours held 3.6 GB while each
// session was already capped at 1,500 EVENTS, because the events are not equal: about 50-60 KB of heap per retained event, most
// of it terminal-screen snapshots). Three measures, all about memory only; polling and replay read the same events as before:
//
//  1. a snapshot that REPLACES the previous one (a terminal chunk with replace=true) supersedes it: only the latest per terminal
//     is kept (supersedeTerminalSnapshot), because every earlier one is dead weight by definition;
//  2. a per-session BYTE budget besides the count cap (pruneToByteBudget), so a session of heavy events cannot hold hundreds of MB;
//  3. the bytes each session holds are measured and shown in the memory log (Stats), so the next growth shows its owner.

// defaultSessionEventByteBudget is the most estimated payload one session keeps in memory (AGENTWORKS_EVENT_SESSION_MAX_MB overrides;
// 0 turns the byte cap off).
const defaultSessionEventByteBudget = 32 << 20

// defaultSessionIdleEvict is how long a hydrated durable chat session may sit
// untouched with no live SSE subscribers before its in-memory event slice is
// evicted back to SQLite (AGENTWORKS_EVENT_IDLE_EVICT_MINUTES overrides; 0
// turns idle eviction off).
const defaultSessionIdleEvict = 15 * time.Minute

func sessionEventByteBudget() int64 {
	if raw := strings.TrimSpace(os.Getenv("AGENTWORKS_EVENT_SESSION_MAX_MB")); raw != "" {
		if mb, err := strconv.Atoi(raw); err == nil && mb >= 0 {
			return int64(mb) << 20
		}
	}
	return defaultSessionEventByteBudget
}

func sessionIdleEvictAfter() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("AGENTWORKS_EVENT_IDLE_EVICT_MINUTES")); raw != "" {
		if mins, err := strconv.Atoi(raw); err == nil && mins >= 0 {
			return time.Duration(mins) * time.Minute
		}
	}
	return defaultSessionIdleEvict
}

// estimateEventBytes is a cheap estimate of the heap an event holds: the text it carries plus a fixed overhead. The heavy
// payloads (terminal snapshots, tool results, messages, and SQLite-replayed GenericEventData maps) are measured; every
// other event counts as a small constant.
func estimateEventBytes(event Event) int64 {
	size := int64(512 + len(event.ID) + len(event.Type) + len(event.Error))
	if event.Data == nil {
		return size
	}
	switch d := event.Data.Data.(type) {
	case *events.StreamingChunkEvent:
		size += int64(len(d.Content))
		for key, value := range d.Metadata {
			size += int64(len(key) + 16)
			if s, ok := value.(string); ok {
				size += int64(len(s))
			}
		}
	case *events.ToolCallEndEvent:
		size += int64(len(d.Result))
	case *events.UserMessageEvent:
		size += int64(len(d.Content))
	case *events.LLMGenerationEndEvent:
		size += int64(len(d.Content))
	case *events.GenericEventData:
		size += max(int64(1024), estimateGenericValueBytes(d.Data, 0))
	default:
		size += 1024
	}
	return size
}

func estimateGenericValueBytes(v any, depth int) int64 {
	if v == nil || depth > 4 {
		return 16
	}
	switch val := v.(type) {
	case string:
		return int64(len(val) + 16)
	case []byte:
		return int64(len(val) + 24)
	case map[string]interface{}:
		total := int64(64)
		count := 0
		for k, elem := range val {
			total += int64(len(k)+24) + estimateGenericValueBytes(elem, depth+1)
			count++
			if count >= 256 {
				break
			}
		}
		return total
	case []interface{}:
		total := int64(24)
		limit := len(val)
		if limit > 256 {
			limit = 256
		}
		for i := 0; i < limit; i++ {
			total += estimateGenericValueBytes(val[i], depth+1)
		}
		return total
	default:
		return 24
	}
}

// isReplaceTerminalSnapshot reports a terminal-pane snapshot that replaces the previous one of its terminal.
func isReplaceTerminalSnapshot(event Event) bool {
	if event.Type != "streaming_chunk" || event.TerminalID == "" || event.Data == nil {
		return false
	}
	chunk, ok := event.Data.Data.(*events.StreamingChunkEvent)
	if !ok || chunk.Source != events.StreamingChunkSourceTerminal {
		return false
	}
	replace, _ := chunk.Metadata["replace"].(bool)
	return replace
}

// supersedeTerminalSnapshot drops the earlier replace=true snapshots of the same terminal from the session's events and its
// terminal index, and returns the new event slice and how many were dropped. The caller holds es.mu.
func (es *EventStore) supersedeTerminalSnapshot(sessionID string, event Event) int {
	if !isReplaceTerminalSnapshot(event) {
		return 0
	}
	kept := es.events[sessionID][:0]
	dropped := 0
	for _, existing := range es.events[sessionID] {
		if existing.TerminalID == event.TerminalID && isReplaceTerminalSnapshot(existing) {
			dropped++
			continue
		}
		kept = append(kept, existing)
	}
	if dropped == 0 {
		return 0
	}
	// Clear the tail the compaction left behind so the dropped payloads can be collected.
	tail := es.events[sessionID][len(kept):]
	for i := range tail {
		tail[i] = Event{}
	}
	es.events[sessionID] = kept
	es.sessionStartIndices[sessionID] += dropped
	es.invalidateTerminalEventsLocked(sessionID)
	es.recomputeSessionBytesLocked(sessionID)
	return dropped
}

func (es *EventStore) recomputeSessionBytesLocked(sessionID string) {
	var total int64
	for _, event := range es.events[sessionID] {
		total += estimateEventBytes(event)
	}
	if es.sessionBytes == nil {
		es.sessionBytes = make(map[string]int64)
	}
	es.sessionBytes[sessionID] = total
}

// currentTurnStart is the index of the session's latest user message: the events from there on are the turn a live screen is
// still drawing, and are pruned last.
func currentTurnStart(list []Event) int {
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].Type == "user_message" {
			return i
		}
	}
	return 0
}

// pruneToByteBudget drops events until the session fits its byte budget, and returns how many it dropped. Earlier turns go first
// (non-structural, non-transcript events oldest first, then anything oldest first); only if that is not enough does it touch the
// current turn, and then only its oldest non-structural events. The newest event is never dropped. One line is logged per prune.
// The caller holds es.mu.
func (es *EventStore) pruneToByteBudget(sessionID string, budget int64) int {
	if budget <= 0 || es.sessionBytes[sessionID] <= budget {
		return 0
	}
	list := es.events[sessionID]
	turn := currentTurnStart(list)
	drop := make([]bool, len(list))
	before := es.sessionBytes[sessionID]
	total := before
	dropped := 0
	pass := func(from, to int, onlyNoisy bool) {
		for i := from; i < to && i < len(list)-1 && total > budget; i++ {
			if drop[i] {
				continue
			}
			if onlyNoisy && (STRUCTURAL_EVENTS[list[i].Type] || IsTranscriptMessage(list[i])) {
				continue
			}
			drop[i] = true
			total -= estimateEventBytes(list[i])
			dropped++
		}
	}
	pass(0, turn, true)
	pass(0, turn, false)
	pass(turn, len(list), true)
	if dropped == 0 {
		return 0
	}
	pruned := make([]Event, 0, len(list)-dropped)
	for i, event := range list {
		if !drop[i] {
			pruned = append(pruned, event)
		}
	}
	es.events[sessionID] = pruned
	es.sessionStartIndices[sessionID] += dropped
	es.invalidateTerminalEventsLocked(sessionID)
	es.recomputeSessionBytesLocked(sessionID)
	log.Printf("[MEM] pruned session=%s bytes_before=%d bytes_after=%d dropped=%d", sessionID, before, es.sessionBytes[sessionID], dropped)
	return dropped
}
