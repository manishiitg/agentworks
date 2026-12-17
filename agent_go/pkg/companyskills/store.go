// Package companyskills implements the standalone company-wide skills registry,
// decoupled from Brain (declarative knowledge). Each company skill is a folder
// package containing SKILL.md plus optional references/, scripts/, and assets/.
package companyskills

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filelock"
)

const (
	SkillFile          = "SKILL.md"
	MaxSkillFiles      = 200
	MaxTextFileBytes   = 10 << 20 // 10 MiB
	MaxBinaryFileBytes = 50 << 20 // 50 MiB

	AccessCompany = "company"
	AccessUsers   = "users"
)

// Actor identifies the signed-in user performing a Company Skills action.
type Actor struct {
	UserID  string
	Name    string
	Email   string
	IsAdmin bool
	TeamIDs []string
}

func (a Actor) displayName() string {
	if s := strings.TrimSpace(a.Name); s != "" {
		return s
	}
	if s := strings.TrimSpace(a.Email); s != "" {
		return s
	}
	return strings.TrimSpace(a.UserID)
}

var (
	slugPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	validSeg       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._()+-]{0,127}$`)
	semverMinorPat = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)$`)

	scriptExtensions = map[string]bool{
		".py": true, ".sh": true, ".bash": true, ".zsh": true,
		".js": true, ".mjs": true, ".cjs": true, ".ts": true,
		".rb": true, ".pl": true, ".php": true, ".ps1": true,
		".bat": true, ".cmd": true, ".lua": true, ".go": true,
	}

	executableExtensions = map[string]bool{
		".exe": true, ".dll": true, ".so": true, ".dylib": true,
		".bin": true, ".msi": true, ".com": true, ".scr": true,
		".app": true, ".apk": true, ".dmg": true, ".jar": true,
		".class": true, ".elf": true, ".o": true, ".a": true,
		".pkg": true, ".deb": true, ".rpm": true,
	}
)

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func csErr(code, msg string) *Error { return &Error{Code: code, Message: msg} }

type SkillFileInput struct {
	Path          string `json:"path"`
	Content       string `json:"content,omitempty"`
	ContentBase64 string `json:"content_base64,omitempty"`
}

func (s SkillSummary) IsPlugin() bool { return s.PluginGitHub != "" || len(s.PluginGuides) > 0 }

func (s SkillSummary) CatalogVersion() string {
	if s.PluginGitHub != "" {
		if s.PluginRelease == "" {
			return "GitHub"
		}
		return s.PluginRelease
	}
	return s.DisplayVersion
}

func samePluginAudience(a, b SkillSummary) bool {
	return a.Access == b.Access && slices.Equal(a.AllowedUsers, b.AllowedUsers) && slices.Equal(a.AllowedTeams, b.AllowedTeams)
}

type SkillSummary struct {
	// The publishing server authorizes one preceding content hash for the
	// unchanged audience. Never infer history from local files or display tags.
	PluginPreviousVersion string `json:"plugin_previous_version,omitempty"`

	PluginRelease     string   `json:"plugin_release,omitempty"`
	PluginGitHub      string   `json:"plugin_github,omitempty"`
	PluginChoice      string   `json:"plugin_choice,omitempty"`
	PluginGuides      []string `json:"plugin_guides,omitempty"`
	PreviewOnly       bool     `json:"preview_only,omitempty"`
	PluginPreview     string   `json:"plugin_preview,omitempty"`
	Slug              string   `json:"slug"`
	Name              string   `json:"name"`
	Description       string   `json:"description"`
	Version           string   `json:"version"`
	DisplayVersion    string   `json:"display_version,omitempty"`
	HasScripts        bool     `json:"has_scripts"`
	FileCount         int      `json:"file_count"`
	PublishedBy       string   `json:"published_by,omitempty"`
	PublishedByName   string   `json:"published_by_name,omitempty"`
	PublishedByEmail  string   `json:"published_by_email,omitempty"`
	UpdatedAt         string   `json:"updated_at"`
	UpdatedBy         string   `json:"updated_by"`
	UpdatedByName     string   `json:"updated_by_name,omitempty"`
	Access            string   `json:"access"`
	AllowedUsers      []string `json:"allowed_users,omitempty"`
	AllowedUserNames  []string `json:"allowed_user_names,omitempty"`
	AllowedTeams      []string `json:"allowed_teams,omitempty"`
	AllowedTeamNames  []string `json:"allowed_team_names,omitempty"`
	VisibilitySummary string   `json:"visibility_summary,omitempty"`
}

// NormalizeAccess validates and normalizes access mode ("company" or "users").
func NormalizeAccess(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", AccessCompany:
		return AccessCompany, nil
	case AccessUsers:
		return AccessUsers, nil
	default:
		return "", csErr("INVALID_ARGUMENT", "access must be \"company\" or \"users\".")
	}
}

// NormalizeAllowedUsers trims, deduplicates, and sorts user IDs.
func NormalizeAllowedUsers(users []string) []string {
	if len(users) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(users))
	for _, u := range users {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, u)
	}
	sort.Strings(out)
	return out
}

func formatVisibilitySummary(s SkillSummary) string {
	if s.Access != AccessUsers {
		return "Visible to everyone in the company."
	}
	parts := make([]string, 0, 2)
	if n := len(s.AllowedTeams); n > 0 {
		if n == 1 {
			parts = append(parts, "1 team")
		} else {
			parts = append(parts, fmt.Sprintf("%d teams", n))
		}
	}
	if n := len(s.AllowedUsers); n > 0 {
		if n == 1 {
			parts = append(parts, "1 person")
		} else {
			parts = append(parts, fmt.Sprintf("%d people", n))
		}
	}
	if len(parts) == 0 {
		return "Restricted to the author and admins only."
	}
	return "Restricted to " + strings.Join(parts, " and ") + " (+ author and admins)."
}

