package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// A project linked to a folder on the person's computer must be told that
// folder, not the default workspace folder: agents saved files to the wrong
// place and their image links showed "Image not found".
func TestWorkProjectFolderUsesLinkedFolder(t *testing.T) {
	base := t.TempDir()
	docs := filepath.Join(base, "docs")
	project := filepath.Join(base, "project")
	state := filepath.Join(base, "state")
	for _, dir := range []string{filepath.Join(docs, "Crew", "linked"), filepath.Join(docs, "Crew", "plain"), filepath.Join(project, ".agentworks"), filepath.Join(state, "ownership")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	docs, _ = filepath.EvalSymlinks(docs)
	project, _ = filepath.EvalSymlinks(project)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	raw, _ := json.Marshal(map[string]any{"projects": map[string]crewroot.Record{
		"work/linked": {Product: "work", Folder: "linked", Owner: "owner", ID: "id-linked", LocalRoot: project},
		"work/plain":  {Product: "work", Folder: "plain", Owner: "owner", ID: "id-plain"},
	}})
	if err := os.WriteFile(filepath.Join(state, "ownership", "projects.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if got := workProjectFolder(docs, "Crew/linked"); got != project {
		t.Fatalf("linked project: got %q, want %q", got, project)
	}
	if got, want := workProjectFolder(docs, "Crew/plain"), filepath.Join(docs, "Crew", "plain"); got != want {
		t.Fatalf("unlinked project: got %q, want %q", got, want)
	}
}
