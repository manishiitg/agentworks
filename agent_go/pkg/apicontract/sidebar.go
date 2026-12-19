package apicontract

import "github.com/invopop/jsonschema"

// SidebarChatLocation identifies where a side chat lives when not on the current server.
type SidebarChatLocation string

const (
	SidebarChatLocationMac SidebarChatLocation = "mac"
)

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (SidebarChatLocation) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Title: "SidebarChatLocation",
		Type:  "string",
		Enum:  []any{string(SidebarChatLocationMac)},
	}
}

// SidebarProfileID names the product profile returned by workspace navigation.
type SidebarProfileID string

const (
	SidebarProfileWork SidebarProfileID = "work"
)

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (SidebarProfileID) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Title: "SidebarProfileID",
		Type:  "string",
		Enum:  []any{string(SidebarProfileWork)},
	}
}

// SidebarProjectKind distinguishes Crews from Goal workflows in desktop inventory.
type SidebarProjectKind string

const (
	SidebarProjectKindCrew SidebarProjectKind = "crew"
	SidebarProjectKindGoal SidebarProjectKind = "goal"
)

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (SidebarProjectKind) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Title: "SidebarProjectKind",
		Type:  "string",
		Enum:  []any{string(SidebarProjectKindCrew), string(SidebarProjectKindGoal)},
	}
}

// SidebarProjectMode distinguishes Builder access from Run-only access.
type SidebarProjectMode string

const (
	SidebarProjectModeBuilder SidebarProjectMode = "builder"
	SidebarProjectModeRun     SidebarProjectMode = "run"
)

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (SidebarProjectMode) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Title: "SidebarProjectMode",
		Type:  "string",
		Enum:  []any{string(SidebarProjectModeBuilder), string(SidebarProjectModeRun)},
	}
}

// SidebarProjectLocation identifies whether a Crew lives on a Mac relay or on the server.
type SidebarProjectLocation string

const (
	SidebarProjectLocationMac    SidebarProjectLocation = "mac"
	SidebarProjectLocationServer SidebarProjectLocation = "server"
)

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (SidebarProjectLocation) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Title: "SidebarProjectLocation",
		Type:  "string",
		Enum:  []any{string(SidebarProjectLocationMac), string(SidebarProjectLocationServer)},
	}
}

// SidebarProjectWhere identifies where a Team member's own agents for a shared Crew run.
type SidebarProjectWhere string

const (
	SidebarProjectWhereMac SidebarProjectWhere = "mac"
	SidebarProjectWhereWeb SidebarProjectWhere = "web"
)

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (SidebarProjectWhere) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Title: "SidebarProjectWhere",
		Type:  "string",
		Enum:  []any{string(SidebarProjectWhereMac), string(SidebarProjectWhereWeb)},
	}
}

// SidebarMacStateValue is the reported activity state of a Mac-hosted Crew.
type SidebarMacStateValue string

const (
	SidebarMacStateIdle    SidebarMacStateValue = "idle"
	SidebarMacStateWaiting SidebarMacStateValue = "waiting"
	SidebarMacStateWorking SidebarMacStateValue = "working"
)

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (SidebarMacStateValue) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Title: "SidebarMacStateValue",
		Type:  "string",
		Enum:  []any{string(SidebarMacStateIdle), string(SidebarMacStateWaiting), string(SidebarMacStateWorking)},
	}
}

// DesktopInventoryStatus reports the reachability of a desktop connection's project inventory.
type DesktopInventoryStatus string

const (
	DesktopInventoryConnected   DesktopInventoryStatus = "connected"
	DesktopInventorySignIn      DesktopInventoryStatus = "sign_in"
	DesktopInventoryUnavailable DesktopInventoryStatus = "unavailable"
)

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (DesktopInventoryStatus) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Title: "DesktopInventoryStatus",
		Type:  "string",
		Enum:  []any{string(DesktopInventoryConnected), string(DesktopInventorySignIn), string(DesktopInventoryUnavailable)},
	}
}

// AgentGroupOp names an edit operation on a person's left-menu agent groups.
type AgentGroupOp string

const (
	AgentGroupOpMove      AgentGroupOp = "move"
	AgentGroupOpMoveUnder AgentGroupOp = "move_under"
	AgentGroupOpNew       AgentGroupOp = "new"
	AgentGroupOpRename    AgentGroupOp = "rename"
	AgentGroupOpUngroup   AgentGroupOp = "ungroup"
)

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (AgentGroupOp) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Title: "AgentGroupOp",
		Type:  "string",
		Enum:  []any{string(AgentGroupOpMove), string(AgentGroupOpMoveUnder), string(AgentGroupOpNew), string(AgentGroupOpRename), string(AgentGroupOpUngroup)},
	}
}

// SidebarMessagePreview carries the latest redacted message excerpt and timestamp for an agent row.
type SidebarMessagePreview struct {
	Title         string `json:"title,omitempty"`
	Typing        bool   `json:"typing,omitempty"`
	LastMessage   string `json:"last_message,omitempty"`
	LastMessageAt string `json:"last_message_at,omitempty"`
}

