package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func vhGet(t *testing.T, user, workspace string) (int, map[string]any) {
	t.Helper()
	api := &StreamingAPI{}
	req := sharedSecretsRequest(http.MethodGet, "/api/workspace-git?op=version_history_status&workspace_path="+url.QueryEscape(workspace), user, nil)
	w := httptest.NewRecorder()
	api.handleWorkspaceGit(w, req)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestVersionHistoryGuardRefusesProtectedAndNestedFolders(t *testing.T) {
	fakeHome := t.TempDir()
	desktop := filepath.Join(fakeHome, "Desktop")
	projectDir := filepath.Join(fakeHome, "Projects", "q4-docs")
	parentRepo := filepath.Join(fakeHome, "code-repo")
	nestedInsideParent := filepath.Join(parentRepo, "sub")
	parentWithChildRepo := filepath.Join(fakeHome, "workspace-with-child")
	childRepo := filepath.Join(parentWithChildRepo, "app")
	for _, dir := range []string{desktop, projectDir, nestedInsideParent, childRepo} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(parentRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(childRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	oldHome := versionHistoryHomeDir
	t.Cleanup(func() { versionHistoryHomeDir = oldHome })
	versionHistoryHomeDir = func() (string, error) { return fakeHome, nil }

	if blocked, _ := versionHistoryGuard(fakeHome); !blocked {
		t.Fatal("expected Home folder to be blocked")
	}
	if blocked, reason := versionHistoryGuard(desktop); !blocked || !strings.Contains(reason, "Desktop") {
		t.Fatalf("expected Desktop folder to be blocked, got blocked=%v reason=%q", blocked, reason)
	}
	if blocked, _ := versionHistoryGuard(nestedInsideParent); !blocked {
		t.Fatal("expected folder inside ancestor .git to be blocked")
	}
	if blocked, _ := versionHistoryGuard(parentWithChildRepo); !blocked {
		t.Fatal("expected folder containing child .git repos to be blocked")
	}
	if blocked, reason := versionHistoryGuard(projectDir); blocked {
		t.Fatalf("expected dedicated project subfolder to be allowed, got blocked reason=%q", reason)
	}
}

func TestVersionHistoryInitSaveRestoreAutoSaveAndModeSwitch(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AUTH_SECRET", "vh-fixture-secret")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	projectDir := filepath.Join(f.docs, externalCommandCrewRoot)
	writeFile(t, filepath.Join(projectDir, "proposal.md"), "Version 1\n")
	writeFile(t, filepath.Join(projectDir, ".env"), "SECRET_KEY=never-commit\n")
	// Create a >25MB sparse file to verify large-file exclusion.
	bigPath := filepath.Join(projectDir, "big-video.bin")
	bigFile, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := bigFile.Truncate(versionHistoryMaxFileBytes + 1024); err != nil {
		_ = bigFile.Close()
		t.Fatal(err)
	}
	_ = bigFile.Close()

	// 1. Before init: status reports "off".
	code, st := vhGet(t, "owner", externalCommandCrewRoot)
	if code != http.StatusOK || st["state"] != "off" {
		t.Fatalf("expected state=off before init, got %d %v", code, st)
	}

	// 2. Turn on Version history.
	code, initOut := gitPost(t, "owner", map[string]any{
		"workspace_path": externalCommandCrewRoot,
		"op":             "version_history_init",
	})
	if code != http.StatusOK {
		t.Fatalf("version_history_init failed: %d %v", code, initOut)
	}
	vh, _ := initOut["version_history"].(map[string]any)
	if vh["state"] != "simple" || vh["auto_save"] != true {
		t.Fatalf("expected simple mode with auto_save=true, got %v", vh)
	}
	// Verify .env and big-video.bin were never committed.
	tracked := gitOut(t, projectDir, "ls-files")
	if strings.Contains(tracked, ".env") {
		t.Fatalf(".env must not be tracked: %s", tracked)
	}
	if strings.Contains(tracked, "big-video.bin") {
		t.Fatalf("large file must not be tracked: %s", tracked)
	}
	if !strings.Contains(tracked, "proposal.md") {
		t.Fatalf("proposal.md should be tracked: %s", tracked)
	}
	v1Hash := gitOut(t, projectDir, "rev-parse", "HEAD")

	// 3. Edit and save a labeled version.
	writeFile(t, filepath.Join(projectDir, "proposal.md"), "Version 2\n")
	writeFile(t, filepath.Join(projectDir, "extra.txt"), "added in v2\n")
	code, saveOut := gitPost(t, "owner", map[string]any{
		"workspace_path": externalCommandCrewRoot,
		"op":             "version_history_save",
		"message":        "Before client review",
	})
	if code != http.StatusOK {
		t.Fatalf("version_history_save failed: %d %v", code, saveOut)
	}
	v2Hash := gitOut(t, projectDir, "rev-parse", "HEAD")
	if got := gitOut(t, projectDir, "log", "-1", "--format=%s"); got != "Before client review" {
		t.Fatalf("unexpected commit subject: %q", got)
	}

	// 4. Make an unsaved edit, then restore back to v1 — must save safety copy first and remove extra.txt.
	writeFile(t, filepath.Join(projectDir, "proposal.md"), "Unsaved draft 3\n")
	code, restoreOut := gitPost(t, "owner", map[string]any{
		"workspace_path": externalCommandCrewRoot,
		"op":             "version_history_restore",
		"ref":            v1Hash,
	})
	if code != http.StatusOK {
		t.Fatalf("version_history_restore failed: %d %v", code, restoreOut)
	}
	gotContent, _ := os.ReadFile(filepath.Join(projectDir, "proposal.md"))
	if string(gotContent) != "Version 1\n" {
		t.Fatalf("expected proposal.md restored to Version 1, got %q", string(gotContent))
	}
	if _, err := os.Stat(filepath.Join(projectDir, "extra.txt")); err == nil {
		t.Fatal("extra.txt should have been removed by full restore to v1")
	}
	// Safety checkpoint must exist right before the restore commit so user can undo the restore!
	logSubjects := gitOut(t, projectDir, "log", "-n", "2", "--format=%s")
	if !strings.Contains(logSubjects, "Saved automatically before restore") {
		t.Fatalf("expected automatic safety checkpoint before restore, got log:\n%s", logSubjects)
	}

	// 5. Restore a single file from v2.
	code, fileRestoreOut := gitPost(t, "owner", map[string]any{
		"workspace_path": externalCommandCrewRoot,
		"op":             "version_history_restore",
		"ref":            v2Hash,
		"files":          []string{"extra.txt"},
	})
	if code != http.StatusOK {
		t.Fatalf("single-file restore failed: %d %v", code, fileRestoreOut)
	}
	extraContent, _ := os.ReadFile(filepath.Join(projectDir, "extra.txt"))
	if string(extraContent) != "added in v2\n" {
		t.Fatalf("expected extra.txt restored from v2, got %q", string(extraContent))
	}

	// 6. Auto-save after agent reply when auto_save=true.
	writeFile(t, filepath.Join(projectDir, "proposal.md"), "Agent edit\n")
	maybeAutoSaveVersionHistory(crewroot.Roots{Files: projectDir, Virtual: externalCommandCrewRoot}, externalCommandCrewRoot)
	if got := gitOut(t, projectDir, "log", "-1", "--format=%s"); got != "Auto-saved after agent reply" {
		t.Fatalf("expected auto-save commit, got %q", got)
	}

	// 6b. Undo changes to one file: safety copy first, so the undo is undoable.
	writeFile(t, filepath.Join(projectDir, "proposal.md"), "Unwanted edit\n")
	code, undoOut := gitPost(t, "owner", map[string]any{
		"workspace_path": externalCommandCrewRoot,
		"op":             "version_history_undo_file",
		"files":          []string{"proposal.md"},
	})
	if code != http.StatusOK {
		t.Fatalf("version_history_undo_file failed: %d %v", code, undoOut)
	}
	if got, _ := os.ReadFile(filepath.Join(projectDir, "proposal.md")); string(got) != "Agent edit\n" {
		t.Fatalf("expected proposal.md back to the last saved text, got %q", string(got))
	}
	if !strings.Contains(gitOut(t, projectDir, "log", "-n", "2", "--format=%s"), "Saved automatically before restore") {
		t.Fatal("undo must keep a safety copy of the discarded edit")
	}

	// 7. Switch to full Git view and back to simple view. Real bug: Git mode
	// kept auto_save on, so every agent turn committed to the developer's
	// branch. Git mode never auto-commits, even with auto_save still saved.
	code, modeOut := gitPost(t, "owner", map[string]any{
		"workspace_path": externalCommandCrewRoot,
		"op":             "version_history_settings",
		"mode":           "git",
	})
	if code != http.StatusOK {
		t.Fatalf("settings switch to git failed: %d %v", code, modeOut)
	}
	vhMode, _ := modeOut["version_history"].(map[string]any)
	if vhMode["state"] != "git" || vhMode["auto_save"] != false || vhMode["has_history_config"] != true {
		t.Fatalf("unexpected settings result: %v", vhMode)
	}
	headBefore := gitOut(t, projectDir, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(projectDir, "proposal.md"), "Agent edit in git mode\n")
	maybeAutoSaveVersionHistory(crewroot.Roots{Files: projectDir, Virtual: externalCommandCrewRoot}, externalCommandCrewRoot)
	if got := gitOut(t, projectDir, "rev-parse", "HEAD"); got != headBefore {
		t.Fatalf("git mode must not auto-commit after an agent turn; HEAD moved to %s", got)
	}
}

func TestVersionHistoryPrivateOnlineBackup(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AUTH_SECRET", "vh-backup-secret")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	projectDir := filepath.Join(f.docs, externalCommandCrewRoot)
	writeFile(t, filepath.Join(projectDir, "notes.md"), "Initial note\n")

	const connection = "22222222222222222222222222222222"
	f.write(t, externalCommandCrewSettings+"/workflow.json", `{"id":"team","created_by":"owner","capabilities":{"github_connection_id":"`+connection+`"}}`)
	if err := writeGitHubRecord("owner", githubAccountRecord{ID: connection, Login: "alex-owner", SecretName: "FIXTURE_VH_GH"}); err != nil {
		t.Fatal(err)
	}

	oldToken, oldCreate, oldPush, oldPrivate := githubTokenValue, versionHistoryCreateGitHubRepo, workspaceGitDeliveryRunForTest, versionHistoryGitHubRepoPrivate
	t.Cleanup(func() {
		githubTokenValue = oldToken
		versionHistoryCreateGitHubRepo = oldCreate
		workspaceGitDeliveryRunForTest = oldPush
		versionHistoryGitHubRepoPrivate = oldPrivate
	})
	versionHistoryGitHubRepoPrivate = func(_ context.Context, _, fullName string) (bool, error) {
		return fullName != "alex-owner/public-site", nil
	}
	githubTokenValue = func(rec *githubAccountRecord) string { return "fixture-vh-token" }

	var createdRepoName string
	versionHistoryCreateGitHubRepo = func(_ context.Context, token, name string) (string, bool, error) {
		if token != "fixture-vh-token" {
			t.Fatalf("unexpected token: %q", token)
		}
		createdRepoName = name
		return "alex-owner/" + name, true, nil
	}
	pushCalls := 0
	workspaceGitDeliveryRunForTest = func(cmd *exec.Cmd) error {
		pushCalls++
		return nil
	}

	// Init Version history first.
	code, out := gitPost(t, "owner", map[string]any{
		"workspace_path": externalCommandCrewRoot,
		"op":             "version_history_init",
	})
	if code != http.StatusOK {
		t.Fatalf("init failed: %d %v", code, out)
	}

	// Enable private online backup.
	code, enableOut := gitPost(t, "owner", map[string]any{
		"workspace_path": externalCommandCrewRoot,
		"op":             "version_history_backup_enable",
		"name":           "Q4 Launch Docs",
	})
	if code != http.StatusOK {
		t.Fatalf("backup enable failed: %d %v", code, enableOut)
	}
	if createdRepoName != "q4-launch-docs" {
		t.Fatalf("expected sanitized repo slug q4-launch-docs, got %q", createdRepoName)
	}
	if pushCalls != 1 {
		t.Fatalf("expected 1 push call on backup enable, got %d", pushCalls)
	}
	vh, _ := enableOut["version_history"].(map[string]any)
	pending, _ := vh["backup_pending"].(float64)
	if vh["backup_repo"] != "alex-owner/q4-launch-docs" || pending != 0 {
		t.Fatalf("unexpected backup status: %v", vh)
	}

	// Real bug: an existing origin was reused as the "private" backup without
	// checking. A public origin is refused and nothing is pushed.
	gitOut(t, projectDir, "remote", "set-url", "origin", "https://github.com/alex-owner/public-site.git")
	code, publicOut := gitPost(t, "owner", map[string]any{
		"workspace_path": externalCommandCrewRoot,
		"op":             "version_history_backup_enable",
	})
	if code != http.StatusConflict || pushCalls != 1 {
		t.Fatalf("public origin must be refused without a push: code=%d pushes=%d out=%v", code, pushCalls, publicOut)
	}
	gitOut(t, projectDir, "remote", "set-url", "origin", "https://github.com/alex-owner/q4-launch-docs.git")

	// Edit a file and sync directly.
	writeFile(t, filepath.Join(projectDir, "notes.md"), "Updated note\n")
	code, syncOut := gitPost(t, "owner", map[string]any{
		"workspace_path": externalCommandCrewRoot,
		"op":             "version_history_backup_sync",
		"all":            true,
	})
	if code != http.StatusOK || pushCalls != 2 {
		t.Fatalf("backup sync failed: code=%d pushes=%d out=%v", code, pushCalls, syncOut)
	}
}

func TestVersionHistoryBackupEnableRetriesNewRepoPush(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AUTH_SECRET", "vh-retry-secret")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	projectDir := filepath.Join(f.docs, externalCommandCrewRoot)
	writeFile(t, filepath.Join(projectDir, "notes.md"), "Initial note\n")

	const connection = "33333333333333333333333333333333"
	f.write(t, externalCommandCrewSettings+"/workflow.json", `{"id":"team","created_by":"owner","capabilities":{"github_connection_id":"`+connection+`"}}`)
	if err := writeGitHubRecord("owner", githubAccountRecord{ID: connection, Login: "alex-owner", SecretName: "FIXTURE_VH_GH"}); err != nil {
		t.Fatal(err)
	}

	origToken := githubTokenValue
	origCreate := versionHistoryCreateGitHubRepo
	origPush := workspaceGitDeliveryRunForTest
	origDelays := versionHistoryPushRetryDelays
	t.Cleanup(func() {
		githubTokenValue = origToken
		versionHistoryCreateGitHubRepo = origCreate
		workspaceGitDeliveryRunForTest = origPush
		versionHistoryPushRetryDelays = origDelays
	})

	versionHistoryPushRetryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	githubTokenValue = func(rec *githubAccountRecord) string { return "fixture-vh-token" }
	versionHistoryCreateGitHubRepo = func(_ context.Context, _, name string) (string, bool, error) {
		return "alex-owner/" + name, true, nil
	}
	pushCalls := 0
	workspaceGitDeliveryRunForTest = func(cmd *exec.Cmd) error {
		pushCalls++
		if pushCalls == 1 {
			return errors.New("transient 404 while new repo provisions")
		}
		return nil
	}

	if code, out := gitPost(t, "owner", map[string]any{
		"workspace_path": externalCommandCrewRoot,
		"op":             "version_history_init",
	}); code != http.StatusOK {
		t.Fatalf("init failed: %d %v", code, out)
	}

	code, enableOut := gitPost(t, "owner", map[string]any{
		"workspace_path": externalCommandCrewRoot,
		"op":             "version_history_backup_enable",
		"name":           "Retry Test",
	})
	if code != http.StatusOK {
		t.Fatalf("expected backup enable to succeed after retry, got %d %v", code, enableOut)
	}
	if pushCalls != 2 {
		t.Fatalf("expected 2 push attempts (1 transient failure + 1 retry), got %d", pushCalls)
	}
	vh, _ := enableOut["version_history"].(map[string]any)
	pending, _ := vh["backup_pending"].(float64)
	if vh["backup_repo"] != "alex-owner/retry-test" || pending != 0 {
		t.Fatalf("unexpected backup status after retry: %v", vh)
	}
}
