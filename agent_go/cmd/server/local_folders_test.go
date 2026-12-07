package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestHandleLocalFolders(t *testing.T) {
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")

	home := t.TempDir()
	t.Setenv("HOME", home)
	if evalHome, err := filepath.EvalSymlinks(home); err == nil {
		home = evalHome
	}

	gitRepo := filepath.Join(home, "api-service")
	if err := os.MkdirAll(filepath.Join(gitRepo, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitRepo, "CLAUDE.md"), []byte("# rules\n"), 0644); err != nil {
		t.Fatal(err)
	}
	plainDir := filepath.Join(home, "notes")
	if err := os.MkdirAll(plainDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".hidden-dir"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".agentworks"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "readme.txt"), []byte("hi"), 0644); err != nil {
		t.Fatal(err)
	}

	api := &StreamingAPI{}
	claims := &UserClaims{UserID: "owner", Username: "owner"}

	t.Run("lists home directories with git and setup badges", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/agent-profiles/work/local-folders?path=~", nil)
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
		rec := httptest.NewRecorder()
		api.handleLocalFolders(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var resp localFoldersResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.Path != home || resp.Home != home {
			t.Fatalf("path/home = %q/%q, want %q", resp.Path, resp.Home, home)
		}
		if len(resp.Entries) != 2 {
			t.Fatalf("entries = %+v, want 2 visible directories", resp.Entries)
		}
		if resp.Entries[0].Name != "api-service" || !resp.Entries[0].IsGit || !resp.Entries[0].HasSetup {
			t.Fatalf("entry[0] = %+v, want api-service with git+setup", resp.Entries[0])
		}
		if resp.Entries[1].Name != "notes" || resp.Entries[1].IsGit || resp.Entries[1].HasSetup {
			t.Fatalf("entry[1] = %+v, want notes without git/setup", resp.Entries[1])
		}
	})

	t.Run("show_hidden includes dotfiles except .agentworks", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/agent-profiles/work/local-folders?show_hidden=true", nil)
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
		rec := httptest.NewRecorder()
		api.handleLocalFolders(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var resp localFoldersResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		names := map[string]bool{}
		for _, e := range resp.Entries {
			names[e.Name] = true
		}
		if !names[".hidden-dir"] || !names["api-service"] || !names["notes"] || names[".agentworks"] {
			t.Fatalf("entries = %+v, want .hidden-dir, api-service, notes and never .agentworks", resp.Entries)
		}
	})

	t.Run("rejects relative path", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/agent-profiles/work/local-folders?path=relative/dir", nil)
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
		rec := httptest.NewRecorder()
		api.handleLocalFolders(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("refuses multi-user server mode", func(t *testing.T) {
		t.Setenv("MULTI_USER_MODE", "true")
		req := httptest.NewRequest(http.MethodGet, "/api/agent-profiles/work/local-folders", nil)
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
		rec := httptest.NewRecorder()
		api.handleLocalFolders(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}
