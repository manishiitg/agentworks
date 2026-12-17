package browser

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Another account's folder in the shared /tmp is skipped with a reason, not a raw error.
func TestCleanupDirSkipsAnotherAccountsFolderWithAReason(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	dir := filepath.Join(t.TempDir(), ".agent-browser")
	if err := os.Mkdir(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previous) })
	cleanupDir(dir)
	if got := logs.String(); !strings.Contains(got, "event=folder_skipped folder="+dir+" reason=permission_denied") {
		t.Fatalf("log = %s", got)
	}
}
