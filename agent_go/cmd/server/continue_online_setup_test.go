package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/brainrepo"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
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
func TestMoveInstallsSetup(t *testing.T) {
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

	if gaps := setupFileGaps(context.Background(), busy, plan.Setup); len(gaps) != 1 || !strings.Contains(gaps[0], "PROJECT_INSTRUCTIONS.md") {
		t.Fatalf("gaps before the agent wrote its instructions = %v", gaps)
	}
	busy["PROJECT_INSTRUCTIONS.md"] = "Ship small PRs.\n"
	if gaps := setupFileGaps(context.Background(), busy, plan.Setup); len(gaps) != 0 {
		t.Fatalf("gaps = %v, want none", gaps)
	}
}

// A Knowledge Base counts as linked only when the online agent can read it. One that is attached but unreadable, and
// one the server refuses, are named with the reason.
func TestMoveLinksKnowledgeBasesItCanRead(t *testing.T) {
	online := map[string]bool{"org/company": false} // repo -> readable
	calls := brainCalls{
		list: func() ([]brainRepoUIItem, error) {
			items := []brainRepoUIItem{}
			for repo, pull := range online {
				items = append(items, brainRepoUIItem{Repo: repo, Access: brainrepo.AccessResult{Repo: repo, Pull: pull, Reason: "no_github_token"}})
			}
			return items, nil
		},
		add: func(repo string) error {
			if repo == "org/private" {
				return errors.New("no access")
			}
			online[repo] = true
			return nil
		},
	}
	wanted := movingBrainRepos([]effectiveBrainRepo{
		{Repo: "org/handbook", Sources: []string{brainSourceProject}},
		{Repo: "org/private", Sources: []string{brainSourceTeam}},
		{Repo: "org/company", Sources: []string{brainSourceOrganization}},
	})
	linked, missing, company := linkBrainRepos(wanted, calls)
	if !slices.Equal(linked, []string{"org/handbook"}) || len(missing) != 1 || !strings.Contains(missing[0], "org/private") || len(company) != 1 || !strings.Contains(company[0], "connect GitHub") {
		t.Fatalf("linked=%v missing=%v company=%v", linked, missing, company)
	}
}

// Of the person's own skills only the ones this chat used go along: chosen, called by name, or read as a file.
func TestMoveTakesUsedPersonalSkills(t *testing.T) {
	call := func(name, args string) llmtypes.MessageContent {
		return llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeAI, Parts: []llmtypes.ContentPart{llmtypes.ToolCall{FunctionCall: &llmtypes.FunctionCall{Name: name, Arguments: args}}}}
	}
	personal := []claudePluginSkill{
		{Name: "chosen", Path: "/h/chosen/SKILL.md"}, {Name: "kit:called", Plugin: "kit", Path: "/h/called/SKILL.md"},
		{Name: "opened", Path: "/h/opened/SKILL.md"}, {Name: "unused", Path: "/h/unused/SKILL.md"},
	}
	history := []llmtypes.MessageContent{call("Skill", `{"skill":"kit:called"}`), call("Read", `{"file_path":"/h/opened/SKILL.md"}`)}
	got := []string{}
	for _, skill := range usedPersonalSkills(history, []string{"chosen"}, personal) {
		got = append(got, skill.Name)
	}
	if !slices.Equal(got, []string{"chosen", "kit:called", "opened"}) {
		t.Fatalf("used skills = %v", got)
	}
}
