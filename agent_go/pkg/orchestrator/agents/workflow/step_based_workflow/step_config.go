package step_based_workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator"
)

// StepConfig represents a single step's configuration in step_config.json
type StepConfig struct {
	ID               string            `json:"id"`              // Stable step ID (from plan.json) - required identifier
	Title            string            `json:"title,omitempty"` // Step title (optional, for reference/display only)
	AgentConfigs     *AgentConfigs     `json:"agent_configs,omitempty"`
	ValidationSchema *ValidationSchema `json:"validation_schema,omitempty"` // Override pre-validation schema (takes precedence over plan.json)
}

// StepConfigFile represents the step_config.json file format
// Format: { "steps": [{ "id": "...", "agent_configs": {...} }] }
type StepConfigFile struct {
	Steps []StepConfig `json:"steps"`
}

func validateStepConfigs(configs []StepConfig) error {
	seen := make(map[string]int, len(configs))
	for i, config := range configs {
		id := strings.TrimSpace(config.ID)
		if id == "" {
			return fmt.Errorf("step_config.json step at index %d has an empty id", i)
		}
		if previous, exists := seen[id]; exists {
			return fmt.Errorf("step_config.json has duplicate id %q at indices %d and %d", id, previous, i)
		}
		seen[id] = i
	}
	return nil
}

// repairStepConfigs migrates legacy ambiguous files deterministically. The last
// occurrence wins, matching the historical map-based matcher, and empty IDs are
// removed because they cannot address a plan step.
func repairStepConfigs(configs []StepConfig) ([]StepConfig, bool) {
	last := make(map[string]int, len(configs))
	for i, config := range configs {
		if id := strings.TrimSpace(config.ID); id != "" {
			last[id] = i
		}
	}
	repaired := make([]StepConfig, 0, len(last))
	changed := len(last) != len(configs)
	for i, config := range configs {
		id := strings.TrimSpace(config.ID)
		if id == "" || last[id] != i {
			changed = true
			continue
		}
		if config.ID != id {
			config.ID = id
			changed = true
		}
		repaired = append(repaired, config)
	}
	if normalizeLegacyLearningLocks(repaired) {
		changed = true
	}
	return repaired, changed
}

// normalizeLegacyLearningLocks retires the redundant lock_learnings fields.
// A true legacy lock meant "keep reading but stop writing", which is exactly
// learnings_access="read". Preserve an explicit "none" because migration must
// never widen access. False locks and their reasons are simply removed.
func normalizeLegacyLearningLocks(configs []StepConfig) bool {
	changed := false
	for i := range configs {
		ac := configs[i].AgentConfigs
		if ac == nil || (ac.LegacyLockLearnings == nil && ac.LegacyLockLearningsReason == "") {
			continue
		}
		ac.LegacyLockLearnings = nil
		ac.LegacyLockLearningsReason = ""
		changed = true
	}
	return changed
}

func readAndRepairStepConfigs(ctx context.Context, bo *orchestrator.BaseOrchestrator, path, content string) ([]StepConfig, error) {
	var configFile StepConfigFile
	if err := json.Unmarshal([]byte(content), &configFile); err != nil {
		return nil, fmt.Errorf("failed to parse step_config.json: expected format { \"steps\": [...] }, got error: %w", err)
	}
	configs, changed := repairStepConfigs(configFile.Steps)
	if !changed {
		return configs, validateStepConfigs(configs)
	}
	data, err := json.MarshalIndent(StepConfigFile{Steps: configs}, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("failed to marshal repaired step_config.json: %w", err)
	}
	if err := bo.WriteWorkspaceFile(ctx, path, string(data)); err != nil {
		return nil, fmt.Errorf("failed to persist repaired step_config.json at %s: %w", path, err)
	}
	bo.GetLogger().Warn(fmt.Sprintf("Repaired duplicate or empty step_config IDs in %s using deterministic last-entry-wins migration", path))
	return configs, nil
}

