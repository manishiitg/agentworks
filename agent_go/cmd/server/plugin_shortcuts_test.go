package server

import (
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

func TestPluginShortcutChoice(t *testing.T) {
	var catalog nativeSkillCatalog
	for _, source := range []string{"alpha", "beta"} {
		alias := "check"
		if source == "beta" {
			alias = "p-12345678-check"
		}
		sk := skills.Skill{FolderName: alias, FilePath: "plugins/" + source + "/digest/" + alias + "/SKILL.md", Source: source, CatalogGuide: "check"}
		catalog.Skills = append(catalog.Skills, catalog.pluginChoice(sk, "codex-cli"))
	}
	saved := map[string]string{}
	rows := pluginShortcuts(catalog.Skills, saved, nil)
	if len(rows["check"].Choices) != 2 || rows["check"].Selected != "" {
		t.Fatal("ambiguous aliases must stay distinct")
	}
	id := catalog.Skills[1].ID
	if !changeShortcut(saved, rows, "check", id) || pluginShortcuts(catalog.Skills, saved, nil)["check"].Selected != id {
		t.Fatal("did not select exact source")
	}
	stale := pluginShortcuts(catalog.Skills[:1], saved, nil)
	if !stale["check"].Saved || stale["check"].Selected != "" || changeShortcut(saved, stale, "check", id) {
		t.Fatal("stale choice redirected or accepted")
	}
	if !changeShortcut(saved, stale, "check", "") || len(saved) != 0 {
		t.Fatal("unable to forget stale choice")
	}
	if shortcutFile("owner", "Crew/a") == shortcutFile("owner", "Crew/b") || shortcutFile("owner", "Crew/a") == shortcutFile("other", "Crew/a") {
		t.Fatal("preference leaked across projects or people")
	}
}
