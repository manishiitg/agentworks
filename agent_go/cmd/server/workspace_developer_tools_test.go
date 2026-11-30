package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func devToolsGet(t *testing.T, user, workspace string) (int, map[string]any) {
	t.Helper()
	api := &StreamingAPI{}
	req := sharedSecretsRequest(http.MethodGet, "/api/workspace-git?op=developer_tools_status&workspace_path="+url.QueryEscape(workspace), user, nil)
	w := httptest.NewRecorder()
	api.handleWorkspaceGit(w, req)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestDetectWorkspaceDeveloperTools(t *testing.T) {
	t.Run("docs-only folder is not a developer project", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "NOTES.md"), "# Notes\n")
		writeFile(t, filepath.Join(dir, "CHECKLIST.md"), "- [ ] Item\n")

		st := detectWorkspaceDeveloperTools(dir)
		if st.Detected || st.HasGitRepo || len(st.Markers) != 0 {
			t.Fatalf("expected non-developer project, got %+v", st)
		}
		if !strings.Contains(st.Reason, "No Git repository") {
			t.Fatalf("unexpected reason: %q", st.Reason)
		}
	})

	t.Run("simple Version history folder stays non-developer", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, ".git", "HEAD"), "ref: refs/heads/main\n")
		if err := writeVersionHistoryConfig(dir, versionHistoryConfig{Mode: "simple", AutoSave: true}); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, "proposal.md"), "Draft\n")

		st := detectWorkspaceDeveloperTools(dir)
		if st.Detected || st.HasGitRepo {
			t.Fatalf("simple Version history repo should not auto-enable developer tools, got %+v", st)
		}
	})

	t.Run("Version history switched to git mode enables developer tools", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, ".git", "HEAD"), "ref: refs/heads/main\n")
		if err := writeVersionHistoryConfig(dir, versionHistoryConfig{Mode: "git", AutoSave: true}); err != nil {
			t.Fatal(err)
		}

		st := detectWorkspaceDeveloperTools(dir)
		if !st.Detected || !st.HasGitRepo {
			t.Fatalf("expected detected=true when Version history mode=git, got %+v", st)
		}
	})

	t.Run("root code marker detects developer project without git", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "package.json"), `{"name":"demo"}`+"\n")

		st := detectWorkspaceDeveloperTools(dir)
		if !st.Detected || st.HasGitRepo {
			t.Fatalf("expected detected=true from package.json, got %+v", st)
		}
		if !strings.Contains(st.Reason, "package.json") {
			t.Fatalf("expected package.json in reason, got %q", st.Reason)
		}
	})

	t.Run("child folder repo and marker detect developer project", func(t *testing.T) {
		dir := t.TempDir()
		child := filepath.Join(dir, "backend")
		if err := os.MkdirAll(filepath.Join(child, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(child, ".git", "HEAD"), "ref: refs/heads/main\n")
		writeFile(t, filepath.Join(child, "go.mod"), "module example.com/demo\n")

		st := detectWorkspaceDeveloperTools(dir)
		if !st.Detected || !st.HasGitRepo {
			t.Fatalf("expected detected=true for child repo, got %+v", st)
		}
		if !strings.Contains(st.Reason, "Git repository") || !strings.Contains(st.Reason, "go.mod") {
			t.Fatalf("expected Git repository & go.mod in reason, got %q", st.Reason)
		}
	})

	t.Run("worktree.json marker detects developer project", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, ".agentworks", "worktree.json"), `{"setup":"npm install"}`+"\n")

		st := detectWorkspaceDeveloperTools(dir)
		if !st.Detected {
			t.Fatalf("expected detected=true for worktree.json, got %+v", st)
		}
	})
}

func TestDeveloperToolsStatusEndpoint(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AUTH_SECRET", "dt-fixture-secret")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	projectDir := filepath.Join(f.docs, externalCommandCrewRoot)
	writeFile(t, filepath.Join(projectDir, "README.md"), "# Ops\n")

	code, out := devToolsGet(t, "owner", externalCommandCrewRoot)
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d %v", code, out)
	}
	if out["detected"] != false {
		t.Fatalf("expected detected=false on docs project, got %v", out)
	}

	writeFile(t, filepath.Join(projectDir, "pyproject.toml"), "[project]\nname = \"demo\"\n")
	code, out = devToolsGet(t, "owner", externalCommandCrewRoot)
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d %v", code, out)
	}
	if out["detected"] != true {
		t.Fatalf("expected detected=true after adding pyproject.toml, got %v", out)
	}
	reason, _ := out["reason"].(string)
	if !strings.Contains(reason, "pyproject.toml") {
		t.Fatalf("expected pyproject.toml in reason, got %q", reason)
	}
}
