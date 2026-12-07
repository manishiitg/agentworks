package server

import (
	"os"
	"path/filepath"
	"runtime"

	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
)

// The platform decides how coding CLIs run; there is no switch to forget.
// Every CLI runs locked (Seatbelt on a person's own Mac, Landlock elsewhere),
// and if the lock cannot be applied the chat loses native tools; nothing runs
// unconfined.
func TestDecideCLIConfinement(t *testing.T) {
	origOS, origRunner, origSeatbelt := cliHostOS, cliLandlockRunner, cliSeatbeltAvailable
	t.Cleanup(func() { cliHostOS, cliLandlockRunner, cliSeatbeltAvailable = origOS, origRunner, origSeatbelt })
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	cliSeatbeltAvailable = func() bool { return true }
	withLock := func() (string, bool) { return "/usr/lib/agentworks/landlock-run", true }
	noLock := func() (string, bool) { return "", false }

	cases := []struct {
		name       string
		provider   string
		os         string
		multiUser  string
		workingDir string
		runner     func() (string, bool)
		want       cliRunDecision
	}{
		{"personal local Windows, full CLI", "claude-code", "windows", "", "/w", noLock, cliRunPersonalWindows},
		{"multi-user Windows stays bridge-only", "claude-code", "windows", "true", "/w", noLock, cliRunBridgeOnly},
		{"own Mac, Claude: Seatbelt", "claude-code", "darwin", "", "/w", noLock, cliRunSeatbelt},
		{"own Mac, Codex: Seatbelt", "codex-cli", "darwin", "", "/w", noLock, cliRunSeatbelt},
		{"own Mac, Cursor: Seatbelt", "cursor-cli", "darwin", "", "/w", noLock, cliRunSeatbelt},
		{"own Mac, Muse: Seatbelt", "muse-cli", "darwin", "", "/w", noLock, cliRunSeatbelt},
		{"own Mac, no working folder fails closed", "claude-code", "darwin", "", "", noLock, cliRunBridgeOnly},
		{"multi-user Mac has no lock, fails closed", "claude-code", "darwin", "true", "/w", noLock, cliRunBridgeOnly},
		{"Linux server with the lock", "claude-code", "linux", "true", "/w", withLock, cliRunConfined},
		{"Linux without MULTI_USER_MODE still locks", "codex-cli", "linux", "", "/w", withLock, cliRunConfined},
		{"Linux whose lock is broken fails closed", "claude-code", "linux", "true", "/w", noLock, cliRunBridgeOnly},
		{"Linux with no working folder fails closed", "claude-code", "linux", "true", "", withLock, cliRunBridgeOnly},
	}
	for _, tc := range cases {
		cliHostOS, cliLandlockRunner = tc.os, tc.runner
		t.Setenv("MULTI_USER_MODE", tc.multiUser)
		got, runner, why := decideCLIConfinement(tc.provider, tc.workingDir)
		if got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
		// PLAT-856-442: Mac Codex stores its journals in the launcher's private
		// CODEX_HOME, even though the person's ordinary HOME remains open.
		if tc.os == runtime.GOOS && tc.provider == "codex-cli" && tc.want == cliRunSeatbelt {
			env := cliNativeHomeEnvironment(tc.provider, "/runtime")
			if env["CODEX_HOME"] != filepath.Join(cliPrivateHome(tc.provider, "/runtime"), ".codex") || env["HOME"] != "" {
				t.Fatalf("Mac native-store routing diverges from launch: %v", env)
			}
		}
		if got == cliRunConfined && runner == "" {
			t.Errorf("%s: confined without a launcher", tc.name)
		}
		if got == cliRunBridgeOnly && why == "" {
			t.Errorf("%s: fell back without saying why", tc.name)
		}
	}
	cliHostOS, cliLandlockRunner = "windows", noLock
	t.Setenv("MULTI_USER_MODE", "")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	if got, _, _ := decideCLIConfinement("claude-code", "/w"); got != cliRunBridgeOnly {
		t.Fatal("nonlocal Windows gained unsandboxed native execution")
	}
}

// A Mac without sandbox-exec runs bridge-only, never unconfined.
func TestDecideCLIConfinementWithoutSandboxExec(t *testing.T) {
	origOS, origSeatbelt := cliHostOS, cliSeatbeltAvailable
	t.Cleanup(func() { cliHostOS, cliSeatbeltAvailable = origOS, origSeatbelt })
	cliHostOS, cliSeatbeltAvailable = "darwin", func() bool { return false }
	t.Setenv("MULTI_USER_MODE", "")
	if got, _, why := decideCLIConfinement("claude-code", "/w"); got != cliRunBridgeOnly || why == "" {
		t.Fatalf("got %s (%q), want bridge_only", got, why)
	}
}

