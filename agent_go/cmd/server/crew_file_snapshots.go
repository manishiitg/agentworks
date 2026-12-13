package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/claudecode"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

const crewSnapshotTimeout = 15 * time.Second

// The reply's before-capture starts beside the send and the send never waits
// for it (PLAT-746-163: a 15 s cold capture on the send path made messages
// fail to deliver). Owner decision, 2026-10-29: a capture that finishes during
// the turn is still the reply's baseline. Accepted risk: a file the agent
// edits before the capture reaches it is missing from that reply's card, its
// Undo and the chat's changes; never a false change, no data loss. The
// capture is bounded by crewSnapshotBeforeLimit and saves only paths reported
// dirty by project Git plus ordinary files outside checkouts; it never warms
// a whole-workspace index or enumerates clean checkout contents.
const crewSnapshotBeforeLimit = time.Minute

type crewTurnSnapshot struct {
	store                        filesnapshots.Store
	root, executionID, sessionID string
	chatKey                      string
	startSequence                int64
	completedSequence            atomic.Int64
	watching                     atomic.Bool
	outputDone                   atomic.Bool
	finish                       sync.Once
	// The before-capture runs beside the send; record and beforeErr are set
	// before beforeDone closes.
	sentAt       time.Time
	sourceLabel  string
	sourceAgent  string
	beforeDone   chan struct{}
	beforeCancel context.CancelFunc
	record       filesnapshots.Record
	beforeErr    error
}

// prepareCrewTurnSnapshot runs before provider delivery, outside native input
// locks, and returns at once. Steering does not call this: it belongs to the
// running turn.
func (api *StreamingAPI) prepareCrewTurnSnapshot(executionID, sessionID string, req QueryRequest) {
	if api == nil || executionID == "" || sessionID == "" {
		return
	}
	if _, exists := api.crewTurnSnapshots.Load(executionID); exists {
		return
	}
	folder := strings.TrimSpace(req.SelectedFolder)
	if folder == "" {
		api.lastQueryMu.RLock()
		folder = api.lastQueryRequests[sessionID].SelectedFolder
		api.lastQueryMu.RUnlock()
	}
	if folder == "" {
		// After a restart the last query is gone; the session's recorded
		// project (rehydrated from the chat journal) still names the Crew.
		folder = api.projectRootForSession(sessionID)
	}
	if folder == "" {
		// A chat whose turns carry no folder still has the workspace the server bound it to.
		api.sessionWorkspaceMu.RLock()
		folder = api.sessionWorkspaceFolders[sessionID]
		api.sessionWorkspaceMu.RUnlock()
	}
	if folder == "" {
		log.Printf("[FILE_SNAPSHOT] phase=skipped session=%s execution=%s reason=no_folder", sessionID, executionID)
		return
	}
	roots, found, err := crewStorageRoots(folder)
	if err != nil || !found {
		return
	}
	snapshot := &crewTurnSnapshot{store: filesnapshots.Store{Root: roots.Files, Private: roots.Private, Watch: newCrewSnapshotWatch(roots.Files)}, chatKey: strings.TrimSpace(req.AgentProfileConversationKey), root: roots.Virtual, executionID: executionID, sessionID: sessionID, startSequence: api.crewSnapshotSequence(sessionID),
		sentAt: time.Now(), beforeDone: make(chan struct{})}
	if req.TriggeredBy != "" {
		snapshot.sourceLabel = firstNonEmptyString(req.SessionTitle, req.TriggeredByLabel)
	}
	var owner string
	if api.eventStore != nil {
		owner = api.eventStore.GetSessionOwner(sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), crewSnapshotBeforeLimit)
	snapshot.beforeCancel = cancel
	if _, loaded := api.crewTurnSnapshots.LoadOrStore(executionID, snapshot); loaded {
		cancel()
		return
	}
	go func() {
		defer cancel()
		if owner != "" {
			snapshot.sourceAgent = projectHistoryAgentNames(context.Background(), owner)[sessionID]
		}
		snapshot.record, snapshot.beforeErr = snapshot.store.BeginGitTurn(ctx, executionID)
		snapshot.beforeErr = crewSnapshotContextError(ctx, snapshot.beforeErr)
		close(snapshot.beforeDone)
		api.logCrewBeforeCapture(snapshot)
	}()
}

