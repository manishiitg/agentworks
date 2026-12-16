package apicontract

import (
	"time"

	"github.com/invopop/jsonschema"
)

// CrewPanelTasksMode selects how the project lead handles new Tasks.
type CrewPanelTasksMode string

const (
	CrewPanelTasksModeAuto CrewPanelTasksMode = "auto"
	CrewPanelTasksModeAsk  CrewPanelTasksMode = "ask"
	CrewPanelTasksModeOff  CrewPanelTasksMode = "off"
)

// AllCrewPanelTasksModes returns every valid CrewPanelTasksMode in deterministic order.
func AllCrewPanelTasksModes() []CrewPanelTasksMode {
	return []CrewPanelTasksMode{
		CrewPanelTasksModeAuto,
		CrewPanelTasksModeAsk,
		CrewPanelTasksModeOff,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (CrewPanelTasksMode) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllCrewPanelTasksModes()))
	for _, v := range AllCrewPanelTasksModes() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "CrewPanelTasksMode",
		Type:  "string",
		Enum:  values,
	}
}

// ProjectGoalTryState marks whether a goal experiment is kept, testing, or stopped.
type ProjectGoalTryState string

const (
	ProjectGoalTryStateKeep    ProjectGoalTryState = "keep"
	ProjectGoalTryStateTesting ProjectGoalTryState = "testing"
	ProjectGoalTryStateStopped ProjectGoalTryState = "stopped"
)

// AllProjectGoalTryStates returns every valid ProjectGoalTryState in deterministic order.
func AllProjectGoalTryStates() []ProjectGoalTryState {
	return []ProjectGoalTryState{
		ProjectGoalTryStateKeep,
		ProjectGoalTryStateTesting,
		ProjectGoalTryStateStopped,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (ProjectGoalTryState) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllProjectGoalTryStates()))
	for _, v := range AllProjectGoalTryStates() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "ProjectGoalTryState",
		Type:  "string",
		Enum:  values,
	}
}

// ProjectGoalStatus is the server-computed progress state of a ProjectGoal.
type ProjectGoalStatus string

const (
	ProjectGoalStatusUnset   ProjectGoalStatus = ""
	ProjectGoalStatusOnTrack ProjectGoalStatus = "on_track"
	ProjectGoalStatusBehind  ProjectGoalStatus = "behind"
	ProjectGoalStatusReached ProjectGoalStatus = "reached"
	ProjectGoalStatusDropped ProjectGoalStatus = "dropped"
)

// AllProjectGoalStatuses returns every valid ProjectGoalStatus in deterministic order.
func AllProjectGoalStatuses() []ProjectGoalStatus {
	return []ProjectGoalStatus{
		ProjectGoalStatusUnset,
		ProjectGoalStatusOnTrack,
		ProjectGoalStatusBehind,
		ProjectGoalStatusReached,
		ProjectGoalStatusDropped,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (ProjectGoalStatus) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllProjectGoalStatuses()))
	for _, v := range AllProjectGoalStatuses() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "ProjectGoalStatus",
		Type:  "string",
		Enum:  values,
	}
}

// CrewCloudState reports where a Crew lives and whether its Mac relay is reachable.
type CrewCloudState string

const (
	CrewCloudStateMac     CrewCloudState = "mac"
	CrewCloudStateMacOff  CrewCloudState = "mac_off"
	CrewCloudStateOnline  CrewCloudState = "online"
	CrewCloudStateOffline CrewCloudState = "offline"
)

// AllCrewCloudStates returns every valid CrewCloudState in deterministic order.
func AllCrewCloudStates() []CrewCloudState {
	return []CrewCloudState{
		CrewCloudStateMac,
		CrewCloudStateMacOff,
		CrewCloudStateOnline,
		CrewCloudStateOffline,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (CrewCloudState) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllCrewCloudStates()))
	for _, v := range AllCrewCloudStates() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "CrewCloudState",
		Type:  "string",
		Enum:  values,
	}
}

// CrewAccessLineKind identifies one row kind in the Crew panel Access tree.
type CrewAccessLineKind string

