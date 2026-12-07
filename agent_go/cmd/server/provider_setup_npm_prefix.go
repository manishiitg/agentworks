package server

import (
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/noderuntime"
)

// ensureProviderInstallNode makes Node/npm available before running an npm-based
// CLI install (Pi) on machines that lack system Node. Overridable in tests.
var ensureProviderInstallNode = noderuntime.EnsureDefault

// providerInstallMethod classifies an allowlisted install command for telemetry.
func providerInstallMethod(install string) string {
	if strings.HasPrefix(strings.TrimSpace(install), "npm install -g ") {
		return "npm"
	}
	return "vendor"
}

// managedNodeBinDir returns AgentWorks' active private Node bin folder on POSIX
// when it exists on disk, or "" otherwise.
func managedNodeBinDir() string {
	root := strings.TrimSpace(noderuntime.DefaultDir())
	if root == "" {
		return ""
	}
	binDir := filepath.Join(root, "current", "bin")
	if info, err := os.Stat(filepath.Join(binDir, "npm")); err == nil && !info.IsDir() {
		return binDir
	}
	return ""
}

// managedNodeFallbackScript prefixes a POSIX bash -lc command so app-managed
// Node/npm stays reachable if /etc/profile resets PATH on hosts without system npm.
func managedNodeFallbackScript(command string) (string, []string) {
	nodeBin := managedNodeBinDir()
	if nodeBin == "" {
		return command, nil
	}
	script := `if ! command -v npm >/dev/null 2>&1 && [ -d "$AGENTWORKS_NODE_BIN" ]; then export PATH="$AGENTWORKS_NODE_BIN:$PATH"; fi; ` + command
	return script, []string{"AGENTWORKS_NODE_BIN=" + nodeBin}
}

// npmGlobalPrefix asks the person's login shell where `npm install -g` puts packages.
// When the host has no system npm (for example Ubuntu with app-managed Node), it falls
// back to AgentWorks' private Node bin folder because /etc/profile on Linux can reset PATH.
// A variable so tests can stand in for npm.
var npmGlobalPrefix = func(ctx context.Context) (string, error) {
	script, extraEnv := managedNodeFallbackScript("npm prefix -g")
	cmd := exec.CommandContext(ctx, "/bin/bash", "-lc", script)
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// npmInstallPrefixEnv keeps an in-app `npm install -g` from failing with EACCES when Node came from the
// official macOS .pkg installer, whose global folder (/usr/local/lib/node_modules) belongs to root. When the
// global folder is writable npm installs there as before; otherwise it installs into ~/.local, whose bin
// folder CLI lookup already searches (runtimeFallbackDirsForOS) and whose prefix CLI self-updates keep
// (cliupdate.npmPrefixEnv). Never sudo.
func npmInstallPrefixEnv(provider, install string) []string {
	if providerInstallMethod(install) != "npm" {
		return nil
	}
	// On Windows, npm's default global prefix (%APPDATA%\npm) is per-user and writable;
	// setting a Unix ~/.local prefix would place .cmd shims outside %USERPROFILE%\.local\bin.
	if providerInstallHostOS == "windows" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	global, err := npmGlobalPrefix(ctx)
	reason := "global_not_writable"
	switch {
	case err != nil || global == "":
		reason = "global_prefix_unknown"
	case npmPrefixWritable(global):
		log.Printf("[PROVIDER_SETUP] event=npm_install provider=%s prefix=global global=%q reason=writable", provider, global)
		return nil
	}
	home, homeErr := os.UserHomeDir()
	if homeErr != nil || !filepath.IsAbs(home) {
		log.Printf("[PROVIDER_SETUP] event=npm_install provider=%s prefix=global global=%q reason=no_home", provider, global)
		return nil
	}
	user := filepath.Join(home, ".local")
	if err := os.MkdirAll(user, 0o755); err != nil {
		log.Printf("[PROVIDER_SETUP] event=npm_install provider=%s prefix=global global=%q reason=user_prefix_unavailable", provider, global)
		return nil
	}
	log.Printf("[PROVIDER_SETUP] event=npm_install provider=%s prefix=user global=%q reason=%s", provider, global, reason)
	return []string{"NPM_CONFIG_PREFIX=" + user}
}

// npmPrefixWritable says whether npm can add a package under prefix: lib/node_modules when it exists, else
// the prefix itself. It tries to create a file there, which also covers ACLs and read-only mounts.
func npmPrefixWritable(prefix string) bool {
	dir := filepath.Join(prefix, "lib", "node_modules")
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		dir = prefix
	}
	f, err := os.CreateTemp(dir, ".agentworks-write-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}
