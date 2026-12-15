package events

import (
	"encoding/json"
	"sort"
	"strings"

	agentevents "github.com/manishiitg/mcpagent/events"
)

const maxDurableChatEventBytes = 64 * 1024

// durableChatEventTypes is intentionally an allowlist. Adding a producer does
// not make it part of conversation history until its bounded, user-visible
// meaning is reviewed here.
var durableChatEventTypes = map[string]bool{
	"native_goal_notice":           true,
	"message_limit_notice":         true,
	"team_settings_notice":         true,
	"team_share_notice":            true,
	"native_goal_updated":          true,
	"reply_file_changes":           true,
	"reply_pull_requests":          true,
	"review_thread":                true,
	"reply_review_outcome":         true,
	"file_reviewed":                true,
	"background_results_waiting":   true,
	"agent_end":                    true,
	"agent_error":                  true,
	"background_agent_completed":   true,
	"background_agent_started":     true,
	"background_agent_terminated":  true,
	"batch_execution_canceled":     true,
	"blocking_human_feedback":      true,
	"context_cancelled":            true, //nolint:misspell // Wire contract.
	"coding_agent_background_task": true,
	"coding_agent_plan":            true,
	"coding_agent_question":        true,
	"coding_agent_native_activity": true,
	"context_compaction":           true,
	"chat_model_changed":           true,
	"chat_forked":                  true,
	"chat_fork_created":            true,
	"conversation_end":             true,
	"conversation_error":           true,
	"conversation_resumed":         true,
	"human_feedback_resolved":      true,
	"live_input_confirmed":         true,
	"orchestrator_end":             true,
	"plan_approval":                true,
	"pre_validation_completed":     true,
	"product_interaction":          true,
	"request_human_feedback":       true,
	"tool_call_end":                true,
	"tool_call_error":              true,
	"tool_call_start":              true,
	"unified_completion":           true,
	"user_message":                 true,
}

var durableChildSummaryTypes = map[string]bool{
	"background_agent_completed":  true,
	"background_agent_started":    true,
	"background_agent_terminated": true,
}

// thinkingText reads a thinking event: its text, whether it is a streamed fragment (is_delta), and the Turn it belongs to.
func thinkingText(event Event) (text string, delta bool, turn int, ok bool) {
	if event.Type != "conversation_thinking" || event.Data == nil {
		return "", false, 0, false
	}
	switch data := event.Data.Data.(type) {
	case *agentevents.ConversationThinkingEvent:
		if data == nil {
			return "", false, 0, false
		}
		return data.Thinking, data.IsDelta, data.Turn, true
	default:
		payload := eventPayloadMap(&event)
		text, _ = payload["thinking"].(string)
		delta, _ = payload["is_delta"].(bool)
		if n, isNumber := payload["turn"].(float64); isNumber {
			turn = int(n)
		}
		return text, delta, turn, true
	}
}

// isDurableThinking is a finished thinking block (or a CLI agent's commentary line) the person saw in the chat. Without it the chat
// rebuilt after switching terminal and chat, or after a reload, showed the answer but none of the thinking above it (PLAT-832). A
// streamed fragment (is_delta) is not stored one by one: addEventUnheld joins a run of fragments and stores them as one block.
func isDurableThinking(event Event) bool {
	text, delta, _, ok := thinkingText(event)
	return ok && strings.TrimSpace(text) != "" && !delta
}

// maxThinkingRunBytes bounds one joined thinking block; a longer run is stored as several blocks.
const maxThinkingRunBytes = 32 * 1024

// thinkingRun is the streamed thinking fragments of one session since the last stored event, joined verbatim (a fragment is appended to
// the preceding thinking, as the chat does live).
type thinkingRun struct {
	first Event
	turn  int
	text  strings.Builder
}

// joinedThinkingEvent is the single finished block a run is stored as.
func (r *thinkingRun) joinedThinkingEvent() Event {
	metadata := map[string]interface{}(nil)
	if r.first.Data != nil {
		if payload := eventPayloadMap(&r.first); payload != nil {
			if meta, ok := payload["metadata"].(map[string]interface{}); ok && meta["presentation"] == "assistant_update" {
				metadata = map[string]interface{}{"presentation": "assistant_update"}
			}
		}
	}
	joined := r.first
	joined.ID = r.first.ID + ":joined"
	joined.Sequence = 0 // the journal assigns the next stored sequence; this row is never published live
	joined.Data = agentevents.NewAgentEvent(&agentevents.ConversationThinkingEvent{
		BaseEventData: agentevents.BaseEventData{Timestamp: r.first.Timestamp, Metadata: metadata},
		Thinking:      r.text.String(),
		Turn:          r.turn,
	})
	return joined
}

