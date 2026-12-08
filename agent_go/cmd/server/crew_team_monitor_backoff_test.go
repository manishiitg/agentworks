package server

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// #6376: once a saved server answers 401 ("sign in again"), subsequent polls must
// honour the auth-failure cooldown instead of hitting the server every 5s, log only
// via logOnChange, and recover immediately when the connection token changes on re-sign-in.
func TestCrewTeamMonitorBacksOffOn401AndRecoversOnTokenChange(t *testing.T) {
	desktopTestEnvironment(t)
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")

	var hits atomic.Int32
	var validToken atomic.Value
	validToken.Store("fresh-token")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+validToken.Load().(string) {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		externalJSON(w, crewTeamMonitorReply{Connections: []crewTeamMonitorConnection{{Connection: "local", Teams: []crewTeamLiveView{}}}})
	}))
	defer srv.Close()

	origFail, origAuth, origFirst := crewTeamMonitorFailureFor, crewTeamMonitorAuthFailureFor, crewTeamMonitorFirstWait
	crewTeamMonitorFailureFor = 30 * time.Second
	crewTeamMonitorAuthFailureFor = 10 * time.Minute
	crewTeamMonitorFirstWait = 2 * time.Second
	t.Cleanup(func() {
		crewTeamMonitorFailureFor = origFail
		crewTeamMonitorAuthFailureFor = origAuth
		crewTeamMonitorFirstWait = origFirst
		crewTeamMonitorGoodReads.Clear()
		crewTeamMonitorFailures.Clear()
		logOnChangeLast.Delete(crewTeamMonitorFailureLogKey("owner", "conn-401", "day"))
	})

	if err := writeDesktopConnections("owner", []desktopConnection{{ID: "conn-401", Name: "Company", Server: srv.URL, Token: "expired-token"}}); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	poll := func() crewTeamMonitorReply {
		w := httptest.NewRecorder()
		f.api.handleCrewTeamMonitor(w, desktopTestRequest(http.MethodGet, "/api/crew-team-monitor", "", "owner"))
		var reply crewTeamMonitorReply
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatalf("unexpected reply: %d %s", w.Code, w.Body.String())
		}
		return reply
	}

	// First poll discovers 401 ("sign in again").
	r1 := poll()
	if !strings.Contains(r1.Notice, "sign in again") {
		t.Fatalf("first poll notice = %q, want sign in again", r1.Notice)
	}
	// Four more polls within the auth-failure cooldown must NOT hit the server again or re-log.
	for i := 0; i < 4; i++ {
		r := poll()
		if !strings.Contains(r.Notice, "sign in again") {
			t.Fatalf("poll %d notice = %q, want sign in again", i+2, r.Notice)
		}
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("server hits during 401 cooldown = %d, want 1", got)
	}
	if count := strings.Count(buf.String(), "[TEAM_MONITOR] connection=conn-401 viewer=owner outcome=failed status=401"); count != 1 {
		t.Fatalf("failed 401 log count = %d, want 1\nlogs:\n%s", count, buf.String())
	}

	// Once the person signs in again (token changes), the very next poll recovers immediately.
	if err := writeDesktopConnections("owner", []desktopConnection{{ID: "conn-401", Name: "Company", Server: srv.URL, Token: "fresh-token"}}); err != nil {
		t.Fatal(err)
	}
	r2 := poll()
	if r2.Notice != "" {
		t.Fatalf("poll after re-sign-in still reported error: %q", r2.Notice)
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("server hits after re-sign-in = %d, want 2", got)
	}
}
