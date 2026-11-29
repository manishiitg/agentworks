package musecli

import (
	"context"
	"strings"
	"time"
)

// A command Muse sends to the background in a `muse serve` chat keeps
// running after its turn. The chat lists it with its own Stop, like Codex and
// Cursor background commands: task/list reads them, task/stop stops one.

// MuseBackgroundCommand is one of a chat's Muse commands running in the
// background.
type MuseBackgroundCommand struct {
	ID        string
	Label     string
	StartedAt time.Time
}

const museMSPTaskWait = 3 * time.Second

func museMSPLiveSession(owner string) *museMSPSession {
	museMSPSessions.Lock()
	s := museMSPSessions.m[strings.TrimSpace(owner)]
	museMSPSessions.Unlock()
	if s == nil || s.rpc == nil {
		return nil
	}
	select {
	case <-s.rpc.done:
		return nil
	default:
	}
	return s
}

// MuseBackgroundCommands lists this chat's Muse commands running in the
// background, oldest first. Foreground work belongs to the running turn.
func MuseBackgroundCommands(owner string) []MuseBackgroundCommand {
	s := museMSPLiveSession(owner)
	if s == nil {
		return nil
	}
	s.mu.Lock()
	sessionID := s.sessionID
	s.mu.Unlock()
	if sessionID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), museMSPTaskWait)
	defer cancel()
	var result struct {
		Tasks []struct {
			TaskID        string `json:"taskId"`
			Command       string `json:"command"`
			Kind          string `json:"kind"`
			ExecutionMode string `json:"executionMode"`
			StartedAt     string `json:"startedAt"`
		} `json:"tasks"`
	}
	if err := s.rpc.call(ctx, "task/list", map[string]any{"sessionId": sessionID}, &result); err != nil {
		return nil
	}
	var out []MuseBackgroundCommand
	for _, task := range result.Tasks {
		// Absent executionMode means background (older hosts list only those).
		if task.TaskID == "" || (task.ExecutionMode != "" && task.ExecutionMode != "background") {
			continue
		}
		command := MuseBackgroundCommand{ID: task.TaskID, Label: strings.TrimSpace(task.Command)}
		if started, err := time.Parse(time.RFC3339Nano, task.StartedAt); err == nil {
			command.StartedAt = started
		}
		out = append(out, command)
	}
	return out
}

// StopMuseBackgroundCommand stops one of this chat's Muse background commands
// (task/stop). False when the chat has no live Muse session or Muse refused.
func StopMuseBackgroundCommand(owner, id string) bool {
	s := museMSPLiveSession(owner)
	id = strings.TrimSpace(id)
	if s == nil || id == "" {
		return false
	}
	s.mu.Lock()
	sessionID := s.sessionID
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), museMSPTaskWait)
	defer cancel()
	var ack struct {
		Status string `json:"status"`
	}
	if err := s.rpc.call(ctx, "task/stop", map[string]any{"commandId": museCommandID(), "sessionId": sessionID, "taskId": id}, &ack); err != nil {
		return false
	}
	return ack.Status == "" || ack.Status == "accepted"
}
