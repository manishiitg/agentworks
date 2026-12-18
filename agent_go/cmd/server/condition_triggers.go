package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	internalevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/workproduct"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspace"
)

type conditionJobContext struct{}
type conditionService struct {
	wakeLocks   sync.Map
	wakeWorkers sync.Map
	s           *ProjectActionDispatcher
	engine      *conditiontrigger.Engine
	capacity    chan struct{}
	notifyPause func(context.Context, productScheduleJob, string)
}

func (s *ProjectActionDispatcher) conditionService() *conditionService {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conditions == nil {
		c := &conditionService{s: s, capacity: make(chan struct{}, conditionCheckCapacity)}
		c.engine = &conditiontrigger.Engine{Store: c, Run: c.runScript, Dispatch: c.dispatch}
		c.notifyPause = c.pauseNotification
		s.conditions = c
	}
	return s.conditions
}

// Watcher checks share a small pool. A check that finds the pool full waits
// for a slot instead of failing, and timed checks start with a short random
// delay so watchers due on the same minute do not all start together.
const (
	conditionCheckCapacity = 8
	conditionSlotWait      = 60 * time.Second
	conditionStartJitter   = 5 * time.Second
)

// errConditionBusy is a quiet skip (productschedule.ErrSkip), not a failure.
type errConditionBusy struct{}

func (errConditionBusy) Error() string {
	return "Watcher checks are busy right now. Try again in a minute."
}
func (errConditionBusy) Is(target error) bool { return target == productschedule.ErrSkip }

// acquireConditionSlot waits up to wait for a free check slot. It returns a
// release func, or nil when no slot freed up in time.
func acquireConditionSlot(ctx context.Context, slots chan struct{}, wait time.Duration) func() {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case slots <- struct{}{}:
		return func() { <-slots }
	case <-ctx.Done():
	case <-timer.C:
	}
	return nil
}

func conditionKey(j productScheduleJob) string { return j.UserID + "/" + j.ID() }
func conditionLedgerPath(key string) string {
	return "_system/condition_callers/" + conditiontrigger.Hash(key) + ".json"
}
func (c *conditionService) Load(ctx context.Context, key string) (conditiontrigger.Ledger, error) {
	raw, found, err := c.s.readFile(ctx, conditionLedgerPath(key))
	var l conditiontrigger.Ledger
	if err == nil && found {
		err = json.Unmarshal([]byte(raw), &l)
	}
	return l, err
}
func (c *conditionService) Save(ctx context.Context, key string, l conditiontrigger.Ledger) error {
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return c.s.writeFile(ctx, conditionLedgerPath(key), string(b))
}
func conditionContext(ctx context.Context, job productScheduleJob) context.Context {
	ctx = internalBotRequestContext(ctx, job.UserID)
	return context.WithValue(ctx, conditionJobContext{}, job)
}

