package server

import (
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// npmGlobalPrefix asks the person's login shell where `npm install -g` puts packages. A variable so tests
// can stand in for npm.
var npmGlobalPrefix = func(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "/bin/bash", "-lc", "npm prefix -g").Output()
	return strings.TrimSpace(string(out)), err
}

// npmInstallPrefixEnv keeps an in-app `npm install -g` from failing with EACCES when Node came from the
// official macOS .pkg installer, whose global folder (/usr/local/lib/node_modules) belongs to root. When the
// global folder is writable npm installs there as before; otherwise it installs into ~/.local, whose bin
// folder CLI lookup already searches (runtimeFallbackDirsForOS) and whose prefix CLI self-updates keep
// (cliupdate.npmPrefixEnv). Never sudo.
func npmInstallPrefixEnv(provider, install string) []string {
	if !strings.HasPrefix(strings.TrimSpace(install), "npm install -g ") {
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
