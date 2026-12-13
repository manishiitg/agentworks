package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/mcpagent/executor"
)

// Server-side outbound communication send gate & held-draft store (#6961).
// Scoped explicitly to communication channels (Slack and GitHub issue/PR replies today)
// so watcher-woken turns cannot bypass Observe/Draft policy, while arbitrary work MCPs
// (Notion, Jira, Drive, DBs) remain untouched.

const (
	replyDraftsFileName = "reply-drafts.json"
	replyDraftsMaxKept  = 100
)

type replyDraftDirectHTTPKey struct{}

// withReplyDraftDirectHTTP marks requests arriving directly from authenticated HTTP
// clients (the app UI). Agent MCP tool calls never carry this marker, so an agent
// cannot approve or dismiss its own held drafts.
func withReplyDraftDirectHTTP(ctx context.Context) context.Context {
	return context.WithValue(ctx, replyDraftDirectHTTPKey{}, true)
}

func isReplyDraftDirectHTTP(ctx context.Context) bool {
	ok, _ := ctx.Value(replyDraftDirectHTTPKey{}).(bool)
	return ok
}

// sessionReplyGate captures the active reply-wait Watcher policy bound to a chat
// session during a watcher-triggered turn. Cleared automatically on any human turn.
type sessionReplyGate struct {
	SessionID        string
	ProjectID        string
	WorkspacePath    string
	UserID           string
	WatchID          string
	Source           string
	ConnectionID     string
	TargetID         string
	ThreadID         string
	Label            string
	Mode             string
	ReactionsAllowed bool
	UpdatedAt        time.Time
}

type pendingReplyDraftInfo struct {
	Count       int
	LatestLabel string
	OldestAt    time.Time
}

var (
	sessionReplyGates           sync.Map // sessionID -> sessionReplyGate
	replyDraftsMu               sync.Mutex
	pendingReplyDraftsMu        sync.RWMutex
	pendingReplyDraftsBySession = map[string]pendingReplyDraftInfo{}
)

// syncPendingReplyDraftsFromDoc updates the lightweight per-session pending draft index so
// deriveSessionUserInputState can report waiting_for_user with zero file I/O (#7102).
func syncPendingReplyDraftsFromDoc(doc replyDraftStoreDoc, touchedSessions ...string) bool {
	seen := make(map[string]struct{}, len(touchedSessions)+4)
	for _, s := range touchedSessions {
		if s = strings.TrimSpace(s); s != "" {
			seen[s] = struct{}{}
		}
	}
	next := map[string]pendingReplyDraftInfo{}
	for _, d := range doc.Drafts {
		sid := strings.TrimSpace(d.SessionID)
		if sid == "" {
			continue
		}
		seen[sid] = struct{}{}
		if d.Status != apicontract.HeldReplyDraftStatusPending {
			continue
		}
		info := next[sid]
		info.Count++
		if lbl := strings.TrimSpace(d.Label); lbl != "" {
			info.LatestLabel = lbl
		}
		created := time.Unix(d.CreatedAt, 0).UTC()
		if d.CreatedAt <= 0 {
			created = time.Now().UTC()
		}
		if info.OldestAt.IsZero() || created.Before(info.OldestAt) {
			info.OldestAt = created
		}
		next[sid] = info
	}
	changed := false
	pendingReplyDraftsMu.Lock()
	for sid := range seen {
		info, hasPending := next[sid]
		prev, hadPrev := pendingReplyDraftsBySession[sid]
		if hasPending {
			if !hadPrev || prev.Count != info.Count || prev.LatestLabel != info.LatestLabel {
				changed = true
			}
			pendingReplyDraftsBySession[sid] = info
		} else if hadPrev {
			delete(pendingReplyDraftsBySession, sid)
			changed = true
		}
	}
	pendingReplyDraftsMu.Unlock()
	return changed
}

// pendingReplyDraftForSession reports whether a session has at least one pending held reply draft.
func pendingReplyDraftForSession(sessionID string) (count int, label string, since time.Time, waiting bool) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return 0, "", time.Time{}, false
	}
	pendingReplyDraftsMu.RLock()
	info, ok := pendingReplyDraftsBySession[sessionID]
	pendingReplyDraftsMu.RUnlock()
	if !ok || info.Count <= 0 {
		return 0, "", time.Time{}, false
	}
	return info.Count, info.LatestLabel, info.OldestAt, true
}

// resolveSlackDraftLabel ensures Slack held-draft labels use a person's display name (for DMs/user IDs)
// or #channel name instead of raw Slack IDs like U0… or D0… (#7102).
func (api *StreamingAPI) resolveSlackDraftLabel(ctx context.Context, userID, sessionID, server, targetID, existingLabel string) string {
	existing := strings.TrimSpace(existingLabel)
	if existing != "" && !isRawSlackID(existing) && !isGenericSlackLabel(existing) {
		return existing
	}
	targetID = strings.TrimSpace(targetID)
	if api != nil && targetID != "" && strings.TrimSpace(server) != "" {
		if name := api.slackChannelLabelName(ctx, userID, sessionID, server, targetID); name != "" {
			return slackWaitLabel(targetID, name)
		}
	}
	if existing != "" && !isRawSlackID(existing) {
		return existing
	}
	if targetID != "" {
		if fallback := slackWaitLabel(targetID, ""); fallback != "" {
			return fallback
		}
		return targetID
	}
	return existing
}

