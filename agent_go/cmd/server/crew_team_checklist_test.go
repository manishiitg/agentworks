package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// PLAT-746-1045: a shared setup grants no membership, file or secret access;
// only a current own agent can fill that person's checklist, never a human,
// another member's attachment or a shared ask.
func TestTeamChecklistUsesCurrentMembershipFilesAndOwnAgent(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	newOwnerVaultFake(t) // setup_get checks requirement metadata, never a real Vault service.
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","products":["work"]},{"id":"other","products":["work"]},{"id":"invited","products":["work"]},{"id":"outsider","products":["work"]},{"id":"team-team","products":["work"]}]}`)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "other")
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}, {UserID: "invited", Invited: true}}, Folder: crewTeamFolder{ID: "shared", Folders: []string{"team"}}, Agents: crewTeamAgentFixtures("team", map[string]map[string]bool{"owner": {"one": true}, "other": {"two": true}})}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	const instructions = "Use the example service and check the result.\n"
	chunkStore, err := crewTeamChunkStore("team")
	if err != nil {
		t.Fatal(err)
	}
	put := func(body, transfer, before string) uint64 {
		t.Helper()
		file, err := chunkReader(strings.NewReader(body), int64(len(body)), false, func(id string, b []byte) error { return putChunk(chunkStore, id, b) })
		if err != nil {
			t.Fatal(err)
		}
		receipt, err := commitCrewTeamChanges(t.Context(), "team", "owner", transfer, crewTransferDigest(transfer), []crewTeamChange{{Path: "team/setup.md", Before: before, After: &file}})
		if err != nil {
			t.Fatal(err)
		}
		return receipt.Revision
	}
	rev := put(instructions, "first", "")
	login := func(person string) *UserClaims {
		return &UserClaims{UserID: person, Username: person, RegisteredClaims: jwt.RegisteredClaims{ID: "login-" + person, ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}}
	}
	owner, member := login("owner"), login("other")
	request := func(c *UserClaims, args map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(args)
		rec := httptest.NewRecorder()
		f.api.handleCrewTeamChecklists(rec, adminRequest(http.MethodPost, "/api/crew-teams/team/checklists", string(raw), c, map[string]string{"project": "team"}))
		return rec
	}
	share := map[string]any{"action": "setup_share", "setup": map[string]any{"title": "Example setup", "instruction": map[string]any{"path": "team/setup.md", "revision": rev}, "items": []any{map[string]any{"label": "Connect"}, map[string]any{"label": "Check"}}, "keys": []any{map[string]any{"name": "EXAMPLE_TOKEN"}, map[string]any{"provider": "example"}}}}
	for _, person := range []string{"outsider", "invited"} {
		if rec := request(login(person), share); rec.Code != 403 {
			t.Fatalf("%s shared without membership: %d %s", person, rec.Code, rec.Body.String())
		}
	}
	rec := request(member, share)
	if rec.Code != 200 {
		t.Fatalf("member share: %d %s", rec.Code, rec.Body.String())
	}
	var saved struct {
		ID       string `json:"setup_id"`
		Revision uint64 `json:"revision"`
	}
	if err = json.Unmarshal(rec.Body.Bytes(), &saved); err != nil || saved.ID == "" {
		t.Fatal(rec.Body.String(), err)
	}
	// The list's counts replace per-row detail fetches; no other person's
	// checklist flags or inactive/invited member identities may leak.
	listed := request(owner, map[string]any{"action": "setup_list"})
	var roster struct {
		Setups []struct {
			People []map[string]any `json:"people"`
		} `json:"setups"`
	}
	if listed.Code != 200 || json.Unmarshal(listed.Body.Bytes(), &roster) != nil || len(roster.Setups) != 1 || len(roster.Setups[0].People) != 2 {
		t.Fatalf("admitted count-only list: %d %s", listed.Code, listed.Body.String())
	}
	for _, person := range roster.Setups[0].People {
		if len(person) != 4 || (person["person_id"] != "owner" && person["person_id"] != "other") {
			t.Fatalf("list exposed more than current-member counts: %#v", person)
		}
	}

	data, err := readCrewChecklists("team")
	if err != nil {
		t.Fatal(err)
	}
	setup := data.Setups[saved.ID]
	dir, _ := crewTeamDir("team")
	raw, err := os.ReadFile(filepath.Join(dir, crewChecklistFile))
	if err != nil || bytes.Contains(raw, []byte(instructions)) {
		t.Fatal("instruction body duplicated in metadata", err)
	}
	get := map[string]any{"action": "setup_get", "setup_id": saved.ID}
	if rec = request(owner, get); rec.Code != 200 || !strings.Contains(rec.Body.String(), instructions[:20]) {
		t.Fatalf("owner get: %d %s", rec.Code, rec.Body.String())
	}
	guarded := crewWriter("other")
	guarded.AccessToken.FileGuard = &wf.FolderGuard{ReadPaths: []string{"other-folder"}}
	if rec = request(guarded, get); rec.Code != 403 {
		t.Fatal("a narrowed connection read instruction text", rec.Body.String())
	}
	if rec = request(guarded, map[string]any{"action": "setup_list"}); rec.Code != 200 || strings.Contains(rec.Body.String(), saved.ID) {
		t.Fatal("file guard leaked setup metadata", rec.Body.String())
	}
	// #3141 The Team kit is one read-only view for current members: the step and the key and sign-in it lists, each
	// with every member's state; never for an outsider or past a narrowed connection's file guard.
	if rec = request(login("outsider"), map[string]any{"action": "setup_kit"}); rec.Code != 403 {
		t.Fatal("an outsider read the Team kit", rec.Body.String())
	}
	if rec = request(guarded, map[string]any{"action": "setup_kit"}); rec.Code != 200 || strings.Contains(rec.Body.String(), saved.ID) {
		t.Fatal("file guard leaked a kit step", rec.Body.String())
	}
	rec = request(member, map[string]any{"action": "setup_kit"})
	var kit crewKitView
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &kit) != nil || len(kit.People) != 2 || !kit.People[0].You || kit.People[0].ID != "other" {
		t.Fatalf("member kit: %d %s", rec.Code, rec.Body.String())
	}
	kinds := map[string]crewKitItem{}
	for _, item := range kit.Items {
		kinds[item.Kind] = item
	}
	if step := kinds["step"]; step.Mine != "missing" || len(step.People) != 2 || step.By == "" || kinds["key"].Name != "EXAMPLE_TOKEN" || kinds["sign_in"].Name != "example" || kit.Missing == 0 || kit.ApplyAsk == "" {
		t.Fatalf("kit items: %s", rec.Body.String())
	}
	// The mutation carries no person or agent ID; a fresh server attachment pins it.
	progress := map[string]any{"action": "setup_checklist", "setup_id": saved.ID, "setup_revision": saved.Revision, "instruction_revision": rev, "done": map[string]bool{setup.Items[0].ID: true}}
	if rec = request(member, progress); rec.Code != 403 {
		t.Fatal("a human filled the checklist", rec.Body.String())
	}
	register := func(c *UserClaims, name string) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"action": "register", "agent_name": name, "device_id": "device", "conversation_id": "chat-" + c.UserID})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/external/v1/agents/app", bytes.NewReader(body)).WithContext(context.WithValue(t.Context(), UserContextKey, c))
		f.api.handleAppAgentRegistration(rec, req)
		if rec.Code != 200 {
			t.Fatalf("own agent registration: %d %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatal(rec.Body.String())
		}
		return out
	}
	owned := register(member, "own-agent")
	foreign := register(owner, "owner-agent")
	progress["agent_name"], progress["attachment_id"] = "owner-agent", foreign["attachment_id"]
	if rec = request(member, progress); rec.Code != 403 {
		t.Fatal("borrowed attachment changed progress", rec.Body.String())
	}
	progress["agent_name"], progress["attachment_id"] = "own-agent", owned["attachment_id"]
	if rec = request(member, progress); rec.Code != 200 {
		t.Fatalf("own agent checklist: %d %s", rec.Code, rec.Body.String())
	}
	// #2827: a source handler test missed the absent canonical catalog entries.
	// Use the real MCP discovery and call path, with the same current attachment.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	srv := serveExternalMCP(t, f.api, member)
	cli := dialExternalMCP(t, ctx, srv.URL+externalMCPPath)
	initializeExternalMCP(t, ctx, cli)
	spec := callRemoteTool(t, ctx, cli, externalMCPToolSpec, map[string]any{"names": "workspace"})
	requireRemoteSuccess(t, spec, "Team setup schema")
	for _, action := range []string{"list", "get", "share", "edit", "checklist", "targets", "apply"} {
		if !strings.Contains(marshalStructured(t, spec), `"team_setup_`+action+`"`) {
			t.Fatalf("Team setup action missing from callable MCP schema: %s", action)
		}
	}
	progress["action"], progress["crew_id"] = "team_setup_checklist", "team"
	progress["done"] = map[string]bool{setup.Items[1].ID: true}
	result := callRemoteTool(t, ctx, cli, externalMCPToolCall, map[string]any{"name": "workspace", "arguments": progress})
	requireRemoteSuccess(t, result, "MCP own progress")
	data, _ = readCrewChecklists("team")
	p := data.Setups[saved.ID].Progress
	if len(p) != 1 || crewChecklistDone(setup, p["other"], rev) != 2 || p["other"].AgentID != owned["agent_id"] {
		t.Fatalf("person, agent or incremental flags lost: %+v", p)
	}
	delete(progress, "crew_id")
	progress["action"] = "setup_checklist"
	// Native tools use their actual current registry session, not agent arguments.
	key := "team" + codeChatSideMarker + "two"
	doc := productConversationRegistryDocument{Entries: map[string]ProductConversationRecord{productConversationRegistryEntryKey(crewProfileID, key): {ProfileID: crewProfileID, ConversationKey: key, SessionID: "session-two", WorkspacePath: externalCommandCrewRoot}}}
	if err = defaultProductConversationRegistryStore().writeDocument(t.Context(), productConversationRegistryPath("other"), doc); err != nil {
		t.Fatal(err)
	}
	reg := &singleToolCaptureRegistrar{}
	if err = f.api.registerCrewTeamChatTool(reg, newProductToolGate(nil), member, false, "session-two", externalCommandCrewRoot, "", ""); err != nil {
		t.Fatal(err)
	}
	progress["done"] = map[string]bool{setup.Items[0].ID: false}
	if _, err = reg.exec(context.WithValue(t.Context(), UserContextKey, member), progress); err != nil {
		t.Fatal("native own progress", err)
	}
	shared := &singleToolCaptureRegistrar{}
	if err = f.api.registerCrewTeamChatTool(shared, newProductToolGate(nil), member, false, "session-two", externalCommandCrewRoot, "owner", "team:chat:two"); err != nil {
		t.Fatal(err)
	}
	if _, err = shared.exec(context.WithValue(t.Context(), UserContextKey, member), progress); err == nil {
		t.Fatal("shared ask filled the runtime owner's checklist")
	}
	// A teammate's ask (no shared sender) must not reach the owner's other Teams through search.
	asked := &singleToolCaptureRegistrar{}
	if err = f.api.registerCrewTeamChatTool(asked, newProductToolGate(nil), member, false, "session-two", externalCommandCrewRoot, "", "team:chat:two"); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"all", "another-team"} {
		if _, err = asked.exec(context.WithValue(t.Context(), UserContextKey, member), map[string]any{"action": "search", "project": target}); err == nil {
			t.Fatalf("teammate's ask searched project=%s outside this Team", target)
		}
	}
	// Real admission is re-evaluated after removal, not a stored setup grant.
	stopCrewUsersForTest(t, externalCommandCrewRoot)
	team.People = nil
	if err = writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if rec = request(member, get); rec.Code != 403 {
		t.Fatal("removed member retained setup access", rec.Body.String())
	}
	refused := callRemoteTool(t, ctx, cli, externalMCPToolCall, map[string]any{"name": "workspace", "arguments": map[string]any{"action": "team_setup_get", "crew_id": "team", "setup_id": saved.ID}})
	requireRemoteError(t, refused, "removed member MCP setup read", "team_setup_refused")
	if rec = request(member, progress); rec.Code != 403 {
		t.Fatal("removed member retained checklist access", rec.Body.String())
	}
	shareCrewUsersForTest(t, externalCommandCrewRoot, "other")
	team.People = []crewTeamPerson{{UserID: "other"}}
	team.On = false
	if err = writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if rec = request(member, get); rec.Code != 403 {
		t.Fatal("off Team admitted a member", rec.Body.String())
	}
	// A valid shared document changed independently: old completion must vanish,
	// stale writes fail, and a fresh check starts with no carried-over flags.
	team.On = true
	if err = writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	state, _ := readCrewTeamCurrentState("team")
	newRev := put("Recheck the changed instructions.\n", "second", state.Versions["team/setup.md"].File.Hash)
	if rec = request(member, progress); rec.Code != 403 {
		t.Fatal("old instructions marked complete", rec.Body.String())
	}
	progress["instruction_revision"] = newRev
	progress["done"] = map[string]bool{setup.Items[0].ID: true}
	if rec = request(member, progress); rec.Code != 200 {
		t.Fatal("fresh instruction check refused", rec.Body.String())
	}
	data, _ = readCrewChecklists("team")
	if got := crewChecklistDone(data.Setups[saved.ID], data.Setups[saved.ID].Progress["other"], newRev); got != 1 {
		t.Fatalf("old completion survived changed instructions: %d", got)
	}
	// Human editors cannot smuggle progress or values into metadata.
	bad := map[string]any{"action": "setup_share", "setup": map[string]any{"progress": map[string]any{"owner": true}}}
	if rec = request(owner, bad); rec.Code != 403 {
		t.Fatal("human-supplied progress accepted", rec.Body.String())
	}
	// Editing uses a compare-and-swap and requires everyone to recheck.
	edit := map[string]any{"action": "setup_edit", "setup_id": saved.ID, "setup_revision": saved.Revision, "setup": crewChecklistInput{Title: "Edited setup", Instruction: crewChecklistInstruction{Path: "team/setup.md", Revision: newRev}, Items: setup.Items}}
	if rec = request(owner, edit); rec.Code != 200 {
		t.Fatal("owner edit", rec.Body.String())
	}
	if rec = request(member, edit); rec.Code != 403 {
		t.Fatal("stale edit overwrote a newer setup", rec.Body.String())
	}
	data, _ = readCrewChecklists("team")
	if len(data.Setups[saved.ID].Progress) != 0 {
		t.Fatal("edit kept stale completion")
	}
	// Removing a Todo takes it off the Team for everyone, so only the Team owner or
	// the person who shared it may do it. Here the member is neither for the owner's setup.
	ownerShare := map[string]any{"action": "setup_share", "setup": crewChecklistInput{Title: "Owner setup", Instruction: crewChecklistInstruction{Path: "team/setup.md", Revision: newRev}, Items: []crewChecklistItem{{Label: "Check"}}}}
	if rec = request(owner, ownerShare); rec.Code != 200 {
		t.Fatal("owner share", rec.Body.String())
	}
	var ownerShared map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &ownerShared)
	ownerSetupID, _ := ownerShared["setup_id"].(string)
	remove := map[string]any{"action": "setup_remove", "setup_id": ownerSetupID, "setup_revision": 1}
	if rec = request(member, remove); rec.Code != 403 || !strings.Contains(rec.Body.String(), "Only the Team owner or the person who shared") {
		t.Fatal("a member removed a setup they did not share", rec.Code, rec.Body.String())
	}
	if rec = request(owner, remove); rec.Code != 200 {
		t.Fatal("owner remove", rec.Body.String())
	}
	data, _ = readCrewChecklists("team")
	if _, ok := data.Setups[ownerSetupID]; ok || len(data.Setups) != 1 {
		t.Fatal("removed setup still listed, or another setup went with it", len(data.Setups))
	}
	// Token scopes remain effective for setup edits as for other Team writes.
	narrow := &UserClaims{UserID: "other", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}, AllCrews: true}}
	if rec = request(narrow, share); rec.Code != 403 {
		t.Fatal("read connection shared a setup", rec.Body.String())
	}
	// #7669: a member can read their Team copy without an agent. Neither
	// agents nor a stale viewer can mark this version read on their behalf.
	const page = "<html><title>Overview</title></html>"
	file, err := chunkReader(strings.NewReader(page), int64(len(page)), false, func(id string, b []byte) error { return putChunk(chunkStore, id, b) })
	if err != nil {
		t.Fatal(err)
	}
	const rel = "team/artifacts/overview.html"
	receipt, err := commitCrewTeamChanges(t.Context(), "team", "owner", "reading", crewTransferDigest("reading"), []crewTeamChange{{Path: rel, After: &file}})
	if err != nil {
		t.Fatal(err)
	}
	// #7683: use the picker and share route, not a direct store write.
	var picker struct {
		Choices []struct {
			Path, Title string
			Revision    uint64
		}
	}
	gotChoices := request(owner, map[string]any{"action": "reading_choices"})
	if gotChoices.Code != 200 || json.Unmarshal(gotChoices.Body.Bytes(), &picker) != nil || len(picker.Choices) != 1 {
		t.Fatal("picker", gotChoices.Code, gotChoices.Body.String())
	}
	choice := picker.Choices[0]
	if choice.Path != rel || choice.Revision != receipt.Revision {
		t.Fatal("wrong copy", choice)
	}
	created := request(owner, map[string]any{"action": "setup_share", "setup": map[string]any{
		"title": choice.Title, "instruction": map[string]any{"path": choice.Path, "revision": choice.Revision},
		"items": []any{map[string]string{"label": "Read the Artifact"}},
	}})
	var reading struct {
		ID string `json:"setup_id"`
	}
	if created.Code != 200 || json.Unmarshal(created.Body.Bytes(), &reading) != nil || reading.ID == "" {
		t.Fatal("share", created.Code, created.Body.String())
	}
	currentSteps, err := readCrewChecklists("team")
	if err != nil {
		t.Fatal(err)
	}
	readStep := currentSteps.Setups[reading.ID]
	remaining := func(person *UserClaims, wantPending bool) int {
		t.Helper()
		res := request(person, map[string]any{"action": "setup_list"})
		var summary struct {
			ToDo   int `json:"to_do"`
			Setups []struct {
				ID               string
				Reading, Pending bool
			}
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &summary) != nil {
			t.Fatal(res.Code, res.Body.String())
		}
		for _, row := range summary.Setups {
			if row.ID == reading.ID && row.Reading && row.Pending == wantPending {
				return summary.ToDo
			}
		}
		t.Fatal("unexpected reading status", res.Body.String())
		return -1
	}
	beforeRead := remaining(member, true)
	beforeOwner := remaining(owner, true)
	argsRead := map[string]any{"action": "reading_open", "setup_id": readStep.ID, "setup_revision": readStep.Revision, "instruction_revision": receipt.Revision}
	if got := request(login("outsider"), argsRead); got.Code != 403 {
		t.Fatal("non-member read the Artifact")
	}
	if got := request(member, argsRead); got.Code != 200 || !strings.Contains(got.Body.String(), "Overview") {
		t.Fatal(got.Code, got.Body.String())
	}
	if _, err := writeCrewChecklistProgress(member, "team", readStep.ID, crewChecklistActor{person: "other", agent: "own"}, readStep.Revision, receipt.Revision, map[string]bool{readStep.Items[0].ID: true}, nil); err == nil || !strings.Contains(err.Error(), "Only a person") {
		t.Fatal("agent acknowledgement", err)
	}
	if remaining(member, true) != beforeRead {
		t.Fatal("opening marked the step read")
	}
	argsRead["action"] = "reading_done"
	argsRead["instruction_revision"] = receipt.Revision + 1
	if got := request(member, argsRead); got.Code != 403 {
		t.Fatal("accepted a stale acknowledgement")
	}
	argsRead["instruction_revision"] = receipt.Revision
	if got := request(member, argsRead); got.Code != 200 {
		t.Fatal(got.Code, got.Body.String())
	}
	if remaining(member, false) != beforeRead-1 || remaining(owner, true) != beforeOwner {
		t.Fatal("read changed the wrong pending count")
	}
	latest, err := readCrewChecklists("team")
	if err != nil {
		t.Fatal(err)
	}
	updatedStep := latest.Setups[readStep.ID]
	if crewChecklistDone(updatedStep, updatedStep.Progress["other"], receipt.Revision) != 1 || len(updatedStep.Progress) != 1 {
		t.Fatal("wrong reading progress")
	}

}