const (
	CrewAccessLineKindMac       CrewAccessLineKind = "mac"
	CrewAccessLineKindTeam      CrewAccessLineKind = "team"
	CrewAccessLineKindTeamLive  CrewAccessLineKind = "team_live"
	CrewAccessLineKindInTeam    CrewAccessLineKind = "in_team"
	CrewAccessLineKindDashboard CrewAccessLineKind = "dashboard"
	CrewAccessLineKindPublic    CrewAccessLineKind = "public"
	CrewAccessLineKindFolder    CrewAccessLineKind = "folder"
	CrewAccessLineKindClash     CrewAccessLineKind = "clash"
	CrewAccessLineKindShare     CrewAccessLineKind = "share"
)

// AllCrewAccessLineKinds returns every valid CrewAccessLineKind in deterministic order.
func AllCrewAccessLineKinds() []CrewAccessLineKind {
	return []CrewAccessLineKind{
		CrewAccessLineKindMac,
		CrewAccessLineKindTeam,
		CrewAccessLineKindTeamLive,
		CrewAccessLineKindInTeam,
		CrewAccessLineKindDashboard,
		CrewAccessLineKindPublic,
		CrewAccessLineKindFolder,
		CrewAccessLineKindClash,
		CrewAccessLineKindShare,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (CrewAccessLineKind) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllCrewAccessLineKinds()))
	for _, v := range AllCrewAccessLineKinds() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "CrewAccessLineKind",
		Type:  "string",
		Enum:  values,
	}
}

// CrewAccessLineGroup identifies which Access section row a CrewAccessLine sits under.
type CrewAccessLineGroup string

const (
	CrewAccessLineGroupTeam   CrewAccessLineGroup = "team"
	CrewAccessLineGroupOnline CrewAccessLineGroup = "online"
)

// AllCrewAccessLineGroups returns every valid CrewAccessLineGroup in deterministic order.
func AllCrewAccessLineGroups() []CrewAccessLineGroup {
	return []CrewAccessLineGroup{
		CrewAccessLineGroupTeam,
		CrewAccessLineGroupOnline,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (CrewAccessLineGroup) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllCrewAccessLineGroups()))
	for _, v := range AllCrewAccessLineGroups() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "CrewAccessLineGroup",
		Type:  "string",
		Enum:  values,
	}
}

// VersionHistoryState reports whether a project's Git-backed Version History is off, blocked, simple, or git.
type VersionHistoryState string

const (
	VersionHistoryStateOff     VersionHistoryState = "off"
	VersionHistoryStateBlocked VersionHistoryState = "blocked"
	VersionHistoryStateSimple  VersionHistoryState = "simple"
	VersionHistoryStateGit     VersionHistoryState = "git"
)

// AllVersionHistoryStates returns every valid VersionHistoryState in deterministic order.
func AllVersionHistoryStates() []VersionHistoryState {
	return []VersionHistoryState{
		VersionHistoryStateOff,
		VersionHistoryStateBlocked,
		VersionHistoryStateSimple,
		VersionHistoryStateGit,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (VersionHistoryState) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllVersionHistoryStates()))
	for _, v := range AllVersionHistoryStates() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "VersionHistoryState",
		Type:  "string",
		Enum:  values,
	}
}

// ProjectGoalTry is one experiment tried toward a ProjectGoal.
type ProjectGoalTry struct {
	What   string              `json:"what"`
	Result string              `json:"result,omitempty"`
	State  ProjectGoalTryState `json:"state,omitempty"`
}

// ProjectGoalPoint is one dated numeric reading for a ProjectGoal.
type ProjectGoalPoint struct {
	At    int64   `json:"at"`
	Value float64 `json:"value"`
}

