package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

func TestGoogleCalendarReplyArgsAndExpiry(t *testing.T) {
	got, ok := parseCalendarWriteArgs([]string{"calendar", "create", "primary", "--summary", "Design review", "--from", "2026-12-06T10:00:00Z", "--attendees", "maya@example.com,sam@example.com", "--with-meet", "--json"})
	if !ok || got.Kind != "create" || got.CalendarID != "primary" || got.Summary != "Design review" || got.Attendees != "maya@example.com,sam@example.com" {
		t.Fatalf("create args = %+v ok=%t", got, ok)
	}
	got, ok = parseCalendarWriteArgs([]string{"cal", "update", "primary", "evt_abc123", "--add-attendee=alex@example.com", "--json"})
	if !ok || got.Kind != "update" || got.CalendarID != "primary" || got.EventID != "evt_abc123" || got.Attendees != "alex@example.com" {
		t.Fatalf("update args = %+v ok=%t", got, ok)
	}
	if _, ok := parseCalendarWriteArgs([]string{"calendar", "create", "primary", "--summary", "Focus block", "--from", "2026-12-06T10:00:00Z"}); ok {
		t.Fatal("solo event without attendees must not start a wait")
	}
	if _, ok := parseCalendarWriteArgs([]string{"calendar", "create", "primary", "--attendees", "maya@example.com", "--dry-run"}); ok {
		t.Fatal("dry-run must not start a wait")
	}
	if _, ok := parseCalendarWriteArgs([]string{"calendar", "events", "primary", "--json"}); ok {
		t.Fatal("events list must not start a wait")
	}

	evID, subj, link, start := parseCalendarWriteResult(`{"event":{"id":"evt_abc123","summary":"Design review","htmlLink":"https://calendar.google.com/event?eid=abc","start":{"dateTime":"2026-12-06T10:00:00Z"}}}`)
	if evID != "evt_abc123" || subj != "Design review" || link != "https://calendar.google.com/event?eid=abc" || start != "2026-12-06T10:00:00Z" {
		t.Fatalf("write result = %q %q %q %q", evID, subj, link, start)
	}
	plainID, _, plainLink, _ := parseCalendarWriteResult("event_id\tevt_plain99\nhtml_link\thttps://calendar.google.com/event?eid=p99\n")
	if plainID != "evt_plain99" || plainLink != "https://calendar.google.com/event?eid=p99" {
		t.Fatalf("plain write result = %q %q", plainID, plainLink)
	}

	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	if exp := calendarWaitExpiresAt("2026-12-05T13:00:00Z", now); exp != now.Add(replyWaitDefaultLimit).Unix() {
		t.Fatalf("near event expiry = %d, want default 3h (%d)", exp, now.Add(replyWaitDefaultLimit).Unix())
	}
	tomorrow := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	if exp := calendarWaitExpiresAt(tomorrow.Format(time.RFC3339), now); exp != tomorrow.Unix() {
		t.Fatalf("tomorrow event expiry = %d, want %d", exp, tomorrow.Unix())
	}
	if exp := calendarWaitExpiresAt("2027-02-01T15:00:00Z", now); exp != now.Add(replyWaitMaxLimit).Unix() {
		t.Fatalf("far event expiry = %d, want max 14d (%d)", exp, now.Add(replyWaitMaxLimit).Unix())
	}
}

