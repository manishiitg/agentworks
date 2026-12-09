package server

import (
	"testing"
	"time"
)

// #6567: the server, not the screen, rates a person's Mac link from what it saw in the last 10 minutes; a teammate
// pairing on that Mac sees the rating instead of a false "Cannot reach this server". Old samples do not count.
func TestCrewLinkHealthRating(t *testing.T) {
	reset := func() {
		crewLinks.Lock()
		crewLinks.byDevice = map[string]*crewLinkTrack{}
		crewLinks.Unlock()
	}
	t.Cleanup(reset)
	cases := []struct {
		name  string
		setup func(owner string)
		want  string
	}{
		{"good: quick replies, one drop", func(o string) {
			crewLinkRecordDrop(o, "mac-1")
			for i := 0; i < 5; i++ {
				crewLinkRecordReply(o, "mac-1", 200*time.Millisecond, 4<<10)
			}
		}, ""},
		{"slow: typical reply 6 s", func(o string) {
			for i := 0; i < 5; i++ {
				crewLinkRecordReply(o, "mac-1", 6*time.Second, 0)
			}
		}, crewLinkStateSlow},
		{"slow: quick to start but a 120 KB chat arrives at 4 KB/s", func(o string) {
			crewLinkRecordReply(o, "mac-1", 300*time.Millisecond, 1<<10)
			crewLinkRecordReply(o, "mac-1", 300*time.Millisecond, 1<<10)
			crewLinkRecordReply(o, "mac-1", 30*time.Second, 120<<10)
		}, crewLinkStateSlow},
		{"dropping: three drops", func(o string) {
			for i := 0; i < 3; i++ {
				crewLinkRecordDrop(o, "mac-1")
			}
		}, crewLinkStateDropping},
		{"dropping: the Mac could not find the server", func(o string) {
			crewLinkRecordMacError(o, "mac-1", "dial tcp: lookup agents.example.com: no such host")
		}, crewLinkStateDropping},
		{"worst Mac wins", func(o string) {
			crewLinkRecordReply(o, "mac-1", 100*time.Millisecond, 0)
			for i := 0; i < 3; i++ {
				crewLinkRecordDrop(o, "mac-2")
			}
		}, crewLinkStateDropping},
		{"drops older than 10 minutes are forgotten", func(o string) {
			crewLinkRecordDrop(o, "mac-1")
			crewLinks.Lock()
			tr := crewLinks.byDevice[o+"/mac-1"]
			tr.drops = append(tr.drops, time.Now().Add(-20*time.Minute), time.Now().Add(-15*time.Minute))
			crewLinks.Unlock()
		}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reset()
			tc.setup("teammate")
			got := crewPersonLinkHealth("teammate", "Teammate", false)
			state := ""
			if got != nil {
				state = got.State
				if got.Title == "" || got.Line == "" || got.Label == "" {
					t.Fatalf("a weak link must say what is happening: %+v", got)
				}
			}
			if state != tc.want {
				t.Fatalf("state = %q, want %q (%+v)", state, tc.want, got)
			}
			if crewPersonLinkHealth("someone-else", "", false) != nil {
				t.Fatal("one person's link must not rate another's")
			}
		})
	}
}