// ProjectGoalBase holds the persisted definition of a project goal.
type ProjectGoalBase struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Unit     string  `json:"unit,omitempty"`
	Start    float64 `json:"start"`
	Target   float64 `json:"target"`
	Due      string  `json:"due,omitempty"`
	Measured string  `json:"measured,omitempty"`
	// DoneWhen makes an outcome goal: reached when this holds, no number to read (owner, 16 Dec).
	DoneWhen string `json:"done_when,omitempty"`
	// Proposed: the lead suggested it and the person hasn't approved it yet.
	Proposed bool               `json:"proposed,omitempty"`
	Rules    string             `json:"rules,omitempty"`
	Trying   string             `json:"trying,omitempty"`
	Tries    []ProjectGoalTry   `json:"tries,omitempty"`
	Points   []ProjectGoalPoint `json:"points,omitempty"`
	State    string             `json:"state,omitempty"`
	Created  int64              `json:"created_at"`
}

// ProjectGoal is a project goal as projected for the Crew panel and lead agent.
type ProjectGoal struct {
	ProjectGoalBase
	Now        float64           `json:"now"`
	Status     ProjectGoalStatus `json:"status"`
	Expected   float64           `json:"expected,omitempty"`
	PerDay     float64           `json:"per_day,omitempty"`
	NeedPerDay float64           `json:"need_per_day,omitempty"`
	DaysLeft   int               `json:"days_left,omitempty"`
	OpenTasks  int               `json:"open_tasks,omitempty"`
	DoneTasks  int               `json:"done_tasks,omitempty"`
	LastRead   int64             `json:"last_read_at,omitempty"`
	QuietDays  int               `json:"quiet_days,omitempty"`
}

// ProjectTaskGroup is one named group the lead organizes Tasks into.
type ProjectTaskGroup struct {
	Name   string `json:"name"`
	Note   string `json:"note,omitempty"`
	Folded bool   `json:"folded,omitempty"`
}

// ProjectTaskMove is one entry in "What the lead did" on a Tasks list.
type ProjectTaskMove struct {
	At     int64  `json:"at"`
	By     string `json:"by,omitempty"`
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	TaskID string `json:"task_id,omitempty"`
}

// CrewFileLimitFolder is one top-level folder and its loose file count in a FileLimitReport.
type CrewFileLimitFolder struct {
	Path  string `json:"path"`
	Files int    `json:"files"`
}

// CrewFileLimitReport is the project folder's reply file-limit verdict.
type CrewFileLimitReport struct {
	Over      bool                  `json:"over"`
	Files     int                   `json:"files"`
	Limit     int                   `json:"limit"`
	Checkouts int                   `json:"checkouts"`
	Folders   []CrewFileLimitFolder `json:"folders,omitempty"`
	CheckedAt time.Time             `json:"checked_at"`
}

// CrewFileLimit extends CrewFileLimitReport with whether the caller may move folders out.
type CrewFileLimit struct {
	CrewFileLimitReport
	CanFix bool `json:"can_fix"`
}

// VersionHistoryStatus describes a project's Git-backed Version History and private backup state.
type VersionHistoryStatus struct {
	State             VersionHistoryState `json:"state"`
	BlockedReason     string              `json:"blocked_reason,omitempty"`
	FolderName        string              `json:"folder_name"`
	AutoSave          bool                `json:"auto_save"`
	VersionCount      int                 `json:"version_count"`
	UnsavedCount      int                 `json:"unsaved_count"`
	LatestTitle       string              `json:"latest_title,omitempty"`
	LatestAt          int64               `json:"latest_at,omitempty"`
	BackupRepo        string              `json:"backup_repo,omitempty"`
	BackupPaused      bool                `json:"backup_paused,omitempty"`
	BackupPending     int                 `json:"backup_pending,omitempty"`
	LastBackupAt      int64               `json:"last_backup_at,omitempty"`
	GitHubConnected   bool                `json:"github_connected"`
	GitHubLogin       string              `json:"github_login,omitempty"`
	CanWrite          bool                `json:"can_write"`
	HasHistoryConfig  bool                `json:"has_history_config,omitempty"`
	SkippedLargeFiles []string            `json:"skipped_large_files,omitempty"`
}

// CrewAsk is one recent ask to a shared agent on a Mac.
type CrewAsk struct {
	Tab     string    `json:"tab"`
	Agent   string    `json:"agent"`
	Sender  string    `json:"sender"`
	Channel string    `json:"channel"`
	Key     string    `json:"conversation_key"`
	Session string    `json:"session_id"`
	Started time.Time `json:"started_at"`
	Active  bool      `json:"active"`
}

