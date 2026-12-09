package server

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

// One owner's leftover folders (no product.json) log one summary line, not one line per folder, and an unchanged
// count stays quiet on the next listing (log check 9 Dec, #6634).
func TestCrewListNoManifestLogsOneSummaryPerOwner(t *testing.T) {
	var buf bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(prevOut); log.SetFlags(prevFlags) })
	owner := "owner-6634"
	key := "crew_list_no_manifest|" + owner
	logOnChangeLast.Delete(key)
	t.Cleanup(func() { logOnChangeLast.Delete(key) })

	logProjectsSkippedNoManifest(owner, 0)
	if buf.Len() != 0 {
		t.Fatalf("zero leftovers must not log, got %q", buf.String())
	}
	logProjectsSkippedNoManifest(owner, 135)
	logProjectsSkippedNoManifest(owner, 135)
	if got := strings.Count(buf.String(), "event=projects_skipped"); got != 1 {
		t.Fatalf("want one summary line for an unchanged count, got %d: %q", got, buf.String())
	}
	if !strings.Contains(buf.String(), "owner="+owner+" reason=no_manifest count=135") {
		t.Fatalf("summary line missing owner/count: %q", buf.String())
	}
	logProjectsSkippedNoManifest(owner, 136)
	if got := strings.Count(buf.String(), "event=projects_skipped"); got != 2 {
		t.Fatalf("a changed count must log again, got %d lines: %q", got, buf.String())
	}
}
