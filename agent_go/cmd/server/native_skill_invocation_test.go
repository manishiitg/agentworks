package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	mcpagent "github.com/manishiitg/mcpagent/agent"
	"github.com/manishiitg/mcpagent/executor"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// PLAT-746-1008: the actual HTTP inventory and dispatch resolver share the
// current owned runtime, not a browser path, an old session or imported names.
func TestExplicitNativeSkillUsesCurrentOwnedRuntimeAtDispatch(t *testing.T) {
	for _, local := range []bool{false, true} {
		name := "server"
		if local {
			name = "local-private-artifacts"
		}
		t.Run(name, func(t *testing.T) {
			state := t.TempDir()
			t.Setenv("AGENTWORKS_STATE_ROOT", state)
			f, _ := newExternalCrewCommandFixture(t)
			workspace := externalCommandCrewRoot
			if local {
				t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
				t.Setenv("MULTI_USER_MODE", "")
				project := t.TempDir()
				recognitionWrite(t, filepath.Join(project, ".agentworks/settings/product.json"), `{"id":"local","product":"work"}`)
				if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "local", ProjectID: "local", OwnerID: "owner", LocalRoot: project}); err != nil {
					t.Fatal(err)
				}
				workspace = "Crew/local"
			}
			var currentRecord map[string]any
			var currentHistoryFile, currentSkillRoot string
			registry := map[string]any{}
			for _, sid := range []string{"current", "another"} {
				registry["work:"+sid] = map[string]any{"profile_id": "work", "session_id": sid, "workspace_path": workspace, "provider": "codex-cli"}
				dir, err := crewCLIWorkingDir(workspace, "owner", sid, "codex-cli", false)
				if err != nil {
					t.Fatal(err)
				}
				artifact, err := crewPrivateRuntimeDir(workspace, "owner", sid, "codex-cli", false)
				if err != nil {
					t.Fatal(err)
				}
				skillRoot := dir
				if artifact != "" {
					skillRoot = artifact
				}
				recognitionWrite(t, filepath.Join(skillRoot, ".agents/skills/review/SKILL.md"), "---\nname: review\ndescription: Review changes\n---\nRead the diff.")
				recognitionWrite(t, filepath.Join(skillRoot, ".agents/skills/internal/SKILL.md"), "---\nname: internal\ndescription: Internal\nuser-invocable: false\n---\nNot explicit.")
				// Session guidance can be read by the agent, even when its author
				// did not set user-invocable. It never gets a slash selector.
				guideDir := filepath.Join(skillRoot, ".agents/skills/session-guide")
				recognitionWrite(t, filepath.Join(guideDir, "SKILL.md"), "---\nname: session-guide\ndescription: Guide\n---\nAgent instructions.")
				recognitionWrite(t, filepath.Join(guideDir, ".agentworks-managed"), "managed")
				runtime := ChatHistoryAgentRuntime{Provider: "codex-cli", WorkshopMode: "builder", WorkspacePath: workspace, AgentSessionHandle: &mcpagent.AgentSessionHandle{Provider: llmtypes.CodingProviderSessionHandle{Provider: "codex-cli", Transport: "app-server", WorkingDir: dir, RuntimeDir: artifact, NativeSessionID: sid}}}
				record := map[string]any{"session_id": sid, "user_id": "owner", "runtime": runtime}
				body, _ := json.Marshal(record)
				file, ok := workProjectChatHistoryConversationPath("owner", workspace, sid, time.Now())
				if !ok {
					t.Fatal("fixture has no own history path")
				}
				// Use the real writer so Crew private-history routing matches production;
				// joining the logical path to docs would bypass that storage mapping.
				writer := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})
				if err := writeFileToWorkspace(writer, file, string(body)); err != nil {
					t.Fatal(err)
				}
				if sid == "current" {
					currentSkillRoot = skillRoot
					currentRecord = record
					currentHistoryFile = file
				}
				saved, _, err := ReadChatHistoryRuntimeForSession("owner", sid, workspace)
				if err != nil || saved == nil || saved.AgentSessionHandle == nil {
					t.Fatalf("runtime fixture not stored at actual history boundary: %v %+v", err, saved)
				}
			}
			raw, _ := json.Marshal(map[string]any{"version": 1, "entries": registry})
			f.write(t, productConversationRegistryPath("owner"), string(raw))
			request := func(user, sid string) *http.Request {
				r := httptest.NewRequest("GET", "/api/skills/invocation?workspace_path="+url.QueryEscape(workspace)+"&session_id="+sid, nil)
				return r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
			}
			w := httptest.NewRecorder()
			f.api.ownNativeSkillRoute(false, f.api.nativeSkillCatalogHandler)(w, request("owner", "current"))
			var catalog nativeSkillCatalog
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &catalog) != nil || !catalog.Supported || len(catalog.Skills) != 1 || catalog.Skills[0].Name != "review" {
				t.Fatalf("usable inventory %d %s", w.Code, w.Body.String())
			}
			if strings.Contains(w.Body.String(), state) || strings.Contains(w.Body.String(), "SKILL.md") {
				t.Fatal("inventory exposed host path")
			}
			// Exercise the registered tool after the bridge consumes session_id.
			reg := crewCapabilityRegistrar{}
			if err := f.api.registerNativeSkillTools(reg, nil, "work", workspace+"/skills"); err != nil {
				t.Fatal(err)
			}
			tool := reg["list_invocable_skills"]
			if _, ok := tool.schema["properties"].(map[string]any)["session_id"]; ok {
				t.Fatal("reserved routing argument exposed")
			}
			required, _ := json.Marshal(tool.schema["required"])
			if string(required) != `["provider"]` {
				t.Fatalf("unexpected requirements %s", required)
			}
			ownerCtx := request("owner", "current").Context()
			args := map[string]any{"provider": "codex-cli"}
			for _, spoof := range []bool{false, true} {
				if spoof {
					args["session_id"] = "another"
				}
				result, err := tool.execute(executor.WithSessionID(ownerCtx, "current"), args)
				var inventory nativeSkillCatalog
				if err != nil || json.Unmarshal([]byte(result), &inventory) != nil || len(inventory.Skills) != 1 || inventory.Skills[0].ID != catalog.Skills[0].ID {
					t.Fatalf("tool inventory mismatch: %v %s", err, result)
				}
			}
			if _, err := tool.execute(ownerCtx, args); err == nil {
				t.Fatal("accepted unbound session")
			}
			id := catalog.Skills[0].ID
			req := QueryRequest{Query: "Inspect changes", SelectedFolder: workspace, RequestedSkillID: id}
			r, err := f.api.prepareRequestedSkill(request("owner", "current"), &req, "current", "codex-cli")
			selected, ok := llmtypes.NativeSkillForSession(r.Context(), "current")
			if err != nil || !ok || selected.Name != "review" || !filepath.IsAbs(selected.Path) {
				t.Fatalf("native dispatch: %v %+v", err, selected)
			}
			for _, tc := range []struct{ user, sid, provider string }{{"other", "current", "codex-cli"}, {"owner", "another", "codex-cli"}, {"owner", "old", "codex-cli"}, {"owner", "current", "claude-code"}} {
				copy := req
				if _, err := f.api.prepareRequestedSkill(request(tc.user, tc.sid), &copy, tc.sid, tc.provider); err == nil {
					t.Fatalf("stale/foreign selection accepted: %+v", tc)
				}
			}
			// Turning an existing action into a managed attachment also retires
			// its old ID at dispatch. The guide itself must still be readable.
			managedPath := filepath.Join(filepath.Dir(selected.Path), ".agentworks-managed")
			recognitionWrite(t, managedPath, "managed")
			if _, err := f.api.prepareRequestedSkill(request("owner", "current"), &req, "current", "codex-cli"); err == nil {
				t.Fatal("managed guide accepted a stale native action ID")
			}
			inv, err := skills.ReadRuntimeInventory(currentSkillRoot)
			if err != nil {
				t.Fatal(err)
			}
			readable := false
			for _, item := range inv.Skills {
				if item.FolderName == "session-guide" && item.Content == "Agent instructions." {
					readable = true
				}
			}
			if !readable {
				t.Fatal("internal guide missing from agent inventory")
			}
			if err := os.Remove(managedPath); err != nil {
				t.Fatal(err)
			}
			// Revocation in the real prepared file must be observed again at dispatch.
			recognitionWrite(t, selected.Path, "---\nname: review\ndescription: Review changes\nuser-invocable: false\n---\nNo longer explicit.")
			if _, err := f.api.prepareRequestedSkill(request("owner", "current"), &req, "current", "codex-cli"); err == nil {
				t.Fatal("dispatch trusted the earlier list")
			}
			w = httptest.NewRecorder()
			f.api.ownNativeSkillRoute(false, f.api.nativeSkillCatalogHandler)(w, request("other", "current"))
			if w.Code != 403 {
				t.Fatalf("foreign inventory: %d %s", w.Code, w.Body.String())
			}
			if local {
				stored := currentRecord["runtime"].(ChatHistoryAgentRuntime)
				stored.AgentSessionHandle.Provider.RuntimeDir = t.TempDir()
				currentRecord["runtime"] = stored
				body, _ := json.Marshal(currentRecord)
				if err := writeFileToWorkspace(request("owner", "current").Context(), currentHistoryFile, string(body)); err != nil {
					t.Fatal(err)
				}
				w = httptest.NewRecorder()
				f.api.ownNativeSkillRoute(false, f.api.nativeSkillCatalogHandler)(w, request("owner", "current"))
				if w.Code != 409 {
					t.Fatalf("foreign private artifact root admitted: %d %s", w.Code, w.Body.String())
				}
			}

		})
	}
}

