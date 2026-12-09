package knowledgebase

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/workspace/handlers"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

func (s *Service) execute(ctx context.Context, p Principal, tool string, a map[string]any) (any, []fileChange, error) {
	switch tool {
	case "manage_knowledgebase_access":
		return s.manage(ctx, p, a)
	case "get_knowledgebase_access":
		v, e := s.access(p, a)
		return v, nil, e
	case "create_knowledgebase_folder":
		return s.createFolder(p, a)
	case "create_knowledgebase":
		return s.createEntry(p, a)
	case "update_knowledgebase":
		return s.updateEntry(p, a)
	case "delete_knowledgebase":
		return s.deleteEntry(p, a)
	case "move_knowledgebase":
		return s.moveEntry(p, a)
	case "restore_knowledgebase":
		return s.restoreEntry(ctx, p, a)
	case "read_knowledgebase":
		v, e := s.readEntry(p, a)
		return v, nil, e
	case "list_knowledgebase", "list_knowledgebase_folders":
		v, e := s.list(p, tool, a)
		return v, nil, e
	case "search_knowledgebase":
		v, e := s.search(ctx, p, a)
		return v, nil, e
	case "list_knowledgebase_changes":
		v, e := s.listChanges(ctx, p, a)
		return v, nil, e
	case "read_knowledgebase_diff":
		v, e := s.noteDiff(ctx, p, a)
		return v, nil, e
	case "get_knowledgebase_backup_status":
		v, e := s.backupStatus(p, a)
		return v, nil, e
	}
	return nil, nil, badArg("Unsupported tool.")
}
func (s *Service) collision(r folderRegistry, name string) bool {
	if files, e := os.ReadDir(filepath.Join(s.live, filepath.FromSlash(r.Path))); e == nil {
		for _, f := range files {
			if strings.EqualFold(f.Name(), name) {
				return true
			}
		}
	}
	for _, e := range r.Entries {
		if strings.EqualFold(e.Filename, name) {
			return true
		}
	}
	rs, _ := s.registries()
	for _, f := range rs {
		if strings.EqualFold(f.Path, childPath(r.Path, name)) {
			return true
		}
	}
	return false
}
func (s *Service) createFolder(p Principal, a map[string]any) (any, []fileChange, error) {
	r, err := s.resolveFolder(p, a, roleEditor)
	if err != nil {
		return nil, nil, err
	}
	name := stringArg(a, "name")
	if !validName(name, false) {
		return nil, nil, badArg("Invalid folder name.")
	}
	cp := childPath(r.Path, name)
	if err = validatePath(cp, false); err != nil {
		return nil, nil, err
	}
	if s.collision(r, name) {
		return nil, nil, kbErr("NAME_CONFLICT", "A sibling with this name already exists.")
	}
	nr := folderRegistry{ID: "folder_" + uuid.NewString(), Path: cp, Entries: []Entry{}, Deletions: []Deletion{}}
	result := map[string]any{"folder_id": nr.ID, "folder_path": nr.Path, "name": name}

	return result, []fileChange{jsonChange(s.registryPath(cp), nr)}, nil
}
func validateMetadata(e *Entry) error {
	if e.Type != "skill" && e.Type != "note" && e.Type != "fact" && e.Type != "source" {
		return badArg("type must be skill, note, fact, or source.")
	}
	if strings.TrimSpace(e.Title) == "" {
		return badArg("title is required.")
	}
	if utf8.RuneCountInString(e.Title) > 200 || utf8.RuneCountInString(e.Description) > 4000 || len(e.Tags) > 50 {
		return kbErr("LIMIT_EXCEEDED", "Metadata exceeds its limit.")
	}
	seen := make(map[string]bool, len(e.Tags))
	for _, t := range e.Tags {
		if strings.TrimSpace(t) == "" {
			return badArg("Tags must be non-empty.")
		}
		if seen[t] {
			return badArg("Tags must be unique.")
		}
		seen[t] = true
		if utf8.RuneCountInString(t) > 64 {
			return kbErr("LIMIT_EXCEEDED", "A tag exceeds 64 characters.")
		}
	}
	return nil
}

// All content and patch contexts use the same UTF-8, LF representation. Control
// characters other than ordinary text whitespace indicate binary input.
func normalizeText(text string, limit int, label string) (string, error) {
	if len(text) > limit {
		return "", kbErr("LIMIT_EXCEEDED", label+" exceeds its byte limit.")
	}
	if !utf8.ValidString(text) {
		return "", badArg("%s must be valid UTF-8 text.", label)
	}
	for _, r := range text {
		if unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' {
			return "", badArg("%s must not contain binary control characters or NUL bytes.", label)
		}
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n"), nil
}

// isText reports whether b is UTF-8 without binary control characters (tab, newline and carriage return allowed).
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

// isExecutable recognises compiled programs by signature: ELF, Windows PE ("MZ"), Mach-O (32/64-bit, both byte orders)
// and universal/fat Mach-O or Java class files (0xCAFEBABE).
func isExecutable(b []byte) bool {
	if len(b) < 4 {
		return len(b) >= 2 && b[0] == 'M' && b[1] == 'Z'
	}
	head := string(b[:4])
	switch head {
	case "\x7fELF", "\xfe\xed\xfa\xce", "\xfe\xed\xfa\xcf", "\xce\xfa\xed\xfe", "\xcf\xfa\xed\xfe", "\xca\xfe\xba\xbe":
		return true
	}
	return b[0] == 'M' && b[1] == 'Z'
}

// maxFileBytes caps one file of any type (decks, spreadsheets and images are larger than notes); text keeps its
// 10 MiB limit because it is searched and read by line.
const maxFileBytes = 50 << 20

// fileBytes stores text normalized (LF line endings) and anything else exactly as given, marked binary.
func fileBytes(raw []byte, label string) ([]byte, bool, error) {
	if len(raw) > maxFileBytes {
		return nil, false, kbErr("LIMIT_EXCEEDED", label+" exceeds its byte limit.")
	}
	if !isText(raw) {
		if isExecutable(raw) {
			return nil, false, badArg("%s is a program; Brain does not store executables.", label)
		}
		return raw, true, nil
	}
	text, err := normalizeText(string(raw), 10*1024*1024, label)
	return []byte(text), false, err
}

