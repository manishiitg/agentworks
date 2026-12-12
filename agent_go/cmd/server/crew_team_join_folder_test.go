package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Two Teams named alike once shared one default folder: the second join was refused after the server recorded the
// member's Mac, so their agents never reached that Team (#2809).
func TestCrewTeamDefaultJoinFolderSkipsAnotherTeamsCrew(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	first, err := crewTeamDefaultJoinFolder("ai-work")
	if err != nil || first != filepath.Join(home, "AgentWorks", "ai-work") {
		t.Fatalf("first folder = %q, %v", first, err)
	}
	if err = os.MkdirAll(filepath.Join(first, ".agentworks"), 0o700); err != nil {
		t.Fatal(err)
	}
	second, err := crewTeamDefaultJoinFolder("ai-work")
	if err != nil || second != filepath.Join(home, "AgentWorks", "ai-work (2)") {
		t.Fatalf("second folder = %q, %v", second, err)
	}
}

// #5525: Team skills sync into .agentworks/skills/, not <folder>/skills/, so a project folder with its own skills/
// directory must still be linkable while real clashes with the Team's shared folders are refused.
func TestCrewTeamJoinFolderOKAllowsOwnSkillsDir(t *testing.T) {
	folder := t.TempDir()
	if err := os.MkdirAll(filepath.Join(folder, "skills", "local"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "skills", "local", "SKILL.md"), []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}
	shared := &crewTeamFolder{ID: "folder-1", Folders: []string{"team"}}
	if got, err := crewTeamJoinFolderOK(folder, shared); err != nil || got != folder {
		t.Fatalf("folder with own skills/ refused: got=%q err=%v", got, err)
	}
	if err := os.MkdirAll(filepath.Join(folder, "team"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "team", "note.md"), []byte("clash"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := crewTeamJoinFolderOK(folder, shared); err == nil || !strings.Contains(err.Error(), "team/") {
		t.Fatalf("expected team/ clash error, got %v", err)
	}
}

// #7310: StartPage sends new_folder=true with first_message and no name; the server derives the name first
// so ~/AgentWorks/<name> is created with the exact project name (and skipped on online servers or existing folders).
func TestResolveNewProjectFolderSpecNamesFromFirstMessage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	spec, err := resolveNewProjectFolderSpec(crewSpec{}, "Fix checkout latency on mobile", true, true)
	if err != nil {
		t.Fatalf("resolveNewProjectFolderSpec failed: %v", err)
	}
	wantName := startProjectName("", "", "Fix checkout latency on mobile")
	wantFolder := filepath.Join(home, "AgentWorks", wantName)
	if spec.Name != wantName {
		t.Fatalf("spec.Name = %q, want %q", spec.Name, wantName)
	}
	if spec.RootPath != wantFolder {
		t.Fatalf("spec.RootPath = %q, want %q", spec.RootPath, wantFolder)
	}
	if info, statErr := os.Stat(wantFolder); statErr != nil || !info.IsDir() {
		t.Fatalf("expected new folder %q to exist on disk: %v", wantFolder, statErr)
	}

	// Online server (!localMode) must not create a local folder.
	onlineSpec, err := resolveNewProjectFolderSpec(crewSpec{}, "Online task", true, false)
	if err != nil || onlineSpec.RootPath != "" {
		t.Fatalf("online spec created folder unexpectedly: %+v %v", onlineSpec, err)
	}

	// Existing root_path must be kept untouched.
	existing := filepath.Join(home, "existing-repo")
	keptSpec, err := resolveNewProjectFolderSpec(crewSpec{RootPath: existing}, "Ignored", true, true)
	if err != nil || keptSpec.RootPath != existing {
		t.Fatalf("existing root_path altered: %+v %v", keptSpec, err)
	}
}
