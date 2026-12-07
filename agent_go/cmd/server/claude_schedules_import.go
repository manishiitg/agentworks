package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// folderSchedule is a scheduled coding-agent job found for a folder, brought in as a project schedule with the same
// timetable: one of Claude desktop's scheduled tasks (#6211; the app keeps the timetable and folder in
// claude-code-sessions/<account>/<org>/scheduled-tasks.json and each task's instructions in a SKILL.md file), or a
// crontab line or systemd user timer on a Linux machine that runs Claude Code, Codex or Cursor there.
type folderSchedule struct {
	ID         string // item id in the scan
	ScheduleID string // the project schedule's stable id, so bringing it in twice says so
	From       string // where it was found, in words
	Name       string
	Cron       string
	Enabled    bool
	Prompt     string
	Note       string // what to turn off afterwards so it doesn't run twice
}

// claudeDesktopSchedules lists Claude desktop's scheduled tasks that run in this folder, by name.
func claudeDesktopSchedules(folder string) []folderSchedule {
	home, _ := os.UserHomeDir()
	if home == "" || folder == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(home, "Library", "Application Support", "Claude", "claude-code-sessions", "*", "*", "scheduled-tasks.json"))
	want := filepath.Clean(folder)
	seen := map[string]bool{}
	out := []folderSchedule{}
	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil || info.Size() > 4<<20 {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		var doc struct {
			ScheduledTasks []struct {
				ID          string `json:"id"`
				DisplayName string `json:"displayName"`
				Cron        string `json:"cronExpression"`
				Enabled     bool   `json:"enabled"`
				FilePath    string `json:"filePath"`
				Cwd         string `json:"cwd"`
			} `json:"scheduledTasks"`
		}
		if json.Unmarshal(data, &doc) != nil {
			continue
		}
		for _, task := range doc.ScheduledTasks {
			if task.ID == "" || seen[task.ID] || strings.TrimSpace(task.Cron) == "" || task.Cwd == "" || filepath.Clean(task.Cwd) != want {
				continue
			}
			text, ok := readSetupFile(task.FilePath)
			if !ok {
				continue
			}
			_, body := splitFrontmatter(text)
			if strings.TrimSpace(body) == "" {
				continue
			}
			seen[task.ID] = true
			out = append(out, folderSchedule{ID: task.ID, ScheduleID: "claude-" + setupSlug(task.ID), From: "Claude desktop", Name: firstNonEmptyTrimmed(task.DisplayName, task.ID), Cron: strings.TrimSpace(task.Cron), Enabled: task.Enabled, Prompt: strings.TrimSpace(body), Note: "Turn it off in Claude afterwards so it doesn't run twice."})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// scheduleDetail says the timetable in words when it is a plain daily or weekly time, else the cron line.
func scheduleDetail(cron string) string {
	f := strings.Fields(cron)
	if len(f) == 5 && f[2] == "*" && f[3] == "*" {
		var minute, hour int
		if _, err := fmt.Sscanf(f[0]+" "+f[1], "%d %d", &minute, &hour); err == nil && !strings.ContainsAny(f[0]+f[1], ",-/*") {
			at := fmt.Sprintf("%02d:%02d", hour, minute)
			if f[4] == "*" {
				return "Every day at " + at
			}
			if f[4] == "1-5" {
				return "Weekdays at " + at
			}
		}
	}
	return "Cron " + cron
}
