package server

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
)

type countingTailJournal struct {
	*events.SQLiteEventJournal
	reads int
	fail  bool
}

func (j *countingTailJournal) VisitTail(sessionID string, limit int, visit func(events.Event) bool) (int64, int, error) {
	j.reads++
	if j.fail {
		return 0, 0, errors.New("disk read failed")
	}
	return j.SQLiteEventJournal.VisitTail(sessionID, limit, visit)
}

func newDiskReadsTestAPI(t *testing.T) (*StreamingAPI, *countingTailJournal) {
	t.Helper()
	resetProcessMonitorCachesForTest()
	journal, err := events.OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "events.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := costledger.NewSQLiteLedger(filepath.Join(t.TempDir(), "costs.db"))
	if err != nil {
		t.Fatal(err)
	}
	counting := &countingTailJournal{SQLiteEventJournal: journal}
	store := events.NewEventStore(1000)
	store.SetDurableJournal(counting)
	t.Cleanup(func() { store.Stop(); _ = ledger.Close(); _ = journal.Close() })
	return &StreamingAPI{eventStore: store, costLedger: ledger}, counting
}

// agePollAnswers makes every remembered answer older than the 15 s and 2 min limits that used to force a new read.
func agePollAnswers(api *StreamingAPI, sid string) {
	key := sessionUserInputCacheKey{store: api.eventStore, sessionID: sid}
	sessionUserInputStateCache.mu.Lock()
	if entry, ok := sessionUserInputStateCache.entries[key]; ok {
		entry.checkedAt = entry.checkedAt.Add(-time.Hour)
		sessionUserInputStateCache.entries[key] = entry
	}
	sessionUserInputStateCache.mu.Unlock()
	if cached, ok := processMonitorCostCache.Load(sid); ok {
		snap := cached.(processMonitorCostSnapshot)
		snap.fetchedAt = snap.fetchedAt.Add(-time.Hour)
		processMonitorCostCache.Store(sid, snap)
	}
}

// #8700: an idle chat with a pending card that is not in memory had its saved events read again every 15 s and 2 min.
func TestHeaderSummaryReadsAnUnchangedIdleChatFromDiskOnce(t *testing.T) {
	api, journal := newDiskReadsTestAPI(t)
	const sid = "idle-card-chat"
	add := func(id, kind string, at time.Time) {
		t.Helper()
		if _, _, err := journal.Append(sid, events.Event{ID: id, Type: kind, Timestamp: at}); err != nil {
			t.Fatal(err)
		}
	}
	yesterday := time.Now().Add(-48 * time.Hour)
	add("a", "user_message", yesterday)
	add("b", "unified_completion", yesterday)

	poll := func() *ActiveSessionInfo {
		return api.buildActiveSessionInfoSummaryWithContext(&ActiveSessionInfo{SessionID: sid, Status: "idle"}, map[string]bool{}, nil)
	}
	poll()
	first := journal.reads
	if first != 2 {
		t.Fatalf("first poll read the chat %d times, want 2 (waiting state, turn count)", first)
	}
	for range 20 {
		agePollAnswers(api, sid)
		if info := poll(); info.NeedsUserInput || info.TurnCount != 0 {
			t.Fatalf("unexpected state waiting=%v turns=%d", info.NeedsUserInput, info.TurnCount)
		}
	}
	if journal.reads != first {
		t.Fatalf("20 polls of an unchanged chat read it %d more times, want 0", journal.reads-first)
	}

	// A write to its saved events shows on the very next poll.
	add("c", "request_human_feedback", time.Now())
	if info := poll(); !info.NeedsUserInput {
		t.Fatal("a question saved after the last poll was not shown")
	}
	if _, err := journal.DeleteFromSequence(sid, 3); err != nil {
		t.Fatal(err)
	}
	if info := poll(); info.NeedsUserInput {
		t.Fatal("a question removed by a rewind is still shown")
	}
}

func TestLiveChatOnDiskReadsItsTailOnce(t *testing.T) {
	api, journal := newDiskReadsTestAPI(t)
	const sid = "live-disk-chat"
	if _, _, err := journal.Append(sid, events.Event{ID: "a", Type: "user_message", Timestamp: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		api.liveTail(sid)
	}
	if journal.reads != 1 {
		t.Fatalf("10 polls of an unchanged live chat read it %d times, want 1", journal.reads)
	}
	if _, _, err := journal.Append(sid, events.Event{ID: "b", Type: "tool_call_start", Timestamp: time.Now()}); err != nil {
		t.Fatal(err)
	}
	api.liveTail(sid)
	if journal.reads != 2 {
		t.Fatalf("reads after a new event = %d, want 2", journal.reads)
	}
}

// A failed read is not an answer: it must be tried again instead of hiding a question until the next write.
func TestWaitingStateIsReadAgainAfterAFailedRead(t *testing.T) {
	api, journal := newDiskReadsTestAPI(t)
	const sid = "failed-read-chat"
	if _, _, err := journal.Append(sid, events.Event{ID: "a", Type: "request_human_feedback", Timestamp: time.Now()}); err != nil {
		t.Fatal(err)
	}
	journal.fail = true
	if waiting, _, _, _ := api.deriveSessionUserInputState(sid); waiting {
		t.Fatal("unexpected waiting state from a failed read")
	}
	journal.fail = false
	agePollAnswers(api, sid)
	if waiting, _, _, _ := api.deriveSessionUserInputState(sid); !waiting {
		t.Fatal("the failed read was kept as the answer")
	}
}
