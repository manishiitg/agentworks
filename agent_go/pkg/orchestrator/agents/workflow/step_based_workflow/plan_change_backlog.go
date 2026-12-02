package step_based_workflow

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	loggerv2 "github.com/manishiitg/mcpagent/logger/v2"
)

func workflowAbsPath(workspacePath string, parts ...string) string {
	all := append([]string{filepath.FromSlash(strings.Trim(strings.TrimSpace(workspacePath), "/"))}, parts...)
	resolved, err := fsutil.WorkspacePath(GetPromptDocsRoot(), filepath.Join(all...))
	if err != nil {
		return ""
	}
	return resolved
}

// File APIs keep the workflow identity; native processes receive physical
// paths. Translate only this workflow's admitted roots back for API calls.
func workflowAPIPath(workspace, physical string) string {
	if l, found, err := crewroot.LookupExecutable(GetPromptDocsRoot(), workspace); found && err == nil {
		for _, source := range []struct{ disk, logical string }{
			{l.Code, workspace + "/code"}, {l.Definitions, workspace}, {l.Runtime, workspace},
		} {
			if crewroot.Within(source.disk, physical) {
				rel, _ := filepath.Rel(source.disk, physical)
				return filepath.ToSlash(filepath.Join(source.logical, rel))
			}
		}
	}
	if crewroot.Within(GetPromptDocsRoot(), physical) {
		rel, _ := filepath.Rel(GetPromptDocsRoot(), physical)
		return filepath.ToSlash(rel)
	}
	return physical
}

// LogCanonicalArtifactChange records a changelog entry for a canonical artifact.
// Best-effort by contract: a workflow change that succeeded must not fail because
// its audit note could not be appended.
func LogCanonicalArtifactChange(
	ctx context.Context,
	workspacePath string,
	tool string,
	reason string,
	changes []PlanFieldChange,
	readFile func(context.Context, string) (string, error),
	writeFile func(context.Context, string, string) error,
	logger loggerv2.Logger,
	target string,
	beforeSnapshot, afterSnapshot interface{},
) {
	if strings.TrimSpace(workspacePath) == "" || readFile == nil || writeFile == nil || logger == nil {
		return
	}
	if strings.TrimSpace(reason) == "" {
		reason = "Recorded automatically so this artifact's change is visible to artifact drift review."
	}
	logPlanChange(ctx, workspacePath, PlanChangelogEntry{
		Tool:           strings.TrimSpace(tool),
		Reason:         reason,
		Changes:        changes,
		Target:         strings.TrimSpace(target),
		BeforeSnapshot: beforeSnapshot,
		AfterSnapshot:  afterSnapshot,
	}, readFile, writeFile, logger)
}
