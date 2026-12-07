//go:build linux

package clisandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func setShellWrapProbeForTest(t *testing.T, fn func(string) error) {
	t.Helper()
	shellWrapProbeMu.Lock()
	origFn := probeShellWrapRunner
	origCache := shellWrapProbeCache
	origEnvLogged := shellWrapEnvLogged
	probeShellWrapRunner = fn
	shellWrapProbeCache = map[string]shellWrapProbeResult{}
	shellWrapEnvLogged = map[string]bool{}
	shellWrapProbeMu.Unlock()
	t.Cleanup(func() {
		shellWrapProbeMu.Lock()
		probeShellWrapRunner = origFn
		shellWrapProbeCache = origCache
		shellWrapEnvLogged = origEnvLogged
		shellWrapProbeMu.Unlock()
	})
}

// PLAT-872-84: a confined CLI keeps its login; the shells it starts get the same grants without the login file and
// without the login variables.
func TestConfinedLaunchWrapsShellsWithoutTheLogin(t *testing.T) {
	var probeCalls int
	setShellWrapProbeForTest(t, func(string) error {
		probeCalls++
		return nil
	})
	var logs bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(origOut) })

	dir := t.TempDir()
	runner := filepath.Join(dir, "runner")
	if err := os.WriteFile(runner, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	account := filepath.Join(dir, "account")
	login := filepath.Join(account, ".claude", ".credentials.json")
	if err := os.MkdirAll(filepath.Dir(login), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(login, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	policy := &llmtypes.CLISecurityPolicy{
		Mode:               llmtypes.CLISecurityModeIsolated,
		Provider:           "claude-code",
		LandlockRunner:     runner,
		AllowSkipShellWrap: true,
		PrivateHome:        filepath.Join(dir, "home"),
		CredentialHome:     account,
	}
	// A key file the adapter made for this launch (Muse serve) is a login too.
	launchKey := filepath.Join(dir, "launch-key", "auth.json")
	if err := os.MkdirAll(filepath.Dir(launchKey), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launchKey, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	args, cleanup, err := landlockArgs(policy, []string{"claude"}, dir, nil, nil, nil, []string{launchKey})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	raw, err := os.ReadFile(args[2])
	if err != nil {
		t.Fatal(err)
	}
	var got landlockPolicy
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	src := canonical(login)
	if !slices.Contains(got.WritePaths, src) {
		t.Fatalf("the CLI lost its login: %s", raw)
	}
	if got.ShellWrap == nil {
		t.Fatalf("no shell wrap: %s", raw)
	}
	for _, login := range []string{src, canonical(launchKey)} {
		if !slices.Contains(got.WritePaths, login) {
			t.Fatalf("the CLI lost a login %s: %s", login, raw)
		}
		if slices.Contains(got.ShellWrap.Inner.WritePaths, login) || slices.Contains(got.ShellWrap.Inner.ReadPaths, login) {
			t.Fatalf("a shell may reach the login %s: %s", login, raw)
		}
	}
	if !slices.Contains(got.ShellWrap.ScrubEnv, "CLAUDE_CODE_OAUTH_TOKEN") {
		t.Fatalf("a shell keeps the login variable: %s", raw)
	}

	// Second call reuses the cached probe result and does not log again.
	_, cleanup2, err := landlockArgs(policy, []string{"claude"}, dir, nil, nil, nil, []string{launchKey})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup2()
	if probeCalls != 1 {
		t.Fatalf("expected 1 probe call (cached), got %d", probeCalls)
	}
	wantLog := "[SANDBOX] event=shell_wrap_checked shell_wrap=on runner=" + canonical(runner)
	if strings.Count(logs.String(), wantLog) != 1 {
		t.Fatalf("expected %q logged once, got:\n%s", wantLog, logs.String())
	}
}

// Ubuntu 24.04 AppArmor userns block on a personal Linux desktop (AllowSkipShellWrap=true):
// keep Landlock file confinement (splitting grants around blocked paths) and omit
// ShellWrap / PrivatePTS / mount overlays, probing and logging once per process.
func TestConfinedLaunchSkipsShellWrapWhenUsernsRestricted(t *testing.T) {
	var probeCalls int
	setShellWrapProbeForTest(t, func(string) error {
		probeCalls++
		return errors.New("exit status 125: SANDBOX_UNAVAILABLE: read Landlock policy: permission denied")
	})
	var logs bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(origOut) })

	dir := t.TempDir()
	runner := filepath.Join(dir, "runner")
	if err := os.WriteFile(runner, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(dir, "project")
	work := filepath.Join(dir, "work")
	for _, sub := range []string{filepath.Join(project, "src"), filepath.Join(project, "db"), work} {
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	blockedDB := filepath.Join(project, "db", "db.sqlite")
	if err := os.WriteFile(blockedDB, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "src", "app.go"), []byte("package main"), 0o600); err != nil {
		t.Fatal(err)
	}

	policy := &llmtypes.CLISecurityPolicy{
		Mode:                llmtypes.CLISecurityModeIsolated,
		Provider:            "claude-code",
		LandlockRunner:      runner,
		AllowSkipShellWrap:  true,
		PrivateHome:         filepath.Join(dir, "home-claude"),
		CredentialHome:      dir,
		WorkspaceWritePaths: []string{project},
		BlockedPaths:        []string{blockedDB},
	}
	args, cleanup, err := LandlockArgs(policy, []string{"claude"}, work, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	raw, err := os.ReadFile(args[2])
	if err != nil {
		t.Fatal(err)
	}
	var got landlockPolicy
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.ShellWrap != nil {
		t.Fatalf("ShellWrap must be omitted on personal Linux desktop when userns is restricted: %s", raw)
	}
	if len(got.HiddenPaths) != 0 || len(got.ReadOnlyOverlays) != 0 {
		t.Fatalf("mount overlays must be omitted when userns is restricted: %s", raw)
	}
	if got.PrivatePTS {
		t.Fatalf("PrivatePTS must be false when userns is restricted: %s", raw)
	}
	if !slices.Contains(got.WritePaths, canonical(filepath.Join(project, "src"))) {
		t.Fatalf("split write grants lost sibling src/: %s", raw)
	}
	if slices.Contains(got.WritePaths, canonical(blockedDB)) || slices.Contains(got.WritePaths, canonical(project)) {
		t.Fatalf("blocked database stayed writable without mount overlays: %s", raw)
	}

	// agy-cli also skips PrivatePTS and reuses the cached probe result.
	agyPolicy := &llmtypes.CLISecurityPolicy{
		Mode:               llmtypes.CLISecurityModeIsolated,
		Provider:           "agy-cli",
		LandlockRunner:     runner,
		AllowSkipShellWrap: true,
		PrivateHome:        filepath.Join(dir, "home-agy"),
		CredentialHome:     dir,
	}
	agyArgs, agyCleanup, err := LandlockArgs(agyPolicy, []string{"agy"}, work, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer agyCleanup()
	agyRaw, err := os.ReadFile(agyArgs[2])
	if err != nil {
		t.Fatal(err)
	}
	var agyGot landlockPolicy
	if err := json.Unmarshal(agyRaw, &agyGot); err != nil {
		t.Fatal(err)
	}
	if agyGot.ShellWrap != nil || agyGot.PrivatePTS {
		t.Fatalf("agy-cli must omit ShellWrap and PrivatePTS when userns is restricted: %s", agyRaw)
	}
	if probeCalls != 1 {
		t.Fatalf("expected 1 probe call (cached), got %d", probeCalls)
	}
	wantLog := "[SANDBOX] event=shell_wrap_skipped reason=userns_restricted runner=" + canonical(runner)
	if strings.Count(logs.String(), wantLog) != 1 {
		t.Fatalf("expected %q logged once, got:\n%s", wantLog, logs.String())
	}
}

// S3: servers (AllowSkipShellWrap=false) MUST NEVER omit ShellWrap even if userns
// fails, and a probe timeout MUST NEVER skip ShellWrap or be cached permanently.
func TestConfinedLaunchKeepsShellWrapOnServerAndOnProbeTimeout(t *testing.T) {
	var probeCalls int
	setShellWrapProbeForTest(t, func(string) error {
		probeCalls++
		return context.DeadlineExceeded
	})

	dir := t.TempDir()
	runner := filepath.Join(dir, "runner")
	if err := os.WriteFile(runner, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}

	// 1. Server policy (AllowSkipShellWrap=false): keeps ShellWrap and PrivatePTS unconditionally.
	serverPolicy := &llmtypes.CLISecurityPolicy{
		Mode:           llmtypes.CLISecurityModeIsolated,
		Provider:       "agy-cli",
		LandlockRunner: runner,
		PrivateHome:    filepath.Join(dir, "home-server"),
		CredentialHome: dir,
	}
	args, cleanup, err := LandlockArgs(serverPolicy, []string{"agy"}, work, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	raw, err := os.ReadFile(args[2])
	if err != nil {
		t.Fatal(err)
	}
	var got landlockPolicy
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.ShellWrap == nil || !got.PrivatePTS {
		t.Fatalf("server policy must keep ShellWrap and PrivatePTS: %s", raw)
	}
	if probeCalls != 0 {
		t.Fatalf("server policy should not probe to skip ShellWrap, got %d probe calls", probeCalls)
	}

	// 2. Desktop policy (AllowSkipShellWrap=true) with probe timeout: must NOT skip ShellWrap and must NOT cache the timeout.
	desktopPolicy := &llmtypes.CLISecurityPolicy{
		Mode:               llmtypes.CLISecurityModeIsolated,
		Provider:           "claude-code",
		LandlockRunner:     runner,
		AllowSkipShellWrap: true,
		PrivateHome:        filepath.Join(dir, "home-desktop"),
		CredentialHome:     dir,
	}
	for attempt := 1; attempt <= 2; attempt++ {
		dArgs, dCleanup, err := LandlockArgs(desktopPolicy, []string{"claude"}, work, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		dRaw, err := os.ReadFile(dArgs[2])
		dCleanup()
		if err != nil {
			t.Fatal(err)
		}
		var dGot landlockPolicy
		if err := json.Unmarshal(dRaw, &dGot); err != nil {
			t.Fatal(err)
		}
		if dGot.ShellWrap == nil {
			t.Fatalf("attempt %d: probe timeout must not skip ShellWrap: %s", attempt, dRaw)
		}
	}
	if probeCalls != 2 {
		t.Fatalf("probe timeout must not be cached: got %d probe calls, want 2", probeCalls)
	}
}

// End-to-end under the real Landlock launcher: on a personal Linux desktop when
// user namespaces are restricted, a confined shell still executes (exit 0), writes
// inside its granted folder, cannot read outside its grants, and logs the
// shell_wrap_skipped event once.
func TestLandlockConfinementRunsWithoutShellWrapUnderRealLauncher(t *testing.T) {
	runner := os.Getenv("CODING_TEST_LANDLOCK_RUNNER")
	if runner == "" {
		runner = os.Getenv("AGENTWORKS_LANDLOCK_RUNNER")
	}
	if runner == "" {
		t.Skip("AGENTWORKS_LANDLOCK_RUNNER / CODING_TEST_LANDLOCK_RUNNER is not set")
	}
	base := os.Getenv("AGENTWORKS_LINUX_TEST_ROOT")
	var dir string
	var err error
	if base != "" {
		if err := os.MkdirAll(base, 0o755); err != nil {
			t.Fatal(err)
		}
		dir, err = os.MkdirTemp(base, "landlock-noshellwrap-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
	} else {
		dir = t.TempDir()
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(root, "work")
	outside := filepath.Join(root, "outside")
	for _, d := range []string{work, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("OUTSIDE-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}

	// If the host supports userns (e.g. build host), simulate AppArmor restriction so this
	// code path is exercised there too; on Ubuntu 24.04 where userns is genuinely restricted,
	// run the real unstubbed probe.
	if defaultProbeShellWrapRunner(runner) == nil {
		setShellWrapProbeForTest(t, func(string) error {
			return errors.New("simulated userns_restricted")
		})
	} else {
		setShellWrapProbeForTest(t, defaultProbeShellWrapRunner)
	}

	var logs bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(origOut) })

	policy := &llmtypes.CLISecurityPolicy{
		Mode:                llmtypes.CLISecurityModeIsolated,
		Provider:            "claude-code",
		LandlockRunner:      runner,
		AllowSkipShellWrap:  true,
		PrivateHome:         filepath.Join(root, "home"),
		CredentialHome:      root,
		WorkspaceWritePaths: []string{work},
	}
	script := "echo ok > " + filepath.Join(work, "wrote.txt") + "; if cat " + secret + " >/dev/null 2>&1; then exit 99; fi"
	args, cleanup, err := LandlockArgs(policy, []string{"/bin/sh", "-c", script}, work, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	out, err := exec.CommandContext(context.Background(), args[0], args[1:]...).CombinedOutput()
	if err != nil {
		t.Fatalf("confined command without ShellWrap failed: %v\noutput: %s", err, string(out))
	}
	raw, err := os.ReadFile(filepath.Join(work, "wrote.txt"))
	if err != nil || strings.TrimSpace(string(raw)) != "ok" {
		t.Fatalf("confined command did not write inside granted work dir: %q, %v", string(raw), err)
	}
	wantLog := "[SANDBOX] event=shell_wrap_skipped reason=userns_restricted runner=" + canonical(runner)
	if !strings.Contains(logs.String(), wantLog) {
		t.Fatalf("expected %q in logs, got:\n%s", wantLog, logs.String())
	}
}
