package apicontract

import "github.com/invopop/jsonschema"

// TeamCatchUpPeriod is the time window for a Team Catch me up run.
type TeamCatchUpPeriod string

const (
	TeamCatchUpPeriodSinceLast TeamCatchUpPeriod = "since_last"
	TeamCatchUpPeriodDay       TeamCatchUpPeriod = "day"
	TeamCatchUpPeriodWeek      TeamCatchUpPeriod = "week"
)

func AllTeamCatchUpPeriods() []TeamCatchUpPeriod {
	return []TeamCatchUpPeriod{
		TeamCatchUpPeriodSinceLast,
		TeamCatchUpPeriodDay,
		TeamCatchUpPeriodWeek,
	}
}

func (TeamCatchUpPeriod) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllTeamCatchUpPeriods()))
	for _, v := range AllTeamCatchUpPeriods() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "TeamCatchUpPeriod", Type: "string", Enum: values}
}

// TeamDigestCadence is the schedule cadence for the Daily team digest.
type TeamDigestCadence string

const (
	TeamDigestCadenceDaily    TeamDigestCadence = "daily"
	TeamDigestCadenceWeekdays TeamDigestCadence = "weekdays"
	TeamDigestCadenceWeekly   TeamDigestCadence = "weekly"
)

func AllTeamDigestCadences() []TeamDigestCadence {
	return []TeamDigestCadence{
		TeamDigestCadenceDaily,
		TeamDigestCadenceWeekdays,
		TeamDigestCadenceWeekly,
	}
}

func (TeamDigestCadence) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllTeamDigestCadences()))
	for _, v := range AllTeamDigestCadences() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "TeamDigestCadence", Type: "string", Enum: values}
}

// CrewPeopleLevelKey is one of the two member access levels on a Crew's People list.
type CrewPeopleLevelKey string

const (
	CrewPeopleLevelWorks      CrewPeopleLevelKey = "works"
	CrewPeopleLevelDashboards CrewPeopleLevelKey = "dashboards"
)

func AllCrewPeopleLevelKeys() []CrewPeopleLevelKey {
	return []CrewPeopleLevelKey{
		CrewPeopleLevelWorks,
		CrewPeopleLevelDashboards,
	}
}

func (CrewPeopleLevelKey) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllCrewPeopleLevelKeys()))
	for _, v := range AllCrewPeopleLevelKeys() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "CrewPeopleLevelKey", Type: "string", Enum: values}
}

// CrewPeopleMoveLevel is a target level when adding, moving, or removing a person on a Crew.
type CrewPeopleMoveLevel string

const (
	CrewPeopleMoveWorks      CrewPeopleMoveLevel = "works"
	CrewPeopleMoveDashboards CrewPeopleMoveLevel = "dashboards"
	CrewPeopleMoveNone       CrewPeopleMoveLevel = "none"
)

func AllCrewPeopleMoveLevels() []CrewPeopleMoveLevel {
	return []CrewPeopleMoveLevel{
		CrewPeopleMoveWorks,
		CrewPeopleMoveDashboards,
		CrewPeopleMoveNone,
	}
}

func (CrewPeopleMoveLevel) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllCrewPeopleMoveLevels()))
	for _, v := range AllCrewPeopleMoveLevels() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "CrewPeopleMoveLevel", Type: "string", Enum: values}
}

// --- Team Catch-up & Ask Team ---

type TeamCatchUpOwnAgent struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Tab     string `json:"tab,omitempty"`
	Busy    bool   `json:"busy,omitempty"`
	Online  bool   `json:"online,omitempty"`
}

type TeamCatchUpReadAgent struct {
	AgentID     string `json:"agent_id"`
	AgentName   string `json:"agent_name"`
	OwnerID     string `json:"owner_id"`
	OwnerName   string `json:"owner_name"`
	You         bool   `json:"you,omitempty"`
	Mode        string `json:"mode"`             // "whole_chat" | "private_status" | "skipped"
	Source      string `json:"source,omitempty"` // "live" | "server_copy" | "status_only"
	Online      bool   `json:"online,omitempty"`
	TurnsRead   int    `json:"turns_read,omitempty"`
	TurnsTotal  int    `json:"turns_total,omitempty"`
	Capped      bool   `json:"capped,omitempty"`
	HasGuidance bool   `json:"has_guidance,omitempty"`
	SkipReason  string `json:"skip_reason,omitempty"`
	Branch      string `json:"branch,omitempty"`
	PRNumber    int    `json:"pr_number,omitempty"`
	PRState     string `json:"pr_state,omitempty"`
	PRURL       string `json:"pr_url,omitempty"`
	CIState     string `json:"ci_state,omitempty"`
	IssueRef    string `json:"issue_ref,omitempty"`
	IssueURL    string `json:"issue_url,omitempty"`
	Activity    string `json:"activity,omitempty"`
	WatchKey    string `json:"watch_key,omitempty"`
}

