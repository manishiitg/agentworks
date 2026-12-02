package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

// Review threads are the person's comments on diff lines in a chat. Each change
// appends a review_thread event carrying the whole thread; the newest row per
// thread id wins (PLAT-746, #5302). States:
//
//	draft     written, not sent to the agent yet
//	sent      sent to the agent (sent_sequence = the journal row that sent it)
//	addressed the agent's turn handled it (decided after the turn, see PR2)
//	replied   the agent asked the person something about it
//	resolved  the person marked it done
//	deleted   a removed draft (never returned)
const (
	reviewThreadDraft     = "draft"
	reviewThreadSent      = "sent"
	reviewThreadAddressed = "addressed"
	reviewThreadReplied   = "replied"
	reviewThreadResolved  = "resolved"
	reviewThreadDeleted   = "deleted"

	reviewThreadMaxBody     = 4000
	reviewThreadMaxSnippet  = 4000
	reviewThreadMaxPath     = 1024
	reviewThreadMaxPerChat  = 200
	reviewThreadMaxReplies  = 50
	reviewThreadMaxParams   = 16
	reviewThreadMaxRequest  = 64 << 10
	reviewThreadMaxBatchIDs = reviewThreadMaxPerChat
)

var reviewThreadIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{6,64}$`)

// One writer at a time: each write reads the folded threads, checks the
// transition and appends, so two clicks cannot both pass the same check.
var reviewThreadWriteMu sync.Mutex

type reviewThreadReply struct {
	// Who is "person" or "agent". By is the person's user ID.
	Who  string    `json:"who"`
	By   string    `json:"by,omitempty"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
	// Agent replies only: what the turn decided and which reply it was.
	Status      string `json:"status,omitempty"`
	SnapshotID  string `json:"snapshot_id,omitempty"`
	EndSequence int64  `json:"end_sequence,omitempty"`
}

type reviewThread struct {
	ID             string              `json:"id"`
	File           string              `json:"file"`
	RepoRoot       string              `json:"repo_root,omitempty"`
	ScopeLabel     string              `json:"scope_label,omitempty"`
	ViewKey        string              `json:"view_key,omitempty"`
	Side           string              `json:"side"`
	StartLine      int                 `json:"start_line"`
	EndLine        int                 `json:"end_line"`
	Snippet        string              `json:"snippet,omitempty"`
	SnapshotParams map[string]string   `json:"snapshot_params,omitempty"`
	Body           string              `json:"body"`
	State          string              `json:"state"`
	Replies        []reviewThreadReply `json:"replies,omitempty"`
	CreatedBy      string              `json:"created_by,omitempty"`
	CreatedAt      time.Time           `json:"created_at"`
	UpdatedBy      string              `json:"updated_by,omitempty"`
	UpdatedAt      time.Time           `json:"updated_at"`
	// Computed by the fold from journal sequences; never stored.
	Sequence     int64 `json:"sequence,omitempty"`
	SentSequence int64 `json:"sent_sequence,omitempty"`
}

type reviewThreadRequest struct {
	Action         string            `json:"action"`
	ID             string            `json:"id"`
	IDs            []string          `json:"ids"`
	File           string            `json:"file"`
	RepoRoot       string            `json:"repo_root"`
	ScopeLabel     string            `json:"scope_label"`
	ViewKey        string            `json:"view_key"`
	Side           string            `json:"side"`
	StartLine      int               `json:"start_line"`
	EndLine        int               `json:"end_line"`
	Snippet        string            `json:"snippet"`
	SnapshotParams map[string]string `json:"snapshot_params"`
	Body           string            `json:"body"`
	Text           string            `json:"text"`
}

type reviewThreadsResponse struct {
	Threads   []reviewThread `json:"threads"`
	CanReview bool           `json:"can_review"`
}

var errReviewThreadsUnavailable = errors.New("review threads unavailable")

