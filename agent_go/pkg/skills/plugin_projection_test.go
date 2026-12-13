package skills

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginProjectionDocuments(t *testing.T) {
	for _, name := range []string{"x.py", "bin/tool.md", "Scripts/a.txt", "hooks/config.md", "x.json", "README", "a/../ref.md", ".claude/config.md", "a/SKILL.md", "asset.bin", "run.sh"} {
		if projectionDocument(name) {
			t.Fatalf("unexpected native document %s", name)
		}
	}
	if projectionText([]byte("#!/bin/sh")) || projectionText([]byte("abc\x00def")) || !projectionDocument("references/info.md") {
		t.Fatal("document classification")
	}
	const release = "plugins/id/digest/demo/SKILL.md"
	const guide = "---\nname: demo\ndescription: sample\n---\nGuide"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q map[string]any
		if json.NewDecoder(r.Body).Decode(&q) != nil || q["name"] != "demo" {
			t.Error("unexpected lookup")
			w.WriteHeader(400)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/list") {
			json.NewEncoder(w).Encode(map[string]any{"documents": []any{map[string]any{"folder_name": "demo", "document": guide, "source_type": "plugin", "file_path": release}}})
			return
		}
		if q["plugin_path"] != release {
			w.WriteHeader(409)
			return
		}
		files := []any{map[string]any{"RelPath": "references/info.md", "Content": []byte("sample")}}
		if q["guide"] == true {
			files = append(files, map[string]any{"RelPath": "SKILL.md", "Content": []byte(guide)})
		}
		if q["workspace_path"] == "Crew/blocked" {
			files = append(files, map[string]any{"RelPath": "scripts/run.py", "Content": []byte("sample")})
		}
		json.NewEncoder(w).Encode(map[string]any{"files": files})
	}))
	defer server.Close()
	if got, err := loadOneAttachable(server.URL, "Crew/blocked", "demo"); err == nil || got != nil {
		t.Fatal("script copied to native attachment")
	}
	if got, err := loadOneAttachable(server.URL, "Crew/docs", "demo"); err != nil || got == nil || len(got.SupportingFiles) != 1 {
		t.Fatal("documentation missing", err)
	}
	root := t.TempDir()
	dir := filepath.Join(root, ".agents", "skills", "demo")
	if e := os.MkdirAll(filepath.Join(dir, "references"), 0700); e != nil {
		t.Fatal(e)
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	formatted := "---\nname: demo\ndescription: sample\nmetadata:\n  agentworks-release: " + PluginProjectionID(release) + "\n---\n\nGuide\n"
	write("SKILL.md", formatted)
	write(".agentworks-managed", "managed")
	verify := func(ws, rev string) bool {
		return VerifyPluginProjection(context.Background(), server.URL, "Crew/"+ws, "demo", rev, root, filepath.Join(dir, "SKILL.md"))
	}
	if verify("docs", release) {
		t.Fatal("missing support file")
	}
	write("references/info.md", "sample")
	if !verify("docs", release) {
		t.Fatal("matching projection not verified")
	}
	if verify("docs", "other") || verify("blocked", release) {
		t.Fatal("release mismatch or unsafe package")
	}
	write("references/info.md", "changed")
	if verify("docs", release) {
		t.Fatal("edited support file")
	}
	write("references/info.md", "sample")
	write("SKILL.md", strings.Replace(formatted, "metadata:", "hooks: {}\nmetadata:", 1))
	if verify("docs", release) {
		t.Fatal("unexpected directive")
	}
	write("SKILL.md", formatted)
	write("extra.md", "left behind")
	if verify("docs", release) {
		t.Fatal("stale file")
	}
	if err := os.Remove(filepath.Join(dir, "extra.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("SKILL.md", filepath.Join(dir, "link.md")); err != nil {
		t.Fatal(err)
	}
	if verify("docs", release) {
		t.Fatal("linked projection")
	}
}
