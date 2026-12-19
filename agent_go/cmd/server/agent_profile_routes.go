package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	llmproviders "github.com/manishiitg/multi-llm-provider-go"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/musecli"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/agentworksproduct"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/caplayerproduct"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/workproduct"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspace"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
	"github.com/manishiitg/coding-agent-loop/workspace/chatlog"
	mcpagent "github.com/manishiitg/mcpagent/agent"
	"github.com/manishiitg/mcpagent/mcpclient"
)

const maxAgentProfileRequestBytes = 2 << 20

// AgentProfileChatRequest is the intentionally small public contract for a
// product-owned chat. Prompt, model, tools, skills, permissions and workspace
// all come from the registered profile rather than the browser. Engine is the
// one exception, and only within the profile's own declared bounds: it may
// name one of profile.Runtime.ProviderOptions[].ID, letting the client choose
// among a product-curated set of coding-agent runtimes (see ProviderOption's
// doc comment) — never an arbitrary provider or model.
type AgentProfileChatRequest = apicontract.AgentProfileChatRequest

type AgentProfileConversationRequest = apicontract.AgentProfileConversationRequest

func agentProfileResumeConversationKey(profileID string, input AgentProfileConversationRequest) string {
	if key := strings.TrimSpace(input.ConversationKey); key != "" {
		return key
	}
	resourceID := strings.TrimSpace(input.ResourceID)
	if isProjectProfileID(profileID) && resourceID != "" && strings.TrimSpace(input.SessionID) != "" {
		return resourceID + ":" + strings.TrimSpace(input.SessionID)
	}
	return resourceID
}

type AgentProfileConversationResponse = apicontract.AgentProfileConversationResponse

type resolvedResumeTargetContextKey struct{}

func resolveProductResumeTarget(userID string, conversation ProductConversationRecord) (*resolvedResumeTarget, bool, error) {
	return runningServerAPI.resolveProductResumeTarget(userID, conversation)
}

func (api *StreamingAPI) resolveProductResumeTarget(userID string, conversation ProductConversationRecord) (*resolvedResumeTarget, bool, error) {
	return api.resolveProductResumeTargetFor(userID, conversation, false)
}

// recentOnly: the turn runs a coding agent (Claude Code, Codex, ...), which
// keeps the conversation in its own session, so only the chat's recent window
// is read; a turn that hands the chat over reads the rest when it needs it.
func (api *StreamingAPI) resolveProductResumeTargetFor(userID string, conversation ProductConversationRecord, recentOnly bool) (*resolvedResumeTarget, bool, error) {
	started := time.Now()
	workspacePath := normalizeConversationWorkspace(conversation.WorkspacePath)
	// The same folder the turn itself reads the chat's history from: a shared Crew/<id> stays as it is, a Chats/...
	// path maps into the caller's tree. Prefixing every path with the caller's tree missed every shared Crew, so a
	// Crew chat that switched coding agent started with no history (PLAT-872-78).
	lookupWorkspacePath := productConversationRuntimeWorkspace(userID, workspacePath)
	if cached, ok := api.reusableProductResumeTarget(userID, workspacePath, conversation.SessionID); ok && (recentOnly || cached.Base == 0) && !crewBuilderDiskHiddenFromUser(userID, lookupWorkspacePath) {
		log.Printf("[CHAT_RESUME_REUSE] session=%s messages=%d", conversation.SessionID, len(cached.History))
		return cached, true, nil
	}
	// Local identity is optional: remote/missing sources retain the ordinary read
	// path, and are never cached without a verifiable file identity.
	var source *resumeHistorySource
	if path, ok, err := FindChatHistoryConversationPathForSession(userID, conversation.SessionID, lookupWorkspacePath); err == nil && ok {
		source = statResumeHistory(userID, workspacePath, path)
	}
	var target *restoredChatHistoryPersistTarget
	var ok bool
	var err error
	base, baseTurns := 0, 0
	if recentOnly && source != nil && source.log != nil {
		target, ok, base, baseTurns, err = readRecentChatHistoryPersistTarget(source, conversation.SessionID)
	} else {
		target, ok, err = readRestoredChatHistoryPersistTargetForSession(userID, conversation.SessionID, lookupWorkspacePath)
	}
	count := 0
	if target != nil {
		count = len(target.History)
	}
	log.Printf("[CHAT_RESUME_LOAD] session=%s elapsed_ms=%d messages=%d window_base=%d found=%t error=%t", conversation.SessionID, time.Since(started).Milliseconds(), count, base, ok, err != nil)
	if err != nil || !ok || target == nil {
		return nil, false, err
	}
	if source != nil && (source.path != target.ConversationPath || !source.same(statResumeHistory(userID, workspacePath, target.ConversationPath))) {
		source = nil
	}
	return &resolvedResumeTarget{
		source:           source,
		SessionID:        target.SessionID,
		WorkspacePath:    workspacePath,
		ConversationPath: target.ConversationPath,
		History:          target.History,
		Runtime:          target.Runtime,
		WorkshopMode:     target.WorkshopMode,
		Base:             base,
		BaseTurns:        baseTurns,
	}, true, nil
}

// projectChatSessionWorkspace finds a chat's transcript in the project's own
// conversation folder from file names, and reads only its header for the
// workspace it ran in (the project, unless its runtime names another).
func projectChatSessionWorkspace(userID, sessionID, workspacePath string) (string, bool) {
	path, ok := findWorkflowBuilderConversationPath(userID, sessionID, workspacePath)
	if !ok {
		return "", false
	}
	workspace := normalizeConversationWorkspace(workspacePath)
	if raw, err := chatlog.RuntimeMetadata(resolvedChatHistoryPath(chatHistoryStoragePath(path))); err == nil {
		var metadata struct {
			Runtime *struct {
				WorkspacePath string `json:"workspace_path"`
			} `json:"runtime"`
		}
		if json.Unmarshal(raw, &metadata) == nil && metadata.Runtime != nil && strings.TrimSpace(metadata.Runtime.WorkspacePath) != "" {
			workspace = normalizeConversationWorkspace(metadata.Runtime.WorkspacePath)
		}
	}
	return workspace, true
}

// A coding agent's recent window: at least this many visible user turns, at most this many messages.
const (
	recentResumeTurns    = 20
	recentResumeMessages = 3000
)

// readRecentChatHistoryPersistTarget reads only the chat's recent window from
// its local log; older lines are scanned as raw bytes (for the turn count) and
// never decoded.
func readRecentChatHistoryPersistTarget(source *resumeHistorySource, sessionID string) (*restoredChatHistoryPersistTarget, bool, int, int, error) {
	baseTurns := 0
	record, base, err := chatlog.LoadRecent(resolvedChatHistoryPath(chatHistoryStoragePath(source.path)), func(lines [][]byte) int {
		start, turns := len(lines), 0
		for start > 0 && turns < recentResumeTurns && len(lines)-start < recentResumeMessages {
			start--
			if rawVisibleResumeUser(lines[start]) {
				turns++
			}
		}
		for _, line := range lines[:start] {
			if rawVisibleResumeUser(line) {
				baseTurns++
			}
		}
		return start
	})
	if err != nil {
		return nil, false, 0, 0, err
	}
	target, ok, err := parseRestoredChatHistoryPersistTarget(record, sessionID, source.path)
	if base == 0 {
		baseTurns = 0
	}
	return target, ok, base, baseTurns, err
}

// rawVisibleResumeUser is visibleResumeUser for a saved line, decoding only user rows.
func rawVisibleResumeUser(line []byte) bool {
	if !bytes.Contains(line, []byte(`"human"`)) && !bytes.Contains(line, []byte(`"user"`)) {
		return false
	}
	role, text := chatHistoryMessageRoleAndText(line)
	return (role == "human" || role == "user") && !isClaudeLocalCommandRecord(text) && !isProviderTaskNotification(text)
}

// hasSelectedServers reports whether the browser named a real MCP server
// selection. ChatArea.tsx sends the mcpclient.NoServers sentinel
// unconditionally for every profile-based chat tab, including ones whose
// profile disables MCP selection entirely -- that sentinel means "explicitly
// none", not a selection, and must not trip the capability check below.
func hasSelectedServers(servers []string) bool {
	if len(servers) == 0 {
		return false
	}
	return !(len(servers) == 1 && servers[0] == mcpclient.NoServers)
}

