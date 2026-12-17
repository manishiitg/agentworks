package events

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestSQLiteEventJournalAppendAfterCloseReturnsSentinel(t *testing.T) {
	journal, err := OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteEventJournal: %v", err)
	}
	if err := journal.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Second Close is a safe no-op.
	if err := journal.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	_, _, err = journal.Append("session-1", Event{
		ID:        "evt-1",
		Type:      "unified_completion",
		SessionID: "session-1",
		Timestamp: time.Now(),
	})
	if !errors.Is(err, ErrEventJournalClosed) {
		t.Fatalf("Append after Close err = %v, want ErrEventJournalClosed", err)
	}
	if got := eventStoreAppendFailureReason(err); got != "journal_closed" {
		t.Fatalf("eventStoreAppendFailureReason = %q, want journal_closed", got)
	}
}

func TestEventStoreAppendFailureReason(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{ErrEventJournalClosed, "journal_closed"},
		{errors.New("sql: database is closed"), "journal_closed"},
		{errors.New("database is locked (SQLITE_BUSY)"), "db_busy"},
		{errors.New("no space left on device"), "disk_full"},
		{errors.New("disk I/O error"), "io_error"},
		{errors.New("unexpected error"), "write_failed"},
	}
	for _, tc := range cases {
		if got := eventStoreAppendFailureReason(tc.err); got != tc.want {
			t.Errorf("eventStoreAppendFailureReason(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}
