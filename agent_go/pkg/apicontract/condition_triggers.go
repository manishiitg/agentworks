package apicontract

import (
	"time"

	"github.com/invopop/jsonschema"
)

// ReplyWaitSource identifies the external system a reply-wait Watcher polls.
type ReplyWaitSource string

const (
	ReplyWaitSourceSlack       ReplyWaitSource = "slack"
	ReplyWaitSourceGitHubIssue ReplyWaitSource = "github_issue"
)

func AllReplyWaitSources() []ReplyWaitSource {
	return []ReplyWaitSource{
		ReplyWaitSourceSlack,
		ReplyWaitSourceGitHubIssue,
	}
}

func (ReplyWaitSource) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllReplyWaitSources()))
	for _, v := range AllReplyWaitSources() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "ReplyWaitSource", Type: "string", Enum: values}
}

// ReplyWaitMode controls how outbound communication replies are gated on a watch (#6961).
type ReplyWaitMode string

const (
	ReplyWaitModeObserve ReplyWaitMode = "observe"
	ReplyWaitModeDraft   ReplyWaitMode = "draft"
	ReplyWaitModeSafe    ReplyWaitMode = "safe"
	ReplyWaitModeFull    ReplyWaitMode = "full"
)

func AllReplyWaitModes() []ReplyWaitMode {
	return []ReplyWaitMode{
		ReplyWaitModeObserve,
		ReplyWaitModeDraft,
		ReplyWaitModeSafe,
		ReplyWaitModeFull,
	}
}

func (ReplyWaitMode) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllReplyWaitModes()))
	for _, v := range AllReplyWaitModes() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "ReplyWaitMode", Type: "string", Enum: values}
}

// ConditionGitHubPRMode selects how a native GitHub PR Watcher monitors a pull request.
type ConditionGitHubPRMode string

const (
	ConditionGitHubPRModeChecks     ConditionGitHubPRMode = "checks"
	ConditionGitHubPRModeDeployment ConditionGitHubPRMode = "deployment"
	ConditionGitHubPRModeAutofix    ConditionGitHubPRMode = "autofix"
	ConditionGitHubPRModeReady      ConditionGitHubPRMode = "ready"
)

func AllConditionGitHubPRModes() []ConditionGitHubPRMode {
	return []ConditionGitHubPRMode{
		ConditionGitHubPRModeChecks,
		ConditionGitHubPRModeDeployment,
		ConditionGitHubPRModeAutofix,
		ConditionGitHubPRModeReady,
	}
}

func (ConditionGitHubPRMode) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllConditionGitHubPRModes()))
	for _, v := range AllConditionGitHubPRModes() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "ConditionGitHubPRMode", Type: "string", Enum: values}
}

// ConditionCheckMode selects how a Watcher is triggered.
type ConditionCheckMode string

const (
	ConditionCheckModeSchedule ConditionCheckMode = "schedule"
	ConditionCheckModeEvent    ConditionCheckMode = "event"
	ConditionCheckModeBoth     ConditionCheckMode = "both"
	ConditionCheckModeInbox    ConditionCheckMode = "inbox"
)

func AllConditionCheckModes() []ConditionCheckMode {
	return []ConditionCheckMode{
		ConditionCheckModeSchedule,
		ConditionCheckModeEvent,
		ConditionCheckModeBoth,
		ConditionCheckModeInbox,
	}
}

func (ConditionCheckMode) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllConditionCheckModes()))
	for _, v := range AllConditionCheckModes() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "ConditionCheckMode", Type: "string", Enum: values}
}

// ConditionEmailSource selects which mailbox an inbox Watcher reads.
type ConditionEmailSource string

const (
	ConditionEmailSourceCrewInbox     ConditionEmailSource = "crew_inbox"
	ConditionEmailSourcePersonalGmail ConditionEmailSource = "personal_gmail"
)

