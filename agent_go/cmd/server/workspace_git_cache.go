package server

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
)

// The Changes view asks for every checkout's status when it opens, on window focus and after each file tree reload.
// A Crew folder can hold dozens of agent worktrees, and one git status pass over all of them cost a Mac about 20 s of
// CPU, nearly all of it for checkouts nothing touched (#3220). So each folder the view shows gets one file watcher (the
// tree watcher Team sync uses: FSEvents on a Mac, ReadDirectoryChangesW on Windows) and each checkout keeps its last
// status until the watcher sees a change inside it or its Git folder. Git actions from the app mark their checkout
// changed at once, a checkout unchanged for workspaceGitReuseFor is read again anyway (a missed event heals), and a
// folder nobody asked about for workspaceGitWatchIdle loses its watcher. Systems without a tree watcher (Linux
// servers) read every checkout each time, as before.

const (
	workspaceGitReuseFor  = 30 * time.Minute
	workspaceGitWatchIdle = 10 * time.Minute
	// A create, remove or rename this many folders below the watched folder or less can add or drop a checkout
	// (search depth plus an agent worktree folder like .claude/worktrees/<name>).
	workspaceGitListDepth      = workspaceGitSearchDepth + 3
	workspaceGitIgnoreCacheMax = 2048
)

// workspaceGitWatches: real folder the Changes view shows -> its watch.
var workspaceGitWatches sync.Map

var workspaceGitWatchGen atomic.Uint64

type workspaceGitWatch struct {
	root string
	w    crewTeamWatcher
	gen  uint64 // tells this watch's counters from an earlier, closed watch's

	mu       sync.Mutex
	closed   bool
	lastUsed time.Time
	repos    map[string]*workspaceGitCached // real checkout folder -> its last status

	wideLogAt      time.Time
	dirtySkipLogAt time.Time

	listChanges, listRead uint64 // the checkout list is fresh while these match
	looseChanges          uint64 // bumps on changes outside known checkouts or structural layout edits
	list                  []string
	listMore              bool
	listAt                time.Time
}

type workspaceGitCached struct {
	repo                workspaceGitRepo
	gitDir              string
	common              string
	changes, read       uint64 // Changes view fresh while read == changes
	statusObserved      uint64 // last changes value handed to an in-flight begin()
	statusObservedSet   bool
	snapshotChanges     uint64 // filesnapshots reuse token (excludes upstream refs/remotes)
	snapshotObserved    uint64 // last snapshotChanges value handed to filesnapshots.Token()
	snapshotObservedSet bool
	touchedByEvent      bool // true once a real fs event or git action hits this checkout (#7056)
	at                  time.Time
	has                 bool
	ignored             map[string]bool // working-tree rel paths known gitignored and untracked
	notIgnored          map[string]bool // working-tree rel paths known tracked or not gitignored
	ignoredRescanDir    map[string]bool // working-tree rel dirs known gitignored with zero tracked files
}

// alreadyDirty reports whether both Changes-view status (cached or in-flight)
// and filesnapshots have already been invalidated since they last observed this
// checkout. While true, running git check-ignore on further burst events inside
// this checkout cannot protect any clean state and only stalls the watcher loop.
func (c *workspaceGitCached) alreadyDirty() bool {
	statusDirty := (!c.has || c.read != c.changes) && (!c.statusObservedSet || c.statusObserved != c.changes)
	snapDirty := !c.snapshotObservedSet || c.snapshotObserved != c.snapshotChanges
	return statusDirty && snapDirty
}

func (c *workspaceGitCached) clearIgnoreCache() {
	c.ignored = nil
	c.notIgnored = nil
	c.ignoredRescanDir = nil
}

func (c *workspaceGitCached) rememberIgnoredPath(rel string, ignored bool) {
	if ignored {
		if len(c.ignored) >= workspaceGitIgnoreCacheMax {
			c.ignored = nil
		}
		if c.ignored == nil {
			c.ignored = make(map[string]bool)
		}
		c.ignored[rel] = true
		delete(c.notIgnored, rel)
		return
	}
	if len(c.notIgnored) >= workspaceGitIgnoreCacheMax {
		c.notIgnored = nil
	}
	if c.notIgnored == nil {
		c.notIgnored = make(map[string]bool)
	}
	c.notIgnored[rel] = true
	delete(c.ignored, rel)
}