func normalizeSummaryDefaults(s SkillSummary) SkillSummary {
	if s.Access == "" {
		s.Access = AccessCompany
	}
	if strings.TrimSpace(s.DisplayVersion) == "" {
		s.DisplayVersion = "1.0"
	}
	if s.PublishedBy == "" && s.UpdatedBy != "" {
		s.PublishedBy = s.UpdatedBy
	}
	if s.PublishedByName == "" {
		s.PublishedByName = s.UpdatedByName
	}
	if s.Access != AccessUsers {
		s.AllowedUsers = nil
		s.AllowedTeams = nil
	} else {
		s.AllowedUsers = NormalizeAllowedUsers(s.AllowedUsers)
		s.AllowedTeams = NormalizeAllowedUsers(s.AllowedTeams)
	}
	s.VisibilitySummary = formatVisibilitySummary(s)
	return s
}

// CanView reports whether actor may browse, inspect, install, or receive auto-updates for s.
func CanView(s SkillSummary, actor Actor) bool {
	s = normalizeSummaryDefaults(s)
	if actor.IsAdmin {
		return true
	}
	if s.Access != AccessUsers {
		return true
	}
	uid := strings.TrimSpace(actor.UserID)
	if uid == "" {
		return false
	}
	if s.PublishedBy == uid {
		return true
	}
	email := strings.ToLower(strings.TrimSpace(actor.Email))
	for _, allowed := range s.AllowedUsers {
		if allowed == uid || (email != "" && strings.ToLower(allowed) == email) {
			return true
		}
	}
	if len(s.AllowedTeams) > 0 && len(actor.TeamIDs) > 0 {
		teamSet := make(map[string]bool, len(actor.TeamIDs))
		for _, tid := range actor.TeamIDs {
			if t := strings.ToLower(strings.TrimSpace(tid)); t != "" {
				teamSet[t] = true
			}
		}
		for _, allowedTeam := range s.AllowedTeams {
			if teamSet[strings.ToLower(strings.TrimSpace(allowedTeam))] {
				return true
			}
		}
	}
	return false
}

// CanManage reports whether actor may publish new versions, change access, or delete s.
// Because installed company skills auto-update across projects, only the original author
// (for text-only skills) or an administrator may modify or delete an existing skill.
func CanManage(s SkillSummary, actor Actor) bool {
	s = normalizeSummaryDefaults(s)
	if actor.IsAdmin {
		return true
	}
	if s.HasScripts {
		return false
	}
	uid := strings.TrimSpace(actor.UserID)
	return uid != "" && s.PublishedBy == uid
}

type SkillPackage struct {
	SkillSummary
	Files []SkillFileInput `json:"files"`
}

type manifestRecord struct {
	Skills map[string]SkillSummary `json:"skills"`
}

type Store struct {
	// OnTeamShare runs after a committed catalog write, in write order. Set
	// before serving callers; the callback must not re-enter the store.
	OnTeamShare func(before, after SkillSummary)
	root        string
	mu          sync.RWMutex
	manifest    map[string]SkillSummary
	teamRefs    []string
	gen         atomic.Uint64
	count       atomic.Int64
	teamACLs    atomic.Int64
}

func cloneSkillSummary(s SkillSummary) SkillSummary {
	s.PluginGuides = append([]string(nil), s.PluginGuides...)
	if len(s.AllowedUsers) > 0 {
		u := make([]string, len(s.AllowedUsers))
		copy(u, s.AllowedUsers)
		s.AllowedUsers = u
	}
	if len(s.AllowedUserNames) > 0 {
		u := make([]string, len(s.AllowedUserNames))
		copy(u, s.AllowedUserNames)
		s.AllowedUserNames = u
	}
	if len(s.AllowedTeams) > 0 {
		t := make([]string, len(s.AllowedTeams))
		copy(t, s.AllowedTeams)
		s.AllowedTeams = t
	}
	if len(s.AllowedTeamNames) > 0 {
		t := make([]string, len(s.AllowedTeamNames))
		copy(t, s.AllowedTeamNames)
		s.AllowedTeamNames = t
	}
	return s
}

func (s *Store) cloneManifestLocked() map[string]SkillSummary {
	out := make(map[string]SkillSummary, len(s.manifest))
	for k, v := range s.manifest {
		out[k] = cloneSkillSummary(v)
	}
	return out
}

func (s *Store) setManifestLocked(raw map[string]SkillSummary) {
	norm := make(map[string]SkillSummary, len(raw))
	teamSet := map[string]bool{}
	var teamACLCount int64
	for slug, item := range raw {
		clean := cloneSkillSummary(normalizeSummaryDefaults(item))
		norm[slug] = clean
		if clean.Access == AccessUsers && len(clean.AllowedTeams) > 0 {
			teamACLCount++
			for _, t := range clean.AllowedTeams {
				if t = strings.TrimSpace(t); t != "" {
					teamSet[t] = true
				}
			}
		}
	}
	teamRefs := make([]string, 0, len(teamSet))
	for t := range teamSet {
		teamRefs = append(teamRefs, t)
	}
	sort.Strings(teamRefs)
	s.manifest = norm
	s.teamRefs = teamRefs
	s.count.Store(int64(len(norm)))
	s.teamACLs.Store(teamACLCount)
}

