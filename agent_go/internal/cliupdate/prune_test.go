package cliupdate

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestIsVersionReleaseName(t *testing.T) {
	valid := []string{
		"2.1.351",
		"2.1.351-beta.1",
		"2.1.351@f4f43b9b4fde.4ec36ce3",
		"2026.12.15-99da7c2",
		"2026.12",
	}
	for _, name := range valid {
		if !isVersionReleaseName(name) {
			t.Errorf("isVersionReleaseName(%q) = false, want true", name)
		}
	}
	invalid := []string{
		"bundles",
		"cache",
		"metadata",
		"locks",
		"latest",
		"current",
		"state.json",
		".tmp-123",
		"README.md",
		"",
	}
	for _, name := range invalid {
		if isVersionReleaseName(name) {
			t.Errorf("isVersionReleaseName(%q) = true, want false", name)
		}
	}
}

func TestPruneOldVersionsKeepsOnePriorAndSidecarsClassicLayout(t *testing.T) {
	origRunning := runningCommandLines
	t.Cleanup(func() { runningCommandLines = origRunning })
	runningCommandLines = func(context.Context) (string, error) { return "", nil }

	root := t.TempDir()
	binDir := filepath.Join(root, ".local", "bin")
	versionsDir := filepath.Join(root, ".local", "share", "claude", "versions")
	sidecarDir := filepath.Join(versionsDir, "cache")
	for _, dir := range []string{binDir, versionsDir, sidecarDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	oldestBin := filepath.Join(versionsDir, "2.1.346")
	priorBin := filepath.Join(versionsDir, "2.1.347")
	activeBin := filepath.Join(versionsDir, "2.1.348")
	sidecarFile := filepath.Join(versionsDir, "metadata.json")
	for _, f := range []string{oldestBin, priorBin, activeBin, sidecarFile} {
		if err := os.WriteFile(f, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	_ = os.Chtimes(oldestBin, now.Add(-3*time.Hour), now.Add(-3*time.Hour))
	_ = os.Chtimes(priorBin, now.Add(-2*time.Hour), now.Add(-2*time.Hour))
	_ = os.Chtimes(activeBin, now.Add(-1*time.Hour), now.Add(-1*time.Hour))

	link := filepath.Join(binDir, "claude")
	if err := os.Symlink(activeBin, link); err != nil {
		t.Fatal(err)
	}

	removed, err := pruneOldVersions(context.Background(), "claude", link)
	if err != nil {
		t.Fatalf("pruneOldVersions error: %v", err)
	}
	if !slices.Equal(removed, []string{"2.1.346"}) {
		t.Fatalf("removed = %v, want [2.1.346]", removed)
	}
	if _, err := filepath.EvalSymlinks(link); err != nil {
		t.Fatalf("executable became unresolvable after prune: %v", err)
	}
	if _, err := os.Stat(priorBin); err != nil {
		t.Fatalf("prior release 2.1.347 should be kept: %v", err)
	}
	if _, err := os.Stat(sidecarDir); err != nil {
		t.Fatalf("non-version sidecar dir cache/ should be kept: %v", err)
	}
	if _, err := os.Stat(sidecarFile); err != nil {
		t.Fatalf("non-version sidecar file metadata.json should be kept: %v", err)
	}
	if _, err := os.Stat(oldestBin); !os.IsNotExist(err) {
		t.Fatalf("oldest release 2.1.346 should have been pruned")
	}
}

func TestPruneOldVersionsCursorDateVersions(t *testing.T) {
	origRunning := runningCommandLines
	t.Cleanup(func() { runningCommandLines = origRunning })
	runningCommandLines = func(context.Context) (string, error) { return "", nil }

	root := t.TempDir()
	binDir := filepath.Join(root, ".local", "bin")
	versionsDir := filepath.Join(root, ".local", "share", "cursor-agent", "versions")
	releases := []string{"2026.12.01-aaa1111", "2026.12.10-bbb2222", "2026.12.15-ccc3333"}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for idx, rel := range releases {
		dir := filepath.Join(versionsDir, rel)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cursor-agent"), []byte("bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(time.Duration(idx-3) * time.Hour)
		_ = os.Chtimes(dir, ts, ts)
	}
	if err := os.MkdirAll(filepath.Join(versionsDir, "cache"), 0o755); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(binDir, "cursor-agent")
	if err := os.Symlink(filepath.Join(versionsDir, "2026.12.15-ccc3333", "cursor-agent"), link); err != nil {
		t.Fatal(err)
	}

	removed, err := pruneOldVersions(context.Background(), "cursor-agent", link)
	if err != nil {
		t.Fatalf("pruneOldVersions error: %v", err)
	}
	if !slices.Equal(removed, []string{"2026.12.01-aaa1111"}) {
		t.Fatalf("removed = %v, want [2026.12.01-aaa1111]", removed)
	}
	if _, err := os.Stat(filepath.Join(versionsDir, "2026.12.10-bbb2222")); err != nil {
		t.Fatalf("prior cursor-agent release should be kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(versionsDir, "cache")); err != nil {
		t.Fatalf("cursor-agent sidecar cache/ should be kept: %v", err)
	}
}

func TestPruneOldVersionsPreservesClaudeBundleTwoHopAndOnePrior(t *testing.T) {
	origRunning := runningCommandLines
	t.Cleanup(func() { runningCommandLines = origRunning })
	runningCommandLines = func(context.Context) (string, error) { return "", nil }

	root := t.TempDir()
	binDir := filepath.Join(root, ".local", "bin")
	versionsDir := filepath.Join(root, ".local", "share", "claude", "versions")
	activeBundleBin := filepath.Join(versionsDir, "bundles", "2.1.352@abc123", "claude.app", "Contents", "MacOS", "claude")
	priorBundleBin := filepath.Join(versionsDir, "bundles", "2.1.351@prev456", "claude.app", "Contents", "MacOS", "claude")
	staleBundleBin := filepath.Join(versionsDir, "bundles", "2.1.350@old999", "claude.app", "Contents", "MacOS", "claude")
	bundleSidecar := filepath.Join(versionsDir, "bundles", "cache")
	for _, p := range []string{binDir, filepath.Dir(activeBundleBin), filepath.Dir(priorBundleBin), filepath.Dir(staleBundleBin), bundleSidecar} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{activeBundleBin, priorBundleBin, staleBundleBin} {
		if err := os.WriteFile(f, []byte("bundle"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldFlat := filepath.Join(versionsDir, "2.1.348")
	if err := os.WriteFile(oldFlat, []byte("old-flat"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 2-hop symlink chain used by Claude Code 2.1.351+ on macOS (#8678):
	// bin/claude -> versions/2.1.352 -> versions/bundles/2.1.352@abc123/claude.app/Contents/MacOS/claude
	// Create links in chronological install order so Lstat ModTime matches real upgrades.
	midStale := filepath.Join(versionsDir, "2.1.350")
	if err := os.Symlink(staleBundleBin, midStale); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	midPrior := filepath.Join(versionsDir, "2.1.351")
	if err := os.Symlink(priorBundleBin, midPrior); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	midActive := filepath.Join(versionsDir, "2.1.352")
	if err := os.Symlink(activeBundleBin, midActive); err != nil {
		t.Fatal(err)
	}
	binLink := filepath.Join(binDir, "claude")
	if err := os.Symlink(midActive, binLink); err != nil {
		t.Fatal(err)
	}

	removed, err := pruneOldVersions(context.Background(), "claude", binLink)
	if err != nil {
		t.Fatalf("pruneOldVersions error: %v", err)
	}
	wantRemoved := []string{"2.1.348", "2.1.350", filepath.Join("bundles", "2.1.350@old999")}
	if !slices.Equal(removed, wantRemoved) {
		t.Fatalf("removed = %v, want %v", removed, wantRemoved)
	}
	if _, err := os.Lstat(midActive); err != nil {
		t.Fatalf("active intermediate symlink versions/2.1.352 was deleted: %v", err)
	}
	if _, err := os.Lstat(midPrior); err != nil {
		t.Fatalf("prior intermediate symlink versions/2.1.351 was deleted: %v", err)
	}
	if _, err := os.Stat(priorBundleBin); err != nil {
		t.Fatalf("prior bundle 2.1.351@prev456 was deleted: %v", err)
	}
	if _, err := os.Stat(bundleSidecar); err != nil {
		t.Fatalf("bundle sidecar cache/ was deleted: %v", err)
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

func TestPruneOldVersionsKeepsBundleUsedByOlderRunningRelease(t *testing.T) {
	origRunning := runningCommandLines
	t.Cleanup(func() { runningCommandLines = origRunning })

	root := t.TempDir()
	binDir := filepath.Join(root, ".local", "bin")
	versionsDir := filepath.Join(root, ".local", "share", "claude", "versions")
	activeBundleBin := filepath.Join(versionsDir, "bundles", "2.1.353@new", "claude.app", "Contents", "MacOS", "claude")
	priorBundleBin := filepath.Join(versionsDir, "bundles", "2.1.352@prior", "claude.app", "Contents", "MacOS", "claude")
	inUseBundleBin := filepath.Join(versionsDir, "bundles", "2.1.351@running", "claude.app", "Contents", "MacOS", "claude")
	staleBundleBin := filepath.Join(versionsDir, "bundles", "2.1.350@stale", "claude.app", "Contents", "MacOS", "claude")
	for _, p := range []string{binDir, filepath.Dir(activeBundleBin), filepath.Dir(priorBundleBin), filepath.Dir(inUseBundleBin), filepath.Dir(staleBundleBin)} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{activeBundleBin, priorBundleBin, inUseBundleBin, staleBundleBin} {
		if err := os.WriteFile(f, []byte("bin"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	midActive := filepath.Join(versionsDir, "2.1.353")
	midPrior := filepath.Join(versionsDir, "2.1.352")
	midInUse := filepath.Join(versionsDir, "2.1.351")
	midStale := filepath.Join(versionsDir, "2.1.350")
	for _, pair := range [][2]string{
		{staleBundleBin, midStale},
		{inUseBundleBin, midInUse},
		{priorBundleBin, midPrior},
		{activeBundleBin, midActive},
	} {
		if err := os.Symlink(pair[0], pair[1]); err != nil {
			t.Fatal(err)
		}
		time.Sleep(15 * time.Millisecond)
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
	wantRemoved := []string{"2.1.350", filepath.Join("bundles", "2.1.350@stale")}
	if !slices.Equal(removed, wantRemoved) {
		t.Fatalf("removed = %v, want %v", removed, wantRemoved)
	}
	if _, err := os.Stat(inUseBundleBin); err != nil {
		t.Fatalf("running release bundle was removed: %v", err)
	}
	if _, err := os.Stat(priorBundleBin); err != nil {
		t.Fatalf("prior release bundle was removed: %v", err)
	}
}

func TestSelectPriorReleasesTieBreaksByVersion(t *testing.T) {
	dir := t.TempDir()
	sameTime := time.Now().Truncate(time.Second)
	names := []string{"2.1.9", "2.1.10", "2.1.2"}
	for _, name := range names {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, sameTime, sameTime); err != nil {
			t.Fatal(err)
		}
	}
	kept, removable := selectPriorReleases(dir, names, 1)
	if !slices.Equal(kept, []string{"2.1.10"}) {
		t.Fatalf("kept = %v, want [2.1.10]", kept)
	}
	if !slices.Equal(removable, []string{"2.1.2", "2.1.9"}) {
		t.Fatalf("removable = %v, want [2.1.2 2.1.9]", removable)
	}
}
