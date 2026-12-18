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

// Edit changes words in one of a dashboard's files; Find must be there exactly once.
type Edit struct {
	File    string `json:"file,omitempty"` // index.html when empty
	Find    string `json:"find"`
	Replace string `json:"replace"`
}

type Request struct {
	Root        string `json:"root"`
	Action      string `json:"action"`
	ID          string `json:"id,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	Image       string `json:"image,omitempty"`
	// RequireHead: a save from an agent's tool call must leave the page with a description and icon, and an App also
	// with a cover image (owner, 18 Dec 2026). Server-made pages (the automatic dashboard, online copies) don't ask.
	RequireHead      bool              `json:"require_head,omitempty"`
	Artifact         *bool             `json:"artifact,omitempty"`
	Files            map[string]string `json:"files,omitempty"`
	Edits            []Edit            `json:"edits,omitempty"`
	Remove           []string          `json:"remove,omitempty"`
	ExpectedRevision string            `json:"expected_revision,omitempty"`
	Revision         string            `json:"revision,omitempty"`
	DocumentPath     string            `json:"document_path,omitempty"`
	// Edit: the caller may change this project's dashboards (create, update, restore, delete) and read any of its revisions.
	Edit  bool            `json:"edit,omitempty"`
	Guard *wf.FolderGuard `json:"guard,omitempty"`
	// SkipArtifacts leaves Artifacts out of a list: the left menu shows dashboards and motion pages only.
	SkipArtifacts bool `json:"skip_artifacts,omitempty"`
}
type Snapshot struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	// Image is the page's cover picture (#8960): the path of one of its image files.
	Image    string            `json:"image,omitempty"`
	Motion   bool              `json:"motion,omitempty"`
	Artifact bool              `json:"artifact,omitempty"`
	Files    map[string]string `json:"files"`
}
type Dashboard struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Description  string   `json:"description,omitempty"`
	Icon         string   `json:"icon,omitempty"`
	Image        string   `json:"image,omitempty"`
	Motion       bool     `json:"motion"`
	Artifact     bool     `json:"artifact"`
	Revision     string   `json:"revision"`
	History      []string `json:"history,omitempty"`
	DocumentPath string   `json:"document_path"`
	Managed      bool     `json:"managed"`
	// UpdatedAt is when the definition last changed (a save or restore), in Unix seconds; set by list.
	UpdatedAt int64 `json:"updated_at,omitempty"`
}
type Result struct {
	Deleted      bool        `json:"deleted,omitempty"`
	HasAny       bool        `json:"has_any,omitempty"`
	Dashboards   []Dashboard `json:"dashboards,omitempty"`
	Dashboard    *Dashboard  `json:"dashboard,omitempty"`
	Snapshot     *Snapshot   `json:"snapshot,omitempty"`
	ResolvedPath string      `json:"resolved_path,omitempty"`
}
type snapshotMeta struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	Image       string `json:"image,omitempty"`
	Motion      bool   `json:"motion,omitempty"`
	Artifact    bool   `json:"artifact,omitempty"`
}

// state is one dashboard's record. There are no drafts (owner, 9 Dec 2026): every save is the dashboard people
// open, and History lists every revision it has had, so restore can go back to any of them.
type state struct {
	ID       string        `json:"id"`
	Revision string        `json:"revision"`
	Meta     *snapshotMeta `json:"meta,omitempty"`
	History  []string      `json:"history"`
	// One-off migration from the draft/published record (9 Dec 2026): the latest draft becomes the dashboard.
	// Delete these two fields and their use in loadState once every server has saved its dashboards again.
	LegacyDraft     string        `json:"draft,omitempty"`
	LegacyDraftMeta *snapshotMeta `json:"draft_meta,omitempty"`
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
func summary(s state, snap Snapshot) Dashboard {
	return summaryMeta(s, metaOf(snap))
}
func metaOf(snap Snapshot) snapshotMeta {
	return snapshotMeta{Title: snap.Title, Description: snap.Description, Icon: snap.Icon, Image: snap.Image, Motion: snap.Motion, Artifact: snap.Artifact}
}
func summaryMeta(s state, meta snapshotMeta) Dashboard {
	return Dashboard{ID: s.ID, Title: meta.Title, Description: meta.Description, Icon: meta.Icon, Image: meta.Image, Motion: meta.Motion, Artifact: meta.Artifact, Revision: s.Revision, History: s.History, DocumentPath: Document(s.ID, ""), Managed: true}
}
func loadState(root *projectRoot, id string) (state, error) {
	var s state
	err := readJSON(root, StatePath(id), &s)
	s.adoptLegacyDraft(err == nil)
	return s, err
}

func (s *state) adoptLegacyDraft(loaded bool) {
	if loaded && s.Revision == "" && s.LegacyDraft != "" {
		s.Revision, s.Meta = s.LegacyDraft, s.LegacyDraftMeta
		if !contains(s.History, s.Revision) {
			s.History = append(s.History, s.Revision)
		}
	}
	s.LegacyDraft, s.LegacyDraftMeta = "", nil
}

// listState reads one record through the already opened state folder, with its save time. Going through projectRoot
// instead resolves the project's storage again for every parent folder of every record: about seven times a page,
// ~315 ms for 227 pages. os.Root keeps the read inside the state folder; links are refused as in readJSON.
func listState(states *os.Root, id string) (s state, updated int64, err error) {
	dir, err := states.Lstat(id)
	if err != nil {
		return s, 0, err
	}
	if !dir.IsDir() {
		return s, 0, fail(403, "unsafe dashboard directory")
	}
	name := id + "/state.json"
	info, err := states.Lstat(name)
	if err != nil {
		return s, 0, err
	}
	if !info.Mode().IsRegular() {
		return s, 0, fail(403, "unsafe dashboard file")
	}
	f, err := states.Open(name)
	if err != nil {
		return s, 0, err
	}
	defer f.Close()
	err = json.NewDecoder(io.LimitReader(f, MaxBytes+1)).Decode(&s)
	s.adoptLegacyDraft(err == nil)
	return s, info.ModTime().Unix(), err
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

// revisionReadable: anyone who may open the dashboard may open any revision it has had; an editor may also open a
// saved snapshot that never became the dashboard (a save that a later write replaced before the record moved).
func revisionReadable(s state, rev string, edit bool) bool {
	return edit || rev == s.Revision || contains(s.History, rev)
}

func isReadOnlyAction(action string) bool {
	return action == "has_any" || action == "list" || action == "get" || action == "resolve"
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

func listDashboards(root *projectRoot, req Request) ([]Dashboard, error) {
	const stateDir = "db/reports/.dashboard-state"
	// checkParents covers every folder above the path it is given, so this admits the state folder itself.
	if err := checkParents(root, stateDir+"/state.json"); os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	states, err := root.OpenRoot(stateDir)
	if err != nil {
		return nil, err
	}
	defer states.Close()
	dir, err := states.Open(".")
	if err != nil {
		return nil, err
	}
	entries, err := dir.ReadDir(-1)
	dir.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	var out []Dashboard
	for _, entry := range entries {
		if !entry.IsDir() || !identifier.MatchString(entry.Name()) {
			continue
		}
		s, updated, err := listState(states, entry.Name())
		if os.IsNotExist(err) {
			continue // Deleted records leave their revision files in place.
		}
		if err != nil {
			return nil, err
		}
		if s.Revision == "" {
			continue
		}
		var meta snapshotMeta
		if s.Meta != nil && s.Meta.Title != "" {
			meta = *s.Meta
		} else if meta, err = loadSnapshotMeta(root, s.ID, s.Revision); err != nil {
			return nil, err
		}
		if req.SkipArtifacts && meta.Artifact && !meta.Motion {
			continue
		}
		if req.Guard == nil || req.Guard.Allows(Document(s.ID, s.Revision), false) {
			d := summaryMeta(s, meta)
			d.UpdatedAt = updated
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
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
	if req.Action == "has_any" {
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
				if s.Revision != "" && (req.Guard == nil || req.Guard.Allows(Document(s.ID, s.Revision), false)) {
					out.HasAny = true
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
		out.Dashboards, err = listDashboards(root, req)
		return out, err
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
			if !revisionReadable(s, parts[1], req.Edit) {
				return out, fail(403, "this version of the dashboard needs project edit access")
			}
			out.ResolvedPath = p
			return out, nil
		}
		if s.Revision == "" {
			return out, fail(404, "dashboard not found")
		}
		out.ResolvedPath = prefix + req.ID + "/" + s.Revision + "/" + strings.Join(parts[1:], "/")
		return out, nil
	}
	if !identifier.MatchString(req.ID) {
		return out, fail(400, "dashboard id must be a lowercase slug of at most 64 characters")
	}
	if req.Action == "undelete" {
		// Undo of a delete: the kept definition comes back as it was; links made before the delete stay off.
		if !req.Edit {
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
		snap, e := loadSnapshot(root, req.ID, restored.Revision)
		if e != nil {
			return out, e
		}
		d := summary(restored, snap)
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
		rev := s.Revision
		if req.Revision != "" {
			rev = req.Revision
		}
		if !revisionReadable(s, rev, req.Edit) {
			return out, fail(403, "this version of the dashboard needs project edit access")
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
		d := summary(s, snap)
		d.Revision = rev
		out.Dashboard = &d
		out.Snapshot = &snap
		out.ResolvedPath = Document(req.ID, rev)
		return out, nil
	}
	if !req.Edit {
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
	if req.Action != "create" && req.ExpectedRevision != s.Revision {
		return out, fail(409, "dashboard revision conflict; reread before editing")
	}
	if req.Action == "restore" {
		rev := req.Revision
		if !revisionReadable(s, rev, false) {
			return out, fail(400, "restore needs a revision this dashboard has had")
		}
		snap, e := loadSnapshot(root, req.ID, rev)
		if e != nil {
			return out, e
		}
		if _, ok := snap.Files["index.json"]; ok {
			return out, fail(400, "Migrate this saved JSON dashboard to TSX before restoring it.")
		}
		for p := range snap.Files {
			if req.Guard != nil && !req.Guard.Allows(renderFile(req.ID, rev, p), true) {
				return out, fail(403, "dashboard file outside connection write grants")
			}
		}
		s.Revision = rev
		meta := metaOf(snap)
		s.Meta = &meta
		data, e := json.Marshal(s)
		if e != nil {
			return out, e
		}
		if e = atomicWrite(root, StatePath(req.ID), data); e != nil {
			return out, e
		}
		d := summary(s, snap)
		out.Dashboard = &d
		out.Snapshot = &snap
		out.ResolvedPath = Document(req.ID, rev)
		return out, nil
	}
	if req.Action != "create" && req.Action != "update" {
		return out, fail(400, "unknown dashboard action")
	}
	snap := Snapshot{Title: req.Title, Files: map[string]string{}}
	if s.Revision != "" {
		snap, err = loadSnapshot(root, req.ID, s.Revision)
		if err != nil {
			return out, err
		}
		if req.Title != "" {
			snap.Title = req.Title
		}
	}
	if req.Artifact != nil {
		snap.Artifact = *req.Artifact
	}
	if req.Description != "" {
		if snap.Description, err = cleanDescription(req.Description); err != nil {
			return out, err
		}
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
	for _, edit := range req.Edits {
		p := edit.File
		if p == "" {
			p = "index.html"
		}
		content, ok := snap.Files[p]
		if !ok {
			return out, fail(400, "edits: this dashboard has no file "+p)
		}
		if found := strings.Count(content, edit.Find); edit.Find == "" || found != 1 {
			return out, fail(400, fmt.Sprintf("edits: find must match %s exactly once, but it matches %d times; nothing was saved. Copy the text from action=get, with enough around it to be the only match: %.80q", p, found, edit.Find))
		}
		if !utf8.ValidString(edit.Replace) {
			return out, fail(400, "files must be UTF-8 HTML/assets or scripts under scripts/")
		}
		snap.Files[p] = strings.Replace(content, edit.Find, edit.Replace, 1)
	}
	for _, p := range req.Remove {
		if !safeFile(p) {
			return out, fail(400, "invalid removed file")
		}
		delete(snap.Files, p)
	}
	if req.Icon != "" {
		// Resolved against this save's files, so an icon file sent in the same call counts.
		if snap.Icon, err = resolveIcon(req.Icon, snap.Files); err != nil {
			return out, err
		}
	}
	if req.Image != "" {
		snap.Image = strings.TrimPrefix(strings.TrimSpace(req.Image), "./")
		// A picture sent inline is kept as a file of the page, like any other image.
		if media, _, found := strings.Cut(strings.TrimPrefix(snap.Image, "data:"), ";"); strings.HasPrefix(snap.Image, "data:image/") && found {
			name := "cover" + map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp", "image/gif": ".gif", "image/svg+xml": ".svg"}[media]
			if name == "cover" {
				return out, fail(400, imageRule)
			}
			snap.Files[name], snap.Image = snap.Image, name
		}
	}
	if snap.Image != "" {
		// Checked on every save: a later save that removes the file must also clear or replace the image.
		if _, _, err := ImageOf(snap); err != nil {
			return out, err
		}
	}
	snap.Motion = !snap.Artifact && usesMotion(snap.Files)
	if req.RequireHead {
		if err := headComplete(snap); err != nil {
			return out, err
		}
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
		if p == "index.html" {
			content = WithHead(content, snap)
		}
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
	// Every save is what people open: there is no draft and no separate publish step (owner, 9 Dec 2026).
	s.Revision = rev
	meta := metaOf(snap)
	s.Meta = &meta
	if !contains(s.History, rev) {
		s.History = append(s.History, rev)
	}
	encoded, err := json.Marshal(s)
	if err != nil {
		return out, err
	}
	if err = atomicWrite(root, StatePath(req.ID), encoded); err != nil {
		return out, err
	}
	d := summary(s, snap)
	out.Dashboard = &d
	out.Snapshot = &snap
	out.ResolvedPath = Document(req.ID, rev)
	return out, nil
}

// usesMotion: a page is a motion dashboard when its own code plays back with the shared motion clock
// (report.motion.create or the MotionControls toolbar). There is no label to set (owner, 9 Dec 2026).
func usesMotion(files map[string]string) bool {
	for p, content := range files {
		switch path.Ext(p) {
		case ".tsx", ".ts", ".jsx", ".js", ".mjs", ".html":
		default:
			continue
		}
		if p == "dashboard-app.js" {
			continue // generated from the page's own sources
		}
		if strings.Contains(content, "motion.create(") || strings.Contains(content, "MotionControls") {
			return true
		}
	}
	return false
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
