package step_based_workflow

import (
	"encoding/json"
	"fmt"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowkb"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowtypes"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
)

type workflowFolderAccessManifest struct {
	FolderAccess         []workflowtypes.WorkflowFolderGrant         `json:"folder_access"`
	FolderAccessRequests []workflowtypes.WorkflowFolderAccessRequest `json:"folder_access_requests"`
}

// workflowFolderAccess resolves the host-local grants saved in workflow.json.
// Missing host paths are skipped rather than making a restored workflow
// unloadable; the Builder UI reports those grants as unavailable.
func workflowFolderAccess(workspacePath string) []workflowtypes.WorkflowFolderGrant {
	manifestPath, err := fsutil.WorkspacePath(GetPromptDocsRoot(), filepath.ToSlash(filepath.Join(strings.TrimSpace(workspacePath), "workflow.json")))
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil
	}
	var manifest workflowFolderAccessManifest
	if json.Unmarshal(raw, &manifest) != nil {
		return nil
	}
	resolved := make([]workflowtypes.WorkflowFolderGrant, 0, len(manifest.FolderAccess))
	for _, grant := range manifest.FolderAccess {
		path := filepath.Clean(strings.TrimSpace(grant.Path))
		if !filepath.IsAbs(path) || path == filepath.VolumeName(path)+string(filepath.Separator) {
			continue
		}
		canonical, err := filepath.EvalSymlinks(path)
		if err != nil {
			continue
		}
		info, err := os.Stat(canonical)
		if err != nil || !info.IsDir() {
			continue
		}
		grant.Path = filepath.Clean(canonical)
		resolved = append(resolved, grant)
	}
	return resolved
}

// liveCrewAttachmentGrants returns the workflow's crew attachments that pass
// validation against the live manifest right now. Detached aliases vanish
// with the manifest read; retargeted paths and deleted crews fail closed
// here, so neither the folder guard nor the session env ever grants them.
func liveCrewAttachmentGrants(workspacePath string) []workflowtypes.CrewAttachment {
	docsRoot := GetPromptDocsRoot()
	attachments, found := workflowtypes.ReadCrewAttachments(docsRoot, workspacePath)
	if !found {
		return nil
	}
	live := make([]workflowtypes.CrewAttachment, 0, len(attachments))
	for _, attachment := range attachments {
		if err := workflowtypes.ValidateCrewAttachmentRoot(attachment, docsRoot); err != nil {
			continue
		}
		live = append(live, attachment)
	}
	return live
}

func appendWorkflowFolderAccess(workspacePath string, readPaths, writePaths []string, kbRead ...bool) ([]string, []string, []string, map[string]string) {
	env := map[string]string{}
	readOnlyPaths := []string{}
	grantRead, grantWrite, grantReadOnly, grantEnv := workflowtypes.ResolveFolderGrants(workflowFolderAccess(workspacePath), "WORKFLOW_FOLDER_")
	readPaths = append(readPaths, grantRead...)
	writePaths = append(writePaths, grantWrite...)
	readOnlyPaths = append(readOnlyPaths, grantReadOnly...)
	for key, path := range grantEnv {
		env[key] = path
	}
	live := liveCrewAttachmentGrants(workspacePath)
	for _, attachment := range live {
		root := workflowtypes.CanonicalCrewAttachmentRoot(attachment.CrewWorkspacePath)
		readPaths = append(readPaths, root)
		readOnlyPaths = append(readOnlyPaths, root)
	}
	for key, path := range workflowtypes.CrewAttachmentEnvKeys(live) {
		env[key] = path
	}
	enabled := (len(kbRead) == 0 || kbRead[0]) && workspacePlatformStoresEnabled(workspacePath)
	env["WORKFLOW_KB_ACCESS"] = "none"
	if enabled {
		env["WORKFLOW_KB_ACCESS"] = "read"
		if sources, err := workflowkb.Resolve(GetPromptDocsRoot(), workspacePath, nil); err == nil {
			for _, source := range sources {
				if source.Available {
					readPaths = append(readPaths, source.Path)
					readOnlyPaths = append(readOnlyPaths, source.Path)
					env["WORKFLOW_KB_"+strings.ToUpper(source.Alias)] = source.Path
				}
			}
		}
	}
	return common.DeduplicateStrings(readPaths), common.DeduplicateStrings(writePaths), common.DeduplicateStrings(readOnlyPaths), env
}

