package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"strings"
	"sync"
)

// claudeAIStandby is the claude.ai link held alone for a linked chat that has no Claude process (#8241): after a
// restart, or once the chat went idle. The bridge runs it with --claude-ai-standby; it never runs Claude.
type claudeAIStandby struct {
	stdin     io.WriteCloser
	cancel    context.CancelFunc
	mu        sync.Mutex
	connected bool
}

var claudeAIStandbys sync.Map // owner session ID -> *claudeAIStandby

// StartClaudeAILinkStandby keeps a linked chat reachable on claude.ai while no Claude process runs for it. A message
// typed there reaches the host through the inbound listener, like one sent while the chat runs. When the chat's own
// process attaches, claude.ai hands the session to it and the standby ends by itself. One per chat. configDir is the
// chat's own Claude login folder (CLAUDE_CONFIG_DIR) when it runs on a saved account; empty for the default login.
func StartClaudeAILinkStandby(owner, statePath, cwd, title, configDir string) error {
	owner = strings.TrimSpace(owner)
	if owner == "" || strings.TrimSpace(statePath) == "" {
		return nil
	}
	if _, running := claudeAIStandbys.Load(owner); running {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd, cleanup, err := claudeSDKCommand(ctx, "--claude-ai-standby", []string{statePath, cwd, title})
	if err != nil {
		cancel()
		return err
	}
	// cwd is passed only as data: a chat's workspace path can be logical ("Crew/<project>"), and the standby never
	// runs Claude, so it keeps the server's own folder.
	if env := claudeAILinkStandbyEnv(os.Environ(), configDir); env != nil {
		cmd.Env = env
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		cleanup()
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		cleanup()
		return err
	}
	standby := &claudeAIStandby{stdin: stdin, cancel: cancel}
	if _, loaded := claudeAIStandbys.LoadOrStore(owner, standby); loaded {
		cancel()
		cleanup()
		return nil
	}
	if err := cmd.Start(); err != nil {
		claudeAIStandbys.Delete(owner)
		cancel()
		cleanup()
		return err
	}
	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			var ev struct {
				Type string         `json:"type"`
				Link map[string]any `json:"link"`
			}
			if json.Unmarshal(scanner.Bytes(), &ev) != nil || ev.Link == nil {
				continue
			}
			switch ev.Type {
			case "sdk_link":
				name, _ := ev.Link["event"].(string)
				standby.mu.Lock()
				switch name {
				case "attached":
					standby.connected = true
				case "closed", "helper_exit", "disabled":
					standby.connected = false
				}
				standby.mu.Unlock()
				log.Print(claudeAILinkLogLine(owner, ev.Link))
			case "sdk_link_inbound":
				emitClaudeAILinkInbound(owner, ev.Link)
			}
		}
		_ = cmd.Wait()
		cleanup()
		cancel()
		claudeAIStandbys.CompareAndDelete(owner, standby)
		log.Printf("[CLAUDE_AI_LINK] event=standby chat=%s action=ended", owner)
	}()
	log.Printf("[CLAUDE_AI_LINK] event=standby chat=%s action=started", owner)
	return nil
}

// StopClaudeAILinkStandby ends a chat's standby (the person turned the link off). Closing its input lets it detach.
func StopClaudeAILinkStandby(owner string) {
	if value, ok := claudeAIStandbys.Load(strings.TrimSpace(owner)); ok {
		_ = value.(*claudeAIStandby).stdin.Close()
	}
}

// RetitleClaudeAILinkStandby sends a chat's new name to claude.ai through its standby; false when none runs.
func RetitleClaudeAILinkStandby(owner, title string) bool {
	value, ok := claudeAIStandbys.Load(strings.TrimSpace(owner))
	if !ok {
		return false
	}
	standby := value.(*claudeAIStandby)
	line, err := json.Marshal(map[string]string{"type": "title", "title": strings.TrimSpace(title)})
	if err != nil {
		return false
	}
	standby.mu.Lock()
	defer standby.mu.Unlock()
	_, err = standby.stdin.Write(append(line, '\n'))
	return err == nil
}

// ClaudeAILinkStandbyRunning reports whether a chat's standby process is running.
func ClaudeAILinkStandbyRunning(owner string) bool {
	_, ok := claudeAIStandbys.Load(strings.TrimSpace(owner))
	return ok
}

// claudeAILinkStandbyConnected reports whether a chat's standby holds its claude.ai session right now.
func claudeAILinkStandbyConnected(owner string) bool {
	value, ok := claudeAIStandbys.Load(strings.TrimSpace(owner))
	if !ok {
		return false
	}
	standby := value.(*claudeAIStandby)
	standby.mu.Lock()
	defer standby.mu.Unlock()
	return standby.connected
}

// claudeAILinkStandbyEnv returns the child environment for a standby link on a saved Claude account, stripping the
// host's ambient Claude credentials (such as a server's CLAUDE_CODE_OAUTH_TOKEN) so they never override or block the
// chat's own login. Returns nil when configDir is empty (use the host's default environment).
func claudeAILinkStandbyEnv(base []string, configDir string) []string {
	configDir = strings.TrimSpace(configDir)
	if configDir == "" {
		return nil
	}
	stripped := stripClaudeAmbientAuthEnv(base)
	out := make([]string, 0, len(stripped)+1)
	for _, entry := range stripped {
		if key, _, _ := strings.Cut(entry, "="); key == "CLAUDE_CONFIG_DIR" {
			continue
		}
		out = append(out, entry)
	}
	return append(out, "CLAUDE_CONFIG_DIR="+configDir)
}
