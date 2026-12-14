package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// #8033: the server choice and credentials are the Mac owner's, never arguments of the tool.
func TestMacBrainToolsUsePairedCompany(t *testing.T) {
	desktopTestEnvironment(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_ENABLED_PRODUCT_SURFACES", "work")
	t.Setenv("AGENT_PRODUCTS", "work")
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var call struct {
			Name      string
			Arguments map[string]any
		}
		if r.URL.Path != "/api/external/v1/call" || r.Header.Get("Authorization") != "Bearer saved-session" || json.NewDecoder(r.Body).Decode(&call) != nil || call.Name != "brain" {
			t.Error("wrong route or identity")
			w.WriteHeader(403)
			return
		}
		switch call.Arguments["action"] {
		case "search":
			if call.Arguments["folder_path"] != "Shared/Teams/example" {
				t.Error("search lost folder")
			}
		case "move":
			if call.Arguments["to_folder_path"] != "Shared" {
				t.Error("move lost destination")
			}
		default:
			t.Error("unexpected action")
		}
		w.Write([]byte(`{"result":{"ok":true}}`))
	}))
	defer remote.Close()
	const owner = "owner"
	other := desktopConnection{ID: "other", Server: remote.URL}
	company := desktopConnection{ID: "company", Server: remote.URL, Token: "saved-session"}
	if err := writeDesktopConnections(owner, []desktopConnection{other, company}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync("demo", crewroot.SyncBinding{Side: "local", Editing: "local", PairID: "pair", PeerProjectID: "team", ConnectionID: company.ID, PeerServer: company.Server}); err != nil {
		t.Fatal(err)
	}
	reg := &captureCodeChatToolRegistrar{}
	gate := newProductToolGate(nil)
	if err := registerMacBrainTools(reg, gate, owner, "demo", ""); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"brain_browse", "brain_read", "brain_update"} {
		if reg.tools[name] == nil || !gate.Allows(name) {
			t.Fatalf("%s not available", name)
		}
	}
	if reg.tools["brain_access"] != nil || productEnabled("knowledgebase") {
		t.Fatal("local Brain or management enabled")
	}
	ctx := knowledgeTestCaller(context.Background(), owner)
	read := reg.tools["brain_read"]
	search := map[string]any{"action": "search", "query": "example", "folder_path": "Shared/Teams/example"}
	if _, err := read(knowledgeTestCaller(context.Background(), "guest"), search); err == nil {
		t.Fatal("guest used owner session")
	}
	if _, err := read(ctx, map[string]any{"action": "grant"}); err == nil {
		t.Fatal("unexpected access action")
	}
	if got, err := read(ctx, search); err != nil || got != `{"ok":true}` {
		t.Fatalf("search: %s %v", got, err)
	}
	if _, err := reg.tools["brain_update"](ctx, map[string]any{"action": "move", "path": "Shared/Teams/example/a.md", "to_folder_path": "Shared", "expected_version": "v1"}); err != nil {
		t.Fatal(err)
	}
	if err := writeDesktopConnections(owner, []desktopConnection{other}); err != nil {
		t.Fatal(err)
	}
	if _, err := read(ctx, search); err == nil {
		t.Fatal("missing company fell back to another sign-in")
	}
}
