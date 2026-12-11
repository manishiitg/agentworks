package filesnapshots

// Reply history uses Git-reported paths inside checkouts and private raw
// snapshots for ordinary files. Project Git stays read-only.
import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Bound metadata and private tree work even when a parent folder contains
// copied projects, migration output or large untracked backup directories.
const maxTurnPaths = 10000

// newCheckoutMaxPaths caps the changed files of a checkout that appeared
// during a reply; above it the checkout is still being created.
const newCheckoutMaxPaths = 1000

var errTurnPathLimit = errors.New("too many files to track for this reply")

func turnFileLimited(stats CaptureStats) bool {
	return strings.HasSuffix(stats.Deferred, "file_limit")
}

type gitTurnRepo struct {
	Label CheckoutLabel `json:"label"`
	Head  string        `json:"head"`
	Dirty []string      `json:"dirty"`
	// gitDir is where Git keeps this checkout's state; not saved.
	gitDir string
}
type turnBlob struct {
	mode   string
	data   []byte
	oid    string
	inline bool // write data inline via fast-import even when oid is precomputed
}

func gitBlobOID(data []byte) string {
	h := sha1.New()
	_, _ = fmt.Fprintf(h, "blob %d\x00", len(data))
	_, _ = h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// Reuse stored blob IDs without reading their bytes back out of private Git.
func (s Store) turnTree(ctx context.Context, ref string) (map[string]turnBlob, error) {
	out, err := s.command(ctx, "ls-tree", "-r", "-z", ref).Output()
	if err != nil {
		return nil, err
	}
	files := map[string]turnBlob{}
	for _, row := range bytes.Split(out, []byte{0}) {
		meta, p, ok := strings.Cut(string(row), "\t")
		fields := strings.Fields(meta)
		if ok && len(fields) == 3 && fields[1] == "blob" {
			files[p] = turnBlob{mode: fields[0], oid: fields[2]}
		}
	}
	return files, nil
}

// The ordinary-file and checkout dirty-path candidates share the existing
// private indexes. Only changed stat entries import bytes; all other versions
// remain blob IDs throughout capture and comparison.
func (s Store) captureTurnFiles(ctx context.Context, ref, boundary string, loose []string, repoPaths map[string][]string, stats *CaptureStats, skippedState map[string]string) (map[string]turnBlob, []string, []string, error) {
	started := time.Now()
	stats.WalkedFiles = len(loose)
	files, omitted, err := s.filterLoosePaths(ctx, loose)
	if err != nil {
		return nil, nil, nil, err
	}
	checkouts := []*checkout{{dir: s.Root, key: "loose", loose: true, files: files}}
	paths := len(files)
	for _, root := range turnKeys(repoPaths) {
		dir := filepath.Join(s.Root, filepath.FromSlash(root))
		c := &checkout{dir: dir, prefix: root, key: checkoutKey(root, dir)}
		unique := map[string]bool{}
		for _, p := range repoPaths[root] {
			if validTurnPath(p) && validTurnPath(turnPath(root, p)) {
				unique[p] = true
			}
		}
		c.files = turnKeys(unique)
		paths += len(c.files)
		checkouts = append(checkouts, c)
	}
	tree, skipped, _, err := s.captureListed(ctx, ref, "", stats, skippedState, maxImportBytes, checkouts, omitted)
	log.Printf("[FILE_SNAPSHOT] phase=reply_capture ref=%s boundary=%s paths=%d walked=%d reused=%d imported_files=%d imported_bytes=%d budget_skipped=%d elapsed_ms=%d success=%t", ref, boundary, paths, len(loose), stats.Reused, stats.Changed, stats.ImportedBytes, stats.BudgetSkipped, time.Since(started).Milliseconds(), err == nil)
	if err != nil {
		return nil, skipped, omitted, err
	}
	blobs, err := s.turnTree(ctx, tree)
	return blobs, skipped, omitted, err
}

// Do not walk checkout contents: Git reports their changed paths. A .git file
// marks a linked worktree too; turnRepos validates it through safegit.CommandIn.
// Worktrees agents keep inside a repository's hidden folders are listed from
// that checkout (nestedWorktrees), the same ones the Git panel shows.
// Ordinary folders have no user Git and use our private before/after copies.
//
// Over the loose-file limit the walk still visits every folder, so checkouts
// further on are found (before #3878 they were skipped), and counts the rest
// for the Git row. That verdict and its checkouts are then reused until the
// project's layout changes (file_limit.go), so later replies skip the walk.
func (s Store) settleWatch(stats *CaptureStats) bool {
	if s.Watch == nil {
		return false
	}
	started := time.Now()
	s.Watch.Settle()
	if stats != nil {
		stats.SettleMS += time.Since(started).Milliseconds()
	}
	return true
}

func (s Store) turnPaths(ctx context.Context, stats *CaptureStats) (dirs, loose []string, err error) {
	return s.turnPathsWithSettled(ctx, stats, false)
}

func (s Store) turnPathsWithSettled(ctx context.Context, stats *CaptureStats, settled bool) (dirs, loose []string, err error) {
	if cached, ok := s.cachedOverLimit(ctx); ok {
		stats.Deferred = "loose_file_limit"
		stats.LimitReused = true
		return cached, nil, nil
	}
	var (
		looseToken uint64
		looseOK    bool
		ignoreSig  string
	)
	if lw, ok := s.Watch.(LooseWatch); ok {
		if !settled {
			s.settleWatch(stats)
		}
		looseToken, looseOK = lw.LooseToken()
		if looseOK {
			ignoreSig = s.ignoreSignature()
			if cachedDirs, cachedLoose, hit := s.reusedLooseWalk(looseToken, ignoreSig); hit {
				return cachedDirs, cachedLoose, nil
			}
		}
	}
	walkStarted := time.Now()
	defer func() { stats.WalkMS = time.Since(walkStarted).Milliseconds() }()

	type walkResult struct {
		dirs     []string
		loose    []string
		deferred string
		err      error
	}
	sfKey := "unwatched"
	if looseOK {
		sfKey = strconv.FormatUint(looseToken, 36) + "\x00" + ignoreSig
	}
	done := s.state().loose.flight.DoChan(sfKey, func() (any, error) {
		walkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		folderSet := s.layoutFolders()
		ignored := s.ignoredFoldersWithLayout(walkCtx, folderSet)
		var outDirs, outLoose []string
		deferred := ""
		files, perFolder := 0, map[string]int{}
		walkErr := filepath.WalkDir(s.Root, func(p string, entry fs.DirEntry, wErr error) error {
			if wErr != nil {
				return wErr
			}
			if err := walkCtx.Err(); err != nil {
				return err
			}
			rel, err := filepath.Rel(s.Root, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if p != s.Root && (excluded(rel, entry.IsDir()) || entry.IsDir() && ignored[rel]) {
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if entry.IsDir() {
				if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil && !staleWorktreeLink(p) {
					// Every checkout in the project counts, worktrees included:
					// agents often edit a worktree while running from the project root.
					outDirs = append(outDirs, p)
					outDirs = append(outDirs, nestedWorktrees(p)...)
					return filepath.SkipDir
				} else if !os.IsNotExist(err) {
					return err
				}
			} else if validTurnPath(rel) {
				files++
				if top, _, nested := strings.Cut(rel, "/"); nested {
					perFolder[top]++
				}
				if len(outLoose) < maxTurnPaths {
					outLoose = append(outLoose, rel)
				} else {
					deferred = "loose_file_limit"
				}
			}
			return nil
		})
		if walkErr == nil {
			s.rememberFileLimit(folderSet, outDirs, files, perFolder)
		}
		if deferred == "loose_file_limit" {
			// An arbitrary prefix cannot be a trustworthy before/after boundary.
			// Continue tracking checkouts, but omit loose files on this boundary.
			outLoose = nil
		} else if walkErr == nil && looseOK {
			s.rememberLooseWalk(looseToken, ignoreSig, outDirs, outLoose)
		}
		return walkResult{dirs: outDirs, loose: outLoose, deferred: deferred, err: walkErr}, nil
	})
	select {
	case res := <-done:
		wr := res.Val.(walkResult)
		if wr.deferred != "" {
			stats.Deferred = wr.deferred
		}
		return slices.Clone(wr.dirs), slices.Clone(wr.loose), wr.err
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

// nestedWorktreeDirs are the hidden folders coding agents keep worktrees in,
// inside the repository (Claude Code: .claude/worktrees). The walk does not
// enter a found checkout, so they are listed from it directly, as the Git
// panel does (workspaceGitNestedWorktreeDirs); before this an edit in one was
// never on the reply card or in the chat's checkouts (2 Dec).
var nestedWorktreeDirs = []string{".worktrees", ".claude/worktrees"}

func nestedWorktrees(dir string) []string {
	var out []string
	for _, rel := range nestedWorktreeDirs {
		parent := filepath.Join(dir, filepath.FromSlash(rel))
		entries, err := os.ReadDir(parent)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			p := filepath.Join(parent, entry.Name())
			if !entry.IsDir() {
				continue
			}
			if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil && !staleWorktreeLink(p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// staleWorktreeLink: dir's .git is a linked-worktree file whose Git record is gone (its main checkout pruned or
// deleted it). Git cannot read it, so treating it as a checkout marked every reply's file changes incomplete
// (GitHub #4535); its files are ordinary files now and are copied like any other folder's.
func staleWorktreeLink(dir string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, ".git"))
	if err != nil || len(raw) > 4096 {
		return false
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
	if !ok {
		return false
	}
	target = strings.TrimSpace(target)
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	_, err = os.Stat(target)
	return os.IsNotExist(err)
}

// turnCandidatePaths uses index/path metadata rather than status, whose refresh
// can hash the same uncommitted file on every reply. A touched-but-unchanged file
// may remain a candidate; the private stat index decides whether bytes changed.
func (s Store) turnCandidatePaths(ctx context.Context, dir, head string) ([]string, error) {
	child, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		mu       sync.Mutex
		paths    = map[string]bool{}
		firstErr error
	)
	recordErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
		mu.Unlock()
	}
	addPath := func(p string) error {
		mu.Lock()
		defer mu.Unlock()
		if firstErr != nil {
			return firstErr
		}
		paths[p] = true
		if len(paths) > maxTurnPaths {
			firstErr = errTurnPathLimit
			cancel()
			return errTurnPathLimit
		}
		return nil
	}
	rawPaths := func(args ...string) error {
		out, err := gitIn(child, s.Root, dir, args...).Output()
		if err != nil {
			return err
		}
		rows := bytes.Split(out, []byte{0})
		for i := 0; i < len(rows) && len(rows[i]) > 0; i += 2 {
			if rows[i][0] != ':' || i+1 >= len(rows) || len(rows[i+1]) == 0 {
				return errors.New("invalid Git path metadata")
			}
			if err := addPath(string(rows[i+1])); err != nil {
				return err
			}
		}
		return nil
	}

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		recordErr(rawPaths("diff-files", "--raw", "--no-renames", "--no-ext-diff", "--no-textconv", "-z", "--"))
	}()
	go func() {
		defer wg.Done()
		if head != "" {
			recordErr(rawPaths("diff-index", "--cached", "--raw", "--no-renames", "--no-ext-diff", "--no-textconv", "-z", head, "--"))
			return
		}
		out, err := gitIn(child, s.Root, dir, "ls-files", "-z").Output()
		if err != nil {
			recordErr(err)
			return
		}
		for _, p := range bytes.Split(out, []byte{0}) {
			if len(p) > 0 {
				if err := addPath(string(p)); err != nil {
					return
				}
			}
		}
	}()
	go func() {
		defer wg.Done()
		cmd := gitIn(child, s.Root, dir, "ls-files", "--others", "--exclude-standard", "-z")
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			recordErr(err)
			return
		}
		if err := cmd.Start(); err != nil {
			recordErr(err)
			return
		}
		reader := bufio.NewReader(pipe)
		var readErr error
		for {
			p, err := reader.ReadString(0)
			if err != nil {
				if err != io.EOF {
					readErr = err
				}
				break
			}
			if err := addPath(strings.TrimSuffix(p, string([]byte{0}))); err != nil {
				readErr = err
				break
			}
		}
		_ = pipe.Close()
		waitErr := cmd.Wait()
		if readErr != nil {
			recordErr(readErr)
		} else if waitErr != nil {
			recordErr(waitErr)
		}
	}()
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return turnKeys(paths), nil
}

// turnRepos reads each checkout's candidate paths. A checkout Git cannot read
// (a broken .git folder, an index the server account cannot open) is skipped
// and named in the log, so one bad checkout never fails the whole reply.
func (s Store) turnRepos(ctx context.Context, dirs []string, stats *CaptureStats) (map[string]gitTurnRepo, map[string]bool, error) {
	out, skipped, _, err := s.turnReposWithSettled(ctx, dirs, stats, false)
	return out, skipped, err
}

func (s Store) turnReposWithSettled(ctx context.Context, dirs []string, stats *CaptureStats, settled bool) (map[string]gitTurnRepo, map[string]bool, map[string]bool, error) {
	// Leave the other half of the boundary for importing and publishing healthy
	// files. One slow checkout must not consume the entire capture deadline.
	budget := 30 * time.Second
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline)/2 < budget {
		budget = time.Until(deadline) / 2
	}
	discovery, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	type result struct {
		root      string
		repo      gitTurnRepo
		untouched bool
		err       error
	}
	results := make([]result, len(dirs))
	roots := make([]string, len(dirs))
	for i, dir := range dirs {
		rel, err := filepath.Rel(s.Root, dir)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, nil, nil, errors.New("checkout outside workspace")
		}
		if rel == "." {
			rel = ""
		}
		root := filepath.ToSlash(rel)
		results[i].root = root
		roots[i] = root
	}
	plans, reusedRepos := s.planRepos(dirs, roots, settled, stats)
	var reused atomic.Int64
	var untouchedCount atomic.Int64
	_ = parallel(len(dirs), func(i int) error {
		started := time.Now()
		token, watched := plans[i].token, plans[i].watched
		if plans[i].skipUntouched {
			results[i].untouched = true
			untouchedCount.Add(1)
			return nil
		}
		if plans[i].reuse {
			results[i].repo = reusedRepos[i]
			reused.Add(1)
			return nil
		}
		repoCtx, stop := context.WithTimeout(discovery, 10*time.Second)
		defer stop()
		var shared bool
		results[i].repo, shared, results[i].err = shareRepoRead(repoCtx, s.Root+"\x00"+dirs[i], func(ctx context.Context) (gitTurnRepo, error) {
			return s.turnRepo(ctx, dirs[i], results[i].root)
		})
		if repoCtx.Err() != nil {
			results[i].err = repoCtx.Err()
		}
		if watched && results[i].err == nil {
			if results[i].repo.gitDir != "" {
				s.Watch.Located(dirs[i], results[i].repo.gitDir, commonGitDir(results[i].repo.gitDir))
			}
			s.rememberRepo(dirs[i], token, results[i].repo)
		}
		log.Printf("[FILE_SNAPSHOT] phase=checkout_discovery dir=%q reason=%s elapsed_ms=%d success=%t shared=%t", results[i].root, plans[i].reason, time.Since(started).Milliseconds(), results[i].err == nil, shared)
		return nil
	})
	stats.ReposReused = int(reused.Load())
	stats.ReposUntouchedSkipped = int(untouchedCount.Load())
	out, skipped, untouched := map[string]gitTurnRepo{}, map[string]bool{}, map[string]bool{}
	count := 0
	for _, r := range results {
		if r.untouched {
			untouched[r.root] = true
			continue
		}
		if count+len(r.repo.Dirty) > maxTurnPaths {
			r.err = errTurnPathLimit
		}
		if errors.Is(r.err, errTurnPathLimit) && stats.Deferred == "" {
			stats.Deferred = "file_limit"
		}
		if r.err != nil {
			skipped[r.root] = true
			log.Printf("[SNAPSHOT] checkout_skipped dir=%q reason=%q", r.root, gitReason(r.err))
		} else {
			out[r.root] = r.repo
			count += len(r.repo.Dirty)
		}
	}
	return out, skipped, untouched, ctx.Err()
}

func (s Store) turnRepo(ctx context.Context, dir, root string) (gitTurnRepo, error) {
	// One call gives the Git folder and the current commit. A checkout with no
	// commits yet prints only the folder and exits 1. This runs for every
	// checkout before and after every reply, so the lookups are kept few.
	meta, err := gitIn(ctx, s.Root, dir, "rev-parse", "--absolute-git-dir", "--verify", "-q", "HEAD").Output()
	lines := strings.Split(strings.TrimSpace(string(meta)), "\n")
	var exit *exec.ExitError
	if lines[0] == "" || (err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1 && len(lines) == 1)) {
		if err == nil {
			err = errors.New("Git did not report the checkout's folder")
		}
		return gitTurnRepo{}, err
	}
	gitdir, head := lines[0], ""
	if len(lines) > 1 {
		head = strings.TrimSpace(lines[1])
	}
	identity, err := checkoutIdentity(gitdir)
	if err != nil {
		return gitTurnRepo{}, err
	}
	var (
		dirty   []string
		candErr error
		remote  []byte
		wg      sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		dirty, candErr = s.turnCandidatePaths(ctx, dir, head)
	}()
	go func() {
		defer wg.Done()
		remote, _ = gitIn(ctx, s.Root, dir, "config", "--get", "remote.origin.url").Output()
	}()
	wg.Wait()
	if candErr != nil {
		return gitTurnRepo{}, candErr
	}
	branch := ""
	if raw, readErr := os.ReadFile(filepath.Join(gitdir, "HEAD")); readErr == nil {
		branch = strings.TrimPrefix(strings.TrimSpace(string(raw)), "ref: refs/heads/")
		if strings.HasPrefix(branch, "ref: ") || branch == head {
			branch = "" // another kind of ref, or a detached commit
		}
	}
	repo := gitTurnRepo{Head: head, Dirty: dirty, gitDir: gitdir, Label: CheckoutLabel{ID: identity, Root: root, Name: filepath.Base(dir), Branch: branch, GitHubRepo: GitHubRepo(string(remote))}}
	if repo.Label.Branch == "" && len(repo.Head) >= 8 {
		repo.Label.Branch = "detached@" + repo.Head[:8]
	}
	return repo, nil
}

