package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/platformtools"
)

// Real project resolution and settings handlers, including a folder whose
// name differs from its project ID. Tool arguments cannot select another
// project or person, and changing a model cannot select another chat.
func TestCrewSettingsChatToolsStayBoundToCrewAndCaller(t *testing.T) {
	for _, person := range []string{"owner", "other"} {
		t.Run(person, func(t *testing.T) {
			f, _ := newExternalCrewCommandFixture(t)
			joinCrewTeam(t, "test-team", "other")
			claims := &UserClaims{UserID: person, Username: person}
			ctx := context.WithValue(context.Background(), UserContextKey, claims)
			const panelSession = "co-owner-panel-parity"
			f.api.lastQueryRequests = map[string]QueryRequest{panelSession: {userID: person, SelectedFolder: externalCommandCrewRoot}}
			panels := &recordingRegistrar{}
			if err := f.api.registerWorkspacePanelChatTools(panels, nil, person, panelSession, externalCommandCrewRoot, "work"); err != nil {
				t.Fatal(err)
			}
			// The panel tool and MCP reach the same handler.
			args := map[string]any{"action": "get"}
			got, err := panels.tools["settings"].exec(ctx, args)
			if err != nil {
				t.Fatalf("settings native panel as %s: %v", person, err)
			}
			want := crewCapabilityHTTP(t, f, crewWriter(person), "settings", args, 200)
			if strings.TrimSpace(got) != strings.TrimSpace(want) {
				t.Fatalf("settings chat and MCP differ for %s", person)
			}

			// The existing native settings tool and MCP/app adapters share storage.
			if _, err := panels.tools["settings"].exec(ctx, map[string]any{"action": "update", "chat_instructions": "  Ask which date range to compare.  "}); err != nil {
				t.Fatal(err)
			}
			raw, found, err := readFileFromWorkspace(ctx, externalCommandCrewRoot+"/product.json")
			if err != nil || !found || !strings.Contains(raw, "Ask which date range to compare.") {
				t.Fatalf("native guidance was not saved: %v", err)
			}
			if _, err := panels.tools["settings"].exec(ctx, map[string]any{"action": "update", "chat_instructions": ""}); err != nil {
				t.Fatal(err)
			}
			profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, claims.UserID)
			if err != nil {
				t.Fatal(err)
			}
			// #4238: a project has no implicit Main chat any more (#4046); the caller works in their own named chat.
			binding, canBuild, err := resolveConversationBindingForUser(ctx, claims.UserID, profile, "team"+codeChatSideMarker+person+"-tab")
			if err != nil || !canBuild {
				t.Fatalf("binding: %v %t", err, canBuild)
			}
			store := defaultProductConversationRegistryStore()
			chat, err := store.resolveOrCreate(ctx, claims.UserID, profile, binding, "")
			if err != nil {
				t.Fatal(err)
			}
			side := binding
			side.ConversationKey = "team" + codeChatSideMarker + "other"
			if _, err := store.resolveOrCreate(ctx, claims.UserID, profile, side, ""); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{binding.ConversationKey, side.ConversationKey} {
				if _, err := store.setAgentModel(ctx, claims.UserID, profile.ID, key, "codex-cli", "gpt-6-astra", "", "", claims.UserID); err != nil {
					t.Fatal(err)
				}
			}
			resolved := &resolvedAgentProfile{Definition: profile}
			reg := &recordingRegistrar{}
			if err := f.api.registerCrewSettingsChatTools(reg, newProductToolGate(resolved), resolved, claims, false, chat.SessionID, externalCommandCrewRoot, "https://example.com"); err != nil {
				t.Fatal(err)
			}
			if person == "owner" {
				captured := map[string]recordedTool{}
				for name, tool := range panels.tools {
					captured[name] = tool
				}
				for name, tool := range reg.tools {
					captured[name] = tool
				}
				logConfigurationCatalog(t, "crew-builder", captured)
				logDataCatalog(t, "crew-builder-settings-only", captured)
				logExternalConfigurationCatalog(t)
			}
			for _, name := range []string{"browser_connections", "get_crew_costs", "manage_crew_model"} {
				tool, ok := reg.tools[name]
				if !ok {
					t.Fatalf("missing %s", name)
				}
				props := tool.params["properties"].(map[string]any)
				for _, selector := range []string{"crew_id", "workflow_id", "project_id", "workspace", "workspace_id", "chat_id", "conversation_key"} {
					if props[selector] != nil {
						t.Fatalf("%s exposes %s", name, selector)
					}
				}
				foreign := context.WithValue(ctx, UserContextKey, &UserClaims{UserID: "unrelated"})
				if _, err := tool.exec(foreign, map[string]any{"action": "list"}); err == nil {
					t.Fatalf("%s accepted another caller", name)
				}
			}
			projected := &recordingRegistrar{tools: map[string]recordedTool{}}
			for name, tool := range panels.tools {
				projected.tools[name] = tool
			}
			for name, tool := range reg.tools {
				projected.tools[name] = tool
			}
			projectRecordedCatalog(t, projected)
			for _, family := range []string{"settings", "models", "costs"} {
				tool, exists := projected.tools[family]
				if !exists {
					t.Fatalf("missing projected %s", family)
				}
				props := tool.params["properties"].(map[string]any)
				for _, key := range []string{"workspace_id", "crew_id", "workflow_id", "chat_id", "conversation_key"} {
					if props[key] != nil {
						t.Fatalf("projected %s exposes %s", family, key)
					}
				}
			}
			if _, err := projected.tools["models"].exec(ctx, map[string]any{"action": "set", "scope": "tab", "engine": ""}); err != nil {
				t.Fatalf("projected own-tab model reset: %v", err)
			}
			if person == "owner" {
				partial := &recordingRegistrar{tools: map[string]recordedTool{}}
				for name, tool := range reg.tools {
					partial.tools[name] = tool
				}
				projectRecordedCatalog(t, partial, platformtools.Selection{Tools: []string{"models.list"}, FilterCustom: true})
				if _, err := partial.tools["models"].exec(ctx, map[string]any{"action": "list", "scope": "tab"}); err != nil {
					t.Fatalf("selected model list refused: %v", err)
				}
				if _, err := partial.tools["models"].exec(ctx, map[string]any{"action": "set", "scope": "tab", "engine": ""}); err == nil {
					t.Fatal("model list selection granted model writes")
				}
			}
			// Forged selectors are ignored even if the transport skips schema checks.
			out, err := reg.tools["browser_connections"].exec(ctx, map[string]any{"action": "list", "crew_id": "another", "workspace": "Crew/another"})
			if err != nil || !strings.Contains(out, "https://example.com/?browser_connections=1") {
				t.Fatalf("saved-browser list: %s %v", out, err)
			}
			// The live native bridge validates this schema before the callback. An
			// empty engine is the existing reset operation and must survive admission.
			encodedSchema, err := json.Marshal(projected.tools["models"].params)
			if err != nil {
				t.Fatal(err)
			}
			var wireSchema any
			if err := json.Unmarshal(encodedSchema, &wireSchema); err != nil {
				t.Fatal(err)
			}
			compiler := jsonschema.NewCompiler()
			if err := compiler.AddResource("https://example.com/crew-model.json", wireSchema); err != nil {
				t.Fatal(err)
			}
			schema, err := compiler.Compile("https://example.com/crew-model.json")
			if err != nil {
				t.Fatal(err)
			}
			if err := schema.Validate(map[string]any{"action": "set", "scope": "tab", "engine": ""}); err != nil {
				t.Fatalf("native schema rejects the documented model reset: %v", err)
			}
			if _, err := reg.tools["manage_crew_model"].exec(ctx, map[string]any{"action": "set", "engine": "", "conversation_key": side.ConversationKey, "chat_id": "other"}); err != nil {
				t.Fatal(err)
			}
			identities, err := store.agentIdentities(ctx, claims.UserID, profile.ID, "team")
			if err != nil || identities[binding.ConversationKey].Engine != "" || identities[side.ConversationKey].Engine != "codex-cli" {
				t.Fatalf("model changed a different chat: %+v %v", identities, err)
			}
			limited := &recordingRegistrar{}
			readClaims := &UserClaims{UserID: person, AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}, AllCrews: true}}
			if err := f.api.registerCrewSettingsChatTools(limited, nil, resolved, readClaims, false, chat.SessionID, externalCommandCrewRoot, "https://example.com"); err != nil {
				t.Fatal(err)
			}
			if _, err := limited.tools["manage_crew_model"].exec(context.Background(), map[string]any{"action": "set", "engine": ""}); err == nil {
				t.Fatal("model setter bypassed the existing chat tool's MCP consent")
			}
			if _, err := limited.tools["manage_crew_model"].exec(ctx, map[string]any{"action": "set", "engine": ""}); err == nil {
				t.Fatal("same-user unscoped context widened model consent")
			}
			if _, err := limited.tools["browser_connections"].exec(ctx, map[string]any{"action": "select", "browser_id": "test-browser"}); err == nil || !strings.Contains(err.Error(), "Builder connection") {
				t.Fatalf("same-user unscoped context widened browser consent: %v", err)
			}
			for _, scope := range []string{"crews:run", "crews:write"} {
				bounded := &recordingRegistrar{}
				tokenClaims := &UserClaims{UserID: person, AccessToken: &accesstokens.Token{Scopes: []string{scope}, AllCrews: true}}
				if err := f.api.registerCrewSettingsChatTools(bounded, nil, resolved, tokenClaims, false, chat.SessionID, externalCommandCrewRoot, "https://example.com"); err != nil {
					t.Fatal(err)
				}
				if _, err := bounded.tools["get_crew_costs"].exec(ctx, nil); err == nil || !strings.Contains(err.Error(), "This connection does not allow") {
					t.Fatalf("%s bypassed public costs read consent: %v", scope, err)
				}
				if scope == "crews:run" {
					for _, action := range []string{"list", "setup"} {
						if _, err := bounded.tools["browser_connections"].exec(ctx, map[string]any{"action": action}); err == nil || !strings.Contains(err.Error(), "This connection does not allow") {
							t.Fatalf("run-only bypassed public browser %s consent: %v", action, err)
						}
					}
				}
			}
			run := &recordingRegistrar{}
			if err := f.api.registerCrewSettingsChatTools(run, nil, resolved, claims, true, chat.SessionID, externalCommandCrewRoot, "https://example.com"); err != nil || len(run.tools) != 0 {
				t.Fatalf("Run acquired settings tools: %+v %v", run.tools, err)
			}
			if person == "owner" {
				logConfigurationCatalog(t, "crew-run-ask", run.tools)
			}
			if person == "other" {
				joinCrewTeam(t, "test-team")
				if _, err := panels.tools["settings"].exec(ctx, map[string]any{"action": "get"}); err == nil {
					t.Fatal("retained Builder panel admitted removed co-owner")
				}
				// Removed from the project, they have none of it; its open dashboard gives its pages only (#4545).
				crewCapabilityHTTP(t, f, crewWriter(person), "integrations", map[string]any{"action": "slack_bot_get"}, 404)
			}
			// The feature declaration and actual registrar admit the same sharing tools.
			if !agentprofiles.HasFeature(profile, "dashboard") {
				t.Fatal("fixture has no dashboard feature")
			}
			gate := newProductToolGate(resolved)
			for _, name := range []string{"get_dashboard_share", "share_dashboard"} {
				if !gate.Admit(name) {
					t.Fatalf("feature filters %s", name)
				}
			}

		})
	}
}

