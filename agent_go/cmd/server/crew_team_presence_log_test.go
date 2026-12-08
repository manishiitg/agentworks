package server

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

func TestCrewTeamPresenceNoteDeduplicatesMatchingMakerViewAndKeepsDivergence(t *testing.T) {
	const project = "proj-t5-presence"
	const agentID = "team-agent-t5"
	sharedKey := project + "\x00" + agentID
	makerKey := sharedKey + "\x00maker"
	crewTeamPresenceLast.Delete(sharedKey)
	crewTeamPresenceLast.Delete(makerKey)
	t.Cleanup(func() {
		crewTeamPresenceLast.Delete(sharedKey)
		crewTeamPresenceLast.Delete(makerKey)
	})

	var buf bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(orig) })

	idle := crewTeamAgent{ID: agentID, Activity: "idle", Place: "mac"}
	// Teammate view logs idle once; maker seeing the exact same idle state must not double-log.
	crewTeamPresenceNote(project, "owner", false, idle)
	crewTeamPresenceNote(project, "owner", true, idle)
	crewTeamPresenceNote(project, "owner", false, idle)
	if got := strings.Count(buf.String(), "[TEAM_PRESENCE]"); got != 1 {
		t.Fatalf("expected 1 line when shared and maker views agree, got %d:\n%s", got, buf.String())
	}

	// When maker's view diverges (e.g. old waiting state only maker sees), it logs once and deduplicates repeats.
	makerWaiting := crewTeamAgent{ID: agentID, Activity: "waiting", Place: "mac", StatusLabel: "Waiting for reply"}
	crewTeamPresenceNote(project, "owner", true, makerWaiting)
	crewTeamPresenceNote(project, "owner", true, makerWaiting)
	if got := strings.Count(buf.String(), "[TEAM_PRESENCE]"); got != 2 {
		t.Fatalf("expected 2 lines total (1 shared + 1 diverged maker view), got %d:\n%s", got, buf.String())
	}
	if !strings.Contains(buf.String(), "activity=waiting source=team_message maker_view=true") {
		t.Fatalf("expected diverged maker waiting line, got:\n%s", buf.String())
	}

	// Transitioning to working logs once even when both views observe it.
	working := crewTeamAgent{ID: agentID, Activity: "working", Place: "mac"}
	crewTeamPresenceNote(project, "owner", true, working)
	crewTeamPresenceNote(project, "owner", false, working)
	crewTeamPresenceNote(project, "owner", true, working)
	if got := strings.Count(buf.String(), "activity=working"); got != 2 {
		// Note: maker saw working while shared was still idle -> maker logged working, then shared transitioned idle->working and logged once; subsequent maker view matches shared and stays silent.
		t.Fatalf("expected working transition to settle without repeating, got %d:\n%s", got, buf.String())
	}
}

func TestOfflineCopyAppNotSharedLogOnChange(t *testing.T) {
	const key = "offline_copy_app_skip|proj-t5|sess-t5"
	logOnChangeLast.Delete(key)
	t.Cleanup(func() { logOnChangeLast.Delete(key) })

	var buf bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(orig) })

	for range 5 {
		logOnChange(key, "[AGENT_OFFLINE_COPY] project=%s session=%s event=skipped reason=app_not_shared", "proj-t5", "sess-t5")
	}
	if got := strings.Count(buf.String(), "reason=app_not_shared"); got != 1 {
		t.Fatalf("expected 1 app_not_shared line via logOnChange, got %d:\n%s", got, buf.String())
	}
	logOnChangeLast.Delete(key)
	logOnChange(key, "[AGENT_OFFLINE_COPY] project=%s session=%s event=skipped reason=app_not_shared", "proj-t5", "sess-t5")
	if got := strings.Count(buf.String(), "reason=app_not_shared"); got != 2 {
		t.Fatalf("expected re-log after wanted reset, got %d:\n%s", got, buf.String())
	}
}