// Source adapters are explicit. Additional product surfaces can reuse Engine;
// merely writing a condition field never grants an unsupported product access.
func (c *conditionService) authorize(ctx context.Context, job productScheduleJob, cfg conditiontrigger.Config) error {
	if cfg.CheckMode == "inbox" {
		if IsLocalMode() || c.s.api == nil || c.s.api.gmailInbound == nil {
			return errors.New("Personal Gmail Watchers require a server deployment")
		}
		if !cfg.PersonalGmail() {
			return conditiontrigger.PermanentError{Err: errors.New("project email inboxes are no longer supported; use a personal Gmail Watcher")}
		}
		if _, err := c.personalGmailSource(ctx, job, cfg); err != nil {
			return err
		}
	}
	if job.WatcherSource != nil {
		return c.authorizeProductSource(ctx, job, cfg)
	}
	if c.s.api == nil || job.Profile.ID != workproduct.ProfileID || job.ProjectID == "" {
		return errors.New("watchers are available in projects")
	}
	claims := &UserClaims{UserID: job.UserID}
	if userAccessForClaims(claims).Disabled || !userAllowedProduct(claims, workproduct.ProfileID) {
		return conditiontrigger.PermanentError{Err: errors.New("watcher owner no longer has project access")}
	}
	caller := triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerCrew, ID: job.ProjectID, ProfileID: workproduct.ProfileID}, Path: job.WorkspacePath}
	if err := authorizeOwnedCodeCaller(ctx, job.UserID, job.UserID, caller); err != nil {
		return err
	}
	_, binding, manifest, err := c.s.projectManifest(ctx, job.UserID, job.Profile.ID, job.ProjectID)
	if err != nil {
		return err
	}
	if !workspacePathsMatchForUser(job.UserID, binding.WorkspacePath, job.WorkspacePath) {
		return conditiontrigger.PermanentError{Err: errors.New("watcher source project changed")}
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	// A check names a secret as the project uses it: its Vault name or its $SECRET_ name.
	selected := map[string]bool{}
	var selection []string
	if names := manifest.Capabilities.SelectedGlobalSecretNames; names != nil {
		for _, n := range *names {
			selected[n], selected[vaultSecretShortName(n)] = true, true
			selection = append(selection, n)
		}
	}
	for _, n := range cfg.Secrets {
		if !selected[n] {
			return conditiontrigger.PermanentError{Err: fmt.Errorf("secret %q is no longer selected on this project", n)}
		}
	}
	if len(cfg.Secrets) > 0 {
		names := projectSelectedVaultNames(cfg.Secrets, selection)
		if err := validateVaultSecretSelection(ctx, job.UserID, &names); err != nil {
			if strings.HasPrefix(err.Error(), "Your groups do not have access") {
				return conditiontrigger.PermanentError{Err: err}
			}
			return err
		}
	}
	return nil
}

func (c *conditionService) current(ctx context.Context, job productScheduleJob, cfg conditiontrigger.Config) error {
	fresh, err := c.s.Job(ctx, job.UserID, job.ID())
	if err != nil {
		if strings.HasPrefix(err.Error(), "product schedule ") && strings.HasSuffix(err.Error(), "not found for this user") {
			return conditiontrigger.PermanentError{Err: err}
		}
		return err
	}
	if fresh.Schedule.Condition == nil {
		return conditiontrigger.PermanentError{Err: errors.New("watcher was removed")}
	}
	if !fresh.Effective().Enabled {
		return conditiontrigger.ErrPaused
	}
	if fresh.Schedule.Condition.Revision() != cfg.Revision() {
		return conditiontrigger.ErrSuperseded
	}
	return c.authorize(ctx, fresh, cfg)
}

