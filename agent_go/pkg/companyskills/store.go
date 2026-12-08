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
	"sort"
	"strings"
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
)

var (
	slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	validSeg    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._()+-]{0,127}$`)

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

type SkillSummary struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	HasScripts  bool   `json:"has_scripts"`
	FileCount   int    `json:"file_count"`
	UpdatedAt   string `json:"updated_at"`
	UpdatedBy   string `json:"updated_by"`
}

type SkillPackage struct {
	SkillSummary
	Files []SkillFileInput `json:"files"`
}

type manifestRecord struct {
	Skills map[string]SkillSummary `json:"skills"`
}

type Store struct {
	root string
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
	return &Store{root: abs}, nil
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

// List returns all company skills matching query (against slug, name, description).
func (s *Store) List(query string) ([]SkillSummary, error) {
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()

	m := s.reconcileManifestLocked()
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]SkillSummary, 0, len(m.Skills))
	for _, item := range m.Skills {
		if q != "" && !strings.Contains(strings.ToLower(item.Slug+" "+item.Name+" "+item.Description), q) {
			continue
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

// Get returns a complete company skill package (all files) by slug.
func (s *Store) Get(slug string) (*SkillPackage, error) {
	slug = NormalizeSlug(slug)
	if !slugPattern.MatchString(slug) {
		return nil, csErr("INVALID_ARGUMENT", "Invalid skill slug.")
	}
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()

	dir := filepath.Join(s.root, slug)
	if _, err := os.Stat(filepath.Join(dir, SkillFile)); err != nil {
		return nil, csErr("NOT_FOUND", "Company skill not found.")
	}
	m := s.reconcileManifestLocked()
	pkg, err := readPackageFromDisk(dir, slug, m.Skills[slug])
	if err != nil {
		return nil, err
	}
	return pkg, nil
}

// Publish validates and atomically writes a company skill package.
// Text-only skills can be published by any signed-in user; skills containing scripts require an admin.
func (s *Store) Publish(actor string, isAdmin bool, slug string, files []SkillFileInput) (*SkillSummary, error) {
	if strings.TrimSpace(actor) == "" {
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
	if !hasSkillMD {
		return nil, csErr("INVALID_ARGUMENT", "A skill package must include SKILL.md.")
	}

	fmName, fmDesc := ParseSkillFrontmatter(skillMDText)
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
	if hasScripts && !isAdmin {
		log.Printf("[COMPANY_SKILLS] event=publish_refused slug=%s actor=%s reason=scripts_require_admin", slug, actor)
		return nil, csErr("FORBIDDEN", "Publishing a company skill that contains scripts requires an administrator.")
	}

	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()

	m := s.reconcileManifestLocked()
	if prev, exists := m.Skills[slug]; exists && prev.HasScripts && !isAdmin {
		log.Printf("[COMPANY_SKILLS] event=publish_refused slug=%s actor=%s reason=existing_scripts_require_admin", slug, actor)
		return nil, csErr("FORBIDDEN", "Updating a company skill that contains scripts requires an administrator.")
	}

	if err := s.writePackageAtomicLocked(slug, decoded); err != nil {
		return nil, err
	}

	summary := SkillSummary{
		Slug:        slug,
		Name:        fmName,
		Description: fmDesc,
		Version:     computePackageVersion(decoded),
		HasScripts:  hasScripts,
		FileCount:   len(decoded),
		UpdatedAt:   time.Now().UTC().Format(time.RFC3339Nano),
		UpdatedBy:   actor,
	}
	m.Skills[slug] = summary
	if err := s.writeManifestLocked(m); err != nil {
		return nil, err
	}
	log.Printf("[COMPANY_SKILLS] event=publish slug=%s version=%s files=%d has_scripts=%t actor=%s", summary.Slug, summary.Version, summary.FileCount, summary.HasScripts, actor)
	return &summary, nil
}

// Delete removes a company skill. Admins may delete any skill; the publisher may delete their own text-only skill.
func (s *Store) Delete(actor string, isAdmin bool, slug string) error {
	if strings.TrimSpace(actor) == "" {
		return csErr("UNAUTHENTICATED", "Authentication is required.")
	}
	slug = NormalizeSlug(slug)
	if !slugPattern.MatchString(slug) {
		return csErr("INVALID_ARGUMENT", "Invalid skill slug.")
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()

	m := s.reconcileManifestLocked()
	prev, exists := m.Skills[slug]
	if !exists {
		return csErr("NOT_FOUND", "Company skill not found.")
	}
	if !isAdmin && (prev.HasScripts || prev.UpdatedBy != actor) {
		log.Printf("[COMPANY_SKILLS] event=delete_refused slug=%s actor=%s reason=forbidden", slug, actor)
		return csErr("FORBIDDEN", "Only an administrator (or the author of a text-only skill) can delete this company skill.")
	}
	if err := os.RemoveAll(filepath.Join(s.root, slug)); err != nil {
		return err
	}
	delete(m.Skills, slug)
	if err := s.writeManifestLocked(m); err != nil {
		return err
	}
	log.Printf("[COMPANY_SKILLS] event=delete slug=%s actor=%s", slug, actor)
	return nil
}

// ImportFromBrainSkillsDir performs a non-destructive one-time copy of any SKILL.md packages found
// under <brainLiveDir>/Skills/* into the standalone store when that slug is not already present.
func (s *Store) ImportFromBrainSkillsDir(brainLiveDir string) (int, error) {
	if strings.TrimSpace(brainLiveDir) == "" {
		return 0, nil
	}
	skillsDir := ""
	for _, candidate := range []string{"Skills", "skills"} {
		p := filepath.Join(brainLiveDir, candidate)
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			skillsDir = p
			break
		}
	}
	if skillsDir == "" {
		return 0, nil
	}

	unlock, err := s.lock()
	if err != nil {
		return 0, err
	}
	defer unlock()

	m := s.reconcileManifestLocked()
	entries, err := os.ReadDir(skillsDir)
	if err != nil {
		return 0, err
	}
	imported := 0
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		srcDir := filepath.Join(skillsDir, entry.Name())
		if _, err := os.Stat(filepath.Join(srcDir, SkillFile)); err != nil {
			continue
		}
		slug := NormalizeSlug(entry.Name())
		if !slugPattern.MatchString(slug) {
			continue
		}
		if _, exists := m.Skills[slug]; exists {
			continue
		}
		files := map[string][]byte{}
		var relPaths []string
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
		if err := s.writePackageAtomicLocked(slug, files); err != nil {
			continue
		}
		fmName, fmDesc := ParseSkillFrontmatter(string(files[SkillFile]))
		if fmName == "" {
			fmName = slug
		}
		m.Skills[slug] = SkillSummary{
			Slug:        slug,
			Name:        fmName,
			Description: fmDesc,
			Version:     computePackageVersion(files),
			HasScripts:  PathsHaveScripts(relPaths),
			FileCount:   len(files),
			UpdatedAt:   time.Now().UTC().Format(time.RFC3339Nano),
			UpdatedBy:   "brain-import",
		}
		imported++
		log.Printf("[COMPANY_SKILLS] event=import_from_brain slug=%s files=%d has_scripts=%t", slug, len(files), m.Skills[slug].HasScripts)
	}
	if imported > 0 {
		if err := s.writeManifestLocked(m); err != nil {
			return imported, err
		}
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
		if _, err := os.Stat(filepath.Join(dir, SkillFile)); err != nil {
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
	if fmName == "" {
		fmName = slug
	}
	summary := SkillSummary{
		Slug:        slug,
		Name:        fmName,
		Description: fmDesc,
		Version:     computePackageVersion(rawMap),
		HasScripts:  PathsHaveScripts(relPaths),
		FileCount:   len(files),
		UpdatedAt:   cached.UpdatedAt,
		UpdatedBy:   cached.UpdatedBy,
	}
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
