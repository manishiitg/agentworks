package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowtypes"
	mcpagent "github.com/manishiitg/mcpagent/agent"
	unifiedevents "github.com/manishiitg/mcpagent/events"

	"github.com/gorilla/mux"
)

// AgentProfileSideChat is one open tab of a Code or Crew project as the server knows it
// (canonical wire DTO in pkg/apicontract).
type AgentProfileSideChat = apicontract.SidebarAgent

// handleListAgentProfileSideChats lists the caller's open side tabs of one project: GET /api/agent-profiles/{id}/side-chats
// ?project_id=…. A tab another chat opened (open_project_chat, the code tool) exists only here until a browser asks, so
// the project screen reads this list and opens the tabs it does not have yet.
func (api *StreamingAPI) handleListAgentProfileSideChats(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	started := time.Now() // slot below includes the Mac routing check
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if mux.Vars(r)["id"] == crewProfileID && (api.routeCrewMemberMacTabs(w, r, projectID) || api.routeCrewMacTabs(w, r, projectID)) {
		return
	}
	userID, slot, ok := api.agentProfileConversationSlot(w, r, projectID)
	if !ok {
		return
	}
	if !limitsSideChats(slot.profile.ID) {
		writeAgentProfileJSON(w, http.StatusOK, []AgentProfileSideChat{})
		return
	}
	timing := &sideChatTiming{slot: time.Since(started)}
	out, err := api.sideChatsTimed(r, userID, slot, projectID, timing)
	if err != nil {
		log.Printf("[SIDE_CHATS] project=%s caller=%s outcome=unavailable reason=%s", projectID, userID, chatRegistryReadReason(err))
		writeAgentProfileError(w, http.StatusServiceUnavailable, "Chats are temporarily unavailable. Try again.")
		return
	}
	if slot.profile.ID == crewProfileID && !IsLocalMode() && !crewRelayTwin(projectID) {
		macStarted := time.Now()
		out = withServerCrewMacTabs(r.Context(), projectID, GetUserIDFromContext(r.Context()), out)
		timing.mac = time.Since(macStarted)
	}
	// Opening another project waits on this list (PLAT-746-840): name the slow step instead of guessing.
	if total := time.Since(started); total >= sideChatSlowAfter {
		log.Printf("[SIDE_CHATS] slow switch=%q project=%s total=%s slot=%s records=%s identities=%s rows=%s schedules=%s last_message=%s mac=%s tabs=%d", clientSwitchID(r), projectID,
			total.Round(time.Millisecond), timing.slot.Round(time.Millisecond), timing.records.Round(time.Millisecond), timing.identities.Round(time.Millisecond),
			timing.rows.Round(time.Millisecond), timing.schedules.Round(time.Millisecond), timing.lastMessage.Round(time.Millisecond), timing.mac.Round(time.Millisecond), len(out))
	}
	writeAgentProfileJSON(w, http.StatusOK, out)
}

const sideChatSlowAfter = 300 * time.Millisecond

// sideChatTiming is where one list of a project's agents spent its time (log only).
type sideChatTiming struct{ slot, records, identities, rows, schedules, lastMessage, mac time.Duration }

