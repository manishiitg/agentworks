package apicontract

import "github.com/invopop/jsonschema"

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

// CrewPeopleMoveLevel is one change on a project's People list (#7981): add a person as a Member (works) or take them
// off (none, also leaving); on an online project also make them a co-owner or a member again, add or remove a Team
// (team_add, team_remove with team) and set the files a Member can't change (files with locked_paths).
type CrewPeopleMoveLevel string

const (
	CrewPeopleMoveWorks      CrewPeopleMoveLevel = "works"
	CrewPeopleMoveNone       CrewPeopleMoveLevel = "none"
	CrewPeopleMoveCoOwner    CrewPeopleMoveLevel = "co_owner"
	CrewPeopleMoveMember     CrewPeopleMoveLevel = "member"
	CrewPeopleMoveTeamSelect CrewPeopleMoveLevel = "team_select"
	CrewPeopleMoveTeamAdd    CrewPeopleMoveLevel = "team_add"
	CrewPeopleMoveTeamRemove CrewPeopleMoveLevel = "team_remove"
	CrewPeopleMoveFiles      CrewPeopleMoveLevel = "files"
)

func AllCrewPeopleMoveLevels() []CrewPeopleMoveLevel {
	return []CrewPeopleMoveLevel{
		CrewPeopleMoveWorks,
		CrewPeopleMoveNone,
		CrewPeopleMoveCoOwner,
		CrewPeopleMoveMember,
		CrewPeopleMoveTeamSelect,
		CrewPeopleMoveTeamAdd,
		CrewPeopleMoveTeamRemove,
		CrewPeopleMoveFiles,
	}
}

func (CrewPeopleMoveLevel) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllCrewPeopleMoveLevels()))
	for _, v := range AllCrewPeopleMoveLevels() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "CrewPeopleMoveLevel", Type: "string", Enum: values}
}

// --- Team writer agent ---

// TeamWriterAgent is one of the viewer's own Team agents that can write a digest.
type TeamWriterAgent struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Tab     string `json:"tab,omitempty"`
	Busy    bool   `json:"busy,omitempty"`
	Online  bool   `json:"online,omitempty"`
}

// --- Team Digest & Knowledge ---

type TeamDigestConfig struct {
	Enabled           bool              `json:"enabled"`
	Cadence           TeamDigestCadence `json:"cadence"`
	Time              string            `json:"time"`
	Timezone          string            `json:"timezone"`
	CronExpression    string            `json:"cron_expression"`
	RunnerUserID      string            `json:"runner_user_id,omitempty"`
	RunnerPerson      string            `json:"runner_person,omitempty"`
	RunnerProject     string            `json:"runner_project,omitempty"`
	ScheduleMode      string            `json:"schedule_mode,omitempty"` // "online" | "mac"
	ScheduleJobID     string            `json:"schedule_job_id,omitempty"`
	LastRunAt         string            `json:"last_run_at,omitempty"`
	LastRunDate       string            `json:"last_run_date,omitempty"`
	LastRunStatus     string            `json:"last_run_status,omitempty"`
	LastRunAgents     int               `json:"last_run_agents,omitempty"`
	LastRunTurns      int               `json:"last_run_turns,omitempty"`
	LastRunDurationMs int64             `json:"last_run_duration_ms,omitempty"`
	LastRunError      string            `json:"last_run_error,omitempty"`
	ActiveRunID       string            `json:"active_run_id,omitempty"`
	ActiveInboxID     string            `json:"active_inbox_id,omitempty"`
	ActiveMessageID   string            `json:"active_message_id,omitempty"`
	ActiveWriterName  string            `json:"active_writer_name,omitempty"`
	UpdatedAt         string            `json:"updated_at,omitempty"`
	UpdatedBy         string            `json:"updated_by,omitempty"`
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
	Highlights []TeamDigestHighlightItem `json:"highlights,omitempty"`
	People     []TeamDigestPersonSection `json:"people,omitempty"`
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
	OwnAgents      []TeamWriterAgent          `json:"own_agents,omitempty"`
	LastPrompt     string                     `json:"last_prompt,omitempty"`
	Next           string                     `json:"next,omitempty"`
}

