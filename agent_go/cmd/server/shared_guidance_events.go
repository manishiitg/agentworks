package server

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"golang.org/x/sync/singleflight"
)

// A closed channel coalesces bursts while a client catches up. Revision is
// derived from durable visible releases, never a process-local counter.
var sharedWake = struct {
	sync.Mutex
	next    chan struct{}
	lookups singleflight.Group
}{next: make(chan struct{})}

func signalSharedGuidance() {
	if !liveSharedSkills() || IsLocalMode() {
		return
	}
	sharedWake.Lock()
	close(sharedWake.next)
	sharedWake.next = make(chan struct{})
	sharedWake.Unlock()
}
func sharedWakeChannel() <-chan struct{} {
	sharedWake.Lock()
	defer sharedWake.Unlock()
	return sharedWake.next
}

type sharedSubscription struct {
	changed     <-chan struct{}
	revision    string
	unavailable bool
}

// logSharedRevision logs real revision changes and recovery via logOnChangeEvery
// (transitions only), suppressing repeated connected lines for an unchanged
// revision across reconnects or concurrent streams for the same person.
func logSharedRevision(person, revision, reason string) {
	key := "skills_stream|" + person
	if reason == "connected" {
		if prev, ok := logOnChangeLast.Load(key); ok {
			line := prev.(logOnChangeEntry).line
			if strings.Contains(line, "event=revision ") && strings.Contains(line, " revision="+revision+" ") {
				return
			}
		}
	}
	logOnChangeEvery(key, 0, "[SKILLS] event=revision person=%s revision=%s reason=%s", person, revision, reason)
}

// Each stream subscribes before taking its initial snapshot, also on
// reconnect. The frame contains no titles, prompt contents or sources.
func (s *sharedSubscription) update(ctx context.Context, claims *UserClaims, attachment string, write func(any) error) error {
	s.changed = sharedWakeChannel()
	person := claims.UserID
	snapshot, err, _ := sharedWake.lookups.Do(fmt.Sprintf("%p:%s", s.changed, person), func() (any, error) {
		_, _, items, err := sharedSummaries(context.WithValue(ctx, UserContextKey, claims))
		if err != nil {
			return nil, err
		}
		return sharedRevision(items), nil
	})
	if err != nil {
		s.unavailable = true
		logOnChangeEvery("skills_stream|"+person, 0, "[SKILLS] event=revision_skipped person=%s reason=catalog_unavailable", person)
		return nil
	}
	revision := snapshot.(string)
	recovered := s.unavailable
	s.unavailable = false
	if revision == s.revision {
		if recovered {
			logSharedRevision(person, revision, "recovered")
		}
		return nil
	}
	reason := "changed"
	if s.revision == "" {
		reason = "connected"
	}
	s.revision = revision
	if recovered && reason != "changed" {
		logSharedRevision(person, revision, "recovered")
	} else {
		logSharedRevision(person, revision, reason)
	}
	return write(map[string]any{"type": "skills_changed", "attachment_id": attachment, "skills_revision": revision})
}
