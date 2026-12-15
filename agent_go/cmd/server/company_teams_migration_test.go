package server

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// #8127 migration rules 1 and 2 (owner, 14 Dec): a Team used by more than its own project becomes a company Team in
// each of those projects; a single-project Team's people (invites included) become that project's direct Members; an
// off Team is left alone, and so is a Mac project's Team (mac_kept, Phase 4: its people already are its People) except
// that its old invites join (decided 15 Dec: they are direct People, as rule 2's invites). Nobody loses a project, and
// apply's own check and verify find nothing else changed.
func TestCompanyTeamsMigrationKeepsEveryonesProjects(t *testing.T) {
	state := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	users := `{"users":[`
	for i, id := range []string{"owner", "bob", "cara", "dan", "eve"} {
		if i > 0 {
			users += ","
		}
		users += `{"id":"` + id + `","username":"` + id + `","email":"` + id + `@example.com","products":["work"]}`
	}
	withMemoryUserDirectory(t, users+`]}`)
	registry := newTestRegistry(t)
	prev := defaultProjectOwnersOverride
	defaultProjectOwnersOverride = registry
	t.Cleanup(func() { defaultProjectOwnersOverride = prev })
	for _, p := range []struct{ id, folder, owner string }{{"p-home1", "home1-11111111", "owner"}, {"p-used", "used-22222222", "eve"}, {"p-home2", "home2-33333333", "owner"}, {"p-mac", "mac-44444444", "owner"}} {
		if err := registry.Register(projectOwnerRecord{Product: "work", Folder: p.folder, OwnerID: p.owner, Shared: true, ProjectID: p.id}); err != nil {
			t.Fatal(err)
		}
	}
	writeTeam := func(project, body string) {
		t.Helper()
		dir := filepath.Join(state, "team-folders", project)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "team.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Rule 1: used by p-used too. Rule 2: only its own project. Rule 3: switched off.
	writeTeam("p-home1", `{"registry_version":1,"project_id":"p-home1","name":"Engineering","owner_id":"owner","on":true,"people":[{"user_id":"bob"},{"user_id":"dan","invited":true}],"projects":[{"project_id":"p-used"}],"repos":["github.com/example/app"],"revision":3,"can_manage":false,"folder_access":false}`)
	writeTeam("p-home2", `{"registry_version":1,"project_id":"p-home2","name":"Design","owner_id":"owner","on":true,"people":[{"user_id":"cara"},{"user_id":"dan","invited":true}],"projects":[],"revision":1,"can_manage":false,"folder_access":false}`)
	// mac_kept (Phase 4): a Mac project's Team; its team.json people already are its People, and dan's old invite joins.
	if err := crewroot.WriteSync("p-mac", crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: "mac-pair", PeerProjectID: "owner-mac"}); err != nil {
		t.Fatal(err)
	}
	writeTeam("p-mac", `{"registry_version":1,"project_id":"p-mac","name":"Mac work","owner_id":"owner","on":true,"people":[{"user_id":"eve"},{"user_id":"dan","invited":true}],"projects":[],"revision":2,"can_manage":false,"folder_access":false}`)
	writeTeam("p-off", `{"registry_version":1,"project_id":"p-off","name":"Old","owner_id":"eve","on":false,"people":[{"user_id":"bob"}],"projects":[],"revision":1,"can_manage":false,"folder_access":false}`)
	opens := func(user, project string) bool {
		return crewIsCoOwner(crewProjectRootByID(project), user)
	}
	var census bytes.Buffer
	if err := companyTeamsMigrationCensus(io.Discard, &census); err != nil || !strings.Contains(census.String(), "rule=mac_kept invites=1") {
		t.Fatalf("census: %v %q, want the Mac project's Team as mac_kept", err, census.String())
	}
	if !opens("eve", "p-mac") || !opens("bob", "p-used") || opens("cara", "p-home2") {
		t.Fatal("fixture: bob works in p-used through the Team's link, cara isn't in p-home2 yet")
	}
	assign := filepath.Join(t.TempDir(), "people.csv")
	if err := os.WriteFile(assign, []byte("person,teams\neve@example.com,Engineering\ncara@example.com,\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup")
	if err := companyTeamsMigrationApply(backup, assign, os.Stderr); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if err := companyTeamsMigrationVerify(backup, os.Stderr); err != nil {
		t.Fatalf("verify: %v", err)
	}
	for _, c := range []struct{ user, project string }{{"bob", "p-used"}, {"bob", "p-home1"}, {"dan", "p-used"}, {"cara", "p-home2"}, {"dan", "p-home2"}, {"eve", "p-home1"}} {
		if !opens(c.user, c.project) {
			t.Errorf("%s can't open %s after the migration", c.user, c.project)
		}
	}
	used, _ := crewOwnerRecord("p-used")
	home1, _ := crewOwnerRecord("p-home1")
	if len(used.CompanyTeams) != 1 || !slices.Equal(home1.CompanyTeams, used.CompanyTeams) {
		t.Fatalf("rule 1 company Team not in both projects: %v %v", home1.CompanyTeams, used.CompanyTeams)
	}
	if home2, _ := crewOwnerRecord("p-home2"); !slices.Contains(home2.Users, "cara") || !slices.Contains(home2.Users, "dan") || len(home2.CompanyTeams) != 0 {
		t.Fatalf("rule 2 people not direct Members: %+v", home2)
	}
	var migrated struct {
		People   []any    `json:"people"`
		Repos    []string `json:"repos"`
		Revision int      `json:"revision"`
	}
	raw, _ := os.ReadFile(filepath.Join(state, "team-folders", "p-home1", "team.json"))
	if err := json.Unmarshal(raw, &migrated); err != nil || len(migrated.People) != 0 || len(migrated.Repos) != 1 || migrated.Revision != 4 {
		t.Fatalf("migrated team.json = %s", raw)
	}
	if !opens("eve", "p-mac") || !opens("dan", "p-mac") {
		t.Error("someone in a Mac project's Team, or its old invite, lost it in the migration")
	}
	kept, err := readCrewTeamRecord("p-mac")
	if err != nil || len(kept.People) != 2 || kept.Revision != 3 || slices.ContainsFunc(kept.People, func(p crewTeamPerson) bool { return p.Invited }) {
		t.Fatalf("a Mac project's Team: %+v %v, want eve kept and dan's invite joined", kept, err)
	}
	if t3, err := readCrewTeamRecord("p-off"); err != nil || len(t3.People) != 1 {
		t.Fatalf("a switched-off Team was changed: %+v %v", t3, err)
	}
	// verify catches a lost project: bob worked in p-used before the migration.
	if _, err := registry.SetCompanyTeam("work", "used-22222222", used.CompanyTeams[0], false); err != nil {
		t.Fatal(err)
	}
	if err := companyTeamsMigrationVerify(backup, os.Stderr); err == nil {
		t.Fatal("verify missed a person who lost a project")
	}
}
