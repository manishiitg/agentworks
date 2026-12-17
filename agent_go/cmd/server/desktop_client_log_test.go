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

// #8717: Mac Claude SDK failure/drop lines reach [MAC_LOG] while routine SDK turn lines stay local.
func TestDesktopClientLogWantedRelaysClaudeSDKFailuresOnly(t *testing.T) {
	for _, tc := range []struct {
		line string
		want bool
	}{
		{`[CLAUDE_SDK] event=sdk_failed session=s1 name=Error code=EXIT_1 message="exited" stderr="auth failed"`, true},
		{`[CLAUDE_SDK] event=startup_failed session=s1 reason=invalid_session`, true},
		{`[CLAUDE_SDK] event=run_failed session=s1 err="exit status 1" stderr="fatal"`, true},
		{`[CLAUDE_SDK] session=s1 action=resume_fallback lost=old reason=session_not_found`, true},
		{`[SDK_BACKGROUND] dropped a model turn that was not this chat turn session=s1 reason=before_prompt is_error=false`, true},
		{`[SDK_BACKGROUND] refused tool request between turns session=s1 tool=Bash`, true},
		{`[CLAUDE_SDK] result session=s1 continues=false`, false},
		{`[CLAUDE_SDK] event=steer session=s1 person_typed=true`, false},
		{`[SDK_BACKGROUND] list session=s1 tasks=1 closed=`, false},
		{`[SDK_BACKGROUND] stopped session=s1 tasks=0 reason=not_kept`, false},
		{`[NATIVE_FORM] provider=agy-cli agent=agy mode=generic_form reason=not_question_form`, true},
		{`[NATIVE_FORM] provider=agy-cli agent=agy questions=4 action=cancel reason=invalid_answer field=q0`, true},
		{`[NATIVE_FORM] provider=agy-cli server=Antigravity action=decline reason=unsupported_field`, true},
		{`[NATIVE_FORM] provider=agy-cli agent=agy questions=4 action=accept`, false},
	} {
		if got := desktopClientLogWanted(tc.line); got != tc.want {
			t.Errorf("desktopClientLogWanted(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}
