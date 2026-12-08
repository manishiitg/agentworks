package server

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSettleBarrierCoalescesConcurrentWaitersIntoOneFollowUpWave(t *testing.T) {
	var b settleBarrier
	var flushes atomic.Int32
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})

	flush := func() {
		n := flushes.Add(1)
		if n == 1 {
			close(firstStarted)
			<-releaseFirst
			return
		}
		time.Sleep(15 * time.Millisecond)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		b.settle(flush)
	}()

	<-firstStarted

	// Launch 8 concurrent callers while flush #1 is running: all 8 must coalesce
	// into a single follow-up wave (flush #2), not 8 serialized flushes.
	const waiters = 8
	for range waiters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b.settle(flush)
		}()
	}
	// Give waiters a moment to queue on b.waiting before releasing flush #1.
	time.Sleep(20 * time.Millisecond)
	close(releaseFirst)
	wg.Wait()

	if got := flushes.Load(); got != 2 {
		t.Fatalf("expected 1 active + 1 coalesced wave = 2 flushes for %d concurrent waiters, got %d", waiters+1, got)
	}
}
