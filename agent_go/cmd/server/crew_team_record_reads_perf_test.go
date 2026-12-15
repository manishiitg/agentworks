package server

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
)

// #7004: crewTeamMonitorFor and crewTeamReachAndOwnProjectRows must decode
// team.json headers live (no auth cache), skip full Agents-map decodes for
// non-admitted Teams, and revoke access on the very next request when a member
// is removed.
func TestCrewTeamHeaderFirstScanParityAndInstantRevocation(t *testing.T) {
	logs := captureLogs(t)
	stateRoot := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")

	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","can_create":true,"products":["work"]},
		{"id":"member","username":"member","can_create":true,"products":["work"]},
		{"id":"other","username":"other","can_create":true,"products":["work"]}
	]}`)

	makeAgents := func(owner string, n int) map[string]crewTeamRegisteredAgent {
		m := make(map[string]crewTeamRegisteredAgent, n)
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("team-agent-%s-%02d", owner, i)
			m[id] = crewTeamRegisteredAgent{
				ID:      id,
				OwnerID: owner,
				Tab:     fmt.Sprintf("tab-%02d", i),
				ChatKey: fmt.Sprintf("chat-%s-%02d", owner, i),
				Name:    fmt.Sprintf("Agent %02d", i),
				Purpose: strings.Repeat("purpose ", 20),
				Place:   "server",
				InTeam:  true,
			}
		}
		return m
	}

	writeFixtureTeam := func(team crewTeam) {
		t.Helper()
		team.RegistryVersion = 1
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
	}

	registerTeam := func(project, owner string, on bool, people []crewTeamPerson, agents map[string]crewTeamRegisteredAgent) {
		t.Helper()
		if err := defaultProjectOwners().Register(projectOwnerRecord{
			Product:   "work",
			Folder:    project,
			OwnerID:   owner,
			ProjectID: project,
		}); err != nil {
			t.Fatal(err)
		}
		writeFixtureTeam(crewTeam{
			ProjectID: project,
			OwnerID:   owner,
			On:        on,
			People:    people,
			Agents:    agents,
		})
	}

	// 2 active Teams admitting member.
	registerTeam("team-admit-1", "owner", true, []crewTeamPerson{{UserID: "member"}}, makeAgents("owner", 2))
	registerTeam("team-admit-2", "owner", true, []crewTeamPerson{{UserID: "member"}}, makeAgents("owner", 2))
	// 5 active Teams NOT admitting member (each carrying 30 agents).
	for i := 0; i < 5; i++ {
		registerTeam(fmt.Sprintf("team-other-%d", i), "other", true, nil, makeAgents("other", 30))
	}
	// 2 turned-off Teams where member is listed (must not admit).
	registerTeam("team-off-1", "owner", false, []crewTeamPerson{{UserID: "member"}}, makeAgents("owner", 30))
	registerTeam("team-off-2", "owner", false, []crewTeamPerson{{UserID: "member"}}, makeAgents("owner", 30))

	for _, project := range []string{"team-admit-1", "team-admit-2", "team-off-1", "team-off-2"} {
		shareCrewUsersForTest(t, "Crew/"+project, "member")
	}

	// 1. crewTeamMonitorFor: full-decodes ONLY the 2 admitted Teams, skips 7 via header.
	fullBefore := crewTeamRecordFullDecodes.Load()
	hdrBefore := crewTeamRecordHeaderOnly.Load()
	views, err := crewTeamMonitorFor(context.Background(), "member", "day")
	if err != nil {
		t.Fatalf("crewTeamMonitorFor: %v", err)
	}
	fullDelta := crewTeamRecordFullDecodes.Load() - fullBefore
	hdrDelta := crewTeamRecordHeaderOnly.Load() - hdrBefore
	if len(views) != 2 {
		t.Fatalf("expected 2 admitted monitor Teams, got %d", len(views))
	}
	if fullDelta != 2 {
		t.Fatalf("expected exactly 2 full decodes in crewTeamMonitorFor (out of 9 dirs), got %d", fullDelta)
	}
	if hdrDelta != 7 {
		t.Fatalf("expected 7 header-only skips in crewTeamMonitorFor, got %d", hdrDelta)
	}

	// 2. crewTeamReachAndOwnProjectRows: full-decodes ONLY the 2 admitted Teams, skips 7 via header.
	fullBefore = crewTeamRecordFullDecodes.Load()
	hdrBefore = crewTeamRecordHeaderOnly.Load()
	_, _ = crewTeamReachAndOwnProjectRows(context.Background(), "member", nil)
	fullDelta = crewTeamRecordFullDecodes.Load() - fullBefore
	hdrDelta = crewTeamRecordHeaderOnly.Load() - hdrBefore
	if fullDelta != 2 || hdrDelta != 7 {
		t.Fatalf("crewTeamReachAndOwnProjectRows decodes=%d header_skips=%d, want 2 and 7", fullDelta, hdrDelta)
	}

	// 3. Instant revocation (zero auth cache): removing member takes effect on the very next request.
	stopCrewUsersForTest(t, "Crew/team-admit-2")
	writeFixtureTeam(crewTeam{
		ProjectID: "team-admit-2",
		OwnerID:   "owner",
		On:        true,
		People:    nil, // member removed!
		Agents:    makeAgents("owner", 2),
	})
	fullBefore = crewTeamRecordFullDecodes.Load()
	hdrBefore = crewTeamRecordHeaderOnly.Load()
	viewsAfter, err := crewTeamMonitorFor(context.Background(), "member", "day")
	if err != nil {
		t.Fatalf("crewTeamMonitorFor after removal: %v", err)
	}
	if len(viewsAfter) != 1 || viewsAfter[0].ProjectID != "team-admit-1" {
		t.Fatalf("expected immediate revocation of team-admit-2, got %+v", viewsAfter)
	}
	if gotFull, gotHdr := crewTeamRecordFullDecodes.Load()-fullBefore, crewTeamRecordHeaderOnly.Load()-hdrBefore; gotFull != 1 || gotHdr != 8 {
		t.Fatalf("monitor after revocation decodes=%d header_skips=%d, want 1 and 8", gotFull, gotHdr)
	}
	fullBefore = crewTeamRecordFullDecodes.Load()
	hdrBefore = crewTeamRecordHeaderOnly.Load()
	_, _ = crewTeamReachAndOwnProjectRows(context.Background(), "member", nil)
	if gotFull, gotHdr := crewTeamRecordFullDecodes.Load()-fullBefore, crewTeamRecordHeaderOnly.Load()-hdrBefore; gotFull != 1 || gotHdr != 8 {
		t.Fatalf("reach_scan after revocation decodes=%d header_skips=%d, want 1 and 8", gotFull, gotHdr)
	}

	if !strings.Contains(logs.String(), "[CREW_TEAM_READ] caller=monitor") || !strings.Contains(logs.String(), "[CREW_TEAM_READ] caller=reach_scan") {
		t.Fatalf("expected [CREW_TEAM_READ] logs for monitor and reach_scan, got:\n%s", logs.String())
	}
}

// #7004: writeCrewTeamFileAtomic must immediately evict crewTeamParsed so
// updates within the same filesystem mtime tick and byte length are never stale.
func TestCrewTeamParsedEvictedImmediatelyOnWrite(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	project := "evict-same-tick"
	dir, err := crewTeamDir(project)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "team.json")
	fixedTime := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	t1 := crewTeam{RegistryVersion: 1, ProjectID: project, OwnerID: "owner", Name: "Alpha", On: true}
	if err := writeCrewTeamFileAtomic(dir, t1); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, fixedTime, fixedTime); err != nil {
		t.Fatal(err)
	}
	got1, ok := readCrewTeamRecordUnchanged(path, project)
	if !ok || got1.Name != "Alpha" {
		t.Fatalf("initial read failed: ok=%t name=%q", ok, got1.Name)
	}

	// Same byte length ("Alpha" -> "Bravo") AND restore identical mtime tick after atomic write:
	// without write-path eviction, readCrewTeamRecordUnchanged would return stale "Alpha".
	t2 := crewTeam{RegistryVersion: 1, ProjectID: project, OwnerID: "owner", Name: "Bravo", On: true}
	if err := writeCrewTeamFileAtomic(dir, t2); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, fixedTime, fixedTime); err != nil {
		t.Fatal(err)
	}
	got2, ok := readCrewTeamRecordUnchanged(path, project)
	if !ok || got2.Name != "Bravo" {
		t.Fatalf("expected evicted crewTeamParsed to read fresh Bravo, got ok=%t name=%q", ok, got2.Name)
	}
}

// #7004: auth + handler share one live team.json read (no duplicate decode per
// request) in handleCrewTeamHistory (clashes/events) and handleCrewOfflineAppStatus.
func TestCrewTeamAuthAndHandlerSingleRead(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")

	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","can_create":true,"products":["work"]}
	]}`)

	project := "single-read-team"
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:   "work",
		Folder:    project,
		OwnerID:   "owner",
		ProjectID: project,
	}); err != nil {
		t.Fatal(err)
	}
	teamDir, err := crewTeamDir(project)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(teamDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeamFileAtomic(teamDir, crewTeam{
		RegistryVersion: 1,
		ProjectID:       project,
		OwnerID:         "owner",
		On:              true,
		Folder:          crewTeamFolder{ID: "f1", Folders: []string{"team"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-1": {ID: "team-agent-1", OwnerID: "owner", Tab: "main", ChatKey: "s1", InTeam: false},
		},
	}); err != nil {
		t.Fatal(err)
	}

	api := &StreamingAPI{}

	// 1. GET /api/crew-teams/{project}/clashes: exactly 1 live team.json read (down from 2).
	fullBefore := crewTeamRecordFullDecodes.Load()
	req := httptest.NewRequest(http.MethodGet, "/api/crew-teams/"+project+"/clashes", nil)
	req = mux.SetURLVars(req, map[string]string{"project": project, "op": "clashes"})
	req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"}))
	rec := httptest.NewRecorder()
	api.handleCrewTeamHistory(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET clashes status=%d body=%s", rec.Code, rec.Body.String())
	}
	if delta := crewTeamRecordFullDecodes.Load() - fullBefore; delta > 1 {
		t.Fatalf("expected at most 1 team.json full decode in handleCrewTeamHistory(clashes) (the header read may need none), got %d", delta)
	}

	// 2. POST /api/crew-teams/{project}/offline-copy-status: exactly 1 live team.json read (down from 2).
	fullBefore = crewTeamRecordFullDecodes.Load()
	body := bytes.NewBufferString(`{"provider":"agentworks","session":"s1","attachment":"conversation-1","source_tab":"main"}`)
	req2 := httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+project+"/offline-copy-status", body)
	req2 = mux.SetURLVars(req2, map[string]string{"project": project})
	req2 = req2.WithContext(context.WithValue(req2.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"}))
	rec2 := httptest.NewRecorder()
	api.handleCrewOfflineAppStatus(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("POST offline-copy-status status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	if delta := crewTeamRecordFullDecodes.Load() - fullBefore; delta > 1 {
		t.Fatalf("expected exactly 1 team.json full decode in handleCrewOfflineAppStatus, got %d", delta)
	}
}
