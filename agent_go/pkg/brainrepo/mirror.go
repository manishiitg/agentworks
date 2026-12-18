package brainrepo

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultSyncCooldown = 60 * time.Second
	gitCloneTimeout     = 3 * time.Minute
	gitFetchTimeout     = 60 * time.Second
)

// RepoStatus describes the local mirror state for one GitHub Knowledge Base repo.
type RepoStatus struct {
	Repo          string `json:"repo"`
	LocalPath     string `json:"local_path"`
	ReadmeSummary string `json:"readme_summary,omitempty"`
	HeadSHA       string `json:"head_sha,omitempty"`
	LastSyncedAt  string `json:"last_synced_at,omitempty"`
	Synced        bool   `json:"synced"`
	FTSDocCount   int    `json:"fts_doc_count,omitempty"`
}

// Manager coordinates local git mirrors, 60s cooldown syncs, and incremental FTS5 index.sqlite updates.
type Manager struct {
	baseDir  string
	cooldown time.Duration

	// RemoteURLOverride optionally maps a normalized "owner/repo" slug to a custom git URL (for tests).
	RemoteURLOverride func(slug string) string

	mu         sync.Mutex
	repoLocks  map[string]*sync.Mutex
	lastSynced map[string]time.Time
}

// NewManager creates a Manager storing mirrors under baseDir (<baseDir>/<owner>__<repo>/{repo/, index.sqlite}).
func NewManager(baseDir string) *Manager {
	return &Manager{
		baseDir:    baseDir,
		cooldown:   defaultSyncCooldown,
		repoLocks:  make(map[string]*sync.Mutex),
		lastSynced: make(map[string]time.Time),
	}
}

func (m *Manager) lockFor(slug string) *sync.Mutex {
	key := strings.ToLower(slug)
	m.mu.Lock()
	defer m.mu.Unlock()
	if l, ok := m.repoLocks[key]; ok {
		return l
	}
	l := &sync.Mutex{}
	m.repoLocks[key] = l
	return l
}

// Status reads cached local mirror status without running git or network calls.
func (m *Manager) Status(slug string) (RepoStatus, error) {
	norm, err := NormalizeRepoSlug(slug)
	if err != nil {
		return RepoStatus{}, err
	}
	repoDir, err := RepoDir(m.baseDir, norm)
	if err != nil {
		return RepoStatus{}, err
	}
	dbPath, err := IndexPath(m.baseDir, norm)
	if err != nil {
		return RepoStatus{}, err
	}
	st := RepoStatus{
		Repo:      norm,
		LocalPath: repoDir,
	}
	if _, err := os.Stat(filepath.Join(repoDir, ".git")); err != nil {
		return st, nil
	}
	if db, err := openIndexDBReadOnly(dbPath); err == nil {
		st.HeadSHA = getMeta(db, "last_indexed_sha")
		st.LastSyncedAt = getMeta(db, "last_synced_at")
		st.ReadmeSummary = getMeta(db, "readme_summary")
		_ = db.QueryRow(`SELECT COUNT(*) FROM docs`).Scan(&st.FTSDocCount)
		_ = db.Close()
	}
	// Require a recorded indexed HEAD SHA so an interrupted/partial .git never reports synced=true.
	st.Synced = st.HeadSHA != ""
	if st.Synced && st.ReadmeSummary == "" {
		st.ReadmeSummary = extractReadmeSummary(repoDir)
	}
	return st, nil
}

