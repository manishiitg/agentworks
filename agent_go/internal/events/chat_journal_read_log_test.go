package events

import (
	"testing"
	"time"
)

// PLAT-746-2041: only reads at or above the threshold are logged.
func TestSlowChatJournalReadThreshold(t *testing.T) {
	if slowChatJournalRead(slowChatJournalReadThreshold - time.Millisecond) {
		t.Fatal("a read under the threshold must not be logged")
	}
	if !slowChatJournalRead(slowChatJournalReadThreshold) {
		t.Fatal("a read at the threshold must be logged")
	}
	if slowChatJournalReadThreshold != 500*time.Millisecond {
		t.Fatalf("threshold = %v, want 500ms", slowChatJournalReadThreshold)
	}
}