type TeamCatchUpRun struct {
	ID               string                 `json:"id"`
	Status           string                 `json:"status"` // "reading" | "writing" | "done" | "nothing_new" | "refused" | "failed" | "cancelled"
	Period           TeamCatchUpPeriod      `json:"period"`
	WindowLabel      string                 `json:"window_label"`
	SinceAt          string                 `json:"since_at,omitempty"`
	UntilAt          string                 `json:"until_at,omitempty"`
	Users            []string               `json:"users,omitempty"`
	ScopeLabel       string                 `json:"scope_label"`
	StartedAt        string                 `json:"started_at"`
	CompletedAt      string                 `json:"completed_at,omitempty"`
	DurationMs       int64                  `json:"duration_ms,omitempty"`
	WriterID         string                 `json:"writer_id,omitempty"`
	WriterName       string                 `json:"writer_name,omitempty"`
	WriterAddress    string                 `json:"writer_address,omitempty"`
	WriterTab        string                 `json:"writer_tab,omitempty"`
	WriterReason     string                 `json:"writer_reason,omitempty"` // "explicit" | "last_chosen" | "idle" | "busy_fallback" | "offline_fallback"
	WriterBusy       bool                   `json:"writer_busy,omitempty"`
	WriterOnline     bool                   `json:"writer_online,omitempty"`
	InboxID          string                 `json:"inbox_id,omitempty"`
	MessageID        string                 `json:"message_id,omitempty"`
	ReadAgents       []TeamCatchUpReadAgent `json:"read_agents,omitempty"`
	TotalAgentsRead  int                    `json:"total_agents_read"`
	TotalTurnsRead   int                    `json:"total_turns_read"`
	DigestsRead      int                    `json:"digests_read,omitempty"`
	DigestDates      []string               `json:"digest_dates,omitempty"`
	TurnsSinceDigest string                 `json:"turns_since_digest,omitempty"`
	QuietPeople      []string               `json:"quiet_people,omitempty"`
	Summary          string                 `json:"summary,omitempty"`
	Error            string                 `json:"error,omitempty"`
	RefusalReason    string                 `json:"refusal_reason,omitempty"`
	Prompt           string                 `json:"prompt,omitempty"`
	MarkMoved        bool                   `json:"mark_moved,omitempty"`
}

type TeamCatchUpRosterPerson struct {
	UserID string `json:"user_id"`
	Name   string `json:"name"`
	You    bool   `json:"you,omitempty"`
	Online bool   `json:"online,omitempty"`
}

type TeamCatchUpView struct {
	ProjectID        string                    `json:"project_id"`
	TeamName         string                    `json:"team_name"`
	GeneratedAt      string                    `json:"generated_at"`
	LastCatchUpAt    string                    `json:"last_catch_up_at,omitempty"`
	LastCatchUpLabel string                    `json:"last_catch_up_label,omitempty"`
	NewAgentsCount   int                       `json:"new_agents_count"`
	PreferredWriter  string                    `json:"preferred_writer,omitempty"`
	Roster           []TeamCatchUpRosterPerson `json:"roster"`
	OwnAgents        []TeamCatchUpOwnAgent     `json:"own_agents,omitempty"`
	Run              *TeamCatchUpRun           `json:"run,omitempty"`
	Ask              *TeamAskTeamRun           `json:"ask,omitempty"`
	Next             string                    `json:"next,omitempty"`
}

type TeamCatchUpPostRequest struct {
	Action  string            `json:"action,omitempty" jsonschema:"enum=start,enum=cancel,enum=mark_seen,enum=set_writer,enum=chat_catch_up"`
	Period  TeamCatchUpPeriod `json:"period,omitempty"`
	Users   []string          `json:"users,omitempty"`
	Writer  string            `json:"writer,omitempty"`
	Refresh bool              `json:"refresh,omitempty"`
}