func (api *StreamingAPI) logCrewBeforeCapture(snapshot *crewTurnSnapshot) {
	record, err := snapshot.record, snapshot.beforeErr
	log.Printf("[SNAPSHOT] before_capture session=%s execution=%s snapshot=%s status=%s elapsed_ms=%d files=%d deferred=%s error=%v capture=%+v", snapshot.sessionID, snapshot.executionID, record.ID, record.Status, time.Since(snapshot.sentAt).Milliseconds(), record.BeforeCapture.Captured, firstNonEmptyString(record.BeforeCapture.Deferred, "none"), err, record.BeforeCapture)
}

func (api *StreamingAPI) startCrewTurnSnapshot(executionID, sessionID string, req QueryRequest) {
	api.prepareCrewTurnSnapshot(executionID, sessionID, req)
	api.watchCrewTurnSnapshot(executionID)
}
func (api *StreamingAPI) watchCrewTurnSnapshot(executionID string) {
	value, ok := api.crewTurnSnapshots.Load(executionID)
	if !ok {
		return
	}
	snapshot := value.(*crewTurnSnapshot)
	if !snapshot.watching.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer api.crewTurnSnapshots.Delete(executionID)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		deadline := time.NewTimer(24 * time.Hour)
		defer deadline.Stop()
		for {
			if api.crewSnapshotReady(snapshot) {
				api.finishCrewTurnSnapshot(snapshot)
				return
			}
			select {
			case <-ticker.C:
			case <-deadline.C:
				<-snapshot.beforeDone
				snapshot.store.Abandon(executionID)
				return
			}
		}
	}()
}

// Completion is observed after the response is published. This does not hold
// provider input locks or change native turn/child scheduling.
// A turn whose reply stream ended cleanly is ready once no child work runs:
// the after-capture does not wait for the transcript save that follows
// (seconds on a long chat), which the capture excludes anyway (builder/).
func (api *StreamingAPI) crewSnapshotReady(snapshot *crewTurnSnapshot) bool {
	if api.retainedMainTurnTracked(snapshot.sessionID) {
		return false
	}
	tree := api.conversationTurnTreeSnapshot(snapshot.executionID)
	return tree.terminal() || snapshot.outputDone.Load() && tree.RootFound && tree.RunningChildren == 0
}

// markCrewTurnOutputDone runs when the main reply stream closes without
// cancellation. A turn still answering live input keeps the ordinary
// completion path. The reply boundary is bound when the capture publishes.
func (api *StreamingAPI) markCrewTurnOutputDone(executionID string) {
	value, ok := api.crewTurnSnapshots.Load(executionID)
	if !ok {
		return
	}
	snapshot := value.(*crewTurnSnapshot)
	if !api.retainedMainTurnTracked(snapshot.sessionID) {
		snapshot.outputDone.Store(true)
	}
}
func (api *StreamingAPI) finishCrewTurnSnapshot(snapshot *crewTurnSnapshot) {
	snapshot.finish.Do(func() {
		defer api.crewTurnSnapshots.Delete(snapshot.executionID)
		// The send never waited for the before-capture; the after-capture does.
		<-snapshot.beforeDone
		// The turn may have changed any checkout; the panel's Git row must not keep a snapshot from before it.
		markCrewPanelChangesDirty(snapshot.root)
		roots, found, err := crewStorageRoots(snapshot.root)
		if err != nil || !found || roots.Files != snapshot.store.Root || roots.Private != snapshot.store.Private {
			return
		}
		// The turn's pull requests do not depend on its file changes.
		go api.linkTurnPullRequests(snapshot, roots)
		// Review comments are checked once the reply's file card (or its
		// failure) is recorded, so the check can see the changed files.
		defer func() { go api.reviewTurnOutcome(snapshot) }()
		if snapshot.beforeErr != nil || snapshot.record.ID == "" {
			reason := crewSnapshotFailureReason(snapshot.beforeErr)
			log.Printf("[FILE_SNAPSHOT] phase=before_failed session=%s execution=%s snapshot=%s reason=%s error=%v", snapshot.sessionID, snapshot.executionID, snapshot.record.ID, reason, snapshot.beforeErr)
			api.publishCrewSnapshotUnavailable(snapshot, reason)
			return
		}
		// This runs asynchronously, just like the before boundary. Large
		// multi-repo projects need the same budget to save their reply changes.
		ctx, cancel := context.WithTimeout(context.Background(), crewSnapshotBeforeLimit)
		defer cancel()
		started := time.Now()
		record, err := snapshot.store.FinishGitTurn(ctx, snapshot.executionID)
		err = crewSnapshotContextError(ctx, err)
		log.Printf("[FILE_SNAPSHOT] phase=after session=%s execution=%s snapshot=%s status=%s output_done=%t elapsed_ms=%d success=%t error=%v capture=%+v", snapshot.sessionID, snapshot.executionID, record.ID, record.Status, snapshot.outputDone.Load(), time.Since(started).Milliseconds(), err == nil, err, record.AfterCapture)
		switch {
		case err == nil && (record.Status == "complete" || record.Status == "partial"):
			api.publishCrewSnapshot(snapshot, roots, record)
			go maybeAutoSaveVersionHistory(roots, snapshot.root)
		default:
			if record.Status == "" || record.Status == "capturing" {
				snapshot.store.Abandon(snapshot.executionID)
				log.Printf("[FILE_SNAPSHOT] phase=abandoned session=%s execution=%s snapshot=%s reason=%s", snapshot.sessionID, snapshot.executionID, snapshot.record.ID, crewSnapshotFailureReason(err))
			}
			api.publishCrewSnapshotUnavailable(snapshot, crewSnapshotFailureReason(err))
		}
	})
}