func (c *workspaceGitCached) rememberIgnoredRescanDir(rel string, ignored bool) {
	if !ignored {
		delete(c.ignoredRescanDir, rel)
		return
	}
	if len(c.ignoredRescanDir) >= workspaceGitIgnoreCacheMax {
		c.ignoredRescanDir = nil
	}
	if c.ignoredRescanDir == nil {
		c.ignoredRescanDir = make(map[string]bool)
	}
	c.ignoredRescanDir[rel] = true
}

// workspaceGitPathIgnored reports whether rel inside git checkout dir is
// gitignored AND untracked (git check-ignore -q without --no-index exits 0
// only for ignored, untracked paths). Any error conservatively returns false.
var workspaceGitPathIgnored = func(dir, rel string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "check-ignore", "-q", "--", rel)
	return cmd.Run() == nil
}

// workspaceGitPathsIgnored checks a batch of working-tree paths inside dir in a
// single git check-ignore -z --stdin subprocess. Returned map contains true for
// paths that are gitignored AND untracked. Any fatal error returns nil so
// callers conservatively treat all paths in the batch as not ignored.
var workspaceGitPathsIgnored = func(dir string, rels []string) map[string]bool {
	if len(rels) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var stdin bytes.Buffer
	for _, rel := range rels {
		stdin.WriteString(rel)
		stdin.WriteByte(0)
	}
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "check-ignore", "-z", "--stdin")
	cmd.Stdin = &stdin
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return map[string]bool{}
		}
		return nil
	}
	ignored := make(map[string]bool, len(rels))
	for _, entry := range bytes.Split(out, []byte{0}) {
		if len(entry) > 0 {
			ignored[string(entry)] = true
		}
	}
	return ignored
}

// workspaceGitDirIgnoredAndUntracked reports whether rel (a directory inside
// git checkout dir) is gitignored AND contains zero tracked files. Any error
// conservatively returns false.
var workspaceGitDirIgnoredAndUntracked = func(dir, rel string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if exec.CommandContext(ctx, "git", "-C", dir, "check-ignore", "-q", "--", rel+"/").Run() != nil {
		return false
	}
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "ls-files", "-z", "--", rel).Output()
	return err == nil && len(out) == 0
}

// workspaceGitWatchFor is the watch of the folder at root, started on first use; nil when this system has no tree
// watcher or the folder cannot be watched. It also closes the watches no one asked for lately.
func workspaceGitWatchFor(root string) *workspaceGitWatch {
	if !crewTeamTreeWatching {
		return nil
	}
	now := time.Now()
	workspaceGitWatches.Range(func(k, v any) bool {
		if w := v.(*workspaceGitWatch); k != root && w.idleSince(now) > workspaceGitWatchIdle {
			workspaceGitWatches.Delete(k)
			w.close()
		}
		return true
	})
	if v, ok := workspaceGitWatches.Load(root); ok {
		w := v.(*workspaceGitWatch)
		w.mu.Lock()
		w.lastUsed = now
		w.mu.Unlock()
		return w
	}
	w := &workspaceGitWatch{root: root, gen: workspaceGitWatchGen.Add(1), lastUsed: now, repos: map[string]*workspaceGitCached{}, listChanges: 1, looseChanges: 1}
	fw, err := newCrewTeamWatcher(root, w)
	if err != nil {
		log.Printf("[WORKSPACE_GIT] event=watch_off reason=%q", err)
		return nil
	}
	w.w = fw
	if prior, loaded := workspaceGitWatches.LoadOrStore(root, w); loaded {
		_ = fw.Close()
		return prior.(*workspaceGitWatch)
	}
	return w
}

func (w *workspaceGitWatch) idleSince(now time.Time) time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	return now.Sub(w.lastUsed)
}

