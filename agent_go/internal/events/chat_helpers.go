package events

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// MaxChatHelperEvents bounds one helper-list read: enough rows for the
// helpers of a long chat, small enough to send in one response.
const MaxChatHelperEvents = 1000

type chatHelperEventsReader interface {
	ChatHelperEvents(context.Context, string, int) ([]Event, error)
}

type chatHelperEventsRawReader interface {
	ChatHelperEventsRaw(context.Context, string, int) ([]byte, int64, error)
}

// ChatHelperEvents returns the saved events that describe a chat's helper
// agents, oldest first: helper activity from Claude Code and Cursor, and the
// tool steps that start or check a Codex helper or a coding-agent job
// (#3245). It reads the whole saved chat, not the live window, so a long
// chat keeps its early helpers. The caller authorizes the session first.
func (es *EventStore) ChatHelperEvents(ctx context.Context, sessionID string) ([]Event, error) {
	if es == nil || sessionID == "" {
		return []Event{}, nil
	}
	es.adoptJournaledSession(sessionID)
	es.mu.RLock()
	reader, ok := es.durableJournal.(chatHelperEventsReader)
	es.mu.RUnlock()
	if !ok || reader == nil {
		return []Event{}, nil
	}
	return reader.ChatHelperEvents(ctx, sessionID, MaxChatHelperEvents)
}

// ChatHelperEventsRaw returns the pre-encoded JSON array of helper events and
// the session's latest journal sequence for ETag / cache validation (#4295).
func (es *EventStore) ChatHelperEventsRaw(ctx context.Context, sessionID string) ([]byte, int64, error) {
	if es == nil || sessionID == "" {
		return []byte("[]"), 0, nil
	}
	es.adoptJournaledSession(sessionID)
	es.mu.RLock()
	rawReader, ok := es.durableJournal.(chatHelperEventsRawReader)
	es.mu.RUnlock()
	if ok && rawReader != nil {
		return rawReader.ChatHelperEventsRaw(ctx, sessionID, MaxChatHelperEvents)
	}
	found, err := es.ChatHelperEvents(ctx, sessionID)
	if err != nil {
		return nil, 0, err
	}
	encoded, err := json.Marshal(found)
	if err != nil {
		return nil, 0, err
	}
	return encoded, int64(len(found)), nil
}

const chatHelperCacheMaxSessions = 64

type chatHelperRawCacheEntry struct {
	maxSeq  int64
	limit   int
	raws    [][]byte // oldest-first helper event payloads, len <= limit
	payload []byte
}

var chatHelperRawCache = struct {
	sync.Mutex
	entries map[string]chatHelperRawCacheEntry
	group   singleflight.Group
}{entries: make(map[string]chatHelperRawCacheEntry)}

// chatHelperPayloadPreFilter is a strict superset of the json_extract helper
// predicates. Using byte-level instr() on the BLOB payload in the inner WHERE
// clause lets SQLite skip JSON parsing for streaming_chunk and other non-helper
// rows (>90% of a chat).
const chatHelperPayloadPreFilter = `(instr(payload, CAST('"coding_agent_native_activity"' AS BLOB)) > 0
   OR instr(payload, CAST('"tool_call_start"' AS BLOB)) > 0
   OR instr(payload, CAST('"tool_call_end"' AS BLOB)) > 0
   OR instr(payload, CAST('"tool_call_error"' AS BLOB)) > 0)`

type chatHelperScanResult struct {
	payload []byte
	maxSeq  int64
}

func encodeRawJSONArray(raws [][]byte) []byte {
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, raw := range raws {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(raw)
	}
	buf.WriteByte(']')
	return buf.Bytes()
}

func storeChatHelperRawCache(cacheKey string, entry chatHelperRawCacheEntry) {
	chatHelperRawCache.Lock()
	if len(chatHelperRawCache.entries) >= chatHelperCacheMaxSessions {
		if _, exists := chatHelperRawCache.entries[cacheKey]; !exists {
			for k := range chatHelperRawCache.entries {
				delete(chatHelperRawCache.entries, k)
				break
			}
		}
	}
	chatHelperRawCache.entries[cacheKey] = entry
	chatHelperRawCache.Unlock()
}