func New(root string) (*Store, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("company skills root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	start := time.Now()
	st := &Store{
		root:     abs,
		manifest: map[string]SkillSummary{},
	}
	st.gen.Store(1)
	unlock, err := st.lock()
	if err != nil {
		return nil, err
	}
	m := st.reconcileManifestLocked()
	unlock()
	st.setManifestLocked(m.Skills)
	log.Printf("[COMPANY_SKILLS] event=store_init skills=%d team_acls=%d team_refs=%d ms=%d", len(st.manifest), st.teamACLs.Load(), len(st.teamRefs), time.Since(start).Milliseconds())
	return st, nil
}

// Generation returns a monotonic counter that increments whenever any skill is
// published, updated, deleted, or has its access changed. Callers use it as a
// zero-I/O fast path to skip workspace resyncs on normal chat turns.
func (s *Store) Generation() uint64 { return s.gen.Load() }

// HasSkills reports whether the store currently has at least one published skill.
func (s *Store) HasSkills() bool { return s.count.Load() > 0 }

// ReferencedTeamIDs returns the sorted unique Team IDs/names referenced by any
// access="users" skill's AllowedTeams. Zero-I/O fast path returns nil when no
// skill uses team-scoped ACLs.
func (s *Store) ReferencedTeamIDs() []string {
	if s.teamACLs.Load() == 0 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.teamRefs) == 0 {
		return nil
	}
	out := make([]string, len(s.teamRefs))
	copy(out, s.teamRefs)
	return out
}

// HasSlugChanges reports whether any slug in installed (slug -> installed content hash)
// has been updated to a different version or removed from the store.
// Runs purely in memory under RLock with zero disk I/O.
func (s *Store) HasSlugChanges(installed map[string]string) bool {
	if len(installed) == 0 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for slug, ver := range installed {
		cur, ok := s.manifest[slug]
		if !ok || cur.Version != ver {
			return true
		}
	}
	return false
}

// Reconcile rescans the store directory on disk and refreshes the in-memory manifest.
// Normal reads use the in-memory manifest without disk rescans; call Reconcile only
// if files were modified out of band.
func (s *Store) Reconcile() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	m := s.reconcileManifestLocked()
	s.setManifestLocked(m.Skills)
	s.gen.Add(1)
	return nil
}

func (s *Store) lock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(s.root, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for i := 0; i < 500; i++ {
		ok, err := filelock.TryLock(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if ok {
			return func() { filelock.Unlock(f); f.Close() }, nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.Close()
	return nil, csErr("BUSY", "Company skills store is busy; retry shortly.")
}

func (s *Store) manifestPath() string { return filepath.Join(s.root, "manifest.json") }

func (s *Store) readManifestLocked() manifestRecord {
	m := manifestRecord{Skills: map[string]SkillSummary{}}
	b, err := os.ReadFile(s.manifestPath())
	if err != nil {
		return m
	}
	if json.Unmarshal(b, &m) != nil || m.Skills == nil {
		m.Skills = map[string]SkillSummary{}
	}
	return m
}

func (s *Store) writeManifestLocked(m manifestRecord) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.root, ".manifest-"+uuid.NewString()+".tmp")
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, s.manifestPath())
}

// List returns all company skills matching query (unfiltered; admin/internal callers).
func (s *Store) List(query string) ([]SkillSummary, error) {
	return s.ListFor(Actor{IsAdmin: true}, query)
}

// ListFor returns all company skills visible to actor matching query (against slug, name, description, publisher).
// Served from the in-memory manifest under RLock with zero disk I/O or exclusive file locking.
func (s *Store) ListFor(actor Actor, query string) ([]SkillSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]SkillSummary, 0, len(s.manifest))
	for _, item := range s.manifest {
		if !CanView(item, actor) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(item.Slug+" "+item.Name+" "+item.Description+" "+item.PublishedByName), q) {
			continue
		}
		out = append(out, cloneSkillSummary(item))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

// Get returns a complete company skill package (all files) by slug (admin/internal callers).
func (s *Store) Get(slug string) (*SkillPackage, error) {
	return s.GetFor(Actor{IsAdmin: true}, slug)
}

