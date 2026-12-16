package apicontract

import (
	"time"

	"github.com/invopop/jsonschema"
)

// GitFileStatus is the per-file working-tree / index change status reported by workspace-git.
type GitFileStatus string

const (
	GitFileStatusModified  GitFileStatus = "modified"
	GitFileStatusAdded     GitFileStatus = "added"
	GitFileStatusDeleted   GitFileStatus = "deleted"
	GitFileStatusRenamed   GitFileStatus = "renamed"
	GitFileStatusUntracked GitFileStatus = "untracked"
	GitFileStatusConflict  GitFileStatus = "conflict"
)

func AllGitFileStatuses() []GitFileStatus {
	return []GitFileStatus{
		GitFileStatusModified,
		GitFileStatusAdded,
		GitFileStatusDeleted,
		GitFileStatusRenamed,
		GitFileStatusUntracked,
		GitFileStatusConflict,
	}
}

func (GitFileStatus) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllGitFileStatuses()))
	for _, v := range AllGitFileStatuses() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{Title: "GitFileStatus", Type: "string", Enum: values}
}

// --- Workspace Git ---

type GitChangedFile struct {
	Path           string        `json:"path"`
	Status         GitFileStatus `json:"status"`
	Staged         bool          `json:"staged,omitempty"`
	IndexStatus    GitFileStatus `json:"index_status,omitempty"`
	WorktreeStatus GitFileStatus `json:"worktree_status,omitempty"`
}

type GitRepo struct {
	Root       string           `json:"root"`
	Branch     string           `json:"branch"`
	Detached   bool             `json:"detached,omitempty"`
	Upstream   string           `json:"upstream,omitempty"`
	Ahead      int              `json:"ahead"`
	Behind     int              `json:"behind"`
	Unpushed   int              `json:"unpushed"`
	Files      []GitChangedFile `json:"files"`
	Truncated  bool             `json:"truncated,omitempty"`
	Repository string           `json:"repository,omitempty"`
	Worktree   bool             `json:"worktree,omitempty"`
	CommitAt   int64            `json:"commit_at,omitempty"`
	Commit     string           `json:"commit,omitempty"`
	FetchedAt  int64            `json:"fetched_at,omitempty"`
	GitHubRepo string           `json:"github_repo,omitempty"`
}

type GitBranch struct {
	Name     string `json:"name"`
	Current  bool   `json:"current,omitempty"`
	Upstream string `json:"upstream,omitempty"`
	Remote   bool   `json:"remote,omitempty"`
}

type GitStash struct {
	Ref     string `json:"ref"`
	Message string `json:"message"`
	Date    string `json:"date"`
}

type GitBlameLine struct {
	Line        int    `json:"line"`
	Hash        string `json:"hash"`
	Author      string `json:"author"`
	Time        int64  `json:"time"`
	Summary     string `json:"summary"`
	Uncommitted bool   `json:"uncommitted,omitempty"`
}

type GitCommit struct {
	WebURL  string   `json:"web_url,omitempty"`
	Hash    string   `json:"hash"`
	Author  string   `json:"author"`
	Date    string   `json:"date"`
	Subject string   `json:"subject"`
	Refs    []string `json:"refs"`
}

type GitBranchFile struct {
	Path    string `json:"path"`
	Status  string `json:"status" jsonschema:"enum=added,enum=deleted,enum=modified"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Binary  bool   `json:"binary,omitempty"`
}

type GitPullRequestRef struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	Base   string `json:"base"`
}

type GitBranchCompare struct {
	Branch    string             `json:"branch"`
	Base      string             `json:"base"`
	BaseSHA   string             `json:"base_sha,omitempty"`
	HeadSHA   string             `json:"head_sha,omitempty"`
	Unpushed  int                `json:"unpushed"`
	Files     []GitBranchFile    `json:"files"`
	Truncated bool               `json:"truncated,omitempty"`
	PR        *GitPullRequestRef `json:"pr,omitempty"`
	Note      string             `json:"note,omitempty"`
}

type GitCommitDetail struct {
	Hash      string          `json:"hash"`
	Author    string          `json:"author"`
	Date      string          `json:"date"`
	Subject   string          `json:"subject"`
	Body      string          `json:"body,omitempty"`
	Parent    string          `json:"parent"`
	Merge     bool            `json:"merge,omitempty"`
	WebURL    string          `json:"web_url,omitempty"`
	Files     []GitBranchFile `json:"files"`
	Truncated bool            `json:"truncated,omitempty"`
}

// --- Worktree Scripts & Developer Tools ---

type WorktreeJob struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	State      string `json:"state" jsonschema:"enum=running,enum=done,enum=failed,enum=stopped"`
	Background bool   `json:"background"`
	Port       int    `json:"port,omitempty"`
	Ready      *bool  `json:"ready,omitempty"`
	URL        string `json:"url,omitempty"`
	Log        string `json:"log,omitempty"`
	Started    string `json:"started,omitempty"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	Output     string `json:"output,omitempty"`
	Note       string `json:"note,omitempty"`
}

