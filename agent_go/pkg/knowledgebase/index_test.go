package knowledgebase

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func createTyped(t *testing.T, s *Service, p Principal, folderPath, filename, title, content, req string, tags ...string) map[string]any {
	t.Helper()
	args := map[string]any{
		"folder_path": folderPath,
		"filename":    filename,
		"type":        "note",
		"title":       title,
		"content":     content,
		"request_id":  req,
	}
	if len(tags) > 0 {
		ts := make([]any, len(tags))
		for i, tag := range tags {
			ts[i] = tag
		}
		args["tags"] = ts
	}
	return call(t, s, p, "create_knowledgebase", args)
}

func TestFTS5SearchRankingStemmingAndLiteralMode(t *testing.T) {
	s, admin, _ := fixture(t, false)
	folder(t, s, admin, "", "Engineering")

	createTyped(t, s, admin, "Engineering", "body-only.md", "General Operations", "This page briefly mentions payment retries once at the bottom.\n", "c1")
	createTyped(t, s, admin, "Engineering", "canonical-retries.md", "Payment Retries Runbook", "# Payment Retries\nHow we handle idempotent retries for failed card charges.\n", "c2", "payments")
	createTyped(t, s, admin, "Engineering", "code-note.md", "SQL Snippets", "```sql\n--- separator\nSELECT foo_bar_baz FROM events;\n```\n", "c3")

	// Title match + stronger term density should rank canonical-retries.md first.
	res := call(t, s, admin, "search_knowledgebase", map[string]any{"query": "payment retrying"})
	if res["mode"] != "fts" {
		t.Fatalf("expected mode=fts, got %v", res["mode"])
	}
	matches := res["matches"].([]any)
	if len(matches) < 2 {
		t.Fatalf("expected at least 2 stemmed matches, got %d", len(matches))
	}
	first := matches[0].(map[string]any)
	if first["path"] != "Engineering/canonical-retries.md" {
		t.Fatalf("expected canonical-retries.md ranked first, got %v", first["path"])
	}
	if _, ok := first["score"]; !ok {
		t.Fatal("expected score on FTS search hit")
	}

	// Special FTS5 characters and punctuation must never error.
	punct := call(t, s, admin, "search_knowledgebase", map[string]any{"query": "--- separator"})
	if len(punct["matches"].([]any)) == 0 {
		t.Fatal("expected punctuation query to match code-note.md")
	}
	onlyPunct := call(t, s, admin, "search_knowledgebase", map[string]any{"query": "---"})
	if onlyPunct["mode"] != "literal" || len(onlyPunct["matches"].([]any)) != 1 {
		t.Fatalf("expected pure-punctuation fallback to literal with 1 hit, got mode=%v hits=%d", onlyPunct["mode"], len(onlyPunct["matches"].([]any)))
	}

	// Explicit literal mode matches substring inside identifier.
	lit := call(t, s, admin, "search_knowledgebase", map[string]any{"query": "bar_baz", "mode": "literal"})
	if lit["mode"] != "literal" || len(lit["matches"].([]any)) != 1 {
		t.Fatalf("expected literal substring hit, got mode=%v hits=%d", lit["mode"], len(lit["matches"].([]any)))
	}

	// Invalid mode rejected.
	code(t, s, admin, "search_knowledgebase", map[string]any{"query": "payment", "mode": "regex"}, "INVALID_ARGUMENT")
}

