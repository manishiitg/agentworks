package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	agentevents "github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/agycli"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/musecli"
	"github.com/manishiitg/multi-llm-provider-go/pkg/sessiontransfer"
)

// Fork snapshots the caller's own admitted chat into a new tab. Opening it
// starts no model turn and never rotates, writes, or stops the source session.
func (api *StreamingAPI) handleForkCrewChat(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var input struct {
		ConversationKey string `json:"conversation_key"`
		Name            string `json:"name"`
		// TargetProject optionally forks this conversation into another project the caller can build.
		TargetProject string `json:"target_project"`
		// Task: the fork's first task, which the forking chat sends right after; shown on the parent's divider line.
		Task string `json:"task"`
		// SideQuestion makes a /btw side question: a hidden copy that answers it in one read-only turn while the
		// source chat keeps working (chat_btw.go).
		SideQuestion string `json:"side_question"`
		// Review makes a /review second-model pass: a fresh hidden copy running on a chosen model in one read-only
		// turn while the source chat keeps working (chat_second_opinion.go).
		Review *chatReviewRequest `json:"review,omitempty"`
		// UpToEventID optionally forks the chat through a chosen user message and its reply, dropping later turns (#5430).
		UpToEventID string `json:"up_to_event_id"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxAgentProfileRequestBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || strings.TrimSpace(input.ConversationKey) == "" {
		externalError(w, 400, "invalid_request", "Choose a chat to fork.")
		return
	}
	sideQuestion := strings.TrimSpace(input.SideQuestion)
	reviewReq := input.Review
	upToEventID := strings.TrimSpace(input.UpToEventID)
	if sideQuestion != "" && reviewReq != nil {
		externalError(w, 400, "invalid_request", "Choose either a side question or a review, not both.")
		return
	}
	if upToEventID != "" && (sideQuestion != "" || reviewReq != nil) {
		externalError(w, 400, "invalid_request", "Forking from a specific message cannot be combined with a side question or review.")
		return
	}
	if len([]rune(sideQuestion)) > btwQuestionMaxRunes {
		externalError(w, 400, "invalid_request", "Keep a side question under 4,000 characters.")
		return
	}
	if reviewReq != nil {
		if len([]rune(strings.TrimSpace(reviewReq.Focus))) > reviewFocusMaxRunes {
			externalError(w, 400, "invalid_request", "Keep a review focus under 2,000 characters.")
			return
		}
		if len([]rune(strings.TrimSpace(reviewReq.PlanText))) > reviewPlanMaxRunes {
			externalError(w, 400, "invalid_request", "The plan text is too long to review at once.")
			return
		}
		if normalizeReviewTarget(reviewReq.Target) == "pr" && !reviewReq.PR.valid() {
			log.Printf("[CHAT_REVIEW] event=refused target=pr reason=invalid_pull_request")
			externalError(w, 400, "invalid_request", "Choose a pull request to review.")
			return
		}
	}
	requestedName := strings.TrimSpace(input.Name)
	if requestedName != "" {
		var err error
		requestedName, err = normalizeChatHistoryTitle(requestedName)
		if err != nil {
			externalError(w, 400, "invalid_name", err.Error())
			return
		}
	}
	user, slot, ok := api.agentProfileConversationSlot(w, r, input.ConversationKey)
	if !ok {
		return
	}
	if slot.profile.ID != crewProfileID || !slot.canBuild || !canUseCapLayerProfile(r.Context(), slot.profile.ID) {
		externalError(w, 403, "fork_unavailable", "Open one of your own project chats to fork it.")
		return
	}
	source, found, err := crewTabForKey(r.Context(), user, slot.profile.ID, slot.binding.ConversationKey, slot.binding.WorkspacePath)
	if err != nil {
		externalFailure(w, err)
		return
	}
	if !found || source.OwnerID != user {
		externalError(w, 403, "tab_owner", "Fork one of your own chats, or message this agent from your own tab.")
		return
	}
	if api.crewMacTwinForOwner(r, crewResourceProjectID(source.Record.ConversationKey)) {
		externalError(w, 409, "use_mac", "Fork this chat in the Mac app where it runs.")
		return
	}
	if reviewReq != nil && !allowDefaultPlugin(w, r, source.Record.WorkspacePath, "review") {
		return
	}
	forkStarted := time.Now()
	forkCompleted := false
	defer func() {
		log.Printf("[CHAT_FORK_PHASE] phase=total source=%s elapsed_ms=%d success=%t", source.Record.SessionID, time.Since(forkStarted).Milliseconds(), forkCompleted)
	}()
	phaseStarted := time.Now()
	raw, err := ReadChatHistoryConversation(user, source.Record.SessionID, source.Record.WorkspacePath)
	if err != nil {
		externalError(w, 422, "history_unavailable", "This chat has no saved conversation yet. Send a message first.")
		return
	}
	var saved struct {
		History []llmtypes.MessageContent `json:"conversation_history"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		externalFailure(w, err)
		return
	}
	if len(saved.History) == 0 {
		externalError(w, 422, "history_unavailable", "This chat has no saved conversation yet. Send a message first.")
		return
	}
	totalHistory := len(saved.History)
	var cutPoint forkCutPoint
	if upToEventID != "" {
		var status int
		var code, msg string
		cutPoint, status, code, msg = api.resolveForkUpToCut(source.Record, saved.History, upToEventID)
		if status != 0 {
			log.Printf("[CHAT_FORK] event=fork_from_point_refused source=%s up_to_event_id=%s reason=%s", source.Record.SessionID, upToEventID, code)
			externalError(w, status, code, msg)
			return
		}
		saved.History = cutPoint.history
	}
	log.Printf("[CHAT_FORK_PHASE] phase=history source=%s elapsed_ms=%d success=true", source.Record.SessionID, time.Since(phaseStarted).Milliseconds())
	sourceChoice, err := effectiveProfileChatModel(slot.profile, slot.binding, source.Record, source.Identity)
	if err != nil {
		externalFailure(w, err)
		return
	}
	choice := sourceChoice
	if reviewReq != nil && strings.TrimSpace(reviewReq.Engine) != "" {
		// Resolve the requested reviewer engine/model/account without inheriting the source chat's provider connection.
		cleanRecord := source.Record
		cleanRecord.Provider, cleanRecord.ModelID, cleanRecord.ConnectionID = "", "", ""
		overrideIdentity := ProductAgentIdentity{
			Engine:       strings.TrimSpace(reviewReq.Engine),
			ModelID:      strings.TrimSpace(reviewReq.ModelID),
			ConnectionID: strings.TrimSpace(reviewReq.ConnectionID),
		}
		choice, err = effectiveProfileChatModel(slot.profile, slot.binding, cleanRecord, overrideIdentity)
		if err != nil {
			externalError(w, 422, "model_unavailable", err.Error())
			return
		}
	}
	query := QueryRequest{Provider: choice.Provider, ModelID: choice.ModelID, ConnectionID: choice.ConnectionID}
	if err := constrainProductChatModel(r.Context(), &query); err != nil {
		externalError(w, 422, "model_unavailable", err.Error())
		return
	}
	sourceProject := crewResourceProjectID(source.Record.ConversationKey)
	targetProject := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(input.TargetProject), "crew:"))
	destProject := sourceProject
	destSlot := slot
	crossProject := targetProject != "" && targetProject != sourceProject
	if crossProject {
		if sideQuestion != "" {
			externalError(w, 400, "invalid_request", "A side question stays in the current project.")
			return
		}
		if reviewReq != nil {
			externalError(w, 400, "invalid_request", "A review stays in the current project.")
			return
		}
		if strings.Contains(targetProject, codeChatSideMarker) || strings.ContainsAny(targetProject, "/\\") {
			externalError(w, 400, "invalid_request", "Choose a destination project.")
			return
		}
		if claims := GetUserFromContext(r.Context()); claims != nil && claims.AccessToken != nil {
			if !claims.AccessToken.Allows("crews:write") || !claims.AccessToken.AllowsCrew(workspaceTokenProjectID(targetProject)) {
				externalError(w, 403, "fork_unavailable", "This connection does not allow forking into that project.")
				return
			}
		}
		destBinding, destCanBuild, bindErr := resolveConversationBindingForUser(r.Context(), user, slot.profile, targetProject)
		if bindErr != nil || !destCanBuild {
			externalError(w, 403, "fork_unavailable", "Choose a project you can build in to fork into it.")
			return
		}
		if api.crewMacTwinForOwner(r, destBinding.ResourceID) {
			externalError(w, 409, "use_mac", "Fork into this project in the Mac app where it runs.")
			return
		}
		destProject = destBinding.ResourceID
		destSlot = profileAndBinding{profile: slot.profile, binding: destBinding, canBuild: destCanBuild}
		crossProject = destProject != sourceProject
	}
	project := destProject
	key := project + codeChatSideMarker + "fork-" + uuid.NewString()
	if sideQuestion != "" {
		key = project + codeChatSideMarker + btwChatPrefix + uuid.NewString()
		requestedName = btwChatName(sideQuestion)
	} else if reviewReq != nil {
		key = project + codeChatSideMarker + reviewChatPrefix + uuid.NewString()
		requestedName = reviewChatName(firstNonEmptyTrimmed(query.ModelID, choice.Engine), reviewReq.Target, reviewReq.Focus, reviewReq.PR)
	}
	baseName := []rune(firstNonEmptyTrimmed(source.Identity.Name, source.Record.Title, "Chat"))
	if len(baseName) > productAgentNameMaxRunes-7 {
		baseName = baseName[:productAgentNameMaxRunes-7]
	}
	name := firstNonEmptyTrimmed(requestedName, string(baseName)+" (fork)")
	request := r.Clone(r.Context())
	request.Header = r.Header.Clone()
	request.Header.Del("X-Session-ID")
	request.Header.Del("X-Conversation-Continuation")
	phaseStarted = time.Now()
	destination, err := api.resolveAgentProfileConversation(request, destSlot.profile, key, name)
	if err != nil {
		externalFailure(w, err)
		return
	}
	if _, err = defaultProductConversationRegistryStore().setAgentModel(r.Context(), user, destSlot.profile.ID, key, choice.Engine, query.ModelID, choice.ReasoningEffort, query.ConnectionID, user); err != nil {
		externalFailure(w, err)
		return
	}
	// The fork remembers its parent inside the same project, so the left menu draws it under that agent (#3288).
	// Across projects it starts as its own top-level agent in the destination project.
	parent := source.Record.ConversationKey
	parentName := firstNonEmptyTrimmed(source.Identity.Name, source.Record.Title, "Chat")
	fromHiddenCopy := isBtwConversationKey(parent) || isReviewConversationKey(parent) || isDiscussConversationKey(parent)
	// A kept side question, review, or discussion panelist ("Open as tab") is a fork of its hidden copy; it belongs under the chat it was asked in.
	if !crossProject && fromHiddenCopy && strings.TrimSpace(source.Identity.ForkedFrom) != "" {
		parent = strings.TrimSpace(source.Identity.ForkedFrom)
	}
	sourceProjectName, sourceFolder := crewForkProjectInfo(r.Context(), sourceProject, source.Record.WorkspacePath)
	destProjectName, destFolder := sourceProjectName, sourceFolder
	if crossProject {
		destProjectName, destFolder = crewForkProjectInfo(r.Context(), destProject, destination.WorkspacePath)
	}
	// A fork is its own agent unless an agent made it as its helper (the fork tool then replaces this note).
	forkNote := forkFirstTurnNote(parentName, name, source.Identity.Purpose, true)
	var reviewGuidelines reviewGuidelinesResult
	if crossProject {
		forkNote = forkCrossProjectFirstTurnNote(parentName, name, source.Identity.Purpose, sourceProjectName, sourceFolder, destProjectName, destFolder, sourceProject)
	} else if sideQuestion != "" {
		forkNote = btwFirstTurnNote(parentName)
	} else if reviewReq != nil {
		reviewGuidelines = loadReviewGuidelines(r.Context(), user, source.Record.WorkspacePath)
		forkNote = reviewFirstTurnNote(parentName, firstNonEmptyTrimmed(sourceChoice.ModelID, sourceChoice.Engine), reviewReq.Target, reviewGuidelines.Content)
	}
	// Same-project forks default to worker ON (owner, 8 Dec); /btw, /review, and /discuss
	// (both hidden copies and "Open as tab") and cross-project forks stay non-worker.
	defaultWorker, workerReason := forkDefaultWorker(crossProject, sideQuestion, reviewReq, fromHiddenCopy)
	change := chatContextChange{ForkNote: &forkNote}
	if !crossProject {
		change.ForkedFrom = &parent
		on := defaultWorker
		change.Worker = &on
	}
	if _, err := defaultProductConversationRegistryStore().setChatContextOptions(r.Context(), user, destSlot.profile.ID, key, change, user); err != nil {
		externalFailure(w, err)
		return
	}
	log.Printf("[CHAT_FORK] event=worker_default session=%s parent=%s worker=%t reason=%s", destination.SessionID, parent, defaultWorker, workerReason)
	log.Printf("[CHAT_FORK_PHASE] phase=register_chat source=%s session=%s elapsed_ms=%d success=true", source.Record.SessionID, destination.SessionID, time.Since(phaseStarted).Milliseconds())
	destination.Provider, destination.ModelID, destination.ConnectionID = query.Provider, query.ModelID, query.ConnectionID
	// A second-model review intentionally starts a fresh native session (no native history copy) so even a same-model
	// clean-slate check reviews with fresh eyes while still receiving the saved conversation history.
	var runtime *ChatHistoryAgentRuntime
	var nativeErr error
	if reviewReq == nil {
		runtime, nativeErr = api.forkCrewNativeRuntimeCut(r, source.Record, destination, cutPoint)
	}
	note := "Conversation copied into an independent chat."
	if upToEventID != "" && cutPoint.truncated {
		note = "Forked from that point into an independent chat."
	}
	if crossProject {
		note = fmt.Sprintf("Conversation copied into %s. Files, memory and logins stayed in %s.", destProjectName, sourceProjectName)
	}
	if runtime == nil {
		note += " This CLI will start a new native session using the copied conversation."
	}
	if nativeErr != nil {
		log.Printf("[CHAT_FORK] source=%s session=%s native=false reason=%q", source.Record.SessionID, destination.SessionID, nativeErr.Error())
		if strings.Contains(nativeErr.Error(), "This chat is too large to copy") || strings.Contains(nativeErr.Error(), "not enough free space") {
			note += " Native history was not copied because the chat is too large or available storage is low. The copied conversation is still available."
		}
	}
	if runtime != nil {
		applyCrewNativeToolPolicy(&destSlot.profile, true, destSlot.binding.ProjectNativeAgentTools)
		runtime.WorkshopMode, runtime.AgentToolsMode = crewCLIMode(false), normalizeAgentToolsMode(destSlot.profile.Runtime.AgentTools.Mode)
	}
	phaseStarted = time.Now()
	path, pathOK := workProjectChatHistoryConversationPath(user, destination.WorkspacePath, destination.SessionID, time.Now())
	if !pathOK || path == "" {
		externalError(w, 500, "history_unavailable", "Could not save the copied conversation. Try again.")
		return
	}
	data, err := json.Marshal(map[string]any{"session_id": destination.SessionID, "user_id": user, "agent_mode": "multi-agent", "workspace_path": destination.WorkspacePath, "workshop_mode": crewCLIMode(false), "title": name, "conversation_history": saved.History, "runtime": runtime, "created_at": destination.CreatedAt, "updated_at": time.Now().UTC().Format(time.RFC3339)})
	if err != nil {
		externalFailure(w, err)
		return
	}
	if err = writeRawFileToWorkspace(r.Context(), path, string(data)); err != nil {
		externalFailure(w, err)
		return
	}
	if err = writeChatHistoryResumeSnapshot(r.Context(), path, data); err != nil {
		externalFailure(w, err)
		return
	}
	if err = updatePersistedChatHistoryIndex(user, destination.SessionID, "multi-agent", saved.History, runtime, path, int64(len(data)), time.Now(), nil); err != nil {
		externalFailure(w, err)
		return
	}
	sourceLabelForBanner := ""
	destLabelForBanner := ""
	if crossProject {
		sourceLabelForBanner = sourceProjectName
		destLabelForBanner = destProjectName
	}
	if err = api.seedForkChatJournalWithProject(user, destination, source.Record.ConversationKey, firstNonEmptyTrimmed(source.Identity.Name, source.Record.Title, "Chat"), sourceLabelForBanner, saved.History); err != nil {
		externalFailure(w, err)
		return
	}

	forkCompleted = true
	if sideQuestion != "" {
		// No divider in the source chat: the side question stays out of it. The answer turn starts now.
		turnStarted := time.Now()
		if err := api.startBtwTurn(r, slot.profile.ID, key, sideQuestion); err != nil {
			log.Printf("[CHAT_BTW] event=asked project=%s source=%s session=%s native=%t success=false reason=%q", project, source.Record.SessionID, destination.SessionID, runtime != nil, err.Error())
			externalError(w, 502, "side_question_failed", err.Error())
			return
		}
		trackSideCopy(source.Record.SessionID, destination.SessionID, "btw", "Side question (/btw)")
		// copy_ms is the fork itself; start_ms is the answer turn starting (both were inside one "total" before).
		log.Printf("[CHAT_BTW] event=asked project=%s source=%s session=%s native=%t history=%d copy_ms=%d start_ms=%d", project, source.Record.SessionID, destination.SessionID, runtime != nil, len(saved.History), turnStarted.Sub(forkStarted).Milliseconds(), time.Since(turnStarted).Milliseconds())
		writeAgentProfileJSON(w, 200, map[string]any{"chat_id": strings.TrimPrefix(key, project+codeChatSideMarker), "project_id": project, "project_name": destProjectName, "conversation_key": key, "conversation_id": destination.ConversationID, "session_id": destination.SessionID, "name": name, "engine": choice.Engine, "provider": query.Provider, "model_id": query.ModelID, "connection_id": query.ConnectionID, "reasoning_effort": choice.ReasoningEffort, "native_resume": runtime != nil, "forked_from": parent, "side_question": true})
		return
	}
	if reviewReq != nil {
		work, workFiles, workPRs, workReason := "", 0, 0, "plan"
		prRef := ""
		if normalizeReviewTarget(reviewReq.Target) == "pr" {
			work, workPRs, workReason = reviewPRWork(reviewReq.PR), 1, "pr"
			prRef = strings.TrimSpace(reviewReq.PR.Repository) + "#" + strconv.Itoa(reviewReq.PR.Number)
		}
		if normalizeReviewTarget(reviewReq.Target) == "reply" {
			workReason = "none"
			if api.eventStore == nil {
				workReason = "history_unavailable"
			} else if history, err := api.eventStore.ReadChatFileHistory(r.Context(), source.Record.SessionID); err != nil {
				workReason = "history_unavailable"
			} else if work, workFiles, workPRs = reviewChatWork(history); work != "" {
				workReason = "listed"
			}
		}
		reviewPrompt := reviewTurnMessage(reviewReq.Target, reviewReq.Focus, reviewReq.PlanText, work)
		if err := api.startReviewTurn(r, slot.profile.ID, key, reviewPrompt, choice, query); err != nil {
			externalError(w, 502, "review_failed", err.Error())
			return
		}
		trackSideCopy(source.Record.SessionID, destination.SessionID, "review", "Reviewing this chat")
		reviewSource := reviewGuidelines.Source
		if reviewSource == "" {
			if reviewGuidelines.Unreadable {
				reviewSource = "unreadable"
			} else {
				reviewSource = "none"
			}
		}
		log.Printf("[CHAT_REVIEW] project=%s source=%s session=%s engine=%s provider=%s model=%s target=%s review_md=%t review_md_source=%s review_md_bytes=%d review_md_truncated=%t work=%s work_files=%d work_prs=%d pr=%s",
			project, source.Record.SessionID, destination.SessionID, choice.Engine, query.Provider, query.ModelID, normalizeReviewTarget(reviewReq.Target),
			reviewGuidelines.Applied, reviewSource, reviewGuidelines.Bytes, reviewGuidelines.Truncated, workReason, workFiles, workPRs, prRef)
		writeAgentProfileJSON(w, 200, map[string]any{"chat_id": strings.TrimPrefix(key, project+codeChatSideMarker), "project_id": project, "project_name": destProjectName, "conversation_key": key, "conversation_id": destination.ConversationID, "session_id": destination.SessionID, "name": name, "engine": choice.Engine, "provider": query.Provider, "model_id": query.ModelID, "connection_id": query.ConnectionID, "reasoning_effort": choice.ReasoningEffort, "native_resume": false, "forked_from": parent, "review": true, "prompt": reviewPrompt, "review_guidelines_applied": reviewGuidelines.Applied, "review_guidelines_source": reviewGuidelines.Source})
		return
	}
	api.noteForkCreatedWithProject(user, source.Record, key, name, destLabelForBanner, strings.TrimSpace(input.Task))
	log.Printf("[CHAT_FORK_PHASE] phase=save_history source=%s session=%s elapsed_ms=%d success=true", source.Record.SessionID, destination.SessionID, time.Since(phaseStarted).Milliseconds())
	log.Printf("[CHAT_FORK] project=%s dest_project=%s source=%s session=%s native=%t messages=%d", sourceProject, project, source.Record.SessionID, destination.SessionID, runtime != nil, len(saved.History))
	if upToEventID != "" {
		log.Printf("[CHAT_FORK] event=fork_from_point project=%s source=%s session=%s up_to_event_id=%s truncated=%t kept_messages=%d total_messages=%d native=%t",
			project, source.Record.SessionID, destination.SessionID, upToEventID, cutPoint.truncated, len(saved.History), totalHistory, runtime != nil)
	}
	forkedFromResp := parent
	if crossProject {
		forkedFromResp = ""
	}
	resp := map[string]any{"chat_id": strings.TrimPrefix(key, project+codeChatSideMarker), "project_id": project, "project_name": destProjectName, "conversation_key": key, "conversation_id": destination.ConversationID, "session_id": destination.SessionID, "name": name, "engine": choice.Engine, "provider": query.Provider, "model_id": query.ModelID, "connection_id": query.ConnectionID, "reasoning_effort": choice.ReasoningEffort, "native_resume": runtime != nil, "forked_from": forkedFromResp, "worker": defaultWorker && !crossProject, "cross_project": crossProject, "next": note}
	if upToEventID != "" {
		resp["up_to_event_id"] = upToEventID
		resp["truncated"] = cutPoint.truncated
	}
	writeAgentProfileJSON(w, 200, resp)
}

