package server

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSweepOrphanedOfflineJournalTempFiles(t *testing.T) {
	docsRoot := t.TempDir()
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

	journalDir := filepath.Join(docsRoot, "_system", "crew-data", "proj-1", "offline-source-journals", "conversation-abc", "0123456789abcdef")
	if err := os.MkdirAll(journalDir, 0o700); err != nil {
		t.Fatal(err)
	}

	writeAged := func(path string, content string, age time.Duration) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(-age)
		if err := os.Chtimes(path, ts, ts); err != nil {
			t.Fatal(err)
		}
	}

	stale1 := filepath.Join(journalDir, ".journal-111111")
	stale2 := filepath.Join(journalDir, ".journal-222222")
	fresh := filepath.Join(journalDir, ".journal-fresh")
	messages := filepath.Join(journalDir, "messages.jsonl")
	source := filepath.Join(journalDir, "source.json")
	ack := filepath.Join(journalDir, "ack.json")
	handback := filepath.Join(journalDir, "handback.json")
	rewind := filepath.Join(journalDir, crewOfflineRewindMarker)

	writeAged(stale1, strings.Repeat("a", 1024), 2*time.Hour)
	writeAged(stale2, strings.Repeat("b", 512), 24*time.Hour)
	writeAged(fresh, strings.Repeat("c", 256), 15*time.Minute)
	writeAged(messages, `{"role":"human"}`+"\n", 48*time.Hour)
	writeAged(source, `{"size":17}`, 48*time.Hour)
	writeAged(ack, `{"offset":17}`, 48*time.Hour)
	writeAged(handback, `{}`, 48*time.Hour)
	writeAged(rewind, "rewind\n", 48*time.Hour)

	// Symlinked temp file and symlinked conversation dir pointing outside docsRoot must never be deleted.
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, ".journal-outside")
	writeAged(outsideFile, "keep-outside", 24*time.Hour)
	symlinkFile := filepath.Join(journalDir, ".journal-link")
	if err := os.Symlink(outsideFile, symlinkFile); err != nil {
		t.Fatal(err)
	}
	symlinkConv := filepath.Join(docsRoot, "_system", "crew-data", "proj-1", "offline-source-journals", "conversation-link")
	if err := os.Symlink(outsideDir, symlinkConv); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	removed, freed := sweepOrphanedOfflineJournalTempFiles(docsRoot, now, time.Hour)
	if removed != 2 {
		t.Fatalf("removed = %d, want 2", removed)
	}
	if freed != 1536 {
		t.Fatalf("bytesFreed = %d, want 1536", freed)
	}

	for _, gone := range []string{stale1, stale2} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be deleted, err=%v", gone, err)
		}
	}
	for _, kept := range []string{fresh, messages, source, ack, handback, rewind, outsideFile, symlinkFile} {
		if _, err := os.Lstat(kept); err != nil {
			t.Fatalf("expected %s to remain intact, err=%v", kept, err)
		}
	}

	logOut := buf.String()
	wantLog := "[DISK_CLEANUP] kind=offline_journal_tmp removed=2 bytes_freed=1536 scanned=4"
	if !strings.Contains(logOut, wantLog) {
		t.Fatalf("expected log containing %q, got:\n%s", wantLog, logOut)
	}
}
