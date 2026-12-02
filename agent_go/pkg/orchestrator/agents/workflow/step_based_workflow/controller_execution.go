package step_based_workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/agents"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// KnowledgebaseFolderName is the name of the persistent knowledgebase folder at workspace root
// This folder is never deleted during cleanup operations and is shared across all runs
const KnowledgebaseFolderName = "knowledgebase"

// KnowledgebaseContextFolderName stores user-supplied runtime business context.
// It is read by steps when knowledgebase_access grants read, but excluded from
// automatic KB note reorganization/consolidation because the content is user-owned.
const KnowledgebaseContextFolderName = "context"

// DBFolderName is the name of the persistent structured-data folder at workspace root.
// Always created on workspace init (no preset toggle, unlike knowledgebase). All scripted steps
// get read+write by default. State lives in db/db.sqlite (one table per entity); steps should upsert via
// INSERT ... ON CONFLICT rather than recreate tables. See docs/workflow/persistent_stores_design.md section 1.
const DBFolderName = "db"

// DBAssetsFolderName stores durable binary/media assets referenced by db rows,
// reports, or later steps. Keep metadata in a db/db.sqlite table and the actual files here.
const DBAssetsFolderName = "assets"

// getKnowledgebasePath returns the full path to the knowledgebase folder
// Path format: {workspaceRoot}/knowledgebase/
// Knowledgebase is at workspace root level (same as runs/, planning/, learnings/) to be shared across all runs
func getKnowledgebasePath(workspaceRoot string) string {
	return fmt.Sprintf("%s/%s", workspaceRoot, KnowledgebaseFolderName)
}

// getDBPath returns the full path to the db folder.
// Path format: {workspaceRoot}/db/
func getDBPath(workspaceRoot string) string {
	return fmt.Sprintf("%s/%s", workspaceRoot, DBFolderName)
}

// Standard workflow subfolder names. Kept as constants so every site that needs to
// reference them (folder-guard allow-lists, prompt paths, pre-creation scaffolds)
// goes through a single source. When adding a new workflow subfolder, update the
// constant AND WorkflowWritableSubfolders below — skipping either half is what
// produced the reports/ + db/ drift bug previously.
const (
	ReportsFolderName   = "reports"
	PlanningFolderName  = "planning"
	ExecutionFolderName = "execution"
	LearningsFolderName = "learnings"
	ScriptsFolderName   = "scripts"
	RunsFolderName      = "runs"
)

// WorkflowWritableSubfolders is the canonical list of subfolders under a workflow's
// root directory that any workflow-scoped agent session should be able to write.
// Trailing slashes are included so the list can drop directly into folder-guard
// allow-list construction (prefix-match behavior is slash-sensitive in several
// callers). Consumed by server.go's chat-agent / phase-chat / delegation setup
// paths — DO NOT duplicate this list in those callers.
//
// `planning/` is deliberately EXCLUDED. plan.json / step_config.json /
// workflow_layout.json are managed through typed plan-mod tools that serialize
// the full struct to JSON; raw writes would corrupt them. isProtectedPlanningPath
// (base_orchestrator_folder_guard.go) is the runtime backstop for custom tools,
// but the cleanest enforcement is keeping planning/ off this list entirely.
var WorkflowWritableSubfolders = []string{
	KnowledgebaseFolderName + "/",
	DBFolderName + "/",
	ReportsFolderName + "/",
	ExecutionFolderName + "/",
	LearningsFolderName + "/",
	ScriptsFolderName + "/",
	RunsFolderName + "/",
}

// Knowledgebase access modes — see docs/workflow/persistent_stores_design.md section 3.
const (
	KBAccessReadWrite = "read-write"
	KBAccessRead      = "read"
	KBAccessWrite     = "write"
	KBAccessNone      = "none"

	knowledgebaseAccessDescription = "Access to workflow knowledgebase/. Defaults to 'read'; use write, read-write or none as required. A write grant permits explicit task contributions to notes/; it adds no automatic reflection turn. context/ remains user owned."
)

// resolveKnowledgebaseAccess resolves the effective KB access mode for a step.
//
// resolveKnowledgebaseAccess returns the effective knowledgebase_access for a
// step. Explicit value wins. Unset uses the workflow knowledge setting:
// default pattern rather than introducing a new one: read by default (every
// step sees KB context, same as learnings), auto-promoted to read-write only
// when a contribution is already staged.
//
// PLAT-055 / K. Before this, unset silently meant KBAccessNone — no read, no
// write — which is a genuine trap distinct from an operator's deliberate
// KBAccessNone: latency-report's two worst-offending steps had no other legitimate
// destination for their infra-terrain and cost-baseline findings during
// execution, because nothing was ever configured either way. This does not
// touch that case (kb_access:"none" is an explicit value and always wins) — it
// only removes the trap for steps nobody configured at all.
func resolveKnowledgebaseAccess(stepConfig *AgentConfigs, presetEnabled bool) string {
	if !presetEnabled {
		return KBAccessNone
	}
	if stepConfig != nil && stepConfig.KnowledgebaseAccess != "" {
		switch stepConfig.KnowledgebaseAccess {
		case KBAccessRead, KBAccessWrite, KBAccessReadWrite, KBAccessNone:
			return stepConfig.KnowledgebaseAccess
		}
	}
	if stepConfig != nil && strings.TrimSpace(stepConfig.KnowledgebaseContribution) != "" {
		return KBAccessReadWrite
	}
	return KBAccessRead
}

// DB access modes. All workflow execution steps currently receive managed
// read-write access to their workflow database. DBAccessRead remains a persisted
// compatibility value, but it no longer narrows runtime capability: maintaining
// different parent/child DB projections repeatedly left writer children without
// mutate_workflow_db. Raw SQLite file access remains blocked for agentic steps;
// reads and writes go through query_workflow_db / mutate_workflow_db.
const (
	DBAccessReadWrite = "read-write"
	DBAccessRead      = "read"
	DBAccessNone      = "none"
)

// resolveDBAccess returns the uniform execution-step DB capability. The config
// argument is retained while older step_config.json files still carry db_access.
func resolveDBAccess(_ *AgentConfigs) string {
	return DBAccessReadWrite
}

// kbAccessAllowsRead reports whether the given access mode grants read access.
func kbAccessAllowsRead(mode string) bool {
	return mode == KBAccessRead || mode == KBAccessReadWrite
}

// Legacy objectives are archived by workflow_upgrade. Explicit contribution
// instructions now live in the authored task, never in hidden runtime guidance.
func kbContributionForPrompt(*AgentConfigs) string { return "" }

// kbAccessAllowsWrite reports whether the mode is eligible for KB contribution.
// This gates whether KB writes happen at all for the step; the mechanism
// (post-step agent vs step-level direct upserts) is picked separately by
// the retired agent-mode KB writer.
func kbAccessAllowsWrite(mode string) bool {
	return mode == KBAccessWrite || mode == KBAccessReadWrite
}

// kbAccessLabel returns a human-readable label for prompt display.
func kbAccessLabel(mode string) string {
	switch mode {
	case KBAccessReadWrite:
		return "READ/WRITE"
	case KBAccessRead:
		return "READ"
	case KBAccessWrite:
		return "WRITE"
	default:
		return "NONE"
	}
}

// StepPathInfo contains a positional top-level step number. Nested Agent paths
// are stable-ID paths and carry their parent index in execution context instead.
type StepPathInfo struct {
	ParentStepNumber  int  // 1-based top-level owner step number
	IsNestedExecution bool // True for child route/sub-agent execution paths
}

// parseStepPath extracts the number from a positional top-level path such as
// "step-1". It intentionally does not recognize retired flattened child paths.
func parseStepPath(stepPath string) StepPathInfo {
	regularStepRegex := regexp.MustCompile(`^step-(\d+)$`)
	if matches := regularStepRegex.FindStringSubmatch(stepPath); matches != nil {
		stepNumber := 0
		fmt.Sscanf(matches[1], "%d", &stepNumber)
		return StepPathInfo{ParentStepNumber: stepNumber}
	}
	return StepPathInfo{IsNestedExecution: strings.Contains(stepPath, string(filepath.Separator))}
}

const maxInlineFileSize = 15 * 1024  // 15 KB — inline small text files into LLM prompt
const maxTotalInlineSize = 50 * 1024 // 50 KB — total budget across all inlined deps

// isLikelyTextContent checks if content is text (not binary) by scanning for null bytes.
func isLikelyTextContent(content string) bool {
	checkLen := len(content)
	if checkLen > 512 {
		checkLen = 512
	}
	for i := 0; i < checkLen; i++ {
		if content[i] == 0 {
			return false
		}
	}
	return true
}

func formatFileSize(bytes int) string {
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	kb := float64(bytes) / 1024.0
	if kb < 1024 {
		return fmt.Sprintf("%.1f KB", kb)
	}
	mb := kb / 1024.0
	return fmt.Sprintf("%.1f MB", mb)
}

// formatContextDependenciesWithContent resolves context dependency paths and inlines
// small text file contents directly into the prompt. Large or binary files are listed
// as paths only. This saves the LLM one tool call per inlined file.
func (hcpo *StepBasedWorkflowOrchestrator) formatContextDependenciesWithContent(
	ctx context.Context,
	resolvedContextDeps []string,
	docsRoot string,
) (string, error) {
	if len(resolvedContextDeps) == 0 {
		return "", nil
	}
	var sb strings.Builder
	totalInlined := 0
	for i, absPath := range resolvedContextDeps {
		if i > 0 {
			sb.WriteString("\n")
		}
		if !filepath.IsAbs(absPath) {
			sb.WriteString(fmt.Sprintf("**File**: `%s`\n", absPath))
			continue
		}
		relPath := workflowAPIPath(hcpo.GetWorkspacePath(), absPath)
		content, readErr := hcpo.ReadWorkspaceFile(ctx, relPath)
		if readErr != nil {
			return "", fmt.Errorf(
				"input file not found: %s\n(produced by a prior step — check that the previous step completed successfully)", absPath)
		}

		contentLen := len(content)
		if contentLen <= maxInlineFileSize && totalInlined+contentLen <= maxTotalInlineSize && isLikelyTextContent(content) {
			totalInlined += contentLen
			sb.WriteString(fmt.Sprintf("**File**: `%s` (inlined, %s)\n<content>\n%s\n</content>\n", absPath, formatFileSize(contentLen), content))
		} else {
			sb.WriteString(fmt.Sprintf("**File**: `%s` (%s — read via tool)\n", absPath, formatFileSize(contentLen)))
		}
	}
	return sb.String(), nil
}

func getArtifactFolderName(stepID string, stepPath string) string {
	// Nested runtime artifacts carry their complete parent-relative path. Never
	// collapse them back to the logical step ID: that would escape the owning
	// Agent subtree and make concurrent calls overwrite one another.
	if strings.Contains(strings.TrimSpace(stepPath), string(filepath.Separator)) {
		return filepath.Clean(stepPath)
	}
	stepID = strings.TrimSpace(stepID)
	if stepID != "" {
		return stepID
	}
	return stepPath
}

