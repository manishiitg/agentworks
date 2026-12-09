package step_based_workflow

import (
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowkb"
)

// GetEffectiveSkills returns the skills explicitly enabled for this step.
//
// PHASE 5 HARD CUT: the previous fallback to orchestrator.GetSelectedSkills()
// is gone. Step skills are step.EnabledSkills only. Workflow-level
// SelectedSkills are for the workshop builder agent, not for step
// execution. Workflows that relied on cascade need to set
// EnabledSkills per step. Contract 1.0.51 selects workflow-local skills
// explicitly; older workflows may retain their legacy guide context.
func GetEffectiveSkills(stepConfig *AgentConfigs, _ *orchestrator.BaseOrchestrator) []string {
	if stepConfig != nil && len(stepConfig.EnabledSkills) > 0 {
		return stepConfig.EnabledSkills
	}
	return nil
}

// effectiveStepSkills adds workflow-knowledgebase when a workflow uses local knowledgebase.
// Brain is intentionally excluded from workflows (interactive chats and external MCP only).
func (hcpo *StepBasedWorkflowOrchestrator) effectiveStepSkills(stepConfig *AgentConfigs) []string {
	out := GetEffectiveSkills(stepConfig, hcpo.BaseOrchestrator)
	if resolveKnowledgebaseAccess(stepConfig, hcpo.UseKnowledgebase()) == KBAccessNone {
		return out
	}
	if shared, _ := workflowkb.SharedConfig(GetPromptDocsRoot(), hcpo.GetWorkspacePath()); !shared {
		out = appendUniqueSkill(out, "workflow-knowledgebase")
	}
	return out
}

// BuildWorkflowSkillPrompt is gone (Phase 3 rewire). Step skills are
// now attached to the agent via skills.LoadAttachable + AttachSkill in
// appendSupplementaryPrompts; mcpagent.ensureSystemPrompt renders the
// progressive-disclosure listing into the outgoing system prompt and
// CLI adapters project SKILL.md folders to disk via the SkillProjector
// contract. No builder needs to assemble skill markdown manually.

// BuildSkillFolderGuardPaths builds the folder guard paths for skills.
// Returns (readPaths, writePaths) - skills are read-only
func BuildSkillFolderGuardPaths(selectedSkills []string) (readPaths []string, writePaths []string) {
	if len(selectedSkills) == 0 {
		return nil, nil
	}

	// Build list of allowed skill paths (read-only)
	readPaths = make([]string, 0, len(selectedSkills)*2)
	for _, skill := range selectedSkills {
		if _, err := skills.ValidateSkillName(skill); err != nil {
			continue
		}
		for _, root := range skills.WorkspaceSkillDirectories {
			readPaths = append(readPaths, root+"/"+skill+"/", root+"/"+skill)
		}
	}

	// No write paths for skills - they are read-only
	return readPaths, nil
}

func filesystemSkills(skills []string) []string {
	return skills
}

func isBrowserAutomationSkill(skill string) bool {
	return skill == "agent-browser"
}
