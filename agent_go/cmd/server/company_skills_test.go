package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/platformtools"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	mcpagent "github.com/manishiitg/mcpagent/agent"
)

func TestCompanySkillsHTTPAndExternalTool(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"admin","username":"Alex Rivera","email":"alex@example.com","admin":true},{"id":"priya","username":"Priya Nair","email":"priya@example.com","admin":false},{"id":"sam","username":"Sam Chen","email":"sam@example.com","admin":false}]}`)

	api := &StreamingAPI{}
	router := mux.NewRouter()
	router.HandleFunc("/api/company-skills", api.handleListCompanySkills).Methods("GET")
	router.HandleFunc("/api/company-skills", api.handlePublishCompanySkill).Methods("POST")
	router.HandleFunc("/api/company-skills/{slug}", api.handleGetCompanySkill).Methods("GET")
	router.HandleFunc("/api/company-skills/{slug}/access", api.handleUpdateCompanySkillAccess).Methods("PUT")
	router.HandleFunc("/api/company-skills/{slug}", api.handleDeleteCompanySkill).Methods("DELETE")

	withUser := func(req *http.Request, id string) *http.Request {
		return req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: id, Username: id}))
	}

	// Seed a company team so we verify resolved team & user names on GET /api/company-skills.
	if err := changeCompanyTeams(func(teams []companyTeam) ([]companyTeam, bool, error) {
		return append(teams, companyTeam{ID: "cteam_eng", Name: "Engineering", Members: []string{"priya"}}), true, nil
	}); err != nil {
		t.Fatalf("seed company team: %v", err)
	}

	// Non-admin is refused when publishing, changing access, or deleting Organization Plugins.
	body, _ := json.Marshal(map[string]any{
		"access":        "users",
		"allowed_users": []string{"priya"},
		"allowed_teams": []string{"cteam_eng"},
		"files": []map[string]any{
			{"path": "SKILL.md", "content": "---\nname: standup-summary\ndescription: Summarize daily standup\n---\nKeep it brief.\n"},
		},
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, withUser(httptest.NewRequest(http.MethodPost, "/api/company-skills", bytes.NewReader(body)), "priya"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin publish, got status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Admin publishes plugin scoped to priya and Engineering team.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, withUser(httptest.NewRequest(http.MethodPost, "/api/company-skills", bytes.NewReader(body)), "admin"))
	if rec.Code != http.StatusOK {
		t.Fatalf("admin publish status=%d body=%s", rec.Code, rec.Body.String())
	}

	// GET /api/company-skills resolves actual Team and People display names (not raw IDs or generic counts).
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, withUser(httptest.NewRequest(http.MethodGet, "/api/company-skills", nil), "admin"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"Priya Nair"`) || !strings.Contains(rec.Body.String(), `"Engineering"`) {
		t.Fatalf("expected resolved allowed_user_names and allowed_team_names, status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Sam cannot see or fetch the restricted plugin.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, withUser(httptest.NewRequest(http.MethodGet, "/api/company-skills", nil), "sam"))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "standup-summary") {
		t.Fatalf("expected standup-summary hidden from sam, status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, withUser(httptest.NewRequest(http.MethodGet, "/api/company-skills/standup-summary", nil), "sam"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for sam GET restricted plugin, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Non-admin refused on PUT access and DELETE.
	aclBody, _ := json.Marshal(map[string]any{"access": "users", "allowed_users": []string{"sam@example.com"}})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, withUser(httptest.NewRequest(http.MethodPut, "/api/company-skills/standup-summary/access", bytes.NewReader(aclBody)), "priya"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin update access, got status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, withUser(httptest.NewRequest(http.MethodDelete, "/api/company-skills/standup-summary", nil), "priya"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin delete, got status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Admin updates access to include sam by email via PUT /api/company-skills/{slug}/access (resolved to user ID).
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, withUser(httptest.NewRequest(http.MethodPut, "/api/company-skills/standup-summary/access", bytes.NewReader(aclBody)), "admin"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"sam"`) {
		t.Fatalf("admin update access by email status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, withUser(httptest.NewRequest(http.MethodGet, "/api/company-skills/standup-summary", nil), "sam"))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for sam after ACL grant, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Non-admin refused when publishing a script plugin via HTTP or external tool.
	scriptBody, _ := json.Marshal(map[string]any{
		"slug": "deploy-helper",
		"files": []map[string]any{
			{"path": "SKILL.md", "content": "---\nname: deploy-helper\ndescription: Helper\n---\n"},
			{"path": "scripts/run.sh", "content": "echo hi\n"},
		},
	})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, withUser(httptest.NewRequest(http.MethodPost, "/api/company-skills", bytes.NewReader(scriptBody)), "priya"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin script publish, got %d body=%s", rec.Code, rec.Body.String())
	}

	// External tool list_targets returns active company people for any signed-in user and supports query filtering.
	rec = httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil), "priya"), map[string]any{
		"action": "list_targets",
		"query":  "sam",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "sam@example.com") || strings.Contains(rec.Body.String(), "priya@example.com") {
		t.Fatalf("list_targets query failed status=%d body=%s", rec.Code, rec.Body.String())
	}

	// External tool publish for a new skill without explicit access is refused so the agent asks who should see it.
	rec = httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil), "admin"), map[string]any{
		"action": "publish",
		"slug":   "deploy-helper",
		"files": []any{
			map[string]any{"path": "SKILL.md", "content": "---\nname: deploy-helper\ndescription: Helper\n---\n"},
			map[string]any{"path": "scripts/run.sh", "content": "echo hi\n"},
		},
	})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Specify access") {
		t.Fatalf("expected 400 requiring explicit access on new skill publish, got status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Admin publishes script skill via external tool dispatch with explicit access.
	rec = httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil), "admin"), map[string]any{
		"action": "publish",
		"slug":   "deploy-helper",
		"access": "company",
		"files": []any{
			map[string]any{"path": "SKILL.md", "content": "---\nname: deploy-helper\ndescription: Helper\n---\n"},
			map[string]any{"path": "scripts/run.sh", "content": "echo hi\n"},
		},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Visible to everyone in the company.") {
		t.Fatalf("admin script publish via tool status=%d body=%s", rec.Code, rec.Body.String())
	}

	// search_skills helper respects user ACLs.
	samCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "sam", Username: "Sam Chen"})
	searchOut := companySkillSearch(samCtx, "standup")
	if !strings.Contains(searchOut, "company:standup-summary") {
		t.Fatalf("expected company:standup-summary in sam search output, got %q", searchOut)
	}

	// Harness auto-update syncs unedited skill and skips locally edited skill.
	installCalls := 0
	fakeWS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		installCalls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer fakeWS.Close()

	inv := &skills.WorkspaceInventory{
		Skills: []skills.Skill{
			{
				FolderName:  "standup-summary",
				FilePath:    "skills/standup-summary/SKILL.md",
				BrainSource: `{"slug":"standup-summary","version":"v_old"}`,
				BrainEdited: false,
			},
			{
				FolderName:  "deploy-helper",
				FilePath:    "skills/deploy-helper/SKILL.md",
				BrainSource: `{"slug":"deploy-helper","version":"v_old"}`,
				BrainEdited: true,
			},
		},
	}
	updated := syncInstalledCompanySkills(samCtx, companyskills.Actor{UserID: "sam", Name: "Sam Chen"}, fakeWS.URL, "Crew/demo", inv)
	if updated != 1 || installCalls != 1 {
		t.Fatalf("expected 1 auto-updated skill (and 1 skipped edited), got updated=%d calls=%d", updated, installCalls)
	}
	if !strings.Contains(inv.Skills[0].Content, "Keep it brief.") {
		t.Fatalf("expected in-memory inventory content refreshed after auto-update, got %q", inv.Skills[0].Content)
	}

	// Slash picker helper surfaces accessible company skills with publisher attribution and enforces ACLs.
	slashCatalog := nativeSkillCatalog{Provider: "claude-code"}
	appendCompanySkillChoices(withUser(httptest.NewRequest(http.MethodGet, "/api/skills/invocation", nil), "sam"), &slashCatalog, "claude-code")
	foundStandup := false
	for _, choice := range slashCatalog.Skills {
		if choice.ID == "company:standup-summary" && strings.Contains(choice.Source, "Company") {
			foundStandup = true
		}
	}
	if !foundStandup || !slashCatalog.Prepared || !slashCatalog.Supported {
		t.Fatalf("expected company:standup-summary in slash picker catalog for sam, got %+v", slashCatalog)
	}

	// Source slug parsing handles both company:<slug> and legacy brain:<folder>.
	if slug, ok := companySkillSlug("company:standup-summary"); !ok || slug != "standup-summary" {
		t.Fatalf("company prefix parse failed: %q %v", slug, ok)
	}
	if slug, ok := companySkillSlug("brain:Skills/standup-summary"); !ok || slug != "standup-summary" {
		t.Fatalf("legacy brain prefix parse failed: %q %v", slug, ok)
	}
}

func TestCompanySkillsInChatProjection(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"admin","username":"Alex Rivera","email":"alex@example.com","admin":true,"can_create":true,"products":["work","mcp-gateway"]},
		{"id":"priya","username":"Priya Nair","email":"priya@example.com","can_create":true,"products":["work","mcp-gateway"]},
		{"id":"sam","username":"Sam Chen","email":"sam@example.com","can_create":true,"products":["work","mcp-gateway"]}
	]}`)

	if err := changeCompanyTeams(func(teams []companyTeam) ([]companyTeam, bool, error) {
		return append(teams, companyTeam{ID: "cteam_eng", Name: "Engineering", Members: []string{"priya"}}), true, nil
	}); err != nil {
		t.Fatalf("seed company team: %v", err)
	}

	rawTools, executors, _ := createCustomTools(false, "admin", "sess-company-skills", "Crew/test")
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
	var skillsTool *mcpagent.ToolDefinition
	for i := range projected {
		if projected[i].Name == "skills" {
			skillsTool = &projected[i]
			break
		}
	}
	if skillsTool == nil {
		t.Fatal("projected custom tools missing skills family")
	}

	props, _ := skillsTool.InputSchema["properties"].(map[string]any)
	actionProp, _ := props["action"].(map[string]any)
	actionEnum, _ := actionProp["enum"].([]any)
	offered := map[string]bool{}
	for _, a := range actionEnum {
		offered[a.(string)] = true
	}
	for _, want := range []string{
		"company_skills_list",
		"company_skills_get",
		"company_skills_targets",
		"company_skills_publish",
		"company_skills_set_access",
		"company_skills_delete",
	} {
		if !offered[want] {
			t.Fatalf("projected skills tool missing action %q; offered=%v", want, actionEnum)
		}
	}

	adminCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "admin", Username: "Alex Rivera"})
	priyaCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "priya", Username: "Priya Nair"})
	samCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "sam", Username: "Sam Chen"})
	delegatedAdminCtx := context.WithValue(adminCtx, crewMacSharedAskKey{}, &crewMacSharedAsk{Sender: "priya"})
	webhookAdminCtx := context.WithValue(adminCtx, directWebhookExecutionKey{}, true)

	skillFiles := []any{
		map[string]any{
			"path":    "SKILL.md",
			"content": "---\nname: release-notes\ndescription: Draft concise release notes\n---\nSummarize shipped changes.\n",
		},
	}

	// Non-admin, delegated shared-ask, and webhook turns cannot publish Organization Plugins.
	if _, err := skillsTool.Execute(priyaCtx, map[string]any{"action": "company_skills_publish", "slug": "release-notes", "access": "company", "files": skillFiles}); err == nil {
		t.Fatal("expected non-admin company_skills_publish to fail")
	}
	if _, err := skillsTool.Execute(delegatedAdminCtx, map[string]any{"action": "company_skills_publish", "slug": "release-notes", "access": "company", "files": skillFiles}); err == nil {
		t.Fatal("expected delegated shared-ask company_skills_publish to fail")
	}
	if _, err := skillsTool.Execute(webhookAdminCtx, map[string]any{"action": "company_skills_publish", "slug": "release-notes", "access": "company", "files": skillFiles}); err == nil {
		t.Fatal("expected webhook company_skills_publish to fail")
	}

	// Admin lists targets, publishes scoped to priya, reads/updates access, and deletes via projected `skills`.
	targetsOut, err := skillsTool.Execute(adminCtx, map[string]any{"action": "company_skills_targets"})
	if err != nil || !strings.Contains(targetsOut, "Priya Nair") {
		t.Fatalf("company_skills_targets = %q, err=%v", targetsOut, err)
	}
	pubOut, err := skillsTool.Execute(adminCtx, map[string]any{
		"action":        "company_skills_publish",
		"slug":          "release-notes",
		"access":        "users",
		"allowed_users": []any{"priya@example.com"},
		"files":         skillFiles,
	})
	if err != nil || !strings.Contains(pubOut, "release-notes") {
		t.Fatalf("company_skills_publish = %q, err=%v", pubOut, err)
	}
	priyaList, err := skillsTool.Execute(priyaCtx, map[string]any{"action": "company_skills_list"})
	if err != nil || !strings.Contains(priyaList, "release-notes") {
		t.Fatalf("priya company_skills_list = %q, err=%v", priyaList, err)
	}
	priyaGet, err := skillsTool.Execute(priyaCtx, map[string]any{"action": "company_skills_get", "slug": "release-notes"})
	if err != nil || !strings.Contains(priyaGet, "Summarize shipped changes.") {
		t.Fatalf("priya company_skills_get = %q, err=%v", priyaGet, err)
	}
	samList, err := skillsTool.Execute(samCtx, map[string]any{"action": "company_skills_list"})
	if err != nil || strings.Contains(samList, "release-notes") {
		t.Fatalf("sam should not see priya-scoped release-notes: %q, err=%v", samList, err)
	}
	if _, err := skillsTool.Execute(adminCtx, map[string]any{
		"action": "company_skills_set_access",
		"slug":   "release-notes",
		"access": "company",
	}); err != nil {
		t.Fatalf("company_skills_set_access failed: %v", err)
	}
	samList, err = skillsTool.Execute(samCtx, map[string]any{"action": "company_skills_list"})
	if err != nil || !strings.Contains(samList, "release-notes") {
		t.Fatalf("sam should see release-notes after company scope: %q, err=%v", samList, err)
	}
	delOut, err := skillsTool.Execute(adminCtx, map[string]any{
		"action": "company_skills_delete",
		"slug":   "release-notes",
	})
	if err != nil || !strings.Contains(delOut, "release-notes") {
		t.Fatalf("company_skills_delete = %q, err=%v", delOut, err)
	}
}