// contentArg reads content (text) or content_base64 (any file). has is false when neither was supplied.
func contentArg(a map[string]any) (data []byte, binary, has bool, err error) {
	text, hasText := a["content"]
	encoded, hasEncoded := a["content_base64"]
	switch {
	case hasText && hasEncoded:
		return nil, false, true, badArg("Choose content or content_base64, never both.")
	case hasText:
		str, ok := text.(string)
		if !ok {
			return nil, false, true, badArg("content must be a string.")
		}
		str, err = normalizeText(str, 10*1024*1024, "Content")
		return []byte(str), false, true, err
	case hasEncoded:
		str, ok := encoded.(string)
		if !ok || len(str) > base64.StdEncoding.EncodedLen(maxFileBytes) {
			return nil, false, true, badArg("content_base64 must be a base64 string of at most 50 MiB of data.")
		}
		raw, decodeErr := base64.StdEncoding.DecodeString(str)
		if decodeErr != nil {
			return nil, false, true, badArg("content_base64 is not valid base64.")
		}
		data, binary, err = fileBytes(raw, "Content")
		return data, binary, true, err
	}
	return nil, false, false, nil
}

func tagsArg(v any) ([]string, error) {
	switch ts := v.(type) {
	case []string:
		return ts, nil
	case []any:
		out := make([]string, len(ts))
		for i, t := range ts {
			str, ok := t.(string)
			if !ok {
				return nil, badArg("tags must contain strings.")
			}
			out[i] = str
		}
		return out, nil
	default:
		return nil, badArg("tags must be an array of strings.")
	}
}
func defaultEntryTitle(filename string) string {
	base := strings.TrimSpace(filename)
	if i := strings.LastIndex(base, "."); i > 0 {
		base = base[:i]
	}
	base = strings.NewReplacer("-", " ", "_", " ").Replace(base)
	base = strings.Join(strings.Fields(base), " ")
	if base == "" {
		return filename
	}
	return base
}

