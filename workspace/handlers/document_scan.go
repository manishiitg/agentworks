package handlers

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/coding-agent-loop/workspace/models"
)

type documentScanOptions struct {
	virtualRoot             string // issued executable subtree, whose files live in its Crew
	maxDepth, limit, offset int
	metadata                bool
	blocked                 []string
	visibility              models.FileTreeVisibility
	userID, query           string
	ctx                     context.Context
	// resolver optionally shares a single request-scoped crewroot.Resolver across
	// multi-root scans (e.g., root listing + per-user prefixes).
	resolver *crewroot.Resolver
	// excludeTopLevel skips named direct children of searchPath before stat/recursion.
	excludeTopLevel map[string]bool
	// topLevelSelf starts walk at depth 0 (instead of -1) when searchPath itself
	// represents a depth-0 folder under a root listing (e.g. per-user prefixes).
	topLevelSelf bool
	// file, when set, receives each visible file (its physical path and
	// issued path) instead of the file being listed. Returning a non-nil
	// error stops the scan with that error.
	file func(path, issued string, info os.FileInfo) error
}

// Each listing gets one registry snapshot. Paths are still checked against
// the current filesystem before they can appear in either a list or a peek.
func scanDocuments(searchPath, docsDir string, opts documentScanOptions) ([]models.Document, error) {
	resolver := opts.resolver
	if resolver == nil {
		var err error
		resolver, err = crewroot.NewResolver(docsDir)
		if err != nil {
			return nil, err
		}
	}
	searchVirtual, roots, boundRoot, err := resolver.Reverse(searchPath)
	if err != nil {
		return nil, err
	}
	if opts.virtualRoot != "" {
		searchVirtual, boundRoot = opts.virtualRoot, true
	}
	// Inside a Crew's .agentworks folder, paths are issued as the folders are on disk (.agentworks/db), not by the
	// platform's own names for its data folders (db). The path a listing asks for and the paths it returns then agree.
	onDisk := func(r crewroot.Roots, path string) (string, bool) {
		if !crewroot.Within(filepath.Join(r.Resources, crewroot.AutomationFolder), path) {
			return "", false
		}
		rel, e := filepath.Rel(r.Resources, path)
		if e != nil {
			return "", false
		}
		return r.Virtual + "/" + filepath.ToSlash(rel), true
	}
	if boundRoot && opts.virtualRoot == "" {
		if alt, ok := onDisk(roots, searchPath); ok {
			searchVirtual = alt
		}
	}
	ignored := map[string]bool{".git": true, "node_modules": true, ".next": true, "dist": true, "build": true, "coverage": true, "__pycache__": true, ".venv": true, "venv": true}
	hidden := map[string]bool{}
	for _, name := range strings.Split(opts.visibility.HiddenEntries, ",") {
		hidden[name] = true
	}
	view := strings.Trim(opts.visibility.ViewRoot, "/")
	publicPath := func(path string) string {
		if opts.userID != "" {
			return strings.TrimPrefix(path, "_users/"+opts.userID+"/")
		}
		return path
	}
	visible := func(path string, info os.FileInfo) (string, bool) {
		if info.IsDir() && ignored[info.Name()] {
			return "", false
		}
		issued, own, bound, e := resolver.Reverse(path)
		if e != nil {
			return "", false
		}
		if opts.virtualRoot != "" {
			rel, e := filepath.Rel(searchPath, path)
			if e != nil {
				return "", false
			}
			issued, bound = opts.virtualRoot, true
			if rel != "." {
				issued += "/" + filepath.ToSlash(rel)
			}
		}
		// Show a Crew's data folders (db) where they live on disk, under .agentworks. The path must still resolve back to
		// this same file, so settings, which the resolver refuses as files, stay hidden.
		if boundRoot && bound && opts.virtualRoot == "" {
			if alt, ok := onDisk(own, path); ok && (alt == searchVirtual || strings.HasPrefix(alt, searchVirtual+"/")) {
				issued = alt
			}
		}
		if boundRoot && (!bound || issued != searchVirtual && !strings.HasPrefix(issued, searchVirtual+"/")) {
			return "", false
		}
		if bound {
			resolved, _, e := resolver.Resolve(issued)
			if e != nil || filepath.Clean(resolved) != filepath.Clean(path) && !(path == searchPath && info.IsDir() && opts.virtualRoot != "") {
				return "", false
			}
		} else {
			issued, e = filepath.Rel(docsDir, path)
			if e != nil {
				return "", false
			}
			issued = filepath.ToSlash(issued)
		}
		shown := publicPath(issued)
		for _, blocked := range opts.blocked {
			if blocked = strings.TrimSuffix(strings.TrimSpace(blocked), "/"); blocked != "" && strings.HasPrefix(shown, blocked) {
				return "", false
			}
		}
		if bound && crewInternalEntry(own.Automation, path) {
			return "", false
		}
		// Team members' copies show only to their own member, in their own Files (crew_team_member_copy.go).
		if crewroot.TeamCopyHidden(issued, searchVirtual, opts.userID) || crewroot.TeamSetupHidden(issued) {
			return "", false
		}
		if view != "" && strings.HasPrefix(shown, view+"/") {
			first := strings.SplitN(strings.TrimPrefix(shown, view+"/"), "/", 2)[0]
			relative := strings.TrimPrefix(shown, view+"/")
			concealed := hidden[first]
			// The existing managed-files view keeps custom skills visible.
			if first == "skills" && concealed {
				concealed = relative != "skills" && relative != "skills/custom" && !strings.HasPrefix(relative, "skills/custom/")
				if relative == "skills" {
					custom, e := os.Stat(filepath.Join(path, "custom"))
					concealed = e != nil || !custom.IsDir()
				}
			}
			// .agentworks holds the Crew's own workflows and code, so it is listed (owner, 8 Nov); other dot entries stay hidden.
			if concealed || opts.visibility.HideDotfiles && strings.HasPrefix(first, ".") && first != ".agentworks" {
				return "", false
			}
		}
		return issued, true
	}
	// Read in small batches and stop at the first showable entry. An unreadable
	// folder stays unknown; false means the same filters proved it empty.
	peek := func(path string) *bool {
		f, e := os.Open(path)
		if e != nil {
			return nil
		}
		defer f.Close()
		unknown := false
		for {
			entries, readErr := f.ReadDir(32)
			for _, entry := range entries {
				candidate := filepath.Join(path, entry.Name())
				info, statErr := os.Stat(candidate)
				if statErr != nil {
					unknown = true
					continue
				}
				if _, ok := visible(candidate, info); ok {
					answer := true
					return &answer
				}
			}
			if readErr == io.EOF {
				if unknown {
					return nil
				}
				answer := false
				return &answer
			}
			if readErr != nil {
				return nil
			}
		}
	}
	var documents []models.Document
	visited := map[string]bool{}
	count, skipped := 0, 0
	deriveHasChildrenFromWalk := opts.maxDepth >= 0 && opts.query == "" && opts.limit <= 0 && opts.offset == 0 && opts.file == nil
	// walk returns (visibleEntry, statFailed, err) so parent folders that will
	// immediately recurse into their children can compute HasChildren directly
	// from the child walk instead of calling peek(path) redundantly before ReadDir.
	var walk func(string, int) (bool, bool, error)
	walk = func(path string, depth int) (bool, bool, error) {
		if opts.ctx != nil && opts.ctx.Err() != nil {
			return false, false, opts.ctx.Err()
		}
		if opts.maxDepth >= 0 && depth > opts.maxDepth || opts.query != "" && opts.limit > 0 && count >= opts.limit {
			return false, false, nil
		}
		info, e := os.Stat(path)
		if e != nil {
			if path == searchPath {
				return false, true, e
			}
			return false, true, nil
		}
		issued, ok := visible(path, info)
		if !ok {
			return false, false, nil
		}
		if info.IsDir() {
			real, e := filepath.EvalSymlinks(path)
			if e != nil || visited[real] {
				return false, false, nil
			}
			visited[real] = true
		}
		if opts.file != nil && !info.IsDir() {
			return true, false, opts.file(path, issued, info)
		}
		willDescend := info.IsDir() && (opts.maxDepth < 0 || depth < opts.maxDepth)
		docIdx := -1
		relative, _ := filepath.Rel(searchPath, path)
		matches := opts.query == "" || strings.Contains(strings.ToLower(filepath.ToSlash(relative)), strings.ToLower(opts.query))
		if matches && (path != searchPath || info.IsDir() && searchPath != docsDir) {
			if skipped < opts.offset {
				skipped++
			} else if info.IsDir() || opts.limit <= 0 || count < opts.limit {
				doc := models.Document{FilePath: issued}
				if info.IsDir() {
					doc.Type = "folder"
					if opts.maxDepth >= 0 && !(deriveHasChildrenFromWalk && willDescend) {
						doc.HasChildren = peek(path)
					}
					if path == searchPath && boundRoot && roots.Local && searchVirtual == roots.FilesPath() {
						doc.DisplayName = filepath.Base(roots.Files)
					}
				} else if opts.metadata {
					doc.IsImage = isImageFile(info.Name())
					doc.Size = info.Size()
					doc.MimeType = detectFileMimeType(info.Name(), nil)
					doc.IsBinary = doc.IsImage || !isTextDocumentContent(info.Name(), doc.MimeType, nil)
				}
				if opts.metadata {
					doc.LastModified = info.ModTime().UTC().Format("2006-01-02T15:04:05Z07:00")
				}
				documents = append(documents, doc)
				docIdx = len(documents) - 1
				if !info.IsDir() || opts.query != "" {
					count++
				}
			}
		}
		if willDescend {
			entries, e := os.ReadDir(path)
			if e != nil {
				if path == searchPath {
					return true, false, e
				}
				return true, false, nil
			}
			anyVisibleChild := false
			anyStatFailed := false
			isSearchRoot := path == searchPath
			for _, entry := range entries {
				name := entry.Name()
				if isSearchRoot && len(opts.excludeTopLevel) > 0 && opts.excludeTopLevel[name] {
					continue
				}
				if entry.Type()&os.ModeSymlink == 0 && entry.IsDir() && ignored[name] {
					continue
				}
				childVisible, childStatErr, e := walk(filepath.Join(path, name), depth+1)
				if e != nil {
					return true, false, e
				}
				if childVisible {
					anyVisibleChild = true
				} else if childStatErr {
					anyStatFailed = true
				}
			}
			if docIdx >= 0 && deriveHasChildrenFromWalk {
				if anyVisibleChild {
					answer := true
					documents[docIdx].HasChildren = &answer
				} else if !anyStatFailed {
					answer := false
					documents[docIdx].HasChildren = &answer
				}
			}
		}
		return true, false, nil
	}
	startDepth := -1
	if opts.topLevelSelf {
		startDepth = 0
	}
	_, _, err = walk(searchPath, startDepth)
	return documents, err
}

