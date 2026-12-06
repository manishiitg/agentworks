// Package crewroot resolves server-owned Crew storage bindings. Virtual Crew
// identities stay stable; a user's folder never supplies routing or ownership.
package crewroot

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const FilesSegment = "_files"
const PrivateDirectory = "_system/crew-data"

type Roots struct {
	ID, Owner, Virtual        string
	DatabaseRoot              string
	Files, Resources, Private string
	// Automation is the Crew's .agentworks/ folder: workflow definitions and
	// code, runs, the database, knowledge and (in settings/) the automation
	// records. On a laptop it is the resource root itself.
	Automation string
	Local      bool
}

type Record struct {
	Product      string `json:"product"`
	Folder       string `json:"folder"`
	Owner        string `json:"owner_id"`
	ID           string `json:"project_id"`
	LocalRoot    string `json:"local_root,omitempty"`
	DatabaseRoot string `json:"database_root,omitempty"`
}

// StateRoot matches the app's private-state selection, including desktop starts
// which do not set AGENTWORKS_STATE_ROOT explicitly.
func StateRoot() (string, error) {
	if p := strings.TrimSpace(os.Getenv("AGENTWORKS_STATE_ROOT")); p != "" {
		if !filepath.IsAbs(p) {
			return "", fmt.Errorf("AGENTWORKS_STATE_ROOT must be absolute")
		}
		return filepath.Clean(p), nil
	}
	if p := strings.TrimSpace(os.Getenv("RUNLOOP_USER_DATA_DIR")); p != "" {
		if !filepath.IsAbs(p) {
			return "", fmt.Errorf("RUNLOOP_USER_DATA_DIR must be absolute")
		}
		return filepath.Join(p, "state"), nil
	}
	p, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(p, "AgentWorks", "state"), nil
}

// records returns an immutable snapshot of server-owned routing/ownership data.
// Callers MUST NOT mutate this map; use request-local copies for derived state.
func records() (map[string]Record, error) {
	state, err := StateRoot()
	if err != nil {
		return nil, err
	}
	return registryRecords(filepath.Join(state, "ownership", "projects.json"))
}

// Removal accepts absent directories after a partial cleanup, but an existing
// parent must still be the original directory, never a replacement symlink.
// ErrCrewFolderMissing: a registered Crew whose folder no longer exists. It wraps fs.ErrNotExist so readers
// answer "file does not exist" instead of a server error.
var ErrCrewFolderMissing = fmt.Errorf("the project folder no longer exists: %w", fs.ErrNotExist)

func unchangedDirectory(dir string, allowMissing bool) error {
	_, err := unchangedDirectoryExists(dir, allowMissing)
	return err
}

// unchangedDirectoryExists verifies dir (or, when allowMissing is true, its
// nearest existing ancestor) is a real directory with no symlink along its path.
// It returns exists=true only when dir itself existed on disk and passed.
func unchangedDirectoryExists(dir string, allowMissing bool) (bool, error) {
	for current := dir; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err == nil {
			real, evalErr := filepath.EvalSymlinks(current)
			if evalErr != nil || real != current || !info.IsDir() {
				return false, fmt.Errorf("the project folder is unavailable or has changed; restore its original folder")
			}
			return current == dir, nil
		}
		if !allowMissing && os.IsNotExist(err) {
			// A deleted Crew still in the registry: its files are simply not there (#4105).
			return false, ErrCrewFolderMissing
		}
		if !allowMissing || !os.IsNotExist(err) || filepath.Dir(current) == current {
			return false, fmt.Errorf("the project folder is unavailable or has changed; restore its original folder")
		}
	}
}

// PrivateRoot is selected only from a server-owned registry record.
func PrivateRoot(docs, id string) (string, error) {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
		return "", fmt.Errorf("invalid project identity")
	}
	return filepath.Join(docs, filepath.FromSlash(PrivateDirectory), id), nil
}

func (q *Resolver) resolveRealDocs() (string, error) {
	q.mu.Lock()
	cached := q.realDocs
	q.mu.Unlock()
	if cached != "" {
		return cached, nil
	}
	realDocs, err := filepath.EvalSymlinks(q.docs)
	if err != nil {
		return "", err
	}
	q.mu.Lock()
	q.realDocs = realDocs
	q.mu.Unlock()
	return realDocs, nil
}

