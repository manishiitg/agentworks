package server

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// stepTiming splits one request's time into named steps, for a log line that shows where it went. A nil *stepTiming
// (a caller that does not time its steps) does nothing.
type stepTiming struct {
	started, last time.Time
	steps         []string
}

type stepTimingKey struct{}

func withStepTiming(ctx context.Context) (context.Context, *stepTiming) {
	now := time.Now()
	t := &stepTiming{started: now, last: now}
	return context.WithValue(ctx, stepTimingKey{}, t), t
}

func stepTimingFrom(ctx context.Context) *stepTiming {
	t, _ := ctx.Value(stepTimingKey{}).(*stepTiming)
	return t
}

// mark ends the current step and names it.
func (t *stepTiming) mark(step string) {
	if t == nil {
		return
	}
	now := time.Now()
	t.steps = append(t.steps, fmt.Sprintf("%s_ms=%d", step, now.Sub(t.last).Milliseconds()))
	t.last = now
}

func (t *stepTiming) totalMS() int64 { return t.last.Sub(t.started).Milliseconds() }

func (t *stepTiming) String() string { return strings.Join(t.steps, " ") }