type ProjectWorktreeJob struct {
	WorktreeJob
	Repo         string `json:"repo"`
	WorktreeName string `json:"worktree_name"`
	IsMain       bool   `json:"is_main,omitempty"`
}

type WorktreeLogResult struct {
	Job    *WorktreeJob `json:"job,omitempty"`
	Output string       `json:"output"`
	Lines  int          `json:"lines"`
}

type WorktreeActionInfo struct {
	Name       string `json:"name"`
	Background bool   `json:"background"`
}

type WorktreeScripts struct {
	Worktree     string               `json:"worktree,omitempty"`
	MainCheckout string               `json:"main_checkout,omitempty"`
	IsMain       bool                 `json:"is_main,omitempty"`
	File         string               `json:"file,omitempty" jsonschema:"enum=none"`
	Repository   string               `json:"repository,omitempty"`
	ReadFrom     string               `json:"read_from,omitempty"`
	Commands     string               `json:"commands,omitempty"`
	Approval     string               `json:"approval,omitempty"`
	Actions      []string             `json:"actions,omitempty"`
	Hash         string               `json:"hash,omitempty"`
	ActionList   []WorktreeActionInfo `json:"action_list,omitempty"`
	HasSetup     bool                 `json:"has_setup,omitempty"`
	HasTeardown  bool                 `json:"has_teardown,omitempty"`
	Jobs         []WorktreeJob        `json:"jobs,omitempty"`
}

type WorktreeRepo struct {
	Root       string `json:"root"`
	Name       string `json:"name"`
	HasFile    bool   `json:"has_file"`
	Commands   string `json:"commands,omitempty"`
	ReadFrom   string `json:"read_from,omitempty"`
	Hash       string `json:"hash,omitempty"`
	Approval   string `json:"approval" jsonschema:"enum=approved,enum=changed,enum=not_approved,enum=none"`
	ApprovedAt string `json:"approved_at,omitempty"`
	Approved   string `json:"approved_commands,omitempty"`
	Copies     int    `json:"copies"`
	Error      string `json:"error,omitempty"`
}

type VersionHistoryActionResult struct {
	OK                bool                  `json:"ok"`
	VersionHistory    *VersionHistoryStatus `json:"version_history,omitempty"`
	Repo              *GitRepo              `json:"repo,omitempty"`
	SkippedLargeFiles []string              `json:"skipped_large_files,omitempty"`
	BackupSynced      *bool                 `json:"backup_synced,omitempty"`
	BackupNote        string                `json:"backup_note,omitempty"`
}

type DeveloperToolsStatus struct {
	Detected         bool     `json:"detected"`
	Reason           string   `json:"reason"`
	Markers          []string `json:"markers,omitempty"`
	HasGitRepo       bool     `json:"has_git_repo"`
	HasRunningServer bool     `json:"has_running_server"`
}

// --- PR Review Posting & Chat File Review ---

type PRPostComment struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Body string `json:"body"`
}

type PRPostRequest struct {
	Repository string          `json:"repository"`
	Number     int             `json:"number"`
	Event      string          `json:"event"`
	Body       string          `json:"body"`
	Comments   []PRPostComment `json:"comments"`
}

type PRPostResult struct {
	URL          string `json:"url"`
	Event        string `json:"event"`
	LineComments int    `json:"line_comments"`
	InSummary    int    `json:"in_summary"`
	PostedAs     string `json:"posted_as,omitempty"`
}

type ChatStartMessage struct {
	Text string `json:"text"`
	At   string `json:"at,omitempty"`
}

type ChatSnapshotReference struct {
	ID        string `json:"snapshot_id"`
	Workspace string `json:"workspace_path"`
	Start     int64  `json:"start_sequence"`
	End       int64  `json:"end_sequence"`
}

type ChatReviewPoint struct {
	ChatSnapshotReference
	First      *ChatSnapshotReference `json:"first,omitempty"`
	ReviewedAt time.Time              `json:"reviewed_at"`
}

type ChatReviewSummary struct {
	Files   int `json:"files"`
	Added   int `json:"added"`
	Removed int `json:"removed"`
}

type ChatReviewAttribution struct {
	Others      []string `json:"others"`
	OthersCount int      `json:"others_count"`
	Pending     bool     `json:"pending"`
}

// --- Chat checkouts (GET /api/workspace-snapshots?op=chat_checkouts) ---

type ChatCheckoutFile struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