func (s *Service) createEntry(p Principal, a map[string]any) (any, []fileChange, error) {
	if rawPath := strings.TrimSpace(stringArg(a, "path")); rawPath != "" {
		if _, hasFolder := a["folder_path"]; hasFolder {
			return nil, nil, badArg("Pass either path or folder_path + filename, not both.")
		}
		if _, hasFolderID := a["folder_id"]; hasFolderID {
			return nil, nil, badArg("Pass either path or folder_id + filename, not both.")
		}
		if _, hasFilename := a["filename"]; hasFilename {
			return nil, nil, badArg("Pass either path or folder_path + filename, not both.")
		}
		cleanPath := strings.TrimPrefix(strings.ReplaceAll(rawPath, "\\", "/"), "/")
		folderPath, fileName := "", cleanPath
		if idx := strings.LastIndex(cleanPath, "/"); idx >= 0 {
			folderPath = cleanPath[:idx]
			fileName = cleanPath[idx+1:]
		}
		a = merge(a, map[string]any{"folder_path": folderPath, "filename": fileName})
		delete(a, "path")
	}
	r, err := s.resolveFolder(p, a, roleEditor)
	if err != nil {
		return nil, nil, err
	}
	name := stringArg(a, "filename")
	if !validName(name, true) {
		return nil, nil, badArg("Invalid filename.")
	}
	ep := childPath(r.Path, name)
	if err = validatePath(ep, true); err != nil {
		return nil, nil, err
	}
	if s.collision(r, name) {
		return nil, nil, kbErr("NAME_CONFLICT", "A sibling with this name already exists.")
	}
	data, binary, hasData, err := contentArg(a)
	if err != nil {
		return nil, nil, err
	}
	if !hasData {
		return nil, nil, badArg("content or content_base64 is required.")
	}
	if !binary {
		if err = checkContentSecrets(string(data)); err != nil {
			return nil, nil, err
		}
	}
	tags := []string{}
	if v, has := a["tags"]; has {
		tags, err = tagsArg(v)
		if err != nil {
			return nil, nil, err
		}
	}
	description := ""
	if v, has := a["description"]; has {
		var ok bool
		description, ok = v.(string)
		if !ok {
			return nil, nil, badArg("description must be a string.")
		}
	}
	entryType := strings.TrimSpace(stringArg(a, "type"))
	if entryType == "" {
		entryType = "note"
	}
	title := strings.TrimSpace(stringArg(a, "title"))
	if title == "" {
		title = defaultEntryTitle(name)
	}
	now := stamp()
	e := Entry{ID: "entry_" + uuid.NewString(), FolderID: r.ID, FolderPath: r.Path, Path: ep, Filename: name, Type: entryType, Title: title, Description: description, Tags: tags, Sequence: 1, ContentSequence: 1, Fingerprint: digest(data), CreatedAt: now, UpdatedAt: now, CreatedBy: p.IdentityID, UpdatedBy: p.IdentityID, Binary: binary}
	if err = validateMetadata(&e); err != nil {
		return nil, nil, err
	}
	e.Version = entryVersion(e)
	r.Entries = append(r.Entries, e)
	result := entryResult(e, true)
	return result, []fileChange{{Path: filepath.Join(s.live, filepath.FromSlash(e.Path)), Data: data}, jsonChange(s.registryPath(r.Path), r)}, nil
}
func publicEntry(e Entry) map[string]any {
	m := asMap(e)
	delete(m, "sequence")
	delete(m, "content_sequence")
	delete(m, "fingerprint")
	return m
}
func entryResult(e Entry, changed bool) map[string]any {
	m := publicEntry(e)
	m["changed"] = changed
	m["entry"] = publicEntry(e)
	return m
}
func (s *Service) entryContent(e Entry) ([]byte, error) {
	p := filepath.Join(s.live, filepath.FromSlash(e.Path))
	fi, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, kbErr("STORAGE_UNAVAILABLE", "Content is not a regular file.")
	}
	b, err := os.ReadFile(p)
	if err == nil && digest(b) != e.Fingerprint {
		return nil, kbErr("STORAGE_UNAVAILABLE", "Content integrity check failed.")
	}
	return b, err
}
func (s *Service) updateEntry(p Principal, a map[string]any) (any, []fileChange, error) {
	e, r, err := s.resolveEntry(p, a, roleEditor)
	if err != nil {
		return nil, nil, err
	}
	if stringArg(a, "expected_version") != e.Version {
		return nil, nil, versionConflict(e)
	}
	_, hasOldStr := a["old_string"]
	_, hasNewStr := a["new_string"]
	hasEdit := hasOldStr || hasNewStr
	_, hasDiff := a["diff"]
	_, hasText := a["content"]
	_, hasEncoded := a["content_base64"]
	hasContent := hasText || hasEncoded
	modes := 0
	if hasEdit {
		modes++
	}
	if hasDiff {
		modes++
	}
	if hasContent {
		modes++
	}
	if modes > 1 {
		return nil, nil, badArg("Choose only one of old_string/new_string, diff, or content.")
	}
	if hasEdit && (!hasOldStr || !hasNewStr) {
		return nil, nil, badArg("Both old_string and new_string are required for a text replacement.")
	}
	if (hasDiff || hasEdit) && e.Binary {
		return nil, nil, badArg("A binary file cannot be patched; replace it with content_base64.")
	}
	old, err := s.entryContent(e)
	if err != nil {
		return nil, nil, err
	}
	data, binary := old, e.Binary
	if hasContent {
		data, binary, _, err = contentArg(a)
		if err != nil {
			return nil, nil, err
		}
	}
	if hasEdit {
		oldStr, ok1 := a["old_string"].(string)
		newStr, ok2 := a["new_string"].(string)
		if !ok1 || !ok2 {
			return nil, nil, badArg("old_string and new_string must be strings.")
		}
		oldStr, err = normalizeText(oldStr, 2*1024*1024, "old_string")
		if err != nil {
			return nil, nil, err
		}
		if oldStr == "" {
			return nil, nil, badArg("old_string must be non-empty.")
		}
		newStr, err = normalizeText(newStr, 10*1024*1024, "new_string")
		if err != nil {
			return nil, nil, err
		}
		replaceAll, _ := a["replace_all"].(bool)
		existing := string(old)
		matches := strings.Count(existing, oldStr)
		if matches == 0 {
			return nil, nil, kbErr("PATCH_FAILED", "old_string was not found in the entry; read the entry and match its exact text.")
		}
		if matches > 1 && !replaceAll {
			return nil, nil, kbErr("PATCH_FAILED", fmt.Sprintf("old_string matched %d times; include more surrounding context or pass replace_all=true.", matches))
		}
		var updated string
		if replaceAll {
			updated = strings.ReplaceAll(existing, oldStr, newStr)
		} else {
			updated = strings.Replace(existing, oldStr, newStr, 1)
		}
		updated, err = normalizeText(updated, 10*1024*1024, "Content")
		if err != nil {
			return nil, nil, err
		}
		data, binary = []byte(updated), false
	}
	if hasDiff {
		d, ok := a["diff"].(string)
		if !ok {
			return nil, nil, badArg("diff must be a string.")
		}
		d, err = normalizeText(d, 2*1024*1024, "Diff")
		if err != nil {
			return nil, nil, err
		}
		d, err = normalizeAndValidateDiff(d, e)
		if err != nil {
			return nil, nil, err
		}
		content, patchErr := handlers.ApplyDiffPatchDirect(string(old), d)
		if patchErr != nil {
			return nil, nil, kbErr("PATCH_FAILED", "The patch could not be applied completely. Consider using old_string and new_string instead.")
		}
		content, err = normalizeText(content, 10*1024*1024, "Content")
		if err != nil {
			return nil, nil, err
		}
		data, binary = []byte(content), false
	}
	if (hasContent || hasEdit || hasDiff) && !binary {
		if err = checkContentSecrets(string(data)); err != nil {
			return nil, nil, err
		}
	}
	before := e
	meta, hasMeta := a["metadata"]
	if hasMeta {
		m, ok := meta.(map[string]any)
		if !ok {
			return nil, nil, badArg("metadata must be an object.")
		}
		if len(m) == 0 && !hasContent && !hasDiff && !hasEdit {
			return nil, nil, badArg("Supply a content update or non-empty metadata.")
		}
		for k, v := range m {
			switch k {
			case "title", "description", "type":
				str, ok := v.(string)
				if !ok {
					return nil, nil, badArg("Metadata fields cannot be null and must have their declared types.")
				}
				switch k {
				case "title":
					e.Title = str
				case "description":
					e.Description = str
				case "type":
					e.Type = str
				}
			case "tags":
				e.Tags, err = tagsArg(v)
				if err != nil {
					return nil, nil, err
				}
			default:
				return nil, nil, badArg("Unknown metadata field.")
			}
		}
	}
	if !hasDiff && !hasContent && !hasEdit && !hasMeta {
		return nil, nil, badArg("Supply a content update or non-empty metadata.")
	}
	if err = validateMetadata(&e); err != nil {
		return nil, nil, err
	}
	e.Binary = binary
	newHash := digest(data)
	beforeJSON, _ := json.Marshal(before)
	afterJSON, _ := json.Marshal(e)
	changed := newHash != before.Fingerprint || string(beforeJSON) != string(afterJSON)
	if !changed {
		return entryResult(e, false), nil, nil
	}
	e.Sequence++
	if newHash != e.Fingerprint {
		e.ContentSequence = e.Sequence
	}
	e.Fingerprint = newHash
	e.Version = entryVersion(e)
	e.UpdatedAt = stamp()
	e.UpdatedBy = p.IdentityID
	for i := range r.Entries {
		if r.Entries[i].ID == e.ID {
			r.Entries[i] = e
		}
	}
	changes := []fileChange{jsonChange(s.registryPath(r.Path), r)}
	if newHash != before.Fingerprint {
		changes = append([]fileChange{{Path: filepath.Join(s.live, filepath.FromSlash(e.Path)), Data: data}}, changes...)
	}
	return entryResult(e, true), changes, nil
}
func versionConflict(e Entry) *Error {
	return &Error{Code: "VERSION_CONFLICT", Message: "The entry changed; read its current version and retry.", Details: map[string]any{"current_version": e.Version}}
}

var hunkHeader = regexp.MustCompile(`^@@ -([0-9]+)(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? @@(.*)$`)

