package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
)

// GET /api/live — the header and right-pane live stream. One connection per
// browser tab carries coalesced "X changed" notices (never data); the client
// refetches through the normal read endpoints. Chat conversations keep their
// own per-session streams. See docs/design/live_update_feed.md.

var (
	liveFeedFlushInterval     = 250 * time.Millisecond
	liveFeedHeartbeatInterval = 15 * time.Second // Cloudflare drops idle streams at 100s
	liveFeedWriteTimeout      = 10 * time.Second // Bound blocked writes on dead TCP sockets
)

func (api *StreamingAPI) liveFeedShutdownChan() <-chan struct{} {
	if api == nil {
		return nil
	}
	api.liveFeedShutdownMu.Lock()
	defer api.liveFeedShutdownMu.Unlock()
	if api.liveFeedShutdownCh == nil {
		api.liveFeedShutdownCh = make(chan struct{})
	}
	return api.liveFeedShutdownCh
}

func (api *StreamingAPI) closeLiveFeedStreamsForShutdown() {
	if api == nil {
		return
	}
	api.liveFeedShutdownMu.Lock()
	defer api.liveFeedShutdownMu.Unlock()
	if api.liveFeedShutdownClosed {
		return
	}
	if api.liveFeedShutdownCh == nil {
		api.liveFeedShutdownCh = make(chan struct{})
	}
	close(api.liveFeedShutdownCh)
	api.liveFeedShutdownClosed = true
}

func liveFeedWriteErrorReason(err error) string {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return "write_timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "write_timeout"
	}
	return "write_error"
}

func (api *StreamingAPI) handleLiveFeed(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming not supported", http.StatusInternalServerError)
		return
	}
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		log.Printf("[LIVE_FEED] could not disable write deadline: %v", err)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ctx := r.Context()
	claims := GetUserFromContext(ctx)
	access := newLiveFeedAccess(claims)
	shutdownCh := api.liveFeedShutdownChan()

	startedAt := time.Now()
	closeReason := "client_gone"
	sentNotices := 0
	resyncsSent := 0
	userID := "-"
	if claims != nil && claims.UserID != "" {
		userID = claims.UserID
	}
	defer func() {
		log.Printf("[LIVE_FEED] close user=%s reason=%s duration=%s sent=%d resyncs=%d",
			userID, closeReason, time.Since(startedAt).Round(time.Millisecond), sentNotices, resyncsSent)
	}()

	sub := livefeed.Default.Subscribe()
	defer livefeed.Default.Unsubscribe(sub)
	where := ""
	if claims != nil {
		// The Team's "active now" dot (crew_team_active.go).
		where = clientWhere(r.UserAgent())
		noteWebOpen(claims.UserID, where, 1)
		defer noteWebOpen(claims.UserID, where, -1)
	}

	writeFrame := func(fn func() error) error {
		if liveFeedWriteTimeout > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(liveFeedWriteTimeout))
		}
		err := fn()
		if err != nil {
			closeReason = liveFeedWriteErrorReason(err)
			return err
		}
		flusher.Flush()
		if liveFeedWriteTimeout > 0 {
			_ = rc.SetWriteDeadline(time.Time{})
		}
		return nil
	}

	// Subscribe before telling the client to resync, so nothing published
	// between its refetch and our first flush is lost.
	if err := writeFrame(func() error { return writeSSEEvent(w, "resync", -1, struct{}{}) }); err != nil {
		return
	}
	resyncsSent++

	flush := time.NewTicker(liveFeedFlushInterval)
	defer flush.Stop()
	heartbeat := time.NewTicker(liveFeedHeartbeatInterval)
	defer heartbeat.Stop()
	pending := false

	for {
		select {
		case <-ctx.Done():
			return
		case <-shutdownCh:
			closeReason = "server_shutdown"
			return
		case <-sub.Wake:
			pending = true
		case <-flush.C:
			if !pending {
				continue
			}
			pending = false
			notices, resync := sub.Drain()
			if resync {
				if err := writeFrame(func() error { return writeSSEEvent(w, "resync", -1, struct{}{}) }); err != nil {
					return
				}
				resyncsSent++
				continue
			}
			var allowed []livefeed.Notice
			for _, n := range notices {
				if !liveFeedNoticeForUser(n, claims) {
					continue
				}
				if !api.crewPanelNoticeAllowed(ctx, claims, n) {
					continue
				}
				if n.Workflow != "" && !access.visible(ctx, n.Workflow, n.Kind) {
					continue
				}
				allowed = append(allowed, n)
			}
			if len(allowed) == 0 {
				continue
			}
			if err := writeFrame(func() error {
				for _, n := range allowed {
					if err := writeSSEEvent(w, "change", -1, n); err != nil {
						return err
					}
					sentNotices++
				}
				return nil
			}); err != nil {
				return
			}
		case <-heartbeat.C:
			if err := writeFrame(func() error {
				_, err := fmt.Fprintf(w, ": heartbeat\n\n")
				return err
			}); err != nil {
				return
			}
			if claims != nil {
				noteWebOpen(claims.UserID, where, 0)
			}
		}
	}
}