type CheckoutBaseState struct {
	Base          string   `json:"base"`
	Behind        int      `json:"behind"`
	Ahead         int      `json:"ahead"`
	Conflict      string   `json:"conflict,omitempty" jsonschema:"enum=would_conflict,enum=merge,enum=rebase,enum=cherry_pick"`
	ConflictFiles []string `json:"conflict_files,omitempty"`
	FetchedAt     int64    `json:"fetched_at,omitempty"`
}

type ChatCheckout struct {
	Root         string             `json:"root"`
	Name         string             `json:"name"`
	Repository   string             `json:"repository,omitempty"`
	Branch       string             `json:"branch"`
	Worktree     bool               `json:"worktree,omitempty"`
	NotCommitted int                `json:"not_committed"`
	Unpushed     int                `json:"unpushed"`
	Sync         string             `json:"sync"`
	GitHubRepo   string             `json:"github_repo,omitempty"`
	Files        []string           `json:"files"`
	FilesCount   int                `json:"files_count"`
	Changed      []ChatCheckoutFile `json:"changed"`
	Made         bool               `json:"made,omitempty"`
	BaseState    *CheckoutBaseState `json:"base_state,omitempty"`
}

type ChatCheckoutsOutside struct {
	Count int      `json:"count"`
	Paths []string `json:"paths"`
}

type OtherCheckout struct {
	Root     string `json:"root"`
	Chat     string `json:"chat,omitempty"`
	ThisChat bool   `json:"this_chat,omitempty"`
}

type ChatCheckoutsResult struct {
	Checkouts      []ChatCheckout       `json:"checkouts"`
	Outside        ChatCheckoutsOutside `json:"outside"`
	Replies        int                  `json:"replies"`
	Pending        bool                 `json:"pending"`
	GitUnavailable bool                 `json:"git_unavailable,omitempty"`
	Others         []OtherCheckout      `json:"others"`
}

// --- Chat review threads (GET/POST /api/workspace-snapshots?op=review_thread) ---

type ReviewThreadReply struct {
	Who         string    `json:"who" jsonschema:"enum=person,enum=agent"`
	By          string    `json:"by,omitempty"`
	Text        string    `json:"text"`
	At          time.Time `json:"at"`
	Status      string    `json:"status,omitempty" jsonschema:"enum=addressed,enum=asked"`
	SnapshotID  string    `json:"snapshot_id,omitempty"`
	EndSequence int64     `json:"end_sequence,omitempty"`
}

type ReviewThread struct {
	ID             string              `json:"id"`
	File           string              `json:"file"`
	RepoRoot       string              `json:"repo_root,omitempty"`
	ScopeLabel     string              `json:"scope_label,omitempty"`
	ViewKey        string              `json:"view_key,omitempty"`
	Side           string              `json:"side" jsonschema:"enum=before,enum=after"`
	StartLine      int                 `json:"start_line"`
	EndLine        int                 `json:"end_line"`
	Snippet        string              `json:"snippet,omitempty"`
	SnapshotParams map[string]string   `json:"snapshot_params,omitempty"`
	Body           string              `json:"body"`
	State          string              `json:"state" jsonschema:"enum=draft,enum=sent,enum=addressed,enum=replied,enum=resolved"`
	Replies        []ReviewThreadReply `json:"replies,omitempty"`
	CreatedBy      string              `json:"created_by,omitempty"`
	CreatedAt      time.Time           `json:"created_at"`
	UpdatedBy      string              `json:"updated_by,omitempty"`
	UpdatedAt      time.Time           `json:"updated_at"`
	Sequence       int64               `json:"sequence,omitempty"`
	SentSequence   int64               `json:"sent_sequence,omitempty"`
}

type ReviewThreadRequest struct {
	Action         string            `json:"action" jsonschema:"enum=create,enum=edit,enum=delete,enum=send,enum=resolve,enum=reopen,enum=reply"`
	ID             string            `json:"id,omitempty"`
	IDs            []string          `json:"ids,omitempty"`
	File           string            `json:"file,omitempty"`
	RepoRoot       string            `json:"repo_root,omitempty"`
	ScopeLabel     string            `json:"scope_label,omitempty"`
	ViewKey        string            `json:"view_key,omitempty"`
	Side           string            `json:"side,omitempty" jsonschema:"enum=before,enum=after"`
	StartLine      int               `json:"start_line,omitempty"`
	EndLine        int               `json:"end_line,omitempty"`
	Snippet        string            `json:"snippet,omitempty"`
	SnapshotParams map[string]string `json:"snapshot_params,omitempty"`
	Body           string            `json:"body,omitempty"`
	Text           string            `json:"text,omitempty"`
}

type ReviewThreadsResponse struct {
	Threads   []ReviewThread `json:"threads"`
	CanReview bool           `json:"can_review"`
}