type forkCutPoint struct {
	truncated  bool
	history    []llmtypes.MessageContent
	cutText    string
	cutFromEnd int
}

// resolveForkUpToCut locates a chosen user message in the chat journal and saved
// history, then slices saved history to keep that turn and its reply while
// dropping later turns (#5430). The source chat is never modified.
func (api *StreamingAPI) resolveForkUpToCut(record ProductConversationRecord, history []llmtypes.MessageContent, eventID string) (forkCutPoint, int, string, string) {
	if api.eventStore == nil {
		return forkCutPoint{}, 503, "history_unavailable", "This chat's saved history is unavailable. Try again."
	}
	_, found, err := api.eventStore.DurableChatEventSequence(record.SessionID, eventID)
	if err != nil {
		return forkCutPoint{}, 503, "history_unavailable", "This chat's saved history is unavailable. Try again."
	}
	if !found {
		return forkCutPoint{}, 404, "message_unavailable", "This message is no longer in the chat. Reload the chat."
	}
	allUsers, err := api.eventStore.DurableUserMessagesThrough(record.SessionID, 1<<62)
	if err != nil {
		return forkCutPoint{}, 503, "history_unavailable", "This chat's saved history is unavailable. Try again."
	}
	selectedIdx := -1
	for i, event := range allUsers {
		if event.ID == eventID {
			selectedIdx = i
			break
		}
	}
	if selectedIdx < 0 {
		return forkCutPoint{}, 404, "message_unavailable", "Choose one of your messages to fork from."
	}
	selectedText := storeevents.UserMessageText(allUsers[selectedIdx])
	turnCut := -1
	if selectedText != "" {
		laterSameSelected := 0
		for j := selectedIdx + 1; j < len(allUsers); j++ {
			if strings.Contains(storeevents.UserMessageText(allUsers[j]), selectedText) {
				laterSameSelected++
			}
		}
		turnCut, _ = rewindHistoryCut(history, selectedText, laterSameSelected+1)
		if turnCut < 0 {
			return forkCutPoint{}, 422, "not_in_agent", "This message is no longer in the agent's saved history, so it can't be forked from here."
		}
	}
	// Find the first later main user message to cut before (keeping the chosen turn and its reply).
	for nextIdx := selectedIdx + 1; nextIdx < len(allUsers); nextIdx++ {
		nextText := storeevents.UserMessageText(allUsers[nextIdx])
		if nextText == "" {
			continue
		}
		laterSameNext := 0
		for j := nextIdx + 1; j < len(allUsers); j++ {
			if strings.Contains(storeevents.UserMessageText(allUsers[j]), nextText) {
				laterSameNext++
			}
		}
		nextFromEnd := laterSameNext + 1
		nextCut, _ := rewindHistoryCut(history, nextText, nextFromEnd)
		if nextCut >= 0 && (turnCut < 0 || nextCut > turnCut) {
			return forkCutPoint{
				truncated:  true,
				history:    append([]llmtypes.MessageContent(nil), history[:nextCut]...),
				cutText:    nextText,
				cutFromEnd: nextFromEnd,
			}, 0, "", ""
		}
	}
	// If a later user message exists in the journal (e.g. attachment-only) and has a
	// corresponding human row in history, cut before that row and start a fresh native session.
	if selectedIdx+1 < len(allUsers) && turnCut >= 0 {
		for i := turnCut + 1; i < len(history); i++ {
			if history[i].Role == llmtypes.ChatMessageTypeHuman {
				return forkCutPoint{
					truncated: true,
					history:   append([]llmtypes.MessageContent(nil), history[:i]...),
				}, 0, "", ""
			}
		}
	}
	return forkCutPoint{truncated: false, history: history}, 0, "", ""
}

