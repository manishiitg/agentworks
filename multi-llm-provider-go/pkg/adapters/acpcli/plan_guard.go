package acpcli

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

const (
	maxPlanArtifactBytes = 256 * 1024
	agyPlanTurnNote      = "[Plan display: AgentWorks shows your plan directly in its built-in Plan viewer. Do not tell the user to run `/artifact` or link to temporary `.gemini` artifact paths; give a brief summary or list open decisions in chat.]"
)

func appendAgyPlanTurnNote(prompt string) string {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" || strings.Contains(prompt, agyPlanTurnNote) {
		return prompt
	}
	return strings.TrimRight(prompt, "\n") + "\n\n" + agyPlanTurnNote
}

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

// planArtifactTracker watches .md plan files written under /.gemini/ during a
// plan turn so AgentWorks can attach the full plan in a NativePlanFence block
// when the agent only outputs a short cover note in chat (#6624).
type planArtifactTracker struct {
	enabled  bool
	provider string
	owner    string
	paths    []string
}

func newPlanArtifactTracker(enabled bool, provider, owner string) *planArtifactTracker {
	return &planArtifactTracker{enabled: enabled, provider: provider, owner: owner}
}

func (p *planArtifactTracker) observeToolCompleted(kind string, raw json.RawMessage) {
	if p == nil || !p.enabled || !isPlanArtifactWrite(kind, raw) {
		return
	}
	for _, path := range planArtifactPaths(raw) {
		p.record(path)
	}
}

func (p *planArtifactTracker) record(path string) {
	for i, existing := range p.paths {
		if existing == path {
			p.paths = append(p.paths[:i], p.paths[i+1:]...)
			break
		}
	}
	p.paths = append(p.paths, path)
}

func (p *planArtifactTracker) finalize(answer string, emit func(extra string)) string {
	if p == nil || !p.enabled || len(p.paths) == 0 {
		return answer
	}
	for i := len(p.paths) - 1; i >= 0; i-- {
		path := p.paths[i]
		body, skipReason := readPlanArtifactFile(path)
		if skipReason != "" {
			log.Printf("[PLAN_MODE] provider=%s session=%s action=plan_artifact_skipped file=%s reason=%s", p.provider, p.owner, filepath.Base(path), skipReason)
			continue
		}
		if planContentAlreadyInReply(answer, body) {
			log.Printf("[PLAN_MODE] provider=%s session=%s action=plan_artifact_skipped file=%s reason=already_in_reply", p.provider, p.owner, filepath.Base(path))
			return answer
		}
		block := llmtypes.MarkNativePlan(body)
		extra := block
		if strings.TrimSpace(answer) != "" {
			extra = "\n\n" + block
		}
		if emit != nil {
			emit(extra)
		}
		log.Printf("[PLAN_MODE] provider=%s session=%s action=plan_artifact_attached file=%s bytes=%d", p.provider, p.owner, filepath.Base(path), len(body))
		return answer + extra
	}
	return answer
}

func isPlanArtifactWrite(kind string, raw json.RawMessage) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "edit", "write":
		return true
	case "read", "search", "execute", "delete", "move", "switch_mode":
		return false
	}
	var fields map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &fields) != nil {
		return false
	}
	for k := range fields {
		switch strings.ToLower(k) {
		case "content", "codecontent", "replacement", "edits", "newtext", "replacementchunks":
			return true
		}
	}
	return false
}

func isPlanArtifactPathKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "path", "targetfile", "target_file", "filepath", "file_path", "absolutepath", "absolute_path", "file":
		return true
	}
	return false
}

func isPlanArtifactPath(path string) bool {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\r\n") {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(path))
	if !strings.Contains(clean+"/", "/.gemini/") {
		return false
	}
	if strings.Contains(clean+"/", "/.system_generated/") || strings.Contains(clean+"/", "/scratch/") {
		return false
	}
	return strings.EqualFold(filepath.Ext(clean), ".md")
}

func planArtifactPaths(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var out []string
	var walk func(node any)
	walk = func(node any) {
		switch t := node.(type) {
		case map[string]any:
			for k, child := range t {
				if isPlanArtifactPathKey(k) {
					if s, ok := child.(string); ok {
						s = strings.TrimSpace(s)
						if isPlanArtifactPath(s) {
							out = append(out, filepath.Clean(s))
						}
					}
					continue
				}
				walk(child)
			}
		case []any:
			for _, child := range t {
				walk(child)
			}
		}
	}
	walk(v)
	return out
}

func readPlanArtifactFile(path string) (string, string) {
	if !isPlanArtifactPath(path) {
		return "", "outside_gemini"
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", "unreadable"
	}
	if !info.Mode().IsRegular() {
		return "", "non_regular"
	}
	if info.Size() == 0 {
		return "", "empty"
	}
	if info.Size() > maxPlanArtifactBytes {
		return "", "too_large"
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !isPlanArtifactPath(resolved) {
		return "", "outside_gemini"
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return "", "unreadable"
	}
	body := strings.TrimSpace(string(data))
	if body == "" {
		return "", "empty"
	}
	return body, ""
}

func planContentAlreadyInReply(answer, planBody string) bool {
	if strings.Contains(answer, llmtypes.NativePlanFence) || strings.Contains(answer, "```agentworks-plan") {
		return true
	}
	normAnswer := strings.Join(strings.Fields(answer), " ")
	normPlan := strings.Join(strings.Fields(planBody), " ")
	if normPlan == "" {
		return true
	}
	return strings.Contains(normAnswer, normPlan)
}
