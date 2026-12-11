package cursorcli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func writeSubagent(t *testing.T, dir, file, text string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The SDK's own project loader: frontmatter name (else the file name), description, body as the prompt.
func TestParseCursorSubagentFrontmatter(t *testing.T) {
	cases := []struct {
		file, text, name, desc, prompt string
		ok                             bool
	}{
		{"reviewer.md", "---\nname: \"code-reviewer\"\ndescription: Reviews diffs\nmodel: inherit\n---\nReview the diff.\n", "code-reviewer", "Reviews diffs", "Review the diff.", true},
		{"helper.mdc", "\ufeff---\r\ndescription: 'Helps'\r\n---\r\nDo it.", "helper", "Helps", "Do it.", true},
		{"plain.markdown", "Just a prompt.", "plain", "", "Just a prompt.", true},
		{"empty.md", "---\nname: empty\n---\n  \n", "", "", "", false},
	}
	for _, tc := range cases {
		name, def, ok := parseCursorSubagent(tc.file, tc.text)
		if ok != tc.ok || (ok && (name != tc.name || def["description"] != tc.desc || def["prompt"] != tc.prompt)) {
			t.Errorf("%s: got (%q, %v, %v), want (%q, %q, %q, %v)", tc.file, name, def, ok, tc.name, tc.desc, tc.prompt, tc.ok)
		}
	}
}

// Guardrails: only Full CLI chats get them, the project's own subagent wins a name, links may not leave the folder,
// and a multi-user server never reads its own shared HOME.
func TestCursorStartUserSubagentsBoundaries(t *testing.T) {
	home, project, outside := t.TempDir(), t.TempDir(), t.TempDir()
	agents := filepath.Join(home, ".cursor", "agents")
	writeSubagent(t, agents, "mine.md", "---\nname: mine\ndescription: Mine\n---\nMine prompt")
	writeSubagent(t, agents, "shared.md", "---\nname: shared\n---\nUser version")
	writeSubagent(t, agents, "notes.txt", "not a subagent")
	writeSubagent(t, filepath.Join(project, ".cursor", "agents"), "shared.md", "---\nname: shared\n---\nProject version")
	writeSubagent(t, outside, "secret.md", "---\nname: escaped\n---\nOutside")
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(agents, "escape.md")); err != nil {
		t.Fatal(err)
	}
	writeSubagent(t, agents, "big.md", "---\nname: big\n---\n"+strings.Repeat("x", cursorUserSubagentMaxBytes))

	account := &llmtypes.CallOptions{CLISecurity: &llmtypes.CLISecurityPolicy{CredentialHome: home}}
	got := cursorStartUserSubagents(account, nil, project, false, true, "/srv/server-home")
	if len(got.agents) != 1 || got.agents["mine"]["prompt"] != "Mine prompt" {
		t.Fatalf("account home agents = %+v, want only mine", got.agents)
	}
	if got.collisions != 1 || got.skipped != 2 {
		t.Fatalf("collisions=%d skipped=%d, want 1 (project wins) and 2 (escaping link, too large)", got.collisions, got.skipped)
	}

	if r := cursorStartUserSubagents(account, nil, project, true, false, ""); len(r.agents) != 0 || r.reason != "mcp_only" {
		t.Fatalf("mcp_only chat got %+v", r)
	}
	// Server account on a multi-user server: its home is the server's own HOME, shared by everyone.
	server := &llmtypes.CallOptions{CLISecurity: &llmtypes.CLISecurityPolicy{CredentialHome: home}}
	if r := cursorStartUserSubagents(server, nil, project, false, true, home); len(r.agents) != 0 || r.reason != "shared_server_home" {
		t.Fatalf("multi-user server home read: %+v", r)
	}
	if r := cursorStartUserSubagents(nil, []string{"HOME=" + home}, project, false, true, home); r.reason != "shared_server_home" {
		t.Fatalf("multi-user bridge HOME read: %+v", r)
	}
	// A person's own Mac: the bridge's HOME is theirs.
	if r := cursorStartUserSubagents(nil, []string{"HOME=" + home}, project, false, false, home); len(r.agents) != 1 {
		t.Fatalf("single-user Mac got %+v, want mine", r)
	}
}