func AllConditionEmailSources() []ConditionEmailSource {
	return []ConditionEmailSource{
		ConditionEmailSourceCrewInbox,
		ConditionEmailSourcePersonalGmail,
	}
}

func (ConditionEmailSource) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllConditionEmailSources()))
	for _, v := range AllConditionEmailSources() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "ConditionEmailSource", Type: "string", Enum: values}
}

// ConditionEventAuthMode selects how webhook wakeups are authenticated.
type ConditionEventAuthMode string

const (
	ConditionEventAuthModeBearer ConditionEventAuthMode = "bearer"
	ConditionEventAuthModeGitHub ConditionEventAuthMode = "github"
)

func AllConditionEventAuthModes() []ConditionEventAuthMode {
	return []ConditionEventAuthMode{
		ConditionEventAuthModeBearer,
		ConditionEventAuthModeGitHub,
	}
}

func (ConditionEventAuthMode) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllConditionEventAuthModes()))
	for _, v := range AllConditionEventAuthModes() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "ConditionEventAuthMode", Type: "string", Enum: values}
}

// ConditionTargetKind selects where matching Watcher events are dispatched.
type ConditionTargetKind string

const (
	ConditionTargetKindAgent    ConditionTargetKind = "agent"
	ConditionTargetKindFunction ConditionTargetKind = "function"
	ConditionTargetKindRoute    ConditionTargetKind = "route"
	ConditionTargetKindTrigger  ConditionTargetKind = "trigger"
	ConditionTargetKindFeed     ConditionTargetKind = "feed"
)

func AllConditionTargetKinds() []ConditionTargetKind {
	return []ConditionTargetKind{
		ConditionTargetKindAgent,
		ConditionTargetKindFunction,
		ConditionTargetKindRoute,
		ConditionTargetKindTrigger,
		ConditionTargetKindFeed,
	}
}

func (ConditionTargetKind) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllConditionTargetKinds()))
	for _, v := range AllConditionTargetKinds() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "ConditionTargetKind", Type: "string", Enum: values}
}

// ConditionGitHubPR configures a native GitHub PR Watcher.
type ConditionGitHubPR struct {
	ConnectionID string                `json:"connection_id,omitempty"`
	ChatKey      string                `json:"chat_key,omitempty"`
	SessionID    string                `json:"session_id,omitempty"`
	Repository   string                `json:"repository"`
	Number       int                   `json:"number"`
	Mode         ConditionGitHubPRMode `json:"mode"`
	Worktree     string                `json:"worktree,omitempty"`
	Branch       string                `json:"branch,omitempty"`
	Login        string                `json:"login,omitempty"`
	HeadSHA      string                `json:"head_sha,omitempty"`
	ReviewBots   []string              `json:"review_bots,omitempty"`
}

// ReplyWaitConfig configures a native reply-wait Watcher (Slack or GitHub issue).
type ReplyWaitConfig struct {
	Source           ReplyWaitSource `json:"source"`
	ChatKey          string          `json:"chat_key,omitempty"`
	SessionID        string          `json:"session_id,omitempty"`
	ConnectionID     string          `json:"connection_id,omitempty"`
	TargetID         string          `json:"target_id"`
	ThreadID         string          `json:"thread_id,omitempty"`
	SentID           string          `json:"sent_id,omitempty"`
	SinceTS          string          `json:"since_ts,omitempty"`
	Link             string          `json:"link,omitempty"`
	Label            string          `json:"label,omitempty"`
	Preview          string          `json:"preview,omitempty"`
	ExpiresAt        int64           `json:"expires_at,omitempty"`
	Ongoing          bool            `json:"ongoing,omitempty"`
	AutoReply        bool            `json:"auto_reply,omitempty"`
	ReplyMode        ReplyWaitMode   `json:"reply_mode,omitempty"`
	SkipBots         bool            `json:"skip_bots,omitempty"`
	SkipSelf         bool            `json:"skip_self,omitempty"`
	MentionsOnly     bool            `json:"mentions_only,omitempty"`
	ReactionsAllowed *bool           `json:"reactions_allowed,omitempty"`
	CustomRule       string          `json:"custom_rule,omitempty"`
	FilterRule       string          `json:"filter_rule,omitempty"`
	AgentTag         bool            `json:"agent_tag,omitempty"`
}

