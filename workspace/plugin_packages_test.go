package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
	"github.com/spf13/viper"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginReleaseLifecycle(t *testing.T) {
	docs := t.TempDir()
	old := viper.GetString("docs-dir")
	viper.Set("docs-dir", docs)
	t.Cleanup(func() { viper.Set("docs-dir", old) })
	root := "Crew/plugin-test"
	dir := filepath.Join(docs, root)
	personal := filepath.Join(dir, "skills", "demo")
	if err := os.MkdirAll(personal, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(personal, "SKILL.md"), []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.POST("/plugins", handlePluginPackages)
	router.POST("/list", handleWorkspaceSkillList)
	router.POST("/files", handleWorkspaceSkillFiles)
	archive := func(version string) []byte {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		for path, data := range map[string]string{
			"pkg/plugin.json":                 `{"name":"demo-pack","version":"` + version + `","skills":"./skills"}`,
			"pkg/skills/demo/SKILL.md":        "---\nname: demo\ndescription: demo\n---\n" + version,
			"pkg/skills/demo/assets/data.bin": "\x00\xff",
			"pkg/skills/other/SKILL.md":       "---\nname: other\ndescription: other\n---\n" + version,
		} {
			f, err := z.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.Write([]byte(data)); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	call := func(route string, arg any, code int) string {
		t.Helper()
		raw, _ := json.Marshal(arg)
		var data map[string]any
		_ = json.Unmarshal(raw, &data)
		data["workspace_path"] = root
		raw, _ = json.Marshal(data)
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", route, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("%s: want %d, got %d %s", route, code, w.Code, w.Body)
		}
		return w.Body.String()
	}
	change := func(r pluginbundle.Request) pluginResult {
		t.Helper()
		var result pluginResult
		if err := json.Unmarshal([]byte(call("/plugins", r, 200)), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	r := pluginbundle.Request{Action: "inspect", Archive: archive("1")}
	p := change(r).Preview
	if p == nil || len(p.Skills) != 2 || p.Skills[0].Alias == "demo" {
		t.Fatal("missing collision preview")
	}
	r.Action = "install"
	r.ID = p.ID
	r.Digest = p.Digest
	r.Selected = []string{"demo"}
	first := change(r).Installed[0]
	a := first.Current
	// The view is opt-in and must agree with the actual workspace documents.
	if change(pluginbundle.Request{Action: "list"}).Inventory != nil {
		t.Fatal("ordinary package list scanned guides")
	}
	checkGuide := func(release pluginbundle.Release, want string) {
		t.Helper()
		view := change(pluginbundle.Request{Action: "list", IncludeInventory: true}).Inventory[release.ID]
		alias := release.Skills[0].Alias
		if view.Scope != "project" || view.Digest != release.Digest || len(view.Guides) != 1 || view.Guides[alias] != want {
			t.Fatalf("unexpected view: %+v", view)
		}
		var list struct {
			Documents []workspaceSkillDocument `json:"documents"`
		}
		if err := json.Unmarshal([]byte(call("/list", map[string]any{}, 200)), &list); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range list.Documents {
			if d.Name == alias && d.SourceType == "plugin" {
				found = true
			}
		}
		if found != (want == "available") {
			t.Fatalf("discovery mismatch for %s", want)
		}
	}
	checkGuide(a, "available")
	shadow := filepath.Join(dir, "skills", a.Skills[0].Alias)
	if err := os.Mkdir(shadow, 0700); err != nil {
		t.Fatal(err)
	}
	checkGuide(a, "local_override")
	selected := map[string]any{"name": a.Skills[0].Alias, "plugin_path": pluginDocumentPath(a.ID, a.Digest, a.Skills[0].Alias), "only_path": "SKILL.md"}
	call("/files", selected, 409)
	if err := os.Remove(shadow); err != nil {
		t.Fatal(err)
	}
	guide := filepath.Join(dir, ".plugin-packages", a.Skills[0].GuideHash)
	original, err := os.ReadFile(guide)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(guide, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	checkGuide(a, "content_unavailable")
	call("/files", selected, 409)
	if err := os.WriteFile(guide, original, 0600); err != nil {
		t.Fatal(err)
	}
	checkGuide(a, "available")
	pinned := map[string]any{"name": a.Skills[0].Alias, "plugin_path": pluginDocumentPath(a.ID, a.Digest, a.Skills[0].Alias)}
	call("/files", pinned, 200)
	if body := call("/files", selected, 200); !strings.Contains(body, "assets/data.bin") || strings.Contains(body, "AP8=") || !strings.Contains(body, selected["plugin_path"].(string)) {
		t.Fatal("selected guide included unrelated content or lost binding")
	}
	selected["only_path"] = "assets/data.bin"
	if body := call("/files", selected, 200); !strings.Contains(body, "AP8=") || strings.Contains(body, "RelPath") {
		t.Fatal("expected one exact asset")
	}
	if body := call("/list", map[string]any{"name": a.Skills[0].Alias}, 200); strings.Contains(body, "keep me") || !strings.Contains(body, a.Skills[0].Alias) {
		t.Fatal("lookup returned other documents")
	}
	if len(a.Skills) != 1 {
		t.Fatal("selection ignored")
	}
	if s := call("/list", map[string]any{}, 200); !strings.Contains(s, p.Skills[0].Alias) || !strings.Contains(s, "keep me") {
		t.Fatal(s)
	}
	if s := call("/files", map[string]any{"name": p.Skills[0].Alias}, 200); !strings.Contains(s, "assets/data.bin") || !strings.Contains(s, "AP8=") {
		t.Fatal(s)
	}
	r.Archive = archive("2")
	r.Base = a.Digest
	call("/plugins", r, 400)
	r.Action = "inspect"
	p = change(r).Preview
	r.Action = "install"
	r.Digest = p.Digest
	// Block a staged blob write. Reopening the service must see the old release.
	block := filepath.Join(dir, ".plugin-packages", p.Skills[0].Hash)
	if err := os.Mkdir(block, 0700); err != nil {
		t.Fatal(err)
	}
	call("/plugins", r, 400)
	if change(pluginbundle.Request{Action: "list"}).Installed[0].Current.Version != "1" {
		t.Fatal("partial activation")
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	b := change(r).Installed[0].Current
	checkGuide(b, "available")
	call("/files", pinned, 409)
	call("/files", selected, 409)
	if b.Version != "2" {
		t.Fatal("update lost")
	}
	call("/plugins", r, 400)
	restored := change(pluginbundle.Request{Action: "rollback", ID: p.ID, Base: b.Digest})
	if first.Activation == "" || first.Activation == restored.Installed[0].Activation {
		t.Fatal("rollback restored approval identity")
	}
	if restored.Installed[0].Current.Digest != a.Digest {
		t.Fatal("rollback lost selection")
	}
	checkGuide(a, "available")
	edited := filepath.Join(dir, ".plugin-packages", b.Skills[0].Hash)
	original, err = os.ReadFile(edited)
	if err != nil {
		t.Fatal(err)
	}
	// Block one cleanup with a symlink to matching bytes outside the store.
	blocked := filepath.Join(dir, ".plugin-packages", b.Skills[0].GuideHash)
	external := filepath.Join(dir, "user-guide")
	if err := os.Rename(blocked, external); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, blocked); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(edited, []byte("user edit"), 0600); err != nil {
		t.Fatal(err)
	}
	removed := change(pluginbundle.Request{Action: "remove", ID: p.ID, Base: a.Digest})
	if len(removed.Installed) != 0 || !removed.CleanupIncomplete {
		t.Fatal("remove failed")
	}
	if s := call("/list", map[string]any{}, 200); strings.Contains(s, "demo-pack") || !strings.Contains(s, "keep me") {
		t.Fatal(s)
	}
	r.Base = ""
	call("/plugins", r, 400)
	if raw, err := os.ReadFile(edited); err != nil || string(raw) != "user edit" {
		t.Fatal("edited file overwritten")
	}
	if _, err := os.Stat(filepath.Join(dir, ".plugin-packages", a.Skills[0].GuideHash)); !os.IsNotExist(err) {
		t.Fatal("unreferenced guide retained")
	}
	list := pluginbundle.Request{Action: "list"}
	if !change(list).CleanupIncomplete {
		t.Fatal("pending cleanup lost after reopening")
	}
	if info, err := os.Lstat(blocked); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("removed symlink")
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(external, blocked); err != nil {
		t.Fatal(err)
	}
	if !change(list).CleanupIncomplete {
		t.Fatal("forgot edited file")
	}
	if _, err := os.Stat(blocked); !os.IsNotExist(err) {
		t.Fatal("did not retry recovered blob")
	}
	// A reinstall can reclaim a pending blob before another retry.
	if err := os.WriteFile(edited, original, 0600); err != nil {
		t.Fatal(err)
	}
	if change(r).CleanupIncomplete || change(list).CleanupIncomplete {
		t.Fatal("reinstall did not settle cleanup")
	}
	if raw, err := os.ReadFile(edited); err != nil || !bytes.Equal(raw, original) {
		t.Fatal("reinstalled file removed")
	}
}

func TestPersonalPluginScopes(t *testing.T) {
	base := t.TempDir()
	state := filepath.Join(base, "state")
	docs := filepath.Join(base, "docs")
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	old := viper.GetString("docs-dir")
	viper.Set("docs-dir", docs)
	t.Cleanup(func() { viper.Set("docs-dir", old) })
	projects := map[string]any{}
	for _, name := range []string{"first", "second", "other"} {
		owner := "owner"
		if name == "other" {
			owner = "other"
		}
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Join(dir, ".agentworks"), 0700); err != nil {
			t.Fatal(err)
		}
		projects["work/"+name] = map[string]any{"product": "work", "folder": name, "owner_id": owner, "project_id": "id-" + name, "local_root": dir}
	}
	for _, dir := range []string{docs, filepath.Join(state, "ownership")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := json.Marshal(map[string]any{"projects": projects})
	if err := os.WriteFile(filepath.Join(state, "ownership", "projects.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.POST("/plugins", handlePluginPackages)
	router.POST("/list", handleWorkspaceSkillList)
	router.POST("/files", handleWorkspaceSkillFiles)
	call := func(project, actor, route string, arg map[string]any, want int) string {
		t.Helper()
		arg["workspace_path"] = "Crew/" + project
		body, _ := json.Marshal(arg)
		req := httptest.NewRequest("POST", route, bytes.NewReader(body))
		req.Header.Set("X-Plugin-Actor", actor)
		if arg["checked"] == true {
			req.Header.Set("X-Plugin-Catalog-Check", "1")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s", project, route, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for path, text := range map[string]string{"pkg/plugin.json": `{"name":"demo-pack","version":"1","skills":"./skills"}`, "pkg/skills/demo/SKILL.md": "---\nname: demo\ndescription: demo\n---\nprivate-guide", "pkg/skills/demo/note.md": "support", "pkg/skills/other/SKILL.md": "---\nname: other\ndescription: other\n---\nproject-guide"} {
		f, err := z.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	install := func(scope, name string) pluginRecord {
		prefix := ""
		if scope == "personal" || scope == "default" {
			prefix = scope + ":"
		}
		in := map[string]any{"scope": scope, "action": prefix + "inspect", "archive": buf.Bytes()}
		var result pluginResult
		if err := json.Unmarshal([]byte(call("first", "owner", "/plugins", in, 200)), &result); err != nil || result.Preview == nil {
			t.Fatal(err)
		}
		in["digest"] = result.Preview.Digest
		in["selected"] = []string{name}
		if scope == "personal" || scope == "default" {
			in["scope"] = "project"
			in["action"] = "install"
			call("first", "owner", "/plugins", in, 400)
			in["scope"] = scope
		}
		in["action"] = prefix + "install"
		if err := json.Unmarshal([]byte(call("first", "owner", "/plugins", in, 200)), &result); err != nil {
			t.Fatal(err)
		}
		if scope == "personal" || scope == "default" {
			return result.Personal[0]
		}
		return result.Installed[0]
	}
	defaultPreview := func(want string) {
		t.Helper()
		in := map[string]any{"scope": "default", "action": "default:inspect", "archive": buf.Bytes()}
		call("first", "", "/plugins", in, 400)
		var result pluginResult
		if err := json.Unmarshal([]byte(call("first", "owner", "/plugins", in, 200)), &result); err != nil || result.ResolvedScope != want {
			t.Fatalf("default scope = %s, want %s: %v", result.ResolvedScope, want, err)
		}
	}
	defaultPreview("personal")
	own := install("default", "demo")
	check := func(project, actor string, want bool) {
		t.Helper()
		if strings.Contains(call(project, actor, "/list", map[string]any{}, 200), "private-guide") != want {
			t.Fatalf("visibility %s %s", project, actor)
		}
	}
	check("second", "owner", true)
	check("second", "", false)
	check("second", "other", false)
	check("other", "owner", false)
	check("other", "other", false)
	files := map[string]any{"name": "demo"}
	if !strings.Contains(call("second", "owner", "/files", files, 200), "note.md") {
		t.Fatal("support missing")
	}
	call("second", "other", "/files", files, 404)
	visibility := map[string]any{"action": "personal:hide", "scope": "personal", "id": own.Current.ID, "base": own.Current.Digest}
	call("first", "other", "/plugins", visibility, 400)
	hidden := call("first", "owner", "/plugins", visibility, 200)
	if !strings.Contains(hidden, `"hidden":true`) || strings.Contains(hidden, "hidden_in") {
		t.Fatal("private preferences not projected")
	}
	check("first", "owner", false)
	var unaffected pluginResult
	if err := json.Unmarshal([]byte(call("second", "owner", "/plugins", map[string]any{"action": "list"}, 200)), &unaffected); err != nil || len(unaffected.Personal) != 1 || unaffected.Personal[0].Activation != own.Activation {
		t.Fatal("hiding changed another project's activation", err)
	}
	check("second", "owner", true)
	call("first", "owner", "/files", files, 404)
	visibility["action"] = "personal:show"
	call("first", "owner", "/plugins", visibility, 200)
	check("first", "owner", true)
	pin := install("project", "other")
	defaultPreview("project")
	// A damaged personal listing cannot strand a valid project preview without its scope.
	indices, err := filepath.Glob(filepath.Join(state, "personal-plugins", "*", ".plugin-packages", "index.json"))
	if err != nil || len(indices) != 1 {
		t.Fatalf("personal index: %v %v", indices, err)
	}
	backup, err := os.ReadFile(indices[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(indices[0], []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	defaultPreview("project")
	if err := os.WriteFile(indices[0], backup, 0600); err != nil {
		t.Fatal(err)
	}
	check("first", "owner", false)
	check("second", "owner", true)
	remove := map[string]any{"action": "remove", "id": pin.Current.ID, "base": pin.Current.Digest}
	call("first", "owner", "/plugins", remove, 200)
	check("first", "owner", true)
	pin = install("project", "other")
	remove = map[string]any{"action": "personal:remove", "scope": "personal", "id": own.Current.ID, "base": own.Current.Digest}
	call("first", "other", "/plugins", remove, 400)
	call("second", "owner", "/plugins", remove, 200)
	check("second", "owner", false)
	if !strings.Contains(call("first", "owner", "/list", map[string]any{}, 200), "project-guide") {
		t.Fatal("pin lost")
	}
	catalog := map[string]any{"action": "catalog:inspect", "source": "company-plugin:demo-pack", "archive": buf.Bytes()}
	call("other", "other", "/plugins", catalog, 400)
	catalog["checked"] = true
	catalog["catalog_binding"] = strings.Repeat("a", 64)
	var result pluginResult
	if err := json.Unmarshal([]byte(call("other", "other", "/plugins", catalog, 200)), &result); err != nil || result.Preview == nil {
		t.Fatal(err)
	}
	catalog["digest"] = result.Preview.Digest
	catalog["selected"] = []string{"demo"}
	catalog["action"] = "catalog:install"
	catalog["catalog_binding"] = strings.Repeat("b", 64)
	call("other", "other", "/plugins", catalog, 400)
	catalog["catalog_binding"] = strings.Repeat("a", 64)
	call("other", "other", "/plugins", catalog, 200)
	check("other", "other", false)
	call("other", "other", "/files", files, 404)
	if strings.Contains(call("other", "owner", "/plugins", map[string]any{"action": "list"}, 200), "company-plugin:") {
		t.Fatal("metadata escaped owner")
	}
	if !strings.Contains(call("other", "other", "/list", map[string]any{"checked": true}, 200), strings.Repeat("a", 64)) {
		t.Fatal("missing catalog identity")
	}
	if strings.Contains(call("other", "owner", "/list", map[string]any{"checked": true}, 200), "private-guide") {
		t.Fatal("other actor saw catalog guide")
	}

	var prior pluginResult
	if err := json.Unmarshal([]byte(call("other", "other", "/plugins", map[string]any{"action": "list"}, 200)), &prior); err != nil || len(prior.Installed) != 1 {
		t.Fatal(err)
	}
	r := prior.Installed[0]
	// Change release and restore through the same authenticated workspace route.
	var next bytes.Buffer
	writer := zip.NewWriter(&next)
	for path, body := range map[string]string{"pkg/plugin.json": `{"name":"demo-pack","version":"2","skills":"./skills"}`, "pkg/skills/demo/SKILL.md": "---\nname: demo\ndescription: demo\n---\nsecond"} {
		f, err := writer.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	catalog["archive"] = next.Bytes()
	catalog["action"] = "catalog:inspect"
	var reviewed, updated, restored pluginResult
	if err := json.Unmarshal([]byte(call("other", "other", "/plugins", catalog, 200)), &reviewed); err != nil || reviewed.Preview == nil {
		t.Fatal(err)
	}
	catalog["base"] = r.Current.Digest
	catalog["digest"] = reviewed.Preview.Digest
	catalog["action"] = "catalog:install"
	if err := json.Unmarshal([]byte(call("other", "other", "/plugins", catalog, 200)), &updated); err != nil || len(updated.Installed) != 1 {
		t.Fatal(err)
	}
	rollback := map[string]any{"action": "catalog:rollback", "id": r.Current.ID, "source": r.Current.Source, "catalog_binding": catalog["catalog_binding"], "base": updated.Installed[0].Current.Digest, "digest": r.Current.Digest}
	call("other", "other", "/plugins", rollback, 400)
	rollback["checked"] = true
	rollback["digest"] = "wrong"
	call("other", "other", "/plugins", rollback, 400)
	rollback["digest"] = r.Current.Digest
	if err := json.Unmarshal([]byte(call("other", "other", "/plugins", rollback, 200)), &restored); err != nil || len(restored.Installed) != 1 || restored.Installed[0].Current.Digest != r.Current.Digest || restored.Installed[0].Activation == r.Activation {
		t.Fatal("rollback did not restore only the reviewed bytes")
	}
	keep := map[string]any{"action": "catalog:keep", "source": r.Current.Source, "id": r.Current.ID, "base": r.Current.Digest, "checked": true, "catalog_binding": strings.Repeat("b", 64)}
	call("other", "other", "/plugins", keep, 400)
	keep["catalog_binding"] = catalog["catalog_binding"]
	var saved pluginResult
	if err := json.Unmarshal([]byte(call("other", "other", "/plugins", keep, 200)), &saved); err != nil || len(saved.Installed) != 1 || !saved.Installed[0].Archived || saved.Installed[0].Activation != "" {
		t.Fatal("archive still active")
	}
	if strings.Contains(call("other", "other", "/list", map[string]any{"checked": true}, 200), "private-guide") {
		t.Fatal("archived guide rediscovered")
	}
	call("other", "other", "/files", map[string]any{"checked": true, "name": "demo"}, 404)
	call("other", "other", "/plugins", map[string]any{"action": "rollback", "id": r.Current.ID, "base": r.Current.Digest}, 400)
	call("other", "other", "/plugins", map[string]any{"action": "remove", "id": r.Current.ID, "base": r.Current.Digest}, 200)

}

func TestPluginGuidePins(t *testing.T) {
	a, b, c := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	record := func(id, child string) pluginRecord {
		r := pluginbundle.Release{ID: id, Digest: id, Skills: []pluginbundle.Skill{{Name: "guide"}}}
		if child != "" {
			r.GuidePins = map[string]string{child: child}
		}
		return pluginRecord{Current: r}
	}
	idx := pluginIndex{a: record(a, b), b: record(b, c), c: record(c, "")}
	if err := idx.validateGuidePins("project"); err != nil {
		t.Fatal(err)
	}
	if idx.validateGuidePins("personal") == nil {
		t.Fatal("personal fallback")
	}
	for _, mode := range []string{"missing", "changed", "cycle", "setup", "runtime"} {
		r := record(c, "")
		switch mode {
		case "cycle":
			r = record(c, a)
		case "changed":
			r.Current.Digest = b
		case "setup":
			r.Current.Skills[0].Setup = true
		case "runtime":
			r.Current.ComponentDigest = a
		}
		idx[c] = r
		if mode == "missing" {
			delete(idx, c)
		}
		if idx.validateGuidePins("project") == nil {
			t.Fatal(mode)
		}
	}
}
