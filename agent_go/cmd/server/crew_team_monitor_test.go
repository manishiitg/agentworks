package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
)

// #2917: self devices are the viewer's metadata only; another member never gets them.
func TestCrewTeamMonitorSelfDeviceStaysOwnerOnly(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"member","products":["work"]},{"id":"member","username":"member","role":"member","products":["work"]}]}`)
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "member", Where: "mac", MacPair: "pair"}}, Agents: crewTeamAgentFixtures("team", map[string]map[string]bool{"owner": {"main": true}, "member": {"helper": true, "private": false}})}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	team, _ = readCrewTeam("team")
	if !crewTeamReachOpen(team, "owner") || !crewTeamReachOpen(team, "member") {
		t.Fatal("fixture must admit both current people")
	}
	device := desktopRelayDeviceID("saved")
	sock := &crewMacSocket{owner: "member", device: device, name: "Example Mac", twins: map[string]string{"team": "pair"}, lastSeen: time.Now()}
	key := "member/" + device
	crewMacSockets.Lock()
	previous := crewMacSockets.byDevice[key]
	crewMacSockets.byDevice[key] = sock
	crewMacSockets.Unlock()
	t.Cleanup(func() {
		crewMacSockets.Lock()
		delete(crewMacSockets.byDevice, key)
		if previous != nil {
			crewMacSockets.byDevice[key] = previous
		}
		crewMacSockets.Unlock()
	})
	lastWork := time.Date(2026, 11, 17, 8, 0, 0, 0, time.UTC)
	people := []crewTeamAgentsPerson{{UserID: "owner", Name: "Owner"}, {UserID: "member", Name: "Member", Active: true}}
	for _, a := range team.Agents {
		i := 0
		if a.OwnerID == "member" {
			i = 1
		}
		at := lastWork
		if a.Tab == "private" {
			at = lastWork.Add(24 * time.Hour)
		}
		people[i].Agents = append(people[i].Agents, crewTeamAgent{lastWorkedAt: at, ID: a.ID, Tab: a.Tab, ChatKey: a.ChatKey, Name: a.Name, Purpose: "Review shared changes", Examples: []string{"Check a patch"}, InTeam: a.InTeam, Activity: "running"})
	}
	own := crewTeamLiveFor(t.Context(), team, people, "member")
	if len(own.Agents) < 2 {
		t.Fatalf("owner must see own joined/private agents: %+v", own)
	}
	for _, a := range own.Agents {
		if a.OwnerID == "member" && (!a.You || a.Device != device) {
			t.Fatalf("own exact device missing: %+v", a)
		}
	}
	crewTeamLiveLocalSelf(&own, desktopConnection{ID: "saved", User: UserInfo{ID: "member"}})
	for _, p := range own.People {
		if p.UserID == "member" && p.Name != "You (this Mac)" {
			t.Fatalf("exact local relay not recognised: %+v", p)
		}
	}
	for i := range people {
		for j := range people[i].Agents {
			people[i].Agents[j].Activity = ""
		}
	}
	peer := crewTeamLiveFor(t.Context(), team, people, "owner")
	if got := crewTeamMonitorWorkFor(peer, lastWork.Add(2*time.Hour)); got.LastWorkedLabel != "2h ago" {
		t.Fatalf("private agent recency leaked: %+v", got)
	}
	raw, _ := json.Marshal(peer)
	if strings.Contains(string(raw), device) || strings.Contains(string(raw), "Example Mac") {
		t.Fatalf("another person's device leaked: %s", raw)
	}
	for _, a := range append(peer.Agents, peer.Idle...) {
		if a.Purpose != "Review shared changes" || len(a.Examples) != 1 || a.Examples[0] != "Check a patch" {
			t.Fatal("admitted monitor row lost purpose metadata")
		}
		if a.OwnerID == "member" && a.Tab == "private" {
			t.Fatal("private agent leaked through monitor")
		}
	}
}

// #3005: summaries are bounded Teams, not a second agent/transcript reader.
func TestCrewTeamMonitorWorkSummaryIsBoundedAndQuietRecencyIsReal(t *testing.T) {
	now := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	live := crewTeamLiveView{lastWorkedAt: now.Add(-2 * time.Hour)}
	for _, id := range []string{"c", "a", "b"} {
		live.Agents = append(live.Agents, crewTeamLiveAgent{ID: id, OwnerID: "member", Person: "Colleague", Name: id, Activity: "running", SidebarMessagePreview: crewTeamMessagePreview{LastMessage: "Fixing monitor rows"}})
	}
	work := crewTeamMonitorWorkFor(live, now)
	if work.LastWorkedAt != live.lastWorkedAt.Format(time.RFC3339Nano) {
		t.Fatal("snapshot time replaced real activity and would shuffle active Teams")
	}
	// Owner, 27 Nov: the Team menu counts people, not agents; one person with three agents is one person working.
	if work.Working != 1 || work.Label != "1 person working" {
		t.Fatalf("not a compact Team summary: %+v", work)
	}
	live.Agents = nil
	quiet := crewTeamMonitorWorkFor(live, now)
	if quiet.Label != "" || quiet.LastWorkedLabel != "2h ago" {
		t.Fatalf("quiet Team invented work: %+v", quiet)
	}
	unknown := crewTeamMonitorWorkFor(crewTeamLiveView{}, now)
	if unknown.LastWorkedAt != "" || unknown.LastWorkedLabel != "" {
		t.Fatal("unknown activity invented recency")
	}
	// An idle relay heartbeat is not recent work; only its actual last transition is.
	key := "monitor-test/team/chat"
	crewRelayStreams.Lock()
	crewRelayStreams.streams[key] = &crewRelayStream{since: now.Add(-2 * time.Hour), activityAt: now}
	crewRelayStreams.Unlock()
	t.Cleanup(func() { crewRelayStreams.Lock(); delete(crewRelayStreams.streams, key); crewRelayStreams.Unlock() })
	if got := crewMacConversationLastWorkedAt("monitor-test", "team", "chat"); !got.Equal(now.Add(-2 * time.Hour)) {
		t.Fatal("idle heartbeat counted as work")
	}
	// The same for a server chat: the idle sweep marks it inactive and moves
	// LastActivity to now; only its real work time may count.
	old := runningServerAPI
	runningServerAPI = &StreamingAPI{activeSessions: map[string]*ActiveSessionInfo{"server-chat": {LastActivity: now, LastWorkedAt: now.Add(-2 * time.Hour)}}}
	t.Cleanup(func() { runningServerAPI = old })
	if got := crewServerChatLastWorkedAt("server-chat"); !got.Equal(now.Add(-2 * time.Hour)) {
		t.Fatal("idle sweep counted as work")
	}
}

// #3900: Mac-run work is recorded on the Mac; a Mac agent's tokens add to the same person's tokens recorded here.
func TestCrewTeamMonitorMacUsageCountsOnce(t *testing.T) {
	name := func(user string) string { return user }
	out := crewTeamOverviewAddMacTokens([]crewTeamOverviewTokens{{Person: "owner", Tokens: 100, userID: "owner", Agents: []crewTeamOverviewAgentTokens{{Agent: "Main", Tokens: 100}}}},
		map[string]map[string]int64{"owner": {"Main": 50, "Coder": 500}, "teammate": {"Main": 10}}, name)
	if len(out) != 2 || out[0].Tokens != 650 || out[0].Agents[0].Agent != "Coder" || out[0].Agents[1].Tokens != 150 || out[1].Tokens != 10 {
		t.Fatalf("tokens = %+v", out)
	}
}

// A Team showed 1,311M tokens for one day: cached prompt tokens, re-read on every turn, were counted as work (#3900).
func TestCrewTeamMonitorTokensLeaveOutCachedPrompt(t *testing.T) {
	var a costledger.Aggregate
	a.AddEntry(costledger.Entry{Provider: "claude-code", PromptTokens: 1_000, CacheReadTokens: 90_000, CacheWriteTokens: 2_000, CompletionTokens: 500})
	if got := crewTeamWorkTokens(a); got != 3_500 {
		t.Fatalf("work tokens = %d, want new input (prompt + cache write) and output only", got)
	}
}

// #5962: a server-pushed team.changed event (e.g. Pair start/stop) must drop cached remote monitor
// snapshots for that connection so the next GET /api/crew-team-monitor returns fresh data at once.
func TestInvalidateCrewTeamMonitorCacheClearsGoodAndKeepsFailureCooldown(t *testing.T) {
	viewer, conn := "viewer-5962", "conn-5962"
	otherConn := "conn-other-5962"
	now := time.Now()
	for _, period := range []string{"day", "week"} {
		crewTeamMonitorGoodReads.Store(crewTeamMonitorKey(viewer, conn, period), crewTeamMonitorGood{at: now, teams: []crewTeamLiveView{{ProjectID: "p1"}}})
		crewTeamMonitorFailures.Store(crewTeamMonitorKey(viewer, conn, period), crewTeamMonitorFailed{at: now, reason: "offline"})
	}
	crewTeamMonitorGoodReads.Store(crewTeamMonitorKey(viewer, otherConn, "day"), crewTeamMonitorGood{at: now, teams: []crewTeamLiveView{{ProjectID: "p2"}}})
	t.Cleanup(func() {
		invalidateCrewTeamMonitorCache(viewer, conn)
		invalidateCrewTeamMonitorCache(viewer, otherConn)
		for _, period := range []string{"day", "week"} {
			crewTeamMonitorFailures.Delete(crewTeamMonitorKey(viewer, conn, period))
		}
	})

	invalidateCrewTeamMonitorCache(viewer, conn)

	for _, period := range []string{"day", "week"} {
		if _, ok := crewTeamMonitorLastGood(viewer, conn, period); ok {
			t.Fatalf("period=%s good read survived invalidation", period)
		}
		if _, failed := crewTeamMonitorRecentFailure(viewer, conn, period); !failed {
			t.Fatalf("period=%s failure cooldown should be preserved (#6023)", period)
		}
	}
	if _, ok := crewTeamMonitorLastGood(viewer, otherConn, "day"); !ok {
		t.Fatal("unrelated connection cache was cleared")
	}
}

// #8444 / #8127: Mac remote monitor reads decode overview directly from crewTeamMonitorReply (no shadowed Board *bool
// or fail-open nil default), never count a failed server as granting board access, strip non-admin servers from Summary
// and People, and drop cached overview/company state when invalidated.
func TestCrewTeamMonitorMacOverviewRequiresServerGrant(t *testing.T) {
	desktopTestEnvironment(t)
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")

	first, refresh := crewTeamMonitorFirstWait, crewTeamMonitorRefreshWait
	crewTeamMonitorFirstWait, crewTeamMonitorRefreshWait = 2*time.Second, 2*time.Second
	t.Cleanup(func() {
		crewTeamMonitorFirstWait, crewTeamMonitorRefreshWait = first, refresh
		crewTeamMonitorGoodReads.Clear()
		crewTeamMonitorFailures.Clear()
	})

	poll := func(path string) (int, crewTeamMonitorReply) {
		t.Helper()
		w := httptest.NewRecorder()
		f.api.handleCrewTeamMonitor(w, desktopTestRequest(http.MethodGet, path, "", "owner"))
		var out crewTeamMonitorReply
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	var allowOverview atomic.Bool
	memberTeam := crewTeamLiveView{
		ProjectID: "member-team",
		Name:      "Member Team",
		Agents:    []crewTeamLiveAgent{{ID: "m1", OwnerID: "peer-m", Person: "Peer M", Name: "Helper", Activity: "running"}},
		Overview:  &crewTeamOverview{Period: "day", Label: "today", People: []crewTeamOverviewPerson{{UserID: "peer-m", Person: "Peer M", Working: 1}}},
	}
	nonAdminSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		externalJSON(w, crewTeamMonitorReply{
			Overview: false,
			Connections: []crewTeamMonitorConnection{{
				Connection: "local",
				Teams:      []crewTeamLiveView{memberTeam},
				HasCompany: true,
			}},
		})
	}))
	defer nonAdminSrv.Close()

	failingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer failingSrv.Close()

	// 1. Non-admin server (overview:false) + failing server (503): the failed server must NOT grant board access.
	if err := writeDesktopConnections("owner", []desktopConnection{
		{ID: "non-admin-1", Name: "Company A", Server: nonAdminSrv.URL, Token: "tok-a"},
		{ID: "failing-1", Name: "Company B", Server: failingSrv.URL, Token: "tok-b"},
	}); err != nil {
		t.Fatal(err)
	}
	code, plain := poll("/api/crew-team-monitor?company=0")
	if code != http.StatusOK || plain.Overview || len(plain.People) != 0 || plain.Summary != "" {
		t.Fatalf("plain read with non-admin + failing server: code=%d overview=%t people=%d summary=%q", code, plain.Overview, len(plain.People), plain.Summary)
	}
	if code, _ := poll("/api/crew-team-monitor?board=1&company=0"); code != http.StatusForbidden {
		t.Fatalf("board=1 with non-admin + failing server: code=%d, want 403", code)
	}

	// 2. Omitted overview field fails closed (no legacy fail-open fallback).
	omittedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"connections":[{"connection":"local","teams":[{"project_id":"p1","name":"Team"}]}]}`))
	}))
	defer omittedSrv.Close()
	if err := writeDesktopConnections("owner", []desktopConnection{
		{ID: "omitted-2", Name: "Old Server", Server: omittedSrv.URL, Token: "tok-old"},
	}); err != nil {
		t.Fatal(err)
	}
	if code, out := poll("/api/crew-team-monitor?company=0"); code != http.StatusOK || out.Overview {
		t.Fatalf("omitted overview plain read: code=%d overview=%t, want 200 overview=false", code, out.Overview)
	}
	if code, _ := poll("/api/crew-team-monitor?board=1&company=0"); code != http.StatusForbidden {
		t.Fatalf("omitted overview board=1: code=%d, want 403", code)
	}

	// 3. Mixed admin + non-admin servers: admin keeps board, non-admin stays out of Summary/People and board=1.
	adminTeam := crewTeamLiveView{
		ProjectID: "admin-team",
		Name:      "Admin Team",
		Agents:    []crewTeamLiveAgent{{ID: "a1", OwnerID: "peer-a", Person: "Peer A", Name: "Lead", Activity: "running"}},
		Overview:  &crewTeamOverview{Period: "day", Label: "today", People: []crewTeamOverviewPerson{{UserID: "peer-a", Person: "Peer A", Working: 1}}},
	}
	adminSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		externalJSON(w, crewTeamMonitorReply{
			Overview: true,
			Connections: []crewTeamMonitorConnection{{
				Connection: "local",
				Teams:      []crewTeamLiveView{adminTeam},
				HasCompany: true,
			}},
		})
	}))
	defer adminSrv.Close()
	if err := writeDesktopConnections("owner", []desktopConnection{
		{ID: "admin-3", Name: "Admin Co", Server: adminSrv.URL, Token: "tok-admin"},
		{ID: "non-admin-3", Name: "Member Co", Server: nonAdminSrv.URL, Token: "tok-a"},
	}); err != nil {
		t.Fatal(err)
	}
	code, mixed := poll("/api/crew-team-monitor?company=0")
	if code != http.StatusOK || !mixed.Overview {
		t.Fatalf("mixed plain read: code=%d overview=%t, want 200 overview=true", code, mixed.Overview)
	}
	if len(mixed.People) != 1 || mixed.People[0].UserID != "peer-a" {
		t.Fatalf("mixed People leaked non-admin server: %+v", mixed.People)
	}
	if !strings.HasPrefix(mixed.Summary, "1 person working now") {
		t.Fatalf("mixed Summary counted non-admin server agents: %q", mixed.Summary)
	}
	code, mixedBoard := poll("/api/crew-team-monitor?board=1&company=0")
	if code != http.StatusOK || !mixedBoard.Overview {
		t.Fatalf("mixed board=1: code=%d overview=%t, want 200 overview=true", code, mixedBoard.Overview)
	}
	for _, conn := range mixedBoard.Connections {
		if conn.Connection == "non-admin-3" && (len(conn.Teams) != 0 || conn.HasCompany) {
			t.Fatalf("non-admin server leaked into board=1: %+v", conn)
		}
	}

	// 4. Cache invalidation drops cached overview/hasCompany together with teams when role changes.
	roleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		externalJSON(w, crewTeamMonitorReply{
			Overview: allowOverview.Load(),
			Connections: []crewTeamMonitorConnection{{
				Connection: "local",
				Teams:      []crewTeamLiveView{memberTeam},
				HasCompany: true,
			}},
		})
	}))
	defer roleSrv.Close()
	allowOverview.Store(true)
	if err := writeDesktopConnections("owner", []desktopConnection{
		{ID: "role-4", Name: "Company A", Server: roleSrv.URL, Token: "tok-a"},
	}); err != nil {
		t.Fatal(err)
	}
	if code, out := poll("/api/crew-team-monitor?company=0"); code != http.StatusOK || !out.Overview {
		t.Fatalf("promoted admin read: code=%d overview=%t, want 200 overview=true", code, out.Overview)
	}
	allowOverview.Store(false)
	invalidateCrewTeamMonitorCache("owner", "role-4")
	if code, _ := poll("/api/crew-team-monitor?board=1&company=0"); code != http.StatusForbidden {
		t.Fatalf("demoted board=1 after cache invalidation: code=%d, want 403", code)
	}
}

