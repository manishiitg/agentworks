package server

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	unifiedevents "github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/claudecode"
)

//go:embed claude_ai_browser.mjs
var claudeAIBrowserHelper []byte

const (
	rcBrowserIdleSuspendAfter    = 10 * time.Minute
	rcBrowserReceiveWarnAfter    = 20 * time.Second
	rcBrowserMaxRESTEventPages   = 10
	rcBrowserRESTEventsPageLimit = 200
)

type rcBrowserCursorState struct {
	SequenceNum int64 `json:"sequence_num"`
}

type rcBrowserSend struct {
	id         string
	uuid       string
	eventID    string
	text       string
	update     func(rcDelivery)
	state      string
	waiting    bool
	finalText  strings.Builder
	receivedCh chan struct{}
	received   bool
	finished   bool
}

type rcPendingPermission struct {
	requestID string
	promptID  string
	toolName  string
	toolUseID string
	input     json.RawMessage
}

// rcBrowserSession attaches an AgentWorks session ID to an external claude.ai/code
// session using @anthropic-ai/claude-agent-sdk/browser (SSE + REST event seeding)
// and implements rcLocalSession for Mac relay and local chat operations (#8241).
type rcBrowserSession struct {
	api             *StreamingAPI
	userID          string
	accountID       string
	claudeSessionID string
	awSessionID     string
	statePath       string

	mu               sync.Mutex
	lastSeq          int64
	seenEventIDs     map[string]bool
	seenToolUses     map[string]string // tool_use_id -> tool_name
	running          bool
	suspended        bool
	fallbackReadOnly bool
	lastViewedAt     time.Time
	helperDir        string
	cmd              *exec.Cmd
	stdin            io.WriteCloser
	readyCh          chan struct{}
	sendByUUID       map[string]*rcBrowserSend
	sendByEventID    map[string]*rcBrowserSend
	bufferedDelivery map[string]string // event_id -> normalized state
	activeSend       *rcBrowserSend
	pendingPerms     map[string]*rcPendingPermission
	interruptWaiters map[string]chan error
	idleTimer        *time.Timer
	closed           bool
}

func newRCBrowserSession(api *StreamingAPI, userID, accountID, claudeSessionID, awSessionID string) *rcBrowserSession {
	s := &rcBrowserSession{
		api:              api,
		userID:           userID,
		accountID:        accountID,
		claudeSessionID:  strings.TrimSpace(claudeSessionID),
		awSessionID:      strings.TrimSpace(awSessionID),
		statePath:        rcBrowserStatePath(claudeSessionID),
		seenEventIDs:     map[string]bool{},
		seenToolUses:     map[string]string{},
		sendByUUID:       map[string]*rcBrowserSend{},
		sendByEventID:    map[string]*rcBrowserSend{},
		bufferedDelivery: map[string]string{},
		pendingPerms:     map[string]*rcPendingPermission{},
		interruptWaiters: map[string]chan error{},
		lastViewedAt:     time.Now(),
	}
	s.loadCursor()
	return s
}

func rcBrowserStatePath(claudeSessionID string) string {
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return ""
	}
	safe := claudeAILinkUnsafeName.ReplaceAllString(strings.TrimSpace(claudeSessionID), "_")
	if safe == "" {
		return ""
	}
	return filepath.Join(base, "agentworks", "claude-ai-browser", safe+".json")
}

func (s *rcBrowserSession) loadCursor() {
	if s.statePath == "" {
		return
	}
	raw, err := os.ReadFile(s.statePath)
	if err != nil {
		return
	}
	var saved rcBrowserCursorState
	if json.Unmarshal(raw, &saved) == nil && saved.SequenceNum > 0 {
		s.lastSeq = saved.SequenceNum
	}
}

func (s *rcBrowserSession) saveCursorLocked() {
	if s.statePath == "" || s.lastSeq <= 0 {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.statePath), 0o700)
	_ = fsutil.WriteJSONAtomic(s.statePath, rcBrowserCursorState{SequenceNum: s.lastSeq}, 0o600)
}

func claudeAIBrowserSDKDir() string {
	if env := strings.TrimSpace(os.Getenv("CLAUDE_AGENT_SDK_PATH")); env != "" {
		dir := filepath.Dir(env)
		if _, err := os.Stat(filepath.Join(dir, "browser-sdk.js")); err == nil {
			return dir
		}
	}
	if binary, err := exec.LookPath("claude"); err == nil {
		dir := filepath.Join(filepath.Dir(binary), "..", "lib", "node_modules", "@anthropic-ai", "claude-agent-sdk")
		if _, err := os.Stat(filepath.Join(dir, "browser-sdk.js")); err == nil {
			return dir
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "npm", "root", "-g").Output(); err == nil {
		dir := filepath.Join(strings.TrimSpace(string(out)), "@anthropic-ai", "claude-agent-sdk")
		if _, err := os.Stat(filepath.Join(dir, "browser-sdk.js")); err == nil {
			return dir
		}
	}
	return ""
}

func claudeAIBrowserRuntime(sdkDir string) (string, string) {
	if bun := os.Getenv("AGENTWORKS_CLAUDE_BUN"); filepath.IsAbs(bun) {
		if _, err := exec.LookPath(bun); err == nil {
			return bun, "bun_bundled"
		}
	}
	if sdkDir != "" {
		bundled := filepath.Join(sdkDir, "..", "..", "..", "..", "bin", "bun")
		if _, err := os.Stat(bundled); err == nil {
			return bundled, "bun_bundled"
		}
	}
	if bun, err := exec.LookPath("bun"); err == nil {
		return bun, "bun_path"
	}
	if node, err := exec.LookPath("node"); err == nil {
		return node, "node"
	}
	return "", ""
}

// rcFlexInt64 unmarshals a sequence_num sent by Anthropic's /v1/code/sessions/{id}/events
// API as either a JSON number (12) or a quoted integer string ("12") (#8241).
type rcFlexInt64 int64

func (v *rcFlexInt64) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" || s == `""` {
		*v = 0
		return nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		unquoted, err := strconv.Unquote(s)
		if err != nil {
			return err
		}
		unquoted = strings.TrimSpace(unquoted)
		if unquoted == "" {
			*v = 0
			return nil
		}
		n, err := strconv.ParseInt(unquoted, 10, 64)
		if err != nil {
			return err
		}
		*v = rcFlexInt64(n)
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return err
	}
	*v = rcFlexInt64(n)
	return nil
}

