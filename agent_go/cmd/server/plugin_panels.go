package server

import (
	"fmt"
	"strings"
)

// Version 1 is intentionally closed: one task, one or two independent
// read-only roles, progress, questions or findings, and an unsent draft.
// Only trusted catalog entries supply prompts. No client code or HTML.
type pluginPanel struct {
	Version      int      `json:"version"`
	Roles        []string `json:"roles"`
	Output       string   `json:"output"`
	Input        string   `json:"input"`
	Context      string   `json:"context"`
	instructions string
}

func panelFor(command string) *pluginPanel {
	for _, p := range defaultPlugins {
		if p.Command == command {
			return p.Panel
		}
	}
	return nil
}

func (p *pluginPanel) validate(input startDiscussRequest) error {
	if p == nil || p.Version != 1 || len(input.Models) < 1 || len(input.Models) > len(p.Roles) || len(input.Models) > 2 || strings.TrimSpace(input.Question) == "" || input.LastAnswer != "" || input.MaxRounds > 1 || input.Mode != "" {
		return fmt.Errorf("choose a plugin, enter a task and select one or two connected accounts")
	}
	seen := map[string]bool{}
	for _, m := range input.Models {
		key := strings.TrimSpace(m.Engine) + "\x00" + strings.TrimSpace(m.ConnectionID)
		if seen[key] || strings.TrimSpace(m.ConnectionID) == "" || strings.TrimSpace(m.Engine) == "" {
			return fmt.Errorf("select a different connected account for each role")
		}
		seen[key] = true
	}
	return nil
}

func (p *pluginPanel) prompt(role, task string) string {
	return fmt.Sprintf("Your role is %s. Work independently in read-only plan mode. Do not edit files, contact others or start other agents. %s\n\nTask and user-provided context:\n%s", role, p.instructions, task)
}
