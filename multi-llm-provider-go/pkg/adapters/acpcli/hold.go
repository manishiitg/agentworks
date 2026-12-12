package acpcli

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// An agent can answer session/prompt while work it started goes on (agy: a backgrounded command, a schedule timer,
// subagents). When that work ends it wakes and replies by itself with no prompt open, so the turn stays open
// ("held") until nothing is left, as in T3 Code (#38864, #38916, #39989).
var (
	// holdCheckEvery paces the checks of a held turn.
	holdCheckEvery = 2 * time.Second
	// holdReplyQuiet: a wake reply that has started, or a wake the record shows queued, may be silent this long
	// before the turn stops waiting for it (T3 Code's ACP_OPEN_REPLY_QUIET_LIMIT).
	holdReplyQuiet = 2 * time.Minute
	// holdCommandQuiet: agy sometimes loses a background command's last update or its wake; a turn held only by
	// running commands ends after this much silence when no command child process is alive (T3 Code #40858).
	holdCommandQuiet = 30 * time.Minute
	// holdCommandLiveMax: when the agent process still owns a live non-MCP child process in its own process group
	// (e.g. a long-running build/test command whose output is redirected to a log file), keep waiting past
	// holdCommandQuiet up to this hard cap before cutting off.
	holdCommandLiveMax = 60 * time.Minute
	// holdLiveChildCheckEvery bounds how often we run `ps` once command silence passes holdCommandQuiet.
	holdLiveChildCheckEvery = 10 * time.Second
	// hasLiveCommandChild reports whether the agent process still has an active command child process.
	// Swappable in unit tests.
	hasLiveCommandChild = processHasLiveCommandChild
)

// processHasLiveCommandChild checks via `ps` (portable across macOS and Linux) whether parentPID has a
// non-zombie child process running in its own process group (how agy spawns shell commands) that is not
// a known stdio MCP bridge/server.
func processHasLiveCommandChild(parentPID int, ignoredCommands map[string]bool) bool {
	if parentPID <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-eo", "pid=,ppid=,pgid=,stat=,comm=").Output()
	if err != nil {
		return false
	}
	return parseLiveCommandChildOutput(string(out), parentPID, ignoredCommands)
}

// parseLiveCommandChildOutput parses `ps -eo pid=,ppid=,pgid=,stat=,comm=` output and returns true when
// parentPID has at least one live non-zombie child running in its own process group (pgid != parentPID)
// whose binary is not `mcpbridge` or a configured MCP server command.
func parseLiveCommandChildOutput(output string, parentPID int, ignoredCommands map[string]bool) bool {
	if parentPID <= 0 {
		return false
	}
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		pgid, err3 := strconv.Atoi(fields[2])
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		if ppid != parentPID || pid == parentPID {
			continue
		}
		stat := fields[3]
		if strings.HasPrefix(strings.ToUpper(stat), "Z") {
			continue
		}
		// Stdio MCP servers spawned by agy inherit agy's process group (pgid == parentPID),
		// while run_command shells start their own process group (pgid != parentPID).
		if pgid == parentPID {
			continue
		}
		comm := strings.Join(fields[4:], " ")
		base := filepath.Base(comm)
		if base == "mcpbridge" || ignoredCommands[base] {
			continue
		}
		return true
	}
	return false
}

func formatSilenceDuration(d time.Duration) string {
	if d >= time.Minute {
		mins := int(d.Round(time.Minute) / time.Minute)
		if mins < 1 {
			mins = 1
		}
		return fmt.Sprintf("%dm", mins)
	}
	secs := int(d.Round(time.Second) / time.Second)
	if secs < 1 {
		return "<1s"
	}
	return fmt.Sprintf("%ds", secs)
}

func silentCommandCutoffNote(waited time.Duration, liveChild bool) string {
	d := formatSilenceDuration(waited)
	if liveChild {
		return fmt.Sprintf("Stopped waiting after %s with no output from the running command (process was still active).", d)
	}
	return fmt.Sprintf("Stopped waiting after %s with no output from the background command.", d)
}

// agyToolOutlivesPrompt: agy keeps its own schedule call open until the wake fires, and a non-daemon command it
// backgrounded runs on after the prompt (a daemon may never end, so it holds nothing). Like T3 Code's
// antigravityToolOutlivesPrompt.
func agyToolOutlivesPrompt(title, kind string, rawInput json.RawMessage) (outlives, command bool) {
	if title == "Run schedule" || title == "Running schedule" {
		return true, false
	}
	if kind != "execute" {
		return false, false
	}
	var input struct {
		IsDaemon bool `json:"IsDaemon"`
	}
	_ = json.Unmarshal(rawInput, &input)
	return !input.IsDaemon, !input.IsDaemon
}
