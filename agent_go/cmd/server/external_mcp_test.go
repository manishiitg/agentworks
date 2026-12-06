package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productpolicy"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	agentevents "github.com/manishiitg/mcpagent/events"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
)

// serveExternalMCP exposes handleExternalMCP over a real HTTP server with the
// given claims, so tests can drive it with an actual Streamable HTTP client.
func serveExternalMCP(t *testing.T, api *StreamingAPI, claims *UserClaims) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.handleExternalMCP(w, r.WithContext(context.WithValue(r.Context(), UserContextKey, claims)))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func dialExternalMCP(t *testing.T, ctx context.Context, url string) *client.Client {
	t.Helper()
	httpTransport, err := transport.NewStreamableHTTP(url)
	if err != nil {
		t.Fatal(err)
	}
	cli := client.NewClient(httpTransport)
	t.Cleanup(func() { _ = cli.Close() })
	if err := cli.Start(ctx); err != nil {
		t.Fatalf("start MCP client: %v", err)
	}
	return cli
}

// reconnectAfterCatalogChange checks that a session whose tools changed (a
// revoked role) ends with 404, and returns a fresh initialized connection.
func reconnectAfterCatalogChange(t *testing.T, ctx context.Context, cli *client.Client, url string) *client.Client {
	t.Helper()
	if _, err := cli.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: externalMCPToolSpec, Arguments: map[string]any{}}}); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("a session whose tools changed must end with 404, got %v", err)
	}
	fresh := dialExternalMCP(t, ctx, url)
	initializeExternalMCP(t, ctx, fresh)
	return fresh
}

func initializeExternalMCP(t *testing.T, ctx context.Context, cli *client.Client) *mcp.InitializeResult {
	t.Helper()
	result, err := cli.Initialize(ctx, mcp.InitializeRequest{
		Params: mcp.InitializeParams{
			ProtocolVersion: "2024-11-05",
			Capabilities:    mcp.ClientCapabilities{},
			ClientInfo:      mcp.Implementation{Name: "external-mcp-test", Version: "0.0.0"},
		},
	})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	return result
}

func listExternalMCPTools(t *testing.T, ctx context.Context, cli *client.Client) map[string]mcp.Tool {
	t.Helper()
	result, err := cli.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	tools := make(map[string]mcp.Tool, len(result.Tools))
	for _, tool := range result.Tools {
		tools[tool.Name] = tool
	}
	return tools
}

