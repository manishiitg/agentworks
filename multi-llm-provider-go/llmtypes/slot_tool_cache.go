package llmtypes

import (
	"os"
	"path/filepath"
	"strings"
)

// SlotToolCacheName is the one download cache all of a slot account's chats share:
// <app>/slots/state/<slot>/tool-cache. Without it every chat's private home downloaded
// its own packages and browsers, and filled a server's disk (PLAT-746-799).
const SlotToolCacheName = "tool-cache"

// SlotToolCacheDir is that folder for a chat whose private home is in a slot's CLI
// runtime (.../slots/state/<slot>/cli-runtimes/v1/<chat>/...), else "". It is never
// shared between accounts: one person's agent could change a program another runs.
// The slot can write its state folder, so a tool-cache that is a link (or a file) is
// refused: granting it would widen the sandbox to wherever it points.
func SlotToolCacheDir(privateHome string) string {
	if strings.TrimSpace(privateHome) == "" {
		return ""
	}
	parts := strings.Split(filepath.Clean(privateHome), string(filepath.Separator))
	for i := 0; i+4 < len(parts); i++ {
		if parts[i] != "slots" || parts[i+1] != "state" || parts[i+3] != "cli-runtimes" || parts[i+4] != "v1" {
			continue
		}
		dir := strings.Join(append(append([]string{}, parts[:i+3]...), SlotToolCacheName), string(filepath.Separator))
		if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
			return ""
		}
		return dir
	}
	return ""
}

// slotToolCacheEnvironment points the package managers and tools that follow these
// variables at the shared cache. Config, logins and history stay in the private home.
func slotToolCacheEnvironment(dir string) map[string]string {
	return map[string]string{
		"XDG_CACHE_HOME":           dir,
		"npm_config_cache":         filepath.Join(dir, "npm"),
		"PIP_CACHE_DIR":            filepath.Join(dir, "pip"),
		"UV_CACHE_DIR":             filepath.Join(dir, "uv"),
		"PLAYWRIGHT_BROWSERS_PATH": filepath.Join(dir, "ms-playwright"),
	}
}