func setSessionReplyGate(sessionID string, gate sessionReplyGate) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	gate.SessionID = sessionID
	gate.UpdatedAt = time.Now()
	sessionReplyGates.Store(sessionID, gate)
}

func clearSessionReplyGate(sessionID string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	sessionReplyGates.Delete(sessionID)
}

func activeSessionReplyGate(sessionID string) (sessionReplyGate, bool) {
	if strings.TrimSpace(sessionID) == "" {
		return sessionReplyGate{}, false
	}
	raw, ok := sessionReplyGates.Load(sessionID)
	if !ok {
		return sessionReplyGate{}, false
	}
	gate, ok := raw.(sessionReplyGate)
	if !ok {
		return sessionReplyGate{}, false
	}
	return gate, true
}

// syncSessionReplyGate binds or clears the session's active outbound send gate at
// turn admission: watcher-triggered turns carry condition_job in deliveredAgentMessageKey;
// ordinary person turns clear any prior watcher gate.
func (api *StreamingAPI) syncSessionReplyGate(ctx context.Context, sessionID string) {
	if api == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	delivered, _ := ctx.Value(deliveredAgentMessageKey{}).(map[string]interface{})
	condJob, _ := delivered["condition_job"].(string)
	condJob = strings.TrimSpace(condJob)
	if condJob == "" || api.projectActions == nil {
		clearSessionReplyGate(sessionID)
		return
	}
	condUser, _ := delivered["condition_user_id"].(string)
	condUser = strings.TrimSpace(condUser)
	if condUser == "" {
		condUser, _ = delivered["sender_user_id"].(string)
	}
	job, err := api.projectActions.Job(ctx, condUser, condJob)
	if err != nil || job.Schedule.Condition == nil {
		clearSessionReplyGate(sessionID)
		return
	}
	w := job.Schedule.Condition.EffectiveReplyWait()
	if w == nil {
		clearSessionReplyGate(sessionID)
		return
	}
	workspace := job.WorkspacePath
	if job.WatcherSource != nil && strings.TrimSpace(job.WatcherSource.Path) != "" {
		workspace = job.WatcherSource.Path
	}
	gate := sessionReplyGate{
		SessionID:        sessionID,
		ProjectID:        job.ProjectID,
		WorkspacePath:    workspace,
		UserID:           firstNonEmptyTrimmed(job.CrewOwner, job.UserID, condUser),
		WatchID:          job.Schedule.ID,
		Source:           w.Source,
		ConnectionID:     w.ConnectionID,
		TargetID:         w.TargetID,
		ThreadID:         w.ThreadID,
		Label:            w.Label,
		Mode:             w.EffectiveReplyMode(),
		ReactionsAllowed: w.EffectiveReactionsAllowed(),
	}
	setSessionReplyGate(sessionID, gate)
	log.Printf("[SLACK_WAIT] event=gate_set session=%s project=%s watch=%s source=%s channel=%s mode=%s reactions=%t", sessionID, gate.ProjectID, gate.WatchID, gate.Source, gate.TargetID, gate.Mode, gate.ReactionsAllowed)
}

type outboundCommToolSpec struct {
	source     apicontract.ReplyWaitSource
	isReaction bool
}

// classifyOutboundCommTool matches the explicit communication outbound tools
// governed by reply_policy. Arbitrary work MCP tools return false and pass through.
func classifyOutboundCommTool(realTool, tool string) (outboundCommToolSpec, bool) {
	for _, candidate := range []string{realTool, tool} {
		if isSlackSendTool(candidate) {
			return outboundCommToolSpec{source: apicontract.ReplyWaitSourceSlack, isReaction: false}, true
		}
		_, base := slackToolBase(candidate)
		lower := strings.ToLower(strings.TrimSpace(base))
		if lower == "slack_add_reaction" {
			return outboundCommToolSpec{source: apicontract.ReplyWaitSourceSlack, isReaction: true}, true
		}
		if isGitHubIssueCommentTool(lower) {
			return outboundCommToolSpec{source: apicontract.ReplyWaitSourceGitHubIssue, isReaction: false}, true
		}
	}
	return outboundCommToolSpec{}, false
}

type replyDraftStoreDoc struct {
	Drafts []apicontract.HeldReplyDraft `json:"drafts"`
}

func replyDraftsPath(workspace string) string {
	return path.Join(workspace, "db", replyDraftsFileName)
}

func newHeldDraftID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "draft-" + hex.EncodeToString(b[:])
}