func getExecutionArtifactFolderOverride(execCtx *ExecutionContext) string {
	if execCtx == nil {
		return ""
	}
	return strings.TrimSpace(execCtx.ArtifactFolderNameOverride)
}

func getExecutionArtifactIdentity(stepID string, stepPath string, execCtx *ExecutionContext) (string, string) {
	if override := getExecutionArtifactFolderOverride(execCtx); override != "" {
		return "", override
	}
	return stepID, stepPath
}

// getExecutionFolderPath returns the execution folder path based on the stable step ID when available.
// stepPath remains the control-flow identifier and fallback for older callers.
func getExecutionFolderPath(executionWorkspacePath string, stepID string, stepPath string) string {
	return fmt.Sprintf("%s/%s", executionWorkspacePath, getArtifactFolderName(stepID, stepPath))
}

func (hcpo *StepBasedWorkflowOrchestrator) resolveDependencyPathsWithWorkspace(
	ctx context.Context,
	deps []string,
	stepIndex int,
	stepPath string,
	allSteps []PlanStepInterface,
	executionWorkspacePath string,
	docsRoot string,
	variableValues map[string]string,
) []string {
	if len(deps) == 0 {
		return nil
	}

	appendUniqueCandidates := func(base []string, extras []string) []string {
		seen := make(map[string]bool, len(base))
		for _, item := range base {
			seen[item] = true
		}
		for _, item := range extras {
			if item == "" || seen[item] {
				continue
			}
			base = append(base, item)
			seen[item] = true
		}
		return base
	}

	resolvedPaths := make([]string, 0, len(deps))
	for _, dep := range deps {
		candidates := ResolveDependencyPathCandidates(dep, stepIndex, stepPath, allSteps, executionWorkspacePath, docsRoot, variableValues)
		candidates = appendUniqueCandidates(candidates, hcpo.findExecutionPlanProducerCandidates(ctx, dep, executionWorkspacePath, docsRoot, variableValues))
		if len(candidates) == 0 {
			resolvedPaths = append(resolvedPaths, dep)
			continue
		}

		chosen := candidates[0]
		for _, candidate := range candidates {
			if !filepath.IsAbs(candidate) {
				continue
			}
			relPath := workflowAPIPath(hcpo.GetWorkspacePath(), candidate)
			if relPath == candidate {
				continue
			}
			if _, err := hcpo.ReadWorkspaceFile(ctx, relPath); err == nil {
				chosen = candidate
				break
			}
		}

		resolvedPaths = append(resolvedPaths, chosen)
	}
	return resolvedPaths
}

func (hcpo *StepBasedWorkflowOrchestrator) findExecutionPlanProducerCandidates(
	ctx context.Context,
	dep string,
	executionWorkspacePath string,
	docsRoot string,
	variableValues map[string]string,
) []string {
	if executionPlanFromContext(ctx) == nil || dep == "" || filepath.IsAbs(dep) || strings.Contains(dep, "/") {
		return nil
	}

	allPlanSteps := collectAllSteps(executionPlanFromContext(ctx).Steps)
	candidates := make([]string, 0, 4)
	seen := make(map[string]bool)

	for _, info := range allPlanSteps {
		step := info.Step
		if step == nil {
			continue
		}
		output := ResolveVariables(step.GetContextOutput().String(), variableValues)
		matchesOutput := contextOutputMatchesDependency(output, dep)
		matchesProducerID := strings.TrimSpace(step.GetID()) == strings.TrimSpace(dep)
		if !matchesOutput && !matchesProducerID {
			continue
		}

		stepID := strings.TrimSpace(step.GetID())
		if stepID == "" {
			continue
		}

		appendCandidate := func(candidate string) {
			if candidate == "" || seen[candidate] {
				return
			}
			seen[candidate] = true
			candidates = append(candidates, candidate)
		}

		outputNames := []string{dep}
		if matchesProducerID && !matchesOutput {
			outputNames = contextOutputFileNames(output)
		}
		// Prefer the stable artifact folder keyed by step_id.
		for _, outputName := range outputNames {
			appendCandidate(workflowAbsPath(getExecutionFolderPath(executionWorkspacePath, stepID, stepID), outputName))
		}

	}

	return candidates
}

// =============================================================================
// IMPORTANT: Workspace File/Folder Operations
// =============================================================================
// NEVER use os.MkdirAll, os.WriteFile, os.Remove, or other os.* functions directly
// for workspace file/folder operations. Always use the Workspace API instead.
//
// Reason: The Workspace API ensures consistency between:
// - Folder/file creation
// - workspace bridge/shell views used by LLM agents
// - report/file panels that read from the workspace API
//
// Using os.* directly can cause "folder does not exist" errors because the
// Workspace API may have a different root path than the Go agent's filesystem.
//
// Use these functions instead:
// - createFolderViaAPI() - for creating folders
// - WriteWorkspaceFile() - for creating/updating files (auto-creates parent dirs)
// - Workspace API endpoints directly when needed
// =============================================================================

// getWorkspaceAPIURL returns the workspace API base URL from environment or default
func getWorkspaceAPIURL() string {
	if url := os.Getenv("WORKSPACE_API_URL"); url != "" {
		return url
	}
	return "http://127.0.0.1:8081"
}

// normalizePathForWorkspaceAPI normalizes a relative path to be relative to workspace-docs root.
//
// The Workspace API expects all paths relative to workspace-docs root (e.g., "Workflow/ICICI.../runs/...").
// This function handles two input path formats:
//
//  1. Paths relative to workflow workspace (e.g., "learnings/step-1", "runs/iteration-1")
//     - Prepends the workspacePath to create full relative path
//
//  2. Paths already relative to workspace-docs root (e.g., "Workflow/ICICI.../runs/...")
//     - Returns as-is (already in correct format)
//
// IMPORTANT: Absolute paths are NOT allowed and will return empty string (triggering an error).
// All paths should be relative to the workspace. If you have an absolute path, that's a bug.
//
// Parameters:
//   - path: The relative path to normalize (must NOT be absolute)
//   - workspacePath: The workflow workspace path relative to workspace-docs root
//     (e.g., "Workflow/ICICI Bank Account Opening"). Pass empty string if path is already
//     relative to workspace-docs root.
//
// Returns the path relative to workspace-docs root, suitable for Workspace API calls.
func normalizePathForWorkspaceAPI(path string, workspacePath string) string {
	if path == "" {
		return ""
	}

	// Clean the path to remove redundant separators and dots
	path = filepath.Clean(path)

	// REJECT absolute paths - this is always a bug
	if filepath.IsAbs(path) {
		panic(fmt.Sprintf("normalizePathForWorkspaceAPI: Absolute paths are not allowed: %s. All paths must be relative to workspace (e.g., 'Workflow/...'). Fix the caller.", path))
	}

	// Remove leading slash if present (relative paths should not start with /)
	path = strings.TrimPrefix(path, "/")

	// If path is already relative to workspace-docs root (starts with workspacePath),
	// return it as-is
	if workspacePath != "" {
		cleanWorkspacePath := strings.TrimPrefix(filepath.Clean(workspacePath), "/")
		if strings.HasPrefix(path, cleanWorkspacePath) {
			return path
		}

		// Path is relative to workflow workspace - prepend workspacePath
		// e.g., "learnings/step-1" -> "Workflow/ICICI.../learnings/step-1"
		return filepath.Join(cleanWorkspacePath, path)
	}

	return path
}

// createFolderViaAPI creates a folder via the Workspace API (POST /api/folders).
//
// The folderPath parameter can be in any format - this function normalizes it internally.
// If workspacePath is provided, it will be used to convert workflow-relative paths
// to workspace-docs-relative paths.
//
// Parameters:
//   - ctx: Context for the HTTP request
//   - folderPath: Path to create (absolute, workspace-relative, or workflow-relative)
//   - workspacePath: Optional workflow workspace path for normalization (e.g., "Workflow/ICICI...").
//     Pass empty string if folderPath is already relative to workspace-docs root.
func createFolderViaAPI(ctx context.Context, folderPath string, workspacePath ...string) error {
	// Normalize the path for the Workspace API
	wp := ""
	if len(workspacePath) > 0 {
		wp = workspacePath[0]
	}
	normalizedPath := normalizePathForWorkspaceAPI(folderPath, wp)

	if normalizedPath == "" {
		return fmt.Errorf("cannot create folder: path is empty after normalization")
	}

	apiURL := getWorkspaceAPIURL() + "/api/folders"

	// Debug logging
	fmt.Printf("[DEBUG createFolderViaAPI] Creating folder via API: %s (original: %s, workspacePath: %s) at %s\n",
		normalizedPath, folderPath, wp, apiURL)

	// Prepare request body with normalized path
	requestBody := map[string]string{
		"folder_path": normalizedPath,
	}
	jsonBody, err := json.Marshal(requestBody)
	if err != nil {
		fmt.Printf("[DEBUG createFolderViaAPI] Failed to marshal request body: %v\n", err)
		return fmt.Errorf("failed to marshal request body: %w", err)
	}

	// Create HTTP request with context
	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, bytes.NewReader(jsonBody))
	if err != nil {
		fmt.Printf("[DEBUG createFolderViaAPI] Failed to create request: %v\n", err)
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token := strings.TrimSpace(os.Getenv("WORKSPACE_API_TOKEN")); token != "" {
		req.Header.Set("X-Workspace-Token", token)
	}

	// Set timeout
	client := &http.Client{
		Timeout: 30 * time.Second,
	}

	// Make the request
	resp, err := client.Do(req)
	if err != nil {
		fmt.Printf("[DEBUG createFolderViaAPI] Failed to call workspace API: %v\n", err)
		return fmt.Errorf("failed to call workspace API: %w", err)
	}
	defer resp.Body.Close()

	// Read response body
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		fmt.Printf("[DEBUG createFolderViaAPI] Failed to read response: %v\n", err)
		return fmt.Errorf("failed to read response: %w", err)
	}

	fmt.Printf("[DEBUG createFolderViaAPI] Response status: %d, body: %s\n", resp.StatusCode, string(body))

	// Check HTTP status - 201 Created or 409 Conflict (folder already exists) are both OK
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusConflict {
		fmt.Printf("[DEBUG createFolderViaAPI] Unexpected status code: %d\n", resp.StatusCode)
		return fmt.Errorf("workspace API returned status %d: %s", resp.StatusCode, string(body))
	}

	fmt.Printf("[DEBUG createFolderViaAPI] Successfully created folder: %s\n", normalizedPath)
	return nil
}

