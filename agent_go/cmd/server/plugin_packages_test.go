package server

import (
	"github.com/gin-gonic/gin"
	"github.com/gorilla/mux"
	"net/http/httptest"
	"testing"
)

func TestProjectPackageOwner(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t, func(r *gin.Engine) {
		r.POST("/api/skills/workspace/plugins", func(c *gin.Context) { c.JSON(200, gin.H{"installed": []string{}}) })
	})
	router := mux.NewRouter()
	RegisterSkillRoutes(router, f.api)
	for user, want := range map[string]int{"owner": 200, "other": 403} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, adminRequest("POST", "/skills/plugins/packages?workspace_path="+externalCommandCrewRoot, `{"action":"list"}`, crewWriter(user), nil))
		if w.Code != want {
			t.Fatalf("%s got %d want %d: %s", user, w.Code, want, w.Body)
		}
	}
}

func TestPersonalPluginActor(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t, func(r *gin.Engine) {
		r.POST("/api/skills/workspace/plugins", func(c *gin.Context) {
			if got := c.GetHeader("X-Plugin-Actor"); got != "owner" {
				t.Errorf("unexpected actor %q", got)
			}
			c.JSON(200, gin.H{"installed": []string{}})
		})
	})
	router := mux.NewRouter()
	RegisterSkillRoutes(router, f.api)
	req := adminRequest("POST", "/skills/plugins/packages?workspace_path="+externalCommandCrewRoot, `{"action":"list","scope":"personal","actor":"other"}`, crewWriter("owner"), nil)
	blocked := httptest.NewRecorder()
	router.ServeHTTP(blocked, req)
	if blocked.Code != 400 {
		t.Fatalf("access token unexpectedly received personal access: %d", blocked.Code)
	}
	req = adminRequest("POST", "/skills/plugins/packages?workspace_path="+externalCommandCrewRoot, `{"action":"list","scope":"personal","actor":"other"}`, &UserClaims{UserID: "owner", Username: "owner"}, nil)
	req.Header.Set("X-Plugin-Actor", "other")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("owner list: %d %s", rec.Code, rec.Body)
	}
	if _, err := f.api.pluginTool(req.Context(), externalCommandCrewRoot, map[string]any{"plugin_scope": "personal", "plugin_action": "list"}); err == nil {
		t.Fatal("tool without owner turn accessed library")
	}
}
