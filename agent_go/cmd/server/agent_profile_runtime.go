package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/caplayerproduct"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/knowledgebaseproduct"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/workproduct"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"

	internalevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/browser"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/platformtools"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/projectinstructions"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowkb"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
	unifiedevents "github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/mcpagent/llm"
	"github.com/manishiitg/mcpagent/mcpclient"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

type resolvedAgentProfile struct {
	// ToolCallerClaims is captured from this turn's authenticated request.
	// It never comes from the profile or model input.
	ToolCallerClaims *UserClaims
	IsolateCodeCLI   bool

	// Publication is loaded from the server-owned record after project admission.
	// Its immutable revision pins this execution; it is never client supplied.
	Publication     *publishedProject
	Definition      agentprofiles.Profile
	SelectedServers []string
	Prompt          string
	// AgentRolePrompt is this tab's server-owned name, purpose and function job; mode rendering retains it.
	AgentRolePrompt string
	// IdentityKey carries the Crew's user-owned identity (role and purpose)
	// resolved from product.json for this query. Empty for products without
	// one. It feeds the session fingerprint so a retained native session
	// relaunches when the identity it was launched with changes.
	IdentityKey  string
	KnowledgeKey string
	// ProjectInstructions is the Code or Crew project's own PROJECT_INSTRUCTIONS.md, rendered as the last
	// instruction section (PLAT-692). It is separate from Prompt because Crew re-renders Prompt for its mode.
	// Its hash feeds the session fingerprint: a retained CLI relaunches, resuming the conversation, when it changes.
	ProjectInstructions          string
	ProjectInstructionSourcesKey string
	// Changing the optional laptop binding refreshes retained tools between turns.
	LaptopConnection       *laptopConnectionTarget
	LaptopConnectionPolicy string
	// ChatConnections are this chat's own MCP connections: a Code's personal
	// servers switched on for it, or a Crew's attached ones. They join the
	// turn's servers later in the query path; here they only feed the session
	// fingerprint, so connecting Gmail to a Code relaunches its retained CLI
	// (resuming the same conversation) instead of the old process answering
	// "not registered by any connected server" (server A 2026-09-29).
	ChatConnections []string
	// ChatSecrets are the names (never values) of the secrets this chat gets as SECRET_*
	// environment variables. The coding CLI's environment is fixed when it launches, so a secret
	// attached to the project later reaches it only through a relaunch: the names feed the
	// session fingerprint, like ChatConnections (server A, SDE private, GITHUB_TOKEN, 2026-09-30).
	ChatSecrets []string
	// APIKeys carries the project-scoped credential this resolver loaded from the
	// encrypted per-user/workspace store. It is returned on the resolver's own
	// result rather than handed back through req.LLMConfig so the query path can
	// never take a credential from the request body: LLMConfig is deserialized
	// from client JSON, and every field of ProviderAPIKeys except
	// ClaudeCodeOAuthToken is JSON-visible. nil when no profile is bound.
	APIKeys *llm.ProviderAPIKeys
}

// agentProfileSessionKey identifies the immutable product definition projected
// into a provider-native coding session. Native CLIs retain their original
// system prompt and tools when resumed, so a changed definition, MCP server
// selection, or Crew identity (role and purpose) must start a fresh native
// session even though the application conversation history remains intact.
// Skills stay out of the key: they are markdown files the agent re-reads
// from the workspace on demand, so edits apply without a relaunch.
// agentProfileToolsMode is the resolved profile's agent_tools mode.
func agentProfileToolsMode(profile *resolvedAgentProfile) string {
	if profile == nil {
		return ""
	}
	return normalizeAgentToolsMode(profile.Definition.Runtime.AgentTools.Mode)
}

// normalizeAgentToolsMode maps an agent_tools mode to "full" (Native agent
// tools on) or "mcp_only" (the default). The retired "hybrid" in older saved
// profiles and settings reads as "full".
func normalizeAgentToolsMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "full", "hybrid":
		return "full"
	}
	return "mcp_only"
}

func agentProfileSessionKey(profile *resolvedAgentProfile) string {
	if profile == nil {
		return ""
	}
	// "No servers" has two spellings: a fresh request carries none and the query path then fills in NO_SERVERS, so a
	// replayed queued message carried the filled-in one. Both mean the same selection; spelling must not change the
	// key, or a queued message looked like a changed Crew and was held back from the running CLI (2026-10-20).
	servers := []string{}
	for _, name := range profile.SelectedServers {
		if name = strings.TrimSpace(name); name != "" && name != "NO_SERVERS" {
			servers = append(servers, name)
		}
	}
	sort.Strings(servers)
	connections := append([]string(nil), profile.ChatConnections...)
	sort.Strings(connections)
	secrets := append([]string(nil), profile.ChatSecrets...)
	sort.Strings(secrets)
	publishedRevision := ""
	if profile.Publication != nil {
		publishedRevision = strings.TrimSpace(profile.Publication.Revision)
	}
	// Keep the process restart key strictly about process-level boundaries (#4560):
	// role/reply-style (IdentityKey) and project instructions flow through the
	// adapters' per-turn instructions tracker without restarting the CLI, and
	// laptop tool access is enforced per turn and per call (laptopTurnAllowed).
	// ChatSecrets remains in the key so a turn with different $SECRET_* env vars
	// still launches a clean CLI process.
	payload, err := json.Marshal(struct {
		Definition        agentprofiles.Profile `json:"definition"`
		SelectedServers   []string              `json:"selected_servers,omitempty"`
		PublishedRevision string                `json:"published_revision,omitempty"`
		ChatConnections   []string              `json:"chat_connections,omitempty"`
		ChatSecrets       []string              `json:"chat_secrets,omitempty"`
		KnowledgeKey      string                `json:"knowledge_key,omitempty"`
	}{Definition: profile.Definition, SelectedServers: servers, PublishedRevision: publishedRevision, ChatConnections: connections, ChatSecrets: secrets, KnowledgeKey: profile.KnowledgeKey})
	if err != nil {
		return fmt.Sprintf("%s@%d", profile.Definition.ID, profile.Definition.Version)
	}
	sum := sha256.Sum256(payload)
	key := "profile-sha256:" + hex.EncodeToString(sum[:])
	// Remember a short hash per part, so a changed key can be logged by what changed (agentProfileKeyChange).
	var fields map[string]json.RawMessage
	if json.Unmarshal(payload, &fields) == nil {
		parts := make(map[string]string, len(fields))
		for name, raw := range fields {
			partSum := sha256.Sum256(raw)
			parts[name] = hex.EncodeToString(partSum[:6])
		}
		// The definition is most of the key (prompt, tools, skills, ...); name its own fields too.
		var definition map[string]json.RawMessage
		if json.Unmarshal(fields["definition"], &definition) == nil {
			for name, raw := range definition {
				partSum := sha256.Sum256(raw)
				parts["definition."+name] = hex.EncodeToString(partSum[:6])
			}
		}
		agentProfileKeyParts.Store(key, parts)
	}
	return key
}

var agentProfileKeyParts sync.Map // profile key -> part name -> short hash

// agentProfileKeyChange names the parts that differ between two profile keys ("unknown" when one was not seen).
func agentProfileKeyChange(launched, current string) string {
	a, okA := agentProfileKeyParts.Load(launched)
	if !okA {
		return "unknown"
	}
	return agentProfileKeyPartsChange(a.(map[string]string), current)
}

// agentProfileKeyPartsOf is the per-part hashes of a key computed by this process (nil when unknown).
func agentProfileKeyPartsOf(key string) map[string]string {
	if parts, ok := agentProfileKeyParts.Load(key); ok {
		return parts.(map[string]string)
	}
	return nil
}

// agentProfileKeyPartsChange names the parts of current that differ from saved per-part hashes ("unknown" when either
// side is missing, e.g. a runtime saved before the parts were recorded).
func agentProfileKeyPartsChange(before map[string]string, current string) string {
	after := agentProfileKeyPartsOf(current)
	if len(before) == 0 || after == nil {
		return "unknown"
	}
	changed := []string{}
	for name, value := range after {
		if before[name] != value {
			changed = append(changed, name)
		}
	}
	for name := range before {
		if _, ok := after[name]; !ok {
			changed = append(changed, name)
		}
	}
	sort.Strings(changed)
	return strings.Join(changed, ",")
}

// cleanAgentProfileWorkspace validates the client-supplied selected_folder for
// a profile-backed turn. It is the authorization gate for that path: every
// agentProfileRuntimeWorkspace() call in the query path runs only after a
// profile resolved successfully, so rejecting here keeps an unauthorized path
// from ever reaching a folder guard or CLI working directory.
//
// Blocking traversal is not sufficient on its own. agentProfileRuntimeWorkspace
// only re-scopes paths that start with "Chats" into the caller's own
// _users/<id>/Chats space and returns anything else verbatim, so an explicit
// "_users/<someone-else>/..." never gets rewritten and would be handed to the
// agent as its read/write root. userID is therefore required, and a foreign
// _users/ prefix is refused rather than silently rewritten -- a caller aiming
// at another user's workspace is not a path to normalize, it is a request to
// deny.
func cleanAgentProfileWorkspace(raw, userID string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("selected_folder is required when agent_profile_id is set")
	}
	if filepath.IsAbs(raw) {
		return "", fmt.Errorf("selected_folder must be workspace-relative")
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(raw)))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("selected_folder must stay inside the workspace")
	}
	// A shared crew root names no owner (unlike _users/<id>/, its location says nothing about who may use it),
	// so it is accepted only for the crew's OWNER, read from the server's registry (PLAT-442 step 4, PLAT-449). A reader
	// reaches someone else's crew only as a verified crew binding (resolveCrewProjectBinding), which the caller
	// of this function substitutes before cleaning; the bare root, a hidden entry, a crew nobody owns and
	// another owner's crew are refused here.
	if ref := workspaceref.MustParse(clean); ref.IsShared() {
		project, ok := ref.SharedProject()
		if !ok {
			return "", fmt.Errorf("selected_folder must be a crew you can open")
		}
		// Permission, not identity (crew_co_owners.go): the main owner and joined Team members build here.
		root := workspaceref.SharedProjectPath(project)
		owner, ownerOK := crewProjectOwnerID(root)
		if !ownerOK || owner != sanitizeUserIDForPath(userID) && !crewIsCoOwner(root, userID) {
			return "", fmt.Errorf("selected_folder must be a crew you can open")
		}
		return ref.Logical(), nil
	}
	if ref := workspaceref.MustParse(clean); ref.IsUsersRoot() || !ref.OwnedByOrUnowned(userID) {
		return "", fmt.Errorf("selected_folder must stay inside your own workspace")
	}
	return clean, nil
}