// deleteFolderViaAPI deletes a folder (and all its contents) via the Workspace API (DELETE /api/folders/{path}).
// The folderPath should be relative to workspace-docs root (e.g., "Workflow/X/learnings/step-1/code").
func deleteFolderViaAPI(ctx context.Context, folderPath string) error {
	pathSegments := strings.Split(folderPath, "/")
	encodedSegments := make([]string, len(pathSegments))
	for i, segment := range pathSegments {
		encodedSegments[i] = url.PathEscape(segment)
	}
	encodedPath := strings.Join(encodedSegments, "/")

	apiURL := getWorkspaceAPIURL() + "/api/folders/" + encodedPath + "?confirm=true"
	req, err := http.NewRequestWithContext(ctx, "DELETE", apiURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	if token := strings.TrimSpace(os.Getenv("WORKSPACE_API_TOKEN")); token != "" {
		req.Header.Set("X-Workspace-Token", token)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to call workspace API: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil // already gone
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("workspace API returned status %d: %s", resp.StatusCode, string(body))
	}
	return nil
}

// ensureStepExecutionFolderExists ensures the step execution folder exists by creating it if needed.
// This is called when a step starts running to ensure the folder exists even if it was previously deleted.
// Creates folder via Workspace API only (ensures consistency with workspace listings).
//
// The stepExecutionPath can be in any format - the function normalizes it internally using
// the orchestrator's workspace path.
func (hcpo *StepBasedWorkflowOrchestrator) ensureStepExecutionFolderExists(ctx context.Context, stepExecutionPath string) error {
	if stepExecutionPath == "" {
		return fmt.Errorf("invalid step execution path: empty")
	}

	fmt.Printf("[DEBUG ensureStepExecutionFolderExists] Called with stepExecutionPath: %s\n", stepExecutionPath)

	// Create folder via Workspace API - normalization happens inside createFolderViaAPI
	// Pass empty workspacePath since stepExecutionPath is already relative to workspace-docs root
	if err := createFolderViaAPI(ctx, stepExecutionPath); err != nil {
		hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to create step execution folder via API: %s: %v", stepExecutionPath, err))
		return fmt.Errorf("failed to create step execution folder: %w", err)
	}

	return nil
}

// getValidationFolderPath returns the logs folder path based on the stable step ID when available.
func getValidationFolderPath(validationWorkspacePath string, stepID string, stepPath string) string {
	return fmt.Sprintf("%s/logs/%s", validationWorkspacePath, getArtifactFolderName(stepID, stepPath))
}

// getExecutionFolderPathForLogs returns the execution logs folder path based on the stable step ID when available.
func getExecutionFolderPathForLogs(validationWorkspacePath string, stepID string, stepPath string) string {
	return fmt.Sprintf("%s/logs/%s/execution", validationWorkspacePath, getArtifactFolderName(stepID, stepPath))
}

const finalExecutionSummaryFilename = "execution-final-summary.json"

// addCompletedStepIndex safely adds a step index to the completed list, preventing duplicates
// This is important when decision steps route back to previous steps, which can cause
// the same step index to be added multiple times if not checked
func (hcpo *StepBasedWorkflowOrchestrator) addCompletedStepIndex(progress *StepProgress, stepIndex int) {
	// Check if already in list to prevent duplicates
	for _, idx := range progress.CompletedStepIndices {
		if idx == stepIndex {
			hcpo.GetLogger().Debug(fmt.Sprintf("⚠️ Step %d already in completed list, skipping duplicate", stepIndex+1))
			return // Already exists, don't add duplicate
		}
	}
	// Not found, safe to append
	progress.CompletedStepIndices = append(progress.CompletedStepIndices, stepIndex)
	hcpo.GetLogger().Debug(fmt.Sprintf("✅ Added step %d to completed list (total: %d)", stepIndex+1, len(progress.CompletedStepIndices)))
}

// executeConditionalStep is now in controller_conditional.go

// saveExecutionConversationLogs saves execution result, conversation history, and prompts to log files.
// Called on both success and failure/cancellation paths so partial conversations from interrupted
// executions can be inspected via debug_step or direct log file access.
// Uses context.Background() internally so writes succeed even when the caller's context is canceled.
func (hcpo *StepBasedWorkflowOrchestrator) saveExecutionConversationLogs(
	stepIndex int, stepID string, stepPath string, retryAttempt int, loopIterationCount int,
	executionResult string, executionLLM string,
	conversationHistory []llmtypes.MessageContent,
	executionAgent agents.OrchestratorAgent,
	toolCalls []orchestrator.ToolCallEntry,
	llmCalls []orchestrator.LLMCallEntry,
	attemptStartedAt time.Time,
	attemptCompletedAt time.Time,
	attemptDuration time.Duration,
) error {
	// Recover any orphaned tool call before this evidence is written (PLAT-142/143).
	backfillMissingToolResults(hcpo.sessionID, toolCalls, executionAgent)

	// Use background context so saves succeed even when execution was canceled/stopped by user
	saveCtx := context.Background()

	var validationWorkspacePath string
	if hcpo.selectedRunFolder != "" {
		validationWorkspacePath = fmt.Sprintf("%s/runs/%s", hcpo.GetWorkspacePath(), hcpo.selectedRunFolder)
	} else {
		validationWorkspacePath = hcpo.GetWorkspacePath()
	}
	logDir := getExecutionFolderPathForLogs(validationWorkspacePath, stepID, stepPath)
	filenameBase := fmt.Sprintf("execution-attempt-%d-iteration-%d", retryAttempt, loopIterationCount)
	// PLAT-176. retryAttempt and loopIterationCount are counters LOCAL to one
	// dispatch of this step -- both restart at 1 every time the step is
	// dispatched again -- so a re-dispatched step recomputes this exact path and
	// the writes below silently destroy the previous dispatch's evidence. Move
	// the prior files aside first; canonical names keep holding the newest
	// dispatch, so every existing reader is unaffected.
	hcpo.archiveSupersededExecutionLogs(saveCtx, logDir, filenameBase)
	if attemptCompletedAt.IsZero() {
		attemptCompletedAt = time.Now().UTC()
	}
	if attemptStartedAt.IsZero() {
		attemptStartedAt = attemptCompletedAt.Add(-attemptDuration)
	}
	toolTiming := normalizeToolTimingEntries(toolCalls, attemptStartedAt)
	llmTiming := normalizeLLMTimingEntries(llmCalls, attemptStartedAt)
	agentName := ""
	if executionAgent != nil && executionAgent.GetBaseAgent() != nil {
		agentName = executionAgent.GetBaseAgent().GetName()
	}
	traceSpans, timingBreakdown := buildTimingTrace(stepID, agentName, executionLLM, attemptStartedAt, attemptCompletedAt, attemptDuration, llmTiming, toolTiming)
	timingData := map[string]interface{}{
		"schema_version": 2,
		"step_index":     stepIndex + 1,
		"step_id":        stepID,
		"step_path":      stepPath,
		"retry_attempt":  retryAttempt,
		"loop_iteration": loopIterationCount,
		"run_folder":     hcpo.selectedRunFolder,
		"agent": map[string]interface{}{
			"name":                          agentName,
			"model":                         executionLLM,
			"started_at":                    formatRFC3339UTC(attemptStartedAt),
			"completed_at":                  formatRFC3339UTC(attemptCompletedAt),
			"duration_ns":                   int64(attemptDuration),
			"duration_ms":                   durationToMillis(attemptDuration),
			"llm_call_count":                llmTiming.Count,
			"llm_duration_ms":               llmTiming.TotalDurationMs,
			"llm_time_to_first_response_ms": llmTiming.TimeToFirstResponseMs,
		},
		"llm":         llmTiming,
		"tools":       toolTiming,
		"trace_spans": traceSpans,
		"breakdown":   timingBreakdown,
	}

	// Save execution result
	resultPath := fmt.Sprintf("%s/%s.json", logDir, filenameBase)
	resultData := map[string]interface{}{
		"step_index":                    stepIndex + 1,
		"step_id":                       stepID,
		"step_path":                     stepPath,
		"retry_attempt":                 retryAttempt,
		"loop_iteration":                loopIterationCount,
		"execution_result":              executionResult,
		"model":                         executionLLM,
		"started_at":                    formatRFC3339UTC(attemptStartedAt),
		"completed_at":                  formatRFC3339UTC(attemptCompletedAt),
		"duration_ms":                   durationToMillis(attemptDuration),
		"duration_ns":                   int64(attemptDuration),
		"llm_call_count":                llmTiming.Count,
		"llm_duration_ms":               llmTiming.TotalDurationMs,
		"llm_time_to_first_response_ms": llmTiming.TimeToFirstResponseMs,
		"tool_call_count":               toolTiming.Count,
		"tool_duration_ms":              toolTiming.TotalDurationMs,
		"tracked_union_duration_ms":     timingBreakdown.TrackedUnionDurationMs,
		"untracked_duration_ms":         timingBreakdown.UntrackedDurationMs,
		"total_input_tokens":            timingBreakdown.TotalInputTokens,
		"total_output_tokens":           timingBreakdown.TotalOutputTokens,
		"total_tokens":                  timingBreakdown.TotalTokens,
		"tool_args_bytes":               timingBreakdown.ToolArgsBytes,
		"tool_result_bytes":             timingBreakdown.ToolResultBytes,
		"timing":                        timingData,
		"timestamp":                     attemptCompletedAt.Format(time.RFC3339),
	}
	resultJSON, err := json.MarshalIndent(resultData, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal required execution result %s: %w", resultPath, err)
	}
	if err := hcpo.WriteWorkspaceFile(saveCtx, resultPath, string(resultJSON)); err != nil {
		return fmt.Errorf("write required execution result %s: %w", resultPath, err)
	}

	// Save conversation history
	convPath := fmt.Sprintf("%s/%s-conversation.json", logDir, filenameBase)
	convData := map[string]interface{}{
		"step_index":           stepIndex + 1,
		"step_id":              stepID,
		"step_path":            stepPath,
		"retry_attempt":        retryAttempt,
		"loop_iteration":       loopIterationCount,
		"conversation_history": conversationHistory,
		"llm_calls":            llmCalls,
		"tool_calls":           toolCalls,
		"llm_call_count":       llmTiming.Count,
		"tool_call_count":      toolTiming.Count,
		"timing":               timingData,
		"timestamp":            attemptCompletedAt.Format(time.RFC3339),
	}
	if handle := currentAgentSessionHandle(executionAgent); handle != nil {
		convData["agent_session_handle"] = handle
	}
	if convJSON, err := json.MarshalIndent(convData, "", "  "); err == nil {
		if err := hcpo.WriteWorkspaceFile(saveCtx, convPath, string(convJSON)); err != nil {
			hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to write conversation history to %s: %v", convPath, err))
		}
	}

	// Save system prompt (overwrites the pre-execution save with the final rendered prompt)
	var capturedSystemPrompt string
	if executionAgent != nil {
		if ba := executionAgent.GetBaseAgent(); ba != nil && ba.Agent() != nil {
			capturedSystemPrompt = ba.Agent().Definition().Instructions
		}
	}
	promptsPath := fmt.Sprintf("%s/%s-prompts.json", logDir, filenameBase)
	promptsData := map[string]interface{}{
		"step_index":    stepIndex + 1,
		"step_id":       stepID,
		"step_path":     stepPath,
		"system_prompt": capturedSystemPrompt,
		"saved_at":      "post_execution",
		"timestamp":     attemptCompletedAt.Format(time.RFC3339),
	}
	if promptsJSON, err := json.MarshalIndent(promptsData, "", "  "); err == nil {
		if err := hcpo.WriteWorkspaceFile(saveCtx, promptsPath, string(promptsJSON)); err != nil {
			hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to write prompts to %s: %v", promptsPath, err))
		}
	}

	timingPath := fmt.Sprintf("%s/%s-timing.json", logDir, filenameBase)
	if timingJSON, err := json.MarshalIndent(timingData, "", "  "); err == nil {
		if err := hcpo.WriteWorkspaceFile(saveCtx, timingPath, string(timingJSON)); err != nil {
			hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to write timing summary to %s: %v", timingPath, err))
		}
	}

	hcpo.GetLogger().Info(fmt.Sprintf("💾 Saved execution logs for step %d (%s) attempt %d", stepIndex+1, stepPath, retryAttempt))
	return nil
}

func (hcpo *StepBasedWorkflowOrchestrator) saveFinalExecutionSummary(stepID, stepPath, executionResult string) error {
	trimmed := strings.TrimSpace(executionResult)
	if trimmed == "" {
		return nil
	}

	validationWorkspacePath := hcpo.GetWorkspacePath()
	if hcpo.selectedRunFolder != "" {
		validationWorkspacePath = fmt.Sprintf("%s/runs/%s", validationWorkspacePath, hcpo.selectedRunFolder)
	}
	logDir := getExecutionFolderPathForLogs(validationWorkspacePath, stepID, stepPath)
	resultPath := filepath.Join(logDir, finalExecutionSummaryFilename)
	resultData := map[string]interface{}{
		"schema_version":   1,
		"step_id":          stepID,
		"step_path":        stepPath,
		"run_folder":       hcpo.selectedRunFolder,
		"status":           "completed",
		"execution_result": trimmed,
		"completed_at":     formatRFC3339UTC(time.Now().UTC()),
	}
	resultJSON, err := json.MarshalIndent(resultData, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal final execution summary %s: %w", resultPath, err)
	}
	if err := hcpo.WriteWorkspaceFile(context.Background(), resultPath, string(resultJSON)); err != nil {
		return fmt.Errorf("write final execution summary %s: %w", resultPath, err)
	}
	return nil
}

// loadSingleStepResultFromLogs reads the execution result for a single step (1-based stepNumber)
// from its log files. Returns the result string and true if found, or "" and false otherwise.
func (hcpo *StepBasedWorkflowOrchestrator) loadSingleStepResultFromLogs(ctx context.Context, stepNumber int) (string, bool) {
	var validationWorkspacePath string
	if hcpo.selectedRunFolder != "" {
		validationWorkspacePath = fmt.Sprintf("%s/runs/%s", hcpo.GetWorkspacePath(), hcpo.selectedRunFolder)
	} else {
		validationWorkspacePath = hcpo.GetWorkspacePath()
	}

	stepPath := fmt.Sprintf("step-%d", stepNumber)
	stepID := stepPath
	var plannedStep PlanStepInterface
	if executionPlanFromContext(ctx) != nil && stepNumber >= 1 && stepNumber <= len(executionPlanFromContext(ctx).Steps) {
		plannedStep = executionPlanFromContext(ctx).Steps[stepNumber-1]
		if id := plannedStep.GetID(); id != "" {
			stepID = id
		}
	}

	// Human-input steps don't write execution-attempt-*.json files. Their answer
	// is saved to the step's context_output file (e.g. step-N.json) with schema
	// {"response": "...", ...}. Without this branch, downstream routing steps
	// that run in a separate invocation (e.g. workshop execute_step) would see
	// an empty prior result and route blindly.

	executionLogsFolderPath := getExecutionFolderPathForLogs(validationWorkspacePath, stepID, stepPath)

	var latestExecutionResult string
	var latestAttempt, latestIteration int
	var latestCompletedAt time.Time
	var haveLatestCompletedAt bool

	for attempt := 1; attempt <= 10; attempt++ {
		for iteration := 0; iteration <= 10; iteration++ {
			executionResultFilePath := fmt.Sprintf("%s/execution-attempt-%d-iteration-%d.json", executionLogsFolderPath, attempt, iteration)
			content, err := hcpo.ReadWorkspaceFile(ctx, executionResultFilePath)
			if err != nil {
				continue
			}

			var executionData map[string]interface{}
			if err := json.Unmarshal([]byte(content), &executionData); err != nil {
				hcpo.GetLogger().Warn(fmt.Sprintf("Failed to parse execution result from %s: %v", executionResultFilePath, err))
				continue
			}

			execResult, ok := executionData["execution_result"].(string)
			if !ok {
				continue
			}

			// attempt/iteration are counters LOCAL to one dispatch, reset to 1/0
			// on every fresh run of this step (same shape as PLAT-176) -- across
			// dispatches they are not a time-ordered sequence, so a superseded
			// dispatch that happened to reach a higher attempt number than a
			// later, successful dispatch would otherwise win here and silently
			// resurrect a stale (and possibly failed) result as if it were
			// current. completed_at is wall-clock time and is the only field
			// that is actually comparable across dispatches; the attempt/
			// iteration pair remains a tie-breaker for same-instant files, and
			// stays the sole ordering when a legacy file predates completed_at
			// being recorded (this branch's own value would be its zero time,
			// which correctly loses to anything with a real timestamp below).
			var completedAt time.Time
			var hasCompletedAt bool
			if raw, ok := executionData["completed_at"].(string); ok {
				// RFC3339Nano parses a plain-RFC3339 (whole-second) legacy
				// value fine too, so this covers both old and new files.
				if parsed, parseErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw)); parseErr == nil && !parsed.IsZero() {
					completedAt = parsed
					hasCompletedAt = true
				}
			}

			better := false
			switch {
			case hasCompletedAt && haveLatestCompletedAt:
				better = completedAt.After(latestCompletedAt) ||
					(completedAt.Equal(latestCompletedAt) && (attempt > latestAttempt || (attempt == latestAttempt && iteration > latestIteration)))
			case hasCompletedAt && !haveLatestCompletedAt:
				better = true
			case !hasCompletedAt && !haveLatestCompletedAt:
				better = attempt > latestAttempt || (attempt == latestAttempt && iteration > latestIteration)
			default: // !hasCompletedAt && haveLatestCompletedAt: never prefer an undated file over a dated one
				better = false
			}

			if better {
				latestExecutionResult = execResult
				latestAttempt = attempt
				latestIteration = iteration
				latestCompletedAt = completedAt
				haveLatestCompletedAt = hasCompletedAt
			}
		}
	}

	if latestExecutionResult != "" {
		hcpo.GetLogger().Info(fmt.Sprintf("Loaded execution result from logs for step %d (attempt %d, iteration %d, completed_at=%s)", stepNumber, latestAttempt, latestIteration, latestCompletedAt.Format(time.RFC3339)))
		return latestExecutionResult, true
	}
	return "", false
}