type TeamAskTeamRun struct {
	ID                 string   `json:"id"`
	Status             string   `json:"status"` // "writing" | "done" | "refused" | "failed" | "cancelled"
	Question           string   `json:"question"`
	StartedAt          string   `json:"started_at"`
	CompletedAt        string   `json:"completed_at,omitempty"`
	DurationMs         int64    `json:"duration_ms,omitempty"`
	WriterID           string   `json:"writer_id,omitempty"`
	WriterName         string   `json:"writer_name,omitempty"`
	WriterAddress      string   `json:"writer_address,omitempty"`
	WriterTab          string   `json:"writer_tab,omitempty"`
	WriterReason       string   `json:"writer_reason,omitempty"`
	WriterBusy         bool     `json:"writer_busy,omitempty"`
	WriterOnline       bool     `json:"writer_online,omitempty"`
	InboxID            string   `json:"inbox_id,omitempty"`
	MessageID          string   `json:"message_id,omitempty"`
	DigestsIncluded    int      `json:"digests_included"`
	DigestDates        []string `json:"digest_dates,omitempty"`
	WholeChatAgents    int      `json:"whole_chat_agents"`
	SummariesOnlyCount int      `json:"summaries_only_count"`
	PrivateCount       int      `json:"private_count"`
	Answer             string   `json:"answer,omitempty"`
	Error              string   `json:"error,omitempty"`
	RefusalReason      string   `json:"refusal_reason,omitempty"`
	Prompt             string   `json:"prompt,omitempty"`
}

type TeamAskTeamView struct {
	ProjectID       string                `json:"project_id"`
	TeamName        string                `json:"team_name"`
	GeneratedAt     string                `json:"generated_at"`
	PreferredWriter string                `json:"preferred_writer,omitempty"`
	OwnAgents       []TeamCatchUpOwnAgent `json:"own_agents,omitempty"`
	Ask             *TeamAskTeamRun       `json:"ask,omitempty"`
	Next            string                `json:"next,omitempty"`
}

type TeamAskTeamPostRequest struct {
	Action   string `json:"action,omitempty" jsonschema:"enum=ask,enum=cancel"`
	Question string `json:"question,omitempty"`
	Writer   string `json:"writer,omitempty"`
	Compact  bool   `json:"compact,omitempty"`
}

// --- Team Digest & Knowledge ---

type TeamDigestConfig struct {
	Enabled            bool              `json:"enabled"`
	Cadence            TeamDigestCadence `json:"cadence"`
	Time               string            `json:"time"`
	Timezone           string            `json:"timezone"`
	CronExpression     string            `json:"cron_expression"`
	RunnerUserID       string            `json:"runner_user_id,omitempty"`
	RunnerPerson       string            `json:"runner_person,omitempty"`
	RunnerProject      string            `json:"runner_project,omitempty"`
	ScheduleMode       string            `json:"schedule_mode,omitempty"` // "online" | "mac"
	ScheduleJobID      string            `json:"schedule_job_id,omitempty"`
	LastRunAt          string            `json:"last_run_at,omitempty"`
	LastRunDate        string            `json:"last_run_date,omitempty"`
	LastRunStatus      string            `json:"last_run_status,omitempty"`
	LastRunAgents      int               `json:"last_run_agents,omitempty"`
	LastRunTurns       int               `json:"last_run_turns,omitempty"`
	LastRunDurationMs  int64             `json:"last_run_duration_ms,omitempty"`
	LastRunError       string            `json:"last_run_error,omitempty"`
	ActiveRunID        string            `json:"active_run_id,omitempty"`
	ActiveInboxID      string            `json:"active_inbox_id,omitempty"`
	ActiveMessageID    string            `json:"active_message_id,omitempty"`
	ActiveWriterName   string            `json:"active_writer_name,omitempty"`
	UpdatedAt          string            `json:"updated_at,omitempty"`
	UpdatedBy          string            `json:"updated_by,omitempty"`
}

