package apicontract

import (
	"time"

	"github.com/invopop/jsonschema"
)

// TeamOverviewPeriod is the rolling time window returned by Team overview endpoints.
type TeamOverviewPeriod string

const (
	TeamOverviewPeriodDay  TeamOverviewPeriod = "day"
	TeamOverviewPeriodWeek TeamOverviewPeriod = "week"
)

// AllTeamOverviewPeriods returns every valid TeamOverviewPeriod in deterministic order.
func AllTeamOverviewPeriods() []TeamOverviewPeriod {
	return []TeamOverviewPeriod{
		TeamOverviewPeriodDay,
		TeamOverviewPeriodWeek,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (TeamOverviewPeriod) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllTeamOverviewPeriods()))
	for _, v := range AllTeamOverviewPeriods() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "TeamOverviewPeriod",
		Type:  "string",
		Enum:  values,
	}
}

// TeamPairScope is who an agent is shared with when it is shared (#8197): chosen people or the whole Team.
type TeamPairScope string

const (
	TeamPairScopeChosen    TeamPairScope = "chosen"
	TeamPairScopeWholeTeam TeamPairScope = "whole_team"
)

// AllTeamPairScopes returns every valid TeamPairScope in deterministic order.
func AllTeamPairScopes() []TeamPairScope {
	return []TeamPairScope{
		TeamPairScopeChosen,
		TeamPairScopeWholeTeam,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (TeamPairScope) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllTeamPairScopes()))
	for _, v := range AllTeamPairScopes() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "TeamPairScope",
		Type:  "string",
		Enum:  values,
	}
}

// TeamAudience is an agent's Pair (#8197): who works in its chat with its person.
type TeamAudience string

const (
	TeamAudienceOnlyMe    TeamAudience = "only_me"
	TeamAudienceChosen    TeamAudience = "chosen"
	TeamAudienceWholeTeam TeamAudience = "whole_team"
)

// AllTeamAudiences returns every valid TeamAudience in deterministic order.
func AllTeamAudiences() []TeamAudience {
	return []TeamAudience{TeamAudienceOnlyMe, TeamAudienceChosen, TeamAudienceWholeTeam}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (TeamAudience) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllTeamAudiences()))
	for _, v := range AllTeamAudiences() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "TeamAudience",
		Type:  "string",
		Enum:  values,
	}
}

// TeamShareTargetKind names who a recipient-first Share change applies to (#9008).
type TeamShareTargetKind string

const (
	TeamShareTargetTeam      TeamShareTargetKind = "team"
	TeamShareTargetPerson    TeamShareTargetKind = "person"
	TeamShareTargetOrg       TeamShareTargetKind = "org"
	TeamShareTargetOrgTeam   TeamShareTargetKind = "org_team"
	TeamShareTargetOrgPerson TeamShareTargetKind = "org_person"
)

// AllTeamShareTargetKinds returns every valid TeamShareTargetKind in deterministic order.
func AllTeamShareTargetKinds() []TeamShareTargetKind {
	return []TeamShareTargetKind{
		TeamShareTargetTeam,
		TeamShareTargetPerson,
		TeamShareTargetOrg,
		TeamShareTargetOrgTeam,
		TeamShareTargetOrgPerson,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (TeamShareTargetKind) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllTeamShareTargetKinds()))
	for _, v := range AllTeamShareTargetKinds() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "TeamShareTargetKind",
		Type:  "string",
		Enum:  values,
	}
}

// TeamShareAccessLevel is one recipient's requested access level in recipient-first Share (#9008).
type TeamShareAccessLevel string

const (
	TeamShareAccessNone        TeamShareAccessLevel = "none"
	TeamShareAccessAsk         TeamShareAccessLevel = "ask"
	TeamShareAccessView        TeamShareAccessLevel = "view"
	TeamShareAccessCollaborate TeamShareAccessLevel = "collaborate"
)

// AllTeamShareAccessLevels returns every valid TeamShareAccessLevel in deterministic order.
func AllTeamShareAccessLevels() []TeamShareAccessLevel {
	return []TeamShareAccessLevel{
		TeamShareAccessNone,
		TeamShareAccessAsk,
		TeamShareAccessView,
		TeamShareAccessCollaborate,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (TeamShareAccessLevel) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllTeamShareAccessLevels()))
	for _, v := range AllTeamShareAccessLevels() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "TeamShareAccessLevel",
		Type:  "string",
		Enum:  values,
	}
}

// TeamShareAccessChange is one recipient-level grant, change, or revoke sent atomically to POST /agent-rule (#9008).
type TeamShareAccessChange struct {
	Target TeamShareTargetKind  `json:"target"`
	ID     string               `json:"id,omitempty"`
	Level  TeamShareAccessLevel `json:"level"`
}

// TeamActivityStatus is the live activity state reported on Team tab people and agents.
type TeamActivityStatus string

const (
	TeamActivityStatusRunning TeamActivityStatus = "running"
	TeamActivityStatusWaiting TeamActivityStatus = "waiting"
)

// AllTeamActivityStatuses returns every valid TeamActivityStatus in deterministic order.
func AllTeamActivityStatuses() []TeamActivityStatus {
	return []TeamActivityStatus{
		TeamActivityStatusRunning,
		TeamActivityStatusWaiting,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (TeamActivityStatus) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllTeamActivityStatuses()))
	for _, v := range AllTeamActivityStatuses() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "TeamActivityStatus",
		Type:  "string",
		Enum:  values,
	}
}

// TeamTabPersonNote is the muted role label after a person's name in the Team tab.
type TeamTabPersonNote string

const (
	TeamTabPersonNoteOwner   TeamTabPersonNote = "owner"
	TeamTabPersonNoteYou     TeamTabPersonNote = "you"
	TeamTabPersonNoteInvited TeamTabPersonNote = "invited"
	TeamTabPersonNoteCoOwner TeamTabPersonNote = "co-owner"
	TeamTabPersonNoteTeam    TeamTabPersonNote = "Team"
)

// AllTeamTabPersonNotes returns every valid TeamTabPersonNote in deterministic order.
func AllTeamTabPersonNotes() []TeamTabPersonNote {
	return []TeamTabPersonNote{
		TeamTabPersonNoteOwner,
		TeamTabPersonNoteYou,
		TeamTabPersonNoteInvited,
		TeamTabPersonNoteCoOwner,
		TeamTabPersonNoteTeam,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (TeamTabPersonNote) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllTeamTabPersonNotes()))
	for _, v := range AllTeamTabPersonNotes() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "TeamTabPersonNote",
		Type:  "string",
		Enum:  values,
	}
}

// TeamTabPresenceTone picks the presence dot color for a teammate.
type TeamTabPresenceTone string

const (
	TeamTabPresenceToneOn     TeamTabPresenceTone = "on"
	TeamTabPresenceToneServer TeamTabPresenceTone = "server"
	TeamTabPresenceToneAway   TeamTabPresenceTone = "away"
)

// AllTeamTabPresenceTones returns every valid TeamTabPresenceTone in deterministic order.
func AllTeamTabPresenceTones() []TeamTabPresenceTone {
	return []TeamTabPresenceTone{
		TeamTabPresenceToneOn,
		TeamTabPresenceToneServer,
		TeamTabPresenceToneAway,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (TeamTabPresenceTone) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllTeamTabPresenceTones()))
	for _, v := range AllTeamTabPresenceTones() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "TeamTabPresenceTone",
		Type:  "string",
		Enum:  values,
	}
}

// TeamTabPlaceTone picks the color of an agent's placement chip in the Team tab.
type TeamTabPlaceTone string

const (
	TeamTabPlaceToneOK     TeamTabPlaceTone = "ok"
	TeamTabPlaceToneWait   TeamTabPlaceTone = "wait"
	TeamTabPlaceToneServer TeamTabPlaceTone = "server"
)

// AllTeamTabPlaceTones returns every valid TeamTabPlaceTone in deterministic order.
func AllTeamTabPlaceTones() []TeamTabPlaceTone {
	return []TeamTabPlaceTone{
		TeamTabPlaceToneOK,
		TeamTabPlaceToneWait,
		TeamTabPlaceToneServer,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (TeamTabPlaceTone) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllTeamTabPlaceTones()))
	for _, v := range AllTeamTabPlaceTones() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "TeamTabPlaceTone",
		Type:  "string",
		Enum:  values,
	}
}

// TeamSetupReach indicates whether an agent is shared with the Team or private.
type TeamSetupReach string

const (
	TeamSetupReachPrivate TeamSetupReach = ""
	TeamSetupReachTeam    TeamSetupReach = "team"
)