// IsDurableChatEvent mirrors the journal projector for transport filtering.
// AddEventChecked publishes the projected row only after SQLite accepts it.
func IsDurableChatEvent(event Event) bool {
	if IsTranscriptMessage(event) {
		return true
	}
	if !durableChatEventTypes[event.Type] && !isDurableThinking(event) && !isFinalToolOutput(event) {
		return false
	}
	kind := strings.ToLower(strings.TrimSpace(event.ExecutionKind))
	return kind == "" || kind == "main" || kind == "main_agent" || kind == "chat" || durableChildSummaryTypes[event.Type]
}

// projectDurableChatEvent selects the rows that belong to chat history. Size
// bounding happens in the journal itself, which moves an oversized row into a
// private artifact and stores its summary (see spillOversizedEvent).
func projectDurableChatEvent(event Event) (Event, bool) {
	if !IsDurableChatEvent(event) {
		return Event{}, false
	}
	return event, true
}

func isDurableScalar(value interface{}) bool {
	switch value.(type) {
	case bool, float32, float64, int, int32, int64, json.Number:
		return true
	default:
		return false
	}
}

// ReadDurableChatPage reads the canonical SQLite conversation log directly.
// It never falls back to the in-memory transport window.
func (es *EventStore) ReadDurableChatPage(sessionID string, opts DurableEventPageOptions) (DurableEventPage, error) {
	if es == nil || strings.TrimSpace(sessionID) == "" {
		return DurableEventPage{Events: []Event{}}, nil
	}
	es.adoptJournaledSession(sessionID)
	es.mu.RLock()
	journal, ok := es.durableJournal.(DurableEventJournalPageReader)
	class := es.persistenceClasses[sessionID]
	es.mu.RUnlock()
	if !ok || journal == nil || class != SessionPersistenceInteractiveChat {
		return DurableEventPage{Events: []Event{}}, nil
	}
	return journal.ReadPage(sessionID, opts)
}

// ReadDurableChatEventsByType reads all durable events of one type for a
// session in sequence order when the journal supports type-indexed reads.
// Returns supported=false when the caller should fall back to ReadDurableChatPage.
func (es *EventStore) ReadDurableChatEventsByType(sessionID, eventType string) ([]Event, bool, error) {
	if es == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(eventType) == "" {
		return []Event{}, true, nil
	}
	es.adoptJournaledSession(sessionID)
	es.mu.RLock()
	journal, ok := es.durableJournal.(DurableEventJournalTypeReader)
	class := es.persistenceClasses[sessionID]
	es.mu.RUnlock()
	if !ok || journal == nil {
		return nil, false, nil
	}
	if class != SessionPersistenceInteractiveChat {
		return []Event{}, true, nil
	}
	events, err := journal.ReadEventsByType(sessionID, eventType)
	return events, true, err
}

// ReadDurableChatCompactPage reads the compact view of an interactive chat:
// the latest turn complete and older turns as messages only (see
// event_journal_compact.go). Journals without compact support fall back to the
// ordinary page.
func (es *EventStore) ReadDurableChatCompactPage(sessionID string, opts CompactPageOptions) (DurableEventPage, error) {
	if es == nil || strings.TrimSpace(sessionID) == "" {
		return DurableEventPage{Events: []Event{}}, nil
	}
	es.adoptJournaledSession(sessionID)
	es.mu.RLock()
	journal, ok := es.durableJournal.(DurableEventJournalCompactReader)
	class := es.persistenceClasses[sessionID]
	es.mu.RUnlock()
	if !ok || journal == nil || class != SessionPersistenceInteractiveChat {
		return es.ReadDurableChatPage(sessionID, DurableEventPageOptions{Limit: 300, BeforeSequence: opts.BeforeSequence})
	}
	return journal.ReadCompactPage(sessionID, opts)
}

func (es *EventStore) DeleteDurableChatSession(sessionID string) error {
	return es.DeleteDurableChatSessions([]string{sessionID})
}