func (q *Resolver) recordUnchanged(dir string) {
	q.mu.Lock()
	if q.unchangedOK == nil {
		q.unchangedOK = make(map[string]bool)
	}
	q.unchangedOK[dir] = true
	if q.realRoots == nil {
		q.realRoots = make(map[string]string)
	}
	q.realRoots[dir] = dir
	q.mu.Unlock()
}

func rootsForOperation(docs string, r Record, allowMissing bool) (Roots, error) {
	return (&Resolver{docs: docs, allowMissing: allowMissing}).rootsForOperation(r)
}

func (q *Resolver) rootsForOperation(r Record) (Roots, error) {
	if r.Product != "work" || r.Owner == "" || r.Folder == "" || strings.ContainsAny(r.Folder, "/\\") || strings.HasPrefix(r.Folder, ".") {
		return Roots{}, fmt.Errorf("invalid project binding")
	}
	realDocs, err := q.resolveRealDocs()
	if err != nil {
		return Roots{}, err
	}
	private, err := PrivateRoot(realDocs, r.ID)
	if err != nil {
		return Roots{}, err
	}
	files := filepath.Join(realDocs, "Crew", r.Folder)
	resources := files
	if r.LocalRoot != "" {
		if !strings.EqualFold(strings.TrimSpace(os.Getenv("AGENTWORKS_DEPLOYMENT_MODE")), "local") || !filepath.IsAbs(r.LocalRoot) {
			return Roots{}, fmt.Errorf("local project binding is unavailable on this server")
		}
		files = filepath.Clean(r.LocalRoot)
		resources = filepath.Join(files, ".agentworks")
	}
	sync, err := ReadSync(r.ID)
	if err != nil {
		return Roots{}, err
	}
	if sync != nil && sync.Side == "server" && sync.SplitFiles {
		files = filepath.Join(files, FilesSegment)
	}
	dirs := []string{files}
	if resources != files {
		dirs = append(dirs, resources)
	}
	for _, dir := range dirs {
		crewrootMetrics.unchangedChecked.Add(1)
		exists, err := unchangedDirectoryExists(dir, q.allowMissing)
		if err != nil {
			return Roots{}, err
		}
		if exists {
			q.recordUnchanged(dir)
		}
	}
	// The private root holds only chats and program runtime (PLAT-746-924), so a
	// Crew may not have one yet: it is made on first use, like .agentworks.
	if _, statErr := os.Lstat(private); os.IsNotExist(statErr) && !q.allowMissing {
		if _, err := EnsurePrivateRoot(realDocs, r.ID, files); err != nil {
			return Roots{}, err
		}
	}
	crewrootMetrics.unchangedChecked.Add(1)
	if exists, err := unchangedDirectoryExists(private, q.allowMissing); err != nil {
		return Roots{}, err
	} else if exists {
		q.recordUnchanged(private)
	}
	if r.DatabaseRoot != "" {
		parts := strings.Split(r.DatabaseRoot, "/")
		if len(parts) != 3 || parts[2] != "db" || !validRuntimeRoot(strings.Join(parts[:2], "/"), parts[1]) {
			return Roots{}, fmt.Errorf("invalid Crew database root")
		}
	}
	// A laptop Crew's .agentworks is its resource root; a server copy of a laptop
	// Crew mirrors it there too. A Crew that lives only on a server keeps it in
	// its folder.
	automation := filepath.Join(files, AutomationFolder)
	if r.LocalRoot != "" || files != resources {
		automation = resources
	}
	out := Roots{DatabaseRoot: r.DatabaseRoot, ID: r.ID, Owner: r.Owner, Virtual: "Crew/" + r.Folder, Files: files, Resources: resources, Private: private, Automation: automation, Local: r.LocalRoot != ""}
	if !q.allowMissing {
		if err := out.EnsureAutomation(); err != nil {
			return Roots{}, err
		}
	}
	return out, nil
}

type cachedExecutable struct {
	layout ExecutableLayout
	found  bool
	err    error
}

