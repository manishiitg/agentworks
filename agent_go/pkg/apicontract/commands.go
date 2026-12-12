package apicontract

// CommandFrontmatter is the parsed YAML frontmatter of a user COMMAND.md file.
type CommandFrontmatter struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Icon        string   `json:"icon,omitempty"`
	Modes       []string `json:"modes,omitempty"`
	ShowOnCard  bool     `json:"show_on_card"`
}

// UserCommand is a single user-defined slash command returned by
// GET /api/commands/{name}, POST /api/commands, and PUT /api/commands/{name}.
type UserCommand struct {
	Frontmatter CommandFrontmatter `json:"frontmatter"`
	Content     string             `json:"content"`
	FolderName  string             `json:"folder_name"`
	FilePath    string             `json:"file_path"`
}

// CreateCommandRequest is the body of POST /api/commands.
type CreateCommandRequest struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

// UpdateCommandRequest is the body of PUT /api/commands/{name}.
type UpdateCommandRequest struct {
	Content string `json:"content"`
}

// ListCommandsResponse is the response of GET /api/commands.
type ListCommandsResponse struct {
	Commands []UserCommand `json:"commands"`
	Total    int           `json:"total"`
}

// CommandsSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/commands.schema.json -> frontend/src/generated/commands.ts.
type CommandsSchema struct {
	Command       UserCommand          `json:"command"`
	CreateRequest CreateCommandRequest `json:"create_request"`
	Frontmatter   CommandFrontmatter   `json:"frontmatter"`
	ListResponse  ListCommandsResponse `json:"list_response"`
	UpdateRequest UpdateCommandRequest `json:"update_request"`
}