type TeamDigestPlacement struct {
	Where             string `json:"where"` // "online_project" | "owner_mac"
	HasOnlineProject  bool   `json:"has_online_project,omitempty"`
	OnlineProjectID   string `json:"online_project_id,omitempty"`
	OnlineProjectName string `json:"online_project_name,omitempty"`
	WhereLine         string `json:"where_line"`
	PaidBy            string `json:"paid_by"`
	NoOnlineNote      string `json:"no_online_note,omitempty"`
	RunnerAddress     string `json:"runner_address,omitempty"`
	RunnerName        string `json:"runner_name,omitempty"`
	RunnerPerson      string `json:"runner_person,omitempty"`
	RunnerUserID      string `json:"runner_user_id,omitempty"`
}

type TeamDigestCounts struct {
	WholeChat     int `json:"whole_chat"`
	SummariesOnly int `json:"summaries_only"`
	Private       int `json:"private"`
}

type TeamDigestEntry struct {
	Date       string `json:"date"`
	Path       string `json:"path"`
	ModifiedAt string `json:"modified_at,omitempty"`
	Bytes      int    `json:"bytes,omitempty"`
}

type TeamDigestInstructionsFile struct {
	Path      string `json:"path"`
	Exists    bool   `json:"exists"`
	Bytes     int    `json:"bytes"`
	MaxBytes  int    `json:"max_bytes"`
	Truncated bool   `json:"truncated,omitempty"`
	Hash      string `json:"hash,omitempty"`
	Content   string `json:"content,omitempty"`
}

type TeamDigestLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type TeamDigestAttentionItem struct {
	Badge string           `json:"badge,omitempty"`
	Text  string           `json:"text"`
	Agent string           `json:"agent,omitempty"`
	Links []TeamDigestLink `json:"links,omitempty"`
}

type TeamDigestHighlightItem struct {
	Title  string           `json:"title"`
	Detail string           `json:"detail,omitempty"`
	Agent  string           `json:"agent,omitempty"`
	Links  []TeamDigestLink `json:"links,omitempty"`
}

type TeamDigestPersonItem struct {
	Status string           `json:"status,omitempty" jsonschema:"enum=done,enum=in_progress,enum=blocked,enum=note"`
	Text   string           `json:"text"`
	Agent  string           `json:"agent,omitempty"`
	Links  []TeamDigestLink `json:"links,omitempty"`
}

type TeamDigestPersonSection struct {
	Name  string                 `json:"name"`
	Items []TeamDigestPersonItem `json:"items"`
}

type TeamDigestBriefing struct {
	NeedsAttention []TeamDigestAttentionItem `json:"needs_attention,omitempty"`
	Highlights     []TeamDigestHighlightItem `json:"highlights,omitempty"`
	People         []TeamDigestPersonSection `json:"people,omitempty"`
}

type TeamDigestView struct {
	ProjectID      string                     `json:"project_id"`
	TeamName       string                     `json:"team_name"`
	GeneratedAt    string                     `json:"generated_at"`
	Config         TeamDigestConfig           `json:"config"`
	Placement      TeamDigestPlacement        `json:"placement"`
	Counts         TeamDigestCounts           `json:"counts"`
	SelectedDate   string                     `json:"selected_date,omitempty"`
	DigestPath     string                     `json:"digest_path,omitempty"`
	DigestContent  string                     `json:"digest_content,omitempty"`
	DigestBriefing *TeamDigestBriefing        `json:"digest_briefing,omitempty"`
	AvailableDates []TeamDigestEntry          `json:"available_dates"`
	Instructions   TeamDigestInstructionsFile `json:"instructions"`
	OwnAgents      []TeamCatchUpOwnAgent      `json:"own_agents,omitempty"`
	LastPrompt     string                     `json:"last_prompt,omitempty"`
	Next           string                     `json:"next,omitempty"`
}

// --- Crew People ---

type CrewPeopleLevel struct {
	Key       CrewPeopleLevelKey `json:"key"`
	Label     string             `json:"label"`
	Line      string             `json:"line"`
	Available bool               `json:"available"`
	Why       string             `json:"why,omitempty"`
}

type CrewPeoplePerson struct {
	UserAvatarFields
	UserID     string                `json:"user_id"`
	Name       string                `json:"name"`
	Email      string                `json:"email,omitempty"`
	Level      string                `json:"level" jsonschema:"enum=works,enum=dashboards,enum=owner"`
	LevelLabel string                `json:"level_label"`
	Note       string                `json:"note,omitempty"`
	Invited    bool                  `json:"invited,omitempty"`
	Owner      bool                  `json:"owner,omitempty"`
	You        bool                  `json:"you,omitempty"`
	Moves      []CrewPeopleMoveLevel `json:"moves,omitempty"`
}