// normalizeAndValidateDiff checks that the unified diff targets only the resolved entry and
// automatically recounts each hunk's @@ -oldStart,oldCount +newStart,newCount @@ header from
// the actual lines present in the hunk so LLM line-count slips do not cause spurious PATCH_FAILED errors.
func normalizeAndValidateDiff(diff string, e Entry) (string, error) {
	trailingNL := strings.HasSuffix(diff, "\n")
	lines := strings.Split(strings.TrimSuffix(diff, "\n"), "\n")
	if len(lines) < 3 || !strings.HasPrefix(lines[0], "--- ") || !strings.HasPrefix(lines[1], "+++ ") {
		return "", kbErr("PATCH_FAILED", "A single-file unified diff with headers and hunks is required.")
	}
	for _, line := range lines[:2] {
		name := strings.TrimSpace(line[4:])
		if i := strings.IndexByte(name, '\t'); i >= 0 {
			name = name[:i]
		}
		if strings.HasPrefix(name, "a/") || strings.HasPrefix(name, "b/") {
			name = name[2:]
		}
		if name != e.Path && name != e.Filename {
			return "", kbErr("PATCH_FAILED", "The patch must target only the resolved entry.")
		}
	}
	out := make([]string, 0, len(lines))
	out = append(out, lines[0], lines[1])
	at := 2
	hunks := 0
	for at < len(lines) {
		m := hunkHeader.FindStringSubmatch(lines[at])
		if m == nil {
			return "", kbErr("PATCH_FAILED", "The unified diff has an invalid hunk.")
		}
		oldStart, newStart, tail := m[1], m[3], m[5]
		at++
		oldSeen, newSeen := 0, 0
		hunkLines := []string{}
		for at < len(lines) && !strings.HasPrefix(lines[at], "@@ ") {
			line := lines[at]
			if line == `\ No newline at end of file` {
				hunkLines = append(hunkLines, line)
				at++
				continue
			}
			if line == "" {
				// Treat an empty line inside a hunk as a blank context line (" ").
				line = " "
			}
			switch line[0] {
			case ' ':
				oldSeen++
				newSeen++
			case '-':
				oldSeen++
			case '+':
				newSeen++
			default:
				return "", kbErr("PATCH_FAILED", "The unified diff has an invalid hunk line.")
			}
			hunkLines = append(hunkLines, line)
			at++
		}
		if oldSeen == 0 && newSeen == 0 {
			return "", kbErr("PATCH_FAILED", "The unified diff has an empty hunk.")
		}
		out = append(out, fmt.Sprintf("@@ -%s,%d +%s,%d @@%s", oldStart, oldSeen, newStart, newSeen, tail))
		out = append(out, hunkLines...)
		hunks++
	}
	if hunks == 0 {
		return "", kbErr("PATCH_FAILED", "The diff has no hunks.")
	}
	rebuilt := strings.Join(out, "\n")
	if trailingNL {
		rebuilt += "\n"
	}
	return rebuilt, nil
}
func (s *Service) deleteEntry(p Principal, a map[string]any) (any, []fileChange, error) {
	e, r, err := s.resolveEntry(p, a, roleEditor)
	if err != nil {
		return nil, nil, err
	}
	if stringArg(a, "expected_version") != e.Version {
		return nil, nil, versionConflict(e)
	}
	d := Deletion{ID: "deletion_" + uuid.NewString(), EntryID: e.ID, FolderID: r.ID, FolderPath: r.Path, Path: e.Path, Sequence: e.Sequence + 1, Actor: p.IdentityID, CreatedAt: stamp()}
	entries := make([]Entry, 0, len(r.Entries)-1)
	for _, v := range r.Entries {
		if v.ID != e.ID {
			entries = append(entries, v)
		}
	}
	r.Entries = entries
	r.Deletions = append(r.Deletions, d)
	result := asMap(d)
	result["deleted"] = true
	return result, []fileChange{{Path: filepath.Join(s.live, filepath.FromSlash(e.Path)), Delete: true}, jsonChange(s.registryPath(r.Path), r)}, nil
}

func numeric(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case float64:
		if n == float64(int(n)) {
			return int(n), true
		}
	case json.Number:
		i, e := n.Int64()
		return int(i), e == nil
	}
	return 0, false
}
func (s *Service) readEntry(p Principal, a map[string]any) (any, error) {
	e, _, err := s.resolveEntry(p, a, roleReader)
	if err != nil {
		return nil, err
	}
	b, err := s.entryContent(e)
	if err != nil {
		return nil, err
	}
	if e.Binary {
		if _, has := a["start_line"]; has {
			return nil, badArg("A binary file is read whole.")
		}
		if _, has := a["section"]; has {
			return nil, badArg("A binary file is read whole.")
		}
		result := publicEntry(e)
		result["entry"] = publicEntry(e)
		result["content_base64"] = base64.StdEncoding.EncodeToString(b)
		result["size"] = len(b)
		s.attachGraphLinksLocked(p, e.ID, result)
		return result, nil
	}
	content := string(b)
	lines := contentLines(content)
	start, end := 1, len(lines)
	_, hs := a["start_line"]
	_, he := a["end_line"]
	section, hsect := a["section"]
	if hsect && (hs || he) {
		return nil, badArg("Section and line selectors cannot be mixed.")
	}
	if hs || he {
		var ok bool
		if hs {
			start, ok = numeric(a["start_line"])
			if !ok || start < 1 {
				return nil, badArg("start_line must be a positive integer.")
			}
		} else {
			start = 1
		}
		if he {
			end, ok = numeric(a["end_line"])
			if !ok || end < start {
				return nil, badArg("Invalid line range.")
			}
		} else {
			end = len(lines)
		}
		if start > len(lines) {
			return nil, kbErr("RANGE_OUT_OF_BOUNDS", "The start line is beyond EOF.")
		}
		if end > len(lines) {
			end = len(lines)
		}
		content = strings.Join(lines[start-1:end], "\n")
		if end < len(lines) || strings.HasSuffix(string(b), "\n") {
			content += "\n"
		}
	}
	if hsect {
		var m map[string]any
		switch s := section.(type) {
		case string:
			m = map[string]any{"heading": s}
		case map[string]any:
			m = s
		default:
			return nil, badArg("section must be a heading string or {heading, occurrence} object.")
		}
		start, end, err = headingBounds(b, m)
		if err != nil {
			return nil, err
		}
		content = strings.Join(lines[start-1:end], "\n")
		if end < len(lines) || strings.HasSuffix(string(b), "\n") {
			content += "\n"
		}
	}
	result := publicEntry(e)
	result["entry"] = publicEntry(e)
	result["content"] = content
	result["total_lines"] = len(lines)
	result["start_line"] = start
	if len(lines) == 0 {
		result["start_line"] = 0
	}
	result["end_line"] = end
	s.attachGraphLinksLocked(p, e.ID, result)
	return result, nil
}