func marshalStructured(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func marshalContent(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	data, err := json.Marshal(result.Content)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestExternalMCPRequiresIdentity(t *testing.T) {
	api := &StreamingAPI{}
	w := httptest.NewRecorder()
	api.handleExternalMCP(w, httptest.NewRequest(http.MethodPost, externalMCPPath, nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401: %s", w.Code, w.Body.String())
	}
}

func TestExternalMCPLocalProductSelection(t *testing.T) {
	f := newExternalToolsFixture(t)
	// A local install's person can use Crews; the shared fixture limits its users to workflows.
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["agentworks","work"]}]}`)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_LOCAL_SERVER_PRODUCTS", "0")
	t.Setenv("AGENT_PRODUCTS", "")
	t.Setenv("AGENTWORKS_ENABLED_PRODUCT_SURFACES", "")
	srv := serveExternalMCP(t, f.api, &UserClaims{UserID: "owner", Username: "owner"})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli := dialExternalMCP(t, ctx, srv.URL+externalMCPPath)
	init := initializeExternalMCP(t, ctx, cli)
	for _, absent := range []string{"Brain stores", "Vault management", "Flows:", "<!-- product:"} {
		if strings.Contains(init.Instructions, absent) {
			t.Fatalf("local initialize advertised %s", absent)
		}
	}
	spec := callRemoteTool(t, ctx, cli, externalMCPToolSpec, map[string]any{})
	requireRemoteSuccess(t, spec, "local catalog")
	text := marshalStructured(t, spec)
	for _, name := range []string{"brain_read", "manage_vault_access", "run_relay", "relay_owners", "get_contract_upgrades", "read_team_source", "human_feedback"} {
		if strings.Contains(text, name) {
			t.Fatalf("local MCP catalog advertised %s", name)
		}
		result := callRemoteTool(t, ctx, cli, externalMCPToolCall, map[string]any{"name": name, "arguments": map[string]any{}})
		if !result.IsError {
			t.Fatalf("local MCP accepted disabled tool %s", name)
		}
	}
	if !strings.Contains(text, `"name":"workflow"`) || !strings.Contains(text, `"name":"workspace"`) {
		t.Fatalf("local project tools disappeared: %s", text)
	}
}

func callRemoteTool(t *testing.T, ctx context.Context, cli *client.Client, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	result, err := cli.CallTool(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: name, Arguments: args},
	})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	return result
}

func requireRemoteSuccess(t *testing.T, result *mcp.CallToolResult, what string) {
	t.Helper()
	if result.IsError {
		t.Fatalf("%s returned tool error: %+v", what, result.Content)
	}
}

func requireRemoteError(t *testing.T, result *mcp.CallToolResult, what, wantCode string) {
	t.Helper()
	if !result.IsError {
		t.Fatalf("%s unexpectedly succeeded", what)
	}
	if got := marshalContent(t, result); !strings.Contains(got, wantCode) {
		t.Fatalf("%s missing code %q: %s", what, wantCode, got)
	}
}

func TestExternalMCPStreamableSpecAndCall(t *testing.T) {
	f := newExternalToolsFixture(t)
	srv := serveExternalMCP(t, f.api, &UserClaims{UserID: "owner", Username: "owner"})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cli := dialExternalMCP(t, ctx, srv.URL+externalMCPPath)
	initResult := initializeExternalMCP(t, ctx, cli)
	// A session login holds every scope, so Crew authoring is announced too.
	if !strings.HasPrefix(initResult.Instructions, (productpolicy.Selection{}).Text(externalMCPInstructions)) || !strings.Contains(initResult.Instructions, externalMCPCrewAuthoringInstructions) {
		t.Fatalf("run-capable connection got read-only instructions: %q", initResult.Instructions)
	}

	// The remote surface is exactly three tools; the catalog resolves inside.
	tools := listExternalMCPTools(t, ctx, cli)
	if len(tools) != 3 {
		names := make([]string, 0, len(tools))
		for name := range tools {
			names = append(names, name)
		}
		t.Fatalf("remote tools %v, want exactly [get_api_spec search_tools call_tool]", names)
	}
	for _, name := range externalMCPToolNames {
		if _, ok := tools[name]; !ok {
			t.Fatalf("remote surface missing %q", name)
		}
	}

	// Spec with no arguments lists the whole scope-filtered catalog.
	catalog, err := externalTools()
	if err != nil {
		t.Fatal(err)
	}
	spec := callRemoteTool(t, ctx, cli, externalMCPToolSpec, map[string]any{})
	requireRemoteSuccess(t, spec, "get_api_spec")
	listed := marshalStructured(t, spec)
	for _, name := range []string{"workflow", "files", "runs", "help"} {
		if !strings.Contains(listed, name) {
			t.Fatalf("spec list missing %q: %s", name, listed)
		}
	}
	var decoded struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal([]byte(listed), &decoded); err != nil {
		t.Fatal(err)
	}
	// The Code review tools are listed only for admins and Code reviewers.
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	allowed := []externalTool{}
	for _, tool := range catalog {
		if externalTokenAllows(owner, tool) {
			allowed = append(allowed, tool)
		}
	}
	want := len(externalListedTools(owner, allowed))

	if decoded.Count != want {
		t.Fatalf("spec count %d, want %d", decoded.Count, want)
	}

	// Spec accepts a single name or an array and returns JSON schemas.
	single := callRemoteTool(t, ctx, cli, externalMCPToolSpec, map[string]any{"names": "files"})
	requireRemoteSuccess(t, single, "get_api_spec single name")
	if got := marshalStructured(t, single); !strings.Contains(got, "inputSchema") || !strings.Contains(got, "workflow_id") {
		t.Fatalf("single-name spec missing schema: %s", got)
	}
	multi := callRemoteTool(t, ctx, cli, externalMCPToolSpec, map[string]any{"names": []any{"files", "workflow"}})
	requireRemoteSuccess(t, multi, "get_api_spec name array")
	if got := marshalStructured(t, multi); !strings.Contains(got, "files") || !strings.Contains(got, "workflow") {
		t.Fatalf("array spec missing entries: %s", got)
	}
	unknown := callRemoteTool(t, ctx, cli, externalMCPToolSpec, map[string]any{"names": "update_workflow_config"})
	requireRemoteError(t, unknown, "spec of unexposed tool", "unknown_tool")

	// Calls dispatch through the REST surface.
	workflows := callRemoteTool(t, ctx, cli, externalMCPToolCall, map[string]any{"name": "workflow", "arguments": map[string]any{"action": "list"}})
	requireRemoteSuccess(t, workflows, "call list_workflows")
	if got := marshalStructured(t, workflows); !strings.Contains(got, "invoices") {
		t.Fatalf("list_workflows result missing invoices workflow: %s", got)
	}
	process := callRemoteTool(t, ctx, cli, externalMCPToolCall, map[string]any{
		"name": "files", "arguments": map[string]any{"action": "read", "workflow_id": "invoices", "path": "docs/process.md"},
	})
	requireRemoteSuccess(t, process, "call read_file")
	if got := marshalStructured(t, process); !strings.Contains(got, "reviewed weekly") {
		t.Fatalf("read_file result missing expected content: %s", got)
	}
	// A workflow the caller cannot see surfaces as a tool error carrying the
	// REST error code, not a protocol failure.
	denied := callRemoteTool(t, ctx, cli, externalMCPToolCall, map[string]any{
		"name": "files", "arguments": map[string]any{"action": "read", "workflow_id": "secret", "path": "docs/process.md"},
	})
	requireRemoteError(t, denied, "read of invisible workflow", "workflow_not_found")

	bogus := callRemoteTool(t, ctx, cli, externalMCPToolCall, map[string]any{"name": "update_workflow_config"})
	requireRemoteError(t, bogus, "call of unexposed tool", "unknown_tool")
	nameless := callRemoteTool(t, ctx, cli, externalMCPToolCall, map[string]any{})
	requireRemoteError(t, nameless, "call without name", "invalid_arguments")
}

func TestExternalMCPRespectsTokenScopes(t *testing.T) {
	f := newExternalToolsFixture(t)
	claims := &UserClaims{UserID: "owner", Username: "owner", AccessToken: &accesstokens.Token{
		ID: "read-only-token", Scopes: []string{"workflows:read", "files:read"}, AllWorkflows: true,
	}}
	srv := serveExternalMCP(t, f.api, claims)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cli := dialExternalMCP(t, ctx, srv.URL+externalMCPPath)
	initResult := initializeExternalMCP(t, ctx, cli)
	if initResult.Instructions != (productpolicy.Selection{}).Text(externalMCPReadOnlyInstructions) {
		t.Fatalf("read-only connection got run instructions: %q", initResult.Instructions)
	}
	// Same three tools; the scope filter applies inside the spec and the calls.
	tools := listExternalMCPTools(t, ctx, cli)
	if len(tools) != 3 {
		t.Fatalf("read-only surface has %d tools, want 3", len(tools))
	}
	spec := callRemoteTool(t, ctx, cli, externalMCPToolSpec, map[string]any{})
	requireRemoteSuccess(t, spec, "read-only spec list")
	listed := marshalStructured(t, spec)
	for _, name := range []string{"workflow", "files", "help"} {
		if !strings.Contains(listed, name) {
			t.Fatalf("read-only spec missing %q", name)
		}
	}
	blocked := callRemoteTool(t, ctx, cli, externalMCPToolCall, map[string]any{"name": "run_full_workflow", "arguments": map[string]any{"workflow_id": "wf_alpha"}})
	requireRemoteError(t, blocked, "read-only run call", "insufficient_scope")

}

// A client keeps its tool menu until it starts a new session. The session ID
// is the connection's tool fingerprint, so after a deploy or role change that
// alters the tools, the old ID answers 404 and the client reconnects and
// re-reads the menu, whose get_api_spec description names the current tools.
func TestExternalMCPToolMenuNamesToolsAndExpiresWhenToolsChange(t *testing.T) {
	f := newExternalToolsFixture(t)
	srv := serveExternalMCP(t, f.api, &UserClaims{UserID: "owner", Username: "owner"})
	post := func(sessionID, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL+externalMCPPath, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if sessionID != "" {
			req.Header.Set("Mcp-Session-Id", sessionID)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}
	opened := post("", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`)
	session := opened.Header.Get("Mcp-Session-Id")
	if opened.StatusCode != 200 || !strings.HasPrefix(session, "aw1-") {
		t.Fatalf("initialize: status %d session %q", opened.StatusCode, session)
	}
	list := post(session, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	body, _ := io.ReadAll(list.Body)
	if list.StatusCode != 200 || !strings.Contains(string(body), "Tools available to this connection") || !strings.Contains(string(body), "settings") {
		t.Fatalf("tools/list: %d %s", list.StatusCode, body)
	}
	if stale := post("aw1-000000000000000000000000", `{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{}}`); stale.StatusCode != http.StatusNotFound {
		t.Fatalf("stale session answered %d, want 404", stale.StatusCode)
	}
}

