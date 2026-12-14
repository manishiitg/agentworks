package server

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// Keep for me holds (owner, 14 Dec): once the person presses Keep for me on a worker's question or next card, the
// worker's later questions and next cards stay with the person too, with no countdown to the parent. The hold ends
// when the parent messages the worker or a schedule starts a turn in it; the person's own messages keep it.

var (
	workerKeptMu     sync.Mutex
	workerKept       map[string]bool // session -> held with the person
	workerKeptLoaded bool
)

var workerKeptPath = func() (string, error) {
	p, err := workerNextCardsPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "worker-kept.json"), nil
}

func loadWorkerKeptLocked() {
	if workerKeptLoaded {
		return
	}
	workerKeptLoaded = true
	workerKept = map[string]bool{}
	path, err := workerKeptPath()
	if err != nil {
		return
	}
	if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &workerKept)
	}
}

func saveWorkerKeptLocked() {
	path, err := workerKeptPath()
	if err != nil {
		log.Printf("[WORKER_FORWARD] event=hold_save_failed reason=no_state_root err=%v", err)
		return
	}
	raw, _ := json.Marshal(workerKept)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		err = fsutil.WriteFileAtomic(path, raw, 0o600)
	}
	if err != nil {
		log.Printf("[WORKER_FORWARD] event=hold_save_failed reason=write err=%v", err)
	}
}

// workerKeptWithPerson reports whether the worker's cards stay with the person (Keep for me was pressed).
func workerKeptWithPerson(sessionID string) bool {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	workerKeptMu.Lock()
	defer workerKeptMu.Unlock()
	loadWorkerKeptLocked()
	return workerKept[sessionID]
}

// setWorkerKept starts (on) or ends (off) the hold; reason is keep_for_me, parent_message or scheduled.
func setWorkerKept(sessionID string, on bool, reason string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	workerKeptMu.Lock()
	loadWorkerKeptLocked()
	if workerKept[sessionID] == on {
		workerKeptMu.Unlock()
		return
	}
	if on {
		workerKept[sessionID] = true
	} else {
		delete(workerKept, sessionID)
	}
	saveWorkerKeptLocked()
	workerKeptMu.Unlock()
	log.Printf("[WORKER_FORWARD] event=hold session=%s held=%t reason=%s", sessionID, on, reason)
}