func (s *Service) attachGraphLinksLocked(p Principal, entryID string, result map[string]any) {
	backlinks, backlinksTruncated := s.entryBacklinksLocked(p, entryID)
	result["backlinks"] = backlinks
	if backlinksTruncated {
		result["backlinks_truncated"] = true
	}
	links, linksTruncated := s.entryOutlinksLocked(p, entryID)
	result["links"] = links
	if linksTruncated {
		result["links_truncated"] = true
	}
}
func contentLines(content string) []string {
	if content == "" {
		return []string{}
	}
	content = strings.TrimSuffix(content, "\n")
	return strings.Split(content, "\n")
}
func headingBounds(b []byte, selector map[string]any) (int, int, error) {
	heading, ok := selector["heading"].(string)
	if !ok {
		return 0, 0, badArg("section.heading must be a string.")
	}
	for k := range selector {
		if k != "heading" && k != "occurrence" {
			return 0, 0, badArg("Unknown section field.")
		}
	}
	type found struct {
		name         string
		level, start int
	}
	var hs []found
	doc := goldmark.DefaultParser().Parse(text.NewReader(b))
	ast.Walk(doc, func(n ast.Node, enter bool) (ast.WalkStatus, error) {
		if enter && n.Kind() == ast.KindHeading {
			h := n.(*ast.Heading)
			seg := h.Lines().At(0)
			line := strings.Count(string(b[:seg.Start]), "\n") + 1
			hs = append(hs, found{name: string(h.Text(b)), level: h.Level, start: line})
		}
		return ast.WalkContinue, nil
	})
	matches := []int{}
	for i, h := range hs {
		if h.name == heading {
			matches = append(matches, i)
		}
	}
	if len(matches) == 0 {
		return 0, 0, kbErr("SECTION_NOT_FOUND", "Heading section not found.")
	}
	occ := 1
	if v, present := selector["occurrence"]; present {
		var ok bool
		occ, ok = numeric(v)
		if !ok || occ < 1 {
			return 0, 0, badArg("occurrence must be a positive integer.")
		}
	} else if len(matches) > 1 {
		return 0, 0, kbErr("AMBIGUOUS_SECTION", "Specify occurrence for a repeated heading.")
	}
	if occ > len(matches) {
		return 0, 0, kbErr("SECTION_NOT_FOUND", "Heading section not found.")
	}
	idx := matches[occ-1]
	end := len(contentLines(string(b)))
	for i := idx + 1; i < len(hs); i++ {
		if hs[i].level <= hs[idx].level {
			end = hs[i].start - 1
			break
		}
	}
	return hs[idx].start, end, nil
}

type cursorRecord struct {
	Offset      int    `json:"offset"`
	Fingerprint string `json:"fingerprint"`
	Generation  int    `json:"generation"`
}

