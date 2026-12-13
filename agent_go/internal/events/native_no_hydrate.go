package events

import (
	"database/sql"
	"encoding/json"
	"strings"

	pkgevents "github.com/manishiitg/mcpagent/events"
)

// UserMessageSummary holds the minimal fields native terminal observers need
// to count already-published user messages without hydrating a cold session
// into EventStore RAM (#7627).
type UserMessageSummary struct {
	ID      string
	Content string
}

type nativeNoHydrateReader interface {
	UserMessagesForSession(sessionID string) ([]UserMessageSummary, error)
	HasAnyEventIDForSession(sessionID string, ids []string) (bool, error)
	HasNativeReplyBlockForSession(sessionID, terminalOwnerID, blockID string) (bool, error)
}

func extractUserMessageContent(event Event) (string, bool) {
	if event.Type != "user_message" || event.Data == nil || event.Data.Data == nil {
		return "", false
	}
	if msg, ok := event.Data.Data.(*pkgevents.UserMessageEvent); ok && msg != nil {
		return msg.Content, true
	}
	if generic, ok := event.Data.Data.(*GenericEventData); ok && generic != nil {
		if text, ok := generic.Fields["content"].(string); ok {
			return text, true
		}
		if nested, ok := generic.Fields["data"].(map[string]interface{}); ok {
			if text, ok := nested["content"].(string); ok {
				return text, true
			}
		}
		return "", false
	}
	raw, err := json.Marshal(event.Data.Data)
	if err != nil {
		return "", false
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", false
	}
	if text, ok := payload["content"].(string); ok {
		return text, true
	}
	if nested, ok := payload["data"].(map[string]interface{}); ok {
		if text, ok := nested["content"].(string); ok {
			return text, true
		}
	}
	return "", false
}

func eventMatchesCompletedNativeReplyBlock(event Event, terminalOwnerID, blockID string) bool {
	if event.Type != "streaming_chunk" || event.TerminalOwnerID != terminalOwnerID || event.Data == nil || event.Data.Data == nil {
		return false
	}
	if generic, ok := event.Data.Data.(*GenericEventData); ok && generic != nil {
		metadata, _ := generic.Fields["metadata"].(map[string]interface{})
		if metadata["assistant_block_id"] != blockID || metadata["assistant_block_phase"] != "end" || generic.Fields["source"] != "transcript" {
			return false
		}
		content, _ := generic.Fields["content"].(string)
		return content != ""
	}
	raw, err := json.Marshal(event.Data.Data)
	if err != nil {
		return false
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return false
	}
	if nested, ok := payload["data"].(map[string]interface{}); ok {
		for k, v := range nested {
			if _, exists := payload[k]; !exists {
				payload[k] = v
			}
		}
	}
	metadata, _ := payload["metadata"].(map[string]interface{})
	if metadata["assistant_block_id"] != blockID || metadata["assistant_block_phase"] != "end" || payload["source"] != "transcript" {
		return false
	}
	content, _ := payload["content"].(string)
	return content != ""
}

// UserMessagesNoHydrate returns (ID, Content) for every user_message event in
// sessionID without hydrating a cold durable session into EventStore RAM.
// inMemory reports whether the session was already hydrated in memory; usedSQL
// reports whether the cold SQLite partial-index query ran.
func (es *EventStore) UserMessagesNoHydrate(sessionID string) (rows []UserMessageSummary, inMemory bool, usedSQL bool) {
	if es == nil || strings.TrimSpace(sessionID) == "" {
		return nil, false, false
	}
	es.mu.RLock()
	if es.hydratedSessions[sessionID] || len(es.events[sessionID]) > 0 {
		src := es.events[sessionID]
		for _, row := range src {
			if text, ok := extractUserMessageContent(row); ok {
				rows = append(rows, UserMessageSummary{ID: row.ID, Content: text})
			}
		}
		es.mu.RUnlock()
		return rows, true, false
	}
	journal := es.durableJournal
	es.mu.RUnlock()

	if journal == nil {
		return nil, false, false
	}
	es.adoptJournaledSession(sessionID)
	if !es.sessionUsesDurableChatJournal(sessionID) {
		return nil, false, false
	}
	if reader, ok := journal.(nativeNoHydrateReader); ok {
		if sqlRows, err := reader.UserMessagesForSession(sessionID); err == nil {
			return sqlRows, false, true
		}
	}
	// Fallback for non-SQLite test journals: still non-hydrating.
	persisted, err := journal.LoadTail(sessionID, es.maxEvents)
	if err != nil {
		return nil, false, false
	}
	for _, row := range persisted {
		if text, ok := extractUserMessageContent(row); ok {
			rows = append(rows, UserMessageSummary{ID: row.ID, Content: text})
		}
	}
	return rows, false, false
}