type reverseEntry struct {
	rec       Record
	managed   string
	private   string
	localRoot string
}

// Resolver keeps resolved roots within one request. Registry records come from
// an immutable, stat-validated snapshot; each path still receives current
// per-file containment checks. Resolver is safe for concurrent use by
// goroutines sharing one request context.
type Resolver struct {
	mu           sync.Mutex
	docs         string
	realDocs     string
	records      map[string]Record
	roots        map[string]Roots
	execCache    map[string]cachedExecutable
	unchangedOK  map[string]bool
	realRoots    map[string]string
	revBuilt     bool
	revEntries   []reverseEntry
	revCrewBase  string
	revPrivBase  string
	revHasLocal  bool
	allowMissing bool
}

func NewResolver(docs string) (*Resolver, error) {
	all, err := records()
	if err != nil {
		return nil, err
	}
	return &Resolver{
		docs:        docs,
		records:     all,
		roots:       make(map[string]Roots),
		execCache:   make(map[string]cachedExecutable),
		unchangedOK: make(map[string]bool),
		realRoots:   make(map[string]string),
	}, nil
}

// NewReadResolver maps existing file paths without provisioning the Crew's
// settings or private records. Its caller checks that the final file exists.
func NewReadResolver(docs string) (*Resolver, error) {
	q, err := NewResolver(docs)
	if err != nil {
		return nil, err
	}
	q.allowMissing = true
	return q, nil
}

func (q *Resolver) root(rec Record) (Roots, error) {
	q.mu.Lock()
	r, ok := q.roots[rec.ID]
	q.mu.Unlock()
	if ok {
		crewrootMetrics.rootsReused.Add(1)
		return r, nil
	}
	crewrootMetrics.rootsLoaded.Add(1)
	r, err := q.rootsForOperation(rec)
	if err == nil {
		q.mu.Lock()
		if q.roots == nil {
			q.roots = make(map[string]Roots)
		}
		q.roots[rec.ID] = r
		q.mu.Unlock()
	}
	return r, err
}

// Lookup accepts the stable virtual project root, never an absolute input.
func Lookup(docs, virtual string) (Roots, bool, error) { return lookup(docs, virtual, false) }

// LookupForRemoval is deliberately separate from access resolution: an absent
// tree can be removed from the registry but must never grant file access.
func LookupForRemoval(docs, virtual string) (Roots, bool, error) { return lookup(docs, virtual, true) }

func lookup(docs, virtual string, allowMissing bool) (Roots, bool, error) {
	parts := strings.Split(filepath.ToSlash(virtual), "/")
	if len(parts) < 2 || !strings.EqualFold(parts[0], "Crew") {
		return Roots{}, false, nil
	}
	q, err := NewResolver(docs)
	if err != nil {
		return Roots{}, false, err
	}
	q.allowMissing = allowMissing
	return q.Lookup(virtual)
}

func (q *Resolver) Lookup(virtual string) (Roots, bool, error) {
	parts := strings.Split(filepath.ToSlash(virtual), "/")
	if len(parts) < 2 || !strings.EqualFold(parts[0], "Crew") {
		return Roots{}, false, nil
	}
	all := q.records
	r, ok := all["work/"+parts[1]]
	if !ok {
		for _, candidate := range all {
			if candidate.Product == "work" && strings.EqualFold(candidate.Folder, parts[1]) {
				r, ok = candidate, true
				break
			}
		}
	}
	if !ok {
		return Roots{}, false, nil
	}
	if parts[0] != "Crew" || parts[1] != r.Folder {
		return Roots{}, true, fmt.Errorf("use the issued project path with its original capitalization")
	}
	out, err := q.root(r)
	return out, true, err
}

func (r Roots) FilesPath() string {
	if !r.SeparateFiles() {
		return r.Virtual
	}
	return r.Virtual + "/" + FilesSegment
}

// ResourcePathRoot is the physical root a Crew-relative path joins onto:
// chats and program runtime stay private; automation records sit in
// .agentworks/settings/; runs, the database, plans and knowledge in
// .agentworks/; everything else in the resource root.
func (r Roots) ResourcePathRoot(rel string) string {
	switch {
	case chatPrivatePath(rel):
		return r.Private
	case settingsPath(rel):
		return r.SettingsDir()
	case automationDataPath(rel), platformScriptPath(rel):
		return r.Automation
	}
	return r.Resources
}