// Sync ensures the local mirror exists, pulls latest changes if cooldown expired (or force=true),
// and runs incremental FTS5 indexing if HEAD changed.
func (m *Manager) Sync(ctx context.Context, slug, token string, force bool) (RepoStatus, error) {
	norm, err := NormalizeRepoSlug(slug)
	if err != nil {
		return RepoStatus{}, err
	}
	repoDir, err := RepoDir(m.baseDir, norm)
	if err != nil {
		return RepoStatus{}, err
	}
	dbPath, err := IndexPath(m.baseDir, norm)
	if err != nil {
		return RepoStatus{}, err
	}

	lock := m.lockFor(norm)
	lock.Lock()
	defer lock.Unlock()

	key := strings.ToLower(norm)
	hasClone := false
	if _, err := os.Stat(filepath.Join(repoDir, ".git")); err == nil {
		if sha, headErr := gitHeadSHA(ctx, repoDir); headErr == nil && sha != "" {
			hasClone = true
		} else {
			log.Printf("[BRAIN_REPO] event=partial_clone_cleanup repo=%s reason=missing_head", norm)
		}
	}

	m.mu.Lock()
	last := m.lastSynced[key]
	m.mu.Unlock()

	if hasClone && !force && !last.IsZero() && time.Since(last) < m.cooldown {
		log.Printf("[BRAIN_REPO] event=sync_skipped repo=%s reason=cooldown", norm)
		return m.Status(norm)
	}

	start := time.Now()
	remoteURL := "https://github.com/" + norm + ".git"
	if m.RemoteURLOverride != nil {
		if override := strings.TrimSpace(m.RemoteURLOverride(norm)); override != "" {
			remoteURL = override
		}
	}

	if err := os.MkdirAll(filepath.Dir(repoDir), 0o755); err != nil {
		return RepoStatus{}, err
	}

	if !hasClone {
		_ = os.RemoveAll(repoDir)
		if err := runGit(ctx, gitCloneTimeout, "", token, "clone", "--depth", "1", "--single-branch", remoteURL, repoDir); err != nil {
			// On tokenless local hosts (SSH-key setups), automatically retry over SSH.
			if token == "" && m.RemoteURLOverride == nil {
				_ = os.RemoveAll(repoDir)
				sshURL := "git@github.com:" + norm + ".git"
				if sshErr := runGit(ctx, gitCloneTimeout, "", "", "clone", "--depth", "1", "--single-branch", sshURL, repoDir); sshErr == nil {
					err = nil
				} else {
					err = sshErr
				}
			}
			if err != nil {
				_ = os.RemoveAll(repoDir)
				timedOut := errors.Is(err, context.DeadlineExceeded)
				canceled := errors.Is(err, context.Canceled)
				log.Printf("[BRAIN_REPO] event=sync_failed repo=%s reason=clone_error timeout=%t canceled=%t ms=%d", norm, timedOut, canceled, time.Since(start).Milliseconds())
				if timedOut {
					return RepoStatus{}, fmt.Errorf("clone %s timed out after %s: %w", norm, gitCloneTimeout, context.DeadlineExceeded)
				}
				if canceled {
					return RepoStatus{}, fmt.Errorf("clone %s canceled: %w", norm, context.Canceled)
				}
				return RepoStatus{}, fmt.Errorf("clone %s failed", norm)
			}
		}
	} else {
		if err := runGit(ctx, gitFetchTimeout, repoDir, token, "fetch", "--depth", "1", "origin"); err != nil {
			// If a mirror was cloned with one transport (HTTPS vs SSH) and now authenticates
			// with the other, switch origin URL and retry once.
			if m.RemoteURLOverride == nil {
				altURL := remoteURL
				if token == "" {
					altURL = "git@github.com:" + norm + ".git"
				}
				_ = runGit(ctx, gitFetchTimeout, repoDir, "", "remote", "set-url", "origin", altURL)
				if retryErr := runGit(ctx, gitFetchTimeout, repoDir, token, "fetch", "--depth", "1", "origin"); retryErr == nil {
					err = nil
				} else {
					err = retryErr
				}
			}
			if err != nil {
				timedOut := errors.Is(err, context.DeadlineExceeded)
				canceled := errors.Is(err, context.Canceled)
				log.Printf("[BRAIN_REPO] event=sync_failed repo=%s reason=fetch_error timeout=%t canceled=%t ms=%d", norm, timedOut, canceled, time.Since(start).Milliseconds())
				if timedOut {
					return RepoStatus{}, fmt.Errorf("fetch %s timed out after %s: %w", norm, gitFetchTimeout, context.DeadlineExceeded)
				}
				if canceled {
					return RepoStatus{}, fmt.Errorf("fetch %s canceled: %w", norm, context.Canceled)
				}
				return RepoStatus{}, fmt.Errorf("fetch %s failed", norm)
			}
		}
		if err := runGit(ctx, gitFetchTimeout, repoDir, "", "reset", "--hard", "FETCH_HEAD"); err != nil {
			timedOut := errors.Is(err, context.DeadlineExceeded)
			canceled := errors.Is(err, context.Canceled)
			log.Printf("[BRAIN_REPO] event=sync_failed repo=%s reason=reset_error timeout=%t canceled=%t ms=%d", norm, timedOut, canceled, time.Since(start).Milliseconds())
			if timedOut {
				return RepoStatus{}, fmt.Errorf("reset %s timed out after %s: %w", norm, gitFetchTimeout, context.DeadlineExceeded)
			}
			if canceled {
				return RepoStatus{}, fmt.Errorf("reset %s canceled: %w", norm, context.Canceled)
			}
			return RepoStatus{}, fmt.Errorf("reset %s failed", norm)
		}
	}

	headSHA, err := gitHeadSHA(ctx, repoDir)
	if err != nil {
		return RepoStatus{}, err
	}

	stats, err := indexRepo(ctx, norm, repoDir, dbPath, headSHA)
	if err != nil {
		return RepoStatus{}, err
	}

	now := time.Now()
	m.mu.Lock()
	m.lastSynced[key] = now
	m.mu.Unlock()

	if stats.Skipped {
		log.Printf("[BRAIN_REPO] event=sync_skipped repo=%s sha=%s reason=same_sha ms=%d", norm, shortSHA(headSHA), time.Since(start).Milliseconds())
	} else {
		log.Printf("[BRAIN_REPO] event=sync repo=%s sha=%s changed=%d ms=%d", norm, shortSHA(headSHA), stats.FilesUpdated+stats.FilesDeleted, time.Since(start).Milliseconds())
	}

	st, err := m.Status(norm)
	if err != nil {
		return RepoStatus{
			Repo:          norm,
			LocalPath:     repoDir,
			ReadmeSummary: stats.ReadmeSummary,
			HeadSHA:       headSHA,
			LastSyncedAt:  now.UTC().Format(time.RFC3339),
			Synced:        true,
		}, nil
	}
	if st.HeadSHA == "" {
		st.HeadSHA = headSHA
	}
	if st.LastSyncedAt == "" {
		st.LastSyncedAt = now.UTC().Format(time.RFC3339)
	}
	if st.ReadmeSummary == "" {
		st.ReadmeSummary = stats.ReadmeSummary
	}
	return st, nil
}

