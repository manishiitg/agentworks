package brainrepo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/sqlitefile"
	_ "modernc.org/sqlite"
)

const (
	schemaVersion       = "2"
	maxIndexedFileBytes = 4 * 1024 * 1024
	readmeSummaryLimit  = 180
)

// SearchHit is one ranked match returned by SQLite FTS5 full-text search.
type SearchHit struct {
	Repo      string  `json:"repo"`
	Path      string  `json:"path"`
	LocalPath string  `json:"local_path"`
	Title     string  `json:"title"`
	Snippet   string  `json:"snippet"`
	Score     float64 `json:"score"`
	Mode      string  `json:"mode"` // "fts"
}

// IndexStats summarizes one incremental indexing pass.
type IndexStats struct {
	SHA           string
	FilesUpdated  int
	FilesDeleted  int
	Skipped       bool
	ReadmeSummary string
	Duration      time.Duration
}

func openIndexDB(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`
		PRAGMA journal_mode = WAL;
		PRAGMA synchronous = NORMAL;
		PRAGMA busy_timeout = 5000;
		CREATE TABLE IF NOT EXISTS meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);
		CREATE TABLE IF NOT EXISTS docs (
			path TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			sha256 TEXT NOT NULL,
			body TEXT NOT NULL
		);
		CREATE VIRTUAL TABLE IF NOT EXISTS docs_fts USING fts5(
			path,
			title,
			body,
			tokenize = 'porter unicode61'
		);
		DROP TABLE IF EXISTS doc_chunks;
		DELETE FROM meta WHERE key = 'embedding_model';
	`); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// openIndexDBReadOnly opens an existing index.sqlite read-only with zero DDL/write statements.
func openIndexDBReadOnly(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", sqlitefile.URI(path)+"?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func getMeta(db *sql.DB, key string) string {
	var val string
	_ = db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&val)
	return val
}