func (w *workspaceGitWatch) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.closed {
		w.closed = true
		_ = w.w.Close()
	}
}

// findRepos is workspaceGitFindRepos, reused until a create, remove or rename near the top of the folder.
func (w *workspaceGitWatch) findRepos() ([]string, bool) {
	w.mu.Lock()
	if w.listRead == w.listChanges && time.Since(w.listAt) < workspaceGitReuseFor {
		list, more := append([]string(nil), w.list...), w.listMore
		w.mu.Unlock()
		return list, more
	}
	token := w.listChanges
	w.mu.Unlock()
	list, more := workspaceGitFindRepos(w.root)
	w.mu.Lock()
	w.list, w.listMore, w.listRead, w.listAt = list, more, token, time.Now()
	w.mu.Unlock()
	return append([]string(nil), list...), more
}

// cached is the checkout's last status while nothing changed in it since it was read.
func (w *workspaceGitWatch) cached(dir string) (workspaceGitRepo, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	c := w.repos[dir]
	if c == nil || !c.has || c.read != c.changes || time.Since(c.at) > workspaceGitReuseFor {
		return workspaceGitRepo{}, false
	}
	return workspaceGitCloneRepo(c.repo), true
}

// begin marks the start of a read of dir; store keeps the result unless a change arrived meanwhile.
func (w *workspaceGitWatch) begin(dir string) uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	c := w.repos[dir]
	if c == nil {
		c = &workspaceGitCached{}
		w.repos[dir] = c
	}
	c.statusObserved = c.changes
	c.statusObservedSet = true
	return c.changes
}

func (w *workspaceGitWatch) store(dir string, token uint64, repo workspaceGitRepo, gitDir, common string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	c := w.repos[dir]
	if c == nil {
		return
	}
	c.repo, c.read, c.at, c.has = workspaceGitCloneRepo(repo), token, time.Now(), true
	c.gitDir, c.common = filepath.Clean(gitDir), filepath.Clean(common)
}

// workspaceGitCloneRepo copies the file list: callers filter it in place. A
// clean checkout keeps an empty list, never null: the Files view reads it.
func workspaceGitCloneRepo(repo workspaceGitRepo) workspaceGitRepo {
	repo.Files = append([]workspaceGitFile{}, repo.Files...)
	return repo
}

// note: a change at name (a full path under the watched folder) makes stale the checkouts it can affect.
// Gitignored, untracked working-tree writes (for example server logs or build caches inside a checkout)
// are skipped so continuous background noise does not invalidate cached Git status or reply snapshots.
func (w *workspaceGitWatch) note(name string, structural bool) {
	w.noteBatch([]crewTreeEvent{{name: name, structural: structural}})
}