func (c *conditionService) poll(ctx context.Context, job productScheduleJob, source string, scheduledFor time.Time) (string, error) {
	if replyWaitShouldStepDownSkip(job, source, time.Now()) {
		return "", productschedule.ErrSkip
	}
	if source == "cron" {
		select {
		case <-time.After(time.Duration(rand.Int63n(int64(conditionStartJitter)))):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	release := acquireConditionSlot(ctx, c.capacity, conditionSlotWait)
	if release == nil {
		c.recordBusySkip(ctx, job, source, scheduledFor)
		return "", errConditionBusy{}
	}
	defer release()
	key := job.UserID + "\x1f" + job.ID()
	ctx, cancel := context.WithTimeout(conditionContext(ctx, job), 60*time.Second)
	defer cancel()
	c.s.mu.Lock()
	if c.s.running == nil {
		c.s.running = map[string]*productScheduleRun{}
	}
	if c.s.running[key] != nil {
		c.s.mu.Unlock()
		return "", productschedule.ErrAlreadyRunning
	}
	c.s.running[key] = &productScheduleRun{StartedAt: time.Now().UTC(), cancel: cancel}
	c.s.mu.Unlock()
	defer func() { c.s.mu.Lock(); delete(c.s.running, key); c.s.mu.Unlock() }()
	started := time.Now().UTC()
	runID := uuid.NewString()
	runs, _ := c.s.RunsWorkspace(ctx, job)
	entry := &ScheduleRunEntry{ID: runID, ScheduleID: job.ID(), TriggerSource: "condition:" + source, Status: "running", StartedAt: started}
	if !scheduledFor.IsZero() {
		entry.ScheduledFor = &scheduledFor
	}
	if err := AppendScheduleRun(ctx, runs, entry); err != nil {
		return "", err
	}
	_ = c.s.updateStateByKey(ctx, job.UserID, scheduleStateKey(job), func(st *productScheduleUserState) {
		st.LastAttemptAt = started.Format(time.RFC3339)
		st.LastStatus = "running"
	})
	var n int
	err := c.current(ctx, job, *job.Schedule.Condition)
	if err == nil {
		n, err = c.engine.Poll(ctx, conditionKey(job), *job.Schedule.Condition, started)
	}
	status, errText := "success", ""
	backpressure := errors.Is(err, conditiontrigger.ErrBacklog) || errors.Is(err, conditiontrigger.ErrChecking)
	// A check overtaken by an edit or a pause is not a failure of the watcher (#8890): it must not replace the
	// watcher's health shown in the chat, count toward the automatic pause, or say "reconnect".
	superseded := watcherCheckSuperseded(err)
	if err != nil {
		status, errText = "error", err.Error()
	}
	if backpressure || superseded {
		status = "skipped"
	}
	reconnect := !superseded && !backpressure && watcherErrorNeedsReconnect(err)
	if superseded {
		scheduleLogf("[CONDITION] event=check_superseded watcher=%s source=%s reason=%s", job.ID(), source, watcherSupersededReason(err))
	} else if err != nil && !backpressure {
		scheduleLogf("[CONDITION] event=check_failed watcher=%s source=%s reconnect=%t", job.ID(), source, reconnect)
	}
	duration := time.Since(started).Milliseconds()
	resultErr := UpdateScheduleRunResult(context.Background(), runs, runID, ScheduleRunCompletion{Status: status, Error: errText, DurationMs: &duration, FinalResponse: fmt.Sprintf("%d new matching events queued", n)})
	prevStatus, prevError, prevReconnect := job.State.LastStatus, job.State.LastError, job.State.LastErrorReconnect
	stateErr := c.s.updateStateByKey(context.Background(), job.UserID, scheduleStateKey(job), func(st *productScheduleUserState) {
		if superseded {
			// Put back what the chat showed before this check started ("running" was only this check's).
			st.LastStatus, st.LastError, st.LastErrorReconnect = prevStatus, prevError, prevReconnect
			return
		}
		st.LastStatus, st.LastError, st.LastDurationMs = status, errText, &duration
		st.LastErrorReconnect = reconnect
		st.RunCount++
		if err == nil {
			st.LastRunAt = time.Now().UTC().Format(time.RFC3339)
			st.ConsecutiveFailures = 0
		} else if !backpressure {
			st.ConsecutiveFailures++
		}
	})
	if superseded {
		err = nil
	}
	if stateErr == nil && !backpressure && err != nil {
		// Five failures in a row pause it through SetEnabled: a Crew watcher's
		// on/off lives in the project manifest or caller definition, and the
		// per-person override is ignored for those.
		pauseCtx := conditionContext(context.Background(), job)
		if fresh, readErr := c.s.Job(pauseCtx, job.UserID, job.ID()); readErr == nil && fresh.State.ConsecutiveFailures >= 5 {
			if fresh.Effective().Enabled {
				if _, offErr := c.s.SetEnabled(pauseCtx, job.UserID, job.ID(), false); offErr != nil {
					scheduleLogf("[CONDITION] %s pause after failures failed: %v", job.ID(), offErr)
				}
			}
			if fresh.State.ConsecutiveFailures == 5 && c.notifyPause != nil {
				c.notifyPause(context.Background(), job, errText)
			}
		}
	}
	if job.Schedule.Condition.PersonalGmail() && err != nil && stateErr == nil {
		if _, syncErr := c.syncPersonalGmailOwner(context.Background(), job.UserID); syncErr != nil {
			scheduleLogf("[CONDITION] personal Gmail inventory needs attention")
		}
	}
	goRecover("watcher drain", func() { c.drain(context.Background(), job) })
	return "", firstError(err, firstError(resultErr, stateErr))
}

// recordBusySkip keeps a check that never got a slot in the watcher's history
// as skipped. It does not count as a failure.
func (c *conditionService) recordBusySkip(ctx context.Context, job productScheduleJob, source string, scheduledFor time.Time) {
	ctx = context.WithoutCancel(conditionContext(ctx, job))
	now := time.Now().UTC()
	entry := &ScheduleRunEntry{ID: uuid.NewString(), ScheduleID: job.ID(), TriggerSource: "condition:" + source, Status: "skipped", Error: "watcher checks were busy", StartedAt: now, CompletedAt: &now}
	if !scheduledFor.IsZero() {
		entry.ScheduledFor = &scheduledFor
	}
	if runs, err := c.s.RunsWorkspace(ctx, job); err == nil {
		_ = AppendScheduleRun(ctx, runs, entry)
	}
	_ = c.s.updateStateByKey(ctx, job.UserID, scheduleStateKey(job), func(st *productScheduleUserState) {
		st.LastAttemptAt = now.Format(time.RFC3339)
		st.LastStatus, st.LastError, st.LastErrorReconnect = "skipped", "watcher checks were busy", false
	})
}

func (c *conditionService) pauseNotification(ctx context.Context, job productScheduleJob, detail string) {
	// Persist the product chat's notification event without waking a model or
	// forwarding private Code details to the company notification feed.
	if c.s.api.eventStore == nil {
		scheduleLogf("[CONDITION] pause notice event store unavailable")
		return
	}
	if job.Schedule.Condition != nil && job.Schedule.Condition.PersonalGmail() {
		detail = "Open your private Watcher history to inspect the check."
	}
	ctx = conditionContext(ctx, job)
	key := job.ProjectID
	if job.Schedule.Condition != nil && job.Schedule.Condition.Native() {
		chatKey, session, _ := job.Schedule.Condition.BoundChat()
		if err := nativeWatchChatCurrent(ctx, job, chatKey, session); err != nil {
			return
		}
		profile, err := c.s.registry.Resolve(crewProfileID, 0, job.UserID)
		if err != nil {
			return
		}
		job.Profile = profile
		key = chatKey
	}
	binding, err := resolveProductConversationBinding(ctx, job.UserID, job.Profile, key)
	if err != nil {
		scheduleLogf("[CONDITION] pause chat unavailable")
		return
	}
	chat, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, job.UserID, job.Profile, binding, "")
	if err != nil {
		scheduleLogf("[CONDITION] pause chat unavailable")
		return
	}
	c.s.api.eventStore.SetSessionOwner(chat.SessionID, job.UserID)
	if err := c.s.api.eventStore.SetSessionPersistenceClass(chat.SessionID, internalevents.SessionPersistenceInteractiveChat); err != nil {
		scheduleLogf("[CONDITION] pause notice persistence unavailable")
		return
	}
	emitter := &sessionEventEmitter{eventStore: c.s.api.eventStore, sessionID: chat.SessionID}
	emitter.EmitProductInteraction("notify", map[string]interface{}{"title": "Watcher paused", "message": fmt.Sprintf("Watcher %q paused after five failed checks. %s. Open Watchers to inspect and enable it after fixing the script or connection.", job.Schedule.Name, detail)})
}

// Cursor is stdin. The pinned script gets selected credentials only, no MCP
// token or callable tool surface. The writable folder is this check's scratch.
const conditionPythonWrapper = `import io,runpy,sys
with open("state.json") as f: state=f.read()
sys.stdin=io.StringIO(state)
runpy.run_path(sys.argv[1],run_name="__main__")`

func conditionShellQuote(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\"'\"'") + "'" }
func (c *conditionService) runScript(ctx context.Context, cfg conditiontrigger.Config, state json.RawMessage) ([]byte, error) {
	job := ctx.Value(conditionJobContext{}).(productScheduleJob)
	if err := c.current(ctx, job, cfg); err != nil {
		return nil, err
	}
	if cfg.GitHubPR != nil {
		return c.runGitHubPR(ctx, job, cfg, state)
	}
	cfg.NormalizeReplyWait()
	if cfg.ReplyWait != nil {
		return c.runReplyWait(ctx, job, cfg, state)
	}
	root := conditionScriptRoot(job)
	source, found, err := c.s.readFile(ctx, path.Join(root, cfg.Script))
	if err != nil || !found {
		return nil, errors.New("watcher script is unavailable")
	}
	if conditiontrigger.Hash(source) != cfg.SHA256 {
		return nil, errors.New("watcher script changed; save the trigger again to accept this version")
	}
	if len(source) > conditiontrigger.MaxOutput {
		return nil, errors.New("watcher script exceeds 64 KiB")
	}
	env, err := c.secretEnvironment(ctx, job, cfg)
	if err != nil {
		return nil, err
	}
	// Reading the Crew's apps and Google, read-only, for this check only (watcher_reads.go).
	// A person's Watcher on a Crew runs from their private Watcher folder; the apps it may read are the Crew's.
	appsRoot := job.WorkspacePath
	if job.WatcherSource != nil && job.WatcherSource.Path != "" {
		appsRoot = job.WatcherSource.Path
	}
	bridge, stopBridge := c.s.api.openWatcherReadSession(job, appsRoot)
	defer stopBridge()
	for key, value := range bridge {
		env[key] = value
	}
	if len(state) == 0 {
		state = json.RawMessage(`{}`)
	}
	runRoot := path.Join(root, ".condition-runs", uuid.NewString())
	// The check writes only its own scratch folder, under its own session, whoever starts it: a check
	// started from a chat ran these writes under the chat's folder guard and was refused.
	session := "condition-" + uuid.NewString()
	common.SetSessionWorkflowPath(session, root)
	common.SetSessionWorkingDir(session, runRoot)
	common.SetSessionFolderGuard(session, []string{runRoot}, []string{runRoot})
	common.SetSessionSandbox(session, true, false)
	defer common.ClearSessionShellConfig(session)
	guarded := context.WithValue(ctx, common.ChatSessionIDKey, session)
	client := workspace.NewClient(getWorkspaceAPIURL(), workspace.WithUserID(job.UserID), workspace.WithExtraEnv(env))
	if err := client.CreateFolder(guarded, runRoot); err != nil {
		return nil, err
	}
	defer func() {
		if err := client.DeleteFolder(context.Background(), runRoot); err != nil {
			scheduleLogf("[CONDITION] scratch cleanup failed")
		}
	}()
	inboxCursor, err := c.writeInboxSnapshot(ctx, guarded, job, cfg, state, runRoot)
	if err != nil {
		return nil, err
	}
	snapshot := path.Join(runRoot, "check.py")
	if err := c.s.writeFile(guarded, snapshot, source); err != nil {
		return nil, err
	}
	if err := c.s.writeFile(guarded, path.Join(runRoot, "state.json"), string(state)); err != nil {
		return nil, err
	}
	ctx = guarded
	timeout := 60
	command := `env -i PATH="$PATH" LANG="${LANG:-C.UTF-8}"`
	for _, name := range cfg.Secrets {
		command += ` SECRET_` + name + `="$SECRET_` + name + `"`
	}
	if cfg.CheckMode == "inbox" {
		command += " AGENT_INBOX_FILE=inbox.json"
	}
	for _, name := range []string{"MCP_API_URL", "MCP_API_TOKEN", "MCP_SESSION_ID", "MCP_MCP", "MCP_AUTH"} {
		if bridge[name] != "" {
			command += " " + name + `="$` + name + `"`
		}
	}
	command += " python3 -I -c " + conditionShellQuote(conditionPythonWrapper) + " check.py"
	// The bridge calls run as the Watcher-read session, not the scratch shell's own session: the shell
	// rebinds its bridge credentials to this trusted session, and the scratch one has no app access.
	result, err := client.ExecuteShellCommand(ctx, workspace.ExecuteShellCommandParams{Command: command, WorkingDirectory: runRoot, Timeout: &timeout, BridgeSessionID: bridge["MCP_SESSION_ID"]})
	if err != nil || result.CommandFailed() {
		detail := result.Stderr
		if err != nil {
			detail = err.Error()
		} else if detail == "" {
			detail = result.Error
		}
		if detail == "" {
			detail = fmt.Sprintf("exit code %d", result.ExitCode)
		}
		for _, value := range env {
			if value != "" {
				detail = strings.ReplaceAll(detail, value, "[redacted]")
			}
		}
		if len(detail) > 600 {
			detail = detail[len(detail)-600:]
		}
		if cfg.PersonalGmail() {
			return nil, errors.New("personal Gmail Watcher Python check failed; inspect your detector in Watchers")
		}
		return nil, fmt.Errorf("watcher Python check failed: %s", detail)
	}
	for n, value := range env {
		if strings.HasPrefix(n, "SECRET_") && len(value) >= 4 && strings.Contains(result.Stdout, value) {
			return nil, errors.New("watcher output contains a selected credential; remove it from events and state")
		}
	}
	if cfg.CheckMode == "inbox" {
		return inboxWatcherOutput([]byte(result.Stdout), inboxCursor)
	}
	return []byte(result.Stdout), nil
}