func (j *SQLiteEventJournal) ChatHelperEventsRaw(ctx context.Context, sessionID string, limit int) ([]byte, int64, error) {
	if j == nil || j.db == nil || sessionID == "" {
		return []byte("[]"), 0, nil
	}
	if limit <= 0 || limit > MaxChatHelperEvents {
		limit = MaxChatHelperEvents
	}
	var maxSeq int64
	if err := j.reader().QueryRowContext(ctx, `SELECT COALESCE(MAX(sequence), 0) FROM structured_chat_events WHERE session_id=?`, sessionID).Scan(&maxSeq); err != nil {
		return nil, 0, err
	}
	cacheKey := j.path + "\x00" + sessionID
	chatHelperRawCache.Lock()
	entry, hasEntry := chatHelperRawCache.entries[cacheKey]
	if hasEntry && entry.maxSeq == maxSeq && entry.limit == limit {
		chatHelperRawCache.Unlock()
		return entry.payload, maxSeq, nil
	}
	chatHelperRawCache.Unlock()
	flightKey := fmt.Sprintf("%s\x00%d\x00%d", cacheKey, maxSeq, limit)
	ch := chatHelperRawCache.group.DoChan(flightKey, func() (any, error) {
		chatHelperRawCache.Lock()
		entry, hasEntry := chatHelperRawCache.entries[cacheKey]
		if hasEntry && entry.maxSeq == maxSeq && entry.limit == limit {
			chatHelperRawCache.Unlock()
			return chatHelperScanResult{payload: entry.payload, maxSeq: maxSeq}, nil
		}
		canIncremental := hasEntry && entry.limit == limit && maxSeq > entry.maxSeq
		prevSeq := entry.maxSeq
		prevRaws := entry.raws
		prevPayload := entry.payload
		chatHelperRawCache.Unlock()

		scanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()

		// Incremental scan (#4576): structured_chat_events is append-only per session,
		// so when maxSeq advances we only scan rows in (prevSeq, maxSeq] instead of
		// running json_extract over the entire session history again.
		if canIncremental {
			rows, err := j.reader().QueryContext(scanCtx, `SELECT payload FROM (
  SELECT sequence, payload, json_extract(payload,'$.type') AS type,
   json_extract(payload,'$.data.data.tool_name') AS tool_name,
   COALESCE(json_extract(payload,'$.data.data.record.kind'), json_extract(payload,'$.data.record.kind')) AS record_kind
  FROM structured_chat_events WHERE session_id=? AND sequence>? AND sequence<=? AND `+chatHelperPayloadPreFilter+`)
 WHERE (type='coding_agent_native_activity' AND record_kind='helper')
  OR (type IN ('tool_call_start','tool_call_end','tool_call_error') AND `+chatHelperToolMatch+`)
 ORDER BY sequence ASC`, sessionID, prevSeq, maxSeq)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			var delta [][]byte
			for rows.Next() {
				var payload []byte
				if err := rows.Scan(&payload); err != nil {
					return nil, err
				}
				if !json.Valid(payload) {
					continue
				}
				delta = append(delta, append([]byte(nil), payload...))
			}
			if err := rows.Err(); err != nil {
				return nil, err
			}
			if len(delta) == 0 {
				storeChatHelperRawCache(cacheKey, chatHelperRawCacheEntry{
					maxSeq:  maxSeq,
					limit:   limit,
					raws:    prevRaws,
					payload: prevPayload,
				})
				return chatHelperScanResult{payload: prevPayload, maxSeq: maxSeq}, nil
			}
			merged := make([][]byte, 0, len(prevRaws)+len(delta))
			merged = append(merged, prevRaws...)
			merged = append(merged, delta...)
			if len(merged) > limit {
				merged = merged[len(merged)-limit:]
			}
			encoded := encodeRawJSONArray(merged)
			storeChatHelperRawCache(cacheKey, chatHelperRawCacheEntry{
				maxSeq:  maxSeq,
				limit:   limit,
				raws:    merged,
				payload: encoded,
			})
			return chatHelperScanResult{payload: encoded, maxSeq: maxSeq}, nil
		}

		rows, err := j.reader().QueryContext(scanCtx, `SELECT payload FROM (
  SELECT sequence, payload, json_extract(payload,'$.type') AS type,
   json_extract(payload,'$.data.data.tool_name') AS tool_name,
   COALESCE(json_extract(payload,'$.data.data.record.kind'), json_extract(payload,'$.data.record.kind')) AS record_kind
  FROM structured_chat_events WHERE session_id=? AND sequence<=? AND `+chatHelperPayloadPreFilter+`)
 WHERE (type='coding_agent_native_activity' AND record_kind='helper')
  OR (type IN ('tool_call_start','tool_call_end','tool_call_error') AND `+chatHelperToolMatch+`)
 ORDER BY sequence DESC LIMIT ?`, sessionID, maxSeq, limit)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		raws := make([][]byte, 0, 32)
		for rows.Next() {
			var payload []byte
			if err := rows.Scan(&payload); err != nil {
				return nil, err
			}
			if !json.Valid(payload) {
				continue
			}
			raws = append(raws, append([]byte(nil), payload...))
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		for left, right := 0, len(raws)-1; left < right; left, right = left+1, right-1 {
			raws[left], raws[right] = raws[right], raws[left]
		}
		encoded := encodeRawJSONArray(raws)
		storeChatHelperRawCache(cacheKey, chatHelperRawCacheEntry{
			maxSeq:  maxSeq,
			limit:   limit,
			raws:    raws,
			payload: encoded,
		})
		return chatHelperScanResult{payload: encoded, maxSeq: maxSeq}, nil
	})
	select {
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, 0, res.Err
		}
		scanned := res.Val.(chatHelperScanResult)
		return scanned.payload, scanned.maxSeq, nil
	}
}

