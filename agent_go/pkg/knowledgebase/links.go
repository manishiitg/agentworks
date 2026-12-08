package knowledgebase

import (
	"database/sql"
	"path"
	"regexp"
	"strings"
)

type parsedLink struct {
	RawTarget  string
	NormTarget string
	Kind       string // "wikilink" or "markdown"
	LineNumber int
}

var (
	inlineCodePattern = regexp.MustCompile("`[^`\r\n]*`")
	wikilinkPattern   = regexp.MustCompile(`\[\[([^\[\]\r\n]+)\]\]`)
	mdLinkPattern     = regexp.MustCompile(`(!?)\[[^\]\r\n]*\]\(([^)\r\n]+)\)`)
)

func entryStem(filename string) string {
	base := path.Base(strings.ReplaceAll(filename, "\\", "/"))
	if i := strings.LastIndex(base, "."); i > 0 {
		base = base[:i]
	}
	return strings.ToLower(strings.TrimSpace(base))
}

func normalizeTargetPath(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	s = strings.TrimPrefix(s, "/")
	if s == "" {
		return ""
	}
	cleaned := path.Clean(s)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ""
	}
	return strings.ToLower(cleaned)
}

func isFenceLine(trimmed string) (byte, bool) {
	if strings.HasPrefix(trimmed, "```") {
		return '`', true
	}
	if strings.HasPrefix(trimmed, "~~~") {
		return '~', true
	}
	return 0, false
}

// extractLinks parses [[wikilinks]] and relative Markdown links from text content,
// ignoring fenced code blocks and inline code spans.
func extractLinks(sourceFolder, content string) []parsedLink {
	if content == "" {
		return nil
	}
	lines := contentLines(content)
	var out []parsedLink
	var fenceChar byte
	for idx, rawLine := range lines {
		lineNum := idx + 1
		trimmed := strings.TrimSpace(rawLine)
		if ch, ok := isFenceLine(trimmed); ok {
			if fenceChar == 0 {
				fenceChar = ch
				continue
			}
			if fenceChar == ch {
				fenceChar = 0
				continue
			}
		}
		if fenceChar != 0 {
			continue
		}
		// Strip inline code spans so examples like `[[foo]]` do not create links.
		line := inlineCodePattern.ReplaceAllString(rawLine, "")

		for _, m := range wikilinkPattern.FindAllStringSubmatch(line, -1) {
			inner := strings.TrimSpace(m[1])
			if i := strings.IndexByte(inner, '|'); i >= 0 {
				inner = strings.TrimSpace(inner[:i])
			}
			if i := strings.IndexByte(inner, '#'); i >= 0 {
				inner = strings.TrimSpace(inner[:i])
			}
			if inner == "" {
				continue
			}
			norm := normalizeTargetPath(inner)
			if norm == "" {
				continue
			}
			out = append(out, parsedLink{
				RawTarget:  inner,
				NormTarget: norm,
				Kind:       "wikilink",
				LineNumber: lineNum,
			})
		}

		for _, m := range mdLinkPattern.FindAllStringSubmatch(line, -1) {
			if m[1] == "!" {
				continue // skip image embeds
			}
			target := strings.TrimSpace(m[2])
			if target == "" {
				continue
			}
			// Strip optional Markdown link title: (path "title")
			if strings.HasPrefix(target, "<") {
				if end := strings.IndexByte(target, '>'); end > 1 {
					target = strings.TrimSpace(target[1:end])
				}
			} else if sp := strings.IndexAny(target, " \t"); sp >= 0 {
				target = strings.TrimSpace(target[:sp])
			}
			if i := strings.IndexByte(target, '#'); i >= 0 {
				target = strings.TrimSpace(target[:i])
			}
			if i := strings.IndexByte(target, '?'); i >= 0 {
				target = strings.TrimSpace(target[:i])
			}
			if target == "" {
				continue
			}
			lower := strings.ToLower(target)
			if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
				strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") ||
				strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "javascript:") ||
				strings.Contains(lower, "://") {
				continue
			}
			raw := target
			resolved := target
			if strings.HasPrefix(resolved, "/") {
				resolved = strings.TrimPrefix(resolved, "/")
			} else if sourceFolder != "" {
				resolved = sourceFolder + "/" + resolved
			}
			norm := normalizeTargetPath(resolved)
			if norm == "" {
				continue
			}
			out = append(out, parsedLink{
				RawTarget:  raw,
				NormTarget: norm,
				Kind:       "markdown",
				LineNumber: lineNum,
			})
		}
	}
	return out
}

