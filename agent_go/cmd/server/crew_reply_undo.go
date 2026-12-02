package server

import (
	"context"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

// PLAT-746-158: "Undo this reply's changes". The preview and the apply use one
// plan: files this reply changed go back to their saved "before" state unless a
// later change touched them. Only the Crew's owner may undo; Run people never.
// No Git operation touches the user's repositories.
func (api *StreamingAPI) serveCrewReplyUndo(w http.ResponseWriter, r *http.Request, root, prefix, op, id string, store filesnapshots.Store, allowRead, allowWrite func(string) bool) {
	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if sessionID == "" || id == "" || api.eventStore == nil {
		externalError(w, 400, "invalid_arguments", "Choose a chat and one of its saved replies to undo.")
		return
	}
	apply := op == "snapshot_undo"
	if apply != (r.Method == http.MethodPost) {
		externalError(w, 405, "method_not_allowed", "Preview with GET, then undo with POST.")
		return
	}
	if claims := GetUserFromContext(r.Context()); claims != nil && claims.AccessToken != nil && !claims.AccessToken.Allows("crews:write") {
		externalError(w, 403, "insufficient_scope", "Reverting saved file changes needs crews:write.")
		return
	}
	if !crewProjectOwnedByCaller(GetUserIDFromContext(r.Context()), root) {
		externalError(w, 403, "forbidden", "Only the project's owner can revert saved file changes.")
		return
	}
	if status, message := api.authorizeDurableChatRead(r, sessionID, root); status != 0 {
		externalError(w, status, "not_found", message)
		return
	}
	if !api.crewSessionCanControl(r, sessionID) {
		externalError(w, 403, "forbidden", "Undo changes from a chat you can write in.")
		return
	}
	if apply {
		if err := crewroot.CheckSyncWrite(workspaceGitDocsRoot(), store.Root); err != nil {
			externalError(w, http.StatusConflict, "editing_elsewhere", err.Error())
			return
		}
	}
	project := r.URL.Query().Get("history_scope") == "project"
	if apply && project && api.crewRevertBusy(root) {
		externalError(w, http.StatusConflict, "turn_running", "Wait until the agents in this project finish, then revert.")
		return
	}

	if apply && api.sessionTurnRunning(sessionID) {
		externalError(w, http.StatusConflict, "turn_running", "Wait until this reply finishes, or press Stop, then revert these changes.")
		return
	}
	timeout := crewSnapshotTimeout * 2
	if r.URL.Query().Get("range") == "chat" {
		timeout = 2 * time.Minute // one safe step per saved reply
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	var history chatFileReview
	var err error
	if project {
		history, err = projectFileReviewHistory(ctx, store, root, allowRead, false)
	} else {
		history, err = api.chatFileReviewHistory(ctx, store, sessionID, root)
	}
	if err != nil {
		externalError(w, 404, "not_found", "This chat has no saved file history.")
		return
	}
	known := false
	for _, ref := range history.Replies {
		known = known || ref.ID == id
	}
	if !known {
		// A reply of this chat whose copies were cleared or never saved is listed
		// in the chat but not among the saved replies.
		if _, ok := history.replyData[id]; ok {
			externalError(w, 404, "snapshot_unavailable", "This reply's saved files are unavailable, so it cannot be undone.")
			return
		}
		externalError(w, 404, "not_found", "This saved reply does not belong to this chat.")
		return
	}
	// range=chat reverts the whole chat (#5364): every saved reply, newest
	// first, each a safe step (see filesnapshots.PlanUndoChain).
	wholeChat := !project && r.URL.Query().Get("range") == "chat"
	ids := []string{id}
	if wholeChat {
		replies := append([]chatSnapshotReference{}, history.Replies...)
		sort.SliceStable(replies, func(i, j int) bool { return replies[i].End > replies[j].End })
		ids = ids[:0]
		for _, ref := range replies {
			ids = append(ids, ref.ID)
		}
	}
	// Revert puts back only this chat's files, never what another chat changed
	// meanwhile: each reply leaves out its own shared files (crew_reply_attribution.go).
	otherChats := 0
	readFor := func(string) func(string) bool { return allowRead }
	writeFor := func(string) func(string) bool { return allowWrite }
	if !project {
		decisions := history.replyFileDecisions(ctx, store, ids, allowRead)
		otherChats = len(otherChatPaths(decisions))
		baseRead, baseWrite := allowRead, allowWrite
		readFor = func(reply string) func(string) bool {
			return withoutOtherChats(baseRead, otherChatPaths(map[string]replyAttribution{reply: decisions[reply]}))
		}
		writeFor = func(reply string) func(string) bool { return replyWriteGuard(baseWrite, decisions[reply]) }
		allowRead, allowWrite = readFor(id), writeFor(id)
	}
	checkout := r.URL.Query().Get("checkout_id")
	planFor := func(apply bool) (filesnapshots.UndoPlan, error) {
		switch {
		case wholeChat && apply:
			return store.ApplyUndoChain(ctx, ids, readFor, writeFor, checkout)
		case wholeChat:
			return store.PlanUndoChain(ctx, ids, readFor, writeFor, checkout)
		case apply:
			return store.ApplyUndo(ctx, id, allowRead, allowWrite, checkout)
		default:
			return store.PlanUndo(ctx, id, allowRead, allowWrite, checkout)
		}
	}
	plan, err := planFor(false)
	if wholeChat {
		log.Printf("[FILE_REVERT] event=chat_preview session=%s replies=%d files=%d skipped=%d left_other_chats=%d ok=%t", sessionID, len(ids), len(plan.Restore), len(plan.Skipped), otherChats, err == nil)
	}
	if err != nil {
		externalError(w, 404, "snapshot_unavailable", "This reply's saved files are unavailable, so it cannot be undone.")
		return
	}
	if apply && len(plan.Restore) > 0 {
		undoExecution := "undo-" + id + "-" + uuid.NewString()
		started := api.crewSnapshotSequence(sessionID)
		applyStarted := time.Now()
		// The safety copy is the same Git-based capture a reply uses: it reads
		// only what changed, not every file of every checkout (that took ~15s).
		if _, err := store.BeginGitTurn(ctx, undoExecution); err != nil {
			externalError(w, 500, "undo_failed", "Could not save the current files before undoing. Nothing was changed.")
			return
		}
		plan, err = planFor(true)
		undoRecord, finishErr := store.FinishGitTurn(ctx, undoExecution)
		if err != nil {
			externalError(w, 500, "undo_failed", "Undo could not finish. Check the files and try again.")
			return
		}
		undone := id
		if wholeChat {
			undone = "chat"
		}
		log.Printf("[FILE_REVERT] scope=%s range=%s replies=%d checkout=%q snapshot=%s files=%d skipped=%d left_other_chats=%d elapsed_ms=%d", r.URL.Query().Get("history_scope"), map[bool]string{true: "chat", false: "reply"}[wholeChat], len(ids), checkout, id, len(plan.Restore), len(plan.Skipped), otherChats, time.Since(applyStarted).Milliseconds())
		api.recordCrewReplyUndo(sessionID, root, undone, undoExecution, undoRecord, finishErr, started, plan)
	}
	prefixItems := func(items []filesnapshots.UndoItem) {
		for i := range items {
			items[i].Path = prefix + items[i].Path
		}
	}
	prefixItems(plan.Restore)
	prefixItems(plan.Skipped)
	externalJSON(w, map[string]any{"applied": apply, "undo": plan})
}

// The notice is a chat event; the second event is the usual reply_file_changes
// reference so the undo appears as its own reviewable change.
func (api *StreamingAPI) recordCrewReplyUndo(sessionID, root, undone, execution string, record filesnapshots.Record, finishErr error, start int64, plan filesnapshots.UndoPlan) {
	now := time.Now()
	paths := func(items []filesnapshots.UndoItem) []string {
		out := []string{}
		for i, item := range items {
			if i == 100 {
				break
			}
			out = append(out, item.Path)
		}
		return out
	}
	notice := unifiedevents.NewAgentEvent(storeevents.NewGenericEventData("reply_changes_undone", map[string]interface{}{
		"snapshot_id": undone, "undo_snapshot_id": record.ID, "restored": len(plan.Restore), "skipped": len(plan.Skipped),
		"restored_paths": paths(plan.Restore), "skipped_paths": paths(plan.Skipped),
	}))
	notice.SessionID = sessionID
	if err := api.eventStore.AddEventChecked(sessionID, storeevents.Event{ID: "file-undo:" + record.ID, Type: "reply_changes_undone", Timestamp: now, SessionID: sessionID, Data: notice}); err != nil {
		log.Printf("[FILE_UNDO] session=%s snapshot=%s status=notice_not_saved error=%v", sessionID, undone, err)
		return
	}
	end := api.crewSnapshotSequence(sessionID)
	log.Printf("[FILE_UNDO] session=%s snapshot=%s undo_snapshot=%s restored=%d skipped=%d status=applied", sessionID, undone, record.ID, len(plan.Restore), len(plan.Skipped))
	if finishErr != nil || end <= start || (record.Status != "complete" && record.Status != "partial") {
		return
	}
	data := storeevents.NewGenericEventData("reply_file_changes", map[string]interface{}{
		"snapshot_id": record.ID, "workspace_path": root, "execution_id": execution, "start_sequence": start, "end_sequence": end,
	})
	event := unifiedevents.NewAgentEvent(data)
	event.SessionID = sessionID
	api.eventStore.AddEvent(sessionID, storeevents.Event{
		ID: "file-snapshot:" + record.ID, Type: "reply_file_changes", Timestamp: time.Now(), SessionID: sessionID,
		ExecutionID: execution, ExecutionKind: "main_agent", TerminalOwnerID: "main:" + sessionID, Data: event,
	})
}

// Reverting files must not race another known turn in this shared Crew. Unlike
// editing handoff, a retained idle terminal does not make the project busy.
func (api *StreamingAPI) crewRevertBusy(root string) bool {
	root = canonicalCrewWorkspaceRoot(root)
	api.activeSessionsMux.RLock()
	sessions := []string{}
	busy := false
	for id, session := range api.activeSessions {
		if session == nil {
			continue
		}
		at := canonicalCrewWorkspaceRoot(session.WorkspacePath)
		if at != root && !strings.HasPrefix(at, root+"/") {
			continue
		}
		if session.Status == "running" || session.Status == "paused" || session.HasRunningBackgroundAgents {
			busy = true
			break
		}
		sessions = append(sessions, id)
	}
	api.activeSessionsMux.RUnlock()
	if busy {
		return true
	}
	for _, id := range sessions {
		if api.sessionTurnRunning(id) {
			return true
		}
	}
	return false
}
