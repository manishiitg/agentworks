package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// Linux scheduled jobs for a folder (#6273). On a Linux machine people schedule their coding agents with crontab or a
// systemd user timer, for example
//
//	0 9 * * 1-5 cd /home/dev/app && claude -p "Review yesterday's commits"
//
// "Bring in this folder's setup" lists each job that runs Claude Code, Codex or Cursor in this folder as a project
// schedule with the same timetable and prompt. Nothing on the machine changes: the item says what to turn off
// afterwards so the job doesn't run twice.

var linuxAgentPrograms = map[string]string{"claude": "Claude Code", "codex": "Codex", "cursor-agent": "Cursor"}

var cronFieldParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

func linuxAgentSchedules(folder string) []folderSchedule {
	if runtime.GOOS != "linux" || folder == "" {
		return nil
	}
	home, _ := os.UserHomeDir()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	crontab, _ := exec.CommandContext(ctx, "crontab", "-l").Output() // no crontab: exit 1, nothing to list
	out := crontabAgentSchedules(string(crontab), folder, home)
	out = append(out, systemdTimerAgentSchedules(filepath.Join(home, ".config", "systemd", "user"), folder, home)...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

var cronJobLine = regexp.MustCompile(`^((?:\S+\s+){4}\S+)\s+(.+)$`)

var cronMacros = map[string]string{
	"@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *", "@monthly": "0 0 1 * *", "@weekly": "0 0 * * 0",
	"@daily": "0 0 * * *", "@midnight": "0 0 * * *", "@hourly": "0 * * * *",
}

// crontabAgentSchedules reads `crontab -l` output. A comment line right above a job names it.
func crontabAgentSchedules(text, folder, home string) []folderSchedule {
	out := []folderSchedule{}
	matched, skipped := 0, map[string]int{}
	comment := ""
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			comment = ""
			continue
		}
		if strings.HasPrefix(line, "#") {
			comment = strings.TrimSpace(strings.TrimLeft(line, "#"))
			continue
		}
		name := comment
		comment = ""
		if cronEnvAssignment(strings.Fields(line)[0]) {
			continue // VAR=value; a job line starts with its timetable
		}
		var spec, command string
		if strings.HasPrefix(line, "@") {
			macro, rest, _ := strings.Cut(line, " ")
			if macro == "@reboot" {
				if mentionsAgentProgram(rest) {
					skipped["at_reboot"]++
				}
				continue
			}
			spec, command = cronMacros[macro], strings.TrimSpace(rest)
		} else if m := cronJobLine.FindStringSubmatch(line); m != nil {
			spec, command = strings.Join(strings.Fields(m[1]), " "), strings.TrimSpace(m[2])
		}
		if !mentionsAgentProgram(command) {
			continue
		}
		if _, err := cronFieldParser.Parse(spec); spec == "" || err != nil {
			skipped["timetable_unsupported"]++
			continue
		}
		job, reason := agentJobInFolder(command, "", folder, home)
		if reason != "" {
			skipped[reason]++
			continue
		}
		matched++
		id := "cron-" + shortHash(line)
		out = append(out, folderSchedule{ID: id, ScheduleID: id, From: "crontab", Name: firstNonEmptyTrimmed(name, scheduleNameFromPrompt(job.prompt)),
			Cron: spec, Enabled: true, Prompt: job.prompt,
			Note: job.program + " job. Remove its line with crontab -e afterwards so it doesn't run twice."})
	}
	logLinuxScheduleScan("crontab", matched, skipped)
	return out
}

