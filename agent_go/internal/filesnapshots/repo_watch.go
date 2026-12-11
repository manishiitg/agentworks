package filesnapshots

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// RepoWatch tells a reply's capture which checkouts may have changed since it
// last read them, so the rest reuse that read instead of asking Git again
// (#3878: a project with ~20 checkouts spent 2-8 s of every reply on Git).
// The server backs it with the Changes view's file watcher (FSEvents on a
// Mac); a nil Watch reads every checkout, as on systems without one.
type RepoWatch interface {
	// Token moves whenever something that can change dir's Git state changes.
	// ok is false when dir is not watched: read it.
	Token(dir string) (token uint64, ok bool)
	// Located names dir's Git folders, so changes there (a commit in a linked
	// worktree) count for it too.
	Located(dir, gitDir, common string)
	// Settle returns once the changes made so far are counted, so an edit
	// just before a boundary is never missed.
	Settle()
}

// LooseWatch is an optional RepoWatch extension reporting a monotonic token
// that advances whenever any file outside known Git checkouts, the root
// .gitignore, or the project's checkout layout may have changed.
type LooseWatch interface {
	LooseToken() (token uint64, ok bool)
}

// RepoTouchWatch is an optional RepoWatch extension reporting whether a real
// filesystem event (not a workspace-wide overflow) has ever landed inside dir.
// Deep nested checkouts (e.g. code/reference/*) with Touched(dir) == false are
// skipped during capture until someone actually edits them (#7056).
type RepoTouchWatch interface {
	Touched(dir string) bool
}

// isNestedSubRepo reports whether rel is a checkout nested at depth >= 2
// outside standard agent worktree folders (.worktrees/, .claude/worktrees/).
func isNestedSubRepo(rel string) bool {
	if rel == "" || !strings.Contains(rel, "/") {
		return false
	}
	wrapped := "/" + rel + "/"
	if strings.Contains(wrapped, "/.worktrees/") || strings.Contains(wrapped, "/.claude/worktrees/") {
		return false
	}
	return true
}

type looseWalkCache struct {
	mu        sync.Mutex
	token     uint64
	ignoreSig string
	dirs      []string
	loose     []string
	at        time.Time
	valid     bool
	flight    singleflight.Group
}

func (s Store) reusedLooseWalk(token uint64, ignoreSig string) (dirs, loose []string, ok bool) {
	c := &s.state().loose
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.valid || c.token != token || c.ignoreSig != ignoreSig || time.Since(c.at) > repoReuseFor {
		return nil, nil, false
	}
	return slices.Clone(c.dirs), slices.Clone(c.loose), true
}

func (s Store) rememberLooseWalk(token uint64, ignoreSig string, dirs, loose []string) {
	c := &s.state().loose
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = token
	c.ignoreSig = ignoreSig
	c.dirs = slices.Clone(dirs)
	c.loose = slices.Clone(loose)
	c.at = time.Now()
	c.valid = true
}

// A checkout unchanged this long is read again anyway, so a missed event heals.
// Only the oldest few are redone per capture: checkouts first read together
// would otherwise all be redone by one reply (#3878 proof run).
const (
	repoReuseFor       = 60 * time.Minute
	repoRedoPerCapture = 1
)

type repoReads struct {
	mu    sync.Mutex
	reads map[string]repoRead
}

type repoRead struct {
	token uint64
	repo  gitTurnRepo
	at    time.Time
}

// reusedRepo is dir's last read while the watcher saw no change in it since;
// at is when that read happened.
func (s Store) reusedRepo(dir string, token uint64) (repo gitTurnRepo, at time.Time, ok bool) {
	c := &s.state().repos
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.reads[dir]
	if !ok {
		return gitTurnRepo{}, time.Time{}, false
	}
	if r.token != token {
		return gitTurnRepo{}, r.at, false
	}
	repo = r.repo
	repo.Dirty = append([]string(nil), r.repo.Dirty...)
	return repo, r.at, true
}

func (s Store) rememberRepo(dir string, token uint64, repo gitTurnRepo) {
	c := &s.state().repos
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reads == nil {
		c.reads = map[string]repoRead{}
	}
	repo.Dirty = append([]string(nil), repo.Dirty...)
	c.reads[dir] = repoRead{token: token, repo: repo, at: time.Now()}
}

// commonGitDir is the repository's shared Git folder: a linked worktree's
// gitdir names it in its commondir file.
func commonGitDir(gitDir string) string {
	raw, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return gitDir
	}
	common := strings.TrimSpace(string(raw))
	if !filepath.IsAbs(common) {
		common = filepath.Join(gitDir, common)
	}
	return filepath.Clean(common)
}

// repoPlan is what one capture does with each checkout: reuse its last read,
// or read it and say why.
type repoPlan struct {
	token         uint64
	watched       bool
	reuse         bool
	skipUntouched bool
	reason        string // new, changed, expired, untouched_nested or unwatched
}

// planRepos decides which checkouts this capture reads (repo_watch.go).
func (s Store) planRepos(dirs, roots []string, settled bool, stats *CaptureStats) ([]repoPlan, []gitTurnRepo) {
	plans, reused := make([]repoPlan, len(dirs)), make([]gitTurnRepo, len(dirs))
	if s.Watch == nil {
		for i := range plans {
			plans[i].reason = "unwatched"
		}
		return plans, reused
	}
	if !settled {
		s.settleWatch(stats)
	}
	touchWatch, hasTouch := s.Watch.(RepoTouchWatch)
	type aged struct {
		i  int
		at time.Time
	}
	var expired []aged
	for i, dir := range dirs {
		token, ok := s.Watch.Token(dir)
		if !ok {
			plans[i].reason = "unwatched"
			continue
		}
		plans[i].token, plans[i].watched = token, true
		if hasTouch && i < len(roots) && isNestedSubRepo(roots[i]) && !touchWatch.Touched(dir) {
			plans[i].skipUntouched = true
			plans[i].reason = "untouched_nested"
			continue
		}
		repo, at, hit := s.reusedRepo(dir, token)
		switch {
		case hit:
			plans[i].reuse, reused[i] = true, repo
			if time.Since(at) > repoReuseFor {
				expired = append(expired, aged{i, at})
			}
		case at.IsZero():
			plans[i].reason = "new"
		default:
			plans[i].reason = "changed"
		}
	}
	sort.Slice(expired, func(a, b int) bool { return expired[a].at.Before(expired[b].at) })
	for n, e := range expired {
		if n == repoRedoPerCapture {
			break
		}
		plans[e.i].reuse, plans[e.i].reason = false, "expired"
	}
	return plans, reused
}
