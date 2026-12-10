package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// #3707: an Edit and resend drops the Team's copy (history and chunks) so removed turns are not readable; answers
// teammates returned stay, a source that does not match is refused, and a repeat (a lost confirmation) is harmless.
func TestCrewOfflineRewindResetDropsCopyKeepsAnswers(t *testing.T) {
	dir := t.TempDir()
	b := crewOfflineBinding{Provider: "codex", Session: "11111111-2222-4333-8444-555555555555", Attachment: "source-attachment"}
	h := crewOfflineHistory{crewOfflineBinding: b, crewOfflineCursor: crewOfflineCursor{Revision: 2, Offset: 40, TailHash: "x"}, Tail: []byte("removed turn"), Batches: []chunkedFile{}}
	if err := fsutil.WriteJSONAtomic(filepath.Join(dir, "history.json"), h, 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewOfflineBinding(dir, b); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "chunks"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "chunks", "c1"), []byte("removed turn"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := appendCrewOfflineReturn("crew", "agent", dir, b, crewOfflineReturnedAnswer{ID: "a1", At: time.Now().UTC(), Asker: "teammate", Question: "q", Answer: "a"}); err != nil {
		t.Fatal(err)
	}
	other := b
	other.Session = "22222222-3333-4444-8555-666666666666"
	if err := resetCrewOfflineCopy("crew", "agent", dir, other); err == nil {
		t.Fatal("a source that does not match must not drop the copy")
	}
	if _, err := os.Stat(filepath.Join(dir, "history.json")); err != nil {
		t.Fatal("refused reset still removed the copy")
	}
	for range 2 {
		if err := resetCrewOfflineCopy("crew", "agent", dir, b); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{crewOfflineBindingFile, "history.json", "chunks"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s survived the reset", name)
		}
	}
	if state, err := readCrewOfflineReturns(dir, b); err != nil || len(state.Pending) != 1 {
		t.Fatal("returned answers must stay", err)
	}
	if fresh, err := readCrewOfflineHistory(dir, b); err != nil || fresh.Offset != 0 || fresh.Revision != 0 {
		t.Fatal("after a reset the copy starts from the beginning", err)
	}
}

func TestCrewOfflineAppBindingSidecarAndBackfill(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	team := crewTeam{
		RegistryVersion: 1,
		ProjectID:       "11111111-2222-4333-8444-555555555555",
		OwnerID:         "owner-1",
		On:              true,
	}
	agent := crewTeamRegisteredAgent{
		ID:      "team-agent-aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee",
		OwnerID: "owner-1",
		Kind:    "app",
		InTeam:  true,
		Rule:    crewTeamAgentRule{ChatShare: crewChatShareLive},
	}
	teamDir, err := crewTeamDir(team.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(teamDir, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := crewOfflineWritableDirectory(team.ProjectID, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	b := crewOfflineBinding{Provider: "agentworks", Session: "product-session-1", Attachment: "conversation-att-1"}
	h := crewOfflineHistory{
		crewOfflineBinding: b,
		crewOfflineCursor:  crewOfflineCursor{Revision: 3, Offset: 100, TailHash: "abc"},
		Tail:               []byte("large tail payload"),
		Batches:            []chunkedFile{{Size: 100, Hash: "h1"}},
	}
	// Legacy directory without binding.json: crewOfflineAppBinding reads binding header and backfills binding.json.
	if err := fsutil.WriteJSONAtomic(filepath.Join(dir, "history.json"), h, 0600); err != nil {
		t.Fatal(err)
	}
	got, ok := crewOfflineAppBinding(team, agent)
	if !ok || got != b {
		t.Fatalf("backfill binding mismatch: got=%+v ok=%v want=%+v", got, ok, b)
	}
	if _, err := os.Stat(filepath.Join(dir, crewOfflineBindingFile)); err != nil {
		t.Fatalf("expected binding.json to be backfilled: %v", err)
	}
	// Corrupt history.json to prove subsequent reads use binding.json without touching history.json.
	if err := os.WriteFile(filepath.Join(dir, "history.json"), []byte("{not-json"), 0600); err != nil {
		t.Fatal(err)
	}
	got2, ok2 := crewOfflineAppBinding(team, agent)
	if !ok2 || got2 != b {
		t.Fatalf("sidecar binding read failed: got=%+v ok=%v want=%+v", got2, ok2, b)
	}
	// Restore valid history.json and verify resetCrewOfflineHistoryForIntent removes binding.json on source change.
	if err := fsutil.WriteJSONAtomic(filepath.Join(dir, "history.json"), h, 0600); err != nil {
		t.Fatal(err)
	}
	next := crewOfflineBinding{Provider: "agentworks", Session: "product-session-2", Attachment: "conversation-att-2"}
	reset, err := resetCrewOfflineHistoryForIntent(dir, next)
	if err != nil || !reset {
		t.Fatalf("expected source change reset: reset=%v err=%v", reset, err)
	}
	if _, err := os.Stat(filepath.Join(dir, crewOfflineBindingFile)); !os.IsNotExist(err) {
		t.Fatalf("expected binding.json removed on source change, got err=%v", err)
	}
}