type CrewPeopleView struct {
	Kind            string             `json:"kind" jsonschema:"enum=server,enum=mac_online,enum=mac_never_online"`
	TeamOn          bool               `json:"team_on"`
	Intro           string             `json:"intro"`
	Blocked         string             `json:"blocked,omitempty"`
	AddEveryone     string             `json:"add_everyone,omitempty"`
	ChangeOnMac     string             `json:"change_on_mac,omitempty"`
	CanAdd          bool               `json:"can_add"`
	CanShare        bool               `json:"can_share"`
	Owner           CrewPeoplePerson   `json:"owner"`
	People          []CrewPeoplePerson `json:"people"`
	DashboardPeople []CrewPeoplePerson `json:"dashboard_people"`
	MoreDashboards  string             `json:"more_dashboards,omitempty"`
	Levels          []CrewPeopleLevel  `json:"levels"`
}

type CrewPeoplePreview struct {
	Person  string   `json:"person"`
	From    string   `json:"from"`
	To      string   `json:"to"`
	Summary string   `json:"summary"`
	Gains   []string `json:"gains"`
	Loses   []string `json:"loses"`
	Notes   []string `json:"notes"`
}

type CrewPeopleChange struct {
	Person          string              `json:"person"`
	Level           CrewPeopleMoveLevel `json:"level"`
	Confirm         bool                `json:"confirm,omitempty"`
	CreateDashboard bool                `json:"create_dashboard,omitempty"`
}

type CrewPeopleReply struct {
	ConfirmNeeded bool               `json:"confirm_needed,omitempty"`
	Preview       *CrewPeoplePreview `json:"preview,omitempty"`
	Changed       *bool              `json:"changed,omitempty"`
	Note          string             `json:"note,omitempty"`
	View          *CrewPeopleView    `json:"view,omitempty"`
	Next          string             `json:"next,omitempty"`
}

// --- Team Folders, Wizard, Way, & Kit ---

type TeamFolderListing struct {
	Folders []string `json:"folders"`
	Path    string   `json:"path"`
	Files   int64    `json:"files"`
	Bytes   int64    `json:"bytes"`
	Offline string   `json:"offline,omitempty"`
}

type TeamWizardPerson struct {
	UserID string `json:"user_id"`
	Name   string `json:"name"`
	Email  string `json:"email,omitempty"`
}

type TeamWizardAgent struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	IsDefault bool   `json:"is_default,omitempty"`
	InTeam    bool   `json:"in_team"`
}

type TeamWizardFolders struct {
	Default string   `json:"default"`
	Folders []string `json:"folders"`
	Offline string   `json:"offline,omitempty"`
}

type TeamWizardView struct {
	NewTeam      bool               `json:"new_team"`
	People       []TeamWizardPerson `json:"people"`
	Levels       []CrewPeopleLevel  `json:"levels"`
	DefaultLevel CrewPeopleLevelKey `json:"default_level"`
	Folders      TeamWizardFolders  `json:"folders"`
	Agents       []TeamWizardAgent  `json:"agents"`
}

type TeamWizardChoicePerson struct {
	UserID string             `json:"user_id"`
	Level  CrewPeopleLevelKey `json:"level"`
}

type TeamWizardChoice struct {
	People          []TeamWizardChoicePerson `json:"people"`
	Folder          string                   `json:"folder"`
	Agents          []string                 `json:"agents"`
	CreateDashboard bool                     `json:"create_dashboard,omitempty"`
}

type TeamWayItem struct {
	Kind      string `json:"kind" jsonschema:"enum=app,enum=secret,enum=needs_sign_in"`
	ID        string `json:"id,omitempty"`
	Name      string `json:"name"`
	Login     string `json:"login,omitempty" jsonschema:"enum=shared,enum=sign_in"`
	Note      string `json:"note,omitempty"`
	AddedBy   string `json:"added_by,omitempty"`
	Connected *bool  `json:"connected,omitempty"`
}

type TeamWayView struct {
	Items  []TeamWayItem `json:"items"`
	OnTeam []string      `json:"on_team"`
	Rules  bool          `json:"rules"`
	Skills []string      `json:"skills"`
	Notice string        `json:"notice,omitempty"`
}

