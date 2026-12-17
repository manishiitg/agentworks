package server

import (
	"bytes"
	"fmt"
	"log"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The minute [MEM] line shows how many goroutines run, not what they are, so a count that climbs all day names no
// owner. Once it is above goroutineLogAbove and still growing, the code that holds them is logged, at most once per
// goroutineLogGap: one snapshot, grouped by call site, no stacks or values in the log.
const (
	goroutineLogAbove = 300
	goroutineLogRise  = 25
	goroutineLogGap   = 10 * time.Minute
	goroutineLogTop   = 6
)

type goroutineLogger struct {
	// low is the lowest count since the last report; growth is measured from it, so a count that fell and climbs
	// again is reported again, and a steady one is not.
	low  int
	last time.Time
	dump func() string
}

func newGoroutineLogger() *goroutineLogger {
	return &goroutineLogger{dump: func() string {
		var out bytes.Buffer
		_ = pprof.Lookup("goroutine").WriteTo(&out, 1)
		return out.String()
	}}
}

// check returns the lines to log for this minute's count, none while the count is low or not growing.
func (g *goroutineLogger) check(count int, now time.Time) []string {
	if count <= goroutineLogAbove {
		g.low = 0
		return nil
	}
	if g.low > count {
		g.low = count
	}
	if (g.low > 0 && count < g.low+goroutineLogRise) || (!g.last.IsZero() && now.Sub(g.last) < goroutineLogGap) {
		return nil
	}
	g.low, g.last = count, now
	sites := goroutineSites(g.dump())
	if len(sites) > goroutineLogTop {
		sites = sites[:goroutineLogTop]
	}
	lines := make([]string, 0, len(sites))
	for _, site := range sites {
		lines = append(lines, fmt.Sprintf("[GOROUTINES] event=top total=%d site=%s n=%d", count, site.name, site.count))
	}
	return lines
}

func (g *goroutineLogger) log(count int, now time.Time) {
	for _, line := range g.check(count, now) {
		log.Print(line)
	}
}

type goroutineSite struct {
	name  string
	count int
}

// goroutineSites groups a goroutine profile (debug=1) by what started each goroutine and, when it is inside this
// product's code, the innermost own function it waits in: "<own function><<started as>". Largest group first.
func goroutineSites(profile string) []goroutineSite {
	totals := map[string]int{}
	count, own, entry, innermost := 0, "", "", ""
	flush := func() {
		if count > 0 && entry != "" {
			name := entry
			if at := firstNonEmptyTrimmed(own, innermost); at != entry {
				name = at + "<" + entry
			}
			totals[name] += count
		}
		count, own, entry, innermost = 0, "", "", ""
	}
	for _, line := range strings.Split(profile, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == "@" {
			flush()
			count, _ = strconv.Atoi(fields[0])
			continue
		}
		if len(fields) < 3 || fields[0] != "#" || !strings.HasPrefix(fields[1], "0x") {
			continue
		}
		function := fields[2]
		if at := strings.LastIndex(function, "+0x"); at > 0 {
			function = function[:at]
		}
		short := function[strings.LastIndexByte(function, '/')+1:]
		if innermost == "" {
			innermost = short
		}
		if own == "" && strings.Contains(function, "manishiitg/") {
			own = short
		}
		entry = short
	}
	flush()
	sites := make([]goroutineSite, 0, len(totals))
	for name, total := range totals {
		sites = append(sites, goroutineSite{name: name, count: total})
	}
	sort.Slice(sites, func(i, j int) bool {
		if sites[i].count != sites[j].count {
			return sites[i].count > sites[j].count
		}
		return sites[i].name < sites[j].name
	})
	return sites
}
