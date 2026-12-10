package server

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// desktopMacActiveIdleThreshold treats keyboard/mouse/trackpad input within 2 minutes as
	// actively working at the Mac so mobile push stays quiet while the user is at their desk.
	desktopMacActiveIdleThreshold = 2 * time.Minute
	desktopMacIdleCacheTTL        = 5 * time.Second
	crewMacActiveTTL              = 2 * time.Minute
)

var (
	macSystemIdleFn = queryMacSystemIdleDuration
	macIdleCacheMu  sync.Mutex
	macIdleCachedAt time.Time
	macIdleCached   time.Duration
	macIdleCachedOK bool
)

func boolPtr(v bool) *bool { return &v }

// desktopUserActiveOnMac reports whether the person appears to be actively working on this Mac.
// On macOS it checks system HID idle time (any app, not just AgentWorks); elsewhere it falls back
// to recent local AgentWorks focus heartbeats.
func desktopUserActiveOnMac(ctx context.Context) bool {
	if idle, ok := cachedMacSystemIdle(ctx); ok {
		return idle < desktopMacActiveIdleThreshold
	}
	return localNotifyFocusActive()
}

func cachedMacSystemIdle(ctx context.Context) (time.Duration, bool) {
	macIdleCacheMu.Lock()
	if !macIdleCachedAt.IsZero() && time.Since(macIdleCachedAt) < desktopMacIdleCacheTTL {
		idle, ok := macIdleCached, macIdleCachedOK
		macIdleCacheMu.Unlock()
		return idle, ok
	}
	macIdleCacheMu.Unlock()

	idle, ok := macSystemIdleFn(ctx)
	macIdleCacheMu.Lock()
	macIdleCachedAt = time.Now()
	macIdleCached = idle
	macIdleCachedOK = ok
	macIdleCacheMu.Unlock()
	return idle, ok
}

func resetMacIdleCache() {
	macIdleCacheMu.Lock()
	macIdleCachedAt = time.Time{}
	macIdleCached = 0
	macIdleCachedOK = false
	macIdleCacheMu.Unlock()
}

func queryMacSystemIdleDuration(ctx context.Context) (time.Duration, bool) {
	if runtime.GOOS != "darwin" {
		return 0, false
	}
	runCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(runCtx, "/usr/sbin/ioreg", "-c", "IOHIDSystem").Output()
	if err != nil {
		return 0, false
	}
	return parseIOHIDIdleTime(string(out))
}

func parseIOHIDIdleTime(output string) (time.Duration, bool) {
	for _, line := range strings.Split(output, "\n") {
		if !strings.Contains(line, `"HIDIdleTime"`) {
			continue
		}
		_, rhs, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		ns, err := strconv.ParseInt(strings.TrimSpace(rhs), 10, 64)
		if err != nil || ns < 0 {
			continue
		}
		return time.Duration(ns), true
	}
	return 0, false
}

func localNotifyFocusActive() bool {
	active := false
	notifyFocus.Range(func(_, value any) bool {
		entry, ok := value.(notifyFocusEntry)
		if ok && entry.session != "" && time.Since(entry.at) < notifyFocusTTL {
			active = true
			return false
		}
		return true
	})
	return active
}

// hasNextFenceBlock reports whether a reply contains a ```next summary/next-steps card block.
func hasNextFenceBlock(raw string) bool {
	pos := 0
	for pos < len(raw) {
		idx := strings.Index(raw[pos:], "```")
		if idx < 0 {
			return false
		}
		afterTicks := pos + idx + 3
		if afterTicks+4 <= len(raw) && strings.EqualFold(raw[afterTicks:afterTicks+4], "next") {
			rest := raw[afterTicks+4:]
			if len(rest) == 0 || rest[0] == '\n' || rest[0] == '\r' || rest[0] == ' ' || rest[0] == '\t' {
				return true
			}
		}
		pos = afterTicks
	}
	return false
}