func queryRequestForAgentProfileChat(profile agentprofiles.Profile, input AgentProfileChatRequest, conversation ProductConversationRecord) (QueryRequest, error) {
	if !validChatDeliveryMode(string(input.DeliveryMode)) {
		return QueryRequest{}, fmt.Errorf("delivery_mode must be steer or queue")
	}
	if input.LaptopConnection != nil && (!isProjectProfileID(profile.ID) || !laptopConnectionTargetValid(input.LaptopConnection)) {
		return QueryRequest{}, fmt.Errorf("Laptop connection requires a project and a valid device and folder")
	}
	if input.KnowledgebaseFolderPath != nil && profile.ID != "knowledgebase" {
		return QueryRequest{}, fmt.Errorf("this profile does not accept Brain context")
	}
	if strings.TrimSpace(conversation.SessionID) == "" || strings.TrimSpace(conversation.WorkspacePath) == "" {
		return QueryRequest{}, fmt.Errorf("product conversation has no runtime binding")
	}
	req := QueryRequest{
		RequestedSkillID:            input.RequestedSkillID,
		PlanMode:                    input.PlanMode,
		LaptopConnection:            input.LaptopConnection,
		Query:                       input.Message,
		PendingAttachments:          input.PendingAttachments,
		DeliveryMode:                string(input.DeliveryMode),
		ConnectionID:                firstNonEmptyTrimmed(input.ConnectionID, conversation.ConnectionID),
		SessionTitle:                firstNonEmptyTrimmed(conversation.Title, profile.Name),
		AgentMode:                   "multi-agent",
		AgentProfileID:              profile.ID,
		AgentProfileVersion:         profile.Version,
		AgentProfileConversationKey: conversation.ConversationKey,
		// The registry has already verified that this durable session belongs to
		// the signed-in user and selected product resource. Carry that trusted
		// identity into the shared runner so a reopened product chat can restore
		// its provider-native session, or replay its bounded saved transcript when
		// native resume is unavailable. The narrow product API still gives the
		// browser no way to nominate an arbitrary restore path or session.
		RestoredConversationSessionID: conversation.SessionID,
		AgentProfileContext: agentprofiles.PromptContext{
			ProjectTitle:         firstNonEmptyTrimmed(conversation.Title, profile.Name),
			WorkspaceDescription: conversation.Description,
		},
		SelectedFolder: conversation.WorkspacePath,
	}
	// Work is the general coding product: unlike fixed-purpose profiles, it
	// exposes AgentWorks' existing per-chat MCP and skill selection. The
	// profile resolver still adds its built-in skills and enforces its tool and
	// workspace policy. Other products retain their deliberately narrow input.
	if profile.Runtime.Capabilities.MCPSelection != "" && profile.Runtime.Capabilities.MCPSelection != agentprofiles.CapabilityDisabled {
		if strings.TrimSpace(conversation.ResourceID) != "" {
			req.EnabledServers = appendUniqueStrings(nil, conversation.ProjectSelectedServers...)
			if len(req.EnabledServers) == 0 {
				// Preserve an explicit project-level "none" through the shared
				// query path. This also differs from legacy registry records that
				// silently mounted every connected account MCP, forcing one clean
				// CLI relaunch during migration.
				req.EnabledServers = []string{mcpclient.NoServers}
			}
		} else {
			req.EnabledServers = appendUniqueStrings(nil, input.EnabledServers...)
		}
	} else if hasSelectedServers(input.EnabledServers) {
		return QueryRequest{}, fmt.Errorf("profile %q does not accept user-selected MCP servers", profile.ID)
	}
	if profile.Runtime.Capabilities.SkillSelection != "" && profile.Runtime.Capabilities.SkillSelection != agentprofiles.CapabilityDisabled {
		if strings.TrimSpace(conversation.ResourceID) != "" {
			req.SelectedSkills = appendUniqueStrings(nil, conversation.ProjectSelectedSkills...)
		} else {
			req.SelectedSkills = appendUniqueStrings(nil, input.SelectedSkills...)
		}
	} else if len(input.SelectedSkills) > 0 {
		return QueryRequest{}, fmt.Errorf("profile %q does not accept user-selected skills", profile.ID)
	}
	if profile.Runtime.Capabilities.WorkflowReferences != "" && profile.Runtime.Capabilities.WorkflowReferences != agentprofiles.CapabilityDisabled {
		// Project references are per-turn # tags only; durable project links are retired.
		req.WorkflowContextPaths = appendUniqueStrings(nil, input.WorkflowContextPaths...)
		req.WorkflowContextRefs = append([]workflowContextRef(nil), input.WorkflowContextRefs...)
	} else if len(input.WorkflowContextPaths) > 0 {
		return QueryRequest{}, fmt.Errorf("profile %q does not accept workflow references", profile.ID)
	}
	if len(input.AgentContextRefs) > 0 {
		req.AgentContextRefs = append([]agentContextRef(nil), input.AgentContextRefs...)
	}
	// Project schedules, bots and restored clients may not send a browser tab's
	// engine fields. Reuse the same capabilities.llm_config stored in
	// workflow.json that the Work UI uses, just as AgentWorks turns resolve their
	// runtime from workflow.json.
	if strings.TrimSpace(input.Engine) == "" && conversation.ProjectLLMConfig != nil {
		builder := presetPrimaryLLMForChat(conversation.ProjectLLMConfig)
		provider := ""
		modelID := ""
		reasoningEffort := ""
		if builder != nil {
			if req.ConnectionID == "" {
				req.ConnectionID = builder.ConnectionID
			}
			provider = strings.TrimSpace(builder.Provider)
			modelID = strings.TrimSpace(builder.ModelID)
			if effort, ok := builder.Options["reasoning_effort"].(string); ok {
				reasoningEffort = strings.TrimSpace(effort)
			}
		}
		if provider != "" {
			for _, option := range profile.Runtime.ProviderOptions {
				if !strings.EqualFold(strings.TrimSpace(option.Provider), provider) {
					continue
				}
				input.Engine = option.ID
				input.ModelID = modelID
				input.ReasoningEffort = reasoningEffort
				break
			}
			if strings.TrimSpace(input.Engine) == "" {
				return QueryRequest{}, fmt.Errorf("project LLM provider %q is not offered by profile %q", provider, profile.ID)
			}
		}
	}
	// Projects created before capabilities.llm_config was introduced fall back
	// to the conversation's last actual runtime, never the profile default. The
	// Work UI backfills this value into workflow.json when the project is opened.
	if strings.TrimSpace(input.Engine) == "" && conversation.ProjectLLMConfig == nil && strings.TrimSpace(conversation.Provider) != "" {
		for _, option := range profile.Runtime.ProviderOptions {
			if !strings.EqualFold(strings.TrimSpace(option.Provider), strings.TrimSpace(conversation.Provider)) {
				continue
			}
			input.Engine = option.ID
			input.ModelID = conversation.ModelID
			input.ReasoningEffort = conversation.ReasoningEffort
			if req.ConnectionID == "" {
				req.ConnectionID = conversation.ConnectionID
			}
			break
		}
	}
	if engine := strings.TrimSpace(input.Engine); engine != "" {
		option, ok := findProviderOptionByID(profile.Runtime.ProviderOptions, engine)
		if !ok {
			return QueryRequest{}, fmt.Errorf("engine %q is not offered by this profile", engine)
		}
		req.Provider = option.Provider
		req.ModelID = option.ModelID
		if modelID := strings.TrimSpace(input.ModelID); modelID != "" {
			// A saved retired model (claude-sonnet-5) means its replacement:
			// the project keeps working instead of failing validation.
			modelID = currentCodingAgentModel(option.Provider, modelID)
			if !providerOptionOffersModel(option, modelID) {
				return QueryRequest{}, fmt.Errorf("model %q is not offered for engine %q", modelID, engine)
			}
			req.ModelID = modelID
		}
		if effort := strings.TrimSpace(input.ReasoningEffort); effort != "" {
			if !reasoningEffortOffered(option, effort) {
				return QueryRequest{}, fmt.Errorf("reasoning effort %q is not offered for engine %q", effort, engine)
			}
			req.ReasoningEffort = effort
		}
	}
	// An account belongs to one provider. The one inherited from the conversation is only valid
	// while the chat stays on that provider: switching Pi -> Agy with no account picked used to
	// send Pi's account with Agy and fail "provider connection does not match selected provider"
	// (server C 2026-09-30). The new provider then gets its own default account.
	if strings.TrimSpace(input.ConnectionID) == "" && req.ConnectionID != "" &&
		strings.TrimSpace(conversation.Provider) != "" && strings.TrimSpace(req.Provider) != "" &&
		!strings.EqualFold(strings.TrimSpace(conversation.Provider), strings.TrimSpace(req.Provider)) &&
		req.ConnectionID == strings.TrimSpace(conversation.ConnectionID) {
		req.ConnectionID = ""
	}
	return req, nil
}

// providerOptionOffersModel reports whether modelID may be chosen for this
// engine: one of its own curated Models when it declares any, otherwise one
// the platform's model catalog lists for its provider (the same catalog the
// composer's switcher is filled from when the engine declares no curation).
func providerOptionOffersModel(option agentprofiles.ProviderOption, modelID string) bool {
	// Pi runs any "<service>/<model>" its key's service offers: the models a person picked on their own key
	// (OpenRouter, NVIDIA NIM, ...) and custom ids typed into the picker are not in the platform catalog, and
	// rejecting them made a key account's model impossible to change (422, server B 2026-10-08, PLAT-720).
	// Which models an account may use is the account's own list, enforced when the turn runs.
	if accountListedModel(option.Provider, modelID) {
		return true
	}
	if len(option.Models) > 0 {
		for _, id := range option.Models {
			if strings.EqualFold(strings.TrimSpace(id), modelID) {
				return true
			}
		}
		return false
	}
	return providerOffersModel(option.Provider, modelID)
}

// accountListedModel is a model the selected account itself lists, which the static catalog cannot know:
// Pi's "<service>/<model>" on a person's key, Cursor's live --list-models, and any coding-agent CLI
// registered in accountModelListers (#6808). The account's own allowed models are enforced when the turn runs.
func accountListedModel(provider, modelID string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	switch p {
	case "pi-cli":
		return piServiceModelID(modelID)
	case "cursor-cli":
		return cursorModelID(modelID)
	}
	if hasAccountModelLister(p) {
		return validAccountCLIModelID(modelID)
	}
	return false
}

// validAccountCLIModelID checks that a dynamically listed CLI model ID is a
// non-empty safe identifier (no whitespace or control characters).
func validAccountCLIModelID(modelID string) bool {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" || len(modelID) > 200 {
		return false
	}
	for _, r := range modelID {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_.:/@+", r)) {
			return false
		}
	}
	return true
}

// cursorModelID is one plain Cursor selector ("auto", "composer-2.5", "deepseek-v41-flash-1017-max").
func cursorModelID(modelID string) bool {
	if modelID == "" || len(modelID) > 120 {
		return false
	}
	for _, r := range modelID {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_.:", r)) {
			return false
		}
	}
	return true
}

// piServiceModelID is a "<service>/<model>" id: a lowercase service name, then a non-empty model path of
// ordinary id characters (NVIDIA's "nvidia/z-ai/glm-5.3-flash", OpenRouter's "openrouter/vendor/model:free").
func piServiceModelID(modelID string) bool {
	service, model, ok := strings.Cut(strings.TrimSpace(modelID), "/")
	if !ok || service == "" || model == "" || len(modelID) > 200 {
		return false
	}
	for _, r := range service {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	for _, r := range model {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:@+", r)) {
			return false
		}
	}
	return true
}

// reasoningEffortOffered reports whether effort is one of the engine's
// declared ReasoningEfforts. An engine that declares none offers no control
// at all — nothing to compare against, so nothing is accepted.
func reasoningEffortOffered(option agentprofiles.ProviderOption, effort string) bool {
	for _, level := range option.ReasoningEfforts {
		if strings.EqualFold(strings.TrimSpace(level), effort) {
			return true
		}
	}
	return false
}

