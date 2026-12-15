package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/workproduct"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/commands"
	workspacehandlers "github.com/manishiitg/coding-agent-loop/workspace/handlers"
	"github.com/spf13/viper"
)

const externalCommandCrewRoot = "Crew/test-team"
const externalCommandCrewState = "_system/crew-data/team"

// A Crew's records live in its .agentworks/settings (PLAT-746-924); chats stay in its private state.
const externalCommandCrewAutomation = externalCommandCrewRoot + "/.agentworks"
const externalCommandCrewSettings = externalCommandCrewAutomation + "/settings"

// writeLocalCrewSettings writes a laptop Crew's record into <project>/.agentworks/settings.
func writeLocalCrewSettings(t *testing.T, project, name, content string) {
	t.Helper()
	dir := filepath.Join(project, ".agentworks", "settings")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Drive the MCP transport and the actual workspace file handlers against disk.
// This catches a tool that reports success but writes outside the app's project.
func newExternalCrewCommandFixture(t *testing.T, configure ...func(*gin.Engine)) (*externalToolsFixture, string) {
	t.Helper()
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_PROJECT_SHARING", "on")
	t.Setenv("AGENTWORKS_PRODUCTS_AVAILABLE_TO_ALL", "")
	t.Setenv("WORKSPACE_API_TOKEN", "crew-command-test-token")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","role":"member","products":["work"]},{"id":"other","role":"member","products":["work"]}]}`)
	owners := withProjectOwnerRegistry(t)
	if err := owners.Register(projectOwnerRecord{Product: "work", Folder: "test-team", ProjectID: "team", OwnerID: "owner", Shared: true}); err != nil {
		t.Fatal(err)
	}
	f := &externalToolsFixture{docs: t.TempDir()}
	// Crew roots resolve their physical paths. On macOS t.TempDir may use
	// /var (a symlink to /private/var); use the same root in workspace handlers
	// so permission checks exercise accounts, not a fixture path mismatch.
	var err error
	f.docs, err = filepath.EvalSymlinks(f.docs)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WORKSPACE_DOCS_PATH", f.docs)
	oldDocs := viper.Get("docs-dir")
	viper.Set("docs-dir", f.docs)
	t.Cleanup(func() { viper.Set("docs-dir", oldDocs) })
	if err := os.MkdirAll(filepath.Join(f.docs, externalCommandCrewRoot), 0700); err != nil {
		t.Fatal(err)
	}
	// PLAT-856-383: the real server keeps registered Crew records private.
	f.write(t, externalCommandCrewSettings+"/product.json", `{"schema_version":1,"product":"work","id":"team","title":"Test Team","session_id":"sess-team"}`)
	f.write(t, externalCommandCrewSettings+"/workflow.json", `{"id":"team","label":"Test Team","created_by":"owner"}`)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		if c.GetHeader("X-Workspace-Token") != "crew-command-test-token" {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Next()
	})
	router.GET("/api/documents", workspacehandlers.ListDocuments)
	router.GET("/api/documents/*filepath", workspacehandlers.HandleDocumentRequest)
	router.PUT("/api/documents/*filepath", workspacehandlers.UpdateDocument)
	router.POST("/api/documents/*filepath", workspacehandlers.HandleDocumentRequest)
	router.POST("/api/folders", workspacehandlers.CreateFolder)
	router.DELETE("/api/folders/*folderpath", workspacehandlers.DeleteFolder)
	router.POST("/api/shared-file-write", workspacehandlers.SharedFileWrite)
	router.POST("/api/shared-file-upload", workspacehandlers.SharedFileUpload)
	router.POST("/api/shared-file-lifecycle", workspacehandlers.SharedFileLifecycle)
	router.POST("/api/shared-assets", workspacehandlers.SharedAssets)
	router.POST("/api/dashboards", workspacehandlers.DashboardOperation)
	router.POST("/api/db/initialize", workspacehandlers.InitializeWorkflowDB)
	router.POST("/api/execute", workspacehandlers.ExecuteShellCommand)
	for _, addRoutes := range configure {
		addRoutes(router)
	}
	ws := httptest.NewServer(router)
	t.Cleanup(ws.Close)
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	registry := agentprofiles.NewRegistry()
	profile := workproduct.BuiltinAgentProfile()
	profile.Product = "work" // Match the product binding applied at server startup.
	if err := registry.RegisterProfile(profile); err != nil {
		t.Fatal(err)
	}
	if err := workproduct.RegisterAgentProfileRuntime(registry, ws.URL); err != nil {
		t.Fatal(err)
	}
	f.api = &StreamingAPI{agentProfiles: registry}
	return f, ws.URL
}