func (s *Service) paginate(p Principal, tool string, a map[string]any, items []any) (map[string]any, error) {
	limit := 50
	if v, present := a["limit"]; present {
		var ok bool
		limit, ok = numeric(v)
		if !ok || limit < 1 || limit > 100 {
			return nil, badArg("limit must be between 1 and 100.")
		}
	}
	copyArgs := map[string]any{}
	for k, v := range a {
		if k != "cursor" && k != "limit" {
			copyArgs[k] = v
		}
	}
	bind, _ := json.Marshal(map[string]any{"identity": p.IdentityID, "admin": p.IsAdmin, "caps": p.Caps, "tool": tool, "args": copyArgs})
	fingerprint := digest(bind)
	var generation int
	s.db.QueryRow(`SELECT value FROM security WHERE key='generation'`).Scan(&generation)
	offset := 0
	if cur := stringArg(a, "cursor"); cur != "" {
		b, e := base64.RawURLEncoding.DecodeString(cur)
		var c cursorRecord
		if e != nil || json.Unmarshal(b, &c) != nil || c.Fingerprint != fingerprint || c.Generation != generation || c.Offset < 0 {
			return nil, kbErr("CURSOR_INVALID", "The cursor is invalid or access has changed.")
		}
		offset = c.Offset
	}
	if offset > len(items) {
		offset = len(items)
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	result := map[string]any{"items": items[offset:end], "next_cursor": nil}
	if end < len(items) {
		b, _ := json.Marshal(cursorRecord{Offset: end, Fingerprint: fingerprint, Generation: generation})
		result["next_cursor"] = base64.RawURLEncoding.EncodeToString(b)
	}
	return result, nil
}
func (s *Service) listingScope(p Principal, a map[string]any) (folderRegistry, []folderRegistry, error) {
	if _, fp := a["folder_path"]; fp {
		if _, ip := a["folder_id"]; ip {
			return folderRegistry{}, nil, badArg("Specify one folder locator.")
		}
	}
	r, err := s.findFolder(stringArg(a, "folder_path"), stringArg(a, "folder_id"))
	if err != nil {
		return r, nil, err
	}
	rs, err := s.registries()
	if err != nil {
		return r, nil, err
	}
	if s.effective(p, r.Path) < roleReader {
		visible := false
		for _, child := range rs {
			if within(child.Path, r.Path) && s.effective(p, child.Path) >= roleReader {
				visible = true
				break
			}
		}
		if !visible {
			// Listing Brain's top level with no folder to see is not a hidden resource: say so and what to do, instead of
			// the bare "Resource not found." people got on server B (2026-10-09). Any other folder keeps the uniform answer.
			if stringArg(a, "folder_path") == "" && stringArg(a, "folder_id") == "" {
				return r, nil, kbErr("NOT_FOUND", "You do not have access to any Brain folder yet. Ask an administrator or a folder Owner to add you.")
			}
			return r, nil, kbErr("NOT_FOUND", "Resource not found.")
		}
	}
	return r, rs, nil
}
func (s *Service) list(p Principal, tool string, a map[string]any) (any, error) {
	r, rs, err := s.listingScope(p, a)
	if err != nil {
		return nil, err
	}
	depth := 1
	if v, ok := a["depth"]; ok {
		var valid bool
		depth, valid = numeric(v)
		if !valid || depth < 0 || depth > 1024 {
			return nil, badArg("depth must be a nonnegative integer.")
		}
	}
	items := []any{}
	folderItems := []any{}
	entryItems := []any{}
	glob := stringArg(a, "glob")
	if glob != "" {
		if _, e := filepath.Match(glob, "probe.md"); e != nil {
			return nil, badArg("Invalid glob.")
		}
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].Path < rs[j].Path })
	for _, f := range rs {
		if !within(f.Path, r.Path) {
			continue
		}
		rel := strings.TrimPrefix(f.Path, r.Path)
		rel = strings.TrimPrefix(rel, "/")
		fd := 0
		if rel != "" {
			fd = strings.Count(rel, "/") + 1
		}
		if fd > depth {
			continue
		}
		role := s.effective(p, f.Path)
		visible := role >= roleReader
		if !visible {
			for _, child := range rs {
				if within(child.Path, f.Path) && s.effective(p, child.Path) >= roleReader {
					visible = true
					break
				}
			}
		}
		if !visible {
			continue
		}
		if f.Path != r.Path {
			fm := map[string]any{"kind": "folder", "folder_id": f.ID, "folder_path": f.Path, "path": f.Path, "name": filepath.Base(f.Path), "effective_role": roleName(role), "breadcrumb_only": role < roleReader}
			folderItems = append(folderItems, fm)
			items = append(items, fm)
		}
		if tool == "list_knowledgebase_folders" || role < roleReader {
			continue
		}
		sort.Slice(f.Entries, func(i, j int) bool { return f.Entries[i].Path < f.Entries[j].Path })
		for _, e := range f.Entries {
			if stringArg(a, "type") != "" && e.Type != stringArg(a, "type") {
				continue
			}
			if tag := stringArg(a, "tag"); tag != "" && !contains(e.Tags, tag) {
				continue
			}
			if glob != "" {
				match, _ := filepath.Match(glob, e.Filename)
				if !match {
					continue
				}
			}
			m := publicEntry(e)
			m["kind"] = "entry"
			items = append(items, m)
			entryItems = append(entryItems, m)
		}
	}
	out, err := s.paginate(p, tool, a, items)
	if err != nil {
		return nil, err
	}
	out["folder_id"] = r.ID
	out["folder_path"] = r.Path
	out["effective_role"] = roleName(s.effective(p, r.Path))
	folderItems = []any{}
	entryItems = []any{}
	for _, item := range out["items"].([]any) {
		m := asMap(item)
		if stringArg(m, "kind") == "folder" {
			folderItems = append(folderItems, item)
		} else {
			entryItems = append(entryItems, item)
		}
	}
	out["folders"] = folderItems
	out["entries"] = entryItems
	return out, nil
}
func contains(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}
func (s *Service) search(ctx context.Context, p Principal, a map[string]any) (any, error) {
	start := time.Now()
	query := stringArg(a, "query")
	if query == "" || len(query) > 4000 {
		return nil, badArg("query must contain 1–4000 bytes.")
	}
	mode := strings.ToLower(strings.TrimSpace(stringArg(a, "mode")))
	if mode == "" {
		if s.cfg.Embedder != nil {
			mode = "hybrid"
		} else {
			mode = "fts"
		}
	}
	if mode != "hybrid" && mode != "fts" && mode != "literal" {
		return nil, badArg("mode must be hybrid, fts, or literal.")
	}
	r, rs, err := s.listingScope(p, a)
	if err != nil {
		return nil, err
	}

	typeFilter := stringArg(a, "type")
	tagFilter := stringArg(a, "tag")
	allowed := map[string]Entry{}
	for _, f := range rs {
		if !within(f.Path, r.Path) || s.effective(p, f.Path) < roleReader {
			continue
		}
		for _, e := range f.Entries {
			if typeFilter != "" && e.Type != typeFilter {
				continue
			}
			if tagFilter != "" && !contains(e.Tags, tagFilter) {
				continue
			}
			if e.Binary {
				continue
			}
			allowed[e.ID] = e
		}
	}

	var items []any
	effectiveMode := mode
	fallback := "none"
	candidates := len(allowed)
	ftsHitCount := 0
	vecHitCount := 0

	if mode == "hybrid" {
		if s.cfg.Embedder == nil {
			effectiveMode = "fts"
			fallback = "embedder_unconfigured"
		} else if idxErr := s.openIndexLocked(); idxErr != nil || s.idx == nil {
			effectiveMode = "literal"
			fallback = "index_unavailable"
		} else {
			ftsQuery, tokenCount := buildFTSQuery(query, false)
			hits, fHits, vHits, ftsCandidates, hFallback, hErr := s.searchHybridLocked(ctx, p, allowed, ftsQuery, query, tokenCount)
			ftsHitCount = fHits
			vecHitCount = vHits
			candidates = ftsCandidates
			if hErr != nil {
				effectiveMode = "literal"
				fallback = "hybrid_error"
			} else {
				if hFallback != "" {
					fallback = hFallback
					if hFallback == "embed_error" {
						effectiveMode = "fts"
					}
				}
				if len(hits) == 0 {
					effectiveMode = "literal"
					fallback = "zero_hybrid_hits"
				} else {
					items = hits
				}
			}
		}
	}

	if effectiveMode == "fts" && len(items) == 0 {
		ftsQuery, tokenCount := buildFTSQuery(query, false)
		if tokenCount == 0 {
			effectiveMode = "literal"
			fallback = "no_fts_tokens"
		} else if idxErr := s.openIndexLocked(); idxErr != nil || s.idx == nil {
			effectiveMode = "literal"
			fallback = "index_unavailable"
		} else {
			hits, ftsCandidates, qErr := s.searchFTSLocked(p, allowed, ftsQuery, query, tokenCount)
			candidates = ftsCandidates
			ftsHitCount = len(hits)
			if qErr != nil {
				effectiveMode = "literal"
				fallback = "fts_error"
			} else if len(hits) == 0 {
				effectiveMode = "literal"
				fallback = "zero_fts_hits"
			} else {
				items = hits
			}
		}
	}

	if effectiveMode == "literal" {
		litItems, litErr := s.searchLiteralLocked(ctx, p, allowed, query)
		if litErr != nil {
			return nil, litErr
		}
		items = litItems
	}

	log.Printf("[BRAIN] event=search mode=%s hits=%d fts_hits=%d vec_hits=%d candidates=%d ms=%d fallback=%s", effectiveMode, len(items), ftsHitCount, vecHitCount, candidates, time.Since(start).Milliseconds(), fallback)
	out, err := s.paginate(p, "search_knowledgebase", a, items)
	if err != nil {
		return nil, err
	}
	out["matches"] = out["items"]
	out["mode"] = effectiveMode
	return out, nil
}

