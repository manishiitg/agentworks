package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

const (
	versionHistoryConfigRel      = ".agentworks/version-history.json"
	versionHistoryMaxFileBytes   = 25 << 20 // 25 MB
	versionHistoryMaxScanEntries = 20000
	versionHistoryExcludeMarker  = "# AgentWorks Version history: skipped files > 25 MB"
)

// Test seam for Home/Desktop safety-guard tests.
var versionHistoryHomeDir = os.UserHomeDir

// Backoff delays for retrying the initial push immediately after creating a new
// GitHub backup repository (GitHub can take 1-2s to finish provisioning an empty repo).
var versionHistoryPushRetryDelays = []time.Duration{time.Second, 2 * time.Second}

func versionHistoryPushWithRetry(ctx context.Context, canonical, realBase string, target *workspaceGitDeliveryTarget, retryNewRepo bool) (int, error) {
	attempts := 1
	err := workspaceGitDeliveryPush(ctx, realBase, target)
	if err == nil || !retryNewRepo {
		return attempts, err
	}
	for _, delay := range versionHistoryPushRetryDelays {
		log.Printf("[VERSION_HISTORY] event=backup_push_retry workspace=%s repo=%s attempt=%d delay_ms=%d", canonical, target.Repository, attempts+1, delay.Milliseconds())
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return attempts, err
		case <-timer.C:
		}
		attempts++
		err = workspaceGitDeliveryPush(ctx, realBase, target)
		if err == nil {
			return attempts, nil
		}
	}
	return attempts, err
}

// Test seam for reading whether an existing GitHub repository is private before
// it is reused as the online backup.
var versionHistoryGitHubRepoPrivate = func(ctx context.Context, token, fullName string) (bool, error) {
	var repo struct {
		Private bool `json:"private"`
	}
	if err := githubJSON(ctx, token, http.MethodGet, "/repos/"+fullName, nil, &repo); err != nil {
		return false, err
	}
	return repo.Private, nil
}

// Test seam for GitHub API calls when creating private backup repositories.
var versionHistoryCreateGitHubRepo = func(ctx context.Context, token, name string) (fullName string, private bool, err error) {
	var created struct {
		FullName string `json:"full_name"`
		Private  bool   `json:"private"`
	}
	err = githubJSON(ctx, token, http.MethodPost, "/user/repos", map[string]any{
		"name":        name,
		"private":     true,
		"auto_init":   false,
		"description": "Private Version history backup from AgentWorks",
	}, &created)
	if err != nil {
		return "", false, err
	}
	return created.FullName, created.Private, nil
}

type versionHistoryConfig struct {
	Mode         string `json:"mode"` // "simple" | "git"
	AutoSave     bool   `json:"auto_save"`
	BackupRepo   string `json:"backup_repo,omitempty"`
	BackupPaused bool   `json:"backup_paused,omitempty"`
	LastBackupAt int64  `json:"last_backup_at,omitempty"`
}

type versionHistoryStatus = apicontract.VersionHistoryStatus

var versionHistoryDefaultIgnoreLines = []string{
	"# AgentWorks Version history defaults",
	".agentworks/",
	".sandbox-cache/",
	".env",
	".env.*",
	"!.env.example",
	".DS_Store",
	"Thumbs.db",
	"*.tmp",
	"*.swp",
	"node_modules/",
	".venv/",
	"venv/",
	"__pycache__/",
	".cache/",
	"dist/",
	"build/",
}

func readVersionHistoryConfig(realBase string) (versionHistoryConfig, bool) {
	path := filepath.Join(realBase, filepath.FromSlash(versionHistoryConfigRel))
	raw, err := os.ReadFile(path)
	if err != nil {
		return versionHistoryConfig{}, false
	}
	var cfg versionHistoryConfig
	if json.Unmarshal(raw, &cfg) != nil {
		return versionHistoryConfig{}, false
	}
	if cfg.Mode != "simple" && cfg.Mode != "git" {
		cfg.Mode = "simple"
	}
	return cfg, true
}

func writeVersionHistoryConfig(realBase string, cfg versionHistoryConfig) error {
	if cfg.Mode != "simple" && cfg.Mode != "git" {
		cfg.Mode = "simple"
	}
	dir := filepath.Join(realBase, ".agentworks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	path := filepath.Join(realBase, filepath.FromSlash(versionHistoryConfigRel))
	return os.WriteFile(path, encoded, 0o600)
}

func versionHistorySamePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = ra
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = rb
	}
	return ca == cb
}