func extractOutboundDraftFields(spec outboundCommToolSpec, args map[string]any, fallback sessionReplyGate) (targetID, threadID, text string) {
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := args[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	if spec.source == apicontract.ReplyWaitSourceSlack {
		targetID = firstNonEmptyTrimmed(str("channel_id", "channel", "user_id"), fallback.TargetID)
		threadID = firstNonEmptyTrimmed(str("thread_ts", "timestamp", "ts"), fallback.ThreadID)
		if spec.isReaction {
			emoji := str("name", "reaction", "emoji")
			if emoji != "" {
				text = ":" + strings.Trim(emoji, ":") + ":"
			} else {
				text = "reaction"
			}
		} else {
			text = str("message", "text")
		}
		return targetID, threadID, text
	}
	// GitHub issue / PR comment
	owner := str("owner")
	repo := str("repo", "repository")
	if owner != "" && repo != "" && !strings.Contains(repo, "/") {
		repo = owner + "/" + repo
	}
	issueNum := 0
	for _, k := range []string{"issue_number", "number"} {
		if v, ok := args[k].(float64); ok && v > 0 {
			issueNum = int(v)
			break
		}
	}
	if repo != "" && issueNum > 0 {
		targetID = fmt.Sprintf("%s#%d", repo, issueNum)
	} else {
		targetID = firstNonEmptyTrimmed(repo, fallback.TargetID)
	}
	text = str("body", "comment", "text", "message")
	return targetID, "", text
}

func applyEditedDraftText(source apicontract.ReplyWaitSource, args map[string]any, edited string) map[string]any {
	out := make(map[string]any, len(args)+1)
	for k, v := range args {
		out[k] = v
	}
	if strings.TrimSpace(edited) == "" {
		return out
	}
	if source == apicontract.ReplyWaitSourceSlack {
		if _, hasMsg := out["message"]; hasMsg {
			out["message"] = edited
		} else if _, hasText := out["text"]; hasText {
			out["text"] = edited
		} else {
			out["message"] = edited
		}
		return out
	}
	if _, hasBody := out["body"]; hasBody {
		out["body"] = edited
	} else {
		out["body"] = edited
	}
	return out
}

// checkOutboundReplyGate intercepts outbound communication MCP calls during watcher-woken
// turns. Returns true when it wrote the HTTP response (blocked or held as a draft).
func (api *StreamingAPI) checkOutboundReplyGate(w http.ResponseWriter, r *http.Request, sessionID, server, realServer, tool, realTool string, body []byte) bool {
	if api == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	gate, active := activeSessionReplyGate(sessionID)
	if !active {
		return false
	}
	spec, isComm := classifyOutboundCommTool(realTool, tool)
	if !isComm {
		return false
	}
	// Only gate calls matching the watcher's communication source (or all comm sends in observe mode).
	if gate.Mode != conditiontrigger.ReplyModeObserve && string(spec.source) != gate.Source {
		return false
	}
	switch gate.Mode {
	case conditiontrigger.ReplyModeObserve:
		log.Printf("[SLACK_WAIT] event=send_blocked session=%s project=%s watch=%s tool=%s mode=observe reason=reply_policy_observe", sessionID, gate.ProjectID, gate.WatchID, tool)
		writeUsersJSON(w, http.StatusForbidden, map[string]any{
			"success": false,
			"blocked": true,
			"reason":  "reply_policy_observe",
			"error":   "Blocked by reply policy (Observe only): outbound sends are disabled for this watch.",
		})
		return true

	case conditiontrigger.ReplyModeDraft:
		return api.holdOutboundCallAsDraft(w, r.Context(), gate, spec, server, tool, body, "reply_policy_draft")

	case conditiontrigger.ReplyModeSafe:
		if spec.isReaction && !gate.ReactionsAllowed {
			return api.holdOutboundCallAsDraft(w, r.Context(), gate, spec, server, tool, body, "reactions_disabled")
		}
		return false

	default:
		// ReplyModeFull: allowed (still honors reactions_allowed if explicitly disabled).
		if spec.isReaction && !gate.ReactionsAllowed {
			log.Printf("[SLACK_WAIT] event=send_blocked session=%s project=%s watch=%s tool=%s mode=full reason=reactions_disabled", sessionID, gate.ProjectID, gate.WatchID, tool)
			writeUsersJSON(w, http.StatusForbidden, map[string]any{
				"success": false,
				"blocked": true,
				"reason":  "reactions_disabled",
				"error":   "Blocked by watch settings: automatic emoji reactions are disabled for this watch.",
			})
			return true
		}
		return false
	}
}

// guardMCPExecuteReplyGate enforces checkOutboundReplyGate on POST /api/mcp/execute
// so direct executor calls cannot bypass the watcher reply_policy gate (#7582).
func (api *StreamingAPI) guardMCPExecuteReplyGate(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Body == nil {
			next(w, r)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
		if err != nil {
			http.Error(w, `{"success":false,"error":"cannot read request"}`, http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var execReq executor.MCPExecuteRequest
		if json.Unmarshal(body, &execReq) == nil {
			sid := firstNonEmptyTrimmed(execReq.SessionID, r.Header.Get("X-Session-ID"))
			if sid != "" {
				if _, isComm := classifyOutboundCommTool(execReq.Tool, execReq.Tool); isComm {
					argsBody, _ := json.Marshal(execReq.Args)
					if api.checkOutboundReplyGate(w, r, sid, execReq.Server, execReq.Server, execReq.Tool, execReq.Tool, argsBody) {
						return
					}
				}
			}
		}
		next(w, r)
	}
}

// checkMCPCallToolReplyGate enforces checkOutboundReplyGate inside the native
// call_mcp_tool bridge before HandleMCPExecute runs (#7582).
func (api *StreamingAPI) checkMCPCallToolReplyGate(ctx context.Context, sessionID, server, realServer, tool, realTool string, args map[string]interface{}) (result string, handled bool, err error) {
	if _, isComm := classifyOutboundCommTool(realTool, tool); !isComm {
		return "", false, nil
	}
	argsBody, _ := json.Marshal(args)
	req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, "/api/mcp/execute", bytes.NewReader(argsBody))
	if reqErr != nil {
		return "", false, nil
	}
	rec := newBufferedMCPResponseWriter()
	if !api.checkOutboundReplyGate(rec, req, sessionID, server, realServer, tool, realTool, argsBody) {
		return "", false, nil
	}
	var payload struct {
		HeldAsDraft bool   `json:"held_as_draft"`
		Message     string `json:"message"`
		Error       string `json:"error"`
	}
	_ = json.Unmarshal(rec.body.Bytes(), &payload)
	if payload.HeldAsDraft {
		return firstNonEmptyTrimmed(payload.Message, "Held as a Draft for the person to approve. Do not retry sending."), true, nil
	}
	return "", true, fmt.Errorf("MCP call failed: %s", firstNonEmptyTrimmed(payload.Error, "Blocked by reply policy."))
}

func (api *StreamingAPI) holdOutboundCallAsDraft(w http.ResponseWriter, ctx context.Context, gate sessionReplyGate, spec outboundCommToolSpec, server, tool string, body []byte, reason string) bool {
	args := map[string]any{}
	if len(body) > 0 {
		_ = json.Unmarshal(body, &args)
	}
	targetID, threadID, text := extractOutboundDraftFields(spec, args, gate)
	existingLabel := ""
	if gate.TargetID == "" || targetID == "" || gate.TargetID == targetID {
		existingLabel = gate.Label
	}
	label := firstNonEmptyTrimmed(existingLabel, targetID)
	if spec.source == apicontract.ReplyWaitSourceSlack {
		label = api.resolveSlackDraftLabel(ctx, gate.UserID, gate.SessionID, firstNonEmptyTrimmed(gate.ConnectionID, server), targetID, existingLabel)
	}
	draft := apicontract.HeldReplyDraft{
		ID:           newHeldDraftID(),
		ProjectID:    gate.ProjectID,
		SessionID:    gate.SessionID,
		WatchID:      gate.WatchID,
		Source:       spec.source,
		ConnectionID: gate.ConnectionID,
		Server:       server,
		Tool:         tool,
		TargetID:     targetID,
		ThreadID:     threadID,
		Label:        label,
		Text:         text,
		Arguments:    args,
		Reason:       reason,
		Status:       apicontract.HeldReplyDraftStatusPending,
		CreatedAt:    time.Now().Unix(),
	}
	saved, err := api.saveHeldReplyDraft(ctx, gate.UserID, gate.WorkspacePath, draft)
	if err != nil {
		log.Printf("[SLACK_WAIT] event=draft_hold_failed session=%s project=%s watch=%s tool=%s reason=%q", gate.SessionID, gate.ProjectID, gate.WatchID, tool, err.Error())
		writeUsersJSON(w, http.StatusForbidden, map[string]any{
			"success": false,
			"blocked": true,
			"reason":  reason,
			"error":   "Blocked by reply policy (Draft mode): could not save held draft.",
		})
		return true
	}
	log.Printf("[SLACK_WAIT] event=draft_held draft=%s session=%s project=%s watch=%s channel=%s tool=%s reason=%s task=%s", saved.ID, gate.SessionID, gate.ProjectID, gate.WatchID, saved.TargetID, tool, reason, saved.TaskID)
	writeUsersJSON(w, http.StatusOK, map[string]any{
		"success":       false,
		"held_as_draft": true,
		"draft_id":      saved.ID,
		"task_id":       saved.TaskID,
		"message":       fmt.Sprintf("Held as a Draft (%s) for the person to approve (Send / Edit / Skip) for %s. Do not retry sending.", saved.ID, saved.Label),
	})
	return true
}

func (api *StreamingAPI) saveHeldReplyDraft(ctx context.Context, userID, workspace string, draft apicontract.HeldReplyDraft) (apicontract.HeldReplyDraft, error) {
	if api == nil || api.projectActions == nil || strings.TrimSpace(workspace) == "" {
		return draft, errors.New("project workspace unavailable")
	}
	saveCtx := internalBotRequestContext(ctx, userID)

	// Mirror to Autopilot project-tasks.json when the project has an active Autopilot list (mode != off).
	if taskID := api.mirrorHeldDraftToAutopilot(saveCtx, userID, workspace, draft); taskID != "" {
		draft.TaskID = taskID
	}

	replyDraftsMu.Lock()
	defer replyDraftsMu.Unlock()
	doc, err := api.readReplyDraftsLocked(saveCtx, workspace)
	if err != nil {
		return draft, err
	}
	doc.Drafts = append(doc.Drafts, draft)
	if len(doc.Drafts) > replyDraftsMaxKept {
		doc.Drafts = trimReplyDrafts(doc.Drafts)
	}
	if err := api.writeReplyDraftsLocked(saveCtx, workspace, draft.ProjectID, doc, draft.SessionID); err != nil {
		return draft, err
	}
	if userID != "" && draft.SessionID != "" {
		livefeed.Default.PublishSoundAlert(userID, draft.SessionID, draft.ProjectID, "needs_you")
	}
	return draft, nil
}

func trimReplyDrafts(drafts []apicontract.HeldReplyDraft) []apicontract.HeldReplyDraft {
	var pending, finished []apicontract.HeldReplyDraft
	for _, d := range drafts {
		if d.Status == apicontract.HeldReplyDraftStatusPending || d.Status == apicontract.HeldReplyDraftStatusSending {
			pending = append(pending, d)
		} else {
			finished = append(finished, d)
		}
	}
	keepFinished := replyDraftsMaxKept - len(pending)
	if keepFinished < 0 {
		keepFinished = 0
	}
	if len(finished) > keepFinished {
		finished = finished[len(finished)-keepFinished:]
	}
	return append(finished, pending...)
}

func (api *StreamingAPI) readReplyDraftsLocked(ctx context.Context, workspace string) (replyDraftStoreDoc, error) {
	var doc replyDraftStoreDoc
	raw, found, err := api.projectActions.readFile(ctx, replyDraftsPath(workspace))
	if err != nil {
		return doc, err
	}
	if found && strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			return doc, err
		}
	}
	if doc.Drafts == nil {
		doc.Drafts = []apicontract.HeldReplyDraft{}
	}
	return doc, nil
}

