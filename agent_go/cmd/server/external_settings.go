package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/browser"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowtypes"
)

// Workflow, Flow and Crew settings over MCP: the fields the app's settings
// panels save. Workflows and Flows save through the app's manifest handler
// and its owner/editor check; Crews rewrite the Crew's runtime manifest like
// the Crew panels, owner only (as update_crew). Every choice the panels only
// offer from a list (model accounts, MCP servers, skills, shared secrets) is
// checked against what the caller may use, since an MCP client can send
// anything. Secret values are write-only and owner-only; never returned.

func isExternalSettingsTool(name string) bool {
	return name == "get_settings" || name == "update_settings" || name == "get_secret_sources" || name == "get_project_models" || name == "set_project_models" ||
		name == "settings_list_linked_projects" || name == "settings_link_project" || name == "settings_unlink_project"
}

func isExternalLinkedProjectsTool(name string) bool {
	return name == "settings_list_linked_projects" || name == "settings_link_project" || name == "settings_unlink_project"
}

func externalSettingsDefinitions(add func(string, string, bool, bool, map[string]any, ...string)) {
	names := map[string]any{"type": "array", "maxItems": 50, "items": map[string]any{"type": "string", "minLength": 1, "maxLength": 200}}
	addRemove := func(what string) map[string]any {
		return map[string]any{"type": "object", "additionalProperties": false, "description": what,
			"properties": map[string]any{"add": names, "remove": names}}
	}
	target := func() map[string]any {
		return map[string]any{
			"workflow_id": externalString("Workflow or Flow ID from workflow action=list. Pass this or crew_id."),
			"crew_id":     externalString("Project ID from workspace action=list. Pass this or workflow_id."),
		}
	}
	add("get_settings", "Read a workflow's, Flow's or project's settings: models per role, MCP servers and tools, skills, secrets (the Vault secrets it uses and the ones available; never values), browser mode, notifications (workflows and Flows), plus a version for settings action=update and this installation's feature_flags (features still in testing and whether each is on here). Builders also receive the names-only project Vault panel inventory under vault.", false, false, target())
	sourceTarget := target()
	add("get_secret_sources", "Explain this product's saved secret choices by name: the Vault secrets it uses, lent by its owner, and whether the owner can still use each. Values, token validity and account identities are not checked. Does not change selections. Pass workflow_id or crew_id.", false, false, sourceTarget)
	props := target()
	for key, value := range map[string]any{
		"chat_instructions":  map[string]any{"type": "string", "maxLength": workflowtypes.ChatInstructionsLimit, "description": "Optional short instructions for the app chat: behavior, tone and what to do first. Visible to people who can use the app; no secrets. Empty clears. Owner only; never grants tools or permissions."},
		"expected_version":   externalString("Version from settings action=get; the update is refused if the settings changed since."),
		"models":             map[string]any{"type": "object", "description": "The models object from settings action=get with your changes. Replaces it whole; every account (connection_id) must be one you may use."},
		"mcp_servers":        map[string]any{"type": "object", "additionalProperties": false, "description": "Attach/detach apps (MCP servers and Vault apps), or replace the complete selection.", "properties": map[string]any{"add": names, "remove": names, "replace": names}},
		"use_all_vault_apps": map[string]any{"type": "boolean", "description": "Use all my apps automatically. On: every Vault app the owner may use is available. Off: only the Vault apps listed in mcp_servers."},
		"tools":              addRemove("Tools to allow or disallow, as server:tool. The server must be attached."),
		"skills":             addRemove("Installed or built-in skills to use or stop using."),
		"secrets": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
			"set":      map[string]any{"type": "object", "maxProperties": 20, "additionalProperties": map[string]any{"type": "string", "minLength": 1, "maxLength": 65536}, "description": "NAME: value. Saves the value in the owner's Vault (My accounts; write-only, owner only) and uses it in this project in one step. Saving a name again replaces its value everywhere the owner uses it."},
			"select":   names,
			"unselect": names,
		}, "description": "set saves values in the owner's Vault and uses them here (owner only). select uses Vault secrets by their Vault name (from secrets.available); unselect stops using one here, by its Vault name or the name scripts see, and its value stays in Vault."},
		"knowledgebase_sources": map[string]any{"type": "array", "maxItems": 20, "description": "Replace linked workflow knowledge sources. Existing sharing and write grants still apply. Empty removes the links.", "items": map[string]any{"type": "object", "additionalProperties": false, "required": []any{"workflow_id", "alias", "access"}, "properties": map[string]any{"workflow_id": externalString("Source workflow ID."), "alias": externalString("Short name for this source."), "access": map[string]any{"type": "string", "enum": []any{"read", "write"}}}}},
		"kb_write_grants":       names,
		"browser_mode":          map[string]any{"type": "string", "enum": browser.ConfigurationModes()},
		"notifications": map[string]any{"type": "object", "additionalProperties": false, "description": "Workflows and Flows only.", "properties": map[string]any{
			"wake_tab": map[string]any{"type": "object", "additionalProperties": false, "description": "A project chat to message straight away when a run of this workflow fails, stops partway, or never actually ran. Pass the project id and the chat id from workspace action=chats (main for its main chat); that chat needs an enabled recurring check. Send both empty to clear.", "properties": map[string]any{
				"crew_id": map[string]any{"type": "string"}, "chat_id": map[string]any{"type": "string"},
			}},
		}},
	} {
		props[key] = value
	}
	if browser.CDPEnabled() {
		props["browser_cdp_port"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 65535, "description": "Local Chrome debugging port; defaults to 9222."}
	}
	add("update_settings", "Change a workflow's, Flow's or project's settings. Send only what changes. Workflows and Flows need owner or editor access, projects their owner; setting or removing secret values needs owner. MCP servers come from your own connections, shared Vault connections the server allows you, or the catalog; one that still needs a sign-in is attached and listed under pending_sign_in. Returns the new settings.", true, false, props)
	crewOnly := map[string]any{
		"crew_id": externalString("Project ID from workspace action=list."),
	}
	add("settings_list_linked_projects", "List projects linked to this project and eligible projects you can link. Pass crew_id.", false, false, crewOnly)
	linkProps := map[string]any{
		"crew_id":           externalString("Project ID from workspace action=list."),
		"target_project_id": externalString("Target project ID or workspace_path to link."),
		"target_device_id":  externalString("Optional target device ID for cross-device links."),
		"agents":            names,
	}
	add("settings_link_project", "Link another project to this project (bidirectional, agents only, filtered by viewer access). Owner or co-owner only. Pass crew_id and target_project_id.", true, false, linkProps, "target_project_id")
	unlinkProps := map[string]any{
		"crew_id":           externalString("Project ID from workspace action=list."),
		"target_project_id": externalString("Target project ID or workspace_path to unlink."),
		"target_device_id":  externalString("Optional target device ID for cross-device links."),
	}
	add("settings_unlink_project", "Unlink a linked project from both sides. Owner or co-owner only. Pass crew_id and target_project_id.", true, false, unlinkProps, "target_project_id")
}

