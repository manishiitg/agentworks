package server

import (
	"bytes"
	"log"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestLogCrewMacEventsReadFlagsSinceZeroAndStaysQuietOnFastCursor(t *testing.T) {
	var buf bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(orig) })

	// Fast cursor read stays quiet.
	logCrewMacEventsRead("proj-1", "conv-1", url.Values{"since": {"277282"}}, crewChatResult{Status: 200, Body: []byte(`{"events":[]}`)}, 40*time.Millisecond)
	if buf.Len() != 0 {
		t.Fatalf("expected fast cursor read to stay quiet, got:\n%s", buf.String())
	}

	// since=0 replay is logged even if fast so post-deploy checks can confirm 0 occurrences.
	logCrewMacEventsRead("proj-1", "conv-1", url.Values{"since": {"0"}}, crewChatResult{Status: 200, Body: []byte(`{"events":[]}`)}, 40*time.Millisecond)
	if !strings.Contains(buf.String(), `[CREW_CHAT_RELAY] event=events_read`) || !strings.Contains(buf.String(), `since="0"`) {
		t.Fatalf("expected since=0 read to log events_read, got:\n%s", buf.String())
	}
}