func (api *StreamingAPI) writeReplyDraftsLocked(ctx context.Context, workspace, projectID string, doc replyDraftStoreDoc, touchedSessions ...string) error {
	b, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if err := api.projectActions.writeFile(ctx, replyDraftsPath(workspace), string(b)); err != nil {
		return err
	}
	syncPendingReplyDraftsFromDoc(doc, touchedSessions...)
	if pid := strings.TrimSpace(projectID); pid != "" {
		livefeed.Default.PublishProject(livefeed.NeedsYou, pid)
		livefeed.Default.Publish(livefeed.Sessions, "")
		publishCrewPanelChanged(pid)
	}
	return nil
}

// mirrorHeldDraftToAutopilot adds a Needs-you item to db/project-tasks.json when the
// project has an active Autopilot list (mode != off), so held drafts appear in the
// Autopilot Needs-you column and notifications with structured draft_target (#6961).
func (api *StreamingAPI) mirrorHeldDraftToAutopilot(ctx context.Context, userID, workspace string, draft apicontract.HeldReplyDraft) string {
	if api == nil || api.projectActions == nil || strings.TrimSpace(workspace) == "" || strings.TrimSpace(draft.ProjectID) == "" {
		return ""
	}
	c := api.projectActions.conditionService()
	base := productScheduleJob{
		UserID:        userID,
		CrewOwner:     userID,
		ProjectID:     draft.ProjectID,
		WorkspacePath: workspace,
	}
	projectTasksLock.Lock()
	defer projectTasksLock.Unlock()
	list, err := c.readProjectTasks(ctx, base)
	if err != nil {
		return ""
	}
	// Only mirror into Autopilot when the project actually uses a task list and mode != off.
	if list.mode() == "off" || (len(list.Tasks) == 0 && list.Lead == "" && len(list.Steps) == 0) {
		return ""
	}
	now := time.Now().Unix()
	list.Next++
	taskID := fmt.Sprintf("t%d", list.Next)
	title := fmt.Sprintf("Send reply to %s", firstNonEmptyTrimmed(draft.Label, draft.TargetID, string(draft.Source)))
	draftText := draft.Text
	if runes := []rune(draftText); len(runes) > 2000 {
		draftText = string(runes[:2000])
	}
	t := projectTask{
		ID:      taskID,
		Title:   title,
		Step:    list.steps()[0],
		Waiting: "Send this reply?",
		Choices: []string{"Send", "Edit", "Don't send"},
		Draft:   draftText,
		DraftTarget: &apicontract.ProjectTaskDraftTarget{
			DraftID:    draft.ID,
			Source:     string(draft.Source),
			Connection: draft.ConnectionID,
			Tool:       draft.Tool,
			TargetID:   draft.TargetID,
			ThreadID:   draft.ThreadID,
			Label:      draft.Label,
		},
		Sources: []projectTaskRef{{
			Kind:  string(draft.Source),
			Title: firstNonEmptyTrimmed(draft.Label, draft.TargetID),
			At:    now,
		}},
		Created: now,
		Updated: now,
	}
	list.Tasks = append(list.Tasks, t)
	if err := c.writeProjectTasks(ctx, base, list); err != nil {
		return ""
	}
	view := projectTaskView(list, t, conditionFeedTaskIndex(ctx, userID))
	notifyUrgentProjectTask(base, draft.ProjectID, view)
	return taskID
}

