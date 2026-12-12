package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/internal/clisandbox"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Claude rejects a settings file whose additionalDirectories is not an array
// ("Expected array, but received undefined") and then stops on a Settings
// Error screen, so a chat with no extra grants must still write [].
func TestClaudeMirrorLandlockReadsWritesArrays(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	policy := &llmtypes.CLISecurityPolicy{PrivateHome: home, WorkspaceWritePaths: []string{work}}
	// A home saved before 2026-10-20 still carries the old read block; it must go, or Bash in dontAsk mode refuses
	// commands Claude cannot prove stay inside the folders (Landlock confines them anyway).
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"permissions":{"blockReadsOutsideWorkingDirectories":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := claudeMirrorLandlockReads(policy, work); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Permissions struct {
			Block bool            `json:"blockReadsOutsideWorkingDirectories"`
			Dirs  json.RawMessage `json:"additionalDirectories"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	if settings.Permissions.Block || string(settings.Permissions.Dirs) != "[]" {
		t.Fatalf("settings = %s", data)
	}
}

// A managed Claude offers only the product's skills, not its own built-ins
// (which compete with AgentWorks's schedules and dashboards).
func TestClaudeSkillScopeEnvHidesBuiltInSkills(t *testing.T) {
	env := claudeManagedEnv()
	want := map[string]bool{"CLAUDE_CODE_DISABLE_BUNDLED_SKILLS=1": false, "CLAUDE_CODE_DISABLE_POLICY_SKILLS=1": false, "AGENTWORKS_AUTO_ATTACH=0": false, "AGENTWORKS_MANAGED_CLAUDE=1": false}
	for _, entry := range env {
		if _, ok := want[entry]; ok {
			want[entry] = true
		}
	}
	for entry, seen := range want {
		if !seen {
			t.Fatalf("missing %s in %v", entry, env)
		}
	}
}

func TestClaudeLandlockReadsEquivalenceAndSkipsLargeBinary(t *testing.T) {
	work := t.TempDir()
	binDir := t.TempDir()

	// Oversized dummy binaries matching node + claude in SDK argv.
	nodeBin := filepath.Join(binDir, "node")
	claudeBin := filepath.Join(binDir, "claude")
	for _, p := range []string{nodeBin, claudeBin} {
		if err := os.WriteFile(p, make([]byte, 2<<20), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	bridgeBin := filepath.Join(binDir, "mcp-bridge")
	if err := os.WriteFile(bridgeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	hookScript := filepath.Join(binDir, "statusline.sh")
	if err := os.WriteFile(hookScript, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	promptFile := filepath.Join(binDir, "system-prompt.txt")
	if err := os.WriteFile(promptFile, []byte("system instructions"), 0o600); err != nil {
		t.Fatal(err)
	}

	mcpCfg := filepath.Join(binDir, "mcp.json")
	mcpJSON, err := json.Marshal(map[string]any{
		"mcpServers": map[string]any{
			"agentworks": map[string]any{"command": bridgeBin},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mcpCfg, mcpJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	settingsCfg := filepath.Join(binDir, "settings.json")
	settingsJSON, err := json.Marshal(map[string]any{
		"statusLine": map[string]any{"command": "sh " + hookScript},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsCfg, settingsJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	projectMCP := filepath.Join(work, ".mcp.json")
	if err := os.WriteFile(projectMCP, []byte(`{"mcpServers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	args := []string{
		nodeBin,
		claudeBin,
		"--mcp-config", mcpCfg,
		"--settings", settingsCfg,
		"--append-system-prompt-file", promptFile,
		"--settings", `{"inline":true}`,
	}

	got := claudeLandlockReads(args, work)

	// Reference legacy computation: ArgFilePaths + MCPCommandPaths + JSONFilePaths + hooks dir.
	argFiles := clisandbox.ArgFilePaths(args)
	configs := append(append([]string(nil), argFiles...), projectMCP)
	want := append([]string(nil), argFiles...)
	want = append(want, clisandbox.MCPCommandPaths(configs)...)
	want = append(want, clisandbox.JSONFilePaths(configs)...)
	want = append(want, filepath.Join(os.TempDir(), "claude-code-hooks"))

	norm := func(in []string) []string {
		seen := map[string]struct{}{}
		out := make([]string, 0, len(in))
		for _, p := range in {
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			out = append(out, p)
		}
		sort.Strings(out)
		return out
	}
	if g, w := norm(got), norm(want); strings.Join(g, "\n") != strings.Join(w, "\n") {
		t.Fatalf("claudeLandlockReads mismatch:\n got: %v\nwant: %v", g, w)
	}
	// Ensure binaries themselves remain readable (from ArgFilePaths) and hook/MCP paths are present.
	gotSet := map[string]bool{}
	for _, p := range got {
		gotSet[p] = true
	}
	for _, req := range []string{nodeBin, claudeBin, mcpCfg, settingsCfg, promptFile, bridgeBin, hookScript} {
		if !gotSet[req] {
			t.Fatalf("expected grant %q in %v", req, got)
		}
	}

	res := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = claudeLandlockReads(args, work)
		}
	})
	if perOp := res.AllocedBytesPerOp(); perOp >= 512<<10 {
		t.Fatalf("claudeLandlockReads allocated %d bytes/op with 4 MiB of binaries in argv (expected < 512 KiB)", perOp)
	}
}
