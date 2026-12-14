package server

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	agent "github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentwrapper"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	mcpagent "github.com/manishiitg/mcpagent/agent"
)

const (
	diskCleanupInterval               = 6 * time.Hour
	offlineJournalTempSweepMaxAge     = 1 * time.Hour
	offlineJournalTempFilePrefix      = ".journal-"
	workspaceRotatedLogPrefix         = "workspace_debug.log.rotate."
	workspaceRotatedLogKeepNewest     = 3
	workspaceRotatedLogActiveGrace    = 5 * time.Minute
	autoPprofKeepNewest               = 10
	autoPprofMaxAge                   = 7 * 24 * time.Hour
	autoPprofActiveGrace              = 2 * time.Minute
	chatRuntimeIdleMaxAge             = 30 * 24 * time.Hour // matches deploy/common/disk-maintenance.py RUNTIME_IDLE_DAYS (#7108)
	providerPackageCacheMaxAge        = 7 * 24 * time.Hour
	envDisableDiskCleanup             = "AGENTWORKS_DISABLE_DISK_CLEANUP"
)

// providerPackageManagerCacheNames is the strict allowlist of regenerable
// package-manager / build cache directories under
// provider-connections/<id>/home/Library/Caches. Anything else (CLI state,
// auth/credentials, config) is never touched.
var providerPackageManagerCacheNames = map[string]bool{
	"Yarn":          true,
	"npm":           true,
	"pnpm":          true,
	"pip":           true,
	"pip-tools":     true,
	"uv":            true,
	"go-build":      true,
	"bun":           true,
	"deno":          true,
	"Homebrew":      true,
	"node":          true,
	"typescript":    true,
	"ms-playwright": true,
	"poetry":        true,
	"pypoetry":      true,
	"Cargo":         true,
	"cargo":         true,
}

