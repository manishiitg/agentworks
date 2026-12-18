package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/brainrepo"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/mcpagent/oauth"
)

func createLocalBareGitRepoForBrainTest(t *testing.T, files map[string]string) string {
	t.Helper()
	work := filepath.Join(t.TempDir(), "work")
	bare := filepath.Join(t.TempDir(), "origin.git")
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	run(work, "init", "-b", "main")
	for rel, content := range files {
		full := filepath.Join(work, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run(work, "add", ".")
	run(work, "commit", "-m", "initial")
	run(filepath.Dir(bare), "clone", "--bare", work, bare)
	return bare
}

func seedFakeGitHubConnectionForBrainTest(t *testing.T, person, id, secretName string) {
	t.Helper()
	rec := githubAccountRecord{
		ID:         id,
		Login:      person + "-gh",
		SecretName: secretName,
		VaultID:    "v-" + person,
	}
	path := githubConnectionPath(person, id)
	if path == "" {
		t.Fatalf("invalid github connection id %q", id)
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := oauth.WriteTokenFile(path, raw); err != nil {
		t.Fatalf("write fake github connection for %s: %v", person, err)
	}
}

func resetBrainRepoSingletonsForTest(t *testing.T, fakeGitHubBaseURL string, remotes map[string]string) {
	t.Helper()
	brainDir := t.TempDir()
	t.Setenv("AGENTWORKS_BRAIN_REPOS_DIR", brainDir)
	oldAPI := githubAPIURL
	githubAPIURL = fakeGitHubBaseURL

	brainRepoInstance.Lock()
	oldBase := brainRepoInstance.baseDir
	oldMgr := brainRepoInstance.manager
	oldChecker := brainRepoInstance.checker
	mgr := brainrepo.NewManager(brainDir)
	mgr.RemoteURLOverride = func(slug string) string {
		return remotes[strings.ToLower(slug)]
	}
	brainRepoInstance.baseDir = brainDir
	brainRepoInstance.manager = mgr
	brainRepoInstance.checker = brainrepo.NewAccessChecker(fakeGitHubBaseURL, 0)
	brainRepoInstance.Unlock()

	t.Cleanup(func() {
		githubAPIURL = oldAPI
		brainRepoInstance.Lock()
		brainRepoInstance.baseDir = oldBase
		brainRepoInstance.manager = oldMgr
		brainRepoInstance.checker = oldChecker
		brainRepoInstance.Unlock()
	})
}

func TestPersonalBrainSourcesIsolationTwoUsersHTTPAndTools(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	resetCompanyBrainStoreForTest()
	t.Cleanup(resetCompanyBrainStoreForTest)

	// Fake GitHub repos on local disk.
	alicePersonalRemote := createLocalBareGitRepoForBrainTest(t, map[string]string{
		"README.md":         "# Alice Private Notes\nPersonal journal.\n",
		"notes/strategy.md": "Alice personal secret keyword: moonbeam-private-9031.\n",
	})
	orgHandbookRemote := createLocalBareGitRepoForBrainTest(t, map[string]string{
		"README.md":     "# Example Org Handbook\nCompany policies.\n",
		"policy/ops.md": "Shared org keyword: moonbeam-shared-9031 and release checklist.\n",
	})

	// Per-token repo permissions with dynamic revocation support.
	var permMu sync.RWMutex
	perms := map[string]map[string]bool{
		"tok-alice": {
			"alice-org/private-notes": true,
			"example-org/handbook":    true,
		},
		"tok-bob": {
			"example-org/handbook": true,
		},
	}
	fakeGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		slug := strings.ToLower(strings.TrimPrefix(r.URL.Path, "/repos/"))
		permMu.RLock()
		allowed := perms[tok][slug]
		permMu.RUnlock()
		if !allowed {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"Not Found"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"private":     true,
			"permissions": map[string]bool{"pull": true, "push": false, "admin": false},
		})
	}))
	t.Cleanup(fakeGH.Close)

	resetBrainRepoSingletonsForTest(t, fakeGH.URL, map[string]string{
		"alice-org/private-notes": alicePersonalRemote,
		"example-org/handbook":    orgHandbookRemote,
	})

	oldTokenVal := githubTokenValue
	githubTokenValue = func(rec *githubAccountRecord) string {
		if rec == nil {
			return ""
		}
		switch rec.SecretName {
		case "ALICE_GH_TOKEN":
			return "tok-alice"
		case "BOB_GH_TOKEN":
			return "tok-bob"
		default:
			return ""
		}
	}
	t.Cleanup(func() { githubTokenValue = oldTokenVal })

	seedFakeGitHubConnectionForBrainTest(t, "alice", "11111111111111111111111111111111", "ALICE_GH_TOKEN")
	seedFakeGitHubConnectionForBrainTest(t, "bob", "22222222222222222222222222222222", "BOB_GH_TOKEN")

	// Set up an online Crew project owned by "owner"; "alice" and "bob" are project Users (not owners/admins);
	// "charlie" is an outsider with no project access.
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","email":"owner@example.com","role":"member","products":["work"]},
		{"id":"alice","username":"alice","email":"alice@example.com","role":"member","products":["work"]},
		{"id":"bob","username":"bob","email":"bob@example.com","role":"member","products":["work"]},
		{"id":"charlie","username":"charlie","email":"charlie@example.com","role":"member","products":["work"]}
	]}`)
	activateTestAccounts(t, "owner", "alice", "bob", "charlie")
	for _, u := range []string{"alice", "bob"} {
		if _, err := defaultProjectOwners().AddUser(crewProfileID, "test-team", u); err != nil {
			t.Fatal(err)
		}
	}
	resetCrewOwnerCache()

	createChat := func(user, rawID, title string) ProductConversationRecord {
		t.Helper()
		profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, user)
		if err != nil {
			t.Fatal(err)
		}
		ctx := internalBotRequestContext(t.Context(), user)
		key := "team" + codeChatSideMarker + rawID
		binding, _, err := resolveConversationBindingForUser(ctx, user, profile, key)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, user, profile, binding, "")
		if err != nil {
			t.Fatal(err)
		}
		crewServerRegisterNewAgent(ctx, "team", user, key, title)
		return rec
	}

	alicePrivChat := createChat("alice", "priv1", "Alice Private")
	alicePairedChat := createChat("alice", "paired1", "Alice Paired")

	// Pair alicePairedChat with the Team so others can read it.
	savedTeam, err := readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	reg, ok := savedTeam.registeredAgent("alice", alicePairedChat.ConversationKey)
	if !ok {
		t.Fatal("expected registered agent for alicePairedChat")
	}
	reg.InTeam = true
	savedTeam.Agents[reg.ID] = reg
	if err := writeCrewTeamAgentFixture(savedTeam); err != nil {
		t.Fatal(err)
	}

	// Seed one Organization repo (accessible to both Alice and Bob).
	rawOrg, _ := json.Marshal(companyBrainReposState{
		Repos: []orgBrainRepo{
			{Repo: "example-org/handbook", Description: "Org handbook", Access: orgBrainAccessEveryone},
		},
	})
	if err := os.WriteFile(companyBrainReposPath(), rawOrg, 0o600); err != nil {
		t.Fatal(err)
	}
	resetCompanyBrainStoreForTest()

	mgr, err := brainRepoManager()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Sync(context.Background(), "example-org/handbook", "tok-alice", true); err != nil {
		t.Fatalf("sync org handbook: %v", err)
	}

	// 1. Alice (non-owner project Member) adds a personal repo via agent tool in a PROVEN PRIVATE chat.
	markPrivateBrainTurn(alicePrivChat.SessionID, "alice", externalCommandCrewRoot, alicePrivChat.ConversationKey, true)
	t.Cleanup(func() { privateBrainTurns.Delete(alicePrivChat.SessionID) })

	privCtx := context.WithValue(
		context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "alice", Username: "alice"}),
		common.ChatSessionIDKey, alicePrivChat.SessionID,
	)
	_, privExecs, _ := createBrainRepoTools("alice", alicePrivChat.SessionID, externalCommandCrewRoot, false)
	brainReposExec := privExecs[toolBrainRepos].(func(context.Context, map[string]interface{}) (string, error))
	brainSearchExec := privExecs[toolBrainSearch].(func(context.Context, map[string]interface{}) (string, error))

	// Project-scope add is still refused for non-owner Alice.
	if _, err := brainReposExec(privCtx, map[string]interface{}{
		"action": "add",
		"scope":  "project",
		"repo":   "alice-org/private-notes",
	}); err == nil {
		t.Fatalf("expected project-scope add by non-owner Alice to fail")
	}

	// Personal-scope add succeeds for non-owner Alice in her private chat (no project admin needed).
	addRes, err := brainReposExec(privCtx, map[string]interface{}{
		"action":      "add",
		"scope":       "personal",
		"repo":        "alice-org/private-notes",
		"description": "My private notes",
	})
	if err != nil {
		t.Fatalf("personal add in private chat failed: %v", err)
	}
	if !strings.Contains(addRes, `"scope":"personal"`) || !strings.Contains(addRes, `"alice-org/private-notes"`) {
		t.Fatalf("unexpected personal add result: %s", addRes)
	}

	// Verify personal repo was NOT added to project manifest, standard effectiveBrainRepos,
	// ## Connected here prompt, Landlock/native mount paths, or Team Brain UI items.
	if projRepos := projectBrainRepos(context.Background(), externalCommandCrewRoot); len(projRepos) != 0 {
		t.Fatalf("personal repo leaked into project manifest: %v", projRepos)
	}
	if stdRepos := effectiveBrainRepos(context.Background(), "alice", externalCommandCrewRoot); len(stdRepos) != 1 || stdRepos[0].Repo != "example-org/handbook" {
		t.Fatalf("standard effectiveBrainRepos leaked personal repo: %+v", stdRepos)
	}
	if promptLine := connectedBrainReposPromptLine(context.Background(), "alice", externalCommandCrewRoot); strings.Contains(promptLine, "private-notes") {
		t.Fatalf("personal repo leaked into ## Connected here prompt: %s", promptLine)
	}
	if readPaths, _ := authorizedBrainMirrorReadPaths(context.Background(), "alice", externalCommandCrewRoot); slices.ContainsFunc(readPaths, func(p string) bool { return strings.Contains(p, "private-notes") }) {
		t.Fatalf("personal repo leaked into Landlock/native mount paths: %v", readPaths)
	}
	if teamItems := teamBrainUIItems(context.Background(), "alice", ""); slices.ContainsFunc(teamItems, func(i brainRepoUIItem) bool { return strings.Contains(i.Repo, "private-notes") }) {
		t.Fatalf("personal repo leaked into teamBrainUIItems: %+v", teamItems)
	}

	// 2. Private chat tool list & search see BOTH org + personal repos with source provenance.
	listRes, err := brainReposExec(privCtx, map[string]interface{}{"action": "list"})
	if err != nil {
		t.Fatalf("private list failed: %v", err)
	}
	if !strings.Contains(listRes, `"alice-org/private-notes"`) || !strings.Contains(listRes, `"source":"personal"`) || !strings.Contains(listRes, `"can_manage_personal":true`) {
		t.Fatalf("expected personal repo in private chat list: %s", listRes)
	}

	searchRes, err := brainSearchExec(privCtx, map[string]interface{}{"query": "moonbeam-private-9031"})
	if err != nil {
		t.Fatalf("private brain_search failed: %v", err)
	}
	if !strings.Contains(searchRes, `"alice-org/private-notes"`) || !strings.Contains(searchRes, `"source":"personal"`) {
		t.Fatalf("expected personal hit in private chat brain_search: %s", searchRes)
	}

	// 3. Paired chat (even when typed by Alice!) MUST fail closed and exclude personal repos.
	markPrivateBrainTurn(alicePairedChat.SessionID, "alice", externalCommandCrewRoot, alicePairedChat.ConversationKey, true)
	t.Cleanup(func() { privateBrainTurns.Delete(alicePairedChat.SessionID) })
	pairedCtx := context.WithValue(
		context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "alice", Username: "alice"}),
		common.ChatSessionIDKey, alicePairedChat.SessionID,
	)
	_, pairedExecs, _ := createBrainRepoTools("alice", alicePairedChat.SessionID, externalCommandCrewRoot, false)
	pairedReposExec := pairedExecs[toolBrainRepos].(func(context.Context, map[string]interface{}) (string, error))
	pairedSearchExec := pairedExecs[toolBrainSearch].(func(context.Context, map[string]interface{}) (string, error))

	pairedList, err := pairedReposExec(pairedCtx, map[string]interface{}{"action": "list"})
	if err != nil {
		t.Fatalf("paired list failed: %v", err)
	}
	if strings.Contains(pairedList, "private-notes") || !strings.Contains(pairedList, `"personal_included":false`) {
		t.Fatalf("personal repo leaked into paired chat list: %s", pairedList)
	}
	if _, err := pairedReposExec(pairedCtx, map[string]interface{}{"action": "add", "scope": "personal", "repo": "alice-org/another"}); err == nil {
		t.Fatalf("expected personal add in paired chat to be refused")
	}
	pairedSearch, err := pairedSearchExec(pairedCtx, map[string]interface{}{"query": "moonbeam-private-9031"})
	if err != nil {
		t.Fatalf("paired search failed: %v", err)
	}
	if strings.Contains(pairedSearch, "private-notes") || strings.Contains(pairedSearch, "moonbeam-private-9031") {
		t.Fatalf("personal search result leaked into paired chat: %s", pairedSearch)
	}
	if _, err := pairedSearchExec(pairedCtx, map[string]interface{}{"query": "moonbeam", "repo": "alice-org/private-notes"}); err == nil {
		t.Fatalf("expected personal repo filter in paired chat to be refused")
	}

	// 4. Workflow mode and external MCP/CLI bridge MUST fail closed (no personal repos).
	_, wfExecs, _ := createBrainRepoTools("alice", alicePrivChat.SessionID, externalCommandCrewRoot, true)
	wfReposExec := wfExecs[toolBrainRepos].(func(context.Context, map[string]interface{}) (string, error))
	wfList, err := wfReposExec(privCtx, map[string]interface{}{"action": "list"})
	if err != nil {
		t.Fatalf("workflow list failed: %v", err)
	}
	if strings.Contains(wfList, "private-notes") {
		t.Fatalf("personal repo leaked into workflow tool list: %s", wfList)
	}
	extAddRec := httptest.NewRecorder()
	extAddReq := httptest.NewRequest(http.MethodPost, "/api/external/v1/call", nil).WithContext(
		context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "alice", Username: "alice"}),
	)
	f.api.externalBrainReposCall(extAddRec, extAddReq, map[string]any{"crew_id": "team", "action": "add", "scope": "personal", "repo": "alice-org/private-notes"})
	if extAddRec.Code != http.StatusForbidden {
		t.Fatalf("expected external personal add to return 403, got %d: %s", extAddRec.Code, extAddRec.Body.String())
	}

	// 5. HTTP GET /api/brain-repos & POST /api/brain-repos/search:
	//    - Alice sees org + personal
	//    - Bob NEVER sees Alice's personal repo and gets 403 when filtering by Alice's personal repo
	//    - Outsider Charlie gets 403 on workspace access
	withUser := func(req *http.Request, user string) *http.Request {
		return req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
	}

	aliceGetRec := httptest.NewRecorder()
	f.api.handleBrainRepos(aliceGetRec, withUser(httptest.NewRequest(http.MethodGet, "/api/brain-repos?workspace_path="+externalCommandCrewRoot, nil), "alice"))
	if aliceGetRec.Code != http.StatusOK {
		t.Fatalf("Alice GET /api/brain-repos = %d %s", aliceGetRec.Code, aliceGetRec.Body.String())
	}
	if !strings.Contains(aliceGetRec.Body.String(), `"alice-org/private-notes"`) || !strings.Contains(aliceGetRec.Body.String(), `"source":"personal"`) {
		t.Fatalf("Alice GET /api/brain-repos missing personal source: %s", aliceGetRec.Body.String())
	}

	bobGetRec := httptest.NewRecorder()
	f.api.handleBrainRepos(bobGetRec, withUser(httptest.NewRequest(http.MethodGet, "/api/brain-repos?workspace_path="+externalCommandCrewRoot, nil), "bob"))
	if bobGetRec.Code != http.StatusOK {
		t.Fatalf("Bob GET /api/brain-repos = %d %s", bobGetRec.Code, bobGetRec.Body.String())
	}
	if strings.Contains(bobGetRec.Body.String(), "private-notes") {
		t.Fatalf("Alice personal repo leaked into Bob GET /api/brain-repos: %s", bobGetRec.Body.String())
	}

	bobSearchBody, _ := json.Marshal(map[string]any{"workspace_path": externalCommandCrewRoot, "query": "moonbeam-private-9031"})
	bobSearchRec := httptest.NewRecorder()
	f.api.handleBrainReposSearch(bobSearchRec, withUser(httptest.NewRequest(http.MethodPost, "/api/brain-repos/search", bytes.NewReader(bobSearchBody)), "bob"))
	if bobSearchRec.Code != http.StatusOK {
		t.Fatalf("Bob search = %d %s", bobSearchRec.Code, bobSearchRec.Body.String())
	}
	if strings.Contains(bobSearchRec.Body.String(), "private-notes") || strings.Contains(bobSearchRec.Body.String(), "moonbeam-private-9031") {
		t.Fatalf("Alice personal hit leaked into Bob search: %s", bobSearchRec.Body.String())
	}

	bobProbeBody, _ := json.Marshal(map[string]any{"workspace_path": externalCommandCrewRoot, "query": "moonbeam", "repo": "alice-org/private-notes"})
	bobProbeRec := httptest.NewRecorder()
	f.api.handleBrainReposSearch(bobProbeRec, withUser(httptest.NewRequest(http.MethodPost, "/api/brain-repos/search", bytes.NewReader(bobProbeBody)), "bob"))
	if bobProbeRec.Code != http.StatusForbidden {
		t.Fatalf("Bob probing Alice personal repo via search repo filter got %d, want 403: %s", bobProbeRec.Code, bobProbeRec.Body.String())
	}

	charlieGetRec := httptest.NewRecorder()
	f.api.handleBrainRepos(charlieGetRec, withUser(httptest.NewRequest(http.MethodGet, "/api/brain-repos?workspace_path="+externalCommandCrewRoot, nil), "charlie"))
	if charlieGetRec.Code != http.StatusForbidden {
		t.Fatalf("outsider Charlie GET /api/brain-repos got %d, want 403", charlieGetRec.Code)
	}
	charlieSearchBody, _ := json.Marshal(map[string]any{"workspace_path": externalCommandCrewRoot, "query": "moonbeam"})
	charlieSearchRec := httptest.NewRecorder()
	f.api.handleBrainReposSearch(charlieSearchRec, withUser(httptest.NewRequest(http.MethodPost, "/api/brain-repos/search", bytes.NewReader(charlieSearchBody)), "charlie"))
	if charlieSearchRec.Code != http.StatusForbidden {
		t.Fatalf("outsider Charlie POST /api/brain-repos/search got %d, want 403", charlieSearchRec.Code)
	}

	// 6. Access revoked on GitHub -> search returns 0 hits + skipped_repos, GET scrubs cached mirror metadata,
	//    and Alice can STILL remove her revoked personal source without project admin!
	permMu.Lock()
	perms["tok-alice"]["alice-org/private-notes"] = false
	permMu.Unlock()
	brainRepoAccessChecker().InvalidateUser("alice")

	aliceRevokedSearchBody, _ := json.Marshal(map[string]any{"workspace_path": externalCommandCrewRoot, "query": "moonbeam-private-9031"})
	aliceRevokedSearchRec := httptest.NewRecorder()
	f.api.handleBrainReposSearch(aliceRevokedSearchRec, withUser(httptest.NewRequest(http.MethodPost, "/api/brain-repos/search", bytes.NewReader(aliceRevokedSearchBody)), "alice"))
	if aliceRevokedSearchRec.Code != http.StatusOK {
		t.Fatalf("Alice revoked search = %d %s", aliceRevokedSearchRec.Code, aliceRevokedSearchRec.Body.String())
	}
	if strings.Contains(aliceRevokedSearchRec.Body.String(), "moonbeam-private-9031") {
		t.Fatalf("revoked personal repo still returned cached search content: %s", aliceRevokedSearchRec.Body.String())
	}
	if !strings.Contains(aliceRevokedSearchRec.Body.String(), `"skipped_repos"`) || !strings.Contains(aliceRevokedSearchRec.Body.String(), `"github_404"`) {
		t.Fatalf("expected skipped_repos github_404 after revocation: %s", aliceRevokedSearchRec.Body.String())
	}

	aliceRevokedGetRec := httptest.NewRecorder()
	f.api.handleBrainRepos(aliceRevokedGetRec, withUser(httptest.NewRequest(http.MethodGet, "/api/brain-repos?workspace_path="+externalCommandCrewRoot, nil), "alice"))
	var revokedResp struct {
		Repos []brainRepoUIItem `json:"repos"`
	}
	if err := json.Unmarshal(aliceRevokedGetRec.Body.Bytes(), &revokedResp); err != nil {
		t.Fatalf("decode revokedResp: %v", err)
	}
	foundPersonal := false
	for _, item := range revokedResp.Repos {
		if item.Repo == "alice-org/private-notes" {
			foundPersonal = true
			if item.Access.Pull {
				t.Fatalf("expected Access.Pull=false after revocation")
			}
			if item.LocalPath != "" || item.ReadmeSummary != "" || item.HeadSHA != "" || item.Synced || item.FTSDocCount != 0 {
				t.Fatalf("revoked repo leaked cached mirror metadata: %+v", item)
			}
		}
	}
	if !foundPersonal {
		t.Fatalf("expected revoked personal repo row to remain manageable for removal")
	}

	removeBody, _ := json.Marshal(map[string]any{"workspace_path": externalCommandCrewRoot, "action": "remove", "scope": "personal", "repo": "alice-org/private-notes"})
	removeRec := httptest.NewRecorder()
	f.api.handleBrainRepos(removeRec, withUser(httptest.NewRequest(http.MethodPost, "/api/brain-repos", bytes.NewReader(removeBody)), "alice"))
	if removeRec.Code != http.StatusOK {
		t.Fatalf("Alice personal remove after revocation = %d %s", removeRec.Code, removeRec.Body.String())
	}
	if remaining := personalBrainRepos("alice"); len(remaining) != 0 {
		t.Fatalf("expected 0 personal repos after removal, got %+v", remaining)
	}
}

func TestPersonalBrainCoOwnerOnlineProjectFailsClosed(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")

	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"coowner","username":"coowner","role":"member","products":["work"]}
	]}`)
	activateTestAccounts(t, "owner", "coowner")
	if _, err := defaultProjectOwners().AddCoOwner(crewProfileID, "test-team", "coowner"); err != nil {
		t.Fatalf("add co-owner: %v", err)
	}
	resetCrewOwnerCache()

	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	ctx := internalBotRequestContext(t.Context(), "owner")
	key := "team" + codeChatSideMarker + "owner-main"
	binding, _, err := resolveConversationBindingForUser(ctx, "owner", profile, key)
	if err != nil {
		t.Fatal(err)
	}
	ownerChat, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	markPrivateBrainTurn(ownerChat.SessionID, "owner", externalCommandCrewRoot, ownerChat.ConversationKey, true)
	t.Cleanup(func() { privateBrainTurns.Delete(ownerChat.SessionID) })

	ok, reason := privatePersonalBrainAllowed(context.Background(), "owner", ownerChat.SessionID, externalCommandCrewRoot)
	if ok || reason != "co_owner_reads_chat" {
		t.Fatalf("co-owned online chat privatePersonalBrainAllowed = (%v, %q), want (false, co_owner_reads_chat)", ok, reason)
	}
}