func Within(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ResolveContained follows existing parents without allowing an outside link.
// The unresolved suffix is kept for creates. The issued root itself must exist.
func ResolveContained(root, rel string) (string, error) {
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("use a path relative to this project")
	}
	for _, p := range strings.Split(filepath.ToSlash(rel), "/") {
		if p == ".." {
			return "", fmt.Errorf("path leaves the project folder")
		}
	}
	target := filepath.Join(root, filepath.FromSlash(rel))
	if !Within(root, target) {
		return "", fmt.Errorf("path leaves the project folder")
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	current := target
	for {
		if _, err := os.Lstat(current); err == nil {
			real, err := filepath.EvalSymlinks(current)
			if err != nil || !Within(realRoot, real) {
				return "", fmt.Errorf("path links outside the project folder")
			}
			return target, nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
		if current == root {
			return "", fmt.Errorf("project folder is unavailable")
		}
		current = filepath.Dir(current)
	}
}

func (q *Resolver) resolveContained(root, rel string) (string, error) {
	target, _, err := q.resolveContainedWithReal(root, rel)
	return target, err
}

func (q *Resolver) resolveContainedWithReal(root, rel string) (string, string, error) {
	target := root
	if rel != "" {
		target = filepath.Join(root, filepath.FromSlash(rel))
	}
	if !Within(root, target) {
		return "", "", fmt.Errorf("path leaves the project folder")
	}
	q.mu.Lock()
	realRoot, ok := q.realRoots[root]
	q.mu.Unlock()
	if !ok {
		var err error
		realRoot, err = filepath.EvalSymlinks(root)
		if err != nil {
			return "", "", err
		}
		q.mu.Lock()
		if q.realRoots == nil {
			q.realRoots = make(map[string]string)
		}
		q.realRoots[root] = realRoot
		q.mu.Unlock()
	}
	current := target
	for {
		if _, err := os.Lstat(current); err == nil {
			real, err := filepath.EvalSymlinks(current)
			if err != nil || !Within(realRoot, real) {
				return "", "", fmt.Errorf("path links outside the project folder")
			}
			return target, real, nil
		} else if !os.IsNotExist(err) {
			return "", "", err
		}
		if current == root {
			return "", "", fmt.Errorf("project folder is unavailable")
		}
		current = filepath.Dir(current)
	}
}

func (q *Resolver) checkUnchanged(root string) error {
	q.mu.Lock()
	ok := q.unchangedOK[root]
	q.mu.Unlock()
	if ok {
		crewrootMetrics.unchangedReused.Add(1)
		return nil
	}
	crewrootMetrics.unchangedChecked.Add(1)
	if err := unchangedDirectory(root, false); err != nil {
		return err
	}
	q.recordUnchanged(root)
	return nil
}

func (q *Resolver) initReverseIndex() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.revBuilt {
		return nil
	}
	q.revCrewBase = filepath.Join(q.docs, "Crew")
	q.revPrivBase = filepath.Join(q.docs, filepath.FromSlash(PrivateDirectory))
	entries := make([]reverseEntry, 0, len(q.records))
	for _, rec := range q.records {
		if rec.Product != "work" {
			continue
		}
		private, err := PrivateRoot(q.docs, rec.ID)
		if err != nil {
			return err
		}
		if rec.LocalRoot != "" {
			q.revHasLocal = true
		}
		entries = append(entries, reverseEntry{
			rec:       rec,
			managed:   filepath.Join(q.docs, "Crew", rec.Folder),
			private:   private,
			localRoot: rec.LocalRoot,
		})
	}
	q.revEntries = entries
	q.revBuilt = true
	return nil
}

func checkNoParentTraversal(virtual string) error {
	for _, part := range strings.Split(filepath.ToSlash(virtual), "/") {
		if part == ".." {
			return fmt.Errorf("path leaves the project folder")
		}
	}
	return nil
}

func mayBeCrewOrExecutableVirtual(virtual string) bool {
	slash := filepath.ToSlash(virtual)
	first, rest, ok := strings.Cut(slash, "/")
	if !ok || rest == "" {
		return false
	}
	if first == "Workflow" {
		second, _, _ := strings.Cut(rest, "/")
		return second != "" && !strings.HasPrefix(second, ".")
	}
	return strings.EqualFold(first, "Crew")
}

// Resolve translates only a registered virtual path. A private manifest is
// never taken from a similarly named file in the person's selected folder.
func Resolve(docs, virtual string) (string, bool, error) {
	if filepath.IsAbs(virtual) {
		return "", false, nil
	}
	if err := checkNoParentTraversal(virtual); err != nil {
		return "", false, err
	}
	if !mayBeCrewOrExecutableVirtual(virtual) {
		return "", false, nil
	}
	q, err := NewResolver(docs)
	if err != nil {
		return "", false, err
	}
	return q.Resolve(virtual)
}

func (q *Resolver) Resolve(virtual string) (string, bool, error) {
	if filepath.IsAbs(virtual) {
		return "", false, nil
	}
	if err := checkNoParentTraversal(virtual); err != nil {
		return "", false, err
	}
	if !mayBeCrewOrExecutableVirtual(virtual) {
		return "", false, nil
	}
	crewrootMetrics.resolves.Add(1)
	if q.allowMissing {
		crewrootMetrics.readOnlyResolves.Add(1)
	}
	maybeLogCrewrootBatch()
	if p, found, err := q.resolveExecutable(virtual); found || err != nil {
		return p, found, err
	}
	r, bound, err := q.Lookup(virtual)
	if err != nil || !bound {
		return "", bound, err
	}
	rel := strings.TrimPrefix(strings.TrimPrefix(filepath.ToSlash(virtual), r.Virtual), "/")
	root := r.Resources
	if first := strings.SplitN(rel, "/", 2)[0]; r.SeparateFiles() && strings.EqualFold(first, FilesSegment) && first != FilesSegment {
		return "", true, fmt.Errorf("use the issued _files path")
	}
	if r.SeparateFiles() && (rel == FilesSegment || strings.HasPrefix(rel, FilesSegment+"/")) {
		root = r.Files
		rel = strings.TrimPrefix(strings.TrimPrefix(rel, FilesSegment), "/")
		if first := strings.SplitN(strings.ToLower(rel), "/", 2)[0]; first == ".agentworks" {
			return "", true, fmt.Errorf("use the project resource paths for .agentworks files")
		}
	} else if r.settingsAlias(rel) {
		return "", true, fmt.Errorf("change schedules, webhooks and functions with their tools")
	} else if r.DatabaseRoot != "" && (rel == "db" || strings.HasPrefix(rel, "db/")) {
		root = r.Automation
		rel = filepath.Join(r.DatabaseRoot, strings.TrimPrefix(strings.TrimPrefix(rel, "db"), "/"))
	} else {
		root = r.ResourcePathRoot(rel)
	}
	if err := q.checkUnchanged(root); err != nil {
		return "", true, err
	}
	path, realTarget, err := q.resolveContainedWithReal(root, rel)
	if err == nil && r.Local && r.SeparateFiles() && root == r.Files {
		if Within(r.Resources, realTarget) {
			return "", true, fmt.Errorf("use the project resource paths for .agentworks files")
		}
	}
	return path, true, err
}

// Reverse returns the issued virtual path for a physical file. It is used for
// listings and mutation locks, not to admit client-provided absolute paths.
func Reverse(docs, physical string) (string, Roots, bool, error) {
	q, err := NewResolver(docs)
	if err != nil {
		return "", Roots{}, false, err
	}
	return q.Reverse(physical)
}

func (q *Resolver) Reverse(physical string) (string, Roots, bool, error) {
	if err := q.initReverseIndex(); err != nil {
		return "", Roots{}, true, err
	}
	q.mu.Lock()
	revEntries := q.revEntries
	revHasLocal := q.revHasLocal
	revCrewBase := q.revCrewBase
	revPrivBase := q.revPrivBase
	q.mu.Unlock()
	if len(revEntries) == 0 {
		return "", Roots{}, false, nil
	}
	if !revHasLocal && !Within(revCrewBase, physical) && !Within(revPrivBase, physical) {
		return "", Roots{}, false, nil
	}
	for _, entry := range revEntries {
		if !Within(entry.managed, physical) && !Within(entry.private, physical) && (entry.localRoot == "" || !Within(entry.localRoot, physical)) {
			continue
		}
		r, err := q.root(entry.rec)
		if err != nil {
			return "", Roots{}, true, err
		}
		root, prefix := r.Files, r.FilesPath()
		if Within(r.Private, physical) {
			root, prefix = r.Private, r.Virtual
		}
		if Within(r.Resources, physical) && !(r.SeparateFiles() && Within(r.Resources, r.Files) && Within(r.Files, physical)) {
			root, prefix = r.Resources, r.Virtual
		}
		// Crew records and runtime data are issued by their own names
		// (Crew/<folder>/runs/..., Crew/<folder>/schedules.json).
		if settings := r.SettingsDir(); settings != "" && Within(settings, physical) {
			if rel, _ := filepath.Rel(settings, physical); rel == "." || settingsPath(filepath.ToSlash(rel)) {
				root, prefix = settings, r.Virtual
			}
		} else if r.Automation != "" && Within(r.Automation, physical) {
			if rel, _ := filepath.Rel(r.Automation, physical); automationDataPath(filepath.ToSlash(rel)) || platformScriptPath(filepath.ToSlash(rel)) {
				root, prefix = r.Automation, r.Virtual
			}
		}
		rel, _ := filepath.Rel(root, physical)
		if _, err := q.resolveContained(root, rel); err != nil {
			return "", r, true, err
		}
		if rel == "." {
			return prefix, r, true, nil
		}
		return prefix + "/" + filepath.ToSlash(rel), r, true, nil
	}
	return "", Roots{}, false, nil
}

// CheckRootMutation keeps the chosen folder and its resource namespace owned
// by the Crew lifecycle. Ordinary files beneath them remain editable.
func CheckRootMutation(docs, physical string) error {
	all, err := records()
	if err != nil {
		return err
	}
	for _, rec := range all {
		if rec.Product != "work" {
			continue
		}
		private, err := PrivateRoot(docs, rec.ID)
		if err != nil {
			return err
		}
		roots := []string{private, filepath.Join(docs, "Crew", rec.Folder)}
		if rec.LocalRoot != "" {
			roots = append(roots, rec.LocalRoot, filepath.Join(rec.LocalRoot, ".agentworks"))
		}
		for _, root := range roots {
			if Within(strings.ToLower(physical), strings.ToLower(root)) {
				return fmt.Errorf("remove this project from its settings to keep your folder and files")
			}
		}
	}
	return nil
}

// PrivateStateFor selects managed state for mutation journals and locks even
// when the desktop supplied RUNLOOP_USER_DATA_DIR rather than a state override.
func PrivateStateFor(physical string) (string, bool, error) {
	all, err := records()
	if err != nil {
		return "", false, err
	}
	for _, rec := range all {
		if rec.LocalRoot != "" && Within(rec.LocalRoot, physical) {
			state, err := StateRoot()
			return state, true, err
		}
	}
	return "", false, nil
}

// ScopeRoot chooses the physical editor root for a validated relative request.
// Resources and settings share a virtual identity, but never a physical root.
func ScopeRoot(docs, virtual, rel string) (string, bool, error) {
	q, err := NewResolver(docs)
	if err != nil {
		return "", false, err
	}
	return q.ScopeRoot(virtual, rel)
}

// ScopeRoot resolves the physical editor root using this request's Resolver.
func (q *Resolver) ScopeRoot(virtual, rel string) (string, bool, error) {
	if l, found, err := q.LookupExecutable(virtual); found || err != nil {
		if err != nil {
			return "", found, err
		}
		if virtual == l.Binding.Root+"/code" {
			return l.Code, true, nil
		}
		if virtual == l.Binding.Root {
			if root, _, mapped := l.source(rel); mapped {
				return root, true, nil
			}
		}
	}
	r, bound, err := q.Lookup(virtual)
	if err != nil || !bound {
		return "", bound, err
	}
	if r.SeparateFiles() && virtual == r.FilesPath() {
		return r.Files, true, nil
	}
	if virtual != r.Virtual {
		return "", true, fmt.Errorf("use the issued project root")
	}
	return r.ResourcePathRoot(rel), true, nil
}

// NativeGrants turns logical grants into what a shell process gets. Chats
// and program runtime stay in the private root, which no Crew grant reaches
// except the shell's own home. The raw database is blocked; the automation
// records (.agentworks/settings/) are a blocked write for every Crew grant, so
// schedules, webhooks and functions change only through their tools.
func NativeGrants(docs string, read, write []string) (reads, writes, blocked, blockedWrites []string) {
	q, qErr := NewResolver(docs)
	lookup := func(clean string) (Roots, bool, error) {
		if qErr != nil {
			return Roots{}, false, qErr
		}
		return q.Lookup(clean)
	}
	reverse := func(clean string) (string, Roots, bool, error) {
		if qErr != nil {
			return "", Roots{}, false, qErr
		}
		return q.Reverse(clean)
	}
	read = executableGrantsWithResolver(q, docs, read)
	write = executableGrantsWithResolver(q, docs, write)
	reads = append([]string(nil), read...)
	protect := map[string]bool{}
	for _, grant := range append(append([]string{}, read...), write...) {
		clean := strings.TrimSuffix(grant, "/")
		r, found, err := lookup(clean)
		if filepath.IsAbs(clean) {
			_, r, found, err = reverse(clean)
		}
		if err == nil && found && r.SettingsDir() != "" {
			protect[r.SettingsDir()] = true
		}
	}
	for _, grant := range read {
		clean := strings.TrimSuffix(grant, "/")
		if r, found, err := lookup(clean); err == nil && found && clean == r.Virtual {
			for _, name := range []string{"db.sqlite", "db.sqlite-wal", "db.sqlite-shm", "db.sqlite-journal"} {
				blocked = append(blocked, filepath.Join(r.Automation, "db", name))
			}
		}
	}
	writes = make([]string, 0, len(write))
	caches := map[string]bool{}
	for _, grant := range write {
		clean := strings.TrimSuffix(grant, "/")
		r, found, err := lookup(clean)
		suffix := ""
		if found && err == nil {
			suffix = strings.TrimPrefix(strings.TrimPrefix(clean, r.Virtual), "/")
		}
		if filepath.IsAbs(clean) {
			logical, roots, match, e := reverse(clean)
			r, found, err = roots, match, e
			if match && e == nil {
				suffix = strings.TrimPrefix(strings.TrimPrefix(logical, r.Virtual), "/")
			}
		}
		if err != nil && found {
			continue
		}
		if found {
			root := r.ResourcePathRoot(suffix)
			shellHome := suffix == ".sandbox-cache/home" || strings.HasPrefix(suffix, ".sandbox-cache/home/")
			if root == r.SettingsDir() || filepath.IsAbs(clean) && Within(r.SettingsDir(), clean) {
				continue
			}
			if (root == r.Private || filepath.IsAbs(clean) && Within(r.Private, clean)) && !shellHome {
				continue
			}
		}
		writes = append(writes, grant)
		if found && (clean == r.Virtual || clean == r.FilesPath() || clean == r.Files || clean == r.Resources) {
			caches[filepath.Join(r.Private, ".sandbox-cache")] = true
		}
	}
	// Full Builder resource access retains the existing tool/package home in
	// private storage. Narrow file and Run-output grants acquire no shared home.
	var cachePaths []string
	for cache := range caches {
		cachePaths = append(cachePaths, cache)
	}
	sort.Strings(cachePaths)
	writes = append(writes, cachePaths...)
	for dir := range protect {
		blockedWrites = append(blockedWrites, dir)
	}
	sort.Strings(blockedWrites)
	if qErr == nil {
		return reads, q.syncWriteGrants(writes), blocked, blockedWrites
	}
	return reads, SyncWriteGrants(docs, writes), blocked, blockedWrites
}
