package server

import (
	"errors"
	"log"
	"net/http"
	"sync"
	"time"
)

// crewTeamRefusals remembers, per server project, that its server refused this Mac a Team read (403 or 404). That is
// a steady answer, not an outage: a server project has no Team, or the person was removed. Asking again every few
// seconds only fills the server's log (#3760, #7117). Steady 403 refusals stay suppressed until cleared by
// team.changed, a Team change on this Mac, or a successful read; 404 refusals wait crewTeamRefusalWait.
var crewTeamRefusals sync.Map

const crewTeamRefusalWait = 10 * time.Minute

type crewTeamRefusalEntry struct {
	status int
	code   string
	at     time.Time
}

func crewTeamRefusedRecently(serverProject string) bool {
	v, ok := crewTeamRefusals.Load(serverProject)
	if !ok {
		return false
	}
	entry, ok := v.(crewTeamRefusalEntry)
	if !ok {
		return false
	}
	if entry.status == http.StatusForbidden {
		return true
	}
	return time.Since(entry.at) < crewTeamRefusalWait
}

func crewTeamRefusedForbidden(serverProject string) bool {
	v, ok := crewTeamRefusals.Load(serverProject)
	if !ok {
		return false
	}
	entry, ok := v.(crewTeamRefusalEntry)
	return ok && entry.status == http.StatusForbidden
}

func clearCrewTeamRefusal(serverProject string) {
	if serverProject != "" {
		crewTeamRefusals.Delete(serverProject)
	}
}

// noteCrewTeamRead records a Team read's answer: a refusal starts suppression, a good read ends it.
func noteCrewTeamRead(serverProject string, err error) {
	if serverProject == "" {
		return
	}
	var refused *crewRemoteHTTPError
	switch {
	case err == nil:
		crewTeamRefusals.Delete(serverProject)
	case errors.As(err, &refused) && refused.Status == http.StatusForbidden:
		reason := firstNonEmptyTrimmed(refused.Code, "forbidden")
		entry := crewTeamRefusalEntry{status: refused.Status, code: reason, at: time.Now()}
		prev, seen := crewTeamRefusals.Swap(serverProject, entry)
		prevEntry, _ := prev.(crewTeamRefusalEntry)
		if !seen || prevEntry.status != http.StatusForbidden {
			log.Printf("[CREW_TEAM] event=stale_team_dropped peer=%s status=%d reason=%s", serverProject, refused.Status, reason)
		}
	case errors.As(err, &refused) && refused.Status == http.StatusNotFound:
		reason := firstNonEmptyTrimmed(refused.Code, "unknown")
		entry := crewTeamRefusalEntry{status: refused.Status, code: reason, at: time.Now()}
		if _, seen := crewTeamRefusals.Swap(serverProject, entry); !seen {
			log.Printf("[CREW_TEAM] event=team_read_refused peer=%s status=%d reason=%s wait=%s", serverProject, refused.Status, reason, crewTeamRefusalWait)
		}
	}
}