// gitReason is the first line of Git's error output (never file contents).
func gitReason(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if line, _, _ := strings.Cut(strings.TrimSpace(string(exit.Stderr)), "\n"); line != "" {
			err = errors.New(line)
		}
	}
	reason := err.Error()
	if len(reason) > 160 {
		reason = reason[:160]
	}
	return reason
}
func turnPath(root, p string) string { return path.Join(root, p) }
func validTurnPath(p string) bool {
	return p != "" && p != "." && !path.IsAbs(p) && path.Clean(p) == p && p != ".." && !strings.HasPrefix(p, "../") && !excluded(p, false)
}

// writeTurnFiles creates a self-contained tree of selected paths, with no
// parent/index/workspace traversal and no attributes or external filters.
func (s Store) writeTurnFiles(ctx context.Context, ref string, files map[string]turnBlob) (string, error) {
	var input bytes.Buffer
	fmt.Fprintf(&input, "commit %s\ncommitter AgentWorks <history@example.com> 0 +0000\ndata 13\nReply changes\ndeleteall\n", ref)
	for _, p := range turnKeys(files) {
		b := files[p]
		if b.oid != "" && !b.inline {
			fmt.Fprintf(&input, "M %s %s %s\n", b.mode, b.oid, gitQuotePath(p))
			continue
		}
		fmt.Fprintf(&input, "M %s inline %s\ndata %d\n", b.mode, gitQuotePath(p), len(b.data))
		input.Write(b.data)
		input.WriteByte('\n')
	}
	input.WriteString("\ndone\n")
	cmd := s.command(ctx, "fast-import", "--quiet", "--force", "--date-format=raw", "--done")
	cmd.Stdin = &input
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("save changed files: %w: %s", err, out)
	}
	out, err := s.command(ctx, "rev-parse", ref).Output()
	return strings.TrimSpace(string(out)), err
}