// One selected skill never leaks into another row or an automatic continuation.
func TestExplicitSkillQueueIdentityAndContinuation(t *testing.T) {
	api := &StreamingAPI{}
	req := QueryRequest{Query: "Review", RequestedSkillID: "exact-selection", requestedSkillName: "review"}
	if api.queuedBatchEligible(queuedConversationTurn{Request: req}) {
		t.Fatal("explicit selection may be combined")
	}
	if next := restartContinueRequest(context.Background(), req); next.RequestedSkillID != "" || next.requestedSkillName != "" {
		t.Fatal("restart repeated skill")
	}
	other := req
	other.RequestedSkillID = "other-selection"
	if pendingAttachmentSubmissionQuery(req) == pendingAttachmentSubmissionQuery(other) {
		t.Fatal("submission identity lost explicit skill")
	}
	raw, _ := json.Marshal(sanitizedQueuedConversationRequest(context.Background(), req))
	if !strings.Contains(string(raw), `"requested_skill_id":"exact-selection"`) || strings.Contains(string(raw), `requestedSkillName`) {
		t.Fatal("queue lost selector or persisted a resolved capability")
	}
}

// A personal Crew runs directly in its registered project, not the app's
// isolated runtime cache. Reading it must not substitute a linked-cache path.
func TestRuntimeSkillLookupUsesRegisteredLocalCrewRoot(t *testing.T) {
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "")
	docs, state, project := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docs)
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	recognitionWrite(t, filepath.Join(project, ".agentworks/settings/product.json"), `{"id":"local","product":"work"}`)
	registry := withProjectOwnerRegistry(t)
	if err := registry.Register(projectOwnerRecord{Product: "work", Folder: "local", ProjectID: "local", OwnerID: "owner", LocalRoot: project}); err != nil {
		t.Fatal(err)
	}
	expected, err := crewCLIWorkingDir("Crew/local", "owner", "current", "codex-cli", false)
	if err != nil {
		t.Fatal(err)
	}
	existing, err := existingCrewCLIWorkingDir("Crew/local", "owner", "current", "codex-cli", false)
	if err != nil || expected != project || existing != expected {
		t.Fatalf("local runtime: expected=%q existing=%q error=%v", expected, existing, err)
	}
}

