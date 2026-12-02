// Package dashboards stores authored dashboards as immutable bundles. Publication
// changes one manifest pointer only after every bundle file has been written.
package dashboards

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/manishiitg/coding-agent-loop/workspace/utils"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

const MaxBytes = 8 << 20
const Prefix = "db/reports/managed/"

// ScriptsPrefix holds a dashboard's scripts, in .agentworks/dashboards/ (#4009): platform files stay out of code/,
// which is the person's own and holds workflow code.
const ScriptsPrefix = "dashboards/"

var identifier = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
var revisionID = regexp.MustCompile(`^[a-f0-9]{64}$`)

type Request struct {
	Root             string            `json:"root"`
	Action           string            `json:"action"`
	ID               string            `json:"id,omitempty"`
	Title            string            `json:"title,omitempty"`
	Motion           *bool             `json:"motion,omitempty"`
	Artifact         *bool             `json:"artifact,omitempty"`
	Files            map[string]string `json:"files,omitempty"`
	Remove           []string          `json:"remove,omitempty"`
	ExpectedRevision string            `json:"expected_revision,omitempty"`
	Revision         string            `json:"revision,omitempty"`
	DocumentPath     string            `json:"document_path,omitempty"`
	IncludeDraft     bool              `json:"include_draft,omitempty"`
	Guard            *wf.FolderGuard   `json:"guard,omitempty"`
}
type Snapshot struct {
	Title    string            `json:"title"`
	Motion   bool              `json:"motion,omitempty"`
	Artifact bool              `json:"artifact,omitempty"`
	Files    map[string]string `json:"files"`
}
type Dashboard struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Motion       bool     `json:"motion"`
	Artifact     bool     `json:"artifact"`
	Revision     string   `json:"revision"`
	Published    string   `json:"published_revision,omitempty"`
	History      []string `json:"history,omitempty"`
	DocumentPath string   `json:"document_path"`
	Managed      bool     `json:"managed"`
	// UpdatedAt is when the definition last changed (a save or publish), in Unix seconds; set by list.
	UpdatedAt int64 `json:"updated_at,omitempty"`
}
type Result struct {
	Deleted      bool        `json:"deleted,omitempty"`
	HasPublished bool        `json:"has_published,omitempty"`
	Dashboards   []Dashboard `json:"dashboards,omitempty"`
	Dashboard    *Dashboard  `json:"dashboard,omitempty"`
	Snapshot     *Snapshot   `json:"snapshot,omitempty"`
	ResolvedPath string      `json:"resolved_path,omitempty"`
}
type snapshotMeta struct {
	Title    string `json:"title"`
	Motion   bool   `json:"motion,omitempty"`
	Artifact bool   `json:"artifact,omitempty"`
}
type state struct {
	ID            string        `json:"id"`
	Draft         string        `json:"draft"`
	Published     string        `json:"published"`
	History       []string      `json:"history"`
	DraftMeta     *snapshotMeta `json:"draft_meta,omitempty"`
	PublishedMeta *snapshotMeta `json:"published_meta,omitempty"`
}

func fail(status int, message string) error { return &wf.FileError{Status: status, Message: message} }