// --- Crew People ---

// TeamConfirm is a confirm box the server writes before a Team change (owner, 8 Dec, approved mockup
// "team-people-simple-mockup"): what happens, what stays, and the button that does it.
type TeamConfirm struct {
	Title   string   `json:"title"`
	Happens []string `json:"happens"`
	Stays   []string `json:"stays"`
	Button  string   `json:"button"`
}

// CrewPeoplePerson is one person on the People list: the owner or a Team member (invited until they accept).
type CrewPeoplePerson struct {
	UserAvatarFields
	UserID  string `json:"user_id"`
	Name    string `json:"name"`
	Email   string `json:"email,omitempty"`
	Note    string `json:"note,omitempty"`
	Invited bool   `json:"invited,omitempty"`
	Owner   bool   `json:"owner,omitempty"`
	You     bool   `json:"you,omitempty"`
	// Role is owner, co_owner (online projects only) or member (#7981).
	Role string `json:"role" jsonschema:"enum=owner,enum=co_owner,enum=member"`
	// ViaTeam is the Team (its team_id in teams: a project's Team or a company Team) a Member is here through when not
	// added directly; the People list shows them inside that Team's row (#8102), not as a row of their own.
	ViaTeam string `json:"via_team,omitempty"`
	// ViaTeams are the names of every Team a Member is here through when not added directly; where company Teams are
	// on, the People list tags the person with them (#8127). Someone added directly has none.
	ViaTeams []string `json:"via_teams,omitempty"`
	// Actions are the row's menu, as the server allows them for this viewer; none when the viewer can't change the row.
	Actions []CrewPeopleAction `json:"actions,omitempty"`
	// LockedPaths are the extra files this Member can't change (online projects; shown to the owner and co-owners).
	LockedPaths []string `json:"locked_paths,omitempty"`
}

// CrewPeopleAction is one item of a People row's menu: the level it sends and its label.
type CrewPeopleAction struct {
	Level  CrewPeopleMoveLevel `json:"level"`
	Label  string              `json:"label"`
	Danger bool                `json:"danger,omitempty"`
}

// CrewPeopleTeam is a Team used by an online project: everyone in it is a Member (#7981).
type CrewPeopleTeam struct {
	TeamID string `json:"team_id"`
	Name   string `json:"name"`
	Owner  string `json:"owner"`
	People int    `json:"people"`
	// Invited are the Team's open invites: not Members of the project until they accept (#7981).
	Invited   int  `json:"invited,omitempty"`
	CanRemove bool `json:"can_remove,omitempty"`
	// Company marks a company Team (Organization › Teams, #8127) rather than a project's own Team.
	Company  bool `json:"company,omitempty"`
	Selected bool `json:"selected,omitempty"`
}

// ProjectTeamSelection is returned on demand, never with each People refresh.
type ProjectTeamSelection struct {
	Name      string                 `json:"name"`
	Mode      string                 `json:"mode"`
	Members   []ProjectTeamCandidate `json:"members"`
	Count     int                    `json:"count"`
	Available bool                   `json:"available"`
}
type ProjectTeamCandidate struct {
	UserID   string `json:"user_id"`
	Name     string `json:"name"`
	Selected bool   `json:"selected,omitempty"`
	Other    string `json:"other,omitempty"`
	Former   bool   `json:"former,omitempty"`
}