func appendUniqueStrings(current []string, additions ...string) []string {
	seen := make(map[string]struct{}, len(current)+len(additions))
	out := make([]string, 0, len(current)+len(additions))
	for _, values := range [][]string{current, additions} {
		for _, value := range values {
			value = strings.TrimSpace(value)
			if value == "" {
				continue
			}
			if _, exists := seen[value]; exists {
				continue
			}
			seen[value] = struct{}{}
			out = append(out, value)
		}
	}
	return out
}

// isGlobalScopedProfile reports whether the resolved profile declared
// agentprofiles.ProfileScopeGlobal -- any future global product profile
// profile with no single project workspace. A global-scoped profile keeps
// the same chat-wide grants (including the pulse/ write grant) and
// workspace description a profile-less turn already has; only a
// project-scoped profile narrows to one project root. Every call site that
// narrows behavior on bare `resolvedProfile != nil` must also check this, or
// it silently narrows a global-scoped profile the same way it narrows a
// project-scoped one.
func isGlobalScopedProfile(p *resolvedAgentProfile) bool {
	return p != nil && p.Definition.EffectiveScope() == agentprofiles.ProfileScopeGlobal
}

func agentProfileRuntimeWorkspace(userID, workspacePath string) string {
	workspacePath = filepath.ToSlash(filepath.Clean(filepath.FromSlash(workspacePath)))
	if workspacePath == "Chats" || strings.HasPrefix(workspacePath, "Chats/") {
		suffix := strings.TrimPrefix(strings.TrimPrefix(workspacePath, "Chats"), "/")
		return filepath.ToSlash(filepath.Join(perUserChatsFolderFor(userID), suffix))
	}
	return workspacePath
}

// productConversationRuntimeWorkspace is the physical workspace holding a
// product chat's persisted conversation (and its native-resume runtime). A
// logical "Chats/..." project path maps into the caller's own tree; an
// explicit "_users/<owner>/..." path (Crew Run-mode readers) is kept. The
// logical form alone resolves outside any user tree and finds nothing — which
// made restored Crews start a fresh native session (server A 2026-09-24).
func productConversationRuntimeWorkspace(userID, selectedFolder string) string {
	ref := workspaceref.MustParse(filepath.ToSlash(strings.TrimSpace(selectedFolder)))
	if ref.IsEmpty() && !ref.IsUsersRoot() {
		return ""
	}
	if ref.HasOwner() {
		return ref.PhysicalKeepOwner(userID)
	}
	return agentProfileRuntimeWorkspace(userID, ref.Logical())
}

// isActiveWorkProjectWorkspace distinguishes an actual Crew or Code project
// from the product's landing/root workspace. Project-scoped tools must be absent on the
// landing chat: registering them there either fails immediately (share links,
// schedules) or gives the model tools that cannot operate without a project manifest.
func isActiveWorkProjectWorkspace(userID, workspacePath string) bool {
	canonical := canonicalChatHistoryWorkspacePath(userID, workspacePath)
	// Crew Run mode: a work project is a work project whoever owns it.
	// Strip any owner's physical prefix before the shape check, so a
	// reader turn in someone else's crew still counts as project-scoped
	// (tool registration, guards) rather than landing-chat-scoped.
	return isProjectWorkspacePath(canonical)
}

// providerOptionRuntimeOptions returns a copy of the runtime options the
// profile declares for the (provider, model) binding a turn resolved to —
// nil when the binding is not one of the profile's provider_options or
// declares none. These become LLMModel.Options, which the agent runtime
// already turns into provider call options (reasoning_effort and friends).
func providerOptionRuntimeOptions(runtime agentprofiles.RuntimePolicy, provider, modelID string) map[string]interface{} {
	for _, option := range runtime.ProviderOptions {
		if !strings.EqualFold(strings.TrimSpace(option.Provider), strings.TrimSpace(provider)) || !strings.EqualFold(strings.TrimSpace(option.ModelID), strings.TrimSpace(modelID)) {
			continue
		}
		if len(option.Options) == 0 {
			return nil
		}
		out := make(map[string]interface{}, len(option.Options))
		for k, v := range option.Options {
			out[k] = v
		}
		return out
	}
	return nil
}

func resolveProfileRuntimeModel(runtime agentprofiles.RuntimePolicy, requestedProvider, requestedModelID string) (string, string) {
	provider, modelID := strings.TrimSpace(runtime.Provider), strings.TrimSpace(runtime.ModelID)
	for _, option := range runtime.ProviderOptions {
		if option.Default {
			provider, modelID = strings.TrimSpace(option.Provider), strings.TrimSpace(option.ModelID)
			break
		}
	}
	requestedProvider = strings.TrimSpace(requestedProvider)
	requestedModelID = llmtypes.CurrentModelID(requestedProvider, requestedModelID)
	for _, option := range runtime.ProviderOptions {
		if !strings.EqualFold(requestedProvider, strings.TrimSpace(option.Provider)) {
			continue
		}
		if strings.EqualFold(requestedModelID, strings.TrimSpace(option.ModelID)) {
			return strings.TrimSpace(option.Provider), strings.TrimSpace(option.ModelID)
		}
		// option.ModelID is only this engine's own default model — Models is
		// the full curated list a turn may request within it (ProviderOption's
		// own doc comment: "narrows ... the server's accepted model_id to
		// exactly these ids"). Missing this fell through to the profile's
		// unrelated default provider option below, discarding both the
		// requested provider AND model. Caught live: switching a product's
		// composer from Luna to Sol (both codex-cli) silently
		// ran the next turn on claude-code with no prior conversation context.
		for _, id := range option.Models {
			if strings.EqualFold(requestedModelID, strings.TrimSpace(id)) {
				return strings.TrimSpace(option.Provider), requestedModelID
			}
		}
		if len(option.Models) == 0 && providerOffersModel(option.Provider, requestedModelID) {
			return strings.TrimSpace(option.Provider), requestedModelID
		}
		// Pi and Cursor run models their account lists, which are never in a curated list: the same rule
		// as providerOptionOffersModel. Without it the turn fell back to the profile's default provider while still
		// carrying the Pi account: "provider connection does not match selected provider" (server B 2026-10-08 and
		// 2026-10-09, PLAT-770). The account's own allowed models are enforced when the turn runs.
		if accountListedModel(option.Provider, requestedModelID) {
			return strings.TrimSpace(option.Provider), requestedModelID
		}
	}
	return provider, modelID
}

// lookupAgentProfileDefinition returns the profile a request is bound to
// WITHOUT running its runtime initializer and without mutating the request.
//
// resolveAgentProfileForQuery is not a resolver: it calls
// agentProfiles.Initialize, which for a product like Video Studio seeds the
// workspace, writes a plan refresh, initializes the workflow DB, and runs
// productdeps.Ensure (which can shell out to `npx skills add`). It also rewrites
// the request's provider, model, skills, and secrets. That is correct once per
// turn and wrong for a caller that only needs to read the declared surface —
// delegation ran the whole initializer again for every sub-agent.
//
// Use this wherever the profile is being consulted rather than entered. It
// keeps the same authorization boundary: Resolve is what enforces ownership of
// a non-built-in profile.
func (api *StreamingAPI) lookupAgentProfileDefinition(ctx context.Context, req *QueryRequest, userID string) (*resolvedAgentProfile, error) {
	profileID := strings.TrimSpace(req.AgentProfileID)
	if profileID == "" {
		return nil, nil
	}
	if api.agentProfiles == nil {
		return nil, fmt.Errorf("agent profiles are unavailable")
	}
	profile, err := api.agentProfiles.Resolve(profileID, req.AgentProfileVersion, userID)
	if err != nil {
		return nil, err
	}
	if !userAllowedProduct(GetUserFromContext(ctx), profile.Product) || !canUseCapLayerProfile(ctx, profile.ID) {
		return nil, fmt.Errorf("you don't have access to the %q product", profile.Product)
	}
	return &resolvedAgentProfile{Definition: profile.ForProducts(builderProductSelection(GetUserFromContext(ctx)))}, nil
}