type TeamKitPerson struct {
	ID   string `json:"person_id"`
	Name string `json:"name"`
	You  bool   `json:"you,omitempty"`
}

type TeamKitHas struct {
	Person string `json:"person_id"`
	State  string `json:"state" jsonschema:"enum=have,enum=missing,enum=unknown,enum=skipped"`
	Done   int    `json:"done,omitempty"`
	Total  int    `json:"total,omitempty"`
}

type TeamKitItem struct {
	Section  string       `json:"section" jsonschema:"enum=instructions,enum=skills,enum=tools,enum=steps"`
	Kind     string       `json:"kind"`
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Line     string       `json:"line,omitempty"`
	By       string       `json:"by,omitempty"`
	ByVerb   string       `json:"by_verb,omitempty"`
	At       string       `json:"at,omitempty"`
	Everyone bool         `json:"everyone,omitempty"`
	People   []TeamKitHas `json:"people,omitempty"`
	Mine     string       `json:"mine,omitempty" jsonschema:"enum=auto,enum=have,enum=missing,enum=unknown,enum=skipped"`
	SetupIDs []string     `json:"setup_ids,omitempty"`
}

type TeamKitView struct {
	People   []TeamKitPerson `json:"people"`
	Items    []TeamKitItem   `json:"items"`
	Have     int             `json:"have"`
	Total    int             `json:"total"`
	Missing  int             `json:"missing"`
	ApplyAsk string          `json:"apply_ask,omitempty"`
}

// --- Team Search (GET /api/crew-teams/{project}/search and project=all) ---

type TeamSearchLiveAgent struct {
	Person       string `json:"person"`
	AgentName    string `json:"agent_name"`
	Address      string `json:"address,omitempty"`
	Activity     string `json:"activity,omitempty"`
	Online       bool   `json:"online"`
	ChatShare    string `json:"chat_share" jsonschema:"enum=own,enum=whole_chat,enum=summaries_only,enum=private"`
	Doing        string `json:"doing,omitempty"`
	Branch       string `json:"branch,omitempty"`
	PRNumber     int    `json:"pr_number,omitempty"`
	PRURL        string `json:"pr_url,omitempty"`
	IssueRef     string `json:"issue_ref,omitempty"`
	LastActiveAt string `json:"last_active_at,omitempty"`
}

type TeamSearchDocHit struct {
	Source  string `json:"source"`
	Date    string `json:"date,omitempty"`
	Section string `json:"section,omitempty"`
	Text    string `json:"text"`
}

type TeamSearchChatHit struct {
	Person        string `json:"person"`
	AgentName     string `json:"agent_name"`
	ChatShare     string `json:"chat_share" jsonschema:"enum=own,enum=whole_chat,enum=summaries_only"`
	Address       string `json:"address,omitempty"`
	Turn          int    `json:"turn,omitempty"`
	At            string `json:"at,omitempty"`
	From          string `json:"from,omitempty"`
	Asked         string `json:"asked,omitempty"`
	Reply         string `json:"reply,omitempty"`
	Snippet       string `json:"snippet,omitempty"`
	Tools         string `json:"tools,omitempty"`
	OwnerGuidance string `json:"owner_guidance,omitempty"`
}

type TeamSearchVisibility struct {
	WholeChatAgents     int      `json:"whole_chat_agents"`
	SummariesOnlyAgents int      `json:"summaries_only_agents"`
	PrivateAgents       int      `json:"private_agents"`
	PrivateAgentNames   []string `json:"private_agent_names,omitempty"`
	UnsyncedAgents      int      `json:"unsynced_agents,omitempty"`
	WarmingAgents       int      `json:"warming_agents,omitempty"`
}

type TeamSearchReply struct {
	ProjectID     string                `json:"project_id"`
	TeamName      string                `json:"team_name"`
	GeneratedAt   string                `json:"generated_at"`
	Mode          string                `json:"mode" jsonschema:"enum=browse,enum=search"`
	Person        string                `json:"person,omitempty"`
	Query         string                `json:"query,omitempty"`
	Since         string                `json:"since"`
	Until         string                `json:"until,omitempty"`
	MatchedPeople []string              `json:"matched_people,omitempty"`
	Live          []TeamSearchLiveAgent `json:"live,omitempty"`
	Digests       []TeamSearchDocHit    `json:"digests,omitempty"`
	Chats         []TeamSearchChatHit   `json:"chats,omitempty"`
	Visibility    TeamSearchVisibility  `json:"visibility"`
	PrivacyNotice string                `json:"privacy_notice,omitempty"`
	Truncated     bool                  `json:"truncated,omitempty"`
	TotalMatches  int                   `json:"total_matches,omitempty"`
	Note          string                `json:"note,omitempty"`
}

