package security

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// carriedKeysDir is where an online project's carried SSH keys are restored in a turn's home (#8025). The server
// writes them; plain ssh reads the account's own ~/.ssh, not $HOME, so the sandbox adds an ssh setting that names them.
const carriedKeysDir = ".agentworks/keys"

// carriedKeysConfigName sorts last among the host's settings, so the host's own lines still decide first.
const carriedKeysConfigName = "zz-agentworks-keys.conf"

// carriedSSHConfig is the ssh setting for the keys carried into home (#8053), or "" when there are none. Only key
// files are named; known_hosts joins the user's own, and a new host is accepted on first use as git over SSH does.
func carriedSSHConfig(home string) string {
	if strings.TrimSpace(home) == "" {
		return ""
	}
	dir := filepath.Join(home, carriedKeysDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	keys := []string{}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || name == "known_hosts" || name == "gitconfig" || name == "github-token" || strings.HasSuffix(name, ".tmp") {
			continue
		}
		keys = append(keys, filepath.Join(dir, name))
	}
	if len(keys) == 0 {
		return ""
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("# Keys carried with a chat moved online\nHost *\n")
	for _, key := range keys {
		b.WriteString("    IdentityFile \"" + key + "\"\n")
	}
	b.WriteString("    UserKnownHostsFile ~/.ssh/known_hosts \"" + filepath.Join(dir, "known_hosts") + "\"\n")
	b.WriteString("    StrictHostKeyChecking accept-new\n")
	return b.String()
}
