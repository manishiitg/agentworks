package agycli

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestAgyCopyDBFileStreamsAndReusesUnchangedSnapshot(t *testing.T) {
	agyResetDBSnapshotsForTest()
	t.Cleanup(agyResetDBSnapshotsForTest)

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conv-stream.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE steps(idx INTEGER PRIMARY KEY, step_type INTEGER, step_payload BLOB, status INTEGER)`); err != nil {
		t.Fatal(err)
	}
	// Populate >2 MiB so any whole-file os.ReadFile would visibly spike heap allocs.
	bigBlob := []byte(strings.Repeat("x", 64*1024))
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		if _, err := tx.Exec(`INSERT INTO steps VALUES(?,?,?,3)`, i, agyStepAssistant, bigBlob); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() < 2*1024*1024 {
		t.Fatalf("expected >=2 MiB test DB, got %d bytes", info.Size())
	}

	// Measure streaming copy helper directly on the >2 MiB file: must stay far
	// below the file size (proving no whole-file os.ReadFile buffer).
	streamDst, err := os.CreateTemp(dir, "stream-check-*.db")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agyStreamCopyToFile(streamDst, dbPath); err != nil {
		_ = streamDst.Close()
		t.Fatal(err)
	}
	_ = streamDst.Close()
	streamDst2, err := os.CreateTemp(dir, "stream-check2-*.db")
	if err != nil {
		t.Fatal(err)
	}
	var beforeMem, afterMem runtime.MemStats
	runtime.ReadMemStats(&beforeMem)
	copiedBytes, err := agyStreamCopyToFile(streamDst2, dbPath)
	runtime.ReadMemStats(&afterMem)
	_ = streamDst2.Close()
	if err != nil {
		t.Fatal(err)
	}
	if copiedBytes != info.Size() {
		t.Fatalf("expected %d copied bytes, got %d", info.Size(), copiedBytes)
	}
	allocDelta := afterMem.TotalAlloc - beforeMem.TotalAlloc
	if allocDelta >= 256*1024 {
		t.Fatalf("expected streaming copy of %d-byte DB to allocate <256 KiB, got %d bytes", info.Size(), allocDelta)
	}

	tmp1, cleanup1, err := agyCopyDBFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := agyDBCopyStats.copied.Load(); got != 1 {
		cleanup1()
		t.Fatalf("expected 1 copy on first read, got %d", got)
	}

	// Concurrent reads against the unchanged source must reuse tmp1 with zero extra copies.
	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, c, err := agyCopyDBFile(dbPath)
			if err != nil {
				errCh <- err
				return
			}
			defer c()
			if p != tmp1 {
				errCh <- os.ErrInvalid
				return
			}
			rdb, err := sql.Open("sqlite", "file:"+p)
			if err != nil {
				errCh <- err
				return
			}
			defer rdb.Close()
			var count int
			if err := rdb.QueryRow(`SELECT COUNT(*) FROM steps`).Scan(&count); err != nil {
				errCh <- err
				return
			}
			if count != 40 {
				errCh <- os.ErrInvalid
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		cleanup1()
		t.Fatalf("concurrent snapshot read failed: %v", err)
	}
	if got := agyDBCopyStats.copied.Load(); got != 1 {
		cleanup1()
		t.Fatalf("expected unchanged concurrent reads to reuse snapshot (copied=1), got %d", got)
	}
	if got := agyDBCopyStats.reused.Load(); got != 8 {
		cleanup1()
		t.Fatalf("expected 8 reused reads, got %d", got)
	}
	if saved := agyDBCopyStats.savedBytes.Load(); saved < info.Size()*8 {
		cleanup1()
		t.Fatalf("expected savedBytes >= %d, got %d", info.Size()*8, saved)
	}

	// Mutate the source DB (WAL write). Even while tmp1 is still held by cleanup1,
	// the next read must detect the change, copy once, and see the new row.
	if _, err := db.Exec(`INSERT INTO steps VALUES(?,?,?,3)`, 40, agyStepUser, []byte("new-wal-step")); err != nil {
		cleanup1()
		t.Fatal(err)
	}
	tmp2, cleanup2, err := agyCopyDBFile(dbPath)
	if err != nil {
		cleanup1()
		t.Fatal(err)
	}
	if tmp2 == tmp1 {
		cleanup1()
		cleanup2()
		t.Fatalf("expected changed DB to create a fresh temp snapshot")
	}
	if got := agyDBCopyStats.copied.Load(); got != 2 {
		cleanup1()
		cleanup2()
		t.Fatalf("expected 2 copies after source mutation, got %d", got)
	}
	// tmp1 must stay alive while reader 1 holds it, then be removed on cleanup1().
	if _, err := os.Stat(tmp1); err != nil {
		cleanup1()
		cleanup2()
		t.Fatalf("expected held retired snapshot %s to remain until cleanup1: %v", tmp1, err)
	}
	cleanup1()
	if _, err := os.Stat(tmp1); !os.IsNotExist(err) {
		cleanup2()
		t.Fatalf("expected retired snapshot %s to be deleted after final cleanup, err=%v", tmp1, err)
	}

	rdb2, err := sql.Open("sqlite", "file:"+tmp2)
	if err != nil {
		cleanup2()
		t.Fatal(err)
	}
	var count2 int
	if err := rdb2.QueryRow(`SELECT COUNT(*) FROM steps`).Scan(&count2); err != nil {
		_ = rdb2.Close()
		cleanup2()
		t.Fatal(err)
	}
	_ = rdb2.Close()
	cleanup2()
	if count2 != 41 {
		t.Fatalf("expected 41 steps after WAL write, got %d", count2)
	}
}