// GetFor returns a complete company skill package by slug if actor has view access.
// Concurrent readers run in parallel under RLock without taking the exclusive store file lock.
func (s *Store) GetFor(actor Actor, slug string) (*SkillPackage, error) {
	slug = NormalizeSlug(slug)
	if !slugPattern.MatchString(slug) {
		return nil, csErr("INVALID_ARGUMENT", "Invalid skill slug.")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	cached, ok := s.manifest[slug]
	if !ok {
		return nil, csErr("NOT_FOUND", "Company skill not found.")
	}
	if !CanView(cached, actor) {
		log.Printf("[COMPANY_SKILLS] event=access_refused slug=%s actor=%s access=%s reason=not_allowed", slug, actor.UserID, cached.Access)
		return nil, csErr("FORBIDDEN", "You do not have access to this company skill.")
	}
	dir := filepath.Join(s.root, slug)
	entryFile := SkillFile
	if cached.IsPlugin() {
		entryFile = pluginManifest
	}
	if _, err := os.Stat(filepath.Join(dir, entryFile)); err != nil {
		return nil, csErr("NOT_FOUND", "Company skill not found.")
	}
	pkg, err := readPackageFromDisk(dir, slug, cloneSkillSummary(cached))
	if err != nil {
		return nil, err
	}
	return pkg, nil
}

// Publish validates and atomically writes a company skill package (company-wide access).
func (s *Store) Publish(actor string, isAdmin bool, slug string, files []SkillFileInput) (*SkillSummary, error) {
	return s.PublishFor(Actor{UserID: actor, IsAdmin: isAdmin}, slug, files, AccessCompany, nil)
}

// PublishOptions configures access and optional major.minor versioning when publishing a skill.
type PublishOptions struct {
	PluginPreview         string
	AllowPlugin           bool
	Access                string
	AllowedUsers          []string
	AllowedTeams          []string
	Bump                  string // "", "minor" (default on content change), or "major"
	DisplayVersion        string // optional explicit "X.Y" (e.g. "2.0")
	RequireExplicitAccess bool   // when true, creating a brand-new skill requires Access ("company" or "users")
}

func resolveDisplayVersion(prevDisplay, prevHash, newHash, explicitVersion, bump string, exists bool) (string, error) {
	explicit := strings.TrimSpace(explicitVersion)
	if explicit != "" {
		m := semverMinorPat.FindStringSubmatch(explicit)
		if m == nil {
			return "", csErr("INVALID_ARGUMENT", "version must be major.minor format such as 1.0 or 2.1.")
		}
		return m[1] + "." + m[2], nil
	}
	b := strings.ToLower(strings.TrimSpace(bump))
	if b != "" && b != "minor" && b != "major" {
		return "", csErr("INVALID_ARGUMENT", "bump must be \"minor\" or \"major\".")
	}
	if !exists {
		return "1.0", nil
	}
	major, minor := 1, 0
	if m := semverMinorPat.FindStringSubmatch(strings.TrimSpace(prevDisplay)); m != nil {
		fmt.Sscanf(m[1], "%d", &major)
		fmt.Sscanf(m[2], "%d", &minor)
	}
	switch {
	case b == "major":
		return fmt.Sprintf("%d.0", major+1), nil
	case b == "minor" || newHash != prevHash:
		return fmt.Sprintf("%d.%d", major, minor+1), nil
	default:
		return fmt.Sprintf("%d.%d", major, minor), nil
	}
}

// PublishFor validates and atomically writes a company skill package with attribution and access control.
// Text-only skills can be published by any signed-in user; updates to an existing skill require its
// original author or an administrator; skills containing scripts always require an administrator.
func (s *Store) PublishFor(actor Actor, slug string, files []SkillFileInput, access string, allowedUsers []string, allowedTeams ...[]string) (*SkillSummary, error) {
	var teams []string
	if len(allowedTeams) > 0 {
		teams = allowedTeams[0]
	}
	return s.PublishWithOptions(actor, slug, files, PublishOptions{
		Access:       access,
		AllowedUsers: allowedUsers,
		AllowedTeams: teams,
	})
}

// PublishWithOptions validates and atomically writes a company skill package with attribution, ACLs, and major.minor versioning.
func (s *Store) PublishWithOptions(actor Actor, slug string, files []SkillFileInput, opts PublishOptions) (*SkillSummary, error) {
	access := opts.Access
	allowedUsers := opts.AllowedUsers
	allowedTeams := [][]string{opts.AllowedTeams}
	if opts.AllowedTeams == nil {
		allowedTeams = nil
	}
	if strings.TrimSpace(actor.UserID) == "" {
		return nil, csErr("UNAUTHENTICATED", "Authentication is required.")
	}
	if len(files) == 0 || len(files) > MaxSkillFiles {
		return nil, csErr("INVALID_ARGUMENT", fmt.Sprintf("A skill package must contain between 1 and %d files.", MaxSkillFiles))
	}

	decoded := map[string][]byte{}
	relPaths := make([]string, 0, len(files))
	hasSkillMD := false
	var skillMDText string

	for _, f := range files {
		rel, err := cleanSkillRelPath(f.Path)
		if err != nil {
			return nil, err
		}
		if _, dup := decoded[rel]; dup {
			return nil, csErr("INVALID_ARGUMENT", "Duplicate file path in skill package: "+rel)
		}
		data, isBin, err := decodeSkillFile(f)
		if err != nil {
			return nil, err
		}
		if isBin && isExecutable(data) {
			return nil, csErr("INVALID_ARGUMENT", rel+" is a compiled program; company skills cannot include executables.")
		}
		if executableExtension(path.Base(rel)) {
			return nil, csErr("INVALID_ARGUMENT", rel+" has an executable extension; company skills cannot include executables.")
		}
		if rel == SkillFile {
			if isBin {
				return nil, csErr("INVALID_ARGUMENT", "SKILL.md must be UTF-8 text.")
			}
			hasSkillMD = true
			skillMDText = string(data)
		}
		decoded[rel] = data
		relPaths = append(relPaths, rel)
	}
	fmName, fmDesc := ParseSkillFrontmatter(skillMDText)
	var guides []string
	var origin guideManifest
	if hasSkillMD && decoded[pluginManifest] != nil && opts.AllowPlugin {
		return nil, csErr("INVALID_ARGUMENT", "A plugin cannot include a standalone root SKILL.md.")
	}
	if !hasSkillMD {
		if !opts.AllowPlugin || decoded[pluginManifest] == nil {
			return nil, csErr("INVALID_ARGUMENT", "A skill package must include SKILL.md.")
		}
		if strings.TrimSpace(access) == "" {
			return nil, csErr("INVALID_ARGUMENT", "Choose the plugin audience before previewing it.")
		}
		manifest, names, _, err := guideArchive(decoded, computePackageVersion(decoded))
		if err != nil {
			return nil, err
		}
		if slug != "" && slug != manifest.Name {
			return nil, csErr("INVALID_ARGUMENT", "Plugin name must match the catalog slug.")
		}
		origin = manifest
		fmName, fmDesc, guides = manifest.Name, manifest.Description, names
	} else if opts.PluginPreview != "" {
		return nil, csErr("INVALID_ARGUMENT", "A plugin preview cannot publish a standalone skill.")
	}
	if strings.TrimSpace(slug) == "" {
		slug = NormalizeSlug(fmName)
	} else {
		slug = NormalizeSlug(slug)
	}
	if !slugPattern.MatchString(slug) {
		return nil, csErr("INVALID_ARGUMENT", "Provide a valid slug (lowercase letters, digits, hyphens) or a name in SKILL.md frontmatter.")
	}
	if fmName == "" {
		fmName = slug
	}

	hasScripts := PathsHaveScripts(relPaths)
	if hasScripts && !actor.IsAdmin {
		log.Printf("[COMPANY_SKILLS] event=publish_refused slug=%s actor=%s reason=scripts_require_admin", slug, actor.UserID)
		return nil, csErr("FORBIDDEN", "Publishing a company skill that contains scripts requires an administrator.")
	}

	var normAccess string
	accessExplicit := strings.TrimSpace(access) != ""
	if accessExplicit {
		var err error
		normAccess, err = NormalizeAccess(access)
		if err != nil {
			return nil, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()

	m := manifestRecord{Skills: s.cloneManifestLocked()}
	prev, exists := m.Skills[slug]
	if !exists && opts.RequireExplicitAccess && !accessExplicit {
		log.Printf("[COMPANY_SKILLS] event=publish_refused slug=%s actor=%s reason=missing_explicit_access", slug, actor.UserID)
		return nil, csErr("INVALID_ARGUMENT", "Specify access when publishing a new company skill: \"company\" (everyone in the company) or \"users\" (specific people/teams via allowed_users / allowed_teams). Ask the user who should have access, and call list_targets if you need available people or teams.")
	}
	if exists {
		prev = normalizeSummaryDefaults(prev)
		if prev.HasScripts && !actor.IsAdmin {
			log.Printf("[COMPANY_SKILLS] event=publish_refused slug=%s actor=%s reason=existing_scripts_require_admin", slug, actor.UserID)
			return nil, csErr("FORBIDDEN", "Updating a company skill that contains scripts requires an administrator.")
		}
		if !CanManage(prev, actor) {
			log.Printf("[COMPANY_SKILLS] event=publish_refused slug=%s actor=%s owner=%s reason=not_author_or_admin", slug, actor.UserID, prev.PublishedBy)
			return nil, csErr("FORBIDDEN", "Only the original publisher or an administrator can update this company skill.")
		}
	}

	if exists && prev.IsPlugin() != (len(guides) > 0 || origin.GitHub != "") {
		return nil, csErr("INVALID_ARGUMENT", "Use a different name; cannot replace a standalone skill with a plugin or vice versa.")
	}

	finalAccess := AccessCompany
	var finalAllowed []string
	var finalTeams []string
	var reqTeams []string
	if len(allowedTeams) > 0 {
		reqTeams = allowedTeams[0]
	}
	if accessExplicit {
		finalAccess = normAccess
		if finalAccess == AccessUsers {
			finalAllowed = NormalizeAllowedUsers(allowedUsers)
			finalTeams = NormalizeAllowedUsers(reqTeams)
		}
	} else if exists {
		finalAccess = prev.Access
		finalAllowed = prev.AllowedUsers
		finalTeams = prev.AllowedTeams
	}

	pubBy := actor.UserID
	pubName := actor.displayName()
	pubEmail := strings.TrimSpace(actor.Email)
	if exists && prev.PublishedBy != "" {
		pubBy = prev.PublishedBy
		if prev.PublishedByName != "" {
			pubName = prev.PublishedByName
		}
		if prev.PublishedByEmail != "" {
			pubEmail = prev.PublishedByEmail
		}
	}

	newHash := computePackageVersion(decoded)
	displayVer, err := resolveDisplayVersion(prev.DisplayVersion, prev.Version, newHash, opts.DisplayVersion, opts.Bump, exists)
	if err != nil {
		return nil, err
	}
	summary := normalizeSummaryDefaults(SkillSummary{
		Slug:             slug,
		Name:             fmName,
		Description:      fmDesc,
		Version:          newHash,
		DisplayVersion:   displayVer,
		HasScripts:       hasScripts,
		FileCount:        len(decoded),
		PublishedBy:      pubBy,
		PublishedByName:  pubName,
		PublishedByEmail: pubEmail,
		UpdatedAt:        time.Now().UTC().Format(time.RFC3339Nano),
		UpdatedBy:        actor.UserID,
		UpdatedByName:    actor.displayName(),
		Access:           finalAccess,
		AllowedUsers:     finalAllowed,
		AllowedTeams:     finalTeams,
	})
	summary.PluginGitHub, summary.PluginChoice = origin.GitHub, origin.Choice
	summary.PluginGuides = guides
	summary.PluginRelease = origin.Release
	if summary.IsPlugin() {
		if finalAccess == AccessCompany && (len(allowedUsers) > 0 || len(reqTeams) > 0) {
			return nil, csErr("INVALID_ARGUMENT", "Choose the whole organization or selected people and teams, not both.")
		}
		if prev.IsPlugin() && samePluginAudience(prev, summary) {
			summary.PluginPreviousVersion = prev.Version
			if summary.Version == prev.Version {
				summary.PluginPreviousVersion = prev.PluginPreviousVersion
			}
		}
		digest := publicationPreview(actor, prev, summary)
		if opts.PluginPreview == "" {
			summary.PluginPreview = digest
			summary.PreviewOnly = true
			log.Printf("[COMPANY_SKILLS] event=plugin_preview actor=%s slug=%s guides=%d access=%s", actor.UserID, slug, len(guides), finalAccess)
			return &summary, nil
		}
		if opts.PluginPreview != digest {
			log.Printf("[COMPANY_SKILLS] event=publish_refused actor=%s slug=%s reason=stale_preview", actor.UserID, slug)
			return nil, csErr("INVALID_ARGUMENT", "The plugin, audience or current release changed. Preview again.")
		}
	}
	if err := s.writePackageAtomicLocked(slug, decoded); err != nil {
		return nil, err
	}
	m.Skills[slug] = summary
	if err := s.writeManifestLocked(m); err != nil {
		return nil, err
	}
	s.setManifestLocked(m.Skills)
	s.gen.Add(1)
	if s.OnTeamShare != nil {
		s.OnTeamShare(prev, summary)
	}
	log.Printf("[COMPANY_SKILLS] event=publish slug=%s version=%s display_version=%s files=%d has_scripts=%t access=%s allowed_users=%d allowed_teams=%d actor=%s", summary.Slug, summary.Version, summary.DisplayVersion, summary.FileCount, summary.HasScripts, summary.Access, len(summary.AllowedUsers), len(summary.AllowedTeams), actor.UserID)
	out := cloneSkillSummary(summary)
	return &out, nil
}

// UpdateAccess updates who can view, install, and receive auto-updates for an existing company skill.
func (s *Store) UpdateAccess(actor Actor, slug, access string, allowedUsers []string, allowedTeams ...[]string) (*SkillSummary, error) {
	if strings.TrimSpace(actor.UserID) == "" {
		return nil, csErr("UNAUTHENTICATED", "Authentication is required.")
	}
	slug = NormalizeSlug(slug)
	if !slugPattern.MatchString(slug) {
		return nil, csErr("INVALID_ARGUMENT", "Invalid skill slug.")
	}
	normAccess, err := NormalizeAccess(access)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()

	m := manifestRecord{Skills: s.cloneManifestLocked()}
	prev, exists := m.Skills[slug]
	if !exists {
		return nil, csErr("NOT_FOUND", "Company skill not found.")
	}
	prev = normalizeSummaryDefaults(prev)
	if !CanManage(prev, actor) {
		log.Printf("[COMPANY_SKILLS] event=update_access_refused slug=%s actor=%s reason=forbidden", slug, actor.UserID)
		return nil, csErr("FORBIDDEN", "Only the original publisher or an administrator can change access for this company skill.")
	}
	before := prev
	prev.Access = normAccess
	if normAccess == AccessUsers {
		prev.AllowedUsers = NormalizeAllowedUsers(allowedUsers)
		if len(allowedTeams) > 0 {
			prev.AllowedTeams = NormalizeAllowedUsers(allowedTeams[0])
		} else {
			prev.AllowedTeams = nil
		}
	} else {
		prev.AllowedUsers = nil
		prev.AllowedTeams = nil
	}
	prev.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	prev.UpdatedBy = actor.UserID
	prev.UpdatedByName = actor.displayName()
	prev = normalizeSummaryDefaults(prev)
	if !samePluginAudience(before, prev) {
		prev.PluginPreviousVersion = ""
	}
	m.Skills[slug] = prev
	if err := s.writeManifestLocked(m); err != nil {
		return nil, err
	}
	s.setManifestLocked(m.Skills)
	s.gen.Add(1)
	if s.OnTeamShare != nil {
		s.OnTeamShare(before, prev)
	}
	log.Printf("[COMPANY_SKILLS] event=update_access slug=%s actor=%s access=%s allowed_users=%d allowed_teams=%d", slug, actor.UserID, prev.Access, len(prev.AllowedUsers), len(prev.AllowedTeams))
	out := cloneSkillSummary(prev)
	return &out, nil
}

// Delete removes a company skill.
func (s *Store) Delete(actor string, isAdmin bool, slug string) error {
	return s.DeleteFor(Actor{UserID: actor, IsAdmin: isAdmin}, slug)
}

// DeleteFor removes a company skill. Admins may delete any skill; the original publisher may delete their own text-only skill.
func (s *Store) DeleteFor(actor Actor, slug string) error {
	if strings.TrimSpace(actor.UserID) == "" {
		return csErr("UNAUTHENTICATED", "Authentication is required.")
	}
	slug = NormalizeSlug(slug)
	if !slugPattern.MatchString(slug) {
		return csErr("INVALID_ARGUMENT", "Invalid skill slug.")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()

	m := manifestRecord{Skills: s.cloneManifestLocked()}
	prev, exists := m.Skills[slug]
	if !exists {
		return csErr("NOT_FOUND", "Company skill not found.")
	}
	prev = normalizeSummaryDefaults(prev)
	if !CanManage(prev, actor) {
		log.Printf("[COMPANY_SKILLS] event=delete_refused slug=%s actor=%s reason=forbidden", slug, actor.UserID)
		return csErr("FORBIDDEN", "Only an administrator (or the author of a text-only skill) can delete this company skill.")
	}
	if err := os.RemoveAll(filepath.Join(s.root, slug)); err != nil {
		return err
	}
	delete(m.Skills, slug)
	if err := s.writeManifestLocked(m); err != nil {
		return err
	}
	s.setManifestLocked(m.Skills)
	s.gen.Add(1)
	if s.OnTeamShare != nil {
		s.OnTeamShare(prev, SkillSummary{})
	}
	log.Printf("[COMPANY_SKILLS] event=delete slug=%s actor=%s", slug, actor.UserID)
	return nil
}

// ImportFromBrainSkillsDir performs a non-destructive one-time copy of any SKILL.md packages
// or standalone skill .md files found under <brainLiveDir>/Skills/* or
// <brainLiveDir>/<folder>/Skills/* (case-insensitive Skills/skills) into the standalone store
// when that slug is not already present.
func (s *Store) ImportFromBrainSkillsDir(brainLiveDir string) (int, error) {
	if strings.TrimSpace(brainLiveDir) == "" {
		return 0, nil
	}
	var skillsDirs []string
	seenDirs := map[string]bool{}
	addSkillsDir := func(parent string) {
		for _, candidate := range []string{"Skills", "skills"} {
			p := filepath.Join(parent, candidate)
			if fi, err := os.Stat(p); err == nil && fi.IsDir() && !seenDirs[p] {
				seenDirs[p] = true
				skillsDirs = append(skillsDirs, p)
			}
		}
	}
	addSkillsDir(brainLiveDir)
	if topEntries, err := os.ReadDir(brainLiveDir); err == nil {
		for _, te := range topEntries {
			if !te.IsDir() || strings.HasPrefix(te.Name(), ".") || strings.EqualFold(te.Name(), "skills") {
				continue
			}
			addSkillsDir(filepath.Join(brainLiveDir, te.Name()))
		}
	}
	if len(skillsDirs) == 0 {
		return 0, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lock()
	if err != nil {
		return 0, err
	}
	defer unlock()

	m := s.reconcileManifestLocked()
	imported := 0
	for _, skillsDir := range skillsDirs {
		entries, err := os.ReadDir(skillsDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".") || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			files := map[string][]byte{}
			var relPaths []string
			var slug string

			if entry.IsDir() {
				srcDir := filepath.Join(skillsDir, entry.Name())
				if _, err := os.Stat(filepath.Join(srcDir, SkillFile)); err != nil {
					continue
				}
				slug = NormalizeSlug(entry.Name())
				if !slugPattern.MatchString(slug) {
					continue
				}
				if _, exists := m.Skills[slug]; exists {
					continue
				}
				walkErr := filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, e error) error {
					if e != nil || d.Type()&os.ModeSymlink != 0 {
						return nil
					}
					rel, err := filepath.Rel(srcDir, p)
					if err != nil || rel == "." {
						return nil
					}
					rel = filepath.ToSlash(rel)
					for _, seg := range strings.Split(rel, "/") {
						if strings.HasPrefix(seg, ".") {
							if d.IsDir() {
								return filepath.SkipDir
							}
							return nil
						}
					}
					if d.IsDir() {
						return nil
					}
					if executableExtension(d.Name()) {
						return nil
					}
					data, err := os.ReadFile(p)
					if err != nil || len(data) > MaxBinaryFileBytes || (!isText(data) && isExecutable(data)) {
						return nil
					}
					files[rel] = data
					relPaths = append(relPaths, rel)
					return nil
				})
				if walkErr != nil || len(files) == 0 || files[SkillFile] == nil {
					continue
				}
			} else if strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
				lower := strings.ToLower(entry.Name())
				if lower == "readme.md" || lower == "index.md" {
					continue
				}
				stem := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
				slug = NormalizeSlug(stem)
				if !slugPattern.MatchString(slug) {
					continue
				}
				if _, exists := m.Skills[slug]; exists {
					continue
				}
				data, err := os.ReadFile(filepath.Join(skillsDir, entry.Name()))
				if err != nil || len(data) == 0 || len(data) > MaxTextFileBytes || !isText(data) {
					continue
				}
				files[SkillFile] = data
				relPaths = []string{SkillFile}
			} else {
				continue
			}

			if err := s.writePackageAtomicLocked(slug, files); err != nil {
				continue
			}
			fmName, fmDesc := ParseSkillFrontmatter(string(files[SkillFile]))
			if fmName == "" {
				fmName = slug
			}
			m.Skills[slug] = SkillSummary{
				Slug:            slug,
				Name:            fmName,
				Description:     fmDesc,
				Version:         computePackageVersion(files),
				DisplayVersion:  "1.0",
				HasScripts:      PathsHaveScripts(relPaths),
				FileCount:       len(files),
				PublishedBy:     "brain-import",
				PublishedByName: "Brain import",
				UpdatedAt:       time.Now().UTC().Format(time.RFC3339Nano),
				UpdatedBy:       "brain-import",
				UpdatedByName:   "Brain import",
				Access:          AccessCompany,
			}
			imported++
			relSource, _ := filepath.Rel(brainLiveDir, filepath.Join(skillsDir, entry.Name()))
			log.Printf("[COMPANY_SKILLS] event=import_from_brain slug=%s source=%s files=%d has_scripts=%t", slug, filepath.ToSlash(relSource), len(files), m.Skills[slug].HasScripts)
		}
	}
	if imported > 0 {
		if err := s.writeManifestLocked(m); err != nil {
			return imported, err
		}
		s.setManifestLocked(m.Skills)
		s.gen.Add(1)
	} else {
		s.setManifestLocked(m.Skills)
	}
	return imported, nil
}

func (s *Store) reconcileManifestLocked() manifestRecord {
	m := s.readManifestLocked()
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return m
	}
	seen := map[string]bool{}
	changed := false
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		slug := entry.Name()
		dir := filepath.Join(s.root, slug)
		entryFile := SkillFile
		// Do not reconstruct missing publication ACLs from an orphaned plugin tree.
		if m.Skills[slug].IsPlugin() {
			entryFile = pluginManifest
		}
		if _, err := os.Stat(filepath.Join(dir, entryFile)); err != nil {
			continue
		}
		seen[slug] = true
		if _, ok := m.Skills[slug]; !ok {
			if pkg, err := readPackageFromDisk(dir, slug, SkillSummary{}); err == nil {
				m.Skills[slug] = pkg.SkillSummary
				changed = true
			}
		}
	}
	for slug := range m.Skills {
		if !seen[slug] {
			delete(m.Skills, slug)
			changed = true
		}
	}
	if changed {
		_ = s.writeManifestLocked(m)
	}
	s.count.Store(int64(len(m.Skills)))
	return m
}

