package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowtypes"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/browserrelay"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
)

// extensionBinding finds the project browser this call uses: the one named in the call, else the project's main one.
// The scope comes from the trusted chat or workflow session, never from the model.
func extensionBinding(ctx context.Context, name string) (*browserrelay.Binding, string, error) {
	user := common.SessionUserIDFromContext(ctx)
	if user == "" {
		return nil, "", nil
	}
	for _, key := range []interface{}{common.ChatSessionIDKey, common.WorkflowSessionIDKey} {
		id, _ := ctx.Value(key).(string)
		if scope := common.SandboxBrowserSession(id); scope != "" {
			main := browserrelay.Default.Lookup(user, scope)
			if main == nil || (main.Profile() != "work" && main.Profile() != "workflow") {
				continue
			}
			if strings.TrimSpace(name) == "" {
				return main, scope, nil
			}
			b, err := browserrelay.Default.LookupNamed(user, scope, name)
			return b, scope, err
		}
	}
	return nil, "", nil
}

func extensionCrewBrowsers(ctx context.Context) []browserrelay.CrewBrowser {
	user := common.SessionUserIDFromContext(ctx)
	if user == "" {
		return nil
	}
	for _, key := range []interface{}{common.ChatSessionIDKey, common.WorkflowSessionIDKey} {
		id, _ := ctx.Value(key).(string)
		if scope := common.SandboxBrowserSession(id); scope != "" {
			if list := browserrelay.Default.CrewBrowsers(user, scope); len(list) > 0 {
				return list
			}
		}
	}
	return nil
}

