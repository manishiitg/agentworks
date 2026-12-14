package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

func TestCatalogBundleAccess(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // The organization catalog lives outside the Team state root.
	var requests atomic.Int32
	var version, binding atomic.Value
	binding.Store("")
	const guide = "---\nname: first\ndescription: sample\n---\nprivate guide"
	f, _ := newExternalCrewCommandFixture(t, func(r *gin.Engine) {
		r.POST("/api/skills/workspace/list", func(c *gin.Context) {
			c.JSON(200, gin.H{"documents": []any{gin.H{"folder_name": "first", "file_path": "plugins/sample/123/first/SKILL.md", "document": guide, "source_type": "plugin", "catalog_source": "company-plugin:example", "catalog_version": version.Load(), "catalog_binding": binding.Load()}}})
		})
		r.POST("/api/skills/workspace/files", func(c *gin.Context) {
			c.Header("X-Plugin-Catalog-Source", "company-plugin:example")
			c.Header("X-Plugin-Catalog-Version", version.Load().(string))
			c.Header("X-Plugin-Catalog-Binding", binding.Load().(string))
			var request map[string]any
			if c.ShouldBindJSON(&request) == nil && request["only_path"] != nil {
				content := "private note"
				if request["only_path"] == "SKILL.md" {
					content = guide
				}
				c.JSON(200, gin.H{"content": []byte(content), "names": []string{"SKILL.md", "references/note.md"}, "plugin_path": "plugins/sample/123/first/SKILL.md", "catalog_source": "company-plugin:example", "catalog_version": version.Load(), "catalog_binding": binding.Load()})
				return
			}
			c.JSON(200, gin.H{"files": []gin.H{{"RelPath": "references/note.md", "Content": []byte("private note")}}})
		})
		r.POST("/api/skills/workspace/plugins", func(c *gin.Context) {
			var input pluginbundle.Request
			if err := c.ShouldBindJSON(&input); err != nil {
				t.Error(err)
				c.Status(400)
				return
			}
			if input.Action == "list" {
				c.JSON(200, gin.H{"installed": []any{}})
				return
			}
			b, err := pluginbundle.Inspect(c.Request.Context(), input)
			if err != nil || len(b.Skills) != 2 {
				t.Error("expected two inspected guides", err)
				c.Status(400)
				return
			}
			requests.Add(1)
			c.JSON(200, gin.H{"preview": b.Release})
		})
	})
	router := mux.NewRouter()
	RegisterSkillRoutes(router, f.api)
	author := &UserClaims{UserID: "other", Username: "other"}
	recipient := &UserClaims{UserID: "owner", Username: "owner"}
	args := map[string]any{"action": "publish", "access": "users", "allowed_users": []any{"owner"}, "files": []companyskills.SkillFileInput{
		{Path: "plugin.json", Content: `{"name":"example","description":"two guides"}`},
		{Path: "skills/first/SKILL.md", Content: "---\nname: first\ndescription: sample\n---\nprivate guide"},
		{Path: "skills/second/SKILL.md", Content: "---\nname: second\ndescription: sample\n---\nsample"},
	}}
	publish := func() companyskills.SkillSummary {
		t.Helper()
		w := httptest.NewRecorder()
		f.api.externalCompanySkillsCall(w, adminRequest("POST", "/api/external/tools", "", author, nil), args)
		var result companyskills.SkillSummary
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatalf("publish %d %s", w.Code, w.Body.String())
		}
		return result
	}
	preview := publish()
	if !preview.PreviewOnly || preview.PluginPreview == "" {
		t.Fatal("expected preview")
	}
	args["plugin_preview"] = preview.PluginPreview
	release := publish()
	version.Store(release.Version)
	if release.PreviewOnly || len(release.PluginGuides) != 2 {
		t.Fatal("expected published release")
	}
	call := func(raw string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, adminRequest("POST", "/skills/plugins/packages?workspace_path="+externalCommandCrewRoot, raw, recipient, nil))
		if w.Code != want {
			t.Fatalf("%s: %d %s", raw, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	visible := call(`{"action":"resolve","id":"company-plugin:example"}`, 200)
	if !strings.Contains(visible, "company-plugin:example") || !strings.Contains(visible, "available") || strings.Contains(visible, "private guide") {
		t.Fatal(visible)
	}
	call(`{"action":"inspect","source":"company-plugin:example","archive":"YQ=="}`, 400)
	call(`{"action":"inspect","source":"company-plugin:example"}`, 200)
	const session = "bundle-reader"
	markOwnChatTurn(session, "owner", externalCommandCrewRoot, true)
	defer markOwnChatTurn(session, "owner", externalCommandCrewRoot, false)
	read := installedSkillResolver(externalCommandCrewRoot, session, "owner")
	selected := selectedSkillResolver(externalCommandCrewRoot, session, "owner", "plugins/sample/123/first/SKILL.md")
	if file, e := selected("first", ""); e != nil || !strings.Contains(file.Content, "private guide") || strings.Contains(file.Content, "description:") {
		t.Fatal("selected guide", e)
	}
	if file, e := selected("first", "references/note.md"); e != nil || file.Content != "private note" {
		t.Fatal("selected reference", e)
	}
	stale := selectedSkillResolver(externalCommandCrewRoot, session, "owner", "plugins/sample/old/first/SKILL.md")
	if _, e := stale("first", ""); e == nil {
		t.Fatal("substituted guide")
	}
	if _, e := stale("first", "references/note.md"); e == nil {
		t.Fatal("substituted reference")
	}
	if _, err := read("first", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := read("first", "references/note.md"); err != nil {
		t.Fatal(err)
	}
	refs := confirmedCatalogReads("owner", externalCommandCrewRoot, session, false)
	if len(refs) != 1 || refs[0].ID != "company-plugin:example" || refs[0].Digest != release.Version {
		t.Fatalf("missing bundle evidence %v", refs)
	}
	binding.Store(strings.Repeat("a", 64))
	if _, err := read("first", ""); err == nil {
		t.Fatal("accepted same slug and version from another catalog")
	}
	if _, err := selected("first", "references/note.md"); err == nil {
		t.Fatal("selected reference crossed catalogs")
	}
	binding.Store("")
	version.Store("stale")
	if _, err := read("first", ""); err == nil {
		t.Fatal("stale version active")
	}
	version.Store(release.Version)
	store, err := companySkillsStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.UpdateAccess(companyskills.Actor{UserID: "other"}, "example", "users", []string{"other"}); err != nil {
		t.Fatal(err)
	}
	call(`{"action":"install","source":"company-plugin:example"}`, 400)
	if _, err := read("first", ""); err == nil {
		t.Fatal("revoked guide returned")
	}
	if _, err := read("first", "references/note.md"); err == nil {
		t.Fatal("revoked reference returned")
	}
	if _, e := selected("first", ""); e == nil {
		t.Fatal("revoked selection")
	}
	if _, e := selected("first", "references/note.md"); e == nil {
		t.Fatal("revoked selected file")
	}
	if requests.Load() != 1 {
		t.Fatal("untrusted archive or revoked install reached workspace")
	}
	if strings.Contains(call(`{"action":"resolve","id":"company-plugin:example"}`, 200), "example") {
		t.Fatal("revoked metadata")
	}
}

func TestCatalogBundleStatus(t *testing.T) {
	for _, tc := range []struct {
		version string
		hidden  bool
		skills  int
		state   string
	}{
		{"v", false, 1, "partial"}, {"old", false, 2, "different_version"}, {"v", false, 2, "installed"}, {"v", true, 2, "hidden"}, {"v", false, 2, "policy_blocked"},
	} {
		rows := []resolvedCatalogPlugin{{catalogPluginRef: catalogPluginRef{"company-plugin:sample", "v"}, Guides: []string{"first", "second"}, State: "available"}}
		record := map[string]any{"policy_blocked": tc.state == "policy_blocked", "hidden": tc.hidden, "current": map[string]any{"source": rows[0].ID, "version": tc.version, "skills": make([]struct{}, tc.skills)}}
		if err := matchCatalogBundles(rows, map[string]any{"personal": []any{record}}, ""); err != nil || rows[0].State != tc.state {
			t.Fatal(tc.state, rows[0], err)
		}
	}
}

func TestCatalogBundleApproval(t *testing.T) {
	a := []unifiedevents.CodingAgentQuestionAnswer{{ID: "plugin_publish", SelectedLabels: []string{publicationChoice}}}
	if !approvedPublication(false, a) || approvedPublication(true, a) || approvedPublication(false, nil) {
		t.Fatal("only explicit owner approval is valid")
	}
	a[0].OtherText = "yes"
	if approvedPublication(false, a) {
		t.Fatal("freeform accepted")
	}
	a[0].OtherText = ""
	a[0].ID = "plugin_read"
	if approvedPublication(false, a) {
		t.Fatal("cross-request approval")
	}
}