// An Artifact is a finished page: HTML with its styles, images and fonts, and no live data (owner, 25 Nov: "restrict
// them to use just html not db"). No TSX, scripts or project data calls; a page that needs data is a dashboard.
var artifactStaticExt = map[string]bool{".html": true, ".htm": true, ".css": true, ".svg": true, ".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true, ".woff": true, ".woff2": true}
var artifactDataCall = regexp.MustCompile(`\breport\.(query|run)\s*\(|\bloadData\b`)

const artifactStaticLine = "An Artifact is one HTML page with its styles, images and fonts, and no data from the project. Remove %s, or make it a dashboard (artifact=false) to show live data."

func artifactStatic(files map[string]string) error {
	for p, content := range files {
		if !artifactStaticExt[strings.ToLower(path.Ext(p))] {
			return fail(400, fmt.Sprintf(artifactStaticLine, p))
		}
		if artifactDataCall.MatchString(content) {
			return fail(400, fmt.Sprintf(artifactStaticLine, "the project data call in "+p))
		}
	}
	return nil
}

func safeFile(p string) bool {
	clean, err := wf.CleanRelative(p)
	if err != nil || clean != p || p == "." || len(p) > 240 {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if strings.HasPrefix(part, ".") {
			return false
		}
	}
	ext := strings.ToLower(path.Ext(p))
	if strings.HasPrefix(p, "scripts/") {
		return ext == ".py" || ext == ".js" || ext == ".mjs"
	}
	switch ext {
	case ".html", ".tsx", ".ts", ".css", ".js", ".mjs", ".json", ".svg", ".txt", ".csv", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".woff", ".woff2":
		return true
	}
	return false
}
func StatePath(id string) string { return "db/reports/.dashboard-state/" + id + "/state.json" }

// deletedStatePath keeps a deleted dashboard's definition so undelete can bring it back (its revisions stay anyway).
func deletedStatePath(id string) string { return "db/reports/.dashboard-state/" + id + "/deleted.json" }
func Document(id, rev string) string {
	if rev == "" {
		return Prefix + id + "/index.html"
	}
	return Prefix + id + "/" + rev + "/index.html"
}
func snapshotPath(id, rev string) string {
	return "db/reports/.dashboard-state/" + id + "/" + rev + ".json"
}
func renderFile(id, rev, p string) string {
	if strings.HasPrefix(p, "scripts/") {
		return ScriptsPrefix + id + "/" + rev + "/" + strings.TrimPrefix(p, "scripts/")
	}
	return Prefix + id + "/" + rev + "/" + p
}
func readJSON(root *projectRoot, p string, out any) error {
	if err := checkParents(root, p); err != nil {
		return err
	}
	info, err := root.Lstat(p)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fail(403, "unsafe dashboard file")
	}
	f, err := root.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, MaxBytes+1))
	return d.Decode(out)
}
func safeParents(root *projectRoot, p string) error {
	project, err := root.Stat(".")
	if err != nil {
		return err
	}
	mode := utils.ProjectDirectoryMode(project)
	parts := strings.Split(path.Dir(p), "/")
	current := ""
	for _, part := range parts {
		current = path.Join(current, part)
		info, err := root.Lstat(current)
		if os.IsNotExist(err) {
			if err = root.Mkdir(current, mode.Perm()); err != nil {
				return err
			}
			// Apply explicitly: the service umask can remove group write.
			if mode&os.ModeSetgid != 0 {
				if err = root.Chmod(current, mode); err != nil {
					return err
				}
			}
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fail(403, "unsafe dashboard directory")
		}
	}
	return nil
}
func atomicWrite(root *projectRoot, p string, data []byte) error {
	if err := safeParents(root, p); err != nil {
		return err
	}
	mode := os.FileMode(0600)
	if strings.HasPrefix(p, Prefix) {
		project, err := root.Stat(".")
		if err != nil {
			return err
		}
		// Published page assets are read by the project's existing slot for
		// export. Private manifests, snapshots and script source stay 0600.
		if utils.ProjectDirectoryMode(project)&os.ModeSetgid != 0 {
			mode = 0640
		}
	}
	if info, err := root.Lstat(p); err == nil && !info.Mode().IsRegular() {
		return fail(403, "unsafe dashboard file")
	}
	tmp := p + ".tmp"
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return root.Rename(tmp, p)
}
func summary(s state, snap Snapshot, draft bool) Dashboard {
	return summaryMeta(s, snapshotMeta{Title: snap.Title, Motion: snap.Motion, Artifact: snap.Artifact}, draft)
}
func summaryMeta(s state, meta snapshotMeta, draft bool) Dashboard {
	rev := s.Published
	if draft {
		rev = s.Draft
	}
	d := Dashboard{ID: s.ID, Title: meta.Title, Motion: meta.Motion, Artifact: meta.Artifact, Revision: rev, Published: s.Published, DocumentPath: Document(s.ID, ""), Managed: true}
	if draft {
		d.History = s.History
	}
	return d
}
func loadState(root *projectRoot, id string) (state, error) {
	var s state
	err := readJSON(root, StatePath(id), &s)
	return s, err
}
func loadSnapshot(root *projectRoot, id, rev string) (Snapshot, error) {
	var s Snapshot
	if !revisionID.MatchString(rev) {
		return s, fail(404, "dashboard revision not found")
	}
	err := readJSON(root, snapshotPath(id, rev), &s)
	return s, err
}
func loadSnapshotMeta(root *projectRoot, id, rev string) (snapshotMeta, error) {
	var m snapshotMeta
	if !revisionID.MatchString(rev) {
		return m, fail(404, "dashboard revision not found")
	}
	err := readJSON(root, snapshotPath(id, rev), &m)
	return m, err
}
func revisionReadable(s state, rev string, draft bool) bool {
	if draft {
		return true
	}
	if rev == s.Published {
		return true
	}
	for _, r := range s.History {
		if r == rev {
			return true
		}
	}
	return false
}

func isReadOnlyAction(action string) bool {
	return action == "has_published" || action == "list" || action == "get" || action == "resolve"
}

