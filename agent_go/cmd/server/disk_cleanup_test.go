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

func TestSweepRotatedWorkspaceLogs(t *testing.T) {
	logDir := t.TempDir()
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

	writeAged := func(path string, n int, age time.Duration) {
		t.Helper()
		if err := os.WriteFile(path, bytes.Repeat([]byte("x"), n), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(-age)
		if err := os.Chtimes(path, ts, ts); err != nil {
			t.Fatal(err)
		}
	}

	// 5 stale rotated files: newest 3 kept, oldest 2 deleted.
	r1 := filepath.Join(logDir, "workspace_debug.log.rotate.1001")
	r2 := filepath.Join(logDir, "workspace_debug.log.rotate.1002")
	r3 := filepath.Join(logDir, "workspace_debug.log.rotate.1003")
	r4 := filepath.Join(logDir, "workspace_debug.log.rotate.1004")
	r5 := filepath.Join(logDir, "workspace_debug.log.rotate.1005")
	writeAged(r1, 100, 10*time.Minute)
	writeAged(r2, 200, 20*time.Minute)
	writeAged(r3, 300, 30*time.Minute)
	writeAged(r4, 400, 2*time.Hour)
	writeAged(r5, 500, 48*time.Hour)

	// Active/live logs and unrelated files must never be removed.
	liveWS := filepath.Join(logDir, "workspace_debug.log")
	liveSrv := filepath.Join(logDir, "server_debug.log")
	writeAged(liveWS, 128, 72*time.Hour)
	writeAged(liveSrv, 128, 72*time.Hour)

	// Symlink matching the prefix pointing outside must never be deleted or followed.
	outside := filepath.Join(t.TempDir(), "outside.log")
	writeAged(outside, 999, 72*time.Hour)
	sym := filepath.Join(logDir, "workspace_debug.log.rotate.9999")
	if err := os.Symlink(outside, sym); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	removed, freed, kept := sweepRotatedWorkspaceLogs(logDir, now, 3, 5*time.Minute)
	if removed != 2 || freed != 900 || kept != 3 {
		t.Fatalf("got removed=%d freed=%d kept=%d, want 2/900/3", removed, freed, kept)
	}
	for _, gone := range []string{r4, r5} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s deleted, err=%v", gone, err)
		}
	}
	for _, present := range []string{r1, r2, r3, liveWS, liveSrv, outside, sym} {
		if _, err := os.Lstat(present); err != nil {
			t.Fatalf("expected %s kept, err=%v", present, err)
		}
	}
	wantLog := "[DISK_CLEANUP] kind=workspace_rotated_logs removed=2 bytes_freed=900 kept=3"
	if !strings.Contains(buf.String(), wantLog) {
		t.Fatalf("expected log containing %q, got:\n%s", wantLog, buf.String())
	}

	// Verify active-grace protection: 4 files all modified <5m ago are all kept.
	graceDir := t.TempDir()
	for i := 0; i < 4; i++ {
		writeAged(filepath.Join(graceDir, "workspace_debug.log.rotate."+string(rune('a'+i))), 64, 30*time.Second)
	}
	r, _, k := sweepRotatedWorkspaceLogs(graceDir, now, 3, 5*time.Minute)
	if r != 0 || k != 4 {
		t.Fatalf("active grace failed: removed=%d kept=%d, want 0/4", r, k)
	}
}

