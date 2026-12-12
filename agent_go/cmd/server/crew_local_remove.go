package server

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/schedulehistory"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Test seams for local project folder deletion guards and macOS Trash behavior.
var (
	localDeleteHomeDir       = os.UserHomeDir
	localDeleteSupportsTrash = func() bool { return runtime.GOOS == "darwin" }
)

const localDeleteFileCountCap = 500

func canonicalLocalDeletePath(p string) string {
	clean := filepath.Clean(strings.TrimSpace(p))
	if clean == "" {
		return ""
	}
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	return clean
}

func pathIsSameOrAncestor(candidate, target string) bool {
	c := canonicalLocalDeletePath(candidate)
	t := canonicalLocalDeletePath(target)
	if c == "" || t == "" {
		return false
	}
	if c == t {
		return true
	}
	rel, err := filepath.Rel(c, t)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// localCrewFolderDeleteGuard refuses to trash or delete broad personal, OS, or
// AgentWorks runtime directories. Only dedicated non-protected project folders
// may be removed when the user explicitly opts in.
func localCrewFolderDeleteGuard(folder string) (bool, string) {
	raw := strings.TrimSpace(folder)
	if raw == "" {
		return true, "Project folder path is missing."
	}
	clean := filepath.Clean(raw)
	if clean == "." || clean == string(filepath.Separator) || filepath.Dir(clean) == clean {
		return true, "This is a drive root. AgentWorks can only disconnect it and keep your files."
	}
	if info, err := os.Lstat(clean); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return true, "This folder is a symbolic link. AgentWorks can only disconnect it and keep the linked files."
		}
		if !info.IsDir() {
			return true, "This path is not a folder. AgentWorks can only disconnect it."
		}
	}
	canon := canonicalLocalDeletePath(clean)
	if canon == "" || canon == string(filepath.Separator) || filepath.Dir(canon) == canon {
		return true, "This is a drive root. AgentWorks can only disconnect it and keep your files."
	}

	for _, sysRoot := range []string{
		"/Applications", "/Library", "/System", "/Users", "/Volumes",
		"/bin", "/etc", "/home", "/opt", "/private", "/sbin", "/tmp", "/usr", "/var",
	} {
		if canon == canonicalLocalDeletePath(sysRoot) {
			return true, "This is a protected system folder. AgentWorks can only disconnect it and keep your files."
		}
	}

	if home, err := localDeleteHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		if pathIsSameOrAncestor(canon, home) {
			return true, "This is your Home folder (or an ancestor of it). AgentWorks can only disconnect it and keep your files."
		}
		for _, protected := range []string{
			"Desktop", "Downloads", "Documents", "Pictures", "Movies",
			"Music", "Library", "Applications", "Public", ".Trash", "AgentWorks",
		} {
			if canon == canonicalLocalDeletePath(filepath.Join(home, protected)) {
				return true, fmt.Sprintf("~/%s is a protected folder. AgentWorks can only disconnect it and keep your files.", protected)
			}
		}
	}

	if docsRoot := strings.TrimSpace(fsutil.WorkspaceDocsRoot()); docsRoot != "" && pathIsSameOrAncestor(canon, docsRoot) {
		return true, "This folder contains AgentWorks workspace data. AgentWorks can only disconnect it and keep your files."
	}
	if stateRoot, err := workflowCLIStateRoot(); err == nil && strings.TrimSpace(stateRoot) != "" && pathIsSameOrAncestor(canon, stateRoot) {
		return true, "This folder contains AgentWorks state. AgentWorks can only disconnect it and keep your files."
	}

	return false, ""
}

func formatLocalDisplayPath(folder string) string {
	clean := filepath.Clean(strings.TrimSpace(folder))
	if clean == "" || clean == "." {
		return ""
	}
	if home, err := localDeleteHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		homeClean := filepath.Clean(home)
		if clean == homeClean {
			return "~"
		}
		prefix := homeClean + string(filepath.Separator)
		if strings.HasPrefix(clean, prefix) {
			return "~/" + filepath.ToSlash(strings.TrimPrefix(clean, prefix))
		}
	}
	return clean
}

// inspectLocalCrewFolder gathers a fast, bounded summary of a local project
// folder for the Delete Project dialog.
func inspectLocalCrewFolder(ctx context.Context, folder string) (fileCount int, capped bool, isGitRepo bool, uncommitted int) {
	clean := filepath.Clean(strings.TrimSpace(folder))
	if clean == "" {
		return 0, false, false, 0
	}
	if _, err := os.Lstat(filepath.Join(clean, ".git")); err == nil {
		isGitRepo = true
	}
	errCap := fmt.Errorf("cap")
	_ = filepath.WalkDir(clean, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if p == clean {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".agentworks" || name == ".git" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		fileCount++
		if fileCount >= localDeleteFileCountCap {
			capped = true
			return errCap
		}
		return nil
	})
	if isGitRepo {
		gitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		out, err := exec.CommandContext(gitCtx, "git", "-C", clean, "status", "--porcelain").Output()
		if err == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if strings.TrimSpace(line) != "" {
					uncommitted++
				}
			}
		}
	}
	return fileCount, capped, isGitRepo, uncommitted
}