// scanWorkflowDocuments combines the workflow's existing authored mounts and
// its private records. Each scan retains the same visibility and path checks.
func scanWorkflowDocuments(searchPath, docs string, opts documentScanOptions) ([]models.Document, error) {
	l, found, err := crewroot.LookupExecutable(docs, opts.virtualRoot)
	if err != nil {
		return nil, err
	}
	if !found || l.Binding.Kind != "workflow" {
		return scanDocuments(searchPath, docs, opts)
	}
	type mount struct{ logical, physical string }
	paths := []mount{{opts.virtualRoot, searchPath}}
	if opts.virtualRoot == l.Binding.Root {
		paths = append(paths, mount{l.Binding.Root, l.Definitions})
	}
	for _, rel := range []string{"code", "planning/changelog", "planning/revisions"} {
		logical := l.Binding.Root + "/" + rel
		if strings.HasPrefix(logical, opts.virtualRoot+"/") {
			physical, _, e := crewroot.Resolve(docs, logical)
			if e != nil {
				return nil, e
			}
			paths = append(paths, mount{logical, physical})
		}
	}
	var result []models.Document
	seen := map[string]bool{}
	for _, mounted := range paths {
		logical, physical := mounted.logical, mounted.physical
		next := opts
		next.virtualRoot = logical
		if opts.maxDepth >= 0 {
			depth := strings.Count(strings.TrimPrefix(logical, opts.virtualRoot), "/")
			if depth-1 > opts.maxDepth {
				continue
			}
			next.maxDepth = max(0, opts.maxDepth-depth)
		}
		rows, e := scanDocuments(physical, docs, next)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return nil, e
		}
		for _, row := range rows {
			if opts.maxDepth >= 0 && strings.Count(strings.TrimPrefix(row.FilePath, opts.virtualRoot+"/"), "/") > opts.maxDepth && row.FilePath != opts.virtualRoot {
				continue
			}
			if !seen[row.FilePath] {
				seen[row.FilePath] = true
				result = append(result, row)
			}
		}
	}
	return result, nil
}

// crewInternalEntry: platform working files inside a Crew's .agentworks folder that mean nothing to a person:
// scratch space, raw cost records, old Builder plans and the tables' database file (seen through Tables instead).
// Everything else there (workflows, code, runs, reports, outputs, uploads, skills, db/assets) is listed.
func crewInternalEntry(automation, path string) bool {
	if automation == "" || !crewroot.Within(automation, path) {
		return false
	}
	rel, err := filepath.Rel(automation, path)
	if err != nil {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	switch parts[0] {
	case "tmp", ".cache", "human_inputs", "costs", "planning":
		return true
	case "db":
		return len(parts) > 1 && strings.HasPrefix(parts[1], "db.sqlite")
	}
	return false
}