// Search syncs (subject to 60s cooldown) and runs SQLite FTS5 full-text search across one or more repos,
// merging and ranking hits into a single top-limit list.
func (m *Manager) Search(ctx context.Context, slugs []string, token, query string, limit int) ([]SearchHit, error) {
	return m.SearchWithTokens(ctx, slugs, func(string) string { return token }, query, limit)
}

// SearchWithTokens runs Search using a per-repo GitHub token resolver so multi-account
// callers can search repositories belonging to different GitHub accounts in one call.
func (m *Manager) SearchWithTokens(ctx context.Context, slugs []string, tokenForRepo func(slug string) string, query string, limit int) ([]SearchHit, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("query is required")
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 30 {
		limit = 30
	}

	var allHits []SearchHit
	var firstErr error
	for _, rawSlug := range slugs {
		norm, err := NormalizeRepoSlug(rawSlug)
		if err != nil {
			continue
		}
		repoToken := ""
		if tokenForRepo != nil {
			repoToken = tokenForRepo(norm)
		}
		if _, syncErr := m.Sync(ctx, norm, repoToken, false); syncErr != nil {
			if firstErr == nil {
				firstErr = syncErr
			}
			// If a local index already exists, still search it rather than failing completely.
			dbPath, _ := IndexPath(m.baseDir, norm)
			if _, statErr := os.Stat(dbPath); statErr != nil {
				continue
			}
		}
		repoDir, err := RepoDir(m.baseDir, norm)
		if err != nil {
			continue
		}
		dbPath, err := IndexPath(m.baseDir, norm)
		if err != nil {
			continue
		}
		hits, err := searchRepoDB(ctx, norm, repoDir, dbPath, query, limit)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		allHits = append(allHits, hits...)
	}

	if len(allHits) == 0 && firstErr != nil {
		return nil, firstErr
	}

	sort.Slice(allHits, func(i, j int) bool {
		if allHits[i].Score != allHits[j].Score {
			return allHits[i].Score > allHits[j].Score
		}
		if allHits[i].Repo != allHits[j].Repo {
			return allHits[i].Repo < allHits[j].Repo
		}
		return allHits[i].Path < allHits[j].Path
	})
	if len(allHits) > limit {
		allHits = allHits[:limit]
	}
	return allHits, nil
}

func runGit(ctx context.Context, timeout time.Duration, dir, token string, args ...string) error {
	if timeout <= 0 {
		timeout = gitFetchTimeout
	}
	gitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	token = strings.TrimSpace(token)
	fullArgs := make([]string, 0, len(args)+4)
	if token != "" {
		basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
		fullArgs = append(fullArgs,
			"-c", "http.extraHeader=AUTHORIZATION: basic "+basic,
			"-c", "credential.helper=",
		)
	}
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(gitCtx, "git", fullArgs...)
	if dir != "" {
		cmd.Dir = dir
	}
	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never")
	if token != "" {
		// Isolate from user/system gitconfig (e.g. url.git@github.com:.insteadOf=https://github.com/)
		// so token-authenticated HTTPS clones/fetches are never rewritten to another account's SSH key.
		env = append(env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	}
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		// Never return raw stderr/args that could contain auth headers.
		if errors.Is(gitCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("git %s timed out: %w", args[0], context.DeadlineExceeded)
		}
		if errors.Is(gitCtx.Err(), context.Canceled) {
			return fmt.Errorf("git %s canceled: %w", args[0], context.Canceled)
		}
		return fmt.Errorf("git %s failed: %w", args[0], err)
	}
	return nil
}

func gitHeadSHA(ctx context.Context, repoDir string) (string, error) {
	gitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(gitCtx, "git", "rev-parse", "HEAD")
	cmd.Dir = repoDir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