// searchHybridLocked merges FTS5 BM25 hits with ACL-filtered vector cosine similarity hits
// using Reciprocal Rank Fusion (k=60) + backlink boost. Falls back to pure FTS5 if embedding fails.
func (s *Service) searchHybridLocked(ctx context.Context, p Principal, allowed map[string]Entry, ftsQuery, rawQuery string, tokenCount int) ([]any, int, int, int, string, error) {
	var ftsHits []ftsHit
	scanned := 0
	if tokenCount > 0 && ftsQuery != "" {
		h, sc, err := s.runFTSQuery(allowed, ftsQuery)
		scanned = sc
		if err == nil {
			ftsHits = h
			if len(ftsHits) == 0 && tokenCount > 1 {
				if orQuery, _ := buildFTSQuery(rawQuery, true); orQuery != "" {
					if oh, osc, oerr := s.runFTSQuery(allowed, orQuery); oerr == nil {
						ftsHits = oh
						scanned = osc
					}
				}
			}
		}
	}

	vecHits, vecErr := s.vectorSearchLocked(ctx, allowed, rawQuery)
	if vecErr != nil {
		// Graceful fallback to FTS5 when the embedding API is unavailable or times out.
		if len(ftsHits) == 0 {
			return nil, 0, 0, scanned, "embed_error", nil
		}
		items, sc, err := s.searchFTSLocked(p, allowed, ftsQuery, rawQuery, tokenCount)
		return items, len(items), 0, sc, "embed_error", err
	}
	if len(ftsHits) == 0 && len(vecHits) == 0 {
		return nil, 0, 0, scanned, "", nil
	}

	const rrfK = 60.0
	type merged struct {
		entry    Entry
		rrfScore float64
		hasFTS   bool
		hasVec   bool
		vecSim   float64
		ftsSnip  string
		vecSnip  string
		vecLine  int
	}
	byID := map[string]*merged{}
	for rank, h := range ftsHits {
		m := &merged{
			entry:    h.entry,
			rrfScore: 1.0 / (rrfK + float64(rank+1)),
			hasFTS:   true,
			ftsSnip:  h.snippet,
		}
		byID[h.entry.ID] = m
	}
	for rank, vh := range vecHits {
		m, exists := byID[vh.entry.ID]
		if !exists {
			m = &merged{entry: vh.entry}
			byID[vh.entry.ID] = m
		}
		m.rrfScore += 1.0 / (rrfK + float64(rank+1))
		m.hasVec = true
		m.vecSim = vh.similarity
		m.vecSnip = vh.snippet
		m.vecLine = vh.lineNumber
	}

	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	backlinks := s.visibleBacklinkCountsLocked(p, ids)

	firstTok := ""
	for _, r := range rawQuery {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			firstTok += string(unicode.ToLower(r))
		} else if firstTok != "" {
			break
		}
	}

	type scored struct {
		item  map[string]any
		score float64
		path  string
	}
	scoredList := make([]scored, 0, len(byID))
	for _, m := range byID {
		bl := backlinks[m.entry.ID]
		finalScore := m.rrfScore * (1.0 + 0.15*math.Log1p(float64(bl)))
		lineNum := 1
		snippet := strings.ReplaceAll(m.ftsSnip, "\n", " ")
		if m.hasFTS && firstTok != "" {
			if b, err := s.entryContent(m.entry); err == nil {
				for idx, line := range contentLines(string(b)) {
					if strings.Contains(strings.ToLower(line), firstTok) {
						lineNum = idx + 1
						if snippet == "" {
							snippet = strings.TrimSpace(line)
						}
						break
					}
				}
			}
		} else if m.hasVec {
			if m.vecLine > 0 {
				lineNum = m.vecLine
			}
			if snippet == "" {
				snippet = m.vecSnip
			}
		}
		if snippet == "" {
			snippet = m.entry.Title
		}
		if len(snippet) > 500 {
			snippet = snippet[:500]
		}
		source := "fts"
		if m.hasFTS && m.hasVec {
			source = "both"
		} else if m.hasVec {
			source = "vector"
		}
		item := publicEntry(m.entry)
		item["line_number"] = lineNum
		item["snippet"] = snippet
		item["score"] = finalScore
		item["backlink_count"] = bl
		item["match_source"] = source
		scoredList = append(scoredList, scored{item: item, score: finalScore, path: m.entry.Path})
	}

	sort.Slice(scoredList, func(i, j int) bool {
		if scoredList[i].score != scoredList[j].score {
			return scoredList[i].score > scoredList[j].score
		}
		return scoredList[i].path < scoredList[j].path
	})
	items := make([]any, len(scoredList))
	for i, s := range scoredList {
		items[i] = s.item
	}
	return items, len(ftsHits), len(vecHits), scanned, "", nil
}

type ftsHit struct {
	entry   Entry
	bm25    float64
	snippet string
}

func (s *Service) runFTSQuery(allowed map[string]Entry, matchExpr string) ([]ftsHit, int, error) {
	rows, err := s.idx.Query(`
SELECT entry_id, bm25(entries_fts, 0.0, 2.0, 5.0, 2.0, 3.0, 1.0) AS rank,
       snippet(entries_fts, 5, '', '', '…', 24) AS snip
FROM entries_fts
WHERE entries_fts MATCH ?
ORDER BY rank ASC
LIMIT 250
`, matchExpr)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var hits []ftsHit
	scanned := 0
	for rows.Next() {
		var id, snip string
		var rank float64
		if err := rows.Scan(&id, &rank, &snip); err != nil {
			continue
		}
		scanned++
		e, ok := allowed[id]
		if !ok {
			continue
		}
		hits = append(hits, ftsHit{entry: e, bm25: rank, snippet: strings.TrimSpace(snip)})
	}
	return hits, scanned, nil
}

func (s *Service) searchFTSLocked(p Principal, allowed map[string]Entry, ftsQuery, rawQuery string, tokenCount int) ([]any, int, error) {
	hits, scanned, err := s.runFTSQuery(allowed, ftsQuery)
	if err != nil {
		return nil, scanned, err
	}
	if len(hits) == 0 && tokenCount > 1 {
		orQuery, _ := buildFTSQuery(rawQuery, true)
		if orQuery != "" {
			hits, scanned, err = s.runFTSQuery(allowed, orQuery)
			if err != nil {
				return nil, scanned, err
			}
		}
	}
	if len(hits) == 0 {
		return nil, scanned, nil
	}

	ids := make([]string, len(hits))
	for i, h := range hits {
		ids[i] = h.entry.ID
	}
	backlinks := s.visibleBacklinkCountsLocked(p, ids)

	type scored struct {
		item  map[string]any
		score float64
		path  string
	}
	firstTok := ""
	for _, r := range rawQuery {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			firstTok += string(unicode.ToLower(r))
		} else if firstTok != "" {
			break
		}
	}

	scoredList := make([]scored, 0, len(hits))
	for _, h := range hits {
		base := -h.bm25
		if base <= 0 {
			base = 1e-9
		}
		bl := backlinks[h.entry.ID]
		finalScore := base * (1.0 + 0.15*math.Log1p(float64(bl)))

		lineNum := 1
		snippet := strings.ReplaceAll(h.snippet, "\n", " ")
		if b, err := s.entryContent(h.entry); err == nil {
			lines := contentLines(string(b))
			if firstTok != "" {
				for idx, line := range lines {
					if strings.Contains(strings.ToLower(line), firstTok) {
						lineNum = idx + 1
						if snippet == "" {
							snippet = strings.TrimSpace(line)
						}
						break
					}
				}
			}
			if snippet == "" && len(lines) > 0 {
				snippet = strings.TrimSpace(lines[0])
			}
		}
		if snippet == "" {
			snippet = h.entry.Title
		}
		if len(snippet) > 500 {
			snippet = snippet[:500]
		}
		m := publicEntry(h.entry)
		m["line_number"] = lineNum
		m["snippet"] = snippet
		m["score"] = finalScore
		m["backlink_count"] = bl
		scoredList = append(scoredList, scored{item: m, score: finalScore, path: h.entry.Path})
	}

	sort.Slice(scoredList, func(i, j int) bool {
		if scoredList[i].score != scoredList[j].score {
			return scoredList[i].score > scoredList[j].score
		}
		return scoredList[i].path < scoredList[j].path
	})
	items := make([]any, len(scoredList))
	for i, s := range scoredList {
		items[i] = s.item
	}
	return items, scanned, nil
}

