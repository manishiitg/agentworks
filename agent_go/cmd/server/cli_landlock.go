package server

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/noderuntime"
	agent "github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentwrapper"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/clisecurity"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/security"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// cliHostOS is the platform the agent server runs on (a variable for tests).
var cliHostOS = runtime.GOOS

// cliPersonalWindows reports a single-user local Windows install.
func cliPersonalWindows() bool {
	return cliHostOS == "windows" && IsLocalMode() && !IsMultiUserMode()
}

// cliPersonalMac reports a single-user local Mac install (never multi-user or
// explicit server deployment mode).
func cliPersonalMac() bool {
	return cliHostOS == "darwin" && !IsMultiUserMode() && !strings.EqualFold(strings.TrimSpace(os.Getenv("AGENTWORKS_DEPLOYMENT_MODE")), "server")
}

// cliPersonalLinux reports a single-user local installation on Linux (such as a
// personal Linux desktop or a user's own SSH machine). Server and multi-user
// Linux deployments remain strictly confined under Landlock.
func cliPersonalLinux() bool {
	return cliHostOS == "linux" && IsLocalMode() && !IsMultiUserMode()
}

// cliPersonalHost reports any single-user personal machine (Mac, Linux desktop,
// Windows desktop, or user-added SSH machine) where coding CLIs run natively
// as the user without an AgentWorks OS sandbox.
func cliPersonalHost() bool {
	return cliPersonalMac() || cliPersonalLinux() || cliPersonalWindows()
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
func appendUniqueReadPaths(existing, extra []string) []string {
	if len(extra) == 0 {
		return existing
	}
	seen := make(map[string]bool, len(existing))
	for _, p := range existing {
		seen[filepath.Clean(p)] = true
	}
	out := append([]string(nil), existing...)
	for _, p := range extra {
		c := filepath.Clean(strings.TrimSpace(p))
		if c == "" || c == "." || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}

func applyCLILandlock(llmAgent *agent.LLMAgentWrapper, sessionID, personID, provider, workingDir, workspace string, base *llmtypes.CLISecurityPolicy, runtimeDir ...string) {
	if llmAgent == nil {
		return
	}
	// Keep attached Knowledge Base mirrors fresh in the background (60s cooldown, non-blocking)
	// so native filesystem reads (ls/rg/Read) see recent commits even without calling brain_search.
	triggerBrainMirrorBackgroundSync(personID, workspace)
	resolved, decision, why := cliConfinementHost().Policy(sessionID, provider, workingDir, base, runtimeDir...)
	switch decision {
	case cliRunPersonalHost:
		policy := *resolved
		if err := llmAgent.SetCLISecurityPolicy(&policy); err != nil {
			failClosedToBridgeOnly(llmAgent, sessionID, "personal host launch policy could not be attached")
			return
		}
		if upgraded, err := llmAgent.UpgradeCodingAgentToolsToFull(); err != nil {
			log.Printf("[CLI_SANDBOX] session=%s provider=%s could not turn on Full CLI: %v", sessionID, provider, err)
		} else if upgraded {
			log.Printf("[CLI_SANDBOX] session=%s provider=%s Full CLI on (personal host, unconfined)", sessionID, provider)
		}
		log.Printf("[CLI_SANDBOX] session=%s provider=%s person=%s os=%s personal_host=true sandbox=none tools=%s", sessionID, provider, personID, cliHostOS, llmAgent.CodingAgentToolsMode())
		return
	case cliRunSeatbelt:
		policy := *resolved
		if brainPaths, brainSkipped := authorizedBrainMirrorReadPaths(context.Background(), personID, workspace); len(brainPaths) > 0 || brainSkipped > 0 {
			policy.WorkspaceReadPaths = appendUniqueReadPaths(policy.WorkspaceReadPaths, brainPaths)
			log.Printf("[CLI_LANDLOCK] event=brain_mirrors session=%s person=%s granted=%d skipped=%d", sessionID, personID, len(brainPaths), brainSkipped)
		}
		applyCLISeatbelt(llmAgent, sessionID, provider, &policy)
		return
	case cliRunBridgeOnly:
		failClosedToBridgeOnly(llmAgent, sessionID, why)
		return
	}
	policy := *resolved
	if brainPaths, brainSkipped := authorizedBrainMirrorReadPaths(context.Background(), personID, workspace); len(brainPaths) > 0 || brainSkipped > 0 {
		policy.WorkspaceReadPaths = appendUniqueReadPaths(policy.WorkspaceReadPaths, brainPaths)
		log.Printf("[CLI_LANDLOCK] event=brain_mirrors session=%s person=%s granted=%d skipped=%d", sessionID, personID, len(brainPaths), brainSkipped)
	}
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
	cliRunPersonalHost = clisecurity.PersonalHost
	cliRunConfined     = clisecurity.Confined
	cliRunBridgeOnly   = clisecurity.BridgeOnly
	cliRunSeatbelt     = clisecurity.Seatbelt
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

// linuxSandboxStatus is retained for the /api/capabilities response type;
// personal Linux desktops and SSH machines now run directly as the user without
// Landlock confinement, so cliLinuxSandboxStatus always returns nil.
type linuxSandboxStatus struct {
	Reduced     bool   `json:"reduced"`
	Reason      string `json:"reason,omitempty"`
	PackageKind string `json:"package_kind,omitempty"`
	FixURL      string `json:"fix_url,omitempty"`
}

func cliLinuxSandboxStatus() *linuxSandboxStatus {
	return nil
}
