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

// Online Agents v1 §8: the agent's setup is installed in the space at its real paths, not copied under from-mac/setup.
// Instructions and memory that already exist get a "From <agent>" section; a different skill with the same name keeps
// the online one. Moving again changes nothing.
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
	write("skills/release/SKILL.md", "release steps\n")
	write("skills/notes/SKILL.md", "notes v2\n")
	plan := &continueOnlinePlan{Chat: "Release helper", Skipped: []string{}}
	continueOnlineCollectFiles(plan, crewroot.Roots{Files: files})
	for _, f := range plan.Setup {
		if strings.HasPrefix(f.To, "from-mac/") {
			t.Fatalf("setup %s still goes to %s", f.Path, f.To)
		}
	}

	empty := memorySpace{}
	installed, kept, err := installSetupInSpace(context.Background(), empty, plan.Chat, plan.Setup)
	if err != nil || len(installed) != 4 || len(kept) != 0 || empty["skills/release/SKILL.md"] != "release steps\n" || empty["MEMORY.md"] != "Release day is Friday.\n" {
		t.Fatalf("empty space: installed=%v kept=%v err=%v space=%v", installed, kept, err, empty)
	}

	busy := memorySpace{"MEMORY.md": "Online notes.\n", "skills/notes/SKILL.md": "notes v1\n", "PROJECT_INSTRUCTIONS.md": "Ship small PRs.\n"}
	_, kept, err = installSetupInSpace(context.Background(), busy, plan.Chat, plan.Setup)
	if err != nil || !slices.Equal(kept, []string{"skills/notes/SKILL.md"}) || busy["skills/notes/SKILL.md"] != "notes v1\n" {
		t.Fatalf("busy space: kept=%v err=%v", kept, err)
	}
	if !strings.HasPrefix(busy["MEMORY.md"], "Online notes.\n") || !strings.Contains(busy["MEMORY.md"], "## From Release helper\n\nRelease day is Friday.") || busy["PROJECT_INSTRUCTIONS.md"] != "Ship small PRs.\n" {
		t.Fatalf("busy space memory=%q instructions=%q", busy["MEMORY.md"], busy["PROJECT_INSTRUCTIONS.md"])
	}
	before := busy["MEMORY.md"]
	if installed, _, _ := installSetupInSpace(context.Background(), busy, plan.Chat, plan.Setup); len(installed) != 0 || busy["MEMORY.md"] != before {
		t.Fatalf("second move installed %v, memory changed=%t", installed, busy["MEMORY.md"] != before)
	}

	added := []string{}
	got := addSpaceBrainRepos([]string{"org/handbook", "org/runbooks"}, func(repo string) error { added = append(added, repo); return nil })
	if !slices.Equal(got, []string{"org/handbook", "org/runbooks"}) || len(added) != 2 {
		t.Fatalf("brain repos added = %v", got)
	}
}
