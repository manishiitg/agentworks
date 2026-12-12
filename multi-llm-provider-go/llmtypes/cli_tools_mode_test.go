package llmtypes

import (
	"runtime"
	"testing"
)

// One native-tools gate for every coding CLI: Full runs confined (servers) or on
// a personal machine; anything else is refused (#7383: agy/ACP refused personal
// machines after the sandbox was dropped there).
func TestCodingCLIToolsModeGate(t *testing.T) {
	for _, mode := range []string{"", "mcp_only"} {
		if got, err := CodingCLIToolsMode(mode, nil); err != nil || got != mode {
			t.Fatalf("mode %q: got %q, %v", mode, got, err)
		}
	}
	for _, mode := range []string{"hybrid", "full_unconfined", "native_everything"} {
		if _, err := CodingCLIToolsMode(mode, &CallOptions{}); err == nil {
			t.Fatalf("unknown mode %q accepted", mode)
		}
	}
	if _, err := CodingCLIToolsMode("full", &CallOptions{}); err == nil {
		t.Fatal("full accepted with no policy")
	}
	personal := &CallOptions{CLISecurity: &CLISecurityPolicy{Mode: CLISecurityModeCompatibility, ApprovedCapabilities: []string{PersonalHostCapability}}}
	if got, err := CodingCLIToolsMode("FULL", personal); err != nil || got != "full" {
		t.Fatalf("full on a personal machine: %q, %v", got, err)
	}
	// The personal-machine mark only counts in compatibility mode.
	marked := &CallOptions{CLISecurity: &CLISecurityPolicy{Mode: CLISecurityModeVerified, ApprovedCapabilities: []string{PersonalHostCapability}}}
	if _, err := CodingCLIToolsMode("full", marked); err == nil {
		t.Fatal("personal-machine mark admitted full outside compatibility mode")
	}
	confined := &CallOptions{CLISecurity: &CLISecurityPolicy{Mode: CLISecurityModeIsolated, LandlockRunner: "/bin/true", PrivateHome: t.TempDir()}}
	if _, err := CodingCLIToolsMode("full", confined); (err == nil) != (runtime.GOOS == "linux") {
		t.Fatalf("full under Landlock on %s: %v", runtime.GOOS, err)
	}
}