// CrewPanelAsk decorates a CrewAsk with server-worded panel label and detail lines.
type CrewPanelAsk struct {
	CrewAsk
	Label  string `json:"label"`
	Detail string `json:"detail"`
}

// CrewAccessLine is one item in the Crew panel's Access tree.
type CrewAccessLine struct {
	Kind     CrewAccessLineKind  `json:"kind"`
	Group    CrewAccessLineGroup `json:"group"`
	Title    string              `json:"title"`
	Detail   string              `json:"detail,omitempty"`
	Path     string              `json:"path,omitempty"`
	Ask      string              `json:"ask,omitempty"`
	Target   string              `json:"target,omitempty"`
	Count    int                 `json:"count,omitempty"`
	Tag      string              `json:"tag,omitempty"`
	Progress *TeamSyncProgress   `json:"progress,omitempty"`
}

// CrewPanelAccess holds the Crew panel's Access/Team/Online summary section payload.
type CrewPanelAccess struct {
	Where      SidebarProjectWhere `json:"where,omitempty"`
	Place      CrewCloudState      `json:"place,omitempty"`
	Role       string              `json:"role,omitempty"`
	View       string              `json:"view,omitempty"`
	Summary    string              `json:"summary,omitempty"`
	TeamDetail string              `json:"team_detail,omitempty"`
	CoOwners   bool                `json:"co_owners,omitempty"`
	Tree       []CrewAccessLine    `json:"tree"`
	Asking     []CrewPanelAsk      `json:"asking"`
}

// CrewPanelGitRow holds Git checkout metadata for "changes" rows.
type CrewPanelGitRow struct {
	CommitAt     int64  `json:"commit_at,omitempty"`
	Commit       string `json:"commit,omitempty"`
	FetchedAt    int64  `json:"fetched_at,omitempty"`
	GitHubRepo   string `json:"github_repo,omitempty"`
	Changed      bool   `json:"changed,omitempty"`
	ChangedFiles int    `json:"changed_files,omitempty"`
}

// CrewPanelGitHubRow holds display-only account metadata for the "github" row.
type CrewPanelGitHubRow struct {
	Login string   `json:"login,omitempty"`
	Orgs  []string `json:"orgs,omitempty"`
}

// CrewPanelDashboardRow holds display flags for "dashboards" rows.
type CrewPanelDashboardRow struct {
	Motion   bool `json:"motion,omitempty"`
	Artifact bool `json:"artifact,omitempty"`
}

// CrewPanelActivityRow holds Project activity feed metadata.
type CrewPanelActivityRow struct {
	Items     []ProjectFeedItem `json:"items,omitempty"`
	Steps     []string          `json:"steps,omitempty"`
	Rules     string            `json:"rules,omitempty"`
	DoneCount int               `json:"done_count,omitempty"`
}

// CrewPanelProjectTasksRow holds shared Tasks list metadata.
type CrewPanelProjectTasksRow struct {
	Tasks         []ProjectTask      `json:"tasks,omitempty"`
	Lead          string             `json:"lead,omitempty"`
	TasksMode     CrewPanelTasksMode `json:"tasks_mode,omitempty"`
	Paused        bool               `json:"paused,omitempty"`
	TaskGroups    []ProjectTaskGroup `json:"task_groups,omitempty"`
	Focus         string             `json:"focus,omitempty"`
	TaskMoves     []ProjectTaskMove  `json:"task_moves,omitempty"`
	Goals         []ProjectGoal      `json:"goals,omitempty"`
	NeedsYouCount int                `json:"needs_you_count,omitempty"`
	OpenCount     int                `json:"open_count,omitempty"`
	OldCount      int                `json:"old_count,omitempty"` // open tasks with no update for a week
	DoneDay       int                `json:"done_day,omitempty"`  // tasks finished in the last 24 hours (Autopilot status line)
}

