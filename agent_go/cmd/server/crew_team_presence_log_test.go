package server

import (
	"bytes"
	"log"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCrewTeamPresenceNoteDeduplicatesMatchingMakerViewAndKeepsDivergence(t *testing.T) {
	const project = "proj-t5-presence"
	const agentID = "team-agent-t5"
	sharedKey := project + "\x00" + agentID
	crewTeamPresenceLast.Delete(sharedKey)
	t.Cleanup(func() {
		crewTeamPresenceLast.Delete(sharedKey)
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

	// Transitioning to working logs ONCE even when maker polls before teammate (no 2x maker_view=true/false double-logging).
	working := crewTeamAgent{ID: agentID, Activity: "working", Place: "mac"}
	crewTeamPresenceNote(project, "owner", true, working)
	crewTeamPresenceNote(project, "owner", false, working)
	crewTeamPresenceNote(project, "owner", true, working)
	if got := strings.Count(buf.String(), "activity=working"); got != 1 {
		t.Fatalf("expected working transition to log once across maker+teammate views, got %d:\n%s", got, buf.String())
	}

	// Transitioning back to idle also logs ONCE when maker polls first, then teammate.
	crewTeamPresenceNote(project, "owner", true, idle)
	crewTeamPresenceNote(project, "owner", false, idle)
	if got := strings.Count(buf.String(), "activity=idle"); got != 2 {
		t.Fatalf("expected idle to log twice total (initial + return from working), got %d:\n%s", got, buf.String())
	}
	// #8534: repeating opposite Mac projections on successive polls is not a transition.
	running := crewTeamAgent{ID: agentID, Activity: "running", Place: "mac"}
	buf.Reset()
	for range 5 {
		crewTeamPresenceNote(project, "owner", true, running)
		crewTeamPresenceNote(project, "owner", false, idle)
	}
	if strings.Count(buf.String(), "[TEAM_PRESENCE]") != 1 || !strings.Contains(buf.String(), "activity=running") {
		t.Fatalf("unchanged projections repeated or lost a transition: %s", buf.String())
	}
	crewTeamPresenceNote(project, "owner", true, idle)
	if strings.Count(buf.String(), "activity=idle") != 1 {
		t.Fatalf("missing return to idle: %s", buf.String())
	}
}

func TestTeamDigestNotMemberRefusalLogOnChange(t *testing.T) {
	const key = "team_digest_refused:proj-t5\x00viewer-t5\x00not_member"
	logOnChangeLast.Delete(key)
	t.Cleanup(func() { logOnChangeLast.Delete(key) })

	var buf bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(orig) })

	for range 5 {
		logOnChangeEvery(key, logOnChangeSteady, "[TEAM_DIGEST] project=%s viewer=%s event=refused reason=not_member", "proj-t5", "viewer-t5")
	}
	if got := strings.Count(buf.String(), "[TEAM_DIGEST] project=proj-t5 viewer=viewer-t5 event=refused reason=not_member"); got != 1 {
		t.Fatalf("expected 1 deduplicated TEAM_DIGEST not_member refusal line, got %d:\n%s", got, buf.String())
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

func TestTeammateRowsChangeOnlyAndIDs(t *testing.T) {
	var buf bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&buf)
	const project = "project-row-log"
	key := "teammate_rows|" + project + "|viewer-id|person-id"
	logOnChangeLast.Delete(key)
	t.Cleanup(func() {
		log.SetOutput(orig)
		logOnChangeLast.Delete(key)
		logOnChangeLast.Delete("teammate_rows|" + project + "|peer@example.com|person-id")
	})
	logTeammateRows(project, "viewer-id", "person-id", 0, 0, 0)
	if buf.Len() != 0 {
		t.Fatal("empty roster emitted a refusal")
	}
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() { defer wg.Done(); logTeammateRows(project, "viewer-id", "person-id", 1, 1, 2) }()
	}
	wg.Wait()
	entry, _ := logOnChangeLast.Load(key)
	previous := entry.(logOnChangeEntry)
	previous.at = time.Now().Add(-48 * time.Hour)
	logOnChangeLast.Store(key, previous)
	logTeammateRows(project, "viewer-id", "person-id", 1, 1, 2)
	if strings.Count(buf.String(), "event=teammate_rows ") != 1 || !strings.Contains(buf.String(), "viewer=viewer-id person=person-id") {
		t.Fatal("identical projections must log once by ID")
	}
	logTeammateRows(project, "viewer-id", "person-id", 2, 1, 1)
	logTeammateRows(project, "peer@example.com", "person-id", 1, 1, 2)
	logTeammateRows(project, "viewer-id", "person-id", 3, 1, 0)
	logTeammateRows(project, "viewer-id", "person-id", 3, 1, 0)
	if strings.Contains(buf.String(), "@") || strings.Count(buf.String(), "reason=not_shared") != 3 || strings.Count(buf.String(), "hidden=0") != 1 {
		t.Fatal("missing transition or leaked address")
	}
}

func TestTeamOnboardingLogsAccessOnlyOnChange(t *testing.T) {
	const project, viewer = "onboard-log-test", "viewer@example.com"
	const key = "team_agent_access|" + project + "|" + viewer + "|agent"
	logOnChangeLast.Delete(key)
	t.Cleanup(func() { logOnChangeLast.Delete(key) })

	var buf bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(orig) })

	rows := []crewTeamTabAgent{{ID: "agent", CanMessage: true}}
	crewTeamTabAccess(project, viewer, rows)
	// Simulate reopening after the normal poll cooldown without a sleep.
	entry, ok := logOnChangeLast.Load(key)
	if !ok {
		t.Fatal("first access was not recorded")
	}
	aged := entry.(logOnChangeEntry)
	aged.at = time.Time{}
	logOnChangeLast.Store(key, aged)
	crewTeamTabAccess(project, viewer, rows)
	rows[0].ChatInvited = true
	crewTeamTabAccess(project, viewer, rows)
	crewTeamTabAccess(project, viewer, rows)
	got := buf.String()
	if strings.Count(got, "event=agent_access access=\"ask\"") != 1 || strings.Count(got, "event=agent_access access=\"view\"") != 1 || strings.Contains(got, viewer) {
		t.Fatal("expected one anonymized log per access transition")
	}
}

func TestCrewOwnAgentMatchLogsTransitionsOnly(t *testing.T) {
	const project = "project-match-test"
	const person = "member@example.com"
	for _, id := range []string{"agent-a", "agent-b"} {
		key := "crew_agent_match|" + project + "|" + person + "|" + id
		logOnChangeLast.Delete(key)
		t.Cleanup(func() { logOnChangeLast.Delete(key) })
	}
	var buf bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(orig) })

	for _, id := range []string{"agent-a", "agent-b", "agent-a"} {
		logCrewOwnAgentMatch(project, person, id, "id")
	}
	logCrewOwnAgentMatch(project, person, "agent-a", "name")
	logCrewOwnAgentMatch(project, person, "agent-a", "name")
	got := buf.String()
	if strings.Count(got, "event=agent_matched") != 3 || strings.Count(got, "agent=agent-a by=id") != 1 ||
		!strings.Contains(got, "agent=agent-b by=id") || !strings.Contains(got, "agent=agent-a by=name") {
		t.Fatalf("expected first match per agent and one change: %s", got)
	}
	if strings.Contains(got, person) {
		t.Fatal("match log contains the account email")
	}
}
