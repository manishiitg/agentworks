package server

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowtypes"
)

// crewBlockingWorkflows returns the display names of workflows that currently
// attach this Crew. The workflow owner must remove those attachments first.
func crewBlockingWorkflows(ctx context.Context, profileID, projectID, workspacePath string) ([]string, error) {
	targetRoot := workflowtypes.CanonicalCrewAttachmentRoot(workspacePath)
	if targetRoot == "" {
		return nil, fmt.Errorf("Project workspace path is missing")
	}
	folders, err := listWorkspaceFolders(ctx)
	if err != nil {
		return nil, fmt.Errorf("list workflows: %w", err)
	}
	var blocking []string
	for _, folder := range folders {
		content, exists, err := readFileFromWorkspace(ctx, manifestPath(folder))
		if err != nil {
			return nil, fmt.Errorf("inspect workflow %s: %w", folder, err)
		}
		if exists {
			var manifest struct {
				Label           string                         `json:"label"`
				Name            string                         `json:"name"`
				CrewAttachments []workflowtypes.CrewAttachment `json:"crew_attachments"`
			}
			if err := json.Unmarshal([]byte(content), &manifest); err != nil {
				return nil, fmt.Errorf("parse workflow %s: %w", folder, err)
			}
			for _, attachment := range manifest.CrewAttachments {
				if strings.EqualFold(strings.TrimSpace(attachment.CrewProfileID), strings.TrimSpace(profileID)) &&
					strings.TrimSpace(attachment.CrewProjectID) == strings.TrimSpace(projectID) &&
					workflowtypes.CanonicalCrewAttachmentRoot(attachment.CrewWorkspacePath) == targetRoot {
					name := strings.TrimSpace(manifest.Label)
					if name == "" {
						name = strings.TrimSpace(manifest.Name)
					}
					if name == "" {
						name = path.Base(strings.Trim(folder, "/"))
					}
					blocking = append(blocking, name)
					break
				}
			}
		}
	}

	return blocking, nil
}

// crewUsedByWorkflow checks saved workflow attachments before deleting a Crew.
// The workflow owner must remove attachments first.
func crewUsedByWorkflow(ctx context.Context, profileID, projectID, workspacePath string) (bool, error) {
	blocking, err := crewBlockingWorkflows(ctx, profileID, projectID, workspacePath)
	if err != nil {
		return false, err
	}
	return len(blocking) > 0, nil
}
