package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

func TestPluginOnboarding(t *testing.T) {
	home := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		file := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const dir = "plugins/cache/toolkit"
	for _, name := range []string{"one", "two"} {
		write(dir+"/skills/"+name+"/SKILL.md", "---\nname: "+name+"\ndescription: Local skill\n---\nInstructions")
	}
	write(dir+"/skills/one/notes.md", "support")
	registry, _ := json.Marshal(map[string]any{"plugins": map[string]any{
		"toolkit@example": []any{
			map[string]string{"scope": "user", "version": "1.2", "installPath": filepath.Join(home, dir)},
			map[string]string{"scope": "project", "projectPath": "/project", "installPath": filepath.Join(home, dir)},
			map[string]string{"scope": "user", "installPath": filepath.Join(filepath.Dir(home), "outside")},
		}}})
	write("plugins/installed_plugins.json", string(registry))
	sources := claudeImportPluginSources(home, "own")
	if len(sources) != 1 || len(admittedRegistrySources(home, "own", "/different")) != 0 || len(admittedRegistrySources(home, "own", "/project")) != 1 {
		t.Fatal("registry leaked another scope")
	}
	groups := setupGroups(append(sources, sources...))
	if len(groups) != 1 || len(groups[0].Rows) != 2 || groups[0].Scope != "personal" {
		t.Fatalf("package not grouped: %#v", groups)
	}
	cat := setupCatalog{PersonalAvailable: true}
	ctx := context.Background()
	p, req := setupCandidate(ctx, "Crew/first", groups[0], cat)
	if p.Status != "ready" || p.Version != "1.2" || p.ID == "" || req.Scope != "personal" || req.Base != "" {
		t.Fatalf("bad preview %#v", p)
	}
	b, err := pluginbundle.Inspect(ctx, req)
	if err != nil || string(b.Files["one"]["notes.md"]) != "support" {
		t.Fatalf("lost support file: %v", err)
	}
	cat.Personal = []setupRecord{{Current: b.Release}}
	for _, root := range []string{"Crew/first", "Crew/second"} {
		next, _ := setupCandidate(ctx, root, groups[0], cat)
		if next.Status != "installed" {
			t.Fatal("duplicate offered")
		}
	}
	write(dir+"/skills/one/notes.md", "edited")
	changed, _ := setupCandidate(ctx, "Crew/first", groups[0], cat)
	if changed.ID == p.ID || changed.Status != "conflict" {
		t.Fatal("changed selection still valid")
	}
	cat.Installed = cat.Personal
	cat.Personal = nil
	changed, _ = setupCandidate(ctx, "Crew/second", groups[0], cat)
	if changed.Status != "conflict" {
		t.Fatal("pin not respected")
	}
	write(dir+"/skills/one/.env", "example")
	bad, _ := setupCandidate(ctx, "Crew/first", groups[0], cat)
	if bad.Status != "unsupported" || bad.ID != "" {
		t.Fatal("private file offered")
	}
	missing := setupGroups([]skills.NativeSource{{Root: home, Directory: "missing", Prefix: "gone:"}})
	unavailable, _ := setupCandidate(ctx, "Crew/first", missing[0], cat)
	if unavailable.Status != "unavailable" {
		t.Fatal("missing plugin selectable")
	}
}

func TestPluginOnboardingStandalone(t *testing.T) {
	base := t.TempDir()
	for _, sub := range []string{"skills", ".claude/skills"} {
		folder := filepath.Join(base, sub, "sample")
		if err := os.MkdirAll(folder, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte("---\nname: sample\ndescription: local\n---\nHello"), 0600); err != nil {
			t.Fatal(err)
		}
		g := setupGroups([]skills.NativeSource{{Root: base, Directory: sub, Label: "Project · test"}})
		if len(g) != 1 {
			t.Fatalf("source %s missing", sub)
		}
		p, _ := setupCandidate(context.Background(), "Crew/a", g[0], setupCatalog{})
		if p.Scope != "project" || sub == "skills" && p.Status != "ready" || sub != "skills" && p.Status != "installed" {
			t.Fatalf("unexpected status %#v", p)
		}
	}
}

func TestNativePluginRefresh(t *testing.T) {
	root := t.TempDir()
	write := func(rel, text string) {
		t.Helper()
		target := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(".codex-plugin/plugin.json", `{"name":"writing","version":"1","skills":"./skills"}`)
	write("skills/demo/SKILL.md", "---\nname: demo\ndescription: Example\n---\nExample")
	write("skills/demo/notes.md", "first")
	key, name, v := skills.NativeProjectPackage(root)
	if name != "writing" || v != "1" {
		t.Fatal("package manifest missing")
	}
	src := skills.NativeSource{Root: root, Directory: "skills", Prefix: name + ":", RegistryKey: key, RegistryVersion: v, Label: "Project · local"}
	groups := setupGroups([]skills.NativeSource{src})
	p, req := setupCandidate(context.Background(), "Crew/first", groups[0], setupCatalog{})
	if p.Status != "ready" || len(req.Source) != 71 {
		t.Fatalf("source missing: %s", p.Status)
	}
	original, err := pluginbundle.Inspect(context.Background(), req)
	if err != nil || original.Source != req.Source {
		t.Fatal("lost update source")
	}
	cat := setupCatalog{Installed: []setupRecord{{Current: original.Release}}}
	if !nativeInstalled(cat, req) {
		t.Fatal("installed reference not found")
	}
	req.Action = "install"
	if nativeInstalled(cat, req) {
		t.Fatal("accepted empty update base")
	}
	req.Base = original.Digest
	if !nativeInstalled(cat, req) {
		t.Fatal("expected current version")
	}
	write("skills/demo/notes.md", "second")
	src.RegistryVersion = "2"
	groups = setupGroups([]skills.NativeSource{src})
	req.Archive, err = nativeRefreshArchive(groups, req)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := pluginbundle.Inspect(context.Background(), req)
	if err != nil || updated.ID != original.ID || updated.Version != "2" || updated.Digest == original.Digest {
		t.Fatal("updated content not bound to same plugin")
	}
	if _, err := nativeRefreshArchive(nil, req); err == nil {
		t.Fatal("missing source allowed")
	}
	if _, err := nativeRefreshArchive(append(groups, groups...), req); err == nil {
		t.Fatal("ambiguous version accepted")
	}
	req.Scope = "personal"
	if nativeInstalled(cat, req) {
		t.Fatal("cross-scope lookup")
	}
	if _, err := nativeRefreshArchive(groups, req); err == nil {
		t.Fatal("source switched scope")
	}
	write(".codex-plugin/plugin.json", `{"name":"writing","skills":"../outside"}`)
	if _, name, _ := skills.NativeProjectPackage(root); name != "" {
		t.Fatal("followed custom path")
	}
}
