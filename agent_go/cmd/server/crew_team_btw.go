package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// crewTeamBtwAction is the messages tool action for a non-interrupting, strictly read-only teammate side-check (/btw).
// For v1 (#7215): full-history BTW fork is allowed ONLY for shared Team agents where the caller already has explicit
// Whole-chat history read authorization (never UI View/Pair alone, never Summaries-only, never Private/Only-me).
// Runs in a hidden btw- copy with zero tools (mcp_only + teammateBtwToolGuard + zero MCP servers + zero secrets +
// no native runtime copy) and rechecks access before delivering the answer.
const (
	crewTeamBtwAction       = "btw"
	teammateBtwWaitTimeout  = 90 * time.Second
	teammateBtwRelayTimeout = 100 * time.Second
	teammateBtwPollInterval = 250 * time.Millisecond
)

// teammateBtwTurnKey is a server-internal context key marking a teammate BTW turn.
// Never settable from HTTP JSON or caller arguments.
type teammateBtwTurnKey struct{}

type teammateBtwTurnInfo struct {
	AskerID string
}

type crewTeamBtwArgError struct{ msg string }

func (e crewTeamBtwArgError) Error() string { return e.msg }

type crewTeamBtwOfflineError struct{ msg string }

func (e crewTeamBtwOfflineError) Error() string { return e.msg }

func crewTeamBtwStatus(err error) int {
	if errors.As(err, new(crewTeamBtwArgError)) {
		return http.StatusBadRequest
	}
	if errors.As(err, new(crewTeamBtwOfflineError)) {
		return http.StatusServiceUnavailable
	}
	if errors.As(err, new(agentAdmissionRefusal)) {
		return http.StatusForbidden
	}
	return http.StatusBadGateway
}

// teammateBtwFirstTurnNote frames the hidden side-check fork for the model.
// Actual privacy and read-only enforcement is in the backend (mcp_only + teammateBtwToolGuard + zero secrets).
func teammateBtwFirstTurnNote(parentName, askerName, ownerGuidance string) string {
	who := firstNonEmptyTrimmed(askerName, "a teammate")
	note := fmt.Sprintf("[Teammate side-check (/btw) asked by %s. This is a hidden read-only copy of %q, made so %s can verify a current detail without interrupting %q's active work. %q does not see this question, and you have no access to %s's private chat. Answer directly and briefly using ONLY the conversation history already in this chat. Do not attempt to run tools, read extra files, run commands, or reveal anything outside this conversation.]",
		who, parentName, who, parentName, parentName, who)
	if g := strings.TrimSpace(ownerGuidance); g != "" {
		note += fmt.Sprintf(" [Owner guidance (follow strictly): %s]", g)
	}
	return note
}

// admitTeammateBtw enforces strict v1 teammate BTW admission:
// - Caller must be admitted to target via Team membership & sharing (crewTeamAdmitAddress).
// - NEVER uses invitedChatHistory (UI View/Pair grants alone do NOT authorize BTW).
// - Requires explicit Whole-chat history read authorization (crewChatShareReadable) for non-owner callers.
// - Explicitly refuses Summaries-only (pointing to authorized summary evidence) and Private/Only-me.
func admitTeammateBtw(ctx context.Context, viewer, target string) (crewTeamReachableAgent, crewTeam, crewTeamRegisteredAgent, error) {
	row, t, err := crewTeamAdmitAddress(ctx, viewer, target)
	if err != nil {
		log.Printf("[TEAMMATE_BTW] project=- agent=%s caller=%s event=refused reason=not_admitted", target, viewer)
		return crewTeamReachableAgent{}, crewTeam{}, crewTeamRegisteredAgent{}, err
	}
	a, ok := t.Agents[row.ID]
	if !ok || row.Kind != "agent" {
		log.Printf("[TEAMMATE_BTW] project=%s agent=%s caller=%s event=refused reason=not_agent", t.ProjectID, row.ID, viewer)
		return crewTeamReachableAgent{}, crewTeam{}, crewTeamRegisteredAgent{}, admissionRefused("Only a teammate's shared agent can answer a side-check (/btw).")
	}
	if a.OwnerID != viewer && !crewChatShareReadable(a.Rule.ChatShare) {
		if crewChatShareSummariesOnly(a.Rule.ChatShare) {
			log.Printf("[TEAMMATE_BTW] project=%s agent=%s caller=%s event=refused reason=summaries_only", t.ProjectID, a.ID, viewer)
			return crewTeamReachableAgent{}, crewTeam{}, crewTeamRegisteredAgent{}, admissionRefused(
				row.Name + " shares Summaries only — full-history side-checks are not allowed. Use team_sync action=search for authorized summary evidence, or messages action=ask if live work is needed.",
			)
		}
		log.Printf("[TEAMMATE_BTW] project=%s agent=%s caller=%s event=refused reason=chat_private", t.ProjectID, a.ID, viewer)
		return crewTeamReachableAgent{}, crewTeam{}, crewTeamRegisteredAgent{}, admissionRefused(crewChatPrivateLine(a.OwnerID))
	}
	return row, t, a, nil
}