// AllTeamSetupReaches returns every valid TeamSetupReach in deterministic order.
func AllTeamSetupReaches() []TeamSetupReach {
	return []TeamSetupReach{
		TeamSetupReachPrivate,
		TeamSetupReachTeam,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (TeamSetupReach) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllTeamSetupReaches()))
	for _, v := range AllTeamSetupReaches() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "TeamSetupReach",
		Type:  "string",
		Enum:  values,
	}
}

// TeamSyncDirection indicates whether a Team folder sync round is uploading or downloading.
type TeamSyncDirection string

const (
	TeamSyncDirectionUpload   TeamSyncDirection = "upload"
	TeamSyncDirectionDownload TeamSyncDirection = "download"
)

// AllTeamSyncDirections returns every valid TeamSyncDirection in deterministic order.
func AllTeamSyncDirections() []TeamSyncDirection {
	return []TeamSyncDirection{
		TeamSyncDirectionUpload,
		TeamSyncDirectionDownload,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (TeamSyncDirection) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllTeamSyncDirections()))
	for _, v := range AllTeamSyncDirections() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "TeamSyncDirection",
		Type:  "string",
		Enum:  values,
	}
}

// UserAvatarFields carries public avatar metadata projected onto people, agents, and bots.
type UserAvatarFields struct {
	AvatarURL   string `json:"avatar_url,omitempty"`
	AvatarIcon  string `json:"avatar_icon,omitempty"`
	AvatarColor string `json:"avatar_color,omitempty"`
}

// TeamAudiencePerson is one chosen Team member shown in an agent's sharing or Pair audience.
type TeamAudiencePerson struct {
	UserID string `json:"user_id"`
	Name   string `json:"name"`
}

// TeamOverlap describes one detected file or branch collision with another admitted agent.
type TeamOverlap struct {
	Kind         string   `json:"kind"`
	Repo         string   `json:"repo"`
	PeerID       string   `json:"peer_id"`
	PeerName     string   `json:"peer_name"`
	PeerOwnerID  string   `json:"peer_owner_id"`
	PeerOwner    string   `json:"peer_owner"`
	PeerMine     bool     `json:"peer_mine,omitempty"`
	PeerTab      string   `json:"peer_tab,omitempty"`
	PeerChatKey  string   `json:"peer_chat_key,omitempty"`
	PeerWatchKey string   `json:"peer_watch_key,omitempty"`
	PeerAddress  string   `json:"peer_address,omitempty"`
	PeerShare    string   `json:"peer_share,omitempty"`
	PeerOnline   bool     `json:"peer_online,omitempty"`
	PeerBranch   string   `json:"peer_branch,omitempty"`
	Files        []string `json:"files,omitempty"`
}

// TeamPairState is the active standalone Pair state projected for the owner and paired teammates.
type TeamPairState struct {
	Active         bool                 `json:"active"`
	Scope          TeamPairScope        `json:"scope"`
	People         []TeamAudiencePerson `json:"people,omitempty"`
	Joined         bool                 `json:"joined,omitempty"`
	StartedAt      string               `json:"started_at,omitempty"`
	LastActivityAt string               `json:"last_activity_at,omitempty"`
	ExpiresAt      string               `json:"expires_at,omitempty"`
}

// TeamForkOffer is a copy of a chat ready for the viewer to open (#8148): the Team monitor pops it up wherever they are.
type TeamForkOffer struct {
	ID         string `json:"id"`
	SenderID   string `json:"sender_id"`
	SenderName string `json:"sender_name,omitempty"`
	AgentName  string `json:"agent_name"`
	SelfFork   bool   `json:"self_fork,omitempty"`
}

// TeamBridgeEvent links a Team activity feed item to an AgentBridge message thread.
type TeamBridgeEvent struct {
	ThreadID string `json:"thread_id"`
	CanOpen  bool   `json:"can_open"`
}

// TeamFeedItem is one projected Team activity event shown in TeamLiveView and TeamPanel.
type TeamFeedItem struct {
	UserAvatarFields
	Private   bool             `json:"private,omitempty"`
	ID        string           `json:"id"`
	Kind      string           `json:"kind"`
	At        time.Time        `json:"at"`
	Person    string           `json:"person"`
	Title     string           `json:"title"`
	Verb      string           `json:"verb"`
	Line      string           `json:"line,omitempty"`
	Why       string           `json:"why,omitempty"`
	State     string           `json:"state,omitempty"`
	StateLine string           `json:"state_line,omitempty"`
	Bridge    *TeamBridgeEvent `json:"bridge,omitempty"`
	Task      string           `json:"task,omitempty"`
	TaskTitle string           `json:"task_title,omitempty"`
	TaskState string           `json:"task_state,omitempty"`
	Today     bool             `json:"today,omitempty"`
	Unseen    bool             `json:"unseen,omitempty"`
	CLI       string           `json:"cli,omitempty"`
}

// TeamOverviewCounts aggregates chats, decisions, and tokens for an overview period.
type TeamOverviewCounts struct {
	Chats     int   `json:"chats"`
	Decisions int   `json:"decisions"`
	Tokens    int64 `json:"tokens"`
}

// TeamOverviewNow describes one currently working agent in a Team overview.
type TeamOverviewNow struct {
	Agent       string              `json:"agent"`
	Person      string              `json:"person"`
	UserID      string              `json:"user_id,omitempty"`
	Title       string              `json:"title,omitempty"`
	Team        string              `json:"team,omitempty"`
	WorkContext *SidebarWorkContext `json:"work_context,omitempty"`
	Overlaps    []TeamOverlap       `json:"overlaps,omitempty"`
}

// TeamOverviewItem is one timeline entry (chat, decision) in a Team overview.
type TeamOverviewItem struct {
	Kind   string    `json:"kind"`
	Person string    `json:"person"`
	UserID string    `json:"user_id,omitempty"`
	Line   string    `json:"line"`
	At     time.Time `json:"at"`
}

// TeamOverviewChat is one chat summary in a Team overview detail view.
type TeamOverviewChat struct {
	Title    string    `json:"title,omitempty"`
	Agent    string    `json:"agent"`
	Person   string    `json:"person"`
	Messages int       `json:"messages,omitempty"`
	At       time.Time `json:"at"`
}

// TeamOverviewAgentTokens breaks down one person's token usage by agent.
type TeamOverviewAgentTokens struct {
	Agent  string `json:"agent"`
	Tokens int64  `json:"tokens"`
}

// TeamOverviewTokens reports one person's token usage in a Team overview.
type TeamOverviewTokens struct {
	Person string                    `json:"person"`
	Tokens int64                     `json:"tokens"`
	Agents []TeamOverviewAgentTokens `json:"agents,omitempty"`
}

// TeamOverviewPerson summarizes one person's activity across a Team or all Teams.
type TeamOverviewPerson struct {
	UserID  string             `json:"user_id"`
	Person  string             `json:"person"`
	Network string             `json:"network,omitempty"`
	Working int                `json:"working"`
	Now     []TeamOverviewNow  `json:"now"`
	Teams   []string           `json:"teams"`
	Counts  TeamOverviewCounts `json:"counts"`
	Done    string             `json:"done,omitempty"`
	Last    *TeamOverviewItem  `json:"last,omitempty"`
	// Work is, in the Team menu's By person view, one line per Team the person worked in, shown when the person is
	// clicked: working Teams first, then the newest.
	Work []TeamOverviewPersonTeam `json:"work,omitempty"`
}

// TeamOverviewPersonTeam is what one person did in one Team in the period.
type TeamOverviewPersonTeam struct {
	ProjectID string            `json:"project_id"`
	Team      string            `json:"team"`
	Working   bool              `json:"working,omitempty"`
	Now       string            `json:"now,omitempty"` // the agent they are on there, with its chat title
	Done      string            `json:"done,omitempty"`
	Last      *TeamOverviewItem `json:"last,omitempty"`
}

// TeamOverview is the response of GET /api/crew-teams/{id}/overview and embedded in TeamLiveView.
type TeamOverview struct {
	Period    TeamOverviewPeriod   `json:"period"`
	Label     string               `json:"label"`
	Now       []TeamOverviewNow    `json:"now"`
	NowMore   int                  `json:"now_more,omitempty"`
	Quiet     bool                 `json:"quiet,omitempty"`
	Counts    TeamOverviewCounts   `json:"counts"`
	Done      string               `json:"done,omitempty"`
	Last      *TeamOverviewItem    `json:"last,omitempty"`
	Chats     []TeamOverviewChat   `json:"chats,omitempty"`
	Decisions []TeamOverviewItem   `json:"decisions,omitempty"`
	Tokens    []TeamOverviewTokens `json:"tokens,omitempty"`
	People    []TeamOverviewPerson `json:"people"`
}

