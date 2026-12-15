package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/spf13/cobra"
)

// One People list for an online project (#7981): one role per person, a Member adds and removes Members (as on a Mac),
// only the owner makes or unmakes co-owners, and only the owner and co-owners set a Member's locked files.
func TestOnlineProjectPeopleOneListRoles(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","email":"owner@example.com","products":["work"]},{"id":"ann","username":"ann","email":"ann@example.com","products":["work"]},{"id":"bob","username":"bob","email":"bob@example.com","products":["work"]},{"id":"cara","username":"cara","email":"cara@example.com","products":["work"]}]}`)
	registry := newTestRegistry(t)
	prev := defaultProjectOwnersOverride
	defaultProjectOwnersOverride = registry
	t.Cleanup(func() { defaultProjectOwnersOverride = prev })
	const folder, project = "people-12345678", "people-proj"
	if err := registry.Register(projectOwnerRecord{Product: "work", Folder: folder, OwnerID: "owner", Shared: true, ProjectID: project}); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.AddCoOwner("work", folder, "ann"); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.AddUser("work", folder, "cara"); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{}
	change := func(actor string, in crewPeopleChange) (int, apicontract.CrewPeopleReply) {
		t.Helper()
		in.Confirm = true
		w := httptest.NewRecorder()
		api.changeCrewServerPerson(w, &UserClaims{UserID: actor, Username: actor}, project, in)
		var reply apicontract.CrewPeopleReply
		_ = json.Unmarshal(w.Body.Bytes(), &reply)
		return w.Code, reply
	}
	roles := func(viewer string) map[string]string {
		t.Helper()
		view, ok := crewServerPeopleView(project, viewer)
		if !ok {
			t.Fatalf("%s can't read the list", viewer)
		}
		out := map[string]string{view.Owner.UserID: view.Owner.Role}
		for _, p := range view.People {
			out[p.UserID] = p.Role
		}
		return out
	}
	if got := roles("cara"); got["owner"] != "owner" || got["ann"] != "co_owner" || got["cara"] != "member" || len(got) != 3 {
		t.Fatalf("roles = %v", got)
	}
	if _, ok := crewServerPeopleView(project, "bob"); ok {
		t.Fatal("someone outside the project read its people")
	}
	// A Member adds a Member; a Member can't make anyone a co-owner or set locked files.
	if code, _ := change("cara", crewPeopleChange{Person: "bob", Level: apicontract.CrewPeopleMoveWorks}); code != http.StatusOK || roles("owner")["bob"] != "member" {
		t.Fatalf("a Member could not add a Member: %d", code)
	}
	if code, _ := change("cara", crewPeopleChange{Person: "bob", Level: apicontract.CrewPeopleMoveCoOwner}); code != http.StatusForbidden || roles("owner")["bob"] != "member" {
		t.Fatalf("a Member made a co-owner: %d", code)
	}
	if code, _ := change("cara", crewPeopleChange{Person: "bob", Level: apicontract.CrewPeopleMoveFiles, LockedPaths: []string{"briefs/"}}); code != http.StatusForbidden {
		t.Fatalf("a Member set locked files: %d", code)
	}
	if code, _ := change("cara", crewPeopleChange{Person: "ann", Level: apicontract.CrewPeopleMoveNone}); code != http.StatusForbidden || roles("owner")["ann"] != "co_owner" {
		t.Fatalf("a Member removed a co-owner: %d", code)
	}
	// The owner makes a Member a co-owner and a co-owner a member again; nothing else moves.
	if code, _ := change("owner", crewPeopleChange{Person: "cara", Level: apicontract.CrewPeopleMoveCoOwner}); code != http.StatusOK {
		t.Fatalf("make co-owner: %d", code)
	}
	if code, _ := change("owner", crewPeopleChange{Person: "ann", Level: apicontract.CrewPeopleMoveMember}); code != http.StatusOK {
		t.Fatalf("make member: %d", code)
	}
	if got := roles("owner"); got["cara"] != "co_owner" || got["ann"] != "member" || got["bob"] != "member" {
		t.Fatalf("roles after the owner's changes = %v", got)
	}
	// A Member removes a Member, and anyone leaves.
	if code, _ := change("ann", crewPeopleChange{Person: "bob", Level: apicontract.CrewPeopleMoveNone}); code != http.StatusOK || roles("owner")["bob"] != "" {
		t.Fatalf("a Member could not remove a Member: %d", code)
	}
	if code, reply := change("cara", crewPeopleChange{Person: "cara", Level: apicontract.CrewPeopleMoveNone}); code != http.StatusOK || reply.View != nil || roles("owner")["cara"] != "" {
		t.Fatalf("a co-owner could not leave: %d", code)
	}
}

