package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// A chat's source journal is only an outbox for its Team copy (#7895, owner 14 Dec). The server keeps the full copy
// and checks only its cursor and a hash of the 4 KB before it, so once the server confirms an offset the Mac keeps
// just those 4 KB plus anything not yet sent. messages.jsonl then holds the journal's bytes from journal-base.json's
// base onward; offsets stay absolute, so the server protocol is unchanged. Unsent bytes are never trimmed, so a
// retry after a lost reply sends the same bytes. A server that needs bytes before the kept tail (restored from a
// backup, a newly linked copy, a copy that drifted) gets the same reset as edit-and-resend: its copy is dropped and
// the chat is uploaded again from current history.

const (
	crewOfflineTailKeep        = 4096
	crewOfflineJournalBaseFile = "journal-base.json"
	// An idle journal the sender has not trimmed yet (written before #7895) is trimmed by the disk cleanup pass
	// once the server confirmed all of it and nothing touched it for this long.
	crewOfflineIdleTrimAge = 10 * time.Minute
	// A journal folder whose conversation is in no saved chat (a chat deleted before #7895, or by a path that did
	// not remove it) is removed once nothing touched it for this long.
	crewOfflineOrphanAge = 7 * 24 * time.Hour
)

// errCrewOfflineCopyBehind means the server's cursor needs bytes this Mac no longer keeps, or the copies no longer
// match. The caller marks a reset; the next sync drops the server's copy and uploads the chat again.
var errCrewOfflineCopyBehind = errors.New("server copy needs a reset")

// crewOfflineBehindError carries why a copy needs a reset (server_behind_local_tail, server_ahead_of_journal,
// tail_mismatch) for the log and the reset marker.
type crewOfflineBehindError struct{ reason string }

func (e crewOfflineBehindError) Error() string        { return "server copy needs a reset: " + e.reason }
func (e crewOfflineBehindError) Is(target error) bool { return target == errCrewOfflineCopyBehind }

var crewOfflineJournalLocks sync.Map // journal folder -> *sync.Mutex

// crewOfflineJournalLock serialises appends, trims and the open+base read of one journal folder, so a reader
// always gets a file and a base that belong together.
func crewOfflineJournalLock(dir string) *sync.Mutex {
	lock, _ := crewOfflineJournalLocks.LoadOrStore(filepath.Clean(dir), &sync.Mutex{})
	return lock.(*sync.Mutex)
}

func crewOfflineJournalBase(dir string) (int64, error) {
	raw, err := os.ReadFile(filepath.Join(dir, crewOfflineJournalBaseFile))
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var v struct {
		Base int64 `json:"base"`
	}
	if json.Unmarshal(raw, &v) != nil || v.Base < 0 {
		return 0, fmt.Errorf("private source journal changed")
	}
	return v.Base, nil
}

// openCrewOfflineJournal opens the kept journal and returns it with its base and its absolute size.
func openCrewOfflineJournal(path string) (*os.File, int64, int64, error) {
	dir := filepath.Dir(path)
	lock := crewOfflineJournalLock(dir)
	lock.Lock()
	defer lock.Unlock()
	base, err := crewOfflineJournalBase(dir)
	if err != nil {
		return nil, 0, 0, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, 0, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, 0, 0, fmt.Errorf("private source journal changed")
	}
	return f, base, base + st.Size(), nil
}

// crewOfflineTailHashAt hashes the 4 KB before an absolute offset of a kept journal (fewer at the very start).
func crewOfflineTailHashAt(f *os.File, base, offset int64) (string, error) {
	start := max(int64(0), offset-crewOfflineTailKeep)
	if offset < 0 || start < base {
		return "", errCrewOfflineCopyBehind
	}
	raw := make([]byte, offset-start)
	if len(raw) > 0 {
		if _, err := f.ReadAt(raw, start-base); err != nil {
			if err == io.EOF {
				return "", errCrewOfflineCopyBehind
			}
			return "", err
		}
	}
	return crewOfflineAppDigest(raw), nil
}

