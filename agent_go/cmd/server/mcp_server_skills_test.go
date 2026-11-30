package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
	loggerv2 "github.com/manishiitg/mcpagent/logger/v2"
	"github.com/manishiitg/mcpagent/mcpclient"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestNativeSkillPickerIncludesMCPSkillsAndPreparesDirective(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)
	workspace := externalCommandCrewRoot

	sessionID := "mcp-picker-session"
	registry := mcpclient.GetSessionRegistry()
	defer registry.CloseSession(sessionID)

	registry.SetSessionSkills(sessionID, "vault_c-1__scope_deadbeef", "linear", []mcpclient.SkillEntry{
		{
			URI:         "skill://triage/SKILL.md",
			Name:        "triage",
			Description: "Triage incoming bugs.",
		},
	})

	// Register session in conversation registry so loadRuntimeSkillInventory admits it.
	convRegRaw, _ := json.Marshal(map[string]any{
		"version": 1,
		"entries": map[string]any{
			"work:" + sessionID: map[string]any{
				"profile_id":     "work",
				"session_id":     sessionID,
				"workspace_path": workspace,
				"provider":       "openai",
			},
		},
	})
	f.write(t, productConversationRegistryPath("owner"), string(convRegRaw))

	makeReq := func(user string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/skills/invocation?workspace_path="+url.QueryEscape(workspace)+"&session_id="+sessionID, nil)
		return r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
	}

	w := httptest.NewRecorder()
	f.api.ownNativeSkillRoute(false, f.api.nativeSkillCatalogHandler)(w, makeReq("owner"))
	if w.Code != http.StatusOK {
		t.Fatalf("invocation catalog status = %d body = %s", w.Code, w.Body.String())
	}
	var catalog nativeSkillCatalog
	if err := json.Unmarshal(w.Body.Bytes(), &catalog); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	if !catalog.Prepared || !catalog.Supported {
		t.Fatalf("expected catalog Prepared=true Supported=true for MCP skills, got %+v", catalog)
	}
	var mcpChoice *nativeSkillChoice
	for i := range catalog.Skills {
		if catalog.Skills[i].Name == "linear:triage" {
			mcpChoice = &catalog.Skills[i]
			break
		}
	}
	if mcpChoice == nil {
		t.Fatalf("expected linear:triage in picker catalog, got %+v", catalog.Skills)
	}
	if !strings.HasPrefix(mcpChoice.ID, "mcp:") || mcpChoice.Source != "MCP server: linear" {
		t.Fatalf("unexpected MCP choice metadata: %+v", *mcpChoice)
	}

	// Selecting the MCP skill prepares a read_skill directive without setting a filesystem NativeSkill.
	req := QueryRequest{Query: "Look at issue 42", SelectedFolder: workspace, RequestedSkillID: mcpChoice.ID}
	nextReq, err := f.api.prepareRequestedSkill(makeReq("owner"), &req, sessionID, "openai")
	if err != nil {
		t.Fatalf("prepareRequestedSkill(mcp) failed: %v", err)
	}
	if req.requestedSkillName != "linear:triage" {
		t.Fatalf("requestedSkillName = %q, want linear:triage", req.requestedSkillName)
	}
	if !strings.Contains(req.Query, `read_skill(skills=[{"name":"linear:triage"}])`) || !strings.Contains(req.Query, "Look at issue 42") {
		t.Fatalf("unexpected prepared query: %q", req.Query)
	}
	if _, hasNative := llmtypes.NativeSkillForSession(nextReq.Context(), sessionID); hasNative {
		t.Fatal("MCP skill unexpectedly attached a local filesystem NativeSkill")
	}

	// Even when a local skill shares the short name, MCP skill stays namespaced.
	snap := runtimeSkillsResponse{
		RuntimeInventory: &skills.RuntimeInventory{},
		SessionID:        sessionID,
		Provider:         "openai",
		Prepared:         false,
	}
	choices := currentNativeSkillChoices(snap, "openai")
	if len(choices.Skills) != 1 || choices.Skills[0].Name != "linear:triage" {
		t.Fatalf("unexpected choices from unprepared snapshot: %+v", choices.Skills)
	}
}