func browserExecuteOptions(ctx context.Context, agentSessionID, workflowSessionID string, timeout time.Duration) (*ExecuteOptions, *common.SessionShellConfig, error) {
	var folderGuard *FolderGuardConfig
	workingDir := "."

	// Look up per-session config (working dir + folder guard)
	var sessionCfg *common.SessionShellConfig
	if agentSessionID != "" {
		sessionCfg = common.GetSessionShellConfig(agentSessionID)
	}
	// Fallback: try workflow session if agent session didn't have config
	if sessionCfg == nil && workflowSessionID != "" && workflowSessionID != agentSessionID {
		sessionCfg = common.GetSessionShellConfig(workflowSessionID)
	}

	// Working directory priority: browser downloads path > session config > default
	if downloadsPath, ok := ctx.Value(common.BrowserDownloadsPathKey).(string); ok && downloadsPath != "" {
		workingDir = downloadsPath
	} else if sessionCfg != nil && sessionCfg.WorkingDir != "" {
		workingDir = sessionCfg.WorkingDir
	}

	// Folder guard priority: session config > context system 1 > context system 2
	if sessionCfg != nil && (sessionCfg.FolderGuardSet || len(sessionCfg.ReadPaths) > 0 || len(sessionCfg.WritePaths) > 0 ||
		len(sessionCfg.BlockedPaths) > 0 || len(sessionCfg.BlockedWritePaths) > 0) {
		readPaths := sessionCfg.WritePaths
		if len(sessionCfg.ReadPaths) > 0 {
			readPaths = common.DeduplicateStrings(append(sessionCfg.ReadPaths, sessionCfg.WritePaths...))
		}
		folderGuard = &FolderGuardConfig{
			Enabled:           true,
			WritePaths:        sessionCfg.WritePaths,
			ReadPaths:         readPaths,
			BlockedPaths:      sessionCfg.BlockedPaths,
			BlockedWritePaths: sessionCfg.BlockedWritePaths,
		}
	} else if allowedWrites, ok := ctx.Value(common.FolderGuardAllowedWriteFolderKey).([]string); ok {
		// Context System 1: chat/plan/prototype mode
		ctxReads, hasCtxReads := ctx.Value(common.FolderGuardReadPathsKey).([]string)
		readPaths := allowedWrites
		if hasCtxReads && len(ctxReads) > 0 {
			readPaths = common.DeduplicateStrings(append(ctxReads, allowedWrites...))
		}
		folderGuard = &FolderGuardConfig{
			Enabled:           true,
			WritePaths:        allowedWrites,
			ReadPaths:         readPaths,
			BlockedPaths:      browserContextGuardPaths(ctx, common.FolderGuardBlockedPathsKey),
			BlockedWritePaths: browserContextGuardPaths(ctx, common.FolderGuardBlockedWritePathsKey),
		}
	} else if ctxWrites, ok := ctx.Value(common.FolderGuardWritePathsKey).([]string); ok {
		// Context System 2: workflow orchestrator
		ctxReads, hasCtxReads := ctx.Value(common.FolderGuardReadPathsKey).([]string)
		readPaths := ctxWrites
		if hasCtxReads && len(ctxReads) > 0 {
			readPaths = common.DeduplicateStrings(append(ctxReads, ctxWrites...))
		}
		folderGuard = &FolderGuardConfig{
			Enabled:           true,
			WritePaths:        ctxWrites,
			ReadPaths:         readPaths,
			BlockedPaths:      browserContextGuardPaths(ctx, common.FolderGuardBlockedPathsKey),
			BlockedWritePaths: browserContextGuardPaths(ctx, common.FolderGuardBlockedWritePathsKey),
		}
	}
	if folderGuard != nil {
		usable := func(paths []string) []string {
			out := make([]string, 0, len(paths))
			for _, path := range paths {
				if workflowtypes.InternalAttachmentPath(path) {
					continue
				}
				if filepath.IsAbs(path) {
					if _, err := os.Stat(path); err != nil {
						continue
					}
				}
				out = append(out, path)
			}
			return out
		}
		folderGuard.WritePaths = usable(folderGuard.WritePaths)
		folderGuard.ReadPaths = usable(folderGuard.ReadPaths)
		if sessionCfg != nil && sessionCfg.BrowserScratchPath != "" {
			if info, err := os.Stat(sessionCfg.BrowserScratchPath); err == nil && info.IsDir() {
				folderGuard.WritePaths = append(folderGuard.WritePaths, sessionCfg.BrowserScratchPath)
				folderGuard.ReadPaths = append(folderGuard.ReadPaths, sessionCfg.BrowserScratchPath)
			}
		}
	}
	if folderGuard != nil && len(folderGuard.ReadPaths) == 0 && len(folderGuard.WritePaths) == 0 {
		return nil, nil, fmt.Errorf("ACCESS DENIED: agent_browser has no granted workspace paths")
	}
	// The personal Mac already makes Downloads available to owner coding chats.
	// Do not widen a restricted profile, workflow step or shared Run turn.
	if folderGuard != nil && sessionCfg != nil && !sessionCfg.WorkflowReadOnly && !sessionCfg.CrewAskReadOnly && !sessionCfg.CrewReader && !sessionCfg.ReadOnlyAccess && !sessionCfg.StrictAllowlist && strings.HasPrefix(sessionCfg.WorkingDir, "Crew/") {
		if downloads := common.LocalCaptureDownloadsPath(); downloads != "" {
			folderGuard.WritePaths = common.DeduplicateStrings(append(append([]string(nil), folderGuard.WritePaths...), downloads))
			folderGuard.ReadPaths = common.DeduplicateStrings(append(append([]string(nil), folderGuard.ReadPaths...), downloads))
		}
	}
	if folderGuard != nil {
		folderGuard.BrowserSession = common.SandboxBrowserSession(agentSessionID)
		if folderGuard.BrowserSession == "" && workflowSessionID != "" {
			folderGuard.BrowserSession = common.SandboxBrowserSession(workflowSessionID)
		}
	}

	return &ExecuteOptions{UserID: common.SessionUserIDFromContext(ctx), Timeout: timeout, FolderGuard: folderGuard, WorkingDirectory: workingDir}, sessionCfg, nil
}

