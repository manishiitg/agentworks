package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// PLAT-746-976: real HTTP/chunk/disk sync must never upload a private sibling
// merely because it shares the Team folder or skill's name.
func TestTeamExistingProjectSyncKeepsPrivateFoldersAndSkills(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	crewTeamTestDocs(t, "existing-join", "existing-join")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]},{"id":"member","username":"member","can_create":true,"products":["work"]}]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: crewProfileID, Folder: "existing-join", OwnerID: "owner", ProjectID: "existing-join"}); err != nil {
		t.Fatal(err)
	}
	team := crewTeam{ProjectID: "existing-join", OwnerID: "owner", Name: "Example", On: true, People: []crewTeamPerson{{UserID: "member"}}, Folder: crewTeamFolder{ID: "folder-store", Folders: []string{"docs"}}}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{}
	router := mux.NewRouter()
	api.registerCrewTeamRoutes(router.PathPrefix("/api").Subrouter())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		router.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user, Username: user})))
	}))
	defer server.Close()
	write := func(root, rel, value string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(root, rel, want string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || string(raw) != want {
			t.Fatalf("%s: %q %v, want %q", rel, raw, err, want)
		}
	}
	newCopy := func(user string, mounted bool) (desktopConnection, string, *crewTeamLocal) {
		root := t.TempDir()
		return desktopConnection{ID: user, Server: server.URL, Token: user, User: UserInfo{ID: user}}, t.TempDir(), &crewTeamLocal{FolderID: "folder-store", Project: "existing-join", Connection: user, RemoteUser: user, Client: user + "-copy", Root: root, Mounted: mounted}
	}
	c1, d1, b1 := newCopy("owner", false)
	c2, d2, b2 := newCopy("member", true)
	b2.ProtectPrivate = true
	b1.SkillRoot = filepath.Join(t.TempDir(), "skills")
	b2.SkillRoot = filepath.Join(t.TempDir(), "skills")
	round := func(c desktopConnection, dir string, b *crewTeamLocal) {
		t.Helper()
		if err := syncCrewTeamLocal(t.Context(), c.User.ID, c, dir, b); err != nil {
			t.Fatal(err)
		}
	}
	round(c1, d1, b1)
	write(b1.Root, "docs/note.txt", "Team note")
	write(filepath.Dir(b1.SkillRoot), "skills/report/SKILL.md", "Team skill")
	write(b1.Root, crewTeamSetupFile, `{"selected_skills":["report"]}`)
	round(c1, d1, b1)
	write(b2.Root, "docs/private.txt", "private document")
	write(filepath.Dir(b2.SkillRoot), "skills/report/SKILL.md", "private skill")
	write(b2.Root, "MEMORY.md", "private memory")
	write(b2.Root, "PROJECT_INSTRUCTIONS (before team).md", "private guidance") // a backup an earlier join left beside the folder
	round(c2, d2, b2)
	read(b2.Root, "docs (team)/note.txt", "Team note")
	read(b2.Root, "docs/private.txt", "private document")
	read(filepath.Dir(b2.SkillRoot), "skills/report (team)/SKILL.md", "Team skill")
	read(filepath.Dir(b2.SkillRoot), "skills/report/SKILL.md", "private skill")
	read(b2.Root, "PROJECT_INSTRUCTIONS (before team).md", "private guidance")
	write(b2.Root, "docs (team)/note.txt", "member edit")
	write(b2.Root, "docs/private.txt", "private changed")
	round(c2, d2, b2)
	round(c1, d1, b1)
	read(b1.Root, "docs/note.txt", "member edit")
	state, err := readCrewTeamCurrentState("existing-join")
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"docs/private.txt", "MEMORY.md", "PROJECT_INSTRUCTIONS (before team).md"} {
		if state.Versions[rel].File != nil {
			t.Fatalf("private file uploaded: %s", rel)
		}
	}
	// The physical directory's identity restores a member-local rename without
	// treating it as deletion of everyone else's Team files.
	if err := os.Rename(filepath.Join(b2.Root, "docs (team)"), filepath.Join(b2.Root, "renamed locally")); err != nil {
		t.Fatal(err)
	}
	round(c2, d2, b2)
	read(b2.Root, "docs (team)/note.txt", "member edit")
	// Clearing a private collision removes the suffix; the mount retains its ID.
	if err := os.Rename(filepath.Join(b2.Root, "docs"), filepath.Join(b2.Root, "my docs")); err != nil {
		t.Fatal(err)
	}
	round(c2, d2, b2)
	read(b2.Root, "docs/note.txt", "member edit")
	read(b2.Root, "my docs/private.txt", "private changed")
	before := mustReadCrewTeam(t, "existing-join")
	ids := map[string]string{}
	for _, p := range before.Folder.Paths {
		ids[p.Path] = p.ID
	}
	if err := os.Rename(filepath.Join(b1.Root, "docs"), filepath.Join(b1.Root, "reports")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(filepath.Dir(b1.SkillRoot), "skills", "report"), filepath.Join(filepath.Dir(b1.SkillRoot), "skills", "analysis")); err != nil {
		t.Fatal(err)
	}
	round(c1, d1, b1)
	round(c2, d2, b2)
	read(b2.Root, "reports/note.txt", "member edit")
	read(filepath.Dir(b2.SkillRoot), "skills/analysis/SKILL.md", "Team skill")
	var selected crewTeamSetup
	raw, err := os.ReadFile(filepath.Join(b2.Root, crewTeamSetupFile))
	if err != nil || json.Unmarshal(raw, &selected) != nil || len(selected.SelectedSkills) != 1 || selected.SelectedSkills[0] != "analysis" {
		t.Fatalf("renamed skill selection did not follow its identity: %s %v", raw, err)
	}

	read(filepath.Dir(b2.SkillRoot), "skills/report/SKILL.md", "private skill")
	renamed := mustReadCrewTeam(t, "existing-join")
	for _, p := range renamed.Folder.Paths {
		if p.Path == "reports" && p.ID != ids["docs"] {
			t.Fatal("folder rename replaced its identity")
		}
		if p.Path == "skills/analysis" && p.ID != ids["skills/report"] {
			t.Fatal("skill rename replaced its identity")
		}
	}

	// Even a fresh New-project member copy must not publish a separately
	// installed local skill merely because Team skills use the same resource root.
	c3, d3, b3 := newCopy("member", true)
	b3.Client = "fresh-member-copy"
	b3.SkillRoot = filepath.Join(t.TempDir(), "skills")
	write(filepath.Dir(b3.SkillRoot), "skills/local-only/SKILL.md", "private installed skill")
	round(c3, d3, b3)
	round(c3, d3, b3)
	latest, err := readCrewTeamCurrentState("existing-join")
	if err != nil {
		t.Fatal(err)
	}
	if latest.Versions["skills/local-only/SKILL.md"].File != nil {
		t.Fatal("New-project member published an unchosen installed skill")
	}
	selectedLocal := b2.importSelectedSkills([]string{"analysis"}, []string{"report", "company-skill"})
	if !slices.Contains(selectedLocal, "company-skill") {
		t.Fatal("uninstalled company skill selection was dropped")
	}
	if slices.Contains(b2.exportSelectedSkills(selectedLocal, []string{"analysis"}), "company-skill") {
		t.Fatal("private company skill selection was uploaded")
	}
	if got := b2.exportSelectedSkills([]string{"report", "analysis"}); len(got) != 1 || got[0] != "analysis" {
		t.Fatalf("private skill selection leaked into Team setup: %v", got)
	}

}

