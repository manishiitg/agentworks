package clisandbox

import (
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Regression (#5216): launching full macOS browser .app executables under
// Seatbelt (where launchservicesd is denied) aborts in HIServices and pops up
// a macOS crash dialog. Deny process-exec cleanly so shell launches fail with
// Operation not permitted instead of crashing.
func TestSeatbeltProfileDeniesBrowserAppExec(t *testing.T) {
	policy := &llmtypes.CLISecurityPolicy{
		Mode:        llmtypes.CLISecurityModeIsolated,
		Provider:    "claude-code",
		Seatbelt:    true,
		PrivateHome: t.TempDir(),
	}
	profile := seatbeltProfile(policy, []string{"claude"}, t.TempDir(), SeatbeltGrants{})
	for _, appPath := range seatbeltBlockedBrowserApps {
		want := `  (literal "` + appPath + `")`
		if !strings.Contains(profile, want) {
			t.Errorf("seatbelt profile missing deny rule %s", want)
		}
	}
}