// systemdTimerAgentSchedules reads ~/.config/systemd/user/*.timer and the service each one starts.
func systemdTimerAgentSchedules(dir, folder, home string) []folderSchedule {
	timers, _ := filepath.Glob(filepath.Join(dir, "*.timer"))
	sort.Strings(timers)
	out := []folderSchedule{}
	matched, skipped := 0, map[string]int{}
	for _, timerFile := range timers {
		timerText, ok := readSetupFile(timerFile)
		if !ok {
			continue
		}
		timer := systemdUnitValues(timerText)
		base := strings.TrimSuffix(filepath.Base(timerFile), ".timer")
		unit := firstNonEmptyTrimmed(first(timer["Unit"]), base+".service")
		serviceText, ok := readSetupFile(filepath.Join(dir, unit))
		if !ok {
			continue
		}
		service := systemdUnitValues(serviceText)
		command := strings.TrimLeft(first(service["ExecStart"]), "-@:+!")
		if !mentionsAgentProgram(command) {
			continue
		}
		calendars := timer["OnCalendar"]
		if len(calendars) != 1 {
			skipped["timetable_unsupported"]++
			continue
		}
		spec, ok := systemdCalendarToCron(calendars[0])
		if !ok {
			skipped["timetable_unsupported"]++
			continue
		}
		workdir := strings.ReplaceAll(first(service["WorkingDirectory"]), "%h", home)
		job, reason := agentJobInFolder(command, strings.TrimPrefix(workdir, "-"), folder, home)
		if reason != "" {
			skipped[reason]++
			continue
		}
		matched++
		_, enabledErr := os.Stat(filepath.Join(dir, "timers.target.wants", base+".timer"))
		id := "timer-" + setupSlug(base)
		out = append(out, folderSchedule{ID: id, ScheduleID: id, From: "systemd timer", Name: firstNonEmptyTrimmed(first(timer["Description"]), first(service["Description"]), base),
			Cron: spec, Enabled: enabledErr == nil, Prompt: job.prompt,
			Note: fmt.Sprintf("%s job. Run systemctl --user disable --now %s.timer afterwards so it doesn't run twice.", job.program, base)})
	}
	logLinuxScheduleScan("systemd_timer", matched, skipped)
	return out
}

func logLinuxScheduleScan(source string, matched int, skipped map[string]int) {
	if matched == 0 && len(skipped) == 0 {
		return
	}
	reasons := []string{}
	for reason, n := range skipped {
		reasons = append(reasons, fmt.Sprintf("%s:%d", reason, n))
	}
	sort.Strings(reasons)
	log.Printf("[FOLDER_SETUP] event=linux_schedules source=%s matched=%d skipped=%q", source, matched, strings.Join(reasons, ","))
}

func first(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:12]
}

func cronEnvAssignment(s string) bool {
	name, _, ok := strings.Cut(s, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if !(r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func mentionsAgentProgram(command string) bool {
	for _, word := range strings.FieldsFunc(command, func(r rune) bool { return strings.ContainsRune(" \t;&|()'\"/", r) }) {
		if _, ok := linuxAgentPrograms[word]; ok {
			return true
		}
	}
	return false
}

func scheduleNameFromPrompt(prompt string) string {
	name := firstLine(prompt)
	if len([]rune(name)) > 60 {
		name = string([]rune(name)[:60]) + "…"
	}
	return name
}

// systemdUnitValues reads Key=Value lines of a unit file (all sections), keeping repeated keys in order.
func systemdUnitValues(text string) map[string][]string {
	out := map[string][]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "[") {
			continue
		}
		if key, value, ok := strings.Cut(line, "="); ok {
			key, value = strings.TrimSpace(key), strings.TrimSpace(value)
			if value == "" {
				delete(out, key) // an empty assignment resets the list
				continue
			}
			out[key] = append(out[key], value)
		}
	}
	return out
}

var systemdDays = map[string]string{"mon": "1", "tue": "2", "wed": "3", "thu": "4", "fri": "5", "sat": "6", "sun": "0"}

// systemdCalendarToCron converts the OnCalendar forms people write for a daily or weekly job: the shorthands
// (hourly, daily, weekly, …), "[Mon..Fri] *-*-* HH:MM[:00]" and "HH:MM". Anything else is not brought in.
func systemdCalendarToCron(calendar string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(calendar)) {
	case "minutely":
		return "* * * * *", true
	case "hourly":
		return "0 * * * *", true
	case "daily":
		return "0 0 * * *", true
	case "weekly":
		return "0 0 * * 1", true
	case "monthly":
		return "0 0 1 * *", true
	}
	parts := strings.Fields(calendar)
	dow := "*"
	if len(parts) > 0 && !strings.ContainsAny(parts[0], ":-*") {
		days, ok := systemdDaysToCron(parts[0])
		if !ok {
			return "", false
		}
		dow, parts = days, parts[1:]
	}
	if len(parts) == 2 {
		if parts[0] != "*-*-*" {
			return "", false
		}
		parts = parts[1:]
	}
	if len(parts) != 1 {
		return "", false
	}
	clock := strings.Split(parts[0], ":")
	if len(clock) == 3 {
		if clock[2] != "00" && clock[2] != "0" {
			return "", false
		}
		clock = clock[:2]
	}
	if len(clock) != 2 {
		return "", false
	}
	hour, okH := systemdClockField(clock[0], 23)
	minute, okM := systemdClockField(clock[1], 59)
	if !okH || !okM {
		return "", false
	}
	spec := fmt.Sprintf("%s %s * * %s", minute, hour, dow)
	if _, err := cronFieldParser.Parse(spec); err != nil {
		return "", false
	}
	return spec, true
}

