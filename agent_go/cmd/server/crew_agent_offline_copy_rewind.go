package server

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// Edit and resend drops the Team's copy of the chat (#3707; Team Module Manager, 26 Nov). The copy only grows, so
// teammates could still read the turns an edit removed. A rewind of a chat that has a copy deletes its local source
// journal and leaves a marker; the next sync asks the server to drop its copy (history and chunks; returned answers
// stay) and uploads the shortened chat from the start. No backup: removing what was edited out is the point. Only a
// rewind does this; compaction and trimmed windows keep appending.

const crewOfflineRewindMarker = "reset-after-edit"

func crewOfflineResetReason(reason string) string {
	switch reason {
	case "server_behind_local_tail":
		return "server_behind_local_tail"
	default:
		return "rewind"
	}
}

// crewOfflineSourceJournalDir is the chat's private source journal folder (see crewOfflineAppJournalDir), or "".
func crewOfflineSourceJournalDir(record ProductConversationRecord) string {
	roots, found, err := crewStorageRoots(record.WorkspacePath)
	if err != nil || !found || record.ConversationID == "" || record.SessionID == "" {
		return ""
	}
	return filepath.Join(roots.Private, "offline-source-journals", record.ConversationID, crewTransferDigest(record.SessionID)[:16])
}

// markCrewOfflineRewind runs after a rewind of a chat with a Team copy: the local journal starts over and the next
// sync resets the server's copy.
func markCrewOfflineRewind(record ProductConversationRecord) error {
	dir := crewOfflineSourceJournalDir(record)
	if dir == "" {
		return fmt.Errorf("source journal unavailable")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, crewOfflineRewindMarker), []byte("rewind\n"), 0600); err != nil {
		return err
	}
	for _, name := range []string{"messages.jsonl", "source.json", "ack.json", crewOfflineTailFile, crewOfflinePendingBinFile, crewOfflinePendingMetaFile} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	targetsDir := filepath.Join(dir, "targets")
	if st, err := os.Lstat(targetsDir); err == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0 {
		if err := os.RemoveAll(targetsDir); err != nil {
			return err
		}
	}
	log.Printf("[AGENT_OFFLINE_COPY] session=%s event=reset_marked reason=rewind", record.SessionID)
	return nil
}

func crewOfflineRewindPending(record ProductConversationRecord) bool {
	dir := crewOfflineSourceJournalDir(record)
	if dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, crewOfflineRewindMarker))
	return err == nil
}

// clearCrewOfflineRewind runs once the server confirmed the reset. A lost confirmation leaves the marker, and the
// next sync resets again, which is harmless.
func clearCrewOfflineRewind(record ProductConversationRecord) {
	if dir := crewOfflineSourceJournalDir(record); dir != "" {
		_ = os.Remove(filepath.Join(dir, crewOfflineRewindMarker))
	}
}

// resetCrewOfflineCopy drops the server's copy of one source: its history (cursor and private tail) and chunks.
// Returned answers stay. Caller holds the Team mutex and has proved the exact source and its owner. Safe to repeat.
func resetCrewOfflineCopy(project, agent, dir string, b crewOfflineBinding) error {
	return resetCrewOfflineCopyWithReason(project, agent, dir, b, "rewind")
}

func resetCrewOfflineCopyWithReason(project, agent, dir string, b crewOfflineBinding, reason string) error {
	if !b.valid() {
		return fmt.Errorf("invalid source session")
	}
	// readCrewOfflineHistory refuses a copy made from a different source; no copy yet is fine.
	if _, err := readCrewOfflineHistory(dir, b); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, crewOfflineBindingFile)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(filepath.Join(dir, "history.json")); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.RemoveAll(filepath.Join(dir, "chunks")); err != nil {
		return err
	}
	log.Printf("[AGENT_OFFLINE_COPY] project=%s agent=%s session=%s event=reset reason=%s", project, agent, b.Session, crewOfflineResetReason(reason))
	return nil
}

