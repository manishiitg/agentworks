package step_based_workflow

import (
	"context"
	"strings"
	"testing"
)

// The Relay product is retired. A saved workflow.json that still names a
// product kind never runs as a workflow (and never gets a no-stores mode).
func TestRetiredProductKindRefusesToRun(t *testing.T) {
	base := newFakeWorkspaceAPIWithContent(t, map[string]string{"Workflow/old/workflow.json": `{"kind":"relay","code_layout_version":1}`})
	base.SetWorkspacePath("Workflow/old")
	c := &StepBasedWorkflowOrchestrator{BaseOrchestrator: base}
	if err := c.loadCodeLayout(context.Background()); err == nil || !strings.Contains(err.Error(), "unsupported workflow kind") {
		t.Fatalf("retired kind loaded: %v", err)
	}
}

func TestRetiredLearningConfigDoesNotChangeDBKBOrSkills(t *testing.T) {
	for _, version := range []string{"1.0.50", "1.0.51"} {
		t.Run(version, func(t *testing.T) {
			base := newFakeWorkspaceAPIWithContent(t, map[string]string{"Workflow/guides/workflow.json": `{"code_layout_version":1,"version":"` + version + `"}`})
			base.SetWorkspacePath("Workflow/guides")
			c := &StepBasedWorkflowOrchestrator{BaseOrchestrator: base}
			if err := c.loadCodeLayout(context.Background()); err != nil {
				t.Fatal(err)
			}
			cfg := &AgentConfigs{LearningsAccess: LearningsAccessReadWrite, LearningObjective: "Historical how-to objective", KnowledgebaseAccess: KBAccessReadWrite, EnabledSkills: []string{"workflow-how-to"}}
			if c.resolveDBAccess(cfg) != DBAccessReadWrite || !c.UseKnowledgebase() || len(cfg.EnabledSkills) != 1 {
				t.Fatal("skills migration removed other capabilities")
			}
			access := c.constrainAgentWriteAccess(cfg, AgentWriteAccess{DB: true, Knowledgebase: true, Learnings: true})
			if !access.DB || !access.Knowledgebase || access.Learnings {
				t.Fatalf("wrong access: %+v", access)
			}
		})
	}
}