func configureWorkflowFolderAccessSession(sessionID, workspacePath string, readOnlyPaths []string, env map[string]string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	existing := common.GetSessionShellConfig(sessionID)
	if existing == nil {
		return
	}
	grants := workflowFolderAccess(workspacePath)
	readRoots := make([]string, 0, len(grants))
	writeRoots := make([]string, 0, len(grants))
	for _, grant := range grants {
		readRoots = append(readRoots, grant.Path)
		if grant.CanWrite() {
			writeRoots = append(writeRoots, grant.Path)
		}
	}
	for key, path := range env {
		if strings.HasPrefix(key, "WORKFLOW_KB_") && key != "WORKFLOW_KB_ACCESS" {
			readRoots = append(readRoots, path)
			readOnlyPaths = append(readOnlyPaths, path)
		}
		// Crew roots are read-only: they re-enter ReadPaths here while
		// readOnlyPaths (already carrying them from the guard builder)
		// keeps them in BlockedWritePaths. Without this, a refresh
		// would strip live crew roots from ReadPaths while revoking
		// detached ones, breaking shell reads through the alias.
		if strings.HasPrefix(key, "WORKFLOW_CREW_") {
			readRoots = append(readRoots, path)
		}
	}
	common.ApplySessionWorkflowFolderAccess(sessionID, workspacePath, readRoots, writeRoots, readOnlyPaths, env)
}

// RefreshWorkflowFolderAccessSession reapplies the durable folder grants from
// workflow.json to a live shell session. Workflow-phase setup rebuilds the
// base folder guard when a chat is restored, so this must run after that reset;
// otherwise an approved attachment remains visible in config while shell calls
// still use the smaller pre-attachment allow-list.
func RefreshWorkflowFolderAccessSession(sessionID, workspacePath string) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(workspacePath) == "" {
		return
	}
	cfg := common.GetSessionShellConfig(sessionID)
	enabled := cfg == nil || cfg.Env["WORKFLOW_KB_ACCESS"] != "none"
	_, _, readOnlyPaths, env := appendWorkflowFolderAccess(workspacePath, nil, nil, enabled)
	configureWorkflowFolderAccessSession(sessionID, workspacePath, readOnlyPaths, env)
}

func workflowFolderAccessPrompt(workspacePath string) string {
	grants := workflowFolderAccess(workspacePath)
	if len(grants) == 0 {
		return ""
	}
	sort.Slice(grants, func(i, j int) bool { return grants[i].Alias < grants[j].Alias })
	var lines []string
	lines = append(lines, "## Attached folders", "These owner-approved host folders are available through the shell. Use the environment variable, not a hand-copied absolute path. For a read-write grant, `diff_patch_workspace_file` accepts `linked://<alias>/<relative-path>`:")
	for _, grant := range grants {
		lines = append(lines, fmt.Sprintf("- `%s` — `%s` (%s)", grant.Alias, "WORKFLOW_FOLDER_"+workflowtypes.FolderAliasEnvKey(grant.Alias), grant.Access))
	}
	return strings.Join(lines, "\n")
}