// liveFeedNoticeForUser drops notices addressed to another user (ui_control
// names a chat session, which only its owner may learn about).
func liveFeedNoticeForUser(n livefeed.Notice, claims *UserClaims) bool {
	if n.User == "" {
		return true
	}
	return claims != nil && claims.UserID == n.User
}

// publishUIControlWake wakes the owner's tabs for a session after a UI action
// is queued, so a tab whose chat stream dropped still syncs at once. Wake-up
// only: the notice carries the session id, never the action.
func (api *StreamingAPI) publishUIControlWake(session string) {
	if active, ok := api.getActiveSession(session); ok && active.UserID != "" {
		livefeed.Default.PublishToUser(livefeed.UIControl, active.UserID, session)
	}
}

// liveFeedAccess caches per-connection workflow visibility. The cache is
// dropped whenever a manifest changes (access blocks live in workflow.json).
type liveFeedAccess struct {
	claims *UserClaims
	mu     sync.Mutex
	gen    uint64
	seen   map[string]bool
}

func newLiveFeedAccess(claims *UserClaims) *liveFeedAccess {
	return &liveFeedAccess{claims: claims, seen: map[string]bool{}}
}

func (a *liveFeedAccess) visible(ctx context.Context, workflow string, kind livefeed.Kind) bool {
	workflow = strings.Trim(strings.TrimSpace(workflow), "/")
	callerID := ""
	if a.claims != nil {
		callerID = a.claims.UserID
	}
	// Never cache Crew visibility on a long-lived stream: sharing/co-owner
	// revocation does not bump manifestMutationGeneration (PLAT-442).
	if strings.HasPrefix(workflow, "Crew/") {
		ref, isCrew := resolveCrewPath(ctx, callerID, workflow)
		if isCrew && kind == livefeed.Report {
			// Someone with only the dashboard hears that its pages changed, nothing else about the project (#7153).
			return crewPageAccess(a.claims, ref)
		}
		return isCrew && crewAccessFor(a.claims, ref) != crewAccessNone
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if gen := manifestMutationGeneration.Load(); gen != a.gen {
		a.gen = gen
		a.seen = map[string]bool{}
	}
	if ok, cached := a.seen[workflow]; cached {
		return ok
	}
	if ref, isCrew := resolveCrewPath(ctx, callerID, workflow); isCrew {
		return crewAccessFor(a.claims, ref) != crewAccessNone
	}
	level, _ := workflowAccessForWorkspacePath(ctx, a.claims, workflow)
	ok := level != WorkflowAccessNone
	a.seen[workflow] = ok
	return ok
}

// publishWorkflowSettled tells open streams that a workflow RUN (a workflow
// execution or a scheduled session) reached a terminal state: its dashboard data, pending inputs and
// notifications may have changed (agents often write db.sqlite directly,
// where the server cannot see individual writes).
func publishWorkflowSettled(workspacePath string) {
	workspacePath = normalizeLiveFeedWorkflow(workspacePath)
	if workspacePath == "" {
		return
	}
	livefeed.Publish(livefeed.Report, workspacePath)
	livefeed.Publish(livefeed.Plan, workspacePath)
	livefeed.Publish(livefeed.HumanInputs, workspacePath)
	livefeed.Publish(livefeed.Notifications, workspacePath)
}

func normalizeLiveFeedWorkflow(p string) string { return livefeed.WorkflowRoot(p) }

func liveFeedTerminalStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "error", "failed", "stopped", "cancelled", "canceled": //nolint:misspell // both spellings occur
		return true
	}
	return false
}

