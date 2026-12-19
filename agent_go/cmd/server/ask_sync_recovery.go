package server

import (
	"encoding/json"
	"errors"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"log"
	"os"
	"strings"
)

// The durable journal, not a possibly newer turn in the live buffer, is
// authoritative after restart. Only the exact root completion counts.
func matchingAskNote(ev events.Event, id string) bool {
	if id == "" || ev.ObserverQueryID != id || ev.Type != "unified_completion" || ev.Error != "" || ev.Data == nil || ev.Data.HierarchyLevel != 0 {
		return false
	}
	raw, err := json.Marshal(ev.Data.Data)
	var note struct {
		Status string
		Error  string
		Final  string `json:"final_result"`
	}
	return err == nil && json.Unmarshal(raw, &note) == nil && (note.Status == "" || note.Status == "completed" || note.Status == "success") && note.Error == "" && strings.TrimSpace(note.Final) != ""
}
func (api *StreamingAPI) askNoteSaved(session string) func(string) (bool, error) {
	return func(id string) (bool, error) {
		if api.eventStore == nil {
			return false, errors.New("journal unavailable")
		}
		rows, ok, err := api.eventStore.ReadDurableChatEventsByType(session, "unified_completion")
		if err != nil || !ok {
			return false, errors.New("journal unavailable")
		}
		for _, ev := range rows {
			if matchingAskNote(ev, id) {
				return true, nil
			}
		}
		return false, nil
	}
}

// Called under the same per-main lock as sync and schedule edits. Never
// restore stale trigger settings or advance on failed/incomplete turns.
func recoverAskBatch(path string, current *askSyncState, saved func(string) (bool, error)) (bool, error) {
	stage := path + ".pending"
	pending, err := readAskSync(stage)
	if err != nil || pending.NoteQuery == "" {
		return false, err
	}
	ok, err := saved(pending.NoteQuery)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, os.Remove(stage)
	}
	pending.Trigger, pending.Schedule, pending.Cron = current.Trigger, current.Schedule, current.Cron
	if err = writeAskSync(stage, pending); err != nil {
		return false, err
	}
	if err = os.Rename(stage, path); err != nil {
		return false, err
	}
	*current = pending
	log.Printf("[SYNC_ASKS] event=recovered query=%s", pending.NoteQuery)
	return true, nil
}
