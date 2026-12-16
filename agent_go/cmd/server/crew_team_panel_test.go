package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// #8102: a person's Team panel line is their agents' newest work from the past day; older work reads "Quiet today".
// All of a person's agents count, not only the rows the viewer can reach (owner, 14 Dec 22:51): a chat private to its
// person counts without its title.
func TestTeamPanelTodayLineIsNewestWorkFromThePastDay(t *testing.T) {
	now := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
	row := func(person, title, last string, ago time.Duration) crewTeamPanelReach {
		var r crewTeamPanelReach
		r.PersonID, r.Title, r.LastMessage = person, title, last
		r.LastMessageAt = now.Add(-ago).Format(time.RFC3339Nano)
		return r
	}
	out := crewTeamTabReply{
		People: []apicontract.TeamTabPerson{{UserID: "teammate"}, {UserID: "quiet"}, {UserID: "viewer", You: true}},
		Reachable: []crewTeamPanelReach{
			row("teammate", "Fix login page", "", 3*time.Hour),
			row("teammate", "", "Reviewing the  release\nnotes", time.Hour),
			row("quiet", "Old work", "", 30*time.Hour),
		},
	}
	var mine apicontract.TeamTabAgent
	mine.Mine, mine.OwnerID, mine.Title, mine.LastMessageAt = true, "viewer", "Ship the Team panel", now.Add(-2*time.Hour).Format(time.RFC3339)
	out.Agents = []apicontract.TeamTabAgent{mine}
	people := []crewTeamAgentsPerson{{UserID: "quiet", Agents: []crewTeamAgent{{ID: "private", lastWorkedAt: now.Add(-20 * time.Minute)}}}}
	if counts := crewTeamFillToday(&out, people, now); counts["teammate"] != 2 || counts["viewer"] != 1 || counts["quiet"] != 1 {
		t.Fatalf("today counts = %v", counts)
	}
	if got := out.People[2]; got.Today != "Ship the Team panel" {
		t.Fatalf("you today = %q, want your own agent's newest work", got.Today)
	}
	if got := out.People[0]; got.Today != "Reviewing the release notes" || got.TodayAt != now.Add(-time.Hour).Format(time.RFC3339) {
		t.Fatalf("teammate today = %q at %q", got.Today, got.TodayAt)
	}
	if got := out.People[1]; got.Today != "Working in a private chat" {
		t.Fatalf("a private chat today should count without its title, got %q", got.Today)
	}
	// #8127: a person whose agent runs a turn now (a private chat too) is marked running, for the row's green dot.
	people[0].Agents[0].Activity = "running"
	if n, _ := crewTeamMarkRunning(&out, people); n != 1 || !out.People[1].Running || out.People[0].Running {
		t.Fatalf("running = %d, people = %+v; want only the person with a running turn", n, out.People)
	}
	out.People[1].Today, out.People[1].TodayAt = "", ""
	crewTeamFillToday(&out, nil, now)
	if got := out.People[1]; got.Today != "" || got.TodayAt != "" {
		t.Fatalf("work older than a day should read Quiet today, got %q", got.Today)
	}
}

