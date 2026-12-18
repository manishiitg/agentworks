package brainrepo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	_ "modernc.org/sqlite"
)

const (
	schemaVersion       = "1"
	maxIndexedFileBytes = 512 * 1024
	chunkTargetChars    = 1200
	chunkOverlapChars   = 200
	maxChunksPerDoc        = 48
	embedBatchSize         = 4
	vectorMinSimilarity    = 0.25
	queryEmbedTimeout      = 8 * time.Second
	indexEmbedBatchTimeout = 45 * time.Second
	readmeSummaryLimit     = 180
)

// SearchHit is one ranked match returned by hybrid FTS5 + embedding search.
type SearchHit struct {
	Repo      string  `json:"repo"`
	Path      string  `json:"path"`
	LocalPath string  `json:"local_path"`
	Title     string  `json:"title"`
	Snippet   string  `json:"snippet"`
	Score     float64 `json:"score"`
	Mode      string  `json:"mode"` // "fts", "vector", or "hybrid"
}

// IndexStats summarizes one incremental indexing pass.
type IndexStats struct {
	SHA           string
	FilesUpdated  int
	FilesDeleted  int
	Backfilled    int
	ChunksEmbed   int
	EmbedFailed   int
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
		CREATE TABLE IF NOT EXISTS doc_chunks (
			path TEXT NOT NULL,
			chunk_index INTEGER NOT NULL,
			content TEXT NOT NULL,
			sha256 TEXT NOT NULL,
			embedding BLOB NOT NULL,
			PRIMARY KEY (path, chunk_index)
		);
	`); err != nil {
		_ = db.Close()
		return nil, err
	}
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

func countDocsMissingEmbeddings(db *sql.DB) int {
	var n int
	_ = db.QueryRow(`
		SELECT COUNT(*)
		FROM docs d
		WHERE trim(d.body, char(9, 10, 13, 32)) != ''
		  AND NOT EXISTS (
			  SELECT 1 FROM doc_chunks c WHERE c.path = d.path AND c.sha256 = d.sha256
		  )`).Scan(&n)
	return n
}

func embedDocChunks(ctx context.Context, embedder Embedder, slug, docPath string, chunks []string) ([][]float32, error) {
	if len(chunks) == 0 {
		return nil, nil
	}
	vecs := make([][]float32, 0, len(chunks))
	totalBatches := (len(chunks) + embedBatchSize - 1) / embedBatchSize
	for start := 0; start < len(chunks); start += embedBatchSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := start + embedBatchSize
		if end > len(chunks) {
			end = len(chunks)
		}
		batch := chunks[start:end]
		batchNum := (start / embedBatchSize) + 1
		embedCtx, cancel := context.WithTimeout(ctx, indexEmbedBatchTimeout)
		batchVecs, err := embedder.Embed(embedCtx, batch)
		cancel()
		if err != nil || len(batchVecs) != len(batch) {
			if err == nil {
				err = fmt.Errorf("embedding count mismatch: got %d want %d", len(batchVecs), len(batch))
			}
			log.Printf("[BRAIN_REPO] event=embed_failed repo=%s path=%q batch=%d/%d chunks=%d reason=%v",
				slug, docPath, batchNum, totalBatches, len(batch), err)
			return nil, err
		}
		vecs = append(vecs, batchVecs...)
	}
	return vecs, nil
}

func saveDocChunks(ctx context.Context, db *sql.DB, docPath, docHash string, chunks []string, vecs [][]float32) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM doc_chunks WHERE path = ?`, docPath); err != nil {
		return err
	}
	for i, vec := range vecs {
		blob := encodeFloat32s(vec)
		if _, err := tx.Exec(`INSERT INTO doc_chunks(path, chunk_index, content, sha256, embedding) VALUES(?, ?, ?, ?, ?)`,
			docPath, i, chunks[i], docHash, blob); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func indexRepo(ctx context.Context, slug, repoDir, dbPath, headSHA string, embedder Embedder) (IndexStats, error) {
	start := time.Now()
	db, err := openIndexDB(dbPath)
	if err != nil {
		return IndexStats{}, err
	}
	defer db.Close()

	embedModel := ""
	if embedder != nil {
		embedModel = embedder.Model()
	}

	lastSHA := getMeta(db, "last_indexed_sha")
	lastSchema := getMeta(db, "schema_version")
	lastModel := getMeta(db, "embedding_model")
	cachedReadme := getMeta(db, "readme_summary")

	missingEmbeddings := 0
	if embedder != nil {
		missingEmbeddings = countDocsMissingEmbeddings(db)
	}

	if headSHA != "" && lastSHA == headSHA && lastSchema == schemaVersion && lastModel == embedModel && missingEmbeddings == 0 {
		return IndexStats{
			SHA:           headSHA,
			Skipped:       true,
			ReadmeSummary: cachedReadme,
			Duration:      time.Since(start),
		}, nil
	}

	// Load existing doc hashes for incremental diff.
	existing := make(map[string]string)
	rows, err := db.Query(`SELECT path, sha256 FROM docs`)
	if err == nil {
		for rows.Next() {
			var p, h string
			if rows.Scan(&p, &h) == nil {
				existing[p] = h
			}
		}
		_ = rows.Close()
	}

	modelChanged := lastModel != embedModel

	// Track which docs already have up-to-date embeddings so prior failures backfill automatically.
	embeddedHashes := make(map[string]string)
	if embedder != nil && !modelChanged {
		embRows, embErr := db.Query(`SELECT DISTINCT path, sha256 FROM doc_chunks`)
		if embErr == nil {
			for embRows.Next() {
				var p, h string
				if embRows.Scan(&p, &h) == nil {
					embeddedHashes[p] = h
				}
			}
			_ = embRows.Close()
		}
	}

	type docEntry struct {
		relPath  string
		title    string
		hash     string
		body     string
		backfill bool
	}
	seen := make(map[string]bool)
	var toUpsert []docEntry
	var toEmbed []docEntry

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
		docChanged := existing[rel] != hash
		needsEmbed := embedder != nil && (docChanged || modelChanged || embeddedHashes[rel] != hash)
		if !docChanged && !needsEmbed {
			return nil
		}
		body := string(raw)
		entry := docEntry{
			relPath:  rel,
			title:    extractDocTitle(rel, body),
			hash:     hash,
			body:     body,
			backfill: !docChanged,
		}
		if docChanged {
			toUpsert = append(toUpsert, entry)
		}
		if needsEmbed && strings.TrimSpace(body) != "" {
			toEmbed = append(toEmbed, entry)
		}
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

	// Commit FTS5, deletions, and metadata first so searches are immediately up to date
	// and SQLite never holds a write lock across slow embedding HTTP calls.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return IndexStats{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if modelChanged {
		if _, err := tx.Exec(`DELETE FROM doc_chunks`); err != nil {
			return IndexStats{}, err
		}
	}

	for _, p := range toDelete {
		_, _ = tx.Exec(`DELETE FROM docs WHERE path = ?`, p)
		_, _ = tx.Exec(`DELETE FROM docs_fts WHERE path = ?`, p)
		_, _ = tx.Exec(`DELETE FROM doc_chunks WHERE path = ?`, p)
	}

	for _, doc := range toUpsert {
		if _, err := tx.Exec(`INSERT INTO docs(path, title, sha256, body) VALUES(?, ?, ?, ?) ON CONFLICT(path) DO UPDATE SET title=excluded.title, sha256=excluded.sha256, body=excluded.body`,
			doc.relPath, doc.title, doc.hash, doc.body); err != nil {
			return IndexStats{}, err
		}
		_, _ = tx.Exec(`DELETE FROM docs_fts WHERE path = ?`, doc.relPath)
		if _, err := tx.Exec(`INSERT INTO docs_fts(path, title, body) VALUES(?, ?, ?)`, doc.relPath, doc.title, doc.body); err != nil {
			return IndexStats{}, err
		}
		// Clear stale chunks for updated docs so failed re-embeds are detected for backfill.
		_, _ = tx.Exec(`DELETE FROM doc_chunks WHERE path = ?`, doc.relPath)
	}

	_ = setMeta(tx, "schema_version", schemaVersion)
	_ = setMeta(tx, "last_indexed_sha", headSHA)
	_ = setMeta(tx, "last_synced_at", time.Now().UTC().Format(time.RFC3339))
	_ = setMeta(tx, "readme_summary", readmeSummary)
	_ = setMeta(tx, "embedding_model", embedModel)

	if err := tx.Commit(); err != nil {
		return IndexStats{}, err
	}

	chunksEmbedded := 0
	backfilledDocs := 0
	embedFailed := 0
	if embedder != nil && len(toEmbed) > 0 {
		for idx, doc := range toEmbed {
			if ctx.Err() != nil {
				remaining := len(toEmbed) - idx
				embedFailed += remaining
				log.Printf("[BRAIN_REPO] event=embed_interrupted repo=%s remaining=%d reason=%v", slug, remaining, ctx.Err())
				break
			}
			chunks := splitDocChunks(doc.body)
			if len(chunks) == 0 {
				continue
			}
			vecs, embErr := embedDocChunks(ctx, embedder, slug, doc.relPath, chunks)
			if embErr != nil {
				embedFailed++
				continue
			}
			if err := saveDocChunks(ctx, db, doc.relPath, doc.hash, chunks, vecs); err != nil {
				return IndexStats{}, err
			}
			chunksEmbedded += len(vecs)
			if doc.backfill {
				backfilledDocs++
			}
		}
	}

	dur := time.Since(start)
	log.Printf("[BRAIN_REPO] event=index repo=%s sha=%s files_updated=%d files_deleted=%d backfilled=%d embedded=%d embed_failed=%d ms=%d",
		slug, shortSHA(headSHA), len(toUpsert), len(toDelete), backfilledDocs, chunksEmbedded, embedFailed, dur.Milliseconds())

	return IndexStats{
		SHA:           headSHA,
		FilesUpdated:  len(toUpsert),
		FilesDeleted:  len(toDelete),
		Backfilled:    backfilledDocs,
		ChunksEmbed:   chunksEmbedded,
		EmbedFailed:   embedFailed,
		ReadmeSummary: readmeSummary,
		Duration:      dur,
	}, nil
}

