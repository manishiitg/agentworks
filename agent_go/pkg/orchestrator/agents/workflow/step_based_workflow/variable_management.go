package step_based_workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator"
)

// VariableManager manages variable extraction and state independently from controller
type VariableManager struct {
	// Base orchestrator for common functionality
	*orchestrator.BaseOrchestrator
}

// NewVariableManager creates a new VariableManager
func NewVariableManager(
	baseOrchestrator *orchestrator.BaseOrchestrator,
) *VariableManager {
	return &VariableManager{
		BaseOrchestrator: baseOrchestrator,
	}
}

// checkExistingVariables checks if variables.json already exists and loads it
// This is the main method used by controller and planning to check for existing variables
func (vm *VariableManager) checkExistingVariables(ctx context.Context, variablesPath string) (bool, *VariablesManifest, error) {
	vm.GetLogger().Info(fmt.Sprintf("🔍 Checking for existing variables at %s", variablesPath))

	// Try to read variables.json
	variablesContent, err := vm.ReadWorkspaceFile(ctx, variablesPath)
	if err != nil {
		// Check if it's a "file not found" error (various error message formats)
		errMsg := strings.ToLower(err.Error())
		if strings.Contains(errMsg, "not found") ||
			strings.Contains(errMsg, "no such file") ||
			strings.Contains(errMsg, "does not exist") ||
			strings.Contains(errMsg, "file does not exist") {
			vm.GetLogger().Info(fmt.Sprintf("📋 No existing variables found at %s - proceeding without variables", variablesPath))
			return false, nil, nil
		}
		// Other errors should be returned
		return false, nil, fmt.Errorf("failed to check existing variables: %w", err)
	}

	// Parse the existing variables manifest
	var manifest VariablesManifest
	if err := json.Unmarshal([]byte(variablesContent), &manifest); err != nil {
		vm.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to parse existing variables.json: %v", err))
		return false, nil, fmt.Errorf("failed to parse variables.json: %w", err)
	}

	vm.GetLogger().Info(fmt.Sprintf("✅ Found existing variables.json with %d variables", len(manifest.Variables)))
	return true, &manifest, nil
}

// NOTE: Variable extraction methods (runVariableExtractionPhase, requestVariableApproval,
// createVariableExtractionAgent, ExtractVariablesOnly, emitVariablesExtractedEvent) have been
// removed. Variable extraction is now handled by planning agent tools (extract_variables, update_variable).

// MergeGroupWithDefaults returns a merged variable map: manifest defaults first,
// then group overrides on top. Variables defined in the manifest but absent from
// the group (e.g. shared sheet IDs) get their default value automatically.
func MergeGroupWithDefaults(manifest *VariablesManifest, groupValues map[string]string) map[string]string {
	merged := make(map[string]string)
	if manifest != nil {
		for _, v := range manifest.Variables {
			if v.Value != "" {
				merged[v.Name] = v.Value
			}
		}
	}
	for k, v := range groupValues {
		merged[k] = v
	}
	return merged
}

// SyncGroupVariablesToWorkspaceEnv replaces the complete resolved group. A
// declared optional value that this group leaves unset cannot inherit a prior
// group's override, including across separate orchestrators sharing tool env.
func SyncGroupVariablesToWorkspaceEnv(bo *orchestrator.BaseOrchestrator, manifest *VariablesManifest, values map[string]string) {
	if bo == nil {
		return
	}
	var names []string
	if manifest != nil {
		for _, variable := range manifest.Variables {
			names = append(names, variable.Name)
		}
	}
	bo.ReplaceDeclaredWorkspaceVariables(values, names)
	bo.GetLogger().Info(fmt.Sprintf("[VARIABLES] Replaced resolved group snapshot: values=%d declared=%d", len(values), len(names)))
}

