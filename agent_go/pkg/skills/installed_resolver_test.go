package skills

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func skillServer(t *testing.T, files map[string]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/skills/workspace/list" {
			var req map[string]string
			_ = json.NewDecoder(r.Body).Decode(&req)
			documents := []map[string]interface{}{}
			for file, body := range files {
				rel := strings.TrimPrefix(file, req["workspace_path"]+"/")
				if rel != file && strings.HasSuffix(rel, "/SKILL.md") {
					documents = append(documents, map[string]interface{}{"folder_name": strings.Split(rel, "/")[1], "file_path": rel, "document": body})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"documents": documents})
			return
		}
		requested := strings.TrimPrefix(r.URL.Path, "/api/documents/")
		for path, body := range files {
			if requested == path || requested == strings.ReplaceAll(path, "/", "%2F") {
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"success": true,
					"data":    map[string]interface{}{"filepath": path, "content": body},
				})
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true, "message": "File does not exist",
			"error": "File not found: " + requested,
			"data":  map[string]interface{}{"filepath": "", "content": ""},
		})
	}))
}

func TestInstalledSkillReaderServesAWorkspaceSkill(t *testing.T) {
	server := skillServer(t, map[string]string{
		"proj/skills/hyperframes-core/SKILL.md": "---\nname: hyperframes-core\ndescription: core rules\n---\n\nThe body.\n",
	})
	defer server.Close()

	file, err := NewInstalledSkillReader(server.URL, "proj")("hyperframes-core", "")
	if err != nil {
		t.Fatalf("installed skill should resolve: %v", err)
	}
	if !strings.Contains(file.Content, "The body.") {
		t.Fatalf("content = %q", file.Content)
	}
	// The description is what a router needs to confirm it asked for the right
	// skill, so it must survive the frontmatter parse.
	if file.Description != "core rules" {
		t.Fatalf("description = %q", file.Description)
	}
}

func TestInstalledSkillReaderRejectsEscapingPaths(t *testing.T) {
	server := skillServer(t, map[string]string{})
	defer server.Close()
	read := NewInstalledSkillReader(server.URL, "proj")

	for _, bad := range []string{"../../etc/passwd", "/etc/passwd", "refs/../../secret"} {
		if _, err := read("skill", bad); err == nil {
			t.Fatalf("path %q must be rejected at the host boundary", bad)
		}
	}
}

func TestInstalledSkillReaderReportsAMissingSkillPlainly(t *testing.T) {
	server := skillServer(t, map[string]string{})
	defer server.Close()
	_, err := NewInstalledSkillReader(server.URL, "proj")("ghost", "")
	if err == nil {
		t.Fatal("a skill that is not installed must error")
	}
	// It must not claim the file is malformed — that was the false diagnosis
	// this whole thread started from.
	if strings.Contains(err.Error(), "frontmatter") {
		t.Fatalf("missing skill reported as a parse defect: %v", err)
	}
}

func TestInstalledSkillReaderTargeted(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req map[string]string
		if json.NewDecoder(r.Body).Decode(&req) != nil || req["name"] != "sample" {
			t.Error("untargeted lookup")
		}
		if strings.HasSuffix(r.URL.Path, "/list") {
			json.NewEncoder(w).Encode(map[string]any{"documents": []any{map[string]any{"folder_name": "sample", "document": "---\nname: sample\ndescription: test\n---\nbody"}}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"files": []any{map[string]any{"RelPath": "ref.md", "Content": []byte("sample")}}})
	}))
	defer srv.Close()
	read := NewInstalledSkillReader(srv.URL, "project")
	if _, err := read("sample", ""); err != nil || calls.Load() != 2 {
		t.Fatal("guide lookup", calls.Load(), err)
	}
	if file, err := read("sample", "ref.md"); err != nil || file.Content != "sample" || len(file.AvailableFiles) != 2 || calls.Load() != 3 {
		t.Fatal("duplicate file lookup", calls.Load(), err)
	}
	selected := SelectedPluginReader(context.Background(), srv.URL, "project", "sample", "plugins/one/rev/sample/SKILL.md")
	if _, err := selected("sample", "ref.md"); err == nil || calls.Load() != 4 {
		t.Fatal("legacy workspace fallback")
	}
	if _, err := selected("sample", "../ref.md"); err == nil || calls.Load() != 4 {
		t.Fatal("unsafe path")
	}
}
