package llmtypes

import (
	"os"
	"path/filepath"
	"testing"
)

// One cache per slot account, never across accounts, and never through a link the
// slot planted (it would widen the sandbox grant). PLAT-746-799.
func TestSlotToolCacheDirIsPerSlotAndRefusesLinks(t *testing.T) {
	app := t.TempDir()
	home := func(slot, chat string) string {
		return filepath.Join(app, "slots", "state", slot, "cli-runtimes", "v1", chat, ".sandbox-cache", "cli-home", "claude-code")
	}
	want := filepath.Join(app, "slots", "state", "slot01", SlotToolCacheName)
	if a, b := SlotToolCacheDir(home("slot01", "a")), SlotToolCacheDir(home("slot01", "b")); a != want || b != want {
		t.Fatalf("one account's chats: %q %q, want %q", a, b, want)
	}
	if got := SlotToolCacheDir(home("slot02", "a")); got == want || got == "" {
		t.Fatalf("another account got %q", got)
	}
	if got := SlotToolCacheDir(filepath.Join(app, "state", "cli-runtimes", "v1", "a", "home")); got != "" {
		t.Fatalf("app-account chats must keep their own cache, got %q", got)
	}
	if err := os.MkdirAll(filepath.Join(app, "slots", "state", "slot01"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), want); err != nil {
		t.Fatal(err)
	}
	if got := SlotToolCacheDir(home("slot01", "a")); got != "" {
		t.Fatalf("a linked cache was accepted: %q", got)
	}
}