// noteBatch processes a whole watcher batch under one lock and batches any
// uncached git check-ignore probes into one subprocess per still-unmarked repo.
func (w *workspaceGitWatch) noteBatch(events []crewTreeEvent) {
	if len(events) == 0 {
		return
	}
	started := time.Now()
	markedStatus := make(map[string]bool)
	markedSnap := make(map[string]bool)
	probesByRepo := make(map[string]map[string]struct{})
	var lastWidePath string
	skippedDirty := 0

	w.mu.Lock()
	for _, ev := range events {
		name := filepath.Clean(ev.name)
		looseBumped := false
		if ev.structural {
			if rel, err := filepath.Rel(w.root, name); err == nil && strings.Count(filepath.ToSlash(rel), "/") < workspaceGitListDepth {
				w.listChanges++
				w.looseChanges++
				looseBumped = true
			}
		}
		insideKnownRepo := false
		evMarked := 0
		for dir, c := range w.repos {
			if workspaceGitUnder(name, dir) || (c.common != "" && workspaceGitUnder(name, c.common)) || (c.gitDir != "" && workspaceGitUnder(name, c.gitDir)) {
				insideKnownRepo = true
				if ev.structural && !looseBumped && (name == dir || filepath.Base(name) == ".git") {
					w.looseChanges++
					looseBumped = true
				}
			}
			affectsStatus, affectsSnap := workspaceGitChangeImpact(dir, c, name)
			if !affectsStatus && !affectsSnap {
				continue
			}
			inGitMeta := (c.common != "" && workspaceGitUnder(name, c.common)) || (c.gitDir != "" && workspaceGitUnder(name, c.gitDir))
			if inGitMeta {
				base := filepath.Base(name)
				if base == "index" || base == "exclude" || base == "config" {
					c.clearIgnoreCache()
				}
				if affectsStatus {
					c.changes++
					markedStatus[dir] = true
					evMarked++
				}
				if affectsSnap {
					c.snapshotChanges++
					c.touchedByEvent = true
					markedSnap[dir] = true
				}
				if markedStatus[dir] && markedSnap[dir] {
					delete(probesByRepo, dir)
				}
				continue
			}
			if filepath.Base(name) == ".gitignore" {
				c.clearIgnoreCache()
				c.changes++
				c.snapshotChanges++
				c.touchedByEvent = true
				markedStatus[dir] = true
				markedSnap[dir] = true
				delete(probesByRepo, dir)
				evMarked++
				continue
			}
			if c.common == "" || name == dir {
				c.changes++
				c.snapshotChanges++
				c.touchedByEvent = true
				markedStatus[dir] = true
				markedSnap[dir] = true
				delete(probesByRepo, dir)
				evMarked++
				continue
			}
			rel, err := filepath.Rel(dir, name)
			if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
				c.changes++
				c.snapshotChanges++
				c.touchedByEvent = true
				markedStatus[dir] = true
				markedSnap[dir] = true
				delete(probesByRepo, dir)
				evMarked++
				continue
			}
			rel = filepath.ToSlash(rel)
			if c.ignored[rel] {
				continue
			}
			// Mark touched on any non-ignored event inside dir even if alreadyDirty()
			// skips redundant git check-ignore probes (#7056).
			c.touchedByEvent = true
			if markedStatus[dir] && markedSnap[dir] {
				continue
			}
			if c.alreadyDirty() {
				skippedDirty++
				continue
			}
			if c.notIgnored[rel] {
				c.changes++
				c.snapshotChanges++
				markedStatus[dir] = true
				markedSnap[dir] = true
				delete(probesByRepo, dir)
				evMarked++
				continue
			}
			set := probesByRepo[dir]
			if set == nil {
				set = make(map[string]struct{})
				probesByRepo[dir] = set
			}
			set[rel] = struct{}{}
		}
		if !looseBumped && (!insideKnownRepo || name == w.root || name == filepath.Join(w.root, ".gitignore")) {
			w.looseChanges++
		}
		if evMarked > 3 {
			lastWidePath = name
		}
	}
	if len(markedStatus) > 3 && lastWidePath != "" {
		w.logWide("change", lastWidePath, len(markedStatus))
	}
	logDirtySkip := skippedDirty >= 32 && len(probesByRepo) == 0 && time.Since(w.dirtySkipLogAt) >= 10*time.Second
	if logDirtySkip {
		w.dirtySkipLogAt = time.Now()
	}
	w.mu.Unlock()

	if len(probesByRepo) == 0 {
		if logDirtySkip {
			log.Printf("[WORKSPACE_GIT] event=watch_batch events=%d probes=0 git_calls=0 marked=%d skipped_dirty=%d elapsed_ms=%d", len(events), len(markedStatus), skippedDirty, time.Since(started).Milliseconds())
		}
		return
	}

	type repoProbeResult struct {
		dir     string
		rels    []string
		ignored map[string]bool
	}
	probeDirs := make([]string, 0, len(probesByRepo))
	for dir := range probesByRepo {
		probeDirs = append(probeDirs, dir)
	}
	sort.Strings(probeDirs)
	probeCount := 0
	gitCalls := 0
	results := make([]repoProbeResult, 0, len(probeDirs))
	for _, dir := range probeDirs {
		set := probesByRepo[dir]
		rels := make([]string, 0, len(set))
		for rel := range set {
			rels = append(rels, rel)
		}
		sort.Strings(rels)
		probeCount += len(rels)
		gitCalls++
		var ignored map[string]bool
		if len(rels) == 1 {
			if workspaceGitPathIgnored(dir, rels[0]) {
				ignored = map[string]bool{rels[0]: true}
			} else {
				ignored = map[string]bool{}
			}
		} else {
			ignored = workspaceGitPathsIgnored(dir, rels)
		}
		results = append(results, repoProbeResult{dir: dir, rels: rels, ignored: ignored})
	}

	w.mu.Lock()
	for _, res := range results {
		c := w.repos[res.dir]
		if c == nil {
			continue
		}
		if res.ignored == nil {
			// Fatal git error: conservatively invalidate without poisoning ignore caches.
			c.changes++
			c.snapshotChanges++
			c.touchedByEvent = true
			markedStatus[res.dir] = true
			markedSnap[res.dir] = true
			continue
		}
		anyNotIgnored := false
		for _, rel := range res.rels {
			isIgnored := res.ignored[rel]
			c.rememberIgnoredPath(rel, isIgnored)
			if !isIgnored {
				anyNotIgnored = true
			}
		}
		if anyNotIgnored {
			c.changes++
			c.snapshotChanges++
			c.touchedByEvent = true
			markedStatus[res.dir] = true
			markedSnap[res.dir] = true
		}
	}
	if len(markedStatus) > 3 && lastWidePath == "" {
		w.logWide("change", filepath.Clean(events[0].name), len(markedStatus))
	}
	w.mu.Unlock()

	elapsed := time.Since(started)
	if gitCalls > 0 && (len(events) > 1 || elapsed >= 50*time.Millisecond) {
		log.Printf("[WORKSPACE_GIT] event=watch_batch events=%d probes=%d git_calls=%d marked=%d skipped_dirty=%d elapsed_ms=%d", len(events), probeCount, gitCalls, len(markedStatus), skippedDirty, elapsed.Milliseconds())
	}
}

