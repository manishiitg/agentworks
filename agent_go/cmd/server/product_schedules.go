package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	virtualtools "github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/virtual-tools"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/schedulerstate"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowtypes"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	mcpagent "github.com/manishiitg/mcpagent/agent"
)

const productScheduleJobPrefix = "product:"
const projectScheduleJobPrefix = "product-project:"
const productScheduleStateFile = "product-schedules.json"

// productScheduleUserState is one user's bookkeeping for one schedule.
type productScheduleUserState struct {
	Watcher *conditionCallerDefinition `json:"watcher,omitempty"`
	// WatcherCompletedAt says a one-time or native watcher's ledger is complete, which is final. Lists of active
	// watchers skip it here instead of opening every finished ledger to find that out.
	WatcherCompletedAt string `json:"watcher_completed_at,omitempty"`
	// Enabled overrides the product's default when set.
	Enabled *bool `json:"enabled,omitempty"`
	// CadenceHours overrides a cadence schedule's interval for this person (for example Organize Brain every 72h
	// instead of weekly, PLAT-618). Ignored for cron and one-time schedules.
	CadenceHours *int `json:"cadence_hours,omitempty"`
	// Messages replaces the schedule's messages for this person.
	Messages []string `json:"messages,omitempty"`
	// ActivatedAt is the persisted first-seen baseline for legacy/built-in
	// cron definitions that predate Schedule.CreatedAt.
	ActivatedAt string `json:"activated_at,omitempty"`
	LastRunAt   string `json:"last_run_at,omitempty"`
	// LastAttemptAt is when a run last started, successful or not; with
	// ConsecutiveFailures it feeds the retry backoff (a failed check-in must
	// not re-fire on every tick because only success moves LastRunAt).
	LastAttemptAt string `json:"last_attempt_at,omitempty"`
	LastStatus    string `json:"last_status,omitempty"`
	LastError     string `json:"last_error,omitempty"`
	// LastErrorReconnect: the last error is a sign-in or permission problem that a reconnect fixes (#8890).
	LastErrorReconnect  bool   `json:"last_error_reconnect,omitempty"`
	LastSessionID       string `json:"last_session_id,omitempty"`
	LastDurationMs      *int64 `json:"last_duration_ms,omitempty"`
	RunCount            int    `json:"run_count,omitempty"`
	ConsecutiveFailures int    `json:"consecutive_failures,omitempty"`
}

// productScheduleJob is one (profile, schedule, user) triple.
type productScheduleJob struct {
	WatcherSource *conditionSource
	UserID        string
	// CrewOwner is the owner of the Crew whose manifest holds this schedule. UserID differs from it only for a
	// Team member's own chat schedule, which runs as that member.
	CrewOwner         string
	GuestCallerID     string // a non-owner's call: the turn runs as their guest
	RunAsOwner        bool   // a typed function: the turn keeps the owner's authority although another person called
	PinRunMode        bool   // the call asked for Run mode (an owner testing as another caller)
	Profile           agentprofiles.Profile
	Schedule          productschedule.Schedule
	State             productScheduleUserState
	ProjectID         string
	ProjectTitle      string
	ProjectCaller     *triggerCaller
	ProjectCallerPath string
	// ConversationKey narrows an isolated run's conversation to one calling
	// person (a cross-owner Crew call); empty keeps one per schedule/trigger.
	ConversationKey string
	// AgentName: Schedule.ChatKey is a named Crew agent that is created when missing.
	AgentName      string
	WorkspacePath  string
	ManifestPath   string
	AutomationKind string
	// ManifestActivatedAt migrates legacy project schedules that have no
	// per-schedule CreatedAt without moving their first occurrence to each
	// scheduler tick.
	ManifestActivatedAt time.Time
}

// ID is the job id exposed through /api/scheduler/jobs.
func (j productScheduleJob) ID() string {
	if j.ProjectID != "" {
		return projectScheduleJobID(j.Profile.ID, j.ProjectID, j.Schedule.ID)
	}
	return productScheduleJobID(j.Profile.ID, j.Schedule.ID)
}

// Effective returns the schedule with the user's enable override applied.
func (j productScheduleJob) Effective() productschedule.Schedule {
	s := j.Schedule
	if j.ProjectID == "" && j.State.Enabled != nil {
		s.Enabled = *j.State.Enabled
	}
	if j.State.CadenceHours != nil && *j.State.CadenceHours > 0 && s.CadenceHours > 0 {
		s.CadenceHours = *j.State.CadenceHours
	}
	if j.ProjectID == "" && len(j.State.Messages) > 0 {
		s.Messages = append([]string(nil), j.State.Messages...)
	}
	return s
}

func (j productScheduleJob) lastRun() time.Time     { return parseRFC3339OrZero(j.State.LastRunAt) }
func (j productScheduleJob) lastAttempt() time.Time { return parseRFC3339OrZero(j.State.LastAttemptAt) }

func (j productScheduleJob) activatedAt() time.Time {
	if activated := parseRFC3339OrZero(j.State.ActivatedAt); !activated.IsZero() {
		return activated
	}
	if created := parseRFC3339OrZero(j.Schedule.CreatedAt); !created.IsZero() {
		return created
	}
	return j.ManifestActivatedAt
}

