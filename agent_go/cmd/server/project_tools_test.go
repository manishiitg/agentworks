package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	loggerv2 "github.com/manishiitg/mcpagent/logger/v2"
)

// Older regressions keep their inputs and access assertions, but issue the
// current public family/action request: old member names are not callable
// (one name per job, PLAT-825). A grouped source call such as
// crew_references action=list maps through its member crew_references__list.
func canonicalTestCall(name string, args map[string]any) (string, map[string]any) {
	catalog, err := externalTools()
	if err != nil {
		return name, args
	}
	members := []string{name}
	if action := externalArg(args, "action"); action != "" {
		members = append(members, name+"__"+action)
	}
	for _, tool := range catalog {
		for _, action := range tool.actionOrder {
			for _, member := range externalMemberNames(tool.actions[action]) {
				for i, candidate := range members {
					if member != candidate {
						continue
					}
					input := map[string]any{}
					for k, v := range args {
						input[k] = v
					}
					if i == 0 {
						delete(input, "action")
					}
					input["action"] = action
					return tool.Name, input
				}
			}
		}
	}
	return name, args
}

func withFileTestAction(args map[string]any, action string) map[string]any {
	input := map[string]any{"action": action}
	for k, v := range args {
		input[k] = v
	}
	return input
}

// Existing creation regressions exercise the new public action, rather than
// keeping a callable alias for the old source handler.
func testWorkspaceCreate(kind string, spec map[string]any) map[string]any {
	input := map[string]any{}
	for k, v := range spec {
		input[k] = v
	}
	raw, _ := json.Marshal(input)
	key := fmt.Sprintf("%x", sha256.Sum256(raw))
	return map[string]any{"action": "create", "kind": kind, "spec": input, "idempotency_key": key}
}
func newProjectToolsFixture(t *testing.T) *externalToolsFixture {
	t.Helper()
	tokenTestSetup(t)
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"member","products":["agentworks","work"]},{"id":"other","role":"member","products":["agentworks","work"]},{"id":"reader","role":"member","products":["agentworks","work"]}]}`)
	f.api.logger = loggerv2.NewNoop()
	f.write(t, "Workflow/source/workflow.json", `{"schema_version":1,"id":"source","label":"Shared Goal","created_by":"other","access":{"owners":["other"],"readers":["owner"]}}`)
	f.write(t, "Workflow/source/planning/plan.json", `{"steps":[]}`)
	f.write(t, "Workflow/private/workflow.json", `{"schema_version":1,"id":"private","created_by":"other","access":{"owners":["other"]}}`)
	return f
}

func projectTestToken(t *testing.T) *UserClaims {
	t.Helper()
	store, err := openAccessTokens()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	token, _, err := store.Issue(t.Context(), accesstokens.Token{Name: "Creation/copy test", UserID: "owner", Username: "owner", Scopes: []string{"builder:chat", "workflows:read", "files:read", "runs:execute", "crews:read", "crews:write"}, AllCrews: true, AllWorkflows: true, ExpiresAt: time.Now().Add(time.Hour)}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	claims, err := accessTokenClaims(token)
	if err != nil {
		t.Fatal(err)
	}
	return claims
}

func projectCreateTestArgs(kind, key string) map[string]any {
	var spec map[string]any
	switch kind {
	case "crew":
		spec = map[string]any{"name": "Research " + key}
	}
	return map[string]any{"kind": kind, "spec": spec, "idempotency_key": key}
}

// PLAT-825: drive each actual native registration path and real MCP over
// HTTP against the workspace handlers, then inspect stored ownership/results.
func TestProjectCreationNativeAndMCPUseTheSameAction(t *testing.T) {
	f := newProjectToolsFixture(t)
	caller := &UserClaims{UserID: "owner", Username: "owner"}
	for _, surface := range []string{"crew"} {
		t.Run(surface, func(t *testing.T) {
			draft := &productSurfaceDraft{}

			profile, err := f.api.agentProfiles.Resolve("work", 0, "owner")
			if err != nil {
				t.Fatal(err)
			}
			resolved := &resolvedAgentProfile{Definition: profile, ToolCallerClaims: caller}
			if err = f.api.registerAgentProfileTools(draft, newProductToolGate(resolved), resolved, "owner", "create-crew-chat", externalCommandCrewRoot, false, QueryRequest{}); err != nil {
				t.Fatal(err)
			}
			tool, ok := draft.tools["create_project"]
			if !ok {
				t.Fatalf("%s chat has no workspace.create member", surface)
			}
			if !reflect.DeepEqual(tool.params, projectCreateDefinition().InputSchema) {
				t.Fatal("native create schema differs from the common action")
			}
			for _, kind := range []string{"crew"} {
				args := projectCreateTestArgs(kind, surface+"-new-"+kind)
				first, err := tool.exec(t.Context(), args)
				if err != nil {
					t.Fatalf("%s creates %s: %v", surface, kind, err)
				}
				again, err := tool.exec(t.Context(), args)
				if err != nil {
					t.Fatal(err)
				}
				var a, b map[string]any
				_ = json.Unmarshal([]byte(first), &a)
				_ = json.Unmarshal([]byte(again), &b)
				if a["kind"] != kind || b["duplicate"] != true || a["workflow_id"] != b["workflow_id"] || a["crew_id"] != b["crew_id"] {
					t.Fatalf("retry minted another project: %s / %s", first, again)
				}
				// #4520: once the project a key made is deleted, the same key makes a new project, never the deleted ID.
				binding, err := resolveProductProjectBindingWithStore(t.Context(), "owner", profile, a["crew_id"].(string), defaultProductProjectStore())
				if err != nil {
					t.Fatal(err)
				}
				folder := filepath.FromSlash(binding.WorkspacePath)
				if !filepath.IsAbs(folder) {
					folder = filepath.Join(f.docs, folder)
				}
				if err = os.RemoveAll(folder); err != nil {
					t.Fatal(err)
				}
				remade, err := tool.exec(t.Context(), args)
				var c map[string]any
				_ = json.Unmarshal([]byte(remade), &c)
				if err != nil || c["duplicate"] == true || c["crew_id"] == nil || c["crew_id"] == a["crew_id"] {
					t.Fatalf("a deleted project's key returned it again: %s (%v)", remade, err)
				}
				if id, ok := a["workflow_id"].(string); ok {
					_, m, e := findWorkflowManifestByID(t.Context(), id)
					if e != nil || m == nil || m.CreatedBy != "owner" {
						t.Fatalf("wrong creator: %+v %v", m, e)
					}
				}
			}
		})
	}
	claims := projectTestToken(t)
	srv := serveExternalMCP(t, f.api, claims)
	cli := dialExternalMCP(t, t.Context(), srv.URL+externalMCPPath)
	initializeExternalMCP(t, t.Context(), cli)
	for _, kind := range []string{"crew"} {
		args := projectCreateTestArgs(kind, "mcp-new-"+kind)
		args["action"] = "create"
		got := callRemoteTool(t, t.Context(), cli, "call_tool", map[string]any{"name": "workspace", "arguments": args})
		requireRemoteSuccess(t, got, "MCP create "+kind)
	}
	// PLAT-746: new workflows are Python scripts inside a Crew; creating a plan Goal is refused.
	goal := map[string]any{"action": "create", "kind": "goal", "spec": map[string]any{"name": "Research"}, "idempotency_key": "mcp-new-goal"}
	if got := callRemoteTool(t, t.Context(), cli, "call_tool", map[string]any{"name": "workspace", "arguments": goal}); !got.IsError {
		t.Fatalf("plan Goal creation was not refused: %+v", got)
	}
	// The conditional create schema in MCP is the same action definition the
	// native projection validates, with only its public action selector added.
	def, ok := externalCatalogTool("workspace")
	if !ok {
		t.Fatal("workspace absent")
	}
	// The merged tool's schema stays flat; its action field says what create needs, from the native action.
	action, _ := def.InputSchema["properties"].(map[string]any)["action"].(map[string]any)
	if description, _ := action["description"].(string); !strings.Contains(description, "create: idempotency_key, kind, spec") {
		t.Fatalf("MCP create action does not show the native required fields: %v", action)
	}
	for _, retired := range []string{"create_workflow", "create_crew", "create_relay"} {
		result := callRemoteTool(t, t.Context(), cli, "call_tool", map[string]any{"name": retired, "arguments": map[string]any{}})
		if !result.IsError {
			t.Fatalf("retired creator %s is callable", retired)
		}
	}
	// Unlike an ordinary person token, a device connector keeps its assigned
	// scope even though the account itself may create projects (378af3e910).
	store, err := openAccessTokens()
	if err != nil {
		t.Fatal(err)
	}
	device, _, err := store.Issue(t.Context(), accesstokens.Token{Name: "Device only", UserID: "owner", Username: "owner", Scopes: []string{"devices:connect"}, ExpiresAt: time.Now().Add(time.Hour)}, time.Now())
	store.Close()
	if err != nil {
		t.Fatal(err)
	}
	deviceClaims, err := accessTokenClaims(device)
	if err != nil {
		t.Fatal(err)
	}
	if !userAccessForClaims(deviceClaims).CanCreateIn("work") || deviceClaims.AccessToken.BuilderAccess() || projectCreationAvailable(deviceClaims) {
		t.Fatal("device consent inherited person authoring")
	}
	deviceServer := serveExternalMCP(t, f.api, deviceClaims)
	deviceClient := dialExternalMCP(t, t.Context(), deviceServer.URL+externalMCPPath)
	initializeExternalMCP(t, t.Context(), deviceClient)
	denied := callRemoteTool(t, t.Context(), deviceClient, "call_tool", map[string]any{"name": "workspace", "arguments": testWorkspaceCreate("crew", map[string]any{"name": "Refused"})})
	if !denied.IsError || !strings.Contains(marshalContent(t, denied)+marshalStructured(t, denied), "insufficient_scope") {
		t.Fatal("device refusal did not come from its real tool scope")
	}
}

// PLAT-825: a shared source is readable, never writable by association;
// both access checks and each descendant's existing file guard must hold.
func TestProjectCopyRequiresSourceReadAndDestinationWrite(t *testing.T) {
	f := newProjectToolsFixture(t)
	claims := projectTestToken(t)
	f.write(t, "Workflow/source/notes/nested/brief.md", "Use SECRET_SAMPLE_KEY by name only.\n")
	f.write(t, "Workflow/source/notes/.env", "PRIVATE_SECRET_CANARY")
	f.write(t, "Workflow/source/builder/private-chat.json", "PRIVATE_CHAT_CANARY")
	reg := &recordingRegistrar{}
	if err := f.api.registerProjectTools(reg, nil, "owner", claims); err != nil {
		t.Fatal(err)
	}
	tool, ok := reg.tools["copy_project_files"]
	if !ok {
		t.Fatal("native files.copy absent")
	}
	def, ok := externalCatalogTool("copy_project_files")
	if !ok || !reflect.DeepEqual(def.InputSchema, tool.params) {
		t.Fatal("native/MCP copy schemas differ")
	}
	args := map[string]any{"source_project": "source", "source_path": "notes", "target_project": "work:team", "target_path": "copied"}
	text, err := tool.exec(t.Context(), args)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, `"file_count":1`) || f.read(t, externalCommandCrewRoot+"/copied/nested/brief.md") != "Use SECRET_SAMPLE_KEY by name only.\n" {
		t.Fatalf("copy result: %s", text)
	}
	if _, err = os.Stat(filepath.Join(f.docs, externalCommandCrewRoot, "copied/.env")); !os.IsNotExist(err) {
		t.Fatal("copied private secret store")
	}
	if f.read(t, "Workflow/source/notes/nested/brief.md") != "Use SECRET_SAMPLE_KEY by name only.\n" {
		t.Fatal("changed shared source")
	}
	if _, err = tool.exec(t.Context(), args); err == nil {
		t.Fatal("overwrote existing destination")
	}
	for _, bad := range []struct{ key, value string }{{"source_project", "private"}, {"target_project", "source"}, {"source_path", "builder/private-chat.json"}, {"source_path", "notes/.env"}, {"target_path", "planning/plan.json"}, {"source_path", "../private"}} {
		input := map[string]any{}
		for k, v := range args {
			input[k] = v
		}
		input["target_path"] = "refused-" + bad.key
		input[bad.key] = bad.value
		if _, err = tool.exec(t.Context(), input); err == nil {
			t.Fatalf("allowed %s=%s", bad.key, bad.value)
		}
	}
	// Explicit symlinks never become a way to read private source files.
	if err = os.Symlink(filepath.Join(f.docs, "Workflow/source/notes/.env"), filepath.Join(f.docs, "Workflow/source/linked")); err != nil {
		t.Fatal(err)
	}
	if _, err = tool.exec(t.Context(), map[string]any{"source_project": "source", "source_path": "linked", "target_project": "work:team", "target_path": "linked-copy"}); err == nil {
		t.Fatal("copied a symbolic link")
	}
	for i := 0; i < 65; i++ {
		f.write(t, fmt.Sprintf("Workflow/source/many/file-%02d.txt", i), "sample")
	}
	// PLAT-825: a007cd577 removed the artificial 64-file copy limit.
	// Keep the larger-folder success case along with the secret/access refusals.
	if _, err = tool.exec(t.Context(), map[string]any{"source_project": "source", "source_path": "many", "target_project": "work:team", "target_path": "many-copy"}); err != nil {
		t.Fatalf("copy of a larger shared folder failed: %v", err)
	}
	if got := f.read(t, externalCommandCrewRoot+"/many-copy/file-64.txt"); got != "sample" {
		t.Fatalf("copy lost the last file: %q", got)
	}
	// Exercise the public MCP copy action as well, through real workspace I/O.
	srv := serveExternalMCP(t, f.api, claims)
	cli := dialExternalMCP(t, t.Context(), srv.URL+externalMCPPath)
	initializeExternalMCP(t, t.Context(), cli)
	args["target_path"] = "from-mcp"
	args["action"] = "copy"
	got := callRemoteTool(t, t.Context(), cli, "call_tool", map[string]any{"name": "files", "arguments": args})
	requireRemoteSuccess(t, got, "MCP file copy")
	if f.read(t, externalCommandCrewRoot+"/from-mcp/nested/brief.md") == "" {
		t.Fatal("MCP did not copy the actual file")
	}
}

func TestProjectCreateRejectsChangedRetryAndCallerSubstitution(t *testing.T) {
	f := newProjectToolsFixture(t)
	caller := &UserClaims{UserID: "owner"}
	reg := &recordingRegistrar{}
	if err := f.api.registerProjectTools(reg, nil, "owner", caller); err != nil {
		t.Fatal(err)
	}
	tool := reg.tools["create_project"]
	args := projectCreateTestArgs("crew", "stable-proposal")
	if _, err := tool.exec(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	args["spec"].(map[string]any)["name"] = "Changed proposal"
	if _, err := tool.exec(t.Context(), args); err == nil {
		t.Fatal("changed proposal reused creation identity")
	}
	if _, err := tool.exec(context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "other"}), args); err == nil {
		t.Fatal("substituted another caller")
	}
	for _, spec := range []map[string]any{{"selected_skills": []any{}}, {"name": "Invalid skill", "selected_skills": []any{"not-an-installed-skill"}}} {
		if _, err := tool.exec(t.Context(), map[string]any{"kind": "crew", "spec": spec, "idempotency_key": fmt.Sprint(spec)}); err == nil {
			t.Fatal("accepted invalid Crew spec")
		}
	}
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","role":"member","create_products":[],"products":["work"]}]}`)
	if _, err := tool.exec(t.Context(), projectCreateTestArgs("crew", "revoked")); err == nil {
		t.Fatal("retained creator bypassed the current create permission")
	}
}
