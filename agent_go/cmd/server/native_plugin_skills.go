package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

// claudePluginSkill is one skill the program loads from the person's own setup:
// their personal skills folder, or (Plugin set) a Claude Code plugin they
// installed and turned on. The picker lists them so a person can choose one.
type claudePluginSkill struct {
	Name, Description, Plugin, PluginKey, Path string
}

// claudeConfigHome is where Claude keeps its settings and plugins for the
// account that launches it (CLAUDE_CONFIG_DIR, else ~/.claude).
func claudeConfigHome() string {
	if dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude")
}

// personalNativeSkills lists what the program loads from the person's own
// setup on this Mac: ~/.claude/skills and turned-on plugins for Claude,
// ~/.agents/skills for Codex.
func personalNativeSkills(provider, projectDir string) []claudePluginSkill {
	switch provider {
	case "claude-code":
		home := claudeConfigHome()
		if home == "" {
			return nil
		}
		return append(skillsInFolder(filepath.Join(home, "skills"), ""), claudePluginSkills(home, projectDir)...)
	case "codex-cli", "muse-cli":
		home, err := os.UserHomeDir()
		if err != nil {
			return nil
		}
		return skillsInFolder(filepath.Join(home, ".agents", "skills"), "")
	}
	return nil
}

// skillsInFolder reads <dir>/*/SKILL.md (following links, as the programs do),
// skipping skills marked not user-invocable. A plugin's skills are named
// <plugin>:<skill>.
func skillsInFolder(dir, plugin string) []claudePluginSkill {
	files, _ := filepath.Glob(filepath.Join(dir, "*", "SKILL.md"))
	sort.Strings(files)
	var out []claudePluginSkill
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		front, _, err := skills.ParseSkillFile(string(content))
		if err != nil || front == nil || front.UserInvocable != nil && !*front.UserInvocable {
			continue
		}
		name := firstNonEmptyTrimmed(front.Name, filepath.Base(filepath.Dir(file)))
		if plugin != "" {
			name = plugin + ":" + name
		}
		out = append(out, claudePluginSkill{Name: name, Description: front.Description, Plugin: plugin, Path: file})
	}
	return out
}

func readClaudeEnabledPlugins(path string, into map[string]bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var settings struct {
		EnabledPlugins map[string]bool `json:"enabledPlugins"`
	}
	if json.Unmarshal(raw, &settings) != nil {
		return
	}
	for key, on := range settings.EnabledPlugins {
		into[key] = on
	}
}

// claudePluginSkills lists the user-invocable skills of installed, turned-on
// plugins: user-scope ones always, project/local-scope ones only for their own
// project folder. Settings layer as Claude applies them (user, project, local).
func claudePluginSkills(configHome, projectDir string) []claudePluginSkill {
	if configHome == "" {
		return nil
	}
	enabled := map[string]bool{}
	readClaudeEnabledPlugins(filepath.Join(configHome, "settings.json"), enabled)
	if projectDir != "" {
		readClaudeEnabledPlugins(filepath.Join(projectDir, ".claude", "settings.json"), enabled)
		readClaudeEnabledPlugins(filepath.Join(projectDir, ".claude", "settings.local.json"), enabled)
	}
	raw, err := os.ReadFile(filepath.Join(configHome, "plugins", "installed_plugins.json"))
	if err != nil {
		return nil
	}
	var installed struct {
		Plugins map[string][]struct {
			Scope       string `json:"scope"`
			InstallPath string `json:"installPath"`
			ProjectPath string `json:"projectPath"`
		} `json:"plugins"`
	}
	if json.Unmarshal(raw, &installed) != nil {
		return nil
	}
	keys := make([]string, 0, len(installed.Plugins))
	for key := range installed.Plugins {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var out []claudePluginSkill
	for _, key := range keys {
		if !enabled[key] {
			continue
		}
		plugin, _, _ := strings.Cut(key, "@")
		for _, entry := range installed.Plugins[key] {
			if entry.Scope != "user" && (projectDir == "" || filepath.Clean(entry.ProjectPath) != filepath.Clean(projectDir)) {
				continue
			}
			installedSkills := skillsInFolder(filepath.Join(entry.InstallPath, "skills"), plugin)
			for i := range installedSkills {
				installedSkills[i].PluginKey = key
			}
			out = append(out, installedSkills...)
			break
		}
	}
	return out
}
