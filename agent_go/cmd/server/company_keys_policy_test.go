package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/platformtools"
	mcpagent "github.com/manishiitg/mcpagent/agent"
)

func TestOrganizationVaultScopingNoticesAndTool(t *testing.T) {
	api := managedGlobalTestAPI(t)
	resetCompanyKeysPolicyCacheForTest()
	t.Cleanup(resetCompanyKeysPolicyCacheForTest)
	markCompanyKeysMoved("test")

	withMemoryUserDirectory(t, `{"users":[
		{"id":"admin","username":"admin","email":"admin@example.com","admin":true,"can_create":true,"products":["work","mcp-gateway"]},
		{"id":"priya","username":"priya","email":"priya@example.com","can_create":true,"products":["work","mcp-gateway"]},
		{"id":"sam","username":"sam","email":"sam@example.com","can_create":true,"products":["work","mcp-gateway"]}
	]}`)

	// Create a Company Team "Engineering" containing priya (not sam).
	if err := changeCompanyTeams(func(teams []companyTeam) ([]companyTeam, bool, error) {
		return append(teams, companyTeam{
			ID:      "cteam_eng",
			Name:    "Engineering",
			Members: []string{"priya"},
		}), true, nil
	}); err != nil {
		t.Fatalf("seed company team: %v", err)
	}

	// Register two online projects: one linked to Engineering, one unlinked.
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:      crewProfileID,
		Folder:       "eng-proj",
		OwnerID:      "admin",
		ProjectID:    "proj-eng",
		CompanyTeams: []string{"cteam_eng"},
	}); err != nil {
		t.Fatalf("register eng-proj: %v", err)
	}
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:   crewProfileID,
		Folder:    "other-proj",
		OwnerID:   "admin",
		ProjectID: "proj-other",
	}); err != nil {
		t.Fatalf("register other-proj: %v", err)
	}

	ctx := context.Background()
	// 1. Org-wide key.
	if err := api.saveManagedGlobalSecretWithPolicy(ctx, "admin", "ORG_KEY", "org-secret", false, "organization", nil, nil, true); err != nil {
		t.Fatalf("save ORG_KEY: %v", err)
	}
	// 2. Team-scoped key (resolved by Team name!).
	if err := api.saveManagedGlobalSecretWithPolicy(ctx, "admin", "TEAM_KEY", "team-secret", false, "scoped", []string{"Engineering"}, nil, true); err != nil {
		t.Fatalf("save TEAM_KEY: %v", err)
	}
	// 3. User-scoped key (resolved by email!).
	if err := api.saveManagedGlobalSecretWithPolicy(ctx, "admin", "USER_KEY", "user-secret", false, "scoped", nil, []string{"sam@example.com"}, true); err != nil {
		t.Fatalf("save USER_KEY: %v", err)
	}

	// Verify per-person resolution (Mac + own turns).
	if !companyKeyAllowedForPerson("ORG_KEY", "priya") || !companyKeyAllowedForPerson("ORG_KEY", "sam") {
		t.Fatal("ORG_KEY must reach both priya and sam")
	}
	if !companyKeyAllowedForPerson("TEAM_KEY", "priya") || companyKeyAllowedForPerson("TEAM_KEY", "sam") {
		t.Fatal("TEAM_KEY must reach priya (Engineering) and NOT sam")
	}
	if companyKeyAllowedForPerson("USER_KEY", "priya") || !companyKeyAllowedForPerson("USER_KEY", "sam") {
		t.Fatal("USER_KEY must reach sam and NOT priya")
	}

	// Verify online-project resolution (user + Team projects, approved 17 Dec).
	engKeys := withProjectCompanyKeysFor("proj-eng", nil)
	if !slices.Contains(engKeys, "ORG_KEY") || !slices.Contains(engKeys, "TEAM_KEY") || slices.Contains(engKeys, "USER_KEY") {
		t.Fatalf("proj-eng keys = %v, want ORG_KEY + TEAM_KEY (no USER_KEY)", engKeys)
	}
	otherKeys := withProjectCompanyKeysFor("proj-other", nil)
	if !slices.Contains(otherKeys, "ORG_KEY") || slices.Contains(otherKeys, "TEAM_KEY") || slices.Contains(otherKeys, "USER_KEY") {
		t.Fatalf("proj-other keys = %v, want only ORG_KEY", otherKeys)
	}

	// Verify own-turn scoped keys for sam include USER_KEY.
	samScoped := scopedCompanyKeysForPerson("sam")
	if len(samScoped) != 1 || samScoped[0].Name != "USER_KEY" {
		t.Fatalf("sam scoped keys = %+v, want [USER_KEY]", samScoped)
	}

	// Verify chat-area notices for priya (sees ORG_KEY + TEAM_KEY, NOT USER_KEY; Team-scoped sorted first).
	notices := api.computeCompanyKeyNotices("priya", apicontract.CompanyKeyNoticesRequest{})
	if len(notices.Notices) != 2 || notices.Notices[0].Name != "TEAM_KEY" || notices.Notices[1].Name != "ORG_KEY" {
		t.Fatalf("priya notices = %+v, want [TEAM_KEY, ORG_KEY]", notices.Notices)
	}
	// Apply all clears notices for priya.
	cleared := api.computeCompanyKeyNotices("priya", apicontract.CompanyKeyNoticesRequest{ApplyAll: true})
	if len(cleared.Notices) != 0 {
		t.Fatalf("priya notices after ApplyAll = %+v, want empty", cleared.Notices)
	}

	// Delete TEAM_KEY -> priya gets a removed notice, sam does not.
	if err := api.deleteManagedGlobalSecret(ctx, "admin", "TEAM_KEY"); err != nil {
		t.Fatalf("delete TEAM_KEY: %v", err)
	}
	priyaRemoved := api.computeCompanyKeyNotices("priya", apicontract.CompanyKeyNoticesRequest{})
	if len(priyaRemoved.Notices) != 1 || priyaRemoved.Notices[0].Kind != "removed" || priyaRemoved.Notices[0].Name != "TEAM_KEY" {
		t.Fatalf("priya removed notices = %+v, want [removed TEAM_KEY]", priyaRemoved.Notices)
	}
	samNotices := api.computeCompanyKeyNotices("sam", apicontract.CompanyKeyNoticesRequest{})
	for _, n := range samNotices.Notices {
		if n.Name == "TEAM_KEY" {
			t.Fatalf("sam should not receive TEAM_KEY removal notice: %+v", samNotices.Notices)
		}
	}

	// Verify company_secrets tool works for admin and refuses writes from non-admin without leaking values.
	callTool := func(userID string, args map[string]any) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/external/tools", nil)
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: userID}))
		api.externalCompanySecretsCall(rec, req, args)
		return rec
	}

	if rec := callTool("priya", map[string]any{"action": "set", "name": "NOPE", "value": "x"}); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin set status = %d, want 403", rec.Code)
	}
	if rec := callTool("admin", map[string]any{"action": "set", "name": "NEW_API_KEY", "value": "super-secret-value", "access": "scoped", "allowed_teams": []any{"Engineering"}}); rec.Code != http.StatusOK {
		t.Fatalf("admin set status = %d body=%s", rec.Code, rec.Body.String())
	} else if strings.Contains(rec.Body.String(), "super-secret-value") {
		t.Fatalf("company_secrets set echoed secret value: %s", rec.Body.String())
	}
	if rec := callTool("priya", map[string]any{"action": "list"}); rec.Code != http.StatusOK {
		t.Fatalf("priya list status = %d body=%s", rec.Code, rec.Body.String())
	} else {
		var body struct {
			Keys []struct {
				Name string `json:"name"`
			} `json:"keys"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		names := []string{}
		for _, k := range body.Keys {
			names = append(names, k.Name)
		}
		if !slices.Contains(names, "NEW_API_KEY") || !slices.Contains(names, "ORG_KEY") || slices.Contains(names, "USER_KEY") {
			t.Fatalf("priya list names = %v, want ORG_KEY + NEW_API_KEY (no USER_KEY)", names)
		}
	}
	if rec := callTool("admin", map[string]any{"action": "set_access", "name": "NEW_API_KEY", "access": "organization"}); rec.Code != http.StatusOK {
		t.Fatalf("admin set_access status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !companyKeyAllowedForPerson("NEW_API_KEY", "sam") {
		t.Fatal("NEW_API_KEY should reach sam after set_access=organization")
	}
	if rec := callTool("admin", map[string]any{"action": "delete", "name": "NEW_API_KEY", "confirm": "NEW_API_KEY"}); rec.Code != http.StatusOK {
		t.Fatalf("admin delete status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestCompanySecretsInChatProjection(t *testing.T) {
	_ = managedGlobalTestAPI(t)
	resetCompanyKeysPolicyCacheForTest()
	t.Cleanup(resetCompanyKeysPolicyCacheForTest)
	markCompanyKeysMoved("test")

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

	rawTools, executors, _ := createCustomTools(false, "admin", "sess-company-secrets", "Crew/test")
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
	var vaultTool *mcpagent.ToolDefinition
	for i := range projected {
		if projected[i].Name == "vault" {
			vaultTool = &projected[i]
			break
		}
	}
	if vaultTool == nil {
		t.Fatal("projected custom tools missing vault family")
	}

	props, _ := vaultTool.InputSchema["properties"].(map[string]any)
	actionProp, _ := props["action"].(map[string]any)
	actionEnum, _ := actionProp["enum"].([]any)
	offered := map[string]bool{}
	for _, a := range actionEnum {
		offered[a.(string)] = true
	}
	for _, want := range []string{
		"company_secrets_list",
		"company_secrets_targets",
		"company_secrets_set",
		"company_secrets_set_access",
		"company_secrets_delete",
	} {
		if !offered[want] {
			t.Fatalf("projected vault tool missing action %q; offered=%v", want, actionEnum)
		}
	}

	adminCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "admin", Username: "admin"})
	priyaCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "priya", Username: "priya"})
	samCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "sam", Username: "sam"})
	delegatedAdminCtx := context.WithValue(adminCtx, crewMacSharedAskKey{}, &crewMacSharedAsk{Sender: "priya"})
	webhookAdminCtx := context.WithValue(adminCtx, directWebhookExecutionKey{}, true)

	// Non-admin, delegated shared-ask, and webhook turns cannot mutate Organization Vault keys.
	if _, err := vaultTool.Execute(priyaCtx, map[string]any{"action": "company_secrets_set", "name": "DENIED_KEY", "value": "secret"}); err == nil {
		t.Fatal("expected non-admin company_secrets_set to fail")
	}
	if _, err := vaultTool.Execute(delegatedAdminCtx, map[string]any{"action": "company_secrets_set", "name": "DENIED_KEY", "value": "secret"}); err == nil {
		t.Fatal("expected delegated shared-ask company_secrets_set to fail")
	}
	if _, err := vaultTool.Execute(webhookAdminCtx, map[string]any{"action": "company_secrets_set", "name": "DENIED_KEY", "value": "secret"}); err == nil {
		t.Fatal("expected webhook company_secrets_set to fail")
	}

	// Admin lists targets, saves a Team-scoped key, updates access, and deletes via projected `vault`.
	targetsOut, err := vaultTool.Execute(adminCtx, map[string]any{"action": "company_secrets_targets"})
	if err != nil || !strings.Contains(targetsOut, "Engineering") {
		t.Fatalf("company_secrets_targets = %q, err=%v", targetsOut, err)
	}
	setOut, err := vaultTool.Execute(adminCtx, map[string]any{
		"action":        "company_secrets_set",
		"name":          "IN_CHAT_KEY",
		"value":         "super-secret-do-not-echo",
		"access":        "scoped",
		"allowed_teams": []any{"Engineering"},
	})
	if err != nil || !strings.Contains(setOut, "IN_CHAT_KEY") || strings.Contains(setOut, "super-secret-do-not-echo") {
		t.Fatalf("company_secrets_set = %q, err=%v", setOut, err)
	}
	priyaList, err := vaultTool.Execute(priyaCtx, map[string]any{"action": "company_secrets_list"})
	if err != nil || !strings.Contains(priyaList, "IN_CHAT_KEY") {
		t.Fatalf("priya company_secrets_list = %q, err=%v", priyaList, err)
	}
	samList, err := vaultTool.Execute(samCtx, map[string]any{"action": "company_secrets_list"})
	if err != nil || strings.Contains(samList, "IN_CHAT_KEY") {
		t.Fatalf("sam should not see Team-scoped IN_CHAT_KEY: %q, err=%v", samList, err)
	}
	if _, err := vaultTool.Execute(adminCtx, map[string]any{
		"action": "company_secrets_set_access",
		"name":   "IN_CHAT_KEY",
		"access": "organization",
	}); err != nil {
		t.Fatalf("company_secrets_set_access failed: %v", err)
	}
	samList, err = vaultTool.Execute(samCtx, map[string]any{"action": "company_secrets_list"})
	if err != nil || !strings.Contains(samList, "IN_CHAT_KEY") {
		t.Fatalf("sam should see IN_CHAT_KEY after organization scope: %q, err=%v", samList, err)
	}
	delOut, err := vaultTool.Execute(adminCtx, map[string]any{
		"action":  "company_secrets_delete",
		"name":    "IN_CHAT_KEY",
		"confirm": "IN_CHAT_KEY",
	})
	if err != nil || !strings.Contains(delOut, "IN_CHAT_KEY") {
		t.Fatalf("company_secrets_delete = %q, err=%v", delOut, err)
	}
}

func TestCompanyKeysAlwaysOnWithoutLegacyMarker(t *testing.T) {
	api := managedGlobalTestAPI(t)
	resetCompanyKeysPolicyCacheForTest()
	t.Cleanup(resetCompanyKeysPolicyCacheForTest)

	withMemoryUserDirectory(t, `{"users":[
		{"id":"admin","username":"admin","email":"admin@example.com","admin":true,"can_create":true,"products":["work","mcp-gateway"]},
		{"id":"priya","username":"priya","email":"priya@example.com","can_create":true,"products":["work","mcp-gateway"]}
	]}`)

	// Even with a pre-existing plain key and no legacy company-keys-moved marker, Organization Keys stay on.
	if err := api.saveManagedGlobalSecretWithPolicy(context.Background(), "admin", "EXISTING_KEY", "val", false, "organization", nil, nil, true); err != nil {
		t.Fatalf("save EXISTING_KEY: %v", err)
	}
	if !companyKeysOn() {
		t.Fatal("expected companyKeysOn() to be true without legacy marker")
	}
	view, err := api.companyKeysFor(context.Background(), "priya")
	if err != nil || !view.On || !slices.Contains(view.Keys, "EXISTING_KEY") {
		t.Fatalf("expected priya companyKeysFor on=true with EXISTING_KEY, got view=%+v err=%v", view, err)
	}
}
