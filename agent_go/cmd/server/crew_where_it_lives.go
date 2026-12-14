package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// A Mac Crew lives on the Mac and is reached from the phone and the web through its empty online copy (a relay
// twin), or it was moved online earlier and now runs on the server (the binding's Editing side is "server"). Moving
// a whole Crew to the server is removed (owner, 13 Nov). Nothing syncs in the background, so every pair is a relay pair.

const crewOnMacRefusal = "This project lives on its owner's Mac, so it can't answer here."

// crewOnYourMacRefusal is what a member whose agents work on their Mac is told on the website.
const crewOnYourMacRefusal = "This project works on your Mac, so your agents here answer there. Open it in the AgentWorks app on your Mac, or choose Use it on the web instead."

// crewOnMacRefusalFor is the refusal the caller sees for a server turn of a Crew that lives on a Mac.
func crewOnMacRefusalFor(conversationKey, caller string) string {
	if crewTeamMemberOnMac(crewResourceProjectID(conversationKey), caller) {
		return crewOnYourMacRefusal
	}
	return crewOnMacRefusal
}

// crewLivesOnMac reports a server turn whose agent runs on the Mac.
func crewLivesOnMac(profileID, conversationKey, caller string) bool {
	project := crewResourceProjectID(conversationKey)
	if IsLocalMode() || profileID != crewProfileID {
		return false
	}
	if !crewRelayTwin(project) {
		// A Crew on the server: only a member who works on their Mac has their turns there (crew_team_where.go).
		return caller != "" && crewTeamMemberOnMac(project, caller)
	}
	// A Team member's own agents run on the server, as them (owner, 5 Nov); only the owner's agents live on the Mac.
	// After "Add to my Mac" a member's own agents work on their Mac instead (crew_team_where.go).
	if caller != "" && caller != ownerOfCrewProjectID(project) {
		if t, err := readCrewTeam(project); err == nil && t.member(caller) {
			_, onMac := t.memberMac(caller)
			return onMac
		}
	}
	return true
}

type crewMacCallerKey struct{}

// crewMacWorkspaceProvenance carries the remote caller's connection identity
// and external-token flag across the Mac relay (Operation=="workspace").
type crewMacWorkspaceProvenance struct {
	Connection    string
	ExternalToken bool
}
type crewMacWorkspaceProvenanceKey struct{}

func crewMacWorkspaceProvenanceFromContext(ctx context.Context) *crewMacWorkspaceProvenance {
	if ctx == nil {
		return nil
	}
	p, _ := ctx.Value(crewMacWorkspaceProvenanceKey{}).(*crewMacWorkspaceProvenance)
	return p
}

func crewMacWorkspaceExternalToken(ctx context.Context) bool {
	p := crewMacWorkspaceProvenanceFromContext(ctx)
	return p != nil && p.ExternalToken
}

func workspaceRelayProvenance(r *http.Request) (connection string, externalToken bool) {
	_, connection = mcpTaskPrincipal(r)
	claims := GetUserFromContext(r.Context())
	externalToken = claims != nil && (claims.AccessToken != nil || claims.ExecutionPrincipal != nil || claims.BotRouteGrant != "")
	return connection, externalToken
}

// desktopCrewWorkspace runs the owner's own AI app call (ask, read_chat, reply_input) on this Mac, through the same
// conversation service a direct ask uses, in a tab named after the app. Only the server's checked owner call reaches
// here, over the owner's own connection; only the conversation arguments are taken from it.
func (api *StreamingAPI) desktopCrewWorkspace(ctx context.Context, claims *UserClaims, project string, call crewChatCall) crewChatResult {
	fail := func(code int, message string) crewChatResult {
		body, _ := json.Marshal(map[string]any{"error": map[string]string{"code": "crew_on_mac", "message": message}})
		return crewChatResult{ID: call.ID, Status: code, Body: body}
	}
	if call.Action != "ask" && call.Action != "read_chat" && call.Action != "reply_input" && call.Action != "open_chat" && call.Action != "chats" {
		return fail(400, "Ask, read the chat or answer its question.")
	}
	var sent map[string]any
	if json.Unmarshal(call.Args, &sent) != nil {
		return fail(400, "The request could not be read.")
	}
	args := map[string]any{}
	for _, key := range []string{"message", "chat_id", "after", "before_seq", "wait_seconds", "submission_id", "query_id", "request_id", "answers", "session_id", "name", "engine", "model_id", "reasoning_effort", "connection_id"} {
		if value, ok := sent[key]; ok {
			args[key] = value
		}
	}
	binding, manifest, ok := api.resolveExternalWorkspace(ctx, claims, project)
	if !ok {
		return fail(404, "This project is unavailable on your Mac.")
	}
	conn := strings.TrimSpace(call.CallerConnection)
	externalToken := call.CallerExternalToken
	if conn == "" {
		// Fail closed when a relay omits provenance: never treat an unidentified
		// remote workspace call as an attended local turn or share "website" Ask scope.
		externalToken = true
		conn = "relayed-unknown:" + firstNonEmptyTrimmed(call.ID, uuid.NewString())
	}
	callCtx := context.WithValue(ctx, crewMacCallerKey{}, call.Caller)
	callCtx = context.WithValue(callCtx, crewMacWorkspaceProvenanceKey{}, &crewMacWorkspaceProvenance{
		Connection:    conn,
		ExternalToken: externalToken,
	})
	r := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(callCtx)
	recorder := httptest.NewRecorder()
	if call.Action == "open_chat" || call.Action == "chats" {
		args["action"], args["workspace_id"] = call.Action, project
		api.externalWorkspaceCall(recorder, r, args)
	} else {
		api.externalWorkspaceConversation(recorder, r, call.Action, args, binding, manifest)
	}
	log.Printf("[CREW_CHAT_RELAY] local project=%s operation=workspace action=%s caller=%q status=%d", project, call.Action, call.Caller, recorder.Code)
	return crewChatResult{ID: call.ID, Status: recorder.Code, Body: recorder.Body.Bytes()}
}