// Capture the reply boundary before the next turn is released. After-capture
// can finish later; neither event arrival nor a clock identifies its reply.
func (api *StreamingAPI) crewSnapshotSequence(sessionID string) int64 {
	if api.eventStore == nil {
		return 0
	}
	events := api.eventStore.LastEventsRaw(sessionID, 1)
	if len(events) == 0 {
		return 0
	}
	return events[0].Sequence
}
func (api *StreamingAPI) bindCrewSnapshotCompletion(executionID string, sequence int64) {
	if value, ok := api.crewTurnSnapshots.Load(executionID); ok {
		snapshot := value.(*crewTurnSnapshot)
		if sequence == 0 {
			sequence = api.crewSnapshotSequence(snapshot.sessionID)
		}
		snapshot.completedSequence.CompareAndSwap(0, sequence)
	}
}

func replySummaryPrefix(roots crewroot.Roots) string {
	if roots.SeparateFiles() {
		return crewroot.FilesSegment + "/"
	}
	return ""
}

// replySummaryAllow is the card's path rule: hidden and caller-private paths are never listed.
func replySummaryAllow(roots crewroot.Roots) func(string) bool {
	prefix := replySummaryPrefix(roots)
	return func(path string) bool {
		_, ok := confineSharedProjectPath(roots.Virtual, prefix+path)
		return ok && !crewCallerPrivatePath(prefix+path)
	}
}

// replyFileSummary is the card's header and file list, computed once when the
// after-capture finishes so the card renders from the event with no request.
// It uses the same path rules as the compare op (hidden and caller-private
// paths are never listed); the PR lookup stays a lazy request.
func replyFileSummary(ctx context.Context, store filesnapshots.Store, roots crewroot.Roots, id string, others map[string]bool, warm ...string) (map[string]any, bool) {
	prefix := replySummaryPrefix(roots)
	allow := withoutOtherChats(replySummaryAllow(roots), others)
	comparison, err := store.Compare(ctx, id, "", allow)
	if err != nil {
		return nil, false
	}
	totals := reviewSummary(comparison)
	groups := filesnapshots.GroupChanges(ctx, roots.Files, comparison.Changes, comparison.NewRepos, allow)
	// Pre-warm the owner's saved-compare and reply-group caches so the card
	// mount fetch immediately after completion hits in 0 ms.
	if len(warm) >= 2 && warm[0] != "" && warm[1] != "" {
		owner := roots.Owner
		if owner == "" && IsLocalMode() {
			owner = "default"
		}
		if owner != "" {
			warmSavedCompareCache(warm[0], []string{owner, warm[1], prefix, "false", "", "", "", id}, comparison)
			storeReplyGroupCacheEntry(replyGroupCacheKey(owner, roots.Files, comparison), groups, time.Now())
		}
	}
	for i := range groups {
		if groups[i].Root != "" {
			groups[i].Root = prefix + groups[i].Root
		}
		for j := range groups[i].Files {
			groups[i].Files[j] = groups[i].Files[j].WithPrefix(prefix)
		}
	}
	// The actions every viewer gets (Review changes), so the card draws them
	// before its own request returns this viewer's list.
	summary := map[string]any{"files": totals.Files, "added": totals.Added, "removed": totals.Removed, "groups": groups, "note": comparison.Note, "actions": filesnapshots.CardActions(groups, false, nil)}
	// Stay well inside one durable event row; a huge reply falls back to the
	// card's request.
	if encoded, err := json.Marshal(summary); err != nil || len(encoded) > 24<<10 {
		return nil, false
	}
	return summary, true
}

