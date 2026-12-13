package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// No project grants follow a hub edge. Only the signed-in personal Linux
// installation can receive this request; localProjectAccessFor also checks
// ownership of the exact folder and write access before reading any history.
func machineContinuationAllowed(claims *UserClaims, project string) bool {
	if runtime.GOOS != "linux" || !IsLocalMode() || IsMultiUserMode() || !validDirectRemoteProjectID(project) || !crewTeamClaims(claims, project, true) || claims.Provider == "bot_route" {
		return false
	}
	return claims.AccessToken == nil || (claims.AccessToken.FileGuard == nil && claims.AccessToken.Allows("crews:run"))
}

// Copy text, not native sessions, tool arguments, results or system context.
// Retain a bounded suffix of complete messages, including for a huge last turn.
func machineConversation(history []llmtypes.MessageContent) []llmtypes.MessageContent {
	remaining := continueOnlineHistoryLimit - 2
	var out []llmtypes.MessageContent
	for i := len(history) - 1; i >= 0; i-- {
		msg := history[i]
		switch string(msg.Role) {
		case "human", "user", "ai", "assistant":
		default:
			continue
		}
		clean := llmtypes.MessageContent{Role: msg.Role}
		for _, part := range msg.Parts {
			if t, ok := part.(llmtypes.TextContent); ok && strings.TrimSpace(t.Text) != "" {
				clean.Parts = append(clean.Parts, t)
			}
		}
		if len(clean.Parts) == 0 {
			continue
		}
		data, err := json.Marshal(clean)
		if err != nil || len(data)+1 > remaining {
			break
		}
		remaining -= len(data) + 1
		out = append(out, clean)
	}
	slices.Reverse(out)
	return out
}

type machineChatInput struct {
	ChatID  string                    `json:"chat_id,omitempty"`
	Name    string                    `json:"name"`
	Note    string                    `json:"note"`
	History []llmtypes.MessageContent `json:"history"`
}

func (api *StreamingAPI) handleMachineContinuation(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !machineContinuationAllowed(claims, project) {
		log.Printf("[AGENT_DESTINATION] event=machine_refused project=%s reason=machine_or_scope", project)
		externalError(w, 403, "machine_scope", "Choose your own signed-in SSH project.")
		return
	}
	_, roots, ok := api.localProjectAccessFor(w, r, project, true, true)
	if !ok {
		return
	}
	if roots.ID != project || roots.Owner != claims.UserID {
		log.Printf("[AGENT_DESTINATION] event=machine_refused user=%s project=%s reason=not_exact_owner", claims.UserID, project)
		externalError(w, 403, "machine_scope", "Use your own machine project ID.")
		return
	}
	var in machineChatInput
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, continueOnlineRequestLimit)).Decode(&in) != nil || strings.TrimSpace(in.Note) == "" {
		externalError(w, 400, "invalid_handoff", "Send conversation text and a handoff note.")
		return
	}
	if in.ChatID != "" {
		if !crewMacTabID(in.ChatID) || len(in.History) != 0 {
			externalError(w, 400, "invalid_answer", "Answer the existing chat without resending its history.")
			return
		}
		// startContinuedChat checks the caller's registry before posting to an existing chat.
		log.Printf("[AGENT_DESTINATION] event=machine_answer user=%s project=%s tab=%s", claims.UserID, project, in.ChatID)
		api.startContinuedChat(w, r, claims, "", project, continuationInput{ChatID: in.ChatID, ProjectID: project, Message: in.Note})
		return
	}
	history := machineConversation(in.History)
	if len(history) == 0 {
		externalError(w, 400, "empty_history", "There is no conversation text to continue.")
		return
	}
	log.Printf("[AGENT_DESTINATION] event=machine_continue user=%s project=%s messages=%d reason=own_machine", claims.UserID, project, len(history))
	api.startContinuedChat(w, r, claims, "", project, continuationInput{Name: in.Name, ProjectID: project, Message: in.Note, History: history})
}

// A chat link alone never grants file access. Re-resolve the personal connection,
// exact sidebar link and target ownership before using the destination.
func handoffMachine(ctx context.Context, user, project, connection, dest string) (desktopConnection, error) {
	targets, err := machineChatTargets(ctx, user, project)
	if err == nil && validDirectRemoteProjectID(dest) && !isLinkedMachineTarget(dest) {
		for _, t := range targets {
			if t.connection.ID != connection || t.link.ProjectID != dest {
				continue
			}
			if target := remoteDestinationResources(ctx, user, t.connection, dest); target != nil && target.AcceptsMachineChat {
				return t.connection, nil
			}
			break
		}
	}
	log.Printf("[AGENT_DESTINATION] event=machine_refused user=%s project=%s reason=linked_destination_unavailable", user, project)
	return desktopConnection{}, fmt.Errorf("choose a connected, linked project you own on this machine")
}

func (api *StreamingAPI) sendMachineHandoff(ctx context.Context, user, source string, conn desktopConnection, project string, in machineChatInput, out *continueOnlineReply) error {
	ctx = context.WithValue(ctx, crewTeamTimeoutKey{}, 2*time.Minute)
	err := crewTeamRemoteJSON(ctx, user, conn, http.MethodPost, "/api/agent-destinations/"+url.PathEscape(project)+"/continue", in, out)
	if err != nil || out.ChatID == "" || (in.ChatID != "" && in.ChatID != out.ChatID) {
		log.Printf("[AGENT_DESTINATION] event=machine_refused user=%s project=%s connection=%s reason=chat_unconfirmed", user, source, conn.ID)
		return fmt.Errorf("could not confirm the chat on the machine; check it before trying again")
	}
	if in.ChatID == "" {
		api.refreshContinuedMachineChats(user, source)
		log.Printf("[AGENT_DESTINATION] event=machine_opened user=%s project=%s connection=%s destination=%s tab=%s", user, source, conn.ID, project, out.ChatID)
	}
	return nil
}
