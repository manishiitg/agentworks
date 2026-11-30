package server

import (
	"log"
	"runtime"
	"sync"
	"time"
)

// Observe slow holders without logging account IDs, message text or credentials.
// The lock serializes each read-check-modify-save of the mailbox; the save itself
// is one SQLite transaction. Presence and plain reads never take it.
type agentMessageMutex struct {
	mu       sync.Mutex
	acquired time.Time
	caller   string
	wait     time.Duration
}

func (m *agentMessageMutex) Lock() {
	start := time.Now()
	m.mu.Lock()
	m.acquired = time.Now()
	m.caller = "unknown"
	if pc, _, _, ok := runtime.Caller(1); ok {
		if f := runtime.FuncForPC(pc); f != nil {
			m.caller = f.Name()
		}
	}
	m.wait = m.acquired.Sub(start)
}

func (m *agentMessageMutex) Unlock() {
	hold, caller, wait := time.Since(m.acquired), m.caller, m.wait
	m.mu.Unlock()
	if wait > time.Second {
		log.Printf("[AGENT_MESSAGE_LOCK] wait caller=%s duration=%s", caller, wait.Round(time.Millisecond))
	}
	if hold > time.Second {
		log.Printf("[AGENT_MESSAGE_LOCK] hold caller=%s duration=%s", caller, hold.Round(time.Millisecond))
	}
}

// A busy mailbox reader is reported at most once per window.
const agentMailboxReadWindow = 10 * time.Minute

// Count read callers even when warm-cache operations are below the slow-log
// threshold. Only source function names and counts are recorded.
var agentMailboxReaders struct {
	sync.Mutex
	counts map[string]struct {
		since time.Time
		calls int
	}
}

func agentMailboxReadCaller() string {
	caller := "unknown"
	if pc, _, _, ok := runtime.Caller(2); ok {
		if f := runtime.FuncForPC(pc); f != nil {
			caller = f.Name()
		}
	}
	now := time.Now()
	agentMailboxReaders.Lock()
	if agentMailboxReaders.counts == nil {
		agentMailboxReaders.counts = make(map[string]struct {
			since time.Time
			calls int
		})
	}
	count := agentMailboxReaders.counts[caller]
	if count.since.IsZero() {
		count.since = now
	}
	count.calls++
	if elapsed := now.Sub(count.since); elapsed >= agentMailboxReadWindow {
		// Only a caller reading more than once a second is worth a line; normal polling stays quiet.
		if count.calls >= int(agentMailboxReadWindow.Seconds()) {
			log.Printf("[AGENT_MAILBOX_READS] caller=%s calls=%d window_ms=%d", caller, count.calls, elapsed.Milliseconds())
		}
		count.since, count.calls = now, 0
	}
	agentMailboxReaders.counts[caller] = count
	agentMailboxReaders.Unlock()
	return caller
}