// logWide names a change that made several checkouts read again (#3878 proof run: every checkout lost its reuse at
// once), at most every 10 s per watch.
func (w *workspaceGitWatch) logWide(kind, name string, marked int) {
	if time.Since(w.wideLogAt) < 10*time.Second {
		return
	}
	w.wideLogAt = time.Now()
	rel, err := filepath.Rel(w.root, name)
	if err != nil || strings.HasPrefix(rel, "..") {
		rel = filepath.Base(name)
	}
	log.Printf("[WORKSPACE_GIT] event=reread_many kind=%s path=%q checkouts=%d", kind, filepath.ToSlash(rel), marked)
}

// workspaceGitChangeAffects: a change at name can alter the status of the checkout at dir. Inside the checkout's own
// folder it always can. Inside the shared Git folder of its repository only some parts matter: a linked worktree's
// own folder (worktrees/<name>) affects that worktree, a branch ref only the checkouts on that branch or tracking it
// (agents commit and fetch in one repository all the time, and most of a Crew folder's checkouts are its worktrees),
// packed-refs every checkout, and the rest (index, HEAD, config) only its main checkout; objects, logs and FETCH_HEAD
// affect none.
func workspaceGitChangeAffects(dir string, c *workspaceGitCached, name string) bool {
	affectsStatus, _ := workspaceGitChangeImpact(dir, c, name)
	return affectsStatus
}