// crewTurnLastSequence returns the newest stored event after the boundary
// that still belongs to the same turn (before the next user message).
func (api *StreamingAPI) crewTurnLastSequence(sessionID string, boundary int64) int64 {
	last := boundary
	for _, event := range api.eventStore.LastEventsRaw(sessionID, 200) {
		if event.Sequence <= boundary {
			continue
		}
		if event.Type == "user_message" {
			break
		}
		if event.Type != "reply_file_changes" && event.Sequence > last {
			last = event.Sequence
		}
	}
	return last
}

// crewSnapshotReplyEnd binds the reply's last event; false when the turn
// stored no reply after its start.
func (api *StreamingAPI) crewSnapshotReplyEnd(snapshot *crewTurnSnapshot) (int64, bool) {
	if api.eventStore == nil {
		return 0, false
	}
	if snapshot.outputDone.Load() {
		// The reply's final events were stored before its stream closed.
		snapshot.completedSequence.CompareAndSwap(0, api.crewSnapshotSequence(snapshot.sessionID))
	}
	end := snapshot.completedSequence.Load()
	return end, end > snapshot.startSequence
}

// crewSnapshotUnavailableText is the reply's one line when its file changes
// could not be captured at all.
var crewSnapshotUnavailableText = map[string]string{
	"setting_up": "File changes for this reply weren't saved (setting up file tracking for this project).",
	"busy":       "File changes for this reply weren't saved (the project was too busy to snapshot in time).",
	"failed":     "Changes couldn't be saved for this reply. Your work is still available in Files.",
	"timeout":    "File tracking ran out of time for this reply. Your work is still in Files.",
	"file_limit": "This project has too many files to track every change. Your work is in Files. See why and fix it on the Git row in the side panel.",
	"filename":   "File tracking couldn't save a filename in this project. Your work is still in Files; update AgentWorks and try again.",
	"access":     "File tracking couldn't read the project folder. Check its folder access, then try again. Your work is still in Files.",
	"budget":     "File changes exceeded the capture size limit; some changes could not be saved.",
	"incomplete": "Some file changes could not be saved for this reply.",
}

// CommandContext can return "signal: killed" when its deadline stops Git.
// Preserve the boundary's context cause instead of classifying it as I/O.
func crewSnapshotContextError(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Classify only known capture failures. Never put raw Git output, filenames
// or a private store path into the owning-chat notice.
func crewSnapshotFailureReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "timeout"
	case errors.Is(err, os.ErrPermission):
		return "access"
	case err != nil && strings.Contains(err.Error(), "fatal: invalid path"):
		return "filename"
	default:
		return "failed"
	}
}

// crewOnceNoticeShown remembers chats (per Crew store) that already got a
// notice that repeats on every reply until the project itself changes:
// "setting up file tracking" (PLAT-746-163) and "too many files to track"
// (PLAT-746-893). Each shows once per chat. In memory: after a restart a chat
// may see it once more.
var crewOnceNoticeShown sync.Map

// crewOnceNoticeFirst reports whether this chat has not yet seen the notice,
// and marks it seen.
func crewOnceNoticeFirst(snapshot *crewTurnSnapshot, reason string) bool {
	_, shown := crewOnceNoticeShown.LoadOrStore(reason+"\x00"+snapshot.sessionID+"\x00"+snapshot.store.Private, true)
	return !shown
}

func (api *StreamingAPI) publishCrewSnapshotUnavailable(snapshot *crewTurnSnapshot, reason string) {
	end, ok := api.crewSnapshotReplyEnd(snapshot)
	if !ok {
		return
	}
	if reason == "setting_up" || reason == "file_limit" {
		if !crewOnceNoticeFirst(snapshot, reason) {
			log.Printf("[FILE_SNAPSHOT] phase=reply_reference session=%s execution=%s skipped=%s_already_shown", snapshot.sessionID, snapshot.executionID, reason)
			return
		}
	}
	data := storeevents.NewGenericEventData("reply_file_changes", map[string]interface{}{
		"status": "unavailable", "reason": reason, "message": crewSnapshotUnavailableText[reason], "workspace_path": snapshot.root,
		"execution_id": snapshot.executionID, "start_sequence": snapshot.startSequence, "end_sequence": end,
	})
	event := unifiedevents.NewAgentEvent(data)
	event.SessionID = snapshot.sessionID
	api.eventStore.AddEvent(snapshot.sessionID, storeevents.Event{
		ID: "file-snapshot:" + filesnapshots.ID(snapshot.executionID), Type: "reply_file_changes", Timestamp: time.Now(), SessionID: snapshot.sessionID,
		ExecutionID: snapshot.executionID, ExecutionKind: "main_agent", TerminalOwnerID: "main:" + snapshot.sessionID, Data: event,
	})
	log.Printf("[FILE_SNAPSHOT] phase=reply_reference session=%s execution=%s status=unavailable reason=%s start_sequence=%d end_sequence=%d", snapshot.sessionID, snapshot.executionID, reason, snapshot.startSequence, end)
}