// loadExecutionResultsFromLogs loads execution results from logs folder for previous steps
// This is a shared/reusable function that can be called from anywhere in the controller
// It's used when resuming from a step or running a single step, where execution results aren't in memory
// Returns an array of execution results indexed by step index (0-based)
// For each step, it finds the latest execution result file (highest attempt, then highest iteration)
func (hcpo *StepBasedWorkflowOrchestrator) loadExecutionResultsFromLogs(ctx context.Context, allSteps []PlanStepInterface, currentStepIndex int) []string {
	executionResults := make([]string, currentStepIndex)

	for i := 0; i < currentStepIndex && i < len(allSteps); i++ {
		if result, ok := hcpo.loadSingleStepResultFromLogs(ctx, i+1); ok {
			executionResults[i] = result
		}
	}

	return executionResults
}

// buildPreviousStepsSummary builds a formatted summary of previous completed steps
// This provides context to the execution agent about what steps have already been executed
// previousExecutionResults: array of execution outputs from previous steps (indexed by step index)
func (hcpo *StepBasedWorkflowOrchestrator) buildPreviousStepsSummary(allSteps []PlanStepInterface, currentStepIndex int, previousContextFiles []string, previousExecutionResults []string) string {
	if len(allSteps) == 0 || currentStepIndex == 0 || len(previousContextFiles) == 0 {
		return "" // No previous steps
	}

	// Create a map of context output files to step indices for quick lookup
	contextFileToStepIndex := make(map[string]int)
	for i := 0; i < currentStepIndex && i < len(allSteps); i++ {
		contextOutput := allSteps[i].GetContextOutput().String()
		if contextOutput != "" {
			// Resolve variables in context output to match what's in previousContextFiles
			resolvedOutput := ResolveVariables(contextOutput, hcpo.variableValues)
			contextFileToStepIndex[resolvedOutput] = i
		}
	}

	// Build summary for steps that have context outputs in previousContextFiles
	var summary strings.Builder
	summary.WriteString("## 📋 Previous Steps Context\n\n")
	summary.WriteString("The following steps have been completed before this step:\n\n")

	// Compute execution workspace path for building full output file paths
	var executionWorkspacePath string
	if hcpo.selectedRunFolder != "" {
		executionWorkspacePath = fmt.Sprintf("%s/runs/%s/execution", hcpo.GetWorkspacePath(), hcpo.selectedRunFolder)
	} else {
		executionWorkspacePath = fmt.Sprintf("%s/execution", hcpo.GetWorkspacePath())
	}

	stepCount := 0
	for i := 0; i < currentStepIndex && i < len(allSteps); i++ {
		step := allSteps[i]
		contextOutput := step.GetContextOutput().String()
		if contextOutput == "" {
			continue // Skip steps without context output
		}

		// Check if this step's context output is in previousContextFiles
		resolvedOutput := ResolveVariables(contextOutput, hcpo.variableValues)
		found := false
		for _, prevFile := range previousContextFiles {
			if prevFile == resolvedOutput {
				found = true
				break
			}
		}

		if !found {
			continue // Skip steps whose context output is not in previousContextFiles
		}

		// Resolve variables in title and description
		resolvedTitle := ResolveVariables(step.GetTitle(), hcpo.variableValues)
		resolvedDescription := ResolveVariables(step.GetDescription(), hcpo.variableValues)

		// Truncate description if too long (keep first 200 characters)
		description := resolvedDescription
		if len(description) > 200 {
			description = description[:200] + "..."
		}

		// Compute the step execution folder path
		stepPath := fmt.Sprintf("step-%d", i+1)
		stepExecutionPath := getExecutionFolderPath(executionWorkspacePath, step.GetID(), stepPath)

		summary.WriteString(fmt.Sprintf("**Step %d: %s**\n", i+1, resolvedTitle))
		summary.WriteString(fmt.Sprintf("- **Description**: %s\n", description))
		// Strip workflow root prefix so paths are relative to working directory
		relStepExecPath := strings.TrimPrefix(stepExecutionPath, hcpo.GetWorkspacePath()+"/")
		summary.WriteString(fmt.Sprintf("- **Output File**: `%s/%s`\n", relStepExecPath, resolvedOutput))
		summary.WriteString("\n")

		stepCount++
	}

	if stepCount == 0 {
		return "" // No previous steps with context outputs
	}

	summary.WriteString("Use this context to understand the workflow progression and what has been accomplished so far.\n")

	// Include the most recent execution result.
	// Include the most recent non-human-input execution result
	for idx := currentStepIndex - 1; idx >= 0; idx-- {
		if idx >= len(previousExecutionResults) || previousExecutionResults[idx] == "" {
			continue
		}
		execOutput := previousExecutionResults[idx]
		if len(execOutput) > 2000 {
			execOutput = execOutput[:2000] + "\n... (truncated)"
		}
		var stepTitle string
		if idx < len(allSteps) {
			stepTitle = ResolveVariables(allSteps[idx].GetTitle(), hcpo.variableValues)
		} else {
			stepTitle = fmt.Sprintf("Step %d", idx+1)
		}
		summary.WriteString("\n## Previous Step Execution Output\n\n")
		summary.WriteString(fmt.Sprintf("**Step %d: %s** execution result:\n\n", idx+1, stepTitle))
		summary.WriteString(fmt.Sprintf("```\n%s\n```\n", execOutput))
		summary.WriteString("\nUse this execution output to understand what the immediately previous step accomplished.\n")
		break
	}

	return summary.String()
}

