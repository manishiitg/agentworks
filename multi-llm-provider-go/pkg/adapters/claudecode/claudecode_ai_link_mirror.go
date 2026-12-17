package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ClaudeAIMirrorInbound is a message typed by a paired teammate on their own claude.ai or Claude phone app
// through a Mirror Bridge (#8814).
type ClaudeAIMirrorInbound struct {
	ChatSessionID string
	ViewerID      string
	Text          string
	Images        int
}

type claudeAIMirror struct {
	chatSessionID   string
	viewerID        string
	stdin           io.WriteCloser
	cancel          context.CancelFunc
	mu              sync.Mutex
	connected       bool
	claudeSessionID string
	lastActivity    time.Time
}

var (
	claudeAIMirrors        sync.Map // chatSessionID+"\x00"+viewerID -> *claudeAIMirror
	claudeAIMirrorListener atomic.Pointer[func(ClaudeAIMirrorInbound)]
)

func claudeAIMirrorKey(chatSessionID, viewerID string) string {
	return strings.TrimSpace(chatSessionID) + "\x00" + strings.TrimSpace(viewerID)
}

// SetClaudeAIMirrorInboundListener registers the host callback for messages typed on a teammate's claude.ai mirror.
func SetClaudeAIMirrorInboundListener(listener func(ClaudeAIMirrorInbound)) {
	if listener == nil {
		claudeAIMirrorListener.Store(nil)
		return
	}
	claudeAIMirrorListener.Store(&listener)
}

func emitClaudeAIMirrorInbound(chatSessionID, viewerID string, payload map[string]any) {
	listener := claudeAIMirrorListener.Load()
	if listener == nil {
		return
	}
	kind, _ := payload["kind"].(string)
	if kind != "message" {
		return
	}
	text, _ := payload["text"].(string)
	if strings.TrimSpace(text) == "" {
		return
	}
	images := 0
	if n, ok := payload["images"].(float64); ok {
		images = int(n)
	}
	(*listener)(ClaudeAIMirrorInbound{
		ChatSessionID: chatSessionID,
		ViewerID:      viewerID,
		Text:          text,
		Images:        images,
	})
}

// StartClaudeAIMirror starts a lightweight Mirror Bridge helper (--claude-ai-mirror) for one paired teammate on a chat
// using that teammate's own CLAUDE_CONFIG_DIR (#8814). Never runs Claude locally.
func StartClaudeAIMirror(chatSessionID, viewerID, statePath, cwd, title, configDir string) error {
	chatSessionID = strings.TrimSpace(chatSessionID)
	viewerID = strings.TrimSpace(viewerID)
	if chatSessionID == "" || viewerID == "" || strings.TrimSpace(statePath) == "" {
		return nil
	}
	key := claudeAIMirrorKey(chatSessionID, viewerID)
	if _, running := claudeAIMirrors.Load(key); running {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd, cleanup, err := claudeSDKCommand(ctx, "--claude-ai-mirror", []string{statePath, cwd, title})
	if err != nil {
		cancel()
		return err
	}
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
	mirror := &claudeAIMirror{
		chatSessionID: chatSessionID,
		viewerID:      viewerID,
		stdin:         stdin,
		cancel:        cancel,
		lastActivity:  time.Now(),
	}
	if _, loaded := claudeAIMirrors.LoadOrStore(key, mirror); loaded {
		cancel()
		cleanup()
		return nil
	}
	if err := cmd.Start(); err != nil {
		claudeAIMirrors.Delete(key)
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
				sess, _ := ev.Link["session"].(string)
				mirror.mu.Lock()
				switch name {
				case "attached":
					mirror.connected = true
					if sess != "" {
						mirror.claudeSessionID = sess
					}
					mirror.lastActivity = time.Now()
				case "session_created":
					if sess != "" {
						mirror.claudeSessionID = sess
					}
				case "closed", "helper_exit", "disabled":
					mirror.connected = false
				}
				mirror.mu.Unlock()
				if name == "attached" {
					log.Printf("[CLAUDE_MIRROR] event=attached chat=%s viewer=%s session=%s", chatSessionID, viewerID, sess)
				} else if name == "closed" || name == "helper_exit" || name == "disabled" {
					reason, _ := ev.Link["reason"].(string)
					log.Printf("[CLAUDE_MIRROR] event=closed chat=%s viewer=%s reason=%s", chatSessionID, viewerID, reason)
				}
			case "sdk_link_inbound":
				mirror.mu.Lock()
				mirror.lastActivity = time.Now()
				mirror.mu.Unlock()
				emitClaudeAIMirrorInbound(chatSessionID, viewerID, ev.Link)
			}
		}
		_ = cmd.Wait()
		cleanup()
		cancel()
		claudeAIMirrors.CompareAndDelete(key, mirror)
	}()
	return nil
}

func (m *claudeAIMirror) writeJSON(payload map[string]any) bool {
	line, err := json.Marshal(payload)
	if err != nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastActivity = time.Now()
	_, err = m.stdin.Write(append(line, '\n'))
	return err == nil
}

// StopClaudeAIMirror disconnects one paired teammate's mirror bridge immediately (e.g. toggle off or Pair revoked).
func StopClaudeAIMirror(chatSessionID, viewerID, reason string) {
	key := claudeAIMirrorKey(chatSessionID, viewerID)
	value, ok := claudeAIMirrors.LoadAndDelete(key)
	if !ok {
		return
	}
	mirror := value.(*claudeAIMirror)
	if reason == "" {
		reason = "mirror_stopped"
	}
	_ = mirror.writeJSON(map[string]any{"type": "close", "reason": reason})
	mirror.mu.Lock()
	mirror.connected = false
	_ = mirror.stdin.Close()
	mirror.mu.Unlock()
	mirror.cancel()
}

