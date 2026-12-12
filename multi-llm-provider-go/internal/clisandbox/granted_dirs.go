package clisandbox

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// GrantedDirs are the folders a chat may work in besides its working folder, as
// existing directories: on a personal machine its home and temp folder
// (llmtypes.PersonalHostRoots), under Seatbelt the folders it is granted. A CLI with its own
// "working directories" rule (Claude's dontAsk mode, Cursor's workspace) treats
// a granted folder reached through a link as outside the workspace and refuses
// or asks before the sandbox decides, so each CLI is told about them (--add-dir).
// Under Landlock the CLI's home is private and gets them through its settings
// instead; nothing is returned there.
func GrantedDirs(policy *llmtypes.CLISecurityPolicy, workingDir string) []string {
	lists := [][]string{policy.PersonalHostRoots()}
	if policy.SeatbeltEnforced() {
		lists = [][]string{policy.WorkspaceWritePaths, policy.HostWritePaths, policy.WorkspaceReadPaths, policy.HostReadPaths}
	}
	var dirs []string
	seen := map[string]bool{filepath.Clean(workingDir): true}
	for _, list := range lists {
		for _, dir := range list {
			dir = filepath.Clean(strings.TrimSpace(dir))
			if dir == "." || seen[dir] {
				continue
			}
			if info, err := os.Stat(dir); err != nil || !info.IsDir() {
				continue
			}
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	return dirs
}
