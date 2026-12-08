package server

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// codingAgentGeneratedImagesTargetForTurn resolves the durable workspace folder
// where coding-agent CLIs (Antigravity, Codex) persist images created by their
// native image generation tools so they survive temp/private-home cleanup and
// render inline in AgentWorks chat.
func codingAgentGeneratedImagesTargetForTurn(selectedFolder, userID string, readOnly bool) (llmtypes.CodingAgentGeneratedImagesTarget, bool) {
	if readOnly {
		return llmtypes.CodingAgentGeneratedImagesTarget{}, false
	}
	folder := strings.TrimSpace(selectedFolder)
	if folder != "" {
		if roots, found, err := crewStorageRoots(folder); err == nil && found && strings.TrimSpace(roots.Files) != "" {
			return llmtypes.CodingAgentGeneratedImagesTarget{
				Dir:             filepath.Join(roots.Files, "outputs", "generated-images"),
				WorkspacePrefix: path.Join(roots.FilesPath(), "outputs", "generated-images"),
			}, true
		}
	}
	docs := strings.TrimSpace(fsutil.WorkspaceDocsRoot())
	if docs == "" {
		return llmtypes.CodingAgentGeneratedImagesTarget{}, false
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		uid = "default"
	}
	return llmtypes.CodingAgentGeneratedImagesTarget{
		Dir:             filepath.Join(docs, filepath.FromSlash(workspaceref.PhysicalPathOf(uid, "Chats")), "generated-images"),
		WorkspacePrefix: "Chats/generated-images",
	}, true
}