// externalSettingsState is the part of a workflow's or Crew's capabilities
// these tools read and change.
type externalSettingsState struct {
	ChatInstructions string                         `json:"chat_instructions,omitempty"`
	LLMConfig        *workflowtypes.PresetLLMConfig `json:"llm_config,omitempty"`
	Servers          []string                       `json:"selected_servers,omitempty"`
	// ChosenVaultAppsOnly is "Use all my apps automatically" off (PLAT-856-394).
	ChosenVaultAppsOnly bool      `json:"chosen_vault_apps_only,omitempty"`
	Tools               []string  `json:"selected_tools,omitempty"`
	Skills              []string  `json:"selected_skills,omitempty"`
	GlobalSecrets       *[]string `json:"selected_global_secret_names,omitempty"`
	BrowserMode         string    `json:"browser_mode,omitempty"`
	BrowserCDPPort      int       `json:"browser_cdp_port,omitempty"`
}

func (s externalSettingsState) version() string {
	encoded, _ := json.Marshal(s)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:8])
}

type externalSettingsTarget struct {
	kind       string // workflow or crew
	path       string
	access     string
	owner      bool
	product    string
	skillCheck func(context.Context, []string) error
}

func (api *StreamingAPI) externalSettingsView(ctx context.Context, userID string, t externalSettingsTarget, s externalSettingsState, notifications map[string]any) map[string]any {
	shared := []string{}
	if s.GlobalSecrets != nil {
		shared = append(shared, (*s.GlobalSecrets)...)
	}
	available := []string{}
	for _, secret := range visibleGlobalSecrets(ctx, userID) {
		available = append(available, secret.Name)
	}
	view := map[string]any{
		"kind": t.kind, "version": s.version(), "my_access": t.access, "chat_instructions": s.ChatInstructions,
		"models": s.LLMConfig, "mcp_servers": nonNilStrings(savedAppSelection(s.Servers)), "use_all_vault_apps": !s.ChosenVaultAppsOnly, "tools": nonNilStrings(s.Tools),
		"skills": nonNilStrings(s.Skills),
		"secrets": map[string]any{"selected": shared, "available": available,
			"note": "Values are never returned. Scripts see each secret under the name after its Vault prefix ($SECRET_NAME). Only owners may set values."},
		"browser_mode": s.BrowserMode, "browser_cdp_port": s.BrowserCDPPort, "allowed_browser_modes": workspaceBrowserModes(t.path),
	}
	if notifications != nil {
		view["notifications"] = notifications
	}
	// Which features still in testing are on for this installation (#8043).
	view["feature_flags"] = featureFlagsView()
	return view
}

func externalSettingsList(args map[string]any, field, key string) []string {
	group, _ := args[field].(map[string]any)
	raw, _ := group[key].([]any)
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s := strings.TrimSpace(fmt.Sprint(item)); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func settingsWithout(values, drop []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if !slices.ContainsFunc(drop, func(d string) bool { return strings.EqualFold(d, value) }) {
			out = append(out, value)
		}
	}
	return out
}

func settingsWith(values []string, add ...string) []string {
	out := append([]string{}, values...)
	for _, value := range add {
		if !slices.ContainsFunc(out, func(v string) bool { return strings.EqualFold(v, value) }) {
			out = append(out, value)
		}
	}
	return out
}

type externalSettingsError struct {
	status  int
	code    string
	message string
}