func TestCrewDashboardChatCannotRetargetSharing(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	logDashboardCatalogFootprints(t, f.api)
	reg := &recordingRegistrar{}
	claims := &UserClaims{UserID: "owner", Username: "owner"}
	if err := f.api.registerDashboardTools(reg, "owner", externalCommandCrewRoot, claims); err != nil {
		t.Fatal(err)
	}
	projectRecordedCatalog(t, reg)
	tool := reg.tools["share"]
	props := tool.params["properties"].(map[string]any)
	for _, key := range []string{"workspace", "workspace_id", "workflow_id", "crew_id", "flow_id"} {
		if props[key] != nil {
			t.Fatalf("current-Crew sharing exposes %s", key)
		}
	}
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})
	if _, err := tool.exec(ctx, map[string]any{"action": "set", "access": "team", "workspace": "Crew/unrelated"}); err == nil {
		t.Fatal("bound sharing accepted a foreign selector")
	}
	out, err := tool.exec(ctx, map[string]any{"access": "team", "action": "set"})
	var body map[string]any
	if err != nil || json.Unmarshal([]byte(out), &body) != nil || body["access"] != "team" {
		t.Fatalf("bound share did not run its canonical service: %s %v", out, err)
	}
	if _, err := tool.exec(ctx, map[string]any{"action": "get"}); err != nil {
		t.Fatal(err)
	}
	// PLAT-825-113: a selected action must not admit its whole family. Seed a
	// real draft through the same bound service so get succeeds before refusal.
	if _, err := reg.tools["dashboard"].exec(ctx, map[string]any{"action": "create", "description": testPageDescription, "icon": testPageIcon, "image": testPageImage, "dashboard_id": "selection", "title": "Selection", "files": map[string]any{"index.html": "<!doctype html><html><head><title>Selection</title></head><body>Selection</body></html>"}}); err != nil {
		t.Fatal(err)
	}
	partial := &productSurfaceDraft{gate: newProductToolGateForAllowlist("partial", []string{"dashboard.get"})}
	if err := f.api.registerDashboardTools(partial, "owner", externalCommandCrewRoot, claims); err != nil {
		t.Fatal(err)
	}
	projectRecordedCatalog(t, &partial.recordingRegistrar)
	if _, err := partial.tools["dashboard"].exec(ctx, map[string]any{"action": "get", "dashboard_id": "selection"}); err != nil {
		t.Fatalf("selected dashboard.get refused: %v", err)
	}
	if _, err := partial.tools["dashboard"].exec(ctx, map[string]any{"action": "create", "description": testPageDescription, "icon": testPageIcon, "image": testPageImage, "dashboard_id": "forbidden", "title": "Forbidden", "files": map[string]any{"index.html": "<p>Forbidden</p>"}}); err == nil || !strings.Contains(err.Error(), "unavailable in this chat") {
		t.Fatalf("partial selection widened to create: %v", err)
	}
	foreign := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "other"})
	if _, err := partial.tools["dashboard"].exec(foreign, map[string]any{"action": "get", "dashboard_id": "selection"}); err == nil {
		t.Fatal("grouped dashboard accepted another person")
	}
	for _, filterCustom := range []bool{false, true} {
		selected := &recordingRegistrar{}
		if err := f.api.registerDashboardTools(selected, "owner", externalCommandCrewRoot, claims); err != nil {
			t.Fatal(err)
		}
		projectRecordedCatalog(t, selected, platformtools.Selection{Tools: []string{"dashboard:dashboard.get"}, FilterCustom: filterCustom})
		if _, err := selected.tools["dashboard"].exec(ctx, map[string]any{"action": "get", "dashboard_id": "selection"}); err != nil {
			t.Fatalf("saved selection refused get (API=%v): %v", filterCustom, err)
		}
		if _, err := selected.tools["dashboard"].exec(ctx, map[string]any{"action": "create"}); err == nil || !strings.Contains(err.Error(), "unavailable in this chat") {
			t.Fatalf("saved selection widened (API=%v): %v", filterCustom, err)
		}
	}
	limited := &recordingRegistrar{}
	readClaims := &UserClaims{UserID: "owner", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}, AllCrews: true}}
	if err := f.api.registerDashboardTools(limited, "owner", externalCommandCrewRoot, readClaims); err != nil {
		t.Fatal(err)
	}
	projectRecordedCatalog(t, limited)
	// Native execution contexts may omit claims. Retain the original token's
	// consent instead of reconstructing an unrestricted website principal.
	if _, err := limited.tools["share"].exec(context.Background(), map[string]any{"action": "set", "access": "company"}); err == nil {
		t.Fatal("dashboard tool dropped the captured token's scope")
	}
	if _, err := limited.tools["share"].exec(ctx, map[string]any{"action": "set", "access": "company"}); err == nil {
		t.Fatal("same-user unscoped context widened sharing consent")
	}
}

