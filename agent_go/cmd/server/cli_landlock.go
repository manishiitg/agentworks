package server

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/noderuntime"
	agent "github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentwrapper"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/clisecurity"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/security"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// cliHostOS is the platform the agent server runs on (a variable for tests).
var cliHostOS = runtime.GOOS

// Only the personal local Windows app may run without confinement (PLAT-856-508).
func cliPersonalWindows() bool {
	return cliHostOS == "windows" && IsLocalMode() && !IsMultiUserMode()
}

// cliPersonalMac retains the existing single-user Mac Seatbelt policy.
func cliPersonalMac() bool {
	return cliHostOS == "darwin" && !IsMultiUserMode()
}

// cliPersonalLinux reports a single-user local installation on Linux (such as a
// personal Linux desktop or a user's own SSH machine). Coding CLIs still run
// confined under Landlock (never unconfined), while absolute host folder grants
// (an existing project root_path and attached folders) are preserved. Server
// and multi-user Linux deployments keep dropping host grants.
func cliPersonalLinux() bool {
	return cliHostOS == "linux" && IsLocalMode() && !IsMultiUserMode()
}

// localDesktopImportAllowed gates reading the local person's own CLI configs,
// native skills, and local chat history on a single-user desktop install
// (macOS, Linux, or Windows). Seatbelt remains gated by cliPersonalMac();
// personal Linux keeps Landlock confinement with host folder grants via
// cliPersonalLinux().
func localDesktopImportAllowed() bool {
	return IsLocalMode() && !IsMultiUserMode() && (cliHostOS == "darwin" || cliHostOS == "linux" || cliHostOS == "windows")
}

// failClosedToBridgeOnly takes a chat's native tools away when its CLI cannot
// be confined. The chat keeps working through the bridge tools, where the
// folder guard checks every action; it never runs unconfined.
func failClosedToBridgeOnly(llmAgent *agent.LLMAgentWrapper, sessionID, why string) {
	if changed, err := llmAgent.RestrictCodingAgentToolsToMCPOnly(); err != nil {
		log.Printf("[CLI_LANDLOCK] SECURITY session %s: %s, and native tools could not be turned off: %v", sessionID, why, err)
	} else if changed {
		log.Printf("[CLI_LANDLOCK] SECURITY session %s: %s; native tools are OFF for this chat (bridge tools only)", sessionID, why)
	}
}

// applyCLILandlock decides how a chat's coding CLI runs. On a person's own Mac
// it gets Full CLI under Seatbelt. Everywhere else it is confined to the
// folders its folder guard grants, with a private CLI home in its working
// directory, and gets Full CLI inside that lock. If neither lock can be
// applied the chat falls back to bridge tools only. Personal local Windows is
// explicitly unconfined for phase 1. The guard is only known after the agent
// wrapper is built, so the policy is replaced here, before the Agent is
// finalized. A read-only guard path stays read-only for the CLI; blocked paths
// inside a granted folder are not carved out (Landlock only adds access), and
// the bridge tools still enforce them.
func applyCLILandlock(llmAgent *agent.LLMAgentWrapper, sessionID, personID, provider, workingDir string, base *llmtypes.CLISecurityPolicy, runtimeDir ...string) {
	if llmAgent == nil {
		return
	}
	resolved, decision, why := cliConfinementHost().Policy(sessionID, provider, workingDir, base, runtimeDir...)
	switch decision {
	case cliRunPersonalWindows:
		policy := *resolved
		if err := llmAgent.SetCLISecurityPolicy(&policy); err != nil {
			failClosedToBridgeOnly(llmAgent, sessionID, "personal Windows launch policy could not be attached")
			return
		}
		log.Printf("[CLI_SANDBOX] session=%s provider=%s person=%s personal_windows=true sandbox=none tools=%s", sessionID, provider, personID, llmAgent.CodingAgentToolsMode())
		return
	case cliRunSeatbelt:
		applyCLISeatbelt(llmAgent, sessionID, provider, resolved)
		return
	case cliRunBridgeOnly:
		failClosedToBridgeOnly(llmAgent, sessionID, why)
		return
	}
	policy := *resolved
	if err := llmAgent.SetCLISecurityPolicy(&policy); err != nil {
		failClosedToBridgeOnly(llmAgent, sessionID, fmt.Sprintf("the Landlock policy could not be attached (%v)", err))
		return
	}
	// Blocked paths (planning/, the raw database, CLI policy files) are enforced inside
	// the lock: multi-llm-provider-go splits the grants around them (PLAT-385).
	if upgraded, err := llmAgent.UpgradeCodingAgentToolsToFull(); err != nil {
		log.Printf("[CLI_LANDLOCK] session %s: could not turn on Full CLI: %v", sessionID, err)
	} else if upgraded {
		log.Printf("[CLI_LANDLOCK] session %s: Full CLI on (native shell and file edits, inside the lock)", sessionID)
	}
	// person= and home= match the provider's "[CLI_LANDLOCK] launch ... home=" line, so a launch's account label can be tied to its chat and person (PLAT-480-1).
	log.Printf("[CLI_LANDLOCK] session %s: %s confined (reads %d, writes %d, private home under %s) personal_linux=%t person=%s home=%s", sessionID, provider, len(policy.WorkspaceReadPaths), len(policy.WorkspaceWritePaths), workingDir, cliPersonalLinux(), personID, policy.PrivateHome)
	// The paths themselves (folders, never file contents): the counts alone could not show what a chat can reach.
	log.Printf("[CLI_LANDLOCK] session %s: reads=%v writes=%v blocked=%v blocked_writes=%v", sessionID, policy.WorkspaceReadPaths, policy.WorkspaceWritePaths, policy.BlockedPaths, policy.BlockedWritePaths)
}