func TestBacklinksOutlinksAndRBACIsolation(t *testing.T) {
	s, admin, priya := fixture(t, false)
	folder(t, s, admin, "", "Public")
	folder(t, s, admin, "", "Secret")
	grant(t, s, admin, "priya", "Public", "Reader", "g1")

	target := createTyped(t, s, admin, "Public", "checkout.md", "Checkout Architecture",
		"# Checkout\nSee also [[secret-keys]] and `[[ignored-inline]]`.\n```md\n[[ignored-fence]]\n```\n", "c1")
	createTyped(t, s, admin, "Public", "overview.md", "System Overview",
		"Payments flow through [[checkout|Checkout Service]] and [Checkout](checkout.md#top).\n", "c2")
	createTyped(t, s, admin, "Secret", "secret-keys.md", "Secret Keys",
		"Used by [[Public/checkout]] during settlement.\n", "c3")

	// Admin sees backlinks from both Public/overview.md and Secret/secret-keys.md.
	adminRead := call(t, s, admin, "read_knowledgebase", map[string]any{"entry_id": target["entry_id"]})
	adminBL := adminRead["backlinks"].([]any)
	if len(adminBL) != 2 {
		t.Fatalf("admin expected 2 backlinks, got %d: %v", len(adminBL), adminBL)
	}
	adminLinks := adminRead["links"].([]any)
	if len(adminLinks) != 1 {
		t.Fatalf("expected exactly 1 outgoing link (ignoring inline & fenced code), got %d: %v", len(adminLinks), adminLinks)
	}
	if adminLinks[0].(map[string]any)["resolved"] != true {
		t.Fatalf("admin should see resolved link to Secret/secret-keys.md: %v", adminLinks[0])
	}

	// Priya only has Reader on Public: must NOT see Secret/secret-keys.md in backlinks, links, or backlink_count.
	priyaRead := call(t, s, priya, "read_knowledgebase", map[string]any{"entry_id": target["entry_id"]})
	priyaBL := priyaRead["backlinks"].([]any)
	if len(priyaBL) != 1 || priyaBL[0].(map[string]any)["path"] != "Public/overview.md" {
		t.Fatalf("priya expected only Public/overview.md backlink, got %v", priyaBL)
	}
	priyaLinks := priyaRead["links"].([]any)
	if len(priyaLinks) != 1 {
		t.Fatalf("priya expected 1 outgoing link entry, got %v", priyaLinks)
	}
	link0 := priyaLinks[0].(map[string]any)
	if link0["resolved"] != false {
		t.Fatalf("priya must not see Secret target resolved: %v", link0)
	}
	if _, hasPath := link0["path"]; hasPath {
		t.Fatalf("priya must not receive hidden target path: %v", link0)
	}

	// Search by priya must not leak Secret/secret-keys.md or count its backlink.
	priyaSearch := call(t, s, priya, "search_knowledgebase", map[string]any{"query": "Checkout"})
	for _, raw := range priyaSearch["matches"].([]any) {
		m := raw.(map[string]any)
		if m["folder_path"] == "Secret" || m["path"] == "Secret/secret-keys.md" {
			t.Fatalf("priya search leaked hidden entry: %v", m)
		}
		if m["path"] == "Public/checkout.md" {
			if bl, _ := numeric(m["backlink_count"]); bl != 1 {
				t.Fatalf("priya expected backlink_count=1 (excluding hidden folder), got %v", m["backlink_count"])
			}
		}
	}
}