// Host grants are absolute and must reach the sandbox policy as they are;
// workspace entries join the docs root; blocked paths travel with the policy.
func TestCLISandboxPolicyPaths(t *testing.T) {
	docs := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docs)
	dbFile := filepath.Join(docs, "Workflow", "w", "db", "db.sqlite")
	if err := os.MkdirAll(filepath.Dir(dbFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	origOS := cliHostOS
	t.Cleanup(func() { cliHostOS = origOS })
	cliHostOS = "darwin"
	t.Setenv("MULTI_USER_MODE", "")
	const session = "cli-policy-paths-test"
	common.SetSessionFolderGuard(session, []string{"Workflow/w"}, []string{"Workflow/w", "/Users/someone/Downloads"})
	t.Cleanup(func() { common.ClearSessionShellConfig(session) })
	common.SetSessionFolderGuardBlockedPaths(session, []string{"Workflow/w/db/db.sqlite"})
	common.SetSessionFolderGuardBlockedWritePaths(session, []string{"Workflow/w/planning/"})

	policy := cliLandlockPolicyForSession(session, "claude-code", "/w/run", nil)
	has := func(list []string, want string) bool {
		for _, p := range list {
			if p == want {
				return true
			}
		}
		return false
	}
	if !has(policy.WorkspaceWritePaths, "/Users/someone/Downloads") {
		t.Errorf("absolute host grant mangled: %v", policy.WorkspaceWritePaths)
	}
	if !has(policy.WorkspaceWritePaths, codingAgentWorkspaceWorkingDir("Workflow/w")) {
		t.Errorf("workspace grant missing: %v", policy.WorkspaceWritePaths)
	}
	if !has(policy.BlockedPaths, codingAgentWorkspaceWorkingDir("Workflow/w/db/db.sqlite")) {
		t.Errorf("blocked path missing: %v", policy.BlockedPaths)
	}
	if !has(policy.BlockedWritePaths, codingAgentWorkspaceWorkingDir("Workflow/w/planning/")) {
		t.Errorf("blocked write path missing: %v", policy.BlockedWritePaths)
	}
}

// On a server an absolute host grant never reaches the CLI's sandbox policy.
func TestCLISandboxPolicyDropsHostGrantsOnServers(t *testing.T) {
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	origOS := cliHostOS
	t.Cleanup(func() { cliHostOS = origOS })
	const session = "cli-policy-server-test"
	common.SetSessionFolderGuard(session, []string{"Workflow/w", "/srv/secrets"}, []string{"Workflow/w", "/home/someone"})
	t.Cleanup(func() { common.ClearSessionShellConfig(session) })
	for _, tc := range []struct{ os, multiUser string }{{"linux", ""}, {"linux", "true"}, {"darwin", "true"}} {
		cliHostOS = tc.os
		t.Setenv("MULTI_USER_MODE", tc.multiUser)
		policy := cliLandlockPolicyForSession(session, "claude-code", "/w/run", nil)
		for _, p := range append(append([]string{}, policy.WorkspaceReadPaths...), policy.WorkspaceWritePaths...) {
			if p == "/srv/secrets" || p == "/home/someone" {
				t.Errorf("%s multi-user=%q: host grant %s reached the policy", tc.os, tc.multiUser, p)
			}
		}
	}
}

// Splitting local desktop import discovery off cliPersonalMac() keeps Seatbelt
// on darwin and Landlock confinement on linux. Single-user local Linux
// (cliPersonalLinux) preserves absolute host folder grants inside Landlock,
// while multi-user and server Linux hosts keep dropping host grants.
func TestLocalDesktopImportSplitPreservesConfinement(t *testing.T) {
	origOS, origRunner, origSeatbelt := cliHostOS, cliLandlockRunner, cliSeatbeltAvailable
	t.Cleanup(func() { cliHostOS, cliLandlockRunner, cliSeatbeltAvailable = origOS, origRunner, origSeatbelt })
	cliSeatbeltAvailable = func() bool { return true }
	withLock := func() (string, bool) { return "/usr/lib/agentworks/landlock-run", true }

	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "")
	for _, goos := range []string{"darwin", "linux", "windows"} {
		cliHostOS = goos
		if !localDesktopImportAllowed() {
			t.Errorf("%s local single-user: localDesktopImportAllowed() = false, want true", goos)
		}
	}

	// Darwin keeps Seatbelt; personal local Linux keeps Landlock and preserves host grants.
	cliHostOS, cliLandlockRunner = "darwin", withLock
	if got, _, _ := decideCLIConfinement("claude-code", "/w"); got != cliRunSeatbelt {
		t.Fatalf("darwin local confinement = %s, want seatbelt", got)
	}
	cliHostOS, cliLandlockRunner = "linux", withLock
	if got, _, _ := decideCLIConfinement("claude-code", "/w"); got != cliRunConfined {
		t.Fatalf("linux local confinement = %s, want confined", got)
	}
	if got := cliPolicyPath("/home/someone"); got != "/home/someone" {
		t.Fatalf("linux local cliPolicyPath = %q, want /home/someone", got)
	}

	// Multi-user or server mode must refuse localDesktopImportAllowed() and drop host grants on every OS.
	t.Setenv("MULTI_USER_MODE", "true")
	for _, goos := range []string{"darwin", "linux", "windows"} {
		cliHostOS = goos
		if localDesktopImportAllowed() {
			t.Errorf("%s multi-user: localDesktopImportAllowed() = true, want false", goos)
		}
	}
	cliHostOS = "linux"
	if got := cliPolicyPath("/home/someone"); got != "" {
		t.Fatalf("linux multi-user cliPolicyPath accepted host grant: %q", got)
	}
	t.Setenv("MULTI_USER_MODE", "")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	for _, goos := range []string{"darwin", "linux", "windows"} {
		cliHostOS = goos
		if localDesktopImportAllowed() {
			t.Errorf("%s server mode: localDesktopImportAllowed() = true, want false", goos)
		}
	}
	cliHostOS = "linux"
	if got := cliPolicyPath("/home/someone"); got != "" {
		t.Fatalf("linux server cliPolicyPath accepted host grant: %q", got)
	}
}

