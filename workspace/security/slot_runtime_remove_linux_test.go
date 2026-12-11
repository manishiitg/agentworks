//go:build linux

package security

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #7108: the slot pass removes only a deleted chat's runtime folder, never a live runtime, a symlink or any other folder.
func TestRemoveOwnChatRuntimeOnlyRemovesDeletedChatRuntimes(t *testing.T) {
	v1 := filepath.Join(t.TempDir(), "cli-runtimes", "v1")
	digest := strings.Repeat("a", 64)
	mk := func(name string) string {
		dir := filepath.Join(v1, name)
		if err := os.MkdirAll(filepath.Join(dir, ".sandbox-cache", "x"), 0o700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	tomb, live := mk(".deleted-"+digest+"-123"), mk(digest)
	other := filepath.Join(t.TempDir(), ".deleted-"+digest+"-1")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(v1, ".deleted-"+digest+"-9")
	if err := os.Symlink(live, link); err != nil {
		t.Fatal(err)
	}
	for _, refused := range []string{live, other, link, v1, filepath.Join(v1, ".deleted-"+digest)} {
		if err := RemoveOwnChatRuntime(refused); err == nil {
			t.Fatalf("removed %s", refused)
		}
	}
	if err := RemoveOwnChatRuntime(tomb); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tomb); !os.IsNotExist(err) {
		t.Fatalf("deleted chat's runtime still present: %v", err)
	}
	for _, kept := range []string{live, other} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("%s removed: %v", kept, err)
		}
	}
}
