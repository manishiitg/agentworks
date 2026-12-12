package agycli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/acpcli"
)

func TestAgyVersionAtLeast(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"1.5.30", true},
		{"1.5.31", true},
		{"1.6.0", true},
		{"2.0.0", true},
		{"agy 1.5.30 (commit abc)", true},
		{"1.5.29", false},
		{"1.5.27", false},
		{"1.4.99", false},
		{"0.9.99", false},
		{"", false},
		{"dev", false},
	}
	for _, tc := range cases {
		if got := agyVersionAtLeast(tc.raw, 1, 5, 30); got != tc.want {
			t.Errorf("agyVersionAtLeast(%q, 1, 5, 30) = %t, want %t", tc.raw, got, tc.want)
		}
	}
}

func TestAgyACPLaunchPreapprovedOn1530(t *testing.T) {
	origDetect := agySupportsACPSettingsPermissions
	t.Cleanup(func() { agySupportsACPSettingsPermissions = origDetect })

	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	// Seed user settings with an existing deny/ask rule to prove we merge without clobbering.
	userSettingsDir := filepath.Join(fakeHome, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(userSettingsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userSettingsDir, "settings.json"), []byte(`{
		"permissions": {
			"allow": ["command(git)"],
			"ask": ["command(rm -rf)"],
			"deny": ["command(sudo)"]
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	ws := t.TempDir()
	grantedDir := t.TempDir()
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	opts := &llmtypes.CallOptions{
		CLISecurity: &llmtypes.CLISecurityPolicy{
			WorkspaceWritePaths: []string{ws, grantedDir, missingDir},
		},
	}

	readPrivateHome := func(env []string) string {
		for _, e := range env {
			if len(e) > 5 && e[:5] == "HOME=" {
				return e[5:]
			}
		}
		return ""
	}
	readSettingsPerms := func(t *testing.T, home string) (allow, ask, deny []string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"))
		if err != nil {
			t.Fatalf("read private settings.json: %v", err)
		}
		var doc struct {
			Permissions struct {
				Allow []string `json:"allow"`
				Ask   []string `json:"ask"`
				Deny  []string `json:"deny"`
			} `json:"permissions"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("parse private settings.json: %v", err)
		}
		return doc.Permissions.Allow, doc.Permissions.Ask, doc.Permissions.Deny
	}

	t.Run("agy>=1.5.30 full mode drops skip-permissions and sets accept-edits + settings.json allow", func(t *testing.T) {
		agySupportsACPSettingsPermissions = func() bool { return true }
		spec, err := agyACPLaunch(acpcli.LaunchRequest{
			WorkDir:   ws,
			ToolsMode: "full",
			Opts:      opts,
		})
		if err != nil {
			t.Fatalf("agyACPLaunch: %v", err)
		}
		defer spec.Release()

		if slices.Contains(spec.Args, "--dangerously-skip-permissions") {
			t.Fatalf("expected --dangerously-skip-permissions omitted on agy >= 1.5.30, got args=%v", spec.Args)
		}
		if spec.DefaultMode != "accept-edits" {
			t.Fatalf("DefaultMode = %q, want accept-edits", spec.DefaultMode)
		}
		if !slices.Equal(spec.AdditionalDirectories, []string{filepath.Clean(grantedDir)}) {
			t.Fatalf("AdditionalDirectories = %v, want [%s]", spec.AdditionalDirectories, filepath.Clean(grantedDir))
		}
		allow, ask, deny := readSettingsPerms(t, readPrivateHome(spec.Env))
		for _, want := range []string{"command(git)", "read_file(*)", "command(*)"} {
			if !slices.Contains(allow, want) {
				t.Fatalf("private permissions.allow = %v, missing %q", allow, want)
			}
		}
		if slices.Contains(allow, "write_file(*)") {
			t.Fatalf("private permissions.allow must not include write_file(*) (bypasses .env/.git guard): %v", allow)
		}
		if !slices.Equal(ask, []string{"command(rm -rf)"}) || !slices.Equal(deny, []string{"command(sudo)"}) {
			t.Fatalf("existing user ask/deny rules were modified: ask=%v deny=%v", ask, deny)
		}
	})

	t.Run("agy<1.5.30 keeps --dangerously-skip-permissions fallback", func(t *testing.T) {
		agySupportsACPSettingsPermissions = func() bool { return false }
		spec, err := agyACPLaunch(acpcli.LaunchRequest{
			WorkDir:   ws,
			ToolsMode: "full",
			Opts:      opts,
		})
		if err != nil {
			t.Fatalf("agyACPLaunch: %v", err)
		}
		defer spec.Release()

		if !slices.Contains(spec.Args, "--dangerously-skip-permissions") {
			t.Fatalf("expected --dangerously-skip-permissions on agy < 1.5.30, got args=%v", spec.Args)
		}
		if spec.DefaultMode != "" || len(spec.AdditionalDirectories) != 0 {
			t.Fatalf("expected empty DefaultMode/AdditionalDirectories on agy < 1.5.30, got mode=%q dirs=%v", spec.DefaultMode, spec.AdditionalDirectories)
		}
		allow, _, _ := readSettingsPerms(t, readPrivateHome(spec.Env))
		if slices.Contains(allow, "command(*)") || slices.Contains(allow, "read_file(*)") {
			t.Fatalf("older agy should not get preapproved rules: %v", allow)
		}
	})

	t.Run("auto-review stays untouched even on agy>=1.5.30", func(t *testing.T) {
		agySupportsACPSettingsPermissions = func() bool { return true }
		spec, err := agyACPLaunch(acpcli.LaunchRequest{
			WorkDir:    ws,
			ToolsMode:  "full",
			AutoReview: true,
			Opts:       opts,
		})
		if err != nil {
			t.Fatalf("agyACPLaunch: %v", err)
		}
		defer spec.Release()

		if slices.Contains(spec.Args, "--dangerously-skip-permissions") {
			t.Fatalf("Auto-review must never pass --dangerously-skip-permissions: %v", spec.Args)
		}
		if spec.DefaultMode != "" {
			t.Fatalf("Auto-review must not set DefaultMode, got %q", spec.DefaultMode)
		}
		allow, _, _ := readSettingsPerms(t, readPrivateHome(spec.Env))
		if slices.Contains(allow, "command(*)") || slices.Contains(allow, "read_file(*)") {
			t.Fatalf("Auto-review must not pre-allow command(*)/read_file(*): %v", allow)
		}
	})

	t.Run("mcp_only stays untouched even on agy>=1.5.30", func(t *testing.T) {
		agySupportsACPSettingsPermissions = func() bool { return true }
		spec, err := agyACPLaunch(acpcli.LaunchRequest{
			WorkDir:   ws,
			ToolsMode: "mcp_only",
			Opts:      opts,
		})
		if err != nil {
			t.Fatalf("agyACPLaunch: %v", err)
		}
		defer spec.Release()

		if spec.DefaultMode != "" {
			t.Fatalf("mcp_only must not set DefaultMode, got %q", spec.DefaultMode)
		}
		allow, _, _ := readSettingsPerms(t, readPrivateHome(spec.Env))
		if slices.Contains(allow, "command(*)") || slices.Contains(allow, "read_file(*)") {
			t.Fatalf("mcp_only must not pre-allow command(*)/read_file(*): %v", allow)
		}
	})
}