// resolveLinkTargetTx resolves normTarget to a unique entry_id within tx.
// Priority: (1) exact path (or path+".md"), (2) unique rename alias, (3) stem match (preferring sourceFolder).
func resolveLinkTargetTx(tx *sql.Tx, sourceFolder, normTarget string) sql.NullString {
	if normTarget == "" {
		return sql.NullString{}
	}
	// 1. Exact path match (with or without .md)
	var id string
	if err := tx.QueryRow(`SELECT entry_id FROM entries_meta WHERE LOWER(path) = ? LIMIT 1`, normTarget).Scan(&id); err == nil {
		return sql.NullString{String: id, Valid: true}
	}
	if !strings.HasSuffix(normTarget, ".md") {
		if err := tx.QueryRow(`SELECT entry_id FROM entries_meta WHERE LOWER(path) = ? LIMIT 1`, normTarget+".md").Scan(&id); err == nil {
			return sql.NullString{String: id, Valid: true}
		}
	}
	// If normTarget has no slash and sourceFolder is set, try relative to sourceFolder
	if !strings.Contains(normTarget, "/") && sourceFolder != "" {
		rel := strings.ToLower(sourceFolder) + "/" + normTarget
		if err := tx.QueryRow(`SELECT entry_id FROM entries_meta WHERE LOWER(path) = ? LIMIT 1`, rel).Scan(&id); err == nil {
			return sql.NullString{String: id, Valid: true}
		}
		if !strings.HasSuffix(rel, ".md") {
			if err := tx.QueryRow(`SELECT entry_id FROM entries_meta WHERE LOWER(path) = ? LIMIT 1`, rel+".md").Scan(&id); err == nil {
				return sql.NullString{String: id, Valid: true}
			}
		}
	}

	// 2. Rename alias match (exact normalized old path or old stem)
	aliasTargets := queryDistinctStrings(tx, `SELECT DISTINCT entry_id FROM aliases WHERE alias_norm = ? OR alias_norm = ?`, normTarget, normTarget+".md")
	if len(aliasTargets) == 1 {
		return sql.NullString{String: aliasTargets[0], Valid: true}
	}

	// 3. Stem match (only when normTarget is a bare name without folder slash)
	if !strings.Contains(normTarget, "/") {
		stem := entryStem(normTarget)
		if stem != "" {
			rows, err := tx.Query(`SELECT entry_id, folder_path FROM entries_meta WHERE stem = ?`, stem)
			if err == nil {
				defer rows.Close()
				var all []string
				var sameFolder []string
				for rows.Next() {
					var eid, fp string
					if rows.Scan(&eid, &fp) == nil {
						all = append(all, eid)
						if strings.EqualFold(fp, sourceFolder) {
							sameFolder = append(sameFolder, eid)
						}
					}
				}
				if len(all) == 1 {
					return sql.NullString{String: all[0], Valid: true}
				}
				if len(sameFolder) == 1 {
					return sql.NullString{String: sameFolder[0], Valid: true}
				}
			}
		}
	}

	return sql.NullString{}
}

func queryDistinctStrings(tx *sql.Tx, query string, args ...any) []string {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if rows.Scan(&v) == nil {
			out = append(out, v)
		}
	}
	return out
}