// executeSingleStep executes a single step with full functionality (execution, validation, learning, human feedback)
// This is a reusable function for top-level steps and nested executions.
func (hcpo *StepBasedWorkflowOrchestrator) executeSingleStep(
	ctx context.Context,
	step PlanStepInterface,
	stepIndex int,
	stepPath string, // e.g., "step-1" or "step-2-sub-login"
	totalSteps int,
	iteration int,
	previousContextFiles []string,
	progress *StepProgress,
	isNestedExecution bool, // nested executions do not advance top-level progress
	execCtx *ExecutionContext, // Execution context with flags (skipHumanInput, etc.)
	allSteps []PlanStepInterface, // All steps in the plan
	isSubAgent bool, // true if this is a sub-agent from an orchestration step (never requests human feedback)
	previousExecutionResults []string, // Execution outputs from previous steps (indexed by step index)
	orchestrationRoutes []OrchestrationRoute, // Optional: orchestration routes (sub-agents) - only used when isSubAgent is true
) (executionResult string, updatedContextFiles []string, err error) {
	// Initialize updated context files as copy of previous context files
	updatedContextFiles = make([]string, len(previousContextFiles))
	copy(updatedContextFiles, previousContextFiles)

	if err := validateStepRequiredVariables(step, hcpo.variableValues); err != nil {
		return "", updatedContextFiles, err
	}

	artifactStepID, artifactStepPath := getExecutionArtifactIdentity(step.GetID(), stepPath, execCtx)

	// PLAT-174. Everything below reads step.AgentConfigs (folder guard scope,
	// scripted-mode detection, and eventually the execution agent's LLM), and
	// until now that field was a snapshot taken exactly once, at run start
	// (controller.go's populateRuntimeFields sweep over every plan step). A
	// step_config.json change made mid-run — even minutes before this exact
	// step began, well after the change landed on disk — never reached it,
	// because the run was already in flight. "Before this step started" was
	// never the boundary that mattered; "before the run started" was, and by
	// the time any step but the first one runs, that boundary has passed.
	hcpo.refreshStepAgentConfigsBeforeExecution(ctx, step)

	// Emit step_started event (also emits step progress with status="start")
	hcpo.emitStepStartedEvent(ctx, step, stepIndex, stepPath)

	// Guarantee the step leaves "running" on EVERY return path. This function has
	// many early returns between here and the bottom (scripted fast-path failures,
	// dependency/agent errors, context cancellations) — without this defer they'd
	// skip the finished event and the UI would show the step stuck on "running"
	// even after it completed or pre-validation failed. Emit "failed" on an error
	// return, "end" otherwise. WithoutCancel preserves execution-local event
	// ownership while allowing a cancellation-driven return to reach the bridge.
	defer func() {
		emitCtx := context.WithoutCancel(ctx)
		if err != nil {
			hcpo.emitStepFailedEvent(emitCtx, step, stepIndex, stepPath, err.Error())
		} else {
			hcpo.emitStepFinishedEvent(emitCtx, step, stepIndex, stepPath)
		}
	}()

	// Narrow the session-level folder guard to this step's paths for the duration of
	// the step. Session guard is set workspace-wide by the interactive builder and batch
	// execution (server.go:4002, controller_batch_execution.go:323). Because shell commands
	// prefer session config over context keys (execute_shell_command.go:146), a broad
	// session guard would otherwise let a step in iteration-N read/write other iterations
	// via `cat`/`cp`. Snapshot and restore the prior config so the builder's out-of-step
	// chat shell commands keep their broader access.
	// Sub-agents receive a dedicated session-level guard when their execution
	// agent is created. Mutating the parent's shared session here would make
	// parallel children overwrite and restore one another's access policy.
	if sessionID := hcpo.GetMCPSessionID(); sessionID != "" && !isSubAgent {
		narrowAgentCfg := getAgentConfigs(step)
		narrowKBAccess := resolveKnowledgebaseAccess(narrowAgentCfg, hcpo.UseKnowledgebase())
		narrowRead, narrowWrite := hcpo.setupExecutionFolderGuard(artifactStepPath, artifactStepID, narrowKBAccess, hcpo.resolveDBAccess(narrowAgentCfg), narrowAgentCfg)
		narrowRead = common.DeduplicateStrings(appendDescriptionReferenceReadPaths(narrowRead, hcpo.GetWorkspacePath(), step.GetDescription()))
		var prevRead, prevWrite []string
		if prevCfg := common.GetSessionShellConfig(sessionID); prevCfg != nil {
			prevRead = prevCfg.ReadPaths
			prevWrite = prevCfg.WritePaths
		}
		common.SetSessionFolderGuard(sessionID, narrowRead, narrowWrite)
		hcpo.grantSessionCDPHostDownloadsReadWrite(sessionID)
		hcpo.GetLogger().Info(fmt.Sprintf("🔒 [FOLDER_GUARD_STEP] Narrowed session %s for step %s: read=%v write=%v", sessionID, step.GetID(), narrowRead, narrowWrite))
		defer func() {
			common.SetSessionFolderGuard(sessionID, prevRead, prevWrite)
			hcpo.grantSessionCDPHostDownloadsReadWrite(sessionID)
			hcpo.GetLogger().Info(fmt.Sprintf("🔓 [FOLDER_GUARD_STEP] Restored session %s after step %s", sessionID, step.GetID()))
		}()
	}

	if !isScriptedStep(step) {
		return "", updatedContextFiles, fmt.Errorf("step %q (%s) is not a scripted step", step.GetID(), step.StepType())
	}
	hcpo.GetLogger().Info(fmt.Sprintf("🐍 [scripted_code] step=%s type=%s scripted=true", step.GetID(), step.StepType()))
	var finishInspection func(string, error)
	ctx, finishInspection = hcpo.beginScriptInspection(ctx, step)
	defer func() { finishInspection(executionResult, err) }()
	hcpo.recordInspectionMode(ctx, "script")

	select {
	case <-ctx.Done():
		hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Step execution canceled for step %d", stepIndex+1))
		return "", updatedContextFiles, fmt.Errorf("step execution canceled: %w", ctx.Err())
	default:
	}

	runWorkspacePath := fmt.Sprintf("%s/runs/%s", hcpo.GetWorkspacePath(), hcpo.selectedRunFolder)
	executionWorkspacePath := fmt.Sprintf("%s/execution", runWorkspacePath)
	agentConfigs := getAgentConfigs(step)
	dbAccess := hcpo.resolveDBAccess(agentConfigs)

	stepExecutionPath := getExecutionFolderPath(executionWorkspacePath, artifactStepID, artifactStepPath)
	if hcpo.usesCodeTree() {
		if err := createFolderViaAPI(ctx, hcpo.scriptedWorkingDir(step.GetID(), stepExecutionPath)); err != nil {
			return "", updatedContextFiles, err
		}
	}
	if err := hcpo.ensureStepExecutionFolderExists(ctx, stepExecutionPath); err != nil {
		hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to ensure step execution folder exists: %v (continuing - folder will be created when files are written)", err))
	}

	docsRoot := GetPromptDocsRoot()
	toAbsPath := func(path string) string {
		if path == "" || docsRoot == "" || filepath.IsAbs(path) {
			return path
		}
		return workflowAbsPath(path)
	}

	if envRef := hcpo.GetWorkspaceEnvRef(); envRef != nil {
		hcpo.LockWorkspaceEnv()
		if hcpo.currentGroupName != "" {
			envRef["VAR_GROUP_NAME"] = hcpo.currentGroupName
		}
		for k, v := range hcpo.variableValues {
			envRef["VAR_"+k] = v
		}
		if wp := hcpo.GetWorkspacePath(); wp != "" {
			envRef["VAR_WORKSPACE_PATH"] = toAbsPath(wp)
		}
		hcpo.UnlockWorkspaceEnv()
	}

	contextDeps := step.GetContextDependencies()
	if len(contextDeps) > 0 {
		resolvedDeps := ResolveVariablesArray(contextDeps, hcpo.variableValues)
		resolvedContextDeps := hcpo.resolveDependencyPathsWithWorkspace(ctx, resolvedDeps, stepIndex, stepPath, allSteps, executionWorkspacePath, docsRoot, hcpo.variableValues)
		if len(resolvedContextDeps) > 0 {
			if _, depsErr := hcpo.formatContextDependenciesWithContent(ctx, resolvedContextDeps, docsRoot); depsErr != nil {
				return "", updatedContextFiles, depsErr
			}
		}
	}

	fastResult := hcpo.tryRunSavedScriptedScript(ctx, step, stepIndex, stepPath, allSteps,
		stepExecutionPath, executionWorkspacePath, dbAccess)
	savedScriptPath := filepath.Join(hcpo.scriptedSourceAbsolute(step.GetID()), "main.py")
	if saved, ok := step.(*ScriptedPlanStep); ok && saved.crewScript != nil {
		savedScriptPath = workflowAbsPath(stepExecutionPath, "code", "main.py")
	}
	if fastResult.RanScript {
		hcpo.emitScriptedExecutionEvent(ctx, step, stepIndex, stepPath,
			savedScriptPath, fastResult.Success, fastResult.ExitCode, fastResult.Output, fastResult.Error, 0, true)
	}
	// Retain the log receipt even for a pre-launch refusal.
	hcpo.saveScriptedFastPathLog(ctx, stepIndex, artifactStepID, artifactStepPath, savedScriptPath, fastResult)
	if fastResult.HarnessTimeout {
		return fastResult.Output, updatedContextFiles, fmt.Errorf("script for step %q exceeded the workspace timeout; check its saved run before retrying: %s", step.GetID(), fastResult.TimeoutError+". Log file: "+fastResult.LogFile)
	}
	if fastResult.HarnessFailure {
		return fastResult.Output, updatedContextFiles, fmt.Errorf("script for step %q has an unknown execution outcome; check its saved run before retrying: %s", step.GetID(), fastResult.HarnessError+". Log file: "+fastResult.LogFile)
	}
	if !fastResult.RanScript {
		return "", updatedContextFiles, fmt.Errorf("step %q has no saved main.py; ask this chat to create it. Log file: %s", step.GetID(), fastResult.LogFile)
	}
	if !fastResult.Success {
		return fastResult.Output, updatedContextFiles, fmt.Errorf("script for step %q failed: %s. Ask this chat to fix it. Log file: %s", step.GetID(), fastResult.Error, fastResult.LogFile)
	}
	executionResult = fastResult.Output

	// Nested executions belong to their parent and do not advance top-level progress.
	if !isNestedExecution {
		hcpo.addCompletedStepIndex(progress, stepIndex)
		if err := hcpo.saveStepProgress(ctx, progress); err != nil {
			hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to save step progress: %v", err))
		} else {
			hcpo.GetLogger().Info(fmt.Sprintf("✅ Step %d/%d marked as completed and saved - Total completed: %d/%d", stepIndex+1, totalSteps, len(progress.CompletedStepIndices), progress.TotalSteps))
		}
		stepTitle := step.GetTitle()
		if stepTitle == "" {
			stepTitle = fmt.Sprintf("Step %d", stepIndex+1)
		}
		stepID := step.GetID()
		if stepID == "" {
			stepID = fmt.Sprintf("step-%d", stepIndex+1)
		}
		hcpo.EmitStepTokenUsage(ctx, "execution", stepIndex, stepID, stepTitle, false)
	} else {
		hcpo.GetLogger().Info(fmt.Sprintf("✅ Nested execution %d completed (not updating top-level progress)", stepIndex+1))
	}

	// Append step's context output to context files if it exists
	contextOutput := step.GetContextOutput().String()
	if contextOutput != "" {
		updatedContextFiles = append(updatedContextFiles, contextOutput)
	}
	finalExecutionResult := executionResult
	if strings.TrimSpace(finalExecutionResult) == "" {
		finalExecutionResult = "STATUS: COMPLETED"
	}
	if persistErr := hcpo.saveFinalExecutionSummary(artifactStepID, artifactStepPath, finalExecutionResult); persistErr != nil {
		hcpo.recordRunPersistenceError(context.Background(), artifactStepID, persistErr)
		hcpo.GetLogger().Warn(fmt.Sprintf("Step %s completed, but its final execution summary could not be persisted: %v", artifactStepID, persistErr))
	}

	// step_finished (status="end") is emitted by the defer at the top of this
	// function, which covers this success path AND every early return.
	return executionResult, updatedContextFiles, nil
}

