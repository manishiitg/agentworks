package security

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #8053: plain ssh in an online agent uses the keys carried with a moved chat. The setting names only key files,
// never the token, git config or known_hosts as an identity, and is empty when nothing was carried.
func TestCarriedSSHConfigNamesOnlyKeyFiles(t *testing.T) {
	home := t.TempDir()
	if carriedSSHConfig(home) != "" {
		t.Fatal("no carried keys must add no ssh setting")
	}
	dir := filepath.Join(home, carriedKeysDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"id_ed25519", "work-key", "known_hosts", "gitconfig", "github-token", "id_rsa.tmp"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := carriedSSHConfig(home)
	for _, want := range []string{"IdentityFile \"" + filepath.Join(dir, "id_ed25519") + "\"", "IdentityFile \"" + filepath.Join(dir, "work-key") + "\"", "UserKnownHostsFile"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	for _, never := range []string{"IdentityFile \"" + filepath.Join(dir, "github-token"), "IdentityFile \"" + filepath.Join(dir, "gitconfig"), "IdentityFile \"" + filepath.Join(dir, "known_hosts"), ".tmp"} {
		if strings.Contains(got, never) {
			t.Fatalf("%q must not be an identity:\n%s", never, got)
		}
	}
}
