package workproduct

import (
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

func TestLearnSkillAndCommandRegistered(t *testing.T) {
	if err := RegisterProductSkills(); err != nil {
		t.Fatalf("RegisterProductSkills: %v", err)
	}
	if !skills.IsBuiltinSkill("learn") {
		t.Fatal("expected built-in learn skill to be registered")
	}
	def := skills.BuiltinDefinition("learn")
	if def == nil {
		t.Fatal("expected BuiltinDefinition(learn) to be non-nil")
	}
	for _, want := range []string{"MEMORY.md", "skills/<name>/SKILL.md", "Save / Skip", "direct commit/push", "If the repo says nothing, open a PR", "commit directly or open a PR", "Organization"} {
		if !strings.Contains(def.Content, want) {
			t.Errorf("learn skill missing %q", want)
		}
	}

	manifest, err := WorkManifest()
	if err != nil {
		t.Fatalf("WorkManifest: %v", err)
	}
	foundSkill := false
	for _, name := range manifest.Chat["builder"].Skills {
		if name == "learn" {
			foundSkill = true
			break
		}
	}
	if !foundSkill {
		t.Fatal("expected chat.builder.skills to include learn")
	}

	foundCmd := false
	for _, cmd := range manifest.Profile.Commands {
		if cmd.Name == "learn" {
			foundCmd = true
			if strings.TrimSpace(cmd.Description) == "" || strings.TrimSpace(cmd.Prompt) == "" {
				t.Fatalf("learn command missing description or prompt: %+v", cmd)
			}
			break
		}
	}
	if !foundCmd {
		t.Fatal("expected profile.commands to include /learn")
	}

	prompt := LearnCommandPrompt()
	if !strings.Contains(prompt, "learn") || !strings.Contains(prompt, "{{context}}") {
		t.Fatalf("unexpected LearnCommandPrompt: %q", prompt)
	}
}
