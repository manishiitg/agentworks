package step_based_workflow

import (
	"context"
	"fmt"
)

type workflowSkillsFilesKey struct{}
type workflowSkillsFiles struct {
	read  func(context.Context, string) (string, error)
	write func(context.Context, string, string) error
}

// WithWorkflowSkillsFiles supplies the existing platform's staged, anchored
// authoring transport. Strings hold raw bytes in memory, never a JSON asset body.
func WithWorkflowSkillsFiles(ctx context.Context, read func(context.Context, string) (string, error), write func(context.Context, string, string) error) context.Context {
	return context.WithValue(ctx, workflowSkillsFilesKey{}, workflowSkillsFiles{read: read, write: write})
}

func UsesWorkflowSkills(version string) bool {
	var major, minor, patch int
	if n, _ := fmt.Sscanf(version, "%d.%d.%d", &major, &minor, &patch); n != 3 {
		return false
	}
	return major > 1 || major == 1 && (minor > 0 || minor == 0 && patch >= 51)
}