// TeamMonitorWork is the Team-level working count and recency summary in TeamMonitor.
type TeamMonitorWork struct {
	Working         int    `json:"working"`
	Label           string `json:"label,omitempty"`
	LastWorkedAt    string `json:"last_worked_at,omitempty"`
	LastWorkedLabel string `json:"last_worked_label,omitempty"`
}

// TeamLiveAgent is one admitted agent row inside TeamLiveView.
type TeamLiveAgent struct {
	Purpose     string   `json:"purpose,omitempty"`
	Examples    []string `json:"examples,omitempty"`
	You         bool     `json:"you,omitempty"`
	Device      string   `json:"device,omitempty"`
	MacName     string   `json:"mac_name,omitempty"`
	MachineKind string   `json:"machine_kind,omitempty"`
	UserAvatarFields
	CLI           string              `json:"cli,omitempty"`
	Engine        string              `json:"engine,omitempty"`
	Private       bool                `json:"private,omitempty"`
	CanFork       bool                `json:"can_fork,omitempty"`
	CanPairWrite  bool                `json:"can_pair_write,omitempty"`
	Pair          *TeamPairState      `json:"pair,omitempty"`
	PairScope     string              `json:"pair_scope,omitempty"`
	PairNames     []string            `json:"pair_names,omitempty"`
	Online        bool                `json:"online,omitempty"`
	Place         string              `json:"place,omitempty"`
	WatchKey      string              `json:"watch_key,omitempty"`
	PresenceCount int                 `json:"presence_count,omitempty"`
	ID            string              `json:"id"`
	OwnerID       string              `json:"owner_id"`
	Tab           string              `json:"tab"`
	ChatKey       string              `json:"chat_key"`
	Name          string              `json:"name"`
	Person        string              `json:"person"`
	Label         string              `json:"label"`
	Activity      string              `json:"activity"`
	Doing         string              `json:"doing,omitempty"`
	Waiting       string              `json:"waiting,omitempty"`
	WorkContext   *SidebarWorkContext `json:"work_context,omitempty"`
	Overlaps      []TeamOverlap       `json:"overlaps,omitempty"`
	SidebarMessagePreview
}

// TeamLivePerson is one admitted person row inside TeamLiveView.
type TeamLivePerson struct {
	You         bool   `json:"you,omitempty"`
	Device      string `json:"device,omitempty"`
	MacName     string `json:"mac_name,omitempty"`
	MachineKind string `json:"machine_kind,omitempty"`
	UserAvatarFields
	UserID string `json:"user_id"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
	Line   string `json:"line"`
}

// TeamLiveView is one Crew Team's live projection returned by Team monitor, Team tab,
// workspace navigation, and desktop inventory.
type TeamLiveView struct {
	Work           *TeamMonitorWork `json:"work,omitempty"`
	Overview       *TeamOverview    `json:"overview,omitempty"`
	ProjectID      string           `json:"project_id"`
	LocalProjectID string           `json:"local_project_id,omitempty"`
	Connection     string           `json:"connection,omitempty"`
	Name           string           `json:"name"`
	Needs          []*TeamNeed      `json:"needs,omitempty"`
	ForkOffers     []TeamForkOffer  `json:"fork_offers,omitempty"`
	Recent         *TeamFeedItem    `json:"recent,omitempty"`
	Network        string           `json:"network,omitempty"`
	NetworkID      string           `json:"network_id,omitempty"`
	Agents         []TeamLiveAgent  `json:"agents"`
	Idle           []TeamLiveAgent  `json:"idle"`
	People         []TeamLivePerson `json:"people"`
	Summary        string           `json:"summary"`
}

// TeamAdminPerson is one person on the server in the Team menu's Company tab (everyone sees it; owner, 2 Dec).
type TeamAdminPerson struct {
	UserAvatarFields
	UserID   string             `json:"user_id"`
	Person   string             `json:"person"`
	Active   bool               `json:"active,omitempty"`
	Last     string             `json:"last,omitempty"`
	Done     string             `json:"done,omitempty"`
	Projects []TeamAdminProject `json:"projects,omitempty"`
	Agents   []TeamAdminProject `json:"agents,omitempty"` // the AI programs used, same shape as a project line
	Online   bool               `json:"online,omitempty"`
	OpenApp  string             `json:"open_app,omitempty"` // the desktop app connected now ("Mac app", "Windows app", "Linux app")
	Apps     []string           `json:"apps,omitempty"`     // where they use AgentWorks: desktop apps and "Website"
	Quiet    bool               `json:"quiet,omitempty"`
}

// TeamAdminProject is one project (or AI program) a person worked in: chats, tokens and active time today, last turn this week.
type TeamAdminProject struct {
	Name string `json:"name"`
	Done string `json:"done,omitempty"`
	Last string `json:"last,omitempty"`
}

// TeamMonitorConnection groups one server/connection's TeamLiveView entries in TeamMonitorResponse.
type TeamMonitorConnection struct {
	Connection string            `json:"connection"`
	Network    string            `json:"network,omitempty"`
	NetworkID  string            `json:"network_id,omitempty"`
	Teams      []TeamLiveView    `json:"teams"`
	Company    []TeamAdminPerson `json:"company,omitempty"`     // everyone on that server and their work
	HasCompany bool              `json:"has_company,omitempty"` // server exposes Company view even when company=0 omits rows
	// Shares are pages shared with this person on that server (#8983), on the connection because someone named under
	// Specific people may be in no Team there.
	Shares []ArtifactShareNotice `json:"shares,omitempty"`
	Error  string                `json:"error,omitempty"`
}

// ArtifactShareNotice is one page shared with the viewer: its "shared with you" card (#8983).
type ArtifactShareNotice struct {
	Key         string `json:"key"`  // the page (sharer, project, page), the same for a Team copy and a named share
	Kind        string `json:"kind"` // team or people
	By          string `json:"by"`
	ByName      string `json:"by_name"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	Team        string `json:"team,omitempty"` // only for a Team share, which the viewer is in
	URL         string `json:"url"`
	At          int64  `json:"at"` // when it was shared with the viewer, unix ms
}

// TeamMonitorResponse is the response of GET /api/crew-team-monitor.
type TeamMonitorResponse struct {
	Connections []TeamMonitorConnection `json:"connections"`
	Notice      string                  `json:"notice,omitempty"`
	People      []TeamOverviewPerson    `json:"people"`
	Tokens      int64                   `json:"tokens"`
	Summary     string                  `json:"summary,omitempty"`
	// Overview: the viewer may see the board (admins only where company Teams are on, #8127). False, the reply keeps
	// only each Team's own signals and no overview, people or summary.
	Overview           bool `json:"overview"`
	PersonalMCPCatchUp bool `json:"personal_mcp_catchup,omitempty"`
}

// TeamSharedPath identifies one shared folder or file entry inside a Team's folder list.
type TeamSharedPath struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	File bool   `json:"file,omitempty"`
}

// TeamFolder is the wire representation of a Team's shared folder configuration.
type TeamFolder struct {
	PathIDsVersion int              `json:"path_ids_version"`
	ID             string           `json:"id"`
	Folders        []TeamSharedPath `json:"folders,omitempty"`
	Paths          []TeamSharedPath `json:"paths,omitempty"`
}

// TeamPerson is one person entry in the Team settings record.
type TeamPerson struct {
	UserID      string `json:"user_id"`
	Invited     bool   `json:"invited,omitempty"`
	Where       string `json:"where,omitempty"`
	MacPair     string `json:"mac_pair,omitempty"`
	MachineKind string `json:"machine_kind,omitempty"`
	MachineName string `json:"machine_name,omitempty"`
}

// TeamServerData describes the Team's server-hosted shared folder storage summary.
type TeamServerData struct {
	Kind          string `json:"kind"`
	Name          string `json:"name"`
	SizeBytes     int64  `json:"size_bytes"`
	TeamProjectID string `json:"team_project_id"`
}

// Team is the viewer-projected Team record returned by GET/PUT /api/crew-teams/{id}
// and embedded inside TeamTabView.
type Team struct {
	RegistryVersion int                 `json:"registry_version"`
	ServerData      *TeamServerData     `json:"server_data,omitempty"`
	ProjectID       string              `json:"project_id"`
	Name            string              `json:"name"`
	OwnerID         string              `json:"owner_id"`
	On              bool                `json:"on"`
	People          []TeamPerson        `json:"people"`
	Folder          TeamFolder          `json:"folder"`
	FolderNote      string              `json:"folder_note,omitempty"`
	Revision        uint64              `json:"revision"`
	OwnerName       string              `json:"owner_name,omitempty"`
	CanManage       bool                `json:"can_manage"`
	FolderAccess    bool                `json:"folder_access"`
	Where           SidebarProjectWhere `json:"where,omitempty"`
	MachineKind     string              `json:"machine_kind,omitempty"`
	MachineName     string              `json:"machine_name,omitempty"`
	ChangeOnMac     string              `json:"change_on_mac,omitempty"`
}

