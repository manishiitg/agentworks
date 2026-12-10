package server

import (
	"testing"
	"time"
)

func TestPlanCrewTerminalMacProbesSkipsStaleOfflineAndBackedOff(t *testing.T) {
	rows := []crewOwnTerminalAgent{
		{ID: "online-1", Online: true},
		{ID: "stale-1", Online: false},
		{ID: "stale-2", Online: false},
		{ID: "fresh-offline-1", Online: false},
	}
	stale := []bool{false, true, true, false}

	// Connected and not backed off: only the 1 fresh offline row is probed; 2 stale rows skipped.
	toProbe, skippedStale, skippedOffline, skippedBackoff := planCrewTerminalMacProbes(rows, stale, false, true, false)
	if len(toProbe) != 1 || toProbe[0] != 3 {
		t.Fatalf("connected: toProbe=%v, want [3]", toProbe)
	}
	if skippedStale != 2 || skippedOffline != 0 || skippedBackoff != 0 {
		t.Fatalf("connected skips: stale=%d offline=%d backoff=%d, want 2/0/0", skippedStale, skippedOffline, skippedBackoff)
	}

	// No Mac relay socket: skips the fresh offline row too (0 probes).
	toProbe, skippedStale, skippedOffline, skippedBackoff = planCrewTerminalMacProbes(rows, stale, false, false, false)
	if len(toProbe) != 0 || skippedStale != 2 || skippedOffline != 1 || skippedBackoff != 0 {
		t.Fatalf("no socket: toProbe=%v stale=%d offline=%d backoff=%d, want [] 2/1/0", toProbe, skippedStale, skippedOffline, skippedBackoff)
	}

	// Per-person relay backoff active: skips the fresh offline row (0 probes).
	toProbe, skippedStale, skippedOffline, skippedBackoff = planCrewTerminalMacProbes(rows, stale, false, true, true)
	if len(toProbe) != 0 || skippedStale != 2 || skippedOffline != 0 || skippedBackoff != 1 {
		t.Fatalf("backed off: toProbe=%v stale=%d offline=%d backoff=%d, want [] 2/0/1", toProbe, skippedStale, skippedOffline, skippedBackoff)
	}

	// Verify shared per-person backoff integration with crewMacTabsFailures.
	person := "test-terminal-backoff-" + t.Name()
	t.Cleanup(func() { clearCrewMacTabsBackoff(person, "proj-1") })
	if crewMacTabsBackedOff(person, time.Now()) {
		t.Fatal("expected no backoff initially")
	}
	noteCrewMacTabsFailure(person, "proj-1", "terminal_status_timeout")
	if !crewMacTabsBackedOff(person, time.Now()) {
		t.Fatal("expected per-person backoff active after terminal_status_timeout")
	}
}