// An MCP or skill is installed in a person's own app, so the Team never reads it: it shows only what that person's own
// agent reported for the current setup revision, and only for names the Todo lists.
func TestChecklistMcpAndSkillStatusIsWhatTheirOwnAgentReported(t *testing.T) {
	team := crewTeam{ProjectID: "team", OwnerID: "owner", People: []crewTeamPerson{{UserID: "other"}}}
	setup := crewChecklist{Title: "Tools", Revision: 3, Items: []crewChecklistItem{{Label: "Check"}}, Keys: []crewChecklistKey{{Name: "deepwiki", Kind: "mcp"}, {Name: "project-memory", Kind: "skill"}}}
	if err := validateCrewChecklist(&setup, nil, team); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []crewChecklistKey{{Name: "x", Kind: "plugin"}, {Kind: "mcp"}, {Name: "deepwiki", Kind: "skill"}, {Name: "x", Provider: "p", Kind: "mcp"}} {
		again := crewChecklist{Title: "Tools", Items: setup.Items, Keys: []crewChecklistKey{{Name: "deepwiki", Kind: "mcp"}, bad}}
		if validateCrewChecklist(&again, nil, team) == nil {
			t.Fatalf("accepted %#v", bad)
		}
	}
	setup.Progress = map[string]crewChecklistProgress{
		"owner": {SetupRevision: 3, InstructionRevision: 9, Installed: map[string]bool{"deepwiki": true, "project-memory": false}},
		"other": {SetupRevision: 2, InstructionRevision: 9, Installed: map[string]bool{"deepwiki": true}}, // an older revision does not count
	}
	var api *StreamingAPI // MCP and skill names need no Vault or Team lookup
	got := api.crewChecklistNeedStates(t.Context(), "team", setup, []string{"owner", "other"}, 9)
	want := map[string][]string{"owner": {"installed", "missing"}, "other": {"unreported", "unreported"}}
	for person, states := range want {
		for i, state := range states {
			if got[person][i].State != state {
				t.Fatalf("%s %s = %q, want %q", person, got[person][i].Name, got[person][i].State, state)
			}
		}
	}
}