func (s Store) BeginGitTurn(ctx context.Context, execution string) (Record, error) {
	if r, err := s.read(ID(execution)); err == nil {
		return r, nil
	}
	// Finding checkouts and asking Git what changed only reads the project,
	// so it runs before taking the store's gate: replies in other chats of the
	// same project no longer wait behind it (#3878). The gate guards the
	// private store, which is written below.
	r := Record{ID: ID(execution), ExecutionID: execution, StartedAt: time.Now().UTC(), Status: "capturing", BeforeHeads: map[string]string{}}
	discoveryStarted := time.Now()
	settled := s.settleWatch(&r.BeforeCapture)
	dirs, loose, err := s.turnPathsWithSettled(ctx, &r.BeforeCapture, settled)
	if err != nil {
		return r, err
	}
	var untouchedBefore map[string]bool
	r.GitTurn, _, untouchedBefore, err = s.turnReposWithSettled(ctx, dirs, &r.BeforeCapture, settled)
	r.UntouchedRepos = turnKeys(untouchedBefore)
	r.BeforeCapture.DiscoveryMS = time.Since(discoveryStarted).Milliseconds()
	if err != nil {
		return r, err
	}
	gateStarted := time.Now()
	unlock, err := s.lock(ctx)
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	r.BeforeCapture.GateMS = time.Since(gateStarted).Milliseconds()
	if saved, err := s.read(ID(execution)); err == nil {
		return saved, nil
	}
	if err := s.init(ctx); err != nil {
		return Record{}, err
	}
	// Remember unreadable roots too: recovering one next boundary must not
	// mistake its existing committed files for new work made during this turn.
	for _, dir := range dirs {
		rel, _ := filepath.Rel(s.Root, dir)
		if rel == "." {
			rel = ""
		}
		r.BeforeRepos = append(r.BeforeRepos, filepath.ToSlash(rel))
	}
	paths := map[string][]string{}
	for _, root := range turnKeys(r.GitTurn) {
		repo := r.GitTurn[root]
		r.BeforeHeads[root] = repo.Head
		paths[root] = repo.Dirty
	}
	r.BeforeSkippedState = map[string]string{}
	files, skipped, omitted, err := s.captureTurnFiles(ctx, "refs/turns/"+r.ID+"/cache-before", "before", loose, paths, &r.BeforeCapture, r.BeforeSkippedState)
	if err != nil {
		return r, err
	}
	r.Skipped = append(r.Skipped, skipped...)
	r.Omitted = append(r.Omitted, omitted...)
	r.BeforeCapture.Repos = len(r.GitTurn)
	r.Before, err = s.writeTurnFiles(ctx, "refs/turns/"+r.ID+"/before", files)
	if err != nil {
		return r, err
	}
	return r, s.save(r)
}

