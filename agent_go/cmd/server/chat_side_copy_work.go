package server

import (
	"log"
	"strings"
	"sync"
	"time"
)

// A review or a /btw side question runs in a hidden copy of the chat, so the chat's own turn stays free. While the
// copy works, the chat it came from shows as working in the left menu and lists it as background work, so the person
// sees something is running there (owner, 2 Dec). It never occupies the chat: messages still send at once.

type sideCopyRun struct {
	source  string // the chat's session
	kind    string // review | btw
	label   string
	started time.Time
}

// sideCopyRuns maps a copy's session to its run.
var sideCopyRuns sync.Map

// sideCopyStartGrace covers the moment between the copy's turn being started and the server registering it.
const sideCopyStartGrace = 15 * time.Second

// trackSideCopy records a copy's run against the chat it came from.
func trackSideCopy(sourceSession, copySession, kind, label string) {
	sourceSession, copySession = strings.TrimSpace(sourceSession), strings.TrimSpace(copySession)
	if sourceSession == "" || copySession == "" {
		return
	}
	sideCopyRuns.Store(copySession, sideCopyRun{source: sourceSession, kind: kind, label: label, started: time.Now()})
	log.Printf("[CHAT_SIDE_COPY] event=running source=%s session=%s kind=%s", sourceSession, copySession, kind)
}

// sideCopyWork lists a chat's copies that are still working; a copy whose turn has ended is dropped.
func (api *StreamingAPI) sideCopyWork(sourceSession string) []SessionBackgroundWorkItem {
	sourceSession = strings.TrimSpace(sourceSession)
	if api == nil || sourceSession == "" {
		return nil
	}
	var items []SessionBackgroundWorkItem
	sideCopyRuns.Range(func(key, value any) bool {
		copySession, run := key.(string), value.(sideCopyRun)
		if run.source != sourceSession {
			return true
		}
		if !api.sessionTurnRunning(copySession) && time.Since(run.started) > sideCopyStartGrace {
			sideCopyRuns.Delete(copySession)
			log.Printf("[CHAT_SIDE_COPY] event=ended source=%s session=%s kind=%s elapsed_ms=%d", run.source, copySession, run.kind, time.Since(run.started).Milliseconds())
			return true
		}
		items = append(items, SessionBackgroundWorkItem{ID: "side-copy:" + copySession, Kind: "side_copy", Label: run.label, StartedAt: run.started})
		return true
	})
	return items
}