// TeamPanelRuntime carries display-only runtime labels for an agent in the Team panel.
type TeamPanelRuntime struct {
	ClientBuild     string `json:"client_build,omitempty"`
	UpdateNeeded    bool   `json:"update_needed,omitempty"`
	CLI             string `json:"cli,omitempty"`
	Engine          string `json:"engine,omitempty"`
	ModelID         string `json:"model_id,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}

// TeamReachableAgent is one agent the viewer may discover and message as a Team member.
type TeamReachableAgent struct {
	// Icon is one emoji or a small data: picture (#9057).
	Icon     string   `json:"icon,omitempty"`
	Purpose  string   `json:"purpose,omitempty"`
	Examples []string `json:"examples,omitempty"`
	UserAvatarFields
	Team          string    `json:"team_project_id"`
	TeamName      string    `json:"team_name"`
	ID            string    `json:"agent_id"`
	Kind          string    `json:"kind"`
	Name          string    `json:"name"`
	PersonID      string    `json:"person_id,omitempty"`
	OnlineProject string    `json:"online_project,omitempty"`
	Person        string    `json:"person,omitempty"`
	Place         string    `json:"place,omitempty"`
	MachineKind   string    `json:"machine_kind,omitempty"`
	MachineName   string    `json:"machine_name,omitempty"`
	Online        bool      `json:"online"`
	Activity      string    `json:"activity,omitempty"`
	ChatShare     string    `json:"chat_share,omitempty"`
	Audience      string    `json:"audience,omitempty"`
	Address       string    `json:"address"`
	TaskState     string    `json:"task_state,omitempty"`
	ChatReadable  bool      `json:"chat_readable,omitempty"`
	Terminal      bool      `json:"terminal,omitempty"`
	OfflineSince  time.Time `json:"offline_since,omitempty"`
	OfflineLine   string    `json:"offline_line,omitempty"`
	Parent        string    `json:"parent,omitempty"`
	Children      []string  `json:"children,omitempty"`
	Worker        bool      `json:"worker,omitempty"`
	Workers       []string  `json:"workers,omitempty"`
}

// TeamPanelReachableAgent decorates a TeamReachableAgent with runtime labels, message preview,
// live work context, and active overlaps for the Team tab and panel.
type TeamPanelReachableAgent struct {
	ProjectTab string `json:"project_tab,omitempty"`
	TeamPanelRuntime
	TeamReachableAgent
	SidebarMessagePreview
	WorkContext *SidebarWorkContext `json:"work_context,omitempty"`
	Overlaps    []TeamOverlap       `json:"overlaps,omitempty"`
}

// TeamOnlineProject is a server project linked into a Team's Users.
type TeamOnlineProject struct {
	ID            string `json:"id"`
	ProjectID     string `json:"project_id"`
	Name          string `json:"name"`
	Line          string `json:"line"`
	CanMakeAgents bool   `json:"can_make_agents,omitempty"`
	// Space is "team" for a Team online project and "mine" for the person's own online space (#7878).
	Space string `json:"space,omitempty"`
}

// TeamTabPresence describes whether a teammate's Mac is online.
type TeamTabPresence struct {
	Online      bool                `json:"online"`
	Line        string              `json:"line"`
	Tone        TeamTabPresenceTone `json:"tone"`
	MachineKind string              `json:"machine_kind,omitempty"`
	MachineName string              `json:"machine_name,omitempty"`
}

// TeamTabPerson is one person row in TeamTabView.
type TeamTabPerson struct {
	UserAvatarFields
	Activity    TeamActivityStatus `json:"activity,omitempty"`
	UserID      string             `json:"user_id"`
	Name        string             `json:"name"`
	Note        TeamTabPersonNote  `json:"note,omitempty"`
	Active      bool               `json:"active"`
	ActiveLabel string             `json:"active_label,omitempty"`
	CanRemove   bool               `json:"can_remove"`
	You         bool               `json:"you"`
	Presence    *TeamTabPresence   `json:"presence,omitempty"`
	// Doing is the one line of what this person is on, in the server's words; empty when nothing is known.
	Doing string `json:"doing,omitempty"`
	// Today and TodayAt: what this person's agents last did in the past day and when (#8102); empty is "Quiet today".
	Today   string `json:"today,omitempty"`
	TodayAt string `json:"today_at,omitempty"`
	// Running: one of this person's agents is running a turn right now, any chat of theirs (a private one too, without
	// its title). Set only where company Teams are on (#8127); the panel draws a green dot on their row.
	Running bool `json:"running,omitempty"`
}

// TeamAgentUse is one app or secret (by name) that an agent uses.
type TeamAgentUse struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Personal bool   `json:"personal,omitempty"`
}

// TeamAgentWhenOffline holds the server-worded offline behaviour line for a Mac or terminal agent.
type TeamAgentWhenOffline struct {
	Line string `json:"line"`
}

// TeamTabAutomation is one schedule, watcher, webhook, or workflow attached to an agent tab.
type TeamTabAutomation struct {
	NextRunAt *time.Time `json:"next_run_at,omitempty"`
	Tab       string     `json:"tab"`
	Kind      string     `json:"kind"`
	Name      string     `json:"name"`
	Line      string     `json:"line"`
	On        bool       `json:"on"`
}

// AgentRunGroup is the part of "What it runs" a row sits in (#9057).
type AgentRunGroup string

const (
	AgentRunGroupSelf  AgentRunGroup = "self"
	AgentRunGroupPlace AgentRunGroup = "place"
	AgentRunGroupApp   AgentRunGroup = "app"
)

func (AgentRunGroup) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Title: "AgentRunGroup", Enum: []any{string(AgentRunGroupSelf), string(AgentRunGroupPlace), string(AgentRunGroupApp)}}
}

// AgentRunStatus is a row's latest run when there is something to say about it.
type AgentRunStatus string

const (
	AgentRunRunning AgentRunStatus = "running"
	AgentRunFailed  AgentRunStatus = "failed"
)

func (AgentRunStatus) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Title: "AgentRunStatus", Enum: []any{string(AgentRunRunning), string(AgentRunFailed)}}
}

// AgentRun is one thing an agent runs: a schedule, watcher, webhook, workflow, place it answers in, or app.
type AgentRun struct {
	ID            string         `json:"id"`
	Group         AgentRunGroup  `json:"group"`
	Kind          string         `json:"kind"`
	Title         string         `json:"title"`
	When          string         `json:"when,omitempty"`
	Service       string         `json:"service,omitempty"`
	Enabled       bool           `json:"enabled"`
	CanPause      bool           `json:"can_pause"`
	Status        AgentRunStatus `json:"status,omitempty"`
	Error         string         `json:"error,omitempty"`
	LastRunAt     *time.Time     `json:"last_run_at,omitempty"`
	NextRunAt     *time.Time     `json:"next_run_at,omitempty"`
	AppPath       string         `json:"app_path,omitempty"`
	WorkspacePath string         `json:"workspace_path,omitempty"`
}

// AgentRunsResponse is GET and POST /sessions/{session_id}/agent-runs. On is false while the installation keeps the
// separate watcher and automation lists.
type AgentRunsResponse struct {
	On          bool       `json:"on"`
	Runs        []AgentRun `json:"runs"`
	Skills      []string   `json:"skills"`
	SkillsTotal int        `json:"skills_total"`
}

// AgentRunChange pauses or resumes one row.
type AgentRunChange struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

// TeamTabSetup is one agent tab's setup icon and card rows.
type TeamTabSetup struct {
	NextAutomation string                `json:"next_automation,omitempty"`
	WhenOffline    *TeamAgentWhenOffline `json:"when_offline,omitempty"`
	Reach          TeamSetupReach        `json:"reach"`
	StartsOnOwn    bool                  `json:"starts_on_own"`
	Automations    []TeamTabAutomation   `json:"automations"`
}

// TeamOrgAudienceTeam is one organization Team admitted to ask a verified online agent (#8903).
type TeamOrgAudienceTeam struct {
	TeamID string `json:"team_id"`
	Name   string `json:"name"`
}

// TeamTabAgent is one agent row in TeamTabView.
type TeamTabAgent struct {
	// ChatInvited: this teammate's agent is shared with the viewer, so they read it, type in it and their agents may
	// message it (#8197: sharing is pairing).
	ChatInvited bool   `json:"chat_invited,omitempty"`
	Kind        string `json:"kind,omitempty"`
	TeamPanelRuntime
	UserAvatarFields
	SidebarMessagePreview
	Online bool   `json:"online"`
	ID     string `json:"id,omitempty"`
	Key    string `json:"key"`
	Name   string `json:"name"`
	Detail string `json:"detail"`
	InTeam bool   `json:"in_team"`
	// Audience is the agent's Pair (#8197): who works in its chat (only_me, chosen or whole_team); People are the
	// chosen ones. Shared is "Let the Team ask it": the whole Team and their agents may ask it without seeing the chat.
	// AskPeople, PairAccess, CanOrgShare, OrgAskTeams, and OrgAskPeople are owner-only (mine=true).
	Audience     TeamAudience          `json:"audience,omitempty"`
	People       []TeamAudiencePerson  `json:"people,omitempty"`
	PairAccess   *TeamPairAccess       `json:"pair_access,omitempty"`
	Shared       bool                  `json:"shared,omitempty"`
	AskPeople    []TeamAudiencePerson  `json:"ask_people,omitempty"`
	OrgShared    bool                  `json:"org_shared,omitempty"`
	OrgAskTeams  []TeamOrgAudienceTeam `json:"org_ask_teams,omitempty"`
	OrgAskPeople []TeamAudiencePerson  `json:"org_ask_people,omitempty"`
	CanOrgShare  bool                  `json:"can_org_share,omitempty"`
	// CanMessage: the viewer and their agents may message it (Shared, or the viewer is paired with it).
	CanMessage       bool                   `json:"can_message,omitempty"`
	CanChange        bool                   `json:"can_change"`
	Fixed            string                 `json:"fixed,omitempty"`
	CanFork          bool                   `json:"can_fork,omitempty"`
	Address          string                 `json:"address,omitempty"`
	OwnerID          string                 `json:"owner_id"`
	OwnerName        string                 `json:"owner_name"`
	Mine             bool                   `json:"mine"`
	OnlineProject    string                 `json:"online_project,omitempty"`
	Place            SidebarProjectLocation `json:"place"`
	MachineKind      string                 `json:"machine_kind,omitempty"`
	MachineName      string                 `json:"machine_name,omitempty"`
	StatusLabel      string                 `json:"status_label,omitempty"`
	PlaceLabel       string                 `json:"place_label,omitempty"`
	PlaceTone        TeamTabPlaceTone       `json:"place_tone,omitempty"`
	Activity         TeamActivityStatus     `json:"activity,omitempty"`
	NotSharedLine    string                 `json:"not_shared_line,omitempty"`
	Tab              string                 `json:"tab"`
	Uses             []TeamAgentUse         `json:"uses"`
	UsesNote         string                 `json:"uses_note,omitempty"`
	Features         string                 `json:"features,omitempty"`
	Responsibilities string                 `json:"responsibilities,omitempty"`
	WhenOthersAsk    string                 `json:"when_others_ask"`
	Icon             string                 `json:"icon,omitempty"`
	// WhenAsks are its person's per-person lines (shown to its person only); QuestionsOnly: others may send only a
	// listed question (#8197).
	WhenAsks        []TeamWhenAsk `json:"when_asks,omitempty"`
	QuestionsOnly   bool          `json:"questions_only,omitempty"`
	HasRule         bool          `json:"has_rule"`
	CanEditRule     bool          `json:"can_edit_rule"`
	WhenOthersLine  string        `json:"when_others_line"`
	ChatShare       string        `json:"chat_share"`
	ChatPrivateLine string        `json:"chat_private_line,omitempty"`
	CanPairWrite    bool          `json:"can_pair_write,omitempty"`
	// Access is what the viewer can do with someone else's agent (#8644): type (Paired · Can type), view (Paired ·
	// View only) or ask (Ask agent: a separate question, the chat stays closed). Empty for the viewer's own agents and
	// for agents they can't reach.
	Access        string         `json:"access,omitempty"`
	Pair          *TeamPairState `json:"pair,omitempty"`
	PairExpiresAt string         `json:"pair_expires_at,omitempty"`
	PresenceCount int            `json:"presence_count,omitempty"`
	WatchKey      string         `json:"watch_key,omitempty"`
	// Watching is what its active ongoing Slack watches cover, as card lines ("Watching #releases · Draft & ask"):
	// public channels only, on a shared agent (#8433).
	Watching []string `json:"watching,omitempty"`
	// Runs are the plain "What it runs" lines on its card. Working: one of its workers is busy, shown to people who
	// don't maintain it without naming the worker (#9057).
	Runs                []string            `json:"runs,omitempty"`
	Working             bool                `json:"working,omitempty"`
	NeedsSetup          bool                `json:"needs_setup,omitempty"`
	Purpose             string              `json:"purpose"`
	Examples            []string            `json:"examples,omitempty"`
	CanSetPurpose       bool                `json:"can_set_purpose"`
	Setup               *TeamTabSetup       `json:"setup,omitempty"`
	WorkContext         *SidebarWorkContext `json:"work_context,omitempty"`
	Overlaps            []TeamOverlap       `json:"overlaps,omitempty"`
	ForkedFromAgentID   string              `json:"forked_from_agent_id,omitempty"`
	ForkedFromOwnerID   string              `json:"forked_from_owner_id,omitempty"`
	ForkedFromOwnerName string              `json:"forked_from_owner_name,omitempty"`
	ForkedFromName      string              `json:"forked_from_name,omitempty"`
	ForkedFromAddress   string              `json:"forked_from_address,omitempty"`
}

// TeamPendingFork is a pending teammate-fork offer visible to its sender or recipient (#7525).
type TeamPendingFork struct {
	ID             string `json:"id"`
	SourceAgentID  string `json:"source_agent_id"`
	SourceName     string `json:"source_name"`
	SenderID       string `json:"sender_id"`
	SenderName     string `json:"sender_name,omitempty"`
	RecipientID    string `json:"recipient_id"`
	RecipientName  string `json:"recipient_name,omitempty"`
	PairWithSender bool   `json:"pair_with_sender,omitempty"`
	NoteOnly       bool   `json:"note_only,omitempty"`
	Note           string `json:"note,omitempty"`
	SelfFork       bool   `json:"self_fork,omitempty"`
	CreatedAt      string `json:"created_at,omitempty"`
}

// TeamSyncProgress reports an in-progress shared folder upload or download round.
type TeamSyncProgress struct {
	Direction  TeamSyncDirection `json:"direction"`
	Files      int               `json:"files"`
	BytesDone  int64             `json:"bytes_done"`
	BytesTotal int64             `json:"bytes_total"`
	Started    time.Time         `json:"started"`
}

// TeamTabSync is the shared folder's sync state as shown in the Team tab.
type TeamTabSync struct {
	Line       string            `json:"line"`
	Problem    bool              `json:"problem,omitempty"`
	Attention  bool              `json:"attention,omitempty"`
	Last       string            `json:"last,omitempty"`
	Progress   *TeamSyncProgress `json:"progress,omitempty"`
	State      string            `json:"state,omitempty"`
	ChangedBy  string            `json:"changed_by,omitempty"`
	ChangedAgo string            `json:"changed_ago,omitempty"`
	Stale      string            `json:"stale,omitempty"`
	Size       string            `json:"size,omitempty"`
}

// TeamHelpLine is one item in the Team tab's "How this works" card.
type TeamHelpLine struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

// TeamSharedAgent is an agent from another online project whose Ask list holds one of this project's company Teams
// (#9057), shown as a chip in the Team panel's "Agents shared with this Team" row.
type TeamSharedAgent struct {
	ID          string `json:"id"`
	Address     string `json:"address"`
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name"`
	ChatKey     string `json:"chat_key"`
	Name        string `json:"name"`
	Purpose     string `json:"purpose,omitempty"`
}

