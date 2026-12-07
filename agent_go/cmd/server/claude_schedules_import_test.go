package server

import (
	"os"
	"path/filepath"
	"testing"
)

// #6211: only Claude desktop tasks that run in the chosen folder are offered, with their instructions file's body.
func TestClaudeDesktopSchedulesForFolder(t *testing.T) {
	home, folder := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	skill := filepath.Join(home, ".claude", "scheduled-tasks", "daily", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skill, []byte("---\nname: daily\n---\n\nCheck the project and report.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(home, "Library", "Application Support", "Claude", "claude-code-sessions", "acct", "org", "scheduled-tasks.json")
	if err := os.MkdirAll(filepath.Dir(store), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"scheduledTasks":[
 {"id":"daily","displayName":"Daily check","cronExpression":"0 22 * * *","enabled":true,"filePath":"` + skill + `","cwd":"` + folder + `"},
 {"id":"elsewhere","displayName":"Other folder","cronExpression":"0 9 * * *","enabled":true,"filePath":"` + skill + `","cwd":"/tmp/other-example"}]}`
	if err := os.WriteFile(store, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got := claudeDesktopSchedules(folder)
	if len(got) != 1 || got[0].Name != "Daily check" || got[0].Cron != "0 22 * * *" || !got[0].Enabled || got[0].Prompt != "Check the project and report." {
		t.Fatalf("schedules = %+v", got)
	}
	if detail := claudeScheduleDetail(got[0].Cron); detail != "Every day at 22:00" {
		t.Fatalf("detail = %q", detail)
	}
}