// foldReviewThreads keeps the newest row per thread id, in first-seen order,
// and drops deleted threads. A thread's sent_sequence is the row that last put
// it in the sent state, so a turn can tell reviews it saw from later ones.
func foldReviewThreads(rows []storeevents.ReviewThreadRow) []reviewThread {
	order := []string{}
	byID := map[string]reviewThread{}
	for _, row := range rows {
		if row.Event.Data == nil {
			continue
		}
		raw, err := json.Marshal(row.Event.Data.Data)
		if err != nil {
			continue
		}
		var payload struct {
			Thread reviewThread `json:"thread"`
		}
		if json.Unmarshal(raw, &payload) != nil || payload.Thread.ID == "" {
			continue
		}
		thread := payload.Thread
		previous, seen := byID[thread.ID]
		if !seen {
			order = append(order, thread.ID)
		}
		thread.Sequence = row.Sequence
		thread.SentSequence = previous.SentSequence
		if thread.State == reviewThreadSent {
			thread.SentSequence = row.Sequence
		}
		byID[thread.ID] = thread
	}
	out := make([]reviewThread, 0, len(order))
	for _, id := range order {
		if thread := byID[id]; thread.State != reviewThreadDeleted {
			out = append(out, thread)
		}
	}
	return out
}

func (api *StreamingAPI) chatReviewThreads(ctx context.Context, sessionID string) ([]reviewThread, error) {
	if api.eventStore == nil {
		return nil, errReviewThreadsUnavailable
	}
	rows, ok, err := api.eventStore.ReviewThreadRows(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errReviewThreadsUnavailable
	}
	return foldReviewThreads(rows), nil
}

// appendReviewThread stores one thread state. It returns only after the
// journal accepted the row, so a later read sees it.
func (api *StreamingAPI) appendReviewThread(sessionID string, thread reviewThread) error {
	thread.Sequence, thread.SentSequence = 0, 0
	data := storeevents.NewGenericEventData(storeevents.ReviewThreadEventType, map[string]interface{}{"thread": thread})
	event := unifiedevents.NewAgentEvent(data)
	event.SessionID = sessionID
	now := time.Now()
	return api.eventStore.AddEventChecked(sessionID, storeevents.Event{
		ID: "review-thread:" + thread.ID + ":" + newReviewThreadID(), Type: storeevents.ReviewThreadEventType, Timestamp: now, SessionID: sessionID,
		ExecutionID: "main:" + sessionID, ExecutionKind: "main_agent", TerminalOwnerID: "main:" + sessionID, Data: event,
	})
}

func newReviewThreadID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strings.ReplaceAll(time.Now().UTC().Format("20060102150405.000000000"), ".", "")
	}
	return hex.EncodeToString(b[:])
}

