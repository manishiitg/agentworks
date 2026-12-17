package server

import (
	"strings"
	"testing"
	"time"
)

const goroutineProfileFixture = `goroutine profile: total 340
200 @ 0x1 0x2 0x3
#	0x1	internal/poll.runtime_pollWait+0x9f	/go/src/runtime/netpoll.go:351
#	0x2	net/http.(*persistConn).readLoop+0x10	/go/src/net/http/transport.go:2325

90 @ 0x1 0x4 0x5
# labels: {"area":"feed"}
#	0x1	io.ReadFull+0x9f	/go/src/io/io.go:351
#	0x4	github.com/manishiitg/coding-agent-loop/agent_go/cmd/server.(*StreamingAPI).liveFeed+0x22	/src/live_feed.go:10
#	0x5	net/http.(*conn).serve+0x33	/go/src/net/http/server.go:2092

30 @ 0x1 0x6
#	0x6	github.com/manishiitg/coding-agent-loop/agent_go/cmd/server.(*StreamingAPI).liveFeed+0x99	/src/live_feed.go:44
#	0x5	net/http.(*conn).serve+0x33	/go/src/net/http/server.go:2092

20 @ 0x1 0x7
#	0x7	github.com/manishiitg/coding-agent-loop/agent_go/cmd/server.watch.func1+0x99	/src/watch.go:44
`

func TestGoroutineLogNamesTheLargestSites(t *testing.T) {
	g := &goroutineLogger{dump: func() string { return goroutineProfileFixture }}
	got := g.check(340, time.Now())
	want := []string{
		"[GOROUTINES] event=top total=340 site=poll.runtime_pollWait<http.(*persistConn).readLoop n=200",
		"[GOROUTINES] event=top total=340 site=server.(*StreamingAPI).liveFeed<http.(*conn).serve n=120",
		"[GOROUTINES] event=top total=340 site=server.watch.func1 n=20",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestGoroutineLogOnlyWhenHighAndGrowing(t *testing.T) {
	dumps := 0
	g := &goroutineLogger{dump: func() string { dumps++; return goroutineProfileFixture }}
	start := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	for _, step := range []struct {
		minute, count, dumps int
		why                  string
	}{
		{0, goroutineLogAbove, 0, "not above the limit"},
		{1, 320, 1, "first time above it"},
		{5, 400, 1, "growing, but within the gap"},
		{11, 400, 2, "growing after the gap"},
		{30, 410, 2, "steady"},
		{31, 350, 2, "falling"},
		{50, 380, 3, "climbing again from the lower count"},
	} {
		g.check(step.count, start.Add(time.Duration(step.minute)*time.Minute))
		if dumps != step.dumps {
			t.Fatalf("minute %d count %d (%s): %d snapshots, want %d", step.minute, step.count, step.why, dumps, step.dumps)
		}
	}
}

// The real profile must parse: a Go release that changes its text would silently log nothing.
func TestGoroutineLogReadsTheRealProfile(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	for range 40 {
		go func() { <-release }()
	}
	total := 0
	found := false
	for _, site := range goroutineSites(newGoroutineLogger().dump()) {
		total += site.count
		found = found || (site.count >= 40 && strings.Contains(site.name, "TestGoroutineLogReadsTheRealProfile"))
	}
	if !found || total < 41 {
		t.Fatalf("40 waiting goroutines not grouped under this test (total %d)", total)
	}
}