func settingsInvalid(format string, a ...any) *externalSettingsError {
	return &externalSettingsError{400, "invalid_settings", fmt.Sprintf(format, a...)}
}

// applyExternalSettings validates the requested changes against what the
// caller may use, stores secret values, and applies everything to s. It
// returns which settings changed and the servers still waiting for sign-in.
func (api *StreamingAPI) applyExternalSettings(ctx context.Context, userID string, t externalSettingsTarget, s *externalSettingsState, args map[string]any) ([]string, []PendingConnection, *externalSettingsError) {
	changed := []string{}
	var pending []PendingConnection
	if raw, ok := args["chat_instructions"]; ok {
		if !t.owner {
			return nil, nil, &externalSettingsError{403, "forbidden", "Only the project's owner can change Chat instructions."}
		}
		text, ok := raw.(string)
		if !ok {
			return nil, nil, settingsInvalid("Chat instructions must be text")
		}
		value, err := workflowtypes.NormalizeChatInstructions(text)
		if err != nil {
			return nil, nil, settingsInvalid("%v", err)
		}
		s.ChatInstructions = value
		changed = append(changed, "chat_instructions")
	}

	// Models: every named account must be one this person may use here.
	if raw, ok := args["models"]; ok {
		encoded, _ := json.Marshal(raw)
		var config workflowtypes.PresetLLMConfig
		decoder := json.NewDecoder(bytes.NewReader(encoded))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&config); err != nil {
			return nil, nil, settingsInvalid("models: %v", err)
		}
		pins := []*workflowtypes.AgentLLMConfig{config.BuilderLLM, config.BackgroundLLM}
		if config.TieredConfig != nil {
			pins = append(pins, config.TieredConfig.Tier1, config.TieredConfig.Tier2, config.TieredConfig.Tier3)
		}
		if config.ConnectionID != "" {
			pins = append(pins, &workflowtypes.AgentLLMConfig{Provider: config.Provider, ConnectionID: config.ConnectionID})
		}
		scope := providerAccountScope{Principal: userID, WorkspacePath: t.path, Product: t.product}
		for _, pin := range pins {
			if pin == nil || pin.ConnectionID == "" {
				continue
			}
			if _, err := api.admitProviderAccount(ctx, scope, pin.Provider, pin.ConnectionID); err != nil {
				return nil, nil, settingsInvalid("models: account %s (%s) cannot be used: %v", pin.ConnectionID, pin.Provider, err)
			}
		}
		s.LLMConfig = &config
		changed = append(changed, "models")
	}

	if raw, ok := args["mcp_servers"].(map[string]any); ok && raw["replace"] != nil {
		if raw["add"] != nil || raw["remove"] != nil {
			return nil, nil, settingsInvalid("Use replace by itself for the complete MCP selection")
		}
		names := externalSettingsList(args, "mcp_servers", "replace")
		next := []string{}
		for _, name := range names {
			if slices.Contains(s.Servers, name) {
				next = settingsWith(next, name)
				continue
			}
			if strings.HasPrefix(name, "vault_") {
				access, err := vaultAccessFor(ctx, api.projectSecretsOwner(userID, t.path))
				if err != nil {
					return nil, nil, settingsInvalid("Project Vault access could not be checked")
				}
				if !slices.ContainsFunc(access.Servers, func(row vaultRuntimeServer) bool { return vaultServerName(row.ID) == name }) {
					connection, e := vaultSavedConnection(ctx, strings.TrimPrefix(name, "vault_"))
					if api.projectSecretsOwner(userID, t.path) != userID || e != nil || !vaultOwnerOf(ctx, userID, connection.VaultID) {
						return nil, nil, settingsInvalid("This project cannot use that Vault app. Ask in chat to share the app with the project's owner first")
					}
				}
				next = settingsWith(next, name)
				continue
			}
			if api.projectActions == nil {
				return nil, nil, settingsInvalid("MCP configuration is unavailable")
			}
			canonical, waiting, err := api.projectActions.validateCrewCreationServers(ctx, userID, []string{name})
			if err != nil {
				return nil, nil, settingsInvalid("mcp_servers: %v", err)
			}
			next = settingsWith(next, canonical...)
			pending = append(pending, waiting...)
		}
		s.Servers = next
		s.Tools = slices.DeleteFunc(s.Tools, func(tool string) bool {
			server, _, ok := strings.Cut(tool, ":")
			return ok && !slices.Contains(s.Servers, server)
		})
		changed = append(changed, "mcp_servers")
	}
	if adds := externalSettingsList(args, "mcp_servers", "add"); len(adds) > 0 {
		if api.projectActions == nil {
			return nil, nil, &externalSettingsError{503, "mcp_unavailable", "MCP configuration is unavailable."}
		}
		canonical, waiting, err := api.projectActions.validateCrewCreationServers(ctx, userID, adds)
		if err != nil {
			return nil, nil, settingsInvalid("mcp_servers: %v", err)
		}
		s.Servers = settingsWith(s.Servers, canonical...)
		for _, p := range waiting {
			p.Reason = "attached, but you have not signed in to it yet; sign in from the app's Integrations panel"
			pending = append(pending, p)
		}
		changed = append(changed, "mcp_servers")
	}
	if drops := externalSettingsList(args, "mcp_servers", "remove"); len(drops) > 0 {
		s.Servers = settingsWithout(s.Servers, drops)
		kept := []string{}
		for _, tool := range s.Tools {
			server, _, _ := strings.Cut(tool, ":")
			if !slices.ContainsFunc(drops, func(d string) bool { return strings.EqualFold(d, server) }) {
				kept = append(kept, tool)
			}
		}
		s.Tools = kept
		changed = settingsWith(changed, "mcp_servers")
	}
	if all, ok := args["use_all_vault_apps"].(bool); ok {
		s.ChosenVaultAppsOnly = !all
		changed = settingsWith(changed, "mcp_servers")
	}
	s.Servers = savedAppSelection(s.Servers)
	if adds := externalSettingsList(args, "tools", "add"); len(adds) > 0 {
		for _, tool := range adds {
			server, toolName, ok := strings.Cut(tool, ":")
			if !ok || server == "" || toolName == "" {
				return nil, nil, settingsInvalid("tools: %q must be server:tool", tool)
			}
			if !slices.ContainsFunc(s.Servers, func(name string) bool { return strings.EqualFold(name, server) }) {
				return nil, nil, settingsInvalid("tools: server %q is not attached; add it under mcp_servers first", server)
			}
		}
		s.Tools = settingsWith(s.Tools, adds...)
		changed = append(changed, "tools")
	}
	if drops := externalSettingsList(args, "tools", "remove"); len(drops) > 0 {
		s.Tools = settingsWithout(s.Tools, drops)
		changed = settingsWith(changed, "tools")
	}

	if adds := externalSettingsList(args, "skills", "add"); len(adds) > 0 {
		if err := t.skillCheck(ctx, adds); err != nil {
			return nil, nil, settingsInvalid("skills: %v", err)
		}
		s.Skills = settingsWith(s.Skills, adds...)
		changed = append(changed, "skills")
	}
	if drops := externalSettingsList(args, "skills", "remove"); len(drops) > 0 {
		s.Skills = settingsWithout(s.Skills, drops)
		changed = settingsWith(changed, "skills")
	}

	// Secrets: validate everything before storing any value. A project uses Vault secrets by name; set saves a value in
	// the owner's own Vault (My accounts) and uses it here in one step.
	secretArgs, _ := args["secrets"].(map[string]any)
	values := map[string]string{}
	if set, ok := secretArgs["set"].(map[string]any); ok {
		for key, value := range set {
			values[strings.TrimSpace(key)], _ = value.(string)
		}
	}
	if len(values) > 0 {
		if !t.owner {
			return nil, nil, &externalSettingsError{403, "forbidden", "Only the project's owner can add its secrets; they are saved in the owner's Vault. Ask the owner to add the value, or to run `agentworks secret set NAME` for this project in their terminal."}
		}
		named := []string{}
		for key := range values {
			named = append(named, key)
		}
		if _, err := validateCrewCreationNames("secret", named); err != nil {
			return nil, nil, settingsInvalid("secrets: %v", err)
		}
	}
	selects := externalSettingsList(args, "secrets", "select")
	if len(selects) > 0 {
		if api.projectActions == nil {
			return nil, nil, &externalSettingsError{503, "secrets_unavailable", "Vault secrets are unavailable."}
		}
		if _, err := api.projectActions.validateCrewCreationGlobalSecrets(ctx, userID, selects); err != nil {
			return nil, nil, settingsInvalid("secrets: %v", err)
		}
	}
	saved := []string{}
	for _, key := range sortedSecretNames(values) {
		full, _, err := api.saveProjectSecret(ctx, userID, t.path, key, values[key], "")
		if errors.Is(err, errProjectSecretOwner) {
			return nil, nil, &externalSettingsError{403, "forbidden", err.Error() + "."}
		}
		if err != nil {
			return nil, nil, &externalSettingsError{502, "secret_store_failed", fmt.Sprintf("Could not save secret %s: %v.", key, err)}
		}
		saved = append(saved, full)
	}
	if unselect := externalSettingsList(args, "secrets", "unselect"); len(selects) > 0 || len(unselect) > 0 || len(saved) > 0 {
		next := []string{}
		if s.GlobalSecrets != nil {
			next = append(next, *s.GlobalSecrets...)
		}
		for _, name := range unselect {
			next = withoutProjectSecret(next, name)
		}
		for _, full := range append(selects, saved...) {
			next = withProjectSecret(next, full)
		}
		s.GlobalSecrets = &next
	}
	if secretArgs != nil {
		changed = append(changed, "secrets")
	}

	if mode := externalArg(args, "browser_mode"); mode != "" {
		if err := enforceDeploymentBrowserCapability(&WorkflowCapabilities{BrowserMode: mode}); err != nil {
			return nil, nil, settingsInvalid("browser_mode: %v", err)
		}
		if mode == "extension" && serverBrowserOnly(t.path) {
			log.Printf("[BROWSER_MODE] event=refused action=update_settings workspace=%q user=%s reason=server_browser_only", t.path, userID)
			return nil, nil, settingsInvalid("browser_mode: %s", serverBrowserOnlyMessage)
		}
		s.BrowserMode = mode
		changed = append(changed, "browser_mode")
	}
	if _, present := args["browser_cdp_port"]; present {
		port, err := externalBuilderInt(args, "browser_cdp_port", 9222, 1, 65535)
		if err != nil || !browser.CDPEnabled() {
			return nil, nil, settingsInvalid("Choose a local Chrome port between 1 and 65535")
		}
		s.BrowserCDPPort = port
		changed = append(changed, "browser_cdp_port")
	}

	if _, ok := args["free_text_ask"]; ok {
		return nil, nil, settingsInvalid("free_text_ask was removed: Ask is always open to everyone the project is shared with. Control access by sharing.")
	}
	if len(values) > 0 {
		log.Printf("[EXTERNAL_SETTINGS] user=%s path=%s secrets_set=%d", userID, t.path, len(values))
	}
	return changed, pending, nil
}