// #5974: local Mac fork completion must hard-evict cached GET /agent-forks without dropping avatars or other projects.
func TestInvalidateDesktopProxyCacheScopedEvictsAgentForksAndKeepsAvatars(t *testing.T) {
	owner, connID := "owner-5974", "conn-5974"
	forkPath := "/api/crew-teams/team-a/agent-forks"
	otherPath := "/api/crew-teams/team-b/agent-forks"
	avatarPath := "/api/account/avatar"
	desktopProxyCache.Lock()
	desktopProxyCache.entries["k-fork"] = desktopProxyCacheEntry{owner: owner, connID: connID, path: forkPath, freshUntil: time.Now().Add(time.Minute)}
	desktopProxyCache.entries["k-other"] = desktopProxyCacheEntry{owner: owner, connID: connID, path: otherPath, freshUntil: time.Now().Add(time.Minute)}
	desktopProxyCache.entries["k-avatar"] = desktopProxyCacheEntry{owner: owner, connID: connID, path: avatarPath, isAvatar: true, freshUntil: time.Now().Add(time.Minute)}
	desktopProxyCache.Unlock()
	t.Cleanup(func() { invalidateDesktopProxyCache(owner, connID) })

	invalidateDesktopProxyCacheScoped(owner, connID, true, forkPath)

	desktopProxyCache.Lock()
	_, hasFork := desktopProxyCache.entries["k-fork"]
	_, hasOther := desktopProxyCache.entries["k-other"]
	_, hasAvatar := desktopProxyCache.entries["k-avatar"]
	desktopProxyCache.Unlock()
	if hasFork {
		t.Fatal("agent-forks entry survived scoped invalidation")
	}
	if !hasOther {
		t.Fatal("unrelated project agent-forks entry was evicted")
	}
	if !hasAvatar {
		t.Fatal("avatar cache entry was evicted when keepAvatars=true")
	}
}