// TeamTabView is the response of GET /api/crew-teams/{id}/tab.
type TeamTabView struct {
	UnifiedShare bool `json:"unified_share,omitempty"`
	// SharedWithTeam: Online Agents v1 — agents from other projects shared with this project's Teams.
	SharedWithTeam []TeamSharedAgent `json:"shared_with_team,omitempty"`
	// OnlineAgentsV1: people outside the Team can be chosen to pair with an agent (#9057).
	OnlineAgentsV1     bool   `json:"online_agents_v1,omitempty"`
	PersonalMCPCatchUp bool   `json:"personal_mcp_catchup,omitempty"`
	SharePlacesEnabled bool   `json:"share_places_enabled,omitempty"`
	PairTimerEnabled   bool   `json:"pair_timer_enabled,omitempty"`
	PanelKind          string `json:"panel_kind,omitempty"`
	// CoOwnerReadIDs lists other active builders (owner/co-owners) whose direct online project chats this builder reads view-only without Pair (#8491), for both team.on true and false.
	CoOwnerReadIDs  []string                  `json:"co_owner_read_ids,omitempty"`
	Reachable       []TeamPanelReachableAgent `json:"reachable"`
	OnlineProjects  []TeamOnlineProject       `json:"online_projects,omitempty"`
	Team            Team                      `json:"team"`
	Intro           string                    `json:"intro"`
	People          []TeamTabPerson           `json:"people"`
	Live            TeamLiveView              `json:"live"`
	Agents          []TeamTabAgent            `json:"agents"`
	Sync            *TeamTabSync              `json:"sync,omitempty"`
	CanSwitch       bool                      `json:"can_switch"`
	AgentsLine      string                    `json:"agents_line,omitempty"`
	CanLeave        bool                      `json:"can_leave"`
	LeaveConfirm    *TeamConfirm              `json:"leave_confirm,omitempty"`
	StopConfirm     *TeamConfirm              `json:"stop_confirm,omitempty"`
	CanAddFolder    bool                      `json:"can_add_folder"`
	CanRemoveFolder bool                      `json:"can_remove_folder"`
	Asks            map[string]string         `json:"asks"`
	NewTeam         bool                      `json:"new_team,omitempty"`
	Help            []TeamHelpLine            `json:"help"`
	HelpAsk         string                    `json:"help_ask,omitempty"`
	Trackers        []TeamTracker             `json:"trackers,omitempty"`
	PendingForks    []TeamPendingFork         `json:"pending_forks,omitempty"`
	TeamPanel       *TeamPanelView            `json:"team_panel,omitempty"`
}

