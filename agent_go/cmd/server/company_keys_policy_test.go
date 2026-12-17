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