// #5918: skipping an undone Team kit setup removes it from the member's to-do and kit missing counts without marking
// items done, persists across setup edits, and rejects cross-person/read-only/already-done attempts.
func TestCrewChecklistSkipClearsToDoWithoutCompletingAndSurvivesEdit(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	newOwnerVaultFake(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","products":["work"]},{"id":"other","products":["work"]},{"id":"team-team","products":["work"]}]}`)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "other")
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}}, Folder: crewTeamFolder{ID: "shared", Folders: []string{"team"}}, Agents: crewTeamAgentFixtures("team", map[string]map[string]bool{"owner": {"one": true}, "other": {"two": true}})}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	chunkStore, err := crewTeamChunkStore("team")
	if err != nil {
		t.Fatal(err)
	}
	file, err := chunkReader(strings.NewReader("Run the local setup.\n"), int64(len("Run the local setup.\n")), false, func(id string, b []byte) error { return putChunk(chunkStore, id, b) })
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := commitCrewTeamChanges(t.Context(), "team", "owner", "first", crewTransferDigest("first"), []crewTeamChange{{Path: "team/setup.md", After: &file}})
	if err != nil {
		t.Fatal(err)
	}
	login := func(person string) *UserClaims {
		return &UserClaims{UserID: person, Username: person, RegisteredClaims: jwt.RegisteredClaims{ID: "login-" + person, ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}}
	}
	owner, member := login("owner"), login("other")
	request := func(c *UserClaims, args map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(args)
		rec := httptest.NewRecorder()
		f.api.handleCrewTeamChecklists(rec, adminRequest(http.MethodPost, "/api/crew-teams/team/checklists", string(raw), c, map[string]string{"project": "team"}))
		return rec
	}

	// Share a setup with one item.
	rec := request(owner, map[string]any{"action": "setup_share", "setup": crewChecklistInput{Title: "Run locally", Instruction: crewChecklistInstruction{Path: "team/setup.md", Revision: receipt.Revision}, Items: []crewChecklistItem{{Label: "Start server"}}}})
	if rec.Code != 200 {
		t.Fatal("share:", rec.Code, rec.Body.String())
	}
	var shared map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &shared)
	setupID, _ := shared["setup_id"].(string)

	// Member skips it: to_do drops to 0, done stays 0, skipped is true, kit state is skipped and missing is 0.
	if rec = request(member, map[string]any{"action": "setup_skip", "setup_id": setupID, "skip": true}); rec.Code != 200 {
		t.Fatal("skip:", rec.Code, rec.Body.String())
	}
	rec = request(member, map[string]any{"action": "setup_list"})
	var listResp struct {
		ToDo   int `json:"to_do"`
		Setups []struct {
			ID      string `json:"id"`
			Done    int    `json:"done"`
			Skipped bool   `json:"skipped"`
		} `json:"setups"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if listResp.ToDo != 0 || len(listResp.Setups) != 1 || listResp.Setups[0].Done != 0 || !listResp.Setups[0].Skipped {
		t.Fatalf("after skip list = %+v", listResp)
	}
	kitOut, err := f.api.crewChecklistAction(t.Context(), member, "team", "setup_kit", map[string]any{}, crewChecklistActor{})
	if err != nil {
		t.Fatal("setup_kit:", err)
	}
	kitView := kitOut.(crewKitView)
	if kitView.Missing != 0 || kitView.Have != 0 {
		t.Fatalf("after skip kit counts = have:%d missing:%d", kitView.Have, kitView.Missing)
	}
	foundSkipped := false
	for _, item := range kitView.Items {
		if item.ID == "step:"+setupID && item.Mine == "skipped" {
			foundSkipped = true
		}
	}
	if !foundSkipped {
		t.Fatalf("expected step:%s mine=skipped in kit items: %+v", setupID, kitView.Items)
	}

	// Owner edits the setup: member's Skip survives the edit while completion never carries over.
	if rec = request(owner, map[string]any{"action": "setup_edit", "setup_id": setupID, "setup_revision": 1, "setup": crewChecklistInput{Title: "Run locally v2", Instruction: crewChecklistInstruction{Path: "team/setup.md", Revision: receipt.Revision}, Items: []crewChecklistItem{{Label: "Start server"}}}}); rec.Code != 200 {
		t.Fatal("edit:", rec.Code, rec.Body.String())
	}
	rec = request(member, map[string]any{"action": "setup_list"})
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if listResp.ToDo != 0 || !listResp.Setups[0].Skipped {
		t.Fatalf("skip did not survive edit: %+v", listResp)
	}

	// Member undoes skip: back on to-do list.
	if rec = request(member, map[string]any{"action": "setup_skip", "setup_id": setupID, "skip": false}); rec.Code != 200 {
		t.Fatal("undo skip:", rec.Code, rec.Body.String())
	}
	rec = request(member, map[string]any{"action": "setup_list"})
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if listResp.ToDo != 1 || listResp.Setups[0].Skipped {
		t.Fatalf("after undo list = %+v", listResp)
	}

	// Shared-turn / read-only refusals.
	if _, err = f.api.crewChecklistChat(t.Context(), member, nil, "team", "team", "session", "owner", "team:chat:one", false, "setup_skip", map[string]any{"setup_id": setupID, "skip": true}); err == nil {
		t.Fatal("shared sender skipped member setup")
	}
	narrow := &UserClaims{UserID: "other", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}, AllCrews: true}}
	if rec = request(narrow, map[string]any{"action": "setup_skip", "setup_id": setupID, "skip": true}); rec.Code != 403 {
		t.Fatal("read-only token skipped setup:", rec.Code, rec.Body.String())
	}

	// Already-done setup cannot be skipped.
	data, _ := readCrewChecklists("team")
	setup := data.Setups[setupID]
	if _, err = writeCrewChecklistProgress(member, "team", setupID, crewChecklistActor{person: "other", agent: "own"}, setup.Revision, receipt.Revision, map[string]bool{setup.Items[0].ID: true}, nil); err != nil {
		t.Fatal("mark done:", err)
	}
	if rec = request(member, map[string]any{"action": "setup_skip", "setup_id": setupID, "skip": true}); rec.Code != 403 {
		t.Fatal("completed setup was skipped:", rec.Code, rec.Body.String())
	}
}

// Live log, 15 Dec: an online project's co-owner was refused the Team panel's setup list (403 on every poll) because
// only the owner or a member of a Team that is on was admitted. Co-owners work in the project, so they read it while
// the Team is on; while it is off the panel does not ask (owner, 15 Dec).
func TestTeamChecklistAdmitsOnlineCoOwnerWhileTeamIsOn(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","products":["work"]},{"id":"other","products":["work"]},{"id":"outsider","products":["work"]}]}`)
	activateTestAccounts(t, "other")
	if _, err := defaultProjectOwners().AddCoOwner("work", "test-team", "other"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()
	list := func(person string) int {
		claims := &UserClaims{UserID: person, Username: person, RegisteredClaims: jwt.RegisteredClaims{ID: "login-" + person, ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}}
		rec := httptest.NewRecorder()
		f.api.handleCrewTeamChecklists(rec, adminRequest(http.MethodGet, "/api/crew-teams/team/checklists", "", claims, map[string]string{"project": "team"}))
		return rec.Code
	}
	// Team off, and no shared folder (a live project's team.json): an empty list for everyone, never a refusal.
	if err := writeCrewTeamAgentFixture(crewTeam{ProjectID: "team", OwnerID: "owner"}); err != nil {
		t.Fatal(err)
	}
	for _, person := range []string{"owner", "other", "outsider"} {
		if code := list(person); code != 200 {
			t.Fatalf("%s, Team off: %d, want an empty list", person, code)
		}
	}
	if err := writeCrewTeamAgentFixture(crewTeam{ProjectID: "team", OwnerID: "owner", On: true, Folder: crewTeamFolder{ID: "shared", Folders: []string{"team"}}}); err != nil {
		t.Fatal(err)
	}
	if code := list("other"); code != 200 {
		t.Fatalf("online co-owner, Team on: %d", code)
	}
	if code := list("outsider"); code != 403 {
		t.Fatalf("someone outside the project read its setups: %d", code)
	}
}
