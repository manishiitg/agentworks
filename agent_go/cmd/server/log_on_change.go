package server

import (
	"fmt"
	"log"
	"sync"
	"time"
)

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

func logOnChange(key, format string, args ...any) {
	logOnChangeEvery(key, logOnChangeRepeat, format, args...)
}

// logOnChangeEvery is logOnChange with its own repeat for an unchanged line (use logOnChangeSteady for lines keyed by
// agent, viewer or client).
func logOnChangeEvery(key string, every time.Duration, format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	now := time.Now()
	if v, ok := logOnChangeLast.Load(key); ok {
		if last := v.(logOnChangeEntry); last.line == line && now.Sub(last.at) < every {
			return
		}
	}
	logOnChangeLast.Store(key, logOnChangeEntry{line: line, at: now})
	log.Print(line)
}