func TestExternalCrewCommandsOverMCP(t *testing.T) {
	f, workspaceURL := newExternalCrewCommandFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	srv := serveExternalMCP(t, f.api, crewWriter("owner"))
	cli := dialExternalMCP(t, ctx, srv.URL+externalMCPPath)
	initializeExternalMCP(t, ctx, cli)
	call := func(args map[string]any) string {
		t.Helper()
		args["crew_id"] = "team"
		args["action"] = "commands_" + args["action"].(string)
		result := callRemoteTool(t, ctx, cli, "call_tool", map[string]any{"name": "skills", "arguments": args})
		requireRemoteSuccess(t, result, externalCrewCommandsTool)
		return marshalStructured(t, result)
	}
	// Listing never writes: a Crew without the default stays without it.
	if listed := call(map[string]any{"action": "list"}); strings.Contains(listed, commands.DefaultCardCommandName) {
		t.Fatalf("list added the default command: %s", listed)
	}
	if _, err := os.Stat(filepath.Join(f.docs, externalCommandCrewRoot, "commands")); !os.IsNotExist(err) {
		t.Fatalf("listing wrote files: %v", err)
	}
	// A stock command from an older project stays on disk, not in the menu.
	legacyPath := externalCommandCrewRoot + "/commands/custom/" + commands.DefaultCardCommandName + "/COMMAND.md"
	legacy := "---\nname: simplify-this-change\ndescription: \"Simplify this change\"\nicon: \"sparkles\"\nmodes: [multi-agent]\nshow_on_card: true\n---\n\n" + commands.DefaultCardCommandMessage + "\n\n{{context}}\n"
	f.write(t, legacyPath, legacy)
	call(map[string]any{"action": "create", "name": "review", "description": "Review work", "prompt": "Review this work.", "icon": "zap"})
	commandPath := externalCommandCrewRoot + "/commands/custom/review/COMMAND.md"
	if saved := f.read(t, commandPath); !strings.Contains(saved, "{{context}}") || !strings.Contains(saved, "Review this work.") {
		t.Fatalf("command did not use shared validation/storage: %s", saved)
	}
	if listed := call(map[string]any{"action": "list"}); !strings.Contains(listed, "review") {
		t.Fatalf("MCP cannot discover the saved command: %s", listed)
	}
	// The app slash menu reads the exact command created by MCP.
	w := httptest.NewRecorder()
	listCommandsHandler(workspaceURL)(w, adminRequest(http.MethodGet, "/commands?workspace_path="+externalCommandCrewRoot, "", crewWriter("owner"), nil))
	var menu commands.ListCommandsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &menu); err != nil || w.Code != 200 || menu.Total != 1 || len(menu.Commands) != 1 {
		t.Fatalf("app slash menu = %d %s (%v)", w.Code, w.Body.String(), err)
	}
	if c := menu.Commands[0]; c.Frontmatter.Name != "review" || c.Frontmatter.ShowOnCard || f.read(t, legacyPath) != legacy {
		t.Fatal("listing should omit the starter without rewriting files or enabling other buttons")
	}
	f.write(t, legacyPath, strings.Replace(legacy, commands.DefaultCardCommandMessage, "My custom review.", 1))
	if listed := call(map[string]any{"action": "list"}); !strings.Contains(listed, commands.DefaultCardCommandName) {
		t.Fatal("customized starter was hidden")
	}
	call(map[string]any{"action": "update", "name": "review", "show_on_card": true})
	if saved := f.read(t, commandPath); !strings.Contains(saved, "show_on_card: true") || !strings.Contains(saved, "Review this work.") {
		t.Fatalf("show_on_card not stored: %s", saved)
	}
	// Deleting the default sticks: it is not re-seeded on the next read.
	call(map[string]any{"action": "delete", "name": commands.DefaultCardCommandName})
	if listed := call(map[string]any{"action": "list"}); strings.Contains(listed, commands.DefaultCardCommandName) {
		t.Fatalf("deleted default command came back: %s", listed)
	}
	call(map[string]any{"action": "update", "name": "review", "prompt": "Review changes."})
	if saved := f.read(t, commandPath); !strings.Contains(saved, "Review changes.") || !strings.Contains(saved, `icon: "zap"`) || !strings.Contains(saved, `description: "Review work"`) {
		t.Fatalf("command update was not stored: %s", saved)
	}
	// Product commands are not editable through this custom-only directory.
	productCommand := f.read(t, externalCommandCrewSettings+"/product.json")
	call(map[string]any{"action": "delete", "name": "review"})
	if _, err := os.Stat(filepath.Join(f.docs, commandPath)); !os.IsNotExist(err) {
		t.Fatalf("deleted command still exists: %v", err)
	}
	if f.read(t, externalCommandCrewSettings+"/product.json") != productCommand {
		t.Fatal("custom command operation changed the product manifest")
	}
}