// workspaceGitChangeImpact separates Changes-view staleness (which includes
// upstream ahead/behind tracking refs) from filesnapshots staleness (which only
// reads HEAD, working-tree dirty files, and remote.origin.url).
func workspaceGitChangeImpact(dir string, c *workspaceGitCached, name string) (affectsStatus, affectsSnapshot bool) {
	if c.common == "" || !workspaceGitUnder(name, c.common) {
		under := workspaceGitUnder(name, dir)
		return under, under
	}
	if c.gitDir != c.common && workspaceGitUnder(name, c.gitDir) {
		return true, true // this linked worktree's own index and HEAD
	}
	rel := filepath.ToSlash(strings.TrimPrefix(strings.TrimPrefix(name, c.common), string(filepath.Separator)))
	first, _, _ := strings.Cut(rel, "/")
	switch first {
	case "objects", "logs", "worktrees", "FETCH_HEAD":
		return false, false
	case "refs":
		ref := strings.TrimSuffix(rel, ".lock")
		r := c.repo
		if r.Detached || r.Branch == "" {
			return false, false
		}
		if ref == "refs/heads/"+r.Branch {
			return true, true
		}
		if r.Upstream != "" && (ref == "refs/remotes/"+r.Upstream || ref == "refs/heads/"+r.Upstream) {
			return true, false
		}
		return false, false
	case "packed-refs":
		return true, true
	}
	same := c.gitDir == c.common
	return same, same
}

func workspaceGitUnder(name, dir string) bool {
	return name == dir || strings.HasPrefix(name, dir+string(filepath.Separator))
}

// rescan: everything below name may have changed. The checkouts at, below or around it are read again; a folder
// that holds no checkout's files (or is completely gitignored with zero tracked files) leaves the others alone.
func (w *workspaceGitWatch) rescan(name string) {
	name = filepath.Clean(name)
	type dirProbe struct {
		dir string
		rel string
	}
	var probes []dirProbe

	w.mu.Lock()
	looseBumped := false
	if rel, err := filepath.Rel(w.root, name); err == nil && strings.Count(filepath.ToSlash(rel), "/") < workspaceGitListDepth {
		w.listChanges++ // a checkout may have been added or removed below it
		w.looseChanges++
		looseBumped = true
	}
	insideKnownRepo := false
	marked := 0
	for dir, c := range w.repos {
		if workspaceGitUnder(name, dir) || (c.common != "" && workspaceGitUnder(name, c.common)) || (c.gitDir != "" && workspaceGitUnder(name, c.gitDir)) {
			insideKnownRepo = true
		}
		affects := workspaceGitUnder(dir, name) || workspaceGitChangeAffects(dir, c, name) ||
			(c.common != "" && workspaceGitUnder(c.common, name)) || (c.gitDir != "" && workspaceGitUnder(c.gitDir, name))
		if !affects {
			continue
		}
		// Only skip a rescan strictly inside a checkout's working tree (not the
		// checkout root or its Git metadata) when that subdirectory is gitignored
		// with no tracked files.
		inGitMeta := (c.common != "" && (workspaceGitUnder(name, c.common) || workspaceGitUnder(c.common, name))) ||
			(c.gitDir != "" && (workspaceGitUnder(name, c.gitDir) || workspaceGitUnder(c.gitDir, name)))
		if !inGitMeta && c.common != "" && name != dir && workspaceGitUnder(name, dir) {
			if rel, err := filepath.Rel(dir, name); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
				rel = filepath.ToSlash(rel)
				if c.ignoredRescanDir[rel] || c.alreadyDirty() {
					continue
				}
				probes = append(probes, dirProbe{dir: dir, rel: rel})
				continue
			}
		}
		c.clearIgnoreCache()
		c.changes++
		c.snapshotChanges++
		marked++
	}
	if !looseBumped && (!insideKnownRepo || name == w.root) {
		w.looseChanges++
	}
	if marked > 3 {
		w.logWide("rescan", name, marked)
	}
	w.mu.Unlock()

	if len(probes) == 0 {
		return
	}
	results := make([]bool, len(probes))
	for i, p := range probes {
		results[i] = workspaceGitDirIgnoredAndUntracked(p.dir, p.rel)
	}
	w.mu.Lock()
	for i, p := range probes {
		c := w.repos[p.dir]
		if c == nil {
			continue
		}
		c.rememberIgnoredRescanDir(p.rel, results[i])
		if !results[i] {
			c.clearIgnoreCache()
			c.changes++
			c.snapshotChanges++
			c.touchedByEvent = true
			marked++
		}
	}
	if marked > 3 {
		w.logWide("rescan", name, marked)
	}
	w.mu.Unlock()
}

