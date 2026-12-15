package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
)

func TestParseSSHProbeOutputNormalAndRoot(t *testing.T) {
	normalOut := `
OS=Linux
ARCH=x86_64
UID=1000
USER=devuser
HOME=/home/devuser
HOST=devbox-01
BIN_git=1
BIN_tmux=1
BIN_curl=1
BIN_claude=1
BIN_codex=1
BIN_cursor-agent=0
BIN_systemctl=1
BIN_loginctl=1
SOCK=0
INSTALLED=0
SYSTEMD_USER=1
`
	res := parseSSHProbeOutput(normalOut)
	if res.Status != "ready" || res.IsRoot || res.GoArch != "amd64" || res.User != "devuser" {
		t.Fatalf("normal probe = %+v", res)
	}
	if res.RecommendedMode != "normal_user" || len(res.DetectedCLIs) != 2 || res.ServiceMgr != "systemd" {
		t.Fatalf("normal probe mode/clis/service = %q / %v / %q", res.RecommendedMode, res.DetectedCLIs, res.ServiceMgr)
	}

	rootOut := `
OS=Linux
ARCH=aarch64
UID=0
USER=root
HOME=/root
HOST=vps-fresh
BIN_git=0
BIN_tmux=0
BIN_curl=1
BIN_claude=0
BIN_codex=0
BIN_cursor-agent=0
BIN_systemctl=1
BIN_loginctl=1
SOCK=0
INSTALLED=0
SYSTEMD_USER=0
EXISTING_USER=ubuntu:/home/ubuntu
EXISTING_USER=root:/root
`
	rootRes := parseSSHProbeOutput(rootOut)
	if rootRes.Status != "ready" || !rootRes.IsRoot || rootRes.GoArch != "arm64" {
		t.Fatalf("root probe = %+v", rootRes)
	}
	if rootRes.RecommendedMode != "root_bootstrap" || rootRes.DefaultNewUser != "agentworks" {
		t.Fatalf("root mode = %q default = %q", rootRes.RecommendedMode, rootRes.DefaultNewUser)
	}
	// root:/root must be filtered out of ExistingUsers.
	if len(rootRes.ExistingUsers) != 1 || rootRes.ExistingUsers[0].Username != "ubuntu" {
		t.Fatalf("existing users = %+v, want only [ubuntu]", rootRes.ExistingUsers)
	}
	if len(rootRes.MissingDeps) != 2 {
		t.Fatalf("missing deps = %v, want [git tmux]", rootRes.MissingDeps)
	}

	macOut := `
OS=Darwin
ARCH=arm64
UID=501
USER=alice
HOME=/Users/alice
HOST=macbook
`
	macRes := parseSSHProbeOutput(macOut)
	if macRes.Status != "unsupported" {
		t.Fatalf("mac probe status = %q, want unsupported", macRes.Status)
	}
}

func TestClassifySSHProbeError(t *testing.T) {
	if got := classifySSHProbeError("REMOTE HOST IDENTIFICATION HAS CHANGED!", nil); got.Status != "host_key_changed" {
		t.Fatalf("got %+v, want host_key_changed", got)
	}
	if got := classifySSHProbeError("Host key verification failed.", nil); got.Status != "auth_required" || got.AuthReason != "host_key" {
		t.Fatalf("got %+v, want auth_required/host_key", got)
	}
	if got := classifySSHProbeError("Permission denied (publickey,keyboard-interactive).", nil); got.Status != "auth_required" || got.AuthReason != "password_or_2fa" {
		t.Fatalf("got %+v, want auth_required/password_or_2fa", got)
	}
	if got := classifySSHProbeError("ssh: connect to host example.com port 22: Operation timed out", nil); got.Status != "unreachable" {
		t.Fatalf("got %+v, want unreachable", got)
	}
}

func TestTargetForHandoffUser(t *testing.T) {
	target, override := targetForHandoffUser("root@example.com", "agentworks")
	if target != "agentworks@example.com" || override != "" {
		t.Fatalf("got target=%q override=%q", target, override)
	}
	target2, override2 := targetForHandoffUser("my-vps-alias", "agentworks")
	if target2 != "my-vps-alias" || override2 != "agentworks" {
		t.Fatalf("got target=%q override=%q", target2, override2)
	}
}