func (api *StreamingAPI) publishCrewSnapshot(snapshot *crewTurnSnapshot, roots crewroot.Roots, record filesnapshots.Record) {
	end, ok := api.crewSnapshotReplyEnd(snapshot)
	if !ok {
		return
	}
	if late := api.crewTurnLastSequence(snapshot.sessionID, end); late > end {
		// Log only: this turn stored events after its bound reply boundary.
		log.Printf("[FILE_SNAPSHOT] phase=publish session=%s execution=%s snapshot=%s boundary_late end_sequence=%d turn_last_sequence=%d output_done=%t", snapshot.sessionID, snapshot.executionID, record.ID, end, late, snapshot.outputDone.Load())
	}
	checkCtx, cancelCheck := context.WithTimeout(context.Background(), 5*time.Second)
	unchanged := snapshot.store.Unchanged(checkCtx, record)
	cancelCheck()
	incomplete := record.Review != nil && len(record.Review.IncompleteRoots) > 0
	limited := strings.HasSuffix(record.BeforeCapture.Deferred, "file_limit") || strings.HasSuffix(record.AfterCapture.Deferred, "file_limit")
	// A reply that made a worktree or clone gets a card even when no file
	// changed, so the chat says where its new checkout is (#5428).
	newCheckouts := api.replyNewCheckouts(snapshot, record, end, replySummaryAllow(roots))
	if unchanged && !incomplete && len(newCheckouts) > 0 {
		api.publishCrewNewCheckouts(snapshot, record, end, newCheckouts)
		return
	}
	if unchanged && !incomplete {
		if limited {
			// A reply that changed nothing still says once per chat that this
			// project is too large to track fully, then stays quiet.
			api.publishCrewSnapshotUnavailable(snapshot, "file_limit")
			return
		}
		log.Printf("[FILE_SNAPSHOT] phase=reply_reference session=%s execution=%s snapshot=%s skipped=no_changes", snapshot.sessionID, snapshot.executionID, record.ID)
		return
	}
	api.trackedWorkflowExecutionsMux.Lock()
	if execution := api.trackedWorkflowExecutions[snapshot.executionID]; execution != nil {
		if execution.Metadata == nil {
			execution.Metadata = map[string]string{}
		}
		execution.Metadata["file_snapshot_id"] = record.ID
		execution.Metadata["file_snapshot_end_sequence"] = strconv.FormatInt(end, 10)
	}
	api.trackedWorkflowExecutionsMux.Unlock()
	fields := map[string]interface{}{
		"snapshot_id": record.ID, "workspace_path": snapshot.root,
		"execution_id": snapshot.executionID, "start_sequence": snapshot.startSequence, "end_sequence": end,
	}
	fields["source_label"], fields["source_agent"] = snapshot.sourceLabel, snapshot.sourceAgent
	if len(newCheckouts) > 0 {
		fields["new_checkouts"] = newCheckouts
	}
	summaryStarted := time.Now()
	summaryCtx, cancelSummary := context.WithTimeout(context.Background(), 5*time.Second)
	// Files another chat's overlapping turn also changed are kept aside unless
	// this turn's edit tools wrote them (crew_reply_attribution.go).
	edited := api.turnEditedPaths(snapshot.sessionID, snapshot.startSequence, end, snapshot.store.Root)
	attribution, attributionErr := decideReplyFiles(summaryCtx, snapshot.store, record.ID, nil, replySummaryAllow(roots), edited)
	logReplyAttribution(snapshot, record.ID, attribution, attributionErr)
	var others map[string]bool
	if attributionErr == nil {
		fields["attribution"] = attribution
		others = map[string]bool{}
		for _, p := range attribution.Others {
			others[p] = true
		}
	}
	summary, ok := replyFileSummary(summaryCtx, snapshot.store, roots, record.ID, others, snapshot.sessionID, snapshot.root)
	cancelSummary()
	// This owning-chat notice contains no repository/path/count. File-scoped
	// compare/history still require saved, authorized witnesses for details.
	if limited {
		if !ok || summary["files"] == 0 {
			api.publishCrewSnapshotUnavailable(snapshot, "file_limit")
			return
		}
		if crewOnceNoticeFirst(snapshot, "file_limit") {
			summary["note"] = crewSnapshotUnavailableText["file_limit"]
		}
	}
	if incomplete && !limited {
		if !ok || summary["files"] == 0 {
			api.publishCrewSnapshotUnavailable(snapshot, "incomplete")
			return
		}
		summary["note"] = crewSnapshotUnavailableText["incomplete"]
	}
	if record.CaptureLimitLost() {
		if !ok || summary["files"] == 0 {
			api.publishCrewSnapshotUnavailable(snapshot, "budget")
			return
		}
		summary["note"] = crewSnapshotUnavailableText["budget"]
	}
	go api.sendClaudeModChanges(snapshot, roots, record.ID)
	if ok {
		fields["summary"] = summary
	}
	data := storeevents.NewGenericEventData("reply_file_changes", fields)
	event := unifiedevents.NewAgentEvent(data)
	event.SessionID = snapshot.sessionID
	api.eventStore.AddEvent(snapshot.sessionID, storeevents.Event{
		ID: "file-snapshot:" + record.ID, Type: "reply_file_changes", Timestamp: time.Now(), SessionID: snapshot.sessionID,
		ExecutionID: snapshot.executionID, ExecutionKind: "main_agent", TerminalOwnerID: "main:" + snapshot.sessionID, Data: event,
	})
	log.Printf("[FILE_SNAPSHOT] phase=reply_reference session=%s execution=%s snapshot=%s start_sequence=%d end_sequence=%d summary=%t summary_ms=%d", snapshot.sessionID, snapshot.executionID, record.ID, snapshot.startSequence, end, ok, time.Since(summaryStarted).Milliseconds())
}

