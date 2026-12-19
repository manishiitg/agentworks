package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Secret rule (spec §8: secrets are never copied): a file git ignores (a .env) and key files the chat wrote outside
// any Git folder never go into a GitHub repository.
func TestMoveNeverSendsKeyFilesToGitHub(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	root := t.TempDir()
	git := onlineGitFixture(t, root)
	outside := t.TempDir()
	write := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, ".gitignore"))
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("secrets.txt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", ".gitignore")
	git("commit", "-q", "-m", "ignore")
	ignored := filepath.Join(root, "secrets.txt")
	keys := []string{filepath.Join(outside, ".aws", "credentials"), filepath.Join(outside, "id_ed25519"), filepath.Join(outside, "server.pem"), filepath.Join(outside, ".env.local")}
	notes := filepath.Join(outside, "notes.md")
	for _, p := range append([]string{ignored, notes}, keys...) {
		write(p)
	}
	plan := &continueOnlinePlan{Chat: "Fix", Skipped: []string{}, history: chatWrote(append([]string{ignored, notes}, keys...)...)}
	continueOnlineCollectFiles(plan, crewroot.Roots{Files: t.TempDir()})
	if len(plan.loose) != 1 || plan.loose[0] != notes {
		t.Fatalf("loose files = %v, want only notes.md", plan.loose)
	}
	for _, r := range plan.Repos {
		for _, f := range r.Files {
			if strings.Contains(f.Path, "secrets.txt") {
				t.Fatalf("git-ignored file is on the pushed branch: %+v", r.Files)
			}
		}
	}
}

// A dev-box move keeps the dev box project's own setup: the Mac's files go under from-mac/ as before, and no GitHub
// repository is needed (Online Agents v1 §8 is for online projects).
func TestDevBoxMoveKeepsFromMacCopies(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	files := t.TempDir()
	if err := os.WriteFile(filepath.Join(files, "MEMORY.md"), []byte("m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loose := filepath.Join(t.TempDir(), "report.csv")
	if err := os.WriteFile(loose, []byte("a,b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := &continueOnlinePlan{Chat: "Fix", Machine: true, Skipped: []string{}, history: chatWrote(loose)}
	continueOnlineCollectFiles(plan, crewroot.Roots{Files: files})
	if len(plan.Setup) != 1 || plan.Setup[0].To != "from-mac/setup/MEMORY.md" {
		t.Fatalf("dev box setup = %+v, want from-mac/setup/MEMORY.md", plan.Setup)
	}
	if len(plan.loose) != 0 || len(plan.Files) != 1 || plan.needsNewRepo() {
		t.Fatalf("dev box loose=%v files=%d needsRepo=%t, want the file copied and no new repository", plan.loose, len(plan.Files), plan.needsNewRepo())
	}
}

type refusingSpace struct {
	memorySpace
	refuse string
}

func (s refusingSpace) write(ctx context.Context, path, content string) error {
	if path == s.refuse {
		return errors.New("Users cannot change the project's skills")
	}
	return s.memorySpace.write(ctx, path, content)
}

// A skill the online project refuses is reported; the move still installs the agent's memory.
func TestSetupInstallContinuesPastRefusedFile(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	files := t.TempDir()
	for name, body := range map[string]string{"skills/release/SKILL.md": "release steps\n", "MEMORY.md": "Release day is Friday.\n"} {
		path := filepath.Join(files, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	plan := &continueOnlinePlan{Chat: "Release helper", Skipped: []string{}}
	continueOnlineCollectFiles(plan, crewroot.Roots{Files: files})
	space := refusingSpace{memorySpace: memorySpace{}, refuse: "skills/release/SKILL.md"}
	installed, _, err := installSetupInSpace(context.Background(), space, plan.Chat, plan.Setup)
	if err == nil || space.memorySpace["MEMORY.md"] != "Release day is Friday.\n" || len(installed) != 1 {
		t.Fatalf("installed=%v err=%v space=%v, want MEMORY.md installed and the refusal reported", installed, err, space.memorySpace)
	}
}