func TestSSHBootstrapScriptsCLIContract(t *testing.T) {
	if !strings.Contains(sshNormalConfigureAndStartScript, `"$BASE/bin/workspace-server" server --host 127.0.0.1 --port "$WP_PORT" --docs-dir "$WORKSPACE_DOCS_DIR"`) {
		t.Fatalf("start.sh must invoke workspace-server with the Cobra 'server' subcommand")
	}
	if strings.Contains(sshNormalConfigureAndStartScript, "--workspace-api-url") {
		t.Fatalf("start.sh must not pass unknown --workspace-api-url flag to agent-server (use WORKSPACE_API_URL env)")
	}
	if !strings.Contains(sshNormalConfigureAndStartScript, `export WORKSPACE_API_URL="http://127.0.0.1:$WP_PORT"`) {
		t.Fatalf("start.sh must export WORKSPACE_API_URL for agent-server")
	}
	if !strings.Contains(sshNormalConfigureAndStartScript, "MULTI_USER_MODE=false") {
		t.Fatalf("env file must set MULTI_USER_MODE=false")
	}
	if !strings.Contains(sshNormalConfigureAndStartScript, "WORKSPACE_API_TOKEN=$WORKSPACE_API_TOKEN") {
		t.Fatalf("S1: env file must generate and persist WORKSPACE_API_TOKEN")
	}
	// Seen live: on a shared machine /tmp/.agent-browser belonged to another account, so no terminal or shell could start.
	if !strings.Contains(sshNormalConfigureAndStartScript, "AGENTWORKS_BROWSER_STAGING_NAMESPACE=agentworks-remote-$(id -u)") {
		t.Fatalf("env file must give each account its own browser staging folder")
	}
	if !strings.Contains(sshNormalConfigureAndStartScript, "systemctl --user show-environment") {
		t.Fatalf("start script should detect user systemd bus via show-environment")
	}
	// Seen live: an SSH session without a login session has no XDG_RUNTIME_DIR, so systemctl --user failed and the
	// service fell back to tmux although linger was on. Both the probe and the start script must find the user bus.
	for name, script := range map[string]string{"probe": sshProbeScript, "start": sshNormalConfigureAndStartScript} {
		if !strings.Contains(script, `export XDG_RUNTIME_DIR="/run/user/$(id -u)"`) {
			t.Fatalf("%s script must fall back to /run/user/<uid> when XDG_RUNTIME_DIR is unset", name)
		}
	}
	if strings.Contains(sshNormalConfigureAndStartScript, "nohup") {
		t.Fatalf("start script should not include fragile nohup fallback")
	}
	if strings.Contains(sshNormalInstallScript, `ACTUAL="$EXPECTED"`) {
		t.Fatalf("download script must fail closed when checksum tool is missing")
	}
}

// S4: sshBootstrapRequest must not accept a caller-controlled BundleURL.
func TestSSHBootstrapRequestHasNoBundleURL(t *testing.T) {
	rt := reflect.TypeOf(sshBootstrapRequest{})
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		if strings.EqualFold(f.Name, "BundleURL") || strings.Contains(f.Tag.Get("json"), "bundle_url") {
			t.Fatalf("sshBootstrapRequest must not expose BundleURL / bundle_url (found %s %q)", f.Name, f.Tag.Get("json"))
		}
	}
}