func externalSettingsWorkflowSkillCheck(path string) func(context.Context, []string) error {
	return func(_ context.Context, names []string) error {
		read := skills.NewInstalledSkillReader(getWorkspaceAPIURL(), path)
		for _, name := range names {
			if skills.IsBuiltinSkillIn(path, name) {
				continue
			}
			if _, err := read(name, "SKILL.md"); err != nil {
				return fmt.Errorf("%q is not installed in this workflow", name)
			}
		}
		return nil
	}
}

func (api *StreamingAPI) externalSettingsCall(w http.ResponseWriter, r *http.Request, name string, args map[string]any, workflow DiscoveredWorkflow, access WorkflowAccessLevel) {
	modelsOnly := modelSettingsMember(name) != name
	name = modelSettingsMember(name)
	ctx := r.Context()
	claims := GetUserFromContext(ctx)
	if t := claims.AccessToken; t != nil && !t.Allows("workflows:read") && !t.Allows("runs:execute") {
		externalError(w, 403, "insufficient_scope", "This connection cannot read workflows.")
		return
	}
	if name == "get_secret_sources" {
		externalJSON(w, api.secretSources(ctx, claims.UserID, workflow.WorkspacePath))
		return
	}
	manifest, exists, err := ReadWorkflowManifest(ctx, workflow.WorkspacePath)
	if err != nil || !exists || manifest == nil {
		externalError(w, 502, "workspace_unavailable", "Workflow settings could not be read.")
		return
	}
	target := externalSettingsTarget{kind: "workflow", path: workflow.WorkspacePath, access: string(access),
		owner: access == WorkflowAccessOwner, product: productWorkflows, skillCheck: externalSettingsWorkflowSkillCheck(workflow.WorkspacePath)}
	caps := manifest.Capabilities
	state := externalSettingsState{ChatInstructions: manifest.ChatInstructions, LLMConfig: caps.LLMConfig, Servers: savedAppSelection(caps.SelectedServers), ChosenVaultAppsOnly: caps.ChosenVaultAppsOnly,
		Tools: append([]string{}, caps.SelectedTools...), Skills: append([]string{}, caps.SelectedSkills...),
		GlobalSecrets: caps.SelectedGlobalSecretNames, BrowserMode: caps.BrowserMode, BrowserCDPPort: caps.BrowserCDPPort}
	notifications := func(c WorkflowCapabilities) map[string]any {
		if n := c.Notifications; n != nil {
			return map[string]any{"wake_tab": n.WakeTab}
		}
		return map[string]any{}
	}

	if name == "get_settings" {
		view := api.externalSettingsView(ctx, claims.UserID, target, state, notifications(caps))
		addWorkflowSettingsView(view, manifest)
		if target.kind == "workflow" && (access == WorkflowAccessOwner || access == WorkflowAccessWrite) {
			if vault, err := api.projectVaultInventory(ctx, claims.UserID, target.path); err == nil {
				view["vault"] = vault
			}
		}
		externalSettingsReply(w, view, modelsOnly)
		return
	}
	if expected := externalArg(args, "expected_version"); expected != "" && expected != state.version() {
		externalError(w, 409, "version_conflict", "Settings changed since you read them; read them again (settings action=get) and reapply your change.")
		return
	}
	changed, pending, failure := api.applyExternalSettings(ctx, claims.UserID, target, &state, args)
	if failure != nil {
		externalError(w, failure.status, failure.code, failure.message)
		return
	}
	caps.LLMConfig, caps.SelectedServers, caps.SelectedTools, caps.SelectedSkills = state.LLMConfig, savedAppSelection(state.Servers), state.Tools, state.Skills
	caps.ChosenVaultAppsOnly = state.ChosenVaultAppsOnly
	caps.SelectedGlobalSecretNames, caps.BrowserMode = state.GlobalSecrets, state.BrowserMode
	caps.BrowserCDPPort = state.BrowserCDPPort
	req := UpdateWorkflowManifestRequest{WorkspacePath: workflow.WorkspacePath, Capabilities: &caps}
	if raw, present := args["knowledgebase_sources"]; present {
		data, err := json.Marshal(raw)
		var sources []workflowtypes.KnowledgebaseSource
		if err != nil || json.Unmarshal(data, &sources) != nil || sources == nil {
			externalError(w, 400, "invalid_settings", "Knowledge sources must be a list. Send [] to remove all links.")
			return
		}
		req.KnowledgebaseSources = &sources
		changed = append(changed, "knowledgebase_sources")
	}
	if _, present := args["kb_write_grants"]; present {
		values := externalSettingsList(map[string]any{"grants": map[string]any{"values": args["kb_write_grants"]}}, "grants", "values")
		req.KBWriteGrants = &values
		changed = append(changed, "kb_write_grants")
	}
	if _, ok := args["chat_instructions"]; ok {
		req.ChatInstructions = &state.ChatInstructions
	}
	if n, ok := args["notifications"].(map[string]any); ok {
		if w, ok := n["wake_tab"].(map[string]any); ok {
			crew, _ := w["crew_id"].(string)
			chat, _ := w["chat_id"].(string)
			req.WakeTab = &WorkflowWakeTab{CrewID: crew, ChatID: chat}
		}
		changed = append(changed, "notifications")
	}
	if len(changed) == 0 {
		externalError(w, 400, "invalid_settings", "Nothing to change; send at least one setting.")
		return
	}

	// Save through the app's own handler and its write check.
	body, _ := json.Marshal(req)
	save := httptest.NewRequest(http.MethodPut, "/api/workflows/manifest", bytes.NewReader(body)).WithContext(ctx)
	save.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	requireWorkflowWriteAccess(api.handleUpdateWorkflowManifest)(recorder, save)
	if recorder.Code != http.StatusOK {
		externalError(w, recorder.Code, "settings_rejected", strings.TrimSpace(recorder.Body.String()))
		return
	}
	log.Printf("[EXTERNAL_SETTINGS] user=%s workflow=%s changed=%s", claims.UserID, manifest.ID, strings.Join(changed, ","))

	if updated, _, err := ReadWorkflowManifest(ctx, workflow.WorkspacePath); err == nil && updated != nil {
		caps = updated.Capabilities
		manifest = updated
	}
	view := api.externalSettingsView(ctx, claims.UserID, target, externalSettingsState{ChatInstructions: manifest.ChatInstructions, LLMConfig: caps.LLMConfig, Servers: savedAppSelection(caps.SelectedServers), ChosenVaultAppsOnly: caps.ChosenVaultAppsOnly,
		Tools: caps.SelectedTools, Skills: caps.SelectedSkills, GlobalSecrets: caps.SelectedGlobalSecretNames,
		BrowserMode: caps.BrowserMode, BrowserCDPPort: caps.BrowserCDPPort}, notifications(caps))
	addWorkflowSettingsView(view, manifest)
	view["changed"] = changed
	if len(pending) > 0 {
		view["pending_sign_in"] = pending
	}
	externalSettingsReply(w, view, modelsOnly)
}

