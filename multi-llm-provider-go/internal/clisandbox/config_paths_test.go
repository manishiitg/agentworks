package clisandbox

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func sortedUniquePaths(in []string) []string {
	seen := make(map[string]struct{}, len(in))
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

func TestConfigFilePathsSkipsOversizedFilesWithoutReading(t *testing.T) {
	dir := t.TempDir()
	largeBin := filepath.Join(dir, "claude-binary")
	// 2 MiB dummy binary — exceeds the 1 MiB JSON config limit.
	if err := os.WriteFile(largeBin, make([]byte, 2<<20), 0o755); err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(dir, "hook.sh")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "settings.json")
	cfgBytes, err := json.Marshal(map[string]any{
		"statusLine": map[string]any{"command": "sh " + helper},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, cfgBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	root, n, reason := loadSandboxConfigJSON(largeBin)
	if root != nil || n != 0 || reason != "too_large" {
		t.Fatalf("loadSandboxConfigJSON(largeBin) = (%v, %d, %q), want (nil, 0, too_large)", root, n, reason)
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOut)

	got := ConfigFilePaths([]string{largeBin, cfg})
	want := []string{helper}
	if gotSet, wantSet := sortedUniquePaths(got), sortedUniquePaths(want); strings.Join(gotSet, "\n") != strings.Join(wantSet, "\n") {
		t.Fatalf("ConfigFilePaths = %v, want %v", gotSet, wantSet)
	}
	logged := logBuf.String()
	for _, token := range []string{"[CLISANDBOX] event=config_reads", "configs_read=1", "skipped_large=1"} {
		if !strings.Contains(logged, token) {
			t.Fatalf("expected %q in log output, got %q", token, logged)
		}
	}

	// Prove the 2 MiB binary is never read into memory per call.
	res := testing.Benchmark(func(b *testing.B) {
		log.SetOutput(&bytes.Buffer{})
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = ConfigFilePaths([]string{largeBin, cfg})
		}
	})
	if perOp := res.AllocedBytesPerOp(); perOp >= 256<<10 {
		t.Fatalf("ConfigFilePaths allocated %d bytes/op on 2 MiB binary (expected < 256 KiB; oversized file must be stat-skipped)", perOp)
	}
}

func TestConfigFilePathsMatchesMCPAndJSONFilePaths(t *testing.T) {
	dir := t.TempDir()
	realBin := filepath.Join(dir, "real-mcp-bridge")
	if err := os.WriteFile(realBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkBin := filepath.Join(dir, "mcp-bridge-link")
	if err := os.Symlink(realBin, linkBin); err != nil {
		t.Fatal(err)
	}
	argFile := filepath.Join(dir, "bridge.env")
	if err := os.WriteFile(argFile, []byte("ok=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hookScript := filepath.Join(dir, "pre-tool.py")
	if err := os.WriteFile(hookScript, []byte("print('ok')\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	nonJSON := filepath.Join(dir, "system-prompt.txt")
	if err := os.WriteFile(nonJSON, []byte("plain prompt text"), 0o600); err != nil {
		t.Fatal(err)
	}
	largeBin := filepath.Join(dir, "large-cli")
	if err := os.WriteFile(largeBin, make([]byte, (1<<20)+64), 0o755); err != nil {
		t.Fatal(err)
	}

	mcpCfg := filepath.Join(dir, "mcp.json")
	mcpData, err := json.Marshal(map[string]any{
		"mcpServers": map[string]any{
			"bridge": map[string]any{
				"command": linkBin,
				"args":    []string{"--config=" + argFile, "--mode", "stdio"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mcpCfg, mcpData, 0o600); err != nil {
		t.Fatal(err)
	}

	settingsCfg := filepath.Join(dir, "settings.json")
	settingsData, err := json.Marshal(map[string]any{
		"hooks": map[string]any{
			"PreToolUse": []any{
				map[string]any{"command": "python3 " + hookScript},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsCfg, settingsData, 0o600); err != nil {
		t.Fatal(err)
	}

	inputs := []string{
		largeBin,
		mcpCfg,
		settingsCfg,
		nonJSON,
		filepath.Join(dir, "missing.json"),
		mcpCfg, // duplicate
	}

	combined := sortedUniquePaths(ConfigFilePaths(inputs))
	legacy := sortedUniquePaths(append(MCPCommandPaths(inputs), JSONFilePaths(inputs)...))

	if strings.Join(combined, "\n") != strings.Join(legacy, "\n") {
		t.Fatalf("ConfigFilePaths mismatch:\n got: %v\nwant: %v", combined, legacy)
	}
	realResolved, err := filepath.EvalSymlinks(realBin)
	if err != nil {
		t.Fatal(err)
	}
	for _, mustContain := range []string{linkBin, realResolved, argFile, hookScript} {
		found := false
		for _, p := range combined {
			if p == mustContain {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected %q in %v", mustContain, combined)
		}
	}
}
