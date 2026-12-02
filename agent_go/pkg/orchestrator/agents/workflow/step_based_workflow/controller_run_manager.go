package step_based_workflow

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowtypes"
)

// prepareCurrentRun allocates one run identity or continues a server-authorized
// existing run. Input labels never determine its folder.
func (hcpo *StepBasedWorkflowOrchestrator) prepareCurrentRun(ctx context.Context, workspacePath string) (string, error) {
	if opts := hcpo.GetExecutionOptions(); opts != nil && opts.WebhookInputFile != "" {
		if !IsPermanentRunFolder(opts.SelectedRunFolder) {
			return "", fmt.Errorf("invalid webhook run folder")
		}
		return opts.SelectedRunFolder, hcpo.createRunFolderStructure(ctx, filepath.Join(workspacePath, "runs", opts.SelectedRunFolder))
	}
	if opts := hcpo.GetExecutionOptions(); opts != nil && (opts.RunKind == "schedule" || opts.RunKind == "slack") {
		if !IsPermanentRunFolder(opts.SelectedRunFolder) || opts.ScheduleRunID == "" || opts.ScheduleID == "" {
			return "", fmt.Errorf("invalid scheduled run binding")
		}
		return opts.SelectedRunFolder, hcpo.createRunFolderStructure(ctx, filepath.Join(workspacePath, "runs", opts.SelectedRunFolder))
	}
	opts := hcpo.GetExecutionOptions()
	folder := ""
	if opts != nil {
		folder = opts.SelectedRunFolder
	}
	if folder == "" || folder == currentWorkflowRunFolder || (opts != nil && !opts.RunFolderAllocated && opts.ResumeFromStep <= 0) {
		folder = "run-" + workflowExecutionIDToken()
	}
	if err := ValidateWorkflowRunFolder(folder); err != nil {
		return "", err
	}
	if opts != nil && opts.ResumeFromStep > 0 {
		if !opts.AllowRunContinuation {
			return "", fmt.Errorf("only a Builder can continue an existing run; start a new run instead")
		}
		if _, err := hcpo.readExistingRunInputs(ctx, folder); err != nil {
			return "", err
		}
	}
	if opts != nil {
		opts.SelectedRunFolder = folder
	}
	return folder, hcpo.createRunFolderStructure(ctx, filepath.Join(workspacePath, "runs", folder))
}

// listRunFolders lists existing run folder names
func (hcpo *StepBasedWorkflowOrchestrator) listRunFolders(ctx context.Context, runsPath string) ([]string, error) {
	// Use BaseOrchestrator's ListWorkspaceDirectories function
	return hcpo.BaseOrchestrator.ListWorkspaceDirectories(ctx, runsPath)
}

// createRunFolderStructure creates the basic structure for a run folder.
// Creates folders via Workspace API only (ensures consistency with workspace listings).
//
// The runPath can be in any format - it will be normalized by createFolderViaAPI.
// Typically runPath is already relative to workspace-docs root (e.g., "Workflow/ICICI.../runs/...").
//
// NOTE: Do NOT use os.MkdirAll here - see controller_execution.go for explanation.
func (hcpo *StepBasedWorkflowOrchestrator) createRunFolderStructure(ctx context.Context, runPath string) error {
	if runPath == "" {
		return fmt.Errorf("invalid run path: empty")
	}

	// Create run folder via Workspace API - normalization happens inside
	if err := createFolderViaAPI(ctx, runPath); err != nil {
		return fmt.Errorf("failed to create run folder: %w", err)
	}

	// Builder-triggered single-step runs expect the same baseline execution tree as full
	// workflow runs. Create execution/ and execution/Downloads/ eagerly so browser-based
	// steps can inspect or move downloads before any step-specific folder is created.
	executionPath := filepath.Join(runPath, "execution")
	if err := createFolderViaAPI(ctx, executionPath); err != nil {
		hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to create execution folder via API: %v (continuing)", err))
	} else {
		hcpo.GetLogger().Info(fmt.Sprintf("✅ Created execution folder: %s", executionPath))
	}

	downloadsPath := filepath.Join(executionPath, "Downloads")
	if err := createFolderViaAPI(ctx, downloadsPath); err != nil {
		hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to create execution Downloads folder via API: %v (continuing)", err))
	} else {
		hcpo.GetLogger().Info(fmt.Sprintf("✅ Created execution Downloads folder: %s", downloadsPath))
	}

	// Create knowledgebase folder at workspace root (shared across all runs) - only if enabled
	if hcpo.UseKnowledgebase() {
		workspacePath := hcpo.GetWorkspacePath()
		if err := createFolderViaAPI(ctx, KnowledgebaseFolderName, workspacePath); err != nil {
			hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to create knowledgebase folder via API: %v (continuing)", err))
			// Don't fail - knowledgebase folder will be created when first file is written
		} else {
			hcpo.GetLogger().Info(fmt.Sprintf("✅ Created knowledgebase folder: %s/%s", workspacePath, KnowledgebaseFolderName))
		}
		if err := createFolderViaAPI(ctx, filepath.Join(KnowledgebaseFolderName, KnowledgebaseContextFolderName), workspacePath); err != nil {
			hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to create knowledgebase context folder via API: %v (continuing)", err))
		}
		// Seed knowledgebase/notes/_index.json so the first agent read sees a valid registry.
		// Pre-existing files are left untouched. kbShape is retained for config compatibility
		// but runtime behavior is always notes-only (see workflowtypes.ResolveKBShape).
		kbShape := hcpo.KBShape()
		if err := InitKBGraphFiles(ctx, hcpo.BaseOrchestrator, workspacePath, kbShape); err != nil {
			hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to initialize KB files: %v (continuing)", err))
		} else {
			hcpo.GetLogger().Info(fmt.Sprintf("✅ Initialized KB files (shape=%s) in %s/%s/", workflowtypes.ResolveKBShape(kbShape), workspacePath, KnowledgebaseFolderName))
		}
	} else {
		hcpo.GetLogger().Info("⏭️ Skipping knowledgebase folder creation (disabled in preset)")
	}

	// Create db folder at workspace root (always enabled, no preset toggle).
	// Structured JSON data shared across all runs and groups. See DBFolderName in controller_execution.go.
	if hcpo.platformStoresEnabled() {
		workspacePath := hcpo.GetWorkspacePath()
		if err := createFolderViaAPI(ctx, DBFolderName, workspacePath); err != nil {
			hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to create db folder via API: %v (continuing)", err))
		} else {
			hcpo.GetLogger().Info(fmt.Sprintf("✅ Created db folder: %s/%s", workspacePath, DBFolderName))
		}
		if err := createFolderViaAPI(ctx, filepath.Join(DBFolderName, DBAssetsFolderName), workspacePath); err != nil {
			hcpo.GetLogger().Warn(fmt.Sprintf("⚠️ Failed to create db assets folder via API: %v (continuing)", err))
		}
	}

	hcpo.GetLogger().Info(fmt.Sprintf("✅ Created run folder structure: %s", runPath))
	return nil
}

