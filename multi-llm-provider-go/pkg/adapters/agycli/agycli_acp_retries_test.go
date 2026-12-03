package agycli

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// agy's own retry errors ("API error (attempt N)") after the turn's floor are reported once each, and only while
// agy has written nothing after them.
func TestAgyACPRetriesReadTheNewestErrorStep(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".gemini", "antigravity-cli", "conversations")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "native.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE steps(idx INTEGER PRIMARY KEY,step_type INTEGER,status INTEGER,step_payload BLOB)`); err != nil {
		t.Fatal(err)
	}
	insert := func(idx, typ int, payload string) {
		t.Helper()
		if _, err := db.Exec(`INSERT OR REPLACE INTO steps VALUES(?,?,?,?)`, idx, typ, agyStepStatusDone, []byte(payload)); err != nil {
			t.Fatal(err)
		}
	}
	insert(0, agyStepExecutorError, "API error (attempt 3): an earlier turn")
	retries := agyACPOutcome{home: home}.BeginRetries("native")
	if n, detail := retries(); n != 0 || detail != "" {
		t.Fatalf("an earlier turn's retry counted: %d %q", n, detail)
	}
	insert(1, agyStepUser, "")
	insert(2, agyStepExecutorError, "\x12API error (attempt 1): request failed: read: operation timed out")
	if n, detail := retries(); n != 1 || detail != "API error (attempt 1): request failed: read: operation timed out" {
		t.Fatalf("attempt = %d detail = %q, want 1 + error", n, detail)
	}
	if n, _ := retries(); n != 0 {
		t.Fatalf("the same retry was reported twice: %d", n)
	}
	insert(3, agyStepExecutorError, "API error (attempt 2): stream reading error")
	insert(4, agyStepAssistant, "")
	if n, _ := retries(); n != 0 {
		t.Fatalf("a retry followed by a reply counted: %d", n)
	}
	insert(5, agyStepExecutorError, "quota exhausted")
	if n, _ := retries(); n != 0 {
		t.Fatalf("an error that is not a retry counted: %d", n)
	}
	if n, _ := (agyACPOutcome{home: home}).BeginRetries("missing")(); n != 0 {
		t.Fatal("a missing conversation reported a retry")
	}
}

// A stopped turn logs agy's newest steps, newest first, with the text of a newest error step.
func TestAgyACPDescribeRecordListsTheNewestSteps(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".gemini", "antigravity-cli", "conversations")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "native.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE steps(idx INTEGER PRIMARY KEY,step_type INTEGER,status INTEGER,step_payload BLOB)`); err != nil {
		t.Fatal(err)
	}
	for i, row := range []struct {
		typ, status int
		payload     string
	}{{agyStepUser, 3, ""}, {agyStepToolCall, 3, ""}, {agyStepExecutorError, 3, "\x12API error (attempt 2): read: operation timed out\x00"}} {
		if _, err := db.Exec(`INSERT INTO steps VALUES(?,?,?,?)`, i, row.typ, row.status, []byte(row.payload)); err != nil {
			t.Fatal(err)
		}
	}
	got := agyACPOutcome{home: home}.DescribeRecord("native")
	if want := "2:17:3,1:132:3,0:14:3 error=API error (attempt 2): read: operation timed out"; got != want {
		t.Fatalf("record = %q, want %q", got, want)
	}
	if got := (agyACPOutcome{home: home}).DescribeRecord("missing"); got != "unavailable" {
		t.Fatalf("missing record = %q", got)
	}
}
