package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewsync"
)

// #4087: a Team goes into a server project's Users only by the project's main owner, and only a Team they are in;
// the Team's owner or the project's owners take it out. Everyone in the Team is then one of the project's Users. Only the in-process copy of a member project is admitted to the
// Team folder, and removing the project deletes only the folders it holds for the Team.
func TestCrewTeamOnlineProjectAccess(t *testing.T) {
	state := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"ann","username":"ann","products":["work"]},{"id":"bob","username":"bob","products":["work"]}]}`)
	registry := newTestRegistry(t)
	prev := defaultProjectOwnersOverride
	defaultProjectOwnersOverride = registry
	t.Cleanup(func() { defaultProjectOwnersOverride = prev })
	for _, p := range []struct{ id, owner string }{{"mac", "owner"}, {"srv", "bob"}, {"own", "owner"}, {"other", "bob"}} {
		if err := registry.Register(projectOwnerRecord{Product: "work", Folder: p.id + "-12345678", OwnerID: p.owner, Shared: true, ProjectID: p.id}); err != nil {
			t.Fatal(err)
		}
	}
	macCrewOnlineCopy(t, "mac")
	joinCrewTeam(t, "srv-12345678", "owner") // the Team's owner co-owns srv
	team := crewTeam{ProjectID: "mac", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "ann"}, {UserID: "bob"}}, Folder: crewTeamFolder{ID: "f1", Folders: []string{"team"}}}
	root := func(p string) string { return crewProjectRootByID(p) }

	for _, c := range []struct {
		name, user, member, action string
		on, allowed                bool
	}{
		{"the project's owner adds a Team they are in", "bob", "srv", "add", true, true},
		{"the Team's owner adds it to a project they own", "owner", "own", "add", true, true},
		{"a co-owner of the project adds a Team they are in (owner, 26 Nov)", "owner", "srv", "add", true, true},
		{"a Team member cannot add it to someone else's project", "ann", "srv", "add", true, false},
		{"a Mac project's online copy cannot have a Team in its Users", "owner", "mac", "add", true, false},
		{"not while the Team is off", "bob", "srv", "add", false, false},
		{"the project's owner takes it out", "bob", "srv", "remove", true, true},
		{"a stranger cannot take it out", "ann", "srv", "remove", true, false},
	} {
		tm := team
		tm.On = c.on
		if !c.on {
			tm.People = nil
		}
		if got := crewTeamProjectChangeRefusal(tm, c.user, c.member, root(c.member), c.action) == ""; got != c.allowed {
			t.Errorf("%s: allowed=%v, want %v", c.name, got, c.allowed)
		}
	}

	// Several Teams may use one online project (owner, 26 Nov): each Team's copy has a folder of its own in the project,
	// and a project that already has something there is not added until it moves it.
	product, qa := crewTeam{ProjectID: "mac", Name: "Product"}, crewTeam{ProjectID: "mac2", Name: "QA & Ops"}
	if crewTeamProjectFolder(product) == crewTeamProjectFolder(qa) {
		t.Fatal("two Teams' copies share one folder in the project")
	}
	// A Team named (or renamed) like another, in any case, still gets its own folder.
	if crewTeamProjectFolder(crewTeam{ProjectID: "mac3", Name: "product"}) == crewTeamProjectFolder(product) {
		t.Fatal("two Teams with the same name share one folder in the project")
	}
	projectFiles := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectFiles, filepath.FromSlash(crewTeamProjectFolder(product)), "team"), 0o755); err != nil {
		t.Fatal(err)
	}
	if len(crewTeamProjectTaken(projectFiles, product)) == 0 || len(crewTeamProjectTaken(projectFiles, qa)) != 0 {
		t.Fatal("the taken check does not follow each Team's own folder")
	}

	// Admission to the Team folder: the in-process copy of a member project only.
	team.Projects = []crewTeamProject{{ProjectID: "srv"}}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	claims := &UserClaims{UserID: crewTeamProjectMemberID("srv")}
	plain := httptest.NewRequest(http.MethodGet, "/", nil)
	marked := plain.WithContext(context.WithValue(plain.Context(), crewTeamProjectMemberKey{}, "srv"))
	if _, ok := crewTeamProjectAdmitted(marked, claims, "mac"); !ok {
		t.Fatal("a member project's copy was refused")
	}
	if _, ok := crewTeamProjectAdmitted(plain, claims, "mac"); ok {
		t.Fatal("a request without the in-process mark was admitted as a project")
	}
	if _, ok := crewTeamProjectAdmitted(marked.WithContext(context.WithValue(plain.Context(), crewTeamProjectMemberKey{}, "own")), &UserClaims{UserID: crewTeamProjectMemberID("own")}, "mac"); ok {
		t.Fatal("a project that is not in the Team was admitted")
	}

	// The online project's own page names its Team; only its owners or the Team's owner get Remove from Team.
	if in := crewProjectInTeams("srv", "bob"); len(in) != 1 || in[0].TeamID != "mac" || !in[0].CanRemove {
		t.Fatalf("project owner sees Teams %+v", in)
	}
	if in := crewProjectInTeams("srv", "ann"); len(in) != 1 || in[0].CanRemove {
		t.Fatalf("a stranger may not remove: %+v", in)
	}

	// Everyone in the Team is one of the project's Users (its owner and co-owners keep their own place), and a Team
	// member's ask locks the project's setup for them even though the turn runs in the owner's chat.
	if users := crewUserIDs(root("srv")); !slices.Equal(users, []string{"ann"}) {
		t.Fatalf("Team in Users gave users %v, want only ann (bob owns it, owner co-owns it)", users)
	}
	// A User works in the project, so its dashboard list is read for them like for its owners (owner, 4 Dec); someone
	// outside it is still refused.
	for _, c := range []struct {
		user string
		ok   bool
	}{{"ann", true}, {"carl", false}} {
		w := httptest.NewRecorder()
		_, _, ok := crewTeamForDashboards(w, adminRequest(http.MethodGet, "/api/crew-teams/srv/dashboards-tab", "", &UserClaims{UserID: c.user, Username: c.user}, map[string]string{"project": "srv"}))
		if ok != c.ok {
			t.Fatalf("dashboard list for %s: admitted=%t, want %t (%d %s)", c.user, ok, c.ok, w.Code, w.Body.String())
		}
	}
	if got := crewTurnSetupLockUser(root("srv"), "bob", "ann"); got != "ann" || !crewSetupLocked(root("srv"), got) {
		t.Fatalf("a Team member's ask was not locked as a User: %q", got)
	}
	if got := crewTurnSetupLockUser(root("srv"), "bob", "carl"); got != "bob" {
		t.Fatalf("someone outside the Team named as asker changed whose lock applies: %q", got)
	}

	// Taking it out removes the Team's files that are still as last synced, and nothing else: an edit since the last
	// sync stays, a folder made later at the same name stays, and a link on the way is never followed.
	files, outside := t.TempDir(), t.TempDir()
	write := func(root, rel string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"team/notes.md", "team/edited.md", "TEAM_INSTRUCTIONS.md", "reports/own.md", "replaced/a.md"} {
		write(files, rel)
	}
	write(outside, "deep/secret.md")
	if err := os.Symlink(outside, filepath.Join(files, "linked")); err != nil {
		t.Fatal(err)
	}
	synced := map[string]crewTeamLocalFile{}
	for _, rel := range []string{"team/notes.md", "team/edited.md", "TEAM_INSTRUCTIONS.md", "replaced/a.md"} {
		info, err := os.Lstat(filepath.Join(files, rel))
		if err != nil {
			t.Fatal(err)
		}
		synced[rel] = crewTeamLocalFile{Stamp: crewsync.StampOf(info), ReadAt: time.Now().Add(2 * time.Second)} // read after the last change
	}
	if err := os.WriteFile(filepath.Join(files, "team/edited.md"), []byte("edited after the last sync"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir, err := crewTeamProjectCopyDir("srv", "mac", "f1")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	copyRecord := crewTeamLocal{FolderID: "f1", Project: "mac", LocalProject: "srv", RemoteUser: crewTeamProjectMemberID("srv"), Root: files, Mounted: true, ProjectMember: true, Files: synced,
		Mounts: map[string]crewTeamMount{"p1": {Remote: "team", Local: "team"}, "p2": {Remote: "replaced", Local: "replaced", Inode: 1, Device: 1}, "p3": {Remote: "linked/deep", Local: "linked/deep"}}}
	if err = saveCrewTeamLocal(dir, copyRecord); err != nil {
		t.Fatal(err)
	}
	(&StreamingAPI{}).removeStaleCrewTeamProjectCopies(context.Background())
	if _, err := os.Stat(filepath.Join(files, "team/notes.md")); err != nil {
		t.Fatal("a member project's copy was removed while it is still in the Team")
	}
	team.Projects = nil
	if err = writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	(&StreamingAPI{}).removeStaleCrewTeamProjectCopies(context.Background())
	for path, want := range map[string]bool{filepath.Join(files, "team/notes.md"): false, filepath.Join(files, "TEAM_INSTRUCTIONS.md"): false, filepath.Join(files, "team/edited.md"): true,
		filepath.Join(files, "reports/own.md"): true, filepath.Join(files, "replaced/a.md"): true, filepath.Join(outside, "deep/secret.md"): true} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s present=%v after removal, want %v", path, err == nil, want)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the copy's record was kept: %v", err)
	}
}

// Live 11 Dec: chats deleted from an online project stayed in its Team's Always-on agents. Only the deleted one goes; a
// maker whose chats could not be read keeps all of theirs.
func TestCrewTeamDeletedOnlineProjectAgentLeavesTheTeam(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	_, _ = newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	row := func(id, maker, tab string) crewTeamRegisteredAgent {
		return crewTeamRegisteredAgent{ID: id, OwnerID: crewTeamProjectMakerID("srv", maker), Tab: tab, ChatKey: "srv" + codeChatSideMarker + tab, Name: "New chat", Place: "server", InTeam: true}
	}
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, Projects: []crewTeamProject{{ProjectID: "srv"}}, Agents: map[string]crewTeamRegisteredAgent{
		"archived": row("archived", "maker", "t4"), "kept": row("kept", "maker", "t1"), "deleted": row("deleted", "maker", "t2"), "unread": row("unread", "other", "t3"),
	}}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	// #8418: two chats can share a title. One is archived and must not
	// reappear as an offline agent or be pruned like the deleted one.
	doc := productConversationRegistryDocument{
		Version: productConversationRegistryVersion,
		Entries: map[string]ProductConversationRecord{},
		Agents:  map[string]ProductAgentIdentity{},
	}
	for _, id := range []string{"kept", "archived"} {
		agent := team.Agents[id]
		key := productConversationRegistryEntryKey(crewProfileID, agent.ChatKey)
		doc.Entries[key] = ProductConversationRecord{ConversationID: "c" + id, ConversationKey: agent.ChatKey, ProfileID: crewProfileID, SessionID: "s" + id, ResourceID: "srv"}
		doc.Agents[key] = ProductAgentIdentity{Name: agent.Name, Unpinned: id == "archived"}
	}
	if err := defaultProductConversationRegistryStore().writeDocument(t.Context(), productConversationRegistryPath("maker"), doc); err != nil {
		t.Fatal(err)
	}
	if gone := inactiveCrewProjectAgents(t.Context(), team); !gone["deleted"] || !gone["archived"] || len(gone) != 2 {
		t.Fatalf("excluded %v, want archived and deleted only", gone)
	}
	read, err := readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	if _, still := read.Agents["deleted"]; still || len(read.Agents) != 3 || read.Agents["archived"].ID != "archived" {
		t.Fatalf("the Team record still has %d agents, want the deleted chat gone and the others kept", len(read.Agents))
	}
}

// #3664: an online project's agents are Team agent rows owned by the project's own identity. A joined teammate reaches
// them, and they run as the project's main owner in that project; someone outside the Team, a project that left, or a
// Team that is off reaches nothing. The rows never belong to the main owner's account.
func TestCrewTeamOnlineProjectAgentReach(t *testing.T) {
	state := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"ann","username":"ann","products":["work"]},{"id":"bob","username":"bob","products":["work"]},{"id":"carl","username":"carl","products":["work"]}]}`)
	registry := newTestRegistry(t)
	prev := defaultProjectOwnersOverride
	defaultProjectOwnersOverride = registry
	t.Cleanup(func() { defaultProjectOwnersOverride = prev })
	for _, p := range []struct{ id, owner string }{{"mac", "owner"}, {"srv", "bob"}, {"other", "bob"}} {
		if err := registry.Register(projectOwnerRecord{Product: "work", Folder: p.id + "-12345678", OwnerID: p.owner, Shared: true, ProjectID: p.id}); err != nil {
			t.Fatal(err)
		}
	}
	macCrewOnlineCopy(t, "mac")
	id := crewTeamAgentIDPrefix + "00000000-0000-4000-8000-000000000001"
	member := crewTeamProjectMemberID("srv")     // the project itself, when it asks the Team
	made := crewTeamProjectMakerID("srv", "bob") // the agent bob (its main owner) made there
	row := crewTeamRegisteredAgent{ID: id, OwnerID: made, Tab: "t1", ChatKey: "srv" + codeChatSideMarker + "t1", Name: "Builder", Place: "server", InTeam: true, Rule: crewTeamDefaultRule()}
	team := crewTeam{ProjectID: "mac", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "ann"}}, Projects: []crewTeamProject{{ProjectID: "srv"}}, Agents: map[string]crewTeamRegisteredAgent{id: row}}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	// One agent has one Team / Private value, saved on the online project's own record (live 14 Dec, PLAT-746-2191:
	// a Team copy said Team while the project said Private). Without a row there it reads as it starts: Private.
	if crewTeamReachRow(team, "ann", row) {
		t.Fatal("a Team copy's Team value shared an online agent its project never shared")
	}
	srvID := crewTeamAgentIDPrefix + "00000000-0000-4000-8000-000000000002"
	if err := writeCrewTeamAgentFixture(crewTeam{ProjectID: "srv", OwnerID: "bob", Agents: map[string]crewTeamRegisteredAgent{srvID: {ID: srvID, OwnerID: "bob", Tab: "t1", ChatKey: row.ChatKey, Name: "Builder", Place: "server", InTeam: true, Rule: crewTeamDefaultRule()}}}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, viewer string
		change       func(*crewTeam)
		want         bool
	}{
		{"a joined teammate reaches the project's agent", "ann", nil, true},
		{"the Team's owner reaches it", "owner", nil, true},
		{"someone outside the Team does not", "carl", nil, false},
		{"the project's main owner is not in the Team by owning it", "bob", nil, false},
		{"not after the project left the Team", "ann", func(t *crewTeam) { t.Projects = nil }, false},
		{"not while the Team is off", "ann", func(t *crewTeam) { t.On = false }, false},
	} {
		tm := team
		tm.Projects = slices.Clone(team.Projects)
		if c.change != nil {
			c.change(&tm)
		}
		if got := crewTeamReachRow(tm, c.viewer, row); got != c.want {
			t.Errorf("%s: reach=%v, want %v", c.name, got, c.want)
		}
	}
	// A row saved under the bare project identity (before agents belonged to their makers) reaches no one.
	if bare := (crewTeamRegisteredAgent{ID: id, OwnerID: member, InTeam: true, Rule: crewTeamDefaultRule()}); crewTeamReachRow(team, "ann", bare) {
		t.Fatal("an online project agent without a maker was reachable")
	}
	if got := crewTeamRowRunsAs(made); got != "bob" {
		t.Fatalf("the project's agent runs as %q, want the person who made it", got)
	}
	// Anyone who works in the project makes agents there (owner, 26 Nov): a Team member's agent runs as them, only they
	// change its sharing, and someone outside the Team and the project makes none.
	annMade := crewTeamProjectMakerID("srv", "ann")
	if got := crewTeamRowRunsAs(annMade); got != "ann" || !crewTeamProjectMakerAllowed(team, "srv", "ann") || crewTeamProjectMakerAllowed(team, "srv", "carl") {
		t.Fatalf("a Team member's agent in the project runs as %q, or the makers allowed are wrong", got)
	}
	// Live 2 Dec: a maker could not ask their own online agent (it is left out of their discovery). It is their own
	// source, Only me included; a maker who is not in the Team, and anyone not chosen, still are not admitted.
	annOwn := crewTeamRegisteredAgent{ID: id, OwnerID: annMade, Name: "Helper", Place: "server", Rule: crewTeamDefaultRule()}
	if !crewTeamSourceRowAdmits(team, "ann", annOwn) {
		t.Fatal("the maker was not admitted to their own online agent")
	}
	if crewTeamSourceRowAdmits(team, "owner", annOwn) {
		t.Fatal("a teammate reached another maker's Only me online agent")
	}
	if crewTeamSourceRowAdmits(team, "bob", row) {
		t.Fatal("a maker outside the Team was admitted to their online agent through the Team")
	}
	// #8345: a private maker row was listed as yours, then refused at message lookup.
	if !team.ownsAgentRow("ann", annMade) || !team.ownsAgentRow("ann", "ann") ||
		team.ownsAgentRow("owner", annMade) || team.ownsAgentRow("bob", annMade) || team.ownsAgentRow("ann", member) {
		t.Fatal("only the maker owns a private message target, not the Team or project owner")
	}
	// #5310: the maker's Mac learns that agent's network address from the directory, marked as theirs.
	ownID := crewTeamAgentIDPrefix + "00000000-0000-4000-8000-000000000002"
	withOwn := team
	withOwn.Agents = map[string]crewTeamRegisteredAgent{id: row, ownID: {ID: ownID, OwnerID: annMade, Tab: "t2", ChatKey: "srv" + codeChatSideMarker + "t2", Name: "Helper", Place: "server", Rule: crewTeamDefaultRule()}}
	if err := writeCrewTeamAgentFixture(withOwn); err != nil {
		t.Fatal(err)
	}
	listed := false
	for _, item := range crewTeamBridgeDirectoryItems(t.Context(), "ann") {
		if item["target"] == crewTeamAgentBridgeAddress(annMade, ownID) {
			listed = item["yours"] == true
		}
	}
	if !listed {
		t.Fatal("the maker's own online agent is missing from their directory, or not marked as theirs")
	}
	// ...and asking it goes through Team admission, not the server-chat checks that refused it ("conversation unavailable").
	ann := &UserClaims{UserID: "ann"}
	if !ownTeamAgentByPerson(ann, agentMessageEndpoint{TeamAgentID: ownID, UserID: "ann", Kind: triggerCallerCrew, ID: "srv"}) {
		t.Fatal("the maker's ask to their own online agent skipped Team admission")
	}
	if ownTeamAgentByPerson(ann, agentMessageEndpoint{TeamAgentID: ownID, UserID: "ann", Kind: triggerCallerCrew, ID: "other"}) {
		t.Fatal("a project that joined no Team was sent to Team admission")
	}
	// The online agent answers in that inbox as itself: its chat is the Team row, found through the Team that joined the
	// project (live 2 Dec: the reply was refused with "conversation unavailable").
	// #5411: it also sends under that row's name; its caller label was the project's title.
	if _, got, _ := onlineProjectTeamAgent("ann", "srv", "srv"+codeChatSideMarker+"t2"); got.ID != ownID || got.Name != "Helper" {
		t.Fatalf("the online agent's chat is Team agent %q named %q, want its own row", got.ID, got.Name)
	}
	if _, got, ok := onlineProjectTeamAgent("carl", "srv", "srv"+codeChatSideMarker+"t2"); ok {
		t.Fatalf("someone else's chat claimed the maker's online agent: %q", got.ID)
	}
	// Live 2 Dec: the online project also had a Team record of its own (off), which hid the joined Team's row.
	if err := writeCrewTeamAgentFixture(crewTeam{ProjectID: "srv", OwnerID: "bob", Agents: map[string]crewTeamRegisteredAgent{}}); err != nil {
		t.Fatal(err)
	}
	chat := &codeChat{Key: "srv" + codeChatSideMarker + "t2"}
	// #8345: use the same address as the directory, not the project's private registry ID.
	if _, address := continueOnlineSiblings(t.Context(), "srv", "mac", "ann", chat.Key, "", ""); address != crewTeamAgentBridgeAddress(annMade, ownID) {
		t.Fatalf("continued chat returned a different Team address: %q", address)
	}
	// #7449: handovers need the containing Team as well as the stable inbox identity.
	if joined, agent, ok := messageCallerTeam("ann", "srv", chat.Key); !ok || joined.ProjectID != "mac" || agent.ID != ownID {
		t.Fatalf("joined Team %q, agent %q, found %v", joined.ProjectID, agent.ID, ok)
	}
	if _, _, ok := messageCallerTeam("ann", "other", chat.Key); ok {
		t.Fatal("the same chat key on a different project resolved the joined agent")
	}
	if got := messageCallerTeamAgentID("ann", triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerCrew, ID: "srv"}, Chat: chat}); got != ownID {
		t.Fatalf("with the project's own Team record present, its chat is Team agent %q, want its row in the joined Team", got)
	}
	// #7449: a joined chat keeps its own endpoint, even for private
	// requests to its maker. Sharing adds the stable ID for progress.
	api := &StreamingAPI{}
	caller := triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerCrew, ID: "srv"}, Chat: chat}
	joined, sender, endpoint, err := api.agentTeamOfCaller(t.Context(), "ann", caller)
	if err != nil || joined.ProjectID != "mac" || sender.ID != ownID || endpoint.ID != "srv" || endpoint.TeamAgentID != "" {
		t.Fatalf("private online caller team=%s agent=%s err=%v", joined.ProjectID, sender.ID, err)
	}
	if got, ok := agentTeamAskerRow(joined, endpoint); !ok || got.ID != ownID {
		t.Fatal("private request did not resolve its maker's online chat")
	}
	if _, err := api.sendAgentTeamRequest(t.Context(), "ann", caller, "person:owner", "Request", "", nil); err == nil || !strings.Contains(err.Error(), "only ask its own person") {
		t.Fatalf("expected private agent refusal, got %v", err)
	}
	// Sharing it is saved once, on the online project's own record (PLAT-746-2191), not on the Team's copy.
	// #8018: continue into Team from the linked Mac.
	// Make the copy say Team too, as on creation. Check both records after an unrelated write.
	copyRow := withOwn.Agents[ownID]
	copyRow.InTeam = true
	withOwn.Agents[ownID] = copyRow
	if err := writeCrewTeamAgentFixture(withOwn); err != nil {
		t.Fatal(err)
	}
	// #8024: without the project registration a read projects false. A whole-record write (e.g. a purpose edit)
	// must not persist it.
	if err := updateCrewTeamRegisteredAgent("mac", annMade, ownID, func(a *crewTeamRegisteredAgent) { a.Purpose = "Test" }); err != nil {
		t.Fatal(err)
	}
	unregistered, err := readCrewTeamRecord("mac")
	if err != nil || !unregistered.Agents[ownID].InTeam || unregistered.withProjectRecord(unregistered.Agents[ownID]).InTeam {
		t.Fatal("unrelated save overwrote the linked copy or exposed an unregistered chat")
	}
	if !registerContinuedAgent(t.Context(), "srv", "ann", sender.ChatKey, "Helper", onlineSpaceTeam) {
		t.Fatal("continued agent missing from the online project")
	}
	raw, err := readCrewTeamRecord("mac")
	if err != nil || !raw.Agents[ownID].InTeam || !raw.pairAllows(ownID, "owner", time.Now().UTC()) {
		t.Fatalf("the continued agent is not shared with the Team's people through its linked copy: %v", err)
	}
	canonical, registered := crewTeamProjectRecordAgent("srv", "ann", sender.ChatKey)
	if !registered || !canonical.InTeam || !raw.withProjectRecord(raw.Agents[ownID]).InTeam {
		t.Fatal("the continued agent lost its Whole Team sharing")
	}
	joined, _, endpoint, err = api.agentTeamOfCaller(t.Context(), "ann", caller)
	if got, ok := agentTeamAskerRow(joined, endpoint); err != nil || !ok || got.ID != ownID || endpoint.TeamAgentID != ownID || endpoint.TeamProjectID != "mac" {
		t.Fatalf("handover did not resolve its online sender: %v", err)
	}
	// The header and Catch up must agree on the joined agent. A matching
	// project name or co-owner label alone never grants member access.
	if !crewWorkVisible(joined, "owner")(false, ownID, sender.OwnerID) || crewWorkVisible(joined, "owner")(true, ownID, sender.OwnerID) || !crewWorkVisible(joined, "ann")(true, ownID, sender.OwnerID) {
		t.Fatal("online activity visibility did not respect the maker and sharing")
	}
	resolve := func(user string) string {
		req := httptest.NewRequest(http.MethodGet, "/?key="+url.QueryEscape(chat.Key), nil)
		req = mux.SetURLVars(req, map[string]string{"project": "srv"})
		rec := httptest.NewRecorder()
		api.handleChatTeam(rec, req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: user})))
		var result map[string]string
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
			t.Fatalf("chat team response status %d", rec.Code)
		}
		return result["project"]
	}
	if resolve("ann") != "mac" || resolve("bob") != "" {
		t.Fatal("joined chat resolved for the wrong maker")
	}
	wrong := endpoint
	wrong.ID = "other"
	if _, ok := agentTeamAskerRow(joined, wrong); ok {
		t.Fatal("accepted a matching agent ID from a different project")
	}
	joined.People = nil
	if _, ok := agentTeamAskerRow(joined, endpoint); ok {
		t.Fatal("accepted a former member as the handover sender")
	}
	if dir, err := crewTeamDir("srv"); err != nil || os.RemoveAll(dir) != nil {
		t.Fatal("could not remove the online project's own Team record")
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if found, ok := crewTeamOfAgent("srv", id); !ok || found.ProjectID != "mac" {
		t.Fatal("the online project's chat did not find the Team that registered its agent")
	}
	if _, ok := crewTeamOfAgent("other", id); ok {
		t.Fatal("another project's chat claimed the online project's agent")
	}
	if address := crewTeamAgentAddress("srv", id); address != "agent:bob/"+id {
		t.Fatalf("address %q is not under the account the chat runs as", address)
	}
	// Online agents are shared on purpose (owner, 26 Nov): only the person who made an online project's agent changes
	// its Team sharing, and an agent the Team has not registered yet is Only me.
	if got := crewTeamRuleActor(team, "bob", id); got != made {
		t.Fatalf("the agent's maker changes it as %q, want their maker identity in the project", got)
	}
	if got := crewTeamRuleActor(team, "ann", id); got != "ann" {
		t.Fatalf("a teammate who does not own the project acted for it: %q", got)
	}
	if team.agentInTeam(made, "srv"+codeChatSideMarker+"unregistered") {
		t.Fatal("an online project's unregistered agent was shared with the Team by default")
	}
	// 26 Nov regression: the maker's Only me / Whole Team change was refused (agent_not_yours) because the saved
	// change checked the row owner (project:<id>/<maker>) as an account; it is checked as the maker.
	ctx := context.Background()
	if err := setCrewTeamAgentAudience(ctx, "mac", made, id, crewTeamAudienceOnlyMe, nil); err != nil {
		t.Fatalf("asking for the value an older online agent already has (Only me) failed: %v", err)
	}
	// #8197 (owner, 15 Dec, replacing #7878): an online project with a Team is a Team project; each of its agents has
	// its own choice, so sharing is never refused by the own-space rule there.
	var spaceRule errOnlineSpaceRule
	if err := setCrewTeamAgentAudience(ctx, "mac", made, id, crewTeamAudienceWholeTeam, nil); errors.As(err, &spaceRule) {
		t.Fatalf("an online agent in a Team project could not be shared: %v", err)
	}
	if err := setCrewTeamAgentAudience(ctx, "mac", made, id, crewTeamAudienceOnlyMe, nil); err != nil {
		t.Fatalf("an online agent could not go back to Only me: %v", err)
	}
	purpose, limits, cleared := "Builds the app", "Answer questions only.", ""
	if err := applyCrewTeamAgentRule(ctx, "mac", made, crewTeamAgentRuleChange{Key: id, Purpose: &purpose, WhenOthersAsk: &limits}); err != nil {
		t.Fatalf("setting an online agent's purpose and limits: %v", err)
	}
	if err := applyCrewTeamAgentRule(ctx, "mac", made, crewTeamAgentRuleChange{Key: id, WhenOthersAsk: &cleared}); err != nil {
		t.Fatalf("an online agent's limits could not be cleared: %v", err)
	}
	if saved, err := readCrewTeam("mac"); err != nil || saved.withProjectRecord(saved.Agents[id]).InTeam {
		t.Fatalf("an older online agent read as Team: err=%v", err)
	}
	// A Team agent of the project (as a new agent there is registered) is Team for the Team's people.
	if err := writeCrewTeamAgentFixture(crewTeam{ProjectID: "srv", OwnerID: "bob", Agents: map[string]crewTeamRegisteredAgent{
		srvID: {ID: srvID, OwnerID: "bob", Tab: "t1", ChatKey: team.Agents[id].ChatKey, Name: "Builder", Place: "server", InTeam: true, Rule: crewTeamDefaultRule()},
	}}); err != nil {
		t.Fatal(err)
	}
	// The project's own record decides (#8197): Whole Team there lets the Team's people work in it.
	if saved, err := readCrewTeam("mac"); err != nil || !saved.pairAllows(id, "ann", time.Now().UTC()) {
		t.Fatalf("a Whole Team online agent was not shared with the teammate on the Team: err=%v", err)
	}
	// #4087: a Team member's own ask to an agent of an online project the Team uses is their User turn there (not Run);
	// outsiders and Run turns stay Run.
	dest := agentMessageEndpoint{ID: "srv", TeamAgentID: id}
	for _, c := range []struct {
		name   string
		source agentMessageEndpoint
		want   bool
	}{
		{"a teammate's own ask makes changes", agentMessageEndpoint{UserID: "ann"}, true},
		{"the Team owner's ask makes changes", agentMessageEndpoint{UserID: "owner"}, true},
		{"someone outside the Team does not", agentMessageEndpoint{UserID: "carl"}, false},
		{"a Run turn in a teammate's agent does not", agentMessageEndpoint{UserID: "ann", Mode: "run"}, false},
		{"a guest using a teammate's agent does not", agentMessageEndpoint{UserID: "ann", Guest: "carl"}, false},
	} {
		if got := crewTeamProjectAskChanges(dest, c.source); got != c.want {
			t.Errorf("%s: User turn=%v, want %v", c.name, got, c.want)
		}
	}
	// The run decision deliverPublishedAgentMessage makes (review of #3744): the receiving chat runs as the agent's
	// maker, and a teammate's ask is another person's turn there.
	role := agentMessageEndpoint{UserID: "bob", ID: "srv", TeamAgentID: id}
	if publishedAgentRunMode(role, role, agentMessageEndpoint{UserID: "ann"}) {
		t.Fatal("a teammate's ask to the project's agent was delivered with Run rights, want their User turn")
	}
	// The other direction (Team Module Manager rule 2): only a Builder turn of the joined project asks the Team as the
	// project; a Run turn, a guest, another project or a project that left asks as its person and is refused.
	annID := crewTeamAgentIDPrefix + "00000000-0000-4000-8000-000000000002"
	annRow := crewTeamRegisteredAgent{ID: annID, OwnerID: "ann", Tab: "a1", ChatKey: "mac" + codeChatSideMarker + "a1", Name: "QA", Place: "mac", InTeam: true, Rule: crewTeamDefaultRule()}
	team.Agents[annID] = annRow
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	builder := agentMessageEndpoint{UserID: "bob", Kind: triggerCallerCrew, ID: "srv", Mode: "builder"}
	for _, c := range []struct {
		name   string
		source agentMessageEndpoint
		want   bool
	}{
		{"the joined project's Builder turn asks as the project", builder, true},
		{"a Run turn in the project does not", agentMessageEndpoint{UserID: "bob", Kind: triggerCallerCrew, ID: "srv", Mode: "run"}, false},
		{"another person's turn in the project does not", agentMessageEndpoint{UserID: "bob", Kind: triggerCallerCrew, ID: "srv", Mode: "run", Guest: "carl"}, false},
		{"a project not in the Team does not", agentMessageEndpoint{UserID: "bob", Kind: triggerCallerCrew, ID: "other", Mode: "builder"}, false},
	} {
		asker := crewTeamAskerOf(c.source)
		if got := asker == member && crewTeamReachRow(team, asker, annRow); got != c.want {
			t.Errorf("%s: asker=%q reach=%v, want %v", c.name, asker, got, c.want)
		}
	}
	team.Projects = nil
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if asker := crewTeamAskerOf(builder); asker == member || crewTeamReachRow(team, member, annRow) {
		t.Fatal("a project that left the Team still asked it as the project")
	}
}

// #3664 regression: an online project's copy stopped its whole sync on the first round with "the Team has not supplied a
// folder identity for team-setup.json". The Team's setup and skills are skipped there, never an error.
func TestCrewTeamProjectCopySkipsTheTeamsSetup(t *testing.T) {
	b := &crewTeamLocal{ProjectMember: true, Files: map[string]crewTeamLocalFile{}}
	files := []crewTeamRemoteFile{{Path: crewTeamSetupFile, Version: &chunkedFile{}}, {Path: "skills/review/SKILL.md", Version: &chunkedFile{}}}
	if _, err := crewTeamDownload(context.Background(), "owner", desktopConnection{}, "/api/crew-teams/team", "", t.TempDir(), b, files); err != nil {
		t.Fatalf("the Team's setup and skills should be skipped in a project's copy: %v", err)
	}
}
