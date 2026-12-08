package server

import (
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// runtimeLookupHostOS is the host OS used for fallback path discovery (overridable in tests).
var runtimeLookupHostOS = runtime.GOOS

func isAbsoluteFallbackDir(dir string) bool {
	cleaned := strings.TrimSpace(dir)
	if cleaned == "" {
		return false
	}
	if strings.Contains(cleaned, "..") {
		for _, part := range strings.FieldsFunc(cleaned, func(r rune) bool { return r == '/' || r == '\\' }) {
			if part == ".." {
				return false
			}
		}
	}
	if filepath.IsAbs(cleaned) {
		return true
	}
	// Recognize Windows drive-letter paths (e.g. C:\Users\...) even during cross-OS tests on Linux/macOS.
	if len(cleaned) >= 3 && ((cleaned[0] >= 'A' && cleaned[0] <= 'Z') || (cleaned[0] >= 'a' && cleaned[0] <= 'z')) && cleaned[1] == ':' && (cleaned[2] == '\\' || cleaned[2] == '/') {
		return true
	}
	return false
}

func fixedEnvDir(envName string) string {
	val := strings.TrimSpace(os.Getenv(envName))
	if val == "" {
		return ""
	}
	if !isAbsoluteFallbackDir(val) {
		log.Printf("[RUNTIME] event=fallback_dir_refused env=%s reason=not_absolute", envName)
		return ""
	}
	return filepath.Clean(val)
}

func runtimeFallbackDirsForOS(goos string) []string {
	dirs := []string{}
	if goos == "windows" {
		if appData := fixedEnvDir("APPDATA"); appData != "" {
			dirs = append(dirs, filepath.Join(appData, "npm"))
		}
		if localAppData := fixedEnvDir("LOCALAPPDATA"); localAppData != "" {
			dirs = append(dirs,
				filepath.Join(localAppData, "agentworks"),
				filepath.Join(localAppData, "Programs", "OpenAI", "Codex", "bin"),
				filepath.Join(localAppData, "agy", "bin"),
				filepath.Join(localAppData, "Programs", "muse"),
				filepath.Join(localAppData, "Programs", "cursor-agent"),
				filepath.Join(localAppData, "Microsoft", "WinGet", "Links"),
				filepath.Join(localAppData, "Volta", "bin"),
				filepath.Join(localAppData, "pnpm"),
			)
		}
		if userProfile := fixedEnvDir("USERPROFILE"); userProfile != "" {
			dirs = append(dirs,
				filepath.Join(userProfile, ".local", "bin"),
				filepath.Join(userProfile, ".bun", "bin"),
				filepath.Join(userProfile, "scoop", "shims"),
			)
		}
		return dirs
	}
	if home, err := os.UserHomeDir(); err == nil && isAbsoluteFallbackDir(home) {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	if goos == "darwin" {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	return dirs
}

// A desktop app launched from Dock/Start Menu can start with a short PATH, and
// the login shell may not add folders where coding CLIs install (e.g. ~/.local/bin
// on Unix or %APPDATA%\npm on Windows). Check only fixed absolute directories so
// installed programs do not read as missing (#5246), never cwd or workspace folders.
var runtimeFallbackDirs = func() []string {
	return runtimeFallbackDirsForOS(runtimeLookupHostOS)
}

// cursorAppPaths are where the Cursor editor app lives on a Mac. The app does not include cursor-agent, which
// AgentWorks runs, so "Cursor is installed" and "cursor-agent not found" are both true for many people.
var cursorAppPaths = func() []string {
	if runtimeLookupHostOS != "darwin" {
		return nil
	}
	paths := []string{"/Applications/Cursor.app"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		paths = append(paths, filepath.Join(home, "Applications", "Cursor.app"))
	}
	return paths
}

var runtimePathMu sync.Mutex

func runtimeCandidateNames(command, goos string) []string {
	if goos != "windows" {
		return []string{command}
	}
	lower := strings.ToLower(command)
	if strings.HasSuffix(lower, ".exe") || strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat") {
		return []string{command}
	}
	return []string{command + ".exe", command + ".cmd", command + ".bat", command}
}

func findInFallbackDir(dir, command, goos string) (string, bool) {
	for _, name := range runtimeCandidateNames(command, goos) {
		candidate := filepath.Join(dir, name)
		info, statErr := os.Stat(candidate)
		if statErr != nil || info.IsDir() {
			continue
		}
		if goos != "windows" && info.Mode()&0o111 == 0 {
			continue
		}
		return candidate, true
	}
	return "", false
}

// lookupRuntimeBinary finds command on PATH, else in runtimeFallbackDirs (then adding that folder to PATH).
// Go's exec.ErrDot refusal is always preserved: a program in the working directory is never accepted.
func lookupRuntimeBinary(command string) (string, error) {
	path, err := exec.LookPath(command)
	if err == nil {
		return path, nil
	}
	if errors.Is(err, exec.ErrDot) {
		log.Printf("[RUNTIME] event=lookup_refused program=%s reason=err_dot", command)
		return command, err
	}
	for _, dir := range runtimeFallbackDirs() {
		if !isAbsoluteFallbackDir(dir) {
			log.Printf("[RUNTIME] event=fallback_dir_refused reason=not_absolute")
			continue
		}
		candidate, ok := findInFallbackDir(dir, command, runtimeLookupHostOS)
		if !ok {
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

// localHostComputerLabelForOS returns the plain-language label for the host
// computer ("this Mac", "this PC", or "this computer").
func localHostComputerLabelForOS(goos string) string {
	switch goos {
	case "windows":
		return "this PC"
	case "darwin":
		return "this Mac"
	default:
		return "this computer"
	}
}

func localHostComputerLabel() string {
	return localHostComputerLabelForOS(runtimeLookupHostOS)
}

// runtimeMissingMessage is what a person sees when a provider's program is missing. For Cursor it says which part
// is missing when the editor app is installed but its command-line tool is not.
func runtimeMissingMessage(provider, displayName string, onLocalDesktop bool) string {
	name := strings.TrimSpace(displayName)
	where := ""
	if onLocalDesktop {
		where = " on " + localHostComputerLabel()
	}
	if normalizeManagedProvider(provider) == "cursor-cli" && cursorAppInstalled() {
		return "The Cursor app is installed, but AgentWorks needs the Cursor CLI (cursor-agent), which the app doesn't include. Install it in Settings → AI accounts."
	}
	if onLocalDesktop && runtimeLookupHostOS == "windows" {
		if cmd := providerInstallCommandForOS(provider, "windows"); cmd != "" {
			return name + " is not installed on this PC. Install it in PowerShell (" + cmd + ") or view setup in Settings → AI accounts."
		}
		return name + " does not have a native Windows installer. Use an online/server project or switch to an installed CLI."
	}
	return name + " is not installed" + where + ". Install it in Settings → AI accounts."
}

// queryRuntimeMissingMessage is the refusal when a chat's coding CLI is not installed where the chat runs.
func queryRuntimeMissingMessage(provider string) string {
	return providerLabel(normalizeManagedProvider(provider)) + " isn't installed on this machine, so this chat can't run. Pick an AI tool that is installed here in the model menu, or set one up for this machine."
}