// CrewPanelRow is one flat display row inside a CrewPanelSection.
type CrewPanelRow struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Detail      string `json:"detail,omitempty"`
	Destination string `json:"destination,omitempty"`
	Connected   bool   `json:"connected,omitempty"`
	Attention   bool   `json:"attention,omitempty"`
	Path        string `json:"path,omitempty"`
	Group       string `json:"group,omitempty"`
	Count       string `json:"count,omitempty"`

	CrewPanelGitRow
	CrewPanelGitHubRow
	CrewPanelDashboardRow
	CrewPanelActivityRow
	CrewPanelProjectTasksRow
}

// CrewPanelSection is one section of the Crew panel response.
type CrewPanelSection struct {
	ID             string                `json:"id"`
	Title          string                `json:"title"`
	Detail         string                `json:"detail,omitempty"`
	Changed        int                   `json:"changed,omitempty"`
	Rows           []CrewPanelRow        `json:"rows"`
	Busy           bool                  `json:"busy,omitempty"`
	Stale          bool                  `json:"stale,omitempty"`
	Error          string                `json:"error,omitempty"`
	Access         *CrewPanelAccess      `json:"access,omitempty"`
	FileLimit      *CrewFileLimit        `json:"file_limit,omitempty"`
	VersionHistory *VersionHistoryStatus `json:"version_history,omitempty"`
}

// CrewPanel is the response of GET /api/crews/{id}/panel.
type CrewPanel struct {
	Details        map[string]string  `json:"details"`
	RefreshAfterMS int64              `json:"refresh_after_ms,omitempty"`
	RefreshAttempt int                `json:"refresh_attempt,omitempty"`
	RefreshNote    string             `json:"refresh_note,omitempty"`
	Project        string             `json:"project"`
	Workspace      string             `json:"workspace"`
	Busy           bool               `json:"busy"`
	MacElsewhere   bool               `json:"mac_elsewhere"`
	Sections       []CrewPanelSection `json:"sections"`
}

// CrewPanelSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/crew-panel.schema.json -> frontend/src/generated/crew-panel.ts.
type CrewPanelSchema struct {
	TasksMode            CrewPanelTasksMode   `json:"tasks_mode"`
	ProjectGoalTryState  ProjectGoalTryState  `json:"project_goal_try_state"`
	ProjectGoalStatus    ProjectGoalStatus    `json:"project_goal_status"`
	CloudState           CrewCloudState       `json:"cloud_state"`
	AccessLineKind       CrewAccessLineKind   `json:"access_line_kind"`
	AccessLineGroup      CrewAccessLineGroup  `json:"access_line_group"`
	VersionHistoryState  VersionHistoryState  `json:"version_history_state"`
	ProjectGoalTry       ProjectGoalTry       `json:"project_goal_try"`
	ProjectGoalPoint     ProjectGoalPoint     `json:"project_goal_point"`
	ProjectGoalBase      ProjectGoalBase      `json:"project_goal_base"`
	ProjectGoal          ProjectGoal          `json:"project_goal"`
	ProjectTaskGroup     ProjectTaskGroup     `json:"project_task_group"`
	ProjectTaskMove      ProjectTaskMove      `json:"project_task_move"`
	FileLimitFolder      CrewFileLimitFolder  `json:"file_limit_folder"`
	FileLimitReport      CrewFileLimitReport  `json:"file_limit_report"`
	FileLimit            CrewFileLimit        `json:"file_limit"`
	VersionHistoryStatus VersionHistoryStatus `json:"version_history_status"`
	CrewAsk              CrewAsk              `json:"crew_ask"`
	CrewPanelAsk         CrewPanelAsk         `json:"crew_panel_ask"`
	CrewAccessLine       CrewAccessLine       `json:"crew_access_line"`
	CrewPanelAccess      CrewPanelAccess      `json:"crew_panel_access"`
	CrewPanelRow         CrewPanelRow         `json:"crew_panel_row"`
	CrewPanelSection     CrewPanelSection     `json:"crew_panel_section"`
	CrewPanel            CrewPanel            `json:"crew_panel"`
}
