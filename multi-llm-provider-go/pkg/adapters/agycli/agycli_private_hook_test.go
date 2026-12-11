package agycli

import (
	"encoding/json"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"os"
	"path/filepath"
	"testing"
)

// PLAT-856-145: the same native tool gate must live in the isolated home,
// never overwrite an existing project's hooks or instructions.
func TestPrivateRuntimeHookPreservesProjectConfiguration(t *testing.T) {
	project, home, runtimeDir := t.TempDir(), t.TempDir(), t.TempDir()
	original := []byte(`{"person-hook":{"PreToolUse":[]}}`)
	os.MkdirAll(filepath.Join(project, ".agents"), 0700)
	path := filepath.Join(project, ".agents", "hooks.json")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	release, err := agyHoldToolModeHookForCall(project, home, "mcp_only", &llmtypes.CallOptions{CLIRuntimeDir: runtimeDir})
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(home, ".gemini", "config", "hooks.json")
	raw, err := os.ReadFile(private)
	if err != nil {
		t.Fatal(err)
	}
	var hooks map[string]interface{}
	if json.Unmarshal(raw, &hooks) != nil || !agyIsManagedToolHook(hooks[agyToolModeHookName]) {
		t.Fatal("private runtime has no native gate")
	}
	release()
	if _, err := os.Stat(private); !os.IsNotExist(err) {
		t.Fatal("private hook not released")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(original) {
		t.Fatal("project hook changed", err)
	}
}

// Managed projects (no CLIRuntimeDir) must also install the PreToolUse gate in
// the session's isolated HOME instead of workingDir/.agents/hooks.json so
// per-turn workspace cleanup cannot delete hooks out from under warm agy acp
// processes.
func TestManagedProjectHookUsesPrivateHomeWithoutTouchingWorkspace(t *testing.T) {
	project, home := t.TempDir(), t.TempDir()
	release, err := agyHoldToolModeHookForCall(project, home, "full", &llmtypes.CallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(home, ".gemini", "config", "hooks.json")
	raw, err := os.ReadFile(private)
	if err != nil {
		t.Fatalf("expected hook in private home: %v", err)
	}
	var hooks map[string]interface{}
	if json.Unmarshal(raw, &hooks) != nil || !agyIsManagedToolHook(hooks[agyToolModeHookName]) {
		t.Fatal("private home missing managed agy hook")
	}
	if _, err := os.Stat(filepath.Join(project, ".agents", "hooks.json")); !os.IsNotExist(err) {
		t.Fatalf("workspace .agents/hooks.json should not be created when privateHome is set (err=%v)", err)
	}
	release()
	if _, err := os.Stat(private); !os.IsNotExist(err) {
		t.Fatal("private hook not removed on release")
	}
}