// versionHistoryGuard refuses to initialize a Git repository on broad personal
// directories (Home, Desktop, Downloads, Documents, etc.), inside an ancestor
// Git repository, or around child Git repositories.
func versionHistoryGuard(realBase string) (blocked bool, reason string) {
	clean := filepath.Clean(realBase)
	if clean == "" || clean == string(filepath.Separator) || filepath.Dir(clean) == clean {
		return true, "Backup & history cannot be turned on for a drive root. Move this work into a dedicated project folder first."
	}
	if home, err := versionHistoryHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		if versionHistorySamePath(clean, home) {
			return true, "Backup & history cannot be turned on for your Home folder. Move this work into a dedicated project folder first."
		}
		for _, protected := range []string{"Desktop", "Downloads", "Documents", "Pictures", "Movies", "Music", "Library", "Applications"} {
			if versionHistorySamePath(clean, filepath.Join(home, protected)) {
				return true, fmt.Sprintf("Backup & history cannot be turned on for your %s folder because it would track unrelated personal files. Move this work into a dedicated project subfolder first.", protected)
			}
		}
	}
	// Check ancestor directories for an existing .git so we never create nested repos.
	for parent := filepath.Dir(clean); parent != "" && parent != clean; parent = filepath.Dir(parent) {
		if _, err := os.Lstat(filepath.Join(parent, ".git")); err == nil {
			return true, "This folder is already inside an existing Git repository. Use Git from the parent repository or move this work into its own folder."
		}
		next := filepath.Dir(parent)
		if next == parent {
			break
		}
	}
	// If this folder is not already a repo itself, refuse if it already contains nested repos.
	if !workspaceGitIsRepo(clean, clean) {
		if existing, _ := workspaceGitFindRepos(clean); len(existing) > 0 {
			return true, "This folder already contains Git repositories. Manage each repository directly in Git view."
		}
	}
	return false, ""
}