// Keep native storage routing and actual launch on the same private home.
func cliPrivateHome(provider, workingDir string, runtimeDir ...string) string {
	return clisecurity.PrivateHome(provider, workingDir, runtimeDir...)
}

func cliNativeHomeEnvironment(provider, runtimeDir string) map[string]string {
	decision, runner, _ := decideCLIConfinement(provider, runtimeDir)
	policy := llmtypes.CLISecurityPolicy{Provider: provider, Mode: llmtypes.CLISecurityModeIsolated, PrivateHome: cliPrivateHome(provider, runtimeDir)}
	switch decision {
	case cliRunSeatbelt:
		policy.Seatbelt = true
	case cliRunConfined:
		policy.LandlockRunner = runner
	default:
		return nil
	}
	return llmtypes.SandboxHomeEnvironment(&llmtypes.CallOptions{CLISecurity: &policy})
}

type cliRunDecision = clisecurity.Decision

const (
	cliRunPersonalWindows = clisecurity.PersonalWindows
	cliRunConfined        = clisecurity.Confined
	cliRunBridgeOnly      = clisecurity.BridgeOnly
	cliRunSeatbelt        = clisecurity.Seatbelt
)

// cliSeatbeltAvailable reports whether macOS sandbox-exec is present (a variable for tests).
var cliSeatbeltAvailable = func() bool {
	_, err := os.Stat("/usr/bin/sandbox-exec")
	return err == nil
}

// decideCLIConfinement is applyCLILandlock's choice, kept separate so it can
// be tested without an agent. Personal local Windows is explicitly unconfined;
// other hosts retain their existing confinement requirements.
func decideCLIConfinement(provider, workingDir string) (cliRunDecision, string, string) {
	return cliConfinementHost().Decide(workingDir)
}

// applyCLISeatbelt confines the CLI on a person's own Mac with sandbox-exec.
// The person's home stays open (their settings, logins, terminal config, other
// projects); AgentWorks' workspace data is closed except this chat's folder
// grants, the folder guard's blocked paths (planning/, the raw database) are
// refused, and opening or scripting other apps is blocked. The CLI keeps its
// real home (its Keychain login is tied to its config folder); PrivateHome only
// holds the profile. If the policy cannot be attached the chat runs bridge-only.
func applyCLISeatbelt(llmAgent *agent.LLMAgentWrapper, sessionID, provider string, policy *llmtypes.CLISecurityPolicy) {
	if err := llmAgent.SetCLISecurityPolicy(policy); err != nil {
		failClosedToBridgeOnly(llmAgent, sessionID, fmt.Sprintf("the Seatbelt policy could not be attached (%v)", err))
		return
	}
	if _, err := llmAgent.UpgradeCodingAgentToolsToFull(); err != nil {
		log.Printf("[CLI_LANDLOCK] session %s: could not turn on Full CLI: %v", sessionID, err)
	}
	noteFolderAccessLaunch(sessionID, policy)
	log.Printf("[CLI_LANDLOCK] session %s: %s confined by Seatbelt (reads %d, writes %d, blocked %d+%d)", sessionID, provider, len(policy.WorkspaceReadPaths), len(policy.WorkspaceWritePaths), len(policy.BlockedPaths), len(policy.BlockedWritePaths))
}

// cliPolicyPath turns a folder-guard entry into the absolute path a sandbox
// policy needs: workspace-relative entries join the docs root. An absolute
// host grant (Downloads, an existing project folder) is kept only on a person's
// own Mac or single-user local Linux install; on a server or multi-user host it
// is dropped ("" — the caller skips it), so a folder named in a workflow can
// never widen a CLI's sandbox beyond the workspace there.
func cliPolicyPath(path string) string {
	if filepath.IsAbs(strings.TrimSpace(path)) {
		if !cliPersonalMac() && !cliPersonalLinux() {
			return ""
		}
		return filepath.Clean(strings.TrimSpace(path))
	}
	return codingAgentWorkspaceWorkingDir(path)
}

// cliLandlockRunner finds the host's Landlock launcher (a variable for tests).
var cliLandlockRunner = security.CLILandlockRunner

// cliLandlockShellWrapAvailable reports whether the host's Landlock launcher
// can run ShellWrap in its own user+mount namespaces (a variable for tests).
var cliLandlockShellWrapAvailable = security.CLILandlockShellWrapAvailable

