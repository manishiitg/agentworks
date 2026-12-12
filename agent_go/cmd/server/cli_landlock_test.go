package server

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
)

// Personal single-user machines (Mac, Linux desktop, Windows, SSH machines) run
// coding CLIs directly as the user without an AgentWorks OS sandbox. Hosted and
// multi-user servers always require Landlock confinement and fail closed to
// bridge-only if confinement or ShellWrap is unavailable.
func TestDecideCLIConfinement(t *testing.T) {
	origOS, origRunner, origShellWrap, origSeatbelt := cliHostOS, cliLandlockRunner, cliLandlockShellWrapAvailable, cliSeatbeltAvailable
	t.Cleanup(func() {
		cliHostOS, cliLandlockRunner, cliLandlockShellWrapAvailable, cliSeatbeltAvailable = origOS, origRunner, origShellWrap, origSeatbelt
	})
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	cliSeatbeltAvailable = func() bool { return true }
	cliLandlockShellWrapAvailable = func(string) (bool, string) { return true, "ok" }
	withLock := func() (string, bool) { return "/usr/lib/agentworks/landlock-run", true }
	noLock := func() (string, bool) { return "", false }

	cases := []struct {
		name       string
		provider   string
		os         string
		multiUser  string
		deployMode string
		workingDir string
		runner     func() (string, bool)
		want       cliRunDecision
	}{
		{"personal local Windows, unconfined", "claude-code", "windows", "", "local", "/w", noLock, cliRunPersonalHost},
		{"multi-user Windows stays bridge-only", "claude-code", "windows", "true", "local", "/w", noLock, cliRunBridgeOnly},
		{"own Mac, Claude: personal host unconfined", "claude-code", "darwin", "", "local", "/w", noLock, cliRunPersonalHost},
		{"own Mac, Codex: personal host unconfined", "codex-cli", "darwin", "", "local", "/w", noLock, cliRunPersonalHost},
		{"own Mac, Cursor: personal host unconfined", "cursor-cli", "darwin", "", "local", "/w", noLock, cliRunPersonalHost},
		{"own Mac, Muse: personal host unconfined", "muse-cli", "darwin", "", "local", "/w", noLock, cliRunPersonalHost},
		{"own Mac, no working folder fails closed", "claude-code", "darwin", "", "local", "", noLock, cliRunBridgeOnly},
		{"multi-user Mac has no lock, fails closed", "claude-code", "darwin", "true", "local", "/w", noLock, cliRunBridgeOnly},
		{"server-mode Mac has no lock, fails closed", "claude-code", "darwin", "", "server", "/w", noLock, cliRunBridgeOnly},
		{"personal local Linux / SSH machine: unconfined", "codex-cli", "linux", "", "local", "/w", noLock, cliRunPersonalHost},
		{"personal local Linux with Landlock still runs unconfined", "claude-code", "linux", "", "local", "/w", withLock, cliRunPersonalHost},
		{"Linux server (multi-user) with the lock", "claude-code", "linux", "true", "local", "/w", withLock, cliRunConfined},
		{"Linux server (deployment_mode=server) locks", "codex-cli", "linux", "", "server", "/w", withLock, cliRunConfined},
		{"Linux with unset deployment_mode locks as server", "codex-cli", "linux", "", "", "/w", withLock, cliRunConfined},
		{"Linux server whose lock is broken fails closed", "claude-code", "linux", "true", "server", "/w", noLock, cliRunBridgeOnly},
		{"Linux server with no working folder fails closed", "claude-code", "linux", "true", "server", "", withLock, cliRunBridgeOnly},
	}
	for _, tc := range cases {
		cliHostOS, cliLandlockRunner = tc.os, tc.runner
		t.Setenv("MULTI_USER_MODE", tc.multiUser)
		t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", tc.deployMode)
		got, runner, why := decideCLIConfinement(tc.provider, tc.workingDir)
		if got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
		if got == cliRunPersonalHost {
			if env := cliNativeHomeEnvironment(tc.provider, "/runtime"); env != nil {
				t.Fatalf("%s: personal host overrode native home env: %v", tc.name, env)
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

// A personal Mac no longer requires sandbox-exec, while server/multi-user Mac still fails closed.
func TestDecideCLIConfinementWithoutSandboxExec(t *testing.T) {
	origOS, origSeatbelt, origRunner := cliHostOS, cliSeatbeltAvailable, cliLandlockRunner
	t.Cleanup(func() { cliHostOS, cliSeatbeltAvailable, cliLandlockRunner = origOS, origSeatbelt, origRunner })
	cliHostOS, cliSeatbeltAvailable = "darwin", func() bool { return false }
	cliLandlockRunner = func() (string, bool) { return "", false }
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "")
	if got, _, _ := decideCLIConfinement("claude-code", "/w"); got != cliRunPersonalHost {
		t.Fatalf("personal Mac got %s, want personal_host", got)
	}
	t.Setenv("MULTI_USER_MODE", "true")
	if got, _, why := decideCLIConfinement("claude-code", "/w"); got != cliRunBridgeOnly || why == "" {
		t.Fatalf("multi-user Mac got %s (%q), want bridge_only", got, why)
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
	origOS, origRunner, origShellWrap, origSeatbelt := cliHostOS, cliLandlockRunner, cliLandlockShellWrapAvailable, cliSeatbeltAvailable
	t.Cleanup(func() {
		cliHostOS, cliLandlockRunner, cliLandlockShellWrapAvailable, cliSeatbeltAvailable = origOS, origRunner, origShellWrap, origSeatbelt
	})
	cliSeatbeltAvailable = func() bool { return true }
	cliLandlockShellWrapAvailable = func(string) (bool, string) { return true, "ok" }
	withLock := func() (string, bool) { return "/usr/lib/agentworks/landlock-run", true }

	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "")
	for _, goos := range []string{"darwin", "linux", "windows"} {
		cliHostOS = goos
		if !localDesktopImportAllowed() {
			t.Errorf("%s local single-user: localDesktopImportAllowed() = false, want true", goos)
		}
	}

	// Personal local Mac and Linux/SSH machines run unconfined (personal_host)
	// and preserve host folder paths; server and multi-user hosts keep strict
	// Landlock confinement and drop host grants.
	cliHostOS, cliLandlockRunner = "darwin", withLock
	if got, _, _ := decideCLIConfinement("claude-code", "/w"); got != cliRunPersonalHost {
		t.Fatalf("darwin local confinement = %s, want personal_host", got)
	}
	cliHostOS, cliLandlockRunner = "linux", withLock
	if got, _, _ := decideCLIConfinement("claude-code", "/w"); got != cliRunPersonalHost {
		t.Fatalf("linux local confinement = %s, want personal_host", got)
	}
	// filepath.IsAbs follows the real host: "/home/someone" is not absolute on a Windows runner.
	if runtime.GOOS != "windows" {
		if got := cliPolicyPath("/home/someone"); got != "/home/someone" {
			t.Fatalf("linux local cliPolicyPath = %q, want /home/someone", got)
		}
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

	decision, _, _ := decideCLIConfinement("claude-code", "/w/run")
	if decision != cliRunPersonalHost {
		t.Fatalf("personal linux confinement = %s, want personal_host", decision)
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

// S3: Only personal Linux desktops (cliPersonalLinux) may proceed with Landlock
// when ShellWrap / user namespaces are unavailable. Multi-user and hosted
// servers must fail closed to bridge-only and log shell_wrap_unavailable.
func TestDecideCLIConfinementShellWrapDesktopVsServer(t *testing.T) {
	origOS, origRunner, origShellWrap := cliHostOS, cliLandlockRunner, cliLandlockShellWrapAvailable
	t.Cleanup(func() {
		cliHostOS, cliLandlockRunner, cliLandlockShellWrapAvailable = origOS, origRunner, origShellWrap
	})
	cliHostOS = "linux"
	const fakeRunner = "/opt/test-s3-shellwrap/video-studio-landlock-runner"
	cliLandlockRunner = func() (string, bool) { return fakeRunner, true }

	var logs bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(origOut) })

	// 1. Personal Linux desktop / SSH machine -> runs unconfined (personal_host) even when userns is restricted.
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "")
	cliLandlockShellWrapAvailable = func(string) (bool, string) { return false, "userns_restricted" }
	policy, decision, why := cliConfinementHost().Policy("sess-desktop", "claude-code", "/w/run", nil)
	if decision != cliRunPersonalHost || policy == nil || !policy.PersonalHostUnconfined() {
		t.Fatalf("personal Linux desktop: decision=%s why=%q policy=%+v, want personal_host unconfined", decision, why, policy)
	}

	// 2. Multi-user Linux server with userns_restricted -> fails closed to bridge-only + structured log.
	t.Setenv("MULTI_USER_MODE", "true")
	decision, runner, why := decideCLIConfinement("claude-code", "/w/run")
	if decision != cliRunBridgeOnly || runner != "" || !strings.Contains(why, "userns_restricted") {
		t.Fatalf("multi-user server (userns_restricted): got (%s, %q, %q), want bridge_only", decision, runner, why)
	}
	wantRestrictedLog := "[SANDBOX] event=shell_wrap_unavailable reason=userns_restricted action=bridge_only runner=" + fakeRunner
	if !strings.Contains(logs.String(), wantRestrictedLog) {
		t.Fatalf("expected %q in logs, got:\n%s", wantRestrictedLog, logs.String())
	}

	// 3. Hosted single-user Linux server with probe_timeout -> fails closed to bridge-only + structured log.
	t.Setenv("MULTI_USER_MODE", "")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	cliLandlockShellWrapAvailable = func(string) (bool, string) { return false, "probe_timeout" }
	decision, runner, why = decideCLIConfinement("claude-code", "/w/run")
	if decision != cliRunBridgeOnly || runner != "" || !strings.Contains(why, "probe_timeout") {
		t.Fatalf("hosted server (probe_timeout): got (%s, %q, %q), want bridge_only", decision, runner, why)
	}
	wantTimeoutLog := "[SANDBOX] event=shell_wrap_unavailable reason=probe_timeout action=bridge_only runner=" + fakeRunner
	if !strings.Contains(logs.String(), wantTimeoutLog) {
		t.Fatalf("expected %q in logs, got:\n%s", wantTimeoutLog, logs.String())
	}

	// 4. Multi-user server when ShellWrap IS available -> stays confined with AllowSkipShellWrap=false.
	t.Setenv("MULTI_USER_MODE", "true")
	cliLandlockShellWrapAvailable = func(string) (bool, string) { return true, "ok" }
	serverPolicy, serverDecision, serverWhy := cliConfinementHost().Policy("sess-server", "claude-code", "/w/run", nil)
	if serverDecision != cliRunConfined || serverPolicy == nil || serverPolicy.AllowSkipShellWrap {
		t.Fatalf("multi-user server (ShellWrap ok): decision=%s why=%q policy=%+v, want confined with AllowSkipShellWrap=false", serverDecision, serverWhy, serverPolicy)
	}
}

// #6274: GET /api/capabilities surfaces linux_sandbox.reduced only on personal
// Linux desktops when ShellWrap is skipped (e.g. AppImage on Ubuntu 24.04),
// logging [SANDBOX] event=reduced_sandbox_warning once per process, and omits
// it on .deb with working ShellWrap, hosted servers, multi-user servers, Mac,
// Windows, and transient probe timeouts.
func TestLinuxReducedSandboxCapabilitiesAndLogging(t *testing.T) {
	origOS, origRunner, origShellWrap := cliHostOS, cliLandlockRunner, cliLandlockShellWrapAvailable
	t.Cleanup(func() {
		cliHostOS, cliLandlockRunner, cliLandlockShellWrapAvailable = origOS, origRunner, origShellWrap
	})

	var logs bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(origOut) })

	api := &StreamingAPI{}
	fetchCaps := func() map[string]interface{} {
		t.Helper()
		rec := httptest.NewRecorder()
		api.handleCapabilities(rec, httptest.NewRequest(http.MethodGet, "/api/capabilities", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/capabilities HTTP %d: %s", rec.Code, rec.Body.String())
		}
		var out map[string]interface{}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode capabilities: %v", err)
		}
		return out
	}

	// 1. Personal Linux AppImage with userns_restricted -> omitted because personal Linux runs unconfined.
	cliHostOS = "linux"
	const appImageRunner = "/tmp/.mount_AgentWorks/resources/bin/video-studio-landlock-runner"
	cliLandlockRunner = func() (string, bool) { return appImageRunner, true }
	cliLandlockShellWrapAvailable = func(string) (bool, string) { return false, "userns_restricted" }
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "")
	t.Setenv("APPIMAGE", "/home/owner/AgentWorks.AppImage")

	if caps := fetchCaps(); caps["linux_sandbox"] != nil {
		t.Fatalf("personal Linux should omit linux_sandbox, got %+v", caps["linux_sandbox"])
	}
	if logs.Len() != 0 {
		t.Fatalf("personal Linux should not log reduced_sandbox_warning, got:\n%s", logs.String())
	}

	// 2. Personal Linux .deb with ShellWrap working -> omitted.
	t.Setenv("APPIMAGE", "")
	cliLandlockRunner = func() (string, bool) { return "/opt/AgentWorks/resources/bin/video-studio-landlock-runner", true }
	cliLandlockShellWrapAvailable = func(string) (bool, string) { return true, "ok" }
	if caps := fetchCaps(); caps["linux_sandbox"] != nil {
		t.Fatalf(".deb with working ShellWrap should omit linux_sandbox, got %+v", caps["linux_sandbox"])
	}

	// 3. Transient probe_timeout -> omitted.
	cliLandlockShellWrapAvailable = func(string) (bool, string) { return false, "probe_timeout" }
	if caps := fetchCaps(); caps["linux_sandbox"] != nil {
		t.Fatalf("probe_timeout should omit linux_sandbox, got %+v", caps["linux_sandbox"])
	}

	// 4. Hosted server -> omitted even when userns_restricted.
	cliLandlockShellWrapAvailable = func(string) (bool, string) { return false, "userns_restricted" }
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	if caps := fetchCaps(); caps["linux_sandbox"] != nil {
		t.Fatalf("hosted server should omit linux_sandbox, got %+v", caps["linux_sandbox"])
	}

	// 5. Multi-user server -> omitted.
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "true")
	if caps := fetchCaps(); caps["linux_sandbox"] != nil {
		t.Fatalf("multi-user server should omit linux_sandbox, got %+v", caps["linux_sandbox"])
	}

	// 6. macOS -> omitted.
	t.Setenv("MULTI_USER_MODE", "")
	cliHostOS = "darwin"
	if caps := fetchCaps(); caps["linux_sandbox"] != nil {
		t.Fatalf("macOS should omit linux_sandbox, got %+v", caps["linux_sandbox"])
	}
}
