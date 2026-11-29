package server

import (
	"os"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	pkgevents "github.com/manishiitg/mcpagent/events"
)

func TestReadCrewTeamLocalCacheClonesAndInvalidates(t *testing.T) {
	dir := t.TempDir()
	orig := crewTeamLocal{
		FolderID:   "folder-1",
		Connection: "conn-1",
		Project:    "proj-1",
		Status:     "synced",
		Files: map[string]crewTeamLocalFile{
			"a.txt": {Version: chunkedFile{Hash: "h1", Size: 10}},
		},
		SyncAnyway: []string{"keep.env"},
	}
	if err := saveCrewTeamLocal(dir, orig); err != nil {
		t.Fatalf("saveCrewTeamLocal: %v", err)
	}

	first, err := readCrewTeamLocal(dir)
	if err != nil {
		t.Fatalf("first readCrewTeamLocal: %v", err)
	}
	// Mutating the returned copy must not poison the cached value.
	first.Files["mutated.txt"] = crewTeamLocalFile{}
	first.SyncAnyway[0] = "poisoned"

	second, err := readCrewTeamLocal(dir)
	if err != nil {
		t.Fatalf("second readCrewTeamLocal: %v", err)
	}
	if _, poisoned := second.Files["mutated.txt"]; poisoned {
		t.Fatalf("cached map was mutated by caller")
	}
	if len(second.SyncAnyway) != 1 || second.SyncAnyway[0] != "keep.env" {
		t.Fatalf("cached slice was mutated by caller: %v", second.SyncAnyway)
	}

	// Updating via saveCrewTeamLocal invalidates the cache immediately.
	orig.Status = "updated"
	if err := saveCrewTeamLocal(dir, orig); err != nil {
		t.Fatalf("second saveCrewTeamLocal: %v", err)
	}
	third, err := readCrewTeamLocal(dir)
	if err != nil {
		t.Fatalf("third readCrewTeamLocal: %v", err)
	}
	if third.Status != "updated" {
		t.Fatalf("expected updated status after save, got %q", third.Status)
	}

	// Removing the file invalidates the cache and returns an error.
	if err := os.Remove(dir + "/binding.json"); err != nil {
		t.Fatalf("remove binding.json: %v", err)
	}
	if _, err := readCrewTeamLocal(dir); err == nil {
		t.Fatalf("expected error after binding.json removal")
	}
}

func TestDeriveSessionUserInputStateCachesAndInvalidatesOnNewEvent(t *testing.T) {
	es := events.NewEventStore(100)
	defer es.Stop()
	api := &StreamingAPI{eventStore: es}
	sid := "user-input-cache-test"
	now := time.Now()

	es.AddEvent(sid, events.Event{
		Type:      "request_human_feedback",
		Timestamp: now,
		Data: &pkgevents.AgentEvent{
			Data: &pkgevents.GenericEventData{
				Data: map[string]interface{}{"question": "Approve deploy?"},
			},
		},
	})

	waiting, kind, _, msg := api.deriveSessionUserInputState(sid)
	if !waiting || kind != "request_human_feedback" {
		t.Fatalf("unexpected initial state: waiting=%v kind=%q msg=%q", waiting, kind, msg)
	}

	// Second call hits the sequence cache.
	waiting2, kind2, _, msg2 := api.deriveSessionUserInputState(sid)
	if !waiting2 || kind2 != kind || msg2 != msg {
		t.Fatalf("unexpected cached state: waiting=%v kind=%q msg=%q", waiting2, kind2, msg2)
	}

	// Adding conversation_end advances sequence and clears waiting immediately.
	es.AddEvent(sid, events.Event{
		Type:      "conversation_end",
		Timestamp: now.Add(time.Second),
	})
	waiting3, _, _, _ := api.deriveSessionUserInputState(sid)
	if waiting3 {
		t.Fatalf("expected waiting=false after conversation_end")
	}
}