func (s *Store) writePackageAtomicLocked(slug string, files map[string][]byte) error {
	staging := filepath.Join(s.root, ".staging-"+slug+"-"+uuid.NewString())
	if err := os.MkdirAll(staging, 0700); err != nil {
		return err
	}
	defer os.RemoveAll(staging)

	for rel, data := range files {
		dst := filepath.Join(staging, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0600); err != nil {
			return err
		}
	}

	target := filepath.Join(s.root, slug)
	backup := filepath.Join(s.root, ".old-"+slug+"-"+uuid.NewString())
	hadOld := false
	if _, err := os.Stat(target); err == nil {
		if err := os.Rename(target, backup); err != nil {
			return err
		}
		hadOld = true
	}
	if err := os.Rename(staging, target); err != nil {
		if hadOld {
			_ = os.Rename(backup, target)
		}
		return err
	}
	if hadOld {
		_ = os.RemoveAll(backup)
	}
	return nil
}

func readPackageFromDisk(dir, slug string, cached SkillSummary) (*SkillPackage, error) {
	rawMap := map[string][]byte{}
	var relPaths []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, e error) error {
		if e != nil || d.Type()&os.ModeSymlink != 0 {
			return e
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		for _, seg := range strings.Split(rel, "/") {
			if strings.HasPrefix(seg, ".") {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rawMap[rel] = data
		relPaths = append(relPaths, rel)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(relPaths)
	files := make([]SkillFileInput, 0, len(relPaths))
	for _, rel := range relPaths {
		data := rawMap[rel]
		if isText(data) {
			files = append(files, SkillFileInput{Path: rel, Content: string(data)})
		} else {
			files = append(files, SkillFileInput{Path: rel, ContentBase64: base64.StdEncoding.EncodeToString(data)})
		}
	}
	fmName, fmDesc := ParseSkillFrontmatter(string(rawMap[SkillFile]))
	if cached.IsPlugin() {
		if computePackageVersion(rawMap) != cached.Version {
			return nil, csErr("NOT_FOUND", "Plugin content no longer matches the published release.")
		}
		return &SkillPackage{SkillSummary: cloneSkillSummary(cached), Files: files}, nil
	}
	if fmName == "" {
		fmName = slug
	}
	cached = normalizeSummaryDefaults(cached)
	summary := normalizeSummaryDefaults(SkillSummary{
		Slug:             slug,
		Name:             fmName,
		Description:      fmDesc,
		Version:          computePackageVersion(rawMap),
		HasScripts:       PathsHaveScripts(relPaths),
		FileCount:        len(files),
		PublishedBy:      cached.PublishedBy,
		PublishedByName:  cached.PublishedByName,
		PublishedByEmail: cached.PublishedByEmail,
		UpdatedAt:        cached.UpdatedAt,
		UpdatedBy:        cached.UpdatedBy,
		UpdatedByName:    cached.UpdatedByName,
		Access:           cached.Access,
		AllowedUsers:     cached.AllowedUsers,
		AllowedTeams:     cached.AllowedTeams,
	})
	return &SkillPackage{SkillSummary: summary, Files: files}, nil
}

// NormalizeSlug converts a skill name or path segment to kebab-case.
func NormalizeSlug(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "/") {
		raw = path.Base(strings.TrimRight(raw, "/"))
	}
	var b strings.Builder
	for _, r := range strings.ToLower(raw) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// PathsHaveScripts reports whether any file in a skill package is a script.
func PathsHaveScripts(paths []string) bool {
	for _, p := range paths {
		if strings.HasPrefix(p, "scripts/") || scriptExtensions[strings.ToLower(path.Ext(p))] {
			return true
		}
	}
	return false
}

// ParseSkillFrontmatter extracts name and description from SKILL.md YAML frontmatter.
func ParseSkillFrontmatter(content string) (name, description string) {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(content, "---\n") {
		return "", ""
	}
	end := strings.Index(content[4:], "\n---")
	if end < 0 {
		return "", ""
	}
	for _, line := range strings.Split(content[4:4+end], "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch strings.TrimSpace(key) {
		case "name":
			name = value
		case "description":
			description = value
		}
	}
	return name, description
}

func computePackageVersion(files map[string][]byte) string {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write(files[k])
		h.Write([]byte{0})
	}
	return "v_" + hex.EncodeToString(h.Sum(nil))[:24]
}

// PackageVersion is the version a skill with these files has once it is saved.
func PackageVersion(files []SkillFileInput) (string, error) {
	decoded := make(map[string][]byte, len(files))
	for _, f := range files {
		rel, err := cleanSkillRelPath(f.Path)
		if err != nil {
			return "", err
		}
		data, _, err := decodeSkillFile(f)
		if err != nil {
			return "", err
		}
		decoded[rel] = data
	}
	return computePackageVersion(decoded), nil
}

func cleanSkillRelPath(raw string) (string, error) {
	p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
		return "", csErr("INVALID_ARGUMENT", "Invalid skill file path: "+raw)
	}
	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", csErr("INVALID_ARGUMENT", "Invalid skill file path: "+raw)
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if strings.HasPrefix(seg, ".") || !validSeg.MatchString(seg) {
			return "", csErr("INVALID_ARGUMENT", "Invalid skill path segment: "+seg)
		}
	}
	return cleaned, nil
}