// trimCrewOfflineJournal keeps the 4 KB before the offset the server confirmed, plus everything after it.
func trimCrewOfflineJournal(path string, confirmed int64, key, reason string) error {
	dir := filepath.Dir(path)
	lock := crewOfflineJournalLock(dir)
	lock.Lock()
	defer lock.Unlock()
	base, err := crewOfflineJournalBase(dir)
	if err != nil {
		return err
	}
	keepFrom := confirmed - crewOfflineTailKeep
	if keepFrom <= base {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || confirmed > base+st.Size() {
		f.Close()
		return fmt.Errorf("private source journal changed")
	}
	kept := make([]byte, base+st.Size()-keepFrom)
	_, err = f.ReadAt(kept, keepFrom-base)
	f.Close()
	if err != nil {
		return err
	}
	// The file goes first: if writing the base then fails, the next check finds a mismatch and resets the copy.
	if err := crewOfflineAppWrite(dir, path, kept); err != nil {
		return err
	}
	if err := fsutil.WriteJSONAtomic(filepath.Join(dir, crewOfflineJournalBaseFile), map[string]int64{"base": keepFrom}, 0600); err != nil {
		return err
	}
	log.Printf("[AGENT_OFFLINE_COPY] key=%s event=journal_trimmed reason=%s before_bytes=%d after_bytes=%d base=%d confirmed=%d", key, reason, st.Size(), len(kept), keepFrom, confirmed)
	return nil
}

// markCrewOfflineReset drops this Mac's journal and asks the next sync to reset the server's copy (the edit-and-
// resend path). reason says why: rewind, or the server's cursor no longer fits the kept tail.
func markCrewOfflineReset(record ProductConversationRecord, reason string) error {
	dir := crewOfflineSourceJournalDir(record)
	if dir == "" {
		return fmt.Errorf("source journal unavailable")
	}
	lock := crewOfflineJournalLock(dir)
	lock.Lock()
	defer lock.Unlock()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, crewOfflineRewindMarker), []byte(reason+"\n"), 0600); err != nil {
		return err
	}
	for _, name := range []string{"messages.jsonl", "source.json", "ack.json", crewOfflineJournalBaseFile} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	log.Printf("[AGENT_OFFLINE_COPY] session=%s event=reset_marked reason=%s", record.SessionID, reason)
	return nil
}

// removeCrewOfflineSourceJournals removes deleted chats' journal folders, and a conversation's folder once empty.
func removeCrewOfflineSourceJournals(records []ProductConversationRecord) {
	for _, record := range records {
		dir := crewOfflineSourceJournalDir(record)
		if dir == "" {
			continue
		}
		lock := crewOfflineJournalLock(dir)
		lock.Lock()
		err := os.RemoveAll(dir)
		lock.Unlock()
		if err != nil {
			log.Printf("[AGENT_OFFLINE_COPY] session=%s event=journal_remove_failed reason=chat_deleted error_type=%T", record.SessionID, err)
			continue
		}
		_ = os.Remove(filepath.Dir(dir)) // only when no other session of the conversation is left
		log.Printf("[AGENT_OFFLINE_COPY] session=%s event=journal_removed reason=chat_deleted", record.SessionID)
	}
}

// sweepCrewOfflineSourceJournals is the disk cleanup pass for one project's journals on a Mac (one owner): it
// removes folders of conversations no saved chat has, untouched for a week, and trims idle journals the server
// confirmed in full (ack.json is the server's last confirmed cursor).
func sweepCrewOfflineSourceJournals(ctx context.Context, project string, now time.Time) (removed, trimmed int, freed int64) {
	roots, found, err := crewStorageRoots(crewProjectRootByID(project))
	if err != nil || !found || roots.Owner == "" {
		return 0, 0, 0
	}
	journals := filepath.Join(roots.Private, "offline-source-journals")
	if !isRealDirNoSymlink(journals) {
		return 0, 0, 0
	}
	known, err := defaultProductConversationRegistryStore().conversationIDs(ctx, roots.Owner)
	if err != nil {
		log.Printf("[AGENT_OFFLINE_COPY] project=%s event=journal_sweep_skipped reason=registry_unreadable", project)
		return 0, 0, 0
	}
	convs, err := os.ReadDir(journals)
	if err != nil {
		return 0, 0, 0
	}
	for _, conv := range convs {
		convDir := filepath.Join(journals, conv.Name())
		if conv.Type()&os.ModeSymlink != 0 || !conv.IsDir() || !isRealDirNoSymlink(convDir) {
			continue
		}
		size, newest := dirSizeAndNewestNoSymlink(convDir)
		if !known[conv.Name()] && now.Sub(newest) >= crewOfflineOrphanAge {
			if os.RemoveAll(convDir) == nil {
				removed++
				freed += size
			}
			continue
		}
		sessions, err := os.ReadDir(convDir)
		if err != nil {
			continue
		}
		for _, s := range sessions {
			dir := filepath.Join(convDir, s.Name())
			if s.Type()&os.ModeSymlink != 0 || !s.IsDir() || !isRealDirNoSymlink(dir) {
				continue
			}
			path := filepath.Join(dir, "messages.jsonl")
			st, err := os.Lstat(path)
			if err != nil || !st.Mode().IsRegular() || now.Sub(st.ModTime()) < crewOfflineIdleTrimAge {
				continue
			}
			var ack crewOfflineCursor
			raw, err := os.ReadFile(filepath.Join(dir, "ack.json"))
			if err != nil || json.Unmarshal(raw, &ack) != nil {
				continue
			}
			base, err := crewOfflineJournalBase(dir)
			if err != nil || ack.Offset != base+st.Size() {
				continue // not fully confirmed: the next sync sends the rest and trims
			}
			if trimCrewOfflineJournal(path, ack.Offset, s.Name(), "idle_confirmed") == nil {
				if after, e := os.Lstat(path); e == nil && after.Size() < st.Size() {
					trimmed++
					freed += st.Size() - after.Size()
				}
			}
		}
	}
	if removed > 0 || trimmed > 0 {
		log.Printf("[AGENT_OFFLINE_COPY] project=%s event=journal_sweep removed=%d trimmed=%d bytes_freed=%d", project, removed, trimmed, freed)
	}
	return removed, trimmed, freed
}
