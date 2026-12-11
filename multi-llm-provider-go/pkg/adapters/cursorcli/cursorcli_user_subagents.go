package cursorcli

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// The Cursor SDK loads subagents only from <project>/.cursor/agents; the Cursor app and CLI also load the person's
// own ~/.cursor/agents. These limits keep one oversized folder from bloating a start message.
const (
	cursorUserSubagentMaxFiles = 50
	cursorUserSubagentMaxBytes = 64 << 10
)

var cursorSubagentExts = map[string]bool{".md": true, ".mdc": true, ".markdown": true}

type cursorUserSubagentsResult struct {
	agents     map[string]map[string]any
	reason     string // why none were read; empty when the folder was read
	skipped    int    // files left out: links leaving the folder, too large, unreadable, empty prompt, over the count
	collisions int    // names the project's own .cursor/agents already defines (the project wins)
}

// cursorUserSubagentsHome is the home whose ~/.cursor/agents a chat may use: the chat's own Cursor account home, or
// on a single-person machine the bridge's HOME. On a multi-user server the server's own HOME (the server account)
// is shared by everyone, so it is never read.
func cursorUserSubagentsHome(opts *llmtypes.CallOptions, env []string, multiUser bool, serverHome string) (string, string) {
	home := ""
	if opts != nil && opts.CLISecurity != nil {
		home = strings.TrimSpace(opts.CLISecurity.CredentialHome)
	}
	if home == "" {
		for _, entry := range env {
			if v, ok := strings.CutPrefix(entry, "HOME="); ok {
				home = strings.TrimSpace(v)
			}
		}
	}
	if home == "" {
		return "", "no_home"
	}
	if multiUser && (serverHome == "" || filepath.Clean(home) == filepath.Clean(serverHome)) {
		return "", "shared_server_home"
	}
	return home, ""
}

// cursorUserSubagents reads the person's own Cursor subagents for the start message. Only plain files directly in
// the folder (or links that stay inside it) are read; a name the project's .cursor/agents defines is left to it.
func cursorUserSubagents(home, cwd string) cursorUserSubagentsResult {
	dir := filepath.Join(home, ".cursor", "agents")
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return cursorUserSubagentsResult{reason: "no_folder"}
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return cursorUserSubagentsResult{reason: "no_folder"}
	}
	project := map[string]bool{}
	if cwd != "" {
		for name := range cursorSubagentFiles(filepath.Join(cwd, ".cursor", "agents"), "", nil) {
			project[name] = true
		}
	}
	res := cursorUserSubagentsResult{agents: map[string]map[string]any{}}
	for name, def := range cursorSubagentFiles(dir, realDir, &res.skipped) {
		if project[name] {
			res.collisions++
			continue
		}
		res.agents[name] = def
	}
	return res
}

// cursorSubagentFiles parses one agents folder. With realDir set, links must resolve inside it; skipped counts the
// files left out.
func cursorSubagentFiles(dir, realDir string, skipped *int) map[string]map[string]any {
	out := map[string]map[string]any{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	skip := func() {
		if skipped != nil {
			*skipped++
		}
	}
	read := 0
	for _, entry := range entries {
		if !cursorSubagentExts[strings.ToLower(filepath.Ext(entry.Name()))] {
			continue
		}
		if read >= cursorUserSubagentMaxFiles {
			skip()
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if entry.Type()&os.ModeSymlink != 0 {
			target, err := filepath.EvalSymlinks(path)
			if err != nil || realDir == "" || !strings.HasPrefix(target, realDir+string(filepath.Separator)) {
				skip()
				continue
			}
			path = target
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > cursorUserSubagentMaxBytes {
			skip()
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			skip()
			continue
		}
		read++
		name, def, ok := parseCursorSubagent(entry.Name(), string(raw))
		if !ok {
			skip()
			continue
		}
		if _, dup := out[name]; !dup {
			out[name] = def
		}
	}
	return out
}

// parseCursorSubagent follows the SDK's own project loader: the frontmatter's name (else the file name without its
// extension), its description, and the body as the prompt.
func parseCursorSubagent(file, text string) (string, map[string]any, bool) {
	text = strings.TrimPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "\ufeff")
	fields := map[string]string{}
	body := text
	if rest, ok := strings.CutPrefix(text, "---\n"); ok {
		if end := strings.Index(rest, "\n---"); end >= 0 {
			for _, line := range strings.Split(rest[:end], "\n") {
				key, value, found := strings.Cut(line, ":")
				if !found || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
					continue
				}
				value = strings.TrimSpace(value)
				if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
					value = value[1 : len(value)-1]
				}
				fields[strings.ToLower(strings.TrimSpace(key))] = value
			}
			body = rest[end+len("\n---"):]
			if nl := strings.IndexByte(body, '\n'); nl >= 0 {
				body = body[nl+1:]
			} else {
				body = ""
			}
		}
	}
	prompt := strings.TrimSpace(body)
	if prompt == "" {
		return "", nil, false
	}
	name := fields["name"]
	if name == "" {
		name = strings.TrimSuffix(file, filepath.Ext(file))
	}
	if name == "" {
		return "", nil, false
	}
	return name, map[string]any{"description": fields["description"], "prompt": prompt}, true
}

// cursorStartUserSubagents decides what a start message carries: nothing in an MCP-only chat (no Task tool to start
// them), nothing from a shared server home, else the account home's subagents the project does not define.
func cursorStartUserSubagents(opts *llmtypes.CallOptions, env []string, cwd string, mcpOnly, multiUser bool, serverHome string) cursorUserSubagentsResult {
	if mcpOnly {
		return cursorUserSubagentsResult{reason: "mcp_only"}
	}
	home, reason := cursorUserSubagentsHome(opts, env, multiUser, serverHome)
	if reason != "" {
		return cursorUserSubagentsResult{reason: reason}
	}
	return cursorUserSubagents(home, cwd)
}

func serverHomeDir() string {
	home, _ := os.UserHomeDir()
	return home
}

func (c *CursorCLIAdapter) logUserSubagents(owner string, r cursorUserSubagentsResult) {
	if c.logger == nil {
		return
	}
	reason := r.reason
	if reason == "" {
		reason = "read"
	}
	c.logger.Infof("[CURSOR_SDK] event=user_subagents owner=%s count=%d skipped=%d project_wins=%d reason=%s", owner, len(r.agents), r.skipped, r.collisions, reason)
}
