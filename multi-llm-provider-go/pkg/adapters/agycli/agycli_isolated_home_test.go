package agycli

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A global-account run signs in from the macOS login keychain, which agy
// opens under $HOME: the private home links the login home's own keychains
// so macOS never shows "Keychain Not Found". Cleanup removes the link, never
// the real keychains.
func TestAgyPrivateHomeLinksLoginKeychain(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the login keychain link is macOS-only")
	}
	realHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(realHome, "Library", "Keychains"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", realHome)
	home, cleanup, err := agyIsolatedHomeIn(nil, "", agyLogin{}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	target, err := os.Readlink(filepath.Join(home, "Library", "Keychains"))
	if err != nil {
		t.Fatalf("private home has no keychain link: %v", err)
	}
	if want := filepath.Join(realHome, "Library", "Keychains"); target != want {
		t.Fatalf("keychain link = %q, want %q", target, want)
	}
	cleanup()
	if _, err := os.Stat(filepath.Join(realHome, "Library", "Keychains")); err != nil {
		t.Fatalf("cleanup removed the real keychains: %v", err)
	}
}

// An account's agy keeps its sign-in in a file in its own home: it never
// links the login keychain, on any platform.
func TestAgyPrivateHomeSkipsKeychainLinkForAccountLogin(t *testing.T) {
	realHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(realHome, "Library", "Keychains"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", realHome)
	home, cleanup, err := agyIsolatedHomeIn(nil, "", agyLogin{home: t.TempDir()}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if _, err := os.Lstat(filepath.Join(home, "Library", "Keychains")); !os.IsNotExist(err) {
		t.Fatalf("account run linked the login keychain: %v", err)
	}
}

// Without login keychains under the home (a headless Mac), the private home
// builds as before, with no link and no error.
func TestAgyPrivateHomeSkipsMissingKeychains(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("missing keychains only matter where the link is made")
	}
	realHome := t.TempDir()
	t.Setenv("HOME", realHome)
	home, cleanup, err := agyIsolatedHomeIn(nil, "", agyLogin{}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if _, err := os.Lstat(filepath.Join(home, "Library", "Keychains")); !os.IsNotExist(err) {
		t.Fatalf("missing keychains produced a link: %v", err)
	}
}

// Off macOS the helper is a no-op even when keychains exist: servers keep
// exactly the private home they had.
func TestAgyLinkLoginKeychainNoOpOffMac(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS links the keychains")
	}
	login := t.TempDir()
	if err := os.MkdirAll(filepath.Join(login, "Library", "Keychains"), 0o700); err != nil {
		t.Fatal(err)
	}
	private := t.TempDir()
	if err := agyLinkLoginKeychain(private, login); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(private, "Library", "Keychains")); !os.IsNotExist(err) {
		t.Fatalf("off-mac run linked keychains: %v", err)
	}
}
