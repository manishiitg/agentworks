package server

import (
	"strings"
	"testing"
	"time"
)

// Team health 16 Dec: pair-queue and pair-tasks polled ~1.3/min at ~211 ms with no step timing. The summary must say
// where the time went (admission vs. the read step) without writing a line per poll.
func TestCrewPairTimingSummarisesPollsWithoutALinePerRead(t *testing.T) {
	logs := captureLogs(t)
	crewPairTiming.Lock()
	crewPairTiming.stats = map[string]*crewPairTimingStats{}
	crewPairTiming.Unlock()

	recordCrewPairTiming("pair_queue", "proj-1", "agent-1", "mac", "mac", 5*time.Millisecond, 200*time.Millisecond, 205*time.Millisecond)
	for i := 0; i < 10; i++ {
		recordCrewPairTiming("pair_queue", "proj-1", "agent-1", "mac", "mac", 3*time.Millisecond, 210*time.Millisecond, 213*time.Millisecond)
	}
	out := logs.String()
	if n := strings.Count(out, "event=pair_queue_timing"); n != 1 {
		t.Fatalf("want one summary line for 11 reads inside the window, got %d:\n%s", n, out)
	}
	if !strings.Contains(out, "place=mac reads=1 ") || !strings.Contains(out, "admit_avg_ms=5 ") || !strings.Contains(out, "read_avg_ms=200 ") {
		t.Fatalf("first summary should carry the step split, got:\n%s", out)
	}

	// Once the window has passed, the next read writes the summary of everything since.
	crewPairTiming.Lock()
	crewPairTiming.stats["pair_queue|proj-1|agent-1"].since = time.Now().Add(-crewPairTimingEvery)
	crewPairTiming.Unlock()
	recordCrewPairTiming("pair_queue", "proj-1", "agent-1", "mac", "mac", 3*time.Millisecond, 210*time.Millisecond, 213*time.Millisecond)
	out = logs.String()
	if n := strings.Count(out, "event=pair_queue_timing"); n != 2 || !strings.Contains(out, "reads=11 ") || !strings.Contains(out, "read_avg_ms=210 read_max_ms=210") {
		t.Fatalf("want a second summary covering the 11 reads after the first line, got %d lines:\n%s", n, out)
	}
}
