package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

func TestCatalogPluginJoin(t *testing.T) {
	visible := []companyskills.SkillSummary{{Slug: "guide", Name: "Guide", Version: "current", PublishedBy: "hidden-author", AllowedUsers: []string{"hidden-user"}}}
	inv := &skills.WorkspaceInventory{}
	calls := 0
	inventory := func() (*skills.WorkspaceInventory, error) { calls++; return inv, nil }
	for _, refs := range [][]catalogPluginRef{{}, {{"company:missing", "unknown"}}} {
		rows, err := joinCatalogPlugins(visible, refs, inventory)
		if err != nil || len(rows) != 0 || calls != 0 {
			t.Fatal("hidden references touched project inventory")
		}
	}
	for _, tc := range []struct {
		marker string
		edited bool
		state  string
	}{
		{"", false, "name_conflict"},
		{`{"slug":"guide","version":"current","mine":"personal"}`, false, "name_conflict"},
		{`{"slug":"other","version":"current"}`, false, "name_conflict"},
		{`{"slug":"guide","version":"older"}`, false, "different_version"},
		{`{"slug":"guide","version":"current"}`, true, "local_changes"},
		{`{"slug":"guide","version":"current"}`, false, "installed"},
	} {
		inv.Skills = []skills.Skill{{FolderName: "guide", BrainSource: tc.marker, BrainEdited: tc.edited}}
		refs := []catalogPluginRef{{"company:guide", "older"}, {"company:guide", "current"}, {"company:hidden", "hidden-version"}}
		rows, err := joinCatalogPlugins(visible, refs, inventory)
		raw, _ := json.Marshal(rows)
		if err != nil || len(rows) != 1 || rows[0].State != tc.state || !rows[0].VersionDiffers || strings.Contains(string(raw), "hidden") {
			t.Fatalf("%s: %s %v", tc.state, raw, err)
		}
	}
}