// #5792: a parent chat can set engine, model_id, reasoning_effort and connection_id on a child worker sitting under it
// in the left menu, while refusing chats moved out, own agents (worker=false), busy workers, and non-model switches.
func TestParentSetsModelForChildWorker(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	claims := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(context.Background(), UserContextKey, claims)
	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, claims.UserID)
	if err != nil {
		t.Fatal(err)
	}
	store := defaultProductConversationRegistryStore()
	parentBinding, canBuild, err := resolveConversationBindingForUser(ctx, claims.UserID, profile, "team"+codeChatSideMarker+"lead")
	if err != nil || !canBuild {
		t.Fatalf("parent binding: %v %t", err, canBuild)
	}
	parentChat, err := store.resolveOrCreate(ctx, claims.UserID, profile, parentBinding, "")
	if err != nil {
		t.Fatal(err)
	}
	workerBinding := parentBinding
	workerBinding.ConversationKey = "team" + codeChatSideMarker + "fixer"
	workerChat, err := store.resolveOrCreate(ctx, claims.UserID, profile, workerBinding, "")
	if err != nil {
		t.Fatal(err)
	}
	fixerName := "Fixer"
	if _, err := store.setAgentIdentity(ctx, claims.UserID, profile.ID, workerBinding.ConversationKey, &fixerName, nil, claims.UserID); err != nil {
		t.Fatal(err)
	}
	on := true
	parentKey := parentBinding.ConversationKey
	if _, err := store.setChatContextOptions(ctx, claims.UserID, profile.ID, workerBinding.ConversationKey, chatContextChange{ForkedFrom: &parentKey, Worker: &on}, claims.UserID); err != nil {
		t.Fatal(err)
	}

	resolved := &resolvedAgentProfile{Definition: profile}
	reg := &recordingRegistrar{}
	if err := f.api.registerCrewSettingsChatTools(reg, newProductToolGate(resolved), resolved, claims, false, parentChat.SessionID, externalCommandCrewRoot, "https://example.com"); err != nil {
		t.Fatal(err)
	}
	projected := &recordingRegistrar{tools: map[string]recordedTool{}}
	for name, tool := range reg.tools {
		projected.tools[name] = tool
	}
	projectRecordedCatalog(t, projected)

	// Projected schema accepts chat on models action=set scope=tab.
	encodedSchema, err := json.Marshal(projected.tools["models"].params)
	if err != nil {
		t.Fatal(err)
	}
	var wireSchema any
	if err := json.Unmarshal(encodedSchema, &wireSchema); err != nil {
		t.Fatal(err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("https://example.com/crew-worker-model.json", wireSchema); err != nil {
		t.Fatal(err)
	}
	schema, err := compiler.Compile("https://example.com/crew-worker-model.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(map[string]any{"action": "set", "scope": "tab", "chat": "Fixer", "engine": "codex-cli", "model_id": "gpt-6-astra"}); err != nil {
		t.Fatalf("native schema rejects worker chat target: %v", err)
	}

	// Happy path: parent sets engine/model on child worker by name; parent's own model stays untouched.
	out, err := projected.tools["models"].exec(ctx, map[string]any{"action": "set", "scope": "tab", "chat": "Fixer", "engine": "codex-cli", "model_id": "gpt-6-astra"})
	if err != nil {
		t.Fatalf("set worker model: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(out), &body); err != nil || body["updated_chat"] != workerBinding.ConversationKey {
		t.Fatalf("unexpected response: %s %v", out, err)
	}
	identities, err := store.agentIdentities(ctx, claims.UserID, profile.ID, "team")
	if err != nil {
		t.Fatal(err)
	}
	if identities[workerBinding.ConversationKey].Engine != "codex-cli" || identities[workerBinding.ConversationKey].ModelID != "gpt-6-astra" {
		t.Fatalf("worker model not saved: %+v", identities[workerBinding.ConversationKey])
	}
	if identities[parentBinding.ConversationKey].Engine != "" {
		t.Fatalf("parent model unexpectedly changed: %+v", identities[parentBinding.ConversationKey])
	}

	// Non-model switches are refused when targeting a child worker.
	if _, err := projected.tools["models"].exec(ctx, map[string]any{"action": "set", "scope": "tab", "chat": "Fixer", "engine": "", "next_steps": false}); err == nil {
		t.Fatal("child worker set allowed non-model switches")
	}

	// Busy worker is refused until its turn finishes.
	f.api.setSessionBusy(workerChat.SessionID, true)
	t.Cleanup(func() { f.api.setSessionBusy(workerChat.SessionID, false) })
	if _, err := projected.tools["models"].exec(ctx, map[string]any{"action": "set", "scope": "tab", "chat": "Fixer", "engine": ""}); err == nil || !strings.Contains(err.Error(), "still working") {
		t.Fatalf("busy worker was not refused: %v", err)
	}
	f.api.setSessionBusy(workerChat.SessionID, false)

	// Resetting an idle worker to fallback succeeds.
	if _, err := projected.tools["models"].exec(ctx, map[string]any{"action": "set", "scope": "tab", "chat": "Fixer", "engine": ""}); err != nil {
		t.Fatalf("reset idle worker model: %v", err)
	}

	// Turning Worker off (own agent under parent) refuses parent model changes.
	off := false
	if _, err := store.setChatContextOptions(ctx, claims.UserID, profile.ID, workerBinding.ConversationKey, chatContextChange{Worker: &off}, claims.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := projected.tools["models"].exec(ctx, map[string]any{"action": "set", "scope": "tab", "chat": "Fixer", "engine": "codex-cli", "model_id": "gpt-6-astra"}); err == nil || !strings.Contains(err.Error(), "not your worker") {
		t.Fatalf("non-worker child was not refused: %v", err)
	}

	// Moving the chat out from under parent refuses parent model changes.
	empty := ""
	if _, err := store.setChatContextOptions(ctx, claims.UserID, profile.ID, workerBinding.ConversationKey, chatContextChange{ForkedFrom: &empty, Worker: &on}, claims.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := projected.tools["models"].exec(ctx, map[string]any{"action": "set", "scope": "tab", "chat": "Fixer", "engine": "codex-cli", "model_id": "gpt-6-astra"}); err == nil || !strings.Contains(err.Error(), "not under you") {
		t.Fatalf("moved-out chat was not refused: %v", err)
	}
}