func (api *StreamingAPI) resolveAgentProfileForQuery(ctx context.Context, req *QueryRequest, userID, sessionID string) (*resolvedAgentProfile, error) {
	// Admission and Crew lookups run in here; a slow one was invisible in the logs (PLAT-746-171), so say so.
	// Each step's time is logged with a slow lookup: one large Crew took 5-6 s here on every turn while a larger one
	// elsewhere took under 1 s, and the total alone could not say which step (PLAT-856).
	started := time.Now()
	last := started
	steps := []string{}
	mark := func(name string) {
		now := time.Now()
		steps = append(steps, fmt.Sprintf("%s:%d", name, now.Sub(last).Milliseconds()))
		last = now
	}
	defer func() {
		if elapsed := time.Since(started); elapsed >= 500*time.Millisecond {
			mark("rest")
			log.Printf("[PROFILE_RESOLVE] slow session=%s elapsed_ms=%d steps_ms=%s", sessionID, elapsed.Milliseconds(), strings.Join(steps, ","))
		}
	}()
	profileID := strings.TrimSpace(req.AgentProfileID)
	if profileID == "" {
		if req.AgentProfileVersion != 0 || strings.TrimSpace(req.AgentProfileContext.ProjectTitle) != "" || strings.TrimSpace(req.AgentProfileContext.WorkspaceDescription) != "" {
			return nil, fmt.Errorf("agent_profile_id is required when agent profile fields are provided")
		}
		return nil, nil
	}
	if api.agentProfiles == nil {
		return nil, fmt.Errorf("agent profiles are unavailable")
	}
	if req.AgentMode != "multi-agent" {
		return nil, fmt.Errorf("agent profiles currently require agent_mode=multi-agent")
	}

	// Resolve before validating workspace/project fields: a global-scoped
	// global profile has no single project workspace, so whether
	// those fields are required at all depends on what this profile declares.
	profile, err := api.agentProfiles.Resolve(profileID, req.AgentProfileVersion, userID)
	if err != nil {
		return nil, err
	}
	if !userAllowedProduct(GetUserFromContext(ctx), profile.Product) || !canUseCapLayerProfile(ctx, profile.ID) {
		return nil, fmt.Errorf("you don't have access to the %q product", profile.Product)
	}
	mark("profile")
	isGlobalScope := profile.EffectiveScope() == agentprofiles.ProfileScopeGlobal
	// On bot_route turns (Slack/schedules), product admission above already verified
	// access to profile.Product; resolve builder feature selection for the chat's
	// owner so Definition.ResolvedFeatures does not flip and restart the CLI (#4560).
	productClaims := GetUserFromContext(ctx)
	if productClaims != nil && productClaims.Provider == "bot_route" && strings.TrimSpace(userID) != "" {
		productClaims = &UserClaims{UserID: userID}
	}
	profile = profile.ForProducts(builderProductSelection(productClaims))
	if profile.ID == caplayerproduct.ProfileID {
		// Vault has no project manifest that copies an installation default.
		// Use the same configured/ready defaults served by the Models panel;
		// resolveProfileRuntimeModel still preserves an explicit valid selection.
		profile = profileWithProductDefault(ctx, profile)
	}

	selectedFolder := strings.TrimSpace(req.SelectedFolder)
	if isGlobalScope && selectedFolder == "" {
		// "Chats" is the same alias agentProfileRuntimeWorkspace already
		// rewrites to perUserChatsFolderFor(userID) -- the exact folder a
		// profile-less multi-agent turn already uses today.
		selectedFolder = "Chats"
	}
	// Crew Run mode resolves the binding before folder validation: a
	// reader's folder is another owner's physical crew root, which the
	// ownership check in cleanAgentProfileWorkspace must keep rejecting
	// for every path except the freshly verified binding root.
	crewOwned := true
	crewRoot := ""
	folderForClean := selectedFolder
	if strings.EqualFold(strings.TrimSpace(profile.ID), crewProfileID) {
		conversationKey := strings.TrimSpace(req.AgentProfileConversationKey)
		if conversationKey == "" {
			return nil, fmt.Errorf("agent_profile_conversation_key is required for Work")
		}
		crew, crewErr := resolveCrewProjectBinding(ctx, userID, profile, conversationKey, selectedFolder)
		if crewErr != nil {
			return nil, fmt.Errorf("resolve Work workspace: %w", crewErr)
		}
		crewOwned = crew.OwnedByCaller
		crewRoot = crew.Binding.WorkspacePath
		// The crew's "Native agent tools" switch. Resolve returned a copy, so
		// this changes only this request's profile; the session key hashes the
		// definition, so toggling relaunches the coding CLI. Owners only:
		// readers keep AgentWorks-only tools. Hybrid needs an allowlist tool
		// policy (agentprofiles validation); the switch is on by default, so a
		// profile without one keeps AgentWorks-only tools instead of failing.
		applyCrewNativeToolPolicy(&profile, crewProjectOwnedByCaller(userID, crewRoot), crew.Binding.ProjectNativeAgentTools)
		if !crewOwned {
			// The client may still send the old spelling of a migrated crew (PLAT-442 step 4): same crew when
			// the alias resolver says so, and the verified binding root is what the turn runs in.
			if canonicalCrewWorkspaceRoot(selectedFolder) != canonicalCrewWorkspaceRoot(crewRoot) && !workspacePathsMatchForUser(userID, selectedFolder, crewRoot) {
				return nil, fmt.Errorf("Work conversation does not match the selected session")
			}
			folderForClean = crewRoot
		}
		mark("crew_binding")
	}
	workspacePath, err := cleanAgentProfileWorkspace(folderForClean, userID)
	if err != nil {
		// The verified non-owned binding root is the one cross-owner path
		// a turn may address; its shape was verified by the projects-root
		// scan that produced it.
		if crewRoot == "" || !isProjectWorkspacePath(folderForClean) || !workspacePathsMatchForUser(userID, folderForClean, crewRoot) {
			return nil, err
		}
		workspacePath = strings.Trim(filepath.ToSlash(strings.TrimSpace(folderForClean)), "/")
	}
	req.SelectedFolder = workspacePath
	if isProjectProfileID(profile.ID) && crewOwned {
		if !workspacePathsMatchForUser(userID, crewRoot, workspacePath) {
			return nil, fmt.Errorf("%s conversation does not match the selected session", profile.Name)
		}
		// A Crew at the shared root (or reached by an old spelling of a migrated one) runs in the root the
		// binding verified, never in the spelling the client happened to send.
		workspacePath = crewTurnWorkspace(context.Background(), userID, workspacePath, crewRoot)
		req.SelectedFolder = workspacePath
	}
	mark("workspace")

	var publication *publishedProject
	if isProjectProfileID(profile.ID) {
		agentID := publicationAgentID(req.AgentProfileConversationKey)
		if agentID != "" && !crewOwned {
			return nil, fmt.Errorf("Open a published agent from a project you may build. Use the shared dashboard for Run work.")
		}
		publication, err = readPublishedAgent(ctx, agentProfileRuntimeWorkspace(userID, workspacePath), agentID)
		if err != nil {
			return nil, err
		}
		if agentID != "" && publication == nil {
			return nil, fmt.Errorf("This published agent is unavailable. Choose one from the project's Agents list.")
		}
		if publication != nil {
			ctx = context.WithValue(ctx, publicationExecutionKey{}, publication)
			req.Provider, req.ModelID, req.ConnectionID = publication.Provider, publication.ModelID, publication.ConnectionID
		}
	}
	mark("publication")

	promptContext := req.AgentProfileContext
	promptContext.ProjectTitle = strings.TrimSpace(promptContext.ProjectTitle)
	if promptContext.ProjectTitle == "" {
		if isGlobalScope {
			// A global profile has no per-turn project; its own declared Name
			// is the only sensible constant "title" for its prompt context.
			promptContext.ProjectTitle = profile.Name
		} else {
			return nil, fmt.Errorf("agent_profile_context.project_title is required")
		}
	}
	slashCommand := isSlashCommandQuery(req.Query)
	turnLocalTime := ""
	if strings.TrimSpace(promptContext.LocalDateTime) == "" {
		// Date-only context stays stable across turns so no template can bust
		// the prompt cache on every minute boundary; wall-clock time goes in the
		// trailing turn context block so agents still know the time of day.
		now := time.Now()
		_, offsetSeconds := now.Zone()
		offsetSign := "+"
		if offsetSeconds < 0 {
			offsetSign = "-"
			offsetSeconds = -offsetSeconds
		}
		promptContext.LocalDateTime = fmt.Sprintf("%s (UTC%s%02d:%02d)", now.Format("Monday, 2 January 2006"), offsetSign, offsetSeconds/3600, (offsetSeconds%3600)/60)
		turnLocalTime = formatTurnLocalTime(now)
	}
	// Product prompt variables are computed here from trusted state; never
	// from the request body.
	promptContext.Product = nil
	identityKey := ""
	// A Crew that moved keeps its session id, but the folder guard left by its last turn still names the old folder, so
	// the prompt-variable read of its product.json below was refused ("ACCESS DENIED ... Writable folders: _users/...",
	// server B 2026-10-05, first chat after a Crew move). The turn's real guard is set later in this request; until then
	// the session may only READ the folder this turn was verified to run in.
	if isProjectProfileID(profile.ID) && strings.TrimSpace(sessionID) != "" && strings.TrimSpace(workspacePath) != "" {
		pinReadOnlyUnlessGuardCovers(sessionID, strings.TrimSuffix(workspacePath, "/")+"/")
	}
	if productVars, err := api.agentProfiles.PromptVariables(ctx, profile.ID, agentprofiles.RuntimeContext{
		UserID: userID, SessionID: sessionID, WorkspacePath: workspacePath,
	}); err != nil {
		return nil, fmt.Errorf("agent profile %q prompt variables: %w", profile.ID, err)
	} else if len(productVars) > 0 {
		promptContext.Product = productVars
		identityKey = productVars["WORK_IDENTITY_KEY"]
	}
	mark("prompt_vars")
	// When others ask (owner, 5 Nov): another person's ask of this agent gets a note for this turn only. It goes at the
	// start of the person's message, not the system prompt, so the cached prompt stays the same (owner, 28 Nov).
	othersAsking := ""
	tabOwner := userID
	if isProjectProfileID(profile.ID) {
		agentOwner := userID
		if !crewOwned {
			agentOwner = firstNonEmptyTrimmed(ownerOfCrewProjectID(crewResourceProjectID(req.AgentProfileConversationKey)), resolveProjectOwner(ctx, crewRoot))
		}
		if strings.TrimSpace(agentOwner) != "" {
			tabOwner = agentOwner
		}
		othersAsking = whenOthersAskForTurn(ctx, req, userID, agentOwner, strings.TrimSpace(req.AgentProfileConversationKey), sessionID)
		if othersAsking != "" && !strings.HasPrefix(req.Query, othersAsking+"\n\n") {
			req.Query = othersAsking + "\n\n" + req.Query
		}

	}
	if err := applyWorkspaceMemoryFeature(&profile); err != nil {
		return nil, err
	}
	rendered, err := agentprofiles.RenderPrompt(profile, promptContext)
	if err != nil {
		return nil, err
	}
	agentRole := ""
	var relationship agentRelationship
	chatSlack := ""
	chatGoogle := ""
	if profile.ID == workproduct.ProfileID {
		agentRole, relationship = agentRoleAndRelationship(ctx, tabOwner, profile.ID, req.AgentProfileConversationKey, workspacePath)
		// The chat's reply style is a standing rule of the chat, looked up from the
		// chat owner's tab list so another caller's turn does not drop it (#4560).
		// Its Replies settings are the chat owner's own, for all their chats (chat_replies_preferences.go).
		replyTab, replyTabFound := chatContextTabForSession(ctx, tabOwner, sessionID)
		sharedProject := projectAgentSession(req.AgentProfileConversationKey, sessionID)
		if replyTabFound && !sharedProject {
			chatSlack = strings.TrimSpace(replyTab.Identity.SlackConnectionID)
			chatGoogle = strings.TrimSpace(replyTab.Identity.GoogleConnectionID)
			replyTab.Identity = chatRepliesFor(ctx, tabOwner, replyTab.Identity)
			agentRole += chatReplyStylePrompt(replyTab.Identity)
		}
		rendered += agentRole
		identityKey += agentRole
		// The owner's own turn reads a Team-settings change made since its last one (crew_team_agent_notice.go).
		// Deliver one-time turn notices in the trailing turn context block rather than mutating the cached system prompt.
		if othersAsking == "" {
			if !slashCommand {
				if line := takeCrewTeamAgentNotice(sessionID); line != "" {
					req.Query = appendTurnContextNote(req.Query, line)
				}
			}
			// A fork's first turn learns it is a fork, not its parent.
			if line := defaultProductConversationRegistryStore().takeForkNote(ctx, userID, profile.ID, strings.TrimSpace(req.AgentProfileConversationKey)); line != "" {
				req.Query = line + "\n\n" + req.Query
			}
		}
		// The chat's rules are in its prompt (chat_reply_style.go); the message gets at most one short line: a due
		// reminder on the person's own app turn (chat_rules_reminder.go), or, on any other turn, that the rules don't apply.
		// A worker turn (worker_chats.go) gets its own line, whatever the chat's Replies rules.
		req.worker = nil
		if replyTabFound {
			if w, ok := workerTurnFor(ctx, tabOwner, sessionID, replyTab); ok {
				req.worker = &w
				req.Query = appendTurnContextNote(req.Query, workerTurnLine(w))
			}
		}
		if replyTabFound && !strings.Contains(req.Query, chatRepliesMarker) {
			attended := chatPersonAppTurn(ctx, req, sessionID)
			planTurn := isNativePlanTurnRequest(req)
			var recent []internalevents.Event
			recentLoaded := false
			recentEvents := func() []internalevents.Event {
				if !recentLoaded {
					recent, recentLoaded = api.eventStore.LastEventsRaw(sessionID, 200), true
				}
				return recent
			}
			reason := ""
			if attended && !planTurn && (chatNextStepsOn(replyTab.Identity) || normalizedUnrelatedAsk(replyTab.Identity)) && api.eventStore != nil {
				reason = chatRulesReminderReason(sessionID, req.Query, time.Now(), chatNextStepsOn(replyTab.Identity), recentEvents())
			}
			// A parent or worker chat is reminded of that link on any turn, only when it may have faded (compaction,
			// long break, every 20 turns), riding on the same one-line note (worker-parent-awareness spec, owner 14 Dec).
			relLine, relRole := relationship.reminderLine()
			relReason := ""
			if relLine != "" && api.eventStore != nil {
				relReason = relationshipReminderReason(sessionID, req.Query, time.Now(), recentEvents())
			}
			workerUnattended := !attended && req.worker == nil && strings.TrimSpace(req.AgentMessageInbox) == "" && replyTab.Identity.workerOn()
			note := chatRulesTurnNote(replyTab.Identity, attended, reason != "", workerUnattended, planTurn)
			if relReason != "" {
				if note == "" {
					note = chatRepliesMarker + " Reminder: " + relLine
				} else {
					note += " " + relLine
				}
				log.Printf("[CHAT_RULES] event=reminder session=%s kind=relationship role=%s reason=%s workers=%d attended=%t", sessionID, relRole, relReason, relationship.Workers, attended)
			}
			if note != "" {
				req.Query = strings.TrimRight(req.Query, "\n") + "\n\n" + note
				log.Printf("[CHAT_REPLIES] session=%s action=note attended=%t reminder=%q worker_card=%t plan_turn=%t", sessionID, attended, reason, workerUnattended, planTurn)
			}
		}
	}
	mark("render")
	if err := api.agentProfiles.Initialize(ctx, profile.ID, agentprofiles.RuntimeContext{
		UserID: userID, SessionID: sessionID, WorkspacePath: workspacePath,
	}); err != nil {
		return nil, fmt.Errorf("initialize agent profile %q: %w", profile.ID, err)
	}
	mark("initialize")
	req.AgentProfileID = profile.ID
	req.AgentProfileVersion = profile.Version
	if _, sharedPrompt := workflowkb.SharedConfig(fsutil.PromptDocsRoot(), workspacePath); sharedPrompt != "" {
		rendered += "\n\n" + sharedPrompt
	}
	req.AgentProfileContext = promptContext
	req.SelectedSkills = appendUniqueStrings(req.SelectedSkills, profile.Skills...)
	// The acting person's own Vault, as handleQuery admits it (projectSecretsOwner).
	secretsPerson := api.projectSecretsOwner(userID, workspacePath)
	turnSecretsOwner := api.turnSecretsOwner(sessionID, userID, workspacePath)
	runtimeWorkspace := agentProfileRuntimeWorkspace(userID, workspacePath)
	if profile.Runtime.Capabilities.Secrets != agentprofiles.CapabilityDisabled && !isGlobalScope && api.chatStore != nil && userID != "" {
		// A server Crew's vault is made on its first real turn before secrets/apps are read.
		api.ensureCrewVaultForTurn(ctx, workspacePath)
	}

	// Capture immutable inputs so parallel prep goroutines never touch *req.
	origSelectedGlobalSecrets := req.SelectedGlobalSecrets
	origProvider := req.Provider
	origModelID := req.ModelID
	origConnectionID := req.ConnectionID
	origReasoningEffort := req.ReasoningEffort
	origEnabledServers := append([]string(nil), req.EnabledServers...)

	requestHasExplicitModel := strings.TrimSpace(origProvider) != "" && strings.TrimSpace(origModelID) != ""
	resolvedModelProvider, resolvedModelID := resolveProfileRuntimeModel(profile.Runtime, origProvider, origModelID)
	if resolvedModelProvider != "" && resolvedModelID != "" && isGlobalScope && requestHasExplicitModel {
		resolvedModelProvider, resolvedModelID = origProvider, origModelID
	}
	rootProvider, rootModelID := origProvider, origModelID
	if resolvedModelProvider != "" && resolvedModelID != "" {
		rootProvider, rootModelID = resolvedModelProvider, resolvedModelID
	}
	if publication != nil {
		rootProvider, rootModelID = publication.Provider, publication.ModelID
	}

	var (
		// Branch 1: secrets selection, validation, and chat secret names
		selectedGlobalSecrets   = origSelectedGlobalSecrets
		secretsSelectionChanged bool
		secretsWorkspacePath    string
		secretsErr              error
		validateSecretErr       error
		chatSecrets             []string
		secretsMS               int64
		chatSecretsMS           int64

		// Branch 2: browser settings
		browserRequirement = profile.Runtime.Capabilities.Browser
		browserSettings    workspaceBrowserSettings
		hasBrowserSettings bool
		browserErr         error
		browserMS          int64

		// Branch 3: project instructions + publication instructions
		projectInstructions string
		instructionsMS      int64

		// Branch 4: model options, default connection, API keys, publication keys
		modelLLMOptions   map[string]interface{}
		modelConnectionID = origConnectionID
		resolvedKeys      *llm.ProviderAPIKeys
		modelKeysErr      error
		pubKeys           *llm.ProviderAPIKeys
		pubKeysErr        error
		modelKeysMS       int64

		// Branch 5: MCP selected servers
		mcpSelected    []string
		mcpInitialized bool
		mcpErr         error
		mcpMS          int64

		// Branch 6: Vault MCP connections
		connections   []string
		connectionsMS int64

		// Branch 7: root project instructions (AGENTS.md / CLAUDE.md)
		rootGuidance projectinstructions.RootResult
		rootInstrMS  int64
	)

	prepStart := time.Now()
	var prepWG sync.WaitGroup

	// Branch 1: secrets selection + admission validation + chatSecretNames
	prepWG.Add(1)
	go func() {
		defer prepWG.Done()
		sStart := time.Now()
		if profile.Runtime.Capabilities.Secrets == agentprofiles.CapabilityDisabled {
			// Product profiles may explicitly opt out of the shared secret runtime.
			// Clear the selection after saved chat configuration has been applied,
			// so a profile cannot inherit credentials accidentally.
			noGlobalSecrets := []string{}
			selectedGlobalSecrets = &noGlobalSecrets
			secretsSelectionChanged = true
		} else if !isGlobalScope && api.chatStore != nil && userID != "" {
			// Only the Vault secrets the product's runtime manifest selects enter the
			// coding-agent environment, lent by the project's owner.
			selectedGlobals, globalSecretErr := productSelectedGlobalSecrets(ctx, profile.ID, workspacePath)
			if globalSecretErr != nil {
				if _, selectedAccountUnavailable := globalSecretErr.(githubProjectSelectionError); selectedAccountUnavailable {
					secretsErr = globalSecretErr
					secretsMS = time.Since(sStart).Milliseconds()
					return
				}
				log.Printf("[SECRETS] Failed to read product secret selection for %s (%s): %v", userID, workspacePath, globalSecretErr)
				noGlobalSecrets := []string{}
				selectedGlobalSecrets = &noGlobalSecrets
				secretsSelectionChanged = true
			} else {
				selectedGlobalSecrets = selectedGlobals
				secretsSelectionChanged = true
				if len(*selectedGlobals) > 0 {
					secretsWorkspacePath = runtimeWorkspace
				}
			}
		}
		// The selected secrets are checked against the acting person, as the turn's SECRET_* are resolved.
		validateSecretErr = validateWorkspaceSecretSelection(ctx, turnSecretsOwner, workspacePath, selectedGlobalSecrets)
		secretsMS = time.Since(sStart).Milliseconds()
		if validateSecretErr != nil {
			return
		}
		csStart := time.Now()
		chatSecrets = api.chatSecretNames(ctx, userID, &QueryRequest{
			SelectedFolder:        workspacePath,
			SelectedGlobalSecrets: selectedGlobalSecrets,
		})
		chatSecretsMS = time.Since(csStart).Milliseconds()
	}()

	// Branch 2: browser settings
	if browserRequirement != agentprofiles.CapabilityDisabled && isProjectWorkspacePath(workspacePath) {
		prepWG.Add(1)
		go func() {
			defer prepWG.Done()
			bStart := time.Now()
			browserSettings, browserErr = readWorkspaceBrowserSettings(ctx, runtimeWorkspace)
			hasBrowserSettings = true
			browserMS = time.Since(bStart).Milliseconds()
		}()
	}

	// Branch 3: PROJECT_INSTRUCTIONS.md + publication instructions
	if (!isGlobalScope && isProjectProfileID(profile.ID)) || publication != nil {
		prepWG.Add(1)
		go func() {
			defer prepWG.Done()
			iStart := time.Now()
			var sb strings.Builder
			if !isGlobalScope && isProjectProfileID(profile.ID) {
				file := runtimeWorkspace + "/" + projectinstructions.FileName
				instructionsCtx := ctx
				if publication != nil && publication.AgentID != "" {
					instructionsCtx = contextWithoutPublication(ctx)
				}
				if content, found, err := readFileFromWorkspace(instructionsCtx, file); err != nil {
					log.Printf("[PROJECT INSTRUCTIONS] Failed to read %s: %v", file, err)
				} else if found {
					sb.WriteString(projectinstructions.Section(content))
				}
			}
			if publication != nil {
				for _, name := range []string{projectinstructions.FileName} {
					if publication.AgentID == "" && name == projectinstructions.FileName {
						continue
					}
					if content, found, err := readFileFromWorkspace(ctx, publication.sourceRoot()+"/"+name); err == nil && found && strings.TrimSpace(content) != "" {
						sb.WriteString("\n\n## Published agent instructions (" + name + ")\n" + projectinstructions.SourceSection(name, content))
					}
				}
			}
			projectInstructions = sb.String()
			instructionsMS = time.Since(iStart).Milliseconds()
		}()
	}

	// Branch 4: model options, default account, API keys, and publication keys
	if (resolvedModelProvider != "" && resolvedModelID != "") || publication != nil {
		prepWG.Add(1)
		go func() {
			defer prepWG.Done()
			mStart := time.Now()
			if resolvedModelProvider != "" && resolvedModelID != "" {
				modelLLMOptions = providerOptionRuntimeOptions(profile.Runtime, resolvedModelProvider, resolvedModelID)
				if effort := strings.TrimSpace(origReasoningEffort); effort != "" {
					if modelLLMOptions == nil {
						modelLLMOptions = map[string]interface{}{}
					}
					modelLLMOptions["reasoning_effort"] = effort
				}
				// No account chosen: a person who added their own account for this provider uses it
				// (owner decision 2026-09-30), typed or not (owner, 4 Nov: agent messages and schedules use
				// the account the person selected too). Choosing an account, the server one included, wins.
				if publication == nil && strings.TrimSpace(modelConnectionID) == "" && !isGlobalScope {
					modelConnectionID = ownDefaultProviderAccountID(ctx, userID, resolvedModelProvider)
				}
				if strings.EqualFold(strings.TrimSpace(profile.Runtime.CredentialScope), agentprofiles.CredentialScopeGlobal) {
					// Some products intentionally use the server-wide coding-agent login.
					// Do not layer a previously saved project credential when the profile
					// makes that choice, or the effective account would disagree with the UI.
					resolvedKeys = MergedProviderAPIKeys(ctx)
				} else if api.chatStore != nil {
					keys, credentialErr := api.resolveEffectiveAPIKeys(ctx, userID, workspacePath, nil)
					if credentialErr != nil {
						modelKeysErr = credentialErr
						modelKeysMS = time.Since(mStart).Milliseconds()
						return
					}
					resolvedKeys = keys
				}
			}
			if publication != nil {
				pubKeys, pubKeysErr = api.connectionAPIKeys(ctx, providerAccountScope{Principal: publication.OwnerID, WorkspacePath: publication.Root, Product: publication.ProfileID}, publication.Provider, publication.ConnectionID)
			}
			modelKeysMS = time.Since(mStart).Milliseconds()
		}()
	}

	// Branch 5: MCP selected servers
	if !isGlobalScope && agentprofiles.HasFeature(profile, "mcp") {
		prepWG.Add(1)
		go func() {
			defer prepWG.Done()
			mcpStart := time.Now()
			mcpSelected, mcpInitialized, mcpErr = productSelectedServers(ctx, profile.ID, workspacePath)
			mcpMS = time.Since(mcpStart).Milliseconds()
		}()
	}

	// Branch 6: Vault MCP connections
	if isProjectProfileID(profile.ID) {
		prepWG.Add(1)
		go func() {
			defer prepWG.Done()
			cStart := time.Now()
			connections = chatMCPConnections(ctx, profile.ID, secretsPerson, workspacePath)
			connectionsMS = time.Since(cStart).Milliseconds()
		}()
	}

	// Branch 7: root project instructions (AGENTS.md / CLAUDE.md)
	if !isGlobalScope && isProjectProfileID(profile.ID) {
		prepWG.Add(1)
		go func() {
			defer prepWG.Done()
			rStart := time.Now()
			rg, err := resolveRootProjectInstructions(ctx, userID, workspacePath, publication, rootProvider, rootModelID)
			if err != nil {
				// Imported AGENTS.md/CLAUDE.md are optional guidance: an unreadable file (an offline laptop folder, a
				// permission blip) must not stop every chat in the Crew. Log it once per turn, no content, and go on.
				log.Printf("[PROJECT_INSTRUCTIONS] workspace=%q provider=%q root guidance skipped: %v", workspacePath, rootProvider, err)
				rg = projectinstructions.RootResult{}
			}
			rootGuidance = rg
			rootInstrMS = time.Since(rStart).Milliseconds()
		}()
	}

	prepWG.Wait()
	prepWallMS := time.Since(prepStart).Milliseconds()
	prepSerialSumMS := secretsMS + browserMS + instructionsMS + modelKeysMS + mcpMS + connectionsMS + rootInstrMS + chatSecretsMS
	steps = append(steps,
		fmt.Sprintf("prep_wall:%d", prepWallMS),
		fmt.Sprintf("prep_sum:%d", prepSerialSumMS),
		fmt.Sprintf("secrets:%d", secretsMS),
		fmt.Sprintf("browser:%d", browserMS),
		fmt.Sprintf("instructions:%d", instructionsMS),
		fmt.Sprintf("model_keys:%d", modelKeysMS),
		fmt.Sprintf("mcp:%d", mcpMS),
		fmt.Sprintf("connections:%d", connectionsMS),
		fmt.Sprintf("root_instructions:%d", rootInstrMS),
		fmt.Sprintf("chat_secrets:%d", chatSecretsMS),
	)
	last = time.Now()
	if savedMS := prepSerialSumMS - prepWallMS; prepWallMS >= 100 || savedMS >= 50 {
		log.Printf("[QUERY_PREP] session=%s stage=profile wall_ms=%d serial_sum_ms=%d saved_ms=%d secrets_ms=%d browser_ms=%d instructions_ms=%d model_keys_ms=%d mcp_ms=%d connections_ms=%d root_instructions_ms=%d chat_secrets_ms=%d",
			sessionID, prepWallMS, prepSerialSumMS, savedMS, secretsMS, browserMS, instructionsMS, modelKeysMS, mcpMS, connectionsMS, rootInstrMS, chatSecretsMS)
	}

	// Enforce deterministic original error priority before mutating *req.
	if secretsErr != nil {
		return nil, secretsErr
	}
	if browserErr != nil {
		return nil, fmt.Errorf("read project browser settings: %w", browserErr)
	}
	if modelKeysErr != nil {
		return nil, fmt.Errorf("load agent profile %s credential: %w", resolvedModelProvider, modelKeysErr)
	}
	if mcpErr != nil {
		return nil, fmt.Errorf("load product MCP selection: %w", mcpErr)
	}
	if validateSecretErr != nil {
		return nil, validateSecretErr
	}
	if pubKeysErr != nil {
		return nil, pubKeysErr
	}

	if secretsSelectionChanged {
		req.SelectedGlobalSecrets = selectedGlobalSecrets
	}
	if secretsWorkspacePath != "" {
		req.secretsWorkspacePath = secretsWorkspacePath
	}
	if hasBrowserSettings {
		req.BrowserMode = browserSettings.runtimeMode()
		req.BrowserAlsoModes = append([]string(nil), browserSettings.AlsoModes...)
		if browserSettings.Mode == "" {
			log.Printf("[BROWSER_CONFIGURATION] session=%s workspace=%s unavailable_choice=true chat_browser_tools=false", sessionID, workspacePath)
		}
		req.CdpPort, req.resolvedCDPPorts, req.resolvedCDPEntries = nil, nil, nil
		if browser.CDPEnabled() && browserSettings.allowsMode("cdp") {
			entries := browserSettings.cdpEntries()
			ports := browserSettings.allCDPPorts()
			req.resolvedCDPEntries = entries
			req.resolvedCDPPorts = ports
			if len(ports) > 0 {
				port := ports[0]
				req.CdpPort = &port
			}
		}
	}
	if browserRequirement == agentprofiles.CapabilityRequired || browserRequirement == agentprofiles.CapabilityPreferred || browserRequirement == agentprofiles.CapabilityOptional {
		// Agent profiles declare browser capability once. The generic chat
		// runtime then registers AgentWorks' managed agent_browser tool and
		// attaches its shared built-in skill; product code must not duplicate
		// either implementation.
		browserEnabled := req.BrowserMode != "none"
		req.EnableBrowserAccess = &browserEnabled
		if strings.TrimSpace(req.BrowserMode) == "" {
			req.BrowserMode = browser.DefaultMode()
		}
	}
	if resolvedModelProvider != "" && resolvedModelID != "" {
		req.Provider = resolvedModelProvider
		req.ModelID = resolvedModelID
		req.ConnectionID = modelConnectionID
		req.LLMConfig = &orchestrator.LLMConfig{Primary: orchestrator.LLMModel{Provider: resolvedModelProvider, ModelID: resolvedModelID, Options: modelLLMOptions, ConnectionID: req.ConnectionID}}
		req.LLMConfigSource = llmConfigSourceAgentProfile
	}
	if strings.TrimSpace(req.SessionTitle) == "" {
		req.SessionTitle = promptContext.ProjectTitle
	}
	selectedServers := origEnabledServers
	ownerTypedTurn := othersAsking == "" && personTypedChatTurn(ctx, *req, sessionID, false)
	activeChatSlack := ""
	if chatSlack != "" {
		// The chat's own Slack workspace (#7326) replaces the project's on turns its owner typed here.
		if !ownerTypedTurn {
			log.Printf("[SLACK_ACCOUNTS] event=chat_choice_skipped session=%s account=%s reason=not_owner_typed_turn triggered_by=%q", sessionID, chatSlack, req.TriggeredBy)
		} else {
			activeChatSlack = chatSlack
		}
	}
	common.SetSessionSlackConnection(sessionID, activeChatSlack)
	activeChatGoogle := ""
	if chatGoogle != "" {
		// The chat's own Google account (#7447) replaces the project's on turns its owner typed here.
		if !ownerTypedTurn {
			log.Printf("[GOOGLE_ACCOUNTS] event=chat_choice_skipped session=%s account=%s reason=not_owner_typed_turn triggered_by=%q", sessionID, chatGoogle, req.TriggeredBy)
		} else {
			activeChatGoogle = chatGoogle
			log.Printf("[GOOGLE_ACCOUNTS] event=chat_choice_turn session=%s account=%s reason=applied", sessionID, chatGoogle)
			if req.notificationItemWorkspace == "" && workspacePath != "" {
				req.notificationItemWorkspace = personalConnectionItemRoot(tabOwner, workspacePath)
			}
			req.notificationMailConnectionID = activeChatGoogle
		}
	}
	common.SetSessionGoogleConnection(sessionID, activeChatGoogle)
	if mcpInitialized && activeChatSlack != "" {
		swapped, replaced, reason := chatSlackSelection(mcpSelected, activeChatSlack, func(id string) string { return vaultConnectionProvider(ctx, id) })
		log.Printf("[SLACK_ACCOUNTS] event=chat_choice_turn session=%s account=%s replaced=%d reason=%s", sessionID, activeChatSlack, replaced, reason)
		mcpSelected = swapped
	} else if mcpInitialized && othersAsking == "" && userID != "" && workspacePath != "" && vaultConfigured() {
		// Apply the user's personal all-projects Slack default or per-project off/override (#7447)
		// on chosen-apps-only projects too; automatic-apps projects resolve it in vault_app_changes.go.
		if slices.Contains(mcpSelected, mcpclient.NoServers) {
			if ownSlacks, err := ownVaultSlacks(ctx, userID); err == nil && len(ownSlacks) > 0 {
				activeID, _, _, isOff := resolvePersonalSlackForProject(ctx, userID, workspacePath, mcpSelected, true, ownSlacks)
				if isOff {
					filtered := make([]string, 0, len(mcpSelected))
					for _, s := range mcpSelected {
						if cid, ok := strings.CutPrefix(vaultSelectionName(s), "vault_"); ok && vaultConnectionProvider(ctx, cid) == "slack" {
							continue
						}
						filtered = append(filtered, s)
					}
					mcpSelected = filtered
				} else if activeID != "" && !containsExactString(mcpSelected, vaultServerName(activeID)) {
					swapped, _, _ := chatSlackSelection(mcpSelected, activeID, func(id string) string { return vaultConnectionProvider(ctx, id) })
					mcpSelected = swapped
				}
			}
		}
	}
	if mcpInitialized {
		selectedServers = mcpSelected
		req.EnabledServers = append([]string(nil), mcpSelected...)
		req.Servers = nil
	}
	if !slashCommand {
		if turnLocalTime != "" {
			req.Query = appendTurnContextNote(req.Query, turnLocalTime)
		}
		if skippedNote := takeCrewSkippedSecretsNote(sessionID, ctx, turnSecretsOwner, workspacePath, req.SelectedGlobalSecrets); skippedNote != "" {
			// Caller-specific note goes in the trailing turn context block (once per missing-secret set)
			// so block 0 of the system prompt stays cached across callers without growing history.
			req.Query = appendTurnContextNote(req.Query, skippedNote)
		}
		if profile.ID == workproduct.ProfileID && othersAsking == "" && chatPersonAppTurn(ctx, req, sessionID) {
			chatKey := strings.TrimSpace(req.AgentProfileConversationKey)
			projectID := crewResourceProjectID(chatKey)
			if note, inboxes := openNeedsYouReminderForChat(ctx, tabOwner, projectID, chatKey, sessionID); note != "" {
				req.Query = appendTurnContextNote(req.Query, note)
				log.Printf("[NEEDS_YOU] event=reply_reminder session=%s project=%s user=%s cards=%d inboxes=%s", sessionID, projectID, tabOwner, len(inboxes), strings.Join(inboxes, ","))
			}
		}
	}
	knowledgeKey := knowledgeRuntimeConfigKey(workspacePath)
	if publication != nil {
		req.Provider, req.ModelID, req.ConnectionID = publication.Provider, publication.ModelID, publication.ConnectionID
		if req.LLMConfig != nil {
			req.LLMConfig.Primary.Provider = publication.Provider
			req.LLMConfig.Primary.ModelID = publication.ModelID
			req.LLMConfig.Primary.ConnectionID = publication.ConnectionID
		}
		resolvedKeys = pubKeys
		identityKey += ":published:" + publication.Revision
		rendered += "\n\n" + publishedSourceNotice + "\nThis published agent saves working data under " + publication.runtimeRoot() + ". AGENTWORKS_PUBLICATION_SOURCE and AGENTWORKS_PUBLICATION_RUNTIME name its source and working-data directories in scripts."
		if publishedBuilderHandoff(req, !crewOwned) {
			rendered += "\n\nPrivate Builder handoff summary:\n" + publicationHistorySummary(publication)
		}
	}
	rootInstructionKey := ""
	if !isGlobalScope && isProjectProfileID(profile.ID) {
		rootInstructionKey = rootGuidance.Key
		// Shared Crew rules stay last, after imported root guidance.
		projectInstructions = strings.TrimSpace(rootGuidance.Section + "\n\n" + projectInstructions)
		// The Team's shared agents go last, fixed for the session; changes come as a Team update line in the turn (#8197).
		if chatKey := strings.TrimSpace(req.AgentProfileConversationKey); profile.ID == workproduct.ProfileID && chatKey != "" {
			section, update := sharedAgentsForTurn(ctx, tabOwner, chatKey, sessionID)
			if section != "" {
				projectInstructions = strings.TrimSpace(projectInstructions + "\n\n" + section)
			}
			if update != "" {
				req.Query = appendTurnContextNote(req.Query, update)
			}
		}
	}
	return &resolvedAgentProfile{Definition: profile, Publication: publication, Prompt: rendered, AgentRolePrompt: agentRole, APIKeys: resolvedKeys, SelectedServers: selectedServers, IdentityKey: identityKey, KnowledgeKey: knowledgeKey, ProjectInstructions: projectInstructions, ProjectInstructionSourcesKey: rootInstructionKey,
		ChatConnections: connections, ChatSecrets: chatSecrets}, nil
}