func TestPersonalBrainDeduplicationAcrossSharedAndPersonal(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", stateDir)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	resetCompanyBrainStoreForTest()
	t.Cleanup(resetCompanyBrainStoreForTest)

	rawOrg, _ := json.Marshal(companyBrainReposState{
		Repos: []orgBrainRepo{
			{Repo: "example-org/shared-handbook", Description: "Org handbook", Access: orgBrainAccessEveryone},
		},
	})
	if err := os.WriteFile(filepath.Join(stateDir, companyBrainReposFile), rawOrg, 0o600); err != nil {
		t.Fatal(err)
	}

	// Alice also attaches the same slug (different case) plus one personal-only repo.
	if _, _, err := addPersonalBrainRepo("alice", "EXAMPLE-ORG/SHARED-HANDBOOK", "Personal note"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := addPersonalBrainRepo("alice", "alice-org/journal", "Journal"); err != nil {
		t.Fatal(err)
	}

	// Standard 3-source resolver excludes personal-only and keeps sources=["organization"].
	std := effectiveBrainRepos(context.Background(), "alice", "")
	if len(std) != 1 || std[0].Repo != "example-org/shared-handbook" || !reflect.DeepEqual(std[0].Sources, []string{brainSourceOrganization}) {
		t.Fatalf("standard effectiveBrainRepos = %+v", std)
	}

	// Viewer-private resolver deduplicates overlapping slug preserving organization primary + both sources.
	withPersonal := effectiveBrainReposWithPersonal(context.Background(), "alice", "")
	if len(withPersonal) != 2 {
		t.Fatalf("effectiveBrainReposWithPersonal = %+v, want 2 deduplicated entries", withPersonal)
	}
	if withPersonal[0].Repo != "alice-org/journal" || withPersonal[0].Source != brainSourcePersonal || !reflect.DeepEqual(withPersonal[0].Sources, []string{brainSourcePersonal}) {
		t.Fatalf("withPersonal[0] = %+v", withPersonal[0])
	}
	if withPersonal[1].Repo != "example-org/shared-handbook" || withPersonal[1].Source != brainSourceOrganization || !reflect.DeepEqual(withPersonal[1].Sources, []string{brainSourceOrganization, brainSourcePersonal}) {
		t.Fatalf("withPersonal[1] = %+v", withPersonal[1])
	}

	// Removing personal attachment leaves the organization repo intact.
	if _, _, removed, err := removePersonalBrainRepo("alice", "example-org/shared-handbook"); err != nil || !removed {
		t.Fatalf("removePersonalBrainRepo = removed:%v err:%v", removed, err)
	}
	after := effectiveBrainReposWithPersonal(context.Background(), "alice", "")
	if len(after) != 2 || !reflect.DeepEqual(after[1].Sources, []string{brainSourceOrganization}) {
		t.Fatalf("after removing personal overlap = %+v", after)
	}
}

func TestIsDirectPrivateBrainTurnBlocksSharedAndAutomatedOrigins(t *testing.T) {
	ctx := context.Background()
	base := QueryRequest{SelectedFolder: "Crew/proj", AgentProfileConversationKey: "proj:chat:mine"}

	if !isDirectPrivateBrainTurn(ctx, base, "sess-1", "alice", false, false) {
		t.Fatalf("expected direct interactive owner turn to be allowed")
	}

	blocked := []struct {
		name     string
		req      QueryRequest
		session  string
		readOnly bool
		askOnly  bool
	}{
		{name: "read_only", req: base, session: "sess-1", readOnly: true},
		{name: "ask_only", req: base, session: "sess-1", askOnly: true},
		{name: "shared_sender", req: QueryRequest{SelectedFolder: "Crew/proj", SharedAgentSender: "bob"}, session: "sess-1"},
		{name: "other_person_agent_msg", req: QueryRequest{SelectedFolder: "Crew/proj", AgentMessageFromOtherPerson: true}, session: "sess-1"},
		{name: "agent_inbox_delegation", req: QueryRequest{SelectedFolder: "Crew/proj", AgentMessageInbox: "inbox-1"}, session: "sess-1"},
		{name: "agent_message_trigger", req: QueryRequest{SelectedFolder: "Crew/proj", TriggeredBy: "agent_message"}, session: "sess-1"},
		{name: "bot_platform", req: QueryRequest{SelectedFolder: "Crew/proj", BotPlatform: "slack"}, session: "sess-1"},
		{name: "schedule_trigger", req: QueryRequest{SelectedFolder: "Crew/proj", TriggeredBy: "cron"}, session: "sess-1"},
		{name: "child_subagent", req: QueryRequest{SelectedFolder: "Crew/proj", ParentSessionID: "parent-1"}, session: "sess-1"},
		{name: "workflow_mode", req: QueryRequest{SelectedFolder: "Crew/proj", AgentMode: "workflow"}, session: "sess-1"},
		{name: "workflow_workspace", req: QueryRequest{SelectedFolder: "Workflow/demo"}, session: "sess-1"},
		{name: "teammate_btw", req: QueryRequest{SelectedFolder: "Crew/proj", TeammateBtw: true}, session: "sess-1"},
		{name: "auto_notification", req: QueryRequest{SelectedFolder: "Crew/proj", IsAutoNotification: true}, session: "sess-1"},
		{name: "asked_by_other", req: QueryRequest{SelectedFolder: "Crew/proj", AskedBy: "bob"}, session: "sess-1"},
	}
	for _, tc := range blocked {
		if isDirectPrivateBrainTurn(ctx, tc.req, tc.session, "alice", tc.readOnly, tc.askOnly) {
			t.Fatalf("isDirectPrivateBrainTurn(%s) = true, want false", tc.name)
		}
	}
}

func TestBrainViewerPanelEndpointsBlockBridgeAndNonViewerTokens(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")

	f, _ := newExternalCrewCommandFixture(t)

	// CLI OAuth allowlist must never admit /api/brain-repos or /api/brain-repos/search.
	for _, check := range []struct{ method, path string }{
		{http.MethodGet, "/api/brain-repos"},
		{http.MethodPost, "/api/brain-repos"},
		{http.MethodPost, "/api/brain-repos/search"},
	} {
		if cliOAuthAllowedPath(check.method, check.path) {
			t.Fatalf("cliOAuthAllowedPath(%s %s) = true, want false", check.method, check.path)
		}
	}

	common.SetBridgeTokenSecret(common.NewBridgeTokenSecret())
	t.Cleanup(func() { common.SetBridgeTokenSecret("") })
	bridgeToken := common.BridgeTokenForSession("sess-bridge-1")
	cases := []struct {
		name  string
		build func(method, target string, body []byte) *http.Request
	}{
		{
			name: "access_token_pat_or_oauth",
			build: func(method, target string, body []byte) *http.Request {
				req := httptest.NewRequest(method, target, bytes.NewReader(body))
				claims := &UserClaims{UserID: "owner", Username: "owner", AccessToken: &accesstokens.Token{UserID: "owner"}}
				return req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
			},
		},
		{
			name: "bridge_session_context",
			build: func(method, target string, body []byte) *http.Request {
				req := httptest.NewRequest(method, target, bytes.NewReader(body))
				ctx := context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})
				ctx = context.WithValue(ctx, common.ChatSessionIDKey, "sess-bridge-1")
				return req.WithContext(ctx)
			},
		},
		{
			name: "bridge_bearer_token",
			build: func(method, target string, body []byte) *http.Request {
				req := httptest.NewRequest(method, target, bytes.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+bridgeToken)
				return req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"}))
			},
		},
		{
			name: "bot_route_claims",
			build: func(method, target string, body []byte) *http.Request {
				req := httptest.NewRequest(method, target, bytes.NewReader(body))
				claims := &UserClaims{UserID: "owner", Username: "owner", Provider: "bot_route", BotRouteGrant: "grant-1"}
				return req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
			},
		},
		{
			name: "scoped_preview_claims",
			build: func(method, target string, body []byte) *http.Request {
				req := httptest.NewRequest(method, target, bytes.NewReader(body))
				claims := &UserClaims{UserID: "owner", Username: "owner", Scope: "report-preview"}
				return req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
			},
		},
	}

	postBody, _ := json.Marshal(map[string]any{
		"workspace_path": externalCommandCrewRoot,
		"action":         "add",
		"scope":          "personal",
		"repo":           "alice-org/private-notes",
	})
	emptyWorkspacePostBody, _ := json.Marshal(map[string]any{
		"workspace_path": "",
		"action":         "add",
		"scope":          "personal",
		"repo":           "alice-org/private-notes",
	})
	searchBody, _ := json.Marshal(map[string]any{
		"workspace_path": externalCommandCrewRoot,
		"query":          "secret",
	})
	emptyWorkspaceSearchBody, _ := json.Marshal(map[string]any{
		"workspace_path": "",
		"query":          "secret",
	})

	for _, tc := range cases {
		getRec := httptest.NewRecorder()
		f.api.handleBrainRepos(getRec, tc.build(http.MethodGet, "/api/brain-repos?workspace_path="+externalCommandCrewRoot, nil))
		if getRec.Code != http.StatusForbidden {
			t.Fatalf("%s GET /api/brain-repos = %d, want 403 (%s)", tc.name, getRec.Code, getRec.Body.String())
		}

		postRec := httptest.NewRecorder()
		f.api.handleBrainRepos(postRec, tc.build(http.MethodPost, "/api/brain-repos", postBody))
		if postRec.Code != http.StatusForbidden {
			t.Fatalf("%s POST /api/brain-repos = %d, want 403 (%s)", tc.name, postRec.Code, postRec.Body.String())
		}

		emptyPostRec := httptest.NewRecorder()
		f.api.handleBrainRepos(emptyPostRec, tc.build(http.MethodPost, "/api/brain-repos", emptyWorkspacePostBody))
		if emptyPostRec.Code != http.StatusForbidden {
			t.Fatalf("%s POST /api/brain-repos (empty workspace) = %d, want 403 (%s)", tc.name, emptyPostRec.Code, emptyPostRec.Body.String())
		}

		searchRec := httptest.NewRecorder()
		f.api.handleBrainReposSearch(searchRec, tc.build(http.MethodPost, "/api/brain-repos/search", searchBody))
		if searchRec.Code != http.StatusForbidden {
			t.Fatalf("%s POST /api/brain-repos/search = %d, want 403 (%s)", tc.name, searchRec.Code, searchRec.Body.String())
		}

		emptySearchRec := httptest.NewRecorder()
		f.api.handleBrainReposSearch(emptySearchRec, tc.build(http.MethodPost, "/api/brain-repos/search", emptyWorkspaceSearchBody))
		if emptySearchRec.Code != http.StatusForbidden {
			t.Fatalf("%s POST /api/brain-repos/search (empty workspace) = %d, want 403 (%s)", tc.name, emptySearchRec.Code, emptySearchRec.Body.String())
		}
	}
}

