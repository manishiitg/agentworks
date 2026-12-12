package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
	out, _ := scanClaudeDesktopSchedules(folder)
	return out
}

// claudeScheduleSeen is what the Claude desktop scan saw, so the sheet can say why it found no schedules (#7241).
type claudeScheduleSeen struct{ files, tasks, otherFolder int }

func scanClaudeDesktopSchedules(folder string) (out []folderSchedule, seen claudeScheduleSeen) {
	var files []string
	out = []folderSchedule{}
	home, _ := os.UserHomeDir()
	if home == "" || folder == "" {
		return nil, seen
	}
	// What the scan saw, so "found nothing" can be told apart from "not read" (#7249): on a Linux machine there is no
	// Claude desktop, and a task whose folder is another one is not this folder's.
	tasks, otherFolder, unreadable := 0, 0, 0
	defer func() {
		seen = claudeScheduleSeen{files: len(files), tasks: tasks, otherFolder: otherFolder}
		logOnChange("claude_schedules|"+folder, "[FOLDER_SETUP] event=schedules_scanned source=claude_desktop folder=%q files=%d tasks=%d matched=%d other_folder=%d unreadable=%d", filepath.Base(folder), len(files), tasks, len(out), otherFolder, unreadable)
	}()
	files, _ = filepath.Glob(filepath.Join(home, "Library", "Application Support", "Claude", "claude-code-sessions", "*", "*", "scheduled-tasks.json"))
	want := filepath.Clean(folder)
	seenIDs := map[string]bool{}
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
			tasks++
			if task.ID == "" || seenIDs[task.ID] || strings.TrimSpace(task.Cron) == "" || task.Cwd == "" {
				continue
			}
			if filepath.Clean(task.Cwd) != want {
				otherFolder++
				continue
			}
			text, ok := readSetupFile(task.FilePath)
			if !ok {
				unreadable++
				continue
			}
			_, body := splitFrontmatter(text)
			if strings.TrimSpace(body) == "" {
				unreadable++
				continue
			}
			seenIDs[task.ID] = true
			out = append(out, folderSchedule{ID: task.ID, ScheduleID: "claude-" + setupSlug(task.ID), From: "Claude desktop", Name: firstNonEmptyTrimmed(task.DisplayName, task.ID), Cron: strings.TrimSpace(task.Cron), Enabled: task.Enabled, Prompt: strings.TrimSpace(body), Note: "Turn it off in Claude afterwards so it doesn't run twice."})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, seen
}

// schedulesNote says in plain words why a folder has no schedules to bring in (#7241, bug 11), so an empty
// Schedules section is never a silent blank.
func schedulesNote(seen claudeScheduleSeen) string {
	switch {
	case seen.files == 0 && runtime.GOOS != "darwin":
		return "No Claude desktop on this machine, so there are no Claude scheduled tasks here. Claude Code itself keeps no schedules, and no cron job or timer runs a coding agent in this folder."
	case seen.files == 0:
		return "Claude desktop has no scheduled tasks on this Mac. Claude Code itself keeps no schedules."
	case seen.otherFolder > 0:
		return fmt.Sprintf("Claude desktop has %d scheduled tasks, none set to run in this folder.", seen.otherFolder)
	}
	return "No scheduled tasks found for this folder."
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
