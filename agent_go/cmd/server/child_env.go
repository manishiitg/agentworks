package server

import (
	"os"
	"runtime"
	"strings"
)

// minimalChildEnvBase lists the non-secret variables a spawned child may
// inherit. Each is carried over only when set in the parent.
var minimalChildEnvBase = []string{
	"PATH", "HOME", "TMPDIR", "TEMP", "TMP",
	"LANG", "LC_ALL", "LC_CTYPE",
	"TERM", "TZ", "USER", "LOGNAME", "SHELL",
	"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY",
	"http_proxy", "https_proxy", "no_proxy",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
}

// minimalChildEnvWindows lists additional non-secret OS and profile variables
// required by Windows PowerShell, vendor installers, and npm shims.
var minimalChildEnvWindows = []string{
	"USERPROFILE", "APPDATA", "LOCALAPPDATA",
	"SYSTEMROOT", "SystemRoot", "WINDIR", "COMSPEC", "ComSpec", "PATHEXT",
	"PROGRAMFILES", "ProgramFiles", "PROGRAMFILES(X86)", "ProgramFiles(x86)",
	"COMMONPROGRAMFILES", "HOMEDRIVE", "HOMEPATH", "PSMODULEPATH", "PSModulePath",
	"USERNAME", "OS", "PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS",
}

// minimalChildEnv builds an explicit environment for a spawned child process:
// the non-secret base above plus caller-supplied KEY=value extras. It never
// inherits the full parent environment, so server secrets and unrelated
// credentials stay out of children. Prefer it over cmd.Env = os.Environ()
// and over leaving cmd.Env nil (which also inherits everything).
func minimalChildEnv(extra ...string) []string {
	keys := minimalChildEnvBase
	if runtime.GOOS == "windows" {
		keys = append(append([]string{}, minimalChildEnvBase...), minimalChildEnvWindows...)
	}
	env := make([]string, 0, len(keys)+len(extra))
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		seenKey := key
		if runtime.GOOS == "windows" {
			seenKey = strings.ToUpper(key)
		}
		if seen[seenKey] {
			continue
		}
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
			seen[seenKey] = true
		}
	}
	return append(env, extra...)
}

// passthroughChildEnv copies the named variables from the parent environment
// when set. Use it only for values a child provably needs (a CLI's
// documented API key variable, tmux's socket directory), and prefer
// minimalChildEnv without passthrough everywhere else.
func passthroughChildEnv(names ...string) []string {
	var env []string
	for _, name := range names {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}
