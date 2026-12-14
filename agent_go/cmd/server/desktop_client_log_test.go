package server

import "testing"

// A Mac line about a project paired with another server must not reach this one; this server's projects go under its
// own ID, and lines naming no project go to every server.
func TestDesktopClientLogRouteSendsOnlyThisServersProjects(t *testing.T) {
	projects := map[string]string{"mac-1": "srv-1", "srv-1": "srv-1"}
	for _, c := range []struct{ in, want string }{
		{"[CREW_TEAM] project=mac-1 event=x", "[CREW_TEAM] project=srv-1 event=x"},
		{"[CREW_TEAM] project=srv-1 event=x", "[CREW_TEAM] project=srv-1 event=x"},
		{"[CLIENT_EVENT] project=- kind=screen_error", "[CLIENT_EVENT] project=- kind=screen_error"},
		{"[CREW_RELAY] drop reason=x", "[CREW_RELAY] drop reason=x"},
		{"[CREW_TEAM] project=mac-2 event=x", ""},
		// A Team invite from this server, before the join pairs it, names this connection (a real join was blind).
		{"[TEAM_JOIN] project=srv-9 connection=conn-1 event=existing_list_shown", "[TEAM_JOIN] project=srv-9 connection=conn-1 event=existing_list_shown"},
		{"[TEAM_JOIN] project=srv-9 connection=conn-2 event=existing_list_shown", ""},
	} {
		got, ok := desktopClientLogRoute(c.in, projects, "conn-1")
		if c.want == "" {
			if ok {
				t.Fatalf("%q was sent as %q; another server's project must stay on the Mac", c.in, got)
			}
			continue
		}
		if !ok || got != c.want {
			t.Fatalf("%q -> %q (%v), want %q", c.in, got, ok, c.want)
		}
	}
}

// Reconnecting a relay socket must continue from the last sent sequence instead of replaying the ring buffer (#5505).
func TestDesktopClientLogSeqPersistsAcrossReconnect(t *testing.T) {
	conn := "conn-reconnect-test"
	desktopClientLogs.Lock()
	delete(desktopClientLogs.sentSeq, conn)
	desktopClientLogs.Unlock()
	if got := desktopClientLogSeq(conn); got != 0 {
		t.Fatalf("initial seq = %d, want 0", got)
	}
	desktopClientLogMarkSent(conn, 42)
	desktopClientLogMarkSent(conn, 10) // must not regress
	if got := desktopClientLogSeq(conn); got != 42 {
		t.Fatalf("seq after reconnect = %d, want 42", got)
	}
}
