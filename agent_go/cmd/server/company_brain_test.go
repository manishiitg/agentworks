package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/brainrepo"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/platformtools"
	mcpagent "github.com/manishiitg/mcpagent/agent"
)

func resetCompanyBrainStoreForTest() {
	companyBrainStore.mu.Lock()
	companyBrainStore.path = ""
	companyBrainStore.state = companyBrainReposState{}
	companyBrainStore.mu.Unlock()
}

func TestCompanyBrainReposStoreScopingHTTPAndTool(t *testing.T) {
	api := managedGlobalTestAPI(t)
	t.Setenv("AGENTWORKS_BRAIN_REPOS_DIR", t.TempDir())
	resetCompanyBrainStoreForTest()
	t.Cleanup(resetCompanyBrainStoreForTest)

	withMemoryUserDirectory(t, `{"users":[
		{"id":"admin","username":"admin","email":"admin@example.com","admin":true,"can_create":true,"products":["work","mcp-gateway"]},
		{"id":"priya","username":"priya","email":"priya@example.com","can_create":true,"products":["work","mcp-gateway"]},
		{"id":"sam","username":"sam","email":"sam@example.com","can_create":true,"products":["work","mcp-gateway"]}
	]}`)

	if err := changeCompanyTeams(func(teams []companyTeam) ([]companyTeam, bool, error) {
		return append(teams, companyTeam{
			ID:      "cteam_eng",
			Name:    "Engineering",
			Members: []string{"priya"},
		}), true, nil
	}); err != nil {
		t.Fatalf("seed company team: %v", err)
	}

	withUser := func(req *http.Request, user string) *http.Request {
		return req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{
			UserID:   user,
			Username: user,
			Email:    user + "@example.com",
		}))
	}

	callTool := func(user string, args map[string]any) *httptest.ResponseRecorder {
		req := withUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil), user)
		rec := httptest.NewRecorder()
		api.externalCompanyBrainCall(rec, req, args)
		return rec
	}

	// Non-admin cannot add or list_targets.
	if rec := callTool("priya", map[string]any{"action": "add", "repo": "acme/handbook"}); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin add status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	if rec := callTool("priya", map[string]any{"action": "list_targets"}); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin list_targets status = %d, want 403", rec.Code)
	}

	// Admin lists targets and adds one everyone repo + one Engineering team repo (by Team name).
	rec := callTool("admin", map[string]any{"action": "list_targets"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Engineering") {
		t.Fatalf("admin list_targets = %d %s", rec.Code, rec.Body.String())
	}

	rec = callTool("admin", map[string]any{
		"action":      "add",
		"repo":        "https://github.com/acme/handbook",
		"description": "Company handbook",
		"access":      "everyone",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("admin add handbook = %d %s", rec.Code, rec.Body.String())
	}

	rec = callTool("admin", map[string]any{
		"action":        "add",
		"repo":          "acme/eng-docs",
		"description":   "Engineering architecture",
		"access":        "teams",
		"allowed_teams": []any{"Engineering"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("admin add eng-docs = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"Engineering"`) {
		t.Fatalf("expected resolved allowed_team_names in response: %s", rec.Body.String())
	}

	// Verify server seam for effectiveBrainRepos() + team defaults count.
	priyaRepos := companyBrainReposForPerson("priya", nil)
	if len(priyaRepos) != 2 {
		t.Fatalf("priyaRepos = %+v, want 2 (handbook + eng-docs)", priyaRepos)
	}
	samRepos := companyBrainReposForPerson("sam", nil)
	if len(samRepos) != 1 || samRepos[0].Repo != "acme/handbook" {
		t.Fatalf("samRepos = %+v, want only acme/handbook", samRepos)
	}
	if got := companyBrainReposCountForTeam("cteam_eng"); got != 2 {
		t.Fatalf("companyBrainReposCountForTeam(cteam_eng) = %d, want 2", got)
	}
	summary := api.buildCompanyTeamDefaultsSummary("cteam_eng", "priya")
	if summary.BrainReposCount != 2 || summary.Links["brain"].Tab != "brain" {
		t.Fatalf("defaults summary brain fields = %+v", summary)
	}

	// HTTP GET /api/company-brain-repos: sam sees 1 repo, admin sees 2 with available_teams.
	getReq := withUser(httptest.NewRequest(http.MethodGet, "/api/company-brain-repos", nil), "sam")
	getRec := httptest.NewRecorder()
	api.handleListCompanyBrainRepos(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/company-brain-repos sam = %d %s", getRec.Code, getRec.Body.String())
	}
	var samView companyBrainReposResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &samView); err != nil {
		t.Fatalf("decode samView: %v", err)
	}
	if samView.Admin || len(samView.Repos) != 1 || samView.Repos[0].Repo != "acme/handbook" || samView.Repos[0].Source != "organization" {
		t.Fatalf("unexpected samView = %+v", samView)
	}

	// HTTP DELETE refused for non-admin, allowed for admin.
	delReq := withUser(httptest.NewRequest(http.MethodDelete, "/api/admin/company-brain-repos/acme/eng-docs", nil), "priya")
	delReq = mux.SetURLVars(delReq, map[string]string{"owner": "acme", "repo": "eng-docs"})
	delRec := httptest.NewRecorder()
	api.handleDeleteCompanyBrainRepo(delRec, delReq)
	if delRec.Code != http.StatusForbidden {
		t.Fatalf("non-admin DELETE = %d, want 403", delRec.Code)
	}

	adminDelReq := withUser(httptest.NewRequest(http.MethodDelete, "/api/admin/company-brain-repos/acme/eng-docs", nil), "admin")
	adminDelReq = mux.SetURLVars(adminDelReq, map[string]string{"owner": "acme", "repo": "eng-docs"})
	adminDelRec := httptest.NewRecorder()
	api.handleDeleteCompanyBrainRepo(adminDelRec, adminDelReq)
	if adminDelRec.Code != http.StatusOK {
		t.Fatalf("admin DELETE = %d %s", adminDelRec.Code, adminDelRec.Body.String())
	}
	if got := len(companyBrainReposForPerson("priya", nil)); got != 1 {
		t.Fatalf("after delete priyaRepos len = %d, want 1", got)
	}

	// Verify Mac local cache stores only ForMe-eligible repos and reads locally without HTTP.
	saveLocalCompanyBrainReposCache([]companyBrainRepoUIItem{
		{Repo: "acme/handbook", Audience: orgBrainAccessEveryone, ForMe: true},
		{Repo: "acme/eng-docs", Audience: orgBrainAccessTeams, AllowedTeams: []string{"cteam_eng"}, ForMe: true},
		{Repo: "acme/sales-only", Audience: orgBrainAccessTeams, AllowedTeams: []string{"cteam_sales"}, ForMe: false},
	})
	cached := readCompanyBrainReposState().Repos
	if len(cached) != 2 || cached[0].Repo != "acme/eng-docs" || cached[1].Repo != "acme/handbook" {
		t.Fatalf("cached Mac repos = %+v, want [acme/eng-docs, acme/handbook]", cached)
	}
}

func TestCompanyBrainInChatProjectionAndExecution(t *testing.T) {
	_ = managedGlobalTestAPI(t)
	t.Setenv("AGENTWORKS_BRAIN_REPOS_DIR", t.TempDir())
	resetCompanyBrainStoreForTest()
	t.Cleanup(resetCompanyBrainStoreForTest)

	withMemoryUserDirectory(t, `{"users":[
		{"id":"admin","username":"admin","email":"admin@example.com","admin":true,"can_create":true,"products":["work","mcp-gateway"]},
		{"id":"priya","username":"priya","email":"priya@example.com","can_create":true,"products":["work","mcp-gateway"]}
	]}`)

	if err := changeCompanyTeams(func(teams []companyTeam) ([]companyTeam, bool, error) {
		return append(teams, companyTeam{
			ID:      "cteam_eng",
			Name:    "Engineering",
			Members: []string{"priya"},
		}), true, nil
	}); err != nil {
		t.Fatalf("seed company team: %v", err)
	}

	rawTools, executors, _ := createCustomTools(false, "admin", "sess-company-brain", "Crew/test")
	var defs []mcpagent.ToolDefinition
	for _, tool := range rawTools {
		if tool.Function == nil {
			continue
		}
		execFn, ok := executors[tool.Function.Name].(func(context.Context, map[string]interface{}) (string, error))
		if !ok {
			continue
		}
		var schema map[string]any
		if tool.Function.Parameters != nil {
			b, err := json.Marshal(tool.Function.Parameters)
			if err != nil {
				t.Fatalf("marshal params for %s: %v", tool.Function.Name, err)
			}
			if err := json.Unmarshal(b, &schema); err != nil {
				t.Fatalf("unmarshal params for %s: %v", tool.Function.Name, err)
			}
		}
		defs = append(defs, mcpagent.ToolDefinition{
			Name:        tool.Function.Name,
			Description: tool.Function.Description,
			InputSchema: schema,
			Execute:     execFn,
		})
	}

	projected, err := platformtools.Project(defs)
	if err != nil {
		t.Fatalf("platformtools.Project failed: %v", err)
	}
	var brainTool *mcpagent.ToolDefinition
	for i := range projected {
		if projected[i].Name == "brain" {
			brainTool = &projected[i]
			break
		}
	}
	if brainTool == nil {
		t.Fatal("projected custom tools missing brain family")
	}

	props, _ := brainTool.InputSchema["properties"].(map[string]any)
	actionProp, _ := props["action"].(map[string]any)
	actionEnum, _ := actionProp["enum"].([]any)
	offered := map[string]bool{}
	for _, a := range actionEnum {
		offered[a.(string)] = true
	}
	for _, want := range []string{
		"company_brain_list",
		"company_brain_targets",
		"company_brain_add",
		"company_brain_set_access",
		"company_brain_remove",
		"repos_list",
		"repos_add",
	} {
		if !offered[want] {
			t.Fatalf("projected brain tool missing action %q; offered=%v", want, actionEnum)
		}
	}

	adminCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "admin", Username: "admin"})
	nonAdminCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "priya", Username: "priya"})
	delegatedAdminCtx := context.WithValue(adminCtx, crewMacSharedAskKey{}, &crewMacSharedAsk{Sender: "priya"})

	// Non-admin and delegated shared-ask turns cannot add Organization Brain repos.
	if _, err := brainTool.Execute(nonAdminCtx, map[string]any{"action": "company_brain_add", "repo": "acme/handbook"}); err == nil {
		t.Fatal("expected non-admin company_brain_add to fail")
	}
	if _, err := brainTool.Execute(delegatedAdminCtx, map[string]any{"action": "company_brain_add", "repo": "acme/handbook"}); err == nil {
		t.Fatal("expected delegated shared-ask company_brain_add to fail")
	}

	// Admin lists targets, adds, scopes, lists, and removes via the projected `brain` tool.
	targetsOut, err := brainTool.Execute(adminCtx, map[string]any{"action": "company_brain_targets"})
	if err != nil || !strings.Contains(targetsOut, "Engineering") {
		t.Fatalf("company_brain_targets = %q, err=%v", targetsOut, err)
	}
	addOut, err := brainTool.Execute(adminCtx, map[string]any{
		"action":      "company_brain_add",
		"repo":        "acme/handbook",
		"description": "Company handbook",
		"access":      "everyone",
	})
	if err != nil || !strings.Contains(addOut, "acme/handbook") {
		t.Fatalf("company_brain_add = %q, err=%v", addOut, err)
	}
	setOut, err := brainTool.Execute(adminCtx, map[string]any{
		"action":        "company_brain_set_access",
		"repo":          "acme/handbook",
		"access":        "teams",
		"allowed_teams": []any{"Engineering"},
	})
	if err != nil || !strings.Contains(setOut, `"Engineering"`) {
		t.Fatalf("company_brain_set_access = %q, err=%v", setOut, err)
	}
	listOut, err := brainTool.Execute(nonAdminCtx, map[string]any{"action": "company_brain_list"})
	if err != nil || !strings.Contains(listOut, "acme/handbook") {
		t.Fatalf("non-admin company_brain_list = %q, err=%v", listOut, err)
	}
	remOut, err := brainTool.Execute(adminCtx, map[string]any{"action": "company_brain_remove", "repo": "acme/handbook"})
	if err != nil || !strings.Contains(remOut, "acme/handbook") {
		t.Fatalf("company_brain_remove = %q, err=%v", remOut, err)
	}
}

