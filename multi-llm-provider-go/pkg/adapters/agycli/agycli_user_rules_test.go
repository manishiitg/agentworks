package agycli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// A chat's private agy home carries the person's global rules (their real ~/.gemini AGENTS.md and GEMINI.md), so
// agy follows them as it does in their terminal (T3 Code #39531); a missing file is simply absent.
func TestAgyPrivateHomeCarriesUserRules(t *testing.T) {
	person := t.TempDir()
	t.Setenv("HOME", person)
	t.Setenv("GEMINI_API_KEY", "")
	if err := os.MkdirAll(filepath.Join(person, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(person, ".gemini", "GEMINI.md"), []byte("Use tabs."), 0o600); err != nil {
		t.Fatal(err)
	}
	home, cleanup, err := agyIsolatedHomeIn(nil, t.TempDir(), agyLogin{}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if raw, err := os.ReadFile(filepath.Join(home, ".gemini", "GEMINI.md")); err != nil || string(raw) != "Use tabs." {
		t.Fatalf("GEMINI.md in the run = %q, %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini", "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatalf("an AGENTS.md the person does not have appeared: %v", err)
	}
}

func TestAgyPersonalHostLinksUserToolConfigsOnlyWhenUnconfined(t *testing.T) {
	person := t.TempDir()
	t.Setenv("HOME", person)
	t.Setenv("GEMINI_API_KEY", "")
	for _, rel := range []string{".ssh/config", ".kube/config", "custom-workspace/notes.txt", ".my-custom-cli/token"} {
		full := filepath.Join(person, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("ok-"+rel), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	personalOpts := &llmtypes.CallOptions{
		CLISecurity: &llmtypes.CLISecurityPolicy{
			Provider:             "agy-cli",
			Mode:                 llmtypes.CLISecurityModeCompatibility,
			ApprovedCapabilities: []string{llmtypes.PersonalHostCapability},
		},
	}
	personalHome, cleanupPersonal, err := agyIsolatedHomeForCall(nil, t.TempDir(), personalOpts)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupPersonal()
	for _, rel := range []string{".ssh/config", ".kube/config", "custom-workspace/notes.txt", ".my-custom-cli/token"} {
		if raw, err := os.ReadFile(filepath.Join(personalHome, rel)); err != nil || string(raw) != "ok-"+rel {
			t.Fatalf("personal host agy home missing %s: %q %v", rel, raw, err)
		}
	}

	serverOpts := &llmtypes.CallOptions{
		CLISecurity: &llmtypes.CLISecurityPolicy{
			Provider:       "agy-cli",
			Mode:           llmtypes.CLISecurityModeIsolated,
			PrivateHome:    t.TempDir(),
			LandlockRunner: "/usr/lib/agentworks/landlock-run",
		},
	}
	serverHome, cleanupServer, err := agyIsolatedHomeForCall(nil, t.TempDir(), serverOpts)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupServer()
	if _, err := os.Lstat(filepath.Join(serverHome, ".ssh")); !os.IsNotExist(err) {
		t.Fatalf("confined server agy home linked host .ssh: %v", err)
	}
}

// Every agy launch turns its self-update off with the value agy's docs name ("true"), replacing any other value,
// for runs with and without an account of their own (T3 Code #42545).
func TestAgyLaunchDisablesAutoUpdate(t *testing.T) {
	for name, opts := range map[string]*llmtypes.CallOptions{"server": {}, "account": {}} {
		if name == "account" {
			llmtypes.WithProviderAccountEnvironment(map[string]string{"HOME": t.TempDir()})(opts)
		}
		env := strings.Join(agyAccountEnv([]string{"PATH=/bin", "AGY_CLI_DISABLE_AUTO_UPDATE=1"}, opts), "\n")
		if !strings.Contains(env, "AGY_CLI_DISABLE_AUTO_UPDATE=true") || strings.Contains(env, "AGY_CLI_DISABLE_AUTO_UPDATE=1") {
			t.Fatalf("%s env = %s", name, env)
		}
	}
}
