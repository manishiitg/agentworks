package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #6273: on a Linux machine a folder's scheduled coding-agent jobs live in crontab and systemd user timers. Each one
// that runs Claude Code, Codex or Cursor non-interactively in this folder is brought in with the same timetable and
// prompt; jobs for other folders, interactive runs and timetables we can't convert are left out.
func TestLinuxAgentSchedulesFromCrontabAndTimers(t *testing.T) {
	home := t.TempDir()
	folder := filepath.Join(home, "app")
	if err := os.MkdirAll(filepath.Join(folder, "prompts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "prompts", "triage.md"), []byte("Triage new issues\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	crontab := `SHELL=/bin/bash
PATH=/usr/local/bin:/usr/bin
# Morning review
0 9 * * 1-5   cd ~/app && claude -p "Review yesterday's commits" --output-format text >> /tmp/review.log 2>&1
30 2 * * * codex exec -C ` + folder + ` --sandbox workspace-write 'Update the changelog'
@daily cd $HOME/app && claude -p "$(cat prompts/triage.md)"
0 * * * * cd /srv/other && claude -p "Not this folder"
*/5 * * * * cd ~/app && claude
@reboot cd ~/app && claude -p "Start up"
# 15 3 * * * cd ~/app && claude -p "Commented out"
`
	got := crontabAgentSchedules(crontab, folder, home)
	want := map[string]struct{ cron, prompt string }{
		"Morning review":       {"0 9 * * 1-5", "Review yesterday's commits"},
		"Update the changelog": {"30 2 * * *", "Update the changelog"},
		"Triage new issues":    {"0 0 * * *", "Triage new issues"},
	}
	if len(got) != len(want) {
		t.Fatalf("crontab: got %d schedules, want %d: %+v", len(got), len(want), got)
	}
	for _, s := range got {
		w, ok := want[s.Name]
		if !ok || s.Cron != w.cron || s.Prompt != w.prompt || !s.Enabled || s.From != "crontab" || !strings.HasPrefix(s.ScheduleID, "cron-") {
			t.Fatalf("crontab: unexpected schedule %+v", s)
		}
	}

	units := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(filepath.Join(units, "timers.target.wants"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(units, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("nightly-review.timer", "[Unit]\nDescription=Nightly review\n[Timer]\nOnCalendar=Mon..Fri *-*-* 22:30:00\n[Install]\nWantedBy=timers.target\n")
	write("nightly-review.service", "[Service]\nWorkingDirectory=%h/app\nExecStart=/bin/bash -lc 'cursor-agent -p \"Summarise open PRs\"'\n")
	write("odd.timer", "[Timer]\nOnCalendar=*-*-01 04:00\n")
	write("odd.service", "[Service]\nWorkingDirectory=%h/app\nExecStart=claude -p \"Monthly\"\n")
	if err := os.Symlink("../nightly-review.timer", filepath.Join(units, "timers.target.wants", "nightly-review.timer")); err != nil {
		t.Fatal(err)
	}
	timers := systemdTimerAgentSchedules(units, folder, home)
	if len(timers) != 1 || timers[0].Name != "Nightly review" || timers[0].Cron != "30 22 * * 1-5" || timers[0].Prompt != "Summarise open PRs" || !timers[0].Enabled || timers[0].ScheduleID != "timer-nightly-review" {
		t.Fatalf("timers: got %+v", timers)
	}
}

func TestSystemdCalendarToCron(t *testing.T) {
	for in, want := range map[string]string{
		"daily":              "0 0 * * *",
		"weekly":             "0 0 * * 1",
		"09:15":              "15 9 * * *",
		"Sat,Sun 10:00":      "0 10 * * 6,0",
		"*-*-* 08,12:00:00":  "0 8,12 * * *",
		"*-*-* *:0/15":       "0-59/15 * * * *",
		"*-*-01 04:00":       "",
		"Mon *-*-* 09:00:30": "",
	} {
		got, ok := systemdCalendarToCron(in)
		if want == "" {
			if ok {
				t.Fatalf("%q: expected not converted, got %q", in, got)
			}
			continue
		}
		if !ok || got != want {
			t.Fatalf("%q: got %q ok=%t, want %q", in, got, ok, want)
		}
	}
}

// #6273: the person's account-level Claude Code agents and skills are listed too, off by default (they belong to the
// whole account, not this folder), and a folder agent wins over an account agent with the same name.
func TestFolderSetupListsAccountClaudeAgentsAndSkills(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	t.Setenv("CODEX_HOME", t.TempDir())
	folder := t.TempDir()
	files := map[string]string{
		filepath.Join(folder, ".claude", "agents", "reviewer.md"):           "---\nname: reviewer\ndescription: Folder reviewer\n---\nReview.",
		filepath.Join(config, "agents", "reviewer.md"):                      "---\nname: reviewer\ndescription: Account reviewer\n---\nReview too.",
		filepath.Join(config, "agents", "planner.md"):                       "---\nname: planner\ndescription: Plans work\n---\nPlan.",
		filepath.Join(config, "skills", "release-notes", "SKILL.md"):        "---\nname: release-notes\ndescription: Write release notes\n---\nSteps.",
		filepath.Join(config, "skills", "release-notes", "scripts", "x.sh"): "echo hi\n",
		filepath.Join(config, "skills", "no-skill-file", "notes.md"):        "not a skill",
	}
	for path, text := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	scan, payloads := (&StreamingAPI{}).scanFolderSetup(folder)
	byID := map[string]folderSetupItem{}
	for _, item := range scan.Items {
		byID[item.ID] = item
	}
	if item := byID["agent:reviewer.md"]; item.Detail != "Folder reviewer" || !item.Checked {
		t.Fatalf("folder agent: %+v", item)
	}
	if _, dup := byID["agent:account:reviewer.md"]; dup {
		t.Fatalf("an account agent named like a folder agent must not be listed twice")
	}
	if item := byID["agent:account:planner.md"]; item.Kind != "agent" || item.Checked {
		t.Fatalf("account agent should be listed and off by default: %+v", item)
	}
	skill := byID["skill:release-notes"]
	if skill.Kind != "skill" || skill.Checked {
		t.Fatalf("account skill should be listed and off by default: %+v", skill)
	}
	if got := payloads["skill:release-notes"].files; len(got) != 2 || got["scripts/x.sh"] == nil {
		t.Fatalf("account skill should carry its whole folder, got %v", got)
	}
	if _, listed := byID["skill:no-skill-file"]; listed {
		t.Fatalf("a folder without SKILL.md is not a skill")
	}
}