// chatSecretNames lists the secrets the turn will expose to the coding CLI, by name only.
func (api *StreamingAPI) chatSecretNames(ctx context.Context, userID string, req *QueryRequest) []string {
	if req == nil {
		return nil
	}
	var names []string
	for _, secret := range api.mergeGlobalSecretsFor(ctx, api.projectSecretsOwner(userID, req.SelectedFolder), req.SelectedGlobalSecrets) {
		names = append(names, secret.Name)
	}
	return names
}

// chatMCPConnections are the chat's own connections, resolved exactly as the
// query path adds them to the turn: the Crew's or Code's attached servers. Each
// carries whether its sign-in is done: a server added but not signed in starts
// with no tools, so the chat's retained CLI must relaunch again when the sign-in
// finishes (same list of names, different state), not only when a server is
// added. Without that the CLI kept the tool-less server and the agent said the
// connection was fine but had no tools (server A, SDE private, Notion, 2026-09-30).
// lastChatMCPConnections remembers each user's last successful Vault MCP server list
// so a transient Vault error does not emit "vault-unavailable" and restart warm CLIs (#4560).
var lastChatMCPConnections sync.Map // userID -> []string

func chatMCPConnections(ctx context.Context, profileID, userID, selectedFolder string) []string {
	if !isProjectProfileID(profileID) {
		return nil
	}
	rows, err := vaultServersFor(ctx, userID)
	if err != nil {
		if prev, ok := lastChatMCPConnections.Load(userID); ok {
			return append([]string(nil), prev.([]string)...)
		}
		return []string{"vault-unavailable"}
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, vaultServerName(row.ID)+"#active")
	}
	lastChatMCPConnections.Store(userID, append([]string(nil), out...))
	return out
}

