package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestManagedClaudeMenuOrigin(t *testing.T) {
	const session = "928b88ae-2bc6-437c-95dc-9551fbb35d81"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".claude", "projects", "sample")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(session))
	name := fmt.Sprintf("claude-workspace-%x", sum[:4])
	path := filepath.Join(dir, session+".jsonl")
	for _, tc := range []struct {
		entry string
		want  bool
	}{{"sdk-ts", true}, {"cli", false}, {"claude-desktop", false}, {"", false}} {
		data := `{"sessionId":"other","entrypoint":"sdk-ts"}` + "\n" + `{"sessionId":"` + session + `","entrypoint":"` + tc.entry + `"}` + "\n"
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if legacyClaudeAlias(name, session) != tc.want {
			t.Errorf("unexpected menu classification for %q", tc.entry)
		}
		if legacyClaudeAlias("claude-workspace-deadbeef", session) {
			t.Fatal("matched wrong identity")
		}
	}
	if claudeSDKOrigin(strings.NewReader(`{"sessionId":"another","entrypoint":"sdk-ts"}`), session) {
		t.Fatal("inherited a different session")
	}
}

func TestManagedClaudeMenuKeepsRealChats(t *testing.T) {
	const name = "claude-workspace-1234abcd"
	row := crewOwnTerminalAgent{Provider: "claude-code", Name: name, Address: "agent:" + name, ID: "dup", Online: true}
	other := row
	other.ID, other.Name = "real", "my-terminal"
	desktop := row
	desktop.ID, desktop.App = "desktop", "desktop"
	codex := row
	codex.ID, codex.Provider = "codex", "codex-cli"
	key := claudeMenuKey{"owner", "https://example.com", "project"}
	claudeMenuAliases.Store(key, claudeMenuMatch{"dup=" + name + "\x00", map[string]bool{name: true}, time.Now().Add(time.Minute)})
	defer claudeMenuAliases.Delete(key)
	body, _ := json.Marshal(map[string]any{"agents": []crewOwnTerminalAgent{row, other, desktop, codex}})
	filtered := filterPairedClaudeMenu(context.Background(), key.owner, key.server, key.project, body)
	var got struct {
		Agents []crewOwnTerminalAgent `json:"agents"`
	}
	if err := json.Unmarshal(filtered, &got); err != nil || len(got.Agents) != 3 || got.Agents[0] != other || got.Agents[1] != desktop || got.Agents[2] != codex {
		t.Fatalf("unexpected menu %s", filtered)
	}
}
