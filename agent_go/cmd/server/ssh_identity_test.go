package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #6304: a key file chosen in Connect SSH machine must be a private key file of the person running the app. ssh
// refuses one others can read, so that comes back as errSSHKeyTooOpen (the "Fix it" case), not a generic failure.
func TestResolveSSHIdentityFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	key := filepath.Join(home, "keys", "server.pem")
	if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, []byte("-----BEGIN OPENSSH PRIVATE KEY-----\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveSSHIdentityFile(key); !errors.Is(err, errSSHKeyTooOpen) {
		t.Fatalf("a key others can read must ask to fix permissions, got %v", err)
	}
	if err := os.Chmod(key, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveSSHIdentityFile("~/keys/server.pem"); err != nil || got != key {
		t.Fatalf("~/ path: got %q, %v", got, err)
	}
	if got, err := resolveSSHIdentityFile(""); err != nil || got != "" {
		t.Fatalf("no key file means the usual keys: got %q, %v", got, err)
	}
	for _, bad := range []string{filepath.Join(home, "keys"), filepath.Join(home, "gone.pem"), "keys/server.pem"} {
		if _, err := resolveSSHIdentityFile(bad); err == nil || errors.Is(err, errSSHKeyTooOpen) {
			t.Fatalf("%q must be refused with a reason, got %v", bad, err)
		}
	}
}

// The interactive sign-in says what ssh is waiting for; only a password sign-in gets a key added afterwards.
func TestSSHAuthPromptAndMachineKeyPath(t *testing.T) {
	for out, want := range map[string]string{
		"The authenticity of host 'example.com' can't be established.\nAre you sure you want to continue connecting (yes/no/[fingerprint])? ": "host_key",
		"Enter passphrase for key '/Users/owner/keys/server.pem': ":                                                                           "passphrase",
		"Warning: Permanently added 'example.com' (ED25519) to the list of known hosts.\r\nubuntu@example.com's password: ":                   "password",
		"(ubuntu@example.com) Verification code: ":                                                                                            "code",
		"Last login: today": "",
	} {
		if got := sshAuthPrompt(out); got != want {
			t.Fatalf("%q: got %q, want %q", out, got, want)
		}
	}
	// Written where ssh reads ~/.ssh (the account's home), whatever $HOME says.
	t.Setenv("HOME", t.TempDir())
	sshHome, err := sshHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]string{"203.0.113.10:2222": "agentworks-203-0-113-10-2222", "Web.Example.com:22": "agentworks-web-example-com"} {
		h, p, _ := strings.Cut(host, ":")
		port := 22
		if p == "2222" {
			port = 2222
		}
		got, err := sshMachineKeyPath(h, port)
		if err != nil || filepath.Base(got) != want || filepath.Dir(got) != filepath.Join(sshHome, ".ssh") {
			t.Fatalf("%s: got %q, %v", host, got, err)
		}
	}
}