// providerOffersModel reports whether the platform's model catalog lists
// modelID under provider — the same catalog the composer's switcher is
// filled from, so a client can only send back what it was offered. A
// provider the catalog does not know at all accepts any id: nothing to
// check against.
func providerOffersModel(provider, modelID string) bool {
	return agentprofiles.PlatformProviderOffersModel(provider, modelID)
}

func findProviderOptionByID(options []agentprofiles.ProviderOption, id string) (agentprofiles.ProviderOption, bool) {
	for _, option := range options {
		if strings.EqualFold(strings.TrimSpace(option.ID), id) {
			return option, true
		}
	}
	return agentprofiles.ProviderOption{}, false
}

func AgentProfileRoutes(router *mux.Router, registry *agentprofiles.Registry) {
	router.HandleFunc("/agent-profiles", listAgentProfilesHandler(registry)).Methods(http.MethodGet, http.MethodOptions)
	router.HandleFunc("/agent-profiles/{id}", getAgentProfileHandler(registry)).Methods(http.MethodGet, http.MethodOptions)
}

func (api *StreamingAPI) handleAgentProfileChatQuery(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	stages := newQueryStages(w)
	r = r.WithContext(withVaultPermittedNamesMemo(context.WithValue(r.Context(), queryStagesKey{}, stages)))
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxAgentProfileRequestBytes))
	decoder.DisallowUnknownFields()
	var input AgentProfileChatRequest
	if err := decoder.Decode(&input); err != nil {
		writeAgentProfileError(w, http.StatusBadRequest, "invalid profile chat request: "+err.Error())
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeAgentProfileError(w, http.StatusBadRequest, "invalid profile chat request: expected one JSON object")
		return
	}
	if strings.TrimSpace(input.Message) == "" && len(input.PendingAttachments) == 0 && input.RequestedSkillID == "" {
		writeAgentProfileError(w, http.StatusBadRequest, "message is required")
		return
	}
	if api.agentProfiles == nil {
		writeAgentProfileError(w, http.StatusServiceUnavailable, "agent profiles are unavailable")
		return
	}

	profileID := strings.TrimSpace(mux.Vars(r)["id"])
	profile, err := api.agentProfiles.Resolve(profileID, 0, GetUserIDFromContext(r.Context()))
	if err != nil {
		writeAgentProfileError(w, http.StatusNotFound, "agent profile not found")
		return
	}
	if !userAllowedProduct(GetUserFromContext(r.Context()), profile.Product) || !canUseCapLayerProfile(r.Context(), profile.ID) {
		writeAgentProfileError(w, http.StatusNotFound, "agent profile not found")
		return
	}
	// A person is using the product right now: the quiet rule must hold any
	// due schedule back. Scheduled runs enter through Run, never here, so a
	// check-in's own turns are not mistaken for family activity.
	productInteractions.Note(r.Context(), GetUserIDFromContext(r.Context()), profile.Product)
	stages.mark("profile")
	ownerWorkflowRefs := input.WorkflowContextRefs
	if len(ownerWorkflowRefs) == 0 && len(input.WorkflowContextPaths) > 0 {
		ownerWorkflowRefs = make([]workflowContextRef, 0, len(input.WorkflowContextPaths))
		for _, p := range input.WorkflowContextPaths {
			if clean := strings.TrimSpace(p); clean != "" {
				ownerWorkflowRefs = append(ownerWorkflowRefs, workflowContextRef{Path: clean})
			}
		}
	}
	if api.routeCrewMainChat(w, r, profile.ID, input.ConversationKey, crewChatCall{Operation: "send", Message: input.Message, DeliveryMode: string(input.DeliveryMode), RequestedSkillID: input.RequestedSkillID, PlanMode: input.PlanMode, Dictated: isDictatedChatRequest(r), PendingAttachments: input.PendingAttachments, WorkflowContextRefs: ownerWorkflowRefs, AgentContextRefs: input.AgentContextRefs}) {
		return
	}
	stages.mark("route")
	// A Mac Crew runs on its Mac; published agents have their own server workspace.
	if crewLivesOnMac(profile.ID, input.ConversationKey, productWorkspaceUserID(r.Context())) {
		writeAgentProfileError(w, http.StatusConflict, crewOnMacRefusalFor(input.ConversationKey, productWorkspaceUserID(r.Context())))
		return
	}
	// A Mac-held claude.ai Remote Control tab living inside an SSH machine project has no local Mac Crew folder:
	// resolve it directly from the Mac's rcManager and dispatch to rcHandleChatQuery (Decision 4A, #8767).
	if profile.ID == crewProfileID && api.rcManager != nil {
		if rcConv, ok := api.rcManager.resolveSSHExternalConversation(productWorkspaceUserID(r.Context()), input.ConversationKey); ok {
			if api.rcHandleChatQuery(w, r, rcConv, input) {
				return
			}
		}
	}
	conversation, err := api.resolveAgentProfileConversation(r, profile, input.ConversationKey, "")
	if err != nil {
		log.Printf("[PRODUCT_CONVERSATION] stage=query-resolve profile=%s key=%q caller=%q cause=%v", profile.ID, input.ConversationKey, productWorkspaceUserID(r.Context()), err)
		writeAgentProfileQueryError(w, err)
		return
	}
	stages.mark("resolve")
	if ask, _ := r.Context().Value(crewMacSharedAskKey{}).(*crewMacSharedAsk); ask != nil && ask.Owner.SessionID != "" && ask.Owner.SessionID != conversation.SessionID {
		externalError(w, 409, "session_changed", "The agent changed. Open the chat again.")
		return
	}
	if err := crewTabWriteError(r.Context(), productWorkspaceUserID(r.Context()), profile.ID, conversation.ConversationKey, conversation.WorkspacePath); err != nil {
		externalError(w, http.StatusForbidden, "tab_owner", err.Error())
		return
	}
	if api.rcHandleChatQuery(w, r, conversation, input) {
		return
	}
	// A teammate is just another person (owner, 5 Nov): their chat runs on the models and accounts they chose,
	// the same way as any chat of theirs; nothing on top.
	// The member's own copy of the team's shared folder syncs alongside, never before the message is accepted (a 19 s
	// wait was seen, owner 5 Nov): the copy exists from joining and the 5-second loop keeps it current; this round only
	// shortens the gap and makes the copy on first use (crew_team_server_copy.go).
	if caller := productWorkspaceUserID(r.Context()); crewIsCoOwner(conversation.WorkspacePath, caller) {
		project := crewResourceProjectID(conversation.ConversationKey)
		go func() {
			if crewTeamFirstDownloadPending(caller, project) {
				log.Printf("[CREW_TEAM_SERVER] project=%s member=%s event=turn_sync skipped=first_download", teamLogID(project), teamLogID(caller))
				return
			}
			started := time.Now()
			sync, done := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
			defer done()
			_, err := api.syncCrewTeamServerCopy(sync, caller, project, true)
			if err != nil {
				log.Printf("[CREW_TEAM_SERVER] project=%s member=%s event=turn_sync seconds=%.1f failed=true reason=%s error_type=%T", teamLogID(project), teamLogID(caller), time.Since(started).Seconds(), crewOfflineErrorReason(err), err)
				return
			}
			log.Printf("[CREW_TEAM_SERVER] project=%s member=%s event=turn_sync seconds=%.1f result=ok", teamLogID(project), teamLogID(caller), time.Since(started).Seconds())
		}()
	}
	stages.mark("tab")
	query, err := prepareProductConversationTurn(r.Context(), productWorkspaceUserID(r.Context()), profile, input, conversation)
	if err != nil {
		log.Printf("[PRODUCT_CONVERSATION] stage=query-prepare profile=%s key=%q caller=%q cause=%v", profile.ID, input.ConversationKey, productWorkspaceUserID(r.Context()), err)
		writeAgentProfileQueryError(w, err)
		return
	}
	if input.KnowledgebaseFolderPath != nil {
		writeAgentProfileError(w, http.StatusGone, "Legacy Brain folder chats have been replaced by GitHub-backed Knowledge Bases.")
		return
	}

	encoded, err := json.Marshal(query)
	if err != nil {
		writeAgentProfileError(w, http.StatusInternalServerError, "encode profile chat request")
		return
	}

	// Preserve authentication, cancellation and X-Session-ID, but replace the
	// broad browser-authored QueryRequest with the server-authored profile turn.
	// This is the migration seam: product clients now have a stable minimal API;
	// the shared turn runner can be extracted from handleQuery behind this seam
	// without another frontend migration.
	// The rootless product gateway identifies its loopback caller as the
	// product (for example "example-app"), while a single-user deployment's
	// durable workspace remains owned by DEFAULT_USER_ID. Keep that gateway
	// identity out of the shared query path so the folder guard, project
	// initializer, history and registry all address the same project files.
	forwardedContext := productWorkspaceContext(r.Context())
	if query.resolvedResumeTarget != nil {
		forwardedContext = context.WithValue(forwardedContext, resolvedResumeTargetContextKey{}, query.resolvedResumeTarget)
	}
	forwarded := r.Clone(forwardedContext)
	forwarded.Body = io.NopCloser(bytes.NewReader(encoded))
	forwarded.ContentLength = int64(len(encoded))
	forwarded.Header = r.Header.Clone()
	forwarded.Header.Set("Content-Type", "application/json")
	forwarded.Header.Set("X-Session-ID", conversation.SessionID)
	stages.mark("prepare")
	stages.log(conversation.SessionID)
	api.autoNameChatOnSend(r.Context(), productWorkspaceUserID(r.Context()), profile, conversation, input.Message, query)
	api.handleQuery(w, forwarded)
}