type CrewPeopleView struct {
	TeamSelection bool               `json:"team_selection,omitempty"`
	Kind          string             `json:"kind" jsonschema:"enum=server,enum=mac_online,enum=mac_never_online"`
	TeamOn        bool               `json:"team_on"`
	Intro         string             `json:"intro"`
	Blocked       string             `json:"blocked,omitempty"`
	ChangeOnMac   string             `json:"change_on_mac,omitempty"`
	CanAdd        bool               `json:"can_add"`
	Owner         CrewPeoplePerson   `json:"owner"`
	People        []CrewPeoplePerson `json:"people"`
	// Teams used by an online project, and the Teams the viewer may add (online projects only).
	Teams       []CrewPeopleTeam `json:"teams,omitempty"`
	TeamChoices []CrewPeopleTeam `json:"team_choices,omitempty"`
	// CompanyTeams: company Teams are on on the server that hosts this project (#8127). The People list then tags each
	// person with via_teams instead of a row per Team, and the Teams in the project sit in the Add box.
	CompanyTeams bool `json:"company_teams,omitempty"`
	// AlwaysLocked are the files no Member can change, shown beside a Member's own locked files.
	AlwaysLocked []string `json:"always_locked,omitempty"`
}

type CrewPeopleChange struct {
	TeamMode       string              `json:"team_mode,omitempty"`
	SelectedPeople []string            `json:"selected_people,omitempty"`
	ReviewKey      string              `json:"review_key,omitempty"`
	Person         string              `json:"person"`
	Level          CrewPeopleMoveLevel `json:"level"`
	Confirm        bool                `json:"confirm,omitempty"`
	// Team is the Team for team_add and team_remove; LockedPaths the complete list for files.
	Team        string   `json:"team,omitempty"`
	LockedPaths []string `json:"locked_paths,omitempty"`
}

type CrewPeopleReply struct {
	Selection     *ProjectTeamSelection `json:"selection,omitempty"`
	ReviewKey     string                `json:"review_key,omitempty"`
	ConfirmNeeded bool                  `json:"confirm_needed,omitempty"`
	Preview       *TeamConfirm          `json:"preview,omitempty"`
	Changed       *bool                 `json:"changed,omitempty"`
	Note          string                `json:"note,omitempty"`
	View          *CrewPeopleView       `json:"view,omitempty"`
	Next          string                `json:"next,omitempty"`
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
	NewTeam bool               `json:"new_team"`
	People  []TeamWizardPerson `json:"people"`
	// PeopleBlocked says why nobody can be invited yet (a Mac project never put online); empty when people can be.
	PeopleBlocked string            `json:"people_blocked,omitempty"`
	Folders       TeamWizardFolders `json:"folders"`
	Agents        []TeamWizardAgent `json:"agents"`
}

