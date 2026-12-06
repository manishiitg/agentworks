package claudecode

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Claude Code's native Read tool ingests PDFs (as Anthropic document blocks)
// and images into the conversation history. Reading a password-protected
// (/Encrypt), empty, or malformed PDF — or a 0-byte media file — triggers
// Anthropic 400 invalid_request_error and can poison every subsequent turn in
// the session (#6046). This PreToolUse hook (matcher Read) denies those reads
// before Claude attaches the raw bytes and points the model to safe inspection
// or python3 text extraction instead.

const claudeReadMediaGuardMatcher = "Read"

const claudeReadMediaGuardScript = `const fs = require('fs');
const path = require('path');
let payload = {};
try { payload = JSON.parse(fs.readFileSync(0, 'utf8') || '{}'); } catch (_) {}
const name = payload && typeof payload.tool_name === 'string' ? payload.tool_name : '';
if (name !== 'Read') process.exit(0);
const input = payload.tool_input && typeof payload.tool_input === 'object' ? payload.tool_input : {};
let rawPath = '';
for (const key of ['file_path', 'path', 'Path', 'AbsolutePath']) {
  if (typeof input[key] === 'string' && input[key].trim()) {
    rawPath = input[key].trim();
    break;
  }
}
if (!rawPath) process.exit(0);
const baseDir = typeof payload.cwd === 'string' && payload.cwd.trim() ? payload.cwd.trim() : process.cwd();
const resolved = path.isAbsolute(rawPath) ? rawPath : path.resolve(baseDir, rawPath);
const ext = path.extname(resolved).toLowerCase();
const mediaExts = new Set(['.png', '.jpg', '.jpeg', '.webp', '.gif', '.bmp', '.tif', '.tiff', '.heic', '.mp3', '.wav', '.aac', '.ogg', '.flac', '.m4a', '.mp4', '.mov', '.webm', '.mkv']);
const deny = (reason) => {
  process.stdout.write(JSON.stringify({hookSpecificOutput:{hookEventName:'PreToolUse',permissionDecision:'deny',permissionDecisionReason:reason}}) + '\n');
  process.exit(0);
};
try {
  const st = fs.statSync(resolved);
  if (!st.isFile()) process.exit(0);
  if (ext === '.pdf') {
    if (st.size === 0) {
      deny('Cannot Read an empty or malformed PDF (missing %PDF- header): Anthropic rejects it with 400 invalid_request_error and can poison this chat. Inspect the file with a shell command or python3 instead.');
    }
    const fd = fs.openSync(resolved, 'r');
    try {
      const headLen = Math.min(st.size, 65536);
      const head = Buffer.alloc(headLen);
      const headRead = fs.readSync(fd, head, 0, headLen, 0);
      const headSlice = head.subarray(0, headRead);
      if (headSlice.subarray(0, 1024).indexOf(Buffer.from('%PDF-')) === -1) {
        deny('Cannot Read an empty or malformed PDF (missing %PDF- header): Anthropic rejects it with 400 invalid_request_error and can poison this chat. Inspect the file with a shell command or python3 instead.');
      }
      const encryptRe = /\/Encrypt\s+(?:\d+\s+\d+\s+R|<<)/;
      if (encryptRe.test(headSlice.toString('latin1'))) {
        deny('Cannot Read a password-protected (encrypted) PDF: Anthropic rejects encrypted PDFs with 400 invalid_request_error and can poison this chat. Extract its text using python3 (pypdf/pymupdf) with the PDF password instead.');
      }
      if (st.size > headRead) {
        const tailStart = Math.max(headRead, st.size - 262144);
        const tailLen = st.size - tailStart;
        const tail = Buffer.alloc(tailLen);
        const tailRead = fs.readSync(fd, tail, 0, tailLen, tailStart);
        if (encryptRe.test(tail.subarray(0, tailRead).toString('latin1'))) {
          deny('Cannot Read a password-protected (encrypted) PDF: Anthropic rejects encrypted PDFs with 400 invalid_request_error and can poison this chat. Extract its text using python3 (pypdf/pymupdf) with the PDF password instead.');
        }
      }
    } finally {
      fs.closeSync(fd);
    }
  } else if (mediaExts.has(ext) && st.size === 0) {
    deny('Cannot Read an empty (0-byte) media file: Anthropic rejects empty media with 400 invalid_request_error and can poison this chat. Check or regenerate the file first.');
  }
} catch (_) {}
`

// claudeWriteReadMediaGuardHook publishes the content-addressed Read guard
// script in claudeHookDir and returns its path.
func claudeWriteReadMediaGuardHook() (string, error) {
	digest := sha256.Sum256([]byte(claudeReadMediaGuardScript))
	dir, err := claudeHookDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("read-media-guard-%x.js", digest[:8]))
	tmp, err := os.CreateTemp(dir, ".read-media-guard-*")
	if err != nil {
		return "", fmt.Errorf("create claude read media guard hook: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(claudeReadMediaGuardScript); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write claude read media guard hook: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close claude read media guard hook: %w", err)
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return "", fmt.Errorf("share claude read media guard hook: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", fmt.Errorf("publish claude read media guard hook: %w", err)
	}
	return path, nil
}

// claudeAddReadMediaGuardHook appends the Read PreToolUse guard to settings,
// keeping every hook the person or caller already configured. Best-effort when
// node is missing: the hook prevents session-poisoning reads and must never
// block a launch on its own.
func claudeAddReadMediaGuardHook(settings map[string]any) (bool, error) {
	if _, err := exec.LookPath("node"); err != nil {
		return false, nil
	}
	hookPath, err := claudeWriteReadMediaGuardHook()
	if err != nil {
		return false, nil
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		if settings["hooks"] != nil {
			return false, fmt.Errorf("claude settings hooks is not an object")
		}
		hooks = map[string]any{}
	}
	var pre []any
	if existing, ok := hooks["PreToolUse"]; ok {
		pre, ok = existing.([]any)
		if !ok {
			return false, fmt.Errorf("claude settings hooks.PreToolUse is not an array")
		}
		if raw, err := json.Marshal(pre); err == nil && strings.Contains(string(raw), "read-media-guard-") {
			return false, nil
		}
	}
	hooks["PreToolUse"] = append(pre, map[string]any{
		"matcher": claudeReadMediaGuardMatcher,
		"hooks": []any{map[string]any{
			"type":    "command",
			"command": "node '" + strings.ReplaceAll(hookPath, "'", "'\\''") + "'",
			"timeout": 5,
		}},
	})
	settings["hooks"] = hooks
	return true, nil
}