// S1: run the remote env-generation block twice and confirm AUTH_SECRET and
// WORKSPACE_API_TOKEN are generated (0600, 64 hex chars, distinct) and preserved.
func TestSSHBootstrapGeneratesAndPreservesWorkspaceAPIToken(t *testing.T) {
	idx := strings.Index(sshNormalConfigureAndStartScript, `cat > "$BASE/bin/start.sh"`)
	if idx <= 0 {
		t.Fatalf("could not locate start.sh boundary in sshNormalConfigureAndStartScript")
	}
	envOnlyScript := sshNormalConfigureAndStartScript[:idx]
	home := t.TempDir()

	runEnv := func() map[string]string {
		cmd := exec.Command("sh", "-s")
		cmd.Stdin = strings.NewReader(envOnlyScript)
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("env script failed: %v\n%s", err, string(out))
		}
		envPath := filepath.Join(home, ".local", "share", "agentworks", "env")
		info, err := os.Stat(envPath)
		if err != nil {
			t.Fatalf("stat env: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0600 {
			t.Fatalf("env perm = %o, want 0600", perm)
		}
		raw, err := os.ReadFile(envPath)
		if err != nil {
			t.Fatalf("read env: %v", err)
		}
		vals := map[string]string{}
		for _, line := range strings.Split(string(raw), "\n") {
			if k, v, ok := strings.Cut(line, "="); ok {
				vals[k] = v
			}
		}
		return vals
	}

	first := runEnv()
	if len(first["AUTH_SECRET"]) < 32 {
		t.Fatalf("AUTH_SECRET too short: %q", first["AUTH_SECRET"])
	}
	if len(first["WORKSPACE_API_TOKEN"]) < 32 {
		t.Fatalf("S1: WORKSPACE_API_TOKEN missing or too short: %q", first["WORKSPACE_API_TOKEN"])
	}
	if first["AUTH_SECRET"] == first["WORKSPACE_API_TOKEN"] {
		t.Fatalf("AUTH_SECRET and WORKSPACE_API_TOKEN must be distinct random secrets")
	}

	second := runEnv()
	if second["AUTH_SECRET"] != first["AUTH_SECRET"] || second["WORKSPACE_API_TOKEN"] != first["WORKSPACE_API_TOKEN"] {
		t.Fatalf("re-running configure script must preserve existing AUTH_SECRET and WORKSPACE_API_TOKEN")
	}
}