var (
	autoPprofDirPattern       = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}$`)
	deletedChatRuntimePattern = regexp.MustCompile(`^\.deleted-[0-9a-f]{64}-[0-9]+$`)
)

// runDiskCleanupLoop runs bounded, ownership-safe disk sweeps at startup and
// every diskCleanupInterval. Every sweep uses os.Lstat (never following
// symlinks) and logs a single [DISK_CLEANUP] line with removed count and bytes.
func (api *StreamingAPI) runDiskCleanupLoop() {
	if strings.TrimSpace(os.Getenv(envDisableDiskCleanup)) != "" {
		return
	}
	api.runDiskCleanupPass(time.Now())
	ticker := time.NewTicker(diskCleanupInterval)
	defer ticker.Stop()
	for range ticker.C {
		api.runDiskCleanupPass(time.Now())
	}
}

func (api *StreamingAPI) runDiskCleanupPass(now time.Time) {
	if docsRoot := strings.TrimSpace(fsutil.WorkspaceDocsRoot()); docsRoot != "" {
		sweepOrphanedOfflineJournalTempFiles(docsRoot, now, offlineJournalTempSweepMaxAge)
	}
	logDir, pprofDir := resolveDiskCleanupLogAndPprofDirs()
	if logDir != "" {
		sweepRotatedWorkspaceLogs(logDir, now, workspaceRotatedLogKeepNewest, workspaceRotatedLogActiveGrace)
	}
	if pprofDir != "" {
		sweepAutoPprofDirs(pprofDir, now, autoPprofKeepNewest, autoPprofMaxAge)
	}
	if IsLocalMode() {
		if stateRoot, err := workflowCLIStateRoot(); err == nil && stateRoot != "" {
			sweepIdleChatRuntimes(stateRoot, api.liveChatRuntimeDirs(), now, chatRuntimeIdleMaxAge)
		}
		// Source journals keep a 4 KB tail; trim idle ones and drop deleted chats' folders (#7895). Mac only:
		// one owner, so the owner's saved chats say which conversations still exist.
		if docsRoot := strings.TrimSpace(fsutil.WorkspaceDocsRoot()); docsRoot != "" {
			if projects, err := os.ReadDir(filepath.Join(docsRoot, "_system", "crew-data")); err == nil {
				for _, project := range projects {
					if project.IsDir() && project.Type()&os.ModeSymlink == 0 {
						sweepCrewOfflineSourceJournals(context.Background(), project.Name(), now)
					}
				}
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		sweepProviderConnectionPackageCaches(filepath.Join(home, ".local", "state", "agentworks", "provider-connections"), now, providerPackageCacheMaxAge)
	}
}

func resolveDiskCleanupLogAndPprofDirs() (logDir, pprofDir string) {
	pprofDir = strings.TrimSpace(os.Getenv("AGENTWORKS_AUTO_PPROF_DIR"))
	logDir = strings.TrimSpace(os.Getenv("AGENTWORKS_LOG_DIR"))
	if pprofDir != "" {
		pprofDir = filepath.Clean(pprofDir)
	}
	if logDir != "" {
		logDir = filepath.Clean(logDir)
	}
	if pprofDir == "" && logDir != "" {
		pprofDir = filepath.Join(logDir, "pprof")
	}
	if logDir == "" && pprofDir != "" && filepath.Base(pprofDir) == "pprof" {
		logDir = filepath.Dir(pprofDir)
	}
	return logDir, pprofDir
}

func isRealDirNoSymlink(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0
}

// dirSizeAndNewestNoSymlink sums regular file sizes and returns the newest
// modification time under root without following any symlinks.
func dirSizeAndNewestNoSymlink(root string) (totalBytes int64, newest time.Time) {
	st, err := os.Lstat(root)
	if err != nil || st.Mode()&os.ModeSymlink != 0 {
		return 0, time.Time{}
	}
	newest = st.ModTime()
	if !st.IsDir() {
		if st.Mode().IsRegular() {
			return st.Size(), newest
		}
		return 0, newest
	}
	stack := []string{root}
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			full := filepath.Join(dir, entry.Name())
			info, err := os.Lstat(full)
			if err != nil || info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if info.IsDir() {
				stack = append(stack, full)
				continue
			}
			if info.Mode().IsRegular() {
				totalBytes += info.Size()
				if info.ModTime().After(newest) {
					newest = info.ModTime()
				}
			}
		}
	}
	return totalBytes, newest
}

// sweepOrphanedOfflineJournalTempFiles removes leftover `.journal-*` temp files
// created by crewOfflineAppWrite under
// <docsRoot>/_system/crew-data/<project>/offline-source-journals/<conv>/<hash>/
// once they are at least maxAge old. Symlinks at any path component and active
// journal/state files (messages.jsonl, source.json, ack.json, handback.json,
// reset-after-edit) are never touched.
func sweepOrphanedOfflineJournalTempFiles(docsRoot string, now time.Time, maxAge time.Duration) (removed int, bytesFreed int64) {
	started := time.Now()
	scanned := 0
	if strings.TrimSpace(docsRoot) == "" {
		return 0, 0
	}
	crewDataRoot := filepath.Join(docsRoot, "_system", "crew-data")
	if !isRealDirNoSymlink(crewDataRoot) {
		return 0, 0
	}
	projects, err := os.ReadDir(crewDataRoot)
	if err != nil {
		return 0, 0
	}
	for _, proj := range projects {
		if proj.Type()&os.ModeSymlink != 0 || !proj.IsDir() {
			continue
		}
		journalsRoot := filepath.Join(crewDataRoot, proj.Name(), "offline-source-journals")
		if !isRealDirNoSymlink(journalsRoot) {
			continue
		}
		convs, err := os.ReadDir(journalsRoot)
		if err != nil {
			continue
		}
		for _, conv := range convs {
			if conv.Type()&os.ModeSymlink != 0 || !conv.IsDir() {
				continue
			}
			convDir := filepath.Join(journalsRoot, conv.Name())
			if !isRealDirNoSymlink(convDir) {
				continue
			}
			hashes, err := os.ReadDir(convDir)
			if err != nil {
				continue
			}
			for _, hashEntry := range hashes {
				if hashEntry.Type()&os.ModeSymlink != 0 || !hashEntry.IsDir() {
					continue
				}
				hashDir := filepath.Join(convDir, hashEntry.Name())
				if !isRealDirNoSymlink(hashDir) {
					continue
				}
				files, err := os.ReadDir(hashDir)
				if err != nil {
					continue
				}
				for _, entry := range files {
					name := entry.Name()
					if !strings.HasPrefix(name, offlineJournalTempFilePrefix) {
						continue
					}
					scanned++
					full := filepath.Join(hashDir, name)
					st, err := os.Lstat(full)
					if err != nil || !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
						continue
					}
					if now.Sub(st.ModTime()) < maxAge {
						continue
					}
					size := st.Size()
					if err := os.Remove(full); err != nil {
						log.Printf("[DISK_CLEANUP] kind=offline_journal_tmp event=error file=%q reason=%q", name, err.Error())
						continue
					}
					removed++
					bytesFreed += size
				}
			}
		}
	}
	log.Printf("[DISK_CLEANUP] kind=offline_journal_tmp removed=%d bytes_freed=%d scanned=%d elapsed_ms=%d",
		removed, bytesFreed, scanned, time.Since(started).Milliseconds())
	return removed, bytesFreed
}

// sweepRotatedWorkspaceLogs caps leftover workspace_debug.log.rotate.<pid>
// files to keepNewest newest regular files, skipping any file modified within
// activeGrace so an in-progress rotation is never interrupted.
func sweepRotatedWorkspaceLogs(logDir string, now time.Time, keepNewest int, activeGrace time.Duration) (removed int, bytesFreed int64, kept int) {
	started := time.Now()
	if strings.TrimSpace(logDir) == "" || !isRealDirNoSymlink(logDir) {
		return 0, 0, 0
	}
	entries, err := os.ReadDir(logDir)
	if err != nil {
		return 0, 0, 0
	}
	type candidate struct {
		name    string
		path    string
		size    int64
		modTime time.Time
	}
	var candidates []candidate
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, workspaceRotatedLogPrefix) || len(name) == len(workspaceRotatedLogPrefix) {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		full := filepath.Join(logDir, name)
		st, err := os.Lstat(full)
		if err != nil || !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		candidates = append(candidates, candidate{name: name, path: full, size: st.Size(), modTime: st.ModTime()})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].modTime.Equal(candidates[j].modTime) {
			return candidates[i].modTime.After(candidates[j].modTime)
		}
		return candidates[i].name > candidates[j].name
	})
	for _, c := range candidates {
		if kept < keepNewest || (activeGrace > 0 && now.Sub(c.modTime) < activeGrace) {
			kept++
			continue
		}
		if err := os.Remove(c.path); err != nil {
			log.Printf("[DISK_CLEANUP] kind=workspace_rotated_logs event=error file=%q reason=%q", c.name, err.Error())
			kept++
			continue
		}
		removed++
		bytesFreed += c.size
	}
	log.Printf("[DISK_CLEANUP] kind=workspace_rotated_logs removed=%d bytes_freed=%d kept=%d elapsed_ms=%d",
		removed, bytesFreed, kept, time.Since(started).Milliseconds())
	return removed, bytesFreed, kept
}

// sweepAutoPprofDirs caps timestamped YYYYMMDD-HHMMSS pprof directories under
// pprofDir to keepNewest newest directories and removes any older than maxAge.
// Directories modified within autoPprofActiveGrace are preserved so an
// in-flight 30s CPU profile is never deleted mid-write.
func sweepAutoPprofDirs(pprofDir string, now time.Time, keepNewest int, maxAge time.Duration) (removed int, bytesFreed int64, kept int) {
	started := time.Now()
	if strings.TrimSpace(pprofDir) == "" || !isRealDirNoSymlink(pprofDir) {
		return 0, 0, 0
	}
	entries, err := os.ReadDir(pprofDir)
	if err != nil {
		return 0, 0, 0
	}
	type candidate struct {
		name   string
		path   string
		size   int64
		newest time.Time
	}
	var candidates []candidate
	for _, entry := range entries {
		name := entry.Name()
		if !autoPprofDirPattern.MatchString(name) || entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		full := filepath.Join(pprofDir, name)
		if !isRealDirNoSymlink(full) {
			continue
		}
		sz, newest := dirSizeAndNewestNoSymlink(full)
		candidates = append(candidates, candidate{name: name, path: full, size: sz, newest: newest})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].newest.Equal(candidates[j].newest) {
			return candidates[i].newest.After(candidates[j].newest)
		}
		return candidates[i].name > candidates[j].name
	})
	for _, c := range candidates {
		if now.Sub(c.newest) < autoPprofActiveGrace {
			kept++
			continue
		}
		tooOld := maxAge > 0 && now.Sub(c.newest) > maxAge
		if kept < keepNewest && !tooOld {
			kept++
			continue
		}
		if err := os.RemoveAll(c.path); err != nil {
			log.Printf("[DISK_CLEANUP] kind=pprof_dirs event=error dir=%q reason=%q", c.name, err.Error())
			kept++
			continue
		}
		removed++
		bytesFreed += c.size
	}
	log.Printf("[DISK_CLEANUP] kind=pprof_dirs removed=%d bytes_freed=%d kept=%d elapsed_ms=%d",
		removed, bytesFreed, kept, time.Since(started).Milliseconds())
	return removed, bytesFreed, kept
}

// liveChatRuntimeDirs returns every runtime path referenced by a live session
// agent or active session shell config so idle-runtime pruning never removes a
// directory in use.
func (api *StreamingAPI) liveChatRuntimeDirs() map[string]bool {
	live := map[string]bool{}
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		cleaned := filepath.Clean(dir)
		live[cleaned] = true
		if resolved, err := filepath.EvalSymlinks(cleaned); err == nil && resolved != "" {
			live[filepath.Clean(resolved)] = true
		}
	}
	for _, wd := range common.ActiveSessionWorkingDirs() {
		add(wd)
	}
	if api == nil {
		return live
	}
	api.sessionAgentsMux.RLock()
	wrappers := make([]*agent.LLMAgentWrapper, 0, len(api.sessionAgents))
	for _, w := range api.sessionAgents {
		if w != nil {
			wrappers = append(wrappers, w)
		}
	}
	api.sessionAgentsMux.RUnlock()
	for _, wrapper := range wrappers {
		if underlying := wrapper.GetUnderlyingAgent(); underlying != nil {
			if handle := mcpagent.SnapshotAgentSession(underlying); handle != nil {
				add(handle.Provider.WorkingDir)
				add(handle.Provider.ProjectDirID)
			}
		}
	}
	for _, sess := range api.getAllActiveSessions() {
		if sess == nil || strings.TrimSpace(sess.SessionID) == "" {
			continue
		}
		if cfg := common.GetSessionShellConfig(sess.SessionID); cfg != nil {
			add(cfg.WorkingDir)
		}
	}
	return live
}

func isPathInLiveRuntimeSet(dir string, live map[string]bool) bool {
	if len(live) == 0 {
		return false
	}
	candidates := []string{filepath.Clean(dir)}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != "" {
		candidates = append(candidates, filepath.Clean(resolved))
	}
	for _, c := range candidates {
		prefix := c + string(os.PathSeparator)
		for l := range live {
			if l == c || strings.HasPrefix(l, prefix) {
				return true
			}
		}
	}
	return false
}

// sweepIdleChatRuntimes enforces the #7108 runtime retention rule on local/Mac
// hosts (matching deploy/common/disk-maintenance.py on Linux servers):
//   - `.deleted-<64hex>-<time>` tombstones are removed immediately unless live.
//   - `<64hex>` runtime folders unused for more than idleAge (30 days) and not
//     referenced by any live/running session are renamed to a `.deleted-`
//     tombstone first and then removed.
//
// Symlinks and non-digest entries are never touched.
func sweepIdleChatRuntimes(stateRoot string, liveDirs map[string]bool, now time.Time, idleAge time.Duration) (removedDeleted, removedIdle, keptInUse, keptRecent int, bytesFreed int64) {
	started := time.Now()
	if strings.TrimSpace(stateRoot) == "" {
		return 0, 0, 0, 0, 0
	}
	cliRuntimesDir := filepath.Join(stateRoot, "cli-runtimes")
	if !isRealDirNoSymlink(cliRuntimesDir) {
		return 0, 0, 0, 0, 0
	}
	v1Dir := filepath.Join(cliRuntimesDir, "v1")
	if !isRealDirNoSymlink(v1Dir) {
		return 0, 0, 0, 0, 0
	}
	entries, err := os.ReadDir(v1Dir)
	if err != nil {
		return 0, 0, 0, 0, 0
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		name := entry.Name()
		isDeleted := deletedChatRuntimePattern.MatchString(name)
		isDigest := !isDeleted && chatRuntimeDigest.MatchString(name)
		if !isDeleted && !isDigest {
			continue
		}
		full := filepath.Join(v1Dir, name)
		if !isRealDirNoSymlink(full) {
			continue
		}
		if isPathInLiveRuntimeSet(full, liveDirs) {
			keptInUse++
			continue
		}
		sz, newest := dirSizeAndNewestNoSymlink(full)
		if isDeleted {
			if err := os.RemoveAll(full); err != nil {
				log.Printf("[DISK_CLEANUP] kind=cli_runtimes event=error dir=%q reason=%q", name, err.Error())
				continue
			}
			removedDeleted++
			bytesFreed += sz
			continue
		}
		if now.Sub(newest) <= idleAge {
			keptRecent++
			continue
		}
		// Match #7108 tombstone flow: rename out of the live digest name first.
		tomb := filepath.Join(v1Dir, fmt.Sprintf("%s%s-%d", deletedChatRuntimePrefix, name, now.UnixNano()))
		if err := os.Rename(full, tomb); err != nil {
			log.Printf("[DISK_CLEANUP] kind=cli_runtimes event=error dir=%q reason=rename_failed err=%q", name[:12], err.Error())
			continue
		}
		if err := os.RemoveAll(tomb); err != nil {
			log.Printf("[DISK_CLEANUP] kind=cli_runtimes event=error dir=%q reason=remove_failed err=%q", name[:12], err.Error())
			continue
		}
		removedIdle++
		bytesFreed += sz
	}
	idleDays := int(idleAge / (24 * time.Hour))
	log.Printf("[DISK_CLEANUP] kind=cli_runtimes removed=%d removed_deleted=%d removed_idle=%d kept_in_use=%d kept_recent=%d bytes_freed=%d idle_days=%d elapsed_ms=%d",
		removedDeleted+removedIdle, removedDeleted, removedIdle, keptInUse, keptRecent, bytesFreed, idleDays, time.Since(started).Milliseconds())
	return removedDeleted, removedIdle, keptInUse, keptRecent, bytesFreed
}

// sweepProviderConnectionPackageCaches prunes stale (>maxAge unused)
// allowlisted package-manager cache subdirectories under
// <providerConnectionsRoot>/<id>/home/Library/Caches/<cacheName>.
// Credentials, CLI config, and non-allowlisted directories are never touched.
func sweepProviderConnectionPackageCaches(providerConnectionsRoot string, now time.Time, maxAge time.Duration) (removed int, bytesFreed int64, keptRecent int) {
	started := time.Now()
	if strings.TrimSpace(providerConnectionsRoot) == "" || !isRealDirNoSymlink(providerConnectionsRoot) {
		return 0, 0, 0
	}
	connections, err := os.ReadDir(providerConnectionsRoot)
	if err != nil {
		return 0, 0, 0
	}
	for _, conn := range connections {
		if conn.Type()&os.ModeSymlink != 0 || !conn.IsDir() {
			continue
		}
		connDir := filepath.Join(providerConnectionsRoot, conn.Name())
		homeDir := filepath.Join(connDir, "home")
		libDir := filepath.Join(homeDir, "Library")
		cachesDir := filepath.Join(libDir, "Caches")
		if !isRealDirNoSymlink(connDir) || !isRealDirNoSymlink(homeDir) || !isRealDirNoSymlink(libDir) || !isRealDirNoSymlink(cachesDir) {
			continue
		}
		entries, err := os.ReadDir(cachesDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !providerPackageManagerCacheNames[name] {
				continue
			}
			full := filepath.Join(cachesDir, name)
			if !isRealDirNoSymlink(full) {
				continue
			}
			sz, newest := dirSizeAndNewestNoSymlink(full)
			if now.Sub(newest) <= maxAge {
				keptRecent++
				continue
			}
			if err := os.RemoveAll(full); err != nil {
				log.Printf("[DISK_CLEANUP] kind=provider_pkg_caches event=error cache=%q reason=%q", name, err.Error())
				continue
			}
			removed++
			bytesFreed += sz
		}
	}
	log.Printf("[DISK_CLEANUP] kind=provider_pkg_caches removed=%d bytes_freed=%d kept_recent=%d elapsed_ms=%d",
		removed, bytesFreed, keptRecent, time.Since(started).Milliseconds())
	return removed, bytesFreed, keptRecent
}