// ReadStepConfigs reads step_config.json from the workspace
// Public method that accepts BaseOrchestrator, workspacePath, and runWorkspacePath as parameters
// NOTE: workspacePath and runWorkspacePath are kept for API compatibility but paths are constructed as relative
// ReadWorkspaceFile auto-prepends the workspace path, so we only pass relative paths
func ReadStepConfigs(ctx context.Context, bo *orchestrator.BaseOrchestrator, workspacePath, runWorkspacePath, configSubdir string) ([]StepConfig, error) {
	// Extract the run folder relative path from runWorkspacePath
	// runWorkspacePath is typically "{workspace}/runs/{selectedRunFolder}" or just "{workspace}"
	// We need to construct relative paths for ReadWorkspaceFile

	// Default configSubdir to "planning" if empty
	if configSubdir == "" {
		configSubdir = "planning"
	}

	// First, try to read from run folder (run-specific config)
	// Use relative path - ReadWorkspaceFile auto-prepends workspacePath
	var runConfigRelativePath string
	if runWorkspacePath != workspacePath && runWorkspacePath != "" {
		// Extract relative run path from runWorkspacePath
		// runWorkspacePath = "{workspace}/runs/{runFolder}" -> relative = "runs/{runFolder}"
		relativePart := runWorkspacePath
		if len(workspacePath) > 0 && len(runWorkspacePath) > len(workspacePath) {
			relativePart = runWorkspacePath[len(workspacePath):]
			relativePart = filepath.Clean(relativePart)
			relativePart = filepath.ToSlash(relativePart)
			if len(relativePart) > 0 && relativePart[0] == '/' {
				relativePart = relativePart[1:]
			}
		}
		runConfigRelativePath = filepath.Join(relativePart, configSubdir, "step_config.json")
	} else {
		runConfigRelativePath = filepath.Join(configSubdir, "step_config.json")
	}

	content, err := bo.ReadWorkspaceFile(ctx, runConfigRelativePath)
	if err == nil {
		// Run folder config exists - use it
		configs, err := readAndRepairStepConfigs(ctx, bo, runConfigRelativePath, content)
		if err != nil {
			return nil, fmt.Errorf("failed to parse run folder step_config.json: %w", err)
		}
		bo.GetLogger().Info(fmt.Sprintf("📁 Using run-specific step_config.json from: %s", runConfigRelativePath))
		return configs, nil
	}

	// Fallback to workspace default config
	// Use relative path only - ReadWorkspaceFile auto-prepends workspacePath
	configPath := filepath.Join(configSubdir, "step_config.json")
	content, err = bo.ReadWorkspaceFile(ctx, configPath)
	if err != nil {
		// File doesn't exist yet - return empty array
		if os.IsNotExist(err) {
			bo.GetLogger().Info(fmt.Sprintf("📁 No step_config.json found (neither run-specific nor default) - using defaults"))
			return []StepConfig{}, nil
		}
		return nil, fmt.Errorf("failed to read step_config.json: %w", err)
	}

	configs, err := readAndRepairStepConfigs(ctx, bo, configPath, content)
	if err != nil {
		return nil, fmt.Errorf("failed to parse step_config.json: %w", err)
	}

	bo.GetLogger().Info(fmt.Sprintf("📁 Using default step_config.json from: %s", configPath))
	return configs, nil
}

// ReadStepConfigs is a private wrapper that uses receiver fields (for backward compatibility)
// Uses run folder path if available, otherwise falls back to base workspace path
func (hcpo *StepBasedWorkflowOrchestrator) ReadStepConfigs(ctx context.Context) ([]StepConfig, error) {
	if hcpo.directCrewScript != nil {
		return nil, nil // Saved Python has one script.json, not old plan settings.
	}
	workspacePath := hcpo.GetWorkspacePath()
	// Build run folder path if selectedRunFolder is set
	var runWorkspacePath string

	configSubdir := "planning"

	if hcpo.selectedRunFolder != "" {
		runWorkspacePath = filepath.Join(workspacePath, "runs", hcpo.selectedRunFolder)
		hcpo.GetLogger().Info(fmt.Sprintf("📁 Reading step_config.json - will try run folder first: %s/%s/step_config.json", runWorkspacePath, configSubdir))
	} else {
		// No run folder selected yet - use base workspace path
		runWorkspacePath = workspacePath
		hcpo.GetLogger().Info(fmt.Sprintf("📁 Reading step_config.json - no run folder selected, using base workspace: %s/%s/step_config.json", workspacePath, configSubdir))
	}
	return ReadStepConfigs(ctx, hcpo.BaseOrchestrator, workspacePath, runWorkspacePath, configSubdir)
}

// MatchStepConfigByID matches a nested step config by its stable ID.
// stepID: the step ID to match (from plan.json)
// Returns the matched AgentConfigs or nil if not found
func MatchStepConfigByID(stepID string, oldConfigs []StepConfig) *AgentConfigs {
	if stepID == "" {
		return nil
	}

	// Look up by ID
	for i := range oldConfigs {
		if oldConfigs[i].ID == stepID {
			return oldConfigs[i].AgentConfigs
		}
	}

	return nil
}

// normalizeAdditionalReadPaths validates and canonicalizes read-only grants from
// step_config.json. Entries are relative to the current workflow root. Absolute
// paths and traversal are rejected so this escape hatch cannot expose another
// workflow or the host filesystem.
func normalizeAdditionalReadPaths(paths []string) ([]string, error) {
	normalized := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		if strings.ContainsRune(value, '\x00') {
			return nil, fmt.Errorf("additional_read_paths entry contains a NUL byte")
		}
		value = strings.ReplaceAll(value, `\`, "/")
		clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(value)))
		if filepath.IsAbs(value) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			return nil, fmt.Errorf("additional_read_paths entry %q must be a workflow-relative path that stays inside the current workflow", raw)
		}
		if _, exists := seen[clean]; exists {
			continue
		}
		seen[clean] = struct{}{}
		normalized = append(normalized, clean)
	}
	return normalized, nil
}