// systemdClockField converts "*", "9", "09", "8,12" or "0/15" (start/step) to a cron field.
func systemdClockField(field string, max int) (string, bool) {
	if field == "*" {
		return "*", true
	}
	if start, step, ok := strings.Cut(field, "/"); ok {
		s, err1 := strconv.Atoi(start)
		n, err2 := strconv.Atoi(step)
		if err1 != nil || err2 != nil || s < 0 || s > max || n <= 0 {
			return "", false
		}
		return fmt.Sprintf("%d-%d/%d", s, max, n), true
	}
	values := []string{}
	for _, part := range strings.Split(field, ",") {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || n > max {
			return "", false
		}
		values = append(values, strconv.Itoa(n))
	}
	return strings.Join(values, ","), true
}

func systemdDaysToCron(days string) (string, bool) {
	out := []string{}
	for _, part := range strings.Split(strings.ToLower(days), ",") {
		if from, to, isRange := strings.Cut(part, ".."); isRange {
			a, okA := systemdDays[from[:min(3, len(from))]]
			b, okB := systemdDays[to[:min(3, len(to))]]
			if !okA || !okB {
				return "", false
			}
			out = append(out, a+"-"+b)
			continue
		}
		d, ok := systemdDays[part[:min(3, len(part))]]
		if !ok {
			return "", false
		}
		out = append(out, d)
	}
	return strings.Join(out, ","), true
}

type linuxAgentJob struct {
	program string // in words: Claude Code, Codex, Cursor
	prompt  string
}

