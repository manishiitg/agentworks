package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

func TestCompanySkillsRemoteSyncMacAndSSH(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	resetRemoteCompanySkillsCacheForTest()
	t.Cleanup(resetRemoteCompanySkillsCacheForTest)

	// Fake company server in memory, verifying bearer auth and supporting list/get/targets/publish/access/delete.
	var (
		mu             sync.Mutex
		skillVersion   = "v_1"
		skillBody      = "---\nname: release-notes\ndescription: Customer release notes\n---\nWrite clear notes v1.\n"
		publishedCount = 0
		accessUpdated  = false
		deletedSlug    = ""
		lastAuthHeader = ""
	)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		lastAuthHeader = r.Header.Get("Authorization")
		if lastAuthHeader != "Bearer company-skills-jwt" {
			externalError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "invalid token")
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/company-skills":
			externalJSON(w, map[string]any{
				"skills": []companyskills.SkillSummary{
					{
						Slug:            "release-notes",
						Name:            "Release notes",
						Description:     "Customer release notes",
						Version:         skillVersion,
						DisplayVersion:  "1.0",
						FileCount:       1,
						PublishedByName: "Priya Nair",
						Access:          "company",
					},
				},
				"can_publish":         true,
				"can_publish_scripts": false,
				"current_user_id":     "u-alex",
				"is_admin":            false,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/company-skills/targets":
			externalJSON(w, map[string]any{
				"people": []companySkillTargetPerson{{ID: "u-sam", Name: "Sam Chen", Email: "sam@example.com"}},
				"teams":  []companySkillTargetTeam{{ID: "team-1", Name: "Engineering"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/company-skills/release-notes":
			externalJSON(w, companyskills.SkillPackage{
				SkillSummary: companyskills.SkillSummary{
					Slug:           "release-notes",
					Name:           "Release notes",
					Description:    "Customer release notes",
					Version:        skillVersion,
					DisplayVersion: "1.0",
					FileCount:      1,
					Access:         "company",
				},
				Files: []companyskills.SkillFileInput{
					{Path: "SKILL.md", Content: skillBody},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/company-skills":
			var req struct {
				Slug                  string `json:"slug"`
				Access                string `json:"access"`
				RequireExplicitAccess bool   `json:"require_explicit_access"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.RequireExplicitAccess && req.Access == "" {
				externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Specify access before publishing.")
				return
			}
			publishedCount++
			externalJSON(w, companyskills.SkillSummary{
				Slug:           req.Slug,
				Name:           req.Slug,
				Version:        "v_pub1",
				DisplayVersion: "1.0",
				Access:         req.Access,
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/company-skills/release-notes/access":
			accessUpdated = true
			externalJSON(w, companyskills.SkillSummary{
				Slug:         "release-notes",
				Access:       "users",
				AllowedTeams: []string{"Engineering"},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/company-skills/release-notes":
			deletedSlug = "release-notes"
			externalJSON(w, map[string]any{"deleted": true, "slug": "release-notes"})
		default:
			externalError(w, http.StatusNotFound, "NOT_FOUND", "not found")
		}
	}))
	defer remote.Close()

	api := &StreamingAPI{}
	router := mux.NewRouter()
	router.HandleFunc("/api/company-skills", api.handleListCompanySkills).Methods("GET")
	router.HandleFunc("/api/company-skills", api.handlePublishCompanySkill).Methods("POST")
	router.HandleFunc("/api/company-skills/targets", api.handleListCompanySkillTargets).Methods("GET")
	router.HandleFunc("/api/company-skills/{slug}", api.handleGetCompanySkill).Methods("GET")
	router.HandleFunc("/api/company-skills/{slug}/access", api.handleUpdateCompanySkillAccess).Methods("PUT")
	router.HandleFunc("/api/company-skills/{slug}", api.handleDeleteCompanySkill).Methods("DELETE")

	withDefaultUser := func(req *http.Request) *http.Request {
		return req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: "default", Username: "default"}))
	}

	// 1) Unlinked local machine: available=false with reason=no_server; tool call fails cleanly.
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, withDefaultUser(httptest.NewRequest(http.MethodGet, "/api/company-skills", nil)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"available":false`) || !strings.Contains(rec.Body.String(), `"reason":"no_server"`) {
		t.Fatalf("unlinked GET /api/company-skills = %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withDefaultUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil)), map[string]any{"action": "list"})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unlinked externalCompanySkillsCall status = %d, want 503; body=%s", rec.Code, rec.Body.String())
	}

	// 2) Link one company server PLUS one SSH connection (SSH connection must be ignored by teamServerConnections).
	if err := writeDesktopConnections("default", []desktopConnection{
		{
			ID:     "srv-company",
			Name:   "Example Corp",
			Server: remote.URL,
			Token:  "company-skills-jwt",
			User:   UserInfo{ID: "u-alex", Username: "alex"},
		},
		{
			ID:   "ssh-devbox",
			Name: "devbox",
			Kind: desktopConnectionKindSSH,
		},
	}); err != nil {
		t.Fatalf("writeDesktopConnections: %v", err)
	}

	// GET /api/company-skills proxies to the company server and returns available=true + server_name.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, withDefaultUser(httptest.NewRequest(http.MethodGet, "/api/company-skills", nil)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"available":true`) || !strings.Contains(rec.Body.String(), `"server_name":"Example Corp"`) || !strings.Contains(rec.Body.String(), `"release-notes"`) {
		t.Fatalf("linked GET /api/company-skills = %d %s", rec.Code, rec.Body.String())
	}

	// GET /api/company-skills/{slug} fetches files from company server.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, withDefaultUser(httptest.NewRequest(http.MethodGet, "/api/company-skills/release-notes", nil)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Write clear notes v1.") {
		t.Fatalf("linked GET /api/company-skills/release-notes = %d %s", rec.Code, rec.Body.String())
	}

	// External tool: list_targets, publish (requires explicit access), set_access, delete.
	rec = httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withDefaultUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil)), map[string]any{"action": "list_targets"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "sam@example.com") || !strings.Contains(rec.Body.String(), "Engineering") {
		t.Fatalf("linked list_targets = %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withDefaultUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil)), map[string]any{
		"action": "publish",
		"slug":   "new-skill",
		"files":  []any{map[string]any{"path": "SKILL.md", "content": "---\nname: new-skill\n---\nhi\n"}},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("publish without access expected 400, got %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withDefaultUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil)), map[string]any{
		"action": "publish",
		"slug":   "new-skill",
		"access": "company",
		"files":  []any{map[string]any{"path": "SKILL.md", "content": "---\nname: new-skill\n---\nhi\n"}},
	})
	if rec.Code != http.StatusOK || publishedCount != 1 {
		t.Fatalf("publish with access failed: status=%d count=%d body=%s", rec.Code, publishedCount, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withDefaultUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil)), map[string]any{
		"action":        "set_access",
		"slug":          "release-notes",
		"access":        "users",
		"allowed_teams": []any{"Engineering"},
	})
	if rec.Code != http.StatusOK || !accessUpdated {
		t.Fatalf("set_access failed: status=%d updated=%v body=%s", rec.Code, accessUpdated, rec.Body.String())
	}

	// search_skills and '/' slash picker include remote company skills in IsLocalMode().
	defaultCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "default", Username: "default"})
	if out := companySkillSearch(defaultCtx, "release"); !strings.Contains(out, "company:release-notes") {
		t.Fatalf("companySkillSearch in local mode missing release-notes: %q", out)
	}
	slashCatalog := nativeSkillCatalog{Provider: "claude-code"}
	appendCompanySkillChoices(withDefaultUser(httptest.NewRequest(http.MethodGet, "/api/skills/invocation", nil)), &slashCatalog, "claude-code")
	found := false
	for _, c := range slashCatalog.Skills {
		if c.ID == "company:release-notes" {
			found = true
		}
	}
	if !found || !slashCatalog.Prepared || !slashCatalog.Supported {
		t.Fatalf("slash picker missing remote company skill in local mode: %+v", slashCatalog)
	}

	// Install + auto-update into local workspace; locally edited copy is preserved.
	installCalls := 0
	fakeWS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		installCalls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer fakeWS.Close()

	mu.Lock()
	skillVersion = "v_2"
	skillBody = "---\nname: release-notes\ndescription: Customer release notes\n---\nWrite clear notes v2.\n"
	mu.Unlock()
	invalidateRemoteCompanySkillsCache("default", "srv-company")

	inv := &skills.WorkspaceInventory{
		Skills: []skills.Skill{
			{
				FolderName:  "release-notes",
				FilePath:    "skills/release-notes/SKILL.md",
				BrainSource: `{"slug":"release-notes","version":"v_1"}`,
				BrainEdited: false,
			},
			{
				FolderName:  "edited-skill",
				FilePath:    "skills/edited-skill/SKILL.md",
				BrainSource: `{"slug":"release-notes","version":"v_1"}`,
				BrainEdited: true,
			},
		},
	}
	updated := syncInstalledCompanySkills(defaultCtx, companyskills.Actor{UserID: "default"}, fakeWS.URL, "Crew/demo", inv)
	if updated != 1 || installCalls != 1 {
		t.Fatalf("expected 1 auto-updated skill in local mode, got updated=%d calls=%d", updated, installCalls)
	}
	if !strings.Contains(inv.Skills[0].Content, "Write clear notes v2.") {
		t.Fatalf("expected updated content in inventory, got %q", inv.Skills[0].Content)
	}

	// Delete action proxies to company server.
	rec = httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withDefaultUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil)), map[string]any{
		"action": "delete",
		"slug":   "release-notes",
	})
	if rec.Code != http.StatusOK || deletedSlug != "release-notes" {
		t.Fatalf("delete failed: status=%d deletedSlug=%q body=%s", rec.Code, deletedSlug, rec.Body.String())
	}

	// 3) Unreachable server: returns available=false reason=unreachable (never empty available=true).
	remote.Close()
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, withDefaultUser(httptest.NewRequest(http.MethodGet, "/api/company-skills", nil)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"available":false`) || !strings.Contains(rec.Body.String(), `"reason":"unreachable"`) {
		t.Fatalf("unreachable GET /api/company-skills = %d %s", rec.Code, rec.Body.String())
	}
	_ = bytes.NewReader
}