func (api *StreamingAPI) handleResolveAgentProfileConversation(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxAgentProfileRequestBytes))
	decoder.DisallowUnknownFields()
	var input AgentProfileConversationRequest
	if err := decoder.Decode(&input); err != nil {
		writeAgentProfileError(w, http.StatusBadRequest, "invalid product conversation request: "+err.Error())
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeAgentProfileError(w, http.StatusBadRequest, "invalid product conversation request: expected one JSON object")
		return
	}
	if api.agentProfiles == nil {
		writeAgentProfileError(w, http.StatusServiceUnavailable, "agent profiles are unavailable")
		return
	}
	profile, err := api.agentProfiles.Resolve(strings.TrimSpace(mux.Vars(r)["id"]), 0, GetUserIDFromContext(r.Context()))
	if err != nil {
		writeAgentProfileError(w, http.StatusNotFound, "agent profile not found")
		return
	}
	if !userAllowedProduct(GetUserFromContext(r.Context()), profile.Product) || !canUseCapLayerProfile(r.Context(), profile.ID) {
		writeAgentProfileError(w, http.StatusNotFound, "agent profile not found")
		return
	}
	// Opening the product's conversation is what the app does on launch: the
	// family is here, so a due check-in waits for a quiet moment.
	productInteractions.Note(r.Context(), GetUserIDFromContext(r.Context()), profile.Product)
	if api.routeCrewMainChat(w, r, profile.ID, input.ConversationKey, crewChatCall{Operation: "resolve", Name: input.Name, Source: "conversation-route"}) {
		return
	}
	if profile.ID == crewProfileID && strings.TrimSpace(input.ConversationKey) != "" && !strings.Contains(input.ConversationKey, ":") {
		key, openErr := api.crewOpeningAgent(r, profile, input.ConversationKey, input.RequestedAgent)
		if openErr != nil {
			writeAgentProfileError(w, http.StatusUnprocessableEntity, openErr.Error())
			return
		}
		if key == "" {
			writeAgentProfileJSON(w, http.StatusOK, AgentProfileConversationResponse{ChooseAgent: true})
			return
		}
		input.ConversationKey = key
	}
	trigger := strings.TrimSpace(input.Trigger)
	// Each explicit New action owns the requested key, even with other empty chats (#7489).
	if trigger != "" {
		r = r.WithContext(context.WithValue(r.Context(), newChatTriggerKey{}, trigger))
	}
	conversation, err := api.resolveAgentProfileConversation(r, profile, input.ConversationKey, input.Name)
	if err != nil {
		log.Printf("[PRODUCT_CONVERSATION] resolve refused profile=%s key=%q: %v", profile.ID, input.ConversationKey, err)
		writeAgentProfileError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if opener := strings.TrimSpace(input.OpenedFrom); opener != "" && !conversation.IsDefaultAgent {
		api.startOnOpenerModel(r.Context(), productWorkspaceUserID(r.Context()), profile, productConversationBinding{WorkspacePath: conversation.WorkspacePath, ProjectLLMConfig: conversation.ProjectLLMConfig}, conversation.ConversationKey, opener)
	}
	ownerID, ownerName, canWrite := crewConversationTabAccess(r.Context(), productWorkspaceUserID(r.Context()), profile, conversation)
	if trigger == "new_target" && profile.ID == crewProfileID && isSideChatConversationKey(conversation.ConversationKey) {
		logNewTarget("project", crewResourceProjectID(conversation.ConversationKey), "selected_project")
	}
	writeAgentProfileJSON(w, http.StatusOK, AgentProfileConversationResponse{
		TabOwnerID: ownerID, TabOwnerName: ownerName, CanWrite: canWrite,
		IsDefaultAgent:  conversation.IsDefaultAgent,
		ConversationID:  conversation.ConversationID,
		ConversationKey: conversation.ConversationKey,
		SessionID:       conversation.SessionID,
		Provider:        conversation.Provider,
		ConnectionID:    conversation.ConnectionID,
	})
}