// StopAllClaudeAIMirrors disconnects every active mirror bridge on a chat (e.g. chat deleted).
func StopAllClaudeAIMirrors(chatSessionID, reason string) {
	prefix := strings.TrimSpace(chatSessionID) + "\x00"
	claudeAIMirrors.Range(func(k, _ any) bool {
		key, ok := k.(string)
		if ok && strings.HasPrefix(key, prefix) {
			viewerID := strings.TrimPrefix(key, prefix)
			StopClaudeAIMirror(chatSessionID, viewerID, reason)
		}
		return true
	})
}

// WriteClaudeAIMirrorMessage sends one user or assistant message to a specific teammate's mirror bridge.
func WriteClaudeAIMirrorMessage(chatSessionID, viewerID, role, text string) bool {
	value, ok := claudeAIMirrors.Load(claudeAIMirrorKey(chatSessionID, viewerID))
	if !ok {
		return false
	}
	return value.(*claudeAIMirror).writeJSON(map[string]any{"type": "write", "role": role, "text": text})
}

// FinishClaudeAIMirrorTurn marks one teammate's mirror idle after a local refusal notice so their
// Claude app does not remain in a running state.
func FinishClaudeAIMirrorTurn(chatSessionID, viewerID string) {
	value, ok := claudeAIMirrors.Load(claudeAIMirrorKey(chatSessionID, viewerID))
	if !ok {
		return
	}
	m := value.(*claudeAIMirror)
	m.writeJSON(map[string]any{"type": "result"})
	m.writeJSON(map[string]any{"type": "state", "state": "idle"})
}

// BroadcastClaudeAIMirrorMessage writes a message to every active mirror on chatSessionID except excludeViewerID.
func BroadcastClaudeAIMirrorMessage(chatSessionID, excludeViewerID, role, text string) int {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	prefix := strings.TrimSpace(chatSessionID) + "\x00"
	exclude := strings.TrimSpace(excludeViewerID)
	sent := 0
	claudeAIMirrors.Range(func(k, v any) bool {
		key, ok := k.(string)
		if !ok || !strings.HasPrefix(key, prefix) {
			return true
		}
		viewerID := strings.TrimPrefix(key, prefix)
		if exclude != "" && viewerID == exclude {
			return true
		}
		if v.(*claudeAIMirror).writeJSON(map[string]any{"type": "write", "role": role, "text": text}) {
			sent++
		}
		return true
	})
	return sent
}

// BroadcastClaudeAIMirrorState updates running/idle state on every active mirror for chatSessionID.
func BroadcastClaudeAIMirrorState(chatSessionID, state string) {
	prefix := strings.TrimSpace(chatSessionID) + "\x00"
	claudeAIMirrors.Range(func(k, v any) bool {
		key, ok := k.(string)
		if ok && strings.HasPrefix(key, prefix) {
			v.(*claudeAIMirror).writeJSON(map[string]any{"type": "state", "state": state})
		}
		return true
	})
}

// BroadcastClaudeAIMirrorResult flushes a turn completion to every active mirror for chatSessionID.
func BroadcastClaudeAIMirrorResult(chatSessionID string) {
	prefix := strings.TrimSpace(chatSessionID) + "\x00"
	claudeAIMirrors.Range(func(k, v any) bool {
		key, ok := k.(string)
		if ok && strings.HasPrefix(key, prefix) {
			v.(*claudeAIMirror).writeJSON(map[string]any{"type": "result"})
		}
		return true
	})
}

// ClaudeAIMirrorStatus reports live status for one teammate's mirror bridge on chatSessionID.
func ClaudeAIMirrorStatus(chatSessionID, viewerID string) (running, connected bool, claudeSessionID string) {
	value, ok := claudeAIMirrors.Load(claudeAIMirrorKey(chatSessionID, viewerID))
	if !ok {
		return false, false, ""
	}
	m := value.(*claudeAIMirror)
	m.mu.Lock()
	defer m.mu.Unlock()
	return true, m.connected, m.claudeSessionID
}

// HasActiveClaudeAIMirrors reports whether any teammate mirror is currently active on chatSessionID.
func HasActiveClaudeAIMirrors(chatSessionID string) bool {
	prefix := strings.TrimSpace(chatSessionID) + "\x00"
	found := false
	claudeAIMirrors.Range(func(k, _ any) bool {
		if key, ok := k.(string); ok && strings.HasPrefix(key, prefix) {
			found = true
			return false
		}
		return true
	})
	return found
}

// ActiveClaudeAIMirrorViewers returns the sorted user IDs currently mirroring chatSessionID.
func ActiveClaudeAIMirrorViewers(chatSessionID string) []string {
	prefix := strings.TrimSpace(chatSessionID) + "\x00"
	var viewers []string
	claudeAIMirrors.Range(func(k, _ any) bool {
		if key, ok := k.(string); ok && strings.HasPrefix(key, prefix) {
			viewers = append(viewers, strings.TrimPrefix(key, prefix))
		}
		return true
	})
	sort.Strings(viewers)
	return viewers
}

// StopIdleClaudeAIMirrors stops mirror bridges that have seen no activity for longer than maxIdle.
func StopIdleClaudeAIMirrors(maxIdle time.Duration) int {
	if maxIdle <= 0 {
		return 0
	}
	cutoff := time.Now().Add(-maxIdle)
	stopped := 0
	claudeAIMirrors.Range(func(k, v any) bool {
		m := v.(*claudeAIMirror)
		m.mu.Lock()
		idle := m.lastActivity.Before(cutoff)
		m.mu.Unlock()
		if idle {
			StopClaudeAIMirror(m.chatSessionID, m.viewerID, "idle_timeout")
			stopped++
		}
		return true
	})
	return stopped
}
