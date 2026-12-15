package server

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Moving a chat online carries its SSH keys and GitHub login (owner, 14 Dec, #8025), and every online turn sets them
// up again in the agent's home. Values never reach a log line.
func TestOnlineKeysCarryAndRestoreWithoutLoggingValues(t *testing.T) {
	const privateKey = "-----BEGIN OPENSSH PRIVATE KEY-----\nfake-key-body\n-----END OPENSSH PRIVATE KEY-----\n"
	const token = "ghp_fakeTokenValue123"
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	// #8324: the public catalog refused the old direct tool. Resolve the actual
	// request up to the Vault boundary without storing any credentials.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var call struct {
			Name      string
			Arguments map[string]any
		}
		if json.NewDecoder(r.Body).Decode(&call) != nil {
			t.Error("invalid Vault request")
			return
		}
		tool, ok := externalCatalogTool(call.Name)
		if !ok || tool.internalOnly {
			t.Error("key transfer used a non-public tool")
			return
		}
		member, args, err := externalResolveMerged(tool, call.Arguments)
		if err != nil || member.validator.Validate(args) != nil {
			t.Error("Vault contract rejected the request")
			return
		}
		source, args := agentSourceCall(member, args)
		if source.Name != "manage_my_vaults" || args["operation"] != "set_secret" || args["crew_id"] != "project" || args["value"] != token {
			t.Error("key transfer lost its destination or value")
		}
	}))
	defer server.Close()
	planForKey := &continueOnlinePlan{ProjectID: "project", conn: desktopConnection{Server: server.URL}}
	if err := saveOnlineProjectKey(t.Context(), "owner", planForKey, onlineKeyGitHub, token); err != nil {
		t.Fatal(err)
	}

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
	// What else the chat used (#8089): a home login goes back where it was, a .env is linked next to the code once its
	// folder exists, and a path that leaves the home or working folder is never written.
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "code", "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	carried := func(file carriedFile) string { data, _ := json.Marshal(file); return string(data) }
	restoreOnlineKeys("proj-1", "owner", home, work, []resolvedSecret{
		{Name: "SSH_KEY_ID_ED25519", Value: privateKey},
		{Name: onlineKeyKnownHosts, Value: "github.com ssh-ed25519 AAAA\n"},
		{Name: onlineKeyGitHub, Value: token},
		{Name: "UNRELATED", Value: "other"},
		{Name: carriedFileSecretName(".aws/credentials"), Value: carried(carriedFile{Home: ".aws/credentials", Content: "[default]\naws_secret_access_key=fakeAwsSecret\n"})},
		{Name: carriedFileSecretName("code/app/.env"), Value: carried(carriedFile{Work: "code/app/.env", Content: "API_KEY=fakeEnvSecret\n"})},
		{Name: carriedFileSecretName("code/later/.env"), Value: carried(carriedFile{Work: "code/later/.env", Content: "API_KEY=fakeEnvSecret\n"})},
		{Name: "CARRIED_FILE_ESCAPE", Value: carried(carriedFile{Home: "../escape", Content: "x"})},
	})
	if data, err := os.ReadFile(filepath.Join(home, ".aws", "credentials")); err != nil || !strings.Contains(string(data), "fakeAwsSecret") {
		t.Fatalf("AWS login not restored: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(work, "code", "app", ".env")); err != nil || !strings.Contains(string(data), "fakeEnvSecret") {
		t.Fatalf(".env not linked next to the code: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(work, "code", "later")); !os.IsNotExist(err) {
		t.Fatal("a .env must not create the folder a later clone needs empty")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(home), "escape")); !os.IsNotExist(err) {
		t.Fatal("a carried file left the home folder")
	}
	// Only names leave the Mac before the move: a .env row lists its keys, never values.
	mac2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(mac2, ".env"), []byte("export API_KEY=fakeEnvSecret\n# c\nDB_URL=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rows, why := (&continueOnlinePlan{}).alsoFor(".env", crewroot.Roots{Files: mac2})
	if why != "" || len(rows) != 1 || rows[0].Kind != "env" || strings.Join(rows[0].Names, ",") != "API_KEY,DB_URL" {
		t.Fatalf(".env row = %+v %q", rows, why)
	}
	if out, _ := json.Marshal(rows); strings.Contains(string(out), "fakeEnvSecret") {
		t.Fatal("a .env value reached the card")
	}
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
	if strings.Contains(logs.String(), token) || strings.Contains(logs.String(), "fake-key-body") || strings.Contains(logs.String(), "fakeAwsSecret") || strings.Contains(logs.String(), "fakeEnvSecret") {
		t.Fatal("a key value reached the log")
	}
}
