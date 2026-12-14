package server

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Moving a chat online carries its SSH keys and GitHub login (owner, 14 Dec, #8025), and every online turn sets them
// up again in the agent's home. Values never reach a log line.
func TestOnlineKeysCarryAndRestoreWithoutLoggingValues(t *testing.T) {
	const privateKey = "-----BEGIN OPENSSH PRIVATE KEY-----\nfake-key-body\n-----END OPENSSH PRIVATE KEY-----\n"
	const token = "ghp_fakeTokenValue123"
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	// Carry: private keys and known_hosts leave ~/.ssh; public keys and other files stay.
	mac := t.TempDir()
	ssh := filepath.Join(mac, ".ssh")
	if err := os.MkdirAll(ssh, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"id_ed25519": privateKey, "id_ed25519.pub": "ssh-ed25519 AAAA fake", "work-key": privateKey, "known_hosts": "github.com ssh-ed25519 AAAA\n", "config": "Host x\n"} {
		if err := os.WriteFile(filepath.Join(ssh, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]bool{}
	for _, item := range macSSHKeys(mac) {
		got[item.name] = true
	}
	for _, want := range []string{"SSH_KEY_ID_ED25519", "SSH_KEY_WORK_KEY", onlineKeyKnownHosts} {
		if !got[want] {
			t.Fatalf("expected %s carried, got %v", want, got)
		}
	}
	if len(got) != 3 {
		t.Fatalf("public keys and config stay on the Mac, got %v", got)
	}
	summary := carrySummary([]onlineKeyItem{{kind: "github", name: onlineKeyGitHub}, {kind: "ssh", name: "SSH_KEY_ID_ED25519"}, {kind: "ssh", name: onlineKeyKnownHosts}, {kind: "secret", name: "API_KEY"}}, 2)
	if summary == nil || !summary.GitHub || summary.SSH != 1 || summary.Keys != 1 || summary.Apps != 2 || !strings.Contains(summary.Line, "Anyone working in it uses them") {
		t.Fatalf("carry summary %+v", summary)
	}

	// Restore: the online turn's home gets the key files, known_hosts and a git config that uses them.
	home := t.TempDir()
	restoreOnlineKeys("proj-1", "owner", home, []resolvedSecret{
		{Name: "SSH_KEY_ID_ED25519", Value: privateKey},
		{Name: onlineKeyKnownHosts, Value: "github.com ssh-ed25519 AAAA\n"},
		{Name: onlineKeyGitHub, Value: token},
		{Name: "UNRELATED", Value: "other"},
	})
	key, err := os.ReadFile(filepath.Join(home, onlineKeysHomeDir, "id_ed25519"))
	if err != nil || string(key) != privateKey {
		t.Fatalf("ssh key not restored: %v", err)
	}
	if info, _ := os.Stat(filepath.Join(home, onlineKeysHomeDir, "id_ed25519")); info == nil || info.Mode().Perm()&0o007 != 0 {
		t.Fatalf("ssh key must not be readable by others: %v", info)
	}
	gitconfig, err := os.ReadFile(filepath.Join(home, onlineKeysGitConfig))
	if err != nil || !strings.Contains(string(gitconfig), "sshCommand = ssh") || !strings.Contains(string(gitconfig), "credential \"https://github.com\"") {
		t.Fatalf("git config not restored: %v %s", err, gitconfig)
	}
	if strings.Contains(string(gitconfig), token) {
		t.Fatal("the git config must read the token file, not hold the token")
	}
	if include, _ := os.ReadFile(filepath.Join(home, ".gitconfig")); !strings.Contains(string(include), onlineKeysGitConfig) {
		t.Fatalf("~/.gitconfig does not include the keys config: %s", include)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "gh", "hosts.yml")); err != nil {
		t.Fatalf("gh login not restored: %v", err)
	}
	if strings.Contains(logs.String(), token) || strings.Contains(logs.String(), "fake-key-body") {
		t.Fatal("a key value reached the log")
	}
}
