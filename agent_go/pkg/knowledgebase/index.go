package knowledgebase

import (
	"database/sql"
	"encoding/json"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

const (
	indexSchemaVersion = "2"
	maxGraphLinks      = 50
)

func (s *Service) indexPath() string {
	return filepath.Join(s.private, "index.sqlite")
}

// openIndexLocked opens <private>/index.sqlite and rebuilds it if missing, out of date, or corrupt.
// Caller must hold s.lock.
func (s *Service) openIndexLocked() error {
	if s.idx != nil {
		if _, err := os.Stat(s.indexPath()); err == nil && !s.indexDirty {
			return nil
		}
		_ = s.idx.Close()
		s.idx = nil
	}

	needRebuildReason := ""
	if _, err := os.Stat(s.indexPath()); os.IsNotExist(err) {
		needRebuildReason = "missing"
	}

	db, err := sql.Open("sqlite", s.indexPath())
	if err != nil {
		return s.recreateAndRebuildIndexLocked("open_failed")
	}
	db.SetMaxOpenConns(1)
	if err := initIndexPragmasAndSchema(db); err != nil {
		_ = db.Close()
		return s.recreateAndRebuildIndexLocked("corrupt")
	}
	_ = os.Chmod(s.indexPath(), 0600)
	s.idx = db

	if needRebuildReason == "" {
		if !s.indexMetaValid(db) {
			needRebuildReason = "schema"
		}
	}
	if needRebuildReason != "" || s.indexDirty {
		if needRebuildReason == "" {
			needRebuildReason = "dirty"
		}
		return s.rebuildIndexLocked(needRebuildReason)
	}
	return nil
}

func initIndexPragmasAndSchema(db *sql.DB) error {
	_, err := db.Exec(`
PRAGMA journal_mode=WAL;
PRAGMA synchronous=NORMAL;
PRAGMA busy_timeout=5000;
CREATE TABLE IF NOT EXISTS index_meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS entries_meta (
	entry_id    TEXT PRIMARY KEY,
	folder_path TEXT NOT NULL,
	path        TEXT NOT NULL,
	filename    TEXT NOT NULL,
	stem        TEXT NOT NULL,
	type        TEXT NOT NULL,
	title       TEXT NOT NULL,
	description TEXT NOT NULL,
	tags_json   TEXT NOT NULL,
	binary      INTEGER NOT NULL,
	fingerprint TEXT NOT NULL,
	version     TEXT NOT NULL,
	updated_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_entries_folder ON entries_meta(folder_path);
CREATE INDEX IF NOT EXISTS idx_entries_path   ON entries_meta(LOWER(path));
CREATE INDEX IF NOT EXISTS idx_entries_stem   ON entries_meta(stem);
CREATE VIRTUAL TABLE IF NOT EXISTS entries_fts USING fts5(
	entry_id UNINDEXED,
	path,
	title,
	description,
	tags,
	content,
	tokenize = 'porter unicode61'
);
CREATE TABLE IF NOT EXISTS links (
	source_entry_id TEXT NOT NULL,
	raw_target      TEXT NOT NULL,
	norm_target     TEXT NOT NULL,
	target_entry_id TEXT,
	link_kind       TEXT NOT NULL,
	line_number     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_links_source ON links(source_entry_id);
CREATE INDEX IF NOT EXISTS idx_links_target ON links(target_entry_id);
CREATE INDEX IF NOT EXISTS idx_links_norm   ON links(norm_target);
CREATE TABLE IF NOT EXISTS aliases (
	alias_norm TEXT NOT NULL,
	old_path   TEXT NOT NULL,
	entry_id   TEXT NOT NULL,
	created_at TEXT NOT NULL,
	PRIMARY KEY (alias_norm, entry_id)
);
CREATE INDEX IF NOT EXISTS idx_aliases_entry ON aliases(entry_id);
CREATE TABLE IF NOT EXISTS entry_chunks (
	entry_id    TEXT NOT NULL,
	chunk_index INTEGER NOT NULL,
	start_line  INTEGER NOT NULL,
	snippet     TEXT NOT NULL,
	model       TEXT NOT NULL,
	dims        INTEGER NOT NULL,
	vector      BLOB NOT NULL,
	fingerprint TEXT NOT NULL,
	PRIMARY KEY (entry_id, chunk_index)
);
CREATE INDEX IF NOT EXISTS idx_chunks_entry ON entry_chunks(entry_id);
CREATE INDEX IF NOT EXISTS idx_chunks_model ON entry_chunks(model);
`)
	return err
}

func (s *Service) indexMetaValid(db *sql.DB) bool {
	var sv, org, built string
	if err := db.QueryRow(`SELECT value FROM index_meta WHERE key='schema_version'`).Scan(&sv); err != nil || sv != indexSchemaVersion {
		return false
	}
	if err := db.QueryRow(`SELECT value FROM index_meta WHERE key='org_id'`).Scan(&org); err != nil || org != s.cfg.OrganizationID {
		return false
	}
	if err := db.QueryRow(`SELECT value FROM index_meta WHERE key='built'`).Scan(&built); err != nil || built != "1" {
		return false
	}
	return true
}

func (s *Service) recreateAndRebuildIndexLocked(reason string) error {
	if s.idx != nil {
		_ = s.idx.Close()
		s.idx = nil
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(s.indexPath() + suffix)
	}
	db, err := sql.Open("sqlite", s.indexPath())
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	if err := initIndexPragmasAndSchema(db); err != nil {
		_ = db.Close()
		return err
	}
	_ = os.Chmod(s.indexPath(), 0600)
	s.idx = db
	return s.rebuildIndexLocked(reason)
}

// rebuildIndexLocked completely rebuilds entries_meta, entries_fts, and links from live/ registries.
// Preserves aliases if already present in the DB. Caller must hold s.lock.
func (s *Service) rebuildIndexLocked(reason string) error {
	start := time.Now()
	rs, err := s.registries()
	if err != nil {
		return err
	}
	tx, err := s.idx.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM entries_meta; DELETE FROM entries_fts; DELETE FROM links;`); err != nil {
		return err
	}

	entryCount := 0
	for _, r := range rs {
		for _, e := range r.Entries {
			var content string
			if !e.Binary {
				if b, err := s.entryContent(e); err == nil {
					content = string(b)
				}
			}
			if err := upsertEntryInTx(tx, e, content); err != nil {
				return err
			}
			entryCount++
		}
	}

	// Resolve all extracted links now that every entry exists in entries_meta.
	linkCount, err := resolveAllLinksTx(tx)
	if err != nil {
		return err
	}

	// Prune aliases and cached chunk embeddings whose target entry no longer exists.
	if _, err := tx.Exec(`DELETE FROM aliases WHERE entry_id NOT IN (SELECT entry_id FROM entries_meta)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM entry_chunks WHERE entry_id NOT IN (SELECT entry_id FROM entries_meta)`); err != nil {
		return err
	}

	if _, err := tx.Exec(`INSERT INTO index_meta(key, value) VALUES('schema_version', ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, indexSchemaVersion); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO index_meta(key, value) VALUES('org_id', ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, s.cfg.OrganizationID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO index_meta(key, value) VALUES('built', '1') ON CONFLICT(key) DO UPDATE SET value='1'`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.indexDirty = false
	log.Printf("[BRAIN] event=index_rebuild reason=%s entries=%d links=%d ms=%d", reason, entryCount, linkCount, time.Since(start).Milliseconds())
	return nil
}

func upsertEntryInTx(tx *sql.Tx, e Entry, content string) error {
	tagsJSON, _ := json.Marshal(e.Tags)
	if len(e.Tags) == 0 {
		tagsJSON = []byte("[]")
	}
	binVal := 0
	if e.Binary {
		binVal = 1
	}
	stem := entryStem(e.Filename)
	_, err := tx.Exec(`
INSERT INTO entries_meta(entry_id, folder_path, path, filename, stem, type, title, description, tags_json, binary, fingerprint, version, updated_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(entry_id) DO UPDATE SET
	folder_path=excluded.folder_path,
	path=excluded.path,
	filename=excluded.filename,
	stem=excluded.stem,
	type=excluded.type,
	title=excluded.title,
	description=excluded.description,
	tags_json=excluded.tags_json,
	binary=excluded.binary,
	fingerprint=excluded.fingerprint,
	version=excluded.version,
	updated_at=excluded.updated_at
`, e.ID, e.FolderPath, e.Path, e.Filename, stem, e.Type, e.Title, e.Description, string(tagsJSON), binVal, e.Fingerprint, e.Version, e.UpdatedAt)
	if err != nil {
		return err
	}

	if _, err := tx.Exec(`DELETE FROM entries_fts WHERE entry_id = ?`, e.ID); err != nil {
		return err
	}
	if !e.Binary {
		if _, err := tx.Exec(
			`INSERT INTO entries_fts(entry_id, path, title, description, tags, content) VALUES(?, ?, ?, ?, ?, ?)`,
			e.ID, e.Path, e.Title, e.Description, strings.Join(e.Tags, " "), content,
		); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(`DELETE FROM links WHERE source_entry_id = ?`, e.ID); err != nil {
		return err
	}
	if !e.Binary {
		for _, lnk := range extractLinks(e.FolderPath, content) {
			if _, err := tx.Exec(
				`INSERT INTO links(source_entry_id, raw_target, norm_target, target_entry_id, link_kind, line_number) VALUES(?, ?, ?, NULL, ?, ?)`,
				e.ID, lnk.RawTarget, lnk.NormTarget, lnk.Kind, lnk.LineNumber,
			); err != nil {
				return err
			}
		}
	}
	return nil
}

func resolveAllLinksTx(tx *sql.Tx) (int, error) {
	type linkRow struct {
		rowid        int64
		sourceFolder string
		normTarget   string
	}
	rows, err := tx.Query(`
SELECT l.rowid, m.folder_path, l.norm_target
FROM links l
JOIN entries_meta m ON m.entry_id = l.source_entry_id
`)
	if err != nil {
		return 0, err
	}
	var list []linkRow
	for rows.Next() {
		var r linkRow
		if err := rows.Scan(&r.rowid, &r.sourceFolder, &r.normTarget); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, r)
	}
	rows.Close()

	stmt, err := tx.Prepare(`UPDATE links SET target_entry_id = ? WHERE rowid = ?`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	for _, r := range list {
		target := resolveLinkTargetTx(tx, r.sourceFolder, r.normTarget)
		if _, err := stmt.Exec(target, r.rowid); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

// syncIndexWithRegistriesLocked incrementally reconciles index.sqlite with current registries (used after SyncDisk).
// Caller must hold s.lock.
func (s *Service) syncIndexWithRegistriesLocked() error {
	if err := s.openIndexLocked(); err != nil {
		return err
	}
	rs, err := s.registries()
	if err != nil {
		return err
	}
	type indexedMeta struct {
		path        string
		fingerprint string
		version     string
	}
	existing := map[string]indexedMeta{}
	rows, err := s.idx.Query(`SELECT entry_id, path, fingerprint, version FROM entries_meta`)
	if err != nil {
		return s.recreateAndRebuildIndexLocked("sync_query_failed")
	}
	for rows.Next() {
		var id string
		var m indexedMeta
		if err := rows.Scan(&id, &m.path, &m.fingerprint, &m.version); err == nil {
			existing[id] = m
		}
	}
	rows.Close()

	liveEntries := map[string]Entry{}
	for _, r := range rs {
		for _, e := range r.Entries {
			liveEntries[e.ID] = e
		}
	}

	var toUpsert []Entry
	var toDelete []string
	for id, e := range liveEntries {
		prev, ok := existing[id]
		if !ok || prev.path != e.Path || prev.fingerprint != e.Fingerprint || prev.version != e.Version {
			toUpsert = append(toUpsert, e)
		}
	}
	for id := range existing {
		if _, ok := liveEntries[id]; !ok {
			toDelete = append(toDelete, id)
		}
	}
	if len(toUpsert) == 0 && len(toDelete) == 0 {
		return nil
	}

	tx, err := s.idx.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range toDelete {
		if _, err := tx.Exec(`DELETE FROM entries_meta WHERE entry_id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM entries_fts WHERE entry_id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM links WHERE source_entry_id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM aliases WHERE entry_id = ?`, id); err != nil {
			return err
		}
	}
	for _, e := range toUpsert {
		var content string
		if !e.Binary {
			if b, err := s.entryContent(e); err == nil {
				content = string(b)
			}
		}
		if err := upsertEntryInTx(tx, e, content); err != nil {
			return err
		}
	}
	if _, err := resolveAllLinksTx(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// indexMutationLocked incrementally updates index.sqlite after a committed tool mutation.
// Caller must hold s.lock.
func (s *Service) indexMutationLocked(tool string, result any) {
	switch tool {
	case "create_knowledgebase", "update_knowledgebase", "restore_knowledgebase", "move_knowledgebase", "delete_knowledgebase":
	default:
		return
	}
	if err := s.openIndexLocked(); err != nil {
		log.Printf("[BRAIN] event=index_update_skipped tool=%s reason=open_failed err=%v", tool, err)
		s.indexDirty = true
		return
	}

	m := asMap(result)
	entryID := stringArg(m, "entry_id")
	if entryID == "" {
		return
	}

	tx, err := s.idx.Begin()
	if err != nil {
		log.Printf("[BRAIN] event=index_update_skipped tool=%s reason=tx_begin err=%v", tool, err)
		s.indexDirty = true
		return
	}
	defer tx.Rollback()

	if tool == "delete_knowledgebase" {
		if _, err := tx.Exec(`DELETE FROM entries_meta WHERE entry_id = ?`, entryID); err != nil {
			s.indexDirty = true
			return
		}
		if _, err := tx.Exec(`DELETE FROM entries_fts WHERE entry_id = ?`, entryID); err != nil {
			s.indexDirty = true
			return
		}
		if _, err := tx.Exec(`DELETE FROM links WHERE source_entry_id = ?`, entryID); err != nil {
			s.indexDirty = true
			return
		}
		if _, err := tx.Exec(`DELETE FROM aliases WHERE entry_id = ?`, entryID); err != nil {
			s.indexDirty = true
			return
		}
		if _, err := tx.Exec(`DELETE FROM entry_chunks WHERE entry_id = ?`, entryID); err != nil {
			s.indexDirty = true
			return
		}
		if _, err := resolveAllLinksTx(tx); err != nil {
			s.indexDirty = true
			return
		}
		if err := tx.Commit(); err != nil {
			s.indexDirty = true
		}
		return
	}

	// Find the updated entry from its folder registry.
	folderPath := stringArg(m, "folder_path")
	reg, err := s.findFolder(folderPath, "")
	if err != nil {
		s.indexDirty = true
		return
	}
	var entry Entry
	found := false
	for _, e := range reg.Entries {
		if e.ID == entryID {
			entry = e
			found = true
			break
		}
	}
	if !found {
		s.indexDirty = true
		return
	}

	if tool == "move_knowledgebase" {
		if oldPath := stringArg(m, "moved_from"); oldPath != "" {
			now := stamp()
			if normOld := normalizeTargetPath(oldPath); normOld != "" {
				_, _ = tx.Exec(`INSERT OR REPLACE INTO aliases(alias_norm, old_path, entry_id, created_at) VALUES(?, ?, ?, ?)`, normOld, oldPath, entry.ID, now)
			}
			oldStem := entryStem(path.Base(oldPath))
			newStem := entryStem(entry.Filename)
			if oldStem != "" && oldStem != newStem {
				_, _ = tx.Exec(`INSERT OR REPLACE INTO aliases(alias_norm, old_path, entry_id, created_at) VALUES(?, ?, ?, ?)`, oldStem, oldPath, entry.ID, now)
			}
		}
	}

	var content string
	if !entry.Binary {
		if b, err := s.entryContent(entry); err == nil {
			content = string(b)
		}
	}
	if err := upsertEntryInTx(tx, entry, content); err != nil {
		s.indexDirty = true
		return
	}
	if _, err := resolveAllLinksTx(tx); err != nil {
		s.indexDirty = true
		return
	}
	if err := tx.Commit(); err != nil {
		s.indexDirty = true
	}
}

// buildFTSQuery extracts alphanumeric/unicode words from a user query and formats a safe FTS5 MATCH string.
// Returns ("", 0) when no indexable tokens are present (e.g., pure punctuation).
func buildFTSQuery(raw string, useOr bool) (string, int) {
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(unicode.ToLower(r))
		} else {
			flush()
		}
	}
	flush()
	if len(tokens) == 0 {
		return "", 0
	}
	parts := make([]string, len(tokens))
	for i, tok := range tokens {
		escaped := strings.ReplaceAll(tok, `"`, `""`)
		parts[i] = `"` + escaped + `"`
	}
	joiner := " AND "
	if useOr {
		joiner = " OR "
	}
	return strings.Join(parts, joiner), len(tokens)
}

// visibleBacklinkCountsLocked returns the number of distinct readable source entries linking to each entryID.
func (s *Service) visibleBacklinkCountsLocked(p Principal, entryIDs []string) map[string]int {
	counts := make(map[string]int, len(entryIDs))
	if s.idx == nil || len(entryIDs) == 0 {
		return counts
	}
	placeholders := strings.Repeat("?,", len(entryIDs))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, len(entryIDs))
	for i, id := range entryIDs {
		args[i] = id
	}
	rows, err := s.idx.Query(`
SELECT DISTINCT l.target_entry_id, l.source_entry_id, m.folder_path
FROM links l
JOIN entries_meta m ON m.entry_id = l.source_entry_id
WHERE l.target_entry_id IN (`+placeholders+`)
`, args...)
	if err != nil {
		return counts
	}
	defer rows.Close()
	for rows.Next() {
		var targetID, sourceID, sourceFolder string
		if rows.Scan(&targetID, &sourceID, &sourceFolder) == nil {
			if sourceID != targetID && s.effective(p, sourceFolder) >= roleReader {
				counts[targetID]++
			}
		}
	}
	return counts
}

// entryBacklinksLocked returns up to maxGraphLinks readable entries that link to entryID.
func (s *Service) entryBacklinksLocked(p Principal, entryID string) ([]map[string]any, bool) {
	if err := s.openIndexLocked(); err != nil || s.idx == nil {
		return []map[string]any{}, false
	}
	rows, err := s.idx.Query(`
SELECT l.source_entry_id, m.path, m.title, m.folder_path, MIN(l.line_number)
FROM links l
JOIN entries_meta m ON m.entry_id = l.source_entry_id
WHERE l.target_entry_id = ? AND l.source_entry_id != ?
GROUP BY l.source_entry_id, m.path, m.title, m.folder_path
ORDER BY m.path ASC
`, entryID, entryID)
	if err != nil {
		return []map[string]any{}, false
	}
	defer rows.Close()

	out := []map[string]any{}
	truncated := false
	for rows.Next() {
		var srcID, srcPath, srcTitle, srcFolder string
		var lineNum int
		if rows.Scan(&srcID, &srcPath, &srcTitle, &srcFolder, &lineNum) != nil {
			continue
		}
		if s.effective(p, srcFolder) < roleReader {
			continue
		}
		if len(out) >= maxGraphLinks {
			truncated = true
			break
		}
		out = append(out, map[string]any{
			"entry_id":    srcID,
			"path":        srcPath,
			"title":       srcTitle,
			"folder_path": srcFolder,
			"line_number": lineNum,
		})
	}
	return out, truncated
}

// entryOutlinksLocked returns up to maxGraphLinks outgoing links from entryID, hiding targets the caller cannot read.
func (s *Service) entryOutlinksLocked(p Principal, entryID string) ([]map[string]any, bool) {
	if err := s.openIndexLocked(); err != nil || s.idx == nil {
		return []map[string]any{}, false
	}
	rows, err := s.idx.Query(`
SELECT l.raw_target, l.link_kind, l.line_number, l.target_entry_id,
       COALESCE(m.path, ''), COALESCE(m.title, ''), COALESCE(m.folder_path, '')
FROM links l
LEFT JOIN entries_meta m ON m.entry_id = l.target_entry_id
WHERE l.source_entry_id = ?
ORDER BY l.line_number ASC, l.rowid ASC
`, entryID)
	if err != nil {
		return []map[string]any{}, false
	}
	defer rows.Close()

	out := []map[string]any{}
	truncated := false
	for rows.Next() {
		var rawTarget, kind string
		var lineNum int
		var targetID sql.NullString
		var targetPath, targetTitle, targetFolder string
		if rows.Scan(&rawTarget, &kind, &lineNum, &targetID, &targetPath, &targetTitle, &targetFolder) != nil {
			continue
		}
		if len(out) >= maxGraphLinks {
			truncated = true
			break
		}
		item := map[string]any{
			"raw_target":  rawTarget,
			"kind":        kind,
			"line_number": lineNum,
			"resolved":    false,
		}
		if targetID.Valid && targetPath != "" && s.effective(p, targetFolder) >= roleReader {
			item["resolved"] = true
			item["entry_id"] = targetID.String
			item["path"] = targetPath
			item["title"] = targetTitle
		}
		out = append(out, item)
	}
	return out, truncated
}