func TestSweepAutoPprofDirs(t *testing.T) {
	pprofDir := t.TempDir()
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

	makeCapture := func(name string, size int, age time.Duration) string {
		t.Helper()
		dir := filepath.Join(pprofDir, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "heap.pprof")
		if err := os.WriteFile(file, bytes.Repeat([]byte("p"), size), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(-age)
		if err := os.Chtimes(file, ts, ts); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(dir, ts, ts); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	// 12 captures within 7d: newest 10 kept, oldest 2 (cap11, cap12) removed by count cap.
	var recent []string
	for i := 1; i <= 12; i++ {
		name := now.Add(-time.Duration(i) * time.Hour).Format("20060102-150405")
		recent = append(recent, makeCapture(name, 100, time.Duration(i)*time.Hour))
	}
	// 1 capture older than 7d (removed by age cap even if count were <10).
	oldDir := makeCapture("20261201-100000", 250, 11*24*time.Hour)
	// Non-timestamp directory and symlinked timestamp dir must never be touched.
	keepOther := makeCapture("manual-notes", 300, 30*24*time.Hour)
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "heap.pprof")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	symDir := filepath.Join(pprofDir, "20261101-010203")
	if err := os.Symlink(outside, symDir); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	removed, freed, kept := sweepAutoPprofDirs(pprofDir, now, 10, 7*24*time.Hour)
	if removed != 3 || freed != 450 || kept != 10 {
		t.Fatalf("got removed=%d freed=%d kept=%d, want 3/450/10", removed, freed, kept)
	}
	for _, gone := range []string{recent[10], recent[11], oldDir} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s deleted, err=%v", gone, err)
		}
	}
	for _, present := range append(recent[:10], keepOther, outsideFile, symDir) {
		if _, err := os.Lstat(present); err != nil {
			t.Fatalf("expected %s kept, err=%v", present, err)
		}
	}
	wantLog := "[DISK_CLEANUP] kind=pprof_dirs removed=3 bytes_freed=450 kept=10"
	if !strings.Contains(buf.String(), wantLog) {
		t.Fatalf("expected log containing %q, got:\n%s", wantLog, buf.String())
	}

	// Verify 7d age cap alone when total count is < 10.
	ageOnly := t.TempDir()
	p1 := filepath.Join(ageOnly, "20261201-090000")
	if err := os.MkdirAll(p1, 0o700); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(p1, "heap.pprof")
	if err := os.WriteFile(f1, bytes.Repeat([]byte("q"), 80), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTS := now.Add(-10 * 24 * time.Hour)
	_ = os.Chtimes(f1, oldTS, oldTS)
	_ = os.Chtimes(p1, oldTS, oldTS)
	r, fr, k := sweepAutoPprofDirs(ageOnly, now, 10, 7*24*time.Hour)
	if r != 1 || fr != 80 || k != 0 {
		t.Fatalf("age cap failed: removed=%d freed=%d kept=%d, want 1/80/0", r, fr, k)
	}
}

func TestSweepIdleChatRuntimes(t *testing.T) {
	stateRoot := t.TempDir()
	v1 := filepath.Join(stateRoot, "cli-runtimes", "v1")
	if err := os.MkdirAll(v1, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

	makeRuntime := func(name string, size int, age time.Duration) string {
		t.Helper()
		dir := filepath.Join(v1, name)
		sub := filepath.Join(dir, ".sandbox-cache", "cli-home")
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		f := filepath.Join(sub, "state.bin")
		if err := os.WriteFile(f, bytes.Repeat([]byte("r"), size), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(-age)
		_ = os.Chtimes(f, ts, ts)
		_ = os.Chtimes(sub, ts, ts)
		_ = os.Chtimes(dir, ts, ts)
		return dir
	}

	idleOld := makeRuntime(strings.Repeat("a", 64), 400, 31*24*time.Hour)
	recent29d := makeRuntime(strings.Repeat("b", 64), 300, 29*24*time.Hour)
	liveOld := makeRuntime(strings.Repeat("c", 64), 500, 45*24*time.Hour)
	tombstone := makeRuntime(".deleted-"+strings.Repeat("d", 64)+"-1797000000000", 250, 1*time.Hour)
	nonDigest := makeRuntime("not-a-digest", 150, 60*24*time.Hour)

	// Symlinked digest dir pointing outside stateRoot must never be deleted or followed.
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	symDigest := filepath.Join(v1, strings.Repeat("e", 64))
	if err := os.Symlink(outside, symDigest); err != nil {
		t.Fatal(err)
	}

	liveDirs := map[string]bool{
		filepath.Join(liveOld, ".sandbox-cache"): true,
	}

	var buf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	remDel, remIdle, keptInUse, keptRecent, freed := sweepIdleChatRuntimes(stateRoot, liveDirs, now, 30*24*time.Hour)
	if remDel != 1 || remIdle != 1 || keptInUse != 1 || keptRecent != 1 || freed != 650 {
		t.Fatalf("got remDel=%d remIdle=%d keptInUse=%d keptRecent=%d freed=%d, want 1/1/1/1/650",
			remDel, remIdle, keptInUse, keptRecent, freed)
	}
	for _, gone := range []string{idleOld, tombstone} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s deleted, err=%v", gone, err)
		}
	}
	// Ensure no leftover tombstone for idleOld remained.
	if matches, _ := filepath.Glob(filepath.Join(v1, ".deleted-"+strings.Repeat("a", 64)+"-*")); len(matches) != 0 {
		t.Fatalf("expected tombstone removed for idleOld, found %v", matches)
	}
	for _, present := range []string{recent29d, liveOld, nonDigest, outsideFile, symDigest} {
		if _, err := os.Lstat(present); err != nil {
			t.Fatalf("expected %s preserved, err=%v", present, err)
		}
	}
	wantLog := "[DISK_CLEANUP] kind=cli_runtimes removed=2 removed_deleted=1 removed_idle=1 kept_in_use=1 kept_recent=1 bytes_freed=650 idle_days=30"
	if !strings.Contains(buf.String(), wantLog) {
		t.Fatalf("expected log containing %q, got:\n%s", wantLog, buf.String())
	}
}