// The tools whose steps the helper list reads (see chatHelpers.ts). The job
// tools arrive with their server's prefix (mcp__llm-provider__...), so their
// names are matched by ending.
const chatHelperToolMatch = `(tool_name='spawnAgent'
   OR tool_name LIKE '%delegate\_coding\_agent' ESCAPE '\'
   OR tool_name LIKE '%get\_coding\_agent\_job' ESCAPE '\'
   OR tool_name LIKE '%cancel\_coding\_agent\_job' ESCAPE '\')`

func (j *SQLiteEventJournal) ChatHelperEvents(ctx context.Context, sessionID string, limit int) ([]Event, error) {
	if j == nil || j.db == nil || sessionID == "" {
		return []Event{}, nil
	}
	if limit <= 0 || limit > MaxChatHelperEvents {
		limit = MaxChatHelperEvents
	}
	rows, err := j.reader().QueryContext(ctx, `SELECT payload FROM (
  SELECT sequence, payload, json_extract(payload,'$.type') AS type,
   json_extract(payload,'$.data.data.tool_name') AS tool_name,
   COALESCE(json_extract(payload,'$.data.data.record.kind'), json_extract(payload,'$.data.record.kind')) AS record_kind
  FROM structured_chat_events WHERE session_id=? AND `+chatHelperPayloadPreFilter+`)
 WHERE (type='coding_agent_native_activity' AND record_kind='helper')
  OR (type IN ('tool_call_start','tool_call_end','tool_call_error') AND `+chatHelperToolMatch+`)
 ORDER BY sequence DESC LIMIT ?`, sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := make([]Event, 0, 32)
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		var event Event
		if err := json.Unmarshal(payload, &event); err != nil {
			continue // one unreadable row must not hide the rest of the list
		}
		found = append(found, event)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for left, right := 0, len(found)-1; left < right; left, right = left+1, right-1 {
		found[left], found[right] = found[right], found[left]
	}
	return found, nil
}