// TeamPanelView is the Team panel without tabs (owner approved 14 Dec, #8102): a Catch me up button, one people list,
// and a ⚙ menu. The server decides the menu and the slim lines; the app only shows them.
type TeamPanelView struct {
	Online int                 `json:"online"`
	Menu   []TeamPanelMenuItem `json:"menu"`
	// Onboarding is how many onboarding steps the viewer has left: one slim line while it is above zero.
	Onboarding int `json:"onboarding,omitempty"`
	// SetUpOnboarding: the owner sees "Set up onboarding for new teammates" while the Team has no steps, until Not now.
	SetUpOnboarding bool `json:"set_up_onboarding,omitempty"`
	// Header is the panel's title where company Teams are on on the server that hosts the Team (#8127): the project's
	// name, shown with the online count ("ai-work · 2 online"). Empty elsewhere, where the title stays "Team · <name>".
	Header string `json:"header,omitempty"`
	// CompanyTeams: company Teams are on on the server that hosts the Team (#8127). The People list is then the one
	// place for members: the panel has no separate Live board.
	CompanyTeams bool `json:"company_teams,omitempty"`
	// Setups: the Team is on, so it has onboarding steps to read. While it is off the app never asks for them (owner,
	// 15 Dec: "if the Team is off, it should not even ask for a checklist").
	Setups bool `json:"setups,omitempty"`
}

// TeamPanelMenuItem is one row of the Team panel's ⚙ menu; each opens as a sheet with ‹ Back (#8102).
type TeamPanelMenuItem struct {
	Key   string `json:"key" jsonschema:"enum=context,enum=sync,enum=onboarding,enum=settings"`
	Label string `json:"label"`
	Note  string `json:"note,omitempty"`
}

// --- Dashboards tab (GET /api/crew-teams/{project}/dashboards-tab) ---

type CrewDashboardsTabItem struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Path         string `json:"path"`
	Workspace    string `json:"workspace,omitempty"`
	Space        string `json:"space,omitempty"`
	Kind         string `json:"kind" jsonschema:"enum=dashboard,enum=artifact,enum=motion"`
	Line         string `json:"line"`
	Who          string `json:"who"`
	When         string `json:"when,omitempty"`
	Group        string `json:"group"`
	CanDelete    bool   `json:"can_delete,omitempty"`
	CanShareTeam bool   `json:"can_share_team,omitempty"`
	TeamShared   bool   `json:"team_shared,omitempty"`
	FromTeam     bool   `json:"from_team,omitempty"`
	Description  string `json:"description,omitempty"`
	IconURL      string `json:"icon_url,omitempty"`
}

type CrewDashboardsTabFilter struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Count int    `json:"count"`
	Hint  string `json:"hint,omitempty"`
	Ask   string `json:"ask,omitempty"`
}

type CrewDashboardsTabKind struct {
	Name string `json:"name"`
	Line string `json:"line"`
}

type CrewDashboardsTabEmpty struct {
	Title   string                  `json:"title"`
	Line    string                  `json:"line"`
	Kinds   []CrewDashboardsTabKind `json:"kinds,omitempty"`
	Ask     string                  `json:"ask,omitempty"`
	Example string                  `json:"example,omitempty"`
}

type CrewDashboardsTab struct {
	Workspace string                    `json:"workspace"`
	Intro     string                    `json:"intro"`
	CanChange bool                      `json:"can_change"`
	OnMac     bool                      `json:"on_mac,omitempty"`
	PutOnline bool                      `json:"put_online,omitempty"`
	Note      string                    `json:"note,omitempty"`
	Filter    string                    `json:"filter"`
	Filters   []CrewDashboardsTabFilter `json:"filters"`
	Items     []CrewDashboardsTabItem   `json:"items"`
	Empty     *CrewDashboardsTabEmpty   `json:"empty,omitempty"`
}

// --- Share page (GET /api/crew-teams/{project}/share) ---

type CrewShareOption struct {
	Key    string   `json:"key" jsonschema:"enum=team"`
	Title  string   `json:"title"`
	Line   string   `json:"line"`
	Chips  []string `json:"chips"`
	Status string   `json:"status"`
	On     bool     `json:"on"`
	Open   bool     `json:"open"`
}

type CrewShareChatOption struct {
	Value    string `json:"value"`
	Label    string `json:"label"`
	Line     string `json:"line"`
	SetupAsk string `json:"setup_ask,omitempty"`
}

type CrewShareChatLevelOption struct {
	Value    string `json:"value" jsonschema:"enum=whole,enum=summaries,enum=private"`
	Label    string `json:"label"`
	Line     string `json:"line"`
	SetupAsk string `json:"setup_ask,omitempty"`
}

// TeamPairAccess applies only inside the paired audience. People are exceptions to Default.
type TeamPairAccess struct {
	Default string            `json:"default"`
	People  map[string]string `json:"people,omitempty"`
}

// CrewSharePlace is a suggestion for one service. Enabled reflects saved state,
// not a connection or a pending request. An empty Action means unavailable.
type CrewSharePlace struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Suggestion string `json:"suggestion"`
	Why        string `json:"why"`
	Example    string `json:"example"`
	Reply      string `json:"reply"`
	Enabled    bool   `json:"enabled"`
	Action     string `json:"action"`
}

type CrewShareAsk struct {
	Places            []CrewSharePlace `json:"places,omitempty"`
	PairAccessEnabled bool             `json:"pair_access_enabled,omitempty"`
	PairAccess        *TeamPairAccess  `json:"pair_access,omitempty"`
	PairTimerEnabled  bool             `json:"pair_timer_enabled,omitempty"`
	PairExpiresAt     string           `json:"pair_expires_at,omitempty"`
	On                bool             `json:"on"`
	CanChange         bool             `json:"can_change"`
	Title             string           `json:"title"`
	Line              string           `json:"line"`
	Summary           string           `json:"summary"`
	Fixed             string           `json:"fixed,omitempty"`
	Note              string           `json:"note,omitempty"`
	CanEdit           bool             `json:"can_edit"`
	ChatShare         string           `json:"chat_share"`
	// Pair is who works in its chat (only_me, chosen or whole_team); Shared is "Let the Team ask it" (#8197).
	Pair         string                     `json:"pair"`
	Shared       bool                       `json:"shared"`
	AskPeople    []TeamAudiencePerson       `json:"ask_people,omitempty"`
	OrgShared    bool                       `json:"org_shared,omitempty"`
	OrgAskTeams  []TeamOrgAudienceTeam      `json:"org_ask_teams,omitempty"`
	OrgAskPeople []TeamAudiencePerson       `json:"org_ask_people,omitempty"`
	CanOrgShare  bool                       `json:"can_org_share,omitempty"`
	ShareOptions []CrewShareChatOption      `json:"share_options"`
	ChatLevel    string                     `json:"chat_level" jsonschema:"enum=whole,enum=summaries,enum=private"`
	ChatPrivate  bool                       `json:"chat_private"`
	ChatOptions  []CrewShareChatLevelOption `json:"chat_options"`
	RulesLabel   string                     `json:"rules_label"`
	SetupAsk     string                     `json:"setup_ask,omitempty"`
	Purpose      string                     `json:"purpose"`
	Limits       string                     `json:"limits"`
	NeedsSetup   bool                       `json:"needs_setup"`
	ChangeAsk    string                     `json:"change_ask,omitempty"`
	// People are the chosen people when Pair is chosen (#8197).
	People   []TeamAudiencePerson `json:"people,omitempty"`
	CopyLine string               `json:"copy_line,omitempty"`
}

