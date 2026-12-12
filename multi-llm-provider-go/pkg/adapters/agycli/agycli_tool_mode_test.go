package agycli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/nativeshell"
)

func TestAgyToolModeHookDecisions(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	for _, tc := range []struct {
		mode, tool, want string
	}{
		{"mcp_only", "call_mcp_tool", "allow"},
		{"mcp_only", "view_file", "deny"},
		{"mcp_only", "write_to_file", "deny"},
		{"mcp_only", "grep_search", "deny"},
		{"full", "write_to_file", "allow"},
		{"full", "run_command", "allow"},
		{"full", "invoke_subagent", "allow"},
		{"full", "call_mcp_tool", "allow"},
		{"full", "new_future_tool", "allow"},
		{"full", "", "deny"},
		{"full", "write_to_file", "allow"},
		{"full", "run_command", "allow"},
		{"full", "invoke_subagent", "allow"},
	} {
		t.Run(tc.mode+"/"+tc.tool, func(t *testing.T) {
			t.Setenv(nativeshell.EnvVar, "on")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "sh", "-c", agyToolModeHookCommand(python, tc.mode))
			payload, _ := json.Marshal(map[string]interface{}{"toolCall": map[string]string{"name": tc.tool}})
			cmd.Stdin = strings.NewReader(string(payload))
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("hook command: %v: %s", err, out)
			}
			var decision struct {
				Decision string `json:"decision"`
			}
			if err := json.Unmarshal(out, &decision); err != nil {
				t.Fatalf("hook JSON: %v: %s", err, out)
			}
			if decision.Decision != tc.want {
				t.Fatalf("decision = %q, want %q", decision.Decision, tc.want)
			}
		})
	}
}

// PLAT-491: Full mode refuses the CLI's own shell unless the escape hatch is on.
func TestAgyFullModeNativeShellOffByDefault(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	call := map[string]interface{}{"toolCall": map[string]interface{}{"name": "run_command", "args": map[string]string{"CommandLine": "id -un"}}}
	t.Setenv(nativeshell.EnvVar, "off")
	if decision, reason := agyRunHook(t, python, "full", call); decision != "deny" || !strings.Contains(reason, "execute_shell_command") {
		t.Fatalf("default: decision=%q reason=%q", decision, reason)
	}
	if decision, _ := agyRunHook(t, python, "full", map[string]interface{}{"toolCall": map[string]string{"name": "write_to_file"}}); decision != "allow" {
		t.Fatalf("native file tool decision = %q, want allow", decision)
	}
	t.Setenv(nativeshell.EnvVar, "on")
	if decision, _ := agyRunHook(t, python, "full", call); decision != "allow" {
		t.Fatalf("escape hatch on: decision=%q, want allow", decision)
	}
}

