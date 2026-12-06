package main

import (
	"os"
	"path/filepath"
	"testing"
)

// PLAT-856-434: standalone updater must not mutate the CLI inside an app.
func TestDesktopBundleRecognizesLinkedCLIOnlyInsideApp(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "AgentWorks.app")
	cli := filepath.Join(app, "Contents", "Resources", "bin", "agentworks")
	if err := os.MkdirAll(filepath.Dir(cli), 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{cli, filepath.Join(app, "Contents", "Info.plist")} {
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "agentworks")
	if err := os.Symlink(cli, link); err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(app)
	if got := desktopBundle(link); got != want {
		t.Fatalf("linked bundle = %q, want %q", got, want)
	}
	standalone := filepath.Join(root, "standalone")
	if err := os.WriteFile(standalone, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if got := desktopBundle(standalone); got != "" {
		t.Fatalf("standalone treated as bundle: %q", got)
	}

	linuxApp := filepath.Join(root, "linux-app")
	linuxCLI := filepath.Join(linuxApp, "resources", "bin", "agentworks")
	if err := os.MkdirAll(filepath.Dir(linuxCLI), 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{linuxCLI, filepath.Join(linuxApp, "resources", "app.asar")} {
		if err := os.WriteFile(p, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	wantLinux, _ := filepath.EvalSymlinks(linuxApp)
	if got := desktopBundle(linuxCLI); got != wantLinux {
		t.Fatalf("linux bundle = %q, want %q", got, wantLinux)
	}

	winApp := filepath.Join(root, "win-app")
	winCLI := filepath.Join(winApp, "resources", "bin", "agentworks.exe")
	if err := os.MkdirAll(filepath.Dir(winCLI), 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{winCLI, filepath.Join(winApp, "resources", "app.asar")} {
		if err := os.WriteFile(p, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	wantWin, _ := filepath.EvalSymlinks(winApp)
	if got := desktopBundle(winCLI); got != wantWin {
		t.Fatalf("win bundle = %q, want %q", got, wantWin)
	}
}