func TestCompanyBrainScrubsMirrorMetadataWithoutPull(t *testing.T) {
	api := managedGlobalTestAPI(t)
	mirrorsDir := t.TempDir()
	t.Setenv("AGENTWORKS_BRAIN_REPOS_DIR", mirrorsDir)
	resetCompanyBrainStoreForTest()
	t.Cleanup(resetCompanyBrainStoreForTest)

	// Force multi-user mode so local fallback is disabled and callers without a GitHub token get Pull=false.
	t.Setenv("MULTI_USER_MODE", "true")

	withMemoryUserDirectory(t, `{"users":[
		{"id":"admin","username":"admin","email":"admin@example.com","admin":true,"can_create":true,"products":["work"]},
		{"id":"sam","username":"sam","email":"sam@example.com","can_create":true,"products":["work"]}
	]}`)

	// Seed a synced local mirror + index.sqlite on disk for acme/secret-handbook.
	originDir := filepath.Join(t.TempDir(), "origin")
	if err := os.MkdirAll(originDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = originDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, string(out))
		}
	}
	if err := os.WriteFile(filepath.Join(originDir, "README.md"), []byte("# Secret Handbook\n\nConfidential roadmap details.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = originDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, string(out))
		}
	}
	mgr := brainrepo.NewManager(mirrorsDir)
	mgr.RemoteURLOverride = func(string) string { return originDir }
	if st, err := mgr.Sync(context.Background(), "acme/secret-handbook", "", true); err != nil || !st.Synced || st.FTSDocCount == 0 {
		t.Fatalf("seed mirror sync failed: st=%+v err=%v", st, err)
	}

	if err := mutateCompanyBrainReposState(func(st *companyBrainReposState) error {
		st.Repos = []orgBrainRepo{{
			Repo:        "acme/secret-handbook",
			Description: "Company handbook",
			Access:      orgBrainAccessEveryone,
		}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/company-brain-repos", nil)
	req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{
		UserID:   "sam",
		Username: "sam",
		Email:    "sam@example.com",
	}))
	rec := httptest.NewRecorder()
	api.handleListCompanyBrainRepos(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/company-brain-repos = %d %s", rec.Code, rec.Body.String())
	}
	var resp companyBrainReposResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Repos) != 1 {
		t.Fatalf("repos len = %d, want 1", len(resp.Repos))
	}
	item := resp.Repos[0]
	if item.Access.Pull {
		t.Fatalf("expected Pull=false for sam without GitHub token, got %+v", item.Access)
	}
	if item.LocalPath != "" || item.ReadmeSummary != "" || item.HeadSHA != "" || item.LastSyncedAt != "" || item.Synced || item.FTSDocCount != 0 {
		t.Fatalf("cached mirror metadata leaked when !Access.Pull: %+v", item)
	}
}