// #6883: Full CLI blocks native tools that collide with AgentWorks Schedules,
// Team/project agents, and worktree/Changes management, while keeping ordinary
// read/edit/search_web and inherit-workspace subagents working.
func TestAgyFullModeBlocksClashingNativeTools(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	t.Setenv(nativeshell.EnvVar, "on")
	for _, tc := range []struct {
		name         string
		mode         string
		call         map[string]interface{}
		wantDecision string
		wantReason   string
	}{
		{
			name:         "full_blocks_schedule",
			mode:         "full",
			call:         map[string]interface{}{"toolCall": map[string]interface{}{"name": "schedule", "args": map[string]interface{}{"DurationSeconds": 60, "Prompt": "ping"}}},
			wantDecision: "deny",
			wantReason:   "AgentWorks Schedules",
		},
		{
			name:         "full_blocks_swarm",
			mode:         "full",
			call:         map[string]interface{}{"toolCall": map[string]interface{}{"name": "swarm", "args": map[string]interface{}{"action": "add", "name": "worker"}}},
			wantDecision: "deny",
			wantReason:   "AgentWorks Team",
		},
		{
			name:         "full_blocks_subagent_branch",
			mode:         "full",
			call:         map[string]interface{}{"toolCall": map[string]interface{}{"name": "invoke_subagent", "args": map[string]interface{}{"TypeName": "self", "Role": "Helper", "Prompt": "hi", "Workspace": "branch"}}},
			wantDecision: "deny",
			wantReason:   "workspace branch or share",
		},
		{
			name:         "full_blocks_subagent_share_lowercase",
			mode:         "full",
			call:         map[string]interface{}{"toolCall": map[string]interface{}{"name": "invoke_subagent", "args": map[string]interface{}{"TypeName": "self", "Role": "Helper", "Prompt": "hi", "workspace": " SHARE "}}},
			wantDecision: "deny",
			wantReason:   "workspace branch or share",
		},
		{
			name:         "full_allows_subagent_inherit",
			mode:         "full",
			call:         map[string]interface{}{"toolCall": map[string]interface{}{"name": "invoke_subagent", "args": map[string]interface{}{"TypeName": "research", "Role": "Reader", "Prompt": "hi", "Workspace": "inherit"}}},
			wantDecision: "allow",
		},
		{
			name:         "full_allows_subagent_omitted_workspace",
			mode:         "full",
			call:         map[string]interface{}{"toolCall": map[string]interface{}{"name": "invoke_subagent", "args": map[string]interface{}{"TypeName": "research", "Role": "Reader", "Prompt": "hi"}}},
			wantDecision: "allow",
		},
		{
			name:         "full_allows_search_web",
			mode:         "full",
			call:         map[string]interface{}{"toolCall": map[string]interface{}{"name": "search_web", "args": map[string]interface{}{"query": "golang"}}},
			wantDecision: "allow",
		},
		{
			name:         "mcp_only_unchanged_allows_search_web",
			mode:         "mcp_only",
			call:         map[string]interface{}{"toolCall": map[string]interface{}{"name": "search_web", "args": map[string]interface{}{"query": "golang"}}},
			wantDecision: "allow",
		},
		{
			name:         "mcp_only_unchanged_denies_subagent",
			mode:         "mcp_only",
			call:         map[string]interface{}{"toolCall": map[string]interface{}{"name": "invoke_subagent", "args": map[string]interface{}{"TypeName": "research", "Workspace": "inherit"}}},
			wantDecision: "deny",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decision, reason := agyRunHook(t, python, tc.mode, tc.call)
			if decision != tc.wantDecision {
				t.Fatalf("decision = %q (reason=%q), want %q", decision, reason, tc.wantDecision)
			}
			if tc.wantReason != "" && !strings.Contains(reason, tc.wantReason) {
				t.Fatalf("reason = %q, want substring %q", reason, tc.wantReason)
			}
		})
	}
}

func TestAgyFullNativeToolsLaunchPolicy(t *testing.T) {
	for _, mode := range []string{"mcp_only"} {
		opts := &llmtypes.CallOptions{}
		WithNativeToolsMode(mode)(opts)
		if got, err := agyToolModeForLaunch(opts); err != nil || got != mode {
			t.Fatalf("mode %s: got %s, %v", mode, got, err)
		}
	}
	opts := &llmtypes.CallOptions{}
	WithNativeToolsMode("full")(opts)
	if _, err := agyToolModeForLaunch(opts); err == nil {
		t.Fatal("full launched without confinement")
	}
	opts.CLISecurity = &llmtypes.CLISecurityPolicy{Mode: llmtypes.CLISecurityModeIsolated, LandlockRunner: "/bin/true", PrivateHome: t.TempDir()}
	_, err := agyToolModeForLaunch(opts)
	if (err == nil) != (runtime.GOOS == "linux") {
		t.Fatalf("full confinement on %s: %v", runtime.GOOS, err)
	}
	// #7327: personal machines run unconfined; Full must still launch there.
	opts.CLISecurity = &llmtypes.CLISecurityPolicy{Mode: llmtypes.CLISecurityModeCompatibility, ApprovedCapabilities: []string{llmtypes.PersonalHostCapability}}
	if got, err := agyToolModeForLaunch(opts); err != nil || got != "full" {
		t.Fatalf("full on a personal machine: got %q, %v", got, err)
	}
	for _, mode := range []string{"full"} {
		cmd := exec.CommandContext(context.Background(), "sh", "-c", agyToolModeHookCommand("python3", mode))
		cmd.Stdin = strings.NewReader("{")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), `"deny"`) {
			t.Fatalf("full mode accepted malformed hook input: %s, %v", out, err)
		}
	}
}