// #4698: Changing a connection's role/product/scope that narrows or widens
// actions inside an existing merged tool (same top-level tool names) must
// change the session fingerprint so Validate returns 404 and forces reconnect.
func TestExternalMCPToolIndexFingerprintChangesWhenMergedActionsChange(t *testing.T) {
	readOnly := []externalTool{
		{Name: "dashboard", actionOrder: []string{"list", "link"}, actions: map[string]string{"list": "list_dashboards", "link": "get_dashboard_link"}},
		{Name: "workflow", actionOrder: []string{"list", "get"}, actions: map[string]string{"list": "list_workflows", "get": "get_workflow"}},
	}
	author := []externalTool{
		{Name: "dashboard", actionOrder: []string{"list", "link", "create", "publish"}, actions: map[string]string{"list": "list_dashboards", "link": "get_dashboard_link", "create": "create_dashboard", "publish": "publish_dashboard"}},
		{Name: "workflow", actionOrder: []string{"list", "get"}, actions: map[string]string{"list": "list_workflows", "get": "get_workflow"}},
	}
	dualMember := []externalTool{
		{Name: "dashboard", actionOrder: []string{"list", "link"}, actions: map[string]string{"list": "list_dashboards", "link": "get_dashboard_link"}},
		{Name: "workflow", actionOrder: []string{"list", "get"}, actions: map[string]string{"list": "list_workflows|list_crews", "get": "get_workflow"}},
	}
	_, fpRead := externalMCPToolIndex(readOnly)
	_, fpAuthor := externalMCPToolIndex(author)
	_, fpDual := externalMCPToolIndex(dualMember)
	if fpRead == fpAuthor {
		t.Fatalf("fingerprint unchanged when merged actions changed: %s", fpRead)
	}
	if fpRead == fpDual {
		t.Fatalf("fingerprint unchanged when merged action members changed: %s", fpRead)
	}
	if _, err := (externalMCPCatalogSession{fingerprint: fpRead}).Validate(fpAuthor); err == nil {
		t.Fatal("session with revoked merged actions was not invalidated")
	}
}