type TeamSearchAllTeam struct {
	ProjectID    string                `json:"project_id"`
	TeamName     string                `json:"team_name"`
	Live         []TeamSearchLiveAgent `json:"live,omitempty"`
	Digests      []TeamSearchDocHit    `json:"digests,omitempty"`
	Chats        []TeamSearchChatHit   `json:"chats,omitempty"`
	Visibility   TeamSearchVisibility  `json:"visibility"`
	Truncated    bool                  `json:"truncated,omitempty"`
	TotalMatches int                   `json:"total_matches,omitempty"`
	Note         string                `json:"note,omitempty"`
}

type TeamSearchAllReply struct {
	ProjectID     string              `json:"project_id"`
	GeneratedAt   string              `json:"generated_at"`
	Mode          string              `json:"mode" jsonschema:"enum=browse,enum=search"`
	Person        string              `json:"person,omitempty"`
	Query         string              `json:"query,omitempty"`
	Since         string              `json:"since"`
	Until         string              `json:"until,omitempty"`
	TeamsChecked  int                 `json:"teams_checked"`
	ActiveTeams   []TeamSearchAllTeam `json:"active_teams,omitempty"`
	QuietTeams    []string            `json:"quiet_teams,omitempty"`
	PrivacyNotice string              `json:"privacy_notice,omitempty"`
	Truncated     bool                `json:"truncated,omitempty"`
	TotalMatches  int                 `json:"total_matches,omitempty"`
	Note          string              `json:"note,omitempty"`
}

// TeamOnlineSchedule is one schedule belonging to an online project linked to a Team (#6041).
type TeamOnlineSchedule struct {
	ID              string `json:"id"`
	JobID           string `json:"job_id"`
	Name            string `json:"name"`
	Description     string `json:"description,omitempty"`
	OnlineProjectID string `json:"online_project_id"`
	OnlineProject   string `json:"online_project"`
	Cadence         string `json:"cadence"`
	Enabled         bool   `json:"enabled"`
	Running         bool   `json:"running"`
	RunSessionID    string `json:"run_session_id,omitempty"`
	LastStatus      string `json:"last_status,omitempty" jsonschema:"enum=running,enum=ok,enum=failed,enum=paused,enum=stopped"`
	LastRunAt       string `json:"last_run_at,omitempty"`
	NextRunAt       string `json:"next_run_at,omitempty"`
	CanRun          bool   `json:"can_run"`
	RefusalReason   string `json:"refusal_reason,omitempty"`
}

// TeamOnlineSchedulesView is GET /api/crew-teams/{project}/online-schedules (#6041).
type TeamOnlineSchedulesView struct {
	ProjectID       string               `json:"project_id"`
	SchedulerPaused bool                 `json:"scheduler_paused"`
	PausedReason    string               `json:"paused_reason,omitempty"`
	Schedules       []TeamOnlineSchedule `json:"schedules"`
}

// TeamOnlineScheduleRunReply is POST /api/crew-teams/{project}/online-schedules/{onlineProject}/{scheduleId}/run (#6041).
type TeamOnlineScheduleRunReply struct {
	OK              bool   `json:"ok"`
	OnlineProjectID string `json:"online_project_id"`
	ScheduleID      string `json:"schedule_id"`
	JobID           string `json:"job_id,omitempty"`
	SessionID       string `json:"session_id,omitempty"`
	AlreadyRunning  bool   `json:"already_running,omitempty"`
	Message         string `json:"message,omitempty"`
}

// TeamSubdomainsSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/team-subdomains.schema.json -> frontend/src/generated/team-subdomains.ts.
type TeamSubdomainsSchema struct {
	TeamCatchUpPeriod          TeamCatchUpPeriod          `json:"team_catch_up_period"`
	TeamDigestCadence          TeamDigestCadence          `json:"team_digest_cadence"`
	CrewPeopleLevelKey         CrewPeopleLevelKey         `json:"crew_people_level_key"`
	CrewPeopleMoveLevel        CrewPeopleMoveLevel        `json:"crew_people_move_level"`
	TeamCatchUpOwnAgent        TeamCatchUpOwnAgent        `json:"team_catch_up_own_agent"`
	TeamCatchUpReadAgent       TeamCatchUpReadAgent       `json:"team_catch_up_read_agent"`
	TeamCatchUpRun             TeamCatchUpRun             `json:"team_catch_up_run"`
	TeamCatchUpRosterPerson    TeamCatchUpRosterPerson    `json:"team_catch_up_roster_person"`
	TeamCatchUpView            TeamCatchUpView            `json:"team_catch_up_view"`
	TeamCatchUpPostRequest     TeamCatchUpPostRequest     `json:"team_catch_up_post_request"`
	TeamAskTeamRun             TeamAskTeamRun             `json:"team_ask_team_run"`
	TeamAskTeamView            TeamAskTeamView            `json:"team_ask_team_view"`
	TeamAskTeamPostRequest     TeamAskTeamPostRequest     `json:"team_ask_team_post_request"`
	TeamDigestConfig           TeamDigestConfig           `json:"team_digest_config"`
	TeamDigestPlacement        TeamDigestPlacement        `json:"team_digest_placement"`
	TeamDigestCounts           TeamDigestCounts           `json:"team_digest_counts"`
	TeamDigestEntry            TeamDigestEntry            `json:"team_digest_entry"`
	TeamDigestInstructionsFile TeamDigestInstructionsFile `json:"team_digest_instructions_file"`
	TeamDigestView             TeamDigestView             `json:"team_digest_view"`
	CrewPeopleLevel            CrewPeopleLevel            `json:"crew_people_level"`
	CrewPeoplePerson           CrewPeoplePerson           `json:"crew_people_person"`
	CrewPeopleView             CrewPeopleView             `json:"crew_people_view"`
	CrewPeoplePreview          CrewPeoplePreview          `json:"crew_people_preview"`
	CrewPeopleChange           CrewPeopleChange           `json:"crew_people_change"`
	CrewPeopleReply            CrewPeopleReply            `json:"crew_people_reply"`
	TeamFolderListing          TeamFolderListing          `json:"team_folder_listing"`
	TeamWizardPerson           TeamWizardPerson           `json:"team_wizard_person"`
	TeamWizardAgent            TeamWizardAgent            `json:"team_wizard_agent"`
	TeamWizardFolders          TeamWizardFolders          `json:"team_wizard_folders"`
	TeamWizardView             TeamWizardView             `json:"team_wizard_view"`
	TeamWizardChoicePerson     TeamWizardChoicePerson     `json:"team_wizard_choice_person"`
	TeamWizardChoice           TeamWizardChoice           `json:"team_wizard_choice"`
	TeamWayItem                TeamWayItem                `json:"team_way_item"`
	TeamWayView                TeamWayView                `json:"team_way_view"`
	TeamKitPerson              TeamKitPerson              `json:"team_kit_person"`
	TeamKitHas                 TeamKitHas                 `json:"team_kit_has"`
	TeamKitItem                TeamKitItem                `json:"team_kit_item"`
	TeamKitView                TeamKitView                `json:"team_kit_view"`
	TeamSearchLiveAgent        TeamSearchLiveAgent        `json:"team_search_live_agent"`
	TeamSearchDocHit           TeamSearchDocHit           `json:"team_search_doc_hit"`
	TeamSearchChatHit          TeamSearchChatHit          `json:"team_search_chat_hit"`
	TeamSearchVisibility       TeamSearchVisibility       `json:"team_search_visibility"`
	TeamSearchReply            TeamSearchReply            `json:"team_search_reply"`
	TeamSearchAllTeam          TeamSearchAllTeam          `json:"team_search_all_team"`
	TeamSearchAllReply         TeamSearchAllReply         `json:"team_search_all_reply"`
	TeamOnlineSchedule         TeamOnlineSchedule         `json:"team_online_schedule"`
	TeamOnlineSchedulesView    TeamOnlineSchedulesView    `json:"team_online_schedules_view"`
	TeamOnlineScheduleRunReply TeamOnlineScheduleRunReply `json:"team_online_schedule_run_reply"`
}
