package clisecurity

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/coding-agent-loop/workspace/security"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// ResolveWorkflowPolicy is installed by the serving host. It resolves the final
// step guard at the common child-agent factory, not at individual run callers.
var ResolveWorkflowPolicy func(context.Context, string, string, string) (*llmtypes.CLISecurityPolicy, error)

type Decision string

const (
	PersonalHost    Decision = "personal_host"
	PersonalWindows Decision = "personal_windows"
	Confined        Decision = "confined"
	BridgeOnly      Decision = "bridge_only"
	Seatbelt        Decision = "seatbelt"
)

// Host supplies machine paths; policy decisions and guard translation are shared
// by Crew chats and workflow execution agents.
type Host struct {
	PersonalMac, PersonalWindows, PersonalLinux bool
	SeatbeltAvailable                           bool
	LandlockRunner                              func() (string, bool)
	LandlockShellWrapAvailable                  func(runner string) (bool, string)
	ResolvePath                                 func(string) string
	LookupRoots                                 func(string) (crewroot.Roots, bool, error)
	ProtectedRoots                              []string
	// RuntimeReadPaths are program folders inside ProtectedRoots that every
	// Seatbelt launch may read, such as the app's private Node.js.
	RuntimeReadPaths          []string
	DownloadsFolder, DocsRoot string
}

var shellWrapUnavailableLogged sync.Map

func logShellWrapUnavailableOnce(runner, reason string) {
	if _, seen := shellWrapUnavailableLogged.LoadOrStore(runner+"\x00"+reason, true); seen {
		return
	}
	log.Printf("[SANDBOX] event=shell_wrap_unavailable reason=%s action=bridge_only runner=%s", reason, runner)
}

func (h Host) Decide(workingDir string) (Decision, string, string) {
	if strings.TrimSpace(workingDir) == "" {
		return BridgeOnly, "", "the CLI has no working folder to confine it to"
	}
	// Personal single-user machines (Mac, Linux desktop, Windows desktop, and
	// user-added SSH machines) run coding CLIs directly as the OS user with
	// their real HOME and no AgentWorks OS sandbox — matching Claude Terminal /
	// Claude Desktop. Multi-user and hosted servers keep strict Landlock.
	if h.PersonalMac || h.PersonalLinux || h.PersonalWindows {
		return PersonalHost, "", ""
	}
	runner, ok := h.LandlockRunner()
	if !ok {
		return BridgeOnly, "", "this host cannot confine coding CLIs (no working Landlock launcher)"
	}
	// Multi-user and hosted servers must fail closed to bridge-only when
	// ShellWrap / user namespaces are unavailable so unwrapped shells cannot
	// reach shared tmux / systemd-run.
	if h.LandlockShellWrapAvailable != nil {
		if shellWrapOK, reason := h.LandlockShellWrapAvailable(runner); !shellWrapOK {
			if strings.TrimSpace(reason) == "" {
				reason = "userns_restricted"
			}
			logShellWrapUnavailableOnce(runner, reason)
			return BridgeOnly, "", fmt.Sprintf("this server cannot enforce ShellWrap (%s); native tools are off (bridge tools only)", reason)
		}
	}
	return Confined, runner, ""
}

func (h Host) Policy(sessionID, provider, workingDir string, base *llmtypes.CLISecurityPolicy, runtimeDir ...string) (*llmtypes.CLISecurityPolicy, Decision, string) {
	decision, runner, why := h.Decide(workingDir)
	if decision == BridgeOnly {
		return nil, decision, why
	}
	if decision == PersonalHost || decision == PersonalWindows {
		return &llmtypes.CLISecurityPolicy{
			Provider:             provider,
			Mode:                 llmtypes.CLISecurityModeCompatibility,
			ApprovedCapabilities: []string{llmtypes.PersonalHostCapability},
		}, decision, ""
	}
	policy := h.Grants(sessionID, provider, workingDir, base, runtimeDir...)
	policy.Provider = provider
	policy.Mode = llmtypes.CLISecurityModeIsolated
	policy.PrivateHome = PrivateHome(provider, workingDir, runtimeDir...)
	policy.Seatbelt = decision == Seatbelt
	policy.LandlockRunner = runner
	policy.AllowSkipShellWrap = h.PersonalLinux
	if decision == Seatbelt {
		policy.ProtectedRoots = append([]string(nil), h.ProtectedRoots...)
		policy.HostReadPaths = appendUnique(policy.HostReadPaths, h.RuntimeReadPaths...)
		if len(runtimeDir) > 0 && runtimeDir[0] != "" {
			policy.ProtectedRoots = append(policy.ProtectedRoots, workingDir)
		}
	}
	return &policy, decision, ""
}

func PrivateHome(provider, workingDir string, runtimeDir ...string) string {
	return filepath.Join(ArtifactRoot(workingDir, runtimeDir...), security.SandboxPersistentDirName, "cli-home", HomeName(provider))
}
func ArtifactRoot(workingDir string, runtimeDir ...string) string {
	if len(runtimeDir) > 0 && runtimeDir[0] != "" {
		return runtimeDir[0]
	}
	return workingDir
}
func appendUnique(values []string, more ...string) []string {
	for _, v := range more {
		found := false
		for _, old := range values {
			if old == v {
				found = true
				break
			}
		}
		if !found {
			values = append(values, v)
		}
	}
	return values
}

