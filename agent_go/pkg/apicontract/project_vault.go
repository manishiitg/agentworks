package apicontract

import "github.com/invopop/jsonschema"

// VaultItemKind classifies an item shown in a project's Vault panel.
type VaultItemKind string

const (
	VaultItemKindMCP          VaultItemKind = "mcp"
	VaultItemKindSharedSecret VaultItemKind = "shared_secret"
	VaultItemKindGoogle       VaultItemKind = "google"
	VaultItemKindSlack        VaultItemKind = "slack"
	VaultItemKindComputer     VaultItemKind = "computer"
)

func AllVaultItemKinds() []VaultItemKind {
	return []VaultItemKind{
		VaultItemKindMCP,
		VaultItemKindSharedSecret,
		VaultItemKindGoogle,
		VaultItemKindSlack,
		VaultItemKindComputer,
	}
}

func (VaultItemKind) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllVaultItemKinds()))
	for _, v := range AllVaultItemKinds() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "VaultItemKind", Type: "string", Enum: values}
}

// VaultItemLocation reports where a Vault item or project runs.
type VaultItemLocation string

const (
	VaultItemLocationMac    VaultItemLocation = "mac"
	VaultItemLocationServer VaultItemLocation = "server"
)

func AllVaultItemLocations() []VaultItemLocation {
	return []VaultItemLocation{
		VaultItemLocationMac,
		VaultItemLocationServer,
	}
}

func (VaultItemLocation) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllVaultItemLocations()))
	for _, v := range AllVaultItemLocations() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "VaultItemLocation", Type: "string", Enum: values}
}

// VaultItemStatus is the connection or storage status of a ProjectVaultItem.
type VaultItemStatus string

const (
	VaultItemStatusConnected      VaultItemStatus = "connected"
	VaultItemStatusNeedsAttention VaultItemStatus = "needs_attention"
	VaultItemStatusStored         VaultItemStatus = "stored"
	VaultItemStatusOnline         VaultItemStatus = "online"
	VaultItemStatusOffline        VaultItemStatus = "offline"
)

func AllVaultItemStatuses() []VaultItemStatus {
	return []VaultItemStatus{
		VaultItemStatusConnected,
		VaultItemStatusNeedsAttention,
		VaultItemStatusStored,
		VaultItemStatusOnline,
		VaultItemStatusOffline,
	}
}

func (VaultItemStatus) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllVaultItemStatuses()))
	for _, v := range AllVaultItemStatuses() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "VaultItemStatus", Type: "string", Enum: values}
}

// ProjectVaultRole is the caller's server-decided role on a project.
type ProjectVaultRole string

const (
	ProjectVaultRoleOwner   ProjectVaultRole = "owner"
	ProjectVaultRoleCoOwner ProjectVaultRole = "co_owner"
	ProjectVaultRoleUser    ProjectVaultRole = "user"
	ProjectVaultRoleReader  ProjectVaultRole = "reader"
	ProjectVaultRoleNone    ProjectVaultRole = "none"
	ProjectVaultRoleEmpty   ProjectVaultRole = ""
)

func AllProjectVaultRoles() []ProjectVaultRole {
	return []ProjectVaultRole{
		ProjectVaultRoleOwner,
		ProjectVaultRoleCoOwner,
		ProjectVaultRoleUser,
		ProjectVaultRoleReader,
		ProjectVaultRoleNone,
		ProjectVaultRoleEmpty,
	}
}

func (ProjectVaultRole) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllProjectVaultRoles()))
	for _, v := range AllProjectVaultRoles() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "ProjectVaultRole", Type: "string", Enum: values}
}

// ProjectVaultItem is a single app, key, account, or device entry in ProjectVaultGroup.
type ProjectVaultItem struct {
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	Kind                VaultItemKind     `json:"kind"`
	Provider            string            `json:"provider,omitempty"`
	AccountEmail        string            `json:"account_email,omitempty"`
	App                 string            `json:"app,omitempty"`
	Owner               string            `json:"owner,omitempty"`
	Source              string            `json:"source,omitempty"`
	Location            VaultItemLocation `json:"location,omitempty"`
	SignIn              bool              `json:"sign_in,omitempty"`
	Status              VaultItemStatus   `json:"status"`
	Selected            bool              `json:"selected"`
	CanSelect           bool              `json:"can_select"`
	CanReveal           bool              `json:"can_reveal,omitempty"`
	CanRemove           bool              `json:"can_remove,omitempty"`
	CanCopyToProject    bool              `json:"can_copy_to_project,omitempty"`
	OverriddenByProject bool              `json:"overridden_by_project,omitempty"`
	UsedIn              []string          `json:"used_in,omitempty"`
	Everywhere          bool              `json:"everywhere,omitempty"`
	CanMove             bool              `json:"can_move,omitempty"`
}

// ProjectVaultGroup is a section of items in ProjectVaultInventory.
type ProjectVaultGroup struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	Sharing   string             `json:"sharing"`
	Project   bool               `json:"project"`
	Collapsed bool               `json:"collapsed,omitempty"`
	Items     []ProjectVaultItem `json:"items"`
}

// ProjectVaultInventory is the server-decided Vault snapshot for a project.
type ProjectVaultInventory struct {
	Vaults              []ProjectVaultGroup `json:"vaults"`
	Notices             []string            `json:"notices"`
	Servers             []string            `json:"selected_servers"`
	UseAllVaultApps     bool                `json:"use_all_vault_apps"`
	Shared              []string            `json:"selected_global_secret_names"`
	ProjectPlace        VaultItemLocation   `json:"project_place,omitempty"`
	CrewID              string              `json:"crew_id,omitempty"`
	ProjectVaultMode    bool                `json:"project_vault_mode,omitempty"`
	CanEditProjectVault bool                `json:"can_edit_project_vault,omitempty"`
	Role                ProjectVaultRole    `json:"role,omitempty"`
}

// ProjectVaultSchema is the root schema container for project-vault.schema.json.
type ProjectVaultSchema struct {
	ItemKind     VaultItemKind         `json:"item_kind"`
	ItemLocation VaultItemLocation     `json:"item_location"`
	ItemStatus   VaultItemStatus       `json:"item_status"`
	Role         ProjectVaultRole      `json:"role"`
	Item         ProjectVaultItem      `json:"item"`
	Group        ProjectVaultGroup     `json:"group"`
	Inventory    ProjectVaultInventory `json:"inventory"`
}
