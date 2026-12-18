package scripts

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func rotate(t *testing.T, log string, maxMB, maxAgeH int) string {
	t.Helper()
	cmd := exec.Command("bash", "-c", fmt.Sprintf(`. ./server_log_rotation.sh && rotate_server_log %q %d %d`, log, maxMB, maxAgeH))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("rotate_server_log: %v: %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func start(t *testing.T, log, text string) {
	t.Helper()
	if err := os.WriteFile(log, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

// Team health 18 Dec: four restarts in 27 minutes deleted 20 hours of the local server log, because only the last
// three starts were kept. Quick restarts must keep every earlier start until the size or age budget is reached.
func TestServerLogRotationKeepsEarlierStartsAcrossQuickRestarts(t *testing.T) {
	log := filepath.Join(t.TempDir(), "server_debug.log")
	for i := 1; i <= 6; i++ {
		start(t, log, fmt.Sprintf("start %d\n", i))
		rotate(t, log, 150, 48)
	}
	for i := 1; i <= 6; i++ {
		if got, want := read(t, fmt.Sprintf("%s.%d", log, i)), fmt.Sprintf("start %d\n", 7-i); got != want {
			t.Fatalf("%s.%d = %q, want %q", log, i, got, want)
		}
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatalf("the current log should have moved to .1")
	}
}

func TestServerLogRotationDropsOldestPastSizeOrAge(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "server_debug.log")
	big := strings.Repeat("x", 600*1024)
	// Older starts .1–.3, 600 KB each; the newest (now .1 after rotation) is always kept.
	for i := 1; i <= 3; i++ {
		start(t, fmt.Sprintf("%s.%d", log, i), big)
	}
	start(t, log, big)
	if out := rotate(t, log, 1, 48); !strings.Contains(out, "kept=1 removed=3") {
		t.Fatalf("size budget: %s", out)
	}
	for i := 2; i <= 4; i++ {
		if _, err := os.Stat(fmt.Sprintf("%s.%d", log, i)); !os.IsNotExist(err) {
			t.Fatalf("%s.%d should be removed past 1 MB", log, i)
		}
	}

	start(t, log, "today\n")
	old := fmt.Sprintf("%s.1", log)
	past := time.Now().Add(-72 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	start(t, log+".2", "") // a gap-free older copy that is also old
	_ = os.Chtimes(log+".2", past, past)
	if out := rotate(t, log, 150, 48); !strings.Contains(out, "kept=1 removed=2") {
		t.Fatalf("age budget: %s", out)
	}
	if read(t, log+".1") != "today\n" {
		t.Fatalf("the previous start must always be kept")
	}
}
