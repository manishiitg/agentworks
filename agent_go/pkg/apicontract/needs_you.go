package apicontract

import (
	"time"

	"github.com/invopop/jsonschema"
)

// NeedTaskFile is a file attached to a Needs-you request or Team task thread.
type NeedTaskFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int    `json:"size"`
}

// TeamNeed is a Needs-you button card pinned in a Team panel or the Needs-you tray.
type TeamNeed struct {
	ID        string         `json:"id"`
	Line      string         `json:"line"`
	Message   string         `json:"message,omitempty"`
	Link      string         `json:"link,omitempty"`
	Links     []string       `json:"links,omitempty"`
	Files     []NeedTaskFile `json:"files,omitempty"`
	Task      string         `json:"task,omitempty"`
	TaskTitle string         `json:"task_title,omitempty"`
	For       string         `json:"for"`
	ForMe     bool           `json:"for_me"`
	Buttons   []string       `json:"buttons"`
	Agent     string         `json:"agent"`
	Person    string         `json:"person"`
	Mine      bool           `json:"mine,omitempty"`
	State     string         `json:"state"`
	At        time.Time      `json:"at"`
}

// SoloNeedItem is an async Needs-you card addressed directly to a project's owner
// without requiring a Team (GET /api/needs-you).
type SoloNeedItem struct {
	ID        string         `json:"id"`
	InboxID   string         `json:"inbox_id"`
	Line      string         `json:"line"`
	Message   string         `json:"message,omitempty"`
	Link      string         `json:"link,omitempty"`
	Links     []string       `json:"links,omitempty"`
	Files     []NeedTaskFile `json:"files,omitempty"`
	For       string         `json:"for"`
	ForMe     bool           `json:"for_me"`
	Buttons   []string       `json:"buttons"`
	Agent     string         `json:"agent"`
	Person    string         `json:"person"`
	Mine      bool           `json:"mine"`
	Solo      bool           `json:"solo"`
	State     string         `json:"state"`
	At        time.Time      `json:"at"`
	ProjectID string         `json:"project_id,omitempty"`
	SessionID string         `json:"session_id,omitempty"`
	ChatKey   string         `json:"chat_key,omitempty"`
}

// NeedChooseAgentOption is one of the person's own agents offered when answering
// a Team Needs-you card with "Ask my agent".
type NeedChooseAgentOption struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
}

// NeedAnswerRequest is the body of POST /api/needs-you/{id}/answer.
type NeedAnswerRequest struct {
	Button string `json:"button,omitempty"`
	Note   string `json:"note,omitempty"`
}

// NeedAnswerResponse is the response of POST /api/needs-you/{id}/answer and
// Team work_answer.
type NeedAnswerResponse struct {
	Answer      string                  `json:"answer,omitempty"`
	Delivered   bool                    `json:"delivered,omitempty"`
	Note        string                  `json:"note,omitempty"`
	ChooseAgent []NeedChooseAgentOption `json:"choose_agent,omitempty"`
}

// ProjectTaskChase describes the lead agent's follow-up state on a project task.
type ProjectTaskChase string

const (
	ProjectTaskChaseNudged ProjectTaskChase = "nudged"
	ProjectTaskChaseStuck  ProjectTaskChase = "stuck"
)

// AllProjectTaskChases returns every valid ProjectTaskChase in deterministic order.
func AllProjectTaskChases() []ProjectTaskChase {
	return []ProjectTaskChase{
		ProjectTaskChaseNudged,
		ProjectTaskChaseStuck,
	}
}

// JSONSchema emits a named string enum for json-schema-to-typescript.
func (ProjectTaskChase) JSONSchema() *jsonschema.Schema {
	values := make([]any, 0, len(AllProjectTaskChases()))
	for _, v := range AllProjectTaskChases() {
		values = append(values, string(v))
	}
	return &jsonschema.Schema{
		Title: "ProjectTaskChase",
		Type:  "string",
		Enum:  values,
	}
}

// ProjectTaskRef is a source or linked reference on a project task.
type ProjectTaskRef struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	URL   string `json:"url,omitempty"`
	By    string `json:"by,omitempty"`
	At    int64  `json:"at"`
}

// ProjectTaskCheck is one checklist item inside a project task.
type ProjectTaskCheck struct {
	Text string `json:"text"`
	Done bool   `json:"done,omitempty"`
	By   string `json:"by,omitempty"`
	At   int64  `json:"at"`
}

// ProjectTaskEvent is one activity entry on a project task.
type ProjectTaskEvent struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	URL  string `json:"url,omitempty"`
	At   int64  `json:"at"`
}

// ProjectFeedTask is a linked agent task shown under a project feed item or task.
type ProjectFeedTask struct {
	Agent string `json:"agent"`
	Title string `json:"title"`
	State string `json:"state"`
	CLI   string `json:"cli,omitempty"`
}

// ProjectFeedMove records one step transition on a project feed item or task.
type ProjectFeedMove struct {
	At   int64  `json:"at"`
	By   string `json:"by,omitempty"`
	Step string `json:"step,omitempty"`
	Note string `json:"note,omitempty"`
}

