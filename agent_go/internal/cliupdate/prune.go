package cliupdate

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// keepPriorReleases is the number of previous releases kept alongside the
// active release. Keeping one prior release protects chats launched through a
// symlink just before an upgrade (whose ps argv[0] does not contain the version
// path) and allows quick rollback, while still capping disk use at 2 releases.
const keepPriorReleases = 1

// versionStores are the self-updaters that download each release beside the
// previous ones and never delete the old ones (cursor-agent keeps every
// release, ~0.5 GB each). Only these exact layouts are pruned: a generic
// "versions" directory can be a node version manager's installs.
var versionStores = map[string]string{
	"cursor-agent": filepath.Join("cursor-agent", "versions"),
	"claude":       filepath.Join("claude", "versions"),
}

// versionReleaseNameRe matches release names used by supported CLI version
// stores, such as semver ("2.1.351"), macOS bundles ("2.1.351@f4f43b9b.4ec3"),
// and date-based releases ("2026.12.15-99da7c2"). Non-version sidecar entries
// ("bundles", "cache", "metadata", dotfiles, etc.) never match and are never
// deleted.
var versionReleaseNameRe = regexp.MustCompile(`^[0-9]+\.[0-9]+(\.[0-9]+)?([-.@+][0-9A-Za-z._-]+)*$`)

func isVersionReleaseName(name string) bool {
	return versionReleaseNameRe.MatchString(name)
}

// compareVersionNames compares two version-like names numerically by their
// leading dot-separated integer segments, falling back to string order.
func compareVersionNames(a, b string) int {
	pa := leadingVersionNums(a)
	pb := leadingVersionNums(b)
	n := len(pa)
	if len(pb) < n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	if len(pa) != len(pb) {
		if len(pa) < len(pb) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

func leadingVersionNums(name string) []int {
	end := 0
	for end < len(name) && ((name[end] >= '0' && name[end] <= '9') || name[end] == '.') {
		end++
	}
	parts := strings.Split(strings.TrimSuffix(name[:end], "."), ".")
	nums := make([]int, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		v, err := strconv.Atoi(part)
		if err != nil {
			break
		}
		nums = append(nums, v)
	}
	return nums
}

// selectPriorReleases splits stale release candidates in dir into the newest
// maxKeep entries to preserve (by Lstat ModTime descending, tie-breaking by
// version descending) and the remaining older entries eligible for removal.
func selectPriorReleases(dir string, candidates []string, maxKeep int) (kept, removable []string) {
	if len(candidates) == 0 {
		return nil, nil
	}
	type item struct {
		name    string
		modTime time.Time
	}
	items := make([]item, 0, len(candidates))
	for _, name := range candidates {
		var mod time.Time
		if info, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			mod = info.ModTime()
		}
		items = append(items, item{name: name, modTime: mod})
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].modTime.Equal(items[j].modTime) {
			return items[i].modTime.After(items[j].modTime)
		}
		return compareVersionNames(items[i].name, items[j].name) > 0
	})
	if maxKeep < 0 {
		maxKeep = 0
	}
	if maxKeep > len(items) {
		maxKeep = len(items)
	}
	for _, it := range items[:maxKeep] {
		kept = append(kept, it.name)
	}
	for _, it := range items[maxKeep:] {
		removable = append(removable, it.name)
	}
	sort.Strings(removable)
	return kept, removable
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

// pruneOldVersions keeps the active release (including every intermediate
// symlink hop in its chain), the most recent prior release, any non-version
// sidecar entry, and any release a running process still uses. For bundle
// layouts (versions/bundles/<bundle>/...), stale version-named sibling bundles
// are pruned with the same retention rules. Returns the removed release names.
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
	var candidates []string
	for _, entry := range entries {
		name := entry.Name()
		if !keep[name] && isVersionReleaseName(name) {
			candidates = append(candidates, name)
		}
	}
	keptPrior, stale := selectPriorReleases(versionsDir, candidates, keepPriorReleases)
	for _, name := range keptPrior {
		keep[name] = true
	}

	// Check whether the resolved binary lives inside versions/bundles/<bundle>/...
	bundlesDir := filepath.Join(versionsDir, "bundles")
	keepBundles := make(map[string]bool)
	for _, p := range chain {
		if seg := childUnderDir(bundlesDir, p); seg != "" {
			keepBundles[seg] = true
		}
	}
	var bundleCandidates []string
	if len(keepBundles) > 0 {
		if list, readErr := os.ReadDir(bundlesDir); readErr == nil {
			for _, entry := range list {
				name := entry.Name()
				if !keepBundles[name] && isVersionReleaseName(name) {
					bundleCandidates = append(bundleCandidates, name)
				}
			}
		}
	}

	if len(stale) == 0 && len(bundleCandidates) == 0 {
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

	if len(bundleCandidates) > 0 {
		// Protect any bundle referenced by a surviving top-level symlink (active,
		// kept prior release, or still running).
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
		var unreferencedBundles []string
		for _, name := range bundleCandidates {
			if !keepBundles[name] {
				unreferencedBundles = append(unreferencedBundles, name)
			}
		}
		remainingPrior := 1 + keepPriorReleases - len(keepBundles)
		if remainingPrior < 0 {
			remainingPrior = 0
		}
		_, staleBundles := selectPriorReleases(bundlesDir, unreferencedBundles, remainingPrior)
		for _, name := range staleBundles {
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
