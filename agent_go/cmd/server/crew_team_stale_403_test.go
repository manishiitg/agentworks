package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// #7117: A steady 403 on GET /api/crew-teams/{project} must drop the stale
// member copy from relay offers and follow-up probes after 1 request, keep
// local state on disk intact, and recover immediately when team.changed clears it.
func TestStaleCrewTeam403StopsRelayAndStatusRetries(t *testing.T) {
	logs := captureLogs(t)
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", f.State)

	const (
		owner      = "member-user"
		connID     = "conn-stale-403"
		localProj  = "local-member-copy"
		remoteProj = "remote-stale-team-403"
	)
	clearCrewTeamRefusal(remoteProj)
	desktopRelayLeftOut.Delete(localProj)
	t.Cleanup(func() {
		clearCrewTeamRefusal(remoteProj)
		desktopRelayLeftOut.Delete(localProj)
	})

	var hits atomic.Int32
	var allowAccess atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/crew-teams/"+remoteProj {
			hits.Add(1)
			if allowAccess.Load() {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"project_id":"` + remoteProj + `","owner_id":"owner","on":true}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"team_forbidden","message":"The Team tab is for people in this project's Team."}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	if err := writeDesktopConnections(owner, []desktopConnection{
		{ID: connID, Server: srv.URL, Token: "tok", User: UserInfo{ID: owner}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeamState(localProj, func(s *crewTeamLocalState) { s.MemberOf, s.SharedBy = remoteProj, "owner" }); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync(localProj, crewroot.SyncBinding{
		Mode:          "relay",
		PairID:        "pair-1",
		Side:          "local",
		Editing:       "local",
		ConnectionID:  connID,
		PeerProjectID: remoteProj,
	}); err != nil {
		t.Fatal(err)
	}

	// Before any 403, the member copy is offered on the relay.
	if got := desktopRelayCrews(connID); len(got) != 1 || got[0].Project != remoteProj {
		t.Fatalf("initial desktopRelayCrews = %+v, want 1 entry for %s", got, remoteProj)
	}

	api := &StreamingAPI{}
	// First dropDeletedCrewTeam probe hits GET /api/crew-teams/{remoteProj} once -> 403.
	api.dropDeletedCrewTeam(context.Background(), owner, connID, localProj, remoteProj)
	if hits.Load() != 1 {
		t.Fatalf("hits after first 403 = %d, want 1", hits.Load())
	}
	// Local copy state on disk must remain untouched (only 404 project_deleted detaches).
	if st := readCrewTeamState(localProj); st.MemberOf != remoteProj {
		t.Fatalf("403 mutated local crew team state: %+v", st)
	}
	if !strings.Contains(logs.String(), "[CREW_TEAM] event=stale_team_dropped peer="+remoteProj+" status=403") {
		t.Fatalf("expected stale_team_dropped log, got:\n%s", logs.String())
	}

	// Subsequent dropDeletedCrewTeam probes and cachedDesktopTeamStatus polls make 0 HTTP calls.
	for i := 0; i < 3; i++ {
		api.dropDeletedCrewTeam(context.Background(), owner, connID, localProj, remoteProj)
		_, _, _ = cachedDesktopTeamStatus(context.Background(), owner, desktopConnection{ID: connID, Server: srv.URL, Token: "tok", User: UserInfo{ID: owner}}, remoteProj)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits after repeated probes/status polls = %d, want 1 (zero retries)", hits.Load())
	}
	// Relay offer list drops the 403-refused member copy.
	if got := desktopRelayCrews(connID); len(got) != 0 {
		t.Fatalf("desktopRelayCrews after 403 = %+v, want 0 (dropped stale member copy)", got)
	}

	// Clearing the refusal (e.g. on team.changed after re-adding the member) restores offers and reads immediately.
	allowAccess.Store(true)
	clearCrewTeamRefusal(remoteProj)
	if got := desktopRelayCrews(connID); len(got) != 1 || got[0].Project != remoteProj {
		t.Fatalf("desktopRelayCrews after clear = %+v, want 1 entry", got)
	}
	invalidateDesktopTeamStatusCache(owner, connID, remoteProj)
	if _, _, err := cachedDesktopTeamStatus(context.Background(), owner, desktopConnection{ID: connID, Server: srv.URL, Token: "tok", User: UserInfo{ID: owner}}, remoteProj); err != nil {
		t.Fatalf("cachedDesktopTeamStatus after recovery failed: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits after recovery = %d, want 2", hits.Load())
	}
}