// search_tools finds listed tools by keyword, never returns fewer than ten per page, and pages with next_offset.
func TestExternalMCPSearchToolsFindsByKeywordAndPages(t *testing.T) {
	var listed []externalTool
	for i := 0; i < 12; i++ {
		listed = append(listed, externalTool{Name: fmt.Sprintf("dashboard_step_%02d", i), Description: "Dashboard helper"})
	}
	listed = append(listed, externalTool{Name: "vault_list", Description: "List vault groups"})
	decode := func(args map[string]any) map[string]any {
		t.Helper()
		result := externalMCPSearchTools(args, listed)
		if result.IsError {
			t.Fatalf("search failed: %v", result.Content)
		}
		var out map[string]any
		raw, _ := json.Marshal(result.StructuredContent)
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := decode(map[string]any{"query": "dashboard", "limit": float64(1)})
	if len(first["tools"].([]any)) != 10 || first["total"].(float64) != 12 || first["next_offset"].(float64) != 10 {
		t.Fatalf("a limit of 1 must return a page of 10 with a next page: %v", first)
	}
	if last := decode(map[string]any{"query": "dashboard", "offset": float64(10)}); len(last["tools"].([]any)) != 2 || last["next_offset"] != nil {
		t.Fatalf("last page: %v", last)
	}
	if one := decode(map[string]any{"query": "vault groups"}); one["total"].(float64) != 1 {
		t.Fatalf("every word must match: %v", one)
	}
	// Agents asked for 30 and lost a turn to an error (PLAT-825): a large page is capped at 20, not refused.
	if big := decode(map[string]any{"query": "dashboard", "limit": float64(30)}); len(big["tools"].([]any)) != 12 {
		t.Fatalf("a limit of 30 must return the whole 12-tool match: %v", big)
	}
}

// One log line per outside tool call: tool, outcome, error code and message,
// never the arguments (a refused secret write must not leave its value in the log).
func TestExternalMCPCallLogLineNamesToolAndOutcomeButNoArguments(t *testing.T) {
	args := map[string]any{"name": "settings", "arguments": map[string]any{"action": "update", "secrets": map[string]any{"set": map[string]any{"API_KEY": "s3cr3t-value-123"}}}}
	refused := mcp.NewToolResultError("forbidden: Only an owner can set or remove secret values.")
	line := externalMCPCallLogLine("call_tool", args, refused)
	for _, want := range []string{"[EXTERNAL_MCP]", "call=call_tool", "tool=settings", "action=update", "outcome=refused", "code=forbidden", "Only an owner can set or remove secret values."} {
		if !strings.Contains(line, want) {
			t.Fatalf("log line %q misses %q", line, want)
		}
	}
	if strings.Contains(line, "s3cr3t-value-123") || strings.Contains(line, "API_KEY") {
		t.Fatalf("log line carries argument values: %q", line)
	}
	if ok := externalMCPCallLogLine("call_tool", args, mcp.NewToolResultText("done")); !strings.Contains(ok, "outcome=ok") || strings.Contains(ok, "error=") {
		t.Fatalf("success line = %q", ok)
	}
	if spec := externalMCPCallLogLine("get_api_spec", map[string]any{}, mcp.NewToolResultText("x")); !strings.Contains(spec, "call=get_api_spec tool=get_api_spec") {
		t.Fatalf("spec line = %q", spec)
	}
	workspace := "work:00000000-0000-4000-8000-000000000001"
	agent := "00000000-0000-4000-8000-000000000002"
	selected := map[string]any{"name": "files", "arguments": map[string]any{"action": "read", "workspace_id": workspace, "agent_id": agent, "path": "PRIVATE_PATH_ONLY", "content": "PRIVATE_CONTENT_ONLY"}}
	line = externalMCPCallLogLine("call_tool", selected, mcp.NewToolResultError("not_found: File not found or private."))
	for _, wanted := range []string{`workspace_id="` + workspace + `"`, `agent_id="` + agent + `"`, "action=read", "outcome=refused"} {
		if !strings.Contains(line, wanted) {
			t.Fatalf("scoped refusal lost identity %q: %s", wanted, line)
		}
	}
	if strings.Contains(line, "PRIVATE_PATH_ONLY") || strings.Contains(line, "PRIVATE_CONTENT_ONLY") {
		t.Fatalf("scoped log contains file arguments: %s", line)
	}
}

// PLAT-856-570: a native workspace action is unusable by MCP unless its
// projected catalog member exists. Exercise discovery AND dispatch, retaining
// the underlying search visibility, owner-only sync and private Ask guards.
func TestExternalMCPWorkspaceCatalogReachesSearchSyncAndReplyInput(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	const key = "team:chat:root-owner"
	const session = "owner-main"
	f.write(t, externalCommandCrewSettings+"/product.json", `{"schema_version":1,"product":"work","id":"team","title":"Test Team","default_agent_key":"`+key+`"}`)
	record := ProductConversationRecord{ProfileID: crewProfileID, ConversationKey: key, WorkspacePath: externalCommandCrewRoot, SessionID: session, Title: "Owner agent"}
	if err := defaultProductConversationRegistryStore().writeDocument(t.Context(), productConversationRegistryPath("owner"), productConversationRegistryDocument{Entries: map[string]ProductConversationRecord{productConversationRegistryEntryKey(crewProfileID, key): record}}); err != nil {
		t.Fatal(err)
	}
	journal, err := storeevents.OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "events.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	store := storeevents.NewEventStore(100)
	t.Cleanup(store.Stop)
	store.SetDurableJournal(journal)
	f.api.eventStore = store
	for _, row := range []struct{ session, user, body string }{{session, "owner", "catalog needle visible"}, {"private-stranger", "stranger", "catalog needle private"}} {
		store.SetSessionOwner(row.session, row.user)
		if err := store.SetSessionPersistenceClass(row.session, storeevents.SessionPersistenceInteractiveChat); err != nil {
			t.Fatal(err)
		}
		store.AddEvent(row.session, storeevents.Event{ID: row.session + "-message", Type: "user_message", Timestamp: time.Now(), Data: agentevents.NewAgentEvent(agentevents.NewUserMessageEvent(1, row.body, "user"))})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	claims := &UserClaims{UserID: "owner", Username: "owner"}
	srv := serveExternalMCP(t, f.api, claims)
	cli := dialExternalMCP(t, ctx, srv.URL+externalMCPPath)
	initializeExternalMCP(t, ctx, cli)
	spec := callRemoteTool(t, ctx, cli, externalMCPToolSpec, map[string]any{"names": "workspace"})
	requireRemoteSuccess(t, spec, "workspace schema")
	var decoded struct {
		Schemas map[string]struct {
			InputSchema struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"inputSchema"`
		} `json:"schemas"`
	}
	if err := json.Unmarshal([]byte(marshalStructured(t, spec)), &decoded); err != nil {
		t.Fatal(err)
	}
	var actions struct {
		Enum []string `json:"enum"`
	}
	if err := json.Unmarshal(decoded.Schemas["workspace"].InputSchema.Properties["action"], &actions); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"search_messages", "sync", "reply_input"} {
		if !slices.Contains(actions.Enum, action) {
			t.Fatalf("native action missing from real MCP schema: %s", action)
		}
	}
	call := func(args map[string]any) *mcp.CallToolResult {
		t.Helper()
		args["workspace_id"] = "work:team"
		return callRemoteTool(t, ctx, cli, externalMCPToolCall, map[string]any{"name": "workspace", "arguments": args})
	}
	search := call(map[string]any{"action": "search_messages", "query": "needle"})
	requireRemoteSuccess(t, search, "workspace message search")
	if got := marshalStructured(t, search); !strings.Contains(got, "catalog needle visible") || strings.Contains(got, "catalog needle private") {
		t.Fatalf("MCP search lost admission: %s", got)
	}
	// PLAT-856-571: work:<id> is an MCP address, not a second storage ID.
	if err := crewroot.WriteSync("team", crewroot.SyncBinding{PairID: "fixture-pair", Side: "local", Editing: "local", PeerProjectID: "peer"}); err != nil {
		t.Fatal(err)
	}
	status := call(map[string]any{"action": "sync", "sync_action": "status"})
	requireRemoteSuccess(t, status, "owner sync status")
	if got := marshalStructured(t, status); !strings.Contains(got, `"project_id":"team"`) || !strings.Contains(got, `"pair_id":"fixture-pair"`) {
		t.Fatalf("sync did not reach its project: %s", got)
	}
	f.api.sessionBusy = map[string]bool{session: true}
	f.api.trackedWorkflowExecutions = map[string]*TrackedWorkflowExecution{"query": {ExecutionID: "query", SessionID: session, Source: trackedExecutionSourceConversationTurn, Status: trackedExecutionStatusRunning, StartedAt: time.Now()}}
	scope := &crewAskInputScope{User: "owner", Connection: "website", Workspace: "work:team", Chat: "root-owner", Session: session, Query: "query"}
	asking := context.WithValue(ctx, crewAskInputKey{}, scope)
	done := make(chan error, 1)
	go func() {
		_, err := f.api.waitForCodingAgentClarification(asking, session, "codex-cli", clarificationTestArgs())
		done <- err
	}()
	pending := pendingClarificationForTest(t, f.api, session)
	answers := []codingAgentQuestionAnswerInput{{ID: "scope", SelectedLabels: []string{"Gmail"}}, {ID: "purpose", SelectedLabels: []string{"Read"}}}
	args := map[string]any{"action": "reply_input", "chat_id": "root-owner", "query_id": "query", "request_id": pending.promptID, "answers": answers}
	reply := call(args)
	requireRemoteSuccess(t, reply, "own pending Ask answer")
	if got := marshalStructured(t, reply); !strings.Contains(got, `"status":"submitted"`) {
		t.Fatalf("answer did not settle: %s", got)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	requireRemoteError(t, call(args), "already answered Ask", "input_not_pending")
}

func TestExternalMCP2026CacheHints(t *testing.T) {
	f := newExternalToolsFixture(t)
	srv := serveExternalMCP(t, f.api, &UserClaims{UserID: "owner", Username: "owner"})

	modernReq, err := http.NewRequest(http.MethodPost, srv.URL+externalMCPPath, strings.NewReader(`{
		"jsonrpc":"2.0","id":1,"method":"tools/list",
		"params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	modernReq.Header.Set("Content-Type", "application/json")
	modernReq.Header.Set("Accept", "application/json, text/event-stream")
	modernReq.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	modernReq.Header.Set("Mcp-Method", "tools/list")
	modernResp, err := http.DefaultClient.Do(modernReq)
	if err != nil {
		t.Fatal(err)
	}
	defer modernResp.Body.Close()
	modernBody, _ := io.ReadAll(modernResp.Body)
	if modernResp.StatusCode != http.StatusOK {
		t.Fatalf("2026-07-28 tools/list status=%d body=%s", modernResp.StatusCode, modernBody)
	}
	var modern struct {
		Result struct {
			TTLMs      int64  `json:"ttlMs"`
			CacheScope string `json:"cacheScope"`
			ResultType string `json:"resultType"`
		} `json:"result"`
	}
	if err := json.Unmarshal(modernBody, &modern); err != nil {
		t.Fatalf("decode 2026-07-28 tools/list (%s): %v", modernBody, err)
	}
	if modern.Result.TTLMs != 60_000 || modern.Result.CacheScope != "private" || modern.Result.ResultType != "complete" {
		t.Fatalf("unexpected 2026-07-28 cache hints: %+v (body=%s)", modern.Result, modernBody)
	}

	// Legacy clients remain free of 2026-07-28 cache fields.
	legacyReq, err := http.NewRequest(http.MethodPost, srv.URL+externalMCPPath, strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	legacyReq.Header.Set("Content-Type", "application/json")
	legacyReq.Header.Set("Accept", "application/json, text/event-stream")
	legacyResp, err := http.DefaultClient.Do(legacyReq)
	if err != nil {
		t.Fatal(err)
	}
	defer legacyResp.Body.Close()
	legacyBody, _ := io.ReadAll(legacyResp.Body)
	if legacyResp.StatusCode != http.StatusOK {
		t.Fatalf("legacy tools/list status=%d body=%s", legacyResp.StatusCode, legacyBody)
	}
	if strings.Contains(string(legacyBody), `"ttlMs"`) || strings.Contains(string(legacyBody), `"cacheScope"`) {
		t.Fatalf("legacy tools/list leaked 2026 cache fields: %s", legacyBody)
	}
}