func profileRuntimeEventType(event any) string {
	if typed, ok := event.(unifiedevents.EventData); ok {
		if eventType := strings.TrimSpace(string(typed.GetEventType())); eventType != "" {
			return eventType
		}
	}
	if payload, ok := event.(map[string]interface{}); ok {
		if eventType, _ := payload["type"].(string); strings.TrimSpace(eventType) != "" {
			return strings.TrimSpace(eventType)
		}
	}
	return "agent_profile_event"
}

// emitAgentProfileEvent records an agent-profile-emitted event for this
// session's stream.
//
// event should be a value implementing unifiedevents.EventData -- a real
// struct from a schema-gen-registered event package (e.g.
// orchestrator_events.PresentationUpdatedEvent), not a hand-built
// map[string]interface{}. A typed value is used directly as the
// AgentEvent.Data payload, so it serializes at the same nesting depth as
// every other typed event (tool_call_end, llm_generation_end, ...) and gets
// a real generated TypeScript interface via cmd/schema-gen instead of an
// `unknown`-typed blob the frontend has to defensively unwrap.
//
// The map[string]interface{} path still exists underneath for a caller that
// has no registered event type yet, but it comes at a real cost: schema-gen
// has no way to generate a shape for it, so consumers get no compile-time
// guarantee about what is inside, and it wraps one JSON level deeper
// (GenericEventData's own "data" field) than a typed event does. Prefer
// registering a real type (see docs/design/agent_tool_surface_single_source.md
// for why "declared once, consumed everywhere" beats "reconstructed per
// consumer").
func (api *StreamingAPI) emitAgentProfileEvent(sessionID string, event any) {
	if api.eventStore == nil {
		return
	}
	eventType := profileRuntimeEventType(event)
	now := time.Now()

	var data unifiedevents.EventData
	if typed, ok := event.(unifiedevents.EventData); ok {
		stampEventData(typed, now)
		data = typed
	} else {
		payload := map[string]interface{}{"event": event}
		if untyped, ok := event.(map[string]interface{}); ok {
			payload = untyped
		}
		data = &unifiedevents.GenericEventData{Data: payload}
	}

	api.eventStore.AddEvent(sessionID, internalevents.Event{
		ID:        fmt.Sprintf("profile_%s_%d", strings.ReplaceAll(eventType, ".", "_"), now.UnixNano()),
		Type:      eventType,
		Timestamp: now,
		SessionID: sessionID,
		Data: &unifiedevents.AgentEvent{
			Type: unifiedevents.EventType(eventType), Timestamp: now,
			Data: data,
		},
	})
}

