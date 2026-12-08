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
)

func TestCompanySkillsHTTPAndExternalTool(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"admin","username":"admin","admin":true},{"id":"priya","username":"priya","admin":false}]}`)

	api := &StreamingAPI{}
	router := mux.NewRouter()
	router.HandleFunc("/api/company-skills", api.handleListCompanySkills).Methods("GET")
	router.HandleFunc("/api/company-skills", api.handlePublishCompanySkill).Methods("POST")
	router.HandleFunc("/api/company-skills/{slug}", api.handleGetCompanySkill).Methods("GET")
	router.HandleFunc("/api/company-skills/{slug}", api.handleDeleteCompanySkill).Methods("DELETE")

	withUser := func(req *http.Request, id string) *http.Request {
		return req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: id, Username: id}))
	}

	// Non-admin publishes text-only skill.
	body, _ := json.Marshal(map[string]any{
		"files": []map[string]any{
			{"path": "SKILL.md", "content": "---\nname: standup-summary\ndescription: Summarize daily standup\n---\nKeep it brief.\n"},
		},
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, withUser(httptest.NewRequest(http.MethodPost, "/api/company-skills", bytes.NewReader(body)), "priya"))
	if rec.Code != http.StatusOK {
		t.Fatalf("priya text publish status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Non-admin refused when publishing a script skill.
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

	// Admin publishes script skill via external tool dispatch.
	rec = httptest.NewRecorder()
	api.externalCompanySkillsCall(rec, withUser(httptest.NewRequest(http.MethodPost, "/api/external/tools", nil), "admin"), map[string]any{
		"action": "publish",
		"slug":   "deploy-helper",
		"files": []any{
			map[string]any{"path": "SKILL.md", "content": "---\nname: deploy-helper\ndescription: Helper\n---\n"},
			map[string]any{"path": "scripts/run.sh", "content": "echo hi\n"},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("admin script publish via tool status=%d body=%s", rec.Code, rec.Body.String())
	}

	// search_skills helper finds company skills independent of Brain.
	searchOut := companySkillSearch(context.Background(), "standup")
	if !strings.Contains(searchOut, "company:standup-summary") {
		t.Fatalf("expected company:standup-summary in search output, got %q", searchOut)
	}

	// Source slug parsing handles both company:<slug> and legacy brain:<folder>.
	if slug, ok := companySkillSlug("company:standup-summary"); !ok || slug != "standup-summary" {
		t.Fatalf("company prefix parse failed: %q %v", slug, ok)
	}
	if slug, ok := companySkillSlug("brain:Skills/standup-summary"); !ok || slug != "standup-summary" {
		t.Fatalf("legacy brain prefix parse failed: %q %v", slug, ok)
	}
}
