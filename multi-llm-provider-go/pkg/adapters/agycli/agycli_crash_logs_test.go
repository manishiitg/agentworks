package agycli

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAgyPreserveCrashLogsSkipsEmptyAndCopiesNonEmpty(t *testing.T) {
	privateHome := t.TempDir()
	destHome := t.TempDir()
	crashDir := agyCrashLogDir(privateHome)
	if err := os.MkdirAll(crashDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Normal agy runs leave a 0-byte crash file; cleanup must stay quiet and create no dest dir.
	if err := os.WriteFile(filepath.Join(crashDir, "crash_100_empty.log"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	if got := agyPreserveCrashLogs(privateHome, destHome); got != 0 {
		t.Fatalf("empty crash dir preserved %d files, want 0", got)
	}
	if _, err := os.Stat(agyCrashLogDir(destHome)); !os.IsNotExist(err) {
		t.Fatalf("dest crashes dir should not be created for 0-byte files, err=%v", err)
	}
	if logBuf.Len() != 0 {
		t.Fatalf("expected no log output for 0-byte crash files, got %q", logBuf.String())
	}

	// Non-empty crash dump + a symlink (must be ignored).
	dump := "panic: runtime error: invalid memory address or nil pointer dereference\n[signal SIGSEGV]\n\ngoroutine 42 [running]:\nexample.com/acp.(*Server).handle()\n\t/build/src/acp/server.go:123 +0x44\n"
	if err := os.WriteFile(filepath.Join(crashDir, "crash_200_real.log"), []byte(dump), 0o600); err != nil {
		t.Fatal(err)
	}
	linkTarget := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(linkTarget, []byte("outside secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(linkTarget, filepath.Join(crashDir, "crash_201_link.log"))

	if got := agyPreserveCrashLogs(privateHome, destHome); got != 1 {
		t.Fatalf("preserved %d files, want 1", got)
	}
	dst := filepath.Join(agyCrashLogDir(destHome), "crash_200_real.log")
	gotBytes, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read preserved crash file: %v", err)
	}
	if string(gotBytes) != dump {
		t.Fatalf("preserved content mismatch: got %q", string(gotBytes))
	}
	if info, err := os.Stat(dst); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("preserved file mode = %v err=%v, want 0600", info.Mode().Perm(), err)
	}
	if _, err := os.Stat(filepath.Join(agyCrashLogDir(destHome), "crash_201_link.log")); !os.IsNotExist(err) {
		t.Fatal("symlink crash file should not be copied")
	}
	if !strings.Contains(logBuf.String(), "[AGY_CRASH] event=preserved") ||
		!strings.Contains(logBuf.String(), "panic: runtime error: invalid memory address or nil pointer dereference (server.go:123)") {
		t.Fatalf("unexpected [AGY_CRASH] log: %s", logBuf.String())
	}
	// Re-running must not overwrite an existing preserved dump.
	if got := agyPreserveCrashLogs(privateHome, destHome); got != 0 {
		t.Fatalf("second preserve copied %d files, want 0", got)
	}
}

func TestAgyIsolatedHomeCleanupPreservesCrashLogs(t *testing.T) {
	convHome := t.TempDir()
	privateHome, cleanup, err := agyIsolatedHomeIn(nil, convHome, agyLogin{})
	if err != nil {
		t.Fatalf("agyIsolatedHomeIn: %v", err)
	}
	crashDir := agyCrashLogDir(privateHome)
	if err := os.MkdirAll(crashDir, 0o700); err != nil {
		cleanup()
		t.Fatal(err)
	}
	dump := "fatal error: concurrent map writes\n\ngoroutine 7 [running]:\n\t/src/store.go:88 +0x10\n"
	if err := os.WriteFile(filepath.Join(crashDir, "crash_999_deadbeef.log"), []byte(dump), 0o600); err != nil {
		cleanup()
		t.Fatal(err)
	}
	cleanup()

	if _, err := os.Stat(privateHome); !os.IsNotExist(err) {
		t.Fatalf("privateHome %s still exists after cleanup", privateHome)
	}
	dst := filepath.Join(agyCrashLogDir(convHome), "crash_999_deadbeef.log")
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("crash file was not preserved before temp-HOME cleanup: %v", err)
	}
	if string(got) != dump {
		t.Fatalf("preserved crash content = %q, want %q", string(got), dump)
	}
}

func TestAgyFormatCrashSummaryRedactsSecretsAndCapsLength(t *testing.T) {
	blob := strings.Repeat("A", 80)
	raw := "panic: auth failed token=supersecret123 payload=" + blob + " " + strings.Repeat("x", 260) + "\n\t/src/acp.go:19 +0x1\n"
	summary := agyFormatCrashSummary(raw)
	if strings.Contains(summary, "supersecret123") {
		t.Fatalf("token leaked in summary: %q", summary)
	}
	if strings.Contains(summary, blob) {
		t.Fatalf("base64 blob leaked in summary: %q", summary)
	}
	if !strings.Contains(summary, "[omitted]") {
		t.Fatalf("expected redaction marker in %q", summary)
	}
	if len([]rune(summary)) > 200 {
		t.Fatalf("summary length = %d, want <= 200", len([]rune(summary)))
	}
}

func TestAgyCrashSummaryPicksNewestNonEmpty(t *testing.T) {
	home := t.TempDir()
	dir := agyCrashLogDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(dir, "crash_1_old.log")
	newPath := filepath.Join(dir, "crash_2_new.log")
	emptyPath := filepath.Join(dir, "crash_3_empty.log")
	_ = os.WriteFile(oldPath, []byte("panic: old\n"), 0o600)
	_ = os.WriteFile(newPath, []byte("fatal error: out of memory\n\t/runtime/malloc.go:50\n"), 0o600)
	_ = os.WriteFile(emptyPath, nil, 0o600)
	oldTime := time.Now().Add(-time.Minute)
	_ = os.Chtimes(oldPath, oldTime, oldTime)

	if got, want := agyCrashSummary(home), "fatal error: out of memory (malloc.go:50)"; got != want {
		t.Fatalf("agyCrashSummary = %q, want %q", got, want)
	}
}