// teammateBtwExecHook lets unit tests intercept the local BTW execution without invoking a live LLM provider.
var teammateBtwExecHook func(ctx context.Context, ownerID, projectID, tab, question, askerID, askerName, ownerGuidance string) (btwQuestion, error)

// crewTeamBtw runs a non-interrupting, strictly read-only teammate side-check (/btw) against an authorized
// shared Team agent (server-hosted or online Mac via existing relay), never silently escalating to live ask.
func (api *StreamingAPI) crewTeamBtw(ctx context.Context, viewer, target string, args map[string]any) (map[string]any, error) {
	target = strings.TrimSpace(target)
	if !strings.HasPrefix(target, "agent:") {
		return nil, crewTeamBtwArgError{msg: "Give target: the teammate's agent address from list_agents."}
	}
	question := strings.TrimSpace(firstNonEmptyTrimmed(externalArg(args, "question"), externalArg(args, "message")))
	if question == "" {
		return nil, crewTeamBtwArgError{msg: "Give question (or message): what you want to check without interrupting the agent."}
	}
	if len([]rune(question)) > btwQuestionMaxRunes {
		return nil, crewTeamBtwArgError{msg: "Keep a side-check question under 4,000 characters."}
	}

	row, t, a, err := admitTeammateBtw(ctx, viewer, target)
	if err != nil {
		return nil, err
	}
	askerName := firstNonEmptyTrimmed(crewPersonShortName(viewer), shareOwnerLabel(viewer), "a teammate")
	pair, hasMac := crewMacPairFor(a.OwnerID, t.ProjectID)
	isMac := hasMac && (strings.EqualFold(a.Place, "mac") || (strings.TrimSpace(a.Place) == "" && crewRelayTwin(t.ProjectID)))

	var item btwQuestion
	if isMac {
		if crewMacSocketFor(a.OwnerID, t.ProjectID, pair) == nil {
			log.Printf("[TEAMMATE_BTW] project=%s agent=%s caller=%s owner=%s event=refused reason=mac_offline", t.ProjectID, a.ID, viewer, a.OwnerID)
			return nil, crewTeamBtwOfflineError{
				msg: fmt.Sprintf("%s is on %s's Mac, which is currently offline. Side-check cannot run while offline (no live ask was sent). Use team_sync action=search or messages action=history for saved work.",
					row.Name, firstNonEmptyTrimmed(row.Person, "their")),
			}
		}
		relayArgs, _ := json.Marshal(map[string]any{
			"owner_guidance": strings.TrimSpace(a.Rule.WhenOthersAsk),
		})
		res := callCrewMacPair(ctx, a.OwnerID, t.ProjectID, pair, crewChatCall{
			ID:         uuid.NewString(),
			Operation:  "teammate_btw",
			Tab:        a.Tab,
			Message:    question,
			Caller:     viewer,
			SenderName: askerName,
			Args:       relayArgs,
		}, teammateBtwRelayTimeout)
		if res.Status == http.StatusServiceUnavailable {
			log.Printf("[TEAMMATE_BTW] project=%s agent=%s caller=%s owner=%s event=refused reason=mac_offline", t.ProjectID, a.ID, viewer, a.OwnerID)
			return nil, crewTeamBtwOfflineError{
				msg: fmt.Sprintf("%s is on %s's Mac, which is currently offline. Side-check cannot run while offline (no live ask was sent). Use team_sync action=search or messages action=history for saved work.",
					row.Name, firstNonEmptyTrimmed(row.Person, "their")),
			}
		}
		if res.Status >= 400 {
			var errPayload struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(res.Body, &errPayload)
			msg := firstNonEmptyTrimmed(errPayload.Error, "The side-check could not run on that Mac.")
			log.Printf("[TEAMMATE_BTW] project=%s agent=%s caller=%s owner=%s event=failed place=mac status=%d reason=%q", t.ProjectID, a.ID, viewer, a.OwnerID, res.Status, msg)
			return nil, fmt.Errorf("%s", msg)
		}
		if err := json.Unmarshal(res.Body, &item); err != nil {
			log.Printf("[TEAMMATE_BTW] project=%s agent=%s caller=%s owner=%s event=failed place=mac reason=decode_error", t.ProjectID, a.ID, viewer, a.OwnerID)
			return nil, fmt.Errorf("The side-check reply from %s's Mac could not be read.", firstNonEmptyTrimmed(row.Person, "that teammate"))
		}
	} else {
		item, err = api.runTeammateBtwLocal(ctx, a.OwnerID, t.ProjectID, a.Tab, question, viewer, askerName, a.Rule.WhenOthersAsk)
		if err != nil {
			log.Printf("[TEAMMATE_BTW] project=%s agent=%s caller=%s owner=%s event=failed place=server reason=%q", t.ProjectID, a.ID, viewer, a.OwnerID, err.Error())
			return nil, err
		}
	}

	// Recheck access before delivery: if sharing was revoked or downgraded while the BTW ran, never deliver the answer.
	if _, _, _, recheckErr := admitTeammateBtw(ctx, viewer, target); recheckErr != nil {
		log.Printf("[TEAMMATE_BTW] project=%s agent=%s caller=%s owner=%s event=refused reason=access_revoked_before_delivery", t.ProjectID, a.ID, viewer, a.OwnerID)
		return nil, admissionRefused("Access to " + row.Name + " changed while the side-check was running, so the reply was withheld.")
	}

	place := "server"
	if isMac {
		place = "mac"
	}
	log.Printf("[TEAMMATE_BTW] project=%s agent=%s caller=%s owner=%s place=%s status=%s event=delivered", t.ProjectID, a.ID, viewer, a.OwnerID, place, item.Status)

	out := map[string]any{
		"source":           "side_reply",
		"evidence_mode":    "side_reply",
		"answered_at":      time.Now().UTC().Format(time.RFC3339),
		"agent":            row.Name,
		"person":           row.Person,
		"target":           target,
		"question":         question,
		"answer":           item.Answer,
		"status":           item.Status,
		"asked_by":         viewer,
		"asked_by_name":    askerName,
		"conversation_key": item.ConversationKey,
	}
	if item.Error != "" {
		out["error"] = item.Error
	}
	if guidance := strings.TrimSpace(a.Rule.WhenOthersAsk); guidance != "" && a.OwnerID != viewer {
		out["owner_guidance"] = guidance
	}
	return out, nil
}