// crewOnMacChannelReply is what a Slack or WhatsApp message to the online copy of a Crew on its owner's Mac gets
// (owner, 4 Nov: Slack and WhatsApp are the Crew's own integrations, not part of Access).
func crewOnMacChannelReply(platform string) string {
	name := "Slack"
	if platform == "whatsapp" {
		name = "WhatsApp"
	}
	return "This project runs on its owner's Mac. Connect " + name + " in the project's Integrations on that Mac."
}

// crewPlace is where a Crew lives, as its Access row shows it: on this Mac (or the Mac is off, seen from online),
// or online. The pair's editing side decides it; the Mac's live connection decides on or off.
func crewPlace(owner, project string, b *crewroot.SyncBinding) string {
	switch {
	case b == nil && IsLocalMode():
		if _, _, ok := directRemote.ActiveURL(); ok && directRemote.AllowsProject(project) {
			return "mac"
		}
		return "offline" // on this Mac, Reach off: not reached from the phone or the web (owner, 3 Nov)
	case b == nil:
		return "online"
	case b.Editing == "server":
		return "online"
	case IsLocalMode():
		return "mac"
	}
	if seen := crewMacLastSeen(owner, project, b.PairID); !seen.IsZero() && time.Since(seen) <= crewRelayDropAfter {
		return "mac"
	}
	return "mac_off"
}

// "Reach it from your phone and the web" (owner, 3 Nov: Off by default). A Mac Crew is reached from the phone and the
// web through its empty online copy; turning Reach off removes that copy. Only the Crew's owner, from the Mac that
// holds its pair, can remove it, and only while the Crew lives on the Mac: a Crew that was moved online earlier is
// never removed this way. The copy is backed up first.
func (api *StreamingAPI) unpairCrewRelayTwin(w http.ResponseWriter, r *http.Request, project, pair, reason string) {
	claims := GetUserFromContext(r.Context())
	if route, ok := remoteRouteByID(project); ok {
		unpairRemoteRoute(w, claims, route, pair, reason)
		return
	}
	roots, err := api.crewSyncRoots(r.Context(), claims, project)
	if err != nil {
		externalError(w, 403, "sync_unavailable", err.Error())
		return
	}
	b, err := crewroot.ReadSync(roots.ID)
	if err != nil || b == nil || b.Mode != "relay" || b.Side != "server" || b.Editing != "local" || pair == "" || b.PairID != pair {
		externalError(w, 409, "wrong_pair", "Turn this off from the Mac that holds this project.")
		return
	}
	if crewTeamRecordOn(roots.ID) {
		log.Printf("[CREW_RELAY] project=%s reach_off refused: team_on", roots.ID)
		externalError(w, 409, "team_on", crewTeamOnOfflineRefused)
		return
	}
	backup, err := backupCrewFolders(roots)
	if err != nil {
		log.Printf("[CREW_RELAY] project=%s reach_off refused: backup failed: %v", roots.ID, err)
		externalError(w, 409, "backup_failed", "It could not be backed up first, so nothing was removed. Try again.")
		return
	}
	status, body := scheduleHandler(r, api.handleDeleteAgentProfileProject, http.MethodDelete, "/api/agent-profiles/"+crewProfileID+"/projects/"+roots.ID,
		map[string]string{"id": crewProfileID, "project_id": roots.ID}, nil, nil)
	if status >= 300 {
		log.Printf("[CREW_RELAY] project=%s reach_off delete failed status=%d backup=%s: %s", roots.ID, status, backup, strings.TrimSpace(string(body)))
		externalError(w, 409, "remove_failed", "The online copy could not be removed. Try again.")
		return
	}
	removed := removeCrewSyncFiles(roots.ID)
	crewRelayStreams.forget(claims.UserID, roots.ID)
	log.Printf("[CREW_RELAY] project=%s reach_off owner=%s pair=%s mac_project=%s backup=%s sync_files_removed=%d", roots.ID, logUsernameForUserID(claims.UserID), pair, b.PeerProjectID, backup, removed)
	externalJSON(w, crewSyncReply{ProjectID: roots.ID})
}

// removeCrewSyncFiles removes a Crew's pair files: <id>.json, <id>-files.json and what sits next to them.
func removeCrewSyncFiles(id string) int {
	paths, err := crewSyncStatePaths(id)
	if err != nil {
		return 0
	}
	removed := 0
	for _, path := range paths {
		if os.RemoveAll(path) == nil {
			removed++
		}
	}
	return removed
}