// Private attached instructions are not Claude's native slash-command roots.
// Do not advertise one merely because a private projection file exists.
func TestClaudePrivateProjectionIsNotAdvertisedAsNativeCommand(t *testing.T) {
	project, artifact := t.TempDir(), t.TempDir()
	recognitionWrite(t, filepath.Join(artifact, ".claude/skills/private-review/SKILL.md"), "---\nname: private-review\ndescription: Private instructions\n---\nDo not claim a native command.")
	recognitionWrite(t, filepath.Join(project, ".claude/skills/native-review/SKILL.md"), "---\nname: native-review\ndescription: Native project skill\n---\nReview this project.")
	inventory, err := skills.ReadRuntimeInventory(artifact)
	if err != nil {
		t.Fatal(err)
	}
	catalog := currentNativeSkillChoices(runtimeSkillsResponse{RuntimeInventory: inventory, Prepared: true, Provider: "claude-code", Transport: "sdk", SessionID: "current", Directory: artifact, WorkingDirectory: project}, "claude-code")
	if len(catalog.Skills) != 1 || catalog.Skills[0].Name != "native-review" || catalog.Skills[0].NativePath != filepath.Join(project, ".claude/skills/native-review/SKILL.md") || !strings.Contains(catalog.Message, "not native slash skills") {
		t.Fatal("private instruction advertised as native invocation", catalog)
	}
}