func parseRFC3339OrZero(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func productScheduleJobID(profileID, scheduleID string) string {
	return productScheduleJobPrefix + strings.TrimSpace(profileID) + ":" + strings.TrimSpace(scheduleID)
}

func projectScheduleJobID(profileID, projectID, scheduleID string) string {
	return projectScheduleJobPrefix + strings.TrimSpace(profileID) + ":" + strings.TrimSpace(projectID) + ":" + strings.TrimSpace(scheduleID)
}

func parseProjectScheduleJobID(id string) (profileID, projectID, scheduleID string, ok bool) {
	if !strings.HasPrefix(id, projectScheduleJobPrefix) {
		return "", "", "", false
	}
	parts := strings.Split(strings.TrimPrefix(id, projectScheduleJobPrefix), ":")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

// parseProductScheduleJobID splits "product:<profile>:<schedule>".
func parseProductScheduleJobID(id string) (profileID, scheduleID string, ok bool) {
	if !strings.HasPrefix(id, productScheduleJobPrefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(id, productScheduleJobPrefix)
	i := strings.LastIndex(rest, ":")
	if i <= 0 || i == len(rest)-1 {
		return "", "", false
	}
	return rest[:i], rest[i+1:], true
}

func productScheduleStatePath(userID string) string {
	return filepath.ToSlash(filepath.Join(chatHistoryRoot(userID), productScheduleStateFile))
}

func productScheduleStateKey(profileID, scheduleID string) string {
	return strings.TrimSpace(profileID) + "/" + strings.TrimSpace(scheduleID)
}

func projectScheduleStateKey(profileID, projectID, scheduleID string) string {
	return strings.TrimSpace(profileID) + "/" + strings.TrimSpace(projectID) + "/" + strings.TrimSpace(scheduleID)
}

func scheduleStateKey(job productScheduleJob) string {
	if job.ProjectID != "" {
		return projectScheduleStateKey(job.Profile.ID, job.ProjectID, job.Schedule.ID)
	}
	return productScheduleStateKey(job.Profile.ID, job.Schedule.ID)
}

// ProjectActionDispatcher resolves callers and executes project actions.
// SchedulerService alone owns their clock; this dispatcher owns conversation delivery.
type ProjectActionDispatcher struct {
	// automationTurnRunner replaces only the model boundary in trigger-path regression checks.
	automationTurnRunner func(context.Context, map[string]interface{}, string, string) (internalSessionTurnResult, error)

	api      *StreamingAPI
	registry *agentprofiles.Registry

	// users lists the user ids that may have product schedules; swapped in tests.
	users func(product string) []string
	// sinceInteractive is how long ago a user last used the product; nil
	// means the quiet rule never holds a run back on the platform.
	sinceInteractive func(userID string, profile agentprofiles.Profile) time.Duration
	// readFile / writeFile back the per-user state file; swapped in tests.
	readFile  func(context.Context, string) (string, bool, error)
	writeFile func(context.Context, string, string) error
	// crewAvailability backs the CreateCrewProject availability checks; nil
	// selects the live MCP/secret lookups, and tests swap individual probes.
	crewAvailability *crewCreationAvailability

	mu      sync.Mutex
	running map[string]*productScheduleRun // key: userID + "\x1f" + job id
	// conversations holds one claim per live automation conversation, so two
	// turns never interleave in the same conversation. Key: userID + "\x1f" +
	// conversation key. s.running stays per job for Running/Stop lookups.
	conversations map[string]bool
	// heldConversation reports a conversation as busy without a claim, so
	// deliveries queue instead of starting a live agent turn; tests only.
	heldConversation func(convKey string) bool
	// queued holds accepted deliveries waiting their turn, FIFO per conversation key.
	queued map[string][]productScheduleQueuedRun
	// deferred holds the quiet-rule reason for jobs currently held back, so
	// the UI can say "waiting for a quiet moment" instead of showing nothing.
	deferred   map[string]string
	stateMu    sync.Mutex
	conditions *conditionService
}

// productInteractions is the shared record of who last used which product;
// the product chat handlers stamp it and the quiet rule reads it.
var productInteractions = newProductInteractionTracker()

type productScheduleRun struct {
	SessionID string
	StartedAt time.Time
	cancel    context.CancelFunc
	// True only when this invocation minted the resolved session identity.
	ownsSession bool
	// Keep the conversation claimed until Stop has closed its native runtime.
	stopDone chan struct{}
}

// NewProjectActionDispatcher wires the service to the live profile registry.
func NewProjectActionDispatcher(api *StreamingAPI, registry *agentprofiles.Registry) *ProjectActionDispatcher {
	svc := &ProjectActionDispatcher{api: api, registry: registry, running: map[string]*productScheduleRun{}, deferred: map[string]string{}, conversations: map[string]bool{}, queued: map[string][]productScheduleQueuedRun{}}
	svc.users = usersWithProduct
	svc.readFile = readFileFromWorkspace
	svc.writeFile = writeFileToWorkspace
	svc.sinceInteractive = func(userID string, profile agentprofiles.Profile) time.Duration {
		return productInteractions.SinceInteractive(context.Background(), userID, profile.Product)
	}
	return svc
}

func (s *ProjectActionDispatcher) setDeferred(userID, jobID, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deferred == nil {
		s.deferred = map[string]string{}
	}
	key := userID + "\x1f" + jobID
	if reason == "" {
		delete(s.deferred, key)
		return
	}
	s.deferred[key] = reason
}

// pruneDeferred forgets held-back reasons for schedules not in live.
func (s *ProjectActionDispatcher) pruneDeferred(live map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.deferred {
		if !live[key] {
			delete(s.deferred, key)
		}
	}
}

func (s *ProjectActionDispatcher) deferredReason(userID, jobID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deferred[userID+"\x1f"+jobID]
}

// usersWithProduct lists the users a product's schedules run for: every
// enabled directory user whose product access includes it, or the single
// local user when the server is not multi-user.
func usersWithProduct(product string) []string {
	if !IsMultiUserMode() {
		return []string{GetDefaultUserID()}
	}
	dir, err := loadUserDirectory()
	if err != nil || dir == nil {
		return nil
	}
	var out []string
	for i := range dir.Users {
		rec := &dir.Users[i]
		if rec.Disabled || strings.TrimSpace(rec.ID) == "" {
			continue
		}
		if userAccessAllowsProduct(accessForRecord(rec), product) {
			out = append(out, rec.ID)
		}
	}
	sort.Strings(out)
	return out
}

func userAccessAllowsProduct(acc UserAccess, product string) bool {
	if acc.Disabled {
		return false
	}
	if sharedUserProduct(product) {
		return productEnabled(product)
	}
	if adminOnlyProduct(product) && !acc.Admin {
		return false
	}
	if !acc.ProductsRestricted {
		return true
	}
	for _, p := range acc.Products {
		if strings.EqualFold(strings.TrimSpace(p), strings.TrimSpace(product)) {
			return true
		}
	}
	return false
}

func productAccessName(profile agentprofiles.Profile) string {
	if name := strings.TrimSpace(profile.Product); name != "" {
		return name
	}
	return strings.TrimSpace(profile.ID)
}

// profilesWithSchedules returns the built-in profiles that declare schedules.
func (s *ProjectActionDispatcher) profilesWithSchedules() []agentprofiles.Profile {
	if s.registry == nil {
		return nil
	}
	var out []agentprofiles.Profile
	for _, p := range s.registry.List("") {
		if p.BuiltIn && len(p.Schedules) > 0 {
			out = append(out, p)
		}
	}
	return out
}

func (s *ProjectActionDispatcher) profilesWithProjectSchedules() []agentprofiles.Profile {
	if s.registry == nil {
		return nil
	}
	var out []agentprofiles.Profile
	for _, p := range s.registry.List("") {
		if p.BuiltIn && p.UIPanels.Schedules && strings.EqualFold(strings.TrimSpace(p.Runtime.Conversation.Mode), agentprofiles.ConversationModeKeyed) {
			out = append(out, p)
		}
	}
	return out
}

func (s *ProjectActionDispatcher) projectJobsForUser(ctx context.Context, userID string, profile agentprofiles.Profile, states map[string]productScheduleUserState) ([]productScheduleJob, error) {
	return s.projectJobsForUserFiltered(ctx, userID, profile, states, "", "")
}

func (s *ProjectActionDispatcher) projectJobsForUserFiltered(ctx context.Context, userID string, profile agentprofiles.Profile, states map[string]productScheduleUserState, workspaceFilter, projectIDFilter string) ([]productScheduleJob, error) {
	ctx = crewroot.EnsureReadResolver(ctx, fsutil.WorkspaceDocsRoot())
	// The user's own projects root and, for a Crew, the Crew/ shared root (PLAT-442 step 4): a migrated Crew's
	// schedules must keep firing for its owner.
	store := defaultProductProjectStore()
	paths, exists, err := listProjectManifestPaths(ctx, store, userID, profile)
	if err != nil || !exists {
		return nil, err
	}
	workspaceFilter = strings.TrimRight(strings.TrimSpace(workspaceFilter), "/")
	projectIDFilter = strings.TrimSpace(projectIDFilter)
	var jobs []productScheduleJob
	for _, candidate := range paths {
		candidateDir := strings.TrimRight(filepath.ToSlash(filepath.Dir(candidate)), "/")
		if workspaceFilter != "" && candidateDir != workspaceFilter {
			continue
		}
		if projectIDFilter != "" && isProjectProfileID(profile.ID) {
			if rec, found := defaultProjectOwners().sharedRootRecord(filepath.Base(candidateDir)); found && rec.ProjectID != "" && rec.ProjectID != projectIDFilter {
				continue
			}
		}
		raw, found, readErr := store.read(ctx, candidate)
		if readErr != nil {
			log.Printf("[SCHEDULES] skipping project manifest=%q: %v", candidate, readErr)
			continue
		}
		if !found {
			continue
		}
		var manifest productProjectManifest
		if err := json.Unmarshal([]byte(raw), &manifest); err != nil || manifest.Product != profile.ID || strings.TrimSpace(manifest.ID) == "" {
			continue
		}
		manifestActivatedAt := parseRFC3339OrZero(manifest.UpdatedAt)
		if manifestActivatedAt.IsZero() {
			manifestActivatedAt = parseRFC3339OrZero(manifest.CreatedAt)
		}
		runtimePath := candidate
		if isProjectProfileID(profile.ID) {
			runtimePath = projectRuntimeManifestPath(profile.ID, filepath.ToSlash(filepath.Dir(candidate)))
			if runtimeRaw, runtimeFound, runtimeErr := s.readFile(ctx, runtimePath); runtimeErr != nil {
				log.Printf("[SCHEDULES] skipping project runtime=%q: %v", runtimePath, runtimeErr)
				continue
			} else if runtimeFound {
				var runtimeManifest productProjectManifest
				if err := json.Unmarshal([]byte(runtimeRaw), &runtimeManifest); err != nil {
					log.Printf("[SCHEDULES] skipping project %s for %s: runtime manifest: %v", manifest.ID, userID, err)
					continue
				}
				manifest.Schedules = runtimeManifest.Schedules
				manifest.Triggers = runtimeManifest.Triggers
				manifest.SharedKnowledgebase = runtimeManifest.SharedKnowledgebase
				manifest.KnowledgebaseMode = runtimeManifest.KnowledgebaseMode
				manifest.BrainAccess = runtimeManifest.BrainAccess
				manifest.KnowledgebaseContractHistory = runtimeManifest.KnowledgebaseContractHistory
				manifest.Capabilities = runtimeManifest.Capabilities
				if runtimeUpdatedAt := parseRFC3339OrZero(runtimeManifest.UpdatedAt); !runtimeUpdatedAt.IsZero() {
					manifestActivatedAt = runtimeUpdatedAt
				} else if runtimeCreatedAt := parseRFC3339OrZero(runtimeManifest.CreatedAt); !runtimeCreatedAt.IsZero() {
					manifestActivatedAt = runtimeCreatedAt
				}
			}
		}
		if isProjectProfileID(profile.ID) {
			// One Crew's bad timers skip only that Crew, never the person's other schedules.
			if err := loadCrewTimerActions(ctx, filepath.ToSlash(filepath.Dir(runtimePath)), &manifest); err != nil {
				log.Printf("[SCHEDULES] skipping project %s for %s: %v", manifest.ID, userID, err)
				continue
			}
		}
		if err := productschedule.ValidateAll(manifest.Schedules); err != nil {
			log.Printf("[SCHEDULES] skipping project %s for %s: schedules: %v", manifest.ID, userID, err)
			continue
		}
		for _, sched := range manifest.Schedules {
			// Retire generated digest timers at discovery, before both cron dispatch and Run now.
			// Do not rewrite stored schedules or touch personal jobs with the same name.
			if isProjectProfileID(profile.ID) && retiredTeamDigestTimer(sched) {
				logOnChangeEvery("retired_digest:"+manifest.ID+":"+sched.ID, logOnChangeSteady, "[TEAM_DIGEST] event=schedule_skipped project=%s schedule=%s reason=scheduler_retired", manifest.ID, sched.ID)
				continue
			}
			runAs, jobStates := userID, states
			if member := strings.TrimSpace(sched.RunAs); member != "" && member != userID {
				// A Team member's own chat schedule runs as them and keeps its clock in their state.
				memberStates, stateErr := s.loadState(ctx, member)
				if stateErr != nil {
					log.Printf("[SCHEDULES] skipping schedule %s of %s: %v", sched.ID, manifest.ID, stateErr)
					continue
				}
				runAs, jobStates = member, memberStates
			}
			job := productScheduleJob{
				UserID: runAs, CrewOwner: userID, Profile: profile, Schedule: sched,
				ProjectID: manifest.ID, ProjectTitle: manifest.displayTitle(),
				WorkspacePath: filepath.ToSlash(filepath.Dir(candidate)), ManifestPath: runtimePath,
				ManifestActivatedAt: manifestActivatedAt,
			}
			job.State = jobStates[scheduleStateKey(job)]
			jobs = append(jobs, job)
		}
	}
	return jobs, nil
}

func (s *ProjectActionDispatcher) loadState(ctx context.Context, userID string) (map[string]productScheduleUserState, error) {
	content, exists, err := s.readFile(ctx, productScheduleStatePath(userID))
	if err != nil {
		return nil, err
	}
	out := map[string]productScheduleUserState{}
	if !exists || strings.TrimSpace(content) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(content), &out); err != nil {
		return nil, fmt.Errorf("parse %s: %w", productScheduleStateFile, err)
	}
	return out, nil
}

// JobsForUser lists every product schedule visible to one user.
func (s *ProjectActionDispatcher) JobsForUser(ctx context.Context, userID string) ([]productScheduleJob, error) {
	return s.jobsForUserFiltered(ctx, userID, "", "")
}

// JobsForUserProject lists the caller's project schedules for a single project ID
// without reading manifests and schedule stores for every other project.
func (s *ProjectActionDispatcher) JobsForUserProject(ctx context.Context, userID, projectID string) ([]productScheduleJob, error) {
	return s.jobsForUserFiltered(ctx, userID, "", strings.TrimSpace(projectID))
}

func (s *ProjectActionDispatcher) jobsForUserFiltered(ctx context.Context, userID, workspaceFilter, projectIDFilter string) ([]productScheduleJob, error) {
	if s == nil || strings.TrimSpace(userID) == "" {
		return nil, nil
	}
	workspaceFilter = strings.TrimRight(strings.TrimSpace(workspaceFilter), "/")
	projectIDFilter = strings.TrimSpace(projectIDFilter)
	var jobs []productScheduleJob
	var states map[string]productScheduleUserState
	if workspaceFilter == "" && projectIDFilter == "" {
		for _, profile := range s.profilesWithSchedules() {
			if !containsUserID(s.users(productAccessName(profile)), userID) {
				continue
			}
			if states == nil {
				var err error
				if states, err = s.loadState(ctx, userID); err != nil {
					return nil, err
				}
			}
			for _, sched := range profile.Schedules {
				jobs = append(jobs, productScheduleJob{
					UserID:   userID,
					Profile:  profile,
					Schedule: sched,
					State:    states[productScheduleStateKey(profile.ID, sched.ID)],
				})
			}
		}
	}
	for _, profile := range s.profilesWithProjectSchedules() {
		if !containsUserID(s.users(productAccessName(profile)), userID) {
			continue
		}
		if states == nil {
			var err error
			if states, err = s.loadState(ctx, userID); err != nil {
				return nil, err
			}
		}
		projectJobs, err := s.projectJobsForUserFiltered(ctx, userID, profile, states, workspaceFilter, projectIDFilter)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, projectJobs...)
	}
	if states == nil {
		var err error
		states, err = s.loadState(ctx, userID)
		if err != nil {
			return nil, err
		}
	}
	for _, job := range conditionCallerJobs(userID, states) {
		jobWorkspace := job.WorkspacePath
		if job.WatcherSource != nil && strings.TrimSpace(job.WatcherSource.Path) != "" {
			jobWorkspace = job.WatcherSource.Path
		}
		if workspaceFilter != "" && strings.TrimRight(jobWorkspace, "/") != workspaceFilter {
			continue
		}
		if projectIDFilter != "" && job.ProjectID != projectIDFilter {
			continue
		}
		jobs = append(jobs, job)
	}
	return jobs, nil
}

func containsUserID(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// JobsForBuilderWorkspace narrows JobsForBuilder to one project workspace when
// workspaceFilter is non-empty, avoiding scanning every other project on the server
// (e.g. from the Crew side panel's schedules section).
func (s *ProjectActionDispatcher) JobsForBuilderWorkspace(ctx context.Context, userID, workspaceFilter string) ([]productScheduleJob, error) {
	workspaceFilter = strings.TrimRight(strings.TrimSpace(workspaceFilter), "/")
	if workspaceFilter == "" {
		return s.JobsForBuilder(ctx, userID)
	}
	all, err := s.jobsForUserFiltered(ctx, userID, workspaceFilter, "")
	if err != nil {
		return nil, err
	}
	var jobs []productScheduleJob
	for _, job := range all {
		if crewScheduleVisibleTo(job, userID) {
			jobs = append(jobs, job)
		}
	}
	if owner, ok := crewProjectOwnerID(workspaceFilter); ok && owner != "" && owner != userID {
		if projectID := crewProjectIDForWorkspace(workspaceFilter); crewCollaboratorRestricted(projectID, userID) {
			logCollaboratorViewRefusal(projectID, "", userID, "schedules", "not_maintainer")
			return jobs, nil
		}
		var teamSet *crewCallerTeamProjectSet
		if !IsLocalMode() {
			teamSet = buildCrewCallerTeamProjectSet(userID)
		}
		if crewIsCoOwnerWithTeamSet(workspaceFilter, userID, teamSet) {
			other, err := s.jobsForUserFiltered(ctx, owner, workspaceFilter, "")
			if err != nil {
				log.Printf("[SCHEDULES] skipping the project owner's schedules for a Team member: %v", err)
			} else {
				for _, job := range other {
					workspace := job.WorkspacePath
					if job.WatcherSource != nil {
						workspace = job.WatcherSource.Path
					}
					if job.ProjectID != "" && isProjectProfileID(job.Profile.ID) && crewIsCoOwnerWithTeamSet(workspace, userID, teamSet) && crewScheduleVisibleTo(job, userID) {
						jobs = append(jobs, job)
					}
				}
			}
		}
	}
	return jobs, nil
}

// UI and Builder discovery include co-owned project configuration. The scheduler
// itself keeps JobsForUser, so sharing a project never schedules a second copy.
func (s *ProjectActionDispatcher) JobsForBuilder(ctx context.Context, userID string) ([]productScheduleJob, error) {
	all, err := s.JobsForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	var jobs []productScheduleJob
	for _, job := range all {
		if crewScheduleVisibleTo(job, userID) {
			jobs = append(jobs, job)
		}
	}
	records, err := defaultProjectOwners().All()
	if err != nil {
		return nil, err
	}
	var teamSet *crewCallerTeamProjectSet
	if !IsLocalMode() {
		teamSet = buildCrewCallerTeamProjectSet(userID)
	}
	owners := map[string]bool{}
	for _, record := range records {
		if crewIsCoOwnerWithTeamSet(firstNonEmptyTrimmed(record.CanonicalRoot, workspaceref.SharedProjectPath(record.Folder)), userID, teamSet) {
			owners[record.OwnerID] = true
		}
	}
	for owner := range owners {
		other, err := s.JobsForUser(ctx, owner)
		if err != nil {
			// A Team member's own list must not fail because one owner's records could not be read for them.
			log.Printf("[SCHEDULES] skipping the project owner's schedules for a Team member: %v", err)
			continue
		}
		for _, job := range other {
			workspace := job.WorkspacePath
			if job.WatcherSource != nil {
				workspace = job.WatcherSource.Path
			}
			if job.ProjectID != "" && isProjectProfileID(job.Profile.ID) && crewIsCoOwnerWithTeamSet(workspace, userID, teamSet) && crewScheduleVisibleTo(job, userID) {
				jobs = append(jobs, job)
			}
		}
	}
	return jobs, nil
}

func (s *ProjectActionDispatcher) projectBuilderOwner(ctx context.Context, caller, profileID, projectID string) (string, error) {
	if !isProjectProfileID(profileID) {
		return caller, nil
	}
	if s.registry == nil {
		return "", fmt.Errorf("product profiles are unavailable")
	}
	profile, err := s.registry.Resolve(profileID, 0, caller)
	if err != nil {
		return "", err
	}
	project, err := resolveCrewProjectBinding(ctx, caller, profile, projectID, "")
	if err != nil {
		return "", err
	}
	if !project.OwnedByCaller {
		return "", fmt.Errorf("Only a project owner can change its schedules")
	}
	return project.OwnerID, nil
}

// Job finds one product schedule for a user by job id.
func (s *ProjectActionDispatcher) Job(ctx context.Context, userID, jobID string) (productScheduleJob, error) {
	profileID, scheduleID, ok := parseProductScheduleJobID(jobID)
	projectID := ""
	if projectProfileID, parsedProjectID, projectScheduleID, projectOK := parseProjectScheduleJobID(jobID); projectOK {
		profileID, projectID, scheduleID, ok = projectProfileID, parsedProjectID, projectScheduleID, true
	}
	if !ok {
		return productScheduleJob{}, fmt.Errorf("not a product schedule id: %q", jobID)
	}
	caller := userID
	if projectID != "" {
		if owner, ownerErr := s.projectBuilderOwner(ctx, userID, profileID, projectID); ownerErr == nil {
			userID = owner
		}
	}
	jobs, err := s.JobsForUser(ctx, userID)
	if err != nil {
		return productScheduleJob{}, err
	}
	for _, j := range jobs {
		if j.Profile.ID == profileID && j.ProjectID == projectID && j.Schedule.ID == scheduleID {
			if projectID != "" && !crewScheduleVisibleTo(j, caller) {
				if j.Schedule.WorkflowID != "" {
					return productScheduleJob{}, fmt.Errorf("%s", crewWorkflowScheduleOwnerOnly)
				}
				return productScheduleJob{}, fmt.Errorf("This schedule belongs to someone else, so only they can see or change it. Make your own schedule in your chat, or ask them.")
			}
			return j, nil
		}
	}
	return productScheduleJob{}, fmt.Errorf("product schedule %s not found for this user", jobID)
}

// SetEnabled changes the shared project flag, or a personal profile override.
func (s *ProjectActionDispatcher) SetEnabled(ctx context.Context, userID, jobID string, enabled bool) (productScheduleJob, error) {
	job, err := s.Job(ctx, userID, jobID)
	if err != nil {
		return job, err
	}
	if job.ProjectID != "" && job.WatcherSource == nil {
		return s.UpdateProjectSchedule(ctx, userID, jobID, func(schedule *productschedule.Schedule) { schedule.Enabled = enabled })
	}
	if err := s.updateStateByKey(ctx, job.UserID, scheduleStateKey(job), func(st *productScheduleUserState) {
		// A person's watcher on a product keeps its definition, on/off
		// included, in their own state (Effective ignores the override).
		if job.WatcherSource != nil && st.Watcher != nil {
			st.Watcher.Schedule.Enabled = enabled
			return
		}
		st.Enabled = &enabled
	}); err != nil {
		return job, err
	}
	scheduleLogf("[CREW_SCHEDULE] actor=%s owner=%s project=%s job=%s action=update_state", GetUserIDFromContext(ctx), job.UserID, job.ProjectID, jobID)
	return s.Job(ctx, userID, jobID)
}

// projectManifestAnyOwner resolves a crew project under the caller first
// (with the usual legacy migration), then under whichever other owner
// holds it. The fallback is read-only: a reader's workflow run must never
// rewrite the owner's manifests, so legacy conversion is skipped there.
// A project ID present under two owners fails closed as ambiguous.
func (s *ProjectActionDispatcher) projectManifestAnyOwner(ctx context.Context, userID, profileID, projectID string) (agentprofiles.Profile, productConversationBinding, productProjectManifest, string, error) {
	failed := func(err error) (agentprofiles.Profile, productConversationBinding, productProjectManifest, string, error) {
		return agentprofiles.Profile{}, productConversationBinding{}, productProjectManifest{}, "", err
	}
	profile, binding, manifest, err := s.projectManifest(ctx, userID, profileID, projectID)
	if err == nil {
		owner := sanitizeUserIDForPath(userID)
		if projectOwner, ok := crewProjectOwnerID(binding.WorkspacePath); ok {
			owner = projectOwner
		}
		return profile, binding, manifest, owner, nil
	}
	firstErr := err
	if s.registry == nil {
		return failed(firstErr)
	}
	profile, resolveErr := s.registry.Resolve(profileID, 0, userID)
	if resolveErr != nil {
		return failed(firstErr)
	}
	if !profile.UIPanels.Schedules || !strings.EqualFold(strings.TrimSpace(profile.Runtime.Conversation.Mode), agentprofiles.ConversationModeKeyed) {
		return failed(firstErr)
	}
	want := strings.TrimSpace(projectID)
	var matchOwner string
	var matchBinding productConversationBinding
	var matchManifest productProjectManifest
	matched := false
	for _, owner := range crewProjectOwnerCandidates(userID) {
		binding, bindErr := resolveProductProjectBindingWithStore(ctx, owner, profile, want, defaultProductProjectStore())
		if bindErr != nil {
			continue
		}
		manifest, manifestErr := readCrewProjectManifests(ctx, profile.ID, binding.WorkspacePath)
		if manifestErr != nil || strings.TrimSpace(manifest.ID) != want {
			continue
		}
		ownerID, ok := crewProjectOwnerID(binding.WorkspacePath)
		if !ok {
			continue
		}
		if matched {
			return failed(fmt.Errorf("crew project %q is ambiguous", want))
		}
		matchOwner, matchBinding, matchManifest, matched = ownerID, binding, manifest, true
	}
	if !matched {
		return failed(firstErr)
	}
	return profile, matchBinding, matchManifest, matchOwner, nil
}

func (s *ProjectActionDispatcher) projectManifest(ctx context.Context, userID, profileID, projectID string) (agentprofiles.Profile, productConversationBinding, productProjectManifest, error) {
	if s.registry == nil {
		return agentprofiles.Profile{}, productConversationBinding{}, productProjectManifest{}, fmt.Errorf("product profiles are unavailable")
	}
	var ownerErr error
	userID, ownerErr = s.projectBuilderOwner(ctx, userID, profileID, projectID)
	if ownerErr != nil {
		return agentprofiles.Profile{}, productConversationBinding{}, productProjectManifest{}, ownerErr
	}
	profile, err := s.registry.Resolve(profileID, 0, userID)
	if err != nil {
		return agentprofiles.Profile{}, productConversationBinding{}, productProjectManifest{}, err
	}
	if !profile.UIPanels.Schedules || !strings.EqualFold(strings.TrimSpace(profile.Runtime.Conversation.Mode), agentprofiles.ConversationModeKeyed) {
		return agentprofiles.Profile{}, productConversationBinding{}, productProjectManifest{}, fmt.Errorf("profile %q does not support project schedules", profileID)
	}
	binding, err := resolveProductConversationBinding(ctx, userID, profile, projectID)
	if err != nil {
		return agentprofiles.Profile{}, productConversationBinding{}, productProjectManifest{}, err
	}
	metadataRaw, found, err := s.readFile(ctx, binding.ManifestPath)
	if err != nil || !found {
		if err == nil {
			err = fmt.Errorf("project manifest not found")
		}
		return agentprofiles.Profile{}, productConversationBinding{}, productProjectManifest{}, err
	}
	var metadata productProjectManifest
	if err := json.Unmarshal([]byte(metadataRaw), &metadata); err != nil {
		return agentprofiles.Profile{}, productConversationBinding{}, productProjectManifest{}, err
	}
	manifest := metadata
	if isProjectProfileID(profileID) {
		runtimePath := projectRuntimeManifestPath(profileID, binding.WorkspacePath)
		runtimeRaw, runtimeFound, runtimeErr := s.readFile(ctx, runtimePath)
		if runtimeErr != nil {
			return agentprofiles.Profile{}, productConversationBinding{}, productProjectManifest{}, runtimeErr
		}
		if !runtimeFound {
			legacy, conversionErr := workRuntimeManifestFromLegacy(metadataRaw)
			if conversionErr != nil {
				return agentprofiles.Profile{}, productConversationBinding{}, productProjectManifest{}, conversionErr
			}
			encoded, conversionErr := json.MarshalIndent(legacy, "", "  ")
			if conversionErr != nil {
				return agentprofiles.Profile{}, productConversationBinding{}, productProjectManifest{}, conversionErr
			}
			runtimeRaw = string(encoded) + "\n"
			if conversionErr := s.writeFile(ctx, runtimePath, runtimeRaw); conversionErr != nil {
				return agentprofiles.Profile{}, productConversationBinding{}, productProjectManifest{}, conversionErr
			}
			var metadataDocument map[string]interface{}
			if json.Unmarshal([]byte(metadataRaw), &metadataDocument) == nil {
				for _, key := range []string{"capabilities", "schedules", "triggers", "workflow_context_paths"} {
					delete(metadataDocument, key)
				}
				metadataDocument["updated_at"] = time.Now().UTC().Format(time.RFC3339)
				if encodedMetadata, encodeErr := json.MarshalIndent(metadataDocument, "", "  "); encodeErr == nil {
					_ = s.writeFile(ctx, binding.ManifestPath, string(encodedMetadata)+"\n")
				}
			}
		}
		var runtimeManifest productProjectManifest
		if err := json.Unmarshal([]byte(runtimeRaw), &runtimeManifest); err != nil {
			return agentprofiles.Profile{}, productConversationBinding{}, productProjectManifest{}, err
		}
		runtimeManifest.OwnerID = manifest.OwnerID
		if err := loadCrewEntryActions(ctx, filepath.ToSlash(filepath.Dir(runtimePath)), &runtimeManifest); err != nil {
			return agentprofiles.Profile{}, productConversationBinding{}, productProjectManifest{}, err
		}
		if err := loadCrewTimerActions(ctx, filepath.ToSlash(filepath.Dir(runtimePath)), &runtimeManifest); err != nil {
			return agentprofiles.Profile{}, productConversationBinding{}, productProjectManifest{}, err
		}
		manifest.Capabilities = runtimeManifest.Capabilities
		manifest.Schedules = runtimeManifest.Schedules
		manifest.Triggers = runtimeManifest.Triggers
		manifest.SharedKnowledgebase = runtimeManifest.SharedKnowledgebase
		manifest.KnowledgebaseMode = runtimeManifest.KnowledgebaseMode
		manifest.BrainAccess = runtimeManifest.BrainAccess
		manifest.KnowledgebaseContractHistory = runtimeManifest.KnowledgebaseContractHistory
		manifest.WorkflowContextPaths = runtimeManifest.WorkflowContextPaths
		binding.ManifestPath = runtimePath
	}
	return profile, binding, manifest, nil
}

var (
	productProjectManifestKnownKeys     = knownJSONFieldNames(reflect.TypeOf(productProjectManifest{}))
	productProjectCapabilitiesKnownKeys = knownJSONFieldNames(reflect.TypeOf(productProjectManifest{}.Capabilities))
)

// keepUnmodelledProjectManifestFields preserves any top-level or nested
// capabilities keys from previous that productProjectManifest does not model,
// so schedule and webhook updates never silently erase connection selections
// or other subsystem fields stored in workflow.json.
func keepUnmodelledProjectManifestFields(previous, written []byte) []byte {
	var before, after map[string]json.RawMessage
	if json.Unmarshal(previous, &before) != nil || json.Unmarshal(written, &after) != nil {
		return written
	}
	kept := false
	for key, value := range before {
		if key == "schedules" || productProjectManifestKnownKeys[key] {
			continue
		}
		if _, exists := after[key]; !exists {
			after[key] = value
			kept = true
		}
	}
	if prevCapsRaw, ok := before["capabilities"]; ok {
		var prevCaps map[string]json.RawMessage
		if json.Unmarshal(prevCapsRaw, &prevCaps) == nil {
			afterCaps := map[string]json.RawMessage{}
			if afterCapsRaw, exists := after["capabilities"]; exists {
				if json.Unmarshal(afterCapsRaw, &afterCaps) != nil {
					afterCaps = nil
				}
			}
			if afterCaps != nil {
				capsKept := false
				for key, value := range prevCaps {
					if productProjectCapabilitiesKnownKeys[key] {
						continue
					}
					if _, exists := afterCaps[key]; !exists {
						afterCaps[key] = value
						capsKept = true
					}
				}
				if capsKept {
					if mergedCaps, err := json.Marshal(afterCaps); err == nil {
						after["capabilities"] = mergedCaps
						kept = true
					}
				}
			}
		}
	}
	if !kept {
		return written
	}
	merged, err := json.MarshalIndent(after, "", "  ")
	if err != nil {
		return written
	}
	return merged
}

// workflowManifestNeedsLegacyCleanup reports whether a Crew workflow.json still
// contains inline schedules, triggers, or legacy product.json fields that need
// stripping. Modern projects store schedules in schedules.json and webhooks in
// webhooks.json, so schedule/webhook saves should not rewrite workflow.json.
func workflowManifestNeedsLegacyCleanup(previous []byte, hasTitle bool) bool {
	var doc map[string]json.RawMessage
	if json.Unmarshal(previous, &doc) != nil || doc == nil {
		return true
	}
	for _, legacyKey := range []string{"schedules", "triggers", "product", "title", "description", "session_id"} {
		if _, exists := doc[legacyKey]; exists {
			return true
		}
	}
	if hasTitle {
		var label string
		_ = json.Unmarshal(doc["label"], &label)
		if strings.TrimSpace(label) == "" {
			return true
		}
	}
	if capsRaw, exists := doc["capabilities"]; exists {
		var caps map[string]json.RawMessage
		if json.Unmarshal(capsRaw, &caps) == nil {
			if _, hasLegacy := caps["workflow_context_paths"]; hasLegacy {
				return true
			}
		}
	}
	return false
}

func (s *ProjectActionDispatcher) writeProjectManifest(ctx context.Context, binding productConversationBinding, manifest productProjectManifest) error {
	if isProjectProfileID(manifest.Product) || isCrewProjectPath(binding.WorkspacePath) {
		if err := saveCrewEntryActions(ctx, filepath.ToSlash(filepath.Dir(binding.ManifestPath)), manifest); err != nil {
			return err
		}
		manifest.Triggers = nil
	}
	if err := saveCrewTimerActions(ctx, filepath.ToSlash(filepath.Dir(binding.ManifestPath)), manifest); err != nil {
		return err
	}
	// Timers have one saved record; the manifest carries only the read projection.
	manifest.Schedules = nil
	lock := productConversationRegistryMutex(binding.ManifestPath)
	lock.Lock()
	defer lock.Unlock()

	previous, previousExists, readErr := s.readFile(ctx, binding.ManifestPath)
	if readErr != nil {
		return readErr
	}
	isWorkflowManifest := filepath.Base(filepath.FromSlash(binding.ManifestPath)) == "workflow.json"
	if isWorkflowManifest && previousExists && !workflowManifestNeedsLegacyCleanup([]byte(previous), strings.TrimSpace(manifest.Title) != "") {
		return nil
	}
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if isWorkflowManifest {
		if strings.TrimSpace(manifest.Label) == "" {
			manifest.Label = manifest.Title
		}
		manifest.Product = ""
		manifest.Title = ""
		manifest.Description = ""
		manifest.SessionID = ""
		manifest.Capabilities.WorkflowContextPaths = nil
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if previousExists {
		data = keepUnmodelledProjectManifestFields([]byte(previous), data)
	}
	return s.writeFile(ctx, binding.ManifestPath, string(data)+"\n")
}

func (s *ProjectActionDispatcher) CreateProjectSchedule(ctx context.Context, userID, profileID, projectID string, schedule productschedule.Schedule) (productScheduleJob, error) {
	caller := userID
	var ownerErr error
	userID, ownerErr = s.projectBuilderOwner(ctx, userID, profileID, projectID)
	if ownerErr != nil {
		return productScheduleJob{}, ownerErr
	}
	if refusal := crewSetupLockRefusalFor(crewProjectRootByID(projectID), caller, "create schedule"); refusal != "" {
		return productScheduleJob{}, errors.New(refusal)
	}
	if err := crewScheduleWorkflowAllowed(caller, userID, schedule); err != nil {
		return productScheduleJob{}, err
	}
	if err := validateKeepAwake(schedule); err != nil {
		return productScheduleJob{}, err
	}
	// A chat schedule is its maker's own: it runs as them, in their own chat (owner, 19 Nov).
	schedule.RunAs = ""
	if isProjectProfileID(profileID) && schedule.WorkflowID == "" && caller != userID {
		schedule.RunAs = caller
	}
	profile, binding, manifest, err := s.projectManifest(ctx, userID, profileID, projectID)
	if err != nil {
		return productScheduleJob{}, err
	}
	if strings.TrimSpace(schedule.ID) == "" {
		schedule.ID = uuid.NewString()
	}
	if strings.TrimSpace(schedule.CreatedAt) == "" {
		schedule.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	schedule.CreatedBy = automationActor(ctx)
	schedule.UpdatedBy = schedule.CreatedBy
	if err := normalizeCrewScheduleDependencies(&schedule, profileID, projectID); err != nil {
		return productScheduleJob{}, err
	}
	manifest.Schedules = append(manifest.Schedules, schedule)
	if err := productschedule.ValidateAll(manifest.Schedules); err != nil {
		return productScheduleJob{}, err
	}
	if err := validateCrewScheduleDependencies(manifest.Schedules); err != nil {
		return productScheduleJob{}, err
	}
	if err := s.writeProjectManifest(ctx, binding, manifest); err != nil {
		return productScheduleJob{}, err
	}
	scheduleLogf("[CREW_SCHEDULE] actor=%s owner=%s run_as=%s project=%s schedule=%s action=create", GetUserIDFromContext(ctx), userID, firstNonEmptyTrimmed(schedule.RunAs, userID), projectID, schedule.ID)
	return productScheduleJob{UserID: firstNonEmptyTrimmed(schedule.RunAs, userID), CrewOwner: userID, Profile: profile, Schedule: schedule, ProjectID: manifest.ID, ProjectTitle: manifest.displayTitle(), WorkspacePath: binding.WorkspacePath, ManifestPath: binding.ManifestPath}, nil
}

func (s *ProjectActionDispatcher) UpdateProjectSchedule(ctx context.Context, userID, jobID string, update func(*productschedule.Schedule)) (productScheduleJob, error) {
	job, err := s.Job(ctx, userID, jobID)
	if err != nil || job.ProjectID == "" {
		return job, firstError(err, fmt.Errorf("not a project schedule"))
	}
	caller := userID
	if refusal := crewSetupLockRefusalFor(crewProjectRootByID(job.ProjectID), caller, "update schedule"); refusal != "" {
		return job, errors.New(refusal)
	}
	userID = firstNonEmptyTrimmed(job.CrewOwner, job.UserID)
	_, binding, manifest, err := s.projectManifest(ctx, userID, job.Profile.ID, job.ProjectID)
	if err != nil {
		return job, err
	}
	found := false
	for i := range manifest.Schedules {
		if manifest.Schedules[i].ID == job.Schedule.ID {
			createdBy, runAs := manifest.Schedules[i].CreatedBy, manifest.Schedules[i].RunAs
			update(&manifest.Schedules[i])
			manifest.Schedules[i].CreatedBy, manifest.Schedules[i].UpdatedBy, manifest.Schedules[i].RunAs = createdBy, automationActor(ctx), runAs
			if err := crewScheduleWorkflowAllowed(caller, userID, manifest.Schedules[i]); err != nil {
				return job, err
			}
			if err := validateKeepAwake(manifest.Schedules[i]); err != nil {
				return job, err
			}
			if manifest.Schedules[i].WorkflowID != "" {
				manifest.Schedules[i].RunAs = ""
			}
			if err := normalizeCrewScheduleDependencies(&manifest.Schedules[i], job.Profile.ID, job.ProjectID); err != nil {
				return job, err
			}
			// A schedule has one timing form: a new cron, cadence or run_at replaces saved dates.
			if s := &manifest.Schedules[i]; s.When != nil && (s.CronExpression != "" || s.CadenceHours > 0 || s.RunAt != "") {
				s.When.Dates = nil
			}
			job.Schedule = manifest.Schedules[i]
			found = true
			break
		}
	}
	if !found {
		return job, fmt.Errorf("schedule not found")
	}
	if err := productschedule.ValidateAll(manifest.Schedules); err != nil {
		return job, err
	}
	if err := validateCrewScheduleDependencies(manifest.Schedules); err != nil {
		return job, err
	}
	if err := s.writeProjectManifest(ctx, binding, manifest); err != nil {
		return job, err
	}
	scheduleLogf("[CREW_SCHEDULE] actor=%s owner=%s project=%s job=%s action=update_state", GetUserIDFromContext(ctx), job.UserID, job.ProjectID, jobID)
	return s.Job(ctx, caller, jobID)
}

func (s *ProjectActionDispatcher) DeleteProjectSchedule(ctx context.Context, userID, jobID string) error {
	job, err := s.Job(ctx, userID, jobID)
	if err != nil {
		return err
	}
	if job.ProjectID == "" {
		return fmt.Errorf("not a project schedule")
	}
	if refusal := crewSetupLockRefusalFor(crewProjectRootByID(job.ProjectID), userID, "delete schedule"); refusal != "" {
		return errors.New(refusal)
	}
	if err := crewScheduleWorkflowAllowed(userID, firstNonEmptyTrimmed(job.CrewOwner, job.UserID), job.Schedule); err != nil {
		return err
	}
	userID = firstNonEmptyTrimmed(job.CrewOwner, job.UserID)
	_, binding, manifest, err := s.projectManifest(ctx, userID, job.Profile.ID, job.ProjectID)
	if err != nil {
		return err
	}
	next := manifest.Schedules[:0]
	for _, schedule := range manifest.Schedules {
		if schedule.ID != job.Schedule.ID {
			next = append(next, schedule)
		}
	}
	if len(next) == len(manifest.Schedules) {
		return fmt.Errorf("schedule not found")
	}
	manifest.Schedules = next
	scheduleLogf("[CREW_SCHEDULE] actor=%s owner=%s project=%s job=%s action=delete", GetUserIDFromContext(ctx), job.UserID, job.ProjectID, jobID)
	return s.writeProjectManifest(ctx, binding, manifest)
}

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *ProjectActionDispatcher) updateStateByKey(ctx context.Context, userID, key string, fn func(*productScheduleUserState)) error {
	return s.updateStatesByKey(ctx, userID, []string{key}, func(_ string, st *productScheduleUserState) { fn(st) })
}

// updateStatesByKey changes several of one user's schedules in a single read and write of their state file.
func (s *ProjectActionDispatcher) updateStatesByKey(ctx context.Context, userID string, keys []string, fn func(string, *productScheduleUserState)) error {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	all, err := s.loadState(ctx, userID)
	if err != nil {
		return err
	}
	for _, key := range keys {
		st := all[key]
		fn(key, &st)
		all[key] = st
	}
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return s.writeFile(ctx, productScheduleStatePath(userID), string(data))
}

// Start runs the tick loop until ctx is done.
// Trigger runs a product schedule now for one user, ignoring its enabled flag.
func (s *ProjectActionDispatcher) Trigger(ctx context.Context, userID, jobID string) (string, error) {
	job, err := s.Job(ctx, userID, jobID)
	if err != nil {
		return "", err
	}
	type result struct {
		sessionID string
		err       error
	}
	started := make(chan result, 1)
	goRecover("manual schedule run", func() {
		sessionID, err := s.Run(context.Background(), job, "manual", time.Time{}, func(sessionID string) {
			// Never block the run: only the first report is read.
			select {
			case started <- result{sessionID: sessionID}:
			default:
			}
		})
		select {
		case started <- result{sessionID: sessionID, err: err}:
		default:
		}
	})
	// The run goes on without the caller; a caller that leaves stops waiting.
	select {
	case r := <-started:
		return r.sessionID, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// ResetHistory clears an isolated schedule's own conversation: the next run
// opens a fresh session, and the transcript a "view check-in history" reader
// was showing is gone. Refused on a schedule that isn't Isolated (there is
// no separate conversation to clear — resetting would touch the profile's
// own chat) and while a run is in progress (rotating the session out from
// under a live turn).
func (s *ProjectActionDispatcher) ResetHistory(ctx context.Context, userID, jobID string) error {
	job, err := s.Job(ctx, userID, jobID)
	if err != nil {
		return err
	}
	userID = job.UserID
	if !job.Schedule.Isolated {
		return fmt.Errorf("schedule %q does not run its own conversation", jobID)
	}
	key := userID + "\x1f" + jobID
	s.mu.Lock()
	_, busy := s.running[key]
	s.mu.Unlock()
	if busy {
		return productschedule.ErrAlreadyRunning
	}
	binding, err := resolveIsolatedScheduleBinding(ctx, userID, job.Profile)
	if err != nil {
		return err
	}
	_, err = defaultProductConversationRegistryStore().rotate(ctx, userID, job.Profile, binding)
	return err
}

// Running reports the live run for a job, if any.
func (s *ProjectActionDispatcher) Running(userID, jobID string) (productScheduleRun, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.running[userID+"\x1f"+jobID]
	if !ok {
		return productScheduleRun{}, false
	}
	return *r, true
}

// Stop cancels the waiter, and native work only in a session minted by this
// invocation, before releasing the conversation (PLAT-871-40).
func (s *ProjectActionDispatcher) Stop(userID, jobID string) bool {
	s.mu.Lock()
	r, ok := s.running[userID+"\x1f"+jobID]
	if !ok {
		s.mu.Unlock()
		return false
	}
	if r.stopDone != nil {
		s.mu.Unlock()
		return true
	}
	r.stopDone = make(chan struct{})
	done, sessionID, ownsSession := r.stopDone, r.SessionID, r.ownsSession
	r.cancel()
	s.mu.Unlock()
	defer close(done)
	// Runtime teardown can reenter the dispatcher. The finish path waits
	// outside the mutex, so cancellation cannot reach a queued successor.
	if sessionID != "" && ownsSession {
		scheduleLogf("[SCHEDULER] stopping native run job=%s session=%s", jobID, sessionID)
		s.api.cancelSessionRuntimeWork(sessionID, "scheduled job stopped by user", runtimePhaseCanceled)
		scheduleLogf("[SCHEDULER] native stop complete job=%s session=%s", jobID, sessionID)
	} else if sessionID != "" {
		scheduleLogf("[SCHEDULER] native stop skipped: shared conversation job=%s session=%s", jobID, sessionID)
	}
	return true
}

// Run executes one schedule for one user: resolve the product conversation,
// record a run, send every message in turn, then record the outcome.
// onStarted, when given, is called once the session id is known.
func (s *ProjectActionDispatcher) Run(ctx context.Context, job productScheduleJob, triggerSource string, scheduledFor time.Time, onStarted ...func(sessionID string)) (string, error) {
	if automaticSchedulePaused(ctx, triggerSource) {
		scheduleLogf("[SCHEDULER] held by global pause job=%s source=%s", job.ID(), triggerSource)
		return "", productschedule.ErrSkip
	}
	if job.Schedule.Condition != nil {
		return s.conditionService().poll(ctx, job, triggerSource, scheduledFor)
	}
	return s.runWithOptions(ctx, job, triggerSource, scheduledFor, productScheduleRunOptions{AllowQueue: triggerSource == "cron"}, onStarted...)
}

type productScheduleRunOptions struct {
	RunID          string
	Webhook        *WebhookRunMetadata
	FunctionCallID string
	// Detach claims the conversation and runs the turn in the background,
	// returning before it completes. Webhook deliveries use it; schedulers
	// run inline.
	Detach bool
	// AllowQueue accepts the delivery behind a live turn instead of failing
	// with ErrAlreadyRunning. The record stays queued until its turn starts.
	AllowQueue bool
}

// ErrProductRunQueued reports that a delivery was accepted behind a live turn.
var ErrProductRunQueued = errors.New("product schedules: conversation occupied, delivery queued")

// ErrProductQueueFull reports that a conversation queue has no room left.
var ErrProductQueueFull = errors.New("product schedules: conversation queue is full")

// maxProductConversationQueue bounds queued webhook deliveries per conversation.
const maxProductConversationQueue = 100

// productScheduleQueuedRun is one delivery waiting its turn in a conversation.
type productScheduleQueuedRun struct {
	job           productScheduleJob
	triggerSource string
	scheduledFor  time.Time
	queuedAt      time.Time
	options       productScheduleRunOptions
	onStarted     []func(sessionID string)
}

// conversationKeyForJob is the mutual-exclusion identity of the conversation a
// job runs in. Isolated automations own their conversation, so the job id is
// already unique; main-chat jobs of one project share one conversation.
func conversationKeyForJob(job productScheduleJob) string {
	if job.ProjectID != "" && !job.Schedule.Isolated {
		// A schedule set from a side chat queues with that chat, not the main one.
		return "conversation:" + strings.TrimSpace(job.Profile.ID) + ":" + firstNonEmptyTrimmed(scheduleChatKey(job), job.ProjectID)
	}
	if job.AutomationKind == "function" {
		return job.ID() + "#" + job.ConversationKey
	}
	return job.ID()
}

// popProductQueueLocked removes and returns the head of one conversation
// queue. The caller must hold s.mu.
func popProductQueueLocked(queued map[string][]productScheduleQueuedRun, convKey string, paused bool) (productScheduleQueuedRun, bool) {
	items := queued[convKey]
	if len(items) == 0 {
		return productScheduleQueuedRun{}, false
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i].scheduledFor, items[j].scheduledFor
		if a.IsZero() {
			a = items[i].queuedAt
		}
		if b.IsZero() {
			b = items[j].queuedAt
		}
		return !a.IsZero() && !b.IsZero() && a.Before(b)
	})
	for i, item := range items {
		if paused && (item.triggerSource == "cron" || item.triggerSource == "queued") {
			continue
		}
		remaining := append(items[:i], items[i+1:]...)
		if len(remaining) == 0 {
			delete(queued, convKey)
		} else {
			queued[convKey] = remaining
		}
		return item, true
	}
	return productScheduleQueuedRun{}, false
}

func (s *ProjectActionDispatcher) runWithOptions(ctx context.Context, job productScheduleJob, triggerSource string, scheduledFor time.Time, options productScheduleRunOptions, onStarted ...func(sessionID string)) (string, error) {
	if s.api == nil {
		return "", fmt.Errorf("product schedules: server not ready")
	}
	claim, err := s.claimAutomationRun(ctx, job, triggerSource, scheduledFor, options, onStarted)
	if err != nil {
		scheduleLogf("[PRODUCT-SCHEDULE] handoff-claim job=%s user=%s profile=%s project=%s destination=%s error=%v", job.ID(), job.UserID, job.Profile.ID, job.ProjectID, scheduleRunDestination(job.Schedule), err)
		return "", err
	}
	if options.Detach {
		goRecover("automation run", func() {
			s.executeAutomationRun(claim.runCtx, claim.cancel, job, triggerSource, scheduledFor, options, claim.run, claim.jobKey, claim.convKey, onStarted)
		})
		return "", nil
	}
	return s.executeAutomationRun(claim.runCtx, claim.cancel, job, triggerSource, scheduledFor, options, claim.run, claim.jobKey, claim.convKey, onStarted)
}

// automationClaim is one reserved conversation turn.
type automationClaim struct {
	run     *productScheduleRun
	runCtx  context.Context
	cancel  context.CancelFunc
	jobKey  string
	convKey string
}

// claimAutomationRun reserves the conversation for one run, or queues the
// delivery behind the live turn when options allow it.
func (s *ProjectActionDispatcher) claimAutomationRun(ctx context.Context, job productScheduleJob, triggerSource string, scheduledFor time.Time, options productScheduleRunOptions, onStarted []func(sessionID string)) (*automationClaim, error) {
	jobKey := job.UserID + "\x1f" + job.ID()
	if job.AutomationKind == "function" {
		jobKey += "#" + job.ConversationKey
	}
	convKey := job.UserID + "\x1f" + conversationKeyForJob(job)
	if scheduleUsesCrewChatDelivery(job) && triggerSource != "cron" && triggerSource != "queued" {
		// Non-timer deliveries are independent messages to the same chat, just
		// like typed input. Keep only the per-job overlap guard here; the chat
		// router owns live delivery and any necessary fallback queue.
		convKey = jobKey
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	if s.conversations[convKey] || (s.heldConversation != nil && s.heldConversation(convKey)) {
		if !options.AllowQueue {
			s.mu.Unlock()
			cancel()
			return nil, productschedule.ErrAlreadyRunning
		}
		if s.queued == nil {
			s.queued = map[string][]productScheduleQueuedRun{}
		}
		queued := productScheduleQueuedRun{job: job, triggerSource: triggerSource, scheduledFor: scheduledFor, queuedAt: time.Now().UTC(), options: options, onStarted: onStarted}
		if triggerSource == "cron" {
			for i := range s.queued[convKey] {
				if s.queued[convKey][i].triggerSource == "cron" && s.queued[convKey][i].job.ID() == job.ID() {
					s.queued[convKey][i] = queued
					s.mu.Unlock()
					cancel()
					return nil, ErrProductRunQueued
				}
			}
		}
		if len(s.queued[convKey]) >= maxProductConversationQueue {
			s.mu.Unlock()
			cancel()
			return nil, ErrProductQueueFull
		}
		s.queued[convKey] = append(s.queued[convKey], queued)
		s.mu.Unlock()
		cancel()
		return nil, ErrProductRunQueued
	}
	run := &productScheduleRun{StartedAt: time.Now().UTC(), cancel: cancel}
	if s.conversations == nil {
		s.conversations = map[string]bool{}
	}
	if s.running == nil {
		s.running = map[string]*productScheduleRun{}
	}
	s.conversations[convKey] = true
	s.running[jobKey] = run
	s.mu.Unlock()
	return &automationClaim{run: run, runCtx: runCtx, cancel: cancel, jobKey: jobKey, convKey: convKey}, nil
}

// finishAutomationRun releases one conversation turn and starts the next
// queued delivery, if any.
func (s *ProjectActionDispatcher) finishAutomationRun(jobKey, convKey string) {
	s.mu.Lock()
	if run := s.running[jobKey]; run != nil && run.stopDone != nil {
		done, sessionID := run.stopDone, run.SessionID
		s.mu.Unlock()
		waiting := time.NewTimer(30 * time.Second)
		select {
		case <-done:
		case <-waiting.C:
			scheduleLogf("[SCHEDULER] native stop still running job=%s session=%s waited=30s", jobKey, sessionID)
			// A late teardown must not cancel a successor in this same chat.
			<-done
		}
		waiting.Stop()
		s.mu.Lock()
	}
	delete(s.running, jobKey)
	delete(s.conversations, convKey)
	s.mu.Unlock()
	s.startNextQueuedRun(convKey)
}

// The existing clock retries idle queues after resume. Accepted work retains
// its occurrence; no new occurrence is created for ticks missed while paused.
func (s *ProjectActionDispatcher) resumeQueuedRuns() {
	s.mu.Lock()
	keys := make([]string, 0, len(s.queued))
	for key := range s.queued {
		keys = append(keys, key)
	}
	s.mu.Unlock()
	for _, key := range keys {
		s.startNextQueuedRun(key)
	}
}

func (s *ProjectActionDispatcher) startNextQueuedRun(convKey string) {
	paused := automaticSchedulePaused(context.Background(), "cron")
	s.mu.Lock()
	if s.conversations[convKey] || (s.heldConversation != nil && s.heldConversation(convKey)) {
		s.mu.Unlock()
		return
	}
	next, ok := popProductQueueLocked(s.queued, convKey, paused)
	if !ok {
		held := len(s.queued[convKey])
		s.mu.Unlock()
		if paused && held > 0 {
			scheduleLogf("[SCHEDULER] conversation queue held by global pause conversation=%q pending=%d", convKey, held)
		}
		return
	}
	if s.conversations == nil {
		s.conversations = map[string]bool{}
	}
	if s.running == nil {
		s.running = map[string]*productScheduleRun{}
	}
	s.conversations[convKey] = true
	nextCtx, nextCancel := context.WithCancel(context.Background())
	nextRun := &productScheduleRun{StartedAt: time.Now().UTC(), cancel: nextCancel}
	nextJobKey := next.job.UserID + "\x1f" + next.job.ID()
	s.running[nextJobKey] = nextRun
	s.mu.Unlock()
	scheduleLogf("[SCHEDULER] dispatching accepted queued occurrence job=%s source=%s scheduled_for=%s", next.job.ID(), next.triggerSource, next.scheduledFor.UTC().Format(time.RFC3339))
	goRecover("queued automation run", func() {
		s.executeAutomationRun(nextCtx, nextCancel, next.job, next.triggerSource, next.scheduledFor, next.options, nextRun, nextJobKey, convKey, next.onStarted)
	})
}

// failAutomationSetupRun records a terminal error for a pre-claimed run when
// the worker fails before execution starts (unresolvable conversation
// binding or registry). Without this the accepted run stays queued with no
// worker: pollers wait until timeout instead of receiving the failure, and
// redelivery adopts the same stranded record. Only webhook deliveries
// pre-claim a record (options.RunID); cron runs claim nothing up front and
// keep their existing report-the-error behavior.
func (s *ProjectActionDispatcher) failAutomationSetupRun(job productScheduleJob, options productScheduleRunOptions, setupErr error) {
	runID := strings.TrimSpace(options.RunID)
	if runID == "" || strings.TrimSpace(job.WorkspacePath) == "" {
		return
	}
	runsWorkspace := agentProfileRuntimeWorkspace(job.UserID, job.WorkspacePath)
	duration := int64(0)
	completion := ScheduleRunCompletion{Status: "error", Error: setupErr.Error(), DurationMs: &duration}
	if uerr := UpdateScheduleRunResult(context.Background(), runsWorkspace, runID, completion); uerr == nil {
		return
	} else if !strings.Contains(uerr.Error(), "not found") {
		scheduleLogf("[PRODUCT-SCHEDULE] %s: cannot record setup failure for %s: %v", job.ID(), job.UserID, uerr)
		return
	}
	// Retention trimmed the pre-claim between acceptance and worker start;
	// recreate the record already terminal so the delivery still polls.
	now := time.Now().UTC()
	if aerr := AppendScheduleRun(context.Background(), runsWorkspace, &ScheduleRunEntry{
		ID: runID, ScheduleID: job.ID(), TriggerSource: "webhook", Webhook: options.Webhook,
		Status: "error", Error: setupErr.Error(), StartedAt: now, CompletedAt: &now,
	}); aerr != nil {
		scheduleLogf("[PRODUCT-SCHEDULE] %s: cannot record setup failure for %s: %v", job.ID(), job.UserID, aerr)
	}
}

// executeAutomationRun runs one claimed automation turn to completion, then
// releases the conversation and starts the next queued delivery, if any.
func (s *ProjectActionDispatcher) executeAutomationRun(runCtx context.Context, cancel context.CancelFunc, job productScheduleJob, triggerSource string, scheduledFor time.Time, options productScheduleRunOptions, run *productScheduleRun, jobKey, convKey string, onStarted []func(sessionID string)) (resultSessionID string, resultErr error) {
	if options.FunctionCallID != "" {
		runCtx = virtualtools.WithFeedbackOperation(runCtx, options.FunctionCallID)
	}
	if job.AutomationKind == "function" {
		defer releaseStructuredFunctionAdmission(lookupCrewFunctionCall(options.FunctionCallID))
	}
	defer func() {
		s.finishAutomationRun(jobKey, convKey)
		cancel()
	}()

	// Recheck after conversation queueing; a pause can begin while a turn waits.
	// No admission record is written, so a dependency retry stays pending in
	// the single clock and keeps its original expiry window.
	if automaticSchedulePaused(runCtx, triggerSource) {
		// A conversation-queued delivery was accepted before this admission.
		// Put it back if pause began after it was popped. Dependency retries
		// already have their durable pending row and stay with the clock.
		if options.AllowQueue {
			s.mu.Lock()
			if s.queued == nil {
				s.queued = map[string][]productScheduleQueuedRun{}
			}
			waiting := productScheduleQueuedRun{job: job, triggerSource: triggerSource,
				scheduledFor: scheduledFor, queuedAt: run.StartedAt, options: options, onStarted: onStarted}
			replaced := false
			for i, queued := range s.queued[convKey] {
				if queued.triggerSource == "cron" && triggerSource == "cron" && queued.job.ID() == job.ID() {
					// Keep the queue's existing latest-occurrence coalescing rule.
					if !queued.scheduledFor.After(scheduledFor) {
						s.queued[convKey][i] = waiting
					}
					replaced = true
					break
				}
			}
			if !replaced {
				s.queued[convKey] = append(s.queued[convKey], waiting)
			}
			s.mu.Unlock()
			scheduleLogf("[SCHEDULER] retained queued occurrence during pause job=%s source=%s scheduled_for=%s", job.ID(), triggerSource, scheduledFor.UTC().Format(time.RFC3339))
			return "", ErrProductRunQueued
		}
		scheduleLogf("[SCHEDULER] held at admission by global pause job=%s source=%s", job.ID(), triggerSource)
		return "", productschedule.ErrSkip
	}

	// A paused Tasks lead gets no timed runs either; Run now still runs.
	if (triggerSource == "cron" || triggerSource == "queued") && job.ProjectID != "" && job.WatcherSource == nil {
		if chatKey := scheduleChatKey(job); chatKey != "" && s.projectTasksLeadPaused(runCtx, job.WorkspacePath, strings.TrimPrefix(chatKey, strings.TrimSpace(job.ProjectID)+codeChatSideMarker)) {
			scheduleLogf("[SCHEDULER] skipped: Tasks lead paused job=%s source=%s", job.ID(), triggerSource)
			return "", productschedule.ErrSkip
		}
	}

	if triggerSource == "queued" && job.Profile.ID == "work" && job.ProjectID != "" && job.AutomationKind == "" && job.Schedule.Condition == nil {
		current, err := s.Job(runCtx, job.UserID, job.ID())
		if err != nil {
			return "", err
		}
		if s.api == nil || s.api.scheduler == nil {
			return "", fmt.Errorf("Project timer run ledger is unavailable")
		}
		decision, source := s.api.scheduler.crewTimerDependencyDecision(runCtx, current, time.Now().UTC())
		if !decision.Run || source != "queued" || !decision.ScheduledFor.Equal(scheduledFor) {
			scheduleLogf("[SCHEDULER] queued admission held job=%s reason=%s", job.ID(), decision.Reason)
			return "", productschedule.ErrSkip
		}
		job, err = applyCalendarOccurrenceInput(current, scheduledFor)
		if err != nil {
			return "", err
		}
	}

	// One identity for the run record.
	runID := firstNonEmptyTrimmed(options.RunID, uuid.NewString())
	ledger, err := s.recordCrewTimerAdmission(runCtx, job, runID, triggerSource, scheduledFor, run.StartedAt)
	if err != nil {
		return "", err
	}
	evidenceFinished := false
	finishEvidence := func(sessionID string, runErr error) error {
		if evidenceFinished {
			return nil
		}
		evidenceFinished = true
		return finishCrewTimerEvidence(runCtx, ledger, job, runID, sessionID, runErr)
	}
	// Setup errors and Stop must be terminal before the dispatcher releases
	// its claim or starts the next queued conversation turn.
	defer func() { resultErr = errors.Join(resultErr, finishEvidence(resultSessionID, resultErr)) }()
	var workflowContext *ScheduleContext
	var workflowPreflightErr error
	if job.Schedule.WorkflowID != "" {
		// Enabled controls cron only; manual runs validate all required inputs.
		timer := job.Schedule
		timer.Enabled = true
		workflowContext, workflowPreflightErr = crewTimerWorkflowContext(runCtx, job.WorkspacePath, job.ProjectID, job.UserID, timer)
		// Preflight failures still pass through the ordinary history/state
		// completion path, so the timer shows its failed run to the person.
	}
	var binding productConversationBinding
	var bindErr error
	freshSessionID := ""
	newAgentName := "" // set when this run creates a named Crew agent's tab
	approvedFnCall := job.AutomationKind == "function" && options.FunctionCallID != "" &&
		maintainerApprovedFunctionCall(runCtx, lookupCrewFunctionCall(options.FunctionCallID), job.ProjectID, job.Schedule.ID, job.GuestCallerID)
	if job.GuestCallerID != "" && !approvedFnCall && !currentProductCallerHasAccess(runCtx, job.GuestCallerID, job.WorkspacePath) {
		bindErr = fmt.Errorf("This project is no longer shared with the caller. Ask its owner for access.")
		scheduleLogf("[PRODUCT_TRIGGER_ACCESS] actor=%s profile=%s project=%s result=denied reason=current_share", sanitizeUserIDForPath(job.GuestCallerID), job.Profile.ID, job.ProjectID)
	} else if routeErr := s.validateProjectCallConversation(runCtx, job); routeErr != nil {
		bindErr = routeErr
	} else if job.ProjectID != "" && (job.Schedule.Isolated || projectScheduleRunsInOwnChat(runCtx, job)) {
		kind := firstNonEmptyTrimmed(job.AutomationKind, "schedule")
		title := job.ProjectTitle + " · " + job.Schedule.Name
		// A new conversation each time is isolated with this run's own key.
		conversationKey := job.ConversationKey
		if job.Schedule.New {
			conversationKey = runID
			freshSessionID = "product-" + uuid.NewString()
		}
		binding, bindErr = resolveIsolatedProjectAutomationBinding(runCtx, job.UserID, job.Profile, job.ProjectID, kind, crewCallIsolatedKey(job.Schedule.ID, conversationKey), title)
	} else if job.ProjectID != "" {
		// A saved agent destination never falls back to another agent (Main included).
		key := job.ProjectID
		if chatKey := scheduleChatKey(job); chatKey != "" && projectChatExists(runCtx, job.UserID, job.Profile.ID, job.ProjectID, chatKey) {
			key = chatKey // an existing chat keeps its own title
		} else if chatKey != "" && job.AgentName != "" {
			// A named Crew agent is created on first use.
			key, newAgentName = chatKey, job.AgentName
		} else if strings.TrimSpace(job.Schedule.ChatKey) != "" || isProjectProfileID(job.Profile.ID) {
			bindErr = fmt.Errorf("the selected agent is unavailable; choose another agent in this automation")
		}
		if bindErr == nil {
			if job.CrewOwner != "" && job.UserID != job.CrewOwner {
				// A Team member's own chat lives in the owner's Crew, so resolve the Crew as that member.
				binding, _, bindErr = resolveConversationBindingForUser(runCtx, job.UserID, job.Profile, key)
			} else {
				binding, bindErr = resolveProductConversationBinding(runCtx, job.UserID, job.Profile, key)
			}
			if bindErr == nil && newAgentName != "" {
				binding.Title = newAgentName
			}
		}
	} else if job.Schedule.Isolated {
		binding, bindErr = resolveIsolatedScheduleBinding(runCtx, job.UserID, job.Profile)
	} else {
		binding, bindErr = resolveProductConversationBinding(runCtx, job.UserID, job.Profile, "")
	}
	if bindErr != nil {
		setupErr := fmt.Errorf("resolve product conversation: %w", bindErr)
		s.failAutomationSetupRun(job, options, setupErr)
		return "", setupErr
	}
	conversation, err := defaultProductConversationRegistryStore().resolveOrCreate(runCtx, job.UserID, job.Profile, binding, freshSessionID)
	if err != nil {
		setupErr := fmt.Errorf("open product conversation: %w", err)
		s.failAutomationSetupRun(job, options, setupErr)
		return "", setupErr
	}
	if newAgentName != "" {
		// The same agent name every other way of opening a tab stores (resolveAgentProfileConversation).
		if err := setCodeTabName(runCtx, job.UserID, conversation.ConversationKey, newAgentName, job.Profile.ID); err != nil {
			scheduleLogf("[CREW_AGENT_NAME] profile=%s project=%s result=unnamed error=%v", job.Profile.ID, job.ProjectID, err)
		}
	}
	sessionID := conversation.SessionID
	if ledger != nil {
		ledger.stateStoreMu.RLock()
		store := ledger.stateStore
		if store == nil {
			ledger.stateStoreMu.RUnlock()
			scheduleLogf("[CREW_TIMER] event=transition_skipped crew=%s schedule=%s run=%s reason=state_store_closed", job.ProjectID, job.Schedule.ID, runID)
			return sessionID, fmt.Errorf("project timer run ledger is unavailable")
		}
		err := store.Transition(runCtx, schedulerstate.Transition{RunID: runID, To: schedulerstate.StateWorkflowRunning, SessionID: sessionID, Reason: "Project timer conversation ready"})
		ledger.stateStoreMu.RUnlock()
		if err != nil {
			return sessionID, err
		}
	}
	var functionCall *crewFunctionCall
	if job.AutomationKind == "function" && options.FunctionCallID != "" {
		functionCall = lookupCrewFunctionCall(options.FunctionCallID)
		if functionCall != nil {
			functionCall.mu.Lock()
			functionCall.SessionID = sessionID
			if functionCall.Publication != nil {
				runCtx = context.WithValue(runCtx, publicationExecutionKey{}, functionCall.Publication)
			}
			functionCall.mu.Unlock()
			functionCall.persist()
			registerFunctionSessionAttribution(sessionID, functionCall)
			defer clearFunctionSessionAttribution(sessionID, functionCall.ID)
			runCtx = costActivityContext(runCtx, functionCall.UserID, "function_call", functionCall.ID)
			functionEnv, envErr := checkedStructuredFunctionShellEnvironment(functionCall)
			if envErr != nil {
				s.failAutomationSetupRun(job, options, envErr)
				return "", envErr
			}
			common.SetSessionShellEnv(sessionID, functionEnv)
		}
		if job.Schedule.Isolated {
			defer retireProductCodingCLI(sessionID, "isolated function execution ended")
		}
	}
	s.mu.Lock()
	// Stop may have arrived while the conversation was being resolved.
	// Without a published session it cancels only this setup, never a guessed
	// project session that could belong to another turn.
	if err := runCtx.Err(); err != nil {
		s.mu.Unlock()
		return "", err
	}
	if s.api.isSessionMarkedStopped(sessionID) {
		// A newly admitted occurrence intentionally starts work again. Clear
		// both existing guards here, never from a canceled turn's recovery.
		s.api.clearSessionStopped(sessionID)
		mcpagent.ClearHTTPSessionStopped(sessionID)
		scheduleLogf("[SCHEDULER] cleared stopped guard for admitted run job=%s session=%s", job.ID(), sessionID)
	}
	run.SessionID = sessionID
	// A saved/persistent identity wins over the preferred fresh one. In that
	// case this invocation does not own the session and cannot tear it down.
	run.ownsSession = freshSessionID != "" && sessionID == freshSessionID
	s.mu.Unlock()
	for _, cb := range onStarted {
		if cb != nil {
			cb(sessionID)
		}
	}

	if functionCall == nil {
		runCtx = costActivityContext(runCtx, job.UserID, "scheduled_run", "")
	}
	runsWorkspace := agentProfileRuntimeWorkspace(job.UserID, conversation.WorkspacePath)
	startedAt := time.Now().UTC()
	entry := &ScheduleRunEntry{
		ID:            runID,
		ScheduleID:    job.ID(),
		TriggerSource: triggerSource,
		Webhook:       options.Webhook,
		SessionID:     sessionID,
		Status:        "running",
		StartedAt:     startedAt,
	}
	if workflowContext != nil {
		entry.ExecutionWorkspacePath = workflowContext.WorkspacePath
	}
	if !scheduledFor.IsZero() {
		sf := scheduledFor.UTC()
		entry.ScheduledFor = &sf
	}
	if strings.TrimSpace(options.RunID) != "" {
		// Webhook deliveries pre-claim their record; move it to running.
		// Recreate it when retention already trimmed the pre-claim.
		if uerr := UpdateScheduleRun(runCtx, runsWorkspace, entry.ID, entry.Status, "", nil, "", sessionID); uerr != nil {
			if aerr := AppendScheduleRun(runCtx, runsWorkspace, entry); aerr != nil {
				scheduleLogf("[PRODUCT-SCHEDULE] %s: cannot record run for %s: %v", job.ID(), job.UserID, aerr)
			}
		}
	} else if err := AppendScheduleRun(runCtx, runsWorkspace, entry); err != nil {
		scheduleLogf("[PRODUCT-SCHEDULE] %s: cannot record run for %s: %v", job.ID(), job.UserID, err)
	}
	_ = s.updateStateByKey(runCtx, job.UserID, scheduleStateKey(job), func(st *productScheduleUserState) {
		st.LastStatus = "running"
		st.LastSessionID = sessionID
		st.LastError = ""
		st.LastAttemptAt = startedAt.Format(time.RFC3339)
	})

	messages := job.Effective().Messages
	scheduleLogf("[PRODUCT-SCHEDULE] 🚀 %s (%s) for user %s: %d message(s), session %s", job.ID(), job.Schedule.Name, job.UserID, len(messages), sessionID)
	defer beginCrewScheduleTurn(sessionID, job)()
	runErr := workflowPreflightErr
	finalResponse := ""
	tokenUsage := &workflowtypes.CrewRunTokenUsage{}
	if job.Schedule.WorkflowID != "" {
		messages = nil
	}
	if workflowContext != nil && runErr == nil {
		workflowContext.ScheduledFor = scheduledFor
		finalResponse, runErr = s.executeCrewWorkflowTimer(runCtx, job, workflowContext, conversation, runsWorkspace, runID, triggerSource)
		messages = nil
		// The existing cost source/run attribution covers Python descendants.
		// A missing ledger stays unknown rather than reporting a fake zero.
		tokenUsage = automationRunUsage(runCtx, s.api.costLedger, job.UserID, runID, startedAt)
	}
	for i := 0; i < len(messages); i++ {
		approvedFnCall := job.AutomationKind == "function" && options.FunctionCallID != "" &&
			maintainerApprovedFunctionCall(runCtx, lookupCrewFunctionCall(options.FunctionCallID), job.ProjectID, job.Schedule.ID, job.GuestCallerID)
		if job.GuestCallerID != "" && !approvedFnCall && !currentProductCallerHasAccess(runCtx, job.GuestCallerID, job.WorkspacePath) {
			runErr = fmt.Errorf("This project is no longer shared with the caller. Ask its owner for access.")
			break
		}
		if strings.HasPrefix(job.Schedule.ID, askJobPrefix) {
			finalResponse, runErr = s.api.scheduledAskSync(runCtx, job, conversation)
			if runErr != nil {
				log.Print("[SYNC_ASKS] event=refused reason=schedule_unavailable")
			}
			break
		}
		message := messages[i]
		if err := runCtx.Err(); err != nil {
			runErr = err
			break
		}
		req, tabAccount, err := automationProductChatQuery(runCtx, job.UserID, job.Profile, message, conversation)
		if err != nil {
			runErr = err
			break
		}
		if tabAccount {
			scheduleLogf("[PRODUCT-SCHEDULE] tab_account job=%s session=%s engine=%s model=%s applied=true", job.ID(), sessionID, req.Provider, req.ModelID)
		}
		reqMap, err := queryRequestToMap(req)
		if err != nil {
			runErr = err
			break
		}
		attachTrustedResumeTarget(reqMap, req)
		reqMap["triggered_by"] = firstNonEmptyTrimmed(triggerSource, "cron")
		if !job.RunAsOwner {
			applyCrewGuestCaller(reqMap, job.GuestCallerID)
		}
		if job.PinRunMode {
			// An owner's call in Run mode works as that owner's own guest: the same restrictions and the same tools to answer
			// the call as a real guest's turn (PLAT-756).
			if job.GuestCallerID == "" {
				applyCrewGuestCaller(reqMap, job.UserID)
			}
			reqMap["pin_run_mode"] = true
		}
		reqMap["triggered_by_label"] = automationTriggerLabel(firstNonEmptyTrimmed(triggerSource, "cron"), job.Schedule.Name)
		applyAutomationCostSource(reqMap, job, runID)
		reqMap["session_title"] = firstNonEmptyTrimmed(conversation.Title, job.Profile.Name)
		scheduleLogf("[PRODUCT-SCHEDULE] %s turn %d/%d for %s", job.ID(), i+1, len(messages), job.UserID)
		if functionCall != nil {
			functionCall.appendExecutionMessage("user", message)
		}
		deliveryCtx := runCtx
		route := "turn"
		if scheduleUsesCrewChatDelivery(job) {
			deliveryCtx = context.WithValue(runCtx, scheduledCrewChatDeliveryKey{}, true)
			route = "chat"
		}
		originKind, originDetail, stamped := scheduleTurnOrigin(firstNonEmptyTrimmed(triggerSource, "cron"), job.Schedule.Name)
		if stamped {
			deliveryCtx = withAutomationOrigin(deliveryCtx, originKind, job.Schedule.Name, message, originDetail)
		}
		scheduleLogf("[PRODUCT-SCHEDULE] handoff job=%s user=%s profile=%s project=%s session=%s turn=%d route=%s origin=%s", job.ID(), job.UserID, job.Profile.ID, job.ProjectID, sessionID, i+1, route, firstNonEmptyTrimmed(originKind, "none"))
		turnResult, err := runScheduledTurnWithNetworkRetry(runCtx, job.ID(), func() (internalSessionTurnResult, error) {
			return s.executeAutomationTurn(deliveryCtx, reqMap, sessionID, job.UserID)
		})
		scheduleLogf("[PRODUCT-SCHEDULE] handoff-result job=%s user=%s session=%s query=%s error=%v", job.ID(), job.UserID, sessionID, turnResult.QueryID, err)
		if err != nil {
			runErr = fmt.Errorf("message %d/%d: %w", i+1, len(messages), err)
			break
		}
		if strings.TrimSpace(turnResult.FinalResponse) != "" {
			finalResponse = strings.TrimSpace(turnResult.FinalResponse)
		}
		accumulateAutomationTurnUsage(s.api.costLedger, tokenUsage, turnResult.QueryID)
		if functionCall != nil {
			functionCall.appendExecutionMessage("assistant", turnResult.FinalResponse)
			if i == len(messages)-1 && len(functionCall.ResultSchema) > 0 {
				_, problems := readStructuredFunctionResult(runCtx, functionCall, finalResponse)
				if len(problems) > 0 {
					functionCall.mu.Lock()
					retried := functionCall.Retried
					functionCall.Retried = true
					functionCall.mu.Unlock()
					functionCall.persist()
					if !retried {
						messages = append(messages, "[Function output correction] The work already finished, but its required result is missing or invalid: "+strings.Join(problems, "; ")+". Do not redo the work. Write the result of the work already done to the required result file.\n"+structuredFunctionOutputInstructions(functionCall))
					} else {
						runErr = fmt.Errorf("function output failed validation after one correction: %s", strings.Join(problems, "; "))
					}
				}
			}
		}
	}

	runErr = errors.Join(runErr, finishEvidence(sessionID, runErr))
	status := "success"
	errMsg := ""
	if runErr != nil {
		status = "error"
		if errors.Is(runErr, context.Canceled) {
			status = "stopped"
		}
		errMsg = runErr.Error()
	}
	duration := time.Since(startedAt).Milliseconds()
	// One atomic write: status, response, and usage land together so a
	// poller never observes terminal success with an empty response.
	if uerr := UpdateScheduleRunResult(context.Background(), runsWorkspace, entry.ID, ScheduleRunCompletion{
		Status: status, Error: errMsg, DurationMs: &duration,
		SessionID: sessionID, FinalResponse: finalResponse, Usage: tokenUsage,
	}); uerr != nil {
		scheduleLogf("[PRODUCT-SCHEDULE] %s: cannot record run result: %v", job.ID(), uerr)
	}
	_ = s.updateStateByKey(context.Background(), job.UserID, scheduleStateKey(job), func(st *productScheduleUserState) {
		st.LastStatus = status
		st.LastError = errMsg
		st.LastDurationMs = &duration
		st.RunCount++
		if runErr == nil {
			st.LastRunAt = time.Now().UTC().Format(time.RFC3339)
			st.ConsecutiveFailures = 0
		} else {
			st.ConsecutiveFailures++
		}
	})
	if runErr != nil {
		scheduleLogf("[PRODUCT-SCHEDULE] ❌ %s for %s: %v", job.ID(), job.UserID, runErr)
		return sessionID, runErr
	}
	scheduleLogf("[PRODUCT-SCHEDULE] ✅ %s for %s completed in %dms", job.ID(), job.UserID, duration)
	return sessionID, nil
}

// applyAutomationCostSource records this run's turns, and their sub-agents,
// under cost scope "schedule" with the schedule's id and name, so a project's
// Cost Analysis separates them from the person's own chatting (PLAT-702).
func applyAutomationCostSource(reqMap map[string]interface{}, job productScheduleJob, runID string) {
	label := strings.TrimSpace(job.Schedule.Name)
	if job.AutomationKind == "trigger" || job.AutomationKind == "function" {
		label = "Trigger: " + firstNonEmptyTrimmed(label, job.Schedule.ID)
	}
	reqMap["cost_source_id"] = job.ID()
	if job.AutomationKind == "function" {
		reqMap["cost_source_id"] = job.ConversationKey
	}
	reqMap["cost_source_label"] = firstNonEmptyTrimmed(label, job.Schedule.ID)
	reqMap["cost_source_run_id"] = runID
}

func queryRequestToMap(req QueryRequest) (map[string]interface{}, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	out := map[string]interface{}{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// attachTrustedResumeTarget carries a server-resolved resume target across
// internal startSessionInternal* calls where QueryRequest crosses a map
// boundary (bot_session_starter strips _trusted_resume_target before JSON wire
// encoding and restores it onto the request context).
func attachTrustedResumeTarget(reqMap map[string]interface{}, req QueryRequest) {
	if reqMap != nil && req.resolvedResumeTarget != nil {
		reqMap["_trusted_resume_target"] = req.resolvedResumeTarget
	}
}

// RunsWorkspace selects a job's user-scoped history namespace.
func (s *ProjectActionDispatcher) RunsWorkspace(ctx context.Context, job productScheduleJob) (string, error) {
	if job.ProjectID != "" {
		return agentProfileRuntimeWorkspace(job.UserID, job.WorkspacePath), nil
	}
	binding, err := resolveProductConversationBinding(ctx, job.UserID, job.Profile, "")
	if err != nil {
		return "", err
	}
	return agentProfileRuntimeWorkspace(job.UserID, binding.WorkspacePath), nil
}

// scheduleProjectChatsCache holds per-request crewOwnerChatRecords slices keyed
// by (user, profile, project, workspace) so listing N schedules builds each
// project's tab list once instead of 2*N times (for RunDestinations + Starts).
type scheduleProjectChatsCache map[string][]crewOwnerChat

func (c scheduleProjectChatsCache) get(job productScheduleJob) ([]crewOwnerChat, bool) {
	if c == nil || strings.TrimSpace(job.ProjectID) == "" {
		return nil, false
	}
	key := job.UserID + "\x00" + job.Profile.ID + "\x00" + job.ProjectID + "\x00" + job.WorkspacePath
	if chats, ok := c[key]; ok {
		crewOwnerTabBatch.scheduleReused.Add(1)
		maybeLogCrewOwnerTabBatch()
		return chats, true
	}
	chats, err := crewOwnerChatRecords(context.Background(), job.UserID, job.Profile.ID, job.ProjectID, job.WorkspacePath)
	if err != nil {
		return nil, false
	}
	c[key] = chats
	return chats, true
}

// jobResponse renders a product schedule in the shape the schedules UI reads.
func (s *ProjectActionDispatcher) jobResponse(job productScheduleJob, runsWorkspace string) ScheduledJobResponse {
	return s.jobResponseWithChats(job, runsWorkspace, scheduleProjectChatsCache{})
}

func (s *ProjectActionDispatcher) jobResponseWithChats(job productScheduleJob, runsWorkspace string, chatsCache scheduleProjectChatsCache) ScheduledJobResponse {
	sched := job.Effective()
	var projectChats []crewOwnerChat
	var hasChats bool
	if chatsCache != nil && strings.TrimSpace(job.ProjectID) != "" {
		projectChats, hasChats = chatsCache.get(job)
	}
	var runDestinations []ScheduleRunDestination
	if hasChats {
		runDestinations = messageScheduleRunDestinationsFromChats(job, projectChats)
	} else {
		runDestinations = messageScheduleRunDestinations(job)
	}
	var starts string
	if hasChats {
		starts = productScheduleStartsLineWithChats(job, projectChats)
	} else {
		starts = productScheduleStartsLine(job)
	}
	resp := ScheduledJobResponse{
		ID:                  job.ID(),
		ChatKey:             scheduleChatKey(job),
		ChatID:              strings.TrimPrefix(scheduleChatKey(job), strings.TrimSpace(job.ProjectID)+codeChatSideMarker),
		RunDestinations:     runDestinations,
		Name:                sched.Name,
		Description:         sched.Description,
		EntityType:          "product",
		WorkspacePath:       runsWorkspace,
		WorkflowID:          firstNonEmptyTrimmed(job.ProjectID, job.Profile.ID),
		WorkflowLabel:       firstNonEmptyTrimmed(job.ProjectTitle, job.Profile.Name),
		Mode:                "workshop",
		Messages:            sched.Messages,
		ScheduleType:        "cron",
		CronExpression:      sched.CronExpression,
		Timezone:            sched.Timezone,
		Enabled:             sched.Enabled,
		LastSessionID:       job.State.LastSessionID,
		LastStatus:          job.State.LastStatus,
		LastError:           job.State.LastError,
		LastDurationMs:      job.State.LastDurationMs,
		RunCount:            job.State.RunCount,
		ConsecutiveFailures: job.State.ConsecutiveFailures,
		RunDestination:      scheduleRunDestination(job.Schedule),
		CadenceHours:        sched.CadenceHours,
		DeferredReason:      s.deferredReason(job.UserID, job.ID()),
		Starts:              starts,
		ChangedBy:           automationChangedByLine(job.Schedule.CreatedBy, job.Schedule.UpdatedBy),
	}
	if when := sched.When; when != nil && when.After != nil {
		after := when.After
		resp.AfterTerminalStatus = after.Outcome
		for _, id := range after.Schedules {
			resp.AfterScheduleIDs = append(resp.AfterScheduleIDs, projectScheduleJobID(job.Profile.ID, job.ProjectID, id))
		}
		resp.AfterDelayMinutes, resp.DependencyDeadline = after.DelayMinutes, after.Deadline
	}
	resp.TargetWorkflowID, resp.InputPreset, resp.Inputs, resp.RouteSelections = sched.WorkflowID, sched.InputPreset, sched.Inputs, sched.RouteSelections
	resp.KeepAwake, resp.KeepAwakeOnBattery = sched.KeepAwake, sched.KeepAwakeOnBattery
	if sched.WorkflowID != "" {
		resp.Kind = "workflow"
	}
	if sched.Condition != nil {
		resp.Kind = "condition"
	}
	if sched.CronExpression == "" && sched.CadenceHours > 0 {
		// The cadence form has no cron line; describe it so the UI shows something.
		resp.Description = strings.TrimSpace(resp.Description + fmt.Sprintf(" (every %dh)", sched.CadenceHours))
	}
	if last := job.lastRun(); !last.IsZero() {
		resp.LastRunAt = &last
	}
	if sched.When != nil && len(sched.When.Dates) > 0 {
		// Loaded canonical dates must have the same reply as the creation
		// projection, which carries RunAt only until it is saved.
		resp.ScheduleType = "calendar"
		resp.Timezone = sched.When.Timezone
		for _, date := range sched.When.Dates {
			resp.CalendarItems = append(resp.CalendarItems, CalendarScheduleItem{Date: date.Date, Time: date.Time})
		}
		if sched.Enabled {
			resp.NextRunAt = getNextRunTimeForCalendar(WorkflowSchedule{Timezone: resp.Timezone, CalendarItems: resp.CalendarItems})
		}
	} else if strings.TrimSpace(sched.RunAt) != "" {
		// A one-time schedule is shown as a calendar entry: its date and time in the schedule's timezone.
		resp.ScheduleType = "calendar"
		resp.Description = strings.TrimSpace(resp.Description + " (one time)")
		if at, err := sched.RunAtTime(); err == nil {
			loc := time.UTC // Matches the saved date's default, never the server's local timezone.
			if zone, zoneErr := time.LoadLocation(strings.TrimSpace(sched.Timezone)); zoneErr == nil && strings.TrimSpace(sched.Timezone) != "" {
				loc = zone
			}
			local := at.In(loc)
			resp.CalendarItems = []CalendarScheduleItem{{Date: local.Format("2006-01-02"), Time: local.Format("15:04")}}
			if sched.Enabled && job.lastRun().IsZero() {
				next := at.UTC()
				resp.NextRunAt = &next
			}
		}
	} else if sched.Enabled {
		d := productschedule.Decide(sched, productschedule.Inputs{Now: time.Now(), ActivatedAt: job.activatedAt(), LastRun: job.lastRun(), SinceInteractive: 365 * 24 * time.Hour})
		if !d.ScheduledFor.IsZero() {
			next := d.ScheduledFor.UTC()
			resp.NextRunAt = &next
		} else if sched.CronExpression != "" {
			resp.NextRunAt = getNextRunTime(sched.CronExpression, sched.Timezone)
		}
	}
	if r, ok := s.Running(job.UserID, job.ID()); ok {
		resp.LastStatus = "running"
		resp.LastSessionID = r.SessionID
		started := r.StartedAt
		resp.LastRunAt = &started
	}
	return resp
}

// projectScheduleRunsInOwnChat: a Crew schedule names where it runs, an agent or its own chat (owner, 25 Nov, #4046). A
// schedule whose agent no longer exists, or that names none, runs in its own chat, never in Main. Named agents a run
// creates on first use (AgentName), Watchers, webhooks and functions keep their own rules.
func projectScheduleRunsInOwnChat(ctx context.Context, job productScheduleJob) bool {
	if !isProjectProfileID(job.Profile.ID) || job.AgentName != "" || job.AutomationKind != "" || job.Schedule.Condition != nil || job.GuestCallerID != "" {
		return false
	}
	chatKey := scheduleChatKey(job)
	return chatKey == "" || !projectChatExists(ctx, job.UserID, job.Profile.ID, job.ProjectID, chatKey)
}

// scheduleChatKey is the side chat a project schedule was set from, when it is
// one of this project's chats ("<projectId>:chat:<id>"); "" means the main chat.
func scheduleChatKey(job productScheduleJob) string {
	key := strings.TrimSpace(job.Schedule.ChatKey)
	project := strings.TrimSpace(job.ProjectID)
	chatID := strings.TrimPrefix(key, project+codeChatSideMarker)
	if key == "" || project == "" || !strings.HasPrefix(key, project+codeChatSideMarker) || chatID == "" || strings.Contains(chatID, ":") {
		return ""
	}
	return key
}

// projectChatExists reports whether that chat is still one of the project's
// chats in the owner's conversation registry.
func projectChatExists(ctx context.Context, userID, profileID, projectID, chatKey string) bool {
	chats, err := defaultProductConversationRegistryStore().projectChats(ctx, userID, profileID, projectID)
	if err != nil {
		return false
	}
	for _, chat := range chats {
		if chat.ConversationKey == chatKey {
			return true
		}
	}
	return false
}

// projectRunDestinations lists the places a project schedule can run: the main chat, each of the
// person's own tabs by its name (the same name the Crew's tab list shows), and the schedule's own
// conversation.
func projectRunDestinations(job productScheduleJob) []ScheduleRunDestination {
	if strings.TrimSpace(job.ProjectID) == "" {
		return nil
	}
	chats, _ := crewOwnerChatRecords(context.Background(), job.UserID, job.Profile.ID, job.ProjectID, job.WorkspacePath)
	return projectRunDestinationsFromChats(job, chats)
}

func projectRunDestinationsFromChats(job productScheduleJob, chats []crewOwnerChat) []ScheduleRunDestination {
	if strings.TrimSpace(job.ProjectID) == "" {
		return nil
	}
	out := []ScheduleRunDestination{{ID: runDestinationNew, Label: runDestinationChoiceNew.Label}}
	tabs := []ScheduleRunDestination{}
	side := strings.TrimSpace(job.ProjectID) + codeChatSideMarker
	for _, chat := range chats {
		key := chat.Record.ConversationKey
		// The main chat is listed once, as "chat", even when its record sits under a tab key.
		if chat.OwnerID != job.UserID || !strings.HasPrefix(key, side) {
			continue
		}
		id := strings.TrimPrefix(key, side)
		tabs = append(tabs, ScheduleRunDestination{ID: id, Label: firstNonEmptyTrimmed(chat.Identity.Name, "Chat "+id)})
	}
	sort.Slice(tabs, func(i, j int) bool { return strings.ToLower(tabs[i].Label) < strings.ToLower(tabs[j].Label) })
	out = append(out, tabs...)
	return append(out, ScheduleRunDestination{ID: runDestinationIsolated, Label: runDestinationChoiceIsolated.Label})
}

// messageScheduleRunDestinations are the places a person picks for a Crew message schedule (owner, 9 Nov): its own
// chat first (the default), then an existing chat: Main and each of their tabs. "A new chat each time" is listed only
// for a schedule already saved with it, so its row still shows where it runs; workflow timers keep
// projectRunDestinations (crewExecutableChatChoices).
func messageScheduleRunDestinations(job productScheduleJob) []ScheduleRunDestination {
	return filterMessageScheduleRunDestinations(job, projectRunDestinations(job))
}

func messageScheduleRunDestinationsFromChats(job productScheduleJob, chats []crewOwnerChat) []ScheduleRunDestination {
	return filterMessageScheduleRunDestinations(job, projectRunDestinationsFromChats(job, chats))
}

func filterMessageScheduleRunDestinations(job productScheduleJob, all []ScheduleRunDestination) []ScheduleRunDestination {
	if len(all) == 0 {
		return nil
	}
	out := []ScheduleRunDestination{{ID: runDestinationIsolated, Label: runDestinationChoiceIsolated.Label}}
	for _, choice := range all {
		if choice.ID == runDestinationIsolated || (choice.ID == runDestinationNew && !job.Schedule.New) {
			continue
		}
		out = append(out, choice)
	}
	return out
}

// projectScheduleChatKey turns a tab's chat id (from the project's chat list)
// into the key a project schedule runs in. An empty id, or "main" (how a workflow schedule saves the Main chat),
// is the main chat; "main" was refused as an unknown tab, so no schedule delivering to Main could be saved.
// scheduleChooseAgentMessage is the one refusal for a schedule that names no place to run.
const scheduleChooseAgentMessage = "Choose an agent for this schedule, or its own chat"

func projectScheduleChatKey(ctx context.Context, userID, profileID, projectID, chatID string) (string, error) {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return "", nil
	}
	// Main is an agent like any other, named by its own id (#4046); "main" is no stand-in for it.
	if chatID == codeChatMainName {
		return "", fmt.Errorf("%s", scheduleChooseAgentMessage)
	}
	key := chatID
	if !strings.HasPrefix(key, strings.TrimSpace(projectID)+codeChatSideMarker) {
		key = strings.TrimSpace(projectID) + codeChatSideMarker + chatID
	}
	if !projectChatExists(ctx, userID, profileID, projectID, key) {
		return "", fmt.Errorf("chat_id %q is not a tab of this project; list the agents and choose one", chatID)
	}
	return key, nil
}

func (s *ProjectActionDispatcher) executeAutomationTurn(ctx context.Context, request map[string]interface{}, sessionID, userID string) (internalSessionTurnResult, error) {
	if s.automationTurnRunner != nil {
		return s.automationTurnRunner(ctx, request, sessionID, userID)
	}
	return s.api.startSessionInternalWithResult(ctx, request, sessionID, userID, nil)
}

// crewScheduleVisibleTo applies the Crew schedule privacy rule (owner, 19 Nov): a chat schedule is seen and
// changed only by the person it runs as; a workflow schedule only by the Crew owner.
func crewScheduleVisibleTo(job productScheduleJob, caller string) bool {
	if job.ProjectID == "" || !isProjectProfileID(job.Profile.ID) || job.WatcherSource != nil {
		return true
	}
	owner := firstNonEmptyTrimmed(job.CrewOwner, job.UserID)
	if job.Schedule.WorkflowID != "" {
		return caller == owner
	}
	return caller == job.UserID
}

// crewScheduleWorkflowAllowed refuses a Team member's workflow schedule in someone else's Crew: it would run
// as the owner with their personal vault.
func crewScheduleWorkflowAllowed(caller, owner string, schedule productschedule.Schedule) error {
	if schedule.WorkflowID == "" || caller == owner {
		return nil
	}
	return fmt.Errorf("%s", crewWorkflowScheduleOwnerOnly)
}

const crewWorkflowScheduleOwnerOnly = "Only the project owner can schedule its workflows, because they run with the owner's own keys. Ask the owner to schedule it."