func init() {
	common.SessionKnowledgebaseBlockedPaths = func(workspace string) []string {
		kind, root := common.ClassifySessionWorkspace("", workspace)
		if kind == common.SessionWorkspaceUnknown {
			return nil
		}
		if kind == common.SessionWorkspaceCrewProject {
			ref := workspaceref.MustParse(workspace)
			if ref.HasOwner() {
				root = workspaceref.MustParse(root).PhysicalKeepOwner(ref.Owner())
			}
		}
		return workflowkb.LegacyKnowledgeBlocks(GetPromptDocsRoot(), root)
	}
	common.SessionWorkflowCapabilityResolver = func(workspace string, kbRead bool) ([]string, []string, []string, map[string]string) {
		return appendWorkflowFolderAccess(workspace, nil, nil, kbRead)
	}
}

// writableExternalKBNotesPaths resolves this workflow's attached
// knowledgebase_sources and returns the notes/ folder of every "write"
// source that actually resolved (audience-readable AND explicitly named in
// the source's allowed_kb_writers). Mirrors the local
// "<knowledgebase>/notes" write grant, just pointed at a resolved external
// workflow's knowledgebase instead of this workflow's own. Used by all three
// folder-guard builders (setupExecutionFolderGuard,
// setupAgentFolderGuard, setupOrchestratorFolderGuard) so a step's
// existing kbAccessAllowsWrite gate also covers external write sources.
func writableExternalKBNotesPaths(workspace string) []string {
	sources, err := workflowkb.Resolve(GetPromptDocsRoot(), workspace, nil)
	if err != nil {
		return nil
	}
	var paths []string
	for _, source := range sources {
		if source.Available && source.Access == "write" {
			paths = append(paths, filepath.Join(source.Path, "notes"))
		}
	}
	return paths
}

// stepKnowledgebaseSourcesPrompt is the step's view of attached knowledge bases: how to read them, without
// the Builder's attach/detach process. A shared Brain is already described by the step's KB guidance block.
func stepKnowledgebaseSourcesPrompt(workspace string) string {
	if shared, _ := workflowkb.SharedConfig(GetPromptDocsRoot(), workspace); shared {
		return ""
	}
	return knowledgebaseSourcesList(workspace, "These are the granted shared knowledge sources. Use the task's named sources; open workflow-knowledgebase for topic reads and contributions.")
}

func knowledgebaseSourcesList(workspace, intro string) string {
	sources, err := workflowkb.Resolve(GetPromptDocsRoot(), workspace, nil)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		return "Shared knowledge sources unavailable: " + err.Error()
	}
	lines := []string{"## Attached knowledge bases", intro}
	if len(sources) == 0 {
		lines = append(lines, "No other workflow knowledge bases attached.")
	}
	for _, source := range sources {
		if source.Available {
			mode := "read-only"
			if source.Access == "write" {
				mode = "read-write (notes/ only)"
			}
			lines = append(lines, fmt.Sprintf("- %s (%s, %s): $WORKFLOW_KB_%s — %s; notes/_index.json", source.Alias, source.Label, source.WorkflowID, strings.ToUpper(source.Alias), mode))
		} else {
			lines = append(lines, fmt.Sprintf("- %s: unavailable — %s", source.Alias, source.Reason))
		}
	}
	return strings.Join(lines, "\n")
}

func sharedStepKBGuidance(workspace, access, contribution, notes string) string {
	if shared, prompt := workflowkb.StepContext(GetPromptDocsRoot(), workspace); shared {
		return prompt + "\nStep access: " + access + ". Contribution instruction: " + contribution
	}
	return BuildStepKBGuidanceWithTarget(access, contribution, notes)
}

func applySharedKBPrompt(workspace string, vars map[string]string) map[string]string {
	if shared, _ := workflowkb.SharedConfig(GetPromptDocsRoot(), workspace); shared {
		access := vars["KbAccess"]
		vars["KnowledgebasePath"] = ""
		if access != "none" {
			vars["KBGuidanceBlock"] = sharedStepKBGuidance(workspace, access, vars["KnowledgebaseContribution"], "")
			vars["KbAccess"] = "shared"
			vars["KbAccessLabel"] = access + " via MCP"
		} else {
			vars["KBGuidanceBlock"] = ""
		}
	}
	return vars
}
