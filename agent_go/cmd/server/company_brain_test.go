package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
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