// publishCrewNewCheckouts saves the card of a reply that changed no file but
// made a checkout: no files, no Revert, just the new checkout (#5428).
func (api *StreamingAPI) publishCrewNewCheckouts(snapshot *crewTurnSnapshot, record filesnapshots.Record, end int64, made []replyNewCheckout) {
	api.trackedWorkflowExecutionsMux.Lock()
	if execution := api.trackedWorkflowExecutions[snapshot.executionID]; execution != nil {
		if execution.Metadata == nil {
			execution.Metadata = map[string]string{}
		}
		execution.Metadata["file_snapshot_id"] = record.ID
		execution.Metadata["file_snapshot_end_sequence"] = strconv.FormatInt(end, 10)
	}
	api.trackedWorkflowExecutionsMux.Unlock()
	fields := map[string]interface{}{
		"snapshot_id": record.ID, "workspace_path": snapshot.root,
		"execution_id": snapshot.executionID, "start_sequence": snapshot.startSequence, "end_sequence": end,
		"source_label": snapshot.sourceLabel, "source_agent": snapshot.sourceAgent,
		"new_checkouts": made,
		"summary":       map[string]any{"files": 0, "added": 0, "removed": 0, "groups": []any{}, "actions": []any{}},
	}
	data := storeevents.NewGenericEventData("reply_file_changes", fields)
	event := unifiedevents.NewAgentEvent(data)
	event.SessionID = snapshot.sessionID
	api.eventStore.AddEvent(snapshot.sessionID, storeevents.Event{
		ID: "file-snapshot:" + record.ID, Type: "reply_file_changes", Timestamp: time.Now(), SessionID: snapshot.sessionID,
		ExecutionID: snapshot.executionID, ExecutionKind: "main_agent", TerminalOwnerID: "main:" + snapshot.sessionID, Data: event,
	})
	log.Printf("[FILE_SNAPSHOT] phase=reply_reference session=%s execution=%s snapshot=%s start_sequence=%d end_sequence=%d files=0 new_checkouts=%d", snapshot.sessionID, snapshot.executionID, record.ID, snapshot.startSequence, end, len(made))
}

func (api *StreamingAPI) discardUnstartedCrewSnapshot(executionID string) {
	if value, ok := api.crewTurnSnapshots.Load(executionID); ok {
		snapshot := value.(*crewTurnSnapshot)
		if !snapshot.watching.Load() {
			if snapshot.beforeCancel != nil {
				snapshot.beforeCancel()
			}
			go func() {
				<-snapshot.beforeDone
				snapshot.store.Abandon(executionID)
			}()
			api.crewTurnSnapshots.Delete(executionID)
		}
	}
}

