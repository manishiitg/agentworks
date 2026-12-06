package filesnapshots

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type fakeLooseWatch struct {
	fakeRepoWatch
	looseMu    sync.Mutex
	looseToken uint64
}

func (f *fakeLooseWatch) LooseToken() (uint64, bool) {
	f.looseMu.Lock()
	defer f.looseMu.Unlock()
	return f.looseToken, true
}

func (f *fakeLooseWatch) bumpLoose() {
	f.looseMu.Lock()
	f.looseToken++
	f.looseMu.Unlock()
}

func TestLooseWatchSkipsWalkWhenUnchangedAndInvalidatesOnChange(t *testing.T) {
	f := newCrew(t)
	f.repo("repo", map[string]string{"a.txt": "alpha\n"})
	f.put("notes/readme.md", "v1\n")
	f.put("notes/extra.txt", "keep\n")

	watch := &fakeLooseWatch{
		fakeRepoWatch: fakeRepoWatch{tokens: map[string]uint64{}},
		looseToken:    1,
	}
	f.s.Watch = watch

	before, err := f.s.BeginGitTurn(t.Context(), "loose-1")
	if err != nil {
		t.Fatalf("BeginGitTurn: %v", err)
	}
	if before.BeforeCapture.WalkedFiles < 2 {
		t.Fatalf("WalkedFiles = %d, want >= 2", before.BeforeCapture.WalkedFiles)
	}

	// Edit only inside the Git repo; loose token stays unchanged so the loose
	// directory walk should be reused with WalkMS == 0 while repo edit is tracked.
	f.put("repo/a.txt", "beta\n")
	watch.touch(filepath.Join(f.s.Root, "repo"))
	after, err := f.s.FinishGitTurn(t.Context(), "loose-1")
	if err != nil {
		t.Fatalf("FinishGitTurn: %v", err)
	}
	if after.AfterCapture.WalkMS != 0 {
		t.Fatalf("expected cached loose walk (WalkMS=0), got WalkMS=%d", after.AfterCapture.WalkMS)
	}
	comp, err := f.s.CompareSaved(t.Context(), []string{after.ID}, "", "", func(string) bool { return true })
	if err != nil || len(comp.Changes) != 1 || comp.Changes[0].Path != "repo/a.txt" {
		t.Fatalf("repo change mismatch: err=%v changes=%+v", err, comp.Changes)
	}

	// Now create a new loose file and advance the loose token; the next turn
	// must walk again and detect the new loose file.
	if _, err := f.s.BeginGitTurn(t.Context(), "loose-2"); err != nil {
		t.Fatalf("BeginGitTurn 2: %v", err)
	}
	f.put("notes/created.md", "new loose file\n")
	watch.bumpLoose()
	after2, err := f.s.FinishGitTurn(t.Context(), "loose-2")
	if err != nil {
		t.Fatalf("FinishGitTurn 2: %v", err)
	}
	comp2, err := f.s.CompareSaved(t.Context(), []string{after2.ID}, "", "", func(string) bool { return true })
	if err != nil {
		t.Fatalf("CompareSaved 2: %v", err)
	}
	found := false
	for _, c := range comp2.Changes {
		if c.Path == "notes/created.md" && c.Status == "A" {
			found = true
		}
	}
	if !found {
		t.Fatalf("new loose file not detected after loose token bump: %+v", comp2.Changes)
	}
}

