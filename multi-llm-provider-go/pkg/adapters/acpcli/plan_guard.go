package acpcli

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

// planTurnRefusal says why a plan turn refuses the agent's permission request,
// or "" when the request may go on to the chat's usual approval. A plan turn
// reads and writes only its plan until the person approves it: file changes
// outside the agent's own plan folder, commands that are not plain reads, and
// leaving plan mode are refused. Questions to the person never reach here.
func planTurnRefusal(req permissionRequest) string {
	switch strings.ToLower(strings.TrimSpace(req.ToolCall.Kind)) {
	case "switch_mode":
		return "plan_turn_mode_switch"
	case "edit", "delete", "move":
		if planFileOnly(req.ToolCall.RawInput) {
			return ""
		}
		return "plan_turn_file_change"
	case "execute":
		if readOnlyCommand(commandLine(req.ToolCall.RawInput)) {
			return ""
		}
		return "plan_turn_command"
	}
	return ""
}

// planFileOnly: every path the edit names is in the agent's own plan folder
// (agy keeps its plan under ~/.gemini), never the project.
func planFileOnly(raw json.RawMessage) bool {
	paths := 0
	ok := true
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for _, child := range t {
				walk(child)
			}
		case []any:
			for _, child := range t {
				walk(child)
			}
		case string:
			if !filepath.IsAbs(t) || strings.ContainsAny(t, "\n") {
				return
			}
			paths++
			clean := filepath.ToSlash(filepath.Clean(t))
			ok = ok && strings.Contains(clean+"/", "/.gemini/")
		}
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	walk(v)
	return paths > 0 && ok
}

// commandLine is the shell command a permission request runs.
func commandLine(raw json.RawMessage) string {
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil {
		return ""
	}
	for key, v := range fields {
		switch strings.ToLower(key) {
		case "command", "commandline", "cmd":
			switch t := v.(type) {
			case string:
				return t
			case []any:
				parts := make([]string, 0, len(t))
				for _, p := range t {
					s, _ := p.(string)
					parts = append(parts, s)
				}
				return strings.Join(parts, " ")
			}
		}
	}
	return ""
}

var readOnlyCommands = map[string]bool{
	"ls": true, "cat": true, "head": true, "tail": true, "grep": true, "rg": true, "wc": true,
	"pwd": true, "tree": true, "file": true, "stat": true, "which": true, "echo": true, "diff": true,
}

var readOnlyGit = map[string]bool{
	"status": true, "log": true, "diff": true, "show": true, "blame": true, "grep": true,
	"ls-files": true, "rev-parse": true, "describe": true, "shortlog": true,
}

// readOnlyCommand: a single plain command that only reads. Anything with
// redirection, pipes into other programs, chaining or substitution is not.
func readOnlyCommand(cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" || strings.ContainsAny(cmd, ";&|<>`$\n") {
		return false
	}
	words := strings.Fields(cmd)
	switch name := filepath.Base(words[0]); {
	case readOnlyCommands[name]:
		return true
	case name == "find":
		for _, w := range words[1:] {
			if w == "-delete" || strings.HasPrefix(w, "-exec") || strings.HasPrefix(w, "-ok") || strings.HasPrefix(w, "-fprint") {
				return false
			}
		}
		return true
	case name == "git":
		for i := 1; i < len(words); i++ {
			switch w := words[i]; {
			case w == "-C" || w == "-c":
				i++ // the option's value
			case strings.HasPrefix(w, "-"):
			default:
				return readOnlyGit[w]
			}
		}
	case name == "gh" && len(words) >= 3:
		return (words[1] == "issue" || words[1] == "pr" || words[1] == "repo" || words[1] == "run") &&
			(words[2] == "view" || words[2] == "list" || words[2] == "diff" || words[2] == "status")
	}
	return false
}