// serveChatReviewThreads answers op=review_threads (GET) and op=review_thread
// (POST). The caller already passed authorizeDurableChatRead for sessionID.
func (api *StreamingAPI) serveChatReviewThreads(w http.ResponseWriter, r *http.Request, sessionID, op string) {
	canReview := api.crewSessionCanControl(r, sessionID)
	if claims := GetUserFromContext(r.Context()); claims != nil && claims.AccessToken != nil && !claims.AccessToken.Allows("crews:run") {
		canReview = false
	}
	if op == "review_threads" {
		threads, err := api.chatReviewThreads(r.Context(), sessionID)
		if err != nil {
			log.Printf("[REVIEW_THREAD] event=refused action=list session=%s reason=history_unavailable", sessionID)
			externalError(w, http.StatusServiceUnavailable, "history_unavailable", "This chat's review comments could not be loaded. Refresh to retry.")
			return
		}
		externalJSON(w, reviewThreadsResponse{Threads: threads, CanReview: canReview})
		return
	}
	refuse := func(status int, code, reason, message string, action string) {
		log.Printf("[REVIEW_THREAD] event=refused action=%s session=%s reason=%s", action, sessionID, reason)
		externalError(w, status, code, message)
	}
	if r.Method != http.MethodPost {
		refuse(http.StatusMethodNotAllowed, "method_not_allowed", "method", "Save review comments with POST.", "")
		return
	}
	var req reviewThreadRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, reviewThreadMaxRequest)).Decode(&req); err != nil {
		refuse(400, "invalid_request", "bad_json", "This review comment could not be read.", "")
		return
	}
	req.Action = strings.TrimSpace(req.Action)
	if !canReview {
		refuse(403, "forbidden", "no_control", "Only people who can send messages in this chat can change its review comments.", req.Action)
		return
	}
	ids := req.IDs
	if req.ID != "" {
		ids = append([]string{req.ID}, ids...)
	}
	if len(ids) > reviewThreadMaxBatchIDs {
		refuse(400, "invalid_request", "too_many_ids", "Choose fewer review comments.", req.Action)
		return
	}
	user := GetUserIDFromContext(r.Context())
	reviewThreadWriteMu.Lock()
	defer reviewThreadWriteMu.Unlock()
	threads, err := api.chatReviewThreads(r.Context(), sessionID)
	if err != nil {
		refuse(http.StatusServiceUnavailable, "history_unavailable", "history_unavailable", "This chat's review comments could not be loaded. Refresh to retry.", req.Action)
		return
	}
	byID := make(map[string]reviewThread, len(threads))
	for _, thread := range threads {
		byID[thread.ID] = thread
	}
	now := time.Now().UTC()
	var changed []reviewThread
	switch req.Action {
	case "create":
		thread, reason, message := newReviewThreadFromRequest(req, user, now)
		if reason == "" && len(threads) >= reviewThreadMaxPerChat {
			reason, message = "limit", "This chat has the most review comments it can keep. Resolve or remove some first."
		}
		if _, exists := byID[thread.ID]; reason == "" && exists {
			reason, message = "exists", "This review comment is already saved."
		}
		if reason != "" {
			status := 400
			if reason == "limit" || reason == "exists" {
				status = http.StatusConflict
			}
			refuse(status, "invalid_comment", reason, message, req.Action)
			return
		}
		changed = append(changed, thread)
	case "edit", "delete", "send", "resolve", "reopen", "reply":
		if len(ids) == 0 {
			refuse(400, "invalid_request", "missing_id", "Choose a review comment.", req.Action)
			return
		}
		if req.Action == "edit" || req.Action == "reply" {
			if len(ids) != 1 {
				refuse(400, "invalid_request", "too_many_ids", "Choose one review comment.", req.Action)
				return
			}
			text := strings.TrimSpace(firstNonEmptyString(req.Body, req.Text))
			if text == "" || utf8.RuneCountInString(text) > reviewThreadMaxBody {
				refuse(400, "invalid_comment", "bad_body", "Write a comment of up to 4000 characters.", req.Action)
				return
			}
		}
		for _, id := range ids {
			thread, found := byID[id]
			if !found {
				refuse(404, "not_found", "unknown_thread", "This review comment is not in this chat.", req.Action)
				return
			}
			next, ok := reviewThreadTransition(thread.State, req.Action)
			if !ok {
				log.Printf("[REVIEW_THREAD] event=refused action=%s session=%s thread=%s state=%s reason=bad_transition", req.Action, sessionID, id, thread.State)
				externalError(w, http.StatusConflict, "bad_transition", reviewThreadTransitionMessage(req.Action))
				return
			}
			thread.State, thread.UpdatedBy, thread.UpdatedAt = next, user, now
			switch req.Action {
			case "edit":
				thread.Body = strings.TrimSpace(req.Body)
			case "reply":
				if len(thread.Replies) >= reviewThreadMaxReplies {
					refuse(http.StatusConflict, "invalid_comment", "reply_limit", "This review comment has too many replies. Start a new comment.", req.Action)
					return
				}
				thread.Replies = append(thread.Replies, reviewThreadReply{Who: "person", By: user, Text: strings.TrimSpace(firstNonEmptyString(req.Text, req.Body)), At: now})
			}
			changed = append(changed, thread)
		}
	default:
		refuse(400, "invalid_action", "unknown_action", "Choose a review comment action.", req.Action)
		return
	}
	for _, thread := range changed {
		if err := api.appendReviewThread(sessionID, thread); err != nil {
			log.Printf("[REVIEW_THREAD] event=%s session=%s thread=%s state=%s ok=false reason=journal_error", req.Action, sessionID, thread.ID, thread.State)
			externalError(w, http.StatusServiceUnavailable, "history_unavailable", "This review comment could not be saved. Try again.")
			return
		}
		log.Printf("[REVIEW_THREAD] event=%s session=%s thread=%s state=%s ok=true", req.Action, sessionID, thread.ID, thread.State)
	}
	threads, err = api.chatReviewThreads(r.Context(), sessionID)
	if err != nil {
		externalError(w, http.StatusServiceUnavailable, "history_unavailable", "Saved. Refresh to see this chat's review comments.")
		return
	}
	externalJSON(w, reviewThreadsResponse{Threads: threads, CanReview: canReview})
}

