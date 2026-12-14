package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

func TestPluginCompatibility(t *testing.T) {
	const provider = "codex-cli"
	sk := skills.Skill{FilePath: "plugins/tools/abc/demo/SKILL.md", FolderName: "demo", Frontmatter: skills.SkillFrontmatter{Name: "demo", Description: "example"}, Content: "Test", SourceType: "plugin"}
	dir := t.TempDir()
	folder := filepath.Join(dir, ".agents", "skills", "demo")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	for file, content := range map[string]string{".agentworks-managed": "managed", "SKILL.md": "---\nname: demo\ndescription: example\nmetadata:\n  agentworks-release: " + skills.PluginProjectionID(sk.FilePath) + "\n---\nTest\n"} {
		if err := os.WriteFile(filepath.Join(folder, file), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	inv, err := skills.ReadRuntimeInventory(dir)
	if err != nil {
		t.Fatal(err)
	}
	cat := currentNativeSkillChoices(runtimeSkillsResponse{RuntimeInventory: inv, Provider: provider, Transport: "app-server", Directory: dir, Prepared: true, SessionID: "s"}, provider)
	if len(cat.Skills) != 0 || len(cat.projected) != 1 {
		t.Fatal("projection must wait for inventory join")
	}
	v := codingCLIVersion{installed: "1.0.0", status: "supported"}
	cat.adapter = pluginAdapterFor(provider, "app-server", v)
	sk.Frontmatter.ArgumentHint = "Optional topic"
	sk.Source = "Tools"
	native := cat.pluginChoice(sk, provider)
	if native.Group == nil || native.Group.ID != "plugin:tools" || native.Group.Name != "Tools" {
		t.Fatal("picker must group by plugin identity, not its display name")
	}
	if native.ArgumentHint != sk.Frontmatter.ArgumentHint {
		t.Fatal("picker lost argument hint")
	}
	if native.NativePath != filepath.Join(folder, "SKILL.md") {
		t.Fatal("matching release not invocable")
	}
	fallback := func(s skills.Skill) {
		t.Helper()
		c := cat.pluginChoice(s, provider)
		if c.NativePath != "" || c.ID == native.ID {
			t.Fatal("unsafe native selection")
		}
	}
	changed := sk
	changed.FilePath = "plugins/tools/def/demo/SKILL.md"
	fallback(changed)
	changed = sk
	changed.Content = "modified"
	fallback(changed)
	cat.adapter = pluginAdapterFor(provider, "tmux", v)
	fallback(sk)
	v.installed = "1.1.0"
	cat.adapter = pluginAdapterFor(provider, "app-server", v)
	if cat.pluginChoice(sk, provider).ID == native.ID {
		t.Fatal("stale CLI version")
	}
	for _, status := range []string{"unknown", "unsupported"} {
		v.status = status
		cat.adapter = pluginAdapterFor(provider, "app-server", v)
		fallback(sk)
	}
}

func TestPluginAttachmentConflict(t *testing.T) {
	const file = "plugins/tools/digest/sample/SKILL.md"
	if !conflictingPluginAttachment(file, "sample", "") || !conflictingPluginAttachment(file, "sample", "other") {
		t.Fatal("a replacement would shadow the selected release")
	}
	if conflictingPluginAttachment(file, "other", "") || conflictingPluginAttachment(file, "sample", skills.PluginProjectionID(file)) || conflictingPluginAttachment("", "sample", "") {
		t.Fatal("unexpected attachment removal")
	}
}
