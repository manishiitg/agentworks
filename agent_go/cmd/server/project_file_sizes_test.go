package server

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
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
	now := time.Now()
	all := projectLongFileNotices(files, "")
	if got := ids(all); got != "rules:AGENTS.md,memory,skill:skills/long/SKILL.md" {
		t.Fatalf("notices = %s", got)
	}
	// The reply decodes strictly into the wire contract the chat reads, limits included (#5139).
	body, err := json.Marshal(apicontract.LongFileNoticesResponse{Notices: all})
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var wire apicontract.LongFileNoticesResponse
	if err := decoder.Decode(&wire); err != nil || len(wire.Notices) != 3 || wire.Notices[1].Kind != apicontract.LongFileNoticeKindMemory || wire.Notices[1].MaxLines == 0 || wire.Notices[1].MaxBytes == 0 {
		t.Fatalf("wire reply = %s (%v)", body, err)
	}
	if got := ids(filterLongFileHeld(private, "memory", "", now, all)); got != "rules:AGENTS.md,skill:skills/long/SKILL.md" {
		t.Fatalf("after Not now = %s", got)
	}
	write("MEMORY.md", strings.Repeat(strings.Repeat("x", 299)+"\n", 110)) // +10%: still hidden
	if got := ids(filterLongFileHeld(private, "", "", now, projectLongFileNotices(files, ""))); strings.Contains(got, "memory") {
		t.Fatalf("memory shown after 10%% growth: %s", got)
	}
	write("MEMORY.md", strings.Repeat(strings.Repeat("x", 299)+"\n", 125)) // +25%: back
	if got := ids(filterLongFileHeld(private, "", "", now, projectLongFileNotices(files, ""))); !strings.Contains(got, "memory") {
		t.Fatalf("memory hidden after 25%% growth: %s", got)
	}
}

// #8526: Tidy up in one chat hides the notice in every chat until the file
// changes (shown again if still over) or 30 minutes pass with no change.
func TestLongFileTidyUpHoldsAcrossChats(t *testing.T) {
	files, private := t.TempDir(), t.TempDir()
	memory := filepath.Join(files, "MEMORY.md")
	write := func(lines int) {
		if err := os.WriteFile(memory, []byte(strings.Repeat(strings.Repeat("x", 299)+"\n", lines)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	shown := func(asked string, at time.Time) bool {
		return len(filterLongFileHeld(private, "", asked, at, projectLongFileNotices(files, ""))) > 0
	}
	now := time.Now()
	write(130)
	if shown("memory", now) || shown("", now.Add(time.Minute)) {
		t.Fatal("notice shown in another chat while a tidy-up runs")
	}
	if !shown("", now.Add(31*time.Minute)) {
		t.Fatal("notice still hidden after a stalled tidy-up")
	}
	shown("memory", now)
	write(100) // saved, still over 25 KB
	if !shown("", now.Add(time.Minute)) {
		t.Fatal("notice hidden after the tidy-up saved a file that is still over")
	}
}