// The final folder guard supplies project access. A read-only turn's writable
// runtime must never promote the linked real project through an initial grant
// or an attached folder alias. Landlock grants are additive, so dropping that
// write authority is essential; the link is not a read-only boundary itself.
func cliLandlockPolicyForSession(sessionID, provider, workingDir string, base *llmtypes.CLISecurityPolicy, runtimeDir ...string) llmtypes.CLISecurityPolicy {
	return cliConfinementHost().Grants(sessionID, provider, workingDir, base, runtimeDir...)
}

// cliSeatbeltProtectedRoots are the AgentWorks folders inside a person's home
// that Seatbelt closes (their own runtime folder and grants reopen what the
// chat needs): the workspace data, and the app's own folder, whose state/ holds
// every chat's CLI runtime, logins (auth/, personal-mcp/), chat event databases,
// and whose config.json holds a server token. The home is otherwise open, so
// without this any chat could read or change other chats and those secrets.
func cliSeatbeltProtectedRoots() []string {
	roots := []string{fsutil.WorkspaceDocsRoot()}
	if config, err := knowledgebaseConfig(); err == nil {
		roots = append(roots, config.Root)
	}
	if state, err := workflowCLIStateRoot(); err == nil && strings.TrimSpace(state) != "" {
		roots = append(roots, state)
		if filepath.Base(state) == "state" {
			roots = append(roots, filepath.Dir(state))
		}
	}
	return roots
}

// cliSeatbeltRuntimeReadPaths reopens, read-only, the programs that live in the
// closed app folder: a Mac without its own Node.js runs the app's private copy
// under state/node, and a Node-based CLI (Cursor, Codex, Claude) failed to start
// with "env: .../node: Operation not permitted" without it.
func cliSeatbeltRuntimeReadPaths() []string {
	if dir := noderuntime.DefaultDir(); dir != "" {
		return []string{dir}
	}
	return nil
}

func cliArtifactRoot(workingDir string, runtimeDir ...string) string {
	return clisecurity.ArtifactRoot(workingDir, runtimeDir...)
}

func cliConfinementHost() clisecurity.Host {
	return clisecurity.Host{PersonalMac: cliPersonalMac(), PersonalWindows: cliPersonalWindows(), PersonalLinux: cliPersonalLinux(), SeatbeltAvailable: cliSeatbeltAvailable(), LandlockRunner: cliLandlockRunner, LandlockShellWrapAvailable: cliLandlockShellWrapAvailable, ResolvePath: cliPolicyPath, LookupRoots: crewStorageRoots, ProtectedRoots: cliSeatbeltProtectedRoots(), RuntimeReadPaths: cliSeatbeltRuntimeReadPaths(), DownloadsFolder: macDownloadsFolder(), DocsRoot: fsutil.WorkspaceDocsRoot()}
}

func cliHomeName(provider string) string { return clisecurity.HomeName(provider) }

const linuxDebReleasesURL = "https://github.com/manishiitg/agentworks/releases"

// linuxSandboxStatus describes a reduced Linux desktop sandbox (AppImage or
// non-.deb install on Ubuntu 23.10+/24.04 where AppArmor blocks unprivileged
// user namespaces, so ShellWrap / private /tmp / hidden user-manager sockets
// are skipped). Returned via GET /api/capabilities only on personal Linux
// desktops when reduced; omitted on .deb with AppArmor, Mac, Windows, and
// hosted/multi-user servers (#6274).
type linuxSandboxStatus struct {
	Reduced     bool   `json:"reduced"`
	Reason      string `json:"reason,omitempty"`
	PackageKind string `json:"package_kind,omitempty"`
	FixURL      string `json:"fix_url,omitempty"`
}

var reducedSandboxWarningLogged sync.Map

func linuxDesktopPackageKind(runner string) string {
	if strings.TrimSpace(os.Getenv("APPIMAGE")) != "" {
		return "appimage"
	}
	if strings.HasPrefix(filepath.Clean(strings.TrimSpace(runner)), "/opt/") {
		return "deb"
	}
	return "other"
}

func cliLinuxSandboxStatus() *linuxSandboxStatus {
	if !cliPersonalLinux() {
		return nil
	}
	runner, ok := cliLandlockRunner()
	if !ok {
		return nil
	}
	shellWrapOK, reason := cliLandlockShellWrapAvailable(runner)
	if shellWrapOK || reason == "probe_timeout" {
		return nil
	}
	if strings.TrimSpace(reason) == "" {
		reason = "userns_restricted"
	}
	pkg := linuxDesktopPackageKind(runner)
	key := runner + "\x00" + reason + "\x00" + pkg
	if _, seen := reducedSandboxWarningLogged.LoadOrStore(key, true); !seen {
		log.Printf("[SANDBOX] event=reduced_sandbox_warning reason=%s package=%s runner=%s", reason, pkg, runner)
	}
	return &linuxSandboxStatus{
		Reduced:     true,
		Reason:      reason,
		PackageKind: pkg,
		FixURL:      linuxDebReleasesURL,
	}
}
