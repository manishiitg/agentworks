package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func setupFakeDeleteHome(t *testing.T, trashSupported bool) string {
	t.Helper()
	home := t.TempDir()
	origHome := localDeleteHomeDir
	origTrash := localDeleteSupportsTrash
	localDeleteHomeDir = func() (string, error) { return home, nil }
	localDeleteSupportsTrash = func() bool { return trashSupported }
	t.Cleanup(func() {
		localDeleteHomeDir = origHome
		localDeleteSupportsTrash = origTrash
	})
	return home
}

func TestLocalCrewFolderDeleteGuard(t *testing.T) {
	home := setupFakeDeleteHome(t, true)

	desktop := filepath.Join(home, "Desktop")
	agentWorks := filepath.Join(home, "AgentWorks")
	projectA := filepath.Join(agentWorks, "Q3-Launch")
	projectB := filepath.Join(home, "code", "billing-api")
	for _, dir := range []string{desktop, projectA, projectB} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	linkPath := filepath.Join(home, "link-project")
	if err := os.Symlink(projectA, linkPath); err != nil {
		t.Fatal(err)
	}

	for _, blocked := range []string{string(filepath.Separator), home, desktop, agentWorks, linkPath} {
		isBlocked, reason := localCrewFolderDeleteGuard(blocked)
		if !isBlocked || reason == "" {
			t.Fatalf("expected %q to be blocked, got blocked=%t reason=%q", blocked, isBlocked, reason)
		}
	}

	for _, allowed := range []string{projectA, projectB} {
		isBlocked, reason := localCrewFolderDeleteGuard(allowed)
		if isBlocked {
			t.Fatalf("expected %q to be allowed, got blocked reason=%q", allowed, reason)
		}
	}
}

func TestDeleteLocalCrewFolderMovesToTrashOnMac(t *testing.T) {
	home := setupFakeDeleteHome(t, true)

	// Pre-populate an existing Trash entry with the same name to verify deduplication.
	existingTrash := filepath.Join(home, ".Trash", "Q3-Launch")
	if err := os.MkdirAll(existingTrash, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existingTrash, "older.txt"), []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}

	projectDir := filepath.Join(home, "AgentWorks", "Q3-Launch")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "notes.md"), []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}

	trashed, target, err := deleteLocalCrewFolder(projectDir)
	if err != nil {
		t.Fatalf("deleteLocalCrewFolder returned error: %v", err)
	}
	if !trashed {
		t.Fatalf("expected trashed=true on macOS")
	}
	if filepath.Base(target) != "Q3-Launch 2" {
		t.Fatalf("expected deduplicated Trash target 'Q3-Launch 2', got %q", target)
	}
	if _, err := os.Stat(projectDir); !os.IsNotExist(err) {
		t.Fatalf("expected original folder to be moved away, stat err=%v", err)
	}
	if data, err := os.ReadFile(filepath.Join(target, "notes.md")); err != nil || string(data) != "hello" {
		t.Fatalf("expected trashed file intact, err=%v data=%q", err, string(data))
	}
	if data, err := os.ReadFile(filepath.Join(existingTrash, "older.txt")); err != nil || string(data) != "keep" {
		t.Fatalf("expected pre-existing Trash item untouched, err=%v data=%q", err, string(data))
	}
}

func TestDeleteLocalCrewFolderRemovesDirectlyWithoutTrash(t *testing.T) {
	home := setupFakeDeleteHome(t, false)

	projectDir := filepath.Join(home, "projects", "ml-pipeline")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "train.py"), []byte("print(1)"), 0644); err != nil {
		t.Fatal(err)
	}

	trashed, _, err := deleteLocalCrewFolder(projectDir)
	if err != nil {
		t.Fatalf("deleteLocalCrewFolder returned error: %v", err)
	}
	if trashed {
		t.Fatalf("expected trashed=false when trash is unsupported")
	}
	if _, err := os.Stat(projectDir); !os.IsNotExist(err) {
		t.Fatalf("expected folder removed, stat err=%v", err)
	}
}

func TestDeleteLocalCrewFolderRefusesProtectedRoot(t *testing.T) {
	home := setupFakeDeleteHome(t, true)
	desktop := filepath.Join(home, "Desktop")
	if err := os.MkdirAll(desktop, 0755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(desktop, "important.txt")
	if err := os.WriteFile(sentinel, []byte("safe"), 0644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := deleteLocalCrewFolder(desktop); err == nil {
		t.Fatalf("expected protected folder deletion to fail")
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "safe" {
		t.Fatalf("protected folder must remain intact, err=%v data=%q", err, string(data))
	}
}

func TestInspectLocalCrewFolderCountsAndFormatDisplayPath(t *testing.T) {
	home := setupFakeDeleteHome(t, true)
	projectDir := filepath.Join(home, "code", "demo")
	for _, dir := range []string{
		projectDir,
		filepath.Join(projectDir, ".agentworks"),
		filepath.Join(projectDir, ".git"),
		filepath.Join(projectDir, "node_modules", "pkg"),
		filepath.Join(projectDir, "src"),
	} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{
		filepath.Join(projectDir, "README.md"),
		filepath.Join(projectDir, "src", "main.ts"),
		filepath.Join(projectDir, ".agentworks", "state.json"),
		filepath.Join(projectDir, "node_modules", "pkg", "index.js"),
	} {
		if err := os.WriteFile(f, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	count, capped, isGit, _ := inspectLocalCrewFolder(context.Background(), projectDir)
	if count != 2 || capped {
		t.Fatalf("expected 2 user files (skipping .agentworks/.git/node_modules), got count=%d capped=%t", count, capped)
	}
	if !isGit {
		t.Fatalf("expected isGit=true")
	}
	if got := formatLocalDisplayPath(projectDir); got != "~/code/demo" {
		t.Fatalf("expected ~/code/demo, got %q", got)
	}
}
