package server

import (
	"strings"
	"testing"
	"time"
)

func TestAppendTurnContextNoteSkipsSlashCommandsAndAppendsTrailingBlock(t *testing.T) {
	for _, slash := range []string{"/plan add dark mode", "/compact", "/btw what changed?", "  /clear"} {
		if got := appendTurnContextNote(slash, "Current local time: 15:30"); got != slash {
			t.Fatalf("slash command %q must not be modified, got %q", slash, got)
		}
	}

	got := appendTurnContextNote("Schedule a check in 2 hours", "Current local time: Sunday, 29 November 2026 15:30 (UTC+05:30)")
	if !strings.HasPrefix(got, "Schedule a check in 2 hours\n\n"+turnContextMarker+" ") {
		t.Fatalf("expected trailing turn context block, got %q", got)
	}

	// Second note joins the same trailing block rather than duplicating the marker.
	got2 := appendTurnContextNote(got, "Team visibility changed")
	if strings.Count(got2, turnContextMarker) != 1 {
		t.Fatalf("expected single turn context marker, got %q", got2)
	}
	if !strings.Contains(got2, "Team visibility changed") {
		t.Fatalf("expected second note appended, got %q", got2)
	}

	// Duplicate note is a no-op.
	if got3 := appendTurnContextNote(got2, "Team visibility changed"); got3 != got2 {
		t.Fatalf("duplicate note must be skipped, got %q", got3)
	}
}

func TestFormatTurnLocalTimeIncludesTimeOfDay(t *testing.T) {
	loc := time.FixedZone("IST", 5*3600+30*60)
	ts := time.Date(2026, 11, 29, 15, 42, 0, 0, loc)
	got := formatTurnLocalTime(ts)
	if !strings.Contains(got, "15:42") || !strings.Contains(got, "UTC+05:30") {
		t.Fatalf("expected time of day and UTC offset, got %q", got)
	}
}

func TestTakeCrewSkippedSecretsNoteDeduplicatesPerSession(t *testing.T) {
	resetCrewSkippedSecretsSentForTest()
	defer resetCrewSkippedSecretsSentForTest()

	noteA := "missing A"
	if got := rememberCrewSkippedSecretsNote("sess-1", noteA); got != noteA {
		t.Fatalf("first delivery = %q, want %q", got, noteA)
	}
	if got := rememberCrewSkippedSecretsNote("sess-1", noteA); got != "" {
		t.Fatalf("repeated delivery must be suppressed, got %q", got)
	}
	// Changing the missing-secret note notifies again.
	noteB := "missing A, B"
	if got := rememberCrewSkippedSecretsNote("sess-1", noteB); got != noteB {
		t.Fatalf("changed note = %q, want %q", got, noteB)
	}
	// Clearing then re-missing notifies again.
	if got := rememberCrewSkippedSecretsNote("sess-1", ""); got != "" {
		t.Fatalf("empty note = %q, want empty", got)
	}
	if got := rememberCrewSkippedSecretsNote("sess-1", noteB); got != noteB {
		t.Fatalf("re-appearing note = %q, want %q", got, noteB)
	}
}