func TestNativeSkillInputSupportedIncludesMuseServe(t *testing.T) {
	if !nativeSkillInputSupported("muse-cli", "msp") {
		t.Fatal("a Muse chat on `muse serve` takes a picked skill")
	}
	if nativeSkillInputSupported("muse-cli", "tmux") {
		t.Fatal("a Muse terminal chat has no skill input")
	}
}

func TestProjectSkillsAppearInSlashPickerAndDispatch(t *testing.T) {
	state := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	workspace := externalCommandCrewRoot
	releaseSkillMD := "---\nname: release-check\ndescription: Verify release checklist\n---\nCheck git status and tests."
	var optedIn atomic.Bool
	const hiddenSkillMD = "---\nname: hidden-helper\ndescription: Internal helper\nuser-invocable: false\n---\nHidden."

	f, _ := newExternalCrewCommandFixture(t, func(router *gin.Engine) {
		router.POST("/api/skills/workspace/list", func(c *gin.Context) {
			var body struct {
				WorkspacePath string `json:"workspace_path"`
			}
			_ = c.ShouldBindJSON(&body)
			docs := []map[string]any{}
			if strings.TrimSuffix(body.WorkspacePath, "/") == workspace {
				helper := hiddenSkillMD
				if optedIn.Load() {
					helper = strings.Replace(helper, "user-invocable: false", "user-invocable: true", 1)
				}
				docs = append(docs,
					map[string]any{"folder_name": "pack-release-check", "source_type": "plugin", "source": "pack", "file_path": "plugins/package/pack-release-check/SKILL.md", "document": releaseSkillMD},
					map[string]any{
						"folder_name": "release-check",
						"file_path":   workspace + "/skills/release-check/SKILL.md",
						"document":    releaseSkillMD,
					},
					map[string]any{
						"folder_name": "hidden-helper",
						"file_path":   workspace + "/skills/hidden-helper/SKILL.md",
						"document":    helper,
					},
				)
			}
			c.JSON(http.StatusOK, map[string]any{"documents": docs, "usage": map[string][]string{}})
		})
	})

	raw, _ := json.Marshal(map[string]any{
		"version": 1,
		"entries": map[string]any{
			"work:s1": map[string]any{"profile_id": "work", "session_id": "s1", "workspace_path": workspace, "provider": "claude-code"},
		},
	})
	f.write(t, productConversationRegistryPath("owner"), string(raw))

	makeReq := func(user string) *http.Request {
		r := httptest.NewRequest("GET", "/api/skills/invocation?workspace_path="+url.QueryEscape(workspace)+"&session_id=s1&provider=claude-code", nil)
		return r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
	}

	w := httptest.NewRecorder()
	f.api.ownNativeSkillRoute(false, f.api.nativeSkillCatalogHandler)(w, makeReq("owner"))
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var catalog nativeSkillCatalog
	if err := json.Unmarshal(w.Body.Bytes(), &catalog); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	if !catalog.Prepared || !catalog.Supported {
		t.Fatalf("expected Prepared=true Supported=true, got %+v", catalog)
	}
	if len(catalog.Skills) != 2 || !strings.HasPrefix(catalog.Skills[0].ID, "plugin:") || catalog.Skills[0].Name != "pack-release-check" || catalog.Skills[1].ID != "project:release-check" || catalog.Skills[1].Name != "release-check" || catalog.Skills[1].Source != "Project skill" {
		t.Fatalf("unexpected project skill catalog: %+v", catalog.Skills)
	}

	// Preferences refer to the original command even when its runtime folder
	// has an alias. Verify a fresh GET, not the PUT response.
	save := func(user, id string) int {
		req := makeReq(user)
		body, _ := json.Marshal(map[string]string{"shortcut": "release-check", "id": id})
		req.Method, req.Body = http.MethodPut, io.NopCloser(strings.NewReader(string(body)))
		out := httptest.NewRecorder()
		f.api.ownNativeSkillRoute(true, f.api.saveShortcutHandler)(out, req)
		return out.Code
	}
	id := catalog.Skills[0].ID
	if save("other", id) == 200 || save("owner", "project:release-check") == 200 {
		t.Fatal("accepted a foreign or unqualified choice")
	}
	if status := save("owner", id); status != 200 {
		t.Fatalf("save shortcut: %d", status)
	}
	out := httptest.NewRecorder()
	f.api.ownNativeSkillRoute(false, f.api.nativeSkillCatalogHandler)(out, makeReq("owner"))
	var fresh nativeSkillCatalog
	if json.Unmarshal(out.Body.Bytes(), &fresh) != nil || fresh.Shortcuts["release-check"] == nil || fresh.Shortcuts["release-check"].Selected != id {
		t.Fatal("project default did not survive a fresh catalog request")
	}

	guide := QueryRequest{Query: "Run checks", SelectedFolder: workspace, RequestedSkillID: "project:hidden-helper"}
	if _, err := f.api.prepareRequestedSkill(makeReq("owner"), &guide, "s1", "claude-code"); err == nil {
		t.Fatal("accepted agent-only guidance by selector")
	}
	optedIn.Store(true)
	if _, err := f.api.prepareRequestedSkill(makeReq("owner"), &guide, "s1", "claude-code"); err != nil || guide.requestedSkillName != "hidden-helper" {
		t.Fatalf("explicit slash opt-in unavailable: %v", err)
	}

	pluginReq := QueryRequest{Query: "Run checks", SelectedFolder: workspace, RequestedSkillID: catalog.Skills[0].ID}
	if _, err := f.api.prepareRequestedSkill(makeReq("owner"), &pluginReq, "s1", "claude-code"); err != nil || !strings.Contains(pluginReq.Query, "read_skill") || !strings.Contains(pluginReq.Query, "pack-release-check") {
		t.Fatalf("plugin dispatch: %v %s", err, pluginReq.Query)
	}
	if !strings.HasPrefix(pluginReq.Query, "Run checks"+agentOnlyMarker+" Plugin skill /pack-release-check.") {
		t.Fatal("reader instructions mixed into user text")
	}
	original := pluginReq.Query
	if _, err := f.api.prepareRequestedSkill(makeReq("owner"), &pluginReq, "s1", "claude-code"); err != nil || pluginReq.Query != original {
		t.Fatal("queue recheck duplicated the skill")
	}
	stale := QueryRequest{Query: "Run checks", SelectedFolder: workspace, RequestedSkillID: "plugin:pack-release-check"}
	if _, err := f.api.prepareRequestedSkill(makeReq("owner"), &stale, "s1", "claude-code"); err == nil {
		t.Fatal("accepted unpinned plugin")
	}
	req := QueryRequest{Query: "Run checks", SelectedFolder: workspace, RequestedSkillID: "project:release-check"}
	if _, err := f.api.prepareRequestedSkill(makeReq("owner"), &req, "s1", "claude-code"); err != nil {
		t.Fatalf("prepareRequestedSkill(project) failed: %v", err)
	}
	if req.requestedSkillName != "release-check" {
		t.Fatalf("expected requestedSkillName=release-check, got %q", req.requestedSkillName)
	}
	if !strings.Contains(req.Query, "skills/release-check/SKILL.md") || !strings.Contains(req.Query, "Run checks") {
		t.Fatalf("unexpected augmented query: %q", req.Query)
	}
}
