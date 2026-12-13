package skills

// SkillFrontmatter represents the YAML frontmatter in SKILL.md
type SkillFrontmatter struct {
	Name                   string   `yaml:"name,omitempty" json:"name,omitempty"`
	Description            string   `yaml:"description" json:"description"`
	ArgumentHint           string   `yaml:"argument-hint,omitempty" json:"argument_hint,omitempty"`
	AllowedTools           []string `yaml:"allowed-tools,omitempty" json:"allowed_tools,omitempty"`
	Model                  string   `yaml:"model,omitempty" json:"model,omitempty"`
	DisableModelInvocation bool     `yaml:"disable-model-invocation,omitempty" json:"disable_model_invocation,omitempty"`
	UserInvocable          *bool    `yaml:"user-invocable,omitempty" json:"user_invocable,omitempty"`
	Effort                 string   `yaml:"effort,omitempty" json:"effort,omitempty"`
	Context                string   `yaml:"context,omitempty" json:"context,omitempty"`
	Agent                  string   `yaml:"agent,omitempty" json:"agent,omitempty"`
}

// Skill represents a complete skill with parsed content
type Skill struct {
	CatalogSource, CatalogVersion, CatalogGuide string `json:"-"`

	Managed         bool             `json:"managed,omitempty"`
	FileManaged     bool             `json:"file_managed"`
	Builtin         bool             `json:"builtin"`
	UsedBy          []string         `json:"used_by,omitempty"`
	Frontmatter     SkillFrontmatter `json:"frontmatter"`
	Content         string           `json:"content"`              // Markdown content after frontmatter
	FolderName      string           `json:"folder_name"`          // Skill folder name
	FilePath        string           `json:"file_path"`            // Relative path in workspace
	SourceURL       string           `json:"source_url,omitempty"` // Source URL (populated from lock file)
	LockInfo        *CLILockEntry    `json:"lock_info,omitempty"`  // Version tracking from skills-lock.json
	Source          string           `json:"source,omitempty"`
	SourceType      string           `json:"source_type,omitempty"`
	ValidationError string           `json:"validation_error,omitempty"`
	// BrainSource is the record written when the skill was installed from Brain; BrainEdited says the installed files
	// have changed since.
	BrainSource string `json:"brain_source,omitempty"`
	BrainEdited bool   `json:"brain_edited,omitempty"`
	// Everywhere: the person's own skill, on all their computers (#7107). CanMove: they can change that here.
	Everywhere bool `json:"everywhere,omitempty"`
	CanMove    bool `json:"can_move,omitempty"`
}

// ImportSkillRequest represents a request to import a skill from GitHub
type ImportSkillRequest struct {
	GitHubURL   string `json:"github_url"`             // e.g., https://github.com/user/repo/tree/main/skills/my-skill
	GitHubToken string `json:"github_token,omitempty"` // Optional PAT for private repos
}

// ImportSkillResponse represents the response from importing a skill
type ImportSkillResponse struct {
	Success   bool   `json:"success"`
	SkillName string `json:"skill_name,omitempty"`
	Error     string `json:"error,omitempty"`
}

// ValidateSkillRequest represents a request to validate a skill URL
type ValidateSkillRequest struct {
	GitHubURL   string `json:"github_url"`
	GitHubToken string `json:"github_token,omitempty"` // Optional PAT for private repos
}

// ValidateSkillResponse represents the response from validating a skill URL
type ValidateSkillResponse struct {
	Valid       bool              `json:"valid"`
	Frontmatter *SkillFrontmatter `json:"frontmatter,omitempty"`
	Error       string            `json:"error,omitempty"`
	Files       []string          `json:"files,omitempty"` // List of files in the skill folder
	Exists      bool              `json:"exists"`          // True if a skill with this name already exists
}

// UpdateSkillRequest represents a request to update a skill
type UpdateSkillRequest struct {
	Content string `json:"content"` // Full SKILL.md content (frontmatter + body)
}

// ListSkillsResponse represents the response from listing skills
type ListSkillsResponse struct {
	Skills []Skill             `json:"skills"`
	Total  int                 `json:"total"`
	Usage  map[string][]string `json:"usage,omitempty"`
	// MySkills are the person's skills on all their computers that this project does not have.
	MySkills []MySkill `json:"my_skills,omitempty"`
}

// MySkill is one of the person's skills on all their computers.
type MySkill struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// GitHubFileInfo represents a file in a GitHub repository
type GitHubFileInfo struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Type        string `json:"type"` // "file" or "dir"
	DownloadURL string `json:"download_url,omitempty"`
	URL         string `json:"url,omitempty"` // API URL for directories
}

// SkillsBasePath is the base path for skills in the workspace
const SkillsBasePath = "skills"

// SkillFileName is the required file name for skill definitions
const SkillFileName = "SKILL.md"