// Both HTTP and MCP use this reader after resolving the caller's Crew access.
// Current file guards apply to historical names and bytes as well.
func (api *StreamingAPI) serveCrewFileSnapshots(w http.ResponseWriter, r *http.Request, root, op, id, file string) {
	roots, found, err := crewStorageRoots(root)
	if err != nil || !found {
		externalError(w, 404, "not_found", "File history is unavailable for this project.")
		return
	}
	if claims := GetUserFromContext(r.Context()); claims != nil && claims.AccessToken != nil {
		if !claims.AccessToken.Allows("crews:read") || !claims.AccessToken.AllowsCrew(roots.ID) {
			externalError(w, 404, "not_found", "Project not found or not allowed for this connection.")
			return
		}
	}
	store := filesnapshots.Store{Root: roots.Files, Private: roots.Private}
	guard := externalFileGuard(r.Context(), false)
	if err := guard.Validate(); err != nil {
		externalError(w, 403, "forbidden", "This connection cannot read these files.")
		return
	}
	if op == "file_limit" || op == "file_limit_check" || op == "file_limit_move" || op == "file_limit_ignore" {
		api.serveCrewFileLimit(w, r, roots, op, store)
		return
	}
	prefix := ""
	if roots.SeparateFiles() {
		prefix = crewroot.FilesSegment + "/"
	}
	allow := func(path string) bool {
		if !guard.Allows(prefix+path, false) {
			return false
		}
		_, ok := confineSharedProjectPath(roots.Virtual, prefix+path)
		return ok && !crewCallerPrivatePath(prefix+path)
	}
	if op == "snapshot_undo_preview" || op == "snapshot_undo" {
		allowWrite := func(path string) bool {
			if !guard.Allows(prefix+path, true) {
				return false
			}
			_, ok := confineSharedProjectPath(roots.Virtual, prefix+path)
			return ok && !crewCallerPrivatePath(prefix+path)
		}
		api.serveCrewReplyUndo(w, r, roots.Virtual, prefix, op, id, store, allow, allowWrite)
		return
	}
	if r.URL.Query().Get("session_id") != "" || r.URL.Query().Get("history_scope") == "project" {
		api.serveChatFileReview(w, r, roots, prefix, op, id, file, store, allow)
		return
	}
	if op == "snapshots" {
		records, err := store.List()
		if err != nil {
			externalError(w, 500, "snapshot_unavailable", "File history could not be read. Try again.")
			return
		}
		for i := range records {
			if records[i].Status == "capturing" {
				if _, active := api.crewTurnSnapshots.Load(records[i].ExecutionID); !active {
					records[i].Status = "unavailable"
				}
			}
			records[i].Skipped = nil
			records[i].ExecutionID = ""
		}
		externalJSON(w, map[string]any{"snapshots": records, "note": "File comparisons cover changes observed during a turn. Other chats or editors may contribute. Undo is not available.", "limits": map[string]any{"max_file_bytes": filesnapshots.MaxFileBytes, "retained_turns": 50, "retained_days": 14}})
		return
	}
	if op != "snapshot_compare" && op != "snapshot_file" && op != "snapshot_groups" {
		externalError(w, 400, "invalid_action", "Choose snapshots, snapshot_compare, snapshot_groups or snapshot_file.")
		return
	}
	if prefix != "" && file != "" {
		if !strings.HasPrefix(file, prefix) {
			externalError(w, 404, "not_found", "Use a file path returned by the comparison.")
			return
		}
		file = strings.TrimPrefix(file, prefix)
	}
	ctx, cancel := context.WithTimeout(r.Context(), crewSnapshotTimeout)
	defer cancel()
	comparison, err := store.CompareSaved(ctx, []string{id}, file, r.URL.Query().Get("change_key"), allow)
	if err != nil {
		externalError(w, 404, "snapshot_unavailable", "This file comparison is not available. List snapshots and choose a completed turn.")
		return
	}
	if op == "snapshot_file" {
		content, err := store.ReadComparedFile(ctx, comparison, file, r.URL.Query().Get("side"))
		if err != nil {
			externalError(w, 404, "snapshot_unavailable", "This saved file is unavailable or you cannot read it.")
			return
		}
		writeSavedSnapshotFile(w, r, prefix+file, content)
		return
	}
	comparison.Record.ExecutionID = ""
	if op == "snapshot_groups" {
		externalJSON(w, map[string]any{"snapshot_id": id, "groups": replyFileGroups(ctx, roots, prefix, comparison, allow, true, nil)})
		return
	}
	for i := range comparison.Changes {
		comparison.Changes[i] = comparison.Changes[i].WithPrefix(prefix)
	}
	for i := range comparison.Record.Skipped {
		comparison.Record.Skipped[i] = prefix + comparison.Record.Skipped[i]
	}
	externalJSON(w, comparison)
}