// settleMirroredAutopilotDraft updates the linked Autopilot task after approve_draft or dismiss_draft.
func (api *StreamingAPI) settleMirroredAutopilotDraft(ctx context.Context, userID, projectID, workspace, taskID, draftID string, sent bool, label string) {
	if api == nil || api.projectActions == nil || strings.TrimSpace(taskID) == "" || strings.TrimSpace(workspace) == "" {
		return
	}
	c := api.projectActions.conditionService()
	base := productScheduleJob{UserID: userID, CrewOwner: userID, ProjectID: projectID, WorkspacePath: workspace}
	projectTasksLock.Lock()
	defer projectTasksLock.Unlock()
	list, err := c.readProjectTasks(ctx, base)
	if err != nil {
		return
	}
	now := time.Now().Unix()
	changed := false
	for i := range list.Tasks {
		t := &list.Tasks[i]
		if t.ID != taskID && (t.DraftTarget == nil || t.DraftTarget.DraftID != draftID) {
			continue
		}
		t.Waiting, t.Choices, t.Draft, t.DraftTarget = "", nil, "", nil
		steps := list.steps()
		t.Step = steps[len(steps)-1]
		if !sent {
			t.Dismissed = true
		}
		actText := fmt.Sprintf("Sent approved reply to %s", firstNonEmptyTrimmed(label, "Slack"))
		if !sent {
			actText = fmt.Sprintf("Skipped draft reply for %s", firstNonEmptyTrimmed(label, "Slack"))
		}
		t.Activity = append(t.Activity, projectTaskEvent{Kind: "slack", Text: actText, At: now})
		t.Updated = now
		changed = true
		break
	}
	if changed {
		_ = c.writeProjectTasks(ctx, base, list)
	}
}

