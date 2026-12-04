package cursorcli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/manishiitg/multi-llm-provider-go/interfaces"
)

// cursorSDKStderrLog writes the bridge's MCP, error and warning stderr lines to
// the log (at most 200 per bridge, each cut to 400 bytes). Tool-host start
// failures (Cursor's own sandbox, a helper that cannot spawn) appear only here.
type cursorSDKStderrLog struct {
	logger  interfaces.Logger
	owner   string
	mu      sync.Mutex
	partial []byte
	kept    int
}

func (w *cursorSDKStderrLog) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partial = append(w.partial, p...)
	for {
		i := bytes.IndexByte(w.partial, '\n')
		if i < 0 {
			break
		}
		w.line(string(w.partial[:i]))
		w.partial = w.partial[i+1:]
	}
	if len(w.partial) > 64*1024 {
		w.line(string(w.partial))
		w.partial = w.partial[:0]
	}
	return len(p), nil
}

func (w *cursorSDKStderrLog) line(line string) {
	line = strings.TrimSpace(line)
	lower := strings.ToLower(line)
	if w.kept >= 200 || !(strings.Contains(lower, "mcp") || strings.Contains(lower, "error") || strings.Contains(lower, "warn") || strings.Contains(lower, "sandbox") || strings.Contains(lower, "spawn")) {
		return
	}
	w.kept++
	if len(line) > 400 {
		line = line[:400]
	}
	w.logger.Infof("[CURSOR_SDK] stderr owner=%s %s", w.owner, line)
}

// cursorUserSandboxConfig reports whether the person's Cursor sandbox settings
// file exists; with it the SDK turns its own sandbox on unless told not to.
func cursorUserSandboxConfig() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(home, ".cursor", "sandbox.json"))
	return err == nil
}