// publishSessionsChanged tells the header activity monitor to refetch. Call it
// on session/execution status transitions only, never per event.
func publishSessionsChanged() { livefeed.Publish(livefeed.Sessions, "") }

// Resolve from the server's active session and registered Crew folder. Unknown
// or non-Crew sessions keep the broad notice; no client guesses ownership.
// Call only after releasing activeSessionsMux.
func (api *StreamingAPI) publishSessionChanged(sessionID string) {
	api.activeSessionsMux.RLock()
	workspace := ""
	if session := api.activeSessions[sessionID]; session != nil {
		workspace = session.WorkspacePath
	}
	api.activeSessionsMux.RUnlock()
	parts := strings.Split(strings.Trim(workspace, "/"), "/")
	if len(parts) > 1 && parts[0] == "Crew" {
		if record, ok := defaultProjectOwners().Lookup("work", parts[1]); ok && record.ProjectID != "" {
			livefeed.Default.PublishProject(livefeed.Sessions, record.ProjectID)
			return
		}
	}
	publishSessionsChanged()
}

func publishHumanInputsChanged(workspacePath string) {
	if wf := normalizeLiveFeedWorkflow(workspacePath); wf != "" {
		livefeed.Publish(livefeed.HumanInputs, wf)
	}
}

func publishReportChanged(workspacePath string) {
	if wf := normalizeLiveFeedWorkflow(workspacePath); wf != "" {
		livefeed.Publish(livefeed.Report, wf)
	}
}

func publishPlanChanged(filePath string) {
	livefeed.PublishPlanPath(filePath)
	livefeed.PublishDashboardDeclaration(filePath)
}

// liveFeedReportPath reports whether a workspace file feeds a workflow's
// Report dashboard (its HTML/assets or the workflow database).
func liveFeedReportPath(p string) bool {
	clean := strings.Trim(strings.TrimSpace(p), "/")
	return strings.Contains(clean, "/db/reports/") || strings.HasSuffix(clean, "/db/db.sqlite")
}

// watchScheduleSummaryForLiveFeed publishes `schedules` only when the header's
// schedule summary actually changes. Summary reads reconcile run state, so
// publishing straight from noteScheduleSummaryChange could turn a refetch
// into another notice; comparing values cannot loop. Idle without streams.
func (api *StreamingAPI) watchScheduleSummaryForLiveFeed() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var (
		lastGen   uint64
		last      WorkflowScheduleSummary
		published bool
	)
	for range ticker.C {
		if api.scheduler == nil || livefeed.Default.Subscribers() == 0 {
			continue
		}
		gen := scheduleSummaryGeneration.Load()
		if published && gen == lastGen {
			continue
		}
		summary, err := api.scheduler.CachedWorkflowScheduleSummary(context.Background())
		if err != nil {
			continue
		}
		lastGen = scheduleSummaryGeneration.Load()
		if published && summary == last {
			continue
		}
		if published {
			livefeed.Publish(livefeed.Schedules, "")
		}
		last, published = summary, true
	}
}

// liveFeedScheduledSession mirrors the frontend's isScheduledSession: only
// these sessions are runs. Interactive chat turns never refresh the right pane.
func liveFeedScheduledSession(sessionID, triggeredBy string) bool {
	trigger := strings.ToLower(strings.TrimSpace(triggeredBy))
	id := strings.ToLower(sessionID)
	return strings.Contains(trigger, "schedule") || trigger == "cron" || trigger == "webhook" ||
		strings.HasPrefix(id, "schedule-") || strings.Contains(id, "-schedule-")
}

// liveFeedSettledRunPath returns the workflow to refresh when a tracked
// execution settles: only workflow runs, not Builder chat background work.
// Caller holds trackedWorkflowExecutionsMux.
func liveFeedSettledRunPath(exec *TrackedWorkflowExecution) string {
	if exec == nil || exec.Source != trackedExecutionSourceWorkflowRun {
		return ""
	}
	return exec.WorkspacePath
}