func setMeta(tx *sql.Tx, key, value string) error {
	_, err := tx.Exec(`INSERT INTO meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func indexRepo(ctx context.Context, slug, repoDir, dbPath, headSHA string) (IndexStats, error) {
	start := time.Now()
	db, err := openIndexDB(dbPath)
	if err != nil {
		return IndexStats{}, err
	}
	defer db.Close()

	lastSHA := getMeta(db, "last_indexed_sha")
	lastSchema := getMeta(db, "schema_version")
	cachedReadme := getMeta(db, "readme_summary")

	if headSHA != "" && lastSHA == headSHA && lastSchema == schemaVersion {
		return IndexStats{
			SHA:           headSHA,
			Skipped:       true,
			ReadmeSummary: cachedReadme,
			Duration:      time.Since(start),
		}, nil
	}

	// Load existing doc hashes for incremental diff.
	existing := make(map[string]string)
	rows, err := db.QueryContext(ctx, `SELECT path, sha256 FROM docs`)
	if err != nil {
		return IndexStats{}, fmt.Errorf("index load existing docs: %w", err)
	}
	for rows.Next() {
		var p, h string
		if err := rows.Scan(&p, &h); err != nil {
			_ = rows.Close()
			return IndexStats{}, fmt.Errorf("index scan existing doc: %w", err)
		}
		existing[p] = h
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return IndexStats{}, fmt.Errorf("index iterate existing docs: %w", err)
	}
	_ = rows.Close()

	type docEntry struct {
		relPath string
		title   string
		hash    string
		body    string
	}
	seen := make(map[string]bool)
	var toUpsert []docEntry

	err = filepath.WalkDir(repoDir, func(fullPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor", ".next", "dist", "build", "__pycache__":
				return filepath.SkipDir
			}
			return nil
		}
		if !isIndexableDoc(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() == 0 || info.Size() > maxIndexedFileBytes {
			return nil
		}
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(repoDir, fullPath)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		seen[rel] = true

		sum := sha256.Sum256(raw)
		hash := hex.EncodeToString(sum[:])
		if existing[rel] == hash {
			return nil
		}
		body := string(raw)
		toUpsert = append(toUpsert, docEntry{
			relPath: rel,
			title:   extractDocTitle(rel, body),
			hash:    hash,
			body:    body,
		})
		return nil
	})
	if err != nil {
		return IndexStats{}, err
	}

	var toDelete []string
	for p := range existing {
		if !seen[p] {
			toDelete = append(toDelete, p)
		}
	}

	readmeSummary := extractReadmeSummary(repoDir)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return IndexStats{}, err
	}
	defer func() { _ = tx.Rollback() }()

	for _, p := range toDelete {
		if _, err := tx.Exec(`DELETE FROM docs WHERE path = ?`, p); err != nil {
			return IndexStats{}, fmt.Errorf("index delete doc: %w", err)
		}
		if _, err := tx.Exec(`DELETE FROM docs_fts WHERE path = ?`, p); err != nil {
			return IndexStats{}, fmt.Errorf("index delete fts doc: %w", err)
		}
	}

	for _, doc := range toUpsert {
		if _, err := tx.Exec(`INSERT INTO docs(path, title, sha256, body) VALUES(?, ?, ?, ?) ON CONFLICT(path) DO UPDATE SET title=excluded.title, sha256=excluded.sha256, body=excluded.body`,
			doc.relPath, doc.title, doc.hash, doc.body); err != nil {
			return IndexStats{}, fmt.Errorf("index upsert doc: %w", err)
		}
		if _, err := tx.Exec(`DELETE FROM docs_fts WHERE path = ?`, doc.relPath); err != nil {
			return IndexStats{}, fmt.Errorf("index clear fts doc: %w", err)
		}
		if _, err := tx.Exec(`INSERT INTO docs_fts(path, title, body) VALUES(?, ?, ?)`, doc.relPath, doc.title, doc.body); err != nil {
			return IndexStats{}, fmt.Errorf("index insert fts doc: %w", err)
		}
	}

	if err := setMeta(tx, "schema_version", schemaVersion); err != nil {
		return IndexStats{}, fmt.Errorf("index set schema_version: %w", err)
	}
	if err := setMeta(tx, "last_indexed_sha", headSHA); err != nil {
		return IndexStats{}, fmt.Errorf("index set last_indexed_sha: %w", err)
	}
	if err := setMeta(tx, "last_synced_at", time.Now().UTC().Format(time.RFC3339)); err != nil {
		return IndexStats{}, fmt.Errorf("index set last_synced_at: %w", err)
	}
	if err := setMeta(tx, "readme_summary", readmeSummary); err != nil {
		return IndexStats{}, fmt.Errorf("index set readme_summary: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return IndexStats{}, err
	}

	dur := time.Since(start)
	log.Printf("[BRAIN_REPO] event=index repo=%s sha=%s files_updated=%d files_deleted=%d ms=%d",
		slug, shortSHA(headSHA), len(toUpsert), len(toDelete), dur.Milliseconds())

	return IndexStats{
		SHA:           headSHA,
		FilesUpdated:  len(toUpsert),
		FilesDeleted:  len(toDelete),
		ReadmeSummary: readmeSummary,
		Duration:      dur,
	}, nil
}

func searchRepoDB(ctx context.Context, slug, repoDir, dbPath, query string, limit int) ([]SearchHit, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 30 {
		limit = 30
	}
	db, err := openIndexDBReadOnly(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("open index db: %w", err)
	}
	defer db.Close()

	ftsQuery := buildFTSQuery(query)
	if ftsQuery == "" {
		return nil, nil
	}

	rows, err := db.QueryContext(ctx, `
		SELECT path, title, snippet(docs_fts, 2, '[', ']', '...', 24), bm25(docs_fts, 2.0, 4.0, 1.0)
		FROM docs_fts
		WHERE docs_fts MATCH ?
		ORDER BY bm25(docs_fts, 2.0, 4.0, 1.0)
		LIMIT ?`, ftsQuery, limit)
	if err != nil {
		return nil, fmt.Errorf("fts search query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	hits := make([]SearchHit, 0, limit)
	rank := 0
	for rows.Next() {
		var p, title, snip string
		var bm25Val float64
		if err := rows.Scan(&p, &title, &snip, &bm25Val); err != nil {
			return nil, fmt.Errorf("fts scan hit: %w", err)
		}
		rank++
		score := -bm25Val
		if score <= 0 {
			score = 1.0 / (60.0 + float64(rank))
		}
		hits = append(hits, SearchHit{
			Repo:      slug,
			Path:      p,
			LocalPath: filepath.Join(repoDir, filepath.FromSlash(p)),
			Title:     title,
			Snippet:   strings.TrimSpace(snip),
			Score:     score,
			Mode:      "fts",
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("fts iterate hits: %w", err)
	}
	return hits, nil
}

func isIndexableDoc(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".md" || ext == ".mdx" || ext == ".txt"
}

func extractDocTitle(relPath, body string) string {
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "# ") {
			title := strings.TrimSpace(strings.TrimPrefix(trimmed, "# "))
			if title != "" {
				return title
			}
		}
	}
	base := filepath.Base(relPath)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

var (
	htmlTagPattern   = regexp.MustCompile(`<[^>]+>`)
	mdImagePattern   = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	mdLinkPattern    = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	whitespaceSpaces = regexp.MustCompile(`\s+`)
)

// extractReadmeSummary returns a deterministic, 1-2 line capped summary from README.md.
func extractReadmeSummary(repoDir string) string {
	candidates := []string{"README.md", "readme.md", "Readme.md", "README.txt"}
	var raw []byte
	for _, name := range candidates {
		data, err := os.ReadFile(filepath.Join(repoDir, name))
		if err == nil && len(data) > 0 {
			raw = data
			break
		}
	}
	if len(raw) == 0 {
		return ""
	}
	lines := strings.Split(string(raw), "\n")
	var para []string
	inCodeFence := false
	inFrontmatter := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if i == 0 && trimmed == "---" {
			inFrontmatter = true
			continue
		}
		if inFrontmatter {
			if trimmed == "---" {
				inFrontmatter = false
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			inCodeFence = !inCodeFence
			continue
		}
		if inCodeFence {
			continue
		}
		if trimmed == "" {
			if len(para) > 0 {
				break
			}
			continue
		}
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "![") || strings.HasPrefix(trimmed, "[![") || strings.HasPrefix(trimmed, "<") {
			continue
		}
		cleaned := mdImagePattern.ReplaceAllString(trimmed, "")
		cleaned = mdLinkPattern.ReplaceAllString(cleaned, "$1")
		cleaned = htmlTagPattern.ReplaceAllString(cleaned, "")
		cleaned = strings.TrimSpace(strings.TrimLeft(cleaned, ">-* "))
		if cleaned == "" {
			continue
		}
		para = append(para, cleaned)
		if utf8.RuneCountInString(strings.Join(para, " ")) >= readmeSummaryLimit {
			break
		}
	}
	summary := strings.TrimSpace(whitespaceSpaces.ReplaceAllString(strings.Join(para, " "), " "))
	if runes := []rune(summary); len(runes) > readmeSummaryLimit {
		summary = strings.TrimSpace(string(runes[:readmeSummaryLimit-1])) + "…"
	}
	return summary
}

func buildFTSQuery(raw string) string {
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, `"`+cur.String()+`"`)
			cur.Reset()
		}
	}
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	if len(tokens) == 0 {
		return ""
	}
	return strings.Join(tokens, " OR ")
}

func shortSHA(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}
