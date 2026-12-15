package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// #7963: Remote Control for a project without a Team made a full online project (owners registry entry and a Crew
// folder of settings files), which counted with the server's online projects. It must make a Remote Route: owner-only,
// no project record, listed only in the owner's own navigation, removed with its pair, promoted in place by Start Team.
func TestRemoteControlMakesRouteNotProject(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]},{"id":"other","username":"other","can_create":true,"products":["work"]}]}`)
	claims := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(t.Context(), UserContextKey, claims)
	request := crewSyncRequest{Action: "create", PairID: "pair-a", SourceID: "local-a", Name: "Example", MacID: "machine-a", MacName: "Laptop A"}
	created, err := f.api.crewSync(ctx, claims, "new", request)
	if err != nil || created.ProjectID == "" || created.Binding == nil || created.Binding.PairID != "pair-a" {
		t.Fatalf("create: %+v %v", created, err)
	}
	id := created.ProjectID
	if _, registered := crewOwnerRecord(id); registered || crewProjectRootByID(id) != "" {
		t.Fatal("Remote Control made an online project (registry entry or Crew folder)")
	}
	if route, ok := remoteRouteByID(id); !ok || route.OwnerID != "owner" || route.SourceProjectID != "local-a" || route.MachineID != "machine-a" {
		t.Fatalf("route not saved: %+v %t", route, ok)
	}
	if err := f.api.crewRelayAdmit(ctx, claims, crewRelayCrew{Project: id, Pair: "pair-a"}); err != nil {
		t.Fatalf("owner's Mac cannot connect: %v", err)
	}
	other := &UserClaims{UserID: "other", Username: "other"}
	if err := f.api.crewRelayAdmit(context.WithValue(t.Context(), UserContextKey, other), other, crewRelayCrew{Project: id, Pair: "pair-a"}); err == nil || !strings.Contains(err.Error(), "not the owner") {
		t.Fatalf("another account was not told it is not the owner: %v", err)
	}
	if again, err := f.api.crewSync(ctx, claims, "new", request); err != nil || again.ProjectID != id {
		t.Fatalf("retry made another route: %+v %v", again, err)
	}
	// The same project folder on a second machine gets its own route, never the first machine's.
	second := request
	second.MacID, second.PairID = "machine-b", "pair-b"
	if b, err := f.api.crewSync(ctx, claims, "new", second); err != nil || b.ProjectID == id {
		t.Fatalf("second machine reused the first machine's route: %+v %v", b, err)
	}

	// Only the owner's own browser lists it, as a project on a machine.
	list := func(c *UserClaims) []apicontract.WorkspaceNavigationItem {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/workspaces", nil).WithContext(context.WithValue(t.Context(), UserContextKey, c))
		f.api.listExternalWorkspaces(rec, req, map[string]any{}, true)
		var out apicontract.WorkspaceNavigationResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Workspaces
	}
	found := false
	for _, item := range list(claims) {
		if item.ID == id {
			found = item.Location == apicontract.SidebarProjectLocationMac && item.WorkspacePath == remoteRouteWorkspacePrefix+id
		}
	}
	if !found {
		t.Fatal("owner's navigation does not list the route as a machine project")
	}
	for _, item := range list(other) {
		if item.ID == id {
			t.Fatal("another person's navigation lists the owner's route")
		}
	}

	// Start Team on the Mac (App test regression after the first #7963 change): the owner opens the Team tab of a
	// project without a Team, the setup wizard saves the Team, and that save promotes the route in place: same ID and
	// pair, now a server Team record. Anyone else is refused.
	tab := func(c *UserClaims) int {
		rec := httptest.NewRecorder()
		f.api.handleCrewTeamTab(rec, adminRequest(http.MethodGet, "/api/crew-teams/"+id+"/tab", "", c, map[string]string{"project": id}))
		return rec.Code
	}
	if code := tab(claims); code != http.StatusOK {
		t.Fatalf("owner cannot open the Team tab of their route: %d", code)
	}
	if code := tab(other); code == http.StatusOK {
		t.Fatal("another person opened the Team tab of the owner's route")
	}
	save := adminRequest(http.MethodPut, "/api/crew-teams/"+id, `{"on":true,"people":[{"user_id":"other"}]}`, claims, map[string]string{"project": id})
	save.Header.Set(crewMacPairHeader, "pair-a")
	saved := httptest.NewRecorder()
	f.api.handleCrewTeam(saved, save)
	if saved.Code != http.StatusOK {
		t.Fatalf("Start Team save failed: %d %s", saved.Code, saved.Body.String())
	}
	if _, ok := remoteRouteByID(id); ok {
		t.Fatal("promoted route still listed as a route")
	}
	if roots, err := f.api.crewSyncRoots(ctx, claims, id); err != nil || roots.ID != id {
		t.Fatalf("promoted project not on the server under the same ID: %v", err)
	}
	if b, _ := crewroot.ReadSync(id); b == nil || b.PairID != "pair-a" {
		t.Fatalf("promotion lost the pair: %+v", b)
	}

	// Remote Control off from the Mac that holds the pair removes the route and its binding; another account cannot.
	routeB, ok := remoteRouteFor("owner", "machine-b", "local-a")
	if !ok {
		t.Fatal("second machine's route missing")
	}
	unpair := func(c *UserClaims, pair string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(context.WithValue(t.Context(), UserContextKey, c))
		f.api.unpairCrewRelayTwin(rec, req, routeB.ID, pair, "project_deleted")
		return rec.Code
	}
	if code := unpair(other, "pair-b"); code < 400 {
		t.Fatalf("another account removed the route: %d", code)
	}
	if code := unpair(claims, "wrong"); code < 400 {
		t.Fatalf("a wrong pair removed the route: %d", code)
	}
	if code := unpair(claims, "pair-b"); code != http.StatusOK {
		t.Fatalf("owner could not remove the route: %d", code)
	}
	if _, ok := remoteRouteByID(routeB.ID); ok {
		t.Fatal("route still saved after Remote Control off")
	}
	if b, _ := crewroot.ReadSync(routeB.ID); b != nil {
		t.Fatal("route's relay binding still saved after Remote Control off")
	}
}

// #7963: the empty online copies older servers made become Remote Routes on the same ID and pair; one with a Team stays.
func TestLegacyRelayTwinMigratesToRoute(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]}]}`)
	claims := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(t.Context(), UserContextKey, claims)
	legacy := func(source string) string {
		binding := crewroot.SyncBinding{Mode: "relay", PairID: "pair-" + source, Side: "server", Editing: "local", PeerProjectID: source, MacID: "machine-a"}
		id, err := f.api.createWorkspace(ctx, claims, crewProfileID, crewSpec{Name: "Legacy " + source}, false, workspaceCreation{SyncBinding: &binding, TeamLink: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := crewroot.WriteSync(id, binding); err != nil {
			t.Fatal(err)
		}
		return id
	}
	empty, teamed := legacy("local-empty"), legacy("local-team")
	if err := writeCrewTeam(crewTeam{ProjectID: teamed, OwnerID: "owner", On: true}); err != nil {
		t.Fatal(err)
	}
	f.api.migrateLegacyRelayTwins(ctx)
	if route, ok := remoteRouteByID(empty); !ok || route.SourceProjectID != "local-empty" || route.OwnerID != "owner" {
		t.Fatalf("empty copy not migrated: %+v", route)
	}
	if _, registered := crewOwnerRecord(empty); registered || crewProjectRootByID(empty) != "" {
		t.Fatal("migrated copy still an online project")
	}
	if b, _ := crewroot.ReadSync(empty); b == nil || b.PairID != "pair-local-empty" {
		t.Fatalf("migration lost the pair: %+v", b)
	}
	if _, ok := remoteRouteByID(teamed); ok {
		t.Fatal("a copy with its Team on was migrated")
	}
	if _, registered := crewOwnerRecord(teamed); !registered {
		t.Fatal("a copy with its Team on lost its project record")
	}
	// The pass runs once per server: a server restarted every half hour retried the same skipped copies each start
	// and logged a line for each of them every time. A later start leaves everything as it is.
	late := legacy("local-late")
	f.api.migrateLegacyRelayTwins(ctx)
	if _, ok := remoteRouteByID(late); ok {
		t.Fatal("the migration ran again after it had finished once")
	}
}

// #7308: Start Team for your own Mac project makes its server copy (crewSync create). An account without create
// permission got 409 there. The copy needs every account check except create permission (here a member an admin kept
// from creating projects); ordinary creation still needs it, and disabled accounts and narrow tokens stay refused.
func TestTeamLinkNeedsEditNotCreatePermission(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[{"id":"editor","username":"editor","role":"member","create_products":["agentworks"],"products":["work"]},{"id":"gone","username":"gone","role":"member","products":["work"],"disabled":true}]}`)
	link := func(claims *UserClaims, source string) (crewSyncReply, error) {
		ctx := context.WithValue(t.Context(), UserContextKey, claims)
		return f.api.crewSync(ctx, claims, "new", crewSyncRequest{Action: "create", PairID: "pair-" + source, SourceID: source, Name: "Example " + source})
	}
	editor := &UserClaims{UserID: "editor", Username: "editor"}
	created, err := link(editor, "mac-editor")
	if err != nil || created.ProjectID == "" || created.Binding == nil || created.Binding.Mode != "relay" {
		t.Fatalf("editor's Team link refused: %+v %v", created, err)
	}
	ctx := context.WithValue(t.Context(), UserContextKey, editor)
	if _, err := f.api.createWorkspaceFromSpec(ctx, editor, crewProfileID, crewSpec{Name: "Ordinary"}, false); err == nil {
		t.Fatal("an editor without create permission created an ordinary project")
	}
	if _, err := f.api.createWorkspace(ctx, editor, crewProfileID, crewSpec{Name: "Not a link"}, false, workspaceCreation{TeamLink: true}); err == nil {
		t.Fatal("a Team link without its relay binding was created")
	}
	for name, claims := range map[string]*UserClaims{
		"disabled":     {UserID: "gone", Username: "gone"},
		"narrow token": {UserID: "editor", Username: "editor", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}, AllCrews: true}},
	} {
		if _, err := link(claims, "mac-"+strings.ReplaceAll(name, " ", "-")); err == nil {
			t.Fatalf("%s: Team link created", name)
		}
	}
}
