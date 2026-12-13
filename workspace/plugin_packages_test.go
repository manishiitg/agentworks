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
	a := change(r).Installed[0].Current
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
	if err := os.WriteFile(guide, original, 0600); err != nil {
		t.Fatal(err)
	}
	checkGuide(a, "available")
	pinned := map[string]any{"name": a.Skills[0].Alias, "plugin_path": pluginDocumentPath(a.ID, a.Digest, a.Skills[0].Alias)}
	call("/files", pinned, 200)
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
	if b.Version != "2" {
		t.Fatal("update lost")
	}
	call("/plugins", r, 400)
	restored := change(pluginbundle.Request{Action: "rollback", ID: p.ID, Base: b.Digest})
	if restored.Installed[0].Current.Digest != a.Digest {
		t.Fatal("rollback lost selection")
	}
	checkGuide(a, "available")
	edited := filepath.Join(dir, ".plugin-packages", b.Skills[0].Hash)
	if err := os.WriteFile(edited, []byte("user edit"), 0600); err != nil {
		t.Fatal(err)
	}
	if len(change(pluginbundle.Request{Action: "remove", ID: p.ID, Base: a.Digest}).Installed) != 0 {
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
}