// ============================================================================
// STEP TYPE DETECTION HELPERS (for PlanStepInterface)
// ============================================================================

func summarizeExecutionResultForNotification(result string) string {
	trimmed := strings.TrimSpace(result)
	if trimmed == "" {
		return ""
	}

	const maxSummaryRunes = 4000
	runes := []rune(trimmed)
	if len(runes) > maxSummaryRunes {
		return "… (earlier response omitted)\n" + string(runes[len(runes)-maxSummaryRunes:])
	}
	return trimmed
}

// isDelegatingAgentStep returns true if the step is a todo task step (orchestrator with todo list management)
func isDelegatingAgentStep(step PlanStepInterface) bool {
	agent, ok := step.(*AgentPlanStep)
	return ok && len(agent.PredefinedRoutes) > 0
}

// isRoutingStep returns true if the step is a deterministic N-way switch --
// either a routing step (now the "route"/major-fork concept) or a branch
// step (the small in-flow decision). Both share the exact same executor and
// deterministic-only behavior (no learnings, no agent execution); see
// routeSwitchStep in planning_agent.go and PLAT-259.
func isRoutingStep(step PlanStepInterface) bool {
	switch step.(type) {
	case *RoutingPlanStep, *BranchPlanStep:
		return true
	default:
		return false
	}
}

func isAgentStep(step PlanStepInterface) bool {
	_, ok := step.(*AgentPlanStep)
	return ok
}

// executionLogEvidenceSuffixes are the four files saveExecutionConversationLogs
// writes for one dispatch, all sharing a filenameBase.
var executionLogEvidenceSuffixes = []string{"", "-conversation", "-timing", "-prompts"}