// externalCrewSettingsCall reads or changes a Crew's settings in its runtime
// manifest, the file the Crew's Models and Integrations panels write.
func (api *StreamingAPI) externalCrewSettingsCall(w http.ResponseWriter, r *http.Request, name string, args map[string]any) {
	modelsOnly := modelSettingsMember(name) != name
	name = modelSettingsMember(name)
	ctx := r.Context()
	claims := GetUserFromContext(ctx)
	crewID := externalArg(args, "crew_id")
	if t := claims.AccessToken; t != nil {
		scope := "crews:read"
		if name == "update_settings" || name == "settings_link_project" || name == "settings_unlink_project" {
			scope = "crews:write"
		}
		if !t.Allows(scope) || !t.AllowsCrew(workspaceTokenProjectID(crewID)) {
			externalError(w, 403, "insufficient_scope", "This connection does not allow "+name+" on this project.")
			return
		}
	}
	crew, project, _, ok := api.externalCrewResolve(ctx, claims, crewID)
	if !ok {
		externalError(w, 404, "not_found", "Project not found or not allowed for this connection.")
		return
	}
	if (name == "update_settings" || name == "settings_link_project" || name == "settings_unlink_project") && refuseCrewOwnerOnline(w, r, project.ID, claims.UserID) {
		return
	}
	root := crew.Binding.WorkspacePath
	if isExternalLinkedProjectsTool(name) {
		api.externalCrewLinkedProjectsCall(w, r, name, args, project.ID, root, crew.OwnedByCaller)
		return
	}
	if name == "get_secret_sources" {
		externalJSON(w, api.secretSources(ctx, claims.UserID, root))
		return
	}
	raw, _, err := ensureProjectRuntimeManifest(ctx, project.Product, root)
	if err != nil {
		externalError(w, 502, "workspace_unavailable", "Project settings could not be read.")
		return
	}
	var manifest map[string]any
	if err := json.Unmarshal([]byte(raw), &manifest); err != nil {
		externalError(w, 502, "workspace_unavailable", "Project settings are not valid JSON.")
		return
	}
	capabilities, _ := manifest["capabilities"].(map[string]any)
	if capabilities == nil {
		capabilities = map[string]any{}
	}
	var state externalSettingsState
	if encoded, err := json.Marshal(capabilities); err == nil {
		_ = json.Unmarshal(encoded, &state)
	}
	state.ChatInstructions = project.ChatInstructions
	if state.BrowserMode != "" && state.BrowserMode != "none" && serverBrowserOnly(root) {
		state.BrowserMode = "headless"
	}
	access := "member"
	if crew.OwnedByCaller {
		access = "owner"
	}
	target := externalSettingsTarget{kind: "crew", path: root, access: access, owner: crew.OwnedByCaller, product: productCrews,
		skillCheck: func(ctx context.Context, names []string) error {
			return checkCrewSkillsAvailable(ctx, root, names, nil)
		}}
	if name == "get_settings" {
		view := api.externalSettingsView(ctx, claims.UserID, target, state, nil)
		if crew.OwnedByCaller {
			if vault, err := api.projectVaultInventory(ctx, claims.UserID, root); err == nil {
				view["vault"] = vault
			}
		}
		externalSettingsReply(w, view, modelsOnly)
		return
	}
	if !crew.OwnedByCaller {
		externalError(w, 403, "forbidden", "Only the project's owner can change its settings.")
		return
	}
	if _, present := args["models"]; present {
		// One place to choose a model: the chat (owner, 26 Nov). The owner's last pick there is the project's fallback.
		externalError(w, 400, "invalid_settings", "A project has no model setting: each chat chooses its own model (models action=set scope=tab), and chats without one use the owner's last-used model.")
		return
	}
	for _, key := range []string{"knowledgebase_sources", "kb_write_grants"} {
		if _, present := args[key]; present {
			externalError(w, 400, "invalid_settings", "Workflow knowledge links and grants apply to Goals and Flows. Use this project's existing Brain and folder tools.")
			return
		}
	}
	if _, ok := args["notifications"]; ok {
		externalError(w, 400, "invalid_settings", "notifications apply to workflows and Flows only.")
		return
	}

	if expected := externalArg(args, "expected_version"); expected != "" && expected != state.version() {
		externalError(w, 409, "version_conflict", "Settings changed since you read them; read them again (settings action=get) and reapply your change.")
		return
	}
	changed, pending, failure := api.applyExternalSettings(ctx, claims.UserID, target, &state, args)
	if failure != nil {
		externalError(w, failure.status, failure.code, failure.message)
		return
	}
	if len(changed) == 0 {
		externalError(w, 400, "invalid_settings", "Nothing to change; send at least one setting.")
		return
	}
	if _, ok := args["chat_instructions"]; ok {
		if err := updateCrewChatInstructions(ctx, root, state.ChatInstructions); err != nil {
			externalError(w, 502, "workspace_unavailable", "Chat instructions could not be saved.")
			return
		}
	}
	var versionConflict bool
	saveErr := mutateProjectRuntimeManifest(ctx, project.Product, root, func(_ map[string]any, capabilities map[string]any) (bool, error) {
		if expected := externalArg(args, "expected_version"); expected != "" {
			var latestState externalSettingsState
			if encoded, err := json.Marshal(capabilities); err == nil {
				_ = json.Unmarshal(encoded, &latestState)
			}
			latestState.ChatInstructions = project.ChatInstructions
			if expected != latestState.version() {
				versionConflict = true
				return false, nil
			}
		}
		// Write only the keys that changed, so fields the Crew panels own and
		// this tool does not know keep their exact stored form.
		for _, field := range changed {
			switch field {
			case "models":
				capabilities["llm_config"] = state.LLMConfig
			case "mcp_servers", "tools":
				capabilities["selected_servers"], capabilities["selected_tools"] = nonNilStrings(savedAppSelection(state.Servers)), nonNilStrings(state.Tools)
				if state.ChosenVaultAppsOnly {
					capabilities["chosen_vault_apps_only"] = true
				} else {
					delete(capabilities, "chosen_vault_apps_only")
				}
			case "skills":
				capabilities["selected_skills"] = nonNilStrings(state.Skills)
			case "secrets":
				delete(capabilities, "selected_secrets")
				if state.GlobalSecrets != nil {
					capabilities["selected_global_secret_names"] = nonNilStrings(*state.GlobalSecrets)
				}
			case "browser_mode":
				capabilities["browser_mode"] = state.BrowserMode
			case "browser_cdp_port":
				capabilities["browser_cdp_port"] = state.BrowserCDPPort
			}
		}
		return true, nil
	})
	if versionConflict {
		externalError(w, 409, "version_conflict", "Settings changed since you read them; read them again (settings action=get) and reapply your change.")
		return
	}
	if saveErr != nil {
		externalError(w, 502, "workspace_unavailable", "Project settings could not be saved.")
		return
	}
	log.Printf("[EXTERNAL_SETTINGS] user=%s crew=%s changed=%s", claims.UserID, crewID, strings.Join(changed, ","))
	view := api.externalSettingsView(ctx, claims.UserID, target, state, nil)
	view["changed"] = changed
	if len(pending) > 0 {
		view["pending_sign_in"] = pending
	}
	externalSettingsReply(w, view, modelsOnly)
}