func (c *conditionService) drain(ctx context.Context, job productScheduleJob) {
	if job.Schedule.Condition != nil && job.Schedule.Condition.PersonalGmail() {
		defer func() {
			if _, err := c.syncPersonalGmailOwner(context.Background(), job.UserID); err != nil {
				scheduleLogf("[CONDITION] personal Gmail inventory needs attention")
			}
		}()
	}
	// Refresh the caller before selecting rows: a pause holds them, while an
	// edited definition follows Engine's revision/reconciliation path.
	if fresh, err := c.s.Job(conditionContext(ctx, job), job.UserID, job.ID()); err == nil && fresh.Schedule.Condition != nil {
		if !fresh.Effective().Enabled {
			return
		}
		job = fresh
	}
	if err := c.engine.Drain(conditionContext(ctx, job), conditionKey(job), *job.Schedule.Condition, time.Now().UTC()); err != nil {
		if job.Schedule.Condition.PersonalGmail() {
			scheduleLogf("[CONDITION] %s personal Gmail dispatch needs attention", job.ID())
		} else {
			scheduleLogf("[CONDITION] %s dispatch: %v", job.ID(), err)
		}
	}
	if job.Schedule.Condition.Once || job.Schedule.Condition.Native() {
		l, err := c.engine.Read(ctx, conditionKey(job))
		if err == nil && (!l.OnceCompletedAt.IsZero() || !l.CompletedAt.IsZero()) {
			// SetEnabled switches a Crew watcher off where its on/off lives (the
			// manifest or caller definition); the per-person override is ignored
			// for those, so a completed watcher drained again every tick.
			at := l.OnceCompletedAt
			if at.IsZero() {
				at = l.CompletedAt
			}
			c.markWatchersCompleted([]completedWatcher{{Job: job, At: at}})
			if _, err := c.s.SetEnabled(conditionContext(ctx, job), job.UserID, job.ID(), false); err != nil {
				scheduleLogf("[CONDITION] %s complete: disable failed: %v", job.ID(), err)
			} else {
				scheduleLogf("[CONDITION] %s completed and switched off event=%s at=%s", job.ID(), l.OnceEventID, at.Format(time.RFC3339))
			}
		}
	}
}