func (s Store) FinishGitTurn(ctx context.Context, execution string) (Record, error) {
	if r, err := s.read(ID(execution)); err != nil || r.Status != "capturing" {
		return r, err
	}
	// Discovery reads only the project; see BeginGitTurn.
	var stats CaptureStats
	discoveryStarted := time.Now()
	settled := s.settleWatch(&stats)
	dirs, loose, err := s.turnPathsWithSettled(ctx, &stats, settled)
	if err != nil {
		return Record{}, err
	}
	repos, unreadable, _, err := s.turnReposWithSettled(ctx, dirs, &stats, settled)
	stats.DiscoveryMS = time.Since(discoveryStarted).Milliseconds()
	gateStarted := time.Now()
	unlock, lockErr := s.lock(ctx)
	if lockErr != nil {
		return Record{}, lockErr
	}
	unlocked := false
	defer func() {
		if !unlocked {
			unlock()
		}
	}()
	r, readErr := s.read(ID(execution))
	if readErr != nil || r.Status != "capturing" {
		return r, readErr
	}
	r.AfterCapture = stats
	r.AfterCapture.GateMS = time.Since(gateStarted).Milliseconds()
	if err != nil {
		return r, err
	}
	before, after := map[string]turnBlob{}, map[string]turnBlob{}
	skipped := map[string]bool{}
	for _, p := range r.Skipped {
		skipped[p] = true
	}
	r.Review = &savedReview{Roots: turnKeys(repos), Spans: []reviewSpan{}, IncompleteRoots: turnKeys(unreadable)}
	presentBefore := map[string]bool{}
	for _, root := range r.BeforeRepos {
		presentBefore[root] = true
	}
	untouchedBefore := map[string]bool{}
	for _, root := range r.UntouchedRepos {
		untouchedBefore[root] = true
	}
	previous, err := s.turnTree(ctx, r.Before)
	if err != nil {
		return r, err
	}
	starts := map[string]gitTurnRepo{}
	paths := map[string][]string{}
	changedRoots := map[string]bool{}
	for _, root := range turnKeys(repos) {
		end := repos[root]
		paths[root] = nil
		start, existed := r.GitTurn[root]
		dir := filepath.Join(s.Root, filepath.FromSlash(root))
		// A capped before-walk may have hidden an existing checkout: only a
		// full one says it is new.
		if !existed && !presentBefore[root] && r.BeforeCapture.Deferred != "loose_file_limit" {
			r.MadeRepos = append(r.MadeRepos, s.madeCheckout(ctx, end))
		}
		if !existed && ((presentBefore[root] && !untouchedBefore[root]) || r.BeforeCapture.Deferred == "loose_file_limit") {
			// No trustworthy before-image, including roots hidden by a capped
			// ordinary walk. Never call pre-existing dirty files new reply edits.
			r.Review.IncompleteRoots = append(r.Review.IncompleteRoots, root)
			continue
		}
		if !existed { // A new checkout's existing contents are not edits.
			base, e := startCommit(ctx, s.Root, dir, r.StartedAt, "--until=@"+strconv.FormatInt(r.StartedAt.Unix()-1, 10))
			if e != nil {
				r.Review.IncompleteRoots = append(r.Review.IncompleteRoots, root)
				continue
			}
			start = gitTurnRepo{Head: base}
		}
		candidates := map[string]bool{}
		for _, p := range start.Dirty {
			candidates[p] = true
		}
		for _, p := range end.Dirty {
			candidates[p] = true
		}
		if start.Head != "" && end.Head != "" && start.Head != end.Head {
			// Only the reply's own commits, not what a pull, merge or rebase
			// brought in (own_commits.go).
			own, e := s.ownCommitPaths(ctx, dir, start.Head, end.Head, r.StartedAt)
			if e != nil {
				log.Printf("[FILE_SNAPSHOT] phase=own_commits root=%q err=%v", root, e)
				r.Review.IncompleteRoots = append(r.Review.IncompleteRoots, root)
				continue
			}
			for _, p := range own {
				candidates[p] = true
			}
		}
		if start.Head == "" && end.Head != "" {
			raw, e := gitIn(ctx, s.Root, dir, "ls-tree", "-r", "--name-only", "-z", end.Head).Output()
			if e != nil {
				r.Review.IncompleteRoots = append(r.Review.IncompleteRoots, root)
				continue
			}
			for _, p := range bytes.Split(raw, []byte{0}) {
				if len(p) > 0 {
					candidates[string(p)] = true
				}
			}
		}
		if !existed && len(candidates) > newCheckoutMaxPaths {
			// A checkout that appeared during the reply with thousands of changed
			// files is one being created (another agent's worktree mid-checkout),
			// not this reply's edits. Reading it file by file ran the whole
			// capture out of time (#3878), so it gets no review for this reply.
			log.Printf("[FILE_SNAPSHOT] phase=new_checkout_skipped root=%q paths=%d", root, len(candidates))
			r.Review.IncompleteRoots = append(r.Review.IncompleteRoots, root)
			continue
		}
		if len(candidates) > maxTurnPaths {
			if r.AfterCapture.Deferred == "" {
				r.AfterCapture.Deferred = "file_limit"
			}
			r.Review.IncompleteRoots = append(r.Review.IncompleteRoots, root)
			continue
		}
		starts[root] = start
		paths[root] = turnKeys(candidates)
	}
	r.AfterSkippedState = map[string]string{}
	current, cacheSkipped, omitted, err := s.captureTurnFiles(ctx, "refs/turns/"+r.ID+"/cache-after", "after", loose, paths, &r.AfterCapture, r.AfterSkippedState)
	if err != nil {
		return r, err
	}
	r.Omitted = append(r.Omitted, omitted...)
	for _, p := range cacheSkipped {
		skipped[p] = true
	}
	untouched := s.untouchedSkipped(r)
	for _, root := range turnKeys(starts) {
		start := starts[root]
		dir := filepath.Join(s.Root, filepath.FromSlash(root))
		dirty := map[string]bool{}
		for _, p := range start.Dirty {
			dirty[p] = true
		}
		var cleanPaths []string
		if start.Head != "" {
			for _, p := range paths[root] {
				full := turnPath(root, p)
				if !validTurnPath(p) || !validTurnPath(full) || skipped[full] {
					continue
				}
				if !dirty[p] {
					cleanPaths = append(cleanPaths, p)
				}
			}
		}
		var committed map[string]committedFileResult
		if len(cleanPaths) > 0 {
			committed = s.committedTurnFiles(ctx, dir, start.Head, cleanPaths)
		}
		for _, p := range paths[root] {
			full := turnPath(root, p)
			if !validTurnPath(p) || !validTurnPath(full) || skipped[full] {
				continue
			}
			a, exists := current[full]
			b, present := previous[full]
			if !dirty[p] && start.Head != "" {
				res := committed[p]
				if res.err != nil {
					skipped[full] = true
					continue
				}
				b, present = res.blob, res.present
				if present && b.inline {
					if exists && b.mode == a.mode && b.oid == a.oid {
						// After-capture already holds this exact blob in private Git.
						b.inline = false
						b.data = nil
					} else {
						if r.AfterCapture.ImportedBytes+int64(len(b.data)) > maxImportBytes {
							r.AfterCapture.BudgetSkipped++
							skipped[full] = true
							continue
						}
						r.AfterCapture.ImportedBytes += int64(len(b.data))
						r.AfterCapture.Changed++
					}
				}
			}
			if present != exists || b.mode != a.mode || b.oid != a.oid {
				changedRoots[root] = true
			}
			if present {
				before[full] = b
			}
			if exists {
				after[full] = a
			}
		}
	}

	// The before tree also names deleted ordinary files. Exclude both starting
	// and current checkout roots so creating/switching a checkout cannot make
	// its existing contents look like ordinary-file additions or deletions.
	roots := append([]string(nil), r.BeforeRepos...)
	for _, dir := range dirs {
		rel, _ := filepath.Rel(s.Root, dir)
		if rel == "." {
			rel = ""
		}
		roots = append(roots, filepath.ToSlash(rel))
	}
	ignored := map[string]bool{}
	for _, p := range r.Omitted {
		ignored[p] = true
	}
	// The walk skips folders the project's .gitignore leaves out, so a folder
	// ignored during this reply is simply absent now. Its files are ignored
	// output, not deletions (as when the walk still read them and the ignore
	// filter omitted them).
	nowIgnored := s.ignoredFolders(ctx)
	for p := range previous {
		if _, repo := savedRoot(p, roots); !repo && !ignored[p] && underIgnored(nowIgnored, p) {
			ignored[p] = true
			r.Omitted = append(r.Omitted, p)
		}
	}
	candidates := map[string]bool{}
	for _, p := range append(turnKeys(current), turnKeys(previous)...) {
		if r.BeforeCapture.Deferred == "loose_file_limit" || r.AfterCapture.Deferred == "loose_file_limit" {
			break
		}
		if _, repo := savedRoot(p, roots); !repo && validTurnPath(p) && !ignored[p] {
			candidates[p] = true
		}
	}
	for _, p := range turnKeys(candidates) {
		if skipped[p] {
			continue
		}
		b, present := previous[p]
		a, exists := current[p]
		if present == exists && b.mode == a.mode && b.oid == a.oid {
			continue
		}
		if present {
			before[p] = b
		}
		if exists {
			after[p] = a
		}
	}
	r.Skipped = r.Skipped[:0]
	for _, p := range turnKeys(skipped) {
		if untouched[p] {
			r.Omitted = append(r.Omitted, p)
		} else {
			r.Skipped = append(r.Skipped, p)
		}
	}
	r.Before, err = s.writeTurnFiles(ctx, "refs/turns/"+r.ID+"/before", before)
	if err != nil {
		return r, err
	}
	r.After, err = s.writeTurnFiles(ctx, "refs/turns/"+r.ID+"/after", after)
	if err != nil {
		return r, err
	}
	for _, root := range turnKeys(changedRoots) {
		r.Review.Spans = append(r.Review.Spans, reviewSpan{Checkout: repos[root].Label, Before: r.Before, After: r.After})
	}
	r.Review.ChangedRoots = turnKeys(changedRoots)
	now := time.Now().UTC()
	r.CompletedAt = &now
	s.markSharedTurns(&r)
	r.Status = "complete"
	if len(r.Skipped) > 0 || len(r.Review.IncompleteRoots) > 0 || turnFileLimited(r.BeforeCapture) || turnFileLimited(r.AfterCapture) {
		r.Status = "partial"
	}
	r.AfterCapture.Repos = len(repos)
	r.AfterCapture.Captured = len(after)
	err = s.save(r)
	if err == nil {
		unlock()
		unlocked = true
		s.scheduleMaintenance()
	}
	return r, err
}