// PLAT-746-976: Team-side rename changes a name, never which local private
// folder or acknowledged file versions the shared folder belongs to.
func TestTeamMountRenameRetainsIdentityAndRejectsLinks(t *testing.T) {
	root := t.TempDir()
	b := crewTeamLocal{Root: root, Mounted: true, Files: map[string]crewTeamLocalFile{}}
	share := crewTeamFolder{Folders: []string{"docs"}, Paths: []crewTeamSharedPath{{ID: "stable-id", Path: "docs"}}}
	if err := b.reconcileMounts(share); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "note.txt"), []byte("shared"), 0600); err != nil {
		t.Fatal(err)
	}
	b.Files["docs/note.txt"] = crewTeamLocalFile{}
	share.Folders = []string{"reports"}
	share.Paths[0].Path = "reports"
	if err := b.reconcileMounts(share); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "reports", "note.txt")); string(got) != "shared" {
		t.Fatal("rename lost file")
	}
	if _, ok := b.Files["reports/note.txt"]; !ok {
		t.Fatal("rename lost acknowledged baseline")
	}
	if b.Mounts["stable-id"].Local != "reports" {
		t.Fatal("mount identity changed")
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	share = crewTeamFolder{Folders: []string{"linked/docs"}, Paths: []crewTeamSharedPath{{ID: "other-id", Path: "linked/docs"}}}
	if err := b.reconcileMounts(share); err == nil {
		t.Fatal("mount followed a private link outside project")
	}
	var old crewTeamFolder
	if err := json.Unmarshal([]byte(`{"folders":["docs"]}`), &old); err == nil {
		t.Fatal("legacy folder names accepted without migration")
	}
}

