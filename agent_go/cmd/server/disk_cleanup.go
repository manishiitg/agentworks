package server

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

const (
	diskCleanupInterval            = 6 * time.Hour
	offlineJournalTempSweepMaxAge  = 1 * time.Hour
	offlineJournalTempFilePrefix   = ".journal-"
	envDisableDiskCleanup          = "AGENTWORKS_DISABLE_DISK_CLEANUP"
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
}

func isRealDirNoSymlink(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0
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