// #8602: an online project's Team panel must count joined teammates who are genuinely active
// (in a paired chat, on a connected Mac/desktop app, or on an active app/web session) even when
// they have no own chats in the project, while keeping offline server teammates, invited people,
// the viewer themselves, and outsiders out of the online count.
func TestOnlineProjectTeamPanelCountsMembersWithoutOwnChats(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"coowner","username":"coowner","role":"member","products":["work"]},
		{"id":"member","username":"member","role":"member","products":["work"]},
		{"id":"offline","username":"offline","role":"member","products":["work"]},
		{"id":"outsider","username":"outsider","role":"member","products":["work"]}
	]}`)
	if _, err := defaultProjectOwners().AddCoOwner(crewProfileID, "test-team", "coowner"); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddUser(crewProfileID, "test-team", "member"); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddUser(crewProfileID, "test-team", "offline"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()

	// Isolate global live-presence state for deterministic assertions.
	prevAPI := runningServerAPI
	runningServerAPI = f.api
	t.Cleanup(func() { runningServerAPI = prevAPI })

	crewChatPresence.mu.Lock()
	origRooms := crewChatPresence.rooms
	origGrace := crewChatPresence.leaveGrace
	crewChatPresence.rooms = map[string]*crewChatPresenceRoom{}
	crewChatPresence.leaveGrace = 0
	crewChatPresence.mu.Unlock()
	t.Cleanup(func() {
		crewChatPresence.mu.Lock()
		crewChatPresence.rooms = origRooms
		crewChatPresence.leaveGrace = origGrace
		crewChatPresence.mu.Unlock()
	})

	webSeen.Lock()
	origAt, origOpen, origVia, origLast := webSeen.at, webSeen.open, webSeen.via, webSeen.last
	origLoaded, origSaved, origSaving, origDirty := webSeen.loaded, webSeen.saved, webSeen.saving, webSeen.dirty
	webSeen.at = map[string]time.Time{}
	webSeen.open = map[string]int{}
	webSeen.via = map[string]map[string]int{}
	webSeen.last = map[string]string{}
	webSeen.loaded = true
	webSeen.saved = time.Now() // suppress background disk flush during test
	webSeen.saving = false
	webSeen.dirty = false
	webSeen.Unlock()
	t.Cleanup(func() {
		webSeen.Lock()
		webSeen.at, webSeen.open, webSeen.via, webSeen.last = origAt, origOpen, origVia, origLast
		webSeen.loaded, webSeen.saved, webSeen.saving, webSeen.dirty = origLoaded, origSaved, origSaving, origDirty
		webSeen.Unlock()
	})

	projectSeen.Lock()
	origProjectSeen := projectSeen.at
	projectSeen.at = map[string]projectSeenEntry{}
	projectSeen.Unlock()
	t.Cleanup(func() {
		projectSeen.Lock()
		projectSeen.at = origProjectSeen
		projectSeen.Unlock()
	})

	// Create only an owner chat (member and offline have zero own chats in this project).
	ownerCtx := internalBotRequestContext(t.Context(), "owner")
	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, owned, err := resolveConversationBindingForUser(ownerCtx, "owner", profile, "team"+codeChatSideMarker+"lead")
	if err != nil || !owned {
		t.Fatalf("resolve owner chat binding: owned=%t err=%v", owned, err)
	}
	ownerChat, err := defaultProductConversationRegistryStore().resolveOrCreate(ownerCtx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	f.api.activeSessions = map[string]*ActiveSessionInfo{
		ownerChat.SessionID: {SessionID: ownerChat.SessionID, UserID: "owner"},
	}

	ownerAgentID := crewTeamAgentIDPrefix + uuid.NewSHA1(uuid.NameSpaceOID, []byte("team/owner/lead")).String()
	writeTeam := func(on bool) crewTeam {
		t.Helper()
		rec := crewTeam{
			ProjectID:    "team",
			Name:         "Example Online",
			OwnerID:      "owner",
			On:           on,
			SharingModel: crewTeamSharingModel,
			Folder:       crewTeamFolder{ID: "shared", Folders: []string{"team"}},
			Agents: map[string]crewTeamRegisteredAgent{
				ownerAgentID: {
					ID: ownerAgentID, OwnerID: "owner", Tab: "lead", ChatKey: ownerChat.ConversationKey,
					Name: "Lead", Purpose: "Project triage", Place: "server", InTeam: true,
				},
			},
		}
		if err := writeCrewTeamAgentFixture(rec); err != nil {
			t.Fatal(err)
		}
		saved, err := readCrewTeam("team")
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}

	readOwnerTab := func(rec crewTeam) crewTeamTabReply {
		t.Helper()
		return crewTeamTabFor(ownerCtx, rec, "owner")
	}
	findPerson := func(reply crewTeamTabReply, id string) *crewTeamTabPerson {
		for i := range reply.People {
			if reply.People[i].UserID == id {
				return &reply.People[i]
			}
		}
		return nil
	}

	// 1. Online project with Team off (the default online_team path): everyone offline -> 0 online, no fake green dots.
	offTeam := writeTeam(false)
	tab := readOwnerTab(offTeam)
	if tab.PanelKind != "online_team" || tab.TeamPanel == nil {
		t.Fatalf("expected online_team panel, got kind=%q panel=%+v", tab.PanelKind, tab.TeamPanel)
	}
	if len(tab.People) != 4 || findPerson(tab, "outsider") != nil {
		t.Fatalf("expected 4 project people (no outsider), got %+v", tab.People)
	}
	if tab.TeamPanel.Online != 0 {
		t.Fatalf("offline project online count = %d, want 0", tab.TeamPanel.Online)
	}
	if mp := findPerson(tab, "member"); mp == nil || mp.Presence == nil || mp.Presence.Online || mp.Presence.Tone != "server" {
		t.Fatalf("offline server member presence = %+v, want online=false tone=server", mp)
	}

	// 2. Outsider and viewer themselves being online must not increment teammate online count.
	outsiderSock := &crewMacSocket{owner: "outsider", device: "mac-out", app: "Mac app", kind: "mac", lastSeen: time.Now()}
	ownerSock := &crewMacSocket{owner: "owner", device: "mac-owner", app: "Mac app", kind: "mac", lastSeen: time.Now()}
	crewMacSockets.Lock()
	crewMacSockets.byDevice["outsider/mac-out"] = outsiderSock
	crewMacSockets.byDevice["owner/mac-owner"] = ownerSock
	crewMacSockets.Unlock()
	t.Cleanup(func() {
		crewMacSockets.Lock()
		delete(crewMacSockets.byDevice, "outsider/mac-out")
		delete(crewMacSockets.byDevice, "owner/mac-owner")
		crewMacSockets.Unlock()
	})
	noteWebOpen("outsider", "Mac app", 1)
	noteWebOpen("owner", "Mac app", 1)
	if tab := readOwnerTab(offTeam); tab.TeamPanel.Online != 0 {
		t.Fatalf("outsider/self online incremented count to %d, want 0", tab.TeamPanel.Online)
	}

	// 3. New online member without own chats actively viewing owner's paired chat via SSE stream presence.
	outsiderReq := adminRequest(http.MethodGet, "/api/events/stream", "", &UserClaims{UserID: "outsider", Username: "outsider"}, nil)
	if _, _, _, ok := f.api.crewServerStreamPresence(outsiderReq, ownerChat.SessionID); ok {
		t.Fatal("outsider joined paired chat presence on online project")
	}
	memberReq := adminRequest(http.MethodGet, "/api/events/stream", "", &UserClaims{UserID: "member", Username: "member"}, nil)
	pProj, pAgent, pPerson, ok := f.api.crewServerStreamPresence(memberReq, ownerChat.SessionID)
	if !ok || pProj != "team" || pAgent != ownerAgentID || pPerson.UserID != "member" {
		t.Fatalf("paired non-builder member stream presence failed: ok=%t proj=%q agent=%q person=%+v", ok, pProj, pAgent, pPerson)
	}
	_, leaveChat := crewChatPresence.join(pProj, pAgent, pPerson)
	tab = readOwnerTab(offTeam)
	if tab.TeamPanel.Online != 1 {
		t.Fatalf("online count while member in paired chat = %d, want 1", tab.TeamPanel.Online)
	}
	if mp := findPerson(tab, "member"); mp == nil || !mp.Active || mp.Presence == nil || !mp.Presence.Online || mp.Presence.Tone != "on" {
		t.Fatalf("member in paired chat presence = %+v, want active+online", mp)
	}
	if op := findPerson(tab, "offline"); op == nil || op.Presence == nil || op.Presence.Online {
		t.Fatalf("offline member unexpectedly marked online: %+v", op)
	}
	leaveChat()
	if tab := readOwnerTab(offTeam); tab.TeamPanel.Online != 0 {
		t.Fatalf("online count after leaving paired chat = %d, want 0", tab.TeamPanel.Online)
	}

	// 4. Member without own chats with connected Mac via local-device socket (desktop_this_mac).
	dev := &localDeviceConnection{owner: "member", done: make(chan struct{})}
	f.api.localDevices.Store("member/dev-mac-1", dev)
	t.Cleanup(func() { f.api.localDevices.Delete("member/dev-mac-1") })
	tab = readOwnerTab(offTeam)
	if tab.TeamPanel.Online != 1 {
		t.Fatalf("online count with connected local device = %d, want 1", tab.TeamPanel.Online)
	}
	if mp := findPerson(tab, "member"); mp == nil || !mp.Active || mp.Presence == nil || !mp.Presence.Online {
		t.Fatalf("member with local device presence = %+v, want online", mp)
	}
	close(dev.done)
	f.api.localDevices.Delete("member/dev-mac-1")
	if tab := readOwnerTab(offTeam); tab.TeamPanel.Online != 0 {
		t.Fatalf("online count after local device disconnect = %d, want 0", tab.TeamPanel.Online)
	}

	// 5. Member without own chats with connected Mac relay socket (0 relayed twins).
	memberSock := &crewMacSocket{owner: "member", device: "mac-member", app: "Mac app", kind: "mac", lastSeen: time.Now()}
	crewMacSockets.Lock()
	crewMacSockets.byDevice["member/mac-member"] = memberSock
	crewMacSockets.Unlock()
	t.Cleanup(func() {
		crewMacSockets.Lock()
		delete(crewMacSockets.byDevice, "member/mac-member")
		crewMacSockets.Unlock()
	})
	if tab := readOwnerTab(offTeam); tab.TeamPanel.Online != 1 {
		t.Fatalf("online count with connected Mac socket = %d, want 1", tab.TeamPanel.Online)
	}

	// 6. Online project with Team on (t.On=true, company_teams on): project People rows (not in t.People)
	// still appear in out.People and count toward TeamPanel.Online.
	onTeam := writeTeam(true)
	tab = readOwnerTab(onTeam)
	if mp := findPerson(tab, "member"); mp == nil || !mp.Active || mp.Presence == nil || !mp.Presence.Online {
		t.Fatalf("t.On=true online project member presence = %+v, want listed and online", mp)
	}
	if tab.TeamPanel == nil || tab.TeamPanel.Online != 1 {
		t.Fatalf("t.On=true online project count = %+v, want 1", tab.TeamPanel)
	}

	crewMacSockets.Lock()
	delete(crewMacSockets.byDevice, "member/mac-member")
	crewMacSockets.Unlock()

	// 7. Member without own chats active via live-feed session (website/app).
	noteWebOpen("member", "Mac app", 1)
	if tab := readOwnerTab(offTeam); tab.TeamPanel.Online != 1 {
		t.Fatalf("online count with active live-feed = %d, want 1", tab.TeamPanel.Online)
	}
	noteWebOpen("member", "Mac app", -1)
	webSeen.Lock()
	webSeen.at["member"] = time.Now().Add(-10 * time.Minute)
	webSeen.Unlock()
	if tab := readOwnerTab(offTeam); tab.TeamPanel.Online != 0 {
		t.Fatalf("online count after live-feed expired = %d, want 0", tab.TeamPanel.Online)
	}
}

// #8602: a member granted access ONLY via a company Team on an online project
// whose team.on == false gets 403 not_team_project on /tab and polls GET /project-agents (200)
// with no own chats and no Mac relay socket. The owner's Team panel must count them as online
// while those authorized project-agents GETs are fresh, and still refuse/exclude outsiders.
func TestOnlineProjectTeamPanelCountsCompanyTeamMemberOnProjectAgentsGET(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"cteam_member","username":"cteam_member","role":"member","products":["work"]},
		{"id":"offline_peer","username":"offline_peer","role":"member","products":["work"]},
		{"id":"outsider","username":"outsider","role":"member","products":["work"]}
	]}`)
	if err := changeCompanyTeams(func(teams []companyTeam) ([]companyTeam, bool, error) {
		teams = append(teams, companyTeam{
			ID:        "cteam_eng",
			Name:      "Engineering",
			Members:   []string{"cteam_member", "offline_peer"},
			CreatedBy: "owner",
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
		})
		return teams, true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().SetCompanyTeam(crewProfileID, "test-team", "cteam_eng", true); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()

	prevAPI := runningServerAPI
	runningServerAPI = f.api
	t.Cleanup(func() { runningServerAPI = prevAPI })

	webSeen.Lock()
	origAt, origOpen, origVia, origLast := webSeen.at, webSeen.open, webSeen.via, webSeen.last
	origLoaded, origSaved, origSaving, origDirty := webSeen.loaded, webSeen.saved, webSeen.saving, webSeen.dirty
	webSeen.at = map[string]time.Time{}
	webSeen.open = map[string]int{}
	webSeen.via = map[string]map[string]int{}
	webSeen.last = map[string]string{}
	webSeen.loaded = true
	webSeen.saved = time.Now()
	webSeen.saving = false
	webSeen.dirty = false
	webSeen.Unlock()
	t.Cleanup(func() {
		webSeen.Lock()
		webSeen.at, webSeen.open, webSeen.via, webSeen.last = origAt, origOpen, origVia, origLast
		webSeen.loaded, webSeen.saved, webSeen.saving, webSeen.dirty = origLoaded, origSaved, origSaving, origDirty
		webSeen.Unlock()
	})

	projectSeen.Lock()
	origProjectSeen := projectSeen.at
	projectSeen.at = map[string]projectSeenEntry{}
	projectSeen.Unlock()
	t.Cleanup(func() {
		projectSeen.Lock()
		projectSeen.at = origProjectSeen
		projectSeen.Unlock()
	})

	// team.on == false on this online project.
	if err := writeCrewTeamAgentFixture(crewTeam{
		ProjectID:    "team",
		Name:         "Example Online",
		OwnerID:      "owner",
		On:           false,
		SharingModel: crewTeamSharingModel,
	}); err != nil {
		t.Fatal(err)
	}

	router := mux.NewRouter()
	f.api.registerCrewTeamRoutes(router)

	getTab := func(user string) (int, crewTeamTabReply) {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, adminRequest(http.MethodGet, "/crew-teams/team/tab", "", &UserClaims{UserID: user, Username: user}, nil))
		var out crewTeamTabReply
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode tab for %s: %v", user, err)
			}
		}
		return rec.Code, out
	}

	// Before any activity, owner sees all 3 people (owner + 2 company Team members) with 0 online.
	code, tab := getTab("owner")
	if code != http.StatusOK || tab.TeamPanel == nil || tab.TeamPanel.Online != 0 || len(tab.People) != 3 {
		t.Fatalf("baseline owner tab: code=%d people=%d panel=%+v", code, len(tab.People), tab.TeamPanel)
	}

	// Outsider GET /project-agents is refused (403) and never records presence.
	outRec := httptest.NewRecorder()
	outReq := adminRequest(http.MethodGet, "/crew-teams/team/project-agents", "", &UserClaims{UserID: "outsider", Username: "outsider"}, nil)
	outReq.Header.Set("User-Agent", "AgentWorks/1.25 Electron")
	router.ServeHTTP(outRec, outReq)
	if outRec.Code != http.StatusForbidden {
		t.Fatalf("outsider GET /project-agents status = %d, want 403", outRec.Code)
	}
	if _, tab := getTab("owner"); tab.TeamPanel.Online != 0 {
		t.Fatalf("refused outsider GET /project-agents incremented online to %d", tab.TeamPanel.Online)
	}

	// Company-Team-only member polls GET /project-agents (200) from Mac app -> counted as online.
	memRec := httptest.NewRecorder()
	memReq := adminRequest(http.MethodGet, "/crew-teams/team/project-agents", "", &UserClaims{UserID: "cteam_member", Username: "cteam_member"}, nil)
	memReq.Header.Set("User-Agent", "AgentWorks/1.25 Electron")
	router.ServeHTTP(memRec, memReq)
	if memRec.Code != http.StatusOK {
		t.Fatalf("company-team member GET /project-agents status = %d body=%s, want 200", memRec.Code, memRec.Body.String())
	}

	code, tab = getTab("owner")
	if code != http.StatusOK || tab.TeamPanel == nil || tab.TeamPanel.Online != 1 {
		t.Fatalf("owner tab after company-team member GET /project-agents: code=%d panel=%+v people=%+v", code, tab.TeamPanel, tab.People)
	}
	var memRow, offRow *crewTeamTabPerson
	for i := range tab.People {
		switch tab.People[i].UserID {
		case "cteam_member":
			memRow = &tab.People[i]
		case "offline_peer":
			offRow = &tab.People[i]
		}
	}
	if memRow == nil || !memRow.Active || memRow.Presence == nil || !memRow.Presence.Online || memRow.Presence.Tone != "on" {
		t.Fatalf("cteam_member row = %+v, want active+online", memRow)
	}
	if offRow == nil || offRow.Presence == nil || offRow.Presence.Online {
		t.Fatalf("offline_peer unexpectedly marked online: %+v", offRow)
	}

	// Once project-agents activity ages past webActiveWithin, online count returns to 0.
	projectSeen.Lock()
	projectSeen.at[projectSeenKey("team", "cteam_member")] = projectSeenEntry{at: time.Now().Add(-10 * time.Minute), where: "Mac app"}
	projectSeen.Unlock()
	if _, tab := getTab("owner"); tab.TeamPanel.Online != 0 {
		t.Fatalf("online count after project-agents activity expired = %d, want 0", tab.TeamPanel.Online)
	}

	// Check /tab last so opening it cannot mask missing presence from /project-agents.
	if code, memberTab := getTab("cteam_member"); code != http.StatusOK || memberTab.TeamPanel == nil || memberTab.Team.CanManage {
		t.Fatalf("expected member panel without management: status=%d panel=%+v manage=%t", code, memberTab.TeamPanel, memberTab.Team.CanManage)
	}
	if code, _ := getTab("outsider"); code != http.StatusForbidden {
		t.Fatalf("outsider /tab status = %d, want 403", code)
	}
}