func ensureVersionHistoryGitignore(realBase string) error {
	path := filepath.Join(realBase, ".gitignore")
	existingBytes, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	existing := string(existingBytes)
	present := map[string]bool{}
	for _, line := range strings.Split(existing, "\n") {
		present[strings.TrimSpace(line)] = true
	}
	var toAdd []string
	for _, line := range versionHistoryDefaultIgnoreLines {
		if !present[strings.TrimSpace(line)] {
			toAdd = append(toAdd, line)
		}
	}
	if len(toAdd) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString(existing)
	if len(existing) > 0 && !strings.HasSuffix(existing, "\n") {
		b.WriteString("\n")
	}
	for _, line := range toAdd {
		b.WriteString(line)
		b.WriteString("\n")
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// excludeLargeFilesForVersionHistory records regular files larger than maxBytes
// into .git/info/exclude so large media/archives never bloat local snapshots or
// fail GitHub's 100 MB push limit.
func excludeLargeFilesForVersionHistory(realBase string, maxBytes int64) []string {
	var skipped []string
	visited := 0
	_ = filepath.WalkDir(realBase, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if visited >= versionHistoryMaxScanEntries {
			return filepath.SkipAll
		}
		if p == realBase {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || name == ".agentworks" || name == ".sandbox-cache" || workspaceGitSkipDirs[name] {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		visited++
		info, statErr := d.Info()
		if statErr != nil || !info.Mode().IsRegular() || info.Size() <= maxBytes {
			return nil
		}
		rel, relErr := filepath.Rel(realBase, p)
		if relErr == nil {
			skipped = append(skipped, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(skipped)
	excludePath := filepath.Join(realBase, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return skipped
	}
	existingBytes, _ := os.ReadFile(excludePath)
	existing := string(existingBytes)
	if idx := strings.Index(existing, "\n"+versionHistoryExcludeMarker); idx >= 0 {
		existing = existing[:idx]
	} else if strings.HasPrefix(existing, versionHistoryExcludeMarker) {
		existing = ""
	}
	var b strings.Builder
	b.WriteString(strings.TrimRight(existing, "\n"))
	if b.Len() > 0 {
		b.WriteString("\n")
	}
	if len(skipped) > 0 {
		b.WriteString("\n")
		b.WriteString(versionHistoryExcludeMarker)
		b.WriteString("\n")
		for _, rel := range skipped {
			b.WriteString("/")
			b.WriteString(rel)
			b.WriteString("\n")
		}
	}
	_ = os.WriteFile(excludePath, []byte(b.String()), 0o644)
	return skipped
}

func versionHistoryCommitCount(ctx context.Context, realBase string) int {
	out, err := workspaceGitCommand(ctx, realBase, "rev-list", "--count", "HEAD").Output()
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

func versionHistoryGitHubInfo(ctx context.Context, r *http.Request, canonical string) (connected bool, login string) {
	roots, found, err := crewroot.Lookup(workspaceGitDocsRoot(), canonical)
	if err != nil || !found || roots.Owner == "" {
		return false, ""
	}
	rec, err := projectGitHubConnection(ctx, roots.Owner, canonical)
	if err != nil || rec == nil {
		return false, ""
	}
	return true, rec.Login
}

func versionHistoryFolderName(canonical, realBase string) string {
	base := filepath.Base(filepath.Clean(realBase))
	if base == "" || base == "." || base == string(filepath.Separator) || base == crewroot.FilesSegment {
		base = filepath.Base(filepath.Clean(canonical))
	}
	return base
}

func computeVersionHistoryStatus(ctx context.Context, r *http.Request, canonical, realBase string, repos []workspaceGitRepo, canWrite bool) versionHistoryStatus {
	folderName := versionHistoryFolderName(canonical, realBase)
	ghConnected, ghLogin := versionHistoryGitHubInfo(ctx, r, canonical)
	cfg, hasCfg := readVersionHistoryConfig(realBase)

	var rootRepo *workspaceGitRepo
	for i := range repos {
		if repos[i].Root == "" {
			rootRepo = &repos[i]
			break
		}
	}

	status := versionHistoryStatus{
		FolderName:       folderName,
		AutoSave:         cfg.AutoSave && cfg.Mode != "git",
		BackupRepo:       cfg.BackupRepo,
		BackupPaused:     cfg.BackupPaused,
		LastBackupAt:     cfg.LastBackupAt,
		GitHubConnected:  ghConnected,
		GitHubLogin:      ghLogin,
		CanWrite:         canWrite,
		HasHistoryConfig: hasCfg,
	}

	if rootRepo == nil {
		if len(repos) > 0 {
			// Workspace holds child code repos — stay in standard Git view.
			status.State = "git"
			return status
		}
		if blocked, reason := versionHistoryGuard(realBase); blocked {
			status.State = "blocked"
			status.BlockedReason = reason
			return status
		}
		status.State = "off"
		return status
	}

	// Root is a Git repo.
	if !hasCfg {
		status.State = "git"
		return status
	}
	if cfg.Mode == "git" {
		status.State = "git"
	} else {
		status.State = "simple"
	}
	status.UnsavedCount = len(rootRepo.Files)
	status.LatestTitle = rootRepo.Commit
	status.LatestAt = rootRepo.CommitAt
	status.VersionCount = versionHistoryCommitCount(ctx, realBase)
	if status.BackupRepo != "" {
		if rootRepo.Upstream == "" {
			status.BackupPending = status.VersionCount
		} else {
			status.BackupPending = rootRepo.Unpushed
			if status.BackupPending == 0 && rootRepo.Ahead > 0 {
				status.BackupPending = rootRepo.Ahead
			}
		}
	}
	return status
}

func versionHistoryStatusForPanel(ctx context.Context, r *http.Request, workspace string, data workspaceGitStatusResult, canWrite bool) *versionHistoryStatus {
	if data.Unavailable {
		return nil
	}
	canonical, ok := workspaceGitCanonicalPath(r, workspace)
	if !ok {
		return nil
	}
	base, resolved := workspaceGitPhysicalPath(r, canonical)
	if !resolved {
		return nil
	}
	realBase, ok := workspaceGitConfined(base, base)
	if !ok {
		return nil
	}
	st := computeVersionHistoryStatus(ctx, r, canonical, realBase, data.Repos, canWrite)
	// Plain multi-repo / regular Git projects without version-history.json don't need extra payload.
	if st.State == "git" && !st.HasHistoryConfig {
		return nil
	}
	return &st
}

func serveVersionHistoryStatus(w http.ResponseWriter, r *http.Request, ctx context.Context, canonical, realBase string) {
	repos, _ := workspaceGitStatusRepos(ctx, realBase)
	claims := GetUserFromContext(r.Context())
	canWrite := workspaceGitWriteAllowed(r.Context(), r, claims, canonical)
	st := computeVersionHistoryStatus(ctx, r, canonical, realBase, repos, canWrite)
	writeWorkspaceGitJSON(w, http.StatusOK, st)
}

var versionHistorySlugRe = regexp.MustCompile(`[^a-z0-9-]+`)

func versionHistoryRepoSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = versionHistorySlugRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		s = "project-backup"
	}
	if len(s) > 64 {
		s = strings.TrimRight(s[:64], "-")
	}
	return s
}

func versionHistoryRandomSuffix() string {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%04x", time.Now().UnixNano()&0xffff)
	}
	return hex.EncodeToString(b[:])
}

func serveVersionHistoryAction(w http.ResponseWriter, r *http.Request, canonical, realBase string, req workspaceGitActionRequest, claims *UserClaims) {
	if err := crewroot.CheckSyncWrite(workspaceGitDocsRoot(), realBase); err != nil {
		writeWorkspaceGitJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	unlock := workspaceGitLock(realBase)
	defer unlock()
	ctx, cancel := context.WithTimeout(context.WithValue(r.Context(), workspaceGitRootKey{}, realBase), workspaceGitWriteTimeout)
	defer cancel()

	fail := func(code int, text string) {
		writeWorkspaceGitJSON(w, code, map[string]string{"error": text})
	}
	name, email := gitIdentity(claims)
	authorEnv := []string{
		"GIT_AUTHOR_NAME=" + name,
		"GIT_AUTHOR_EMAIL=" + email,
		"GIT_COMMITTER_NAME=" + name,
		"GIT_COMMITTER_EMAIL=" + email,
	}

	finish := func(extra map[string]any) {
		workspaceGitListChanged(realBase)
		workspaceGitStatusChanged(realBase)
		markCrewPanelChangesDirty(canonical)
		publishCrewPanelPathChanged(canonical)
		repos, _ := workspaceGitStatusRepos(ctx, realBase)
		st := computeVersionHistoryStatus(ctx, r, canonical, realBase, repos, true)
		resp := map[string]any{"ok": true, "version_history": st}
		for i := range repos {
			if repos[i].Root == "" {
				resp["repo"] = repos[i]
				break
			}
		}
		for k, v := range extra {
			resp[k] = v
		}
		writeWorkspaceGitJSON(w, http.StatusOK, resp)
	}

	switch req.Op {
	case "version_history_init":
		if blocked, reason := versionHistoryGuard(realBase); blocked {
			fail(http.StatusConflict, reason)
			return
		}
		alreadyRepo := workspaceGitIsRepo(realBase, realBase)
		if !alreadyRepo {
			if out, err := workspaceGitRunWrite(ctx, realBase, nil, "init", "-q"); err != nil {
				if out == "" {
					out = "Could not turn on Backup & history."
				}
				fail(http.StatusConflict, out)
				return
			}
			_, _ = workspaceGitRunWrite(ctx, realBase, nil, "symbolic-ref", "HEAD", "refs/heads/main")
		}
		if err := ensureVersionHistoryGitignore(realBase); err != nil {
			fail(http.StatusInternalServerError, "Could not save ignore rules for Backup & history.")
			return
		}
		skipped := excludeLargeFilesForVersionHistory(realBase, versionHistoryMaxFileBytes)
		cfg, hasCfg := readVersionHistoryConfig(realBase)
		if !hasCfg {
			cfg = versionHistoryConfig{Mode: "simple", AutoSave: true}
		} else {
			cfg.Mode = "simple"
		}
		if err := writeVersionHistoryConfig(realBase, cfg); err != nil {
			fail(http.StatusInternalServerError, "Could not save Backup & history settings.")
			return
		}
		if _, err := workspaceGitRunWrite(ctx, realBase, nil, "add", "-A"); err != nil {
			fail(http.StatusConflict, "Could not prepare initial version snapshot.")
			return
		}
		_, headErr := workspaceGitRunWrite(ctx, realBase, nil, "rev-parse", "--verify", "-q", "HEAD")
		_, diffErr := workspaceGitRunWrite(ctx, realBase, nil, "diff", "--cached", "--quiet")
		if headErr != nil || diffErr != nil {
			args := []string{"commit", "-q", "--no-gpg-sign", "-m", "Backup & history turned on"}
			if headErr != nil {
				args = append(args, "--allow-empty")
			}
			if out, err := workspaceGitRunWrite(ctx, realBase, authorEnv, args...); err != nil {
				if out == "" {
					out = "Could not save the initial version snapshot."
				}
				fail(http.StatusConflict, out)
				return
			}
		}
		log.Printf("[VERSION_HISTORY] event=init workspace=%s already_repo=%t skipped_large_files=%d outcome=ok", canonical, alreadyRepo, len(skipped))
		finish(map[string]any{"skipped_large_files": skipped})

	case "version_history_save":
		if !workspaceGitIsRepo(realBase, realBase) {
			fail(http.StatusConflict, "Turn on Version history first.")
			return
		}
		if err := workspaceGitWriteSafe(realBase, realBase); err != nil {
			fail(http.StatusConflict, err.Error())
			return
		}
		skipped := excludeLargeFilesForVersionHistory(realBase, versionHistoryMaxFileBytes)
		if out, err := workspaceGitRunWrite(ctx, realBase, nil, "add", "-A"); err != nil {
			fail(http.StatusConflict, firstNonEmptyString(out, "Could not prepare files to save."))
			return
		}
		if _, err := workspaceGitRunWrite(ctx, realBase, nil, "diff", "--cached", "--quiet"); err == nil {
			fail(http.StatusBadRequest, "Everything is already saved.")
			return
		}
		msg := strings.TrimSpace(req.Message)
		if msg == "" {
			if status, err := workspaceGitStatus(ctx, realBase); err == nil && len(status.Files) > 0 {
				if len(status.Files) == 1 {
					msg = "Saved 1 updated file"
				} else {
					msg = fmt.Sprintf("Saved %d updated files", len(status.Files))
				}
			} else {
				msg = "Saved version"
			}
		}
		if len(msg) > workspaceGitMaxMessage {
			fail(http.StatusBadRequest, "Keep the version note under 5000 characters.")
			return
		}
		if out, err := workspaceGitRunWrite(ctx, realBase, authorEnv, "commit", "-q", "--no-gpg-sign", "-m", msg); err != nil {
			fail(http.StatusConflict, firstNonEmptyString(out, "Could not save this version."))
			return
		}
		extra := map[string]any{"skipped_large_files": skipped}
		cfg, hasCfg := readVersionHistoryConfig(realBase)
		if req.Sync && hasCfg && cfg.BackupRepo != "" && !cfg.BackupPaused && workspaceGitDeliveryTokenAllowed(r, canonical) {
			if target, err := workspaceGitDeliveryResolve(ctx, r, canonical, realBase); err != nil {
				log.Printf("[VERSION_HISTORY] event=save_sync workspace=%s outcome=failed reason=resolve_failed", canonical)
				extra["backup_synced"] = false
				extra["backup_note"] = err.Error()
			} else {
				if pushErr := workspaceGitDeliveryPush(ctx, realBase, target); pushErr == nil {
					cfg.LastBackupAt = time.Now().Unix()
					_ = writeVersionHistoryConfig(realBase, cfg)
					extra["backup_synced"] = true
				} else {
					extra["backup_synced"] = false
					extra["backup_note"] = pushErr.Error()
				}
			}
		}
		finish(extra)

	case "version_history_undo_file":
		// Undo changes to one file = restore it from the latest saved version,
		// with the same safety copy first, so the undo itself can be undone.
		head, ok := workspaceGitOutput(ctx, realBase, "rev-parse", "HEAD")
		if !ok || len(req.Files) != 1 {
			fail(http.StatusBadRequest, "Choose one file to undo.")
			return
		}
		req.Ref = strings.TrimSpace(head)
		fallthrough

	case "version_history_restore":
		if !workspaceGitIsRepo(realBase, realBase) {
			fail(http.StatusConflict, "Turn on Version history first.")
			return
		}
		if err := workspaceGitWriteSafe(realBase, realBase); err != nil {
			fail(http.StatusConflict, err.Error())
			return
		}
		ref := strings.TrimSpace(req.Ref)
		if !workspaceGitCommitRe.MatchString(ref) {
			fail(http.StatusBadRequest, "Choose a saved version to restore.")
			return
		}
		subject, ok := workspaceGitOutput(ctx, realBase, "log", "-1", "--format=%s", ref)
		if !ok {
			fail(http.StatusNotFound, "That saved version was not found.")
			return
		}
		subject = strings.TrimSpace(subject)
		if len(subject) > 120 {
			subject = subject[:120]
		}
		// Safety checkpoint: always save current unsaved changes first so Restore is
		// undoable. If the safety copy can't be made, nothing is restored.
		if !versionHistorySafetySave(ctx, realBase, authorEnv, "Saved automatically before restore") {
			log.Printf("[VERSION_HISTORY] event=restore workspace=%s ref=%s files=%d outcome=refused reason=safety_save_failed", canonical, ref, len(req.Files))
			fail(http.StatusConflict, "Could not save a safety copy of your current files, so nothing was restored.")
			return
		}

		if len(req.Files) > 0 {
			files, valid := workspaceGitActionPaths(req.Files)
			if !valid || len(files) != 1 {
				fail(http.StatusBadRequest, "Choose one file to restore.")
				return
			}
			file := files[0]
			// Check whether the file existed in ref; if so restore it, otherwise remove it from working tree.
			if _, existsErr := workspaceGitRunWrite(ctx, realBase, nil, "cat-file", "-e", ref+":"+file); existsErr == nil {
				if out, err := workspaceGitRunWrite(ctx, realBase, nil, "checkout", ref, "--", file); err != nil {
					fail(http.StatusConflict, firstNonEmptyString(out, "Could not restore "+file+"."))
					return
				}
			} else {
				if out, err := workspaceGitRunWrite(ctx, realBase, nil, "rm", "-f", "-q", "--ignore-unmatch", "--", file); err != nil {
					fail(http.StatusConflict, firstNonEmptyString(out, "Could not restore "+file+"."))
					return
				}
			}
			if _, diffErr := workspaceGitRunWrite(ctx, realBase, nil, "diff", "--cached", "--quiet"); diffErr != nil {
				msg := fmt.Sprintf("Restored %s from %q", file, subject)
				if out, err := workspaceGitRunWrite(ctx, realBase, authorEnv, "commit", "-q", "--no-gpg-sign", "-m", msg); err != nil {
					fail(http.StatusConflict, firstNonEmptyString(out, "Could not record the file restore."))
					return
				}
			}
		} else {
			// Full version restore: remove tracked files from index & tree (keeps .git and ignored files like .agentworks/.env),
			// then restore the exact tree from ref and commit as a new version.
			_, _ = workspaceGitRunWrite(ctx, realBase, nil, "rm", "-rf", "-q", "--ignore-unmatch", ".")
			if out, err := workspaceGitRunWrite(ctx, realBase, nil, "checkout", ref, "--", "."); err != nil {
				// Ignore empty tree checkout if the target commit had no tracked files.
				if !strings.Contains(out, "did not match any file") {
					fail(http.StatusConflict, firstNonEmptyString(out, "Could not restore that version."))
					return
				}
			}
			if _, diffErr := workspaceGitRunWrite(ctx, realBase, nil, "diff", "--cached", "--quiet"); diffErr != nil {
				msg := fmt.Sprintf("Restored to %q", subject)
				if out, err := workspaceGitRunWrite(ctx, realBase, authorEnv, "commit", "-q", "--no-gpg-sign", "-m", msg); err != nil {
					fail(http.StatusConflict, firstNonEmptyString(out, "Could not record the version restore."))
					return
				}
			}
		}
		log.Printf("[VERSION_HISTORY] event=restore workspace=%s ref=%s files=%d outcome=ok", canonical, ref, len(req.Files))
		finish(nil)

	case "version_history_settings":
		if !workspaceGitIsRepo(realBase, realBase) {
			fail(http.StatusConflict, "Turn on Version history first.")
			return
		}
		cfg, hasCfg := readVersionHistoryConfig(realBase)
		if !hasCfg {
			cfg = versionHistoryConfig{Mode: "simple", AutoSave: true}
		}
		if req.AutoSave != nil {
			cfg.AutoSave = *req.AutoSave
		}
		if req.BackupPaused != nil {
			cfg.BackupPaused = *req.BackupPaused
		}
		if req.Mode != "" {
			if req.Mode != "simple" && req.Mode != "git" {
				fail(http.StatusBadRequest, "mode must be simple or git")
				return
			}
			cfg.Mode = req.Mode
		}
		if err := writeVersionHistoryConfig(realBase, cfg); err != nil {
			fail(http.StatusInternalServerError, "Could not save Version history settings.")
			return
		}
		log.Printf("[VERSION_HISTORY] event=settings workspace=%s mode=%s auto_save=%t backup_paused=%t", canonical, cfg.Mode, cfg.AutoSave, cfg.BackupPaused)
		finish(nil)

	case "version_history_backup_enable":
		if !workspaceGitIsRepo(realBase, realBase) {
			fail(http.StatusConflict, "Turn on Version history before enabling online backup.")
			return
		}
		if err := workspaceGitWriteSafe(realBase, realBase); err != nil {
			fail(http.StatusConflict, err.Error())
			return
		}
		if !workspaceGitDeliveryTokenAllowed(r, canonical) {
			fail(http.StatusForbidden, "This connection cannot back up a whole repository.")
			return
		}
		roots, found, err := crewroot.Lookup(workspaceGitDocsRoot(), canonical)
		if err != nil || !found || roots.Virtual != canonical || roots.Owner == "" {
			fail(http.StatusConflict, "Open a project and connect GitHub before turning on online backup.")
			return
		}
		rec, err := projectGitHubConnection(ctx, roots.Owner, canonical)
		if err != nil {
			fail(http.StatusConflict, err.Error())
			return
		}
		if rec == nil || githubTokenValue(rec) == "" {
			fail(http.StatusConflict, "Connect GitHub for this project in Connections before turning on private online backup.")
			return
		}
		token := githubTokenValue(rec)

		// Reuse existing GitHub origin if already configured; otherwise create a private repo.
		remoteURL, _ := workspaceGitOutput(ctx, realBase, "config", "--get", "remote.origin.url")
		repoFullName := filesnapshots.GitHubRepo(remoteURL)
		createdRepo := false
		if repoFullName != "" {
			private, privErr := versionHistoryGitHubRepoPrivate(ctx, token, repoFullName)
			if privErr != nil {
				log.Printf("[VERSION_HISTORY] event=backup_enable workspace=%s repo=%s created=false outcome=refused reason=privacy_check_failed", canonical, repoFullName)
				fail(http.StatusConflict, "Could not check that "+repoFullName+" is private. Check that this project's GitHub account can see it, then try again.")
				return
			}
			if !private {
				log.Printf("[VERSION_HISTORY] event=backup_enable workspace=%s repo=%s created=false outcome=refused reason=existing_origin_public", canonical, repoFullName)
				fail(http.StatusConflict, "This folder is already linked to "+repoFullName+", which is public. Online backup only uses private repositories.")
				return
			}
		}
		if repoFullName == "" {
			slug := versionHistoryRepoSlug(firstNonEmptyString(req.Name, versionHistoryFolderName(canonical, realBase)))
			fullName, isPrivate, createErr := versionHistoryCreateGitHubRepo(ctx, token, slug)
			if createErr != nil {
				// Retry once with a short random suffix in case the repository name already exists.
				fullName, isPrivate, createErr = versionHistoryCreateGitHubRepo(ctx, token, slug+"-backup-"+versionHistoryRandomSuffix())
			}
			if createErr != nil {
				log.Printf("[VERSION_HISTORY] event=backup_enable workspace=%s repo=%s created=false outcome=failed reason=create_repo_failed", canonical, slug)
				fail(http.StatusConflict, "Could not create a private GitHub backup repository. Check your GitHub account permissions and try again.")
				return
			}
			if !isPrivate || !githubRepoPattern.MatchString(fullName) {
				log.Printf("[VERSION_HISTORY] event=backup_enable workspace=%s repo=%s created=false outcome=failed reason=non_private_or_invalid_repo", canonical, fullName)
				fail(http.StatusConflict, "GitHub did not confirm a private backup repository.")
				return
			}
			repoFullName = fullName
			createdRepo = true
			originURL := "https://github.com/" + repoFullName + ".git"
			if strings.TrimSpace(remoteURL) == "" {
				if out, err := workspaceGitRunWrite(ctx, realBase, nil, "remote", "add", "origin", originURL); err != nil {
					log.Printf("[VERSION_HISTORY] event=backup_enable workspace=%s repo=%s created=true outcome=failed reason=remote_add_failed", canonical, repoFullName)
					fail(http.StatusConflict, firstNonEmptyString(out, "Could not link the private backup repository."))
					return
				}
			} else {
				if out, err := workspaceGitRunWrite(ctx, realBase, nil, "remote", "set-url", "origin", originURL); err != nil {
					log.Printf("[VERSION_HISTORY] event=backup_enable workspace=%s repo=%s created=true outcome=failed reason=remote_set_url_failed", canonical, repoFullName)
					fail(http.StatusConflict, firstNonEmptyString(out, "Could not update the backup repository link."))
					return
				}
			}
		}

		// Save any unsaved changes before first push so backup starts complete.
		excludeLargeFilesForVersionHistory(realBase, versionHistoryMaxFileBytes)
		if _, err := workspaceGitRunWrite(ctx, realBase, nil, "add", "-A"); err == nil {
			if _, diffErr := workspaceGitRunWrite(ctx, realBase, nil, "diff", "--cached", "--quiet"); diffErr != nil {
				_, _ = workspaceGitRunWrite(ctx, realBase, authorEnv, "commit", "-q", "--no-gpg-sign", "-m", "Saved before online backup")
			}
		}

		target, err := workspaceGitDeliveryResolve(ctx, r, canonical, realBase)
		if err != nil {
			log.Printf("[VERSION_HISTORY] event=backup_enable workspace=%s repo=%s created=%t outcome=failed reason=resolve_failed", canonical, repoFullName, createdRepo)
			fail(http.StatusConflict, err.Error())
			return
		}
		attempts, pushErr := versionHistoryPushWithRetry(ctx, canonical, realBase, target, createdRepo)
		if pushErr != nil {
			log.Printf("[VERSION_HISTORY] event=backup_enable workspace=%s repo=%s created=%t attempts=%d outcome=failed reason=push_failed", canonical, repoFullName, createdRepo, attempts)
			fail(http.StatusConflict, pushErr.Error())
			return
		}
		cfg, hasCfg := readVersionHistoryConfig(realBase)
		if !hasCfg {
			cfg = versionHistoryConfig{Mode: "simple", AutoSave: true}
		}
		cfg.BackupRepo = repoFullName
		cfg.BackupPaused = false
		cfg.LastBackupAt = time.Now().Unix()
		if err := writeVersionHistoryConfig(realBase, cfg); err != nil {
			log.Printf("[VERSION_HISTORY] event=backup_enable workspace=%s repo=%s created=%t attempts=%d outcome=failed reason=config_write_failed", canonical, repoFullName, createdRepo, attempts)
			fail(http.StatusInternalServerError, "Backed up, but could not save backup settings.")
			return
		}
		log.Printf("[VERSION_HISTORY] event=backup_enable workspace=%s repo=%s created=%t attempts=%d outcome=ok", canonical, repoFullName, createdRepo, attempts)
		finish(map[string]any{"backup_synced": true})

	case "version_history_backup_sync":
		if !workspaceGitIsRepo(realBase, realBase) {
			fail(http.StatusConflict, "Turn on Backup & history first.")
			return
		}
		if err := workspaceGitWriteSafe(realBase, realBase); err != nil {
			fail(http.StatusConflict, err.Error())
			return
		}
		if !workspaceGitDeliveryTokenAllowed(r, canonical) {
			fail(http.StatusForbidden, "This connection cannot back up a whole repository.")
			return
		}
		if req.All {
			excludeLargeFilesForVersionHistory(realBase, versionHistoryMaxFileBytes)
			if _, err := workspaceGitRunWrite(ctx, realBase, nil, "add", "-A"); err == nil {
				if _, diffErr := workspaceGitRunWrite(ctx, realBase, nil, "diff", "--cached", "--quiet"); diffErr != nil {
					_, _ = workspaceGitRunWrite(ctx, realBase, authorEnv, "commit", "-q", "--no-gpg-sign", "-m", "Saved before backup")
				}
			}
		}
		target, err := workspaceGitDeliveryResolve(ctx, r, canonical, realBase)
		if err != nil {
			log.Printf("[VERSION_HISTORY] event=backup_sync workspace=%s outcome=failed reason=resolve_failed", canonical)
			fail(http.StatusConflict, err.Error())
			return
		}
		if err := workspaceGitDeliveryPush(ctx, realBase, target); err != nil {
			log.Printf("[VERSION_HISTORY] event=backup_sync workspace=%s repo=%s outcome=failed reason=push_failed", canonical, target.Repository)
			fail(http.StatusConflict, err.Error())
			return
		}
		cfg, hasCfg := readVersionHistoryConfig(realBase)
		if hasCfg {
			cfg.BackupRepo = target.Repository
			cfg.BackupPaused = false
			cfg.LastBackupAt = time.Now().Unix()
			_ = writeVersionHistoryConfig(realBase, cfg)
		}
		log.Printf("[VERSION_HISTORY] event=backup_sync workspace=%s repo=%s outcome=ok", canonical, target.Repository)
		finish(map[string]any{"backup_synced": true})

	default:
		fail(http.StatusBadRequest, "unknown version history op")
	}
}

// maybeAutoSaveVersionHistory creates an automatic restore point after an agent
// turn finishes editing files when the project has Version history with
// auto_save enabled. Fast no-op for all other projects.
func maybeAutoSaveVersionHistory(roots crewroot.Roots, canonical string) {
	realBase, ok := workspaceGitConfined(roots.Files, roots.Files)
	if !ok {
		return
	}
	cfg, hasCfg := readVersionHistoryConfig(realBase)
	// Git mode means the person manages commits themselves (a real developer
	// repo): never add automatic commits to their branch.
	if !hasCfg || !cfg.AutoSave || cfg.Mode == "git" {
		return
	}
	if !workspaceGitIsRepo(realBase, realBase) {
		return
	}
	if err := workspaceGitWriteSafe(realBase, realBase); err != nil {
		return
	}
	unlock := workspaceGitLock(realBase)
	defer unlock()
	ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), workspaceGitRootKey{}, realBase), workspaceGitWriteTimeout)
	defer cancel()

	excludeLargeFilesForVersionHistory(realBase, versionHistoryMaxFileBytes)
	if _, err := workspaceGitRunWrite(ctx, realBase, nil, "add", "-A"); err != nil {
		return
	}
	if _, err := workspaceGitRunWrite(ctx, realBase, nil, "diff", "--cached", "--quiet"); err == nil {
		return
	}
	env := []string{
		"GIT_AUTHOR_NAME=AgentWorks",
		"GIT_AUTHOR_EMAIL=autosave@agentworks.local",
		"GIT_COMMITTER_NAME=AgentWorks",
		"GIT_COMMITTER_EMAIL=autosave@agentworks.local",
	}
	if out, err := workspaceGitRunWrite(ctx, realBase, env, "commit", "-q", "--no-gpg-sign", "-m", "Auto-saved after agent reply"); err != nil {
		log.Printf("[VERSION_HISTORY] event=autosave workspace=%s outcome=failed reason=commit_failed err=%v out=%s", canonical, err, out)
		return
	}
	workspaceGitStatusChanged(realBase)
	markCrewPanelChangesDirty(canonical)
	publishCrewPanelPathChanged(canonical)
}

// versionHistorySafetySave stages everything and commits it when anything
// changed. It reports false only when the safety copy could not be made.
func versionHistorySafetySave(ctx context.Context, realBase string, authorEnv []string, msg string) bool {
	excludeLargeFilesForVersionHistory(realBase, versionHistoryMaxFileBytes)
	if _, err := workspaceGitRunWrite(ctx, realBase, nil, "add", "-A"); err != nil {
		return false
	}
	if _, diffErr := workspaceGitRunWrite(ctx, realBase, nil, "diff", "--cached", "--quiet"); diffErr == nil {
		return true
	}
	if _, err := workspaceGitRunWrite(ctx, realBase, authorEnv, "commit", "-q", "--no-gpg-sign", "-m", msg); err != nil {
		return false
	}
	return true
}
