package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func runClaudeReadMediaGuardHook(t *testing.T, payload any) string {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	path, err := claudeWriteReadMediaGuardHook()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(context.Background(), "node", path)
	cmd.Stdin = strings.NewReader(string(raw))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("hook exited with error: %v", err)
	}
	return string(out)
}

func TestClaudeReadMediaGuardHookBlocksUnreadablePDFAndEmptyMedia(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	validPDF := filepath.Join(dir, "ok.pdf")
	encryptedPDF := filepath.Join(dir, "locked.pdf")
	largeEncryptedPDF := filepath.Join(dir, "large-locked.pdf")
	emptyPDF := filepath.Join(dir, "empty.pdf")
	malformedPDF := filepath.Join(dir, "bad.pdf")
	emptyPNG := filepath.Join(dir, "empty.png")
	nonEmptyPNG := filepath.Join(dir, "ok.png")
	missingPDF := filepath.Join(dir, "missing.pdf")

	for path, data := range map[string][]byte{
		validPDF:          []byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\n%%EOF\n"),
		encryptedPDF:      []byte("%PDF-1.3\n1 0 obj << /Filter /Standard >> endobj\ntrailer << /Encrypt 5 0 R >>\n%%EOF\n"),
		largeEncryptedPDF: append(append([]byte("%PDF-1.7\n"), []byte(strings.Repeat("a", 300*1024))...), []byte("\ntrailer << /Encrypt << /V 4 >> >>\n%%EOF\n")...),
		emptyPDF:          {},
		malformedPDF:      []byte("<html>not a pdf</html>"),
		emptyPNG:          {},
		nonEmptyPNG:       {0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'},
	} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		name, tool, filePath, cwd, wantReason string
		wantDeny                              bool
	}{
		{"valid pdf", "Read", validPDF, "", "", false},
		{"encrypted pdf", "Read", encryptedPDF, "", "password-protected", true},
		{"large encrypted pdf", "Read", largeEncryptedPDF, "", "password-protected", true},
		{"relative encrypted pdf", "Read", "locked.pdf", dir, "password-protected", true},
		{"empty pdf", "Read", emptyPDF, "", "empty or malformed PDF", true},
		{"malformed pdf", "Read", malformedPDF, "", "empty or malformed PDF", true},
		{"empty png", "Read", emptyPNG, "", "empty (0-byte) media", true},
		{"non-empty png", "Read", nonEmptyPNG, "", "", false},
		{"missing pdf", "Read", missingPDF, "", "", false},
		{"non-Read tool ignored", "Bash", encryptedPDF, "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := map[string]any{
				"tool_name":  tc.tool,
				"tool_input": map[string]any{"file_path": tc.filePath},
			}
			if tc.cwd != "" {
				payload["cwd"] = tc.cwd
			}
			out := runClaudeReadMediaGuardHook(t, payload)
			if !tc.wantDeny {
				if out != "" {
					t.Fatalf("unexpected refusal: %s", out)
				}
				return
			}
			var decision struct {
				Hook struct {
					Event    string `json:"hookEventName"`
					Decision string `json:"permissionDecision"`
					Reason   string `json:"permissionDecisionReason"`
				} `json:"hookSpecificOutput"`
			}
			if err := json.Unmarshal([]byte(out), &decision); err != nil {
				t.Fatalf("output %q is not valid JSON: %v", out, err)
			}
			if decision.Hook.Event != "PreToolUse" || decision.Hook.Decision != "deny" {
				t.Fatalf("decision=%+v, want PreToolUse deny", decision.Hook)
			}
			if !strings.Contains(decision.Hook.Reason, tc.wantReason) {
				t.Fatalf("reason=%q, want substring %q", decision.Hook.Reason, tc.wantReason)
			}
		})
	}
}

func TestClaudeAddReadMediaGuardHookPreservesHooksAndIsInstalledInLaunchSettings(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	settings := claudeLoadSettingsMap(`{"model":"x","hooks":{"PreToolUse":[{"matcher":"Mine","hooks":[{"type":"command","command":"true"}]}]}}`)
	added, err := claudeAddReadMediaGuardHook(settings)
	if err != nil || !added {
		t.Fatalf("first add: added=%v err=%v", added, err)
	}
	// Idempotent: second call must not append a duplicate entry.
	added, err = claudeAddReadMediaGuardHook(settings)
	if err != nil || added {
		t.Fatalf("second add: added=%v err=%v, want false, nil", added, err)
	}
	raw, _ := json.Marshal(settings)
	if !strings.Contains(string(raw), `"matcher":"Mine"`) || !strings.Contains(string(raw), `"matcher":"Read"`) || !strings.Contains(string(raw), "read-media-guard-") {
		t.Fatalf("unexpected settings: %s", raw)
	}

	// Verify buildClaudeArgs installs read-media-guard even without a bridge.
	adapter := NewClaudeCodeInteractiveAdapter("claude-sonnet-4-6", &MockLogger{})
	args, files, err := adapter.buildClaudeArgs(&llmtypes.CallOptions{}, "", "7aa21987-0003-4d71-b887-ad73e29d2faf", "p")
	if err != nil {
		t.Fatal(err)
	}
	defer removeFiles(files)
	found := ""
	for i, a := range args {
		if a == "--settings" && i+1 < len(args) {
			b, err := os.ReadFile(args[i+1])
			if err != nil {
				t.Fatal(err)
			}
			found = string(b)
		}
	}
	if !strings.Contains(found, "read-media-guard-") {
		t.Fatalf("launch settings lack read-media-guard hook: %s", found)
	}
}
