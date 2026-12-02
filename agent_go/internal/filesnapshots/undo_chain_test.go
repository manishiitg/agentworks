package filesnapshots

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A whole chat's Revert takes each file back to how the chat found it, across
// replies, and leaves a file someone changed afterwards alone (#5364).
func TestUndoChainRevertsWholeChat(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	s := Store{Root: filepath.Join(base, "files"), Private: filepath.Join(base, "private")}
	write := func(name, data string) {
		t.Helper()
		p := filepath.Join(s.Root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(s.Root, name))
		if err != nil {
			return "<missing>"
		}
		return string(b)
	}
	reply := func(name string, change func()) string {
		t.Helper()
		if _, err := s.Begin(ctx, name); err != nil {
			t.Fatal(err)
		}
		change()
		if _, err := s.Finish(ctx, name); err != nil {
			t.Fatal(err)
		}
		return ID(name)
	}
	write("prices.py", "v0\n")
	write("notes.md", "notes v0\n")
	first := reply("one", func() { write("prices.py", "v1\n"); write("new.txt", "new\n") })
	second := reply("two", func() { write("prices.py", "v2\n"); write("notes.md", "notes v1\n") })
	// Someone edits notes.md after the chat.
	write("notes.md", "notes by a person\n")
	all := func(string) bool { return true }
	guard := func(string) func(string) bool { return all }
	ids := []string{second, first}

	plan, err := s.PlanUndoChain(ctx, ids, guard, guard)
	if err != nil || read("prices.py") != "v2\n" {
		t.Fatalf("preview must not write: %v %+v", err, plan)
	}
	if len(plan.Restore) != 2 || len(plan.Skipped) != 1 || plan.Skipped[0].Path != "notes.md" || plan.Skipped[0].Reason != "changed_later" {
		t.Fatalf("preview: %+v", plan)
	}
	plan, err = s.ApplyUndoChain(ctx, ids, guard, guard)
	if err != nil || len(plan.Restore) != 2 {
		t.Fatalf("apply: %v %+v", err, plan)
	}
	for name, want := range map[string]string{"prices.py": "v0\n", "new.txt": "<missing>", "notes.md": "notes by a person\n"} {
		if got := read(name); got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}
	if plan, err = s.PlanUndoChain(ctx, ids, guard, guard); err != nil || len(plan.Restore) != 0 {
		t.Fatalf("second preview: %v %+v", err, plan)
	}
	if _, err := s.PlanUndoChain(ctx, []string{"missing"}, guard, guard); err == nil {
		t.Fatal("a chain with no saved reply must fail")
	}
}