// agentJobInFolder finds the coding-agent run in a shell command line and its prompt, and checks it runs in folder:
// after a "cd <folder>", in the unit's WorkingDirectory, or with codex -C/--cd <folder>. A wrapping sh -c / bash -lc
// is unwrapped. The returned reason is a short log code when the job is not brought in.
func agentJobInFolder(command, workdir, folder, home string) (linuxAgentJob, string) {
	cwd := expandHomePath(workdir, home)
	want := filepath.Clean(folder)
	for _, segment := range shellSegments(command) {
		words := segment
		for len(words) > 0 && cronEnvAssignment(words[0]) {
			words = words[1:]
		}
		for len(words) > 1 && (words[0] == "nice" || words[0] == "nohup" || words[0] == "timeout" || words[0] == "env") {
			words = words[1:]
			if len(words) > 1 && (strings.HasPrefix(words[0], "-") || isNumberish(words[0])) {
				words = words[1:]
			}
			for len(words) > 0 && cronEnvAssignment(words[0]) {
				words = words[1:]
			}
		}
		if len(words) == 0 {
			continue
		}
		switch filepath.Base(words[0]) {
		case "cd":
			if len(words) > 1 {
				cwd = expandHomePath(words[1], home)
			}
			continue
		case "sh", "bash", "zsh":
			for i := 1; i+1 < len(words); i++ {
				if strings.HasPrefix(words[i], "-") && strings.Contains(words[i], "c") {
					return agentJobInFolder(words[i+1], cwd, folder, home)
				}
			}
			continue
		}
		program, known := linuxAgentPrograms[filepath.Base(words[0])]
		if !known {
			continue
		}
		prompt, dir, reason := agentPrompt(filepath.Base(words[0]), words[1:], cwd, home)
		if reason != "" {
			return linuxAgentJob{}, reason
		}
		if dir != "" {
			cwd = dir
		}
		if cwd == "" {
			return linuxAgentJob{}, "no_folder"
		}
		if filepath.Clean(cwd) != want {
			return linuxAgentJob{}, "other_folder"
		}
		return linuxAgentJob{program: program, prompt: prompt}, ""
	}
	return linuxAgentJob{}, "no_agent_run"
}

func isNumberish(s string) bool {
	return strings.TrimRight(s, "0123456789smhd.") == ""
}

func expandHomePath(path, home string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	for _, prefix := range []string{"~/", "$HOME/", "${HOME}/"} {
		if strings.HasPrefix(path, prefix) {
			return filepath.Join(home, strings.TrimPrefix(path, prefix))
		}
	}
	if path == "~" || path == "$HOME" || path == "${HOME}" {
		return home
	}
	if !filepath.IsAbs(path) {
		return ""
	}
	return filepath.Clean(path)
}

// Flags that take a value, per program, so the value is not read as the prompt.
var agentValueFlags = map[string]map[string]bool{
	"claude": {"--model": true, "--output-format": true, "--input-format": true, "--allowedTools": true, "--allowed-tools": true,
		"--disallowedTools": true, "--disallowed-tools": true, "--permission-mode": true, "--max-turns": true, "--append-system-prompt": true,
		"--system-prompt": true, "--add-dir": true, "--mcp-config": true, "--settings": true, "--fallback-model": true, "--agents": true,
		"--resume": true, "-r": true, "--session-id": true, "--max-budget-usd": true},
	"codex": {"-m": true, "--model": true, "-C": true, "--cd": true, "-s": true, "--sandbox": true, "-c": true, "--config": true,
		"-p": true, "--profile": true, "-a": true, "--ask-for-approval": true, "-i": true, "--image": true,
		"-o": true, "--output-last-message": true, "--color": true, "--output-schema": true},
	"cursor-agent": {"-m": true, "--model": true, "--output-format": true, "--api-key": true, "--workspace": true, "--resume": true},
}

// agentPrompt reads the prompt of a non-interactive run: claude -p/--print "…", codex exec "…", cursor-agent -p "…".
// The prompt may also come from a file: "$(cat prompt.md)" or "< prompt.md". dir is codex's -C/--cd folder.
func agentPrompt(program string, args []string, cwd, home string) (prompt, dir, reason string) {
	if program == "codex" {
		if len(args) == 0 || (args[0] != "exec" && args[0] != "e") {
			return "", "", "not_headless"
		}
		args = args[1:]
	}
	headless := program == "codex"
	positional := []string{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "<" && i+1 < len(args):
			text, ok := promptFile(args[i+1], cwd, home)
			if !ok {
				return "", "", "prompt_file_unreadable"
			}
			positional = append(positional, text)
			i++
		case program != "codex" && (arg == "-p" || arg == "--print"):
			headless = true
		case program == "codex" && (arg == "-C" || arg == "--cd") && i+1 < len(args):
			dir = expandHomePath(args[i+1], home)
			i++
		case agentValueFlags[program][arg] && i+1 < len(args):
			i++
		case strings.HasPrefix(arg, "-"):
			if key, value, ok := strings.Cut(arg, "="); ok && program == "codex" && key == "--cd" {
				dir = expandHomePath(value, home)
			}
		case strings.HasPrefix(arg, "$(cat ") && strings.HasSuffix(arg, ")"):
			text, ok := promptFile(strings.TrimSuffix(strings.TrimPrefix(arg, "$(cat "), ")"), firstNonEmptyTrimmed(dir, cwd), home)
			if !ok {
				return "", "", "prompt_file_unreadable"
			}
			positional = append(positional, text)
		case shellExpansion.MatchString(arg):
			return "", "", "prompt_not_literal"
		default:
			positional = append(positional, arg)
		}
	}
	if !headless {
		return "", "", "not_headless"
	}
	prompt = strings.TrimSpace(strings.Join(positional, " "))
	if prompt == "" || prompt == "-" {
		return "", "", "prompt_not_found"
	}
	return prompt, dir, ""
}

