package filesnapshots

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type countingLooseRepoWatch struct {
	mu      sync.Mutex
	tokens  map[string]uint64
	loose   uint64
	settled atomic.Int32
}

func (w *countingLooseRepoWatch) Token(dir string) (uint64, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.tokens[dir], true
}
func (w *countingLooseRepoWatch) Located(string, string, string) {}
func (w *countingLooseRepoWatch) Settle()                        { w.settled.Add(1); time.Sleep(10 * time.Millisecond) }
func (w *countingLooseRepoWatch) LooseToken() (uint64, bool)     { return w.loose, true }

func TestGitTurnSettlesWatchOncePerCaptureEvenWithLooseWatch(t *testing.T) {
	f := newCrew(t)
	f.repo("app", map[string]string{"a.txt": "hello"})
	watch := &countingLooseRepoWatch{tokens: map[string]uint64{}, loose: 1}
	f.s.Watch = watch

	before, err := f.s.BeginGitTurn(t.Context(), "s4-once")
	if err != nil {
		t.Fatalf("BeginGitTurn failed: %v", err)
	}
	if got := watch.settled.Load(); got != 1 {
		t.Fatalf("expected BeginGitTurn to call Watch.Settle() once (not twice for turnPaths + planRepos), got %d", got)
	}
	if before.BeforeCapture.SettleMS < 5 {
		t.Fatalf("expected SettleMS to record watcher settle time, got %d", before.BeforeCapture.SettleMS)
	}

	after, err := f.s.FinishGitTurn(t.Context(), "s4-once")
	if err != nil {
		t.Fatalf("FinishGitTurn failed: %v", err)
	}
	if got := watch.settled.Load(); got != 2 {
		t.Fatalf("expected FinishGitTurn to call Watch.Settle() once more (total 2), got %d", got)
	}
	if after.AfterCapture.SettleMS < 5 {
		t.Fatalf("expected FinishGitTurn SettleMS to be recorded, got %d", after.AfterCapture.SettleMS)
	}
}

func TestCheckoutMakersAndTurnTimesConcurrentSingleflight(t *testing.T) {
	f := newCrew(t)
	f.repo("app", map[string]string{"a.txt": "hello"})
	if _, err := f.s.BeginGitTurn(t.Context(), "sf-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.FinishGitTurn(t.Context(), "sf-1"); err != nil {
		t.Fatal(err)
	}

	// Clear caches so all concurrent goroutines enter cold simultaneously.
	dir := filepath.Join(f.s.dir(), "turns")
	makersCache.Lock()
	delete(makersCache.byDir, dir)
	makersCache.Unlock()

	const workers = 6
	var wg sync.WaitGroup
	errs := make(chan error, workers*2)
	for range workers {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := f.s.CheckoutMakers(); err != nil {
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			times, err := f.s.TurnTimes()
			if err != nil {
				errs <- err
				return
			}
			if len(times) != 1 {
				t.Errorf("expected 1 turn time, got %d", len(times))
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent singleflight call failed: %v", err)
	}
}