func searchRepoDB(ctx context.Context, slug, repoDir, dbPath, query string, limit int, embedder Embedder) ([]SearchHit, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 30 {
		limit = 30
	}
	db, err := openIndexDB(dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	type ranked struct {
		hit      SearchHit
		ftsRank  int
		vecRank  int
		vecScore float64
	}
	byPath := make(map[string]*ranked)

	// 1. FTS5 BM25 search
	ftsQuery := buildFTSQuery(query)
	if ftsQuery != "" {
		rows, err := db.QueryContext(ctx, `
			SELECT path, title, snippet(docs_fts, 2, '[', ']', '...', 24)
			FROM docs_fts
			WHERE docs_fts MATCH ?
			ORDER BY bm25(docs_fts, 2.0, 4.0, 1.0)
			LIMIT ?`, ftsQuery, limit*2)
		if err == nil {
			rank := 0
			for rows.Next() {
				var p, title, snip string
				if rows.Scan(&p, &title, &snip) == nil {
					rank++
					byPath[p] = &ranked{
						hit: SearchHit{
							Repo:      slug,
							Path:      p,
							LocalPath: filepath.Join(repoDir, filepath.FromSlash(p)),
							Title:     title,
							Snippet:   strings.TrimSpace(snip),
							Mode:      "fts",
						},
						ftsRank: rank,
					}
				}
			}
			_ = rows.Close()
		}
	}

	// 2. Optional vector cosine search
	if embedder != nil {
		qCtx, cancel := context.WithTimeout(ctx, queryEmbedTimeout)
		qVecs, embErr := embedder.Embed(qCtx, []string{query})
		cancel()
		if embErr == nil && len(qVecs) == 1 && len(qVecs[0]) > 0 {
			qVec := qVecs[0]
			type vecMatch struct {
				path    string
				content string
				sim     float64
			}
			bestPerDoc := make(map[string]vecMatch)
			rows, err := db.QueryContext(ctx, `SELECT path, content, embedding FROM doc_chunks`)
			if err == nil {
				for rows.Next() {
					var p, content string
					var blob []byte
					if rows.Scan(&p, &content, &blob) == nil {
						vec := decodeFloat32s(blob)
						sim := cosineSimilarity(qVec, vec)
						if sim >= vectorMinSimilarity {
							if cur, ok := bestPerDoc[p]; !ok || sim > cur.sim {
								bestPerDoc[p] = vecMatch{path: p, content: content, sim: sim}
							}
						}
					}
				}
				_ = rows.Close()
			}
			matches := make([]vecMatch, 0, len(bestPerDoc))
			for _, m := range bestPerDoc {
				matches = append(matches, m)
			}
			sort.Slice(matches, func(i, j int) bool { return matches[i].sim > matches[j].sim })
			if len(matches) > limit*2 {
				matches = matches[:limit*2]
			}
			for idx, m := range matches {
				rank := idx + 1
				if cur, ok := byPath[m.path]; ok {
					cur.vecRank = rank
					cur.vecScore = m.sim
					cur.hit.Mode = "hybrid"
				} else {
					var title string
					_ = db.QueryRowContext(ctx, `SELECT title FROM docs WHERE path = ?`, m.path).Scan(&title)
					if title == "" {
						title = filepath.Base(m.path)
					}
					byPath[m.path] = &ranked{
						hit: SearchHit{
							Repo:      slug,
							Path:      m.path,
							LocalPath: filepath.Join(repoDir, filepath.FromSlash(m.path)),
							Title:     title,
							Snippet:   truncateSnippet(m.content, 240),
							Mode:      "vector",
						},
						vecRank:  rank,
						vecScore: m.sim,
					}
				}
			}
		}
	}

	// 3. Reciprocal Rank Fusion (RRF, k=60)
	const rrfK = 60.0
	hits := make([]SearchHit, 0, len(byPath))
	for _, r := range byPath {
		score := 0.0
		if r.ftsRank > 0 {
			score += 1.0 / (rrfK + float64(r.ftsRank))
		}
		if r.vecRank > 0 {
			score += 1.0 / (rrfK + float64(r.vecRank))
		}
		r.hit.Score = score
		hits = append(hits, r.hit)
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Path < hits[j].Path
	})
	if len(hits) > limit {
		hits = hits[:limit]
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
		if len(strings.Join(para, " ")) >= readmeSummaryLimit {
			break
		}
	}
	summary := strings.TrimSpace(whitespaceSpaces.ReplaceAllString(strings.Join(para, " "), " "))
	if len(summary) > readmeSummaryLimit {
		summary = strings.TrimSpace(summary[:readmeSummaryLimit-1]) + "…"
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

func splitDocChunks(body string) []string {
	body = strings.TrimSpace(body)
	if body == "" {
		return nil
	}
	runes := []rune(body)
	if len(runes) <= chunkTargetChars {
		return []string{body}
	}
	var chunks []string
	step := chunkTargetChars - chunkOverlapChars
	if step <= 0 {
		step = chunkTargetChars
	}
	for start := 0; start < len(runes) && len(chunks) < maxChunksPerDoc; start += step {
		end := start + chunkTargetChars
		if end > len(runes) {
			end = len(runes)
		}
		chunk := strings.TrimSpace(string(runes[start:end]))
		if chunk != "" {
			chunks = append(chunks, chunk)
		}
		if end == len(runes) {
			break
		}
	}
	return chunks
}

func encodeFloat32s(v []float32) []byte {
	buf := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(f))
	}
	return buf
}

func decodeFloat32s(b []byte) []float32 {
	if len(b)%4 != 0 {
		return nil
	}
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out
}

func cosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		fa, fb := float64(a[i]), float64(b[i])
		dot += fa * fb
		normA += fa * fa
		normB += fb * fb
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

func truncateSnippet(s string, maxChars int) string {
	s = strings.TrimSpace(whitespaceSpaces.ReplaceAllString(s, " "))
	if len(s) <= maxChars {
		return s
	}
	return strings.TrimSpace(s[:maxChars-1]) + "…"
}

func shortSHA(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}