func Execute(ctx context.Context, docs string, req Request) (Result, error) {
	clean, err := wf.CleanRelative(req.Root)
	if err != nil || clean != req.Root || clean == "." {
		return Result{}, fail(400, "canonical project root required")
	}
	// Writes use immutable revision snapshots plus atomic state-file renames,
	// so read-only queries do not need the exclusive global workspace lock.
	if !isReadOnlyAction(req.Action) {
		release, err := wf.LockWorkspace(ctx, docs)
		if err != nil {
			return Result{}, err
		}
		defer release()
	}
	return executeLocked(ctx, docs, req)
}

func executeLocked(ctx context.Context, docs string, req Request) (Result, error) {
	var out Result
	clean, err := wf.CleanRelative(req.Root)
	if err != nil || clean != req.Root || clean == "." {
		return out, fail(400, "canonical project root required")
	}

	root, err := openProjectRoot(docs, clean)
	if err != nil {
		return out, err
	}
	defer root.Close()
	if req.Action == "has_published" {
		dir, e := root.Open("db/reports/.dashboard-state")
		if e == nil {
			entries, e := dir.ReadDir(-1)
			dir.Close()
			if e != nil && !errors.Is(e, io.EOF) {
				return out, e
			}
			for _, entry := range entries {
				if !entry.IsDir() || !identifier.MatchString(entry.Name()) {
					continue
				}
				s, e := loadState(root, entry.Name())
				if os.IsNotExist(e) {
					continue
				}
				if e != nil {
					return out, e
				}
				if s.Published != "" && (req.Guard == nil || req.Guard.Allows(Document(s.ID, s.Published), false)) {
					out.HasPublished = true
					return out, nil
				}
			}
		}
		if e != nil && !os.IsNotExist(e) {
			return out, e
		}
		return out, nil
	}
	if req.Action == "list" {
		dir, e := root.Open("db/reports/.dashboard-state")
		if e == nil {
			entries, e := dir.ReadDir(-1)
			dir.Close()
			if e != nil && !errors.Is(e, io.EOF) {
				return out, e
			}
			for _, entry := range entries {
				if !entry.IsDir() || !identifier.MatchString(entry.Name()) {
					continue
				}
				s, e := loadState(root, entry.Name())
				if os.IsNotExist(e) {
					continue // Deleted records leave their revision files in place.
				}
				if e != nil {
					return out, e
				}
				rev := s.Published
				cachedMeta := s.PublishedMeta
				if req.IncludeDraft {
					rev = s.Draft
					cachedMeta = s.DraftMeta
				}
				if rev == "" {
					continue
				}
				var meta snapshotMeta
				if cachedMeta != nil && cachedMeta.Title != "" {
					meta = *cachedMeta
				} else {
					meta, e = loadSnapshotMeta(root, s.ID, rev)
					if e != nil {
						return out, e
					}
				}
				if req.Guard == nil || req.Guard.Allows(Document(s.ID, rev), false) {
					d := summaryMeta(s, meta, req.IncludeDraft)
					if info, e := root.Stat(StatePath(s.ID)); e == nil {
						d.UpdatedAt = info.ModTime().Unix()
					}
					out.Dashboards = append(out.Dashboards, d)
				}
			}
		}
		if e != nil && !os.IsNotExist(e) {
			return out, e
		}
		sort.Slice(out.Dashboards, func(i, j int) bool { return out.Dashboards[i].ID < out.Dashboards[j].ID })
		return out, nil
	}
	if req.Action == "resolve" {
		p := req.DocumentPath
		if clean, e := wf.CleanRelative(p); e != nil || clean != p {
			return out, fail(400, "canonical document path required")
		}
		if req.Guard != nil && !req.Guard.Allows(p, false) {
			return out, fail(403, "outside connection read grants")
		}
		prefix := Prefix
		if strings.HasPrefix(p, ScriptsPrefix) {
			prefix = ScriptsPrefix
		}
		if !strings.HasPrefix(p, prefix) {
			out.ResolvedPath = p
			return out, nil
		}
		parts := strings.Split(strings.TrimPrefix(p, prefix), "/")
		if len(parts) < 2 || !identifier.MatchString(parts[0]) {
			return out, fail(400, "invalid dashboard path")
		}
		req.ID = parts[0]
		s, e := loadState(root, req.ID)
		if e != nil {
			return out, e
		}
		if revisionID.MatchString(parts[1]) {
			if !revisionReadable(s, parts[1], req.IncludeDraft) {
				return out, fail(403, "draft requires project edit access")
			}
			out.ResolvedPath = p
			return out, nil
		}
		if s.Published == "" {
			return out, fail(404, "dashboard is not published")
		}
		out.ResolvedPath = prefix + req.ID + "/" + s.Published + "/" + strings.Join(parts[1:], "/")
		return out, nil
	}
	if !identifier.MatchString(req.ID) {
		return out, fail(400, "dashboard id must be a lowercase slug of at most 64 characters")
	}
	if req.Action == "undelete" {
		// Undo of a delete: the kept definition comes back as it was; links made before the delete stay off.
		if !req.IncludeDraft {
			return out, fail(403, "project edit access required")
		}
		if req.Guard != nil && !req.Guard.Allows(StatePath(req.ID), true) {
			return out, fail(403, "outside connection write grants")
		}
		if _, e := root.Stat(StatePath(req.ID)); e == nil {
			return out, fail(409, "this page is already there")
		}
		if e := root.Rename(deletedStatePath(req.ID), StatePath(req.ID)); e != nil {
			if os.IsNotExist(e) {
				return out, fail(404, "nothing to bring back for this page")
			}
			return out, e
		}
		restored, e := loadState(root, req.ID)
		if e != nil {
			return out, e
		}
		rev := restored.Published
		if rev == "" {
			rev = restored.Draft
		}
		snap, e := loadSnapshot(root, req.ID, rev)
		if e != nil {
			return out, e
		}
		d := summary(restored, snap, true)
		out.Dashboard = &d
		return out, nil
	}
	s, err := loadState(root, req.ID)
	if req.Action == "create" {
		if err == nil {
			return out, fail(409, "dashboard already exists")
		}
		if !os.IsNotExist(err) {
			return out, err
		}
		s = state{ID: req.ID}
		err = nil
	}
	if err != nil {
		return out, err
	}
	if req.Action == "get" {
		rev := s.Published
		if req.IncludeDraft {
			rev = s.Draft
		}
		if req.Revision != "" {
			rev = req.Revision
		}
		if !revisionReadable(s, rev, req.IncludeDraft) {
			return out, fail(403, "draft requires project edit access")
		}
		snap, e := loadSnapshot(root, req.ID, rev)
		if e != nil {
			return out, e
		}
		if req.Guard != nil {
			for p := range snap.Files {
				if !req.Guard.Allows(renderFile(req.ID, rev, p), false) {
					delete(snap.Files, p)
				}
			}
		}
		d := summary(s, snap, req.IncludeDraft)
		d.Revision = rev
		out.Dashboard = &d
		out.Snapshot = &snap
		out.ResolvedPath = Document(req.ID, rev)
		return out, nil
	}
	if !req.IncludeDraft {
		return out, fail(403, "project edit access required")
	}
	// PLAT-750-50: deleting a definition never deletes its revision files or runs.
	if req.Action == "delete" {
		if req.Guard != nil && !req.Guard.Allows(StatePath(req.ID), true) {
			return out, fail(403, "outside connection write grants")
		}
		if err := root.Rename(StatePath(req.ID), deletedStatePath(req.ID)); err != nil {
			return out, err
		}
		out.Deleted = true
		return out, nil
	}
	if req.Action != "create" && req.ExpectedRevision != s.Draft {
		return out, fail(409, "dashboard revision conflict; reread before editing")
	}
	if req.Action == "publish" || req.Action == "restore" {
		rev := s.Draft
		if req.Action == "restore" {
			rev = req.Revision
			if !revisionReadable(s, rev, false) {
				return out, fail(400, "restore requires a previously published revision")
			}
		}
		snap, e := loadSnapshot(root, req.ID, rev)
		if e != nil {
			return out, e
		}
		if _, ok := snap.Files["index.json"]; ok {
			return out, fail(400, "Migrate this saved JSON dashboard to TSX before publishing or restoring it.")
		}
		for p := range snap.Files {
			if req.Guard != nil && !req.Guard.Allows(renderFile(req.ID, rev, p), true) {
				return out, fail(403, "publication outside connection write grants")
			}
		}
		meta := &snapshotMeta{Title: snap.Title, Motion: snap.Motion, Artifact: snap.Artifact}
		s.Published = rev
		s.PublishedMeta = meta
		if req.Action == "restore" {
			s.Draft = rev
			s.DraftMeta = meta
		}
		if !contains(s.History, rev) {
			s.History = append(s.History, rev)
		}
		data, e := json.Marshal(s)
		if e != nil {
			return out, e
		}
		if e = atomicWrite(root, StatePath(req.ID), data); e != nil {
			return out, e
		}
		d := summary(s, snap, true)
		out.Dashboard = &d
		out.Snapshot = &snap
		out.ResolvedPath = Document(req.ID, rev)
		return out, nil
	}
	if req.Action != "create" && req.Action != "update" {
		return out, fail(400, "unknown dashboard action")
	}
	snap := Snapshot{Title: req.Title, Files: map[string]string{}}
	if s.Draft != "" {
		snap, err = loadSnapshot(root, req.ID, s.Draft)
		if err != nil {
			return out, err
		}
		if req.Title != "" {
			snap.Title = req.Title
		}
	}
	if req.Motion != nil {
		snap.Motion = *req.Motion
	}
	if req.Artifact != nil {
		snap.Artifact = *req.Artifact
	}
	if len(snap.Title) > 200 || strings.TrimSpace(snap.Title) == "" {
		return out, fail(400, "dashboard title required (at most 200 characters)")
	}
	for p, content := range req.Files {
		if !safeFile(p) || !utf8.ValidString(content) {
			return out, fail(400, "files must be UTF-8 HTML/assets or scripts under scripts/")
		}
		snap.Files[p] = content
	}
	for _, p := range req.Remove {
		if !safeFile(p) {
			return out, fail(400, "invalid removed file")
		}
		delete(snap.Files, p)
	}
	// Bound authored input before compilation as well as the resulting bundle.
	input, err := json.Marshal(snap)
	if err != nil {
		return out, err
	}
	if len(snap.Files) > 100 || len(input) > MaxBytes {
		return out, fail(413, "dashboard exceeds 100 files or 8 MiB")
	}
	if snap.Artifact {
		if err := artifactStatic(snap.Files); err != nil {
			return out, err
		}
	}
	if err := prepareTSXSnapshot(&snap); err != nil {
		return out, err
	}
	if _, ok := snap.Files["index.html"]; !ok {
		return out, fail(400, "index.html required")
	}
	if len(snap.Files) > 100 {
		return out, fail(413, "at most 100 files per dashboard")
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return out, err
	}
	if len(data) > MaxBytes {
		return out, fail(413, "dashboard exceeds 8 MiB")
	}
	hash := sha256.Sum256(data)
	rev := hex.EncodeToString(hash[:])
	// A token folder grant cannot be widened by using a dashboard instead of write_file.
	for p := range snap.Files {
		if req.Guard != nil && !req.Guard.Allows(renderFile(req.ID, rev, p), true) {
			return out, fail(403, "dashboard file outside connection write grants")
		}
	}
	for p, content := range snap.Files {
		content = strings.ReplaceAll(content, "{{dashboard_assets}}", Prefix+req.ID+"/"+rev)
		content = strings.ReplaceAll(content, "{{dashboard_scripts}}", ScriptsPrefix+req.ID+"/"+rev)
		bytes, decodeErr := assetBytes(p, content)
		if decodeErr != nil {
			return out, decodeErr
		}
		if err = atomicWrite(root, renderFile(req.ID, rev, p), bytes); err != nil {
			return out, err
		}
	}
	if err = atomicWrite(root, snapshotPath(req.ID, rev), data); err != nil {
		return out, err
	}
	s.Draft = rev
	s.DraftMeta = &snapshotMeta{Title: snap.Title, Motion: snap.Motion, Artifact: snap.Artifact}
	encoded, err := json.Marshal(s)
	if err != nil {
		return out, err
	}
	if err = atomicWrite(root, StatePath(req.ID), encoded); err != nil {
		return out, err
	}
	d := summary(s, snap, true)
	out.Dashboard = &d
	out.Snapshot = &snap
	out.ResolvedPath = Document(req.ID, rev)
	return out, nil
}
func contains(values []string, v string) bool {
	for _, value := range values {
		if value == v {
			return true
		}
	}
	return false
}

func assetBytes(p, content string) ([]byte, error) {
	media := map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".woff": "font/woff", ".woff2": "font/woff2"}[strings.ToLower(path.Ext(p))]
	if media == "" {
		return []byte(content), nil
	}
	prefix := "data:" + media + ";base64,"
	if !strings.HasPrefix(content, prefix) {
		return nil, fail(400, "binary assets require matching base64 data URLs")
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(content, prefix))
	if err != nil {
		return nil, fail(400, "invalid base64 asset")
	}
	return data, nil
}

func checkParents(root *projectRoot, p string) error {
	current := ""
	for _, part := range strings.Split(path.Dir(p), "/") {
		current = path.Join(current, part)
		info, err := root.Lstat(current)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fail(403, "unsafe dashboard directory")
		}
	}
	return nil
}