func TestSweepProviderConnectionPackageCaches(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

	connHome := filepath.Join(root, "conn-1", "home")
	cachesDir := filepath.Join(connHome, "Library", "Caches")
	if err := os.MkdirAll(cachesDir, 0o700); err != nil {
		t.Fatal(err)
	}

	makeCache := func(dir, name string, size int, age time.Duration) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		f := filepath.Join(p, "pkg.tgz")
		if err := os.WriteFile(f, bytes.Repeat([]byte("y"), size), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(-age)
		_ = os.Chtimes(f, ts, ts)
		_ = os.Chtimes(p, ts, ts)
		return p
	}

	staleYarn := makeCache(cachesDir, "Yarn", 1200, 10*24*time.Hour)
	stalePip := makeCache(cachesDir, "pip", 800, 8*24*time.Hour)
	freshNpm := makeCache(cachesDir, "npm", 600, 3*24*time.Hour)
	// Non-allowlisted CLI cache and credentials/config outside Caches must never be touched.
	keepClaudeCache := makeCache(cachesDir, "claude-cli-nodejs", 400, 30*24*time.Hour)
	keepConfig := makeCache(connHome, ".claude", 200, 30*24*time.Hour)

	// Symlink matching an allowlisted cache name pointing outside must never be deleted or followed.
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	symPnpm := filepath.Join(cachesDir, "pnpm")
	if err := os.Symlink(outside, symPnpm); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	removed, freed, keptRecent := sweepProviderConnectionPackageCaches(root, now, 7*24*time.Hour)
	if removed != 2 || freed != 2000 || keptRecent != 1 {
		t.Fatalf("got removed=%d freed=%d keptRecent=%d, want 2/2000/1", removed, freed, keptRecent)
	}
	for _, gone := range []string{staleYarn, stalePip} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s deleted, err=%v", gone, err)
		}
	}
	for _, present := range []string{freshNpm, keepClaudeCache, keepConfig, outsideFile, symPnpm} {
		if _, err := os.Lstat(present); err != nil {
			t.Fatalf("expected %s preserved, err=%v", present, err)
		}
	}
	wantLog := "[DISK_CLEANUP] kind=provider_pkg_caches removed=2 bytes_freed=2000 kept_recent=1"
	if !strings.Contains(buf.String(), wantLog) {
		t.Fatalf("expected log containing %q, got:\n%s", wantLog, buf.String())
	}
}



