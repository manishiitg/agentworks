package agycli

import (
	"context"
	"database/sql"
	"encoding/binary"
	"io"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const (
	agyCopyBufferSize = 32 * 1024
	agyMaxDBSnapshots = 32
)

var agyCopyBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, agyCopyBufferSize)
		return &buf
	},
}

// agyDBFileStamp identifies the exact on-disk state of a conversation SQLite DB
// plus its -wal companion. Including the 4-byte SQLite header change counter
// (offset 24) and 8-byte WAL salt (offset 16) catches in-place SQLite commits
// that keep file size and coarse filesystem mtime unchanged.
type agyDBFileStamp struct {
	dbSize        int64
	dbModNano     int64
	changeCounter uint32
	hasWAL        bool
	walSize       int64
	walModNano    int64
	walSalt1      uint32
	walSalt2      uint32
}

type agyDBSnapshot struct {
	stamp    agyDBFileStamp
	tmpPath  string
	refs     int
	retired  bool
	lastUsed time.Time
}

var agyDBSnapshotStore = struct {
	mu      sync.Mutex
	entries map[string]*agyDBSnapshot
}{
	entries: map[string]*agyDBSnapshot{},
}

type agyDBCopyCounters struct {
	copied     atomic.Int64
	reused     atomic.Int64
	bytes      atomic.Int64
	savedBytes atomic.Int64
}

var agyDBCopyStats agyDBCopyCounters

// agyResetDBSnapshotsForTest clears cached temp copies and counters in unit tests.
func agyResetDBSnapshotsForTest() {
	agyDBSnapshotStore.mu.Lock()
	var toRemove []string
	for k, snap := range agyDBSnapshotStore.entries {
		delete(agyDBSnapshotStore.entries, k)
		snap.retired = true
		if snap.refs == 0 {
			toRemove = append(toRemove, snap.tmpPath)
		}
	}
	agyDBSnapshotStore.mu.Unlock()
	for _, p := range toRemove {
		agyRemoveTempDBFiles(p)
	}
	agyDBCopyStats.copied.Store(0)
	agyDBCopyStats.reused.Store(0)
	agyDBCopyStats.bytes.Store(0)
	agyDBCopyStats.savedBytes.Store(0)
}

func agyRemoveTempDBFiles(tmpPath string) {
	if tmpPath == "" {
		return
	}
	_ = os.Remove(tmpPath)
	_ = os.Remove(tmpPath + "-wal")
	_ = os.Remove(tmpPath + "-shm")
}

func statAgyDBStamp(path string) (agyDBFileStamp, error) {
	info, err := os.Stat(path)
	if err != nil {
		return agyDBFileStamp{}, err
	}
	stamp := agyDBFileStamp{
		dbSize:    info.Size(),
		dbModNano: info.ModTime().UnixNano(),
	}
	if f, err := os.Open(path); err == nil {
		var hdr [4]byte
		if n, _ := f.ReadAt(hdr[:], 24); n == 4 {
			stamp.changeCounter = binary.BigEndian.Uint32(hdr[:])
		}
		_ = f.Close()
	}
	if walInfo, err := os.Stat(path + "-wal"); err == nil {
		stamp.hasWAL = true
		stamp.walSize = walInfo.Size()
		stamp.walModNano = walInfo.ModTime().UnixNano()
		if wf, err := os.Open(path + "-wal"); err == nil {
			var salt [8]byte
			if n, _ := wf.ReadAt(salt[:], 16); n == 8 {
				stamp.walSalt1 = binary.BigEndian.Uint32(salt[0:4])
				stamp.walSalt2 = binary.BigEndian.Uint32(salt[4:8])
			}
			_ = wf.Close()
		}
	}
	return stamp, nil
}

// agyStreamCopyToFile copies srcPath into dst using a bounded 32 KiB buffer so
// large conversation DBs are never loaded into Go heap via os.ReadFile.
func agyStreamCopyToFile(dst *os.File, srcPath string) (int64, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return 0, err
	}
	defer func() { _ = src.Close() }()
	bufPtr := agyCopyBufPool.Get().(*[]byte)
	defer agyCopyBufPool.Put(bufPtr)
	return io.CopyBuffer(dst, src, *bufPtr)
}

func agyStreamCopyFile(dstPath, srcPath string) (int64, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return 0, err
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	bufPtr := agyCopyBufPool.Get().(*[]byte)
	defer agyCopyBufPool.Put(bufPtr)
	n, copyErr := io.CopyBuffer(dst, src, *bufPtr)
	closeErr := dst.Close()
	if copyErr != nil {
		return n, copyErr
	}
	return n, closeErr
}

// agyNormalizeCopiedDB checkpoints any copied -wal into the temp .db and switches
// it to DELETE journal mode once, so subsequent concurrent read-only opens share
// the immutable temp snapshot without WAL recovery or lock contention.
func agyNormalizeCopiedDB(tmpPath string) {
	db, err := sql.Open("sqlite", "file:"+tmpPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return
	}
	ctx := context.Background()
	_, cpErr := db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	_, jmErr := db.ExecContext(ctx, `PRAGMA journal_mode=DELETE`)
	_ = db.Close()
	if cpErr == nil && jmErr == nil {
		_ = os.Remove(tmpPath + "-wal")
		_ = os.Remove(tmpPath + "-shm")
	}
}