// Mandatory SHA-256 verification: download script must fail closed on missing
// SHA256SUMS, missing entry, or checksum mismatch, and succeed only on a match.
func TestSSHInstallDownloadRequiresValidSHA256(t *testing.T) {
	// Create a minimal valid tar.gz containing dummy agent-server & workspace-server.
	var tarBuf bytes.Buffer
	gw := gzip.NewWriter(&tarBuf)
	tw := tar.NewWriter(gw)
	for _, name := range []string{"agent-server", "workspace-server"} {
		body := []byte("#!/bin/sh\necho ok\n")
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(body))}); err != nil {
			t.Fatalf("tar header: %v", err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatalf("tar write: %v", err)
		}
	}
	_ = tw.Close()
	_ = gw.Close()
	tarBytes := tarBuf.Bytes()
	sumBytes := sha256.Sum256(tarBytes)
	validHash := hex.EncodeToString(sumBytes[:])

	tarName := "agentworks-linux-remote-amd64.tar.gz"
	fixtureDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(fixtureDir, tarName), tarBytes, 0644); err != nil {
		t.Fatalf("write tar: %v", err)
	}

	// Mock curl copies files from MOCK_CURL_DIR/<basename> so the test stays offline.
	mockBin := t.TempDir()
	mockCurl := `#!/bin/sh
set -eu
URL=""
OUT=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) OUT="$2"; shift 2 ;;
    -*) shift ;;
    *) URL="$1"; shift ;;
  esac
done
BASE="${URL##*/}"
SRC="$MOCK_CURL_DIR/$BASE"
[ -f "$SRC" ] || exit 22
cp "$SRC" "$OUT"
`
	if err := os.WriteFile(filepath.Join(mockBin, "curl"), []byte(mockCurl), 0755); err != nil {
		t.Fatalf("write mock curl: %v", err)
	}

	runDownload := func(sumsContent *string) (string, error) {
		sumsFile := filepath.Join(fixtureDir, "SHA256SUMS")
		_ = os.Remove(sumsFile)
		if sumsContent != nil {
			if err := os.WriteFile(sumsFile, []byte(*sumsContent), 0644); err != nil {
				t.Fatalf("write SHA256SUMS: %v", err)
			}
		}
		home := t.TempDir()
		cmd := exec.Command("sh", "-s", "--", "url",
			"https://example.com/"+tarName,
			"https://example.com/SHA256SUMS",
			tarName, "1.25.180",
		)
		cmd.Stdin = strings.NewReader(sshNormalInstallScript)
		cmd.Env = []string{
			"HOME=" + home,
			"MOCK_CURL_DIR=" + fixtureDir,
			"PATH=" + mockBin + ":" + os.Getenv("PATH"),
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			// Verify nothing was extracted on failure.
			if _, statErr := os.Stat(filepath.Join(home, ".local", "share", "agentworks", "bin", "agent-server")); statErr == nil {
				t.Fatalf("agent-server must not be extracted when verification fails")
			}
		}
		return string(out), err
	}

	// 1. Missing SHA256SUMS must fail closed, and the first stderr line (the one the person sees) explains it
	// instead of curl's raw "(22) ... 404" (seen live on a release without the Linux bundle).
	if out, err := runDownload(nil); err == nil || !strings.HasPrefix(out, "Could not download SHA256SUMS") {
		t.Fatalf("expected an explained failure when SHA256SUMS is missing, got err=%v out=%q", err, out)
	}

	// 2. SHA256SUMS without matching filename must fail closed.
	other := fmt.Sprintf("%s  other-file.tar.gz\n", validHash)
	if out, err := runDownload(&other); err == nil {
		t.Fatalf("expected failure when SHA256SUMS lacks %s, got success: %s", tarName, out)
	}

	// 3. Checksum mismatch must fail closed.
	bad := fmt.Sprintf("%s  %s\n", strings.Repeat("0", 64), tarName)
	if out, err := runDownload(&bad); err == nil || !strings.Contains(out, "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error, got err=%v out=%q", err, out)
	}

	// 4. Valid SHA256SUMS must succeed.
	good := fmt.Sprintf("%s  %s\n", validHash, tarName)
	if out, err := runDownload(&good); err != nil {
		t.Fatalf("expected success on valid SHA256SUMS, got err=%v out=%q", err, out)
	}

	// 5. A local bundle comes on stdin with the script as sh -c's argument (the same way runSSHCommand sends it),
	// replaces binaries already in place and records its version, so the next connect sees it as current.
	home := t.TempDir()
	binDir := filepath.Join(home, ".local", "share", "agentworks", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "agent-server"), []byte("old"), 0755); err != nil {
		t.Fatal(err)
	}
	tarball, err := os.Open(filepath.Join(fixtureDir, tarName))
	if err != nil {
		t.Fatal(err)
	}
	defer tarball.Close()
	cmd := exec.Command("sh", "-c", sshRemoteCommand([]string{"sh", "-c", sshNormalInstallScript, "sh", "stdin", "", "", tarName, "local-abc123"}))
	cmd.Stdin = tarball
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("stdin install failed: %v %s", err, out)
	}
	if got, _ := os.ReadFile(filepath.Join(binDir, "agent-server")); string(got) == "old" {
		t.Fatalf("upgrade must replace the old agent-server")
	}
	if got, _ := os.ReadFile(filepath.Join(home, ".local", "share", "agentworks", "VERSION")); strings.TrimSpace(string(got)) != "local-abc123" {
		t.Fatalf("installed version must be recorded, got %q", got)
	}
}