// SidebarWorkContext is one compact live work item (repo, branch, issue, PR, CI) for an active agent.
type SidebarWorkContext struct {
	Repo     string `json:"repo,omitempty"`
	Branch   string `json:"branch,omitempty"`
	IssueRef string `json:"issue_ref,omitempty"`
	IssueURL string `json:"issue_url,omitempty"`
	// TeamIssue: the issue is in the tracker this Team agreed on. Only then do screens show its number.
	TeamIssue bool   `json:"team_issue,omitempty"`
	PRNumber  int    `json:"pr_number,omitempty"`
	PRTitle   string `json:"pr_title,omitempty"`
	PRState   string `json:"pr_state,omitempty"`
	PRURL     string `json:"pr_url,omitempty"`
	CIState   string `json:"ci_state,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// SidebarWorkFileSet is an ephemeral snapshot of one active non-default checkout's changed files.
type SidebarWorkFileSet struct {
	Repo      string   `json:"repo"`
	Branch    string   `json:"branch"`
	Files     []string `json:"files,omitempty"`
	UpdatedAt string   `json:"updated_at,omitempty"`
}

// SidebarAgent is one open side tab of a Code or Crew project as returned by
// GET/POST /api/agent-profiles/{id}/side-chats.
type SidebarAgent struct {
	// Icon is an online agent's own icon: one emoji or a small data: picture (#9057).
	Icon             string `json:"icon,omitempty"`
	ContinuedFromMac string `json:"continued_from_mac,omitempty"`
	// ContinuedOnline names the online agent this Mac chat continued as: siblings, not a worker (#8053).
	ContinuedOnline string `json:"continued_online,omitempty"`
	TeamNewInTeam   *bool  `json:"team_new_in_team,omitempty"`
	SidebarMessagePreview
	WorkContext     *SidebarWorkContext  `json:"work_context,omitempty"`
	WorkFiles       []SidebarWorkFileSet `json:"work_files,omitempty"`
	ChatLocation    SidebarChatLocation  `json:"chat_location,omitempty"`
	TabOwnerID      string               `json:"tab_owner_id,omitempty"`
	TabOwnerName    string               `json:"tab_owner_name,omitempty"`
	CanWrite        bool                 `json:"can_write"`
	// CoOwnerRead marks another online project builder's direct chat readable view-only without Pair (#8491).
	CoOwnerRead     bool                 `json:"co_owner_read,omitempty"`
	ConversationKey string               `json:"conversation_key"`
	ConversationID  string               `json:"conversation_id,omitempty"`
	SessionID       string               `json:"session_id"`
	Name            string               `json:"name"`
	Source          string               `json:"source,omitempty"`
	AgentID         string               `json:"agent_id,omitempty"`
	Provider        string               `json:"provider,omitempty"`
	ModelID         string               `json:"model_id,omitempty"`
	ConnectionID    string               `json:"connection_id,omitempty"`
	Position        int                  `json:"position,omitempty"`
	Pinned          bool                 `json:"pinned"`
	Purpose         string               `json:"purpose,omitempty"`
	Examples        []string             `json:"examples,omitempty"`
	HasInstructions bool                 `json:"has_instructions,omitempty"`
	ForkedFrom      string               `json:"forked_from,omitempty"`
	Worker          bool                 `json:"worker,omitempty"` // its questions go to forked_from, not the person
	IsDefaultAgent  bool                 `json:"is_default_agent,omitempty"`
	OnYourMac       bool                 `json:"on_your_mac,omitempty"`
	// MachineName is the SSH machine a Mac project's chat runs on; its Mac passes it on (#6758).
	MachineName string `json:"machine_name,omitempty"`
	// OnlineProject is the Team's online project this person's chat runs in, listed with their Mac project's own (#6758).
	OnlineProject *SidebarOnlineProject `json:"online_project,omitempty"`
}

// SidebarOnlineProject names a server project whose chats list inside a Mac project.
type SidebarOnlineProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Space is "team" for a Team online project and "mine" for the person's own online space (#7878).
	Space string `json:"space,omitempty"`
}

// AgentGroupEdit describes one mutation to a person's left-menu agent groups.
type AgentGroupEdit struct {
	Op         AgentGroupOp `json:"op"`
	Key        string       `json:"key,omitempty"`
	Group      string       `json:"group,omitempty"`
	Name       string       `json:"name,omitempty"`
	MakeWorker bool         `json:"make_worker,omitempty"`
}

// AgentGroupEditRequest is the POST body for /api/agent-profiles/{id}/side-chats/groups.
type AgentGroupEditRequest struct {
	AgentGroupEdit
	ProjectID string `json:"project_id"`
}

// AgentGroupMoveSkipped names one agent that stayed in a group during move_under and why.
type AgentGroupMoveSkipped struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

// AgentGroupsResponse is the response of GET/POST /api/agent-profiles/{id}/side-chats/groups.
type AgentGroupsResponse struct {
	Groups  map[string]string       `json:"groups"`
	Moved   []string                `json:"moved,omitempty"`
	Skipped []AgentGroupMoveSkipped `json:"skipped,omitempty"`
}

// SidebarMacInfo identifies the machine hosting a relayed Crew.
type SidebarMacInfo struct {
	DeviceID    string `json:"device_id"`
	Name        string `json:"name"`
	MachineKind string `json:"machine_kind,omitempty"`
	Online      bool   `json:"online"`
	LastSeen    string `json:"last_seen,omitempty"`
}

// SidebarMacCrewState is the last state reported by a Mac-hosted Crew.
type SidebarMacCrewState struct {
	State    SidebarMacStateValue `json:"state"`
	LastLine string               `json:"last_line,omitempty"`
	At       string               `json:"at,omitempty"`
}

// WorkspaceNavigationItem is one Crew row returned by POST /api/workspaces {"action":"list","detail":"navigation"}.
type WorkspaceNavigationItem struct {
	WorkspaceID   string                 `json:"workspace_id"`
	ID            string                 `json:"id"`
	ProfileID     SidebarProfileID       `json:"profile_id"`
	Name          string                 `json:"name"`
	Icon          string                 `json:"icon,omitempty"`
	OwnedByCaller bool                   `json:"owned_by_caller"`
	OwnerName     string                 `json:"owner_name,omitempty"`
	SharedLine    string                 `json:"shared_line,omitempty"`
	Mode          SidebarProjectMode     `json:"mode"`
	Role          string                 `json:"role,omitempty"`
	WorkspacePath string                 `json:"workspace_path,omitempty"`
	Aliases       []string               `json:"aliases,omitempty"`
	Location      SidebarProjectLocation `json:"location,omitempty"`
	Where         SidebarProjectWhere    `json:"where,omitempty"`
	SharedAgents  int                    `json:"shared_agents,omitempty"`
	Mac           *SidebarMacInfo        `json:"mac,omitempty"`
	State         *SidebarMacCrewState   `json:"state,omitempty"`
	TeamLive      *TeamLiveView          `json:"team_live,omitempty"`
	// Folder is where the project's files are on this computer, on the full list in local mode (#6754).
	Folder string `json:"folder,omitempty"`
}

// WorkspaceNavigationResponse is the response of POST /api/workspaces {"action":"list","detail":"navigation"}.
type WorkspaceNavigationResponse struct {
	Workspaces []WorkspaceNavigationItem `json:"workspaces"`
}

// DesktopProject is one project row returned by GET /api/desktop-connections/{id}/inventory.
type DesktopProject struct {
	TeamLive      *TeamLiveView          `json:"team_live,omitempty"`
	OwnedByCaller *bool                  `json:"owned_by_caller,omitempty"`
	OwnerName     string                 `json:"owner_name,omitempty"`
	SharedLine    string                 `json:"shared_line,omitempty"`
	Icon          string                 `json:"icon,omitempty"`
	ID            string                 `json:"id"`
	Name          string                 `json:"name"`
	Kind          SidebarProjectKind     `json:"kind"`
	Mode          SidebarProjectMode     `json:"mode,omitempty"`
	Role          string                 `json:"role,omitempty"`
	Location      SidebarProjectLocation `json:"location,omitempty"`
	Mac           *SidebarMacInfo        `json:"mac,omitempty"`
	// ListedIn is this computer's project whose list already shows this project's chats (#6751): the left menu
	// leaves the row out; the Projects page keeps it.
	ListedIn string `json:"listed_in,omitempty"`
}

// DesktopInventoryResponse is the response of GET /api/desktop-connections/{id}/inventory.
type DesktopInventoryResponse struct {
	Status   DesktopInventoryStatus `json:"status"`
	Projects []DesktopProject       `json:"projects"`
}

// SidebarSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/sidebar.schema.json -> frontend/src/generated/sidebar.ts.
type SidebarSchema struct {
	Agent                       SidebarAgent                `json:"agent"`
	MessagePreview              SidebarMessagePreview       `json:"message_preview"`
	WorkContext                 SidebarWorkContext          `json:"work_context"`
	WorkFileSet                 SidebarWorkFileSet          `json:"work_file_set"`
	AgentGroupEdit              AgentGroupEdit              `json:"agent_group_edit"`
	AgentGroupEditRequest       AgentGroupEditRequest       `json:"agent_group_edit_request"`
	AgentGroupsResponse         AgentGroupsResponse         `json:"agent_groups_response"`
	MacInfo                     SidebarMacInfo              `json:"mac_info"`
	MacCrewState                SidebarMacCrewState         `json:"mac_crew_state"`
	WorkspaceNavigationItem     WorkspaceNavigationItem     `json:"workspace_navigation_item"`
	WorkspaceNavigationResponse WorkspaceNavigationResponse `json:"workspace_navigation_response"`
	DesktopProject              DesktopProject              `json:"desktop_project"`
	DesktopInventoryResponse    DesktopInventoryResponse    `json:"desktop_inventory_response"`
}