var shellExpansion = regexp.MustCompile(`\$[({A-Za-z_]`)

func promptFile(name, cwd, home string) (string, bool) {
	name = strings.Trim(strings.TrimSpace(name), `"'`)
	path := expandHomePath(name, home)
	if path == "" && cwd != "" {
		path = filepath.Join(cwd, name)
	}
	if path == "" {
		return "", false
	}
	text, ok := readSetupFile(path)
	text = strings.TrimSpace(text)
	return text, ok && text != ""
}

// shellSegments splits a command line into simple commands at ; && || | and newlines, and each into words,
// honouring single and double quotes and backslashes. A $(…) is kept as one word.
func shellSegments(command string) [][]string {
	segments := [][]string{}
	words := []string{}
	var word strings.Builder
	inWord := false
	flushWord := func() {
		if inWord {
			words = append(words, word.String())
			word.Reset()
			inWord = false
		}
	}
	flushSegment := func() {
		flushWord()
		if len(words) > 0 {
			segments = append(segments, words)
		}
		words = []string{}
	}
	runes := []rune(command)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '\'':
			inWord = true
			for i++; i < len(runes) && runes[i] != '\''; i++ {
				word.WriteRune(runes[i])
			}
		case r == '"':
			inWord = true
			for i++; i < len(runes) && runes[i] != '"'; i++ {
				if runes[i] == '\\' && i+1 < len(runes) && strings.ContainsRune(`"\$`+"`", runes[i+1]) {
					i++
				}
				word.WriteRune(runes[i])
			}
		case r == '\\' && i+1 < len(runes):
			inWord = true
			i++
			word.WriteRune(runes[i])
		case r == '$' && i+1 < len(runes) && runes[i+1] == '(':
			inWord = true
			depth := 0
			for ; i < len(runes); i++ {
				word.WriteRune(runes[i])
				if runes[i] == '(' {
					depth++
				} else if runes[i] == ')' {
					depth--
					if depth == 0 {
						break
					}
				}
			}
		case r == ';' || r == '\n' || r == '&' || r == '|':
			flushSegment()
		case r == '<' || r == '>':
			if r == '>' && inWord && strings.Trim(word.String(), "0123456789") == "" {
				word.Reset() // the "2" of 2>&1 is a file descriptor, not an argument
				inWord = false
			}
			flushWord()
			if r == '>' { // output redirection target is not an argument
				for i+1 < len(runes) && (runes[i+1] == '>' || runes[i+1] == '&') {
					i++
				}
				for i+1 < len(runes) && runes[i+1] == ' ' {
					i++
				}
				for i+1 < len(runes) && !strings.ContainsRune(" ;&|", runes[i+1]) {
					i++
				}
				continue
			}
			words = append(words, "<")
		case r == ' ' || r == '\t':
			flushWord()
		default:
			inWord = true
			word.WriteRune(r)
		}
	}
	flushSegment()
	return segments
}
