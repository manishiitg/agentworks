package server

import (
	"context"
	"encoding/json"
	"os/exec"
	"regexp"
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
	_, _, ok := extractNextFenceCard(raw)
	return ok
}

// extractNextFenceCard parses the last ```next JSON block in raw and returns its question and summary.
func extractNextFenceCard(raw string) (question, summary string, hasNext bool) {
	pos := 0
	for pos < len(raw) {
		idx := strings.Index(raw[pos:], "```")
		if idx < 0 {
			break
		}
		afterTicks := pos + idx + 3
		if afterTicks+4 <= len(raw) && strings.EqualFold(raw[afterTicks:afterTicks+4], "next") {
			rest := raw[afterTicks+4:]
			if len(rest) == 0 || rest[0] == '\n' || rest[0] == '\r' || rest[0] == ' ' || rest[0] == '\t' {
				hasNext = true
				nl := strings.IndexByte(rest, '\n')
				if nl < 0 {
					break
				}
				bodyStart := afterTicks + 4 + nl + 1
				closeIdx := strings.Index(raw[bodyStart:], "```")
				if closeIdx < 0 {
					break
				}
				payload := strings.TrimSpace(raw[bodyStart : bodyStart+closeIdx])
				var card struct {
					Summary  string `json:"summary"`
					Question string `json:"question"`
				}
				if json.Unmarshal([]byte(payload), &card) == nil {
					if q := strings.TrimSpace(card.Question); q != "" {
						question = q
					}
					if s := strings.TrimSpace(card.Summary); s != "" {
						summary = s
					}
				}
				pos = bodyStart + closeIdx + 3
				continue
			}
		}
		pos = afterTicks
	}
	return question, summary, hasNext
}

var (
	notifyMarkdownLinkRe  = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	notifyInlineMarkersRe = regexp.MustCompile("[`*_~]+")
)

const notifySnippetMaxRunes = 140

// cleanNotificationSnippet turns an assistant reply or approval prompt into a clean, single-line
// push notification body (stripping ```next blocks, markdown links/formatting, and code fences).
func cleanNotificationSnippet(raw string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = notifySnippetMaxRunes
	}
	cleaned := strings.TrimSpace(stripNextFenceBlock(raw))
	if cleaned == "" {
		return ""
	}
	parts := make([]string, 0, 4)
	totalRunes := 0
	for _, line := range strings.Split(cleaned, "\n") {
		if isEmptyMarkdownLine(line) {
			continue
		}
		trimmed := strings.TrimSpace(line)
		trimmed = strings.TrimSpace(strings.TrimLeft(trimmed, "#>"))
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			trimmed = strings.TrimSpace(trimmed[2:])
		}
		if isEmptyMarkdownLine(trimmed) {
			continue
		}
		trimmed = notifyMarkdownLinkRe.ReplaceAllString(trimmed, "$1")
		trimmed = notifyInlineMarkersRe.ReplaceAllString(trimmed, "")
		trimmed = strings.Join(strings.Fields(trimmed), " ")
		if trimmed == "" {
			continue
		}
		parts = append(parts, trimmed)
		totalRunes += len([]rune(trimmed)) + 1
		if totalRunes >= maxRunes+20 {
			break
		}
	}
	joined := strings.TrimSpace(strings.Join(parts, " "))
	if joined == "" {
		return ""
	}
	runes := []rune(joined)
	if len(runes) <= maxRunes {
		return joined
	}
	cut := strings.TrimSpace(string(runes[:maxRunes-1]))
	if idx := strings.LastIndexByte(cut, ' '); idx > maxRunes/2 {
		cut = strings.TrimSpace(cut[:idx])
	}
	cut = strings.TrimRight(cut, ",;:-")
	return cut + "…"
}