func moveFolderToTrash(folder string) (string, error) {
	home, err := localDeleteHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("could not locate Trash folder")
	}
	trashDir := filepath.Join(home, ".Trash")
	if err := os.MkdirAll(trashDir, 0700); err != nil {
		return "", fmt.Errorf("prepare Trash folder: %w", err)
	}
	base := filepath.Base(filepath.Clean(folder))
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "", fmt.Errorf("invalid folder name")
	}
	dst := filepath.Join(trashDir, base)
	if _, err := os.Lstat(dst); err == nil {
		found := false
		for i := 2; i <= 100; i++ {
			candidate := filepath.Join(trashDir, fmt.Sprintf("%s %d", base, i))
			if _, statErr := os.Lstat(candidate); os.IsNotExist(statErr) {
				dst = candidate
				found = true
				break
			}
		}
		if !found {
			dst = filepath.Join(trashDir, fmt.Sprintf("%s-%s", base, time.Now().UTC().Format("20060102-150405")))
		}
	}
	if err := os.Rename(folder, dst); err != nil {
		return "", fmt.Errorf("move folder to Trash: %w", err)
	}
	return dst, nil
}

// deleteLocalCrewFolder removes a verified non-protected project folder on disk.
// On macOS it moves the folder to ~/.Trash; on Linux/SSH it removes it directly.
func deleteLocalCrewFolder(folder string) (trashed bool, target string, err error) {
	if blocked, reason := localCrewFolderDeleteGuard(folder); blocked {
		return false, "", fmt.Errorf("%s", reason)
	}
	clean := filepath.Clean(strings.TrimSpace(folder))
	info, err := os.Lstat(clean)
	if os.IsNotExist(err) {
		return false, clean, nil
	}
	if err != nil {
		return false, "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false, "", fmt.Errorf("project folder is not a regular directory")
	}
	if localDeleteSupportsTrash() {
		dst, err := moveFolderToTrash(clean)
		if err != nil {
			return false, "", err
		}
		return true, dst, nil
	}
	if err := os.RemoveAll(clean); err != nil {
		return false, "", err
	}
	return false, clean, nil
}

// Removing a binding never removes the selected folder unless explicitly
// requested via deleteLocalCrewFolder. Retain a plain private backup of its
// Crew resources before deleting only our .agentworks directory.
func removeLocalCrew(folder string) error {
	roots, bound, err := localCrewRemovalRoots(folder)
	if err != nil {
		return err
	}
	if !bound {
		return fmt.Errorf("local project binding is unavailable")
	}
	state, err := workflowCLIStateRoot()
	if err != nil {
		return err
	}
	dir := filepath.Join(state, "crew-removals", roots.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(dir, time.Now().UTC().Format("20060102T150405.000000000")+".tar.gz"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(file)
	tw := tar.NewWriter(gz)
	copyTree := func(base, prefix string) error {
		if _, err := os.Lstat(base); os.IsNotExist(err) {
			return nil
		} else if err != nil {
			return err
		}
		return filepath.WalkDir(base, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			link := ""
			if info.Mode()&os.ModeSymlink != 0 {
				link, err = os.Readlink(p)
				if err != nil {
					return err
				}
			}
			header, err := tar.FileInfoHeader(info, link)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(base, p)
			if err != nil {
				return err
			}
			header.Name = filepath.ToSlash(filepath.Join(prefix, rel))
			if err := tw.WriteHeader(header); err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			_, err = io.Copy(tw, f)
			closeErr := f.Close()
			if err != nil {
				return err
			}
			return closeErr
		})
	}
	err = copyTree(roots.Resources, "resources")
	if err == nil {
		err = copyTree(roots.Private, "private")
	}
	for _, close := range []func() error{tw.Close, gz.Close, file.Close} {
		if e := close(); err == nil {
			err = e
		}
	}
	if err != nil {
		return fmt.Errorf("back up project before removal: %w", err)
	}
	if err := os.RemoveAll(roots.Resources); err != nil {
		return err
	}
	if err := os.RemoveAll(roots.Private); err != nil {
		return err
	}
	return schedulehistory.PurgeTree(context.Background(), fsutil.WorkspaceDocsRoot(), roots.Private)
}