func teamFolderTestEntries(list string) string {
	var names []string
	if err := json.Unmarshal([]byte("["+list+"]"), &names); err != nil {
		panic(err)
	}
	entries := []crewTeamSharedPath{}
	for _, name := range names {
		entries = append(entries, crewTeamSharedPath{Path: name})
	}
	raw, _ := json.Marshal(entries)
	return string(raw)
}

// PLAT-746-1035: unknown/pre-join dates no longer decide sharing. Only a
// real explicit choice overrides the single registry default.
func TestTeamAgentDefaultKeepsExplicitOnlyMe(t *testing.T) {
	for _, value := range []bool{false, true} {
		if crewTeamDefaultInTeam(&value) != value {
			t.Fatal("explicit choice overwritten")
		}
	}
	// #7404 (owner, 12 Dec): a new agent starts Private; sharing it later gives a Summaries-only chat.
	if crewTeamDefaultInTeam(nil) || crewTeamDefaultRule().ChatShare != crewChatShareSummaries {
		t.Fatal("new agent must start Private with a Summaries-only chat rule")
	}
}

// #5277 (owner, 1 Dec): accepting a Team invite into a project already on this Mac. The real join handler refuses a
// project that isn't the person's, is already in a Team or is online, before accepting the invite; a linked project
// keeps its chats, backs up its chat instructions, and its existing agents start Only me.
// #7510: the list of the person's projects suggests the one with the Team's code, refuses one that has its own Team,
// and the join log names the mode.
func TestTeamInviteIntoExistingProjectKeepsAgentsOnlyMe(t *testing.T) {
	desktopTestEnvironment(t)
	logs := captureLogs(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	f, _ := newExternalCrewCommandFixture(t)
	claims := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(t.Context(), UserContextKey, claims)
	roots, err := f.api.crewSyncRoots(ctx, claims, "team")
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, externalCommandCrewSettings+"/product.json", `{"schema_version":1,"product":"work","id":"team","title":"Test Team","session_id":"sess-team","chat_instructions":"my private chat settings"}`)
	main := crewOwnerDefaultChatKey("team", "owner")
	own := productConversationRegistryDocument{Entries: map[string]ProductConversationRecord{
		productConversationRegistryEntryKey(crewProfileID, main):                                 {ProfileID: crewProfileID, ConversationKey: main, SessionID: "own-main", WorkspacePath: externalCommandCrewRoot},
		productConversationRegistryEntryKey(crewProfileID, "team"+codeChatSideMarker+"research"): {ProfileID: crewProfileID, ConversationKey: "team" + codeChatSideMarker + "research", SessionID: "own-research", WorkspacePath: externalCommandCrewRoot},
	}}
	if err = defaultProductConversationRegistryStore().writeDocument(ctx, productConversationRegistryPath("owner"), own); err != nil {
		t.Fatal(err)
	}
	if err = defaultProjectOwners().Register(projectOwnerRecord{Product: crewProfileID, Folder: "invited", OwnerID: "other", ProjectID: "invited"}); err != nil {
		t.Fatal(err)
	}
	remoteTeam := crewTeam{ProjectID: "invited", OwnerID: "other", On: true, Name: "Team example", People: []crewTeamPerson{{UserID: "owner", Invited: true}}, Folder: crewTeamFolder{ID: "invited-files", Folders: []string{"docs"}}, Repos: []string{"example/website"}}
	// The person's project is a checkout of the Team's code.
	if err = os.MkdirAll(filepath.Join(roots.Files, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(roots.Files, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(roots.Files, ".git", "config"), []byte("[remote \"origin\"]\n\turl = git@github.com:Example/website.git\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = writeCrewTeam(remoteTeam); err != nil {
		t.Fatal(err)
	}
	router := mux.NewRouter()
	f.api.registerCrewTeamRoutes(router.PathPrefix("/api").Subrouter())
	accepts := 0
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/invite") {
			accepts++
		}
		router.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), UserContextKey, claims)))
	}))
	defer remote.Close()
	if err = writeDesktopConnections("owner", []desktopConnection{{ID: "saved", Server: remote.URL, Token: "remote-test-session", User: UserInfo{ID: "owner"}}}); err != nil {
		t.Fatal(err)
	}
	request := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r := desktopTestRequest(http.MethodPost, "/api/desktop-connections/saved/crew-teams/invited/join", body, "owner")
		r = mux.SetURLVars(r, map[string]string{"connection": "saved", "project": "invited"})
		f.api.handleDesktopCrewTeamJoin(w, r)
		return w
	}
	// Owner, 7 Dec: choosing where the Team lives is required; no place keeps the invite open.
	if w := request(`{}`); w.Code != 400 || !strings.Contains(w.Body.String(), "folder_required") || accepts != 0 {
		t.Fatalf("join without a place accepted: %d %s", w.Code, w.Body.String())
	}
	if w := request(`{"local_project":"invited"}`); w.Code < 400 || accepts != 0 {
		t.Fatalf("someone else's project accepted: %d %s", w.Code, w.Body.String())
	}
	if err = writeCrewTeamState("team", func(s *crewTeamLocalState) { s.TeamOn = true }); err != nil {
		t.Fatal(err)
	}
	if w := request(`{"local_project":"team"}`); w.Code < 400 || accepts != 0 {
		t.Fatalf("project already in a Team accepted: %d %s", w.Code, w.Body.String())
	}
	listed := func() crewTeamJoinProject {
		t.Helper()
		lw := httptest.NewRecorder()
		lr := desktopTestRequest(http.MethodGet, "/api/desktop-connections/saved/crew-teams/invited/join?name=Invited&projects=1", "", "owner")
		lr = mux.SetURLVars(lr, map[string]string{"connection": "saved", "project": "invited"})
		f.api.handleDesktopCrewTeamJoin(lw, lr)
		var out struct {
			Projects []crewTeamJoinProject `json:"projects"`
		}
		if lw.Code != http.StatusOK || json.Unmarshal(lw.Body.Bytes(), &out) != nil || len(out.Projects) == 0 || out.Projects[0].ProjectID != "team" {
			t.Fatalf("own projects not listed: %d %s", lw.Code, lw.Body.String())
		}
		return out.Projects[0]
	}
	if p := listed(); p.CanJoin || p.Reason != crewTeamJoinOwnTeam {
		t.Fatalf("a project with its own Team was offered: %+v", p)
	}
	if err = writeCrewTeamState("team", func(s *crewTeamLocalState) { s.TeamOn = false }); err != nil {
		t.Fatal(err)
	}
	if err = crewroot.WriteSync("team", crewroot.SyncBinding{Mode: "relay", Side: "local", PairID: "independent", Editing: "local", ConnectionID: "saved", PeerProjectID: "independent-online"}); err != nil {
		t.Fatal(err)
	}
	if w := request(`{"local_project":"team"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "Already online") || accepts != 0 {
		t.Fatalf("online project replaced: %d %s", w.Code, w.Body.String())
	}
	stateRoot, err := crewroot.StateRoot()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(stateRoot, "crew-sync", "team.json")); err != nil {
		t.Fatal(err)
	}
	if p := listed(); !p.CanJoin || !p.SameCode {
		t.Fatalf("the project with the Team's code was not suggested: %+v", p)
	}
	// Choose a folder… (owner, 7 Dec): the server previews a chosen folder. The project's own folder links that
	// project (#5518: found by record.ProjectID); any other folder gets the Team's project there.
	preview := func(folder string) string {
		t.Helper()
		lw := httptest.NewRecorder()
		lr := desktopTestRequest(http.MethodGet, "/api/desktop-connections/saved/crew-teams/invited/join?name=Invited&folder="+url.QueryEscape(folder), "", "owner")
		lr = mux.SetURLVars(lr, map[string]string{"connection": "saved", "project": "invited"})
		f.api.handleDesktopCrewTeamJoin(lw, lr)
		if lw.Code != http.StatusOK {
			t.Fatalf("folder preview refused: %d %s", lw.Code, lw.Body.String())
		}
		return lw.Body.String()
	}
	if body := preview(roots.Files); !strings.Contains(body, `"kind":"link"`) || !strings.Contains(body, `"project_id":"team"`) {
		t.Fatalf("project folder did not link its project: %s", body)
	}
	if body := preview(t.TempDir()); !strings.Contains(body, `"kind":"new"`) || accepts != 0 {
		t.Fatalf("plain folder did not make the Team's project: %s", body)
	}
	reg := &singleToolCaptureRegistrar{}
	if err = f.api.registerCrewTeamChatTool(reg, newProductToolGate(nil), claims, false, "own-main", externalCommandCrewRoot, "", ""); err != nil {
		t.Fatal(err)
	}
	result, err := reg.exec(ctx, map[string]any{"action": "accept", "project": "invited", "into_this_project": true})
	if err != nil || !strings.Contains(result, `"project_id":"team"`) || accepts != 1 {
		t.Fatalf("chat link failed: %s %v accepts=%d", result, err, accepts)
	}
	saved := mustReadCrewTeam(t, "invited")
	count := 0
	for _, agent := range saved.Agents {
		if agent.OwnerID == "owner" {
			count++
			if agent.InTeam {
				t.Fatalf("existing agent %q became shared", agent.Tab)
			}
		}
	}
	if count != 2 {
		t.Fatalf("expected the two existing agents saved Only me, got %d", count)
	}
	if raw, err := os.ReadFile(filepath.Join(roots.Files, "CHAT_INSTRUCTIONS (before team).md")); err != nil || string(raw) != "my private chat settings" {
		t.Fatalf("chat instructions backup missing: %s %v", raw, err)
	}
	if b, err := crewroot.ReadSync("team"); err != nil || b == nil || b.PeerProjectID != "invited" {
		t.Fatal("existing project was not paired")
	}
	if state := readCrewTeamState("team"); state.MemberOf != "invited" {
		t.Fatal("existing project is not the Team's copy")
	}
	if !strings.Contains(logs.String(), "event=joined mode=existing_project suggested=true") {
		t.Fatal("join log must name the mode and whether the suggested project was picked")
	}
	after, err := defaultProductConversationRegistryStore().loadDocument(ctx, productConversationRegistryPath("owner"))
	if err != nil {
		t.Fatal(err)
	}
	for key, entry := range own.Entries {
		if after.Entries[key].SessionID != entry.SessionID {
			t.Fatal("existing chat identity changed")
		}
	}
}