// overflow: the system dropped events, so every checkout is read again.
func (w *workspaceGitWatch) overflow() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.listChanges++
	w.looseChanges++
	for _, c := range w.repos {
		c.clearIgnoreCache()
		c.changes++
		c.snapshotChanges++
	}
	w.logWide("dropped_events", w.root, len(w.repos))
}

// workspaceGitListChanged forces a folder's checkout list to be rescanned (for
// example when Version history initializes a new repository inside a non-git folder).
func workspaceGitListChanged(dir string) {
	workspaceGitWatches.Range(func(_, v any) bool {
		w := v.(*workspaceGitWatch)
		w.mu.Lock()
		if workspaceGitUnder(dir, w.root) || workspaceGitUnder(w.root, dir) {
			w.listChanges++
			w.looseChanges++
		}
		w.mu.Unlock()
		return true
	})
}

// workspaceGitStatusChanged marks a checkout, and every checkout sharing its repository, changed: called after a Git
// action from the app so the next status shows it without waiting for the watcher.
func workspaceGitStatusChanged(dir string) {
	workspaceGitWatches.Range(func(_, v any) bool {
		w := v.(*workspaceGitWatch)
		w.mu.Lock()
		if c := w.repos[dir]; c != nil {
			common, marked := c.common, 0
			for _, other := range w.repos {
				if other == c || (common != "" && other.common == common) {
					other.changes++
					other.snapshotChanges++
					other.touchedByEvent = true
					marked++
				}
			}
			if marked > 3 {
				w.logWide("git_action", dir, marked)
			}
		}
		w.mu.Unlock()
		return true
	})
}

// Reply captures share the Changes view's watch (#3878): a checkout nothing touched since a capture read it reuses
// that read. crewSnapshotWatch adapts the watch to filesnapshots.RepoWatch.
type crewSnapshotWatch struct{ w *workspaceGitWatch }

// newCrewSnapshotWatch is the watch for a project folder; nil when this system has no tree watcher (Linux servers),
// so every checkout is read as before.
func newCrewSnapshotWatch(root string) filesnapshots.RepoWatch {
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil
	}
	w := workspaceGitWatchFor(real)
	if w == nil {
		return nil
	}
	return crewSnapshotWatch{w: w}
}

func (c crewSnapshotWatch) Token(dir string) (uint64, bool) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return 0, false
	}
	w := c.w
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || !workspaceGitUnder(real, w.root) {
		return 0, false
	}
	e := w.repos[real]
	if e == nil {
		e = &workspaceGitCached{}
		w.repos[real] = e
	}
	e.snapshotObserved = e.snapshotChanges
	e.snapshotObservedSet = true
	return w.gen<<40 | e.snapshotChanges, true
}

// Touched reports whether a real fs event or git action has ever hit dir since
// watch start; returns true (fail-safe) when dir is unwatched (#7056).
func (c crewSnapshotWatch) Touched(dir string) bool {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return true
	}
	w := c.w
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || !workspaceGitUnder(real, w.root) {
		return true
	}
	e := w.repos[real]
	return e != nil && e.touchedByEvent
}

func (c crewSnapshotWatch) Located(dir, gitDir, common string) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return
	}
	w := c.w
	w.mu.Lock()
	defer w.mu.Unlock()
	if e := w.repos[real]; e != nil && e.common == "" {
		if g, err := filepath.EvalSymlinks(gitDir); err == nil {
			gitDir = g
		}
		if g, err := filepath.EvalSymlinks(common); err == nil {
			common = g
		}
		e.gitDir, e.common = filepath.Clean(gitDir), filepath.Clean(common)
	}
}

func (c crewSnapshotWatch) LooseToken() (uint64, bool) {
	w := c.w
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, false
	}
	return w.gen<<40 | w.looseChanges, true
}

func (c crewSnapshotWatch) Settle() {
	if s, ok := c.w.w.(interface{ settle() }); ok {
		s.settle()
		return
	}
	time.Sleep(100 * time.Millisecond) // Windows reports at once; let its reader note what arrived
}
