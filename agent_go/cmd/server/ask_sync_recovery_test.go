package server

import (
	"encoding/json"
	"errors"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"path/filepath"
	"testing"
)

func TestAskSyncRecoveryExactSavedNote(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sync.json")
	state := askSyncState{Trigger: "idle", Checkpoint: map[string]int{"side": 3}}
	intent := askSyncState{Trigger: "manual", NoteQuery: "attempt", Checkpoint: map[string]int{"side": 7}}
	if err := writeAskSync(path+".pending", intent); err != nil {
		t.Fatal(err)
	}
	var ev events.Event
	if err := json.Unmarshal([]byte(`{"type":"unified_completion","observer_query_id":"attempt","data":{"type":"unified_completion","data":{"status":"completed","final_result":"Saved"}}}`), &ev); err != nil {
		t.Fatal(err)
	}
	if matchingAskNote(ev, "another") || !matchingAskNote(ev, "attempt") {
		t.Fatal("completion binding")
	}
	_, err := recoverAskBatch(path, &state, func(string) (bool, error) { return false, errors.New("journal") })
	if err == nil || state.Checkpoint["side"] != 3 {
		t.Fatal("ambiguous completion consumed")
	}
	saved := func(id string) (bool, error) { return matchingAskNote(ev, id), nil }
	if ok, e := recoverAskBatch(path, &state, saved); !ok || e != nil || state.Checkpoint["side"] != 7 || state.Trigger != "idle" {
		t.Fatal("lost note or schedule")
	}
	if ok, e := recoverAskBatch(path, &state, saved); ok || e != nil {
		t.Fatal("recovered twice")
	}
	if err := writeAskSync(path+".pending", intent); err != nil {
		t.Fatal(err)
	}
	ev.Error = "failure"
	if ok, e := recoverAskBatch(path, &state, saved); ok || e != nil {
		t.Fatal("failed turn accepted")
	}
}