// TeamWizardChoice is the wizard's one save: the people invited to the Team (user IDs), its folder and the agents shared.
type TeamWizardChoice struct {
	People []string `json:"people"`
	Folder string   `json:"folder"`
	Agents []string `json:"agents"`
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
	AgentID       string `json:"agent_id,omitempty"`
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

type TeamSearchCoverage struct {
	SourcesChecked []string `json:"sources_checked"`
	Partial        bool     `json:"partial"`
	OfflineAgents  int      `json:"offline_agents,omitempty"`
	FreshnessNote  string   `json:"freshness_note,omitempty"`
}

type TeamSearchReply struct {
	ProjectID        string                `json:"project_id"`
	TeamName         string                `json:"team_name"`
	GeneratedAt      string                `json:"generated_at"`
	CheckedAt        string                `json:"checked_at,omitempty"`
	EvidenceMode     string                `json:"evidence_mode,omitempty" jsonschema:"enum=saved"`
	LatestEvidenceAt string                `json:"latest_evidence_at,omitempty"`
	WindowStart      string                `json:"window_start,omitempty"`
	WindowEnd        string                `json:"window_end,omitempty"`
	WindowTZ         string                `json:"window_tz,omitempty"`
	Mode             string                `json:"mode" jsonschema:"enum=browse,enum=search"`
	Person           string                `json:"person,omitempty"`
	Query            string                `json:"query,omitempty"`
	Since            string                `json:"since"`
	Until            string                `json:"until,omitempty"`
	MatchedPeople    []string              `json:"matched_people,omitempty"`
	Live             []TeamSearchLiveAgent `json:"live,omitempty"`
	Digests          []TeamSearchDocHit    `json:"digests,omitempty"`
	Chats            []TeamSearchChatHit   `json:"chats,omitempty"`
	Visibility       TeamSearchVisibility  `json:"visibility"`
	Coverage         *TeamSearchCoverage   `json:"coverage,omitempty"`
	PrivacyNotice    string                `json:"privacy_notice,omitempty"`
	Truncated        bool                  `json:"truncated,omitempty"`
	TotalMatches     int                   `json:"total_matches,omitempty"`
	Note             string                `json:"note,omitempty"`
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
	ProjectID        string              `json:"project_id"`
	GeneratedAt      string              `json:"generated_at"`
	CheckedAt        string              `json:"checked_at,omitempty"`
	EvidenceMode     string              `json:"evidence_mode,omitempty" jsonschema:"enum=saved"`
	LatestEvidenceAt string              `json:"latest_evidence_at,omitempty"`
	WindowStart      string              `json:"window_start,omitempty"`
	WindowEnd        string              `json:"window_end,omitempty"`
	WindowTZ         string              `json:"window_tz,omitempty"`
	Mode             string              `json:"mode" jsonschema:"enum=browse,enum=search"`
	Person           string              `json:"person,omitempty"`
	Query            string              `json:"query,omitempty"`
	Since            string              `json:"since"`
	Until            string              `json:"until,omitempty"`
	TeamsChecked     int                 `json:"teams_checked"`
	ActiveTeams      []TeamSearchAllTeam `json:"active_teams,omitempty"`
	QuietTeams       []string            `json:"quiet_teams,omitempty"`
	Coverage         *TeamSearchCoverage `json:"coverage,omitempty"`
	PrivacyNotice    string              `json:"privacy_notice,omitempty"`
	Truncated        bool                `json:"truncated,omitempty"`
	TotalMatches     int                 `json:"total_matches,omitempty"`
	Note             string              `json:"note,omitempty"`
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
	CronExpression  string `json:"cron_expression,omitempty"`
	Timezone        string `json:"timezone,omitempty"`
	// CanEdit: the viewer may pause it and change when it runs and what it does (#6979). Message is what it does,
	// only for whoever may change it and only when it is one message.
	CanEdit bool   `json:"can_edit"`
	Message string `json:"message,omitempty"`
	// TeamSummary marks this Team's own Daily digest schedule, managed through the digest settings.
	TeamSummary bool `json:"team_summary,omitempty"`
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
	TeamDigestCadence          TeamDigestCadence          `json:"team_digest_cadence"`
	CrewPeopleMoveLevel        CrewPeopleMoveLevel        `json:"crew_people_move_level"`
	TeamWriterAgent            TeamWriterAgent            `json:"team_writer_agent"`
	TeamDigestConfig           TeamDigestConfig           `json:"team_digest_config"`
	TeamDigestPlacement        TeamDigestPlacement        `json:"team_digest_placement"`
	TeamDigestCounts           TeamDigestCounts           `json:"team_digest_counts"`
	TeamDigestEntry            TeamDigestEntry            `json:"team_digest_entry"`
	TeamDigestInstructionsFile TeamDigestInstructionsFile `json:"team_digest_instructions_file"`
	TeamDigestView             TeamDigestView             `json:"team_digest_view"`
	CrewPeoplePerson           CrewPeoplePerson           `json:"crew_people_person"`
	CrewPeopleView             CrewPeopleView             `json:"crew_people_view"`
	TeamConfirm                TeamConfirm                `json:"team_confirm"`
	CrewPeopleChange           CrewPeopleChange           `json:"crew_people_change"`
	CrewPeopleReply            CrewPeopleReply            `json:"crew_people_reply"`
	TeamFolderListing          TeamFolderListing          `json:"team_folder_listing"`
	TeamWizardPerson           TeamWizardPerson           `json:"team_wizard_person"`
	TeamWizardAgent            TeamWizardAgent            `json:"team_wizard_agent"`
	TeamWizardFolders          TeamWizardFolders          `json:"team_wizard_folders"`
	TeamWizardView             TeamWizardView             `json:"team_wizard_view"`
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