func TestAgyToolModeHookFailsClosedOnParseOrInterpreterError(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	for _, tc := range []struct {
		name, python, input string
	}{
		{"malformed input", python, "{"},
		{"missing interpreter", filepath.Join(t.TempDir(), "missing-python"), `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "sh", "-c", agyToolModeHookCommand(tc.python, "mcp_only"))
			cmd.Stdin = strings.NewReader(tc.input)
			out, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			var decision struct {
				Decision string `json:"decision"`
			}
			if err := json.Unmarshal(out, &decision); err != nil || decision.Decision != "deny" {
				t.Fatalf("failed gate output = %q, parse error = %v", out, err)
			}
		})
	}
}

func TestAgyWorkspaceToolHookPreservesUserHooks(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	workDir := t.TempDir()
	path := filepath.Join(workDir, ".agents", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	original := []byte("{\n  \"user-hook\": {\"enabled\": false}\n}\n")
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatal(err)
	}
	release1, err := agyHoldToolModeHook(workDir, "full")
	if err != nil {
		t.Fatal(err)
	}
	release2, err := agyHoldToolModeHook(workDir, "full")
	if err != nil {
		t.Fatal(err)
	}
	active, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var activeHooks map[string]interface{}
	if err := json.Unmarshal(active, &activeHooks); err != nil {
		t.Fatal(err)
	}
	if len(activeHooks) != 1 || activeHooks[agyToolModeHookName] == nil {
		t.Fatalf("foreign hooks remained executable during hold: %v", activeHooks)
	}
	if _, err := agyHoldToolModeHook(workDir, "mcp_only"); err == nil {
		t.Fatal("conflicting workspace policy was accepted")
	}
	release1()
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), agyToolModeHookName) {
		t.Fatal("first holder removed the shared hook")
	}
	release2()
	data, err = os.ReadFile(path)
	if err != nil || string(data) != string(original) {
		t.Fatalf("original user hooks not restored: err=%v data=%q", err, data)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("original hook mode not restored: info=%v err=%v", info, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	release3, err := agyHoldToolModeHook(workDir, "mcp_only")
	if err != nil {
		t.Fatal(err)
	}
	release3()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("hook file left behind: %v", err)
	}
	python, _ := exec.LookPath("python3")
	stale := map[string]interface{}{agyToolModeHookName: map[string]interface{}{
		"PreToolUse": []interface{}{map[string]interface{}{
			"matcher": "*", "hooks": []interface{}{map[string]interface{}{
				"type": "command", "command": agyToolModeHookCommand(python, "mcp_only"),
			}},
		}},
	}}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := agyWriteHooksFile(path, stale); err != nil {
		t.Fatal(err)
	}
	release4, err := agyHoldToolModeHook(workDir, "mcp_only")
	if err != nil {
		t.Fatalf("recover stale managed hook: %v", err)
	}
	release4()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("recovered stale hook file left behind: %v", err)
	}
}

func TestAgyWorkspaceHookChildProcess(t *testing.T) {
	dir := os.Getenv("AGY_TEST_HOOK_CHILD_DIR")
	if dir == "" {
		return
	}
	release, err := agyHoldToolModeHook(dir, "mcp_only")
	switch os.Getenv("AGY_TEST_HOOK_CHILD_ACTION") {
	case "expect-locked":
		if err == nil {
			release()
			t.Fatal("second process acquired active workspace hook")
		}
	case "crash":
		if err != nil {
			t.Fatal(err)
		}
		os.Exit(0) // Simulate backend death without running the release callback.
	default:
		t.Fatal("unknown child action")
	}
}

func TestAgyWorkspaceHookCrossProcessAndCrashRecovery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".agents", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	original := []byte("{\n  \"user-hook\": {\"enabled\": true}\n}\n")
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatal(err)
	}
	child := func(action string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyWorkspaceHookChildProcess$")
		cmd.Env = append(os.Environ(), "AGY_TEST_HOOK_CHILD_DIR="+dir, "AGY_TEST_HOOK_CHILD_ACTION="+action)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("child %s failed: %v: %s", action, err, out)
		}
	}
	release, err := agyHoldToolModeHook(dir, "mcp_only")
	if err != nil {
		t.Fatal(err)
	}
	child("expect-locked")
	release()
	child("crash")
	release, err = agyHoldToolModeHook(dir, "mcp_only")
	if err != nil {
		t.Fatalf("recover after crashed holder: %v", err)
	}
	release()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(original) {
		t.Fatalf("original hooks not recovered: %v, %q", err, got)
	}
}

func TestAgyWorkspaceHookRejectsSymlinkedAgentsDir(t *testing.T) {
	dir := t.TempDir()
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(dir, ".agents")); err != nil {
		t.Fatal(err)
	}
	if _, err := agyHoldToolModeHook(dir, "mcp_only"); err == nil {
		t.Fatal("symlinked .agents directory was accepted")
	}
	if _, err := os.Lstat(filepath.Join(dir, ".agents")); err != nil {
		t.Fatalf("user symlink was changed: %v", err)
	}
}

func TestAgyWorkspaceHookRejectsAncestorHookFile(t *testing.T) {
	parent := t.TempDir()
	child := filepath.Join(parent, "project")
	if err := os.MkdirAll(filepath.Join(parent, ".agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, ".agents", "hooks.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := agyHoldToolModeHook(child, "mcp_only"); err == nil {
		t.Fatal("nested AGY workspace accepted a parent hook")
	}
}

func TestAgyWorkspaceHookAcceptsExactManagedAncestor(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	parent := t.TempDir()
	child := filepath.Join(parent, ".agents", "delegated")
	if err := os.MkdirAll(child, 0o700); err != nil {
		t.Fatal(err)
	}
	releaseParent, err := agyHoldToolModeHook(parent, "mcp_only")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseParent()
	releaseChild, err := agyHoldToolModeHook(child, "full")
	if err != nil {
		t.Fatalf("managed ancestor blocked delegation: %v", err)
	}
	releaseChild()

	path := filepath.Join(parent, ".agents", "hooks.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var hooks map[string]interface{}
	if err := json.Unmarshal(raw, &hooks); err != nil {
		t.Fatal(err)
	}
	hooks["foreign"] = map[string]interface{}{"PreToolUse": []interface{}{}}
	if err := agyWriteHooksFile(path, hooks); err != nil {
		t.Fatal(err)
	}
	if _, err := agyHoldToolModeHook(child, "mcp_only"); err == nil {
		t.Fatal("managed ancestor with a foreign hook was accepted")
	}
}

func TestAgyToolModeValidationAndFingerprint(t *testing.T) {
	for _, mode := range []string{"mcp_only", "full"} {
		if got, err := agyToolMode(mode); err != nil || got != mode {
			t.Fatalf("mode %q = %q, %v", mode, got, err)
		}
	}
	if _, err := agyToolMode("hybrid"); err == nil {
		t.Fatal("the retired hybrid mode was accepted")
	}
	if _, err := agyToolMode("full_unconfined"); err == nil {
		t.Fatal("full_unconfined is gone: Full CLI always runs confined")
	}
	if _, err := agyToolMode("native_everything"); err == nil {
		t.Fatal("unknown tool mode accepted")
	}
	if agyToolModeFingerprint("{}", "mcp_only") == agyToolModeFingerprint("{}", "full") {
		t.Fatal("different tool policies reused the same mount fingerprint")
	}
}

func TestAgyFullModeBlocksUnreadablePDFAndEmptyMedia(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	dir := t.TempDir()
	validPDF := filepath.Join(dir, "ok.pdf")
	encryptedPDF := filepath.Join(dir, "locked.pdf")
	emptyPDF := filepath.Join(dir, "empty.pdf")
	malformedPDF := filepath.Join(dir, "bad.pdf")
	emptyPNG := filepath.Join(dir, "empty.png")
	nonEmptyPNG := filepath.Join(dir, "ok.png")
	missingPDF := filepath.Join(dir, "missing.pdf")

	for path, data := range map[string][]byte{
		validPDF:     []byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\n%%EOF\n"),
		encryptedPDF: []byte("%PDF-1.3\n1 0 obj << /Filter /Standard >> endobj\ntrailer << /Encrypt 5 0 R >>\n%%EOF\n"),
		emptyPDF:     {},
		malformedPDF: []byte("<html>not a pdf</html>"),
		emptyPNG:     {},
		nonEmptyPNG:  []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'},
	} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		name, path, want, wantReason string
	}{
		{"valid pdf", validPDF, "allow", ""},
		{"encrypted pdf", encryptedPDF, "deny", "password-protected"},
		{"empty pdf", emptyPDF, "deny", "empty or malformed PDF"},
		{"malformed pdf", malformedPDF, "deny", "empty or malformed PDF"},
		{"empty png", emptyPNG, "deny", "empty (0-byte) media"},
		{"non-empty png", nonEmptyPNG, "allow", ""},
		{"missing pdf", missingPDF, "allow", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call := map[string]interface{}{
				"toolCall": map[string]interface{}{
					"name": "read_file",
					"args": map[string]string{"Path": tc.path},
				},
			}
			decision, reason := agyRunHook(t, python, "full", call)
			if decision != tc.want {
				t.Fatalf("decision=%q reason=%q, want %q", decision, reason, tc.want)
			}
			if tc.wantReason != "" && !strings.Contains(reason, tc.wantReason) {
				t.Fatalf("reason=%q, want substring %q", reason, tc.wantReason)
			}
		})
	}
}