// Single-user local Linux (e.g. a person's own SSH machine) keeps Landlock
// confinement while allowing absolute host project folders and still blocking
// protected AgentWorks paths.
func TestCLISandboxPolicyPersonalLinuxPreservesHostAndBlockedPaths(t *testing.T) {
	docs := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docs)
	dbFile := filepath.Join(docs, "Crew", "p", "db", "db.sqlite")
	if err := os.MkdirAll(filepath.Dir(dbFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	origOS, origRunner := cliHostOS, cliLandlockRunner
	t.Cleanup(func() { cliHostOS, cliLandlockRunner = origOS, origRunner })
	cliHostOS = "linux"
	cliLandlockRunner = func() (string, bool) { return "/usr/lib/agentworks/landlock-run", true }

	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "")

	const session = "cli-policy-personal-linux-test"
	common.SetSessionFolderGuard(session, []string{"Crew/p"}, []string{"Crew/p", "/home/owner/repo"})
	t.Cleanup(func() { common.ClearSessionShellConfig(session) })
	common.SetSessionFolderGuardBlockedPaths(session, []string{"Crew/p/db/db.sqlite"})
	common.SetSessionFolderGuardBlockedWritePaths(session, []string{"Crew/p/planning/"})

	decision, runner, _ := decideCLIConfinement("claude-code", "/w/run")
	if decision != cliRunConfined || runner == "" {
		t.Fatalf("personal linux confinement = (%s, %q), want confined with runner", decision, runner)
	}
	policy := cliLandlockPolicyForSession(session, "claude-code", "/w/run", nil)
	has := func(list []string, want string) bool {
		for _, p := range list {
			if p == want {
				return true
			}
		}
		return false
	}
	if !has(policy.WorkspaceWritePaths, "/home/owner/repo") {
		t.Errorf("personal linux host folder grant missing: %v", policy.WorkspaceWritePaths)
	}
	if !has(policy.BlockedPaths, codingAgentWorkspaceWorkingDir("Crew/p/db/db.sqlite")) {
		t.Errorf("blocked path missing: %v", policy.BlockedPaths)
	}
	if !has(policy.BlockedWritePaths, codingAgentWorkspaceWorkingDir("Crew/p/planning/")) {
		t.Errorf("blocked write path missing: %v", policy.BlockedWritePaths)
	}

	// Switching to server mode must immediately drop the host grant.
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	serverPolicy := cliLandlockPolicyForSession(session, "claude-code", "/w/run", nil)
	if has(serverPolicy.WorkspaceWritePaths, "/home/owner/repo") {
		t.Errorf("server linux leaked host folder grant: %v", serverPolicy.WorkspaceWritePaths)
	}
}