func TestCatalogPluginRecipient(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // The organization catalog lives outside the Team state root.
	f, _ := newExternalCrewCommandFixture(t, func(r *gin.Engine) {
		r.POST("/api/skills/workspace/list", func(c *gin.Context) { c.JSON(200, gin.H{"documents": []any{}}) })
	})
	store, err := companySkillsStore()
	if err != nil {
		t.Fatal(err)
	}
	// #7785: the right project but no owner-originated turn is not a wrong-project error.
	req := adminRequest("POST", "/skills/plugins/packages", "", &UserClaims{UserID: "owner", Username: "owner"}, nil)
	ctx := context.WithValue(req.Context(), pluginToolCallKey{}, true)
	if person, reason := catalogCaller(ctx, externalCommandCrewRoot); person != "" || reason != "owner_turn_required" {
		t.Fatalf("expected owner turn refusal, got %q %q", person, reason)
	}
	author := companyskills.Actor{UserID: "other"}
	summary, err := store.PublishFor(author, "guide", []companyskills.SkillFileInput{{Path: "SKILL.md", Content: "---\nname: guide\ndescription: sample\n---\nprivate body"}}, "users", []string{"owner"})
	if err != nil {
		t.Fatal(err)
	}
	router := mux.NewRouter()
	RegisterSkillRoutes(router, f.api)
	check := func(user string, available bool) {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, adminRequest("POST", "/skills/plugins/packages?workspace_path="+externalCommandCrewRoot, `{"action":"resolve","id":"company:guide","digest":"earlier","actor":"other"}`, &UserClaims{UserID: user, Username: user}, nil))
		if user != "owner" {
			if w.Code == 200 {
				t.Fatal("unrelated project accepted")
			}
			return
		}
		var out struct {
			Plugins []resolvedCatalogPlugin `json:"plugins"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || strings.Contains(w.Body.String(), "private body") {
			t.Fatalf("unexpected response %d %s", w.Code, w.Body.String())
		}
		if available {
			if len(out.Plugins) != 1 || out.Plugins[0].State != "available" || out.Plugins[0].Digest != summary.Version || !out.Plugins[0].VersionDiffers {
				t.Fatalf("missing available release %s", w.Body.String())
			}
		} else if strings.TrimSpace(w.Body.String()) != `{"plugins":[]}` {
			t.Fatalf("revocation leaked metadata %s", w.Body.String())
		}
	}
	check("owner", true)
	check("other", false)
	if _, err = store.UpdateAccess(author, "guide", "users", []string{"other"}); err != nil {
		t.Fatal(err)
	}
	check("owner", false)
}

func TestCatalogLinkStatus(t *testing.T) {
	const link = "https://github.com/example/kit/tree/1234567890abcdef1234567890abcdef12345678"
	visible := []companyskills.SkillSummary{{Slug: "kit", Name: "Kit", Version: "v1", PluginGitHub: link}}
	rows, err := joinCatalogPlugins(visible, nil, nil)
	if err != nil || len(rows) != 1 || rows[0].ID != "company-plugin:kit" || rows[0].GitHub != link {
		t.Fatal("link misclassified", err)
	}
	// #7642: the same slug under the other kind is not a match.
	refs := []catalogPluginRef{catalogReference(visible[0]), {ID: "company:kit", Digest: "v1"}}
	exact, err := joinCatalogPlugins(visible, refs, nil)
	if err != nil || len(exact) != 1 || exact[0].catalogPluginRef != refs[0] || exact[0].VersionDiffers {
		t.Fatal("Team reference not resolved exactly", err)
	}
	for i, state := range []string{"partial", "installed"} {
		inv := map[string]any{"installed": []any{map[string]any{"current": map[string]any{"source": "company-plugin:kit", "version": "v1", "upstream_skills": 2, "skills": make([]struct{}, i+1)}}}}
		if err := matchCatalogBundles(rows, inv, "other"); err != nil || rows[0].State != "policy_blocked" {
			t.Fatal("another account matched an installed release", rows, err)
		}
		if err := matchCatalogBundles(rows, inv, ""); err != nil || rows[0].State != state {
			t.Fatalf("expected %s: %v %v", state, rows, err)
		}
	}
}

func TestPluginWithdrawalPolicy(t *testing.T) {
	for _, tc := range []struct {
		binding, version string
		complete, allow  bool
		want             string
		keep             bool
	}{
		{"device", "", false, true, "unverified", false},
		{"other", "", true, true, "unverified", false},
		{"", "", true, true, "unverified", false},
		{"", "old", true, true, "unverified", false},
		{"other", "old", true, true, "unverified", false},
		{"device", "", true, false, "withdrawn", false},
		{"device", "", true, true, "withdrawn", true},
		{"device", "new", true, true, "update", false},
		{"device", "old", true, true, "active", false},
	} {
		policy := pluginSharePolicy{binding: "device", complete: tc.complete, allow: tc.allow, versions: map[string]string{}}
		if tc.version != "" {
			policy.versions["company-plugin:kit"] = tc.version
		}
		state, keep := policy.status(tc.binding, "company-plugin:kit", "old")
		if state != tc.want || keep != tc.keep {
			t.Fatalf("%+v: %s keep=%t", tc, state, keep)
		}
	}
}

func TestPluginRollbackPolicy(t *testing.T) {
	const source = "company-plugin:kit"
	p := pluginSharePolicy{binding: "device", complete: true, versions: map[string]string{source: "current"}, previous: map[string]string{source: "prior"}}
	if state, _ := p.status("device", source, "prior"); state != "active" {
		t.Fatal("authorized previous release blocked")
	}
	for _, tc := range []struct {
		binding, version string
		complete         bool
	}{{"other", "prior", true}, {"device", "unknown", true}, {"device", "prior", false}, {"device", "", true}} {
		p.complete = tc.complete
		if state, _ := p.status(tc.binding, source, tc.version); state == "active" {
			t.Fatal("unverified history accepted", tc)
		}
	}
	p.complete = true
	delete(p.versions, source)
	if state, _ := p.status("device", source, "prior"); state != "withdrawn" {
		t.Fatal("withdrawal ignored")
	}
}
