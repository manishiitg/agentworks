package server

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// A network change once left the Mac retrying both connections every 10 s for two hours. The wait must grow to
// 5 min, and a network change must end it early so the fixed network is used again at once.
func TestDesktopBridgeRetryBacksOffAndRetriesOnNetworkChange(t *testing.T) {
	var b desktopBridgeBackoff
	now := time.Now()
	var waits []time.Duration
	for i := 0; i < 8; i++ {
		waits = append(waits, b.fail(now.Add(time.Duration(i)*time.Minute)))
	}
	want := []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second, 160 * time.Second, 5 * time.Minute, 5 * time.Minute, 5 * time.Minute}
	for i := range want {
		if waits[i] != want[i] {
			t.Fatalf("wait %d = %s, want %s (all %v)", i, waits[i], want[i], waits)
		}
	}
	if !b.since.Equal(now) || b.attempts != 8 {
		t.Fatalf("since/attempts = %s/%d, want first failure and 8", b.since, b.attempts)
	}
	b.reset()
	if got := b.fail(now); got != desktopBridgeRetryBase {
		t.Fatalf("after reset wait = %s, want %s", got, desktopBridgeRetryBase)
	}

	oldEvery, oldKey := desktopBridgeWatchEvery, desktopBridgeNetworkKey
	t.Cleanup(func() { desktopBridgeWatchEvery, desktopBridgeNetworkKey = oldEvery, oldKey })
	desktopBridgeWatchEvery = 5 * time.Millisecond
	var calls atomic.Int32
	desktopBridgeNetworkKey = func() string {
		if calls.Add(1) > 2 {
			return "10.0.0.2/24"
		}
		return "10.0.0.1/24"
	}
	started := time.Now()
	if why := desktopBridgeWait(context.Background(), time.Minute); why != "network_change" {
		t.Fatalf("wait ended with %q, want network_change", why)
	}
	if time.Since(started) > 5*time.Second {
		t.Fatalf("network change took %s to end the wait", time.Since(started))
	}
	desktopBridgeNetworkKey = func() string { return "same" }
	if why := desktopBridgeWait(context.Background(), 30*time.Millisecond); why != "" {
		t.Fatalf("full wait ended with %q, want \"\"", why)
	}
}
