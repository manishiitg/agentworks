package server

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// logOpaqueUserID returns a stable log-safe user identifier: never a display name,
// email address, or newline-bearing string. Legacy email-shaped IDs become a short hash.
func logOpaqueUserID(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "-"
	}
	if strings.ContainsAny(value, "@\r\n") {
		return shortHash(value)
	}
	return value
}

// logOnChange is the one way to log anything a screen or client polls (lists, menus, live views, empty sync checks):
// the line is written only when it differs from the last one for the same key, and an unchanged one at most every
// logOnChangeRepeat, so the log still shows the poll is happening. Leave out values that change on every call (ms=,
// timestamps) or every poll looks like a change. Key = area|project|person (or similar), so the map stays small.
// Polled Team lines were a third of the server log before this (PLAT-746-2041).
const logOnChangeRepeat = 10 * time.Minute

// logOnChangeSteady is the repeat for steady per-agent, per-viewer or per-client lines (presence recorded, live views,
// empty sync rounds): with dozens of keys a 10-minute repeat each still added several lines a minute (log check 7 Dec).
const logOnChangeSteady = time.Hour

type logOnChangeEntry struct {
	line string
	at   time.Time
}

var logOnChangeLast sync.Map

func logOnChange(key, format string, args ...any) bool {
	return logOnChangeEvery(key, logOnChangeRepeat, format, args...)
}

// logOnChangeEvery is logOnChange with its own repeat for an unchanged line (use logOnChangeSteady for lines keyed by
// agent, viewer or client). Zero means transitions only, including concurrent first reads.
func logOnChangeEvery(key string, every time.Duration, format string, args ...any) bool {
	line := fmt.Sprintf(format, args...)
	now := time.Now()
	if every == 0 {
		// Claim the change atomically: several panel reads can start together.
		next := logOnChangeEntry{line: line, at: now}
		for {
			old, loaded := logOnChangeLast.LoadOrStore(key, next)
			if !loaded {
				break
			}
			if old.(logOnChangeEntry).line == line {
				return false
			}
			if logOnChangeLast.CompareAndSwap(key, old, next) {
				break
			}
		}
		log.Print(line)
		return true
	}
	if v, ok := logOnChangeLast.Load(key); ok {
		if last := v.(logOnChangeEntry); last.line == line && now.Sub(last.at) < every {
			return false
		}
	}
	logOnChangeLast.Store(key, logOnChangeEntry{line: line, at: now})
	log.Print(line)
	return true
}

// logAtMostEvery writes a summary line whose numbers change on every call (batch sizes, counts) at most once per
// every for the key, whatever it says; use it for successful reads that would otherwise log on each request.
func logAtMostEvery(key string, every time.Duration, format string, args ...any) {
	now := time.Now()
	if v, ok := logOnChangeLast.Load(key); ok && now.Sub(v.(logOnChangeEntry).at) < every {
		return
	}
	logOnChangeLast.Store(key, logOnChangeEntry{at: now})
	log.Printf(format, args...)
}
