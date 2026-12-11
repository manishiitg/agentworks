package picli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Without a deployment template, every session still gets cacheWarming=streaming, so Pi never warms caches between turns.
func TestPiSessionSettingsKeepCacheWarmingToStreaming(t *testing.T) {
	t.Setenv(EnvPiAgentTemplateDir, "")
	agentDir, _, cleanup, err := preparePiNativeMCPConfig(t.TempDir(), "session-warm", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cleanup != nil {
		cleanup()
	}
	raw, err := os.ReadFile(filepath.Join(agentDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil || settings["cacheWarming"] != "streaming" {
		t.Fatalf("settings.json = %s (%v), want cacheWarming=streaming", raw, err)
	}
	if _, err := os.Stat(filepath.Join(agentDir, "models.json")); !os.IsNotExist(err) {
		t.Fatalf("models.json staged without a template or custom provider: %v", err)
	}
}

// Pi 1.5.1+ records cache warming as an entry_appended usage entry (kind cache_warm), not an assistant message; its
// cost must reach the turn's cost and status line. Other entries change nothing.
func TestPiRPCCacheWarmEntryCountsInTurnCost(t *testing.T) {
	s := &piRPCSession{nativeID: "n1", model: "anthropic/claude-sonnet-5-5"}
	var usage piRPCUsage
	assistant := &piRPCUsage{Input: 100, Output: 20, CacheRead: 1000}
	assistant.Cost.Total = 0.01
	usage.add(assistant)

	line := []byte(`{"type":"entry_appended","entry":{"type":"usage","kind":"cache_warm","provider":"anthropic","model":"claude-sonnet-5-5",
		"usage":{"input":3,"output":1,"cacheRead":5000,"cacheWrite":0,"totalTokens":5004,"cost":{"input":0.00001,"output":0.00002,"cacheRead":0.0015,"cacheWrite":0,"total":0.00153}}}}`)
	var event piJSONEvent
	if err := json.Unmarshal(line, &event); err != nil {
		t.Fatal(err)
	}
	var statuses []*llmtypes.StatusLine
	emit := func(c llmtypes.StreamChunk) { statuses = append(statuses, c.StatusLine) }
	if !addPiCacheWarmUsage(s, &usage, event.Entry) {
		t.Fatal("cache_warm entry not counted")
	}
	emitPiRPCStatus(s, &usage, emit)
	if got, want := usage.Cost.Total, 0.01+0.00153; got < want-1e-9 || got > want+1e-9 {
		t.Fatalf("turn cost = %v, want %v", got, want)
	}
	if usage.CacheRead != 6000 || usage.Input != 100 || usage.Output != 20 {
		t.Fatalf("tokens = %+v; warm-up must add cache tokens only", usage)
	}
	if len(statuses) != 1 || statuses[0].CostUSD != usage.Cost.Total {
		t.Fatalf("status line not updated: %+v", statuses)
	}
	resp := piRPCResponse(s, "done", &usage, nil)
	if got := resp.Choices[0].GenerationInfo.Additional["cost_usd"]; got != usage.Cost.Total {
		t.Fatalf("response cost_usd = %v", got)
	}

	for _, other := range []*piSessionEntry{nil, {Type: "usage", Kind: "other", Usage: &piRPCUsage{}}, {Type: "label"}} {
		if addPiCacheWarmUsage(s, &usage, other) {
			t.Fatalf("entry %+v counted as cache warming", other)
		}
	}
}

func TestPiInstalledVersionReadsPackageJSON(t *testing.T) {
	root := t.TempDir()
	pkg := filepath.Join(root, "lib", "node_modules", "@earendil-works", "pi-coding-agent")
	if err := os.MkdirAll(filepath.Join(pkg, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(`{"name":"@earendil-works/pi-coding-agent","version":"1.9.1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(pkg, "dist", "cli.js")
	if err := os.WriteFile(cli, []byte("#!/usr/bin/env node\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin", "pi")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cli, bin); err != nil {
		t.Fatal(err)
	}
	if got := piInstalledVersion(bin); got != "1.9.1" {
		t.Fatalf("version = %q, want 1.9.1", got)
	}
	if got := piInstalledVersion(filepath.Join(root, "missing")); got != "unknown" {
		t.Fatalf("missing binary version = %q", got)
	}
}