// HeldReplyDraftStatus tracks the lifecycle of an outbound reply held by the send gate (#6961).
type HeldReplyDraftStatus string

const (
	HeldReplyDraftStatusPending   HeldReplyDraftStatus = "pending"
	HeldReplyDraftStatusSending   HeldReplyDraftStatus = "sending"
	HeldReplyDraftStatusSent      HeldReplyDraftStatus = "sent"
	HeldReplyDraftStatusDismissed HeldReplyDraftStatus = "dismissed"
	HeldReplyDraftStatusFailed    HeldReplyDraftStatus = "failed"
)

func AllHeldReplyDraftStatuses() []HeldReplyDraftStatus {
	return []HeldReplyDraftStatus{
		HeldReplyDraftStatusPending,
		HeldReplyDraftStatusSending,
		HeldReplyDraftStatusSent,
		HeldReplyDraftStatusDismissed,
		HeldReplyDraftStatusFailed,
	}
}

func (HeldReplyDraftStatus) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllHeldReplyDraftStatuses()))
	for _, v := range AllHeldReplyDraftStatuses() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "HeldReplyDraftStatus", Type: "string", Enum: values}
}

// HeldReplyDraft represents one outbound communication call intercepted by the server
// reply send gate (or drafted explicitly in Auto-safe mode) awaiting owner approval (#6961).
type HeldReplyDraft struct {
	ID           string               `json:"id"`
	ProjectID    string               `json:"project_id"`
	SessionID    string               `json:"session_id,omitempty"`
	WatchID      string               `json:"watch_id,omitempty"`
	Source       ReplyWaitSource      `json:"source"`
	ConnectionID string               `json:"connection_id,omitempty"`
	Server       string               `json:"server"`
	Tool         string               `json:"tool"`
	TargetID     string               `json:"target_id"`
	ThreadID     string               `json:"thread_id,omitempty"`
	Label        string               `json:"label,omitempty"`
	Text         string               `json:"text"`
	Arguments    map[string]any       `json:"arguments,omitempty"`
	Reason       string               `json:"reason,omitempty"`
	Status       HeldReplyDraftStatus `json:"status"`
	Error        string               `json:"error,omitempty"`
	TaskID       string               `json:"task_id,omitempty"`
	CreatedAt    int64                `json:"created_at"`
	SentAt       int64                `json:"sent_at,omitempty"`
}

// HeldReplyDraftListResponse is returned by action=list_drafts on /api/condition-triggers.
type HeldReplyDraftListResponse struct {
	Drafts []HeldReplyDraft `json:"drafts"`
}

// ConditionTarget describes where matching Watcher events are sent.
type ConditionTarget struct {
	InputPreset string              `json:"input_preset,omitempty"`
	Inputs      map[string]string   `json:"inputs,omitempty"`
	Kind        ConditionTargetKind `json:"kind"`
	Name        string              `json:"name,omitempty"`
	Function    string              `json:"function,omitempty"`
	TriggerID   string              `json:"trigger_id,omitempty"`
	ChatID      string              `json:"chat_id,omitempty"`
	Message     string              `json:"message,omitempty"`
	Arguments   map[string]any      `json:"arguments,omitempty"`
	Routes      map[string]string   `json:"route_selections,omitempty"`
	Groups      []string            `json:"group_names,omitempty"`
	App         string              `json:"app,omitempty"`
	Link        string              `json:"link,omitempty"`
	Steps       []string            `json:"steps,omitempty"`
	Rules       string              `json:"rules,omitempty"`
}