// ProjectFeedItem is one activity row item shared by Project activity and Tasks.
type ProjectFeedItem struct {
	ID      string            `json:"id,omitempty"`
	Title   string            `json:"title"`
	Sub     string            `json:"sub,omitempty"`
	URL     string            `json:"url,omitempty"`
	At      int64             `json:"at"`
	Step    string            `json:"step,omitempty"`
	Done    bool              `json:"done,omitempty"`
	Tasks   []ProjectFeedTask `json:"tasks,omitempty"`
	History []ProjectFeedMove `json:"history,omitempty"`
}

// ProjectTaskDraftTarget binds a task's Draft to a held outbound communication call
// so 1-click Send runs approve_draft directly without asking the agent to resend (#6961).
type ProjectTaskDraftTarget struct {
	DraftID    string `json:"draft_id"`
	Source     string `json:"source"`
	Connection string `json:"connection,omitempty"`
	Tool       string `json:"tool"`
	TargetID   string `json:"target_id"`
	ThreadID   string `json:"thread_id,omitempty"`
	Label      string `json:"label,omitempty"`
}

// ProjectTask is one shared project task rendered in the Crew panel and Needs-you tray.
type ProjectTask struct {
	ProjectFeedItem
	Assignee    string                  `json:"assignee,omitempty"`
	AssigneeCLI string                  `json:"assignee_cli,omitempty"`
	Sources     []ProjectTaskRef        `json:"sources,omitempty"`
	Links       []ProjectTaskRef        `json:"links,omitempty"`
	Activity    []ProjectTaskEvent      `json:"activity,omitempty"`
	Checks      []ProjectTaskCheck      `json:"checklist,omitempty"`
	Proposed    string                  `json:"proposed,omitempty"`
	Held        bool                    `json:"held,omitempty"`
	Goal        string                  `json:"goal,omitempty"`
	GoalName    string                  `json:"goal_name,omitempty"`
	Draft       string                  `json:"draft,omitempty"`
	DraftTarget *ProjectTaskDraftTarget `json:"draft_target,omitempty"`
	Chase       ProjectTaskChase        `json:"chase,omitempty"`
	ChaseAt     int64                   `json:"chase_at,omitempty"`
	From        string                  `json:"from,omitempty"`
	Choices     []string                `json:"choices,omitempty"`
	Group       string                  `json:"group,omitempty"`
	Pinned      bool                    `json:"pinned,omitempty"`
	Due         string                  `json:"due,omitempty"`
	DoneWhen    string                  `json:"done_when,omitempty"` // the finish line the agent checks itself (owner, 16 Dec)
	Overdue     bool                    `json:"overdue,omitempty"`
	NeedsYou    string                  `json:"needs_you,omitempty"`
	Dismissed   bool                    `json:"dismissed,omitempty"`  // closed as not needed
	QuietDays   int                     `json:"quiet_days,omitempty"` // open with no update for this many days (from 7)
	Yours       bool                    `json:"yours,omitempty"`      // open work the project owner does themselves (assignee "you")
}

// ProjectTaskNeedGroup groups open project tasks that need the signed-in person
// under their owning project (GET /api/needs-you).
type ProjectTaskNeedGroup struct {
	ProjectID   string        `json:"project_id"`
	ProjectName string        `json:"project_name"`
	Lead        string        `json:"lead,omitempty"`
	NeedsCount  int           `json:"needs_count"`
	Tasks       []ProjectTask `json:"tasks"`
}

// NeedsYouListResponse is the response of GET /api/needs-you.
type NeedsYouListResponse struct {
	Needs        []SoloNeedItem         `json:"needs"`
	ProjectTasks []ProjectTaskNeedGroup `json:"project_tasks"`
}

// NeedsYouSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/needs-you.schema.json -> frontend/src/generated/needs-you.ts.
type NeedsYouSchema struct {
	TaskFile               NeedTaskFile           `json:"task_file"`
	TeamNeed               TeamNeed               `json:"team_need"`
	SoloNeedItem           SoloNeedItem           `json:"solo_need_item"`
	ChooseAgentOption      NeedChooseAgentOption  `json:"choose_agent_option"`
	AnswerRequest          NeedAnswerRequest      `json:"answer_request"`
	AnswerResponse         NeedAnswerResponse     `json:"answer_response"`
	ProjectTaskChase       ProjectTaskChase       `json:"project_task_chase"`
	ProjectTaskRef         ProjectTaskRef         `json:"project_task_ref"`
	ProjectTaskDraftTarget ProjectTaskDraftTarget `json:"project_task_draft_target"`
	ProjectTaskCheck       ProjectTaskCheck       `json:"project_task_check"`
	ProjectTaskEvent       ProjectTaskEvent       `json:"project_task_event"`
	ProjectFeedTask        ProjectFeedTask        `json:"project_feed_task"`
	ProjectFeedMove        ProjectFeedMove        `json:"project_feed_move"`
	ProjectFeedItem        ProjectFeedItem        `json:"project_feed_item"`
	ProjectTask            ProjectTask            `json:"project_task"`
	ProjectTaskNeedGroup   ProjectTaskNeedGroup   `json:"project_task_need_group"`
	ListResponse           NeedsYouListResponse   `json:"list_response"`
}
