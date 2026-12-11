package server

import (
	"reflect"
	"testing"
	"time"
)

// PLAT-746-2041: one restored line per provider per startup, not one per chat.
func TestNativeRestoreSummaryLinesOnePerProvider(t *testing.T) {
	got := nativeRestoreSummaryLines(map[string]int{"muse-cli": 12, "codex-cli": 3})
	want := []string{
		"[NATIVE_RECORD] event=restored provider=codex-cli sessions=3",
		"[NATIVE_RECORD] event=restored provider=muse-cli sessions=12",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("summary lines = %q, want %q", got, want)
	}
	if lines := nativeRestoreSummaryLines(map[string]int{}); len(lines) != 0 {
		t.Fatalf("no restored chats should log nothing, got %q", lines)
	}
}

// PLAT-746-2041: only the routine between-turns skip is counted; every other reason keeps its own line.
func TestRestartSkipCountedOnlyBetweenTurns(t *testing.T) {
	if !restartSkipCountedOnly("turn_not_open") {
		t.Fatal("turn_not_open should be counted into the startup summary")
	}
	for _, reason := range []string{"stopped_by_person", "runtime_still_running", "already_considered", "waiting_for_person", "restart_loop_limit"} {
		if restartSkipCountedOnly(reason) {
			t.Fatalf("%s must keep its own per-chat line", reason)
		}
	}
	if got, want := restartSkipSummaryLine(map[string]int{"turn_not_open": 7}), "[RESTART_CONTINUE] event=skipped_summary reason=turn_not_open sessions=7"; got != want {
		t.Fatalf("summary = %q, want %q", got, want)
	}
	if got, want := restartSkipSummaryLine(nil), "[RESTART_CONTINUE] event=skipped_summary reason=turn_not_open sessions=0"; got != want {
		t.Fatalf("empty summary = %q, want %q", got, want)
	}
}

// #7048: one startup prime summary line per restart instead of one skip line per session.
func TestNativeStartupPrimeSummaryLine(t *testing.T) {
	if got := nativeStartupPrimeSummaryLine(0, 0, 0, 0, 10*time.Millisecond); got != "" {
		t.Fatalf("zero sessions should log nothing, got %q", got)
	}
	got := nativeStartupPrimeSummaryLine(600, 0, 0, 600, 42*time.Millisecond)
	want := "[NATIVE_TERMINAL] event=startup_prime sessions=600 files=0 bytes=0 skipped=600 reason=no_terminal_input ms=42"
	if got != want {
		t.Fatalf("summary = %q, want %q", got, want)
	}
}
