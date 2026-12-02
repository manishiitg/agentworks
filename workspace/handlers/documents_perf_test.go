package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/models"
	"github.com/manishiitg/coding-agent-loop/workspace/utils"
)

func TestListDocumentsRootMaxDepthAndPruning(t *testing.T) {
	docsDir, cleanup := setupTestDocsDir(t)
	defer cleanup()

	// Create deep per-user files, another user's private file, an ignored dir,
	// and an empty folder to verify top-level pruning, symmetrical max_depth on
	// per-user folders, and walk-derived HasChildren.
	mustMkdir := func(rel string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(docsDir, rel), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite := func(rel, content string) {
		t.Helper()
		p := filepath.Join(docsDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite(filepath.Join(utils.UsersDirectory, "default", "Chats", "level1", "level2", "deep.json"), `{}`)
	mustWrite(filepath.Join(utils.UsersDirectory, "other-user", "Chats", "secret.json"), `{}`)
	mustWrite(filepath.Join("Workflow", "wf1", "node_modules", "pkg", "index.js"), `export {}`)
	mustWrite(filepath.Join("Workflow", "wf1", "sub", "item.txt"), `ok`)
	mustMkdir(filepath.Join("Workflow", "empty-wf"))

	router := setupRouter(docsDir)
	req, _ := http.NewRequest("GET", "/api/documents?max_depth=1", nil)
	req.Header.Set("X-User-ID", "default")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var resp models.APIResponse[[]models.Document]
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}

	byPath := map[string]models.Document{}
	var collect func([]models.Document)
	collect = func(docs []models.Document) {
		for _, d := range docs {
			byPath[d.FilePath] = d
			if len(d.Children) > 0 {
				collect(d.Children)
			}
		}
	}
	collect(resp.Data)

	// Other user's files and _users root must never leak.
	for p := range byPath {
		if p == utils.UsersDirectory || strings.HasPrefix(p, utils.UsersDirectory+"/") {
			t.Fatalf("leaked _users path: %s", p)
		}
		if p == "Workflow/wf1/node_modules" || p == "Workflow/wf1/node_modules/pkg/index.js" {
			t.Fatalf("ignored dir node_modules was not pruned: %s", p)
		}
	}

	// Chats must honor max_depth=1 symmetrically with Workflow:
	// depth 0 = Chats, depth 1 = Chats/level1 (HasChildren=true), depth 2 = NOT returned.
	chatsLevel1, ok := byPath["Chats/level1"]
	if !ok {
		t.Fatalf("expected Chats/level1 at max_depth=1, got keys=%v", byPath)
	}
	if chatsLevel1.HasChildren == nil || !*chatsLevel1.HasChildren {
		t.Fatalf("expected Chats/level1 HasChildren=true, got %v", chatsLevel1.HasChildren)
	}
	if _, overWalked := byPath["Chats/level1/level2"]; overWalked {
		t.Fatalf("per-user folder walked past max_depth=1: found Chats/level1/level2")
	}

	// Walk-derived HasChildren on depth-0/1 folders must match peek semantics.
	wf, ok := byPath["Workflow"]
	if !ok || wf.HasChildren == nil || !*wf.HasChildren {
		t.Fatalf("expected Workflow HasChildren=true, got %+v", wf)
	}
	emptyWF, ok := byPath["Workflow/empty-wf"]
	if !ok || emptyWF.HasChildren == nil || *emptyWF.HasChildren {
		t.Fatalf("expected Workflow/empty-wf HasChildren=false, got %+v", emptyWF)
	}
}
