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

// claudeDesktopTask is one of Claude desktop's scheduled tasks as the app saves it.
type claudeDesktopTask struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Cron        string `json:"cronExpression"`
	Enabled     bool   `json:"enabled"`
	FilePath    string `json:"filePath"`
	Cwd         string `json:"cwd"`
}

// readClaudeDesktopTasks reads every scheduled task Claude desktop keeps on this machine, once each, and how many
// task files it found.
func readClaudeDesktopTasks() (files int, tasks []claudeDesktopTask) {
	home, _ := os.UserHomeDir()
	if home == "" {
		return 0, nil
	}
	paths, _ := filepath.Glob(filepath.Join(home, "Library", "Application Support", "Claude", "claude-code-sessions", "*", "*", "scheduled-tasks.json"))
	seen := map[string]bool{}
	for _, file := range paths {
		info, err := os.Stat(file)
		if err != nil || info.Size() > 4<<20 {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		var doc struct {
			ScheduledTasks []claudeDesktopTask `json:"scheduledTasks"`
		}
		if json.Unmarshal(data, &doc) != nil {
			continue
		}
		for _, task := range doc.ScheduledTasks {
			if task.ID != "" && seen[task.ID] {
				continue
			}
			seen[task.ID] = true
			tasks = append(tasks, task)
		}
	}
	return len(paths), tasks
}

// claudeTaskPrompt is a task's instructions, from its SKILL.md without the frontmatter.
func claudeTaskPrompt(task claudeDesktopTask) (string, bool) {
	text, ok := readSetupFile(task.FilePath)
	if !ok {
		return "", false
	}
	_, body := splitFrontmatter(text)
	body = strings.TrimSpace(body)
	return body, body != ""
}

func claudeTaskSchedule(task claudeDesktopTask, prompt string) folderSchedule {
	return folderSchedule{ID: task.ID, ScheduleID: "claude-" + setupSlug(task.ID), From: "Claude desktop", Name: firstNonEmptyTrimmed(task.DisplayName, task.ID), Cron: strings.TrimSpace(task.Cron), Enabled: task.Enabled, Prompt: prompt, Note: "Turn it off in Claude afterwards so it doesn't run twice."}
}

func scanClaudeDesktopSchedules(folder string) (out []folderSchedule, seen claudeScheduleSeen) {
	out = []folderSchedule{}
	if folder == "" {
		return nil, seen
	}
	// What the scan saw, so "found nothing" can be told apart from "not read" (#7249): on a Linux machine there is no
	// Claude desktop, and a task whose folder is another one is not this folder's.
	files, tasks := readClaudeDesktopTasks()
	otherFolder, unreadable := 0, 0
	want := filepath.Clean(folder)
	for _, task := range tasks {
		if task.ID == "" || strings.TrimSpace(task.Cron) == "" || task.Cwd == "" {
			continue
		}
		if filepath.Clean(task.Cwd) != want {
			otherFolder++
			continue
		}
		prompt, ok := claudeTaskPrompt(task)
		if !ok {
			unreadable++
			continue
		}
		out = append(out, claudeTaskSchedule(task, prompt))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	seen = claudeScheduleSeen{files: files, tasks: len(tasks), otherFolder: otherFolder}
	logOnChange("claude_schedules|"+folder, "[FOLDER_SETUP] event=schedules_scanned source=claude_desktop folder=%q files=%d tasks=%d matched=%d other_folder=%d unreadable=%d", filepath.Base(folder), files, len(tasks), len(out), otherFolder, unreadable)
	return out, seen
}

// macScheduleForMachine is one of this Mac's Claude desktop tasks offered to a project on an SSH machine (#7280).
// Claude desktop runs only on the Mac, so the Mac reads its tasks and the machine recreates the mapped ones.
type macScheduleForMachine struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Detail    string `json:"detail"`
	Cron      string `json:"cron"`
	Enabled   bool   `json:"enabled"`
	MacFolder string `json:"mac_folder"`
	Mapped    bool   `json:"mapped"`
	// Prompt is the task's instructions with its Mac folder rewritten to the machine's, for mapped tasks only.
	Prompt string `json:"prompt,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// macSchedulesForMachine maps this Mac's Claude desktop tasks onto a project folder on an SSH machine: a task moves
// when its Mac folder is the project's Mac copy (macFolder) or has the same folder name; the rest say why not.
func macSchedulesForMachine(machineFolder, macFolder, machine string) []macScheduleForMachine {
	_, tasks := readClaudeDesktopTasks()
	home, _ := os.UserHomeDir()
	short := func(path string) string {
		if home != "" && (path == home || strings.HasPrefix(path, home+"/")) {
			return "~" + strings.TrimPrefix(path, home)
		}
		return path
	}
	out := []macScheduleForMachine{}
	for _, task := range tasks {
		if task.ID == "" || strings.TrimSpace(task.Cron) == "" || task.Cwd == "" {
			continue
		}
		cwd := filepath.Clean(task.Cwd)
		row := macScheduleForMachine{ID: task.ID, Name: firstNonEmptyTrimmed(task.DisplayName, task.ID), Detail: scheduleDetail(task.Cron), Cron: strings.TrimSpace(task.Cron), Enabled: task.Enabled, MacFolder: short(cwd)}
		row.Mapped = (macFolder != "" && cwd == filepath.Clean(macFolder)) || filepath.Base(cwd) == filepath.Base(filepath.Clean(machineFolder))
		if !row.Mapped {
			row.Reason = fmt.Sprintf("It runs in %s on your Mac, and that folder isn't this project.", short(cwd))
		} else if prompt, ok := claudeTaskPrompt(task); !ok {
			row.Mapped, row.Reason = false, "Its instructions on your Mac can't be read."
		} else {
			row.Prompt = strings.ReplaceAll(prompt, cwd, machineFolder)
		}
		logOnChange("mac_schedule|"+machine+"|"+machineFolder+"|"+task.ID, "[FOLDER_SETUP] event=mac_schedule machine=%q machine_folder=%q task=%q mac_folder=%q mapped=%t reason=%q", machine, filepath.Base(machineFolder), row.Name, filepath.Base(cwd), row.Mapped, row.Reason)
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Mapped != out[j].Mapped {
			return out[i].Mapped
		}
		return out[i].Name < out[j].Name
	})
	return out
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
