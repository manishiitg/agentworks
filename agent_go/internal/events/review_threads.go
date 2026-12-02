package events

import (
	"context"
	"encoding/json"
)

// ReviewThreadEventType is one change to a chat's review thread (a comment on
// diff lines). Each row carries the thread's whole state; the newest row for a
// thread id wins, so the journal is the thread store.
const ReviewThreadEventType = "review_thread"

// ReplyReviewOutcomeEventType binds the review threads one agent turn handled
// to that turn's reply (start_sequence/end_sequence), for the reply's ✓ list.
const ReplyReviewOutcomeEventType = "reply_review_outcome"

// maxReviewThreadRows bounds one read; a chat keeps at most a few hundred threads.
const maxReviewThreadRows = 5000

// ReviewThreadRow is one journaled review_thread event with its chat sequence.
type ReviewThreadRow struct {
	Sequence int64
	Event    Event
}

type reviewThreadReader interface {
	ReviewThreadRows(context.Context, string) ([]ReviewThreadRow, error)
}

// ReviewThreadRows reads every review_thread event of a chat, oldest first,
// from accepted chat history. ok is false when the chat is not saved to a
// durable journal (its threads could not be stored either).
// The caller authorizes the session first.
func (es *EventStore) ReviewThreadRows(ctx context.Context, sessionID string) (rows []ReviewThreadRow, ok bool, err error) {
	es.adoptJournaledSession(sessionID)
	es.mu.RLock()
	reader, ok := es.durableJournal.(reviewThreadReader)
	class := es.persistenceClasses[sessionID]
	es.mu.RUnlock()
	if !ok || class != SessionPersistenceInteractiveChat {
		return nil, false, nil
	}
	rows, err = reader.ReviewThreadRows(ctx, sessionID)
	return rows, true, err
}

func (j *SQLiteEventJournal) ReviewThreadRows(ctx context.Context, sessionID string) ([]ReviewThreadRow, error) {
	result, err := j.reader().QueryContext(ctx, `SELECT sequence, payload FROM structured_chat_events
 WHERE session_id=? AND json_extract(payload,'$.type')='review_thread'
 ORDER BY sequence ASC LIMIT ?`, sessionID, maxReviewThreadRows)
	if err != nil {
		return nil, err
	}
	defer result.Close()
	var rows []ReviewThreadRow
	for result.Next() {
		var row ReviewThreadRow
		var raw []byte
		if err := result.Scan(&row.Sequence, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &row.Event); err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, result.Err()
}