func TestBrainSyncFailureReasonBounded(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{nil, "none"},
		{context.DeadlineExceeded, "sync_timeout"},
		{context.Canceled, "sync_canceled"},
		{errors.New("clone private-org/secret-repo failed: https://token@github.com"), "clone_failed"},
		{errors.New("git fetch failed for /Users/alice/secret"), "fetch_failed"},
		{errors.New("reset --hard failed"), "reset_failed"},
		{errors.New("sqlite index corrupt at /private/path"), "index_failed"},
		{errors.New("invalid repository slug"), "invalid_repo"},
		{errors.New("unexpected sensitive error detail xyz123"), "sync_failed"},
	}
	for _, tc := range cases {
		got := brainSyncFailureReason(tc.err)
		if got != tc.want {
			t.Fatalf("brainSyncFailureReason(%v) = %q, want %q", tc.err, got, tc.want)
		}
		if strings.Contains(got, "secret") || strings.Contains(got, "token") || strings.Contains(got, "xyz123") {
			t.Fatalf("brainSyncFailureReason leaked raw detail: %q", got)
		}
	}
}

func TestBrainSearchToolDescriptionIncludesCitationAndPrivacyGuidance(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	markPrivateBrainTurn("sess-desc", "default", "/tmp/local-proj", "", true)
	t.Cleanup(func() { privateBrainTurns.Delete("sess-desc") })

	tools, _, _ := createBrainRepoTools("default", "sess-desc", "/tmp/local-proj", false)
	var searchDesc string
	for _, tool := range tools {
		if tool.Function != nil && tool.Function.Name == toolBrainSearch {
			searchDesc = tool.Function.Description
			break
		}
	}
	if !strings.Contains(searchDesc, "[Title](#brain/owner/repo/relative/path)") {
		t.Fatalf("brain_search description missing citation format: %q", searchDesc)
	}
	if !strings.Contains(strings.ToLower(searchDesc), "never use personal excerpts in shared replies") {
		t.Fatalf("brain_search description missing personal privacy guidance: %q", searchDesc)
	}

	var extDesc string
	externalBrainSearchDefinition(func(name, desc string, _, _ bool, _ map[string]any, _ ...string) {
		if name == toolBrainSearch {
			extDesc = desc
		}
	})
	if !strings.Contains(extDesc, "[Title](#brain/owner/repo/relative/path)") {
		t.Fatalf("external brain_search description missing citation format: %q", extDesc)
	}
}