// removeOfflineJournalSessionDir removes <journalsRoot>/<convID>/<sessionHash>
// without following symlinks and prunes <journalsRoot>/<convID> when empty.
func removeOfflineJournalSessionDir(journalsRoot, convID, sessionHash string) (removed int, bytesFreed int64) {
	if !isRealDirNoSymlink(journalsRoot) || !strings.HasPrefix(convID, "conversation-") || !productConversationKeyPattern.MatchString(convID) || sessionHash == "" || strings.ContainsAny(sessionHash, `/\`) {
		return 0, 0
	}
	convDir := filepath.Join(journalsRoot, convID)
	if !isRealDirNoSymlink(convDir) {
		return 0, 0
	}
	hashDir := filepath.Join(convDir, sessionHash)
	if !isRealDirNoSymlink(hashDir) {
		return 0, 0
	}
	sz, _ := dirSizeAndNewestNoSymlink(hashDir)
	if err := os.RemoveAll(hashDir); err != nil {
		return 0, 0
	}
	_ = os.Remove(convDir) // succeeds only if empty
	return 1, sz
}

// deleteCrewOfflineSourceJournalForRecord removes a deleted chat's local offline
// source journal folder without touching the server's Team copy (#7895).
func deleteCrewOfflineSourceJournalForRecord(record ProductConversationRecord, reason string) (int, int64) {
	if record.WorkspacePath == "" || record.ConversationID == "" || record.SessionID == "" {
		return 0, 0
	}
	roots, found, err := crewStorageRoots(record.WorkspacePath)
	if err != nil || !found || roots.Private == "" {
		return 0, 0
	}
	journalsRoot := filepath.Join(roots.Private, "offline-source-journals")
	sessionHash := crewTransferDigest(record.SessionID)[:16]
	removed, bytesFreed := removeOfflineJournalSessionDir(journalsRoot, record.ConversationID, sessionHash)
	if removed > 0 {
		log.Printf("[AGENT_OFFLINE_COPY] event=journal_deleted conversation=%s session=%s folders=%d bytes_freed=%d reason=%s",
			record.ConversationID, record.SessionID, removed, bytesFreed, reason)
	}
	return removed, bytesFreed
}

func deleteCrewOfflineSourceJournals(records []ProductConversationRecord, reason string) (int, int64) {
	totalRemoved := 0
	var totalBytes int64
	seen := make(map[string]bool, len(records))
	for _, record := range records {
		key := record.WorkspacePath + "\x00" + record.ConversationID + "\x00" + record.SessionID
		if seen[key] {
			continue
		}
		seen[key] = true
		r, b := deleteCrewOfflineSourceJournalForRecord(record, reason)
		totalRemoved += r
		totalBytes += b
	}
	return totalRemoved, totalBytes
}

// deleteCrewOfflineSourceJournalsBySession removes any offline source journal
// matching sessionID under workspacePath when the caller only has sessionID (#7895).
func deleteCrewOfflineSourceJournalsBySession(workspacePath, sessionID, reason string) (int, int64) {
	if workspacePath == "" || sessionID == "" {
		return 0, 0
	}
	roots, found, err := crewStorageRoots(workspacePath)
	if err != nil || !found || roots.Private == "" {
		return 0, 0
	}
	journalsRoot := filepath.Join(roots.Private, "offline-source-journals")
	if !isRealDirNoSymlink(journalsRoot) {
		return 0, 0
	}
	convs, err := os.ReadDir(journalsRoot)
	if err != nil {
		return 0, 0
	}
	sessionHash := crewTransferDigest(sessionID)[:16]
	totalRemoved := 0
	var totalBytes int64
	for _, conv := range convs {
		if conv.Type()&os.ModeSymlink != 0 || !conv.IsDir() {
			continue
		}
		r, b := removeOfflineJournalSessionDir(journalsRoot, conv.Name(), sessionHash)
		if r > 0 {
			log.Printf("[AGENT_OFFLINE_COPY] event=journal_deleted conversation=%s session=%s folders=%d bytes_freed=%d reason=%s",
				conv.Name(), sessionID, r, b, reason)
			totalRemoved += r
			totalBytes += b
		}
	}
	return totalRemoved, totalBytes
}