// The Linux bundle is the release matching the Mac app, never "latest": an unversioned build refuses instead of
// guessing, and a machine on another version (including legacy "latest") is upgraded.
func TestLinuxRemoteBundlePinsToAppVersion(t *testing.T) {
	t.Setenv("AGENTWORKS_LINUX_REMOTE_BUNDLE_DIR", "")
	tar := "agentworks-linux-remote-amd64.tar.gz"
	for _, tc := range []struct{ version, wantVersion, wantTag string }{
		{"1.25.177", "1.25.177", "v1.25.177"},
		{"v1.25.178", "1.25.178", "v1.25.178"},
		{"1.25.175-nightly.202612070202", "1.25.175-nightly.202612070202", "nightly-1.25.175-nightly.202612070202"},
		{"", "", ""},
		{"dev", "", ""},
		{"latest", "", ""},
	} {
		t.Setenv("AGENTWORKS_APP_VERSION", tc.version)
		b, err := linuxRemoteBundleFor("amd64")
		if tc.wantTag == "" {
			if err == nil {
				t.Fatalf("version %q: expected refusal, got %+v", tc.version, b)
			}
			if hasConfiguredLinuxRemoteBundle() {
				t.Fatalf("version %q: hasConfiguredLinuxRemoteBundle() = true, want false", tc.version)
			}
			continue
		}
		if err != nil || b.Version != tc.wantVersion || b.TarURL != linuxRemoteReleasesURL+"/download/"+tc.wantTag+"/"+tar || b.SumsURL != linuxRemoteReleasesURL+"/download/"+tc.wantTag+"/SHA256SUMS" {
			t.Fatalf("version %q: got %+v err=%v", tc.version, b, err)
		}
		if !hasConfiguredLinuxRemoteBundle() {
			t.Fatalf("version %q: hasConfiguredLinuxRemoteBundle() = false, want true", tc.version)
		}
	}
	// Real failure: adding an already set-up machine from an app run from source refused instead of keeping it.
	t.Setenv("AGENTWORKS_APP_VERSION", "")
	if b, err := linuxRemoteSetupBundle(context.Background(), sshProbeResult{GoArch: "amd64", Installed: true, InstalledVersion: "1.25.180"}); err != nil || b.Version != "1.25.180" {
		t.Fatalf("source run, installed machine: got %+v err=%v, want it kept", b, err)
	}
	for _, tc := range []struct {
		installed        bool
		installedVersion string
		wantVersion      string
		want             string
	}{
		{false, "", "1.25.180", "install"},
		{true, "", "1.25.180", "upgrade"},
		{true, "latest", "1.25.180", "upgrade"},
		{true, "1.25.178", "1.25.180", "upgrade"},
		{true, "1.25.180", "1.25.180", "keep"},
		{true, "local-111111111111", "local-222222222222", "upgrade"},
		{true, "local-222222222222", "local-222222222222", "keep"},
	} {
		if got := sshInstallAction(tc.installed, tc.installedVersion, tc.wantVersion); got != tc.want {
			t.Fatalf("installed=%t version=%q want=%q: got %s want %s", tc.installed, tc.installedVersion, tc.wantVersion, got, tc.want)
		}
	}
}

func TestQueryRuntimeMissingMessage(t *testing.T) {
	msg := queryRuntimeMissingMessage("muse-cli")
	if !strings.Contains(msg, "isn't installed on this machine") {
		t.Fatalf("queryRuntimeMissingMessage = %q, want plain missing-machine message", msg)
	}
}

func TestQueryMissingCLIRefusesNewTurnAfterAdmission(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	origFallback := runtimeFallbackDirs
	runtimeFallbackDirs = func() []string { return nil }
	t.Cleanup(func() { runtimeFallbackDirs = origFallback })

	f.api.internalChatSubmissionStore = newTestChatSubmissionStore()
	req := QueryRequest{
		Query:                       "hello",
		AgentMode:                   "multi-agent",
		AgentProfileID:              crewProfileID,
		AgentProfileConversationKey: "team",
		SelectedFolder:              externalCommandCrewRoot,
		AgentProfileContext:         agentprofiles.PromptContext{ProjectTitle: "Fixture Crew"},
		Provider:                    "muse-cli",
		ModelID:                     "muse-spark-1.3",
	}
	r := sharedSecretsRequest(http.MethodPost, "/api/query", "owner", req)
	r.Header.Set("X-Session-ID", "missing-cli-new-turn")
	w := httptest.NewRecorder()
	f.api.handleQuery(w, r)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "isn't installed on this machine") {
		t.Fatalf("missing CLI new turn = HTTP %d %q, want 409 missing-machine message", w.Code, w.Body.String())
	}
}

// ssh joins remote arguments with spaces; unquoted, an empty argument vanished and shifted the install script's
// positional arguments. The remote shell must get every argument back exactly.
func TestSSHRemoteCommandKeepsEveryArgument(t *testing.T) {
	args := []string{"", "it's", "a b", "$HOME", "x;y"}
	out, err := exec.Command("sh", "-c", sshRemoteCommand(append([]string{"sh", "-c", `for a in "$@"; do printf '[%s]' "$a"; done`, "sh"}, args...))).Output()
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "[][it's][a b][$HOME][x;y]" {
		t.Fatalf("got %q", out)
	}
}