// companyTeamsTestProject is an online project owned by "owner", with the company_teams flag's ring set.
func companyTeamsTestProject(t *testing.T, ring string) (api *StreamingAPI, project, root string) {
	t.Helper()
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_INSTALL_RING", ring)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","email":"owner@example.com","products":["work"]},{"id":"bob","username":"bob","email":"bob@example.com","products":["work"]},{"id":"cara","username":"cara","email":"cara@example.com","products":["work"]},{"id":"ada","username":"ada","email":"ada@example.com","role":"admin","products":["work"]}]}`)
	registry := newTestRegistry(t)
	prev := defaultProjectOwnersOverride
	defaultProjectOwnersOverride = registry
	t.Cleanup(func() { defaultProjectOwnersOverride = prev })
	const folder = "teams-12345678"
	project = "teams-proj"
	if err := registry.Register(projectOwnerRecord{Product: "work", Folder: folder, OwnerID: "owner", Shared: true, ProjectID: project}); err != nil {
		t.Fatal(err)
	}
	return &StreamingAPI{}, project, crewProjectRootByID(project)
}

func companyTeamLink(t *testing.T, api *StreamingAPI, project, team string, level apicontract.CrewPeopleMoveLevel) int {
	t.Helper()
	w := httptest.NewRecorder()
	api.changeCrewServerPerson(w, &UserClaims{UserID: "owner", Username: "owner"}, project, crewPeopleChange{Level: level, Team: team, Confirm: true})
	return w.Code
}

// #8127: everyone in a company Team that is in an online project's People is a Member there, read live from the Team:
// removed from the Team, they lose the project unless they were also added directly. Phase 2b: the project's Team
// features (Team chats, the Team agents' audience, the shared folder) read that People too, not team.json, so they
// follow the same add and removal.
func TestCompanyTeamMembersWorkInItsProjectsWhileInTheTeam(t *testing.T) {
	api, project, root := companyTeamsTestProject(t, "test")
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	created, refusal := api.companyTeamsDo(owner, "create", "", "Engineering", "")
	if refusal != nil || created.Team == nil {
		t.Fatalf("create: %+v", refusal)
	}
	team := created.Team.ID
	for _, person := range []string{"bob", "cara"} {
		if _, refusal := api.companyTeamsDo(&UserClaims{UserID: "cara", Username: "cara"}, "add_person", team, "", person); refusal != nil {
			t.Fatalf("a company member could not add %s: %+v", person, refusal)
		}
	}
	if code := companyTeamLink(t, api, project, team, apicontract.CrewPeopleMoveTeamAdd); code != http.StatusOK {
		t.Fatalf("team_add: %d", code)
	}
	if _, err := defaultProjectOwners().AddUser("work", "teams-12345678", "cara"); err != nil {
		t.Fatal(err)
	}
	inProject := func(id string) bool {
		_, ok := crewServerPeopleView(project, id)
		return ok && crewIsCoOwner(root, id) && crewSharedWithTeamSet(root, id, buildCrewCallerTeamProjectSet(id))
	}
	// The project's Team record as the migration leaves it: switched on, with no people of its own.
	if err := writeCrewTeam(crewTeam{ProjectID: project, OwnerID: "owner", On: true, People: []crewTeamPerson{}, Folder: crewTeamFolder{ID: "f1", Folders: []string{"team"}}}); err != nil {
		t.Fatal(err)
	}
	inTeam := func(id string) bool {
		tr, err := readCrewTeam(project)
		listed := slices.ContainsFunc(tr.peopleRows(), func(p crewTeamPerson) bool { return p.UserID == id })
		return err == nil && tr.member(id) && tr.edits(id) && tr.seesAgent(id, "owner", "chat-a") && crewTeamAgentsVisible(tr, id) && listed
	}
	if !inTeam("bob") || !inTeam("cara") {
		t.Fatal("a company Team member of an online project has no Team chats or Team agents")
	}
	view, _ := crewServerPeopleView(project, "owner")
	bobRow := false
	for _, p := range view.People {
		// The Team panel tags a Team-added person with the Team's name (#8127); someone added directly has no tag.
		bobRow = bobRow || p.UserID == "bob" && p.Role == crewPeopleRoleMember && p.ViaTeam == team && slices.Equal(p.ViaTeams, []string{"Engineering"})
		if p.UserID == "cara" && len(p.ViaTeams) > 0 {
			t.Fatalf("someone added directly carries Team tags: %+v", p)
		}
	}
	// The panel is titled with the project where company Teams are on, and stays "Team · <name>" with the flag off.
	panelHeader := func() string {
		tr, _ := readCrewTeam(project)
		return crewTeamPanelFor(context.Background(), tr, "owner", &crewTeamTabReply{PanelKind: "online_team"}, nil).Header
	}
	if got := panelHeader(); got == "" {
		t.Fatal("company Teams on: the Team panel has no project header")
	}
	t.Setenv("AGENTWORKS_INSTALL_RING", "")
	if got := panelHeader(); got != "" {
		t.Fatalf("company Teams off: the Team panel header changed to %q", got)
	}
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	if !bobRow || !inProject("bob") || !crewIsProjectUser(root, "bob") || crewServerProjectBuilder(project, "bob") {
		t.Fatalf("a Team member is not a Member via the Team: rows=%+v", view.People)
	}
	// Organization › Teams lists the projects a Team works on; the server says whether this viewer may open each.
	worksOn := func(viewer string) []companyTeamProjectView {
		t.Helper()
		for _, row := range companyTeamsListView(&UserClaims{UserID: viewer, Username: viewer}).Teams {
			if row.ID == team {
				return row.Projects
			}
		}
		return nil
	}
	if got := worksOn("bob"); len(got) != 1 || got[0].ID != project || got[0].Name == "" || !got[0].CanOpen {
		t.Fatalf("the Team's projects for a member = %+v, want the linked project, openable", got)
	}
	// Phase 3, "catch me up on Engineering" in chat: the digest covers only the Team's projects the caller works in,
	// never another Team's project they aren't in; someone not in the Team gets a plain refusal, not a digest.
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "other-12345678", OwnerID: "owner", Shared: true, ProjectID: "other-proj"}); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeam(crewTeam{ProjectID: "other-proj", Name: "other-proj", OwnerID: "owner", On: true, People: []crewTeamPerson{}}); err != nil {
		t.Fatal(err)
	}
	qa, refusal := api.companyTeamsDo(owner, "create", "", "QA", "")
	if refusal != nil || qa.Team == nil {
		t.Fatalf("create QA: %+v", refusal)
	}
	if code := companyTeamLink(t, api, "other-proj", qa.Team.ID, apicontract.CrewPeopleMoveTeamAdd); code != http.StatusOK {
		t.Fatalf("team_add QA: %d", code)
	}
	catchUp := func(viewer string) (companyTeamCatchUpReply, *companyTeamsRefusal) {
		t.Helper()
		out, refusal := api.companyTeamsTool(context.Background(), &UserClaims{UserID: viewer, Username: viewer}, "company_team_catch_up", map[string]any{"team": "engineering", "period": "week"})
		digest, _ := out.(companyTeamCatchUpReply)
		return digest, refusal
	}
	if digest, refusal := catchUp("bob"); refusal != nil || digest.Team != "Engineering" || digest.Total != 1 || len(digest.Projects) != 1 || digest.Projects[0].Project != worksOn("bob")[0].Name {
		t.Fatalf("a member's catch up on Engineering = %+v (refusal %+v), want only the Team's own project", digest, refusal)
	}
	if _, refusal := catchUp("ada"); refusal == nil || refusal.code != "not_in_team" {
		t.Fatalf("catch up for someone not in the Team: %+v, want the not_in_team refusal", refusal)
	}
	for _, person := range []string{"bob", "cara"} {
		if _, refusal := api.companyTeamsDo(owner, "remove_person", team, "", person); refusal != nil {
			t.Fatalf("remove %s: %+v", person, refusal)
		}
	}
	if inProject("bob") || crewIsProjectUser(root, "bob") {
		t.Fatal("someone taken off the Team still works in its project")
	}
	if inTeam("bob") {
		t.Fatal("someone taken off the Team still reads its project's Team chats")
	}
	if got := worksOn("bob"); len(got) != 1 || got[0].CanOpen {
		t.Fatalf("someone taken off the Team may still open its project from Organization › Teams: %+v", got)
	}
	if !inProject("cara") || !inTeam("cara") {
		t.Fatal("someone added directly lost the project when taken off the Team")
	}
	// Organization › Teams' "Not in a Team" row: an admin gets who is in no Team (bob, now off the Team); someone who
	// isn't an admin gets neither the people nor their count.
	admin := companyTeamsListView(&UserClaims{UserID: "ada", Username: "ada"})
	bobIn, ownerIn := false, false
	for _, p := range admin.Unassigned {
		bobIn = bobIn || p.UserID == "bob" && p.Email == "bob@example.com"
		ownerIn = ownerIn || p.UserID == "owner"
	}
	if !bobIn || ownerIn || admin.UnassignedPeople == nil || *admin.UnassignedPeople != len(admin.Unassigned) {
		t.Fatalf("admin's people in no Team = %+v (count %v), want bob and not the Team's owner", admin.Unassigned, admin.UnassignedPeople)
	}
	if member := companyTeamsListView(&UserClaims{UserID: "bob", Username: "bob"}); member.Unassigned != nil || member.UnassignedPeople != nil {
		t.Fatalf("someone who isn't an admin got the people in no Team: %+v (count %v)", member.Unassigned, member.UnassignedPeople)
	}
}

// #8127: with the company_teams flag off (a customer installation), company Teams are refused and a saved link grants
// nothing.
func TestCompanyTeamsRefusedWhileTheFlagIsOff(t *testing.T) {
	api, project, root := companyTeamsTestProject(t, "test")
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	created, refusal := api.companyTeamsDo(owner, "create", "", "Engineering", "")
	if refusal != nil {
		t.Fatalf("create: %+v", refusal)
	}
	_, _ = api.companyTeamsDo(owner, "add_person", created.Team.ID, "", "bob")
	if code := companyTeamLink(t, api, project, created.Team.ID, apicontract.CrewPeopleMoveTeamAdd); code != http.StatusOK {
		t.Fatalf("team_add: %d", code)
	}
	// With the flag off the project's Team still reads team.json: its own person is in, the company Team's is not.
	if err := writeCrewTeam(crewTeam{ProjectID: project, OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "cara"}}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTWORKS_INSTALL_RING", "")
	if tr, err := readCrewTeam(project); err != nil || !tr.member("cara") || tr.member("bob") {
		t.Fatalf("flag off: the Team did not read team.json (err=%v)", err)
	}
	if _, refusal := api.companyTeamsDo(owner, "create", "", "QA", ""); refusal == nil || refusal.code != "feature_off" {
		t.Fatalf("create with the flag off: %+v", refusal)
	}
	if _, refusal := api.companyTeamsTool(context.Background(), owner, "company_team_catch_up", map[string]any{"team": "Engineering"}); refusal == nil || refusal.code != "feature_off" {
		t.Fatalf("catch up with the flag off: %+v", refusal)
	}
	if code := companyTeamLink(t, api, project, created.Team.ID, apicontract.CrewPeopleMoveTeamRemove); code != http.StatusNotFound {
		t.Fatalf("team_remove with the flag off: %d", code)
	}
	if crewIsCoOwner(root, "bob") {
		t.Fatal("a company Team granted a project with the flag off")
	}
}

// #8127 (owner, 15 Dec): where company Teams are on, the Teams overview is for admins. Someone who isn't an admin is
// refused the board and its Team details; the plain read (top bar, phone home) still lists their own Teams, only the
// projects whose People include them, without the board (owner, 15 Dec 09:19); an admin gets the board; with the flag
// off everyone does, as before.
func TestCompanyTeamsOverviewIsForAdmins(t *testing.T) {
	api, project, _ := companyTeamsTestProject(t, "test")
	// bob works in the project; a second project he isn't in must stay out of his list.
	if _, err := defaultProjectOwners().AddUser("work", "teams-12345678", "bob"); err != nil {
		t.Fatal(err)
	}
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "other-12345678", OwnerID: "owner", Shared: true, ProjectID: "other-proj"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{project, "other-proj"} {
		if err := writeCrewTeam(crewTeam{ProjectID: id, Name: id, OwnerID: "owner", On: true, People: []crewTeamPerson{}}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(handler http.HandlerFunc, user, path string) (int, crewTeamMonitorReply) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
		handler(w, mux.SetURLVars(r, map[string]string{"project": project}))
		var out crewTeamMonitorReply
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	board := "/api/crew-team-monitor?board=1&company=0"
	if code, _ := read(api.handleCrewTeamMonitor, "bob", board); code != http.StatusForbidden {
		t.Fatalf("board for someone who isn't an admin: %d, want 403", code)
	}
	if code, _ := read(api.handleCrewTeamOverview, "bob", "/api/crew-teams/"+project+"/overview"); code != http.StatusForbidden {
		t.Fatalf("Team details for someone who isn't an admin: %d, want 403", code)
	}
	code, out := read(api.handleCrewTeamMonitor, "bob", "/api/crew-team-monitor")
	if code != http.StatusOK || out.Overview || len(out.People) != 0 || out.Summary != "" {
		t.Fatalf("plain read for someone who isn't an admin: %d overview=%t people=%d summary=%q, want 200 without the board", code, out.Overview, len(out.People), out.Summary)
	}
	if len(out.Connections) != 1 || out.Connections[0].HasCompany || len(out.Connections[0].Company) != 0 {
		t.Fatalf("Organization rows reached someone who isn't an admin: %+v", out.Connections)
	}
	if teams := out.Connections[0].Teams; len(teams) != 1 || teams[0].ProjectID != project || teams[0].Overview != nil {
		t.Fatalf("own Teams list for someone who isn't an admin: %+v, want only %s without its board lines", teams, project)
	}
	if companyTeamsListView(&UserClaims{UserID: "bob", Username: "bob"}).Overview || !companyTeamsListView(&UserClaims{UserID: "ada", Username: "ada"}).Overview {
		t.Fatal("the Teams view should offer the Overview tab to admins only")
	}
	if code, out := read(api.handleCrewTeamMonitor, "ada", board); code != http.StatusOK || !out.Overview {
		t.Fatalf("board for an admin: %d overview=%t", code, out.Overview)
	}
	t.Setenv("AGENTWORKS_INSTALL_RING", "")
	if code, out := read(api.handleCrewTeamMonitor, "bob", board); code != http.StatusOK || !out.Overview {
		t.Fatalf("board with the flag off: %d overview=%t, want it for everyone", code, out.Overview)
	}
}

// #8127 (owner, 14 Dec: Teams are set when a user is added): add-user --teams makes a missing Team with the new person
// in it and adds them to one that exists; where company Teams are off it refuses --teams and makes no account.
func TestAddUserTeamsMakesMissingTeamWithThePerson(t *testing.T) {
	companyTeamsTestProject(t, "test")
	addUser := func(args ...string) (string, error) {
		t.Helper()
		c := &cobra.Command{}
		addUserFlags(c)
		if err := c.ParseFlags(args); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		c.SetOut(&out)
		err := runAddUser(c, nil)
		var got struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(out.Bytes(), &got)
		return got.ID, err
	}
	members := func(name string) []string {
		t.Helper()
		teams, err := readCompanyTeams()
		if err != nil {
			t.Fatal(err)
		}
		for _, team := range teams {
			if strings.EqualFold(team.Name, name) {
				return team.Members
			}
		}
		return nil
	}
	dev, err := addUser("--email", "dev@example.com", "--teams", "Engineering, QA")
	if err != nil || dev == "" {
		t.Fatalf("add-user --teams: id=%q err=%v", dev, err)
	}
	if got := members("Engineering"); len(got) != 1 || got[0] != dev {
		t.Fatalf("Engineering = %v, want only the new person", got)
	}
	if got := members("QA"); len(got) != 1 || got[0] != dev {
		t.Fatalf("QA = %v, want only the new person", got)
	}
	qa, err := addUser("--email", "qa@example.com", "--teams", "engineering")
	if err != nil {
		t.Fatal(err)
	}
	if got := members("Engineering"); len(got) != 2 || got[1] != qa {
		t.Fatalf("an existing Team got a second Team or lost a person: %v", got)
	}
	t.Setenv("AGENTWORKS_INSTALL_RING", "")
	if _, err := addUser("--email", "ops@example.com", "--teams", "Ops"); err == nil {
		t.Fatal("--teams was accepted with company Teams off")
	}
	if dir, _ := readUserDirectoryFile(); dir.byEmail("ops@example.com") != nil {
		t.Fatal("a refused --teams still made the account")
	}
}

// #8127 Phase 4 (owner, 14 Dec: "Mac projects without sync"): a Mac project's People are its team.json people (direct)
// plus its company Teams. There is no Start Team: adding the first person makes the Team record, switched on, with them
// in at once. A company Team member works there while in the Team and loses it when taken off, unless added directly.
// With the flag off the Mac project reads team.json alone and an added person is invited, as before; once the flag is
// on, that old invite is a direct Person with nothing to accept (decided 15 Dec).
func TestCompanyTeamsReachMacProjects(t *testing.T) {
	api, _, _ := companyTeamsTestProject(t, "test")
	const folder, mac = "mac-12345678", "mac-proj"
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: folder, OwnerID: "owner", Shared: true, ProjectID: mac}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync(mac, crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: "owner-pair", PeerProjectID: "owner-mac"}); err != nil {
		t.Fatal(err)
	}
	root := crewProjectRootByID(mac)
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	request := func(actor string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+mac+"/people", nil)
		r.Header.Set(crewMacPairHeader, "owner-pair") // the owner's own Mac
		return r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: actor, Username: actor}))
	}
	change := func(actor string, in crewPeopleChange) int {
		t.Helper()
		in.Confirm = true
		w := httptest.NewRecorder()
		api.changeCrewPerson(w, request(actor), &UserClaims{UserID: actor, Username: actor}, mac, in)
		return w.Code
	}
	team := func() crewTeam {
		t.Helper()
		tr, err := readCrewTeam(mac)
		if err != nil {
			t.Fatal(err)
		}
		return tr
	}
	works := func(id string) bool { return team().member(id) && crewIsCoOwner(root, id) }
	// A bare Start Team is refused plainly; adding the first person shares the project.
	w := httptest.NewRecorder()
	api.putCrewTeam(w, request("owner"), mac, crewTeam{On: true, People: []crewTeamPerson{}})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "add_people_to_share") {
		t.Fatalf("Start Team with company Teams on: %d %s, want the add-people refusal", w.Code, w.Body.String())
	}
	if code := change("owner", crewPeopleChange{Person: "cara", Level: apicontract.CrewPeopleMoveWorks}); code != http.StatusOK {
		t.Fatalf("adding the first person: %d", code)
	}
	if tr := team(); !tr.On || len(tr.People) != 1 || tr.People[0].Invited || !works("cara") {
		t.Fatalf("the first person did not make a switched-on Team with them in at once: %+v", tr)
	}
	created, refusal := api.companyTeamsDo(owner, "create", "", "Engineering", "")
	if refusal != nil || created.Team == nil {
		t.Fatalf("create: %+v", refusal)
	}
	engineering := created.Team.ID
	for _, person := range []string{"bob", "cara"} {
		if _, refusal := api.companyTeamsDo(owner, "add_person", engineering, "", person); refusal != nil {
			t.Fatalf("add %s: %+v", person, refusal)
		}
	}
	if works("bob") {
		t.Fatal("a company Team member reached a Mac project the Team isn't in")
	}
	if code := change("owner", crewPeopleChange{Level: apicontract.CrewPeopleMoveTeamAdd, Team: engineering}); code != http.StatusOK {
		t.Fatalf("team_add on a Mac project: %d", code)
	}
	if !works("bob") || !slices.ContainsFunc(team().peopleRows(), func(p crewTeamPerson) bool { return p.UserID == "bob" && !p.Invited }) {
		t.Fatal("a company Team member has no place in the Mac project the Team is in")
	}
	view := api.crewPeopleViewFor(owner, team())
	tagged := slices.ContainsFunc(view.People, func(p crewPeoplePerson) bool {
		return p.UserID == "bob" && slices.Equal(p.ViaTeams, []string{"Engineering"})
	})
	if !tagged || len(view.Teams) != 1 || !view.Teams[0].Company || slices.ContainsFunc(view.People, func(p crewPeoplePerson) bool { return p.UserID == "cara" && len(p.ViaTeams) > 0 }) {
		t.Fatalf("Mac People list = %+v teams=%+v, want bob tagged Engineering and cara direct", view.People, view.Teams)
	}
	if code := change("owner", crewPeopleChange{Person: "bob", Level: apicontract.CrewPeopleMoveNone}); code != http.StatusConflict || !works("bob") {
		t.Fatalf("removing someone who is here only through a Team: %d, want the via_team refusal", code)
	}
	for _, person := range []string{"bob", "cara"} {
		if _, refusal := api.companyTeamsDo(owner, "remove_person", engineering, "", person); refusal != nil {
			t.Fatalf("remove %s: %+v", person, refusal)
		}
	}
	if works("bob") {
		t.Fatal("someone taken off the Team still works in its Mac project")
	}
	if !works("cara") {
		t.Fatal("someone added directly lost the Mac project when taken off the Team")
	}
	// Flag off: team.json alone, and an added person is invited until they accept.
	if _, refusal := api.companyTeamsDo(owner, "add_person", engineering, "", "bob"); refusal != nil {
		t.Fatalf("add bob again: %+v", refusal)
	}
	t.Setenv("AGENTWORKS_INSTALL_RING", "")
	if works("bob") || !works("cara") {
		t.Fatal("flag off: a Mac project did not read team.json alone")
	}
	if code := change("owner", crewPeopleChange{Person: "ada", Level: apicontract.CrewPeopleMoveWorks}); code != http.StatusOK {
		t.Fatalf("flag off: adding a person: %d", code)
	}
	if at := slices.IndexFunc(team().People, func(p crewTeamPerson) bool { return p.UserID == "ada" }); at < 0 || !team().People[at].Invited || works("ada") || !team().invited("ada") {
		t.Fatal("flag off: an added person was not an invite")
	}
	// Flag on again: ada's invite from before it is a direct Person, in without accepting.
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	if !works("ada") || team().invited("ada") {
		t.Fatal("an old invite on a Mac project still waits to be accepted with company Teams on")
	}
	if view := api.crewPeopleViewFor(owner, team()); slices.ContainsFunc(view.People, func(p crewPeoplePerson) bool { return p.UserID == "ada" && p.Invited }) {
		t.Fatalf("the People list still shows ada as invited: %+v", view.People)
	}
}