type rcRESTEventEnvelope struct {
	EventID      string          `json:"event_id"`
	SequenceNum  rcFlexInt64     `json:"sequence_num"`
	EventType    string          `json:"event_type"`
	CreatedAt    string          `json:"created_at"`
	ProcessingAt string          `json:"processing_at"`
	Source       string          `json:"source"`
	Payload      json.RawMessage `json:"payload"`
}

func parseRCRESTEventsPage(raw []byte) ([]rcRESTEventEnvelope, string, error) {
	var page struct {
		Data   []rcRESTEventEnvelope `json:"data"`
		Events []rcRESTEventEnvelope `json:"events"`
		Next   string                `json:"next_cursor"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, "", err
	}
	if page.Data != nil {
		return page.Data, page.Next, nil
	}
	return page.Events, page.Next, nil
}

// rcPageIsDescending reports whether a page of /v1/code/sessions/{id}/events
// arrived newest-first (Anthropic's real REST API returns descending sequence_num).
func rcPageIsDescending(items []rcRESTEventEnvelope, nextCursor string) bool {
	var firstSeq, lastSeq int64
	for _, it := range items {
		if seq := int64(it.SequenceNum); seq > 0 {
			if firstSeq == 0 {
				firstSeq = seq
			}
			lastSeq = seq
		}
	}
	if firstSeq > 0 && lastSeq > 0 && firstSeq != lastSeq {
		return firstSeq > lastSeq
	}
	if firstSeq > 0 && nextCursor != "" {
		if nextNum, err := strconv.ParseInt(strings.TrimSpace(nextCursor), 10, 64); err == nil && nextNum > 0 && nextNum <= firstSeq {
			return true
		}
	}
	return false
}

// orderRCRESTEventsChronological returns fetched REST events strictly oldest-first
// so EventStore displays the newest messages at the bottom, preserves tool_use ->
// tool_result / user -> assistant -> result order, and trims oldest (never newest)
// when EventStore reaches its retention cap.
func orderRCRESTEventsChronological(events []rcRESTEventEnvelope, descending bool) []rcRESTEventEnvelope {
	if len(events) <= 1 {
		return events
	}
	out := make([]rcRESTEventEnvelope, len(events))
	copy(out, events)
	if descending {
		slices.Reverse(out)
	}
	var firstSeq, lastSeq int64
	for _, it := range out {
		if seq := int64(it.SequenceNum); seq > 0 {
			if firstSeq == 0 {
				firstSeq = seq
			}
			lastSeq = seq
		}
	}
	if firstSeq > 0 && lastSeq > 0 && firstSeq > lastSeq {
		slices.Reverse(out)
	}
	slices.SortStableFunc(out, func(a, b rcRESTEventEnvelope) int {
		sa, sb := int64(a.SequenceNum), int64(b.SequenceNum)
		if sa <= 0 || sb <= 0 || sa == sb {
			return 0
		}
		if sa < sb {
			return -1
		}
		return 1
	})
	return out
}

// seedFromREST fetches durable events from GET /v1/code/sessions/{id}/events after
// s.lastSeq and projects them chronologically (oldest -> newest) into the local
// eventStore. Safe to call on open and on onCatchUpTruncated.
func (s *rcBrowserSession) seedFromREST(ctx context.Context) error {
	if s.api == nil || s.claudeSessionID == "" {
		return nil
	}
	s.mu.Lock()
	afterSeq := s.lastSeq
	s.mu.Unlock()
	// If EventStore has no events for this session yet (e.g. after a restart when
	// only the disk cursor survived), seed the recent window instead of skipping
	// everything <= lastSeq.
	if afterSeq > 0 && s.api.eventStore != nil && s.awSessionID != "" && len(s.api.eventStore.GetAllEventsRaw(s.awSessionID)) == 0 {
		afterSeq = 0
	}

	cursor := ""
	cursorsSeen := map[string]bool{}
	var all []rcRESTEventEnvelope
	pagesFetched := 0
	rawCount := 0
	anyDescending := false
	for pageNum := 0; pageNum < rcBrowserMaxRESTEventPages; pageNum++ {
		if cursor != "" {
			if cursorsSeen[cursor] {
				break
			}
			cursorsSeen[cursor] = true
		}
		q := url.Values{}
		q.Set("limit", strconv.Itoa(rcBrowserRESTEventsPageLimit))
		if afterSeq > 0 {
			q.Set("from_sequence_num", fmt.Sprintf("%d", afterSeq))
		}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		apiPath := "/v1/code/sessions/" + url.PathEscape(s.claudeSessionID) + "/events"
		if encoded := q.Encode(); encoded != "" {
			apiPath += "?" + encoded
		}
		resp, err := s.api.doClaudeAILinkRequest(ctx, s.userID, s.accountID, http.MethodGet, apiPath, nil)
		if err != nil {
			log.Printf("[CREW_TEAM] event=rc_events_seed_failed session=%s reason=request_failed", s.claudeSessionID)
			return err
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		_ = resp.Body.Close()
		if readErr != nil || resp.StatusCode >= 300 {
			log.Printf("[CREW_TEAM] event=rc_events_seed_failed session=%s status=%d reason=http_error", s.claudeSessionID, resp.StatusCode)
			return fmt.Errorf("failed to load session events (%d)", resp.StatusCode)
		}
		items, next, err := parseRCRESTEventsPage(body)
		if err != nil {
			log.Printf("[CREW_TEAM] event=rc_events_seed_failed session=%s reason=invalid_json", s.claudeSessionID)
			return err
		}
		pagesFetched++
		rawCount += len(items)
		descending := rcPageIsDescending(items, next)
		if descending {
			anyDescending = true
		}
		reachedAfterSeq := false
		for _, env := range items {
			seq := int64(env.SequenceNum)
			if afterSeq > 0 && seq > 0 && seq <= afterSeq {
				if descending {
					reachedAfterSeq = true
				}
				continue
			}
			all = append(all, env)
		}
		if next == "" || len(items) == 0 || reachedAfterSeq {
			break
		}
		cursor = next
	}
	ordered := orderRCRESTEventsChronological(all, anyDescending)
	var minSeq, maxSeq int64
	for _, env := range ordered {
		seq := int64(env.SequenceNum)
		if seq > 0 {
			if minSeq == 0 || seq < minSeq {
				minSeq = seq
			}
			if seq > maxSeq {
				maxSeq = seq
			}
		}
		s.applyEnvelopeInternal(seq, env.EventID, env.Source, env.CreatedAt, env.Payload, false)
	}
	s.mu.Lock()
	if s.lastSeq > 0 {
		s.saveCursorLocked()
	}
	s.mu.Unlock()
	log.Printf("[CREW_TEAM] event=rc_events_seeded session=%s pages=%d raw_events=%d applied=%d after_seq=%d min_seq=%d max_seq=%d descending=%t", s.claudeSessionID, pagesFetched, rawCount, len(ordered), afterSeq, minSeq, maxSeq, anyDescending)
	return nil
}

// NoteViewed marks the session as actively viewed and resumes SSE if suspended.
func (s *rcBrowserSession) NoteViewed(ctx context.Context) {
	s.mu.Lock()
	s.lastViewedAt = time.Now()
	s.resetIdleTimerLocked()
	suspended := s.suspended
	running := s.running
	s.mu.Unlock()
	if !running {
		_ = s.EnsureStarted(ctx)
		return
	}
	if suspended {
		_ = s.writeCmd(map[string]any{"type": "resume"})
		s.mu.Lock()
		s.suspended = false
		s.mu.Unlock()
	}
}

func (s *rcBrowserSession) resetIdleTimerLocked() {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
	}
	s.idleTimer = time.AfterFunc(rcBrowserIdleSuspendAfter, func() {
		s.maybeSuspendIdle()
	})
}

func (s *rcBrowserSession) maybeSuspendIdle() {
	s.mu.Lock()
	if !s.running || s.suspended || s.closed {
		s.mu.Unlock()
		return
	}
	// Never suspend while a turn or approval is open (claude-ai-link-8241.md §3.2).
	if len(s.pendingPerms) > 0 || (s.activeSend != nil && !s.activeSend.finished) || time.Since(s.lastViewedAt) < rcBrowserIdleSuspendAfter {
		s.resetIdleTimerLocked()
		s.mu.Unlock()
		return
	}
	s.suspended = true
	s.mu.Unlock()
	_ = s.writeCmd(map[string]any{"type": "suspend"})
}

// EnsureStarted seeds from REST and starts the /browser SSE helper if not already running.
func (s *rcBrowserSession) EnsureStarted(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("session closed")
	}
	if s.running {
		ready := s.readyCh
		s.mu.Unlock()
		if ready != nil {
			select {
			case <-ready:
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(15 * time.Second):
			}
		}
		return nil
	}
	if s.fallbackReadOnly {
		s.mu.Unlock()
		return s.seedFromREST(ctx)
	}
	s.mu.Unlock()

	if err := s.seedFromREST(ctx); err != nil {
		// Non-fatal if SSE can still connect, but log it.
		log.Printf("[CREW_TEAM] event=rc_seed_warn session=%s reason=%q", s.claudeSessionID, err.Error())
	}

	sdkDir := claudeAIBrowserSDKDir()
	runtimeBin, runtimeKind := claudeAIBrowserRuntime(sdkDir)
	if sdkDir == "" || runtimeBin == "" {
		s.mu.Lock()
		s.fallbackReadOnly = true
		s.mu.Unlock()
		log.Printf("[CREW_TEAM] event=rc_browser_unavailable session=%s reason=missing_sdk_or_runtime", s.claudeSessionID)
		return errors.New("Claude session streaming is unavailable; update the app and try again")
	}
	auth, err := s.api.resolveClaudeAILinkAuth(ctx, s.userID, s.accountID)
	if err != nil {
		log.Printf("[CREW_TEAM] event=rc_browser_refused session=%s reason=auth_unavailable", s.claudeSessionID)
		return err
	}
	dir, err := os.MkdirTemp("", "claude-ai-browser-*")
	if err != nil {
		return err
	}
	scriptPath := filepath.Join(dir, "claude_ai_browser.mjs")
	if err := os.WriteFile(scriptPath, claudeAIBrowserHelper, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	args := []string{scriptPath}
	// The SDK's own debug trail for this claude.ai session goes to a private file beside the link state, not the
	// server log: it can hold message text (#8241).
	if state := claudeAILinkStatePath("rc-" + s.claudeSessionID); state != "" {
		debugFile := strings.TrimSuffix(state, ".json") + ".debug.log"
		args = append(args, "--debug-file="+debugFile)
		log.Printf("[CREW_TEAM] event=rc_debug_log session=%s file=%s", s.claudeSessionID, filepath.Base(debugFile))
	}
	cmd := exec.Command(runtimeBin, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		_ = os.RemoveAll(dir)
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = os.RemoveAll(dir)
		s.mu.Lock()
		s.fallbackReadOnly = true
		s.mu.Unlock()
		log.Printf("[CREW_TEAM] event=rc_browser_start_failed session=%s runtime=%s reason=exec_failed", s.claudeSessionID, runtimeKind)
		return err
	}

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = os.RemoveAll(dir)
		return nil
	}
	s.helperDir = dir
	s.cmd = cmd
	s.stdin = stdin
	s.running = true
	s.suspended = false
	s.readyCh = make(chan struct{})
	fromSeq := s.lastSeq
	s.resetIdleTimerLocked()
	s.mu.Unlock()

	log.Printf("[CREW_TEAM] event=rc_browser_started session=%s runtime=%s from_seq=%d", s.claudeSessionID, runtimeKind, fromSeq)
	go s.readLoop(stdout, cmd, dir)

	startPayload := map[string]any{
		"type":              "start",
		"sdk_dir":           sdkDir,
		"base_url":          claudeAILinkBaseURL,
		"session_id":        s.claudeSessionID,
		"token":             auth.AccessToken,
		"from_sequence_num": fromSeq,
	}
	if err := s.writeCmd(startPayload); err != nil {
		return err
	}
	s.mu.Lock()
	ready := s.readyCh
	s.mu.Unlock()
	if ready != nil {
		select {
		case <-ready:
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(15 * time.Second):
		}
	}
	return nil
}

func (s *rcBrowserSession) writeCmd(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	stdin := s.stdin
	running := s.running
	s.mu.Unlock()
	if !running || stdin == nil {
		return errors.New("Claude session stream is not running")
	}
	_, err = stdin.Write(append(raw, '\n'))
	return err
}

func (s *rcBrowserSession) readLoop(stdout io.Reader, cmd *exec.Cmd, dir string) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		s.handleHelperLine([]byte(line))
	}
	_ = cmd.Wait()
	_ = os.RemoveAll(dir)

	s.mu.Lock()
	wasClosed := s.closed
	if s.cmd == cmd {
		s.running = false
		s.cmd = nil
		s.stdin = nil
		if s.readyCh != nil {
			select {
			case <-s.readyCh:
			default:
				close(s.readyCh)
			}
		}
		for id, ch := range s.interruptWaiters {
			delete(s.interruptWaiters, id)
			ch <- errors.New("session stream closed")
		}
	}
	s.mu.Unlock()
	if !wasClosed {
		log.Printf("[CREW_TEAM] event=rc_browser_exited session=%s", s.claudeSessionID)
	}
}

func (s *rcBrowserSession) handleHelperLine(raw []byte) {
	var msg struct {
		Type            string          `json:"type"`
		Event           string          `json:"event"`
		Reason          string          `json:"reason"`
		EventID         string          `json:"event_id"`
		Status          string          `json:"status"`
		RequestID       string          `json:"request_id"`
		ToolName        string          `json:"tool_name"`
		ToolUseID       string          `json:"tool_use_id"`
		Input           json.RawMessage `json:"input"`
		ID              string          `json:"id"`
		OK              bool            `json:"ok"`
		Error           string          `json:"error"`
		SequenceNum     rcFlexInt64     `json:"sequence_num"`
		LastSequenceNum rcFlexInt64     `json:"last_sequence_num"`
		CCREvent        *struct {
			EventID     string      `json:"event_id"`
			SequenceNum rcFlexInt64 `json:"sequence_num"`
			CreatedAt   string      `json:"created_at"`
			Source      string      `json:"source"`
		} `json:"ccr_event"`
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return
	}
	switch msg.Type {
	case "ready":
		s.mu.Lock()
		if s.readyCh != nil {
			select {
			case <-s.readyCh:
			default:
				close(s.readyCh)
			}
		}
		s.mu.Unlock()
	case "log":
		log.Printf("[CLAUDE_AI_LINK] event=%s session=%s reason=%s", firstNonEmptyTrimmed(msg.Event, "browser"), s.claudeSessionID, msg.Reason)
	case "catch_up_truncated":
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			_ = s.seedFromREST(ctx)
		}()
	case "delivery_update":
		s.handleDeliveryUpdate(msg.EventID, msg.Status)
	case "sdk_message":
		seq := int64(msg.SequenceNum)
		eventID, source, createdAt := "", "", ""
		if msg.CCREvent != nil {
			if int64(msg.CCREvent.SequenceNum) > seq {
				seq = int64(msg.CCREvent.SequenceNum)
			}
			eventID = msg.CCREvent.EventID
			source = msg.CCREvent.Source
			createdAt = msg.CCREvent.CreatedAt
		}
		s.applyEnvelope(seq, eventID, source, createdAt, msg.Message)
	case "permission_request":
		s.handlePermissionRequest(msg.RequestID, msg.ToolName, msg.ToolUseID, msg.Input)
	case "permission_cancelled":
		s.handlePermissionCancelled(msg.RequestID)
	case "interrupt_result":
		s.mu.Lock()
		ch := s.interruptWaiters[msg.ID]
		delete(s.interruptWaiters, msg.ID)
		s.mu.Unlock()
		if ch != nil {
			if msg.OK {
				ch <- nil
			} else {
				ch <- errors.New(firstNonEmptyTrimmed(msg.Error, "interrupt failed"))
			}
		}
	case "closed":
		if msg.Reason == "unauthorized" {
			go s.refreshToken()
		}
	}
}

func (s *rcBrowserSession) refreshToken() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	auth, err := s.api.resolveClaudeAILinkAuth(ctx, s.userID, s.accountID)
	if err != nil {
		return
	}
	_ = s.writeCmd(map[string]any{"type": "token", "token": auth.AccessToken})
}

func normalizeRCDeliveryState(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "DELIVERY_STATUS_RECEIVED", "RECEIVED":
		return "received"
	case "DELIVERY_STATUS_PROCESSING", "PROCESSING":
		return "processing"
	case "DELIVERY_STATUS_PROCESSED", "PROCESSED":
		return "processed"
	default:
		return ""
	}
}

func (s *rcBrowserSession) handleDeliveryUpdate(eventID, rawStatus string) {
	state := normalizeRCDeliveryState(rawStatus)
	if eventID == "" || state == "" {
		return
	}
	var cb func(rcDelivery)
	var d rcDelivery
	s.mu.Lock()
	send := s.sendByEventID[eventID]
	if send == nil {
		s.bufferedDelivery[eventID] = state
		s.mu.Unlock()
		return
	}
	s.applySendStateLocked(send, state)
	cb = send.update
	d = rcDelivery{State: send.state, Waiting: send.waiting, Final: send.finalText.String()}
	if state == "processed" {
		send.finished = true
		if s.activeSend == send {
			s.activeSend = nil
		}
	}
	s.mu.Unlock()
	if cb != nil {
		cb(d)
	}
}

func (s *rcBrowserSession) applySendStateLocked(send *rcBrowserSend, state string) {
	if send == nil {
		return
	}
	switch state {
	case "received":
		if !send.received {
			send.received = true
			close(send.receivedCh)
		}
		if send.state == "" {
			send.state = "received"
		}
	case "processing":
		if !send.received {
			send.received = true
			close(send.receivedCh)
		}
		if send.state != "processed" {
			send.state = "processing"
		}
		s.activeSend = send
	case "processed":
		if !send.received {
			send.received = true
			close(send.receivedCh)
		}
		send.state = "processed"
	}
}

// applyEnvelope projects one durable Claude session event (from REST seed or SSE)
// into AgentWorks eventStore and updates correlated Send / delivery state.
func (s *rcBrowserSession) applyEnvelope(seq int64, eventID, source, createdAt string, payloadRaw json.RawMessage) {
	s.applyEnvelopeInternal(seq, eventID, source, createdAt, payloadRaw, true)
}

func (s *rcBrowserSession) applyEnvelopeInternal(seq int64, eventID, source, createdAt string, payloadRaw json.RawMessage, persistCursor bool) {
	if len(payloadRaw) == 0 {
		return
	}
	var env struct {
		Type        string          `json:"type"`
		Subtype     string          `json:"subtype"`
		UUID        string          `json:"uuid"`
		IsSynthetic bool            `json:"isSynthetic"`
		IsError     bool            `json:"is_error"`
		Result      string          `json:"result"`
		Message     json.RawMessage `json:"message"`
	}
	if json.Unmarshal(payloadRaw, &env) != nil {
		return
	}
	dedupKey := eventID
	if dedupKey == "" && seq > 0 {
		dedupKey = fmt.Sprintf("seq:%d", seq)
	}

	var matchedSend *rcBrowserSend
	var notifyDelivery bool
	var deliverySnap rcDelivery

	s.mu.Lock()
	if dedupKey != "" {
		if s.seenEventIDs[dedupKey] {
			s.mu.Unlock()
			return
		}
		s.seenEventIDs[dedupKey] = true
	}
	if seq > s.lastSeq {
		s.lastSeq = seq
		if persistCursor {
			s.saveCursorLocked()
		}
	}
	if env.UUID != "" {
		if send := s.sendByUUID[env.UUID]; send != nil {
			if eventID != "" {
				send.eventID = eventID
				s.sendByEventID[eventID] = send
				if bufState, ok := s.bufferedDelivery[eventID]; ok {
					delete(s.bufferedDelivery, eventID)
					s.applySendStateLocked(send, bufState)
					matchedSend = send
					notifyDelivery = true
				}
			}
		}
	}
	s.mu.Unlock()

	if notifyDelivery && matchedSend != nil && matchedSend.update != nil {
		s.mu.Lock()
		deliverySnap = rcDelivery{State: matchedSend.state, Waiting: matchedSend.waiting, Final: matchedSend.finalText.String()}
		s.mu.Unlock()
		matchedSend.update(deliverySnap)
	}

	ts := time.Now()
	if parsed, err := time.Parse(time.RFC3339Nano, createdAt); err == nil {
		ts = parsed
	}
	evID := dedupKey
	if evID == "" {
		evID = uuid.NewString()
	}

	switch env.Type {
	case "user":
		// A message typed in AgentWorks comes back from claude.ai as a user frame with our uuid. AgentWorks already
		// shows it, so showing the echo too left a second copy stuck at "Sending… No reply started" (#8241).
		s.mu.Lock()
		ownSend := env.UUID != "" && s.sendByUUID[env.UUID] != nil
		s.mu.Unlock()
		if ownSend {
			break
		}
		s.projectUserPayload(evID, source, ts, env.IsSynthetic, env.Message)
	case "assistant":
		text := s.projectAssistantPayload(evID, ts, env.Message)
		if text != "" {
			var cb func(rcDelivery)
			var snap rcDelivery
			s.mu.Lock()
			if s.activeSend != nil && !s.activeSend.finished {
				if s.activeSend.finalText.Len() > 0 {
					s.activeSend.finalText.WriteString("\n\n")
				}
				s.activeSend.finalText.WriteString(text)
				cb = s.activeSend.update
				snap = rcDelivery{State: s.activeSend.state, Waiting: s.activeSend.waiting, Final: s.activeSend.finalText.String()}
			}
			s.mu.Unlock()
			if cb != nil {
				cb(snap)
			}
		}
	case "result":
		s.projectResultPayload(evID, ts, env.IsError, env.Result)
		var cb func(rcDelivery)
		var snap rcDelivery
		s.mu.Lock()
		if s.activeSend != nil {
			if strings.TrimSpace(env.Result) != "" && s.activeSend.finalText.Len() == 0 {
				s.activeSend.finalText.WriteString(strings.TrimSpace(env.Result))
			}
			s.activeSend.state = "processed"
			s.activeSend.waiting = false
			s.activeSend.finished = true
			cb = s.activeSend.update
			snap = rcDelivery{State: "processed", Waiting: false, Final: s.activeSend.finalText.String()}
			s.activeSend = nil
		}
		s.mu.Unlock()
		if cb != nil {
			cb(snap)
		}
	}
}

func (s *rcBrowserSession) projectUserPayload(evID, source string, ts time.Time, synthetic bool, msgRaw json.RawMessage) {
	if len(msgRaw) == 0 {
		return
	}
	var msg struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(msgRaw, &msg) != nil {
		return
	}
	var textParts []string
	var str string
	if json.Unmarshal(msg.Content, &str) == nil {
		if strings.TrimSpace(str) != "" {
			textParts = append(textParts, str)
		}
	} else {
		var blocks []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			ToolUseID string          `json:"tool_use_id"`
			Content   json.RawMessage `json:"content"`
		}
		if json.Unmarshal(msg.Content, &blocks) == nil {
			for _, b := range blocks {
				switch b.Type {
				case "text":
					if strings.TrimSpace(b.Text) != "" {
						textParts = append(textParts, b.Text)
					}
				case "tool_result":
					if b.ToolUseID != "" && s.api != nil && s.api.eventStore != nil && s.awSessionID != "" {
						s.mu.Lock()
						toolName := firstNonEmptyTrimmed(s.seenToolUses[b.ToolUseID], "tool")
						delete(s.seenToolUses, b.ToolUseID)
						s.mu.Unlock()
						resStr := strings.TrimSpace(string(b.Content))
						if unq := ""; json.Unmarshal(b.Content, &unq) == nil {
							resStr = unq
						}
						endEv := unifiedevents.NewToolCallEndEventWithTokenUsageAndModel(1, toolName, resStr, "claude-code", 0, "", 0, 0, 0, "")
						endEv.ToolCallID = b.ToolUseID
						wrapped := unifiedevents.NewAgentEvent(endEv)
						wrapped.SessionID = s.awSessionID
						wrapped.Component = "coding_agent"
						s.api.eventStore.AddEvent(s.awSessionID, storeevents.Event{
							ID:              "rc-tool-end:" + evID + ":" + b.ToolUseID,
							Type:            string(unifiedevents.ToolCallEnd),
							Timestamp:       ts,
							SessionID:       s.awSessionID,
							ExecutionKind:   "main_agent",
							TerminalOwnerID: "main:" + s.awSessionID,
							Data:            wrapped,
						})
					}
				}
			}
		}
	}
	if synthetic || len(textParts) == 0 || s.api == nil || s.api.eventStore == nil || s.awSessionID == "" {
		return
	}
	fullText := strings.Join(textParts, "\n")
	userEv := unifiedevents.NewUserMessageEvent(0, fullText, "user")
	userEv.Timestamp = ts
	meta := map[string]interface{}{
		"source":            "claude_ai_browser",
		"claude_session_id": s.claudeSessionID,
		"event_id":          evID,
	}
	if source != "" {
		meta["ccr_source"] = source
	}
	userEv.Metadata = meta
	wrapped := unifiedevents.NewAgentEvent(userEv)
	wrapped.SessionID = s.awSessionID
	s.api.eventStore.AddEvent(s.awSessionID, storeevents.Event{
		ID:              "rc-user:" + evID,
		Type:            "user_message",
		Timestamp:       ts,
		SessionID:       s.awSessionID,
		ExecutionKind:   "main_agent",
		TerminalOwnerID: "main:" + s.awSessionID,
		Data:            wrapped,
	})
}

func (s *rcBrowserSession) projectAssistantPayload(evID string, ts time.Time, msgRaw json.RawMessage) string {
	if len(msgRaw) == 0 {
		return ""
	}
	var msg struct {
		Model   string `json:"model"`
		Content []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
	}
	if json.Unmarshal(msgRaw, &msg) != nil {
		return ""
	}
	var textParts []string
	for idx, b := range msg.Content {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				textParts = append(textParts, b.Text)
			}
		case "tool_use":
			if b.ID != "" && b.Name != "" && s.api != nil && s.api.eventStore != nil && s.awSessionID != "" {
				s.mu.Lock()
				s.seenToolUses[b.ID] = b.Name
				s.mu.Unlock()
				startEv := unifiedevents.NewToolCallStartEventWithCorrelation(1, b.Name, unifiedevents.ToolParams{Arguments: string(b.Input)}, "claude-code", evID, evID)
				startEv.ToolCallID = b.ID
				wrapped := unifiedevents.NewAgentEvent(startEv)
				wrapped.SessionID = s.awSessionID
				wrapped.Component = "coding_agent"
				s.api.eventStore.AddEvent(s.awSessionID, storeevents.Event{
					ID:              fmt.Sprintf("rc-tool-start:%s:%d:%s", evID, idx, b.ID),
					Type:            string(unifiedevents.ToolCallStart),
					Timestamp:       ts,
					SessionID:       s.awSessionID,
					ExecutionKind:   "main_agent",
					TerminalOwnerID: "main:" + s.awSessionID,
					Data:            wrapped,
				})
			}
		}
	}
	fullText := strings.Join(textParts, "\n")
	if strings.TrimSpace(fullText) != "" && s.api != nil && s.api.eventStore != nil && s.awSessionID != "" {
		chunk := &unifiedevents.StreamingChunkEvent{
			BaseEventData: unifiedevents.BaseEventData{
				EventID:   "rc-chunk:" + evID,
				Timestamp: ts,
				SessionID: s.awSessionID,
				Component: "coding_agent",
				Metadata: map[string]interface{}{
					"source":            "claude_ai_browser",
					"claude_session_id": s.claudeSessionID,
					"model":             msg.Model,
				},
			},
			Content: fullText,
			Source:  unifiedevents.StreamingChunkSourceTranscript,
		}
		wrapped := unifiedevents.NewAgentEvent(chunk)
		wrapped.SessionID = s.awSessionID
		wrapped.Component = "coding_agent"
		s.api.eventStore.AddEvent(s.awSessionID, storeevents.Event{
			ID:              "rc-chunk:" + evID,
			Type:            string(unifiedevents.StreamingChunk),
			Timestamp:       ts,
			SessionID:       s.awSessionID,
			ExecutionKind:   "main_agent",
			TerminalOwnerID: "main:" + s.awSessionID,
			Data:            wrapped,
		})
	}
	return fullText
}

func (s *rcBrowserSession) projectResultPayload(evID string, ts time.Time, isError bool, resultText string) {
	if s.api == nil || s.api.eventStore == nil || s.awSessionID == "" {
		return
	}
	var completion *unifiedevents.UnifiedCompletionEvent
	if isError {
		completion = unifiedevents.NewUnifiedCompletionEventWithError("claude-code", "browser", "", resultText, 0, 0)
	} else {
		completion = unifiedevents.NewUnifiedCompletionEvent("claude-code", "browser", "", resultText, "completed", 0, 1)
	}
	wrapped := unifiedevents.NewAgentEvent(completion)
	wrapped.SessionID = s.awSessionID
	wrapped.Component = "coding_agent"
	s.api.eventStore.AddEvent(s.awSessionID, storeevents.Event{
		ID:              "rc-result:" + evID,
		Type:            string(unifiedevents.EventTypeUnifiedCompletion),
		Timestamp:       ts,
		SessionID:       s.awSessionID,
		ExecutionKind:   "main_agent",
		TerminalOwnerID: "main:" + s.awSessionID,
		Data:            wrapped,
	})
}

// rcBuildPermissionPrompt is the card for a claude.ai session's permission request: the same card a chat AgentWorks
// runs shows (claudecode.PermissionCard).
func rcBuildPermissionPrompt(toolName string, rawInput json.RawMessage) (string, []unifiedevents.CodingAgentQuestionPrompt, bool) {
	kind, questions, ok := claudecode.PermissionCard(toolName, rcPermissionInput(rawInput))
	if !ok {
		return "", nil, false
	}
	out := make([]unifiedevents.CodingAgentQuestionPrompt, 0, len(questions))
	for _, q := range questions {
		options := make([]unifiedevents.CodingAgentQuestionOption, 0, len(q.Options))
		for _, o := range q.Options {
			options = append(options, unifiedevents.CodingAgentQuestionOption{Label: o.Label, Description: o.Description})
		}
		out = append(out, unifiedevents.CodingAgentQuestionPrompt{ID: q.ID, Header: q.Header, Question: q.Question, Options: options, MultiSelect: q.MultiSelect, AllowOther: q.AllowOther})
	}
	return kind, out, true
}

// rcPermissionResponseFromAnswers is the result Claude gets for the person's answers (claudecode.PermissionResult).
func rcPermissionResponseFromAnswers(toolName string, rawInput json.RawMessage, answers []unifiedevents.CodingAgentQuestionAnswer) map[string]any {
	mapped := make([]claudecode.PermissionAnswer, 0, len(answers))
	for _, a := range answers {
		mapped = append(mapped, claudecode.PermissionAnswer{ID: a.ID, SelectedLabels: a.SelectedLabels, OtherText: a.OtherText})
	}
	return claudecode.PermissionResult(toolName, rcPermissionInput(rawInput), mapped)
}

func rcPermissionInput(raw json.RawMessage) map[string]any {
	var input map[string]any
	if json.Unmarshal(raw, &input) != nil || input == nil {
		input = map[string]any{}
	}
	return input
}

func (s *rcBrowserSession) handlePermissionRequest(requestID, toolName, toolUseID string, input json.RawMessage) {
	if requestID == "" {
		return
	}
	requestKind, questions, ok := rcBuildPermissionPrompt(toolName, input)
	if !ok {
		// Nothing to ask (a question request without questions): decline, as a chat AgentWorks runs does.
		s.sendPermissionDecision(requestID, map[string]any{"behavior": "deny", "message": "This request was not approved. Use the chat or account setup to continue."})
		return
	}
	promptID := clarificationPromptPrefix + "rc-" + requestID
	perm := &rcPendingPermission{
		requestID: requestID,
		promptID:  promptID,
		toolName:  toolName,
		toolUseID: toolUseID,
		input:     input,
	}

	var activeSend *rcBrowserSend
	var cb func(rcDelivery)
	var snap rcDelivery
	s.mu.Lock()
	s.pendingPerms[requestID] = perm
	if s.activeSend != nil && !s.activeSend.finished {
		s.activeSend.waiting = true
		activeSend = s.activeSend
		cb = activeSend.update
		snap = rcDelivery{State: activeSend.state, Waiting: true, Final: activeSend.finalText.String()}
	}
	s.mu.Unlock()

	if cb != nil {
		cb(snap)
	}

	if s.api != nil && s.awSessionID != "" {
		p := &pendingCodingAgentClarification{
			sessionID:   s.awSessionID,
			provider:    "claude-code",
			promptID:    promptID,
			questions:   questions,
			answers:     make(chan []unifiedevents.CodingAgentQuestionAnswer, 1),
			ctx:         context.Background(),
			askedAt:     time.Now(),
			requestKind: requestKind,
			rcPrompt:    true,
			onSettled: func(_ bool, answers []unifiedevents.CodingAgentQuestionAnswer) {
				s.sendPermissionDecision(requestID, rcPermissionResponseFromAnswers(toolName, input, answers))
			},
		}
		s.api.codingAgentClarificationsMu.Lock()
		if s.api.codingAgentClarifications == nil {
			s.api.codingAgentClarifications = map[string]*pendingCodingAgentClarification{}
		}
		s.api.codingAgentClarifications[promptID] = p
		if s.api.eventStore != nil {
			_ = s.api.emitCodingAgentClarification(p, "requested", "", nil)
		}
		s.api.codingAgentClarificationsMu.Unlock()
		livefeed.Default.PublishToUser(livefeed.NeedsYou, s.userID, "")
	}
	log.Printf("[CREW_TEAM] event=rc_permission_requested session=%s request=%s tool=%s", s.claudeSessionID, requestID, toolName)
}

func (s *rcBrowserSession) sendPermissionDecision(requestID string, response map[string]any) {
	s.mu.Lock()
	delete(s.pendingPerms, requestID)
	stillWaiting := len(s.pendingPerms) > 0
	var cb func(rcDelivery)
	var snap rcDelivery
	if s.activeSend != nil && !s.activeSend.finished {
		s.activeSend.waiting = stillWaiting
		cb = s.activeSend.update
		snap = rcDelivery{State: s.activeSend.state, Waiting: stillWaiting, Final: s.activeSend.finalText.String()}
	}
	s.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
	_ = s.writeCmd(map[string]any{
		"type":       "permission_response",
		"request_id": requestID,
		"response":   response,
	})
}

func (s *rcBrowserSession) handlePermissionCancelled(requestID string) {
	s.mu.Lock()
	perm := s.pendingPerms[requestID]
	delete(s.pendingPerms, requestID)
	stillWaiting := len(s.pendingPerms) > 0
	var cb func(rcDelivery)
	var snap rcDelivery
	if s.activeSend != nil && !s.activeSend.finished {
		s.activeSend.waiting = stillWaiting
		cb = s.activeSend.update
		snap = rcDelivery{State: s.activeSend.state, Waiting: stillWaiting, Final: s.activeSend.finalText.String()}
	}
	s.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
	if perm != nil && s.api != nil && s.awSessionID != "" {
		s.api.codingAgentClarificationsMu.Lock()
		if p := s.api.codingAgentClarifications[perm.promptID]; p != nil {
			delete(s.api.codingAgentClarifications, perm.promptID)
			p.closureMessage = "Answered elsewhere."
			if s.api.eventStore != nil {
				_ = s.api.emitCodingAgentClarification(p, "settled", "interrupted", nil)
			}
		}
		s.api.codingAgentClarificationsMu.Unlock()
	}
	log.Printf("[CREW_TEAM] event=rc_permission_cancelled session=%s request=%s reason=answered_elsewhere", s.claudeSessionID, requestID)
}

// Send posts text as an inbound message into the claude.ai session and tracks delivery receipts.
func (s *rcBrowserSession) Send(ctx context.Context, id, text string, update func(rcDelivery)) error {
	if err := s.EnsureStarted(ctx); err != nil {
		return err
	}
	msgUUID := uuid.NewString()
	entry := &rcBrowserSend{
		id:         id,
		uuid:       msgUUID,
		text:       text,
		update:     update,
		receivedCh: make(chan struct{}),
	}
	s.mu.Lock()
	if s.fallbackReadOnly {
		s.mu.Unlock()
		return errors.New("Claude session is read-only right now")
	}
	s.suspended = false
	s.lastViewedAt = time.Now()
	s.resetIdleTimerLocked()
	s.sendByUUID[msgUUID] = entry
	s.mu.Unlock()

	if err := s.writeCmd(map[string]any{
		"type": "send",
		"id":   id,
		"uuid": msgUUID,
		"text": text,
	}); err != nil {
		s.mu.Lock()
		delete(s.sendByUUID, msgUUID)
		s.mu.Unlock()
		return err
	}

	// Track 20-second RECEIVED SLA without failing the queued delivery (claude-ai-link-8241.md §3.2).
	go func() {
		timer := time.NewTimer(rcBrowserReceiveWarnAfter)
		defer timer.Stop()
		select {
		case <-entry.receivedCh:
		case <-timer.C:
			log.Printf("[CREW_TEAM] event=rc_delivery_pending session=%s submission=%s reason=claude_not_running", s.claudeSessionID, id)
		}
	}()
	return nil
}

// Answer submits a pending tool approval / question answer from the owner or a paired teammate.
func (s *rcBrowserSession) Answer(_ context.Context, raw json.RawMessage) error {
	var req apicontract.CodingAgentQuestionAnswerRequest
	if json.Unmarshal(raw, &req) == nil && req.PromptID != "" && s.api != nil && s.awSessionID != "" {
		_, err := s.api.submitCodingAgentClarificationOutcome(s.awSessionID, firstNonEmptyTrimmed(req.Provider, "claude-code"), req.PromptID, req.Auto, req.Answers)
		return err
	}
	// Support direct allow/deny payload for callers without a prompt_id when one permission is pending.
	var direct struct {
		Allow    *bool  `json:"allow"`
		Behavior string `json:"behavior"`
		Message  string `json:"message"`
	}
	if json.Unmarshal(raw, &direct) != nil || (direct.Allow == nil && direct.Behavior == "") {
		return errors.New("no matching pending approval")
	}
	s.mu.Lock()
	var only *rcPendingPermission
	if len(s.pendingPerms) == 1 {
		for _, p := range s.pendingPerms {
			only = p
		}
	}
	s.mu.Unlock()
	if only == nil {
		return errors.New("no pending approval")
	}
	allow := (direct.Allow != nil && *direct.Allow) || strings.EqualFold(direct.Behavior, "allow")
	label := "Deny"
	if allow {
		label = "Approve"
		if only.toolName == "ExitPlanMode" {
			label = "Approve"
		}
	} else if only.toolName == "ExitPlanMode" {
		label = "Reject"
	}
	if s.api != nil && s.awSessionID != "" {
		_, err := s.api.submitCodingAgentClarificationOutcome(s.awSessionID, "claude-code", only.promptID, false, []codingAgentQuestionAnswerInput{{
			ID:            "approval",
			SelectedLabel: label,
			OtherText:     direct.Message,
		}})
		if err == nil {
			return nil
		}
	}
	var input map[string]any
	_ = json.Unmarshal(only.input, &input)
	if allow {
		s.sendPermissionDecision(only.requestID, map[string]any{"behavior": "allow", "updatedInput": input})
	} else {
		s.sendPermissionDecision(only.requestID, map[string]any{"behavior": "deny", "message": firstNonEmptyTrimmed(direct.Message, "Declined in AgentWorks.")})
	}
	return nil
}

// Stop interrupts the running turn in the claude.ai session.
func (s *rcBrowserSession) Stop(ctx context.Context) error {
	if err := s.EnsureStarted(ctx); err != nil {
		return err
	}
	id := uuid.NewString()
	ch := make(chan error, 1)
	s.mu.Lock()
	s.interruptWaiters[id] = ch
	s.mu.Unlock()
	if err := s.writeCmd(map[string]any{"type": "interrupt", "id": id}); err != nil {
		s.mu.Lock()
		delete(s.interruptWaiters, id)
		s.mu.Unlock()
		return err
	}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.interruptWaiters, id)
		s.mu.Unlock()
		return ctx.Err()
	case <-timer.C:
		s.mu.Lock()
		delete(s.interruptWaiters, id)
		s.mu.Unlock()
		return errors.New("interrupt timed out")
	}
}

// Close shuts down the helper cleanly.
func (s *rcBrowserSession) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	if s.idleTimer != nil {
		s.idleTimer.Stop()
	}
	stdin := s.stdin
	cmd := s.cmd
	s.mu.Unlock()
	if stdin != nil {
		_, _ = stdin.Write([]byte(`{"type":"close"}` + "\n"))
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		time.AfterFunc(2*time.Second, func() { _ = cmd.Process.Kill() })
	}
}
