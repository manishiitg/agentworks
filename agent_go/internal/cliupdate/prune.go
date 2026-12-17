package cliupdate

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// versionStores are the self-updaters that download each release beside the
// previous ones and never delete the old ones (cursor-agent keeps every
// release, ~0.5 GB each). Only these exact layouts are pruned: a generic
// "versions" directory can be a node version manager's installs.
var versionStores = map[string]string{
	"cursor-agent": filepath.Join("cursor-agent", "versions"),
	"claude":       filepath.Join("claude", "versions"),
}

// runningCommandLines lists every process's command line; a release a live
// chat still runs must survive the prune. Replaced in tests.
var runningCommandLines = func(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axww", "-o", "args=").Output()
	return string(out), err
}

// symlinkChainPaths walks every hop starting at executable (canonicalizing each
// hop's parent directory without dereferencing the hop itself) and appends the
// final EvalSymlinks path. Keeping every hop prevents multi-hop layouts such as
// Claude Code 2.1.351's macOS bundle chain:
//
//	bin/claude -> versions/2.1.351 -> versions/bundles/2.1.351@<hash>/claude.app/Contents/MacOS/claude
//
// from losing the intermediate versions/2.1.351 symlink (#8678).
func symlinkChainPaths(executable, resolved string) []string {
	seen := make(map[string]struct{})
	var paths []string
	add := func(p string) {
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		paths = append(paths, p)
	}

	cur := filepath.Clean(executable)
	for hop := 0; hop < 32; hop++ {
		add(cur)
		if parent, err := filepath.EvalSymlinks(filepath.Dir(cur)); err == nil {
			add(filepath.Join(parent, filepath.Base(cur)))
		}
		target, err := os.Readlink(cur)
		if err != nil {
			break
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(cur), target)
		}
		cur = filepath.Clean(target)
	}
	add(resolved)
	return paths
}

// childUnderDir returns the first path segment of p directly inside dir, or "".
func childUnderDir(dir, p string) string {
	prefix := dir + string(filepath.Separator)
	if !strings.HasPrefix(p, prefix) {
		return ""
	}
	rest := p[len(prefix):]
	seg := strings.SplitN(rest, string(filepath.Separator), 2)[0]
	if seg == "" || seg == "." || seg == ".." {
		return ""
	}
	return seg
}

// pruneOldVersions keeps the release referenced by executable (including every
// intermediate symlink hop in its chain) and any release a running process
// still uses. For bundle layouts (versions/bundles/<bundle>/...), stale
// sibling bundles are also pruned while keeping active/in-use bundles.
// Returns the removed release names.
func pruneOldVersions(ctx context.Context, provider, executable string) ([]string, error) {
	store, ok := versionStores[provider]
	if !ok || executable == "" {
		return nil, nil
	}
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return nil, nil
	}
	marker := string(filepath.Separator) + store + string(filepath.Separator)
	i := strings.Index(resolved, marker)
	if i < 0 {
		return nil, nil
	}
	versionsDir := resolved[:i+len(marker)-1]
	chain := symlinkChainPaths(executable, resolved)

	keep := make(map[string]bool)
	for _, p := range chain {
		if seg := childUnderDir(versionsDir, p); seg != "" {
			keep[seg] = true
		}
	}
	if len(keep) == 0 {
		return nil, nil
	}

	entries, err := os.ReadDir(versionsDir)
	if err != nil {
		return nil, err
	}
	var stale []string
	for _, entry := range entries {
		if name := entry.Name(); !keep[name] && !strings.HasPrefix(name, ".") {
			stale = append(stale, name)
		}
	}

	// Check whether the resolved binary lives inside versions/bundles/<bundle>/...
	bundlesDir := filepath.Join(versionsDir, "bundles")
	keepBundles := make(map[string]bool)
	for _, p := range chain {
		if seg := childUnderDir(bundlesDir, p); seg != "" {
			keepBundles[seg] = true
		}
	}
	var bundleEntries []os.DirEntry
	if len(keepBundles) > 0 {
		if list, readErr := os.ReadDir(bundlesDir); readErr == nil {
			bundleEntries = list
		}
	}

	if len(stale) == 0 && len(bundleEntries) <= len(keepBundles) {
		return nil, nil
	}
	running, err := runningCommandLines(ctx)
	if err != nil {
		return nil, nil // cannot prove a release is idle: keep everything
	}

	var removed []string
	var keptTopLevel []string
	for name := range keep {
		keptTopLevel = append(keptTopLevel, name)
	}
	for _, name := range stale {
		path := filepath.Join(versionsDir, name)
		if strings.Contains(running, path) {
			keptTopLevel = append(keptTopLevel, name)
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			return removed, err
		}
		removed = append(removed, name)
	}

	if len(bundleEntries) > 0 {
		// Protect any bundle referenced by a surviving top-level symlink (active or still running).
		for _, name := range keptTopLevel {
			if name == "bundles" {
				continue
			}
			if target, evalErr := filepath.EvalSymlinks(filepath.Join(versionsDir, name)); evalErr == nil {
				if seg := childUnderDir(bundlesDir, target); seg != "" {
					keepBundles[seg] = true
				}
			}
		}
		for _, entry := range bundleEntries {
			name := entry.Name()
			if keepBundles[name] || strings.HasPrefix(name, ".") {
				continue
			}
			path := filepath.Join(bundlesDir, name)
			if strings.Contains(running, path) {
				continue
			}
			if err := os.RemoveAll(path); err != nil {
				return removed, err
			}
			removed = append(removed, filepath.Join("bundles", name))
		}
	}

	return removed, nil
}
