package server

import (
	"context"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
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
			var input struct{ Action string }
			if err := c.ShouldBindJSON(&input); err != nil || input.Action != "personal:list" && input.Action != "default:inspect" {
				t.Errorf("unexpected action %s: %v", input.Action, err)
			}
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
	args := map[string]any{"plugin_action": "inspect", "source": "example/sample"}
	if _, err := f.api.pluginTool(req.Context(), externalCommandCrewRoot, args); err == nil {
		t.Fatal("missing owner turn silently fell back to project install")
	}
	const session = "plugin-default-owner-turn"
	ownerOriginatedTurns.Store(session, "owner")
	defer ownerOriginatedTurns.Delete(session)
	ctx := context.WithValue(req.Context(), common.ChatSessionIDKey, session)
	if _, err := f.api.pluginTool(ctx, externalCommandCrewRoot, args); err != nil {
		t.Fatal(err)
	}
}