func TestExternalCrewMemorySkillsAndCommandsFollowRoles(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "other")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	srv := serveExternalMCP(t, f.api, crewWriter("owner"))
	cli := dialExternalMCP(t, ctx, srv.URL+externalMCPPath)
	initializeExternalMCP(t, ctx, cli)
	for path, content := range map[string]string{
		"MEMORY.md":              "Remember the agreed process.\n",
		"skills/review/SKILL.md": "---\nname: review\ndescription: Review work\n---\nReview the work.\n",
	} {
		result := callRemoteTool(t, ctx, cli, "call_tool", map[string]any{"name": "files", "arguments": map[string]any{
			"action": "write", "crew_id": "team", "path": path, "content": content, "request_id": path,
		}})
		requireRemoteSuccess(t, result, "write "+path)
		want := content
		if strings.HasSuffix(path, "SKILL.md") {
			// A new skill is saved as not user-invocable until someone asks for a command.
			want = "---\nuser-invocable: false\n" + strings.TrimPrefix(content, "---\n")
		}
		if got := f.read(t, externalCommandCrewRoot+"/"+path); got != want {
			t.Fatalf("%s = %q, want %q", path, got, want)
		}
	}
	// Token consent never grants ownership or overrides a live account role.
	call := func(claims *UserClaims, name string, args map[string]any, want int) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"name": name, "arguments": args})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		f.api.handleExternalCall(w, adminRequest(http.MethodPost, "/api/external/call", string(body), claims, nil))
		externalTestBody(t, w, want)
	}
	readOnlyToken := crewWriter("owner")
	readOnlyToken.AccessToken.Scopes = []string{"crews:read"}
	boundedToken := crewWriter("owner")
	boundedToken.AccessToken = &accesstokens.Token{Scopes: []string{"crews:read", "crews:write"}, CrewIDs: []string{"another-team"}}
	for _, denied := range []struct {
		claims     *UserClaims
		fileStatus int
	}{{crewWriter("other"), 403}, {readOnlyToken, 403}, {boundedToken, 404}} {
		for _, path := range []string{"MEMORY.md", "skills/review/SKILL.md"} {
			call(denied.claims, "files", map[string]any{"action": "write", "crew_id": "team", "path": path, "content": "Denied"}, denied.fileStatus)
		}
		call(denied.claims, "skills", map[string]any{"crew_id": "team", "action": "commands_create", "name": "denied", "description": "Denied", "prompt": "Denied"}, 403)
	}
	call(crewWriter("other"), "skills", map[string]any{"crew_id": "team", "action": "commands_list"}, 200)
	call(readOnlyToken, "skills", map[string]any{"crew_id": "team", "action": "commands_list"}, 200)
	call(boundedToken, "skills", map[string]any{"crew_id": "team", "action": "commands_list"}, 403)
	call(crewWriter("other"), "files", map[string]any{"action": "write", "crew_id": "team", "path": "shared/other/input.md", "content": "Input"}, 200)
	for _, role := range []string{"disabled", "no-product"} {
		record := `{"id":"owner","role":"member","products":["work"],"disabled":true}`
		if role == "no-product" {
			record = `{"id":"owner","role":"member","products":["code"]}`
		}
		withMemoryUserDirectory(t, `{"users":[`+record+`]}`)
		for _, path := range []string{"MEMORY.md", "skills/review/SKILL.md"} {
			call(crewWriter("owner"), "files", map[string]any{"action": "write", "crew_id": "team", "path": path, "content": "Denied"}, 403)
		}
		call(crewWriter("owner"), "skills", map[string]any{"crew_id": "team", "action": "commands_create", "name": "denied", "description": "Denied", "prompt": "Denied"}, 403)
	}
	if got := f.read(t, externalCommandCrewRoot+"/MEMORY.md"); got != "Remember the agreed process.\n" {
		t.Fatalf("a denied write changed memory: %s", got)
	}
	if _, err := os.Stat(filepath.Join(f.docs, externalCommandCrewRoot, "commands/custom/denied/COMMAND.md")); !os.IsNotExist(err) {
		t.Fatalf("a denied write created a command: %v", err)
	}
}
