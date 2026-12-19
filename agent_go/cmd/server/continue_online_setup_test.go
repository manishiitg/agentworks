package server

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

type memorySpace map[string]string

func (m memorySpace) read(_ context.Context, path string) (string, bool, error) {
	content, ok := m[path]
	return content, ok, nil
}

func (m memorySpace) write(_ context.Context, path, content string) error {
	m[path] = content
	return nil
}

// Online Agents v1 §8: memory and whole skills are installed in the space; instructions go as copies to read, and the
// online agent writes its own version. Memory that already exists gets a "From <agent>" section; a different skill with
// the same name keeps the online one, unmixed. Moving again changes nothing.
func TestMoveInstallsSetupAndBrainRepos(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	files := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(files, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("PROJECT_INSTRUCTIONS.md", "Ship small PRs.\n")
	write("MEMORY.md", "Release day is Friday.\n")
	write("AGENTS.md", "Restart the Mac app after a merge.\n")
	write("skills/release/SKILL.md", "release steps\n")
	write("skills/release/scripts/ship.sh", "echo ship\n")
	write("skills/release/.env", "KEY=1\n")
	write("skills/notes/SKILL.md", "notes v2\n")
	write("skills/notes/extra.md", "extra\n")
	plan := &continueOnlinePlan{Chat: "Release helper", Skipped: []string{}}
	continueOnlineCollectFiles(plan, crewroot.Roots{Files: files})
	copies, install := splitOnlineSetup(plan.Setup)
	paths := []string{}
	for _, f := range copies {
		paths = append(paths, f.To)
	}
	if !slices.Equal(paths, []string{"from-mac/setup/release-helper/PROJECT_INSTRUCTIONS.mac.md", "from-mac/setup/release-helper/AGENTS.mac.md"}) {
		t.Fatalf("instruction copies = %v", paths)
	}
	if len(plan.Skipped) != 1 || !strings.Contains(plan.Skipped[0], "1 file of skill release") {
		t.Fatalf("skipped = %v, want the skill's .env named", plan.Skipped)
	}
	first := continueOnlineFirstMessage(plan, nil, append(paths, "skills/release/SKILL.md"), nil)
	if !strings.Contains(first, "write the online version into PROJECT_INSTRUCTIONS.md") || strings.Contains(first, "Files copied into this project") {
		t.Fatalf("first message = %s", first)
	}

	empty := memorySpace{}
	installed, kept, err := installSetupInSpace(context.Background(), empty, plan.Chat, install)
	if err != nil || len(installed) != 5 || len(kept) != 0 || empty["skills/release/scripts/ship.sh"] != "echo ship\n" || empty["skills/release/SKILL.md"] != "release steps\n" || empty["MEMORY.md"] != "Release day is Friday.\n" {
		t.Fatalf("empty space: installed=%v kept=%v err=%v space=%v", installed, kept, err, empty)
	}

	busy := memorySpace{"MEMORY.md": "Online notes.\n", "skills/notes/SKILL.md": "notes v1\n"}
	_, kept, err = installSetupInSpace(context.Background(), busy, plan.Chat, install)
	if err != nil || !slices.Equal(kept, []string{"skills/notes"}) || busy["skills/notes/extra.md"] != "" || busy["skills/notes/SKILL.md"] != "notes v1\n" {
		t.Fatalf("busy space: kept=%v err=%v", kept, err)
	}
	if !strings.HasPrefix(busy["MEMORY.md"], "Online notes.\n") || !strings.Contains(busy["MEMORY.md"], "## From Release helper\n\nRelease day is Friday.") {
		t.Fatalf("busy space memory=%q", busy["MEMORY.md"])
	}
	before := busy["MEMORY.md"]
	if installed, _, _ := installSetupInSpace(context.Background(), busy, plan.Chat, install); len(installed) != 0 || busy["MEMORY.md"] != before {
		t.Fatalf("second move installed %v, memory changed=%t", installed, busy["MEMORY.md"] != before)
	}

	added := []string{}
	got := addSpaceBrainRepos([]string{"org/handbook", "org/runbooks"}, func(repo string) error { added = append(added, repo); return nil })
	if !slices.Equal(got, []string{"org/handbook", "org/runbooks"}) || len(added) != 2 {
		t.Fatalf("brain repos added = %v", got)
	}
}