// HasAnyEventIDNoHydrate reports whether any of ids exists for sessionID
// without hydrating a cold durable session into EventStore RAM (#7627).
func (es *EventStore) HasAnyEventIDNoHydrate(sessionID string, ids ...string) (found bool, inMemory bool) {
	if es == nil || strings.TrimSpace(sessionID) == "" || len(ids) == 0 {
		return false, false
	}
	want := make(map[string]bool, len(ids))
	cleanIDs := make([]string, 0, len(ids))
	for _, id := range ids {
		if id != "" && !want[id] {
			want[id] = true
			cleanIDs = append(cleanIDs, id)
		}
	}
	if len(cleanIDs) == 0 {
		return false, false
	}
	es.mu.RLock()
	if es.hydratedSessions[sessionID] || len(es.events[sessionID]) > 0 {
		for _, row := range es.events[sessionID] {
			if want[row.ID] {
				es.mu.RUnlock()
				return true, true
			}
		}
		es.mu.RUnlock()
		return false, true
	}
	journal := es.durableJournal
	es.mu.RUnlock()

	if journal == nil {
		return false, false
	}
	es.adoptJournaledSession(sessionID)
	if !es.sessionUsesDurableChatJournal(sessionID) {
		return false, false
	}
	if reader, ok := journal.(nativeNoHydrateReader); ok {
		if okFound, err := reader.HasAnyEventIDForSession(sessionID, cleanIDs); err == nil {
			return okFound, false
		}
	}
	persisted, err := journal.LoadTail(sessionID, es.maxEvents)
	if err != nil {
		return false, false
	}
	for _, row := range persisted {
		if want[row.ID] {
			return true, false
		}
	}
	return false, false
}

// HasNativeReplyBlockNoHydrate reports whether a completed main-session
// transcript reply block with blockID was already published for sessionID
// without hydrating a cold durable session into EventStore RAM (#7627).
func (es *EventStore) HasNativeReplyBlockNoHydrate(sessionID, blockID string) (found bool, inMemory bool) {
	if es == nil || strings.TrimSpace(sessionID) == "" || blockID == "" {
		return false, false
	}
	terminalOwnerID := "main:" + sessionID
	es.mu.RLock()
	if es.hydratedSessions[sessionID] || len(es.events[sessionID]) > 0 {
		for _, row := range es.events[sessionID] {
			if eventMatchesCompletedNativeReplyBlock(row, terminalOwnerID, blockID) {
				es.mu.RUnlock()
				return true, true
			}
		}
		es.mu.RUnlock()
		return false, true
	}
	journal := es.durableJournal
	es.mu.RUnlock()

	if journal == nil {
		return false, false
	}
	es.adoptJournaledSession(sessionID)
	if !es.sessionUsesDurableChatJournal(sessionID) {
		return false, false
	}
	if reader, ok := journal.(nativeNoHydrateReader); ok {
		if okFound, err := reader.HasNativeReplyBlockForSession(sessionID, terminalOwnerID, blockID); err == nil {
			return okFound, false
		}
	}
	persisted, err := journal.LoadTail(sessionID, es.maxEvents)
	if err != nil {
		return false, false
	}
	for _, row := range persisted {
		if eventMatchesCompletedNativeReplyBlock(row, terminalOwnerID, blockID) {
			return true, false
		}
	}
	return false, false
}

// UserMessagesForSession reads only user_message (event_id, content) rows for
// sessionID using the structured_chat_message_window partial index (#7627).
func (j *SQLiteEventJournal) UserMessagesForSession(sessionID string) ([]UserMessageSummary, error) {
	rows, err := j.reader().Query(
		`SELECT COALESCE(NULLIF(event_id, ''), json_extract(payload, '$.id'), ''),
		        COALESCE(
		          CASE WHEN json_type(payload, '$.data.data.content') = 'text' THEN json_extract(payload, '$.data.data.content') END,
		          CASE WHEN json_type(payload, '$.data.data.data.content') = 'text' THEN json_extract(payload, '$.data.data.data.content') END
		        )
		 FROM structured_chat_events
		 WHERE session_id = ?
		   AND `+chatMessagePredicate+`
		   AND json_extract(payload, '$.type') = 'user_message'
		 ORDER BY sequence ASC`,
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserMessageSummary
	for rows.Next() {
		var id string
		var content sql.NullString
		if err := rows.Scan(&id, &content); err != nil {
			return nil, err
		}
		if !content.Valid {
			continue
		}
		out = append(out, UserMessageSummary{ID: id, Content: content.String})
	}
	return out, rows.Err()
}

// HasAnyEventIDForSession checks event_id membership via the
// structured_chat_event_id index without loading full event payloads (#7627).
func (j *SQLiteEventJournal) HasAnyEventIDForSession(sessionID string, ids []string) (bool, error) {
	if len(ids) == 0 {
		return false, nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, sessionID)
	marks := make([]string, len(ids))
	for i, id := range ids {
		marks[i] = "?"
		args = append(args, id)
	}
	var one int
	err := j.reader().QueryRow(
		`SELECT 1 FROM structured_chat_events WHERE session_id = ? AND event_id IN (`+strings.Join(marks, ",")+`) LIMIT 1`,
		args...,
	).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// HasNativeReplyBlockForSession checks whether a completed main-session
// transcript reply block exists via structured_chat_message_window (#7627).
func (j *SQLiteEventJournal) HasNativeReplyBlockForSession(sessionID, terminalOwnerID, blockID string) (bool, error) {
	var one int
	err := j.reader().QueryRow(
		`SELECT 1 FROM structured_chat_events
		 WHERE session_id = ?
		   AND `+chatMessagePredicate+`
		   AND json_extract(payload, '$.type') = 'streaming_chunk'
		   AND json_extract(payload, '$.terminal_owner_id') = ?
		   AND json_extract(payload, '$.data.data.source') = 'transcript'
		   AND json_extract(payload, '$.data.data.metadata.assistant_block_id') = ?
		   AND json_extract(payload, '$.data.data.metadata.assistant_block_phase') = 'end'
		   AND COALESCE(json_extract(payload, '$.data.data.content'), '') <> ''
		 LIMIT 1`,
		sessionID, terminalOwnerID, blockID,
	).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}
