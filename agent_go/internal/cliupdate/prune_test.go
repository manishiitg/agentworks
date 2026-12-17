package cliupdate

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPruneOldVersionsClassicSingleHopLayout(t *testing.T) {
	origRunning := runningCommandLines
	t.Cleanup(func() { runningCommandLines = origRunning })
	runningCommandLines = func(context.Context) (string, error) { return "", nil }

	root := t.TempDir()
	binDir := filepath.Join(root, ".local", "bin")
	versionsDir := filepath.Join(root, ".local", "share", "claude", "versions")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(versionsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	oldBin := filepath.Join(versionsDir, "2.1.347")
	activeBin := filepath.Join(versionsDir, "2.1.348")
	if err := os.WriteFile(oldBin, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(activeBin, []byte("active"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(binDir, "claude")
	if err := os.Symlink(activeBin, link); err != nil {
		t.Fatal(err)
	}

	removed, err := pruneOldVersions(context.Background(), "claude", link)
	if err != nil {
		t.Fatalf("pruneOldVersions error: %v", err)
	}
	if !slices.Equal(removed, []string{"2.1.347"}) {
		t.Fatalf("removed = %v, want [2.1.347]", removed)
	}
	if _, err := filepath.EvalSymlinks(link); err != nil {
		t.Fatalf("executable became unresolvable after prune: %v", err)
	}
	if _, err := os.Stat(oldBin); !os.IsNotExist(err) {
		t.Fatalf("old release still exists")
	}
}

func TestPruneOldVersionsPreservesClaudeBundleTwoHopSymlinkChain(t *testing.T) {
	origRunning := runningCommandLines
	t.Cleanup(func() { runningCommandLines = origRunning })
	runningCommandLines = func(context.Context) (string, error) { return "", nil }

	root := t.TempDir()
	binDir := filepath.Join(root, ".local", "bin")
	versionsDir := filepath.Join(root, ".local", "share", "claude", "versions")
	activeBundleBin := filepath.Join(versionsDir, "bundles", "2.1.351@abc123", "claude.app", "Contents", "MacOS", "claude")
	staleBundleBin := filepath.Join(versionsDir, "bundles", "2.1.350@old999", "claude.app", "Contents", "MacOS", "claude")
	for _, p := range []string{binDir, filepath.Dir(activeBundleBin), filepath.Dir(staleBundleBin)} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(activeBundleBin, []byte("active-bundle"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staleBundleBin, []byte("stale-bundle"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldFlat := filepath.Join(versionsDir, "2.1.348")
	if err := os.WriteFile(oldFlat, []byte("old-flat"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 2-hop symlink chain used by Claude Code 2.1.351 on macOS (#8678):
	// bin/claude -> versions/2.1.351 -> versions/bundles/2.1.351@abc123/claude.app/Contents/MacOS/claude
	midLink := filepath.Join(versionsDir, "2.1.351")
	if err := os.Symlink(activeBundleBin, midLink); err != nil {
		t.Fatal(err)
	}
	binLink := filepath.Join(binDir, "claude")
	if err := os.Symlink(midLink, binLink); err != nil {
		t.Fatal(err)
	}

	removed, err := pruneOldVersions(context.Background(), "claude", binLink)
	if err != nil {
		t.Fatalf("pruneOldVersions error: %v", err)
	}
	wantRemoved := []string{"2.1.348", filepath.Join("bundles", "2.1.350@old999")}
	if !slices.Equal(removed, wantRemoved) {
		t.Fatalf("removed = %v, want %v", removed, wantRemoved)
	}
	if _, err := os.Lstat(midLink); err != nil {
		t.Fatalf("intermediate symlink versions/2.1.351 was deleted: %v", err)
	}
	if resolved, err := filepath.EvalSymlinks(binLink); err != nil {
		t.Fatalf("bin/claude became dangling after prune: %v", err)
	} else if expected, _ := filepath.EvalSymlinks(activeBundleBin); resolved != expected {
		t.Fatalf("resolved = %q, want %q", resolved, expected)
	}
	if _, err := os.Stat(oldFlat); !os.IsNotExist(err) {
		t.Fatalf("old flat release 2.1.348 should have been pruned")
	}
	if _, err := os.Stat(filepath.Join(versionsDir, "bundles", "2.1.350@old999")); !os.IsNotExist(err) {
		t.Fatalf("stale bundle 2.1.350@old999 should have been pruned")
	}
}

func TestPruneOldVersionsKeepsBundleUsedByRunningRelease(t *testing.T) {
	origRunning := runningCommandLines
	t.Cleanup(func() { runningCommandLines = origRunning })

	root := t.TempDir()
	binDir := filepath.Join(root, ".local", "bin")
	versionsDir := filepath.Join(root, ".local", "share", "claude", "versions")
	activeBundleBin := filepath.Join(versionsDir, "bundles", "2.1.352@new", "claude.app", "Contents", "MacOS", "claude")
	inUseBundleBin := filepath.Join(versionsDir, "bundles", "2.1.351@running", "claude.app", "Contents", "MacOS", "claude")
	for _, p := range []string{binDir, filepath.Dir(activeBundleBin), filepath.Dir(inUseBundleBin)} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(activeBundleBin, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inUseBundleBin, []byte("running"), 0o755); err != nil {
		t.Fatal(err)
	}
	midActive := filepath.Join(versionsDir, "2.1.352")
	midInUse := filepath.Join(versionsDir, "2.1.351")
	if err := os.Symlink(activeBundleBin, midActive); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(inUseBundleBin, midInUse); err != nil {
		t.Fatal(err)
	}
	binLink := filepath.Join(binDir, "claude")
	if err := os.Symlink(midActive, binLink); err != nil {
		t.Fatal(err)
	}

	resolvedMidInUse, err := filepath.EvalSymlinks(filepath.Dir(midInUse))
	if err != nil {
		t.Fatal(err)
	}
	runningCommandLines = func(context.Context) (string, error) {
		return filepath.Join(resolvedMidInUse, "2.1.351") + " --print", nil
	}

	removed, err := pruneOldVersions(context.Background(), "claude", binLink)
	if err != nil {
		t.Fatalf("pruneOldVersions error: %v", err)
	}
	if len(removed) != 0 {
		t.Fatalf("removed = %v, want empty while 2.1.351 is still running", removed)
	}
	if _, err := os.Stat(inUseBundleBin); err != nil {
		t.Fatalf("running release bundle was removed: %v", err)
	}
}
