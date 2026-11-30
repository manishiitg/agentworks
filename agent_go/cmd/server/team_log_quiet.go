package server

import (
	"fmt"
	"log"
	"sync"
	"time"
)

// Polled reads (the Team tab, activity feed, menus, Team lists, sync checks) used to log a line on every poll, about a
// third of the server log, which buried the lines that explain a report. logOnChange writes such a line only when it
// differs from the last one for the same key, and repeats an unchanged one at most every logOnChangeRepeat so the log
// still shows the screen is polling. Keys are per area, project and person, so the map stays small.
const logOnChangeRepeat = 10 * time.Minute

type logOnChangeEntry struct {
	line string
	at   time.Time
}

var logOnChangeLast sync.Map

func logOnChange(key, format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	now := time.Now()
	if v, ok := logOnChangeLast.Load(key); ok {
		if last := v.(logOnChangeEntry); last.line == line && now.Sub(last.at) < logOnChangeRepeat {
			return
		}
	}
	logOnChangeLast.Store(key, logOnChangeEntry{line: line, at: now})
	log.Print(line)
}