// ConditionTrigger is the wire DTO returned by /api/condition-triggers for list, create, and update.
type ConditionTrigger struct {
	GitHubPR       *ConditionGitHubPR     `json:"github_pr,omitempty"`
	ReplyWait      *ReplyWaitConfig       `json:"reply_wait,omitempty"`
	ID             string                 `json:"id"`
	Name           string                 `json:"name"`
	Enabled        bool                   `json:"enabled"`
	CreatedAt      string                 `json:"created_at,omitempty"`
	CheckMode      ConditionCheckMode     `json:"check_mode,omitempty"`
	EmailSource    ConditionEmailSource   `json:"email_source,omitempty"`
	EmailAccountID string                 `json:"email_account_id,omitempty"`
	EmailSince     int64                  `json:"email_since,omitempty"`
	EventAuthMode  ConditionEventAuthMode `json:"event_auth_mode,omitempty"`
	EventSecret    string                 `json:"event_secret_name,omitempty"`
	EventPath      string                 `json:"event_path,omitempty"`
	Once           bool                   `json:"once,omitempty"`
	CompletedAt    string                 `json:"completed_at,omitempty"`
	OnceStatus     string                 `json:"once_status,omitempty"`
	CronExpression string                 `json:"cron_expression"`
	Timezone       string                 `json:"timezone"`
	Script         string                 `json:"script"`
	SHA256         string                 `json:"sha256"`
	Revision       string                 `json:"revision"`
	Secrets        []string               `json:"secrets,omitempty"`
	Target         ConditionTarget        `json:"target"`
	LastStatus     string                 `json:"last_status,omitempty"`
	LastError      string                 `json:"last_error,omitempty"`
	// LastErrorReconnect is the server's decision that the last error needs the person to reconnect the account.
	LastErrorReconnect bool   `json:"last_error_reconnect,omitempty"`
	LastRunAt          string `json:"last_run_at,omitempty"`
	ChangedBy          string `json:"changed_by,omitempty"`
	MadeBy             string `json:"made_by,omitempty"`
	ReplyWaitReplies   *int   `json:"reply_wait_replies,omitempty"`
	GmailOf            string `json:"gmail_of,omitempty"`
}

// WatcherCaller describes another person's Watcher calling a shared entry point of this product.
type WatcherCaller struct {
	OwnerID        string          `json:"owner_id"`
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Target         ConditionTarget `json:"target"`
	Enabled        bool            `json:"enabled"`
	LastStatus     string          `json:"last_status,omitempty"`
	LastRunAt      string          `json:"last_run_at,omitempty"`
	LastDispatchAt string          `json:"last_dispatch_at,omitempty"`
	CompletedAt    string          `json:"completed_at,omitempty"`
}

// ConditionTriggerChat identifies a project chat available as an agent target.
type ConditionTriggerChat struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ConditionTriggerListResponse is the response for GET /api/condition-triggers.
type ConditionTriggerListResponse struct {
	Triggers []ConditionTrigger     `json:"triggers"`
	Callers  []WatcherCaller        `json:"callers,omitempty"`
	Chats    []ConditionTriggerChat `json:"chats,omitempty"`
}

// ConditionEvent is the wire payload for a single matched event in ConditionHistory.
type ConditionEvent struct {
	ID      string         `json:"id"`
	Payload map[string]any `json:"payload"`
}

// ConditionHistoryEvent is a single ledger row returned by GET /api/condition-triggers/{id}/history.
type ConditionHistoryEvent struct {
	Event        ConditionEvent `json:"event"`
	Revision     string         `json:"revision"`
	Status       string         `json:"status"`
	Receipt      string         `json:"receipt,omitempty"`
	DispatchedAt time.Time      `json:"dispatched_at,omitempty"`
	Error        string         `json:"error,omitempty"`
	SeenAt       time.Time      `json:"seen_at"`
	AttemptAt    time.Time      `json:"attempt_at,omitempty"`
	NextAttempt  time.Time      `json:"next_attempt,omitempty"`
}