func (s *Service) searchLiteralLocked(ctx context.Context, p Principal, allowed map[string]Entry, query string) ([]any, error) {
	lowerQuery := strings.ToLower(query)
	entries := make([]Entry, 0, len(allowed))
	for _, e := range allowed {
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })

	items := []any{}
	matchedIDs := []string{}
	for _, e := range entries {
		b, err := s.entryContent(e)
		if err != nil {
			return nil, err
		}
		matches, err := searchLinesInProcess(ctx, b, lowerQuery)
		if err != nil {
			return nil, err
		}
		if len(matches) > 0 {
			matchedIDs = append(matchedIDs, e.ID)
		}
		for _, match := range matches {
			snippet := match.Text
			if len(snippet) > 500 {
				snippet = snippet[:500]
			}
			m := publicEntry(e)
			m["line_number"] = match.Line
			m["snippet"] = snippet
			items = append(items, m)
		}
	}
	if len(matchedIDs) > 0 {
		backlinks := s.visibleBacklinkCountsLocked(p, matchedIDs)
		for _, raw := range items {
			m := raw.(map[string]any)
			m["backlink_count"] = backlinks[stringArg(m, "entry_id")]
		}
	}
	return items, nil
}

type lineMatch struct {
	Line int
	Text string
}

func searchLinesInProcess(ctx context.Context, content []byte, lowerQuery string) ([]lineMatch, error) {
	out := []lineMatch{}
	for i, line := range contentLines(string(content)) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		if strings.Contains(strings.ToLower(line), lowerQuery) {
			out = append(out, lineMatch{Line: i + 1, Text: line})
		}
	}
	return out, nil
}

// moveEntry moves or renames an entry, keeping its ID and history. Moving
// changes who may read it, so the caller needs Editor on both folders.
func (s *Service) moveEntry(p Principal, a map[string]any) (any, []fileChange, error) {
	e, src, err := s.resolveEntry(p, a, roleEditor)
	if err != nil {
		return nil, nil, err
	}
	if stringArg(a, "expected_version") != e.Version {
		return nil, nil, versionConflict(e)
	}
	dst := src
	if to, ok := a["to_folder_path"].(string); ok && !strings.EqualFold(strings.Trim(to, "/"), strings.Trim(src.Path, "/")) {
		if dst, err = s.resolveFolder(p, map[string]any{"folder_path": to}, roleEditor); err != nil {
			return nil, nil, err
		}
	}
	name := e.Filename
	if v := stringArg(a, "new_filename"); v != "" {
		name = v
	}
	if !validName(name, true) {
		return nil, nil, badArg("Invalid filename.")
	}
	samePlace := dst.ID == src.ID
	if samePlace && name == e.Filename {
		return nil, nil, badArg("Supply to_folder_path or new_filename.")
	}
	if (!samePlace || !strings.EqualFold(name, e.Filename)) && s.collision(dst, name) {
		return nil, nil, kbErr("NAME_CONFLICT", "A sibling with this name already exists.")
	}
	newPath := childPath(dst.Path, name)
	if err = validatePath(newPath, true); err != nil {
		return nil, nil, err
	}
	data, err := s.entryContent(e)
	if err != nil {
		return nil, nil, err
	}
	oldPath := e.Path
	e.FolderID, e.FolderPath, e.Path, e.Filename = dst.ID, dst.Path, newPath, name
	e.Sequence++
	e.Version = entryVersion(e)
	e.UpdatedAt = stamp()
	e.UpdatedBy = p.IdentityID
	kept := make([]Entry, 0, len(src.Entries))
	for _, v := range src.Entries {
		if v.ID != e.ID {
			kept = append(kept, v)
		}
	}
	changes := []fileChange{{Path: filepath.Join(s.live, filepath.FromSlash(newPath)), Data: data}}
	if !strings.EqualFold(oldPath, newPath) {
		changes = append(changes, fileChange{Path: filepath.Join(s.live, filepath.FromSlash(oldPath)), Delete: true})
	}
	if samePlace {
		src.Entries = append(kept, e)
		changes = append(changes, jsonChange(s.registryPath(src.Path), src))
	} else {
		src.Entries = kept
		dst.Entries = append(dst.Entries, e)
		changes = append(changes, jsonChange(s.registryPath(src.Path), src), jsonChange(s.registryPath(dst.Path), dst))
	}
	result := entryResult(e, true)
	result["moved_from"] = oldPath
	return result, changes, nil
}

var restoreCommitPattern = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// restoreEntry saves an earlier commit's content of an entry as its next
// version, through the normal update and its version check.
func (s *Service) restoreEntry(ctx context.Context, p Principal, a map[string]any) (any, []fileChange, error) {
	e, _, err := s.resolveEntry(p, a, roleEditor)
	if err != nil {
		return nil, nil, err
	}
	if !s.hasGitHistory() {
		return nil, nil, orGitMissing(kbErr("NO_HISTORY", "Brain has no version history to restore from."))
	}
	commit := strings.ToLower(stringArg(a, "commit"))
	if !restoreCommitPattern.MatchString(commit) {
		return nil, nil, badArg("commit must be a commit hash from changes.")
	}
	if _, err = s.gitInLive(ctx, nil, "merge-base", "--is-ancestor", commit, "HEAD"); err != nil {
		return nil, nil, kbErr("NOT_FOUND", "That commit is not in Brain's history.")
	}
	old, err := s.gitInLive(ctx, nil, "show", commit+":"+e.Path)
	if err != nil {
		return nil, nil, kbErr("NOT_FOUND", "The entry had no content at that path in that commit.")
	}
	update := map[string]any{"entry_id": e.ID, "expected_version": stringArg(a, "expected_version")}
	if isText([]byte(old)) {
		update["content"] = old
	} else {
		update["content_base64"] = base64.StdEncoding.EncodeToString([]byte(old))
	}
	result, changes, err := s.updateEntry(p, update)
	if err == nil {
		if m, ok := result.(map[string]any); ok {
			m["restored_from"] = commit
		}
	}
	return result, changes, err
}