func TestExternalMCPExposesAuthorizedProjectSkillsSEP2640(t *testing.T) {
	skillMD := "---\nname: release-guide\ndescription: How to ship releases cleanly.\n---\n# Release Guide\nRun checks first."
	refMD := "# Release Checklist\n- Verify tests\n- Tag release"
	workspace := externalCommandCrewRoot

	f, _ := newExternalCrewCommandFixture(t, func(router *gin.Engine) {
		router.POST("/api/skills/workspace/list", func(c *gin.Context) {
			var body struct {
				WorkspacePath string `json:"workspace_path"`
			}
			_ = c.ShouldBindJSON(&body)
			docs := []map[string]any{}
			if strings.TrimSuffix(body.WorkspacePath, "/") == workspace {
				docs = append(docs, map[string]any{
					"folder_name": "release-guide",
					"file_path":   workspace + "/skills/release-guide/SKILL.md",
					"document":    skillMD,
				})
			}
			c.JSON(http.StatusOK, map[string]any{"documents": docs, "usage": map[string][]string{}})
		})
		router.POST("/api/skills/workspace/files", func(c *gin.Context) {
			var body struct {
				WorkspacePath string `json:"workspace_path"`
				Name          string `json:"name"`
			}
			_ = c.ShouldBindJSON(&body)
			files := []llmtypes.SkillFile{}
			if strings.TrimSuffix(body.WorkspacePath, "/") == workspace && body.Name == "release-guide" {
				files = append(files, llmtypes.SkillFile{
					RelPath: "references/checklist.md",
					Content: []byte(refMD),
				})
			}
			c.JSON(http.StatusOK, map[string]any{"files": files})
		})
	})
	f.write(t, workspace+"/skills/release-guide/SKILL.md", skillMD)
	f.write(t, workspace+"/skills/release-guide/references/checklist.md", refMD)

	ownerClaims := &UserClaims{
		UserID:   "owner",
		Username: "owner",
		AccessToken: &accesstokens.Token{
			Scopes:   []string{"crews:read"},
			AllCrews: true,
		},
	}
	srv := serveExternalMCP(t, f.api, ownerClaims)

	c := mcpclient.New(mcpclient.MCPServerConfig{
		Protocol:    mcpclient.ProtocolHTTP,
		URL:         srv.URL,
		Description: "agentworks",
	}, loggerv2.NewNoop())
	ctx := context.Background()
	if err := c.Connect(ctx); err != nil {
		t.Fatalf("Connect to external MCP failed: %v", err)
	}
	defer c.Close()

	if !c.HasSkillsCapability() {
		t.Fatal("expected external MCP server to advertise io.modelcontextprotocol/skills")
	}
	discovered, err := c.DiscoverSkills(ctx)
	if err != nil {
		t.Fatalf("DiscoverSkills failed: %v", err)
	}
	var found *mcpclient.SkillEntry
	for i := range discovered {
		if discovered[i].Name == "release-guide" {
			found = &discovered[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected release-guide in discovered external skills, got: %+v", discovered)
	}
	if len(found.Resources) < 2 {
		t.Fatalf("expected SKILL.md and checklist.md manifests with digests, got: %+v", found.Resources)
	}

	loaded, err := mcpclient.LoadSkillFile(ctx, c, "agentworks", *found, "")
	if err != nil {
		t.Fatalf("LoadSkillFile(SKILL.md) failed: %v", err)
	}
	if !loaded.VerifiedSHA256 || !strings.Contains(loaded.Content, "Run checks first.") {
		t.Fatalf("unexpected external SKILL.md load: verified=%v content=%q", loaded.VerifiedSHA256, loaded.Content)
	}
	refLoaded, err := mcpclient.LoadSkillFile(ctx, c, "agentworks", *found, "references/checklist.md")
	if err != nil {
		t.Fatalf("LoadSkillFile(references/checklist.md) failed: %v", err)
	}
	if !refLoaded.VerifiedSHA256 || refLoaded.Content != refMD {
		t.Fatalf("unexpected external supporting file load: verified=%v content=%q", refLoaded.VerifiedSHA256, refLoaded.Content)
	}

	// Unauthorized callers (different user, FileGuard token, or token without crews:read) get 0 skills and cannot read.
	for name, deniedClaims := range map[string]*UserClaims{
		"other_user": {UserID: "stranger", Username: "stranger", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}, AllCrews: true}},
		"file_guard": {UserID: "owner", Username: "owner", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}, AllCrews: true, FileGuard: &wf.FolderGuard{ReadPaths: []string{"notes"}}}},
		"no_scope":   {UserID: "owner", Username: "owner", AccessToken: &accesstokens.Token{Scopes: []string{"workflows:read"}, AllCrews: true}},
	} {
		t.Run(name, func(t *testing.T) {
			deniedSrv := serveExternalMCP(t, f.api, deniedClaims)
			dc := mcpclient.New(mcpclient.MCPServerConfig{Protocol: mcpclient.ProtocolHTTP, URL: deniedSrv.URL, Description: "denied"}, loggerv2.NewNoop())
			if err := dc.Connect(ctx); err != nil {
				t.Fatalf("Connect denied client failed: %v", err)
			}
			defer dc.Close()
			got, err := dc.DiscoverSkills(ctx)
			if err != nil {
				t.Fatalf("DiscoverSkills denied failed: %v", err)
			}
			if len(got) != 0 {
				t.Fatalf("%s saw %d skills, want 0: %+v", name, len(got), got)
			}
			if _, _, _, readErr := dc.ReadSkillResource(ctx, found.URI); readErr == nil {
				t.Fatalf("%s unexpectedly read unauthorized skill URI %s", name, found.URI)
			}
		})
	}
}
