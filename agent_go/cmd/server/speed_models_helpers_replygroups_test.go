package server

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func TestReplyGroupColdFallbackServesSummaryAndWarmsAsync(t *testing.T) {
	origFn := replyGroupChangesFn
	replyGroupCache.Lock()
	origEntries := replyGroupCache.entries
	origRefreshing := replyGroupCache.refreshing
	replyGroupCache.entries = make(map[string]replyGroupCacheEntry)
	replyGroupCache.refreshing = make(map[string]bool)
	replyGroupCache.Unlock()
	t.Cleanup(func() {
		replyGroupChangesFn = origFn
		replyGroupCache.Lock()
		replyGroupCache.entries = origEntries
		replyGroupCache.refreshing = origRefreshing
		replyGroupCache.Unlock()
	})

	warmStarted := make(chan struct{}, 1)
	releaseWarm := make(chan struct{})
	var liveCalls atomic.Int32
	replyGroupChangesFn = func(ctx context.Context, root string, changes []filesnapshots.Change, newRepos []string, allow func(string) bool) []filesnapshots.Group {
		liveCalls.Add(1)
		select {
		case warmStarted <- struct{}{}:
		default:
		}
		<-releaseWarm
		return []filesnapshots.Group{{
			Kind:   "repo",
			Root:   "repo-a",
			Branch: "live-branch",
			Files:  []filesnapshots.Change{{Path: "repo-a/main.go", Status: "modified"}},
		}}
	}

	roots := crewroot.Roots{Files: "/tmp/files", Virtual: "Crew/test"}
	comp := filesnapshots.Comparison{
		Record:  filesnapshots.Record{ID: "snap-cold-fallback"},
		Changes: []filesnapshots.Change{{Path: "repo-a/main.go", Status: "modified"}},
	}
	fallback := []filesnapshots.Group{{
		Kind:   "repo",
		Root:   "Crew/test/_files/repo-a",
		Branch: "saved-branch",
		Files:  []filesnapshots.Change{{Path: "Crew/test/_files/repo-a/main.go", Status: "modified"}},
	}}
	allowAll := func(string) bool { return true }

	// Cold call with fallback must return immediately with stripped prefix without blocking on releaseWarm.
	start := time.Now()
	got := cachedReplyGroupChangesWithFallback(context.Background(), roots, "Crew/test/_files/", comp, allowAll, fallback)
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("cold fallback blocked for %v", elapsed)
	}
	if len(got) != 1 || got[0].Branch != "saved-branch" || got[0].Root != "repo-a" || got[0].Files[0].Path != "repo-a/main.go" {
		t.Fatalf("unexpected fallback groups: %+v", got)
	}

	// Wait for background warm-up to start, release it, and wait for cache population.
	select {
	case <-warmStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("background warm-up did not start")
	}
	close(releaseWarm)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		warm := cachedReplyGroupChangesWithFallback(context.Background(), roots, "Crew/test/_files/", comp, allowAll, fallback)
		if len(warm) == 1 && warm[0].Branch == "live-branch" {
			if liveCalls.Load() != 1 {
				t.Fatalf("expected 1 background live call, got %d", liveCalls.Load())
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Disallowed path in fallback must bypass fallback and enforce allow.
	compDenied := filesnapshots.Comparison{
		Record:  filesnapshots.Record{ID: "snap-cold-denied"},
		Changes: []filesnapshots.Change{{Path: "repo-a/secret.go", Status: "modified"}},
	}
	fallbackDenied := []filesnapshots.Group{{
		Kind:   "repo",
		Root:   "Crew/test/_files/repo-a",
		Branch: "saved-branch",
		Files:  []filesnapshots.Change{{Path: "Crew/test/_files/repo-a/secret.go", Status: "modified"}},
	}}
	allowNone := func(string) bool { return false }
	denied := cachedReplyGroupChangesWithFallback(context.Background(), roots, "Crew/test/_files/", compDenied, allowNone, fallbackDenied)
	if len(denied) != 1 || denied[0].Branch != "live-branch" {
		t.Fatalf("expected disallowed fallback to fall through to live call, got %+v", denied)
	}
}