// dismissHeldDraftByID marks a pending held reply draft as dismissed when its
// mirrored Autopilot task is dismissed or closed via task_update, so no stale
// Send card lingers in chat (#6961). Callers must NOT hold projectTasksLock.
func (api *StreamingAPI) dismissHeldDraftByID(ctx context.Context, userID, projectID, workspace, draftID, reason string) {
	if api == nil || api.projectActions == nil || strings.TrimSpace(workspace) == "" || strings.TrimSpace(draftID) == "" {
		return
	}
	storeCtx := internalBotRequestContext(ctx, userID)
	replyDraftsMu.Lock()
	doc, err := api.readReplyDraftsLocked(storeCtx, workspace)
	if err != nil {
		replyDraftsMu.Unlock()
		return
	}
	changed := false
	targetID := ""
	sessionID := ""
	for i := range doc.Drafts {
		if doc.Drafts[i].ID == draftID && doc.Drafts[i].Status == apicontract.HeldReplyDraftStatusPending {
			doc.Drafts[i].Status = apicontract.HeldReplyDraftStatusDismissed
			targetID = doc.Drafts[i].TargetID
			sessionID = doc.Drafts[i].SessionID
			changed = true
			break
		}
	}
	if changed {
		_ = api.writeReplyDraftsLocked(storeCtx, workspace, projectID, doc, sessionID)
	}
	replyDraftsMu.Unlock()
	if changed {
		log.Printf("[SLACK_WAIT] event=draft_dismissed draft=%s project=%s channel=%s reason=%s", draftID, projectID, targetID, firstNonEmptyTrimmed(reason, "task_dismissed"))
	}
}

// replyDraftsAction serves list_drafts, create_draft, approve_draft, and dismiss_draft
// on /api/condition-triggers and the automations tool (#6961).
func (c *conditionService) replyDraftsAction(ctx context.Context, actor, profile, project, action string, args map[string]interface{}) (interface{}, error) {
	if profile != crewProfileID {
		return nil, errors.New("reply drafts are only available in a project")
	}
	owner := actor
	if projectOwner, err := c.s.projectBuilderOwner(ctx, actor, profile, project); err == nil {
		owner = projectOwner
	}
	base, err := c.source(ctx, owner, profile, project)
	if err != nil {
		return nil, err
	}
	workspace := base.WorkspacePath
	if base.WatcherSource != nil && strings.TrimSpace(base.WatcherSource.Path) != "" {
		workspace = base.WatcherSource.Path
	}
	if strings.TrimSpace(workspace) == "" {
		return nil, errors.New("project folder is unavailable")
	}
	return c.replyDraftsActionOnWorkspace(ctx, actor, owner, base.ProjectID, workspace, action, args)
}

