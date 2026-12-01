package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// A Mac app opened from the Dock starts with a short PATH, and the person's login shell may not add the folders the
// coding CLIs install into (Cursor's installer puts cursor-agent in ~/.local/bin). A program that is installed there
// must not read as "not installed" (#5246), so the lookup also checks these folders and, when it finds the program,
// adds its folder to this process's PATH so the chat runtime, which looks the program up again, finds the same one.
var runtimeFallbackDirs = func() []string {
	dirs := []string{}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	if runtime.GOOS == "darwin" {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	return dirs
}

// cursorAppPaths are where the Cursor editor app lives on a Mac. The app does not include cursor-agent, which
// AgentWorks runs, so "Cursor is installed" and "cursor-agent not found" are both true for many people.
var cursorAppPaths = func() []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	paths := []string{"/Applications/Cursor.app"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		paths = append(paths, filepath.Join(home, "Applications", "Cursor.app"))
	}
	return paths
}

var runtimePathMu sync.Mutex

// lookupRuntimeBinary finds command on PATH, else in runtimeFallbackDirs (then adding that folder to PATH).
func lookupRuntimeBinary(command string) (string, error) {
	path, err := exec.LookPath(command)
	if err == nil {
		return path, nil
	}
	for _, dir := range runtimeFallbackDirs() {
		candidate := filepath.Join(dir, command)
		info, statErr := os.Stat(candidate)
		if statErr != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			continue
		}
		runtimePathMu.Lock()
		current := os.Getenv("PATH")
		if !pathListHas(current, dir) {
			if current == "" {
				os.Setenv("PATH", dir)
			} else {
				os.Setenv("PATH", current+string(os.PathListSeparator)+dir)
			}
		}
		runtimePathMu.Unlock()
		logOnChange("runtime_lookup|found_outside_path|"+command+"|"+dir,
			"[RUNTIME] event=found_outside_path program=%s dir=%s action=added_to_path", command, dir)
		return candidate, nil
	}
	return command, err
}

func pathListHas(list, dir string) bool {
	for _, entry := range filepath.SplitList(list) {
		if filepath.Clean(entry) == filepath.Clean(dir) {
			return true
		}
	}
	return false
}

// cursorAppInstalled reports whether the Cursor editor app is on this Mac (it is not the CLI).
func cursorAppInstalled() bool {
	for _, path := range cursorAppPaths() {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

// runtimeMissingMessage is what a person sees when a provider's program is missing. For Cursor it says which part
// is missing when the editor app is installed but its command-line tool is not.
func runtimeMissingMessage(provider, displayName string, onMac bool) string {
	where := ""
	if onMac {
		where = " on this Mac"
	}
	if normalizeManagedProvider(provider) == "cursor-cli" && cursorAppInstalled() {
		return "The Cursor app is installed, but AgentWorks needs the Cursor CLI (cursor-agent), which the app doesn't include. Install it in Settings → AI accounts."
	}
	return strings.TrimSpace(displayName) + " is not installed" + where + ". Install it in Settings → AI accounts."
}