func (h Host) Grants(sessionID, provider, workingDir string, base *llmtypes.CLISecurityPolicy, runtimeDir ...string) llmtypes.CLISecurityPolicy {
	policy := llmtypes.CLISecurityPolicy{Provider: provider}
	if base != nil {
		policy = base.Clone()
	}
	cfg := common.GetSessionShellConfig(sessionID)
	readOnly := cfg != nil && (cfg.CrewReader || cfg.WorkflowReadOnly)
	if readOnly {
		policy.WorkspaceWritePaths = nil
		// A Crew Run-mode turn may write its run folder, and nothing else of the project (PLAT-756).
		if cfg.CrewReader && cfg.RunOutputPath != "" {
			if path := h.ResolvePath(cfg.RunOutputPath); path != "" {
				policy.WorkspaceWritePaths = append(policy.WorkspaceWritePaths, path)
			}
		}
	}
	policy.WorkspaceWritePaths = appendUnique(policy.WorkspaceWritePaths, ArtifactRoot(workingDir, runtimeDir...))
	if cfg != nil {
		for _, rel := range cfg.ReadPaths {
			if path := h.ResolvePath(rel); path != "" {
				policy.WorkspaceReadPaths = appendUnique(policy.WorkspaceReadPaths, path)
			}
			if roots, found, err := h.LookupRoots(strings.TrimSuffix(rel, "/")); err == nil && found {
				// A Crew's automation records are read-only to programs: they change only through their tools (PLAT-746-924).
				if settings := roots.SettingsDir(); settings != "" {
					policy.BlockedWritePaths = appendUnique(policy.BlockedWritePaths, settings)
				}
				if strings.TrimSuffix(rel, "/") == roots.Virtual {
					for _, name := range []string{"db.sqlite", "db.sqlite-wal", "db.sqlite-shm", "db.sqlite-journal"} {
						policy.BlockedPaths = appendUnique(policy.BlockedPaths, filepath.Join(roots.Automation, "db", name))
					}
				}
			}
		}
		if !readOnly {
			for _, rel := range cfg.WritePaths {
				// Chats write user resources; execution children also retain their
				// dedicated run/output grants in separated Crew storage.
				if roots, found, err := h.LookupRoots(strings.TrimSuffix(rel, "/")); err == nil && found {
					suffix := strings.TrimPrefix(strings.TrimPrefix(rel, roots.Virtual), "/")
					// Chats stay private and records change only through their tools.
					if root := roots.ResourcePathRoot(suffix); root == roots.Private || root == roots.SettingsDir() {
						continue
					}
					policy.BlockedWritePaths = appendUnique(policy.BlockedWritePaths, roots.SettingsDir())
				}
				if path := h.ResolvePath(rel); path != "" {
					policy.WorkspaceWritePaths = appendUnique(policy.WorkspaceWritePaths, path)
				}
			}
		}
		for _, rel := range cfg.BlockedPaths {
			if path := h.ResolvePath(rel); path != "" {
				policy.BlockedPaths = appendUnique(policy.BlockedPaths, path)
			}
		}
		for _, rel := range cfg.BlockedWritePaths {
			if path := h.ResolvePath(rel); path != "" {
				policy.BlockedWritePaths = appendUnique(policy.BlockedWritePaths, path)
			}
		}
	}
	// The person removed their Mac's Downloads folder: blocked last, so it wins over any grant.
	if h.PersonalMac && common.HostDownloadsRemoved.Load() {
		if downloads := h.DownloadsFolder; downloads != "" {
			policy.BlockedPaths = appendUnique(policy.BlockedPaths, downloads)
		}
	}
	policy.WorkspaceWritePaths = crewroot.SyncWriteGrants(h.DocsRoot, policy.WorkspaceWritePaths)
	policy.BlockedPaths = withoutMissingDatabaseFiles(policy.BlockedPaths)
	return policy
}

// withoutMissingDatabaseFiles leaves out a raw SQLite file (or its -wal, -shm,
// -journal) that does not exist. On Linux a blocked path that exists is mounted
// over, but a missing one splits its grant, and the database sits in the Crew's
// .agentworks: the CLI could no longer create files anywhere in the Crew folder
// (PLAT-746-924). The Builder already writes the database through its tool, and
// a Run turn has no write grant there, so leaving a missing one out adds nothing.
func withoutMissingDatabaseFiles(paths []string) []string {
	out := paths[:0:0]
	for _, path := range paths {
		if strings.HasPrefix(filepath.Base(path), "db.sqlite") {
			if _, err := os.Lstat(path); os.IsNotExist(err) {
				continue
			}
		}
		out = append(out, path)
	}
	return out
}

func HomeName(provider string) string {
	name := strings.ToLower(strings.TrimSpace(provider))
	if name == "" || strings.ContainsAny(name, `/\.`) {
		return "cli"
	}
	return name
}