func (c *conditionService) replyDraftsActionOnWorkspace(ctx context.Context, actor, owner, projectID, workspace, action string, args map[string]interface{}) (interface{}, error) {
	storeCtx := internalBotRequestContext(ctx, owner)
	base := productScheduleJob{ProjectID: projectID, WorkspacePath: workspace}

	switch action {
	case "list_drafts":
		sessionFilter := strings.TrimSpace(stringArg(args, "session_id"))
		statusFilter := strings.TrimSpace(stringArg(args, "status"))
		replyDraftsMu.Lock()
		doc, err := c.s.api.readReplyDraftsLocked(storeCtx, workspace)
		replyDraftsMu.Unlock()
		if err != nil {
			return nil, err
		}
		out := make([]apicontract.HeldReplyDraft, 0, len(doc.Drafts))
		for i := len(doc.Drafts) - 1; i >= 0; i-- {
			if doc.Drafts[i].Status == apicontract.HeldReplyDraftStatusPending && doc.Drafts[i].Source == apicontract.ReplyWaitSourceSlack && (doc.Drafts[i].Label == "" || isRawSlackID(doc.Drafts[i].Label) || isGenericSlackLabel(doc.Drafts[i].Label)) {
				if resolved := c.s.api.resolveSlackDraftLabel(storeCtx, owner, doc.Drafts[i].SessionID, firstNonEmptyTrimmed(doc.Drafts[i].ConnectionID, doc.Drafts[i].Server), doc.Drafts[i].TargetID, doc.Drafts[i].Label); resolved != "" {
					doc.Drafts[i].Label = resolved
				}
			}
			d := doc.Drafts[i]
			if sessionFilter != "" && d.SessionID != sessionFilter {
				continue
			}
			if statusFilter != "" && string(d.Status) != statusFilter {
				continue
			}
			out = append(out, d)
		}
		syncPendingReplyDraftsFromDoc(doc)
		return apicontract.HeldReplyDraftListResponse{Drafts: out}, nil

	case "create_draft":
		if actor != owner {
			return nil, fmt.Errorf("Ask %s to create reply drafts with their own account.", crewPersonShortName(owner))
		}
		text := strings.TrimSpace(stringArg(args, "reply_text"))
		if text == "" {
			text = strings.TrimSpace(stringArg(args, "text"))
		}
		if text == "" || len([]rune(text)) > 4000 {
			return nil, errors.New("reply_text is required (1-4000 characters)")
		}
		sessionID := firstNonEmptyTrimmed(stringArg(args, "session_id"), chatSessionIDFromContext(ctx))
		gate, hasGate := activeSessionReplyGate(sessionID)
		targetID := firstNonEmptyTrimmed(stringArg(args, "reply_channel"), stringArg(args, "target_id"), gate.TargetID)
		if targetID == "" {
			return nil, errors.New("reply_channel is required")
		}
		threadID := firstNonEmptyTrimmed(stringArg(args, "reply_thread"), stringArg(args, "thread_id"), gate.ThreadID)
		reason := firstNonEmptyTrimmed(stringArg(args, "reply_reason"), stringArg(args, "reason"), "agent_requested_review")
		source := apicontract.ReplyWaitSourceSlack
		server := gate.ConnectionID
		tool := "slack_send_message"
		callArgs := map[string]any{"channel_id": targetID, "message": text}
		if threadID != "" {
			callArgs["thread_ts"] = threadID
		}
		if hasGate && gate.Source == conditiontrigger.ReplySourceGitHubIssue {
			source = apicontract.ReplyWaitSourceGitHubIssue
			tool = "add_issue_comment"
			callArgs = map[string]any{"body": text}
		} else if server == "" && c.s != nil && c.s.api != nil {
			if srv, _, _, _, err := c.s.api.projectPersonalSlackConnection(storeCtx, owner, workspace); err == nil {
				server = srv
			}
		}
		if server == "" {
			return nil, errors.New("no Slack connection found for this project")
		}
		existingLabel := ""
		if gate.TargetID == "" || targetID == "" || gate.TargetID == targetID {
			existingLabel = gate.Label
		}
		label := firstNonEmptyTrimmed(existingLabel, targetID)
		if source == apicontract.ReplyWaitSourceSlack {
			label = c.s.api.resolveSlackDraftLabel(storeCtx, owner, sessionID, server, targetID, existingLabel)
		}
		draft := apicontract.HeldReplyDraft{
			ID:           newHeldDraftID(),
			ProjectID:    base.ProjectID,
			SessionID:    sessionID,
			WatchID:      gate.WatchID,
			Source:       source,
			ConnectionID: server,
			Server:       server,
			Tool:         tool,
			TargetID:     targetID,
			ThreadID:     threadID,
			Label:        label,
			Text:         text,
			Arguments:    callArgs,
			Reason:       reason,
			Status:       apicontract.HeldReplyDraftStatusPending,
			CreatedAt:    time.Now().Unix(),
		}
		saved, err := c.s.api.saveHeldReplyDraft(ctx, owner, workspace, draft)
		if err != nil {
			return nil, err
		}
		log.Printf("[SLACK_WAIT] event=draft_held draft=%s session=%s project=%s channel=%s tool=%s reason=%s explicit=true", saved.ID, sessionID, base.ProjectID, saved.TargetID, saved.Tool, reason)
		return saved, nil

	case "approve_draft":
		if !isReplyDraftDirectHTTP(ctx) {
			log.Printf("[SLACK_WAIT] event=draft_approve_refused project=%s actor=%s reason=not_direct_http", base.ProjectID, actor)
			return nil, errors.New("only the person can approve a held draft from the app")
		}
		if actor != owner {
			return nil, fmt.Errorf("Ask %s to approve this reply.", crewPersonShortName(owner))
		}
		draftID := strings.TrimSpace(stringArg(args, "draft_id"))
		if draftID == "" {
			draftID = strings.TrimSpace(stringArg(args, "id"))
		}
		if draftID == "" {
			return nil, errors.New("draft_id is required")
		}
		editedText := strings.TrimSpace(stringArg(args, "text"))
		if len([]rune(editedText)) > 4000 {
			return nil, errors.New("reply text can be at most 4000 characters")
		}

		// Atomically claim the pending draft under lock to prevent double sends.
		var claimed apicontract.HeldReplyDraft
		replyDraftsMu.Lock()
		doc, err := c.s.api.readReplyDraftsLocked(storeCtx, workspace)
		if err != nil {
			replyDraftsMu.Unlock()
			return nil, err
		}
		idx := -1
		for i := range doc.Drafts {
			if doc.Drafts[i].ID == draftID {
				idx = i
				break
			}
		}
		if idx < 0 {
			replyDraftsMu.Unlock()
			return nil, errors.New("held draft not found")
		}
		if doc.Drafts[idx].Status != apicontract.HeldReplyDraftStatusPending {
			current := doc.Drafts[idx]
			replyDraftsMu.Unlock()
			if current.Status == apicontract.HeldReplyDraftStatusSent {
				return current, nil
			}
			return nil, fmt.Errorf("this draft is already %s", current.Status)
		}
		if editedText != "" {
			doc.Drafts[idx].Text = editedText
			doc.Drafts[idx].Arguments = applyEditedDraftText(doc.Drafts[idx].Source, doc.Drafts[idx].Arguments, editedText)
		}
		doc.Drafts[idx].Status = apicontract.HeldReplyDraftStatusSending
		claimed = doc.Drafts[idx]
		if err := c.s.api.writeReplyDraftsLocked(storeCtx, workspace, base.ProjectID, doc); err != nil {
			replyDraftsMu.Unlock()
			return nil, err
		}
		replyDraftsMu.Unlock()

		// Execute the exact held MCP call directly (outside any watcher gate!).
		if c.s.api.executeApprovedMCPCall == nil {
			return nil, errors.New("MCP execution is unavailable right now")
		}
		respBody, statusCode, execErr := c.s.api.executeApprovedMCPCall(storeCtx, claimed.SessionID, claimed.Server, claimed.Tool, claimed.Arguments)
		sendFailed := execErr != nil || statusCode >= 400
		errMsg := ""
		if execErr != nil {
			errMsg = execErr.Error()
		} else if statusCode >= 400 {
			errMsg = strings.TrimSpace(string(respBody))
			if errMsg == "" {
				errMsg = fmt.Sprintf("send failed with HTTP %d", statusCode)
			}
		} else {
			var parsed struct {
				Success *bool  `json:"success"`
				Error   string `json:"error"`
				Result  string `json:"result"`
			}
			if json.Unmarshal(respBody, &parsed) == nil && parsed.Success != nil && !*parsed.Success {
				sendFailed = true
				errMsg = firstNonEmptyTrimmed(parsed.Error, "send failed")
			} else if claimed.Source == apicontract.ReplyWaitSourceSlack && isSlackSendTool(claimed.Tool) {
				if _, _, sentTS, _, _, ok := slackSendTarget(claimed.Arguments, parsed.Result); ok {
					noteSlackChatSent(sentTS, time.Now())
				}
			}
		}

		replyDraftsMu.Lock()
		doc, readErr := c.s.api.readReplyDraftsLocked(storeCtx, workspace)
		if readErr == nil {
			for i := range doc.Drafts {
				if doc.Drafts[i].ID == draftID {
					if sendFailed {
						doc.Drafts[i].Status = apicontract.HeldReplyDraftStatusPending
						doc.Drafts[i].Error = githubWatchText(errMsg, 240)
					} else {
						doc.Drafts[i].Status = apicontract.HeldReplyDraftStatusSent
						doc.Drafts[i].Error = ""
						doc.Drafts[i].SentAt = time.Now().Unix()
					}
					claimed = doc.Drafts[i]
					break
				}
			}
			_ = c.s.api.writeReplyDraftsLocked(storeCtx, workspace, base.ProjectID, doc)
		}
		replyDraftsMu.Unlock()

		if sendFailed {
			log.Printf("[SLACK_WAIT] event=draft_approve_failed draft=%s project=%s channel=%s tool=%s reason=%q", draftID, base.ProjectID, claimed.TargetID, claimed.Tool, errMsg)
			return nil, errors.New(errMsg)
		}
		c.s.api.settleMirroredAutopilotDraft(storeCtx, owner, base.ProjectID, workspace, claimed.TaskID, claimed.ID, true, claimed.Label)
		log.Printf("[SLACK_WAIT] event=draft_approved draft=%s project=%s session=%s channel=%s tool=%s", draftID, base.ProjectID, claimed.SessionID, claimed.TargetID, claimed.Tool)
		return claimed, nil

	case "dismiss_draft":
		if !isReplyDraftDirectHTTP(ctx) {
			return nil, errors.New("only the person can dismiss a held draft from the app")
		}
		if actor != owner {
			return nil, fmt.Errorf("Ask %s to dismiss this reply.", crewPersonShortName(owner))
		}
		draftID := strings.TrimSpace(stringArg(args, "draft_id"))
		if draftID == "" {
			draftID = strings.TrimSpace(stringArg(args, "id"))
		}
		if draftID == "" {
			return nil, errors.New("draft_id is required")
		}
		var dismissed apicontract.HeldReplyDraft
		replyDraftsMu.Lock()
		doc, err := c.s.api.readReplyDraftsLocked(storeCtx, workspace)
		if err != nil {
			replyDraftsMu.Unlock()
			return nil, err
		}
		found := false
		for i := range doc.Drafts {
			if doc.Drafts[i].ID == draftID {
				doc.Drafts[i].Status = apicontract.HeldReplyDraftStatusDismissed
				dismissed = doc.Drafts[i]
				found = true
				break
			}
		}
		if !found {
			replyDraftsMu.Unlock()
			return nil, errors.New("held draft not found")
		}
		err = c.s.api.writeReplyDraftsLocked(storeCtx, workspace, base.ProjectID, doc)
		replyDraftsMu.Unlock()
		if err != nil {
			return nil, err
		}
		c.s.api.settleMirroredAutopilotDraft(storeCtx, owner, base.ProjectID, workspace, dismissed.TaskID, dismissed.ID, false, dismissed.Label)
		log.Printf("[SLACK_WAIT] event=draft_dismissed draft=%s project=%s channel=%s", draftID, base.ProjectID, dismissed.TargetID)
		return dismissed, nil
	}
	return nil, errors.New("unknown draft action")
}

// bufferedMCPResponseWriter captures an internal MCP tool invocation without net/http/httptest.
type bufferedMCPResponseWriter struct {
	header http.Header
	body   bytes.Buffer
	code   int
}

func newBufferedMCPResponseWriter() *bufferedMCPResponseWriter {
	return &bufferedMCPResponseWriter{header: make(http.Header), code: http.StatusOK}
}

func (b *bufferedMCPResponseWriter) Header() http.Header         { return b.header }
func (b *bufferedMCPResponseWriter) WriteHeader(statusCode int)  { b.code = statusCode }
func (b *bufferedMCPResponseWriter) Write(p []byte) (int, error) { return b.body.Write(p) }
