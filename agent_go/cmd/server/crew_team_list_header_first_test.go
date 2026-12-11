package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// #7125: Header-first reads across listCrewTeams, crewTeamsOn/crewBotAdmits,
// crewTeamsOnServer, crewTeamAuthorize, crewTeamPeople, terminalCrewMemberships,
// and request-scoped /tab decode counting (zero caches; instant revocation and
// corrupt-file fail-closed preserved).
func TestCrewTeamListPathsHeaderFirstAndRequestScopedCounter(t *testing.T) {
	logs := captureLogs(t)
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","can_create":true,"products":["work"]},
		{"id":"member","username":"member","can_create":true,"products":["work"]},
		{"id":"other","username":"other","can_create":true,"products":["work"]}
	]}`)

	prevAPI := runningServerAPI
	runningServerAPI = f.api
	t.Cleanup(func() { runningServerAPI = prevAPI })

	seedTeam := func(team crewTeam) string {
		t.Helper()
		if err := defaultProjectOwners().Register(projectOwnerRecord{
			Product:   "work",
			Folder:    team.ProjectID,
			OwnerID:   team.OwnerID,
			ProjectID: team.ProjectID,
		}); err != nil {
			t.Fatal(err)
		}
		dir, err := crewTeamDir(team.ProjectID)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeCrewTeamFileAtomic(dir, team); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	ag1 := crewTeamAgentIDPrefix + "44444444-4444-4444-8444-444444444441"
	ag2 := crewTeamAgentIDPrefix + "44444444-4444-4444-8444-444444444442"
	agTerm := crewTeamAgentIDPrefix + "44444444-4444-4444-8444-444444444443"

	memberDir := seedTeam(crewTeam{
		RegistryVersion: 1,
		ProjectID:       "list-member",
		Name:            "Member Team",
		OwnerID:         "owner",
		On:              true,
		Folder:          crewTeamFolder{ID: "f-mem", Folders: []string{"team"}},
		People:          []crewTeamPerson{{UserID: "member"}},
		Agents: map[string]crewTeamRegisteredAgent{
			ag1: {ID: ag1, OwnerID: "owner", Tab: macDefaultTab, ChatKey: "list-member", Name: "Agent", Place: "server", InTeam: true, Rule: crewTeamDefaultRule()},
		},
	})
	seedTeam(crewTeam{
		RegistryVersion: 1,
		ProjectID:       "list-invited",
		Name:            "Invited Team",
		OwnerID:         "owner",
		On:              true,
		Folder:          crewTeamFolder{ID: "f-inv", Folders: []string{"team"}},
		People:          []crewTeamPerson{{UserID: "member", Invited: true}},
		Agents: map[string]crewTeamRegisteredAgent{
			ag2: {ID: ag2, OwnerID: "owner", Tab: macDefaultTab, ChatKey: "list-invited", Name: "Agent", Place: "server", InTeam: true, Rule: crewTeamDefaultRule()},
		},
	})
	for _, id := range []string{"list-other-1", "list-other-2"} {
		seedTeam(crewTeam{
			RegistryVersion: 1,
			ProjectID:       id,
			Name:            "Other " + id,
			OwnerID:         "other",
			On:              true,
			Folder:          crewTeamFolder{ID: "f-" + id, Folders: []string{"team"}},
			People:          []crewTeamPerson{},
		})
	}
	termDir := seedTeam(crewTeam{
		RegistryVersion: 1,
		ProjectID:       "list-term",
		Name:            "Terminal Team",
		OwnerID:         "other",
		On:              true,
		Agents: map[string]crewTeamRegisteredAgent{
			agTerm: {
				ID: agTerm, OwnerID: "other", Tab: "claude-1", ChatKey: "term::1", Name: "Claude", Place: "mac", Kind: "terminal", InTeam: true,
				Terminal: &crewTeamTerminal{Provider: "claude", AttachmentID: "att-1", NamedAgentID: "named-term-1"},
				Rule:     crewTeamDefaultRule(),
			},
		},
	})

	// 1. listCrewTeams: header-first skips all non-member/non-invited Teams (only 2 full decodes).
	memberClaims := &UserClaims{UserID: "member", Username: "member"}
	logOnChangeLast.Delete("crew_team_list|member")
	fullBefore := crewTeamRecordFullDecodes.Load()
	hdrBefore := crewTeamRecordHeaderOnly.Load()
	req := adminRequest(http.MethodGet, "/api/crew-teams", "", memberClaims, nil)
	w := httptest.NewRecorder()
	f.api.listCrewTeams(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("listCrewTeams status=%d body=%s", w.Code, w.Body.String())
	}
	var listed struct {
		Teams   []crewTeam       `json:"teams"`
		Invites []crewTeamInvite `json:"invites"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Teams) != 1 || listed.Teams[0].ProjectID != "list-member" || len(listed.Invites) != 1 || listed.Invites[0].ProjectID != "list-invited" {
		t.Fatalf("unexpected listCrewTeams payload: teams=%d invites=%d", len(listed.Teams), len(listed.Invites))
	}
	if got := crewTeamRecordFullDecodes.Load() - fullBefore; got != 2 {
		t.Fatalf("listCrewTeams full decodes = %d, want 2 (1 member + 1 invite)", got)
	}
	if got := crewTeamRecordHeaderOnly.Load() - hdrBefore; got < 3 {
		t.Fatalf("listCrewTeams header-only skips = %d, want >= 3", got)
	}
	if !strings.Contains(logs.String(), "[CREW_TEAM_LIST] actor=member") || !strings.Contains(logs.String(), "full_decodes=2") {
		t.Fatalf("expected [CREW_TEAM_LIST] log with full_decodes=2, got:\n%s", logs.String())
	}

	// 2. crewTeamAuthorize & crewTeamPeople: 0 full decodes, live instant revocation.
	fullBefore = crewTeamRecordFullDecodes.Load()
	if _, err := crewTeamAuthorize(memberClaims, "list-member", "team/doc.md", false, true); err != nil {
		t.Fatalf("crewTeamAuthorize member failed: %v", err)
	}
	if ppl := crewTeamPeople("list-member"); len(ppl) != 2 {
		t.Fatalf("crewTeamPeople = %v, want 2", ppl)
	}
	if got := crewTeamRecordFullDecodes.Load() - fullBefore; got != 0 {
		t.Fatalf("crewTeamAuthorize + crewTeamPeople full decodes = %d, want 0", got)
	}

	// 3. crewBotAdmits & crewBotTeamChoices: 0 full decodes, 0 I/O when bot.Teams empty.
	fullBefore = crewTeamRecordFullDecodes.Load()
	hdrBefore = crewTeamRecordHeaderOnly.Load()
	rec := projectOwnerRecord{
		ProjectID: "list-other-1",
		OwnerID:   "other",
		Bots: map[string]crewBot{
			"no-teams":   {Teams: nil},
			"with-teams": {Teams: []string{"list-member"}},
		},
	}
	if crewBotAdmits(rec, "no-teams", "member") {
		t.Fatal("expected bot with no teams to deny non-owner")
	}
	if got := crewTeamRecordHeaderOnly.Load() - hdrBefore; got != 0 {
		t.Fatalf("crewBotAdmits with empty Teams read %d headers, want 0", got)
	}
	if !crewBotAdmits(rec, "with-teams", "member") {
		t.Fatal("expected bot with list-member to admit member")
	}
	if choices := crewBotTeamChoices("member"); len(choices) != 1 || choices[0]["team_id"] != "list-member" {
		t.Fatalf("crewBotTeamChoices(member) = %+v, want [list-member]", choices)
	}
	if got := crewTeamRecordFullDecodes.Load() - fullBefore; got != 0 {
		t.Fatalf("crewBotAdmits + crewBotTeamChoices full decodes = %d, want 0", got)
	}

	// 4. crewTeamsOnServer: 0 full decodes.
	fullBefore = crewTeamRecordFullDecodes.Load()
	serverTeams := crewTeamsOnServer()
	if len(serverTeams) < 4 {
		t.Fatalf("crewTeamsOnServer len = %d, want >= 4", len(serverTeams))
	}
	if got := crewTeamRecordFullDecodes.Load() - fullBefore; got != 0 {
		t.Fatalf("crewTeamsOnServer full decodes = %d, want 0", got)
	}

	// 5. terminalCrewMemberships: 0 full decodes, extracts named-term-1, fails closed on corrupt file.
	fullBefore = crewTeamRecordFullDecodes.Load()
	joined, err := terminalCrewMemberships()
	if err != nil {
		t.Fatalf("terminalCrewMemberships: %v", err)
	}
	if joined["named-term-1"] != "list-term" || len(joined) != 1 {
		t.Fatalf("terminalCrewMemberships = %+v, want map[named-term-1:list-term]", joined)
	}
	if got := crewTeamRecordFullDecodes.Load() - fullBefore; got != 0 {
		t.Fatalf("terminalCrewMemberships full decodes = %d, want 0", got)
	}

	// 6. Request-scoped /tab counter stays 1 even while concurrent goroutines decode other Teams.
	ownerClaims := &UserClaims{UserID: "owner", Username: "owner"}
	// Prime once so any fixture default agent is persisted.
	primeReq := adminRequest(http.MethodGet, "/api/crew-teams/list-member/tab", "", ownerClaims, map[string]string{"project": "list-member"})
	primeW := httptest.NewRecorder()
	f.api.handleCrewTeamTab(primeW, primeReq)
	if primeW.Code != http.StatusOK {
		t.Fatalf("prime /tab failed: %d %s", primeW.Code, primeW.Body.String())
	}
	logOnChangeLast.Delete("crew_team_tab_reads|list-member")
	logOffset := len(logs.String())

	stopNoise := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopNoise:
				return
			default:
				_, _ = readCrewTeamRecord("list-other-1")
			}
		}
	}()
	tabReq := adminRequest(http.MethodGet, "/api/crew-teams/list-member/tab", "", ownerClaims, map[string]string{"project": "list-member"})
	tabW := httptest.NewRecorder()
	f.api.handleCrewTeamTab(tabW, tabReq)
	close(stopNoise)
	wg.Wait()
	if tabW.Code != http.StatusOK {
		t.Fatalf("steady /tab failed: %d %s", tabW.Code, tabW.Body.String())
	}
	tabLogs := logs.String()[logOffset:]
	if !strings.Contains(tabLogs, "[CREW_TEAM_TAB] project=list-member event=reads team_decodes=1 registry_writes=0") {
		t.Fatalf("expected isolated request-scoped team_decodes=1 under concurrent noise, got:\n%s", tabLogs)
	}

	// 7. Instant revocation after removing member from team.json.
	updated, err := readCrewTeam("list-member")
	if err != nil {
		t.Fatal(err)
	}
	updated.People = nil
	if err := writeCrewTeamFileAtomic(memberDir, updated); err != nil {
		t.Fatal(err)
	}
	if _, err := crewTeamAuthorize(memberClaims, "list-member", "team/doc.md", false, true); err == nil {
		t.Fatal("removed member was still authorized by crewTeamAuthorize")
	}
	if crewBotAdmits(rec, "with-teams", "member") {
		t.Fatal("removed member was still admitted by crewBotAdmits")
	}

	// 8. Corrupt team.json fails closed in terminalCrewMemberships.
	if err := os.WriteFile(filepath.Join(termDir, "team.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := terminalCrewMemberships(); err == nil {
		t.Fatal("expected terminalCrewMemberships to fail closed on corrupt team.json")
	}
}
