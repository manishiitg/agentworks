package server

import (
	"context"
	"os"
	"testing"
	"time"
)

// #6383: on a fresh SSH machine the provider list took 14s because it waited
// for every CLI's --version while they self-updated, so the Mac's 6s proxy
// limit failed the AI tools check. A slow probe must not hold the list, and
// it still fills the cache for the next load.
func TestSlowCLIVersionProbeDoesNotHoldProviderList(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	oldProbe, oldLook, oldBudget := cliVersionProbeFn, cliLookPathFn, cliVersionWaitBudget
	t.Cleanup(func() {
		cliVersionProbeFn, cliLookPathFn, cliVersionWaitBudget = oldProbe, oldLook, oldBudget
		cliVersionCacheMu.Lock()
		delete(cliVersionCache, "codex-cli")
		cliVersionCacheMu.Unlock()
	})
	cliVersionWaitBudget = 100 * time.Millisecond
	cliLookPathFn = func(string) (string, error) { return exe, nil }
	cliVersionCacheMu.Lock()
	delete(cliVersionCache, "codex-cli")
	cliVersionCacheMu.Unlock()
	probed := make(chan struct{})
	cliVersionProbeFn = func(ctx context.Context, provider string) (string, error) {
		select {
		case <-time.After(400 * time.Millisecond):
		case <-ctx.Done():
			return "", ctx.Err()
		}
		close(probed)
		return "9.9.9", nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	started := time.Now()
	got := probeCodingCLIVersions(ctx, []string{"codex-cli"})
	cancel() // the request ends; the probe must keep going
	if took := time.Since(started); took > 300*time.Millisecond {
		t.Fatalf("provider list waited %s for a slow --version probe", took)
	}
	if got["codex-cli"].installed != "" {
		t.Fatalf("slow probe reported a version before it finished: %+v", got["codex-cli"])
	}
	select {
	case <-probed:
	case <-time.After(2 * time.Second):
		t.Fatal("background probe did not finish after the request ended")
	}
	cached := ""
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		cliVersionCacheMu.Lock()
		cached = cliVersionCache["codex-cli"].version
		cliVersionCacheMu.Unlock()
		if cached != "" {
			break
		}
	}
	if cached != "9.9.9" {
		t.Fatalf("background probe did not fill the cache, got %q", cached)
	}
}