func (es *EventStore) DeleteDurableChatSessions(sessionIDs []string) error {
	if es == nil || len(sessionIDs) == 0 {
		return nil
	}
	es.mu.RLock()
	journal, ok := es.durableJournal.(DurableEventJournalPageReader)
	es.mu.RUnlock()
	if !ok || journal == nil {
		return nil
	}
	// Hold the session's append lock so an in-flight turn cannot write a row
	// after the delete, then drop the in-memory class and buffer: a still
	// running turn continues live-only instead of re-creating ownerless rows.
	seen := make(map[string]bool, len(sessionIDs))
	ids := make([]string, 0, len(sessionIDs))
	for _, id := range sessionIDs {
		if strings.TrimSpace(id) != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	// A stable order prevents concurrent bulk deletions deadlocking on each
	// other's append locks. Other sessions can continue publishing normally.
	sort.Strings(ids)
	for _, id := range ids {
		defer es.lockSessionAppend(id)()
	}
	if bulk, ok := journal.(DurableEventJournalBulkDeleter); ok {
		if err := bulk.DeleteSessions(ids); err != nil {
			return err
		}
	} else {
		for _, id := range ids {
			if err := journal.DeleteSession(id); err != nil {
				return err
			}
		}
	}
	for _, id := range ids {
		es.RemoveSession(id)
		es.mu.Lock()
		es.journalProbed[id] = true
		es.mu.Unlock()
	}
	return nil
}

const defaultDurableChatImportBatchSize = 128

// DurableChatImportStats reports how many events, batches, and serialized bytes
// ImportDurableChatEventsStream persisted to the durable journal (#6307).
type DurableChatImportStats struct {
	Events  int
	Batches int
	Bytes   int64
}

// ImportDurableChatEvents seeds the canonical journal without publishing old
// events to live subscribers. Callers register the destination's owner and
// persistence class before importing a conversation archive.
func (es *EventStore) ImportDurableChatEvents(sessionID string, imported []Event) error {
	_, err := es.ImportDurableChatEventsStream(sessionID, defaultDurableChatImportBatchSize, func(emit func(Event) error) error {
		for _, event := range imported {
			if err := emit(event); err != nil {
				return err
			}
		}
		return nil
	})
	return err
}

// ImportDurableChatEventsStream streams durable chat events into the journal in
// bounded batches so large forks never materialize full-history raw JSON and
// Event slices simultaneously (#6307).
func (es *EventStore) ImportDurableChatEventsStream(sessionID string, batchSize int, produce func(emit func(Event) error) error) (DurableChatImportStats, error) {
	var stats DurableChatImportStats
	if es == nil || strings.TrimSpace(sessionID) == "" || produce == nil {
		return stats, nil
	}
	es.mu.RLock()
	journal := es.durableJournal
	es.mu.RUnlock()
	if journal == nil {
		return stats, nil
	}
	if batchSize <= 0 {
		batchSize = defaultDurableChatImportBatchSize
	}
	batchAppender, hasBatch := journal.(DurableEventJournalBatchAppender)
	batch := make([]Event, 0, batchSize)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if hasBatch {
			inserted, written, err := batchAppender.AppendBatch(sessionID, batch)
			if err != nil {
				return err
			}
			stats.Events += inserted
			stats.Bytes += written
		} else {
			for _, ev := range batch {
				if _, inserted, err := journal.Append(sessionID, ev); err != nil {
					return err
				} else if inserted {
					stats.Events++
				}
			}
		}
		stats.Batches++
		clear(batch)
		batch = batch[:0]
		return nil
	}
	if err := produce(func(event Event) error {
		projected, keep := projectDurableChatEvent(event)
		if !keep {
			return nil
		}
		batch = append(batch, projected)
		if len(batch) >= batchSize {
			return flush()
		}
		return nil
	}); err != nil {
		return stats, err
	}
	if err := flush(); err != nil {
		return stats, err
	}
	if migrator, ok := journal.(DurableEventJournalMigrator); ok {
		if err := migrator.MarkMigrationComplete(sessionID); err != nil {
			return stats, err
		}
	}
	// A pane can subscribe before a fork finishes importing. Its first read
	// may have cached an empty or partial tail. The next read must replay the
	// completed journal, without running the imported rows through observers.
	es.hydrateMu.Lock()
	es.mu.Lock()
	delete(es.hydratedSessions, sessionID)
	es.mu.Unlock()
	es.hydrateMu.Unlock()
	return stats, nil
}

// ReassignDurableChatOwner records a new owner for a durable chat; the server calls it only for a Crew's own main session.
func (es *EventStore) ReassignDurableChatOwner(sessionID, ownerID string) error {
	if es == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(ownerID) == "" {
		return nil
	}
	es.mu.RLock()
	journal := es.durableJournal
	es.mu.RUnlock()
	if ownership, ok := journal.(DurableEventJournalOwnership); ok {
		return ownership.ReassignOwner(sessionID, ownerID)
	}
	return nil
}

func (es *EventStore) DurableChatOwner(sessionID string) (string, error) {
	if es == nil || strings.TrimSpace(sessionID) == "" {
		return "", nil
	}
	es.mu.RLock()
	journal := es.durableJournal
	es.mu.RUnlock()
	if ownership, ok := journal.(DurableEventJournalOwnership); ok {
		return ownership.Owner(sessionID)
	}
	return "", nil
}