func TestRenameAliasAndIncrementalSync(t *testing.T) {
	s, admin, _ := fixture(t, false)
	folder(t, s, admin, "", "Docs")
	folder(t, s, admin, "", "Archive")

	target := createTyped(t, s, admin, "Docs", "old-guide.md", "Old Guide", "Original content.\n", "c1")
	ref := createTyped(t, s, admin, "Docs", "index.md", "Index", "Read [[old-guide]] for details.\n", "c2")

	// Move target to Archive/new-guide.md.
	moved := call(t, s, admin, "move_knowledgebase", map[string]any{
		"entry_id":         target["entry_id"],
		"expected_version": target["version"],
		"to_folder_path":   "Archive",
		"new_filename":     "new-guide.md",
		"request_id":       "m1",
	})

	// Strict path read on old path stays NOT_FOUND.
	code(t, s, admin, "read_knowledgebase", map[string]any{"path": "Docs/old-guide.md"}, "NOT_FOUND")

	// Wikilink [[old-guide]] in index.md still resolves to Archive/new-guide.md via alias.
	refRead := call(t, s, admin, "read_knowledgebase", map[string]any{"entry_id": ref["entry_id"]})
	links := refRead["links"].([]any)
	if len(links) != 1 || links[0].(map[string]any)["resolved"] != true || links[0].(map[string]any)["path"] != "Archive/new-guide.md" {
		t.Fatalf("expected [[old-guide]] to resolve to Archive/new-guide.md via alias, got %v", links)
	}

	// Moved entry shows index.md as a backlink.
	movedRead := call(t, s, admin, "read_knowledgebase", map[string]any{"entry_id": moved["entry_id"]})
	if len(movedRead["backlinks"].([]any)) != 1 {
		t.Fatalf("expected 1 backlink on moved entry, got %v", movedRead["backlinks"])
	}

	// Direct disk write picked up by SyncDisk updates FTS5 and backlinks.
	diskPath := filepath.Join(s.live, "Docs", "disk-note.md")
	if err := os.WriteFile(diskPath, []byte("# Disk Note\nUniqueTokenZeta references [[new-guide]].\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncDisk(context.Background(), "admin"); err != nil {
		t.Fatal(err)
	}
	found := call(t, s, admin, "search_knowledgebase", map[string]any{"query": "UniqueTokenZeta"})
	if len(found["matches"].([]any)) != 1 {
		t.Fatalf("expected SyncDisk entry in FTS5 search, got %v", found)
	}
	movedReadAfter := call(t, s, admin, "read_knowledgebase", map[string]any{"entry_id": moved["entry_id"]})
	if len(movedReadAfter["backlinks"].([]any)) != 2 {
		t.Fatalf("expected 2 backlinks after SyncDisk, got %v", movedReadAfter["backlinks"])
	}

	// Deleting moved entry clears it from FTS5.
	call(t, s, admin, "delete_knowledgebase", map[string]any{
		"entry_id":         moved["entry_id"],
		"expected_version": moved["version"],
		"request_id":       "d1",
	})
	afterDel := call(t, s, admin, "search_knowledgebase", map[string]any{"query": "Original content"})
	if len(afterDel["matches"].([]any)) != 0 {
		t.Fatalf("deleted entry still returned in search: %v", afterDel)
	}
}

func TestIndexSelfHealingRebuild(t *testing.T) {
	s, admin, _ := fixture(t, false)
	folder(t, s, admin, "", "Notes")
	createTyped(t, s, admin, "Notes", "alpha.md", "Alpha", "Alpha links to [[beta]].\n", "c1")
	beta := createTyped(t, s, admin, "Notes", "beta.md", "Beta", "UniqueRebuildToken.\n", "c2")

	// 1. Delete index.sqlite completely.
	_ = s.idx.Close()
	s.idx = nil
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(s.indexPath() + suffix)
	}

	found := call(t, s, admin, "search_knowledgebase", map[string]any{"query": "UniqueRebuildToken"})
	if len(found["matches"].([]any)) != 1 {
		t.Fatalf("expected rebuild after deleting index.sqlite, got %v", found)
	}
	betaRead := call(t, s, admin, "read_knowledgebase", map[string]any{"entry_id": beta["entry_id"]})
	if len(betaRead["backlinks"].([]any)) != 1 {
		t.Fatalf("expected backlinks restored after rebuild, got %v", betaRead["backlinks"])
	}

	// 2. Corrupt index.sqlite with garbage bytes.
	_ = s.idx.Close()
	s.idx = nil
	if err := os.WriteFile(s.indexPath(), []byte("not a valid sqlite file"), 0600); err != nil {
		t.Fatal(err)
	}

	found2 := call(t, s, admin, "search_knowledgebase", map[string]any{"query": "UniqueRebuildToken"})
	if len(found2["matches"].([]any)) != 1 {
		t.Fatalf("expected transparent rebuild after corrupting index.sqlite, got %v", found2)
	}
}

func TestSearchScale250Notes(t *testing.T) {
	s, admin, _ := fixture(t, false)
	folder(t, s, admin, "", "Scale")
	for i := 0; i < 250; i++ {
		name := fmt.Sprintf("note-%03d.md", i)
		body := fmt.Sprintf("Routine note number %d.\n", i)
		title := fmt.Sprintf("Note %d", i)
		if i == 173 {
			title = "Incident Postmortem Latency Spike"
			body = "Root cause was connection pool exhaustion during checkout.\n"
		}
		createTyped(t, s, admin, "Scale", name, title, body, fmt.Sprintf("s%d", i))
	}

	res := call(t, s, admin, "search_knowledgebase", map[string]any{"query": "latency pool exhaustion"})
	matches := res["matches"].([]any)
	if len(matches) == 0 || matches[0].(map[string]any)["path"] != "Scale/note-173.md" {
		t.Fatalf("expected Scale/note-173.md as top hit, got %v", matches)
	}
}