// GitStatusResponse is op=status: the workspace's repositories. MoreRepos is true when the repository limit left
// some out; GitUnavailable when Git is not installed.
type GitStatusResponse struct {
	Repos          []GitRepo `json:"repos"`
	MoreRepos      bool      `json:"more_repos"`
	GitUnavailable bool      `json:"git_unavailable,omitempty"`
}

// GitDiffResponse is one file's diff (op=diff, show and branch_diff), cut off at the size limit when Truncated.
type GitDiffResponse struct {
	Diff      string `json:"diff"`
	Truncated bool   `json:"truncated"`
}

// GitBranchesResponse is op=branches.
type GitBranchesResponse struct {
	Branches []GitBranch `json:"branches"`
}

// GitStashesResponse is op=stashes.
type GitStashesResponse struct {
	Stashes []GitStash `json:"stashes"`
}

// GitBlameResponse is op=blame.
type GitBlameResponse struct {
	Lines     []GitBlameLine `json:"lines"`
	Truncated bool           `json:"truncated"`
}

// GitLogResponse is op=log.
type GitLogResponse struct {
	Commits []GitCommit `json:"commits"`
}

// WorkspaceGitSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/workspace-git.schema.json -> frontend/src/generated/workspace-git.ts.
type WorkspaceGitSchema struct {
	GitFileStatus              GitFileStatus              `json:"git_file_status"`
	GitChangedFile             GitChangedFile             `json:"git_changed_file"`
	GitRepo                    GitRepo                    `json:"git_repo"`
	GitBranch                  GitBranch                  `json:"git_branch"`
	GitStash                   GitStash                   `json:"git_stash"`
	GitBlameLine               GitBlameLine               `json:"git_blame_line"`
	GitCommit                  GitCommit                  `json:"git_commit"`
	GitBranchFile              GitBranchFile              `json:"git_branch_file"`
	GitPullRequestRef          GitPullRequestRef          `json:"git_pull_request_ref"`
	GitBranchCompare           GitBranchCompare           `json:"git_branch_compare"`
	GitCommitDetail            GitCommitDetail            `json:"git_commit_detail"`
	WorktreeJob                WorktreeJob                `json:"worktree_job"`
	ProjectWorktreeJob         ProjectWorktreeJob         `json:"project_worktree_job"`
	WorktreeLogResult          WorktreeLogResult          `json:"worktree_log_result"`
	WorktreeActionInfo         WorktreeActionInfo         `json:"worktree_action_info"`
	WorktreeScripts            WorktreeScripts            `json:"worktree_scripts"`
	WorktreeRepo               WorktreeRepo               `json:"worktree_repo"`
	VersionHistoryActionResult VersionHistoryActionResult `json:"version_history_action_result"`
	DeveloperToolsStatus       DeveloperToolsStatus       `json:"developer_tools_status"`
	PRPostComment              PRPostComment              `json:"pr_post_comment"`
	PRPostRequest              PRPostRequest              `json:"pr_post_request"`
	PRPostResult               PRPostResult               `json:"pr_post_result"`
	ChatStartMessage           ChatStartMessage           `json:"chat_start_message"`
	ChatSnapshotReference      ChatSnapshotReference      `json:"chat_snapshot_reference"`
	ChatReviewPoint            ChatReviewPoint            `json:"chat_review_point"`
	ChatReviewSummary          ChatReviewSummary          `json:"chat_review_summary"`
	ChatReviewAttribution      ChatReviewAttribution      `json:"chat_review_attribution"`
	ChatCheckoutFile           ChatCheckoutFile           `json:"chat_checkout_file"`
	CheckoutBaseState          CheckoutBaseState          `json:"checkout_base_state"`
	ChatCheckout               ChatCheckout               `json:"chat_checkout"`
	ChatCheckoutsOutside       ChatCheckoutsOutside       `json:"chat_checkouts_outside"`
	OtherCheckout              OtherCheckout              `json:"other_checkout"`
	ChatCheckoutsResult        ChatCheckoutsResult        `json:"chat_checkouts_result"`
	ReviewThreadReply          ReviewThreadReply          `json:"review_thread_reply"`
	ReviewThread               ReviewThread               `json:"review_thread"`
	ReviewThreadRequest        ReviewThreadRequest        `json:"review_thread_request"`
	ReviewThreadsResponse      ReviewThreadsResponse      `json:"review_threads_response"`
	GitStatusResponse          GitStatusResponse          `json:"git_status_response"`
	GitDiffResponse            GitDiffResponse            `json:"git_diff_response"`
	GitBranchesResponse        GitBranchesResponse        `json:"git_branches_response"`
	GitStashesResponse         GitStashesResponse         `json:"git_stashes_response"`
	GitBlameResponse           GitBlameResponse           `json:"git_blame_response"`
	GitLogResponse             GitLogResponse             `json:"git_log_response"`
}