func agyReleaseDBSnapshot(snap *agyDBSnapshot) {
	agyDBSnapshotStore.mu.Lock()
	snap.refs--
	remove := snap.retired && snap.refs <= 0
	tmpPath := snap.tmpPath
	agyDBSnapshotStore.mu.Unlock()
	if remove {
		agyRemoveTempDBFiles(tmpPath)
	}
}

func agyLogDBCopySummary(copied, reused, bytes, savedBytes, copyMS int64) {
	total := copied + reused
	if total == 1 || total%50 == 0 || copyMS >= 50 {
		log.Printf("[AGY_DB_COPY] copied=%d reused=%d bytes=%d saved_bytes=%d copy_ms=%d", copied, reused, bytes, savedBytes, copyMS)
	}
}

// agyCopyDBFile returns a temp SQLite snapshot of a conversation .db plus its
// -wal companion for WAL-safe reading without touching the user's config dir.
// When the source (size, mtime, change counter, WAL stamp) is unchanged, it
// reuses the existing temp snapshot instead of copying again; when changed, it
// streams via a 32 KiB buffer (never reading the full DB into Go heap).
// Callers must run cleanup.
func agyCopyDBFile(path string) (tmpPath string, cleanup func(), err error) {
	stamp, err := statAgyDBStamp(path)
	if err != nil {
		return "", nil, err
	}

	now := time.Now()
	agyDBSnapshotStore.mu.Lock()
	if snap := agyDBSnapshotStore.entries[path]; snap != nil && snap.stamp == stamp {
		if _, statErr := os.Stat(snap.tmpPath); statErr == nil {
			snap.refs++
			snap.lastUsed = now
			agyDBSnapshotStore.mu.Unlock()
			reused := agyDBCopyStats.reused.Add(1)
			saved := agyDBCopyStats.savedBytes.Add(stamp.dbSize + stamp.walSize)
			agyLogDBCopySummary(agyDBCopyStats.copied.Load(), reused, agyDBCopyStats.bytes.Load(), saved, 0)
			var once sync.Once
			return snap.tmpPath, func() { once.Do(func() { agyReleaseDBSnapshot(snap) }) }, nil
		}
		delete(agyDBSnapshotStore.entries, path)
		snap.retired = true
	}
	agyDBSnapshotStore.mu.Unlock()

	started := time.Now()
	tmp, err := os.CreateTemp("", "agy-turn-*.db")
	if err != nil {
		return "", nil, err
	}
	tmpPath = tmp.Name()
	nDB, err := agyStreamCopyToFile(tmp, path)
	if err != nil {
		_ = tmp.Close()
		agyRemoveTempDBFiles(tmpPath)
		return "", nil, err
	}
	if err := tmp.Close(); err != nil {
		agyRemoveTempDBFiles(tmpPath)
		return "", nil, err
	}
	var nWAL int64
	if stamp.hasWAL {
		if n, walErr := agyStreamCopyFile(tmpPath+"-wal", path+"-wal"); walErr == nil {
			nWAL = n
		} else if !os.IsNotExist(walErr) {
			agyRemoveTempDBFiles(tmpPath)
			return "", nil, walErr
		}
	}
	agyNormalizeCopiedDB(tmpPath)

	copyMS := time.Since(started).Milliseconds()
	copied := agyDBCopyStats.copied.Add(1)
	totalBytes := agyDBCopyStats.bytes.Add(nDB + nWAL)
	agyLogDBCopySummary(copied, agyDBCopyStats.reused.Load(), totalBytes, agyDBCopyStats.savedBytes.Load(), copyMS)

	newSnap := &agyDBSnapshot{
		stamp:    stamp,
		tmpPath:  tmpPath,
		refs:     1,
		lastUsed: time.Now(),
	}
	var toRemove []string
	agyDBSnapshotStore.mu.Lock()
	if existing := agyDBSnapshotStore.entries[path]; existing != nil {
		if existing.stamp == stamp {
			// Another goroutine published the exact same stamp concurrently.
			existing.refs++
			existing.lastUsed = time.Now()
			agyDBSnapshotStore.mu.Unlock()
			agyRemoveTempDBFiles(tmpPath)
			var once sync.Once
			return existing.tmpPath, func() { once.Do(func() { agyReleaseDBSnapshot(existing) }) }, nil
		}
		existing.retired = true
		if existing.refs <= 0 {
			toRemove = append(toRemove, existing.tmpPath)
		}
	}
	agyDBSnapshotStore.entries[path] = newSnap
	for len(agyDBSnapshotStore.entries) > agyMaxDBSnapshots {
		var oldestKey string
		var oldest *agyDBSnapshot
		for k, candidate := range agyDBSnapshotStore.entries {
			if k == path {
				continue
			}
			if oldest == nil || candidate.lastUsed.Before(oldest.lastUsed) {
				oldestKey, oldest = k, candidate
			}
		}
		if oldest == nil {
			break
		}
		delete(agyDBSnapshotStore.entries, oldestKey)
		oldest.retired = true
		if oldest.refs <= 0 {
			toRemove = append(toRemove, oldest.tmpPath)
		}
	}
	agyDBSnapshotStore.mu.Unlock()
	for _, p := range toRemove {
		agyRemoveTempDBFiles(p)
	}
	var once sync.Once
	return newSnap.tmpPath, func() { once.Do(func() { agyReleaseDBSnapshot(newSnap) }) }, nil
}