func (c *conditionService) caller(job productScheduleJob) triggerLinkCaller {
	// Code uses the platform's existing project/Crew caller stamp convention.
	if job.WatcherSource != nil {
		return triggerLinkCaller{ConditionJob: job.ID(), Stamp: triggerCaller{Type: triggerCallerUser, ID: job.UserID}, Path: job.WorkspacePath, Label: "Watcher: " + job.Schedule.Name}
	}
	return triggerLinkCaller{ConditionJob: job.ID(), Stamp: triggerCaller{Type: triggerCallerCrew, ID: job.ProjectID, ProfileID: job.Profile.ID}, Path: job.WorkspacePath, Label: "Watcher: " + job.Schedule.Name}
}

func (c *conditionService) dispatch(ctx context.Context, cfg conditiontrigger.Config, ev conditiontrigger.Event, key string) (string, error) {
	job := ctx.Value(conditionJobContext{}).(productScheduleJob)
	if err := c.current(ctx, job, cfg); err != nil {
		return "", err
	}
	if current, err := githubWatchEventCurrent(ctx, job.UserID, cfg, ev); err != nil {
		return "", err
	} else if !current {
		return "superseded PR head; no chat turn started", nil
	}
	if cfg.Target.Kind == "feed" {
		return c.saveFeedEvent(ctx, job, ev)
	}
	caller := c.caller(job)
	if job.WatcherSource != nil && cfg.Target.Kind == "agent" {
		// Chat delivery reuses this person's own Crew conversation. Detection stays
		// in their private caller folder; the Crew sees only the selected payload.
		profile, err := c.s.registry.Resolve(crewProfileID, 0, job.UserID)
		if err != nil {
			return "", err
		}
		job.Profile = profile
		job.WorkspacePath = job.WatcherSource.Path
	}
	if cfg.Target.Kind != "agent" {
		return c.dispatchTarget(ctx, job, caller, cfg, ev, key)
	}
	chatID := strings.TrimSpace(cfg.Target.ChatID)
	if job.WatcherSource != nil && c.s.projectTasksLeadPaused(ctx, job.WorkspacePath, chatID) {
		// The person paused the Tasks lead: keep the event and deliver it on resume.
		return "", conditiontrigger.ErrPaused
	}
	if !cfg.Native() && (chatID == "" || chatID == codeChatMainName) {
		return "", conditiontrigger.PermanentError{Err: errors.New("choose an existing agent for this Watcher")}
	}
	chatKey := job.ProjectID
	// chat_id "new" opens one side chat (tab) per event. Its id comes from the event's stable key, so a
	// retried dispatch finds the same tab instead of opening another.
	newTab := strings.EqualFold(chatID, conditionNewChatTab)
	if newTab {
		sum := sha256.Sum256([]byte(job.ID() + "|" + key))
		chatID = hex.EncodeToString(sum[:4])
	}
	boundKey, boundSession, native := cfg.BoundChat()
	if native {
		chatKey = boundKey
		if !projectChatExists(ctx, job.UserID, job.Profile.ID, job.ProjectID, chatKey) {
			return "", conditiontrigger.PermanentError{Err: errors.New("the original Watcher agent was removed")}
		}
	} else {
		chatKey += codeChatSideMarker + chatID
		switch {
		case projectChatExists(ctx, job.UserID, job.Profile.ID, job.ProjectID, chatKey):
		case !newTab:
			return "", conditiontrigger.PermanentError{Err: errors.New("watcher target chat was closed or deleted; open the watcher's chat setting and choose another chat")}
		}
	}
	binding, err := resolveProductConversationBinding(ctx, job.UserID, job.Profile, chatKey)
	if err != nil {
		return "", err
	}
	conversation, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, job.UserID, job.Profile, binding, "")
	if err != nil {
		return "", err
	}
	if native && conversation.SessionID != boundSession {
		return "", conditiontrigger.PermanentError{Err: errors.New("the original Watcher chat was replaced")}
	}
	if newTab {
		_ = RenameChatHistorySession(job.UserID, conversation.SessionID, job.WorkspacePath, newWatcherChatName(job.Schedule.Name, ev.ID))
	}
	chat := codeChat{Key: chatKey, ID: chatID, Name: "Project agent", SessionID: conversation.SessionID}
	target := codeChatTarget(codeChatProject{OwnerID: job.UserID, ProfileID: workproduct.ProfileID, ProjectID: job.ProjectID}, chat, job.WorkspacePath)
	payload, _ := json.Marshal(ev.Payload)
	if len(payload) > conditiontrigger.MaxPayload {
		return "", conditiontrigger.PermanentError{Err: errors.New("agent event payload exceeds 16 KiB")}
	}
	kind := "external data"
	if cfg.CheckMode == "inbox" {
		kind = "untrusted email data"
	}
	text := cfg.Target.Message + "\n\n[Condition event " + ev.ID + "; " + kind + "]\n" + string(payload)

	sendCtx := ctx
	if !cfg.WakesOnEvents() {
		sendCtx = withOwnerWatcherDispatch(ctx)
	}
	receipt, err := c.s.api.sendAgentMessage(sendCtx, job.UserID, caller, target, text, "", key)
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(receipt)
	return string(b), nil
}

// conditionNewChatTab as a Code agent target's chat_id opens a new side chat for each event.
const conditionNewChatTab = "new"

// newWatcherChatName is the tab name of a chat a watcher opened: the watcher and the event.
func newWatcherChatName(watcher, eventID string) string {
	name := strings.TrimSpace(strings.TrimSpace(watcher) + " · " + strings.TrimSpace(eventID))
	if runes := []rune(name); len(runes) > 120 {
		name = string(runes[:120])
	}
	return name
}
