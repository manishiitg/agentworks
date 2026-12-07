package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productpolicy"
)

// workspaceDeveloperToolsStatus reports whether a project workspace looks like
// a software/code project so the UI can auto-detect Developer tools mode
// (Terminal, Preview, Repositories settings) in "auto" mode (#4970).
type workspaceDeveloperToolsStatus = apicontract.DeveloperToolsStatus

// Ordered from most distinctive to most general so the human-readable reason
// names the most recognizable project marker first.
var developerProjectMarkerFiles = []string{
	"package.json",
	"go.mod",
	"pyproject.toml",
	"Cargo.toml",
	"tsconfig.json",
	"requirements.txt",
	"setup.py",
	"Gemfile",
	"pom.xml",
	"build.gradle",
	"build.gradle.kts",
	"composer.json",
	"CMakeLists.txt",
	"mix.exs",
	"pubspec.yaml",
	"Dockerfile",
	"docker-compose.yml",
	"docker-compose.yaml",
	"Makefile",
}

const developerToolsMaxChildDirScan = 40

func detectWorkspaceDeveloperTools(realBase string, boundLocal bool) workspaceDeveloperToolsStatus {
	if realBase == "" {
		return workspaceDeveloperToolsStatus{
			Detected: false,
			Reason:   "No Git repository or code project files detected",
		}
	}

	hasRunningServer := false
	for _, job := range worktreeJobsForProject(realBase) {
		if job.State == "running" && (job.Background || job.Port > 0) {
			hasRunningServer = true
			break
		}
	}

	hasGitRepo := false
	repos, _ := workspaceGitFindRepos(realBase)
	vhCfg, hasVH := readVersionHistoryConfig(realBase)
	cleanBase := filepath.Clean(realBase)
	for _, repoDir := range repos {
		if filepath.Clean(repoDir) == cleanBase && hasVH && vhCfg.Mode == "simple" {
			// A folder initialized purely for simple Backup & history is not a
			// developer Git repo unless the user switches it to full Git view.
			continue
		}
		hasGitRepo = true
		break
	}

	// Code marker files (package.json, go.mod, etc.) only auto-enable Developer
	// tools for projects linked to a folder on this computer (or alongside a full
	// Git repo). Managed Crew folders without Git stay non-developer even if a
	// subfolder happens to contain a package.json or script helper (#4970).
	var markers []string
	if boundLocal || hasGitRepo {
		markers = findDeveloperProjectMarkers(realBase)
	}
	detected := hasGitRepo || hasRunningServer || (boundLocal && len(markers) > 0)

	reason := "No Git repository or code project files detected"
	if !boundLocal && !detected {
		reason = "No Git repository detected"
	}
	switch {
	case hasGitRepo && len(markers) > 0:
		reason = fmt.Sprintf("Git repository & %s detected", markers[0])
	case hasGitRepo:
		reason = "Git repository detected"
	case hasRunningServer:
		reason = "Running dev server detected"
	case boundLocal && len(markers) == 1:
		reason = fmt.Sprintf("%s detected", markers[0])
	case boundLocal && len(markers) > 1:
		reason = fmt.Sprintf("%s & %s detected", markers[0], markers[1])
	}

	return workspaceDeveloperToolsStatus{
		Detected:         detected,
		Reason:           reason,
		Markers:          markers,
		HasGitRepo:       hasGitRepo,
		HasRunningServer: hasRunningServer,
	}
}

func findDeveloperProjectMarkers(realBase string) []string {
	seen := map[string]bool{}
	var found []string
	add := func(label string) {
		if seen[label] || len(found) >= 4 {
			return
		}
		seen[label] = true
		found = append(found, label)
	}

	checkDir := func(dir string) {
		if len(found) >= 4 {
			return
		}
		if info, err := os.Stat(filepath.Join(dir, ".agentworks", "worktree.json")); err == nil && !info.IsDir() {
			add(".agentworks/worktree.json")
		}
		for _, marker := range developerProjectMarkerFiles {
			if len(found) >= 4 {
				return
			}
			if info, err := os.Stat(filepath.Join(dir, marker)); err == nil && !info.IsDir() {
				add(marker)
			}
		}
	}

	// Check workspace root first, then immediate non-hidden child folders (multi-repo projects).
	checkDir(realBase)
	if len(found) >= 2 {
		return found
	}

	entries, err := os.ReadDir(realBase)
	if err != nil {
		return found
	}
	scanned := 0
	for _, entry := range entries {
		if len(found) >= 4 || scanned >= developerToolsMaxChildDirScan {
			break
		}
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || workspaceGitSkipDirs[name] {
			continue
		}
		scanned++
		checkDir(filepath.Join(realBase, name))
	}
	return found
}

func serveDeveloperToolsStatus(w http.ResponseWriter, realBase string, boundLocal bool) {
	status := detectWorkspaceDeveloperTools(realBase, boundLocal)
	// Projects on a Mac start in Developer mode (full Git, Terminal, Preview) even in a new or empty folder: most people
	// running the Mac app are developers (owner, 7 Dec). Servers keep detecting from the folder. Standard stays one
	// switch away in the project's mode menu, which saves "off" and is not overridden here.
	if !status.Detected && productpolicy.Local() {
		status.Detected = true
		status.Reason = "Projects on this Mac start in Developer mode"
	}
	logOnChange("developer_tools:"+realBase, "[DEVELOPER_TOOLS] event=auto_mode workspace=%q detected=%t git=%t bound_local=%t local=%t markers=%d",
		filepath.Base(realBase), status.Detected, status.HasGitRepo, boundLocal, productpolicy.Local(), len(status.Markers))
	writeWorkspaceGitJSON(w, http.StatusOK, status)
}
