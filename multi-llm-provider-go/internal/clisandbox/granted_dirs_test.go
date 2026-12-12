package clisandbox

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// After personal machines dropped the sandbox (#7327) their policy lists no
// granted folders, so every CLI's extra workspace folders came back empty and
// Antigravity asked before writing to a folder next to the project. On a
// personal machine the home folder is the extra workspace for every CLI.
func TestGrantedDirsOnPersonalMachineIsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := filepath.Join(home, "project")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}
	personal := &llmtypes.CLISecurityPolicy{Mode: llmtypes.CLISecurityModeCompatibility, ApprovedCapabilities: []string{llmtypes.PersonalHostCapability}}
	if got := GrantedDirs(personal, project); !slices.Contains(got, filepath.Clean(home)) {
		t.Fatalf("personal machine extra folders = %v, want the home folder", got)
	}
	if got := GrantedDirs(&llmtypes.CLISecurityPolicy{Mode: llmtypes.CLISecurityModeCompatibility}, project); len(got) != 0 {
		t.Fatalf("an unmarked unconfined launch gained folders: %v", got)
	}
}