// handleRotateAgentProfileConversation is the server-owned implementation of
// “New chat” for products. A browser cannot safely rotate a product session by
// inventing an ID because keyed products bind their chat to a durable project
// manifest; the server updates that binding and the registry together.
func (api *StreamingAPI) handleRotateAgentProfileConversation(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxAgentProfileRequestBytes))
	decoder.DisallowUnknownFields()
	var input AgentProfileConversationRequest
	if err := decoder.Decode(&input); err != nil {
		writeAgentProfileError(w, http.StatusBadRequest, "invalid product conversation request: "+err.Error())
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeAgentProfileError(w, http.StatusBadRequest, "invalid product conversation request: expected one JSON object")
		return
	}
	if api.agentProfiles == nil {
		writeAgentProfileError(w, http.StatusServiceUnavailable, "agent profiles are unavailable")
		return
	}
	userID := productWorkspaceUserID(r.Context())
	profile, err := api.agentProfiles.Resolve(strings.TrimSpace(mux.Vars(r)["id"]), 0, userID)
	if err != nil {
		writeAgentProfileError(w, http.StatusNotFound, "agent profile not found")
		return
	}
	if !userAllowedProduct(GetUserFromContext(r.Context()), profile.Product) || !canUseCapLayerProfile(r.Context(), profile.ID) {
		writeAgentProfileError(w, http.StatusNotFound, "agent profile not found")
		return
	}
	if api.routeCrewMainChat(w, r, profile.ID, input.ConversationKey, crewChatCall{Operation: "rotate"}) {
		return
	}
	binding, _, err := resolveConversationBindingForUser(r.Context(), userID, profile, input.ConversationKey)
	if err != nil {
		writeAgentProfileError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err := crewTabWriteError(r.Context(), userID, profile.ID, binding.ConversationKey, binding.WorkspacePath); err != nil {
		externalError(w, 403, "tab_owner", err.Error())
		return
	}
	if !IsLocalMode() && profile.ID == crewProfileID && crewTeamMemberOnMac(binding.ResourceID, userID) {
		writeAgentProfileError(w, http.StatusUnprocessableEntity, "Open AgentWorks on your Mac to start this chat.")
		return
	}
	conversation, err := defaultProductConversationRegistryStore().rotate(r.Context(), userID, profile, binding)
	if err != nil {
		writeAgentProfileError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	ownerID, ownerName, canWrite := crewConversationTabAccess(r.Context(), productWorkspaceUserID(r.Context()), profile, conversation)
	writeAgentProfileJSON(w, http.StatusOK, AgentProfileConversationResponse{
		TabOwnerID: ownerID, TabOwnerName: ownerName, CanWrite: canWrite,
		IsDefaultAgent:  conversation.IsDefaultAgent,
		ConversationID:  conversation.ConversationID,
		ConversationKey: conversation.ConversationKey,
		SessionID:       conversation.SessionID,
	})
}

func initializeProductConversationWorkspace(ctx context.Context, userID string, profile agentprofiles.Profile, binding productConversationBinding) error {
	countConversationInit()
	// Every relayed chat call opens its Crew's chat first, and the Mac's 3 s "who is working" check made that about 5
	// set-ups a second (owner, 10 Nov, PLAT-746). The set-up only adds what is missing, so once per project every
	// productConversationInitEvery is enough.
	initKey := userID + "\x00" + profile.ID + "\x00" + binding.WorkspacePath
	if at, ok := productConversationInitAt.Load(initKey); ok && time.Since(at.(time.Time)) < productConversationInitEvery {
		return nil
	}
	if profile.ID == caplayerproduct.ProfileID {
		if err := ensureVaultChatWorkspace(ctx, userID); err != nil {
			return err
		}
	}
	client := workspace.NewClient(getWorkspaceAPIURL(), workspace.WithUserID(userID))
	// Database is a product feature, so its physical managed SQLite location is
	// part of enabling that feature too. Create the valid empty database through
	// the trusted server-to-workspace channel when a project is first opened;
	// repeat calls are idempotent and older projects are upgraded automatically.
	if agentprofiles.HasFeature(profile, "database") {
		if _, err := client.InitializeWorkflowDB(ctx, workspace.InitializeWorkflowDBParams{
			DBPath: filepath.ToSlash(filepath.Join(binding.WorkspacePath, "db", "db.sqlite")),
		}); err != nil {
			return fmt.Errorf("initialize product database: %w", err)
		}
	}
	productConversationInitAt.Store(initKey, time.Now())
	return nil
}

// A new side chat (tab) needs name; it becomes the tab's agent name and title.
func (api *StreamingAPI) resolveAgentProfileConversation(r *http.Request, profile agentprofiles.Profile, requestedKey, name string) (ProductConversationRecord, error) {
	userID := productWorkspaceUserID(r.Context())
	// Resolve current project access before treating a missing registry entry
	// as a new tab. A stale dashboard can still carry a removed chat's key.
	binding, owned, err := resolveConversationBindingForUser(r.Context(), userID, profile, requestedKey)
	if err != nil {
		return ProductConversationRecord{}, err
	}
	markQueryStage(r.Context(), "resolve_binding")
	if owned {
		if tab, found, tabErr := crewViewTabs.forKey(r.Context(), userID, profile.ID, binding.ConversationKey, binding.WorkspacePath); tabErr != nil {
			return ProductConversationRecord{}, tabErr
		} else if found && tab.OwnerID != userID {
			return tab.Record, nil
		}
	}
	if !IsLocalMode() && profile.ID == crewProfileID && crewTeamMemberOnMac(binding.ResourceID, userID) {
		// #2827: a Mac member has one working copy. A website resolve must
		// not manufacture an unreachable chat in their server registry.
		return ProductConversationRecord{}, fmt.Errorf("Open AgentWorks on your Mac to start this chat.")
	}
	if binding.ConversationKey == crewOwnerDefaultChatKey(binding.ResourceID, userID) {
		name = crewOwnerDisplayName(userID) + " · Builder"
	}
	markQueryStage(r.Context(), "resolve_tabs")
	unlock, isNew, capErr := guardNewSideChat(r.Context(), userID, profile.ID, binding.ConversationKey)
	if capErr != nil {
		return ProductConversationRecord{}, capErr
	}
	defer unlock()
	if isNew && IsLocalMode() && profile.ID == crewProfileID {
		// A new agent on the Mac is listed for the Team (Only me until shared), also without a later identity save
		// (crew_team_all.go); after this returns, so the new tab is in the list it reads.
		project := binding.ResourceID
		defer func() { go api.refreshMacSharedPurposes(context.WithoutCancel(r.Context()), project) }()
	}
	autoName := false
	if isNew && strings.TrimSpace(name) == "" && isProjectProfileID(profile.ID) && isSideChatConversationKey(binding.ConversationKey) {
		// A chat opened without a name (#4439): the server names it from the first message, then from a short AI title.
		name, autoName = autoChatPlaceholderName, true
	}
	if isNew {
		if strings.TrimSpace(name) == "" {
			return ProductConversationRecord{}, fmt.Errorf("Give the new tab a name, a few words saying what this agent is for.")
		}
		normalized, err := normalizeChatHistoryTitle(name)
		if err != nil {
			return ProductConversationRecord{}, err
		}
		name = normalized
	}
	if agentID := publicationAgentID(requestedKey); agentID != "" {
		if !owned {
			return ProductConversationRecord{}, fmt.Errorf("Open this agent from a project you may build; shared use is through its dashboard and functions.")
		}
		record, err := readPublishedAgent(r.Context(), agentProfileRuntimeWorkspace(userID, binding.WorkspacePath), agentID)
		if err != nil {
			return ProductConversationRecord{}, err
		}
		if record == nil {
			return ProductConversationRecord{}, fmt.Errorf("This agent is unavailable. Choose one from the project's Agents list.")
		}
	}

	markQueryStage(r.Context(), "resolve_guard")
	if owned {
		if err := initializeProductConversationWorkspace(r.Context(), userID, profile, binding); err != nil {
			return ProductConversationRecord{}, err
		}
	}
	markQueryStage(r.Context(), "resolve_init")

	candidate := strings.TrimSpace(r.Header.Get("X-Session-ID"))
	continuation := strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Conversation-Continuation")), "true")
	if candidate != "" && !api.canUseSessionIDForQuery(r, candidate) {
		return ProductConversationRecord{}, fmt.Errorf("requested product conversation belongs to another user")
	}
	preferredSessionID := ""
	preferredSessionVerifiedForWorkspace := false
	if binding.AuthoritativeSessionID == "" {
		if candidate != "" && api.canUseSessionIDForQuery(r, candidate) {
			if active, ok := api.getActiveSession(candidate); ok && sessionVisibleTo(active.UserID, GetUserFromContext(r.Context())) {
				preferredSessionID = candidate
			}
			// From file names and the chat's header only. Listing the project's chats (up to 2,000 files read)
			// took 0.2-15.6 s of every send (#4080).
			workspaceOfCandidate, inProject := projectChatSessionWorkspace(userID, candidate, binding.WorkspacePath)
			if preferredSessionID == "" && inProject {
				preferredSessionID = candidate
			} else if preferredSessionID == "" {
				if _, found, findErr := FindChatHistoryConversationPathForSession(userID, candidate, ""); findErr != nil {
					return ProductConversationRecord{}, fmt.Errorf("find existing product conversation: %w", findErr)
				} else if found {
					preferredSessionID = candidate
				}
			}
			preferredSessionVerifiedForWorkspace = inProject && workspaceOfCandidate == normalizeConversationWorkspace(binding.WorkspacePath)
		}
	}
	if preferredSessionID != "" {
		continuation = true
		if !preferredSessionVerifiedForWorkspace {
			api.sessionWorkspaceMu.RLock()
			activeWorkspace := api.sessionWorkspaceFolders[candidate]
			api.sessionWorkspaceMu.RUnlock()
			preferredSessionVerifiedForWorkspace = activeWorkspace != "" && normalizeConversationWorkspace(activeWorkspace) == normalizeConversationWorkspace(binding.WorkspacePath)
		}
		if !preferredSessionVerifiedForWorkspace {
			// A session's history is only saved when its turn ends, so a follow-up sent while
			// the first turn still runs (or a session that has not saved yet) has no history to
			// verify against. The server's own registry entry for this very slot, bound to this
			// project, is the same proof.
			if current, found, _, historyErr := defaultProductConversationRegistryStore().history(r.Context(), userID, profile, binding); historyErr == nil && found &&
				strings.TrimSpace(current.SessionID) == candidate &&
				normalizeConversationWorkspace(current.WorkspacePath) == normalizeConversationWorkspace(binding.WorkspacePath) {
				preferredSessionVerifiedForWorkspace = true
			}
		}
		if isProjectProfileID(profile.ID) && !preferredSessionVerifiedForWorkspace {
			return ProductConversationRecord{}, fmt.Errorf("conversation continuity conflict: requested session is not verified in this project")
		}
	}
	if continuation && candidate == "" {
		return ProductConversationRecord{}, fmt.Errorf("continuation requires an explicit session ID")
	}
	markQueryStage(r.Context(), "resolve_session")
	store := defaultProductConversationRegistryStore()
	record, err := store.resolveOrCreate(r.Context(), userID, profile, binding, preferredSessionID)
	if err != nil {
		return ProductConversationRecord{}, err
	}
	markQueryStage(r.Context(), "resolve_registry")
	// An open Work tab may survive a browser refresh and many backend
	// deployments. Its authenticated X-Session-ID is the conversation the user
	// can actually see. If a tab-specific registry slot drifted to another
	// session, repair it on the send boundary before the agent launches. The
	// candidate must already exist in this exact project workspace; a caller
	// cannot use this to nominate an arbitrary or another user's session.
	if shouldRebindWorkConversation(profile, binding, record, preferredSessionID, preferredSessionVerifiedForWorkspace) {
		record, err = store.switchTo(r.Context(), userID, profile, binding, preferredSessionID, true)
		if err != nil {
			return ProductConversationRecord{}, fmt.Errorf("restore open Work conversation: %w", err)
		}
	}
	if err := validateProductConversationContinuation(continuation, candidate, record.SessionID); err != nil {
		return ProductConversationRecord{}, err
	}
	if !api.canUseSessionIDForQuery(r, record.SessionID) {
		return ProductConversationRecord{}, fmt.Errorf("product conversation session belongs to another user")
	}
	if isNew {
		if err := setCodeTabName(r.Context(), userID, record.ConversationKey, name, profile.ID); err != nil {
			return ProductConversationRecord{}, err
		}
		_ = RenameChatHistorySession(userID, record.SessionID, binding.WorkspacePath, name)
		if autoName {
			if err := defaultProductConversationRegistryStore().markAutoName(r.Context(), userID, profile.ID, record.ConversationKey, autoNameWaitingForMessage); err != nil {
				return ProductConversationRecord{}, err
			}
		}
		if isSideChatConversationKey(record.ConversationKey) {
			// One line per chat this server opens, without rescanning the project for empty chats.
			project := crewResourceProjectID(record.ConversationKey)
			log.Printf("[NEW_CHAT] event=created actor=%s project=%s chat=%s trigger=%s named=%t", logUsernameForUserID(userID), project, record.ConversationKey, newChatTrigger(r.Context()), !autoName)
			if profile.ID == crewProfileID {
				// Made now, so an online agent starts as its project says: Team in a Team project (#7878). Every
				// way of making a chat comes through here, not only one opened from another agent (live 14 Dec:
				// a plain New chat stayed unregistered, so its linked Team never saw it).
				crewServerRegisterNewAgent(r.Context(), project, userID, record.ConversationKey, name)
			}
		}
	}
	if owned && (record.IsDefaultAgent || binding.ConversationKey == crewOwnerDefaultChatKey(binding.ResourceID, userID)) {
		if identity, e := store.agentIdentity(r.Context(), userID, profile.ID, record.ConversationKey); e == nil && identity.Name == "" {
			title := crewOwnerDisplayName(userID) + " · Builder"
			if e = setCodeTabName(r.Context(), userID, record.ConversationKey, title, profile.ID); e != nil {
				return ProductConversationRecord{}, e
			}
		}
	}
	return record, nil
}

func shouldRebindWorkConversation(
	profile agentprofiles.Profile,
	binding productConversationBinding,
	record ProductConversationRecord,
	preferredSessionID string,
	verifiedForWorkspace bool,
) bool {
	if !isProjectProfileID(profile.ID) || !verifiedForWorkspace || binding.ProjectDefaultAgentKey != "" {
		return false
	}
	// The base project key is the permanent Builder/current-project slot and is
	// governed by product.json. Only tab-specific keys may follow an already-open
	// browser tab back to its durable session.
	if strings.TrimSpace(binding.ResourceID) == "" || strings.TrimSpace(binding.ConversationKey) == strings.TrimSpace(binding.ResourceID) {
		return false
	}
	preferredSessionID = strings.TrimSpace(preferredSessionID)
	return preferredSessionID != "" && preferredSessionID != strings.TrimSpace(record.SessionID)
}

// productWorkspaceUserID preserves true per-user isolation where it is
// enabled. A dedicated single-user product deployment is different: its
// gateway uses an internal product principal for the reverse-proxy JWT, but
// all durable project data belongs to the configured default owner.
func productWorkspaceUserID(ctx context.Context) string {
	if !IsMultiUserMode() {
		return GetDefaultUserID()
	}
	return GetUserIDFromContext(ctx)
}

// productWorkspaceContext makes the downstream shared /query path use the
// same owner chosen by productWorkspaceUserID. It deliberately leaves every
// other claim intact (including access level), changing only the workspace
// namespace in the single-user gateway case.
func productWorkspaceContext(ctx context.Context) context.Context {
	if IsMultiUserMode() {
		return ctx
	}
	claims := GetUserFromContext(ctx)
	if claims == nil {
		return ctx
	}
	copy := *claims
	copy.UserID = GetDefaultUserID()
	return context.WithValue(ctx, UserContextKey, &copy)
}

func listAgentProfilesHandler(registry *agentprofiles.Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		userID := GetUserIDFromContext(r.Context())
		profiles := registry.List(userID)
		claims := GetUserFromContext(r.Context())
		visible := profiles[:0]
		for _, profile := range profiles {
			if userAllowedProduct(claims, profile.Product) && canUseCapLayerProfile(r.Context(), profile.ID) {
				visible = append(visible, profileWithAvailableProviders(profile.ForProducts(builderProductSelection(claims))))
			}
		}
		writeAgentProfileJSON(w, http.StatusOK, map[string]interface{}{
			"profiles": visible,
		})
	}
}