func (api *StreamingAPI) handleCrewFileSnapshots(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	root, ok := workspaceGitCanonicalPath(r, requestWorkflowWorkspacePath(r))
	if !ok {
		externalError(w, 400, "invalid_path", "Choose a project to see its file history.")
		return
	}
	// The route has the same file-read access gate as the existing Files panel.
	q := r.URL.Query()
	op := q.Get("op")
	if op == "" {
		op = "snapshots"
	}
	api.serveCrewFileSnapshots(w, r, root, op, q.Get("snapshot_id"), q.Get("file"))
}

func writeSavedSnapshotFile(w http.ResponseWriter, r *http.Request, file string, content []byte) {
	if r.URL.Query().Get("format") == "json" {
		out := map[string]any{"path": file, "side": r.URL.Query().Get("side"), "size": len(content)}
		binary := !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0
		limit := 2 << 20
		if binary {
			limit = 512 << 10
		}
		if len(content) > limit {
			out["content_omitted"] = true
			out["note"] = "This saved file is too large for a chat response. Open its saved version in the file-change card."
		} else if binary {
			out["content_base64"] = base64.StdEncoding.EncodeToString(content)
		} else {
			out["content"] = string(content)
		}
		externalJSON(w, out)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(file)}))
	w.Header().Set("Cache-Control", "no-store")
	w.Write(content)
	return
}

// chatTurnSnapshotActive reports whether a turn sent from the chat already captures this session's files;
// a terminal turn then belongs to it and takes no capture of its own.
func (api *StreamingAPI) chatTurnSnapshotActive(sessionID string) bool {
	active := false
	api.crewTurnSnapshots.Range(func(key, value any) bool {
		snapshot := value.(*crewTurnSnapshot)
		if snapshot.sessionID == sessionID && !strings.HasPrefix(snapshot.executionID, terminalTurnSnapshotPrefix) {
			active = true
			return false
		}
		return true
	})
	return active
}

// terminalTurnSnapshotPrefix names the capture of a turn the person started in the terminal itself.
const terminalTurnSnapshotPrefix = "terminal-turn-"

// claudeModChanges holds each chat's changed files (absolute path -> status) for its Claude terminal's mod.
var claudeModChanges sync.Map

// sendClaudeModChanges hands a chat's Claude terminal (when it runs the AgentWorks mod) every file the
// chat has changed so far, from the same snapshots as the app's Changes, so the terminal's band and
// Changes pane match it (git or not).
func (api *StreamingAPI) sendClaudeModChanges(snapshot *crewTurnSnapshot, roots crewroot.Roots, recordID string) {
	api.nativeObserversMu.Lock()
	observer := api.nativeObservers[snapshot.sessionID]
	tmux := ""
	if observer != nil {
		tmux = observer.snapshot.TmuxSession
	}
	api.nativeObserversMu.Unlock()
	if tmux == "" || !claudecode.ClaudeModRunsIn(tmux) {
		return
	}
	prefix := ""
	if roots.SeparateFiles() {
		prefix = crewroot.FilesSegment + "/"
	}
	allow := func(path string) bool {
		_, ok := confineSharedProjectPath(roots.Virtual, prefix+path)
		return ok && !crewCallerPrivatePath(prefix+path)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	comparison, err := snapshot.store.Compare(ctx, recordID, "", allow)
	if err != nil {
		return
	}
	value, _ := claudeModChanges.LoadOrStore(snapshot.sessionID, &sync.Map{})
	seen := value.(*sync.Map)
	for _, change := range comparison.Changes {
		seen.Store(filepath.Join(roots.Files, filepath.FromSlash(change.Path)), change.Status)
	}
	var files []claudecode.ClaudeModChangedFile
	seen.Range(func(key, value any) bool {
		files = append(files, claudecode.ClaudeModChangedFile{Path: key.(string), Status: value.(string)})
		return true
	})
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	if err := claudecode.SetClaudeModChanges(tmux, files); err != nil {
		log.Printf("[CLAUDE_MOD] session=%s changes not handed to the terminal: %v", snapshot.sessionID, err)
		return
	}
	log.Printf("[CLAUDE_MOD] session=%s changes files=%d", snapshot.sessionID, len(files))
}