func decodeSkillFile(f SkillFileInput) ([]byte, bool, error) {
	if f.Content != "" && f.ContentBase64 != "" {
		return nil, false, csErr("INVALID_ARGUMENT", "Specify either content or content_base64 for "+f.Path)
	}
	if f.ContentBase64 != "" {
		if len(f.ContentBase64) > base64.StdEncoding.EncodedLen(MaxBinaryFileBytes) {
			return nil, false, csErr("LIMIT_EXCEEDED", f.Path+" exceeds 50 MiB limit.")
		}
		raw, err := base64.StdEncoding.DecodeString(f.ContentBase64)
		if err != nil {
			return nil, false, csErr("INVALID_ARGUMENT", f.Path+" has invalid base64.")
		}
		if len(raw) > MaxBinaryFileBytes {
			return nil, false, csErr("LIMIT_EXCEEDED", f.Path+" exceeds 50 MiB limit.")
		}
		if isText(raw) {
			norm := strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\r", "\n")
			return []byte(norm), false, nil
		}
		return raw, true, nil
	}
	if len(f.Content) > MaxTextFileBytes {
		return nil, false, csErr("LIMIT_EXCEEDED", f.Path+" exceeds 10 MiB text limit.")
	}
	if !utf8.ValidString(f.Content) {
		return nil, false, csErr("INVALID_ARGUMENT", f.Path+" must be valid UTF-8.")
	}
	norm := strings.ReplaceAll(strings.ReplaceAll(f.Content, "\r\n", "\n"), "\r", "\n")
	return []byte(norm), false, nil
}

func isText(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	for _, r := range string(b) {
		if unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' {
			return false
		}
	}
	return true
}

func isExecutable(b []byte) bool {
	if len(b) < 4 {
		return len(b) >= 2 && b[0] == 'M' && b[1] == 'Z'
	}
	switch string(b[:4]) {
	case "\x7fELF", "\xfe\xed\xfa\xce", "\xfe\xed\xfa\xcf", "\xce\xfa\xed\xfe", "\xcf\xfa\xed\xfe", "\xca\xfe\xba\xbe":
		return true
	}
	return b[0] == 'M' && b[1] == 'Z'
}

func executableExtension(name string) bool {
	i := strings.LastIndex(name, ".")
	return i >= 0 && executableExtensions[strings.ToLower(name[i:])]
}