func (api *StreamingAPI) forkCrewNativeRuntime(r *http.Request, source, destination ProductConversationRecord) (*ChatHistoryAgentRuntime, error) {
	return api.forkCrewNativeRuntimeCut(r, source, destination, forkCutPoint{})
}

func (api *StreamingAPI) forkCrewNativeRuntimeCut(r *http.Request, source, destination ProductConversationRecord, cutPoint forkCutPoint) (*ChatHistoryAgentRuntime, error) {
	user := productWorkspaceUserID(r.Context())
	original, found, err := ReadChatHistoryRuntimeForSession(user, source.SessionID, source.WorkspacePath)
	if err != nil {
		return nil, err
	}
	if !found || original == nil || original.AgentSessionHandle == nil {
		return nil, fmt.Errorf("no saved native session")
	}
	handle := original.AgentSessionHandle.Provider
	if handle.NativeSessionID == "" || handle.Provider != destination.Provider {
		return nil, fmt.Errorf("no matching native session")
	}
	if cutPoint.truncated {
		if !chatRewindCanCut(original) || cutPoint.cutText == "" || cutPoint.cutFromEnd < 1 {
			return nil, fmt.Errorf("native session cannot be cut at this point; continued from copied conversation")
		}
		if museRewindsNatively(handle) {
			copied := *original
			copiedHandle := *original.AgentSessionHandle
			copiedHandle.Provider.NativeSessionID = musecli.MuseRewindResumeID(handle.NativeSessionID, cutPoint.cutText, cutPoint.cutFromEnd)
			copied.ExternalSessionID = copiedHandle.Provider.NativeSessionID
			copied.AgentSessionHandle = &copiedHandle
			copied.ResumeSupported = true
			copied.OtherAgentSessions, copied.SeenLine = nil, 0
			return &copied, nil
		}
	}
	sourceRoots, found, err := crewStorageRoots(source.WorkspacePath)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("Project runtime unavailable")
	}
	destRoots := sourceRoots
	if strings.TrimSpace(destination.WorkspacePath) != strings.TrimSpace(source.WorkspacePath) {
		var destFound bool
		destRoots, destFound, err = crewStorageRoots(destination.WorkspacePath)
		if err != nil {
			return nil, err
		}
		if !destFound {
			return nil, fmt.Errorf("Destination project runtime unavailable")
		}
	}
	if cutPoint.truncated {
		cut := func(bundle *sessiontransfer.Bundle) error {
			kept, err := sessiontransfer.CutBefore(bundle, cutPoint.cutText, cutPoint.cutFromEnd)
			if err != nil {
				return err
			}
			if kept == 0 {
				return errRewindToStart
			}
			return nil
		}
		return api.copyCrewNativeForkCutBetween(r, sourceRoots, destRoots, source, destination, original, cut)
	}
	if runtime, ok := api.tryForkAgyACPNative(r, sourceRoots, destRoots, source, destination, original); ok {
		return runtime, nil
	}
	return api.copyCrewNativeForkBetween(r, sourceRoots, destRoots, source, destination, original)
}