func TestFinishGitTurnBatchedCommittedBeforeImagesAndCompareReviewReuse(t *testing.T) {
	f := newCrew(t)
	initial := map[string]string{}
	for i := 0; i < 12; i++ {
		initial[fmt.Sprintf("pkg/sub/file_%02d.txt", i)] = fmt.Sprintf("before-%02d\nline2\n", i)
	}
	initial["pkg/remove_me.txt"] = "goodbye\n"
	f.repo("app", initial)
	f.put("loose.txt", "before-loose\n")

	if _, err := f.s.BeginGitTurn(t.Context(), "batch-1"); err != nil {
		t.Fatalf("BeginGitTurn: %v", err)
	}
	for i := 0; i < 12; i++ {
		f.put(fmt.Sprintf("app/pkg/sub/file_%02d.txt", i), fmt.Sprintf("after-%02d\nline2\nline3\n", i))
	}
	if err := os.Remove(filepath.Join(f.s.Root, "app/pkg/remove_me.txt")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	f.put("app/pkg/added.txt", "hello-added\n")
	f.put("loose.txt", "after-loose\n")

	after, err := f.s.FinishGitTurn(t.Context(), "batch-1")
	if err != nil {
		t.Fatalf("FinishGitTurn: %v", err)
	}
	if after.Status != "complete" {
		t.Fatalf("status = %q, want complete (skipped=%v)", after.Status, after.Skipped)
	}
	comp, err := f.s.CompareSaved(t.Context(), []string{after.ID}, "", "", func(string) bool { return true })
	if err != nil {
		t.Fatalf("CompareSaved: %v", err)
	}
	byPath := map[string]Change{}
	for _, c := range comp.Changes {
		byPath[c.Path] = c
	}
	// Expect 12 modified + 1 deleted + 1 added in app + 1 modified loose = 15 changes.
	if len(byPath) != 15 {
		t.Fatalf("changes = %d, want 15 (%+v)", len(byPath), comp.Changes)
	}
	for i := 0; i < 12; i++ {
		p := fmt.Sprintf("app/pkg/sub/file_%02d.txt", i)
		c, ok := byPath[p]
		if !ok || c.Status != "M" || c.Checkout == nil || c.Checkout.Root != "app" {
			t.Fatalf("modified %s mismatch: %+v", p, c)
		}
	}
	if c, ok := byPath["app/pkg/remove_me.txt"]; !ok || c.Status != "D" || c.Checkout == nil || c.Checkout.Root != "app" {
		t.Fatalf("deleted mismatch: %+v", c)
	}
	if c, ok := byPath["app/pkg/added.txt"]; !ok || c.Status != "A" || c.Checkout == nil || c.Checkout.Root != "app" {
		t.Fatalf("added mismatch: %+v", c)
	}
	if c, ok := byPath["loose.txt"]; !ok || c.Status != "M" || c.Checkout != nil {
		t.Fatalf("loose mismatch: %+v", c)
	}

	// Verify exact before-image diff content for one of the batched committed files.
	fileComp, err := f.s.CompareSaved(t.Context(), []string{after.ID}, "app/pkg/sub/file_05.txt", "", func(string) bool { return true })
	if err != nil {
		t.Fatalf("CompareSaved single file: %v", err)
	}
	if fileComp.Diff == "" || fileComp.Changes[0].Path != "app/pkg/sub/file_05.txt" {
		t.Fatalf("expected non-empty diff for batched committed file, got %+v", fileComp)
	}
}

// #5873: FinishGitTurn must release s.lock and run retention pruning via
// async scheduleMaintenance instead of synchronously scanning turns/*.json
// while holding the store gate.
func TestFinishGitTurnSchedulesMaintenanceAsyncWithoutBlockingLock(t *testing.T) {
	f := newCrew(t)
	f.repo("app", map[string]string{"a.txt": "v1\n"})
	ctx := t.Context()

	origDelay := gcIdleDelay
	gcIdleDelay = 40 * time.Millisecond
	t.Cleanup(func() { gcIdleDelay = origDelay })

	if err := f.s.init(ctx); err != nil {
		t.Fatal(err)
	}
	// Seed an expired unreviewed turn record that prune() will remove.
	expired := Record{
		ID:          ID("expired-old-turn"),
		ExecutionID: "expired-old-turn",
		StartedAt:   time.Now().UTC().Add(-30 * 24 * time.Hour),
		Status:      "complete",
	}
	if err := f.s.save(expired); err != nil {
		t.Fatal(err)
	}

	if _, err := f.s.BeginGitTurn(ctx, "async-prune-1"); err != nil {
		t.Fatalf("BeginGitTurn: %v", err)
	}
	f.put("app/a.txt", "v2\n")
	if _, err := f.s.FinishGitTurn(ctx, "async-prune-1"); err != nil {
		t.Fatalf("FinishGitTurn: %v", err)
	}
	// Immediately after FinishGitTurn returns, the expired record should still
	// be on disk (not pruned synchronously inside FinishGitTurn's lock).
	if _, err := f.s.read(expired.ID); err != nil {
		t.Fatalf("expected FinishGitTurn not to prune synchronously under lock, read err=%v", err)
	}
	// Background scheduleMaintenance should prune it shortly after gcIdleDelay.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := f.s.read(expired.ID); os.IsNotExist(err) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("async scheduleMaintenance did not prune expired turn record after FinishGitTurn")
}