// handleOrderAgentProfileSideChats saves the order the person dragged their side tabs into: POST
// /api/agent-profiles/{id}/side-chats/order {"project_id": …, "conversation_keys": [first, …]}. It answers with the
// list in its new order, which the screen shows as it is.
func (api *StreamingAPI) handleOrderAgentProfileSideChats(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var input struct {
		ProjectID        string   `json:"project_id"`
		ConversationKeys []string `json:"conversation_keys"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxAgentProfileRequestBytes)).Decode(&input); err != nil || len(input.ConversationKeys) > maxProjectChatsPerRequest {
		writeAgentProfileError(w, http.StatusBadRequest, "send the project and its tabs in their new order")
		return
	}
	projectID := strings.TrimSpace(input.ProjectID)
	if api.crewMacTwinForOwner(r, projectID) || crewTeamMemberOnMac(projectID, GetUserIDFromContext(r.Context())) {
		writeAgentProfileError(w, http.StatusConflict, "Arrange this project's tabs on your Mac.")
		return
	}
	userID, slot, ok := api.agentProfileConversationSlot(w, r, projectID)
	if !ok {
		return
	}
	if !limitsSideChats(slot.profile.ID) {
		writeAgentProfileError(w, http.StatusBadRequest, "this product has no tabs to order")
		return
	}
	if err := defaultProductConversationRegistryStore().setSideChatOrder(r.Context(), userID, slot.profile.ID, projectID, input.ConversationKeys); err != nil {
		writeAgentProfileError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	out, err := api.sideChatsFor(r, userID, slot, projectID)
	if err != nil {
		writeAgentProfileError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeAgentProfileJSON(w, http.StatusOK, out)
}

// handlePinAgentProfileSideChat saves whether a side tab stays on the strip (unpinned = archived): POST
// /api/agent-profiles/{id}/side-chats/pin {"project_id": …, "conversation_key": …, "pinned": true}. It answers with the list.
func (api *StreamingAPI) handlePinAgentProfileSideChat(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var input struct {
		ProjectID       string `json:"project_id"`
		ConversationKey string `json:"conversation_key"`
		Pinned          bool   `json:"pinned"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxAgentProfileRequestBytes)).Decode(&input); err != nil || strings.TrimSpace(input.ConversationKey) == "" {
		writeAgentProfileError(w, http.StatusBadRequest, "send the project, the tab and whether it is pinned")
		return
	}
	projectID := strings.TrimSpace(input.ProjectID)
	if api.crewMacTwinForOwner(r, projectID) || crewTeamMemberOnMac(projectID, GetUserIDFromContext(r.Context())) {
		writeAgentProfileError(w, http.StatusConflict, "Arrange this project's tabs on your Mac.")
		return
	}
	userID, slot, ok := api.agentProfileConversationSlot(w, r, projectID)
	if !ok {
		return
	}
	if !limitsSideChats(slot.profile.ID) {
		writeAgentProfileError(w, http.StatusBadRequest, "this product has no tabs to pin")
		return
	}
	tab, found, err := crewViewTabs.forKey(r.Context(), userID, slot.profile.ID, strings.TrimSpace(input.ConversationKey), slot.binding.WorkspacePath)
	if err != nil {
		writeAgentProfileError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := defaultProductConversationRegistryStore().setSideChatPinned(r.Context(), userID, slot.profile.ID, projectID, input.ConversationKey, input.Pinned, found && tab.OwnerID != userID); err != nil {
		writeAgentProfileError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	// Archiving your own agent also takes it out of the Team (owner, 28 Nov: "hide should also remove it from team
	// share"). Unarchiving does not share it again. With no Team there is nothing to take back.
	if !input.Pinned && !(found && tab.OwnerID != userID) {
		onlyMe, off := crewTeamAudienceOnlyMe, false
		if err := api.setOwnAgentTeam(r.Context(), userID, strings.TrimSpace(input.ConversationKey), crewTeamAgentRuleChange{Pair: &onlyMe, Share: &off}); err != nil {
			log.Printf("[CREW_TEAM] project=%s event=archive_unshare_skipped user=%s reason=%q", projectID, logUsernameForUserID(userID), err.Error())
		}
	}
	out, err := api.sideChatsFor(r, userID, slot, projectID)
	if err != nil {
		writeAgentProfileError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeAgentProfileJSON(w, http.StatusOK, out)
}

// sideChatsFor lists the caller's open side tabs of one project in the order the person arranged them; tabs they
// have not placed follow, oldest key first.
func (api *StreamingAPI) sideChatsFor(r *http.Request, userID string, slot profileAndBinding, projectID string) ([]AgentProfileSideChat, error) {
	return api.sideChatsTimed(r, userID, slot, projectID, nil)
}

func (api *StreamingAPI) sideChatsTimed(r *http.Request, userID string, slot profileAndBinding, projectID string, timing *sideChatTiming) ([]AgentProfileSideChat, error) {
	if timing == nil {
		timing = &sideChatTiming{}
	}
	readCtx, endReads := startDirectoryRegistryReads(r.Context())
	defer endReads()
	r = r.WithContext(readCtx)
	step := time.Now()
	owned, err := crewViewTabs.records(r.Context(), userID, slot.profile.ID, projectID, slot.binding.WorkspacePath, nil)
	if err != nil {
		return nil, err
	}
	timing.records, step = time.Since(step), time.Now()
	// The caller's own pins for tabs other owners control (setSideChatPinned).
	mine, err := defaultProductConversationRegistryStore().agentIdentities(r.Context(), userID, slot.profile.ID, projectID)
	if err != nil {
		return nil, err
	}
	timing.identities, step = time.Since(step), time.Now()
	out := []AgentProfileSideChat{}
	var main *AgentProfileSideChat
	// Every person's default chat in a Crew is their default agent (owner, 5 Nov), named and described on its own chat like any
	// agent (owner, 25 Nov, #4046: a project has no description). The left menu's person headings tell two people's
	// Mains apart.
	joinDefault := crewTeamJoinAgentDefaults(userID, projectID, slot.binding.WorkspacePath)
	// An online agent's icon is on the project's Team record, next to its limits.
	var team crewTeam
	if !IsLocalMode() && crewLivesOnServer(projectID) {
		team, _ = readCrewTeam(projectID)
	}
	for _, tab := range owned {
		record := tab.Record
		// /btw and /review copies are not tabs of the strip.
		if hiddenFromTabStrip(record.ConversationKey) {
			continue
		}
		defaultChat := record.IsDefaultAgent || record.ConversationKey == crewOwnerDefaultChatKey(projectID, tab.OwnerID)
		ownMain := tab.OwnerID == userID && defaultChat
		// The Mac builds the shared card from these rows. Keep its fields in
		// one place: the former side-tab branch silently dropped examples (#8389).
		row := AgentProfileSideChat{
			ConversationKey: record.ConversationKey, ConversationID: record.ConversationID, SessionID: record.SessionID,
			TabOwnerID: tab.OwnerID, CanWrite: tab.OwnerID == userID,
			CoOwnerRead: tab.OwnerID != userID && crewCoOwnerReadsChat(projectID, tab.OwnerID, userID, record),
			Purpose: tab.Identity.Purpose, Examples: tab.Identity.Examples,
			Pinned: !tab.Identity.Unpinned, Position: tab.Identity.Position,
			HasInstructions: tab.OwnerID == userID && strings.TrimSpace(tab.Identity.Instructions) != "",
		}
		if agent, ok := team.registeredAgent(tab.OwnerID, record.ConversationKey); ok {
			row.Icon = agent.Rule.Icon
		}
		if ownMain && main == nil && r.URL.Query().Get("with_default") == "1" {
			main = &row
			main.Name, main.IsDefaultAgent = defaultAgentName(tab.Identity.Name, tab.Identity.GeneratedName), true
			main.TeamNewInTeam = joinDefault(record)
			if runtime, err := effectiveProfileChatModel(slot.profile, slot.binding, record, tab.Identity); err == nil {
				main.Provider, main.ModelID = runtime.Provider, runtime.ModelID
			}
		}
		if ownMain || !isSideChatConversationKey(record.ConversationKey) || !workspacePathsMatchForUser(userID, record.WorkspacePath, slot.binding.WorkspacePath) {
			continue
		}
		id := strings.TrimPrefix(record.ConversationKey, projectID+codeChatSideMarker)
		name := firstNonEmptyTrimmed(tab.Identity.Name, "Chat "+id)
		// Another person's default agent by its own name, never its key ("Chat root-…", owner 5 Nov), with its own purpose.
		otherDefault := tab.OwnerID != userID && (defaultChat || strings.HasPrefix(id, "root-"))
		if otherDefault {
			name = defaultAgentName(tab.Identity.Name, tab.Identity.GeneratedName)
		}
		row.Name, row.TabOwnerName = name, crewOwnerDisplayName(tab.OwnerID)
		row.ForkedFrom, row.Worker = tab.Identity.ForkedFrom, tab.Identity.workerOn()
		if row.CanWrite && len(row.Examples) > 0 {
			logOnChange("side_card|"+userID+"|"+record.ConversationKey, "[SIDE_CHATS] event=card_examples project=%s tab=%s count=%d", projectID, id, len(row.Examples))
		}
		if strings.HasPrefix(id, "rc-") || (api.rcManager != nil && api.rcManager.isExternalTab(record.ConversationKey)) {
			row.Source = rcSourceClaudeCode
		}
		if tab.OwnerID == userID {
			if strings.HasPrefix(id, "rc-") {
				inTeam := false
				row.TeamNewInTeam = &inTeam
			} else {
				row.TeamNewInTeam = joinDefault(record)
			}
		}
		if row.WorkContext == nil && api.rcManager != nil {
			row.WorkContext = api.rcManager.workContextFor(record.ConversationKey)
		}
		if tab.Identity.ContinuedFromMac {
			row.ContinuedFromMac = crewPersonShortName(tab.OwnerID)
			logOnChange("continued_row|"+userID+"|"+record.ConversationKey, "[CONTINUE_ONLINE] event=sidebar_row project=%s chat=%s viewer=%s own=%t nested=%t", projectID, record.ConversationKey, userID, row.CanWrite, row.ForkedFrom != "")
		}
		if tab.Identity.ContinuedOnlineAs != "" {
			row.ContinuedOnline = tab.Identity.ContinuedOnlineAs
		}
		if row.ForkedFrom != "" {
			logOnChange("worker_mark|"+record.ConversationKey, "[WORKER] event=menu_mark chat=%s parent=%s worker=%t", record.ConversationKey, row.ForkedFrom, row.Worker)
		}
		if runtime, err := effectiveProfileChatModel(slot.profile, slot.binding, record, tab.Identity); err == nil {
			row.Provider, row.ModelID = runtime.Provider, runtime.ModelID
		}
		if own, ok := mine[record.ConversationKey]; ok && tab.OwnerID != userID {
			row.Pinned = !own.Unpinned
		}
		if agentID := publicationAgentID(record.ConversationKey); agentID != "" {
			if p, e := readPublishedAgent(contextWithoutPublication(r.Context()), agentProfileRuntimeWorkspace(userID, slot.binding.WorkspacePath), agentID); e == nil && p != nil {
				row.AgentID, row.Provider, row.ModelID, row.ConnectionID = p.AgentID, p.Provider, p.ModelID, p.ConnectionID
				row.Name = p.Name
			}
		}
		out = append(out, row)
	}
	timing.rows, step = time.Since(step), time.Now()
	out = append(out, scheduleOwnChatRows(r.Context(), userID, slot.profile.ID, projectID, slot.binding.WorkspacePath, mine)...)
	timing.schedules = time.Since(step)
	// The default agent is placed, pinned and hidden like any agent (owner, 25 Nov, #4046: the default agent is not special).
	if main != nil {
		out = append(out, *main)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Position, out[j].Position
		if (a > 0) != (b > 0) {
			return a > 0
		}
		if a != b {
			return a < b
		}
		return out[i].ConversationKey < out[j].ConversationKey
	})
	// Each agent's last message time, so the left menu still shows "2m" after an app restart, when no session is live
	// yet (#3406). The time only: a teammate's message text follows their chat-sharing rule elsewhere.
	if slot.profile.ID == crewProfileID {
		step = time.Now()
		withSideChatLastMessageAt(r.Context(), projectID, out, nil)
		timing.lastMessage = time.Since(step)
	}
	return out, nil
}

func withSideChatLastMessageAt(ctx context.Context, projectID string, rows []AgentProfileSideChat, main *AgentProfileSideChat) {
	byOwner := map[string]map[string]crewTeamMessagePreview{}
	set := func(row *AgentProfileSideChat) {
		if row.TabOwnerID == "" {
			return
		}
		previews, ok := byOwner[row.TabOwnerID]
		if !ok {
			previews = crewTeamMessagePreviews(ctx, row.TabOwnerID, projectID)
			byOwner[row.TabOwnerID] = previews
		}
		row.LastMessageAt = previews[row.ConversationKey].LastMessageAt
	}
	for i := range rows {
		set(&rows[i])
	}
	if main != nil {
		set(main)
	}
}

// scheduleOwnChatRows lists the person's message schedules that run in their own chat (owner, 9 Nov: "Its own chat",
// kept across runs and shown with the Crew's chats), once the schedule has run. The chat is named after the schedule.
// Only the schedule's owner has it, and they may reply there (owner, 22 Nov; replaces 10 Nov's read-only schedule
// chat): the next run continues the same conversation. Function, webhook and new-chat-each-run conversations are never listed.
func scheduleOwnChatRows(ctx context.Context, userID, profileID, projectID, workspace string, mine map[string]ProductAgentIdentity) []AgentProfileSideChat {
	chats, err := defaultProductConversationRegistryStore().scheduleOwnChats(ctx, userID, profileID, projectID)
	if err != nil || len(chats) == 0 {
		return nil
	}
	schedules, err := readProjectSchedules(ctx, workspace)
	if err != nil {
		return nil
	}
	rows := []AgentProfileSideChat{}
	for _, schedule := range schedules {
		if schedule.Action.Type == "run" || schedule.Action.Conversation != runDestinationIsolated {
			continue
		}
		key := isolatedAutomationConversationKey(projectID, "schedule", schedule.ID)
		record, ok := chats[key]
		if !ok {
			continue
		}
		identity := mine[key]
		rows = append(rows, AgentProfileSideChat{ConversationKey: key, ConversationID: record.ConversationID, SessionID: record.SessionID,
			Name: firstNonEmptyTrimmed(schedule.Name, "Schedule"), Position: identity.Position, Pinned: !identity.Unpinned,
			TabOwnerID: userID, CanWrite: true, Purpose: "This schedule's conversation; reply here and the next run continues it. Change the schedule from Schedules."})
	}
	return rows
}

// AgentProfileChatModel is one chat's own model on the Crew's Models page; an empty Engine follows the Crew's model.
type AgentProfileChatModel struct {
	ConversationKey string `json:"conversation_key"`
	ConnectionID    string `json:"connection_id,omitempty"`
	Engine          string `json:"engine,omitempty"`
	ModelID         string `json:"model_id,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	DisplayLabel    string `json:"display_label,omitempty"`
}

type AgentProfileEffectiveChatModel struct {
	AgentProfileChatModel
	Provider string `json:"provider"`
	OwnModel bool   `json:"own_model"`
	Error    string `json:"error,omitempty"`
}

// Resolve metadata with the same engine/model validator used for a turn.
// Only the current project choice and an explicit chat choice participate.
func effectiveProfileChatModel(profile agentprofiles.Profile, binding productConversationBinding, chat ProductConversationRecord, own ProductAgentIdentity) (AgentProfileEffectiveChatModel, error) {
	provider, model := resolveProfileRuntimeModel(profile.Runtime, "", "")
	connection, effort := "", ""
	if builder := presetPrimaryLLMForChat(binding.ProjectLLMConfig); builder != nil {
		provider, model, connection = builder.Provider, builder.ModelID, builder.ConnectionID
		effort, _ = builder.Options["reasoning_effort"].(string)
	}
	engine := ""
	for _, option := range profile.Runtime.ProviderOptions {
		if option.Provider == provider {
			engine = option.ID
			if effort == "" {
				effort, _ = option.Options["reasoning_effort"].(string)
			}
			break
		}
	}
	if own.Engine != "" {
		option, offered := findProviderOptionByID(profile.Runtime.ProviderOptions, own.Engine)
		if !offered {
			return AgentProfileEffectiveChatModel{}, fmt.Errorf("chat engine %q is unavailable", own.Engine)
		}
		if own.ConnectionID != "" {
			connection = own.ConnectionID
		} else if option.Provider != provider {
			connection = ""
		}
		engine, model, effort = own.Engine, own.ModelID, own.ReasoningEffort
	}
	if engine == "" {
		return AgentProfileEffectiveChatModel{}, fmt.Errorf("the project's model provider is unavailable")
	}
	// An explicit engine/model avoids the legacy runtime fallback. Keep the
	// current account binding: turn admission retains it only for this provider.
	query, err := queryRequestForAgentProfileChat(profile, AgentProfileChatRequest{Message: "Model metadata", Engine: engine, ModelID: model, ConnectionID: connection, ReasoningEffort: effort}, chat)
	if err != nil {
		return AgentProfileEffectiveChatModel{}, err
	}
	return AgentProfileEffectiveChatModel{
		AgentProfileChatModel: AgentProfileChatModel{ConversationKey: chat.ConversationKey, Engine: engine, ModelID: query.ModelID, ReasoningEffort: query.ReasoningEffort, ConnectionID: query.ConnectionID},
		Provider:              query.Provider, OwnModel: own.Engine != "",
	}, nil
}

// rememberOwnerProjectModel makes the project main owner's explicit chat model the project's fallback (owner, 26 Nov):
// chats with no model of their own (schedules, agent messages, shared asks, the project's Users) run on the owner's
// last-used model. It is stored where the project model always was, the project's llm_config. A non-owner's pick and
// a reset to the fallback (empty engine) change only that chat. It returns the saved fallback, or nil.
func rememberOwnerProjectModel(ctx context.Context, userID string, profile agentprofiles.Profile, workspacePath string, choice AgentProfileChatModel) *workflowtypes.PresetLLMConfig {
	engine := strings.TrimSpace(choice.Engine)
	if engine == "" || !isProjectProfileID(profile.ID) || !crewProjectOwnedByCallerStrict(userID, workspacePath) {
		return nil
	}
	option, offered := findProviderOptionByID(profile.Runtime.ProviderOptions, engine)
	if !offered || strings.TrimSpace(option.Provider) == "" {
		return nil
	}
	pin := &workflowtypes.AgentLLMConfig{Provider: option.Provider, ModelID: firstNonEmptyTrimmed(choice.ModelID, option.ModelID), ConnectionID: strings.TrimSpace(choice.ConnectionID)}
	if effort := strings.TrimSpace(choice.ReasoningEffort); effort != "" {
		pin.Options = map[string]any{"reasoning_effort": effort}
	}
	var saved *workflowtypes.PresetLLMConfig
	err := mutateProjectRuntimeManifest(ctx, profile.ID, workspacePath, func(_ map[string]any, capabilities map[string]any) (bool, error) {
		// Keep the other llm_config settings (knowledge, background model); only the chat model is the owner's pick.
		config := workflowtypes.PresetLLMConfig{}
		if encoded, err := json.Marshal(capabilities["llm_config"]); err == nil {
			_ = json.Unmarshal(encoded, &config)
		}
		config.SchemaVersion, config.Mode, config.BuilderLLM = 2, "explicit", pin
		config.Provider, config.ConnectionID, config.TieredConfig = "", "", nil
		capabilities["llm_config"] = config
		saved = &config
		return true, nil
	})
	if err != nil {
		log.Printf("[CHAT_MODELS] owner fallback not saved project=%s: %v", workspacePath, err)
		return nil
	}
	log.Printf("[CHAT_MODELS] owner fallback saved project=%s provider=%s model=%s effort_set=%t account_set=%t", workspacePath, pin.Provider, pin.ModelID, pin.Options != nil, pin.ConnectionID != "")
	return saved
}

// startOnOpenerModel pins a new chat to the model of the chat it was opened from (owner, 26 Nov), so a new agent
// continues on what the person was using. A chat with its own model keeps it; a project User always runs on the
// project's fallback; an opener in another project, or a model this person may not use, changes nothing.
func (api *StreamingAPI) startOnOpenerModel(ctx context.Context, userID string, profile agentprofiles.Profile, binding productConversationBinding, chatKey, openerKey string) {
	chatKey, openerKey = strings.TrimSpace(chatKey), strings.TrimSpace(openerKey)
	if !isProjectProfileID(profile.ID) || openerKey == "" || openerKey == chatKey || crewResourceProjectID(openerKey) != crewResourceProjectID(chatKey) || crewSetupLocked(binding.WorkspacePath, userID) {
		return
	}
	store := defaultProductConversationRegistryStore()
	if own, err := store.agentIdentity(ctx, userID, profile.ID, chatKey); err != nil || own.Engine != "" {
		return
	}
	opener, found, err := crewTabForKey(ctx, userID, profile.ID, openerKey, binding.WorkspacePath)
	if err != nil || !found {
		log.Printf("[CHAT_MODELS] new chat %s: opener %s not found (%v); it uses the project fallback", chatKey, openerKey, err)
		return
	}
	model, err := effectiveProfileChatModel(profile, binding, opener.Record, opener.Identity)
	if err != nil {
		log.Printf("[CHAT_MODELS] new chat %s: opener %s model unavailable: %v", chatKey, openerKey, err)
		return
	}
	choice := AgentProfileChatModel{Engine: model.Engine, ModelID: model.ModelID, ReasoningEffort: model.ReasoningEffort, ConnectionID: model.ConnectionID}
	if opener.OwnerID != userID {
		choice.ConnectionID = "" // another owner's tab: never their personal account
	}
	if status, reason := api.chatModelChoiceRefusal(ctx, userID, profileAndBinding{profile: profile, binding: binding}, choice); status != 0 {
		log.Printf("[CHAT_MODELS] new chat %s: opener %s model not usable here: %s", chatKey, openerKey, reason)
		return
	}
	if _, err := store.setAgentModel(ctx, userID, profile.ID, chatKey, choice.Engine, choice.ModelID, choice.ReasoningEffort, choice.ConnectionID, userID); err != nil {
		log.Printf("[CHAT_MODELS] new chat %s: opener model not saved: %v", chatKey, err)
		return
	}
	log.Printf("[CHAT_MODELS] new chat %s starts on opener %s model engine=%s model=%s", chatKey, openerKey, choice.Engine, choice.ModelID)
}

// Presentation only: the provider catalog owns readable names; model IDs and
// the runtime selection sent to a turn stay unchanged.
func chatModelDisplayLabel(runtime agentprofiles.RuntimePolicy, engine, modelID string) string {
	provider := engine
	for _, option := range runtime.ProviderOptions {
		if option.ID == engine || option.Provider == engine {
			provider = option.Provider
			if modelID == "" {
				modelID = option.ModelID
			}
			break
		}
	}
	label := providerDisplayLabel(provider)
	model := modelNameForProviderModel(provider, modelID)
	if strings.EqualFold(modelID, "auto") {
		model = "auto"
	}
	if provider == "claude-code" {
		model = strings.TrimPrefix(model, "Claude ")
	}
	model = strings.TrimSuffix(model, " (Cursor Agent CLI)")
	if model == "" {
		model = "default"
	}
	if label == "" {
		return model
	}
	return label + " · " + model
}

// newProjectChatModel is the model a project made on the New project page starts on (defaultCrewLLMConfig), or nil.
func newProjectChatModel(profile agentprofiles.Profile) map[string]string {
	config := defaultCrewLLMConfig(profile)
	builder, _ := config["builder_llm"].(map[string]interface{})
	provider, _ := builder["provider"].(string)
	if provider == "" {
		return nil
	}
	model, _ := builder["model_id"].(string)
	options, _ := builder["options"].(map[string]interface{})
	effort, _ := options["reasoning_effort"].(string)
	return map[string]string{"display_label": chatModelDisplayLabel(profileWithProductDefault(context.Background(), profile).Runtime, provider, model), "reasoning_effort": effort}
}

// handleAgentProfileChatModels lists (GET ?project_id=) or sets (POST) the model of each chat of one project: the
// main chat and its tabs. Only the person whose chats they are changes them, by hand (owner, 2026-10-19).
func (api *StreamingAPI) handleAgentProfileChatModels(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var input AgentProfileChatModel
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if r.Method == http.MethodPost {
		var body struct {
			ProjectID string `json:"project_id"`
			AgentProfileChatModel
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, maxAgentProfileRequestBytes)).Decode(&body); err != nil {
			writeAgentProfileError(w, http.StatusBadRequest, "send the project, the chat and its model")
			return
		}
		projectID, input = strings.TrimSpace(body.ProjectID), body.AgentProfileChatModel
	}
	// The New project page, before any project exists: the model a new project starts on (#4472).
	if r.Method == http.MethodGet && projectID == "" && api.agentProfiles != nil {
		profile, err := api.agentProfiles.Resolve(strings.TrimSpace(mux.Vars(r)["id"]), 0, productWorkspaceUserID(r.Context()))
		if err != nil || !userAllowedProduct(GetUserFromContext(r.Context()), profile.Product) {
			writeAgentProfileError(w, http.StatusNotFound, "agent profile not found")
			return
		}
		response := map[string]any{}
		if model := newProjectChatModel(profile); model != nil {
			response["new_chat_model"] = model
		}
		writeAgentProfileJSON(w, http.StatusOK, response)
		return
	}
	if mux.Vars(r)["id"] == crewProfileID && projectID != "" && api.routeCrewMacChatModels(w, r, projectID, input) {
		return
	}
	// Phase timings: a reasoning change on server C took 14 s with no log of where (PLAT-872-76).
	started := time.Now()
	userID, slot, ok := api.agentProfileConversationSlot(w, r, projectID)
	if !ok {
		return
	}
	slotDone := time.Now()
	// A project User (crew_setup_lock.go) sees the project's model and cannot change it.
	if crewSetupLocked(slot.binding.WorkspacePath, userID) {
		slot.canBuild = false
		if r.Method == http.MethodPost {
			externalError(w, http.StatusForbidden, "setup_locked", crewSetupLockedRefusal(slot.binding.WorkspacePath))
			return
		}
	}
	// PLAT-746: opening an already-loaded chat only needs fresh project admission,
	// not every tab's model/account resolution. Use the identical slot check above.
	if r.Method == http.MethodGet && r.URL.Query().Get("access_only") == "1" {
		log.Printf("[CHAT_MODELS] navigation project=%s slot=%s", projectID, slotDone.Sub(started).Round(time.Millisecond))
		writeAgentProfileJSON(w, http.StatusOK, map[string]any{"can_open_models": slot.canBuild})
		return
	}
	store := defaultProductConversationRegistryStore()
	var changedKey string
	var beforeIdentity ProductAgentIdentity
	beforeProjectConfig := slot.binding.ProjectLLMConfig
	if r.Method == http.MethodPost {
		key := strings.TrimSpace(input.ConversationKey)
		if key != projectID && !strings.HasPrefix(key, projectID+codeChatSideMarker) {
			writeAgentProfileError(w, http.StatusBadRequest, "that chat is not part of this project")
			return
		}
		if key == projectID {
			key = slot.binding.ConversationKey
		}
		if err := crewTabWriteError(r.Context(), userID, slot.profile.ID, key, slot.binding.WorkspacePath); err != nil {
			externalError(w, 403, "tab_owner", err.Error())
			return
		}
		// The picker can still send an account that was removed since it was saved; that used to refuse every
		// switch with a 403, including the switch the refusal itself asks for. Switch onto the default account instead.
		if id := strings.TrimSpace(input.ConnectionID); id != "" && providerAccountRemoved(r.Context(), id) {
			log.Printf("[CHAT_MODELS] switch names removed account %s; using the default account project=%s", id, projectID)
			input.ConnectionID = ""
		}
		if status, message := api.chatModelChoiceRefusal(r.Context(), userID, slot, input); status != 0 {
			writeAgentProfileError(w, status, message)
			return
		}
		previous, readErr := store.agentIdentity(r.Context(), userID, slot.profile.ID, key)
		if readErr != nil {
			writeAgentProfileError(w, http.StatusInternalServerError, "Could not read this chat's model")
			return
		}
		beforeIdentity = previous
		if _, err := store.setAgentModel(r.Context(), userID, slot.profile.ID, key, input.Engine, input.ModelID, input.ReasoningEffort, input.ConnectionID, userID); err != nil {
			writeAgentProfileError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		if opt, ok := findProviderOptionByID(slot.profile.Runtime.ProviderOptions, input.Engine); ok && strings.TrimSpace(opt.Provider) != "" {
			modelID := strings.TrimSpace(input.ModelID)
			if modelID == "" {
				modelID = strings.TrimSpace(opt.ModelID)
			}
			if mcpagent.ClearModelNotFoundSkip(opt.Provider, modelID, input.ConnectionID) {
				log.Printf("[MODEL_NOT_FOUND] event=cleared provider=%s model=%s account=%q reason=repicked", opt.Provider, modelID, canonicalProviderConnectionID(opt.Provider, input.ConnectionID))
			}
		}
		if fallback := rememberOwnerProjectModel(r.Context(), userID, slot.profile, slot.binding.WorkspacePath, input); fallback != nil {
			slot.binding.ProjectLLMConfig = fallback
		}
		changedKey = key
	}
	saveDone := time.Now()
	allTabs, err := crewOwnerChatRecords(r.Context(), userID, slot.profile.ID, projectID, slot.binding.WorkspacePath)
	recordsDone := time.Now()
	if err != nil {
		writeAgentProfileError(w, 500, err.Error())
		return
	}
	identities := map[string]ProductAgentIdentity{}
	tabOwners := map[string]string{}
	for _, tab := range allTabs {
		identities[tab.Record.ConversationKey] = tab.Identity
		tabOwners[tab.Record.ConversationKey] = tab.OwnerID
	}
	out := []AgentProfileChatModel{}
	for key, identity := range identities {
		if tabOwners[key] != userID {
			identity.ConnectionID = ""
		}
		if identity.Engine != "" {
			out = append(out, AgentProfileChatModel{ConversationKey: key, Engine: identity.Engine, ModelID: identity.ModelID, ReasoningEffort: identity.ReasoningEffort, ConnectionID: identity.ConnectionID, DisplayLabel: chatModelDisplayLabel(slot.profile.Runtime, identity.Engine, identity.ModelID)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ConversationKey < out[j].ConversationKey })
	effective := []AgentProfileEffectiveChatModel{}
	for _, tab := range allTabs {
		chat := tab.Record
		if publicationAgentID(chat.ConversationKey) != "" || !workspacePathsMatchForUser(userID, chat.WorkspacePath, slot.binding.WorkspacePath) {
			continue
		}
		row, err := effectiveProfileChatModel(slot.profile, slot.binding, chat, identities[chat.ConversationKey])
		if err == nil && tab.OwnerID == userID {
			query := QueryRequest{Provider: row.Provider, ModelID: row.ModelID, ConnectionID: row.ConnectionID}
			err = constrainProductChatModel(r.Context(), &query)
			row.ModelID = query.ModelID
		}
		if err != nil {
			// One unavailable selection must not hide other chats or prevent
			// opening Models to repair it. Do not invent a replacement runtime.
			effective = append(effective, AgentProfileEffectiveChatModel{AgentProfileChatModel: AgentProfileChatModel{ConversationKey: chat.ConversationKey, DisplayLabel: "Model unavailable"}, OwnModel: identities[chat.ConversationKey].Engine != "", Error: "Choose an available model in the model menu in the message box."})
			continue
		}
		if tab.OwnerID != userID {
			row.ConnectionID = ""
		}
		row.DisplayLabel = chatModelDisplayLabel(slot.profile.Runtime, row.Engine, row.ModelID)
		if changedKey == chat.ConversationKey && tab.OwnerID == userID && api.eventStore != nil {
			beforeBinding := slot.binding
			beforeBinding.ProjectLLMConfig = beforeProjectConfig
			before, beforeErr := effectiveProfileChatModel(slot.profile, beforeBinding, chat, beforeIdentity)
			beforeConn := canonicalProviderConnectionID(before.Provider, before.ConnectionID)
			afterConn := canonicalProviderConnectionID(row.Provider, row.ConnectionID)
			if beforeErr == nil && (before.Provider != row.Provider || before.ModelID != row.ModelID || before.ReasoningEffort != row.ReasoningEffort || beforeConn != afterConn) {
				previousLabel := chatModelDisplayLabel(slot.profile.Runtime, before.Engine, before.ModelID)
				fields := map[string]interface{}{"previous_model": previousLabel, "model": row.DisplayLabel, "previous_effort": before.ReasoningEffort, "effort": row.ReasoningEffort}
				if beforeConn != afterConn {
					fields["account_changed"] = true
				}
				now := time.Now()
				event := unifiedevents.NewAgentEvent(storeevents.NewGenericEventData("chat_model_changed", fields))
				event.SessionID = chat.SessionID
				api.eventStore.SetSessionOwner(chat.SessionID, userID)
				if err := api.eventStore.SetSessionPersistenceClass(chat.SessionID, storeevents.SessionPersistenceInteractiveChat); err == nil {
					err = api.eventStore.AddEventChecked(chat.SessionID, storeevents.Event{ID: "model-change:" + uuid.NewString(), Type: "chat_model_changed", Timestamp: now, SessionID: chat.SessionID, Data: event})
					if err != nil {
						log.Printf("[CHAT_MODELS] session=%s model notice failed: %v", chat.SessionID, err)
					}
				} else {
					log.Printf("[CHAT_MODELS] session=%s journal unavailable: %v", chat.SessionID, err)
				}
			}
		}
		effective = append(effective, row)
	}
	rows := make([]string, 0, len(effective))
	for _, row := range effective {
		rows = append(rows, fmt.Sprintf("%s=%s/%s/%s own=%t err=%q", strings.TrimPrefix(row.ConversationKey, projectID), row.Engine, row.ModelID, row.ReasoningEffort, row.OwnModel, row.Error))
	}
	log.Printf("[CHAT_MODELS] %s project=%s effective=[%s]", r.Method, projectID, strings.Join(rows, " "))
	log.Printf("[CHAT_MODELS] %s switch=%q project=%s tabs=%d slot=%s save=%s records=%s rows=%s", r.Method, clientSwitchID(r), projectID, len(allTabs),
		slotDone.Sub(started).Round(time.Millisecond), saveDone.Sub(slotDone).Round(time.Millisecond),
		recordsDone.Sub(saveDone).Round(time.Millisecond), time.Since(recordsDone).Round(time.Millisecond))
	response := map[string]any{"chat_models": out, "effective_chat_models": effective, "can_open_models": slot.canBuild}
	// The model a new chat starts on, shown on the project's start page before any chat exists (#4439).
	// The chat does not exist yet: a placeholder session in the project's folder lets the model resolve as for a real one.
	preview := ProductConversationRecord{ConversationKey: projectID + codeChatSideMarker + "new", SessionID: "new-chat-preview", WorkspacePath: slot.binding.WorkspacePath}
	if row, err := effectiveProfileChatModel(slot.profile, slot.binding, preview, ProductAgentIdentity{}); err == nil {
		response["new_chat_model"] = map[string]string{"display_label": chatModelDisplayLabel(slot.profile.Runtime, row.Engine, row.ModelID), "reasoning_effort": row.ReasoningEffort}
	} else {
		log.Printf("[CHAT_MODELS] project=%s new chat model unavailable: %v", projectID, err)
	}
	writeAgentProfileJSON(w, http.StatusOK, response)
}

// chatModelChoiceRefusal is the one check a chat's model choice passes, for a model change and for a tab opened with
// its model: the provider is offered here, the account is the caller's to use, and the model and reasoning level are
// offered for that provider. It returns 0 when the choice stands, else the status and the plain reason.
func (api *StreamingAPI) chatModelChoiceRefusal(ctx context.Context, userID string, slot profileAndBinding, input AgentProfileChatModel) (int, string) {
	engine := strings.TrimSpace(input.Engine)
	if engine == "" {
		return 0, ""
	}
	option, offered := findProviderOptionByID(slot.profile.Runtime.ProviderOptions, engine)
	if !offered {
		return http.StatusUnprocessableEntity, "that model provider is not available here"
	}
	if connection := strings.TrimSpace(input.ConnectionID); connection != "" {
		if _, err := api.admitProviderAccount(ctx, providerAccountScope{Principal: userID, WorkspacePath: slot.binding.WorkspacePath, Product: slot.profile.Product}, option.Provider, connection); err != nil {
			return http.StatusForbidden, err.Error()
		}
	}
	// Refuse now what the next turn would refuse, so the chat keeps a model that runs.
	if model := strings.TrimSpace(input.ModelID); model != "" && !providerOptionOffersModel(option, currentCodingAgentModel(option.Provider, model)) {
		return http.StatusUnprocessableEntity, "that model is not available for this coding agent"
	}
	if effort := strings.TrimSpace(input.ReasoningEffort); effort != "" && !reasoningEffortOffered(option, effort) {
		return http.StatusUnprocessableEntity, "that reasoning level is not available for this model"
	}
	return 0, ""
}

var teamAgentsReadLogged sync.Map

// logTeamAgentsRead logs what one person's Team agents read returned, only when it changes for that person.
func logTeamAgentsRead(where, project, viewer string, own, member, offline int, members []string) {
	slices.Sort(members)
	line := fmt.Sprintf("own=%d member=%d offline=%d member_people=%s", own, member, offline, strings.Join(members, ","))
	if previous, ok := teamAgentsReadLogged.Swap(where+"/"+project+"/"+viewer, line); ok && previous == line {
		return
	}
	log.Printf("[TEAM_AGENTS_READ] where=%s project=%s viewer=%s %s", where, project, viewer, line)
}
