package server

import (
	"context"
	"log"
	"net"
	"sort"
	"strings"
	"time"
)

// The Mac app's AgentBridge link to each saved connection retries with a growing wait instead of every 10 s.
// After a network change the Mac kept retrying both connections every 10 s for two hours (1,004 retry lines,
// health check 19 Dec). The wait doubles from 10 s up to 5 min and starts over when the Mac wakes from sleep or
// its network addresses change, so a fixed network is used again within seconds.
var (
	desktopBridgeRetryBase    = 10 * time.Second
	desktopBridgeRetryMax     = 5 * time.Minute
	desktopBridgeHealthyAfter = time.Minute     // a session that ran this long was working: start the wait over
	desktopBridgeWatchEvery   = 5 * time.Second // how often a wait checks for wake or a network change
	desktopBridgeNetworkKey   = desktopNetworkFingerprint
)

type desktopBridgeBackoff struct {
	attempts int
	since    time.Time // first failure of the current run of failures
}

// fail records one failed session and returns how long to wait before the next try.
func (b *desktopBridgeBackoff) fail(now time.Time) time.Duration {
	if b.attempts == 0 {
		b.since = now
	}
	b.attempts++
	wait := desktopBridgeRetryBase
	for i := 1; i < b.attempts && wait < desktopBridgeRetryMax; i++ {
		wait *= 2
	}
	if wait > desktopBridgeRetryMax {
		wait = desktopBridgeRetryMax
	}
	return wait
}

func (b *desktopBridgeBackoff) reset() { *b = desktopBridgeBackoff{} }

// desktopNetworkFingerprint names this Mac's current non-loopback addresses, so a wait can tell when the
// network changed (Wi-Fi switch, VPN up or down).
func desktopNetworkFingerprint() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	out := make([]string, 0, len(addrs))
	for _, a := range addrs {
		if ip, ok := a.(*net.IPNet); ok && !ip.IP.IsLoopback() && !ip.IP.IsLinkLocalUnicast() {
			out = append(out, ip.String())
		}
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// desktopBridgeWait sleeps for wait, returning early with a reason when the Mac wakes from sleep ("wake") or its
// network addresses change ("network_change"). It returns "" when the full wait passed or ctx ended.
func desktopBridgeWait(ctx context.Context, wait time.Duration) string {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(desktopBridgeWatchEvery)
	defer tick.Stop()
	network := desktopBridgeNetworkKey()
	lastWall, lastMono := sshWallNow(), time.Now()
	for {
		select {
		case <-ctx.Done():
			return ""
		case <-deadline.C:
			return ""
		case <-tick.C:
			nowWall, nowMono := sshWallNow(), time.Now()
			slept := nowWall.Sub(lastWall) - nowMono.Sub(lastMono)
			lastWall, lastMono = nowWall, nowMono
			if slept >= sshWakeJumpThreshold {
				return "wake"
			}
			if current := desktopBridgeNetworkKey(); current != network {
				return "network_change"
			}
		}
	}
}

func (api *StreamingAPI) runDesktopAgentBridge(ctx context.Context, connectionID string) {
	var backoff desktopBridgeBackoff
	for ctx.Err() == nil {
		started := time.Now()
		// Credentials stay in the existing saved connection, never an agent's tools,
		// project files or a second credential store.
		err := api.desktopAgentBridgeSession(ctx, connectionID)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) >= desktopBridgeHealthyAfter && backoff.attempts > 0 {
			log.Printf("[AGENTBRIDGE_APP] event=recovered connection=%s attempts=%d down_s=%d", connectionID, backoff.attempts, int(started.Sub(backoff.since).Seconds()))
			backoff.reset()
		}
		reason := "retry"
		if err != nil {
			reason = desktopBridgeRetryReason(err)
		}
		wait := backoff.fail(time.Now())
		// One line per change of reason or wait, so a long outage logs about six lines, not one every 10 s.
		logOnChange("agentbridge_app|retrying|"+connectionID, "[AGENTBRIDGE_APP] event=retrying connection=%s device=%s reason=%s backoff=%s since=%s", connectionID, desktopMachineID(), reason, wait, backoff.since.Format(time.RFC3339))
		if why := desktopBridgeWait(ctx, wait); why != "" {
			log.Printf("[AGENTBRIDGE_APP] event=retry_now connection=%s reason=%s attempts=%d", connectionID, why, backoff.attempts)
			backoff.reset()
		}
	}
}

func desktopBridgeRetryReason(err error) string {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "bound to another device") || strings.Contains(msg, "device_id_mismatch"):
		return "device_id_mismatch"
	case strings.Contains(msg, "revoked") || strings.Contains(msg, "device_revoked"):
		return "device_revoked"
	case strings.Contains(msg, "401") || strings.Contains(msg, "403") || strings.Contains(msg, "signed-in app account"):
		return "auth_rejected"
	}
	return "retry"
}
