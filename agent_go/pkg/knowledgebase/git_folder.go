package knowledgebase

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// GitFolder is Brain's folder as a Git working folder: the Brain chat (and its terminal) run git there normally
// (PLAT-633). Credentials never touch the folder: its credential helper reads the token from BRAIN_GIT_TOKEN, which
// the server puts in that shell's environment from the platform secret named by PATSecret.
type GitFolder struct {
	Path      string
	Remote    string
	Branch    string
	Username  string
	PATSecret string
}

// GitTokenEnv is the environment variable the folder's credential helper reads.
const GitTokenEnv = "BRAIN_GIT_TOKEN"

func (s *Service) GitFolder() (GitFolder, error) {
	d, err := s.configuredBackupDestination()
	if err != nil {
		return GitFolder{Path: s.live}, err
	}
	branch := d.Branch
	if branch == "" {
		branch = s.cfg.BackupBranch
	}
	return GitFolder{Path: s.live, Remote: d.Remote, Branch: branch, Username: d.Username, PATSecret: d.PATSecret}, nil
}

// GitToken resolves the backup token: through the server's secret resolver when the backup names a secret, otherwise
// the token an administrator saved with the backup setup (stored encrypted). Empty when none is configured.
func (s *Service) GitToken(f GitFolder) string {
	if f.PATSecret != "" {
		if s.cfg.SecretResolver == nil {
			return ""
		}
		token, _ := s.cfg.SecretResolver(f.PATSecret)
		return token
	}
	d, err := s.configuredBackupDestination()
	if err != nil || d.EncryptedPAT == "" {
		return ""
	}
	token, err := s.decryptBackupPAT(d)
	if err != nil {
		return ""
	}
	return token
}

// EnsureGitRepository makes Brain's folder a Git repository whose origin is the configured remote. It is idempotent
// and never commits, fetches or pushes: those are the person's (or their chat's) to run.
func (s *Service) EnsureGitRepository(ctx context.Context) (GitFolder, error) {
	f, err := s.GitFolder()
	if err != nil {
		return f, err
	}
	if missing := gitMissing(); missing != nil {
		return f, missing
	}
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = s.live
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			return kbErr("GIT_FAILED", "git "+args[0]+" in "+s.live+": "+err.Error()+": "+strings.TrimSpace(string(out)))
		}
		return nil
	}
	if _, err := os.Stat(filepath.Join(s.live, ".git")); os.IsNotExist(err) {
		if err := run("init", "-q", "-b", f.Branch); err != nil {
			return f, err
		}
	}
	// Brain's own bookkeeping files are not content.
	exclude := filepath.Join(s.live, ".git", "info", "exclude")
	// Brain's bookkeeping and the hidden folders a shell leaves at the top (.cache, .tmp, .sandbox-cache) are not content.
	if b, _ := os.ReadFile(exclude); !strings.Contains(string(b), "/.*") {
		if err := os.MkdirAll(filepath.Dir(exclude), 0o700); err != nil {
			return f, err
		}
		if err := os.WriteFile(exclude, append(b, []byte("\n.kb-registry.json\n/.*\n")...), 0o600); err != nil {
			return f, err
		}
	}
	helper := `!f() { test "$1" = get || exit 0; printf 'username=%s\npassword=%s\n' "${BRAIN_GIT_USERNAME:-x-access-token}" "$` + GitTokenEnv + `"; }; f`
	// The empty helper first clears system helpers (Homebrew's osxkeychain), so git never stores this token in the
	// person's keychain.
	if err := run("config", "--replace-all", "credential.helper", ""); err != nil {
		return f, err
	}
	if err := run("config", "--add", "credential.helper", helper); err != nil {
		return f, err
	}
	if f.Remote != "" {
		if run("remote", "get-url", "origin") != nil {
			err = run("remote", "add", "origin", f.Remote)
		} else {
			err = run("remote", "set-url", "origin", f.Remote)
		}
		if err != nil {
			return f, err
		}
	}
	// History starts complete: anything saved before it existed is committed now.
	s.recordHistory("brain", "Brain as of "+time.Now().UTC().Format("2006-01-02 15:04 UTC"))
	return f, nil
}

// CanEditWholeBrain reports whether p is Owner of Brain's root: only they get Brain's raw folder, since a shell there
// bypasses every folder role.
func (s *Service) CanEditWholeBrain(p Principal) bool { return s.effectiveRaw(p, "") >= roleOwner }

// CanReadSomewhere reports whether p has any folder role (administrators always do): Company apps offers Brain to
// them, and asks an administrator for access otherwise.
func (s *Service) CanReadSomewhere(p Principal) bool {
	if p.IsAdmin {
		return true
	}
	// Live folders only, through the same effective roles every read uses (a removed folder's grant doesn't count).
	folders, err := s.registries()
	if err != nil {
		return false
	}
	for _, folder := range folders {
		if s.effective(p, folder.Path) >= roleReader {
			return true
		}
	}
	return false
}

// CanWriteSomewhere reports whether p is Editor or Owner of at least one folder (administrators always are). Only
// writers and Owners get the Brain chat and its folder; Readers see Brain's files in the Brain tab (owner, 2026-10-06).
func (s *Service) CanWriteSomewhere(p Principal) bool {
	if p.IsAdmin {
		return true
	}
	if s.effective(p, "") >= roleEditor {
		return true
	}
	folders, err := s.registries()
	if err != nil {
		return false
	}
	for _, folder := range folders {
		if s.effective(p, folder.Path) >= roleEditor {
			return true
		}
	}
	return false
}

// PromptFolderSummary returns a compact, deterministic, cache-safe list of
// readable Brain folder paths (up to maxDepth, capped at maxFolders) along with
// whether p can read or write any folder. It reads only directory entries (no
// file reads, no JSON parsing, and no volatile note counts) so routine Brain
// edits never invalidate LLM prompt caches.
func (s *Service) PromptFolderSummary(p Principal, maxDepth, maxFolders int) (folders []string, total int, canRead bool, canWrite bool) {
	if maxDepth < 1 {
		maxDepth = 2
	}
	if maxFolders < 1 {
		maxFolders = 12
	}
	if rootRole := s.effective(p, ""); rootRole >= roleReader {
		canRead = true
		if rootRole >= roleEditor {
			canWrite = true
		}
	}
	readable := map[string]bool{}
	var walk func(absDir, relDir string, depth int)
	walk = func(absDir, relDir string, depth int) {
		if depth > maxDepth {
			return
		}
		entries, err := os.ReadDir(absDir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
				continue
			}
			childRel := name
			if relDir != "" {
				childRel = relDir + "/" + name
			}
			role := s.effective(p, childRel)
			if role >= roleReader {
				canRead = true
				readable[childRel] = true
				if role >= roleEditor {
					canWrite = true
				}
			}
			if depth < maxDepth {
				walk(filepath.Join(absDir, name), childRel, depth+1)
			}
		}
	}
	walk(s.live, "", 1)
	if len(readable) == 0 {
		return nil, 0, canRead, canWrite
	}
	hasReadableChild := map[string]bool{}
	for path := range readable {
		if idx := strings.LastIndex(path, "/"); idx > 0 {
			hasReadableChild[path[:idx]] = true
		}
	}
	for path := range readable {
		if hasReadableChild[path] {
			continue
		}
		folders = append(folders, path)
	}
	sort.Strings(folders)
	total = len(folders)
	if len(folders) > maxFolders {
		folders = folders[:maxFolders]
	}
	return folders, total, canRead, canWrite
}