type CrewShareAgent struct {
	Key      string          `json:"key"`
	Name     string          `json:"name"`
	Line     string          `json:"line,omitempty"`
	Hint     string          `json:"hint,omitempty"`
	Ask      *CrewShareAsk   `json:"ask,omitempty"`
	Team     string          `json:"team,omitempty"`
	TeamKey  string          `json:"team_key,omitempty"`
	TeamName string          `json:"team_name,omitempty"`
	Row      *TeamTabAgent   `json:"row,omitempty"`
	Members  []TeamTabPerson `json:"members,omitempty"`
}

type CrewShareSlackRule struct {
	Allowed bool   `json:"allowed"`
	Where   string `json:"where,omitempty"`
	Line    string `json:"line"`
}

type CrewShareSlack struct {
	Rules []CrewShareSlackRule `json:"rules"`
	Note  string               `json:"note"`
}

type CrewShareSharedEntry struct {
	TerminalAgentID string              `json:"terminal_agent_id,omitempty"`
	Name            string              `json:"name"`
	Line            string              `json:"line"`
	Purpose         string              `json:"purpose,omitempty"`
	Working         bool                `json:"working,omitempty"`
	Watch           bool                `json:"watch,omitempty"`
	Address         string              `json:"address,omitempty"`
	Key             string              `json:"key,omitempty"`
	OwnerID         string              `json:"owner_id,omitempty"`
	AgentID         string              `json:"agent_id,omitempty"`
	CopyLine        string              `json:"copy_line,omitempty"`
	WorkContext     *SidebarWorkContext `json:"work_context,omitempty"`
	Overlaps        []TeamOverlap       `json:"overlaps,omitempty"`
}

type CrewShareShared struct {
	UserAvatarFields
	Name  string                 `json:"name"`
	Role  string                 `json:"role"`
	Where string                 `json:"where,omitempty"`
	Items []CrewShareSharedEntry `json:"items"`
}

type CrewSharePage struct {
	Options        []CrewShareOption `json:"options"`
	Agents         []CrewShareAgent  `json:"agents"`
	AgentsEmpty    string            `json:"agents_empty,omitempty"`
	AgentsSetupAsk string            `json:"agents_setup_ask,omitempty"`
	SharedWithYou  []CrewShareShared `json:"shared_with_you"`
	Slack          *CrewShareSlack   `json:"slack,omitempty"`
}

// --- Chat presence & Pair queue ---

type ChatPresencePerson struct {
	UserID      string `json:"user_id"`
	Name        string `json:"name"`
	AvatarURL   string `json:"avatar_url,omitempty"`
	AvatarIcon  string `json:"avatar_icon,omitempty"`
	AvatarColor string `json:"avatar_color,omitempty"`
	Role        string `json:"role" jsonschema:"enum=owner,enum=can_message,enum=watching"`
}

type ChatPresencePayload struct {
	People []ChatPresencePerson `json:"people"`
}

type PairQueuedMessage struct {
	ID          string `json:"id"`
	Message     string `json:"message"`
	SenderLabel string `json:"sender_label"`
	CanCancel   bool   `json:"can_cancel"`
	Started     bool   `json:"started,omitempty"`
}

type PairAttachment struct {
	FileName   string `json:"file_name"`
	FileBase64 string `json:"file_base64"`
}

// TeamAgentRulePatch is the request body for POST /api/crew-teams/{project}/agent-rule (#8197, #8903, #9008).
type TeamAgentRulePatch struct {
	AgentKey         string                  `json:"agent_key"`
	AccessChanges    []TeamShareAccessChange `json:"access_changes,omitempty"`
	AskPeople        *[]string               `json:"ask_people,omitempty"`
	People           []string                `json:"people,omitempty"`
	Features         *string                 `json:"features,omitempty"`
	Responsibilities *string                 `json:"responsibilities,omitempty"`
	WhenOthersAsk    *string                 `json:"when_others_ask,omitempty"`
	Icon             *string                 `json:"icon,omitempty"`
	PairAccess       *TeamPairAccess         `json:"pair_access,omitempty"`
	Pair             *string                 `json:"pair,omitempty"`
	PairTimer        *string                 `json:"pair_timer,omitempty"`
	Share            *bool                   `json:"share,omitempty"`
	OrgShared        *bool                   `json:"org_shared,omitempty"`
	OrgAskTeams      *[]string               `json:"org_ask_teams,omitempty"`
	OrgAskPeople     *[]string               `json:"org_ask_people,omitempty"`
	Purpose          *string                 `json:"purpose,omitempty"`
	WhenAsks         map[string]string       `json:"when_asks,omitempty"`
	QuestionsOnly    *bool                   `json:"questions_only,omitempty"`
	FromChat         bool                    `json:"from_chat,omitempty"`
}

// TeamAgentRuleResponse is the server-confirmed response of POST /api/crew-teams/{project}/agent-rule (#9008).
type TeamAgentRuleResponse struct {
	Pair             TeamAudience          `json:"pair"`
	PairAccess       *TeamPairAccess       `json:"pair_access,omitempty"`
	PairTimerEnabled bool                  `json:"pair_timer_enabled"`
	PairExpiresAt    string                `json:"pair_expires_at,omitempty"`
	People           *TeamPairState        `json:"people,omitempty"`
	Share            bool                  `json:"share"`
	AskPeople        []TeamAudiencePerson  `json:"ask_people"`
	OrgShared        bool                  `json:"org_shared"`
	OrgAskTeams      []TeamOrgAudienceTeam `json:"org_ask_teams"`
	OrgAskPeople     []TeamAudiencePerson  `json:"org_ask_people"`
	WhenOthersAsk    string                `json:"when_others_ask"`
	HasRule          bool                  `json:"has_rule"`
	Purpose          string                `json:"purpose"`
	Tab              string                `json:"tab"`
	QuestionsOnly    bool                  `json:"questions_only"`
	WhenAsks         []TeamWhenAsk         `json:"when_asks,omitempty"`
	DraftCard        bool                  `json:"draft_card,omitempty"`
}

// OrgAgentAudienceKind is who an organization agent is shared with (#8828, #8903).
type OrgAgentAudienceKind string

const (
	OrgAgentAudienceOrganization OrgAgentAudienceKind = "organization"
	OrgAgentAudienceScoped       OrgAgentAudienceKind = "scoped"
)

// AllOrgAgentAudienceKinds returns every valid OrgAgentAudienceKind in deterministic order.
func AllOrgAgentAudienceKinds() []OrgAgentAudienceKind {
	return []OrgAgentAudienceKind{OrgAgentAudienceOrganization, OrgAgentAudienceScoped}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (OrgAgentAudienceKind) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllOrgAgentAudienceKinds()))
	for _, v := range AllOrgAgentAudienceKinds() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "OrgAgentAudienceKind",
		Type:  "string",
		Enum:  values,
	}
}

// OrgBotFunctionSummary describes one callable function offered by an organization agent.
type OrgBotFunctionSummary struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	InputKeys   []string `json:"input_keys,omitempty"`
}

// OrgSharedBot is one row returned by GET /api/org-agents (#8828, #8903, #9057).
type OrgSharedBot struct {
	ID            string                  `json:"id"`
	ProjectID     string                  `json:"project_id"`
	ProjectName   string                  `json:"project_name"`
	ChatKey       string                  `json:"chat_key"`
	Tab           string                  `json:"tab"`
	Address       string                  `json:"address"`
	Name          string                  `json:"name"`
	MakerID       string                  `json:"maker_id"`
	MakerName     string                  `json:"maker_name"`
	Mine          bool                    `json:"mine"`
	CanManage     bool                    `json:"can_manage"`
	Online        bool                    `json:"online"`
	Audience      OrgAgentAudienceKind    `json:"audience,omitempty"`
	OrgAskTeams   []TeamOrgAudienceTeam   `json:"org_ask_teams,omitempty"`
	OrgAskPeople  []TeamAudiencePerson    `json:"org_ask_people,omitempty"`
	Purpose       string                  `json:"purpose"`
	Examples      []string                `json:"examples"`
	QuestionsOnly bool                    `json:"questions_only"`
	WhenOthersAsk string                  `json:"when_others_ask,omitempty"`
	Icon          string                  `json:"icon,omitempty"`
	Functions     []OrgBotFunctionSummary `json:"functions"`
	ConnectionID  string                  `json:"connection_id,omitempty"`
	ServerName    string                  `json:"server_name,omitempty"`
	CanMaintain   bool                    `json:"can_maintain,omitempty"`
	Pinned        bool                    `json:"pinned,omitempty"`
	LastActiveAt  string                  `json:"last_active_at,omitempty"`
	Runs          []string                `json:"runs,omitempty"`
	// WorkerFor names the agent this one works for, for people who maintain it only: lists fold it under that agent.
	WorkerFor string `json:"worker_for,omitempty"`
}

