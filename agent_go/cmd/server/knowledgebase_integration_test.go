package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/knowledgebase"
)

func knowledgeIntegrationFixture(t *testing.T) (*knowledgebase.Service, knowledgebase.Principal, string, string) {
	t.Helper()
	_, s := knowledgebaseServerTest(t)
	root := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", root)
	workspace := "Workflow/payments"
	path := filepath.Join(root, workspace)
	if err := os.MkdirAll(filepath.Join(path, "knowledgebase", "notes"), 0700); err != nil {
		t.Fatal(err)
	}
	raw := map[string]any{"id": "payments-workflow", "created_by": "admin", "access": map[string]any{"owners": []string{"admin"}, "readers": []string{"priya"}}}
	b, _ := json.Marshal(raw)
	if err := os.WriteFile(filepath.Join(path, "workflow.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "knowledgebase", "notes", "guide.md"), []byte("# Guide\nExisting knowledge.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a := knowledgebase.Principal{IdentityID: "admin", IsAdmin: true}
	must := func(tool string, args map[string]any) map[string]any {
		v, err := s.Call(t.Context(), a, tool, args)
		if err != nil {
			t.Fatal(err)
		}
		return knowledgeMap(v)
	}
	f := must("create_knowledgebase_folder", map[string]any{"folder_path": "", "name": "Imported", "request_id": "destination"})
	for _, g := range []struct{ id, role string }{{"admin", "Owner"}, {"priya", "Reader"}} {
		acl := must("get_knowledgebase_access", map[string]any{"folder_path": "Imported"})
		must("manage_knowledgebase_access", map[string]any{"action": "grant", "folder_path": "Imported", "identity_id": g.id, "role": g.role, "expected_acl_version": acl["acl_version"], "request_id": "dest_" + g.id})
	}
	return s, a, workspace, f["folder_id"].(string)
}

func knowledgeDispatchTest(t *testing.T, s *knowledgebase.Service, p knowledgebase.Principal, tool string, args map[string]any) any {
	t.Helper()
	v, err := knowledgebaseDispatch(t.Context(), s, p, p.IdentityID, tool, args)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