func (e *Executor) handleExtensionBrowser(ctx context.Context, args map[string]interface{}, b *browserrelay.Binding, scope string) (string, error) {
	command, _ := args["command"].(string)
	command = strings.ToLower(strings.TrimSpace(command))
	if command == "status" {
		status := b.Status()
		result := map[string]interface{}{"browsers": browserrelay.Default.CrewBrowsers(common.SessionUserIDFromContext(ctx), scope), "browsers_note": "This project's browsers, the main one first. Each is a separate Chrome or Chrome profile, often signed in to a different account. Pass browser=<name> to use another one; without it the main one is used. connected and shared_tabs below describe the browser this call used.", "configured_mode": "extension", "effective_mode": "extension", "connected": status.Connected, "shared_tabs": status.Tabs, "project_shared_tabs": status.Tabs, "instruction": "Chrome extension selected. Create project tabs with open or tab new; manual sharing of existing tabs is optional. Call agent_browser with ordinary commands and no --cdp. tab lists only available shared tabs; each project chat owns its own tabs and references, while workflow steps and delegates retain their parent browser. project_shared_tabs counts the whole connection and may include another project chat's tabs. Reads, navigation and tab selection stay in the background; clicks and typing bring their own tab forward (and restore a minimized window) automatically. eval document.visibilityState shows whether the selected tab is visible; if input has no effect while it reads hidden, ask the person to bring Chrome forward. Set active=true only when the person should see a tab. Console/errors are scoped to the selected shared tab. Captures use default_capture_directory when provided; a filename without a folder goes there. Explicit project-relative paths stay in the granted workspace. /tmp is not an output destination. Video recording captures the selected shared tab as-is: record start <workspace-path.webm|.mp4> [url] [--fps 1-60], then record stop publishes that file. Stop before selecting or creating another tab; no microphone or desktop audio is recorded. Files/download transfer and teaching are unavailable. If disconnected, ask the user to reconnect Chrome; do not use another browser."}
		agent, _ := ctx.Value(common.ChatSessionIDKey).(string)
		workflow, _ := ctx.Value(common.WorkflowSessionIDKey).(string)
		owner := workflow
		if owner == "" {
			owner = agent
		}
		result["shared_tabs"] = b.ConversationTabs(owner)
		if alsoModes := e.alsoBrowserModes(); len(alsoModes) > 0 {
			result["also_modes"] = alsoModes
			result["also_modes_note"] = alsoModesUsageNote
			if e.allowsBrowserMode("cdp") && CDPEnabled() {
				cdpStatus := e.liveBrowserStatusForMode(ctx, "cdp")
				result["cdp_supported"] = true
				if len(cdpStatus.ConfiguredCDPPorts) > 0 {
					result["configured_cdp_ports"] = cdpStatus.ConfiguredCDPPorts
				}
				if len(cdpStatus.CDPBrowsers) > 0 {
					result["cdp_browsers"] = cdpStatus.CDPBrowsers
				}
				if len(cdpStatus.ReachableCDPPorts) > 0 {
					result["reachable_cdp_ports"] = cdpStatus.ReachableCDPPorts
				}
				if len(cdpStatus.AuthorizedEndpoints) > 0 {
					result["authorized_endpoints"] = cdpStatus.AuthorizedEndpoints
				}
				if len(cdpStatus.CheckErrors) > 0 {
					result["check_errors"] = cdpStatus.CheckErrors
				}
			}
			if e.allowsBrowserMode("headless") && ManagedEnabled() {
				result["headless_available"] = true
			}
		}

		if opts, _, err := browserExecuteOptions(ctx, agent, workflow, time.Second); err == nil && opts.FolderGuard != nil {
			result["screenshot_write_paths"] = opts.FolderGuard.WritePaths
			result["working_directory"] = opts.WorkingDirectory
			result["screenshot_folders_note"] = "Current project and attached work folders only; missing and platform-internal attachments are ignored. The session temporary folder lasts for this turn."
			if cfg := common.GetSessionShellConfig(agent); cfg != nil {
				result["session_temporary_folder"] = cfg.BrowserScratchPath
			}
			result["default_capture_directory"] = captureDownloadsForOptions(opts)
		}
		data, _ := json.Marshal(result)
		return string(data), nil
	}
	if isBrowserDocumentationCommand(command) {
		// Installed CLI documentation does not use the relay or a browser tab.
		// Keep this available with zero tabs or an offline selected extension.
		values := stringArgs(args["args"])
		valid := len(values) == 1 && values[0] == "list"
		if (len(values) == 2 || len(values) == 3 && values[2] == "--full") && values[0] == "get" {
			name := values[1]
			valid = name != ""
			for _, ch := range name {
				if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_') {
					valid = false
				}
			}
			valid = valid && !strings.HasPrefix(name, "-")
		}
		if !valid {
			return "", fmt.Errorf("CHROME_EXTENSION_DOCUMENTATION: use skills list or skills get <name> [--full]; connection and launch options are backend-owned")
		}
		agent, _ := ctx.Value(common.ChatSessionIDKey).(string)
		workflow, _ := ctx.Value(common.WorkflowSessionIDKey).(string)
		opts, _, err := browserExecuteOptions(ctx, agent, workflow, getTimeoutForCommand(command))
		if err != nil {
			return "", err
		}
		cli := append([]string{"skills"}, values...)
		output, err := e.Client.ExecuteCommand(ctx, append(cli, "--json"), opts)
		if err != nil {
			return "", err
		}
		return formatAgentBrowserSkillsOutput(output), nil
	}
	allowed := map[string]bool{"open": true, "navigate": true, "snapshot": true, "click": true, "dblclick": true, "fill": true, "type": true, "press": true, "keydown": true, "keyup": true, "hover": true, "scroll": true, "scrollintoview": true, "select": true, "check": true, "uncheck": true, "get": true, "find": true, "wait": true, "tab": true, "back": true, "forward": true, "reload": true, "screenshot": true, "record": true, "console": true, "errors": true, "eval": true}
	if !allowed[command] {
		return "", fmt.Errorf("CHROME_EXTENSION_UNSUPPORTED: %s is unavailable through the extension", command)
	}
	values := stringArgs(args["args"])
	for _, arg := range values {
		for _, flag := range []string{"--cdp", "--session", "--profile", "--provider", "--executable-path", "--extension", "--auto-connect", "--connect", "--engine", "--args", "--proxy", "--headers", "--state", "--user-data-dir", "--socket-dir", "--config", "--namespace", "--init-script", "--enable", "--restore", "--restore-save", "--restore-check-url", "--restore-check-text", "--restore-check-fn", "--session-name", "--download-path", "--screenshot-dir", "--ca-cert", "--action-policy", "--allowed-domains", "--debug", "--verbose", "-v", "-p"} {
			if arg == flag || strings.HasPrefix(arg, flag+"=") || (flag == "-p" && strings.HasPrefix(arg, "-p")) {
				return "", fmt.Errorf("CHROME_EXTENSION_ENDPOINT: connection and launch options are backend-owned")
			}
		}
	}
	agent, _ := ctx.Value(common.ChatSessionIDKey).(string)
	workflow, _ := ctx.Value(common.WorkflowSessionIDKey).(string)
	owner := workflow
	if owner == "" {
		owner = agent
	}
	if owner == "" {
		return "", fmt.Errorf("CHROME_EXTENSION_ACCESS: a trusted chat identity is required")
	}
	active, _ := args["active"].(bool)
	client, release, err := b.AcquireClient(ctx, owner, active)
	if err != nil {
		return "", err
	}
	defer release()
	endpoint := client.Endpoint()
	opts, _, err := browserExecuteOptions(ctx, agent, workflow, getTimeoutForCommand(command))
	if err != nil {
		return "", err
	}
	if opts.FolderGuard != nil {
		opts.FolderGuard.BrowserSession = client.Session()
		opts.FolderGuard.BrowserTransport = "extension"
	}
	tab, values, err := extensionCaptureArguments(command, values, captureDownloadsForOptions(opts))
	if err != nil {
		return "", err
	}
	recordKey := browserArtifactLeaseKey(owner, client.Session(), "record")
	recording, isRecording := getBrowserArtifactLease(recordKey)
	if command == "record" {
		if err := validateExtensionRecording(values, isRecording); err != nil {
			return "", err
		}
		values = withDefaultRecordingFPS(values)
	}
	if isRecording && command == "tab" && !isTabListRequest(values) {
		return "", fmt.Errorf("RECORDING_CONTEXT_ACTIVE: stop recording before selecting, creating or closing a tab")
	}
	if command == "record" && len(values) == 1 && values[0] == "stop" {
		// Stopping belongs to the recording lease, not the current page. A closed
		// target must still let the encoder finish and release its state.
		return e.executeExtensionCommand(ctx, b, client, opts, owner, endpoint, command, values, "", nil)
	}
	createdFirstTab := false
	firstTabLabel := ""
	if client.Status().Tabs == 0 {
		if tab != "" {
			return "", missingExtensionTabReference(tab, nil)
		}
		if command == "tab" && (len(values) == 0 || (len(values) == 1 && values[0] == "list")) {
			return `{"success":true,"data":{"tabs":[]}}`, nil
		}
		createsTab := command == "open" || command == "navigate" || (command == "tab" && len(values) > 0 && values[0] == "new")
		if !createsTab {
			return "", fmt.Errorf("CHROME_EXTENSION_NO_TABS: create a project tab with tab new or open; sharing an existing tab is optional")
		}
		targetURL := "about:blank"
		hasURL := false
		if command == "tab" {
			for i := 1; i < len(values); i++ {
				if values[i] == "--label" && i+1 < len(values) {
					i++
					firstTabLabel = strings.TrimSpace(values[i])
					if firstTabLabel == "" {
						return "", fmt.Errorf("--label requires a non-empty value")
					}
					continue
				}
				if strings.HasPrefix(values[i], "-") || hasURL {
					return "", fmt.Errorf("tab new accepts one URL and an optional --label")
				}
				targetURL = values[i]
				hasURL = true
			}
		}
		parsed, parseErr := url.Parse(targetURL)
		if parseErr != nil || (targetURL != "about:blank" && (parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.Host == "")) {
			return "", fmt.Errorf("Only HTTP(S) pages and about:blank are supported")
		}
		createCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		bootstrapURL := targetURL
		if firstTabLabel != "" {
			bootstrapURL = "about:blank"
		}
		bootstrapTarget, createErr := client.CreateTarget(createCtx, bootstrapURL)
		cancel()
		if createErr != nil {
			return "", fmt.Errorf("Create project browser tab: %w", createErr)
		}
		createdFirstTab = command == "tab" && firstTabLabel == ""
		if firstTabLabel != "" {
			// Native CLI labels are written by tab new. Give it a temporary bootstrap
			// target, then let the ordinary new command create the labeled project tab.
			defer func() {
				closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = client.CloseTarget(closeCtx, bootstrapTarget)
			}()
		}
	}
	// Let a fresh CLI attach to an explicitly shared tab before making its
	// binding strict. Once pinned, a closed tab must fail instead of selecting
	// another shared tab while retaining stale element references.
	listed, bootstrapErr := e.Client.ExecuteCommand(ctx, []string{"--session", client.Session(), "tab", "--cdp", endpoint, "--json"}, opts)
	if bootstrapErr != nil {
		return "", fmt.Errorf("Chrome connection failed: %s", strings.ReplaceAll(bootstrapErr.Error(), endpoint, "[private Chrome connection]"))
	}
	tabs, listErr := parseCDPTabs(listed)
	if listErr != nil {
		return "", fmt.Errorf("Chrome tab list could not be verified")
	}
	requestedTab := tab
	if command == "tab" && len(values) == 1 && values[0] != "list" && values[0] != "new" && values[0] != "close" {
		requestedTab = values[0]
	}
	if requestedTab != "" {
		found := false
		for _, current := range tabs {
			if current.TabID == requestedTab || current.TargetID == requestedTab || current.Label == requestedTab {
				found = true
				break
			}
		}
		if !found {
			return "", missingExtensionTabReference(requestedTab, tabs)
		}
	}
	var selected cdpTabInfo
	for _, current := range tabs {
		if current.Active {
			selected = current
		}
	}
	if createdFirstTab {
		output, marshalErr := json.Marshal(map[string]interface{}{"success": true, "data": selected})
		return string(output), marshalErr
	}
	if isRecording {
		if selected.TargetID != recording.TargetID {
			return "", fmt.Errorf("RECORDING_TARGET_LOST: the recorded shared tab is no longer selected; stop/discard this take before continuing")
		}
		if tab != "" && tab != selected.TabID && tab != selected.TargetID && tab != selected.Label {
			return "", fmt.Errorf("RECORDING_CONTEXT_ACTIVE: stop recording before using another tab")
		}
	}
	// Each chat's relay client only exposes its own tabs, so agent-browser sees
	// a single tab and refuses "tab close" with "Cannot close the last tab"
	// even when Chrome has other tabs open. Close that last tab through the
	// scoped relay target command instead (#5448).
	if command == "tab" && len(values) >= 1 && values[0] == "close" && len(tabs) == 1 && len(values) <= 2 {
		target := tabs[0]
		if len(values) == 2 {
			ref := strings.TrimSpace(values[1])
			if ref != "" && ref != "0" && target.TabID != ref && target.TargetID != ref && target.Label != ref {
				return "", missingExtensionTabReference(ref, tabs)
			}
		}
		if target.TargetID != "" {
			closeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			closeErr := client.CloseTarget(closeCtx, target.TargetID)
			cancel()
			if closeErr != nil {
				return "", fmt.Errorf("Close project browser tab: %w", closeErr)
			}
			data := map[string]interface{}{
				"closed":    true,
				"tabId":     target.TabID,
				"targetId":  target.TargetID,
				"remaining": 0,
			}
			if target.Label != "" {
				data["label"] = target.Label
			}
			output, marshalErr := json.Marshal(map[string]interface{}{"success": true, "data": data})
			return string(output), marshalErr
		}
	}
	if tab != "" && command != "tab" && selected.TabID != tab && selected.Label != tab && selected.TargetID != tab {
		if _, err = e.Client.ExecuteCommand(ctx, []string{"--session", client.Session(), "tab", tab, "--cdp", endpoint, "--json"}, opts); err != nil {
			return "", fmt.Errorf("Chrome tab selection failed: %s", strings.ReplaceAll(err.Error(), endpoint, "[private Chrome connection]"))
		}
		selected = cdpTabInfo{}
		for _, current := range tabs {
			if current.TabID == tab || current.Label == tab || current.TargetID == tab {
				selected = current
				break
			}
		}
	}
	if command == "console" || command == "errors" {
		if selected.TargetID == "" {
			return "", fmt.Errorf("Select a shared tab before reading browser diagnostics")
		}
		clear := len(values) == 1 && values[0] == "--clear"
		if len(values) > 0 && !clear {
			return "", fmt.Errorf("Browser diagnostics accept only an optional --clear")
		}
		data, err := b.Diagnostics(selected.TargetID, command, clear)
		if err != nil {
			return "", err
		}
		data["tabId"] = selected.TabID
		output, err := json.Marshal(map[string]interface{}{"success": true, "data": data})
		return string(output), err
	}
	return e.executeExtensionCommand(ctx, b, client, opts, owner, endpoint, command, values, selected.TargetID, sessionSecretsForBrowser(agent, workflow))
}