// stampEventData gives a product tool's event a real timestamp when its
// embedded BaseEventData was left at zero. A zero inner timestamp sorted the
// event to the year 0001 when a persisted trace was merged back into a
// restored conversation, so a product's suggestion pills vanished after a
// reload because the event landed before the user's message instead of after
// its reply.
func stampEventData(data unifiedevents.EventData, now time.Time) {
	v := reflect.ValueOf(data)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return
	}
	base := v.Elem().FieldByName("BaseEventData")
	if !base.IsValid() {
		return
	}
	ts := base.FieldByName("Timestamp")
	if !ts.IsValid() || !ts.CanSet() {
		return
	}
	if current, ok := ts.Interface().(time.Time); ok && current.IsZero() {
		ts.Set(reflect.ValueOf(now))
	}
}

func (api *StreamingAPI) registerAgentProfileTools(registrar definitionToolRegistrar, gate *productToolGate, resolved *resolvedAgentProfile, userID, sessionID, workspacePath string, readOnly bool, req ...QueryRequest) error {
	if resolved == nil {
		return nil
	}
	if isProjectProfileID(resolved.Definition.ID) {
		if err := api.registerProjectTools(registrar, gate, userID, resolved.ToolCallerClaims); err != nil {
			return err
		}
	}
	for _, binding := range resolved.Definition.Tools {
		// Crew Run mode: readers keep caller-scoped factories
		// (custom commands) but lose crew mutations (identity,
		// project creation). The tool gate denies the same names
		// as a backstop.
		if readOnly && (binding.ID == "work.set-identity" || binding.ID == "work.create-project" || binding.ID == "code.create-project") {
			continue
		}
		tool, err := api.agentProfiles.BuildTool(binding, agentprofiles.ToolRuntimeContext{
			UserID: userID, SessionID: sessionID, WorkspacePath: workspacePath,
			Emit:         func(event any) { api.emitAgentProfileEvent(sessionID, event) },
			Presentation: binding.Presentation,
			Interaction:  binding.Interaction,
			Product:      resolved.Definition.Product,
		})
		if err != nil {
			return err
		}
		if binding.ID == "work.create-project" || binding.ID == "code.create-project" {
			continue
		}
		category := strings.TrimSpace(tool.Category)
		if category == "" {
			category = "agent_profile_tools"
		}
		// profile.tools is itself an explicit capability declaration. The
		// binding uses a factory id while tool_policy uses public tool names,
		// so admit the factory's resolved name instead of requiring products
		// to duplicate it in a second list that can drift out of sync.
		gate.Declare(tool.Name)
		if err := registrar.RegisterCustomTool(tool.Name, tool.Description, tool.Parameters, tool.Execute, category); err != nil {
			return fmt.Errorf("register profile tool %q: %w", tool.Name, err)
		}

	}
	activeWorkProject := isProjectProfileID(resolved.Definition.ID) && isActiveWorkProjectWorkspace(userID, workspacePath)
	if isProjectProfileID(resolved.Definition.ID) && agentprofiles.HasFeature(resolved.Definition, "attached-folders") {
		if err := api.registerWorkFolderTools(registrar, userID, sessionID); err != nil {
			return err
		}
	}
	// This chat's own send_message, kept so a fork made with a task is sent it the way messages action=ask sends.
	messages := &agentSendHolder{}
	workerSenders.Store(sessionID, messages)
	if activeWorkProject && agentprofiles.HasFeature(resolved.Definition, "workflow-references") {
		if err := api.registerWorkWorkflowReferenceTools(registrar, userID, sessionID, workspacePath, readOnly); err != nil {
			return err
		}
		// Run operations stay: the workflow side re-checks the caller's
		// own workflow access before anything runs.
		if err := api.registerCrewWorkflowRunTools(registrar, userID, sessionID, workspacePath); err != nil {
			return err
		}
		// Crew Run-mode readers never trigger other Crews or workflows.
		if !readOnly {
			gate.Declare("crew_workflow_files")
			callerAgentKey := ""
			if len(req) > 0 {
				callerAgentKey = strings.TrimSpace(req[0].AgentProfileConversationKey)
			}
			if err := api.registerCrewExecutableFileTools(registrar, userID, workspacePath, callerAgentKey); err != nil {
				return err
			}
			// Typed functions (PLAT-357): generated per-function tools for the
			// Crews/workflows tagged in this message or attached to the Crew.
			functionReq := QueryRequest{SelectedFolder: workspacePath}
			options := crewFunctionToolOptions{}
			if len(req) > 0 {
				functionReq.WorkflowContextPaths = req[0].WorkflowContextPaths
				options.InteractiveOwnCalls = publishedBuilderHandoff(&req[0], false)
			}
			if err := api.registerCrewFunctionToolSet(agentSendCaptureRegistrar{registrar, messages}, userID, sessionID, functionReq, crewTriggerLinkCaller(workspacePath), gate.Declare, options); err != nil {
				return err
			}
		}
	}
	// The chats (tabs) of one Code or Crew message each other as equal agents (PLAT-648, PLAT-861-262).
	if !readOnly && activeWorkProject && resolved.Definition.ID == crewProfileID {
		if err := api.registerCodeChatTools(registrar, gate, userID, sessionID, workspacePath, messages); err != nil {
			return err
		}
		// A Crew on the Mac linked to a server Crew uses that Crew's apps on the server (PLAT-856-493).
		if err := api.registerPairedServerAppTools(registrar, gate, userID, workspacePath); err != nil {
			return err
		}
		// A Mac project's owner reads and writes server projects' files as themselves (#3663).
		if err := api.registerServerProjectFilesTool(registrar, gate, userID, sessionID, workspacePath); err != nil {
			return err
		}
		if IsLocalMode() && len(req) > 0 && macBrainOwnerTurn(req[0]) {
			roots, found, err := crewStorageRoots(workspacePath)
			if err == nil && found && roots.Owner == userID {
				if err := registerMacBrainTools(registrar, gate, userID, roots.ID, workspacePath); err != nil {
					return err
				}
			}
		}
		// Hand off a fresh task to an online agent (#6721 v4).
		if err := api.registerHandOffTool(registrar, gate, userID, sessionID, workspacePath); err != nil {
			return err
		}
		// Multi-model inline discussion (/discuss, #7219).
		if err := api.registerDiscussTool(registrar, gate, userID, sessionID, workspacePath); err != nil {
			return err
		}
	}

	// The existing Ask read tool also resolves captured published dashboard
	// source. Ordinary native Crew chats retain their other tools and policy.
	if activeWorkProject && isProjectProfileID(resolved.Definition.ID) {
		gate.Declare(crewAskFilesToolName)
		if err := api.registerCrewAskFilesTool(registrar, userID, workspacePath); err != nil {
			return err
		}
	}
	// Someone using another user's Crew: a reader in their own chat, or a
	// guest whose call runs as the owner.
	if readOnly && activeWorkProject && isProjectProfileID(resolved.Definition.ID) {
		guest := ""
		if len(req) > 0 {
			guest = crewGuestCallerForTurn(req[0], userID)
		}
		// A Run-mode turn can link what it saved in the Crew's output folder.
		// A guest's free-text ask only reads, so it saves and links nothing.
		askReadOnly := len(req) > 0 && crewAskReadOnlyTurn(req[0], userID, readOnly)
		if !askReadOnly {
			if err := api.registerWorkShareLinkTool(registrar, userID, workspacePath, "outputs/"); err != nil {
				log.Printf("[CREW RUN MODE] No file link tool for %s: %v", workspacePath, err)
			}
		} else {
			gate.Declare("project_functions_list")
			if err := api.registerCrewFunctionTools(crewFunctionListOnlyRegistrar{registrar}, userID, sessionID, QueryRequest{SelectedFolder: workspacePath}, crewTriggerLinkCaller(workspacePath), nil); err != nil {
				return err
			}
			// The one way a non-owner acts: call a function the owner published (it runs with the owner's authority).
			gate.Declare(crewPublishedCallToolName)
			gate.Declare(crewPublishedGetToolName)
			callerID := guest
			if callerID == "" {
				callerID = userID
			}
			if err := api.registerCrewPublishedFunctionTools(registrar, callerID, sessionID, workspacePath); err != nil {
				return err
			}
		}
		// A reader or guest can reply within its existing conversation. This
		// does not grant permission to initiate work in another agent.
		messageReq := QueryRequest{SelectedFolder: workspacePath}
		if err := api.registerAgentMessagingTools(agentReplyOnlyRegistrar{registrar}, userID, sessionID, messageReq, crewTriggerLinkCaller(workspacePath), gate.Declare); err != nil {
			return err
		}
		if guest != "" && !askReadOnly {
			// Isolated function guests may report progress on the invocation
			// they received, while result completion remains platform-owned.
			gate.Declare("report_function_progress")
			if err := api.registerCrewFunctionTools(crewFunctionResultOnlyRegistrar{registrar}, userID, sessionID, messageReq, crewTriggerLinkCaller(workspacePath), nil); err != nil {
				return err
			}
			// A shared caller's turn (a function call; a free-text ask only reads) uses the Crew with the owner's authority (856-59, owner
			// decision 2026-10-12): it may call the functions of other Crews and workflows. Defining or deleting functions
			// stays with the owner; the callee's own allowed-caller check and the depth limit still decide what it reaches.
			for _, name := range []string{"project_functions_list", "project_functions_call", "project_functions_get_call", "project_functions_reply"} {
				gate.Declare(name)
			}
			if err := api.registerCrewFunctionTools(crewFunctionCallOnlyRegistrar{registrar}, userID, sessionID, messageReq, crewTriggerLinkCaller(workspacePath), nil); err != nil {
				return err
			}
		}
	}
	// Signed-in preview links. A Code's links open for its owner only.
	if !readOnly && activeWorkProject && agentprofiles.HasFeature(resolved.Definition, "files") {
		if err := api.registerWorkShareLinkTool(registrar, userID, workspacePath); err != nil {
			return err
		}
	}
	if activeWorkProject && agentprofiles.HasFeature(resolved.Definition, "schedules") {
		if err := api.registerWorkScheduleTools(registrar, resolved.Definition.ID, userID, sessionID, workspacePath, readOnly); err != nil {
			return err
		}
	}
	if !readOnly && resolved.Definition.ID == knowledgebaseproduct.ProfileID {
		if err := api.registerBrainSecretsTool(registrar, userID); err != nil {
			return err
		}
	}
	if !readOnly && activeWorkProject && agentprofiles.HasFeature(resolved.Definition, "mcp") {
		if err := api.registerWorkMCPSelectionTool(registrar, userID, workspacePath); err != nil {
			return err
		}
	}
	if !readOnly && activeWorkProject && agentprofiles.HasFeature(resolved.Definition, "secrets") {
		if err := api.registerWorkGlobalSecretSelectionTool(registrar, userID, workspacePath); err != nil {
			return err
		}
	}
	if !readOnly && activeWorkProject && agentprofiles.HasFeature(resolved.Definition, "skills") {
		if err := api.registerWorkSkillSelectionTool(registrar, userID, workspacePath); err != nil {
			return err
		}
	}
	if activeWorkProject && agentprofiles.HasFeature(resolved.Definition, "bots") {
		var input QueryRequest
		if len(req) > 0 {
			input = req[0]
		}
		active, _ := api.getActiveSession(sessionID)
		policy := resolveWorkflowChatPolicy(sessionID, input, active, readOnly)
		// Run mode keeps the Slack read tool, as a workflow's Run chat does:
		// a crew answering in Slack reads its own thread (a bot turn's tool
		// is held to the channel and destination it arrived on). Changing
		// the bot's setup needs write access in the app. Local Mac projects
		// keep Slack as me only (owner, 25 Nov).
		if !IsLocalMode() {
			if err := api.registerSlackBotTools(registrar, sessionID, workspacePath, resolved.Definition.ID, !readOnly && policy.Origin != "bot" && registerWorkUIAllowed(input), !readOnly); err != nil {
				return err
			}
		}
		// Google account tools: everywhere a product keeps its channels, and
		// in a Code (gmail: own) for its owner's chats only.
		ownGmail := agentprofiles.FeatureOption(resolved.Definition, "bots", "gmail") == "own"
		if !readOnly && (agentprofiles.FeatureOption(resolved.Definition, "bots", "dm_only") != "true" || (ownGmail && crewProjectOwnedByCaller(userID, workspacePath))) {
			if err := api.registerGmailConnectionManagementTools(registrar, sessionID, workspacePath); err != nil {
				return err
			}
		}
	}
	if !readOnly && activeWorkProject && agentprofiles.HasFeature(resolved.Definition, "workspace-ui") && len(req) > 0 && registerWorkUIAllowed(req[0]) {
		for _, name := range []string{"list_ui_capabilities", "get_ui_state", "perform_ui_action"} {
			gate.Declare(name)
		}
		if err := api.registerOpenWorkWorkspaceViewTool(registrar, userID, sessionID, workspacePath, true); err != nil {
			return err
		}
	}
	return nil
}