// OrgSharedBotsResponse is the response of GET /api/org-agents.
type OrgSharedBotsResponse struct {
	Bots           []OrgSharedBot `json:"bots"`
	CanShareOnline bool           `json:"can_share_online"`
	UnifiedShare   bool           `json:"unified_share,omitempty"`
	OnlineAgentsV1 bool           `json:"online_agents_v1,omitempty"`
	ConnectionID   string         `json:"connection_id,omitempty"`
	ServerName     string         `json:"server_name,omitempty"`
	// UnavailableServers: a Mac signed in to several servers could not load these; the rest are listed.
	UnavailableServers []string `json:"unavailable_servers,omitempty"`
}

// OrgAgentTargetTeam is one organization Team option returned by GET /api/org-agents/targets.
type OrgAgentTargetTeam struct {
	TeamID       string `json:"team_id"`
	Name         string `json:"name"`
	MembersCount int    `json:"members_count"`
}

// OrgAgentTargetPerson is one active organization person returned by GET /api/org-agents/targets.
type OrgAgentTargetPerson struct {
	UserAvatarFields
	UserID   string `json:"user_id"`
	Name     string `json:"name"`
	Username string `json:"username,omitempty"`
}

// OrgAgentTargetsResponse is the response of GET /api/org-agents/targets.
type OrgAgentTargetsResponse struct {
	Teams        []OrgAgentTargetTeam   `json:"teams"`
	People       []OrgAgentTargetPerson `json:"people"`
	ConnectionID string                 `json:"connection_id,omitempty"`
	ServerName   string                 `json:"server_name,omitempty"`
}

// TeamSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/team.schema.json -> frontend/src/generated/team.ts.
type TeamSchema struct {
	UserAvatarFields         UserAvatarFields         `json:"user_avatar_fields"`
	AudiencePerson           TeamAudiencePerson       `json:"audience_person"`
	OrgAudienceTeam          TeamOrgAudienceTeam      `json:"org_audience_team"`
	ShareTargetKind          TeamShareTargetKind      `json:"share_target_kind"`
	ShareAccessLevel         TeamShareAccessLevel     `json:"share_access_level"`
	ShareAccessChange        TeamShareAccessChange    `json:"share_access_change"`
	AgentRulePatch           TeamAgentRulePatch       `json:"agent_rule_patch"`
	AgentRuleResponse        TeamAgentRuleResponse    `json:"agent_rule_response"`
	Overlap                  TeamOverlap              `json:"overlap"`
	PairState                TeamPairState            `json:"pair_state"`
	Audience                 TeamAudience             `json:"audience"`
	BridgeEvent              TeamBridgeEvent          `json:"bridge_event"`
	FeedItem                 TeamFeedItem             `json:"feed_item"`
	OverviewCounts           TeamOverviewCounts       `json:"overview_counts"`
	OverviewNow              TeamOverviewNow          `json:"overview_now"`
	OverviewItem             TeamOverviewItem         `json:"overview_item"`
	OverviewChat             TeamOverviewChat         `json:"overview_chat"`
	OverviewAgentTokens      TeamOverviewAgentTokens  `json:"overview_agent_tokens"`
	OverviewTokens           TeamOverviewTokens       `json:"overview_tokens"`
	OverviewPerson           TeamOverviewPerson       `json:"overview_person"`
	Overview                 TeamOverview             `json:"overview"`
	MonitorWork              TeamMonitorWork          `json:"monitor_work"`
	LiveAgent                TeamLiveAgent            `json:"live_agent"`
	LivePerson               TeamLivePerson           `json:"live_person"`
	LiveView                 TeamLiveView             `json:"live_view"`
	AdminPerson              TeamAdminPerson          `json:"admin_person"`
	MonitorConnection        TeamMonitorConnection    `json:"monitor_connection"`
	MonitorResponse          TeamMonitorResponse      `json:"monitor_response"`
	SharedPath               TeamSharedPath           `json:"shared_path"`
	Folder                   TeamFolder               `json:"folder"`
	Person                   TeamPerson               `json:"person"`
	ServerData               TeamServerData           `json:"server_data"`
	Team                     Team                     `json:"team"`
	PanelRuntime             TeamPanelRuntime         `json:"panel_runtime"`
	ReachableAgent           TeamReachableAgent       `json:"reachable_agent"`
	PanelReachableAgent      TeamPanelReachableAgent  `json:"panel_reachable_agent"`
	OnlineProject            TeamOnlineProject        `json:"online_project"`
	TabPresence              TeamTabPresence          `json:"tab_presence"`
	TabPerson                TeamTabPerson            `json:"tab_person"`
	AgentUse                 TeamAgentUse             `json:"agent_use"`
	AgentWhenOffline         TeamAgentWhenOffline     `json:"agent_when_offline"`
	TabAutomation            TeamTabAutomation        `json:"tab_automation"`
	TabSetup                 TeamTabSetup             `json:"tab_setup"`
	AgentRuns                AgentRunsResponse        `json:"agent_runs"`
	AgentRunChange           AgentRunChange           `json:"agent_run_change"`
	TabAgent                 TeamTabAgent             `json:"tab_agent"`
	SyncProgress             TeamSyncProgress         `json:"sync_progress"`
	TabSync                  TeamTabSync              `json:"tab_sync"`
	HelpLine                 TeamHelpLine             `json:"help_line"`
	TabView                  TeamTabView              `json:"tab_view"`
	CrewDashboardsTabItem    CrewDashboardsTabItem    `json:"crew_dashboards_tab_item"`
	CrewDashboardsTabFilter  CrewDashboardsTabFilter  `json:"crew_dashboards_tab_filter"`
	CrewDashboardsTabKind    CrewDashboardsTabKind    `json:"crew_dashboards_tab_kind"`
	CrewDashboardsTabEmpty   CrewDashboardsTabEmpty   `json:"crew_dashboards_tab_empty"`
	CrewDashboardsTab        CrewDashboardsTab        `json:"crew_dashboards_tab"`
	CrewShareOption          CrewShareOption          `json:"crew_share_option"`
	CrewShareChatOption      CrewShareChatOption      `json:"crew_share_chat_option"`
	CrewShareChatLevelOption CrewShareChatLevelOption `json:"crew_share_chat_level_option"`
	CrewShareAsk             CrewShareAsk             `json:"crew_share_ask"`
	CrewShareAgent           CrewShareAgent           `json:"crew_share_agent"`
	CrewShareSlackRule       CrewShareSlackRule       `json:"crew_share_slack_rule"`
	CrewShareSlack           CrewShareSlack           `json:"crew_share_slack"`
	CrewShareSharedEntry     CrewShareSharedEntry     `json:"crew_share_shared_entry"`
	CrewShareShared          CrewShareShared          `json:"crew_share_shared"`
	CrewSharePage            CrewSharePage            `json:"crew_share_page"`
	ChatPresencePerson       ChatPresencePerson       `json:"chat_presence_person"`
	ChatPresencePayload      ChatPresencePayload      `json:"chat_presence_payload"`
	PairQueuedMessage        PairQueuedMessage        `json:"pair_queued_message"`
	PairAttachment           PairAttachment           `json:"pair_attachment"`
	OrgAgentAudienceKind     OrgAgentAudienceKind     `json:"org_agent_audience_kind"`
	OrgBotFunctionSummary    OrgBotFunctionSummary    `json:"org_bot_function_summary"`
	OrgSharedBot             OrgSharedBot             `json:"org_shared_bot"`
	OrgSharedBotsResponse    OrgSharedBotsResponse    `json:"org_shared_bots_response"`
	OrgAgentTargetTeam       OrgAgentTargetTeam       `json:"org_agent_target_team"`
	OrgAgentTargetPerson     OrgAgentTargetPerson     `json:"org_agent_target_person"`
	OrgAgentTargetsResponse  OrgAgentTargetsResponse  `json:"org_agent_targets_response"`
}

// TeamTracker is one place the Team tracks work (owner, 12 Dec): set in its Ship it file, or found from the issue links
// of agents of at least two people in the last two weeks. Issue numbers show only for issues in one of these.
type TeamTracker struct {
	URL    string `json:"url"`
	Name   string `json:"name"`
	Found  bool   `json:"found,omitempty"`
	People int    `json:"people,omitempty"`
}

// TeamWhenAsk is one per-person "When <person> asks" line of an agent's limits.
type TeamWhenAsk struct {
	UserID string `json:"user_id"`
	Name   string `json:"name"`
	Line   string `json:"line"`
}