type committedFileResult struct {
	blob    turnBlob
	present bool
	err     error
}

// committedTurnFiles resolves clean paths' before-images from head in batched
// Git calls per repo (instead of per-file subprocesses). A clean path's
// committed bytes are a valid before-image only when Git does not transform
// them in the worktree. Never turn a canonicalized blob into Undo.
func (s Store) committedTurnFiles(ctx context.Context, dir, head string, paths []string) map[string]committedFileResult {
	out := make(map[string]committedFileResult, len(paths))
	if len(paths) == 0 {
		return out
	}
	failAll := func(list []string, err error) {
		for _, p := range list {
			out[p] = committedFileResult{err: err}
		}
	}
	auto, _ := gitIn(ctx, s.Root, dir, "config", "--get", "core.autocrlf").Output()
	if a := strings.TrimSpace(string(auto)); a != "" && a != "false" {
		failAll(paths, errors.New("converted worktree bytes unavailable"))
		return out
	}
	attrCmd := gitIn(ctx, s.Root, dir, "check-attr", "-z", "--stdin", "text", "eol", "ident", "filter", "working-tree-encoding")
	attrCmd.Stdin = strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	attrs, err := attrCmd.Output()
	if err != nil {
		failAll(paths, err)
		return out
	}
	fields := bytes.Split(attrs, []byte{0})
	for i := 0; i+2 < len(fields); i += 3 {
		v := string(fields[i+2])
		if v != "unspecified" && v != "unset" {
			out[string(fields[i])] = committedFileResult{err: errors.New("converted worktree bytes unavailable")}
		}
	}
	okPaths := make([]string, 0, len(paths))
	for _, p := range paths {
		if _, failed := out[p]; !failed {
			okPaths = append(okPaths, p)
		}
	}
	if len(okPaths) == 0 {
		return out
	}

	type treeEntry struct {
		mode string
		oid  string
	}
	entries := make(map[string]treeEntry, len(okPaths))
	var uniqueOIDs []string
	seenOID := map[string]bool{}
	const lsChunk = 400
	for start := 0; start < len(okPaths); start += lsChunk {
		end := start + lsChunk
		if end > len(okPaths) {
			end = len(okPaths)
		}
		chunk := okPaths[start:end]
		args := make([]string, 0, 4+len(chunk))
		args = append(args, "ls-tree", "-z", head, "--")
		args = append(args, chunk...)
		raw, lsErr := gitIn(ctx, s.Root, dir, args...).Output()
		if lsErr != nil {
			failAll(chunk, lsErr)
			continue
		}
		for _, row := range bytes.Split(raw, []byte{0}) {
			if len(row) == 0 {
				continue
			}
			meta, p, ok := strings.Cut(string(row), "\t")
			if !ok {
				continue
			}
			mf := strings.Fields(meta)
			if len(mf) != 3 || mf[1] != "blob" {
				out[p] = committedFileResult{err: errors.New("not a regular blob")}
				continue
			}
			entries[p] = treeEntry{mode: mf[0], oid: mf[2]}
			if !seenOID[mf[2]] {
				seenOID[mf[2]] = true
				uniqueOIDs = append(uniqueOIDs, mf[2])
			}
		}
	}
	if len(uniqueOIDs) == 0 {
		return out
	}

	// Check which candidate OIDs already exist in the private snapshot store.
	cachedOID := make(map[string]bool, len(uniqueOIDs))
	checkCmd := s.command(ctx, "cat-file", "--batch-check=%(objecttype) %(objectsize)")
	checkCmd.Stdin = strings.NewReader(strings.Join(uniqueOIDs, "\n") + "\n")
	if checkOut, checkErr := checkCmd.Output(); checkErr == nil {
		lines := strings.Split(strings.TrimSuffix(string(checkOut), "\n"), "\n")
		for i, oid := range uniqueOIDs {
			if i >= len(lines) {
				break
			}
			cf := strings.Fields(lines[i])
			if len(cf) == 2 && cf[0] == "blob" {
				if size, parseErr := strconv.ParseInt(cf[1], 10, 64); parseErr == nil && size <= MaxFileBytes {
					cachedOID[oid] = true
				}
			}
		}
	}

	var missingOIDs []string
	for _, oid := range uniqueOIDs {
		if !cachedOID[oid] {
			missingOIDs = append(missingOIDs, oid)
		}
	}

	fetchedData := make(map[string][]byte, len(missingOIDs))
	oidErr := make(map[string]error)
	if len(missingOIDs) > 0 {
		batchCmd := gitIn(ctx, s.Root, dir, "cat-file", "--batch")
		batchCmd.Stdin = strings.NewReader(strings.Join(missingOIDs, "\n") + "\n")
		stdout, pipeErr := batchCmd.StdoutPipe()
		if pipeErr != nil {
			for _, oid := range missingOIDs {
				oidErr[oid] = pipeErr
			}
		} else if startErr := batchCmd.Start(); startErr != nil {
			for _, oid := range missingOIDs {
				oidErr[oid] = startErr
			}
		} else {
			reader := bufio.NewReader(stdout)
			var streamErr error
			for _, oid := range missingOIDs {
				header, readErr := reader.ReadString('\n')
				if readErr != nil {
					streamErr = readErr
					break
				}
				hf := strings.Fields(strings.TrimSpace(header))
				if len(hf) < 3 || hf[1] != "blob" {
					oidErr[oid] = errors.New("not a regular blob")
					continue
				}
				size, parseErr := strconv.ParseInt(hf[2], 10, 64)
				if parseErr != nil || size < 0 {
					streamErr = errors.New("invalid blob size")
					break
				}
				if size > MaxFileBytes {
					if _, copyErr := io.CopyN(io.Discard, reader, size+1); copyErr != nil {
						streamErr = copyErr
						break
					}
					oidErr[oid] = errors.New("file too large")
					continue
				}
				buf := make([]byte, size)
				if _, readErr := io.ReadFull(reader, buf); readErr != nil {
					streamErr = readErr
					break
				}
				if _, readErr := reader.ReadByte(); readErr != nil {
					streamErr = readErr
					break
				}
				fetchedData[oid] = buf
			}
			_ = stdout.Close()
			waitErr := batchCmd.Wait()
			if streamErr != nil {
				for _, oid := range missingOIDs {
					if _, ok := fetchedData[oid]; !ok && oidErr[oid] == nil {
						oidErr[oid] = streamErr
					}
				}
			} else if waitErr != nil {
				for _, oid := range missingOIDs {
					if _, ok := fetchedData[oid]; !ok && oidErr[oid] == nil {
						oidErr[oid] = waitErr
					}
				}
			}
		}
	}

	for p, entry := range entries {
		if _, failed := out[p]; failed {
			continue
		}
		if cachedOID[entry.oid] {
			out[p] = committedFileResult{blob: turnBlob{mode: entry.mode, oid: entry.oid}, present: true}
			continue
		}
		if err := oidErr[entry.oid]; err != nil {
			out[p] = committedFileResult{err: err}
			continue
		}
		data, ok := fetchedData[entry.oid]
		if !ok {
			out[p] = committedFileResult{err: errors.New("blob unavailable")}
			continue
		}
		out[p] = committedFileResult{
			blob:    turnBlob{mode: entry.mode, oid: gitBlobOID(data), data: data, inline: true},
			present: true,
		}
	}
	return out
}

// untouchedSkipped names paths left out of the before capture (over the size
// or capture limit) whose size, time and type are the same after the reply.
// The reply did not change them, so nothing was lost: they stay out of both
// sides like ignored paths and do not raise the capture-limit warning.
// A rewrite keeping the same size and modification time is not detected; only
// the warning is lost then, since these bytes were never captured anyway. A
// deleted path fails Lstat and stays skipped, so it still warns.
func (s Store) untouchedSkipped(r Record) map[string]bool {
	out := map[string]bool{}
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		return out
	}
	defer root.Close()
	for p, before := range r.BeforeSkippedState {
		now := r.AfterSkippedState[p]
		if now == "" {
			info, e := root.Lstat(p)
			if e != nil {
				continue
			}
			now = skippedFingerprint(info)
		}
		if now == before {
			out[p] = true
		}
	}
	return out
}

// skippedFingerprint is the size/time/type evidence saved for a path whose
// bytes were not captured.
func skippedFingerprint(info os.FileInfo) string {
	return fmt.Sprintf("%d:%d:%d", info.Size(), info.ModTime().UnixNano(), info.Mode())
}

func turnKeys[T any](items map[string]T) []string {
	keys := make([]string, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