var (
	agyACPSessionCanFork = agycli.AgyACPSessionCanFork
	agyACPForkSession    = agycli.ForkAgyACPSession
)

// tryForkAgyACPNative branches a live agy 1.5.23+ ACP session directly via ACP session/fork (#5593)
// when source and destination share the same account and conversation store. This works even while
// the source chat is mid-turn (enabling native /btw and live Fork) and falls back cleanly to SQLite
// sessiontransfer when unavailable (older agy, idle process, isolated Landlock store, or RPC error).
func (api *StreamingAPI) tryForkAgyACPNative(r *http.Request, sourceRoots, destRoots crewroot.Roots, source, destination ProductConversationRecord, original *ChatHistoryAgentRuntime) (*ChatHistoryAgentRuntime, bool) {
	handle := original.AgentSessionHandle.Provider
	if handle.Provider != "agy-cli" || (handle.Transport != "" && handle.Transport != llmtypes.CodingProviderTransportACP) {
		return nil, false
	}
	if !agyACPSessionCanFork(source.SessionID) {
		return nil, false
	}
	claims := GetUserFromContext(r.Context())
	src := source
	src.Provider = handle.Provider
	if original.AgentSessionHandle.ConnectionID != "" {
		src.ConnectionID = original.AgentSessionHandle.ConnectionID
	}
	dst := destination
	dst.Provider = handle.Provider
	normalizeConn := func(id string) string {
		if id = strings.TrimSpace(id); id == "" {
			return "global:" + handle.Provider
		}
		return id
	}
	if normalizeConn(src.ConnectionID) != normalizeConn(dst.ConnectionID) {
		log.Printf("[CHAT_FORK] event=acp_fork_skipped source=%s session=%s reason=different_account", source.SessionID, destination.SessionID)
		return nil, false
	}
	sourceStore, _, err := api.crewProgramStore(r.Context(), claims, sourceRoots, src, llmtypes.CodingProviderTransportACP, false)
	if err != nil {
		log.Printf("[CHAT_FORK] event=acp_fork_skipped source=%s session=%s reason=source_store_unavailable", source.SessionID, destination.SessionID)
		return nil, false
	}
	destStore, destRuntimeDir, err := api.crewProgramStore(r.Context(), claims, destRoots, dst, llmtypes.CodingProviderTransportACP, true)
	if err != nil {
		log.Printf("[CHAT_FORK] event=acp_fork_skipped source=%s session=%s reason=dest_store_unavailable", source.SessionID, destination.SessionID)
		return nil, false
	}
	if filepath.Clean(sourceStore) != filepath.Clean(destStore) {
		log.Printf("[CHAT_FORK] event=acp_fork_skipped source=%s session=%s reason=different_store", source.SessionID, destination.SessionID)
		return nil, false
	}
	cwd, err := crewCLIWorkingDir(destRoots.Virtual, claims.UserID, destination.SessionID, handle.Provider, false)
	if err != nil {
		log.Printf("[CHAT_FORK] event=acp_fork_skipped source=%s session=%s reason=working_dir_unavailable", source.SessionID, destination.SessionID)
		return nil, false
	}
	started := time.Now()
	forkedID, err := agyACPForkSession(r.Context(), source.SessionID, handle.NativeSessionID, cwd)
	if err != nil || strings.TrimSpace(forkedID) == "" || forkedID == handle.NativeSessionID {
		reason := "invalid_fork_id"
		if err != nil {
			reason = err.Error()
		}
		log.Printf("[CHAT_FORK] event=acp_fork_fallback source=%s session=%s reason=%q", source.SessionID, destination.SessionID, reason)
		return nil, false
	}
	format := strings.TrimSpace(handle.NativeFormat)
	if format == "" {
		format = "agy-conversation"
	}
	runtime := crewNativeRuntime(dst, destination.SessionID, &sessiontransfer.Bundle{
		Provider:  handle.Provider,
		Transport: llmtypes.CodingProviderTransportACP,
		Format:    format,
		SessionID: forkedID,
	}, cwd, destRuntimeDir)
	log.Printf("[CHAT_FORK] event=acp_fork source=%s session=%s source_native=%s fork_native=%s elapsed_ms=%d", source.SessionID, destination.SessionID, handle.NativeSessionID, forkedID, time.Since(started).Milliseconds())
	return runtime, true
}