func getAgentProfileHandler(registry *agentprofiles.Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		version := 0
		if rawVersion := strings.TrimSpace(r.URL.Query().Get("version")); rawVersion != "" {
			parsed, err := strconv.Atoi(rawVersion)
			if err != nil || parsed < 1 {
				writeAgentProfileError(w, http.StatusBadRequest, "version must be a positive integer")
				return
			}
			version = parsed
		}
		profileID := mux.Vars(r)["id"]
		profile, err := registry.Resolve(profileID, version, GetUserIDFromContext(r.Context()))
		if err != nil {
			writeAgentProfileError(w, http.StatusNotFound, "agent profile not found")
			return
		}
		if !userAllowedProduct(GetUserFromContext(r.Context()), profile.Product) || !canUseCapLayerProfile(r.Context(), profile.ID) {
			writeAgentProfileError(w, http.StatusNotFound, "agent profile not found")
			return
		}
		profile = limitProfileModelsToAccount(r.Context(), GetUserIDFromContext(r.Context()), profileWithAvailableProviders(profile.ForProducts(builderProductSelection(GetUserFromContext(r.Context())))))
		if r.URL.Query().Get("include_skill_catalog") != "true" {
			writeAgentProfileJSON(w, http.StatusOK, profile)
			return
		}
		defaults, err := agentProfileSkillDefaults(profile)
		if err != nil {
			writeAgentProfileError(w, http.StatusInternalServerError, "product skill defaults unavailable")
			return
		}
		selection := builderProductSelection(GetUserFromContext(r.Context()))
		for mode, names := range defaults {
			allowed := []string{}
			for _, name := range names {
				if selection.AllowsSkill(name) {
					allowed = append(allowed, name)
				}
			}
			defaults[mode] = allowed
		}
		definitions, err := agentProfileSkillDefinitions(profile, defaults, selection)
		if err != nil {
			writeAgentProfileError(w, http.StatusInternalServerError, "product skill definitions unavailable")
			return
		}
		// Read-only presentation metadata, after the same profile/product admission.
		// The panel must not infer mode defaults from installed filenames.
		writeAgentProfileJSON(w, http.StatusOK, struct {
			agentprofiles.Profile
			SkillDefaultsByMode    map[string][]string       `json:"skill_defaults_by_mode"`
			SkillDefinitionsByMode map[string][]skills.Skill `json:"skill_definitions_by_mode"`
		}{profile, defaults, definitions})
	}
}

// These are declared product defaults, not a claim about a running session or
// its selected domain skills. Use the same manifests as each chat runtime.
func agentProfileSkillDefaults(profile agentprofiles.Profile) (map[string][]string, error) {
	defaults := map[string][]string{"profile": appendUniqueStrings(nil, profile.Skills...)}
	if !profile.BuiltIn {
		return defaults, nil
	}
	switch profile.ID {
	case workproduct.ProfileID:
		manifest, err := workproduct.WorkManifest()
		if err != nil {
			return nil, err
		}
		defaults = map[string][]string{
			"builder": appendUniqueStrings(append([]string(nil), profile.Skills...), manifest.Chat["builder"].Skills...),
			"run":     appendUniqueStrings(nil, manifest.Chat["run"].Skills...),
		}
	case "agentworks":
		defaults = map[string][]string{}
		for _, mode := range []string{"builder", "run"} {
			defaults[mode] = appendUniqueStrings(append([]string(nil), profile.Skills...), agentworksproduct.ChatSkills(mode)...)
		}
	}
	return defaults, nil
}

// Product provider options remain visible; runtime/auth readiness is reported
// by the provider manifest rather than silently removing an engine.
func profileWithAvailableProviders(profile agentprofiles.Profile) agentprofiles.Profile {
	return profileWithProductDefault(context.Background(), profile)
}

func writeAgentProfileQueryError(w http.ResponseWriter, err error) {
	if writeWorkspaceAdmissionUnavailable(w, err) {
		return
	}
	if errors.Is(err, errCrewProjectUnavailable) {
		externalError(w, http.StatusForbidden, "project_unavailable", errCrewProjectUnavailable.Error())
		return
	}
	writeAgentProfileError(w, http.StatusUnprocessableEntity, err.Error())
}

func writeAgentProfileError(w http.ResponseWriter, status int, message string) {
	writeAgentProfileJSON(w, status, map[string]string{"error": message})
}