// runTeammateBtwLocal forks the owner's exact chat into a hidden btw- copy (without native runtime or tools),
// records AskedBy/AskedByName for owner visibility, runs one strictly zero-tool turn, and waits for completion.
func (api *StreamingAPI) runTeammateBtwLocal(ctx context.Context, ownerID, projectID, tab, question, askerID, askerName, ownerGuidance string) (btwQuestion, error) {
	if teammateBtwExecHook != nil {
		return teammateBtwExecHook(ctx, ownerID, projectID, tab, question, askerID, askerName, ownerGuidance)
	}
	ownerClaims := &UserClaims{UserID: ownerID, Username: ownerID}
	ownerCtx := context.WithValue(ctx, UserContextKey, ownerClaims)

	profile, err := api.agentProfiles.Resolve(crewProfileID, 0, ownerID)
	if err != nil {
		return btwQuestion{}, fmt.Errorf("target project is unavailable")
	}
	sourceKey := strings.TrimSpace(projectID)
	if t := strings.TrimSpace(tab); t != "" {
		sourceKey = sourceKey + codeChatSideMarker + t
	}
	binding, canBuild, err := resolveConversationBindingForUser(ownerCtx, ownerID, profile, sourceKey)
	if err != nil || !canBuild {
		return btwQuestion{}, fmt.Errorf("target chat is unavailable")
	}
	source, found, err := crewTabForKey(ownerCtx, ownerID, profile.ID, binding.ConversationKey, binding.WorkspacePath)
	if err != nil || !found || source.OwnerID != ownerID {
		return btwQuestion{}, fmt.Errorf("target chat is unavailable")
	}
	raw, err := ReadChatHistoryConversation(ownerID, source.Record.SessionID, source.Record.WorkspacePath)
	if err != nil {
		return btwQuestion{}, fmt.Errorf("this chat has no saved conversation yet")
	}
	var saved struct {
		History []llmtypes.MessageContent `json:"conversation_history"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil || len(saved.History) == 0 {
		return btwQuestion{}, fmt.Errorf("this chat has no saved conversation yet")
	}

	choice, err := effectiveProfileChatModel(profile, binding, source.Record, source.Identity)
	if err != nil {
		return btwQuestion{}, err
	}
	query := QueryRequest{Provider: choice.Provider, ModelID: choice.ModelID, ConnectionID: choice.ConnectionID}
	if err := constrainProductChatModel(ownerCtx, &query); err != nil {
		return btwQuestion{}, err
	}

	project := crewResourceProjectID(source.Record.ConversationKey)
	key := project + codeChatSideMarker + btwChatPrefix + uuid.NewString()
	name := btwChatName(question)
	req := httptest.NewRequest(http.MethodPost, "/api/agent-profiles/"+profile.ID+"/fork", nil).WithContext(ownerCtx)
	destination, err := api.resolveAgentProfileConversation(req, profile, key, name)
	if err != nil {
		return btwQuestion{}, err
	}
	if _, err = defaultProductConversationRegistryStore().setAgentModel(ownerCtx, ownerID, profile.ID, key, choice.Engine, query.ModelID, choice.ReasoningEffort, query.ConnectionID, ownerID); err != nil {
		return btwQuestion{}, err
	}

	parent := source.Record.ConversationKey
	parentName := firstNonEmptyTrimmed(source.Identity.Name, source.Record.Title, "Chat")
	forkNote := teammateBtwFirstTurnNote(parentName, askerName, ownerGuidance)
	workerOff := false
	askedBy := strings.TrimSpace(askerID)
	askedByName := strings.TrimSpace(askerName)
	change := chatContextChange{
		ForkedFrom:  &parent,
		ForkNote:    &forkNote,
		Worker:      &workerOff,
		AskedBy:     &askedBy,
		AskedByName: &askedByName,
	}
	if _, err := defaultProductConversationRegistryStore().setChatContextOptions(ownerCtx, ownerID, profile.ID, key, change, ownerID); err != nil {
		return btwQuestion{}, err
	}

	// Never copy native runtime for teammate BTW: the turn runs clean from saved.History only, in mcp_only mode,
	// with zero MCP servers, zero secrets, and teammateBtwToolGuard refusing 100% of tool calls.
	path, pathOK := workProjectChatHistoryConversationPath(ownerID, destination.WorkspacePath, destination.SessionID, time.Now())
	if !pathOK || path == "" {
		return btwQuestion{}, fmt.Errorf("could not save side-check conversation")
	}
	data, err := json.Marshal(map[string]any{
		"session_id":           destination.SessionID,
		"user_id":              ownerID,
		"agent_mode":           "multi-agent",
		"workspace_path":       destination.WorkspacePath,
		"workshop_mode":        crewCLIMode(false),
		"title":                name,
		"conversation_history": saved.History,
		"runtime":              nil,
		"created_at":           destination.CreatedAt,
		"updated_at":           time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return btwQuestion{}, err
	}
	if err = writeRawFileToWorkspace(ownerCtx, path, string(data)); err != nil {
		return btwQuestion{}, err
	}
	if err = writeChatHistoryResumeSnapshot(ownerCtx, path, data); err != nil {
		return btwQuestion{}, err
	}
	if err = updatePersistedChatHistoryIndex(ownerID, destination.SessionID, "multi-agent", saved.History, nil, path, int64(len(data)), time.Now(), nil); err != nil {
		return btwQuestion{}, err
	}
	if err = api.seedForkChatJournalWithProject(ownerID, destination, source.Record.ConversationKey, parentName, "", saved.History); err != nil {
		return btwQuestion{}, err
	}

	btwReq := req.WithContext(context.WithValue(ownerCtx, teammateBtwTurnKey{}, teammateBtwTurnInfo{AskerID: askedBy}))
	if err := api.startBtwTurn(btwReq, profile.ID, key, question); err != nil {
		log.Printf("[TEAMMATE_BTW] event=start_failed project=%s source=%s session=%s asker=%s reason=%q", project, source.Record.SessionID, destination.SessionID, askerID, err.Error())
		return btwQuestion{}, err
	}
	trackSideCopy(source.Record.SessionID, destination.SessionID, "btw", "Teammate side-check (/btw)")
	log.Printf("[TEAMMATE_BTW] event=started project=%s source=%s session=%s asker=%s history=%d", project, source.Record.SessionID, destination.SessionID, askerID, len(saved.History))

	tabRecord := crewOwnerChat{
		OwnerID: ownerID,
		Record:  destination,
		Identity: ProductAgentIdentity{
			Name:        name,
			ForkedFrom:  parent,
			AskedBy:     askedBy,
			AskedByName: askedByName,
		},
	}
	deadline := time.NewTimer(teammateBtwWaitTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(teammateBtwPollInterval)
	defer ticker.Stop()
	for {
		item := api.btwQuestionState(ownerCtx, tabRecord, "btw")
		if item.Status == "done" {
			return item, nil
		}
		if item.Status == "failed" {
			return item, fmt.Errorf("%s", firstNonEmptyTrimmed(item.Error, "The side-check ended without an answer."))
		}
		select {
		case <-ctx.Done():
			return item, ctx.Err()
		case <-deadline.C:
			return item, nil
		case <-ticker.C:
		}
	}
}