// SyncExactVariablesToWorkspaceEnv publishes a fully resolved variable group to
// builder shell tools. It deliberately replaces the previous snapshot so a
// rename, deletion, or group change cannot leave stale VAR_* entries behind.
func SyncExactVariablesToWorkspaceEnv(bo *orchestrator.BaseOrchestrator, variableValues map[string]string) {
	if bo == nil {
		return
	}
	bo.ReplaceWorkspaceVariables(variableValues)
	keys := make([]string, 0, len(variableValues))
	for name := range variableValues {
		keys = append(keys, "VAR_"+name)
	}
	bo.GetLogger().Info(fmt.Sprintf("[VARIABLES] Replaced builder shell variables with %d VAR_* values: %v", len(variableValues), keys))
}

// ResolveWorkshopVariableValues selects the values that an interactive builder
// session may safely expose to its shell tools. An explicit toolbar selection
// wins. With no selection, only workflow defaults are exposed.
func ResolveWorkshopVariableValues(manifest *VariablesManifest, selected []string) (map[string]string, string, bool) {
	resolved, err := ResolveSelectedInputPreset(manifest, selected)
	if err != nil {
		return nil, "", false
	}
	return resolved.Values, resolved.Name, true
}

// snapshotWorkspaceEnv returns a shallow copy of the workspace env map.
// Safe to iterate without holding the lock — used when passing env to
// pure functions that only read keys/values.
func (hcpo *StepBasedWorkflowOrchestrator) snapshotWorkspaceEnv() map[string]string {
	envRef := hcpo.GetWorkspaceEnvRef()
	if envRef == nil {
		return nil
	}
	hcpo.LockWorkspaceEnv()
	snapshot := make(map[string]string, len(envRef))
	for k, v := range envRef {
		snapshot[k] = v
	}
	hcpo.UnlockWorkspaceEnv()
	return hcpo.withRunIdentityEnv(snapshot)
}

// ResolveVariables replaces {{VARIABLE}} placeholders with actual values
// Public method that accepts variableValues as parameter
func ResolveVariables(text string, variableValues map[string]string) string {
	if variableValues == nil {
		return text // No variables to resolve
	}

	resolved := text
	for varName, varValue := range variableValues {
		placeholder := fmt.Sprintf("{{%s}}", varName)
		resolved = strings.ReplaceAll(resolved, placeholder, varValue)
	}
	return resolved
}

// ResolveVariablesArray resolves variables in an array of strings
// Public method that accepts variableValues as parameter
func ResolveVariablesArray(arr []string, variableValues map[string]string) []string {
	if variableValues == nil {
		return arr // No variables to resolve
	}

	resolved := make([]string, len(arr))
	for i, item := range arr {
		resolved[i] = ResolveVariables(item, variableValues)
	}
	return resolved
}

// FormatVariableNames formats the variables manifest into a human-readable string for agent prompts
// Public method that accepts manifest as parameter
func FormatVariableNames(manifest *VariablesManifest) string {
	if manifest == nil || len(manifest.Variables) == 0 {
		return "" // No variables to format
	}

	var builder strings.Builder
	builder.WriteString("\n")
	for _, variable := range manifest.Variables {
		builder.WriteString(fmt.Sprintf("- {{%s}} - %s\n", variable.Name, variable.Description))
	}
	return builder.String()
}

// FormatVariableValues formats the variables manifest with their actual values for agent prompts
// Public method that accepts manifest and variableValues as parameters
func FormatVariableValues(manifest *VariablesManifest, variableValues map[string]string) string {
	if manifest == nil || len(manifest.Variables) == 0 {
		return "" // No variables to format
	}

	var builder strings.Builder
	builder.WriteString("\n")
	for _, variable := range manifest.Variables {
		// Get the actual resolved value from variableValues map if available
		actualValue := variable.Value
		if variableValues != nil {
			if resolvedValue, exists := variableValues[variable.Name]; exists {
				actualValue = resolvedValue
			}
		}
		builder.WriteString(fmt.Sprintf("- {{%s}} = %s\n", variable.Name, actualValue))
	}
	return builder.String()
}

