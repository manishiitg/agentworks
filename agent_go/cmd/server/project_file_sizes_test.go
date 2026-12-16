package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #8483: files past the limits get one notice each (a CLAUDE.md link to
// AGENTS.md counts once, AgentWorks' own skills are skipped), and "Not now"
// holds until the file grows another 20%.
func TestLongFileNoticesLimitsAndSnooze(t *testing.T) {
	files, private := t.TempDir(), t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		abs := filepath.Join(files, rel)
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("AGENTS.md", strings.Repeat("rule\n", 250))
	if err := os.Symlink("AGENTS.md", filepath.Join(files, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	write("MEMORY.md", strings.Repeat(strings.Repeat("x", 299)+"\n", 100)) // 100 lines, 30 KB
	write("skills/long/SKILL.md", strings.Repeat("step\n", 501))
	write("skills/short/SKILL.md", strings.Repeat("step\n", 400))
	write("skills/builtin/SKILL.md", strings.Repeat("step\n", 900))
	write("skills/builtin/.agentworks-managed", "")

	ids := func(ns []longFileNotice) string {
		out := []string{}
		for _, n := range ns {
			out = append(out, n.ID)
		}
		return strings.Join(out, ",")
	}
	all := projectLongFileNotices(files, "")
	if got := ids(all); got != "rules:AGENTS.md,memory,skill:skills/long/SKILL.md" {
		t.Fatalf("notices = %s", got)
	}
	if got := ids(filterLongFileDismissed(private, "memory", all)); got != "rules:AGENTS.md,skill:skills/long/SKILL.md" {
		t.Fatalf("after Not now = %s", got)
	}
	write("MEMORY.md", strings.Repeat(strings.Repeat("x", 299)+"\n", 110)) // +10%: still hidden
	if got := ids(filterLongFileDismissed(private, "", projectLongFileNotices(files, ""))); strings.Contains(got, "memory") {
		t.Fatalf("memory shown after 10%% growth: %s", got)
	}
	write("MEMORY.md", strings.Repeat(strings.Repeat("x", 299)+"\n", 125)) // +25%: back
	if got := ids(filterLongFileDismissed(private, "", projectLongFileNotices(files, ""))); !strings.Contains(got, "memory") {
		t.Fatalf("memory hidden after 25%% growth: %s", got)
	}
}
