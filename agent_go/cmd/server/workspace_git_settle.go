package server

import "sync"

// settleBarrier coalesces concurrent watcher settle() calls into at most one
// active flush plus one queued follow-up wave (#6317). Every caller is
// guaranteed that a flush started AFTER it entered settle() completes before it
// returns (so no edit made prior to settle() is missed), while N concurrent
// callers never stack N serialized flushes behind a mutex.
type settleBarrier struct {
	mu      sync.Mutex
	running bool
	waiting chan struct{}
}

func (b *settleBarrier) settle(flush func()) {
	b.mu.Lock()
	if b.running {
		wait := b.waiting
		if wait == nil {
			wait = make(chan struct{})
			b.waiting = wait
		}
		b.mu.Unlock()
		<-wait
		return
	}
	b.running = true
	b.mu.Unlock()

	var wake chan struct{}
	for {
		flush()
		if wake != nil {
			close(wake)
		}
		b.mu.Lock()
		wake = b.waiting
		if wake == nil {
			b.running = false
			b.mu.Unlock()
			return
		}
		b.waiting = nil
		b.mu.Unlock()
	}
}