func TestSSHBootstrapInstallsStaticDirForDirectRemote(t *testing.T) {
	if !strings.Contains(sshNormalInstallScript, `$WORK/unpacked/static/index.html`) ||
		!strings.Contains(sshNormalInstallScript, `mv "$BASE/static.new" "$BASE/static"`) {
		t.Fatalf("sshNormalInstallScript must atomically install bundled static/ assets when present")
	}
	if !strings.Contains(sshNormalConfigureAndStartScript, `STATIC_DIR=$BASE/static`) {
		t.Fatalf("sshNormalConfigureAndStartScript must set STATIC_DIR=$BASE/static in env")
	}
}

// #8192: connecting an SSH machine puts its bundled agentworks CLI on the person's PATH and sets up Claude Code /
// Codex hooks in the background, logging each app's outcome; a person's own agentworks on PATH is never replaced.
func TestSSHAgentPluginsSetupLinksCLIAndKeepsOwnCopy(t *testing.T) {
	start := strings.Index(sshNormalConfigureAndStartScript, "agent_plugins() {")
	end := strings.Index(sshNormalConfigureAndStartScript[start:], "\n}\n")
	if start < 0 || end < 0 {
		t.Fatal("agent_plugins function not found in the start script")
	}
	fn := sshNormalConfigureAndStartScript[start : start+end+3]
	run := func(home string) string {
		cmd := exec.Command("sh", "-c", `BASE="$HOME/.local/share/agentworks"`+"\n"+fn+"\nagent_plugins")
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("agent_plugins failed: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	home := t.TempDir()
	base := filepath.Join(home, ".local", "share", "agentworks")
	if err := os.MkdirAll(filepath.Join(base, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := run(home); got != "no_cli" {
		t.Fatalf("without a bundled CLI: got %q, want no_cli", got)
	}
	cli := filepath.Join(base, "bin", "agentworks")
	fake := "#!/bin/sh\necho '{\"apps\":[{\"provider\":\"claude\",\"outcome\":\"installed\"},{\"provider\":\"codex\",\"outcome\":\"not_installed\"}]}'\n"
	if err := os.WriteFile(cli, []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := run(home); got != "started" {
		t.Fatalf("got %q, want started", got)
	}
	link := filepath.Join(home, ".local", "bin", "agentworks")
	if target, err := os.Readlink(link); err != nil || target != cli {
		t.Fatalf("agentworks on PATH = %q, %v; want a link to %s", target, err, cli)
	}
	logPath := filepath.Join(base, "logs", "agent-plugins.log")
	var logText string
	for i := 0; i < 50 && !strings.Contains(logText, "provider=codex"); i++ {
		time.Sleep(100 * time.Millisecond)
		raw, _ := os.ReadFile(logPath)
		logText = string(raw)
	}
	if !strings.Contains(logText, "[SSH_MACHINE] event=agent_plugins provider=claude outcome=installed") || !strings.Contains(logText, "provider=codex outcome=not_installed") {
		t.Fatalf("per-app outcomes not logged: %q", logText)
	}
	// The person's own agentworks stays theirs.
	own := t.TempDir()
	ownBase := filepath.Join(own, ".local", "share", "agentworks")
	_ = os.MkdirAll(filepath.Join(ownBase, "bin"), 0o755)
	_ = os.MkdirAll(filepath.Join(own, ".local", "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(ownBase, "bin", "agentworks"), []byte(fake), 0o755)
	mine := filepath.Join(own, ".local", "bin", "agentworks")
	_ = os.WriteFile(mine, []byte("#!/bin/sh\n"), 0o755)
	if got := run(own); got != "own_cli" {
		t.Fatalf("with the person's own agentworks: got %q, want own_cli", got)
	}
	if info, err := os.Lstat(mine); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("the person's own agentworks was replaced")
	}
}
