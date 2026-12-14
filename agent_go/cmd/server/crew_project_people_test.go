package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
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