func profileDisablesVirtualTool(profile *resolvedAgentProfile, toolName string) bool {
	if profile == nil {
		return false
	}
	for _, disabled := range profile.Definition.ToolPolicy.Disabled {
		if strings.EqualFold(platformtools.Identity(strings.TrimSpace(disabled)), platformtools.Identity(strings.TrimSpace(toolName))) {
			return true
		}
	}
	return false
}

// agentProfileReadOnlyFolders is what a project-scoped profile may read but
// not write beyond its own workspace: the platform default (skills,
// subagents, Downloads, plus the workflow read-only set) unless the
// profile's sandbox policy names its own list. Entries are normalized to
// the trailing-slash form the folder guard compares with.
// agentProfileChatHistoryGrants is the account chat_history/ folder a product
// profile's shell may read and write — the platform default, so an assistant
// can recall earlier chats — or nothing when the profile's sandbox says
// chat_history: none. The server's own persistence of the profile's log
// does not go through the shell and is unaffected.
func agentProfileChatHistoryGrants(sandbox agentprofiles.SandboxPolicy, perUserChatHistory string) []string {
	if sandbox.ChatHistoryDenied() || strings.TrimSpace(perUserChatHistory) == "" {
		return nil
	}
	return []string{perUserChatHistory}
}

func agentProfileReadOnlyFolders(sandbox agentprofiles.SandboxPolicy, workflowReadOnlyFolders []string) []string {
	if sandbox.ReadOnly == nil {
		return append([]string{"subagents/"}, workflowReadOnlyFolders...)
	}
	// sandbox.read_only controls the product's ambient/default read roots. An
	// authorized # workflow reference is request/project context, not an ambient
	// default, and must remain readable even when the product deliberately uses
	// `read_only: []` to disable those defaults.
	out := make([]string, 0, len(sandbox.ReadOnly)+len(workflowReadOnlyFolders))
	for _, folder := range sandbox.ReadOnly {
		clean := strings.Trim(strings.TrimSpace(folder), "/")
		if clean == "" {
			continue
		}
		out = append(out, clean+"/")
	}
	return appendUniqueStrings(out, workflowReadOnlyFolders...)
}

// pinReadOnlyUnlessGuardCovers replaces a session's folder guard with read-only access to root only when the guard is
// stale (it grants no write inside root, as after a Crew move). A current guard is kept: a message to a coding CLI that
// is already running is admitted here but delivered to the live CLI before the turn's real guard is set again, and
// replacing it left that CLI's shell read-only ("Permission denied" on every write, server A SDE Code, 2026-10-06).
func pinReadOnlyUnlessGuardCovers(sessionID, root string) {
	if cfg := common.GetSessionShellConfig(sessionID); cfg != nil && cfg.FolderGuardSet {
		for _, write := range cfg.WritePaths {
			clean := strings.TrimSuffix(write, "/") + "/"
			if strings.HasPrefix(clean, root) || strings.HasPrefix(root, clean) {
				if !containsID(cfg.ReadPaths, root) {
					common.SetSessionFolderGuard(sessionID, append(append([]string{}, cfg.ReadPaths...), root), cfg.WritePaths)
				}
				return
			}
		}
	}
	common.SetSessionFolderGuard(sessionID, []string{root}, nil)
}