func (api *StreamingAPI) copyCrewNativeFork(r *http.Request, roots crewroot.Roots, source, destination ProductConversationRecord, original *ChatHistoryAgentRuntime) (*ChatHistoryAgentRuntime, error) {
	return api.copyCrewNativeForkCutBetween(r, roots, roots, source, destination, original, nil)
}

func (api *StreamingAPI) copyCrewNativeForkBetween(r *http.Request, sourceRoots, destRoots crewroot.Roots, source, destination ProductConversationRecord, original *ChatHistoryAgentRuntime) (*ChatHistoryAgentRuntime, error) {
	return api.copyCrewNativeForkCutBetween(r, sourceRoots, destRoots, source, destination, original, nil)
}

// copyCrewNativeForkCut is copyCrewNativeFork with an optional step that
// shortens the staged export before it is forked (edit and resend, #3134).
func (api *StreamingAPI) copyCrewNativeForkCut(r *http.Request, roots crewroot.Roots, source, destination ProductConversationRecord, original *ChatHistoryAgentRuntime, cut func(*sessiontransfer.Bundle) error) (*ChatHistoryAgentRuntime, error) {
	return api.copyCrewNativeForkCutBetween(r, roots, roots, source, destination, original, cut)
}

func (api *StreamingAPI) copyCrewNativeForkCutBetween(r *http.Request, sourceRoots, destRoots crewroot.Roots, source, destination ProductConversationRecord, original *ChatHistoryAgentRuntime, cut func(*sessiontransfer.Bundle) error) (*ChatHistoryAgentRuntime, error) {
	claims := GetUserFromContext(r.Context())
	handle := original.AgentSessionHandle.Provider
	source.Provider = handle.Provider
	if original.AgentSessionHandle.ConnectionID != "" {
		source.ConnectionID = original.AgentSessionHandle.ConnectionID
	}
	store, runtimeDir, err := api.crewProgramStore(r.Context(), claims, sourceRoots, source, handle.Transport, false)
	if err != nil {
		return nil, err
	}
	// Reserve room for all copies before the exporter touches any journal.
	free, err := localChatFreeBytes(destRoots.Private)
	if err != nil || free <= 256<<20 {
		return nil, fmt.Errorf("not enough free space to copy this chat; continued from copied conversation")
	}
	limit := int64(64 << 20)
	if ceiling := sessiontransfer.MaxBytes(); ceiling < limit {
		limit = ceiling
	}
	if available := (free - (256 << 20)) / 3; available < uint64(limit) {
		limit = int64(available)
	}
	if limit <= 0 {
		return nil, fmt.Errorf("not enough free space to copy this chat")
	}
	staging, err := os.MkdirTemp(destRoots.Private, "chat-fork-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(staging)
	cwds := []string{handle.WorkingDir}
	if cwd, e := crewCLIWorkingDir(sourceRoots.Virtual, claims.UserID, source.SessionID, handle.Provider, false); e == nil {
		cwds = append([]string{cwd}, cwds...)
	}
	if handle.Provider == "claude-code" {
		cwds = append(cwds, claudeSessionWorkingDirs(store, handle.NativeSessionID, handle.WorkingDir)...)
	}
	exportStarted := time.Now()
	var bundle *sessiontransfer.Bundle
	for _, cwd := range cwds {
		if cwd == "" {
			continue
		}
		if slot, ok := crewNativeSlot(claims.UserID, runtimeDir, handle.Provider); ok {
			bundle, err = crewSlotNativeTransferBudget(r.Context(), claims.UserID, slot, runtimeDir, handle.NativeSessionID, handle.Transport, nil, filepath.Join(staging, "source"), limit)
		} else {
			bundle, err = exportCrewForkProgram(store, cwd, handle.NativeSessionID, handle.Provider, handle.Transport, filepath.Join(staging, "source"), limit)
		}
		if err == nil && bundle != nil {
			break
		}
	}
	log.Printf("[CHAT_FORK_PHASE] phase=export source=%s session=%s elapsed_ms=%d success=%t", source.SessionID, destination.SessionID, time.Since(exportStarted).Milliseconds(), err == nil && bundle != nil)
	if err != nil {
		return nil, err
	}
	if bundle == nil {
		return nil, fmt.Errorf("native conversation unavailable")
	}
	// Match local import's existing full-copy budget before making another
	// native copy. Saved dialogue remains the continuity path for larger chats.
	var bytes int64
	for _, file := range bundle.Files {
		bytes += file.Size
	}
	free, spaceErr := localChatFreeBytes(destRoots.Private)
	if bytes > 64<<20 || spaceErr != nil || free < uint64(bytes)*3+(256<<20) {
		return nil, fmt.Errorf("native copy budget exceeded; continued from copied conversation")
	}
	cwd, err := crewCLIWorkingDir(destRoots.Virtual, claims.UserID, destination.SessionID, handle.Provider, false)
	if err != nil {
		return nil, err
	}
	if cut != nil {
		if err := cut(bundle); err != nil {
			return nil, err
		}
	}
	// Import alone preserves the native ID. Always fork first: unsupported
	// formats use saved history instead of sharing a writer with the original.
	copyStarted := time.Now()
	fork, err := sessiontransfer.ForkJSONL(bundle, filepath.Join(staging, "fork"), cwd)
	log.Printf("[CHAT_FORK_PHASE] phase=copy source=%s session=%s elapsed_ms=%d success=%t", source.SessionID, destination.SessionID, time.Since(copyStarted).Milliseconds(), err == nil)
	if err != nil {
		return nil, err
	}
	importStarted := time.Now()
	runtime, err := api.importCrewNativeInto(r.Context(), claims, destRoots, destination, destination.SessionID, fork, cwd)
	log.Printf("[CHAT_FORK_PHASE] phase=register_native source=%s session=%s elapsed_ms=%d success=%t", source.SessionID, destination.SessionID, time.Since(importStarted).Milliseconds(), err == nil)
	return runtime, err
}

// Avoid exporting formats ForkJSONL cannot fork, and pass the bound before export.
func exportCrewForkProgram(store, cwd, id, provider, transport, out string, maxBytes int64) (*sessiontransfer.Bundle, error) {
	switch provider {
	case "claude-code", "codex-cli":
		return sessiontransfer.ExportJSONLWithBudget(provider, transport, store, cwd, id, out, maxBytes)
	case "pi-cli":
		piStore, err := crewPiStore(store, id, false)
		if err != nil {
			return nil, err
		}
		return sessiontransfer.ExportJSONLWithBudget(provider, transport, piStore, cwd, id, out, maxBytes)
	case "agy-cli":
		return sessiontransfer.ExportAgyWithBudget(transport, store, cwd, id, out, maxBytes)
	default:
		return nil, fmt.Errorf("this native format cannot be forked; continued from copied conversation")
	}
}

// The resume archive is model context; the chat screen reads the destination's
// own journal. Copy only dialogue, never source event ownership or tool handles.
func (api *StreamingAPI) seedForkChatJournal(user string, destination ProductConversationRecord, sourceKey, sourceName string, history []llmtypes.MessageContent) error {
	return api.seedForkChatJournalWithProject(user, destination, sourceKey, sourceName, "", history)
}

const forkChatJournalImportBatchSize = 128

func (api *StreamingAPI) seedForkChatJournalWithProject(user string, destination ProductConversationRecord, sourceKey, sourceName, sourceProjectName string, history []llmtypes.MessageContent) error {
	stats, err := api.seedChatJournalDialogue(user, destination, history)
	if err != nil {
		return err
	}
	return api.markChatForked(destination, stats, sourceKey, sourceName, sourceProjectName)
}

// seedChatJournalDialogue copies a conversation's dialogue into a new chat's journal (what its screen shows).
func (api *StreamingAPI) seedChatJournalDialogue(user string, destination ProductConversationRecord, history []llmtypes.MessageContent) (storeevents.DurableChatImportStats, error) {
	if api.eventStore == nil {
		return storeevents.DurableChatImportStats{}, fmt.Errorf("the copied conversation journal is unavailable")
	}
	api.eventStore.SetSessionOwner(destination.SessionID, user)
	if err := api.eventStore.SetSessionPersistenceClass(destination.SessionID, storeevents.SessionPersistenceInteractiveChat); err != nil {
		return storeevents.DurableChatImportStats{}, err
	}
	started := time.Now()
	ts := started
	tsRFC3339 := ts.Format(time.RFC3339Nano)
	// Stream directly from model history into bounded SQLite batches without
	// materializing intermediate builderConversationLog, []json.RawMessage, or
	// full []storeevents.Event slices (#6307).
	stats, err := api.eventStore.ImportDurableChatEventsStream(destination.SessionID, forkChatJournalImportBatchSize, func(emit func(storeevents.Event) error) error {
		dialogueIdx := 0
		for _, message := range history {
			role := strings.ToLower(strings.TrimSpace(string(message.Role)))
			if role != "human" && role != "user" && role != "ai" && role != "assistant" {
				continue
			}
			idx := dialogueIdx
			dialogueIdx++
			var textParts []string
			for _, part := range message.Parts {
				if text := strings.TrimSpace(chatHistoryPartText(part)); text != "" {
					textParts = append(textParts, text)
				}
			}
			text := strings.TrimSpace(strings.Join(textParts, "\n\n"))
			if text == "" {
				continue
			}
			eventType := "user_message"
			data := map[string]interface{}{
				"content":   text,
				"timestamp": tsRFC3339,
			}
			if role == "ai" || role == "assistant" {
				eventType = "unified_completion"
				data = map[string]interface{}{
					"final_result": text,
					"status":       "completed",
					"timestamp":    tsRFC3339,
				}
			}
			agentEvent := agentevents.NewAgentEvent(storeevents.NewGenericEventData(eventType, data))
			agentEvent.Timestamp = ts
			ev := storeevents.Event{
				ID:        fmt.Sprintf("builder-history-%s-%d", destination.SessionID, idx),
				Type:      eventType,
				Timestamp: ts,
				SessionID: destination.SessionID,
				Data:      agentEvent,
			}
			if err := emit(ev); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return stats, err
	}
	log.Printf("[CHAT_FORK_JOURNAL] session=%s events=%d batches=%d bytes=%d ms=%d",
		destination.SessionID, stats.Events, stats.Batches, stats.Bytes, time.Since(started).Milliseconds())
	return stats, nil
}

// markChatForked adds the "Forked from" line under a fork's copied dialogue.
func (api *StreamingAPI) markChatForked(destination ProductConversationRecord, stats storeevents.DurableChatImportStats, sourceKey, sourceName, sourceProjectName string) error {
	project := crewResourceProjectID(sourceKey)
	chat := strings.TrimPrefix(sourceKey, project+codeChatSideMarker)
	if sourceKey == project {
		chat = "main"
	}
	fields := map[string]interface{}{
		"source_name": sourceName, "source_project_id": project, "source_chat_id": chat,
	}
	if strings.TrimSpace(sourceProjectName) != "" {
		fields["source_project_name"] = strings.TrimSpace(sourceProjectName)
	}
	now := time.Now()
	marker := storeevents.Event{
		ID: "fork:" + destination.SessionID, Type: "chat_forked", Timestamp: now, SessionID: destination.SessionID,
		Data: agentevents.NewAgentEvent(storeevents.NewGenericEventData("chat_forked", fields)),
	}
	if err := api.eventStore.AddEventChecked(destination.SessionID, marker); err != nil {
		return err
	}
	log.Printf("[CHAT_FORK_PHASE] phase=display_history session=%s dialogue_rows=%d success=true", destination.SessionID, stats.Events)
	return nil
}

func sanitizeForkNoteField(value string) string {
	value = strings.TrimSpace(value)
	value = strings.ReplaceAll(value, "[", "(")
	value = strings.ReplaceAll(value, "]", ")")
	return value
}

func crewForkProjectInfo(ctx context.Context, projectID, workspacePath string) (title, folder string) {
	title = projectID
	if manifest, err := readCrewProjectManifests(ctx, crewProfileID, workspacePath); err == nil && strings.TrimSpace(manifest.displayTitle()) != "" {
		title = strings.TrimSpace(manifest.displayTitle())
	}
	folder = strings.TrimSpace(workspacePath)
	if roots, bound, err := crewStorageRoots(workspacePath); err == nil && bound {
		if roots.Local && strings.TrimSpace(roots.Files) != "" {
			folder = roots.Files
		} else if strings.TrimSpace(roots.Virtual) != "" {
			folder = roots.Virtual
		}
	}
	return title, folder
}

// forkFirstTurnNote is what a new fork's agent reads on its first turn. The copied conversation is the parent's, so
// without it the fork can believe it is the parent and carry on the parent's role.
// own is a fork of its own (the person's fork, or place=own or a group; owner 25 Nov): it works with the person and
// does not report back to the agent it came from. A helper fork (place=under) sends a hand-off, blocker or result.
func forkDefaultWorker(crossProject bool, sideQuestion string, reviewReq *chatReviewRequest, fromBtwOrReview bool) (bool, string) {
	switch {
	case crossProject:
		return false, "cross_project"
	case sideQuestion != "" || reviewReq != nil || fromBtwOrReview:
		return false, "btw_or_review"
	default:
		return true, "fork_default"
	}
}

func forkFirstTurnNote(parentName, forkName, parentPurpose string, own bool) string {
	parentName = sanitizeForkNoteField(parentName)
	forkName = sanitizeForkNoteField(forkName)
	parentPurpose = sanitizeForkNoteField(parentPurpose)
	reach := "To reach it, find it with messages action=list_agents and send through AgentBridge; send only a hand-off, a blocker or a result."
	if own {
		reach = fmt.Sprintf("You are your own agent: work with the person here. Do not report to %q or send it updates unless the person asks.", parentName)
	}
	note := fmt.Sprintf("[This chat is a fork. It is %q, a separate agent forked from %q. The conversation above is a copy of %q up to the fork: its earlier replies were written by that agent, not by you. You are not %q: do not carry on its role or its unfinished work unless the person asks you to. %q keeps working on its own and does not see what you do here. %s]", forkName, parentName, parentName, parentName, parentName, reach)
	if purpose := strings.TrimSpace(parentPurpose); purpose != "" {
		note = strings.TrimSuffix(note, "]") + fmt.Sprintf(" The parent's job was: %s", purpose) + "]"
	}
	return note
}

// forkCrossProjectFirstTurnNote tells a fork that moved to another project which folder/project it came from and
// which folder/project it now runs in, so it does not confuse old paths, memory or logins with its new workspace.
func forkCrossProjectFirstTurnNote(parentName, forkName, parentPurpose, sourceProjectName, sourceFolder, destProjectName, destFolder, sourceProjectID string) string {
	parentName = sanitizeForkNoteField(parentName)
	forkName = sanitizeForkNoteField(forkName)
	parentPurpose = sanitizeForkNoteField(parentPurpose)
	sourceProjectName = sanitizeForkNoteField(firstNonEmptyTrimmed(sourceProjectName, sourceProjectID))
	sourceFolder = sanitizeForkNoteField(sourceFolder)
	destProjectName = sanitizeForkNoteField(destProjectName)
	destFolder = sanitizeForkNoteField(destFolder)
	note := fmt.Sprintf(
		"[This chat is a fork moved from another project. It is %q, a separate agent forked from %q in project %q (folder %q). You now run in project %q (folder %q). The conversation above is a copy of %q up to the fork: those earlier replies, file paths, tool outputs, memory, skills and logins belonged to %q, not here. You now work in %q with its own folder, sandbox, memory and Vault. To copy a saved Python workflow, dashboard or database tables from %q, no # tag is needed: call workspace action=references_list to get its workflow ID or workspace_path, then crew_workflow_files action=create copy_from=<workflow_id>, dashboard action=list/get with from_project=<workspace_path>, or database action=describe/query with from_project=<workspace_path> (then database action=mutate here). You do not have access to %q's plain project files or agents unless the person tags %q with # in the composer (by project name, never a raw ID). You are not %q: do not carry on its unfinished work unless the person asks you to. Work in %q from here.]",
		forkName, parentName, sourceProjectName, sourceFolder, destProjectName, destFolder,
		parentName, sourceProjectName, destProjectName, sourceProjectName,
		sourceProjectName, sourceProjectName,
		parentName, destFolder,
	)
	if purpose := strings.TrimSpace(parentPurpose); purpose != "" {
		note = strings.TrimSuffix(note, "]") + fmt.Sprintf(" The parent's job in %s was: %s", sourceProjectName, purpose) + "]"
	}
	return note
}

// noteForkCreated puts a divider line in the parent chat saying a fork is ready, with a way to open it. The person
// forking from the menu gets no tool result, so this is how the parent chat learns the fork exists.
func (api *StreamingAPI) noteForkCreated(user string, source ProductConversationRecord, forkKey, forkName, task string) {
	api.noteForkCreatedWithProject(user, source, forkKey, forkName, "", task)
}

func (api *StreamingAPI) noteForkCreatedWithProject(user string, source ProductConversationRecord, forkKey, forkName, forkProjectName, task string) {
	if api.eventStore == nil || source.SessionID == "" {
		return
	}
	project := crewResourceProjectID(forkKey)
	fields := map[string]interface{}{"fork_name": forkName, "fork_project_id": project, "fork_chat_id": strings.TrimPrefix(forkKey, project+codeChatSideMarker)}
	if strings.TrimSpace(forkProjectName) != "" {
		fields["fork_project_name"] = strings.TrimSpace(forkProjectName)
	}
	if task != "" {
		fields["task"] = task
	}
	event := agentevents.NewAgentEvent(storeevents.NewGenericEventData("chat_fork_created", fields))
	event.SessionID = source.SessionID
	api.eventStore.SetSessionOwner(source.SessionID, user)
	if err := api.eventStore.SetSessionPersistenceClass(source.SessionID, storeevents.SessionPersistenceInteractiveChat); err != nil {
		log.Printf("[CHAT_FORK] session=%s event=parent_notice_skipped reason=%q", source.SessionID, err.Error())
		return
	}
	if err := api.eventStore.AddEventChecked(source.SessionID, storeevents.Event{ID: "fork-created:" + uuid.NewString(), Type: "chat_fork_created", Timestamp: time.Now(), SessionID: source.SessionID, Data: event}); err != nil {
		log.Printf("[CHAT_FORK] session=%s event=parent_notice_failed err=%q", source.SessionID, err.Error())
	}
}

// claudeSessionWorkingDirs finds the folder Claude Code really ran a session in when the saved handle names an older one:
// Claude keeps <store>/projects/<slug of its folder>/<id>.jsonl, and the folder is one of the CLI runtime folders.
func claudeSessionWorkingDirs(store, id, saved string) []string {
	matches, _ := filepath.Glob(filepath.Join(store, "projects", "*", id+".jsonl"))
	if len(matches) == 0 {
		return nil
	}
	bases := []string{}
	if state, err := workflowCLIStateRoot(); err == nil {
		bases = append(bases, filepath.Join(state, "cli-runtimes", "v1"))
	}
	if saved != "" {
		bases = append(bases, filepath.Dir(saved))
	}
	// The app's own state folders on this Mac (the name has changed case over time).
	if config, err := os.UserConfigDir(); err == nil {
		for _, name := range []string{"agentworks", "AgentWorks"} {
			bases = append(bases, filepath.Join(config, name, "state", "cli-runtimes", "v1"))
		}
	}
	out := []string{}
	for _, match := range matches {
		slug := filepath.Base(filepath.Dir(match))
		for _, base := range bases {
			dirs, _ := filepath.Glob(filepath.Join(base, "*"))
			for _, dir := range dirs {
				if sessiontransfer.ClaudeSlug(dir) == slug && !slices.Contains(out, dir) {
					out = append(out, dir)
				}
			}
		}
	}
	return out
}
