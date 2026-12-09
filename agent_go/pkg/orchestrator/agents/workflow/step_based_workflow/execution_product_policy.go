package step_based_workflow

import (
	"path/filepath"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowkb"
)

func (hcpo *StepBasedWorkflowOrchestrator) resolveDBAccess(cfg *AgentConfigs) string {
	return resolveDBAccess(cfg)
}
func platformStoreBlockedPaths(workspacePath string) []string {
	blocked := []string{filepath.Join(workspacePath, DBFolderName), filepath.Join(workspacePath, KnowledgebaseFolderName), filepath.Join(workspacePath, LearningsFolderName)}
	if sources, err := workflowkb.Resolve(GetPromptDocsRoot(), workspacePath, nil); err == nil {
		for _, source := range sources {
			if source.Available {
				blocked = append(blocked, source.Path)
			}
		}
	}
	return common.DeduplicateStrings(blocked)
}
func configureNoPlatformStoresSession(sessionID, workspacePath string) {
	blocked := platformStoreBlockedPaths(workspacePath)
	if cfg := common.GetSessionShellConfig(sessionID); cfg != nil {
		blocked = append(blocked, cfg.BlockedPaths...)
	}
	common.SetSessionFolderGuardBlockedPaths(sessionID, common.DeduplicateStrings(blocked))
	common.ReplaceSessionShellEnvPrefix(sessionID, "WORKFLOW_KB_", nil)
	// Empty DB_PATH also replaces a grant inherited from a restored parent session.
	common.SetSessionShellEnv(sessionID, map[string]string{"DB_PATH": "", workflowDBAccessEnv: DBAccessNone, "WORKFLOW_KB_ACCESS": KBAccessNone})
}
