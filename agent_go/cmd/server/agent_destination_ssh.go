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
	history := machineConversation(in.History)
	if len(history) == 0 {
		externalError(w, 400, "empty_history", "There is no conversation text to continue.")
		return
	}
	log.Printf("[AGENT_DESTINATION] event=machine_continue user=%s project=%s messages=%d reason=own_machine", claims.UserID, project, len(history))
	api.startContinuedChat(w, r, claims, "", project, continuationInput{Name: in.Name, ProjectID: project, Message: in.Note, History: history})
}

func (api *StreamingAPI) continueOnMachine(ctx context.Context, user, project, chat, chatName string, conn desktopConnection, dest, note string) (continueOnlineReply, error) {
	var out continueOnlineReply
	if conn.Kind != desktopConnectionKindSSH || conn.ID == "" || !validDirectRemoteProjectID(dest) || isLinkedMachineTarget(dest) || note == "" {
		return out, fmt.Errorf("choose a signed-in SSH connection and its project ID, and include a handoff note")
	}
	record, _, err := destinationSource(ctx, user, project, chat)
	if err != nil {
		return out, err
	}
	targets, err := machineChatTargets(ctx, user, project)
	if err != nil || !linkedChatDestination(targets, conn.ID, dest) {
		log.Printf("[AGENT_DESTINATION] event=machine_refused user=%s project=%s connection=%s destination=%s reason=not_linked", user, project, conn.ID, dest)
		return out, fmt.Errorf("choose a machine project linked to this project; use Fork to project for unrelated work")
	}
	target := remoteDestinationResources(ctx, user, conn, dest)
	if target == nil || !target.AcceptsMachineChat {
		log.Printf("[AGENT_DESTINATION] event=machine_refused user=%s project=%s connection=%s reason=destination_not_confirmed", user, project, conn.ID)
		return out, fmt.Errorf("the SSH machine could not confirm access to your project. Check its connection and version")
	}
	in := machineChatInput{Name: firstNonEmptyTrimmed(chatName, record.Title, "From my Mac"), Note: note, History: machineConversation(continuationHistory(user, record))}
	if len(in.History) == 0 {
		return out, fmt.Errorf("this chat has no saved conversation text that fits the transfer")
	}
	ctx = context.WithValue(ctx, crewTeamTimeoutKey{}, 2*time.Minute)
	err = crewTeamRemoteJSON(ctx, user, conn, http.MethodPost, "/api/agent-destinations/"+url.PathEscape(dest)+"/continue", in, &out)
	if err != nil || out.ChatID == "" {
		log.Printf("[AGENT_DESTINATION] event=machine_refused user=%s project=%s connection=%s reason=chat_unconfirmed", user, project, conn.ID)
		return out, fmt.Errorf("could not confirm the new chat. Check the machine before trying again")
	}
	api.refreshContinuedMachineChats(user, project)
	log.Printf("[AGENT_DESTINATION] event=machine_opened user=%s project=%s connection=%s destination=%s tab=%s", user, project, conn.ID, dest, out.ChatID)
	return out, nil
}