func writeAgentProfileJSON(w http.ResponseWriter, status int, value interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// prepareProductConversationTurn is shared by every product-chat adapter. It
// owns history/native restoration and runtime rebinding, so connector turns
// pick up the same migrations as web turns.
func prepareProductConversationTurn(ctx context.Context, userID string, profile agentprofiles.Profile, input AgentProfileChatRequest, conversation ProductConversationRecord) (QueryRequest, error) {
	started := time.Now()
	defer func() {
		log.Printf("[CHAT_TURN_PREPARE] session=%s elapsed_ms=%d", conversation.SessionID, time.Since(started).Milliseconds())
	}()
	// A chat with its own model (chosen by the person on the Crew's Models page) runs on it for every turn:
	// typed in the app, or a workflow, function, schedule or another chat reaching it. The browser sends
	// the Crew's model for every tab, so the server's per-chat choice wins.
	modelConversation := conversation
	ask, _ := ctx.Value(crewMacSharedAskKey{}).(*crewMacSharedAsk)
	if ask == nil && profile.ID == crewProfileID {
		input.Message = crewOfflineAppHandbackInput(ctx, userID, conversation, input.Message)
	}
	// Use the admitted publisher for account and model selection only. Resume,
	// history and all runtime changes must still target the Ask session.
	home := conversation
	if main, ok := ctx.Value(askThreadMainKey{}).(ProductConversationRecord); ok && isAskThreadKey(conversation.ConversationKey) && ask != nil && ask.Owner.SessionID == conversation.SessionID {
		home = main
		modelConversation.Provider, modelConversation.ConnectionID = home.Provider, home.ConnectionID
		modelConversation.ModelID, modelConversation.ReasoningEffort = home.ModelID, home.ReasoningEffort
	}
	own, err := defaultProductConversationRegistryStore().agentIdentity(ctx, userID, profile.ID, home.ConversationKey)
	if err != nil {
		return QueryRequest{}, err
	}
	markQueryStage(ctx, "prepare_identity")
	if own.Engine == "" {
		useProjectChatDefault(&input, &modelConversation, profile)
	} else {
		if _, offered := findProviderOptionByID(profile.Runtime.ProviderOptions, own.Engine); offered {
			if own.ConnectionID != "" {
				input.ConnectionID = own.ConnectionID
			} else if !strings.EqualFold(strings.TrimSpace(input.Engine), own.Engine) {
				input.ConnectionID = ""
			}
			input.Engine, input.ModelID, input.ReasoningEffort = own.Engine, own.ModelID, own.ReasoningEffort
		}
	}
	answerAccount := continuedAnswerAccount(ctx, home)
	projectOwned := projectAgentSession(home.ConversationKey, home.SessionID)
	if projectOwned || crewSetupLocked(conversation.WorkspacePath, userID) {
		// A project User (crew_setup_lock.go) always runs on the project's default model, whatever the
		// request or a saved per-chat choice says (crew_setup_lock.go). The account is theirs or the company's, never
		// the project owner's personal one (decisions log, 24 Nov).
		input.Engine, input.ModelID, input.ReasoningEffort, input.ConnectionID = "", "", "", ""
		useProjectChatDefault(&input, &modelConversation, profile)
		input.ConnectionID, modelConversation.ConnectionID = "", ""
	} else if answerAccount != "" && input.ConnectionID == "" {
		input.ConnectionID = answerAccount
	}
	query, err := queryRequestForAgentProfileChat(profile, input, modelConversation)
	if err != nil {
		return QueryRequest{}, err
	}
	if err := constrainProductChatModel(ctx, &query); err != nil {
		return QueryRequest{}, err
	}
	// Another person's message to a shared agent runs as its owner set it up, in the agent's own chat (#3469), with the
	// owner's secrets (4 Nov) but none of the owner-only tools (owner, 3 Nov, decisions log).
	if ask != nil && ask.Sender != "" {
		query.SharedAgentSender = ask.Sender
	}
	// Teammate read-only BTW side-check (#7215): server-internal context key only, never settable via HTTP JSON.
	// Forces zero MCP servers, no laptop connection, no live steering, and backend tool-guard/mcp_only lock,
	// while attributing cost to the requesting teammate (AskedBy).
	if btwInfo, ok := ctx.Value(teammateBtwTurnKey{}).(teammateBtwTurnInfo); ok {
		query.TeammateBtw = true
		query.PlanMode = true
		query.EnabledServers = []string{mcpclient.NoServers}
		query.LaptopConnection = nil
		query.DisableLiveInputDelivery = true
		query.SelectedGlobalSecrets = nil
		if strings.TrimSpace(btwInfo.AskerID) != "" {
			query.AskedBy = strings.TrimSpace(btwInfo.AskerID)
		}
	}
	// Claude Code runs in the chat view. A Claude still running in a terminal from before is relaunched by this
	// turn; the conversation resumes.
	if strings.EqualFold(strings.TrimSpace(query.Provider), string(llmproviders.ProviderClaudeCode)) {
		query.ClaudeCodeTransport = llmproviders.ClaudeCodeTransportSDK
		if running := liveCodingProviderTransport(conversation.SessionID); running != "" && running != query.ClaudeCodeTransport {
			query.RestartCodingCLI = true
		}
	}
	// A chat has one account, and only the person's choice in Models changes it (owner, 2026-10-07).
	// When neither the request nor the chat names one for this provider (a new chat, or the first
	// turn after a provider switch), it is resolved here once, the same way the turn itself would
	// resolve it, and recorded on the chat below. Before, the first turn recorded none and ran on
	// the person's own account, and the second pinned the server account: a restart and a silent
	// move onto the shared account (PLAT-676).
	if projectOwned && query.Provider != "" {
		query.ConnectionID = serverDefaultConnectionID(query.Provider)
		if query.LLMConfig != nil {
			query.LLMConfig.Primary.ConnectionID = query.ConnectionID
		}
	}
	filledAccount := false
	if strings.TrimSpace(query.ConnectionID) == "" && strings.TrimSpace(query.Provider) != "" {
		query.ConnectionID = productChatDefaultAccount(ctx, userID, profile, query.Provider)
		filledAccount = true
	}
	if err := checkContinuedAnswerAccount(home, query, answerAccount); err != nil {
		return QueryRequest{}, err
	}
	// Filling in the account a chat with none recorded already ran on is not a change.
	fillsUnrecorded := filledAccount && strings.TrimSpace(conversation.ConnectionID) == ""
	// An account change is always an explicit choice here: an omitted account inherits the bound
	// one. The chat stays one conversation with its history; its CLI restarts on the new account
	// (bindRuntimeConfiguration below), and the old account's saved native session cannot resume
	// under another login, so it is not resumed.
	accountChanged := conversation.Provider != "" && !fillsUnrecorded &&
		canonicalProviderConnectionID(conversation.Provider, conversation.ConnectionID) != canonicalProviderConnectionID(query.Provider, query.ConnectionID) &&
		strings.EqualFold(strings.TrimSpace(conversation.Provider), strings.TrimSpace(query.Provider)) &&
		(strings.TrimSpace(conversation.ConnectionID) != "" || strings.TrimSpace(query.ConnectionID) != "")
	if accountChanged {
		log.Printf("[PRODUCT_CHAT] account change for conversation %q: %s -> %s (same chat, CLI restarts on the new account)", conversation.ConversationKey, canonicalProviderConnectionID(conversation.Provider, conversation.ConnectionID), canonicalProviderConnectionID(query.Provider, query.ConnectionID))
	}
	markQueryStage(ctx, "prepare_model")
	target, found, err := runningServerAPI.resolveProductResumeTargetFor(userID, conversation, isCodingAgentProvider(query.Provider, query.ModelID))
	if err != nil {
		return QueryRequest{}, fmt.Errorf("resolve saved conversation: %w", err)
	}
	markQueryStage(ctx, "prepare_history")
	if found {
		if accountChanged && target != nil {
			// Keep the visible history; start a fresh CLI session on the new account.
			target.Runtime = nil
		}
		query.resolvedResumeTarget = target
	}
	var discoveredSkills *skills.WorkspaceInventory
	var discoveredSkillsErr error
	skillSelectionEnabled := profile.Runtime.Capabilities.SkillSelection != "" && profile.Runtime.Capabilities.SkillSelection != agentprofiles.CapabilityDisabled
	if skillSelectionEnabled && strings.TrimSpace(conversation.WorkspacePath) != "" {
		discoveredSkills, discoveredSkillsErr = skills.DiscoverSkillsIn(getWorkspaceAPIURL(), conversation.WorkspacePath)
		if discoveredSkillsErr == nil && discoveredSkills != nil {
			if active := skills.ActiveProjectSkillNames(discoveredSkills); len(active) > 0 {
				query.SelectedSkills = appendUniqueStrings(query.SelectedSkills, active...)
			}
		}
	}
	if strings.TrimSpace(query.Provider) != "" {
		skillFilesDigest := conversation.SkillFilesDigest
		if workspaceref.MustParse(conversation.WorkspacePath).IsShared() {
			if discoveredSkillsErr == nil && discoveredSkills != nil {
				skillFilesDigest = skills.WorkspaceSkillDigestFromInventory(getWorkspaceAPIURL(), conversation.WorkspacePath, discoveredSkills, query.SelectedSkills)
			} else if !skillSelectionEnabled {
				if digest, err := skills.WorkspaceSkillDigest(getWorkspaceAPIURL(), conversation.WorkspacePath, query.SelectedSkills); err == nil {
					skillFilesDigest = digest
				} else {
					log.Printf("[SKILLS] workspace=%q could not check changed skill files: %v", conversation.WorkspacePath, err)
				}
			} else if discoveredSkillsErr != nil {
				log.Printf("[SKILLS] workspace=%q could not check changed skill files: %v", conversation.WorkspacePath, discoveredSkillsErr)
			}
		}
		_, restart, modelOnly, err := defaultProductConversationRegistryStore().bindRuntimeConfigurationChange(ctx, userID, profile, conversation.ConversationKey, query.Provider, query.ModelID, query.ReasoningEffort, query.EnabledServers, query.SelectedSkills, query.WorkflowContextPaths, productConversationAccount{ConnectionID: query.ConnectionID, FillsUnrecorded: fillsUnrecorded, SkillFilesDigest: skillFilesDigest})
		if err != nil {
			return QueryRequest{}, err
		}
		// A previous attempt may already have persisted the new selection while
		// leaving the old durable session alive. Check the actual retained runtime
		// too, so retrying that selection cannot deliver to the old model.
		retained, retainedExists := mcpagent.LookupSession(conversation.SessionID)
		if retainedExists {
			if handle := retained.Snapshot(); handle != nil {
				restart = restart ||
					(handle.Provider.Provider != "" && !strings.EqualFold(handle.Provider.Provider, query.Provider)) ||
					(handle.Provider.Model != "" && query.ModelID != "" && !strings.EqualFold(handle.Provider.Model, query.ModelID))
			}
		}
		if restart {
			query.DisableLiveInputDelivery = true
			// Only the model or effort changed in a Muse serve chat: Muse switches its live session
			// (session/setModel), so its background commands and helpers keep running.
			query.RestartKeepsMuse = modelOnly && strings.EqualFold(strings.TrimSpace(query.Provider), "muse-cli")
			if runningServerAPI != nil && runningServerAPI.conversationTurnOccupied(conversation.SessionID) {
				// A turn is running: never close its CLI here (PLAT-676, the second message of a chat
				// killed the first run). handleQuery queues this message and restarts the CLI when it runs.
				query.RestartCodingCLI = true
			} else {
				retireProductCodingRuntime(conversation.SessionID, "product chat: runtime configuration changed", query.RestartKeepsMuse)
			}
		}
	}
	return query, nil
}

// productChatDefaultAccount is the account a product chat that names none runs on: the person's own
// account for the provider (ownDefaultProviderAccountID, owner decision 2026-09-30), else, and for a
// global-scope profile, the server account. Typed chats, agent messages, schedules and bot turns all
// get the same one (owner, 4 Nov: agent-message turns ran on the server login instead of the
// company account the person had selected, and failed "not logged in").
func productChatDefaultAccount(ctx context.Context, userID string, profile agentprofiles.Profile, provider string) string {
	provider = strings.TrimSpace(provider)
	if profile.EffectiveScope() == agentprofiles.ProfileScopeGlobal {
		log.Printf("[CHAT_ACCOUNT] %s chat of %s: server account (the profile uses the server login)", provider, userID)
		return "global:" + provider
	}
	if own := ownDefaultProviderAccountID(ctx, userID, provider); own != "" {
		log.Printf("[CHAT_ACCOUNT] %s chat of %s: account %s (the person's own)", provider, userID, own)
		return own
	}
	log.Printf("[CHAT_ACCOUNT] %s chat of %s: server account (no own account)", provider, userID)
	return "global:" + provider
}

// retireProductCodingCLI closes a product chat's coding CLI and its retained Session.Send target, so
// the next turn relaunches the CLI with the chat's current runtime. Closing a provider CLI alone does
// not remove the transport-neutral Send target.
func retireProductCodingCLI(sessionID, reason string) {
	retireProductCodingRuntime(sessionID, reason, false)
}

// retireProductCodingRuntime is retireProductCodingCLI that, when keepMuse is set (only the model
// or effort changed) and the chat runs on Muse's serve connection, keeps the Muse process: the next
// turn reuses it and switches the model in place. Any other chat is closed as before.
func retireProductCodingRuntime(sessionID, reason string, keepMuse bool) {
	if keepMuse && musecli.MuseMSPSessionActive(sessionID) {
		log.Printf("[MUSE] event=runtime_change session=%s action=keep_process reason=model_or_effort_only", sessionID)
		if runningServerAPI != nil {
			runningServerAPI.releaseStoppedSessionTurnMarkers(sessionID)
		}
	} else {
		if keepMuse {
			log.Printf("[MUSE] event=runtime_change session=%s action=restart reason=no_serve_session", sessionID)
		}
		closeCodingCLIAndReleaseTurnMarkers(sessionID, reason)
	}
	if retained, ok := mcpagent.LookupSession(sessionID); ok {
		_ = retained.Close()
	}
}

// Fresh browser tabs may carry provisional IDs. An acknowledged continuation
// must never silently receive a different registry conversation.
func validateProductConversationContinuation(continuation bool, requested, resolved string) error {
	if continuation && (strings.TrimSpace(requested) == "" || strings.TrimSpace(requested) != strings.TrimSpace(resolved)) {
		return fmt.Errorf("conversation continuity conflict: requested session could not be verified in this workspace; reload or recover the original chat")
	}
	return nil
}

// sideChatLocks serialises side-chat creation per user and project.
var sideChatLocks sync.Map

func sideChatLock(userID, profileID, key string) *sync.Mutex {
	project, _, _ := strings.Cut(strings.TrimSpace(key), codeChatSideMarker)
	lock, _ := sideChatLocks.LoadOrStore(userID+"|"+profileID+"|"+project, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

// limitsSideChats is true for the profiles whose projects have tabs: Code projects and Crews.
func limitsSideChats(profileID string) bool { return profileID == crewProfileID || profileID == "work" }

// guardNewSideChat takes the project's side-chat lock and refuses a NEW side chat past the cap;
// the caller holds the lock until the chat exists, so two requests cannot both pass the check.
// Every route that can create a side chat's registry entry (open, resume, the shared resolver)
// goes through it. Other keys get a no-op.
func guardNewSideChat(ctx context.Context, userID, profileID, key string) (unlock func(), isNew bool, err error) {
	// One person's thread with a shared agent is not a tab and never counts against the tab limit.
	if !limitsSideChats(profileID) || !isSideChatConversationKey(key) || hiddenFromTabStrip(key) {
		return func() {}, false, nil
	}
	lock := sideChatLock(userID, profileID, key)
	lock.Lock()
	isNew, err = checkSideChatCapacity(ctx, defaultProductConversationRegistryStore(), userID, profileID, key)
	if err != nil {
		lock.Unlock()
		return nil, false, err
	}
	return lock.Unlock, isNew, nil
}

// checkSideChatCapacity reports whether key is a NEW side chat (not open yet). A project has no
// limit on its number of tabs (owner, 20 Nov); err is kept for the registry read only.
func checkSideChatCapacity(ctx context.Context, store productConversationRegistryStore, userID, profileID, key string) (isNew bool, err error) {
	project, _, _ := strings.Cut(strings.TrimSpace(key), codeChatSideMarker)
	records, err := store.projectChats(ctx, userID, profileID, project)
	if err != nil {
		return false, nil // an unreadable registry is the resolve step's error to report
	}
	for _, record := range records {
		if record.ConversationKey == strings.TrimSpace(key) {
			return false, nil // already open: not a new chat
		}
	}
	return true, nil
}

// isSideChatConversationKey accepts only a side chat's key, "<projectId>:chat:<id>";
// the main chat ("<projectId>") and anything else are never closed this way.
func isSideChatConversationKey(key string) bool {
	project, chatID, ok := strings.Cut(strings.TrimSpace(key), codeChatSideMarker)
	return ok && project != "" && !strings.Contains(project, ":") && chatID != "" && !strings.Contains(chatID, ":")
}

// handleCloseAgentProfileSideChat forgets a closed side chat (tab): its
// registry entry and saved transcripts go, so other chats can no longer message
// it. Hide only changes visibility; this explicit removal deletes its history
// (PLAT-746). Earlier close behavior retained transcripts (PLAT-648, PLAT-653).
func (api *StreamingAPI) handleCloseAgentProfileSideChat(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxAgentProfileRequestBytes))
	decoder.DisallowUnknownFields()
	// Keep the bulk-only guard in the strict close request. Older servers
	// reject this field rather than treating the action as an ordinary close.
	var input struct {
		AgentProfileConversationRequest
		ArchivedProject string `json:"archived_project,omitempty"`
	}
	if err := decoder.Decode(&input); err != nil {
		writeAgentProfileError(w, http.StatusBadRequest, "invalid product conversation request: "+err.Error())
		return
	}
	// A message schedule's own chat closes like a tab; its next run starts a new chat of its own.
	if !isSideChatConversationKey(input.ConversationKey) && !isScheduleOwnChatKey(input.ConversationKey) {
		writeAgentProfileError(w, http.StatusBadRequest, "only a side chat (tab) can be closed")
		return
	}
	if api.agentProfiles == nil {
		writeAgentProfileError(w, http.StatusServiceUnavailable, "agent profiles are unavailable")
		return
	}
	userID := productWorkspaceUserID(r.Context())
	profile, err := api.agentProfiles.Resolve(strings.TrimSpace(mux.Vars(r)["id"]), 0, userID)
	if err != nil || !userAllowedProduct(GetUserFromContext(r.Context()), profile.Product) || !canUseCapLayerProfile(r.Context(), profile.ID) {
		writeAgentProfileError(w, http.StatusNotFound, "agent profile not found")
		return
	}
	binding, _, err := resolveConversationBindingForUser(r.Context(), userID, profile, input.ConversationKey)
	if err != nil {
		writeAgentProfileError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err := crewTabWriteError(r.Context(), userID, profile.ID, binding.ConversationKey, binding.WorkspacePath); err != nil {
		externalError(w, 403, "tab_owner", err.Error())
		return
	}
	store := defaultProductConversationRegistryStore()
	current, hasCurrent, previous, err := store.history(r.Context(), userID, profile, binding)
	if err != nil {
		writeAgentProfileError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// A stopped pane may remain listed until the watchdog confirms (PLAT-815),
	// and a finished chat retains an idle coding CLI. Release both here for app
	// and MCP callers (PLAT-819); refuse a chat with a turn in flight.
	records := previous
	if hasCurrent {
		records = append([]ProductConversationRecord{current}, records...)
	}
	previewSessions := make([]string, 0, len(records))
	for _, record := range records {
		if record.SessionID != "" {
			previewSessions = append(previewSessions, record.SessionID)
		}
	}
	plan, err := api.planCrewAgentRemoval(r.Context(), userID, binding, previewSessions)
	if err != nil {
		writeAgentProfileError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	// Archive membership may have changed while the confirmation was open.
	// The existing owner, in-flight turn and removal-plan checks still apply.
	if input.ArchivedProject != "" {
		if !plan.archived || profile.ID != crewProfileID ||
			binding.ResourceID != input.ArchivedProject || binding.ConversationKey != input.ConversationKey {
			log.Printf("[ARCHIVE] event=remove_refused project=%s reason=archive_mismatch", binding.ResourceID)
			writeAgentProfileError(w, http.StatusConflict, "This agent is no longer available in this archive. Refresh and try again.")
			return
		}
		log.Printf("[ARCHIVE] event=remove_check project=%s preview=%t archived=true", binding.ResourceID, input.PreviewRemoval)
	}
	if input.PreviewRemoval || input.RemovalConfirmation == "" {
		writeAgentProfileJSON(w, http.StatusOK, plan.preview)
		return
	}
	sessionIDs := make([]string, 0, len(records))
	seen := make(map[string]bool, len(records))
	for _, record := range records {
		if record.SessionID == "" || seen[record.SessionID] {
			continue
		}
		seen[record.SessionID] = true
		if api.sessionStillWorkingAfterIdleRelease(record.SessionID) {
			writeAgentProfileError(w, http.StatusConflict, "This agent is still working. Stop it before removing it.")
			return
		}
		// The slot admits its owner; retain the transcript author check used by
		// individual history deletion before removing any of its saved sessions.
		if isCrewProjectPath(binding.WorkspacePath) {
			if data, e := ReadChatHistoryConversationHeader(userID, record.SessionID, binding.WorkspacePath); e == nil {
				author, _ := chatHistoryConversationIdentity(data)
				if author != "" && author != userID {
					externalError(w, 403, "tab_owner", "Only this tab’s owner can delete it.")
					return
				}
			}
		}
		sessionIDs = append(sessionIDs, record.SessionID)
	}
	if err := plan.apply(r.Context(), input.RemovalConfirmation, input.RemovalChoices, binding.ResourceID); err != nil {
		writeAgentProfileError(w, http.StatusConflict, err.Error())
		return
	}
	turns, err := api.readConversationTurnQueue(r.Context(), userID)
	if err != nil {
		writeAgentProfileError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, turn := range turns {
		if seen[turn.SessionID] {
			if err := api.removeConversationTurn(r.Context(), turn); err != nil {
				writeAgentProfileError(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
	}
	// Keep the registry IDs until cleanup succeeds, so a failed deletion can
	// be retried rather than leaving an undiscoverable history behind.
	for _, sessionID := range sessionIDs {
		if _, err := DeleteChatHistorySession(userID, sessionID, binding.WorkspacePath); err != nil {
			writeAgentProfileError(w, http.StatusInternalServerError, "remove agent history: "+err.Error())
			return
		}
	}
	if err := api.deleteDurableChatSessions(sessionIDs); err != nil {
		writeAgentProfileError(w, http.StatusInternalServerError, "remove agent event log: "+err.Error())
		return
	}
	if err := removeCrewSharedAgent(binding.WorkspacePath, binding.ConversationKey); err != nil {
		writeAgentProfileError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := removeCrewAgentListing(binding.ResourceID, userID, binding.ConversationKey); err != nil {
		writeAgentProfileError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Read before the record goes: who it sat under and the chats under it (crew_agent_removed.go).
	removal, tellRemoval := agentRemoval{}, false
	if limitsSideChats(profile.ID) {
		removal, tellRemoval = readAgentRemoval(r.Context(), userID, profile.ID, binding.ConversationKey)
	}
	closed, err := store.removeSlot(r.Context(), userID, profile, binding)
	if err != nil {
		writeAgentProfileError(w, http.StatusInternalServerError, "close side chat: "+err.Error())
		return
	}
	removeCrewOfflineSourceJournals(closed) // its Team-copy outbox goes with it (#7895)
	if tellRemoval {
		go api.afterAgentRemoved(context.WithoutCancel(r.Context()), removal)
	}
	if binding.ConversationKey == binding.ProjectDefaultAgentKey && binding.ManifestPath != "" {
		if err := store.writeMainChatPointer(r.Context(), binding.ManifestPath, "", ""); err != nil {
			writeAgentProfileError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	publishCrewPanelChanged(binding.ResourceID)
	log.Printf("[CREW_AGENT_REMOVE] profile=%s sessions=%d history_deleted=true", profile.ID, len(sessionIDs))
	w.WriteHeader(http.StatusNoContent)
}

// queryStages times the steps before a sent message reaches the turn runner
// (speed check, 25 Nov: sending waited 1-6 s with no log saying where). One
// [QUERY_ACCEPT] line when the steps take 300 ms or more; before_ms is the time
// spent before this handler (other middleware), when known.
type queryStages struct {
	start, last time.Time
	before      time.Duration
	parts       []string
}

func newQueryStages(w http.ResponseWriter) *queryStages {
	now := time.Now()
	q := &queryStages{start: now, last: now, before: -1}
	if rec, ok := w.(*statusCapturingResponseWriter); ok && !rec.start.IsZero() {
		q.before = now.Sub(rec.start)
	}
	return q
}

type queryStagesKey struct{}

// markQueryStage splits a send's stage into its steps (speed check, 26 Nov: the
// whole "resolve" stage took 0.2-2.3 s on every send, with no step named).
func markQueryStage(ctx context.Context, name string) {
	if q, ok := ctx.Value(queryStagesKey{}).(*queryStages); ok {
		q.mark(name)
	}
}

func (q *queryStages) mark(name string) {
	now := time.Now()
	q.parts = append(q.parts, fmt.Sprintf("%s_ms=%d", name, now.Sub(q.last).Milliseconds()))
	q.last = now
}

func (q *queryStages) log(session string) {
	total := time.Since(q.start)
	if total < 300*time.Millisecond && q.before < 300*time.Millisecond {
		return
	}
	log.Printf("[QUERY_ACCEPT] session=%s before_ms=%d %s total_ms=%d", session, q.before.Milliseconds(), strings.Join(q.parts, " "), total.Milliseconds())
}