// reviewThreadTransition is the person's state machine. The agent's turn moves
// sent threads to addressed or replied (see the turn outcome), not this route.
func reviewThreadTransition(state, action string) (string, bool) {
	switch action {
	case "edit":
		return reviewThreadDraft, state == reviewThreadDraft
	case "delete":
		return reviewThreadDeleted, state == reviewThreadDraft
	case "send":
		return reviewThreadSent, state == reviewThreadDraft
	case "resolve":
		return reviewThreadResolved, state == reviewThreadSent || state == reviewThreadAddressed || state == reviewThreadReplied
	case "reopen":
		return reviewThreadSent, state == reviewThreadResolved
	case "reply":
		return reviewThreadSent, state == reviewThreadSent || state == reviewThreadAddressed || state == reviewThreadReplied || state == reviewThreadResolved
	}
	return "", false
}

func reviewThreadTransitionMessage(action string) string {
	switch action {
	case "edit", "delete":
		return "Only comments that were not sent yet can be changed or removed."
	case "send":
		return "This review comment was already sent."
	case "resolve":
		return "This review comment is not open."
	case "reopen":
		return "Only resolved comments can be reopened."
	case "reply":
		return "Send this review comment before replying to it."
	}
	return "This review comment cannot change that way."
}

func newReviewThreadFromRequest(req reviewThreadRequest, user string, now time.Time) (reviewThread, string, string) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = "rt_" + newReviewThreadID()
	}
	thread := reviewThread{
		ID: id, File: strings.TrimSpace(req.File), RepoRoot: strings.TrimSpace(req.RepoRoot), ScopeLabel: strings.TrimSpace(req.ScopeLabel),
		ViewKey: strings.TrimSpace(req.ViewKey), Side: strings.TrimSpace(req.Side), StartLine: req.StartLine, EndLine: req.EndLine,
		Snippet: req.Snippet, Body: strings.TrimSpace(req.Body), State: reviewThreadDraft,
		CreatedBy: user, CreatedAt: now, UpdatedBy: user, UpdatedAt: now,
	}
	if thread.EndLine == 0 {
		thread.EndLine = thread.StartLine
	}
	switch {
	case !reviewThreadIDPattern.MatchString(thread.ID):
		return thread, "bad_id", "This review comment has an invalid id."
	case thread.File == "" || len(thread.File) > reviewThreadMaxPath || len(thread.RepoRoot) > reviewThreadMaxPath || len(thread.ScopeLabel) > reviewThreadMaxPath || len(thread.ViewKey) > reviewThreadMaxPath:
		return thread, "bad_file", "Choose the file this comment is about."
	case thread.Side != "before" && thread.Side != "after":
		return thread, "bad_side", "Choose the old or new side of the change."
	case thread.StartLine < 1 || thread.EndLine < thread.StartLine:
		return thread, "bad_lines", "Choose the lines this comment is about."
	case thread.Body == "" || utf8.RuneCountInString(thread.Body) > reviewThreadMaxBody:
		return thread, "bad_body", "Write a comment of up to 4000 characters."
	case len(thread.Snippet) > reviewThreadMaxSnippet:
		thread.Snippet = truncateUTF8Bytes(thread.Snippet, reviewThreadMaxSnippet)
	}
	if len(req.SnapshotParams) > reviewThreadMaxParams {
		return thread, "bad_params", "This comment's saved view is too large."
	}
	if len(req.SnapshotParams) > 0 {
		thread.SnapshotParams = make(map[string]string, len(req.SnapshotParams))
		for key, value := range req.SnapshotParams {
			if len(key) > 64 || len(value) > reviewThreadMaxPath {
				return thread, "bad_params", "This comment's saved view is too large."
			}
			thread.SnapshotParams[key] = value
		}
	}
	return thread, "", ""
}