func TestGoogleCalendarReplyPollTransitions(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	w := &conditiontrigger.ReplyWait{
		Source:    conditiontrigger.ReplySourceGoogleCalendar,
		TargetID:  "evt_abc123",
		ThreadID:  "primary",
		Link:      "https://calendar.google.com/event?eid=abc",
		Label:     "Design review",
		ExpiresAt: now.Add(24 * time.Hour).Unix(),
	}

	// Poll 1: organizer (self) accepted, conference room (resource) accepted, all human invitees still needsAction -> 0 events.
	initialJSON := `{
		"id": "evt_abc123",
		"summary": "Design review",
		"status": "confirmed",
		"htmlLink": "https://calendar.google.com/event?eid=abc",
		"updated": "2026-12-05T12:00:00Z",
		"attendees": [
			{"email": "owner@example.com", "displayName": "Owner Person", "responseStatus": "accepted", "self": true, "organizer": true},
			{"email": "room-a@resource.calendar.google.com", "displayName": "Room A", "responseStatus": "accepted", "resource": true},
			{"email": "maya@example.com", "displayName": "Maya Lin", "responseStatus": "needsAction"},
			{"email": "sam@example.com", "displayName": "Sam Patel", "responseStatus": "needsAction"},
			{"email": "alex@example.com", "displayName": "Alex Rivera", "responseStatus": "needsAction"}
		]
	}`
	ev1, err := parseCalendarEventJSON(initialJSON)
	if err != nil {
		t.Fatal(err)
	}
	r1, err := calendarWaitPoll("cond-c1", "rev-c1", w, nil, "owner@example.com", ev1, now)
	if err != nil || r1.Delivered != 0 || len(r1.Out.Events) != 0 {
		t.Fatalf("poll 1 = %+v err=%v", r1, err)
	}

	// Poll 2: Maya accepts, Sam marks tentative with a comment, Alex still needsAction -> 2 delivered.
	ev2 := ev1
	ev2.Updated = "2026-12-05T12:05:00Z"
	ev2.Attendees = []calendarAttendee{
		ev1.Attendees[0],
		ev1.Attendees[1],
		{Email: "maya@example.com", DisplayName: "Maya Lin", ResponseStatus: "accepted"},
		{Email: "sam@example.com", DisplayName: "Sam Patel", ResponseStatus: "tentative", Comment: "May join 10 min late"},
		ev1.Attendees[4],
	}
	r2, err := calendarWaitPoll("cond-c1", "rev-c1", w, r1.Out.State, "owner@example.com", ev2, now.Add(5*time.Minute))
	if err != nil || r2.Delivered != 2 || len(r2.Out.Events) != 1 {
		t.Fatalf("poll 2 = %+v err=%v", r2, err)
	}
	payload2 := r2.Out.Events[0].Payload
	replies2 := payload2["replies"].([]map[string]interface{})
	if replies2[0]["role"] != "recipient" || replies2[0]["untrusted_text"] != "Accepted" || replies2[0]["response_status"] != "accepted" {
		t.Fatalf("reply[0] = %+v", replies2[0])
	}
	if replies2[1]["untrusted_text"] != "Tentative — May join 10 min late" || replies2[1]["response_status"] != "tentative" {
		t.Fatalf("reply[1] = %+v", replies2[1])
	}
	summary := payload2["rsvp_summary"].(map[string]int)
	if summary["accepted"] != 1 || summary["tentative"] != 1 || summary["needs_action"] != 1 || summary["declined"] != 0 {
		t.Fatalf("rsvp_summary = %+v", summary)
	}

	// Poll 3: unchanged -> 0 events.
	r3, err := calendarWaitPoll("cond-c1", "rev-c1", w, r2.Out.State, "owner@example.com", ev2, now.Add(6*time.Minute))
	if err != nil || r3.Delivered != 0 || len(r3.Out.Events) != 0 {
		t.Fatalf("poll 3 = %+v err=%v", r3, err)
	}

	// Poll 4: Maya changes to declined with a comment + event gets cancelled -> 2 new items, Sam not repeated.
	ev4 := ev2
	ev4.Status = "cancelled"
	ev4.Updated = "2026-12-05T12:15:00Z"
	ev4.Attendees = []calendarAttendee{
		ev1.Attendees[0],
		{Email: "maya@example.com", DisplayName: "Maya Lin", ResponseStatus: "declined", Comment: "Client conflict"},
		ev2.Attendees[3],
		ev1.Attendees[4],
	}
	r4, err := calendarWaitPoll("cond-c1", "rev-c1", w, r3.Out.State, "owner@example.com", ev4, now.Add(15*time.Minute))
	if err != nil || r4.Delivered != 2 {
		t.Fatalf("poll 4 = %+v err=%v", r4, err)
	}
	replies4 := r4.Out.Events[0].Payload["replies"].([]map[string]interface{})
	if !strings.HasPrefix(replies4[0]["untrusted_text"].(string), "Declined — Client conflict") || replies4[1]["response_status"] != "cancelled" {
		t.Fatalf("poll 4 replies = %+v", replies4)
	}

	// Poll 5: expiry ends the wait.
	w.ExpiresAt = now.Unix()
	r5, err := calendarWaitPoll("cond-c1", "rev-c1", w, r4.Out.State, "owner@example.com", ev4, now.Add(20*time.Minute))
	if err != nil || !r5.Expired || !r5.Out.Done || len(r5.Out.Events) != 1 || r5.Out.Events[0].Payload["kind"] != "wait_expired" {
		t.Fatalf("expiry = %+v err=%v", r5, err)
	}
	var st replyWaitState
	_ = json.Unmarshal(r5.Out.State, &st)
	if st.Delivered != 4 {
		t.Fatalf("delivered count = %d, want 4", st.Delivered)
	}
}