// These are existing workflow settings; they grant no access by being read.
func addWorkflowSettingsView(view map[string]any, manifest *WorkflowManifest) {
	view["knowledgebase_sources"] = manifest.KnowledgebaseSources
	grants := []string{}
	if manifest.Access != nil {
		grants = nonNilStrings(manifest.Access.AllowedKBWriters)
	}
	view["kb_write_grants"] = grants
}

func (api *StreamingAPI) externalCrewLinkedProjectsCall(w http.ResponseWriter, r *http.Request, name string, args map[string]any, projectID, root string, ownedByCaller bool) {
	ctx := r.Context()
	claims := GetUserFromContext(ctx)
	if name == "settings_list_linked_projects" {
		resp, err := buildLinkedProjectsResponse(ctx, api, claims.UserID, projectID, root, ownedByCaller)
		if err != nil {
			externalError(w, http.StatusInternalServerError, "read_failed", "Could not load linked projects.")
			return
		}
		externalJSON(w, resp)
		return
	}

	targetRaw := strings.TrimSpace(externalArg(args, "target_project_id"))
	targetDeviceID := strings.TrimSpace(externalArg(args, "target_device_id"))
	if !ownedByCaller {
		log.Printf("[CREW_LINK] event=link_refused project=%s target=%s actor=%s reason=not_owner", projectID, targetRaw, sanitizeUserIDForPath(claims.UserID))
		externalError(w, http.StatusForbidden, "forbidden", "Only the project owner or a co-owner can change linked projects.")
		return
	}
	if targetRaw == "" {
		externalError(w, http.StatusBadRequest, "invalid_arguments", "target_project_id is required.")
		return
	}

	var selectedAgents []string
	if rawAgents, ok := args["agents"]; ok {
		if arr, ok := rawAgents.([]any); ok {
			for _, item := range arr {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					selectedAgents = append(selectedAgents, strings.TrimSpace(s))
				}
			}
		} else if arr, ok := rawAgents.([]string); ok {
			selectedAgents = append(selectedAgents, arr...)
		}
	}

	resolveTargetPath := func() (string, string) {
		if targetDeviceID != "" {
			return "machine:device:" + targetDeviceID + ":" + targetRaw, "device"
		}
		if isLinkedMachineTarget(targetRaw) {
			return targetRaw, "device"
		}
		if isCrewProjectPath(targetRaw) {
			return targetRaw, "project"
		}
		if crews, err := listAccessibleCrewProjects(ctx, claims.UserID, ""); err == nil {
			for _, crew := range crews {
				id, _ := crew["id"].(string)
				wp, _ := crew["workspace_path"].(string)
				if strings.EqualFold(strings.TrimSpace(id), targetRaw) && strings.TrimSpace(wp) != "" {
					return wp, "project"
				}
			}
		}
		if byID := crewProjectRootByID(targetRaw); byID != "" {
			return byID, "project"
		}
		return "", "project"
	}

	targetPath, scope := resolveTargetPath()
	if targetPath == "" {
		log.Printf("[CREW_LINK] event=link_refused project=%s target=%s actor=%s reason=target_not_accessible", projectID, targetRaw, sanitizeUserIDForPath(claims.UserID))
		externalError(w, http.StatusNotFound, "not_found", "Target project not found or not accessible.")
		return
	}

	if name == "settings_link_project" {
		var err error
		if isLinkedMachineTarget(targetPath) {
			_, _, err = saveLinkedMachineProject(ctx, claims.UserID, projectID, root, targetPath, linkedMachineSaveMeta{}, selectedAgents, false)
		} else {
			_, _, _, err = saveLinkedProjectWithOptions(ctx, claims.UserID, root, targetPath, selectedAgents, false)
		}
		if err != nil {
			status := http.StatusBadRequest
			reason := "link_failed"
			if strings.Contains(err.Error(), "not found") || strings.Contains(err.Error(), "not accessible") {
				status = http.StatusNotFound
				reason = "target_not_accessible"
			} else if strings.Contains(err.Error(), "owner") || strings.Contains(err.Error(), "does not allow") {
				status = http.StatusForbidden
				reason = "not_owner"
			}
			log.Printf("[CREW_LINK] event=link_refused project=%s target=%s actor=%s reason=%s", projectID, targetRaw, sanitizeUserIDForPath(claims.UserID), reason)
			externalError(w, status, "link_failed", err.Error())
			return
		}
		log.Printf("[CREW_LINK] event=link project=%s target=%s actor=%s scope=%s result=ok", projectID, targetRaw, sanitizeUserIDForPath(claims.UserID), scope)
	} else {
		var err error
		if isLinkedMachineTarget(targetPath) {
			_, err = removeLinkedMachineProject(ctx, claims.UserID, projectID, root, targetPath, false)
		} else {
			_, err = removeLinkedProject(ctx, claims.UserID, root, targetPath)
		}
		if err != nil {
			status := http.StatusBadRequest
			if strings.Contains(err.Error(), "owner") {
				status = http.StatusForbidden
			}
			log.Printf("[CREW_LINK] event=link_refused project=%s target=%s actor=%s reason=unlink_failed", projectID, targetRaw, sanitizeUserIDForPath(claims.UserID))
			externalError(w, status, "unlink_failed", err.Error())
			return
		}
		log.Printf("[CREW_LINK] event=unlink project=%s target=%s actor=%s scope=%s result=ok", projectID, targetRaw, sanitizeUserIDForPath(claims.UserID), scope)
	}

	resp, err := buildLinkedProjectsResponse(ctx, api, claims.UserID, projectID, root, ownedByCaller)
	if err != nil {
		externalError(w, http.StatusInternalServerError, "read_failed", "Saved, but could not reload linked projects.")
		return
	}
	externalJSON(w, resp)
}
