package events

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Status polls ask the same questions about a chat that is not in memory (is it waiting, how many turns) every few
// seconds. The revision says whether the journal was written since the last answer, so an unchanged chat is not read and
// decoded again (#8700).

// DurableEventJournalRevision reports a number that changes whenever this process changes a session's rows.
type DurableEventJournalRevision interface {
	SessionRevision(sessionID string) uint64
}

// DurableEventJournalTailVisitor walks the newest rows first and stops reading when visit returns false.
type DurableEventJournalTailVisitor interface {
	VisitTail(sessionID string, limit int, visit func(Event) bool) (newestSequence int64, decoded int, err error)
}

var errDurableSessionProbe = errors.New("durable session probe failed")

// sessionRevisions numbers writes from one counter, so a session that is deleted and written again never repeats a number.
type sessionRevisions struct {
	mu     sync.RWMutex
	last   uint64
	values map[string]uint64
}

func (r *sessionRevisions) bump(sessionIDs ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = make(map[string]uint64)
	}
	for _, sessionID := range sessionIDs {
		r.last++
		r.values[sessionID] = r.last
	}
}

// SessionRevision is 0 until this process writes the session. Every committed insert, rewrite and delete raises it.
func (j *SQLiteEventJournal) SessionRevision(sessionID string) uint64 {
	if j == nil {
		return 0
	}
	j.revisions.mu.RLock()
	defer j.revisions.mu.RUnlock()
	return j.revisions.values[sessionID]
}

func (j *SQLiteEventJournal) VisitTail(sessionID string, limit int, visit func(Event) bool) (int64, int, error) {
	if j == nil || j.db == nil || sessionID == "" || limit <= 0 || visit == nil {
		return 0, 0, nil
	}
	conn, finish, err := j.coldReadConnection("visit_tail", sessionID)
	if err != nil {
		return 0, 0, err
	}
	defer finish()
	rows, err := conn.QueryContext(context.Background(), `SELECT payload FROM structured_chat_events WHERE session_id = ? ORDER BY sequence DESC LIMIT ?`, sessionID, limit)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	var newest int64
	decoded := 0
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return newest, decoded, err
		}
		var event Event
		if err := json.Unmarshal(payload, &event); err != nil {
			return newest, decoded, err
		}
		if decoded == 0 {
			newest = event.Sequence
		}
		decoded++
		if !visit(event) {
			return newest, decoded, nil
		}
	}
	return newest, decoded, rows.Err()
}

// DurableRevision returns the journal revision of a session. ok is false when the journal does not track one.
func (es *EventStore) DurableRevision(sessionID string) (revision uint64, ok bool) {
	if es == nil {
		return 0, false
	}
	es.mu.RLock()
	journal, ok := es.durableJournal.(DurableEventJournalRevision)
	es.mu.RUnlock()
	if !ok {
		return 0, false
	}
	return journal.SessionRevision(strings.TrimSpace(sessionID)), true
}

// DiskTailUnchanged reports whether an answer derived from the session's saved events at revision still holds.
func (es *EventStore) DiskTailUnchanged(sessionID string, revision uint64) bool {
	current, ok := es.DurableRevision(sessionID)
	if !ok || current != revision {
		return false
	}
	diskTailReads.reused.Add(1)
	maybeLogDiskTailReads()
	return true
}

// VisitLastEventsNoHydrateChecked is VisitLastEventsNoHydrate that also says when the saved events could not be read, so
// a caller never keeps an answer built from a failed read.
func (es *EventStore) VisitLastEventsNoHydrateChecked(sessionID string, n int, visit func(Event) bool) (inMemory bool, seq int64, err error) {
	if es == nil || strings.TrimSpace(sessionID) == "" || n <= 0 || visit == nil {
		return false, 0, nil
	}
	es.mu.RLock()
	if es.hydratedSessions[sessionID] || len(es.events[sessionID]) > 0 {
		defer es.mu.RUnlock()
		src := es.events[sessionID]
		start := max(len(src)-n, 0)
		for i := len(src) - 1; i >= start; i-- {
			if !visit(src[i]) {
				break
			}
		}
		return true, es.nextSequence[sessionID], nil
	}
	journal := es.durableJournal
	es.mu.RUnlock()
	if journal == nil {
		return false, 0, nil
	}
	durable, err := es.coldSessionIsDurable(sessionID)
	if err != nil || !durable {
		return false, 0, err
	}

	started := time.Now()
	decoded := 0
	if visitor, ok := journal.(DurableEventJournalTailVisitor); ok {
		seq, decoded, err = visitor.VisitTail(sessionID, n, visit)
	} else {
		var persisted []Event
		persisted, err = journal.LoadTail(sessionID, n)
		decoded = len(persisted)
		if err == nil && decoded > 0 {
			seq = persisted[decoded-1].Sequence
			for i := decoded - 1; i >= 0; i-- {
				if !visit(persisted[i]) {
					break
				}
			}
		}
	}
	noteDiskTailRead(decoded, time.Since(started))
	if err != nil {
		return false, 0, err
	}
	return false, seq, nil
}

// coldSessionIsDurable classifies the session if needed. A failed probe is an error, not "no saved events".
func (es *EventStore) coldSessionIsDurable(sessionID string) (bool, error) {
	es.adoptJournaledSession(sessionID)
	es.mu.RLock()
	defer es.mu.RUnlock()
	class, classified := es.persistenceClasses[sessionID]
	if _, canProbe := es.durableJournal.(DurableEventJournalSessionProbe); canProbe && !classified && !es.journalProbed[sessionID] {
		return false, errDurableSessionProbe
	}
	return class == SessionPersistenceInteractiveChat, nil
}

// diskTailReads sums saved-event tail reads for chats that are not in memory, logged at most once a minute.
var diskTailReads struct {
	reads, decoded, reused, elapsedNano, lastLogNano atomic.Int64
}

func noteDiskTailRead(decoded int, elapsed time.Duration) {
	diskTailReads.reads.Add(1)
	diskTailReads.decoded.Add(int64(decoded))
	diskTailReads.elapsedNano.Add(int64(elapsed))
	maybeLogDiskTailReads()
}

func maybeLogDiskTailReads() {
	now := time.Now().UnixNano()
	last := diskTailReads.lastLogNano.Load()
	if last != 0 && now-last < int64(time.Minute) {
		return
	}
	if !diskTailReads.lastLogNano.CompareAndSwap(last, now) || last == 0 {
		return
	}
	log.Printf("[EVENT_STORE] event=disk_tail_batch reads=%d decoded_events=%d read_ms=%d reused_unchanged=%d",
		diskTailReads.reads.Swap(0), diskTailReads.decoded.Swap(0),
		time.Duration(diskTailReads.elapsedNano.Swap(0)).Milliseconds(), diskTailReads.reused.Swap(0))
}
