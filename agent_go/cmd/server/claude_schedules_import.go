package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// claudeSchedule is one of Claude desktop's scheduled tasks (#6211): the app keeps the timetable and folder in
// claude-code-sessions/<account>/<org>/scheduled-tasks.json and each task's instructions in a SKILL.md file.
type claudeSchedule struct {
	ID      string
	Name    string
	Cron    string
	Enabled bool
	Prompt  string
}

// claudeDesktopSchedules lists Claude desktop's scheduled tasks that run in this folder, by name.
func claudeDesktopSchedules(folder string) []claudeSchedule {
	home, _ := os.UserHomeDir()
	if home == "" || folder == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(home, "Library", "Application Support", "Claude", "claude-code-sessions", "*", "*", "scheduled-tasks.json"))
	want := filepath.Clean(folder)
	seen := map[string]bool{}
	out := []claudeSchedule{}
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
			out = append(out, claudeSchedule{ID: task.ID, Name: firstNonEmptyTrimmed(task.DisplayName, task.ID), Cron: strings.TrimSpace(task.Cron), Enabled: task.Enabled, Prompt: strings.TrimSpace(body)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// claudeScheduleDetail says the timetable in words when it is a plain daily or weekly time, else the cron line.
func claudeScheduleDetail(cron string) string {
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