// ConditionHistoryCheck is a single check run returned by GET /api/condition-triggers/{id}/history.
type ConditionHistoryCheck struct {
	ID                       string     `json:"id"`
	ScheduleID               string     `json:"schedule_id"`
	TriggerSource            string     `json:"trigger_source,omitempty"`
	ScheduledFor             *time.Time `json:"scheduled_for,omitempty"`
	RunFolder                string     `json:"run_folder,omitempty"`
	ExecutionWorkspacePath   string     `json:"execution_workspace_path,omitempty"`
	ConcurrencyMode          string     `json:"concurrency_mode,omitempty"`
	ParallelRiskAcknowledged bool       `json:"parallel_risk_acknowledged,omitempty"`
	SessionID                string     `json:"session_id,omitempty"`
	Status                   string     `json:"status"`
	Error                    string     `json:"error,omitempty"`
	FinalResponse            string     `json:"final_response,omitempty"`
	RanWorkflow              *bool      `json:"ran_workflow,omitempty"`
	DurationMs               *int64     `json:"duration_ms,omitempty"`
	GroupNames               []string   `json:"group_names"`
	StartedAt                time.Time  `json:"started_at"`
	CompletedAt              *time.Time `json:"completed_at,omitempty"`
}

// ConditionHistory is the response for GET /api/condition-triggers/{id}/history.
type ConditionHistory struct {
	Pending int                     `json:"pending"`
	Events  []ConditionHistoryEvent `json:"events"`
	Checks  []ConditionHistoryCheck `json:"checks"`
}

// ConditionTriggerDeleteResponse is the response for action=delete on /api/condition-triggers.
type ConditionTriggerDeleteResponse struct {
	Deleted bool `json:"deleted"`
}

// ConditionTriggerCheckResponse is the response for action=check on /api/condition-triggers.
type ConditionTriggerCheckResponse struct {
	Checked bool `json:"checked"`
}

// ConditionTriggersSchema is the root schema container for condition-triggers.schema.json.
type ConditionTriggersSchema struct {
	ReplyWaitSource      ReplyWaitSource                `json:"reply_wait_source"`
	ReplyWaitMode        ReplyWaitMode                  `json:"reply_wait_mode"`
	HeldReplyDraftStatus HeldReplyDraftStatus           `json:"held_reply_draft_status"`
	GitHubPRMode         ConditionGitHubPRMode          `json:"github_pr_mode"`
	CheckMode            ConditionCheckMode             `json:"check_mode"`
	EmailSource          ConditionEmailSource           `json:"email_source"`
	EventAuthMode        ConditionEventAuthMode         `json:"event_auth_mode"`
	TargetKind           ConditionTargetKind            `json:"target_kind"`
	GitHubPR             ConditionGitHubPR              `json:"github_pr"`
	ReplyWait            ReplyWaitConfig                `json:"reply_wait"`
	HeldReplyDraft       HeldReplyDraft                 `json:"held_reply_draft"`
	HeldDraftList        HeldReplyDraftListResponse     `json:"held_draft_list"`
	Target               ConditionTarget                `json:"target"`
	Trigger              ConditionTrigger               `json:"trigger"`
	Caller               WatcherCaller                  `json:"caller"`
	Chat                 ConditionTriggerChat           `json:"chat"`
	ListResponse         ConditionTriggerListResponse   `json:"list_response"`
	Event                ConditionEvent                 `json:"event"`
	HistoryEvent         ConditionHistoryEvent          `json:"history_event"`
	HistoryCheck         ConditionHistoryCheck          `json:"history_check"`
	History              ConditionHistory               `json:"history"`
	DeleteResponse       ConditionTriggerDeleteResponse `json:"delete_response"`
	CheckResponse        ConditionTriggerCheckResponse  `json:"check_response"`
}