func TestCompanySkillsOrganizationTeamsScoping(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"admin","username":"Alex Rivera","email":"alex@example.com","admin":true},
		{"id":"priya","username":"Priya Nair","email":"priya@example.com","admin":false},
		{"id":"sam","username":"Sam Chen","email":"sam@example.com","admin":false}
	]}`)

	if err := changeCompanyTeams(func(teams []companyTeam) ([]companyTeam, bool, error) {
		return append(teams,
			companyTeam{ID: "cteam_alpha", Name: "Team Alpha", Members: []string{"priya"}},
			companyTeam{ID: "cteam_beta", Name: "Team Beta", Members: []string{"sam"}},
		), true, nil
	}); err != nil {
		t.Fatalf("seed org teams: %v", err)
	}

	api := &StreamingAPI{}
	withUser := func(req *http.Request, id string) *http.Request {
		return req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: id, Username: id}))
	}

	// 1. list_targets returns Organization Teams (all for admin, own teams for non-admin).
	rec := httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil), "admin"), map[string]any{
		"action": "list_targets",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "cteam_alpha") || !strings.Contains(rec.Body.String(), "Team Alpha") || !strings.Contains(rec.Body.String(), "cteam_beta") {
		t.Fatalf("admin list_targets missing org teams: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Publish by Organization Team name resolves to cteam_alpha and grants access to priya (not sam).
	rec = httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil), "admin"), map[string]any{
		"action":        "publish",
		"slug":          "alpha-guide",
		"access":        "users",
		"allowed_teams": []any{"Team Alpha"},
		"files": []any{
			map[string]any{"path": "SKILL.md", "content": "---\nname: alpha-guide\ndescription: Alpha team guide\n---\nAlpha steps.\n"},
		},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "cteam_alpha") {
		t.Fatalf("publish by org team name failed: status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil), "priya"), map[string]any{
		"action": "list",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "alpha-guide") || !strings.Contains(rec.Body.String(), "Team Alpha") {
		t.Fatalf("expected priya (Team Alpha member) to see alpha-guide: status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil), "sam"), map[string]any{
		"action": "list",
	})
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "alpha-guide") {
		t.Fatalf("expected sam (Team Beta only) NOT to see alpha-guide: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Updating access to include Team Beta by name grants sam access.
	rec = httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil), "admin"), map[string]any{
		"action":        "set_access",
		"slug":          "alpha-guide",
		"access":        "users",
		"allowed_teams": []any{"Team Alpha", "Team Beta"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "cteam_beta") {
		t.Fatalf("set_access by org team name failed: status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil), "sam"), map[string]any{
		"action": "get",
		"slug":   "alpha-guide",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Alpha steps.") {
		t.Fatalf("expected sam to read alpha-guide after Team Beta grant: status=%d body=%s", rec.Code, rec.Body.String())
	}
}