// archiveSupersededExecutionLogs moves a previous dispatch's execution evidence
// into a `superseded/` subfolder so the imminent write cannot destroy it.
//
// PLAT-176. Execution evidence is named
// `execution-attempt-{retryAttempt}-iteration-{loopIteration}`, and both counters
// are local to a single dispatch of a step: retryAttempt comes from this
// function's own `for retryAttempt := 1; ...` loop, and agent passes a
// literal 1 with a per-entry turn number. Nothing in the name identifies WHICH
// dispatch produced it, so a step that runs again -- a route re-entry, an
// operator re-run, a gate sending work back -- recomputes the identical path and
// overwrites the earlier run in place.
//
// Confirmed live on customer-login (2026-08-22): `execute-browser-and-capture-apis`
// was dispatched 5 times in one run and every dispatch clobbered the last.
// Reading one timing file minutes apart returned two different runs entirely
// (2675000ms/21 tool calls, then 104248ms/14 tool calls). The run's own logs
// could not show the step had run more than once, so a diagnosis built on them
// was wrong, and the real history had to be recovered from server_debug.log.
// That is the cost this prevents: a looping run erases the evidence that it
// looped, defeating exactly the after-the-fact review meant to catch it.
//
// Archived copies go into a subfolder rather than a sibling name on purpose:
// readers list this directory with an `execution-attempt-*` prefix glob
// (cmd/server/workflow.go) and parse the counters back out with Sscanf, so a
// stamped sibling would show up as a phantom extra attempt and misparse. A
// subfolder is invisible to those globs while staying trivially discoverable.
//
// Best-effort by design: this is evidence retention, not correctness. A failure
// here is logged and execution continues -- losing an archive is bad, failing a
// step because an archive could not be written would be worse.
func (hcpo *StepBasedWorkflowOrchestrator) archiveSupersededExecutionLogs(ctx context.Context, logDir, filenameBase string) {
	primary := fmt.Sprintf("%s/%s.json", logDir, filenameBase)
	exists, err := hcpo.CheckWorkspaceFileExists(ctx, primary)
	if err != nil {
		hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ [LOG_RETENTION] Could not check %s before overwrite: %v (proceeding; a prior dispatch's evidence may be lost)", primary, err))
		return
	}
	if !exists {
		// First dispatch, the overwhelmingly common case: nothing to preserve.
		return
	}

	// A timestamp keeps the archive human-readable; the UUID makes the archive
	// collision-proof even when a fast failure/re-dispatch cycle finishes more
	// than once inside the same second. The workspace move endpoint rejects an
	// existing destination, so timestamp-only names can silently lose the newer
	// dispatch's evidence when the canonical file is subsequently overwritten.
	stamp := fmt.Sprintf("%s-%s", time.Now().UTC().Format("20060102T150405Z"), uuid.NewString())
	archived := 0
	for _, suffix := range executionLogEvidenceSuffixes {
		src := fmt.Sprintf("%s/%s%s.json", logDir, filenameBase, suffix)
		if ok, checkErr := hcpo.CheckWorkspaceFileExists(ctx, src); checkErr != nil || !ok {
			continue
		}
		dst := fmt.Sprintf("%s/superseded/%s%s-%s.json", logDir, filenameBase, suffix, stamp)
		if moveErr := hcpo.MoveWorkspaceFile(ctx, src, dst); moveErr != nil {
			hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ [LOG_RETENTION] Failed to preserve %s before overwrite: %v", src, moveErr))
			continue
		}
		archived++
	}
	if archived > 0 {
		hcpo.GetLogger().Info(fmt.Sprintf("📚 [LOG_RETENTION] Step re-dispatched: preserved %d file(s) from the previous dispatch under %s/superseded/ (stamp %s) instead of overwriting them", archived, logDir, stamp))
	}
}

// refreshStepAgentConfigsBeforeExecution re-reads step_config.json and
// repopulates this one step's runtime AgentConfigs immediately before it
// executes, so an update_step_config change made after the run started —
// but before this step's own dispatch — actually takes effect.
//
// PLAT-174. Before this, step_config.json was read exactly once per run
// (controller.go's populateRuntimeFields sweep, at run start), and every
// step for the rest of that run carried whatever snapshot existed at that
// moment. A change landing on disk after the run started never reached a
// step that had not begun yet, no matter how far ahead of that step's own
// turn it was made — confirmed live when a pin to execute-browser-and-capture-apis,
// saved 16 minutes before that step began, still ran on the pre-run-start
// default for all three of that step's executions.
//
// A read failure here (transient I/O, a mid-write file) must not abort step
// dispatch or blank out config the step already has — it logs and keeps
// whatever populateRuntimeFields already set at run start, the same
// fail-open behavior controller.go uses for the run-start read itself.
func (hcpo *StepBasedWorkflowOrchestrator) refreshStepAgentConfigsBeforeExecution(ctx context.Context, step PlanStepInterface) {
	if step == nil || strings.TrimSpace(step.GetID()) == "" {
		return
	}
	stepConfigs, err := hcpo.ReadStepConfigs(ctx)
	if err != nil {
		hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ [CONFIG_REFRESH] Failed to re-read step_config.json before executing step %s: %v (keeping config from run start)", step.GetID(), err))
		return
	}
	if err := populateRuntimeFields(step, stepConfigs); err != nil {
		hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ [CONFIG_REFRESH] Failed to refresh runtime config for step %s: %v (keeping config from run start)", step.GetID(), err))
	}
}

// getAgentConfigs returns AgentConfigs from a PlanStepInterface
func getAgentConfigs(step PlanStepInterface) *AgentConfigs {
	switch s := step.(type) {
	case *ScriptedPlanStep:
		return s.AgentConfigs
	case *RoutingPlanStep:
		return s.AgentConfigs
	case *BranchPlanStep:
		return s.AgentConfigs
	case *AgentPlanStep:
		return s.AgentConfigs
	default:
		return nil
	}
}

// getValidationSchema returns ValidationSchema from a PlanStepInterface
func getValidationSchema(step PlanStepInterface) *ValidationSchema {
	return step.GetValidationSchema()
}

// LastExecutedStepOutcome captures the exact in-memory result of the most
// recently executed step within one runExecutionPhase call. It exists so a
// caller that dispatched exactly one step (e.g. the workshop's
// ExecuteStepForWorkshop) can use the result it just produced directly,
// instead of re-reading the step's log folder afterward -- a re-read has no
// way to distinguish "the file this exact call just wrote" from a file a
// concurrent, unrelated dispatch of the same step wrote in the meantime
// (PLAT-182 review). Found is false when no step that populates
// previousExecutionResults ran (e.g. only a routing or todo_task step ran,
// neither of which produces a result string this way) -- the caller must
// fall back to a log-folder read in that case.
type LastExecutedStepOutcome struct {
	StepIndex       int
	StepID          string
	ExecutionResult string
	Found           bool
}

// runExecutionPhase executes the plan steps one by one. lastOutcome, if
// non-nil, is populated in place with the final executed step's exact
// in-memory result -- see LastExecutedStepOutcome. Callers that process a
// whole plan/group (not a single targeted step) have no use for this and
// pass nil.
func (hcpo *StepBasedWorkflowOrchestrator) runExecutionPhase(
	ctx context.Context,
	breakdownSteps []PlanStepInterface,
	iteration int,
	progress *StepProgress,
	startFromStep int,
	execCtx *ExecutionContext,
	lastOutcome *LastExecutedStepOutcome,
) error {
	// Run folder should already be resolved early (after plan approval)
	if executionPlanFromContext(ctx) == nil {
		ctx = withExecutionPlan(ctx, &PlanningResponse{Steps: breakdownSteps})
	}
	if hcpo.selectedRunFolder == "" {
		return fmt.Errorf(fmt.Sprintf("run folder not resolved - this should have been set after plan approval"), nil)
	}
	validationStart := startFromStep
	if execCtx.RunSingleStepOnly {
		validationStart = execCtx.SingleStepTarget
	}
	if err := validateRequiredLaunchVariables(breakdownSteps, hcpo.variableValues, hcpo.requiredLaunchRouteSelections(), validationStart, execCtx.RunSingleStepOnly); err != nil {
		return err
	}
	// Record completed work even when a later step fails.
	receiptFolder, receiptID, receiptRevision := hcpo.beginCompletionReceipts(ctx, breakdownSteps, execCtx)
	defer func() {
		hcpo.finishCompletionReceipts(ctx, receiptFolder, receiptID, receiptRevision, breakdownSteps, progress)
	}()
	// Route conversations (msgSeqRoutes) are scoped to this execution phase.
	// Drain them — and close their runtimes — however the phase exits, so a
	// reused orchestrator instance starts the next iteration/run with fresh
	// route memory instead of resuming this run's conversations.
	defer hcpo.clearAllMsgSeqRouteSessions("execution phase finished")

	// Track execution results in memory (instead of reading from files)
	// Keep prior outputs available to subsequent steps without rereading logs.
	previousExecutionResults := make([]string, 0)

	// If starting from a step > 0 or running a single step, load execution results from logs for previous steps
	// This ensures we have execution results available for buildPreviousStepsSummary
	// Single step mode: if target step > 0, we need previous steps' results
	// Resume mode: if startFromStep > 0, we need previous steps' results
	stepsToLoad := startFromStep
	if execCtx.RunSingleStepOnly && execCtx.SingleStepTarget > 0 {
		// Use the higher of the two (in case both are set)
		if execCtx.SingleStepTarget > stepsToLoad {
			stepsToLoad = execCtx.SingleStepTarget
		}
	}
	if stepsToLoad > 0 {
		previousExecutionResults = hcpo.loadExecutionResultsFromLogs(ctx, breakdownSteps, stepsToLoad)
	}

	// Execute each step one by one
	// Use traditional for loop to allow jumping to different steps
	for i := 0; i < len(breakdownSteps); i++ {
		step := breakdownSteps[i]
		// Check for context cancellation before each step
		select {
		case <-ctx.Done():
			hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Workflow execution canceled before step %d/%d: %s", i+1, len(breakdownSteps), step.GetTitle()))
			return fmt.Errorf("workflow execution canceled: %w", ctx.Err())
		default:
		}

		// Skip if step is already completed
		if i < startFromStep {
			hcpo.GetLogger().Info(fmt.Sprintf("⏭️ Skipping step %d/%d (already completed): %s", i+1, len(breakdownSteps), step.GetTitle()))
			continue
		}

		// Check if step is in completed list
		// BUT: Force execution if:
		//  1. Single-step mode and this is the target step, OR
		//  2. This is the explicit resume step (startFromStep) - user wants to re-run it
		isCompleted := false
		forceExecution := false
		if execCtx.RunSingleStepOnly && i == execCtx.SingleStepTarget {
			// Force execution of target step even if completed
			forceExecution = true
			hcpo.GetLogger().Info(fmt.Sprintf("🎯 Single-step mode: forcing execution of target step %d even if previously completed", i+1))
		} else if i == startFromStep {
			// This is the explicit resume step - user wants to re-run it even if marked as completed
			// (Cleanup should have removed it, but force execution as safety net)
			for _, completedIdx := range progress.CompletedStepIndices {
				if completedIdx == i {
					isCompleted = true
					break
				}
			}
			if isCompleted {
				forceExecution = true
				hcpo.GetLogger().Info(fmt.Sprintf("🎯 Explicit resume step %d: forcing execution even though marked as completed (cleanup may have failed)", i+1))
			}
		} else {
			for _, completedIdx := range progress.CompletedStepIndices {
				if completedIdx == i {
					isCompleted = true
					break
				}
			}
		}
		if isCompleted && !forceExecution {
			hcpo.GetLogger().Info(fmt.Sprintf("⏭️ Skipping step %d/%d (marked as completed): %s", i+1, len(breakdownSteps), step.GetTitle()))
			continue
		}

		if err := validateStepRequiredVariables(step, hcpo.variableValues); err != nil {
			return err
		}

		// Build context files from previous steps
		previousContextFiles := make([]string, 0)
		for prevIdx := 0; prevIdx < i; prevIdx++ {
			if prevIdx < len(breakdownSteps) {
				contextOutput := breakdownSteps[prevIdx].GetContextOutput().String()
				if contextOutput != "" {
					// Resolve variables in context output.
					resolvedOutput := ResolveVariables(contextOutput, hcpo.variableValues)
					previousContextFiles = append(previousContextFiles, resolvedOutput)
				} else {
					hcpo.GetLogger().Info(fmt.Sprintf("⚠️ Step %d (%s) has no context_output - skipping", prevIdx+1, breakdownSteps[prevIdx].GetTitle()))
				}
			}
		}

		// Set current step ID on context-aware bridge so ALL events have step info in metadata
		stepID := step.GetID()
		if stepID == "" {
			stepID = fmt.Sprintf("step-%d", i+1) // Fallback to step index if no ID
		}
		stepExecCtx := executionContextForStep(execCtx, stepID)
		if bridge := hcpo.GetContextAwareBridge(); bridge != nil {
			if stepBridge, ok := bridge.(interface {
				SetCurrentStepContext(stepID, stepType string)
			}); ok {
				stepBridge.SetCurrentStepContext(stepID, effectiveRuntimeStepType(step))
			} else if stepBridge, ok := bridge.(interface {
				SetCurrentStepID(stepID string)
			}); ok {
				stepBridge.SetCurrentStepID(stepID)
			}
			// Attach rich step context (name, index, total, parent, attempt,
			// triggered_by) so the terminal pane's meta row can render
			// "step 3/7 · attempt 1 · triggered by workflow_executor".
			// Don't set ParentStepID to the previous step — that's
			// data-flow semantics ("step 3 consumes step 2's output"),
			// but the frontend's terminal tree builder uses parent_step_id
			// for hierarchy and would render sequential steps as an
			// ever-deepening chain (step1 → step2 → step3 nested under
			// each other) instead of siblings at the workflow level.
			// ParentStepID is reserved for true sub-agent / nested
			// spawning relationships (see controller_todo_task.go,
			// planning_agent.go), not sequential order.
			if cab, ok := bridge.(*orchestrator.ContextAwareEventBridge); ok {
				rich := orchestrator.RichStepContext{
					StepName:    step.GetTitle(),
					StepType:    effectiveRuntimeStepType(step),
					StepIndex:   i + 1,
					StepTotal:   len(breakdownSteps),
					Attempt:     1,
					TriggeredBy: "workflow_executor",
				}
				cab.SetRichStepContext(rich)
			}
		}

		// Routing steps belong to the retired plan engine.
		if isRoutingStep(step) {
			return fmt.Errorf("routing step %q belongs to the retired plan engine; convert this workflow to a Python script", step.GetID())
		}

		// An agent with predefined_routes is the canonical agent step:
		// the same persistent conversation runs its authored turns and decides
		// whether/when to call its bounded specialist routes. Adapt it to the
		// delegation runtime when routes are present.

		if isDelegatingAgentStep(step) {
			// Execute todo task step - manages todo list and delegates to sub-agents
			hcpo.GetLogger().Info(fmt.Sprintf("🎯 Starting todo task step execution: %s", step.GetTitle()))
			// Generate step path for todo task step
			orchestratorStepPath := fmt.Sprintf("step-%d", i+1)

			successCriteriaMet, nextStepID, err := hcpo.executeDelegatingAgentStep(ctx, step, i, progress, previousContextFiles, previousExecutionResults, iteration, stepExecCtx, breakdownSteps, orchestratorStepPath)
			if err != nil {
				if isWorkflowCancellationErr(ctx, err) {
					hcpo.GetLogger().Info(fmt.Sprintf("Todo task step %d canceled", i+1))
					return err
				}
				hcpo.GetLogger().Error(fmt.Sprintf("❌ Todo task step %d execution failed: %v", i+1, err), nil)
				// Emit error event using centralized method
				hcpo.EmitOrchestratorAgentError(ctx, "workflow", "todo-task-step-execution", fmt.Sprintf("Execute todo task step: %s", step.GetTitle()), err.Error(), i, iteration)
				return fmt.Errorf("todo task step %d execution failed: %w", i+1, err)
			}

			hcpo.GetLogger().Info(fmt.Sprintf("✅ Todo task step %d completed successfully: %s (SuccessCriteriaMet: %t)", i+1, step.GetTitle(), successCriteriaMet))

			// Mark todo task step as completed
			hcpo.addCompletedStepIndex(progress, i)
			if err := hcpo.saveStepProgress(ctx, progress); err != nil {
				hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to save progress after todo task step: %v", err))
			} else {
				hcpo.GetLogger().Info(fmt.Sprintf("💾 Saved progress: todo task step %d marked as completed", i+1))
			}

			// Check if we're in single step mode and should stop
			if hcpo.runSingleStepOnly && i == hcpo.singleStepTarget {
				hcpo.GetLogger().Info(fmt.Sprintf("🎯 Single step mode: completed target step %d, stopping execution", i+1))
				hcpo.SetRunSingleStepMode(false, -1) // Reset mode
				break
			}

			// Handle next step navigation. Identical source→target jumps are capped:
			// the orchestrator is LLM-driven, so an unbounded next_step_id cycle
			// burns tokens on every pass.
			outcome, navErr := hcpo.navigateToNextStepID(ctx, step.GetID(), nextStepID, breakdownSteps, progress, &i, &startFromStep, maxLLMJumpRepeats)
			if navErr != nil {
				return navErr
			}
			if outcome == "end" {
				hcpo.GetLogger().Info(fmt.Sprintf("🏁 Todo task step %d specified 'end' - terminating workflow", i+1))
				break
			}
			// "jump" repointed i; "none" falls through to the next sequential step.
			continue
		}

		sequenceExecutionStep := step
		if isAgentStep(sequenceExecutionStep) {
			hcpo.GetLogger().Info(fmt.Sprintf("💬 Starting agent step execution: %s", sequenceExecutionStep.GetTitle()))
			stepPath := fmt.Sprintf("step-%d", i+1)
			callOptions := agentSequenceCallOptions{
				Source: "configured_queue",
			}
			if stepExecCtx != nil {
				callOptions.Restart = stepExecCtx.AgentRestart
				if strings.TrimSpace(stepExecCtx.WorkshopHumanInput) != "" {
					callOptions.Source = "builder_resume"
					callOptions.ReentryMessage = stepExecCtx.WorkshopHumanInput
				}
			}
			stepScopedCtx, finishSequence := hcpo.beginAgentExecution(ctx, sequenceExecutionStep)
			executionResult, _, err := hcpo.executeAgentStep(stepScopedCtx, sequenceExecutionStep, i, stepPath, progress, stepExecCtx, breakdownSteps, callOptions)
			finishSequence(executionResult, err)
			if err != nil {
				if isWorkflowCancellationErr(ctx, err) {
					hcpo.GetLogger().Info(fmt.Sprintf("Agent step %d canceled", i+1))
					return err
				}
				hcpo.GetLogger().Error(fmt.Sprintf("❌ Agent step %d execution failed: %v", i+1, err), nil)
				hcpo.EmitOrchestratorAgentError(ctx, "workflow", "agent-step-execution", fmt.Sprintf("Execute agent step: %s", step.GetTitle()), err.Error(), i, iteration)
				return fmt.Errorf("agent step %d execution failed: %w", i+1, err)
			}
			previousExecutionResults = append(previousExecutionResults, executionResult)
			hcpo.addCompletedStepIndex(progress, i)
			if err := hcpo.saveStepProgress(ctx, progress); err != nil {
				hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to save progress after agent step: %v", err))
			}
			// KB contributions for agent steps are owned by the sequence's
			// own closing turn under direct mode. The post-step KB update agent that
			// used to cover write_method=agent here is retired — see
			// the retired agent-mode KB writer.
			_ = sequenceExecutionStep
			if hcpo.runSingleStepOnly && i == hcpo.singleStepTarget {
				hcpo.GetLogger().Info(fmt.Sprintf("🎯 Single step mode: completed target step %d, stopping execution", i+1))
				hcpo.SetRunSingleStepMode(false, -1)
				break
			}
			// Honor next_step_id so a route converges to its shared downstream step
			// (skipping sibling route targets that sit after it in the list) instead of
			// falling through in list order. Without this, after a router selected one
			// route the selected route ran but execution then spilled into the next
			// non-selected route target.
			if seqStep, ok := sequenceExecutionStep.(*AgentPlanStep); ok && strings.TrimSpace(seqStep.NextStepID) != "" {
				outcome, navErr := hcpo.navigateToNextStepID(ctx, step.GetID(), seqStep.NextStepID, breakdownSteps, progress, &i, &startFromStep, maxLLMJumpRepeats)
				if navErr != nil {
					return navErr
				}
				if outcome == "end" {
					hcpo.GetLogger().Info(fmt.Sprintf("🏁 agent step %d next_step_id=end - terminating workflow", i+1))
					break
				}
			}
			continue
		}

		// Execute scripted step using executeSingleStep
		// Note: previousContextFiles is still needed for executeSingleStep (for context dependencies)
		// Previous execution outputs are kept in memory for downstream context.
		previousContextFiles = make([]string, 0)
		for prevIdx := 0; prevIdx < i; prevIdx++ {
			if prevIdx < len(breakdownSteps) {
				contextOutput := breakdownSteps[prevIdx].GetContextOutput().String()
				if contextOutput != "" {
					// Resolve variables in context output.
					resolvedOutput := ResolveVariables(contextOutput, hcpo.variableValues)
					previousContextFiles = append(previousContextFiles, resolvedOutput)
				}
			}
		}

		stepPath := fmt.Sprintf("step-%d", i+1)
		// Allow workshop inner steps to use a custom step path (e.g., "step-3-sub-login-expert")
		// so they don't collide with top-level step folders.
		if execCtx.StepPathOverride != "" && execCtx.RunSingleStepOnly && i == execCtx.SingleStepTarget {
			hcpo.GetLogger().Info(fmt.Sprintf("[STEP-PATH] Overriding step path from %q to %q (inner step, target=%d)", stepPath, execCtx.StepPathOverride, i))
			stepPath = execCtx.StepPathOverride
		} else {
			hcpo.GetLogger().Info(fmt.Sprintf("[STEP-PATH] Using default step path %q for step index %d (override=%q, singleStep=%v, target=%d)",
				stepPath, i, execCtx.StepPathOverride, execCtx.RunSingleStepOnly, execCtx.SingleStepTarget))
		}
		// Same contract as the agent queue: a canceled run must not
		// START another step, regardless of what the previous one reported
		// (PLAT-130). A step failing for its own reasons already aborts the loop;
		// this covers the case where cancellation never became an error.
		if ctx != nil && ctx.Err() != nil {
			hcpo.GetLogger().Info(fmt.Sprintf("[STOP] refusing to start step %d of %d (%q) — run is canceled: %v",
				i+1, len(breakdownSteps), step.GetTitle(), ctx.Err()))
			return fmt.Errorf("workflow halted before step %d: %w", i+1, ctx.Err())
		}
		// Quota pacing (opt-in per workflow). Spread the run across a window
		// reset rather than racing into the wall — but only when the account is
		// actually near it, so a healthy run pays nothing.
		if pacingErr := hcpo.applyQuotaPacingBeforeStep(ctx, i+1, len(breakdownSteps), step, stepPath); pacingErr != nil {
			return pacingErr
		}
		executionResult, _, err := hcpo.executeSingleStep(
			ctx,
			step,
			i,
			stepPath,
			len(breakdownSteps),
			iteration,
			previousContextFiles,
			progress,
			false, // isNestedExecution = false
			stepExecCtx,
			breakdownSteps,           // allSteps
			false,                    // isSubAgent = false (scripted step)
			previousExecutionResults, // Execution outputs from previous steps
			nil,                      // orchestrationRoutes - nil for scripted steps (not sub-agents)
		)
		if err != nil {
			// A provider capacity wall is not a step failure. The steps before
			// this one completed and did real work; the remaining ones will
			// succeed once the window reopens. Recording a durable wait and
			// returning it typed lets the scheduler suspend this run at exactly
			// this step instead of marking it failed and letting the next cron
			// tick replay the completed steps' side effects (PLAT-101).
			stepTitleForWait := step.GetTitle()
			stepIDForWait := step.GetID()
			if stepIDForWait == "" {
				stepIDForWait = fmt.Sprintf("step-%d", i+1)
			}
			if waitErr := hcpo.recordWorkflowCapacityWait(ctx, err, i+1, len(breakdownSteps), stepIDForWait, stepPath, stepTitleForWait); waitErr != nil {
				hcpo.GetLogger().Info(fmt.Sprintf("⏸️ Step %d suspended on provider capacity: %v", i+1, waitErr))
				return waitErr
			}
			hcpo.GetLogger().Error(fmt.Sprintf("❌ Step %d execution failed: %v", i+1, err), nil)
			return fmt.Errorf("step %d execution failed: %w", i+1, err)
		}

		// Log execution result (for debugging)
		hcpo.GetLogger().Info(fmt.Sprintf("✅ Step %d execution completed (result length: %d chars)", i+1, len(executionResult)))

		// Track execution result in memory for downstream steps.
		// Ensure slice is large enough (pad with empty strings if needed)
		for len(previousExecutionResults) <= i {
			previousExecutionResults = append(previousExecutionResults, "")
		}
		previousExecutionResults[i] = executionResult
		hcpo.GetLogger().Info(fmt.Sprintf("💾 Stored execution result for downstream steps after step %d", i+1))
		if lastOutcome != nil {
			*lastOutcome = LastExecutedStepOutcome{StepIndex: i, StepID: step.GetID(), ExecutionResult: executionResult, Found: true}
		}

		// Check if we're in single step mode and should stop
		if hcpo.runSingleStepOnly && i == hcpo.singleStepTarget {
			hcpo.GetLogger().Info(fmt.Sprintf("🎯 Single step mode: completed target step %d, stopping execution", i+1))
			hcpo.SetRunSingleStepMode(false, -1) // Reset mode
			break
		}

		// Note: Progress tracking is handled inside executeSingleStep
		// Scripted steps may explicitly chain within a selected route and then
		// converge on a shared downstream step. Empty preserves legacy
		// sequential execution.
		if regularStep, ok := step.(*ScriptedPlanStep); ok {
			outcome, navErr := hcpo.navigateAfterScriptedStep(ctx, regularStep, breakdownSteps, progress, &i, &startFromStep)
			if navErr != nil {
				return navErr
			}
			if outcome == "end" {
				hcpo.GetLogger().Info(fmt.Sprintf("🏁 scripted step %d next_step_id=end - terminating workflow", i+1))
				break
			}
		}
		continue
	}

	// Clear current step ID on context-aware bridge (cleanup after execution ends)
	if bridge := hcpo.GetContextAwareBridge(); bridge != nil {
		if stepBridge, ok := bridge.(interface {
			ClearCurrentStepID()
		}); ok {
			stepBridge.ClearCurrentStepID()
		}
	}

	// Final save to ensure all completed steps are persisted
	// This is a safety measure to catch any steps that might have been missed
	if err := hcpo.saveStepProgress(ctx, progress); err != nil {
		hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to save final step progress: %v", err))
	} else {
		hcpo.GetLogger().Info(fmt.Sprintf("💾 Final progress save completed: %d/%d steps completed", len(progress.CompletedStepIndices), progress.TotalSteps))
	}

	hcpo.GetLogger().Info(fmt.Sprintf("✅ All steps execution completed"))
	return nil
}

func (hcpo *StepBasedWorkflowOrchestrator) navigateAfterScriptedStep(
	ctx context.Context,
	step *ScriptedPlanStep,
	breakdownSteps []PlanStepInterface,
	progress *StepProgress,
	i *int,
	startFromStep *int,
) (string, error) {
	if step == nil || strings.TrimSpace(step.NextStepID) == "" {
		return "none", nil
	}
	return hcpo.navigateToNextStepID(ctx, step.GetID(), step.NextStepID, breakdownSteps, progress, i, startFromStep, maxLLMJumpRepeats)
}