func (e *Executor) executeExtensionCommand(ctx context.Context, b *browserrelay.Binding, client *browserrelay.Client, opts *ExecuteOptions, owner, endpoint, command string, values []string, targetID string, secrets map[string]string) (string, error) {
	values = normalizeAgentBrowserCommandArgs(command, values)
	secretPlan, secretErr := prepareBrowserSecretArgs(command, values, secrets)
	if secretErr != nil {
		return "", secretErr
	}
	commandOpts := opts
	if secretPlan != nil {
		values = secretPlan.RewrittenArgs
		commandOpts = applyBrowserSecretPlan(opts, secretPlan)
	}
	if (command == "screenshot" || command == "record") && (commandOpts.FolderGuard == nil || !commandOpts.FolderGuard.Enabled) {
		return "", fmt.Errorf("Screenshot and recording files require a workspace folder guard")
	}
	var artifactPlan *browserArtifactPlan
	if commandOpts.FolderGuard != nil && commandOpts.FolderGuard.Enabled {
		plan, err := prepareBrowserArtifact(command, values, owner, client.Session(), client.Session())
		if err != nil {
			return "", err
		}
		if (command == "screenshot" || command == "record") && plan == nil {
			return "", fmt.Errorf("Screenshot/recording requires an explicit authorized workspace output path or active recording lease")
		}
		if plan != nil {
			artifactPlan = plan
			if command == "screenshot" {
				defer os.Remove(plan.StagedPath)
			}
			values = plan.RewrittenArgs
			commandOpts.ArtifactTransfer = plan.Transfer
			if command == "record" && plan.FinalizeOnCall {
				// Finish the encoder first; interrupted takes must never be
				// published just because the CLI reports a graceful stop.
				transfer := *plan.Transfer
				transfer.Finalize = false
				commandOpts.ArtifactTransfer = &transfer
			}
		}
	}
	cli := []string{"--session", client.Session(), command}
	cli = append(cli, values...)
	cli = append(cli, "--cdp", endpoint, "--pin-tab", "--json")
	recordingEpoch := client.RecordingEpoch()
	var output string
	var err error
	var streamEnabledByRecording bool
	if command == "record" {
		output, streamEnabledByRecording, err = e.executeExtensionRecording(ctx, client, commandOpts, artifactPlan, values, endpoint, owner, targetID)
	} else {
		output, err = e.Client.ExecuteCommand(ctx, cli, commandOpts)
	}
	// Never expose the private relay capability through CLI diagnostics.
	output = strings.ReplaceAll(rewriteBrowserArtifactOutput(output, artifactPlan), endpoint, "[private Chrome connection]")
	if secretPlan != nil {
		output = redactBrowserText(output, secretPlan.RedactValues)
	}
	if err != nil {
		if secretPlan != nil {
			err = redactBrowserError(err, secretPlan.RedactValues)
		}
		if artifactPlan != nil && artifactPlan.DeleteLeaseOnSuccess && strings.Contains(err.Error(), "command exited with code") {
			// The CLI completed stop and cleared its state even when a take failed.
			// Do not publish failed footage or block later automation on that lease.
			deleteBrowserArtifactLease(artifactPlan.LeaseKey)
			_ = os.Remove(artifactPlan.StagedPath)
		}
		if artifactPlan != nil && artifactPlan.CleanupOnError {
			_ = os.Remove(artifactPlan.StagedPath)
		}
		return output, fmt.Errorf("Chrome extension command failed: %s", strings.ReplaceAll(err.Error(), endpoint, "[private Chrome connection]"))
	}
	if artifactPlan != nil {
		if artifactPlan.StoreLeaseOnSuccess {
			setBrowserArtifactLease(artifactPlan.LeaseKey, browserArtifactLease{Transfer: artifactPlan.Transfer, RequestedPath: artifactPlan.RequestedPath, TargetID: targetID, RecordingEpoch: recordingEpoch, StreamEnabledByRecording: streamEnabledByRecording})
		}
		if artifactPlan.DeleteLeaseOnSuccess {
			lease, _ := getBrowserArtifactLease(artifactPlan.LeaseKey)
			if lease.RecordingEpoch != client.RecordingEpoch() {
				deleteBrowserArtifactLease(artifactPlan.LeaseKey)
				_ = os.Remove(artifactPlan.StagedPath)
				return "", fmt.Errorf("RECORDING_INTERRUPTED: the shared tab lost its debugger; the take was stopped and not published. Start a fresh recording")
			}
			if err := e.Client.FinalizeArtifact(ctx, artifactPlan.Transfer, commandOpts); err != nil {
				return "", err
			}
			deleteBrowserArtifactLease(artifactPlan.LeaseKey)
			_ = os.Remove(artifactPlan.StagedPath)
		}
	}
	return output, nil
}

func extensionCaptureArguments(command string, values []string, downloads string) (string, []string, error) {
	values = stripRedundantTabCommandArg(command, values)
	tab, values, err := extractInlineCDPTab(values)
	if err != nil {
		return "", nil, err
	}
	return tab, captureArgsWithDefaultDirectory(command, values, downloads), nil
}

// The list was obtained through this conversation's private relay client, not
// from all tabs in Chrome. Never recover by URL/title or retry an action on a
// different tab: missing CLI aliases are not proof that a real tab was closed.
func missingExtensionTabReference(tab string, tabs []cdpTabInfo) error {
	available := make([]map[string]string, 0, len(tabs))
	for _, current := range tabs {
		available = append(available, map[string]string{"tabId": current.TabID, "targetId": current.TargetID})
	}
	data, _ := json.Marshal(available)
	return fmt.Errorf("CHROME_TAB_REFERENCE_NOT_FOUND: tab reference %q is not available in this chat's current browser connection. This does not prove the Chrome tab was closed. Current tabs for this chat: %s. Run browser tab list, then use an explicitly listed tab reference; do not open a duplicate or select by URL/title", tab, data)
}
