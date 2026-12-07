package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Real failure: "Install Codex" on a Mac whose Node came from the .pkg installer failed with
// EACCES on /usr/local/lib/node_modules. A non-writable global folder must install into ~/.local;
// a writable one keeps npm's own prefix; non-npm installers are untouched.
func TestNPMInstallUsesUserPrefixWhenGlobalNotWritable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	readOnly := t.TempDir()
	if err := os.MkdirAll(filepath.Join(readOnly, "lib", "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(readOnly, "lib", "node_modules"), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(readOnly, "lib", "node_modules"), 0o755) })
	if os.Geteuid() == 0 {
		t.Skip("root can write a 0555 folder")
	}
	writable := t.TempDir()

	original := npmGlobalPrefix
	t.Cleanup(func() { npmGlobalPrefix = original })

	npmGlobalPrefix = func(context.Context) (string, error) { return readOnly, nil }
	env := npmInstallPrefixEnv("pi-cli", "npm install -g @earendil-works/pi-coding-agent@latest")
	want := "NPM_CONFIG_PREFIX=" + filepath.Join(home, ".local")
	if len(env) != 1 || env[0] != want {
		t.Fatalf("read-only global prefix: env = %v, want [%s]", env, want)
	}

	npmGlobalPrefix = func(context.Context) (string, error) { return writable, nil }
	if env := npmInstallPrefixEnv("pi-cli", "npm install -g @earendil-works/pi-coding-agent@latest"); env != nil {
		t.Fatalf("writable global prefix: env = %v, want npm's own prefix", env)
	}

	if env := npmInstallPrefixEnv("codex-cli", "curl -fsSL https://chatgpt.com/codex/install.sh | CODEX_NON_INTERACTIVE=1 sh"); env != nil {
		t.Fatalf("vendor installer: env = %v, want none", env)
	}
}
