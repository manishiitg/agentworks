package server

import (
	"testing"
	"time"
)

// While a review or /btw copy works, the chat it came from lists it as background work (the left menu shows the chat
// working); once the copy's turn ends it is dropped, and no other chat sees it.
func TestSideCopyShowsAsSourceChatWorkWhileRunning(t *testing.T) {
	api := &StreamingAPI{}
	source, copySession := "chat-source", "chat-review-copy"
	api.setSessionBusy(copySession, true)
	trackSideCopy(source, copySession, "review", "Review")
	if got := api.sideCopyWork(source); len(got) != 1 || got[0].Kind != "side_copy" {
		t.Fatalf("running copy: work = %+v, want one side_copy item", got)
	}
	if got := api.sideCopyWork("chat-other"); len(got) != 0 {
		t.Fatalf("another chat sees the copy: %+v", got)
	}
	api.setSessionBusy(copySession, false)
	run, _ := sideCopyRuns.Load(copySession)
	stale := run.(sideCopyRun)
	stale.started = time.Now().Add(-time.Minute)
	sideCopyRuns.Store(copySession, stale)
	if got := api.sideCopyWork(source); len(got) != 0 {
		t.Fatalf("finished copy still listed: %+v", got)
	}
	if _, kept := sideCopyRuns.Load(copySession); kept {
		t.Fatal("finished copy was not dropped")
	}
}
