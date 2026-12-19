package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	virtualtools "github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/virtual-tools"
	storeEvents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	todo_creation_human "github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/agents/workflow/step_based_workflow"
)

// Crew functions (PLAT-841): a Crew or workflow declares typed functions in
// <target>/functions.json; other Crews and workflows call them with
// project_functions_call (or a generated per-function tool). Arguments and results
// are validated against the declared schemas. A call rides the existing
// internal-trigger binding (see trigger_link_tools.go), so it gets the same
// durable run and notification paths as any internal trigger. Each function
// has a fresh isolated conversation and output folder; admission never queues.

const (
	crewFunctionsFileName          = "functions.json"
	crewFunctionMaxDepth           = 4
	crewFunctionChainBudget        = 20
	crewFunctionProgressKeep       = 10
	crewFunctionEvent              = "agentworks.function_call"
	crewFunctionToolCategory       = "crew_function_tools"
	crewFunctionActivityTextLimit  = 600
	crewFunctionActivityEventsScan = 80
)

// crewFunctionFastWait is the longest project_functions_call will wait for a result
// (wait_seconds) before returning {status:"running"} and notifying later.
// The default is no wait: functions are agentic and usually take minutes,
// and a caller whose request is cut short (a shell curl with its own
// timeout) never saw the call_id and called again (server A 2026-09-27). A var for
// tests.
var crewFunctionFastWait = 120 * time.Second

// crewFunctionWait reads project_functions_call's optional wait_seconds, capped at
// crewFunctionFastWait; absent means return at once.
func crewFunctionWait(raw interface{}) time.Duration {
	var seconds float64
	switch value := raw.(type) {
	case float64:
		seconds = value
	case int:
		seconds = float64(value)
	case json.Number:
		seconds, _ = value.Float64()
	}
	if seconds <= 0 {
		return 0
	}
	wait := time.Duration(seconds * float64(time.Second))
	if wait > crewFunctionFastWait {
		return crewFunctionFastWait
	}
	return wait
}

var crewFunctionNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)

type crewFunction struct {
	publication  *publishedProject
	Name         string                 `json:"name"`
	Description  string                 `json:"description,omitempty"`
	InputSchema  map[string]interface{} `json:"input_schema,omitempty"`
	ResultSchema map[string]interface{} `json:"result_schema,omitempty"`
	Instructions string                 `json:"instructions,omitempty"`
	CreatedBy    string                 `json:"created_by,omitempty"`
	CreatedAt    time.Time              `json:"created_at"`
	UpdatedAt    time.Time              `json:"updated_at"`
	// TriggerID is set on a workflow function: the function trigger it runs.
	TriggerID string `json:"trigger_id,omitempty"`
	// Execution is where a Crew function runs (owner, 2026-10-19): "tab" (the default, also when empty) is its own
	// named tab that keeps earlier calls' history; "new" is a new chat for every call.
	Execution string `json:"execution,omitempty"`
	// Agent names the tab for "tab" execution; empty uses the function's name. Functions naming one agent share it.
	Agent string `json:"agent,omitempty"`
	// RequireApproval pauses calls from non-maintainers and asks maintainers via Needs you before running.
	RequireApproval bool `json:"require_approval,omitempty"`
}

// crewFunctionExecutionHelp and crewFunctionAgentHelp describe where a Crew function runs, for every authoring tool.
const (
	crewFunctionExecutionHelp = `Where calls run. "tab" (default): the function's own named tab, which keeps earlier calls' history; calls take turns. "new": a new chat for every call. A shared tab lets one caller's input steer later calls there, so use "new" for functions that take untrusted or private input.`
	crewFunctionAgentHelp     = "Optional tab name for execution tab; empty uses the function's name. Functions with the same agent share one tab."
)

// crewFunctionTabPrefix keeps function tabs apart from the person's own tabs and Crew-step agents, so a function never
// runs in a chat someone types in. Agent slugs are [a-z0-9-] only, so no agent name can produce the dot.
const crewFunctionTabPrefix = "fn."

// crewFunctionTabKey is a function's own tab (fn.<name>). It is the owner's agent: a function is how everyone else uses
// a Crew, so the Team never lists, shares or lets anyone message that tab (owner, 7 Nov). A Mac has no functions
// (#4078): there an fn. tab is an ordinary agent tab.
func crewFunctionTabKey(key string) bool {
	if IsLocalMode() {
		return false
	}
	_, id, ok := strings.Cut(strings.TrimSpace(key), codeChatSideMarker)
	return ok && strings.HasPrefix(id, crewFunctionTabPrefix)
}

// tabName is the tab a call of this Crew function runs in, or "" for a fresh chat per call.
func (fn crewFunction) tabName() string {
	if strings.EqualFold(strings.TrimSpace(fn.Execution), runDestinationNew) {
		return ""
	}
	return firstNonEmptyTrimmed(fn.Agent, fn.Name)
}

// crewFunctionRoot is the physical folder holding a target's functions. A
// Crew the requester owns may be addressed by its logical Chats/... path;
// store under the owner's physical tree so every caller sees one file.
func crewFunctionRoot(ctx context.Context, target triggerTarget) string {
	root := strings.TrimSuffix(strings.TrimSpace(target.Path), "/")
	if target.Kind == triggerCallerCrew {
		return agentProfileRuntimeWorkspace(target.ownerOr(GetUserIDFromContext(ctx)), root)
	}
	return root
}

func crewFunctionsPath(ctx context.Context, target triggerTarget) string {
	return crewFunctionRoot(ctx, target) + "/" + crewFunctionsFileName
}

func readCrewFunctionSource(ctx context.Context, target triggerTarget, publication *publishedProject) ([]crewFunction, error) {
	file := crewFunctionsPath(ctx, target)
	if publication != nil {
		file = publication.sourceRoot() + "/" + crewFunctionsFileName
	}
	raw, exists, err := readFileFromWorkspace(contextWithoutPublication(ctx), file)
	if err != nil {
		return nil, fmt.Errorf("read functions of %s %q: %w", target.Kind, target.Label, err)
	}
	if !exists || strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var doc projectFunctionsDocument
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, fmt.Errorf("read project functions: %w", err)
	}
	out := []crewFunction{}
	for _, record := range doc.Functions {
		if !record.Enabled || record.InputMapping != nil {
			continue
		}
		fn, err := crewFunctionExecutionView(record)
		if err != nil {
			return nil, err
		}
		fn.publication = publication
		out = append(out, fn)
	}
	return out, nil
}

func readCrewFunctions(ctx context.Context, target triggerTarget) ([]crewFunction, error) {
	root := crewFunctionRoot(ctx, target)
	publication, err := readPublishedProject(ctx, root)
	if err != nil {
		return nil, err
	}
	own, err := readCrewFunctionSource(ctx, target, publication)
	if err != nil {
		return nil, err
	}
	if pinned, _ := ctx.Value(publicationExecutionKey{}).(*publishedProject); pinned != nil && canonicalCrewWorkspaceRoot(pinned.Root) == canonicalCrewWorkspaceRoot(root) && pinned.AgentID != "" {
		return own, nil
	}
	if target.Kind != triggerCallerCrew {
		return own, nil
	}
	agents, err := publishedAgents(ctx, root)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, fn := range own {
		names[fn.Name] = true
	}
	for _, p := range agents {
		if p.AgentID == "" {
			continue
		}
		fns, err := readCrewFunctionSource(ctx, target, &p)
		if err != nil {
			return nil, err
		}
		for _, fn := range fns {
			if names[fn.Name] {
				return nil, fmt.Errorf("Two published agents declare function %q. Rename it at its source and publish again.", fn.Name)
			}
			names[fn.Name] = true
			own = append(own, fn)
		}
	}
	return own, nil
}

func writeCrewFunctions(ctx context.Context, target triggerTarget, functions []crewFunction) error {
	// Agent definitions remain owned by their publication. Ordinary Crew
	// authoring may change its own functions without copying imported ones.
	existing, err := readCrewFunctions(ctx, target)
	if err != nil {
		return err
	}
	imported := map[string]crewFunction{}
	for _, fn := range existing {
		if fn.publication != nil && fn.publication.AgentID != "" {
			imported[fn.Name] = fn
		}
	}
	kept := make([]crewFunction, 0, len(functions))
	for _, fn := range functions {
		if original, ok := imported[fn.Name]; ok {
			before, _ := json.Marshal(original)
			after, _ := json.Marshal(fn)
			if string(before) != string(after) {
				return fmt.Errorf("Function %q belongs to a published agent. Change its source and publish again.", fn.Name)
			}
			delete(imported, fn.Name)
			continue
		}
		kept = append(kept, fn)
	}
	if len(imported) > 0 {
		return fmt.Errorf("Remove a published function at its source and publish again.")
	}
	functions = kept

	sort.Slice(functions, func(i, j int) bool { return functions[i].Name < functions[j].Name })
	root := crewFunctionRoot(ctx, target)
	records, err := readProjectFunctionDefinitions(ctx, root)
	if err != nil {
		return err
	}
	replaced := map[string]bool{}
	for _, fn := range functions {
		replaced[fn.Name] = true
	}
	keptBindings := []projectFunctionDefinition{}
	for _, record := range records {
		// The authoring list contains callable functions only. Its omissions
		// cannot delete disabled definitions (PLAT-871); an explicit upsert of
		// the same name replaces the saved definition instead of duplicating it.
		if record.InputMapping != nil || (!record.Enabled && !replaced[record.Name]) {
			keptBindings = append(keptBindings, record)
		}
	}
	for _, fn := range functions {
		record, err := crewFunctionDefinition(root, fn)
		if err != nil {
			return err
		}
		keptBindings = append(keptBindings, record)
	}
	return writeProjectFunctionDefinitions(ctx, root, keptBindings)
}

// crewFunctionSpec is one function definition as its author sends it. The
// project_functions_define tool and the external Crew authoring tools share it, so
// both apply the same checks.
type crewFunctionSpec struct {
	Name         string                 `json:"name"`
	Description  string                 `json:"description"`
	Instructions string                 `json:"instructions"`
	InputSchema  map[string]interface{} `json:"input_schema,omitempty"`
	ResultSchema map[string]interface{} `json:"result_schema,omitempty"`
	Execution       string                 `json:"execution,omitempty"`
	Agent           string                 `json:"agent,omitempty"`
	RequireApproval bool                   `json:"require_approval,omitempty"`
}

func (spec crewFunctionSpec) normalized() crewFunctionSpec {
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Execution = strings.ToLower(strings.TrimSpace(spec.Execution))
	spec.Agent = strings.Join(strings.Fields(spec.Agent), " ")
	spec.Description = strings.TrimSpace(spec.Description)
	spec.Instructions = strings.TrimSpace(spec.Instructions)
	return spec
}

func (spec crewFunctionSpec) validate() error {
	if !crewFunctionNamePattern.MatchString(spec.Name) {
		return fmt.Errorf("name must be snake_case: a lowercase letter, then lowercase letters, digits or _ (max 48)")
	}
	if spec.Description == "" || spec.Instructions == "" {
		return fmt.Errorf("description and instructions are required")
	}
	if spec.Execution != "" && spec.Execution != "tab" && spec.Execution != runDestinationNew {
		return fmt.Errorf(`execution is "tab" (its own named tab, the default) or "new" (a new chat for every call)`)
	}
	if len([]rune(spec.Agent)) > productAgentNameMaxRunes || (spec.Agent != "" && crewAgentChatID(spec.Agent) == "") {
		return fmt.Errorf("agent must be a short tab name with letters or digits")
	}
	if len(spec.InputSchema) > 0 && spec.InputSchema["type"] != "object" {
		return fmt.Errorf("input_schema must have type object (named arguments)")
	}
	if err := checkCrewFunctionSchema(spec.InputSchema, "input_schema"); err != nil {
		return err
	}
	return checkCrewFunctionSchema(spec.ResultSchema, "result_schema")
}

// upsertCrewFunction declares a validated spec, updating a same-named
// function in place (keeping its creator and creation time).
func upsertCrewFunction(functions []crewFunction, spec crewFunctionSpec, creator string, now time.Time) ([]crewFunction, bool) {
	for i := range functions {
		if functions[i].Name == spec.Name {
			functions[i].Description, functions[i].Instructions = spec.Description, spec.Instructions
			functions[i].InputSchema, functions[i].ResultSchema, functions[i].UpdatedAt = spec.InputSchema, spec.ResultSchema, now
			functions[i].Execution, functions[i].Agent, functions[i].RequireApproval = spec.Execution, spec.Agent, spec.RequireApproval
			return functions, true
		}
	}
	return append(functions, crewFunction{Name: spec.Name, Description: spec.Description, Instructions: spec.Instructions, InputSchema: spec.InputSchema, ResultSchema: spec.ResultSchema, Execution: spec.Execution, Agent: spec.Agent, RequireApproval: spec.RequireApproval, CreatedBy: creator, CreatedAt: now, UpdatedAt: now}), false
}

// crewFunctionAskName is the implicit function every Crew
// offers: a free-text question answered by the target's final reply, over
// the standard inbound trigger. A declared function of the same name wins.
const crewFunctionAskName = "ask"

func defaultAskCrewFunction() crewFunction {
	return crewFunction{
		Name:        crewFunctionAskName,
		Description: "Ask this project anything in free text; the answer is its final reply. Available on every project without setup.",
		InputSchema: map[string]interface{}{"type": "object", "required": []interface{}{"message"}, "properties": map[string]interface{}{
			"message": map[string]interface{}{"type": "string", "description": "Self-contained question or task; the target does not see this conversation."},
		}},
		ResultSchema: map[string]interface{}{"type": "object", "required": []interface{}{"answer"}, "properties": map[string]interface{}{
			"answer": map[string]interface{}{"type": "string"},
		}},
		Instructions: "Answer the caller's message. Your final reply is returned to the caller as the answer.",
		CreatedBy:    "platform (default)",
	}
}

// callableFunctions is what a target offers callers. A Crew offers its
// declared functions. A workflow offers its function triggers. Conversational
// asks use explicit agent messages and are never offered as implicit functions.
func callableFunctions(ctx context.Context, target triggerTarget) ([]crewFunction, error) {
	if target.Kind == triggerCallerWorkflow {
		manifest, exists, err := ReadWorkflowManifest(ctx, target.Path)
		if err != nil || !exists || manifest == nil {
			return nil, fmt.Errorf("workflow %q is unavailable", target.Label)
		}
		return workflowFunctions(manifest), nil
	}
	functions, err := readCrewFunctions(ctx, target)
	if err != nil {
		return nil, err
	}
	return functions, nil
}

// offeredCrewFunctions contains only owner-declared functions. Conversational
// messaging is a separate capability, so toggling it never hides functions.
func offeredCrewFunctions(_ context.Context, _ triggerTarget, functions []crewFunction) []crewFunction {
	return functions
}

// errWorkflowFunctionsAreTriggers refuses define/project_functions_delete on a
// workflow: its functions are function triggers owned by its Crew.
func errWorkflowFunctionsAreTriggers(target triggerTarget) error {
	return fmt.Errorf("workflow %q defines its functions as function triggers in its workflow (manage_workflow_webhook kind=function: a route plus typed inputs bound to workflow variables); ask the project's chat to add or change one", target.Label)
}

func findCrewFunction(functions []crewFunction, name string) (crewFunction, bool) {
	for _, fn := range functions {
		if fn.Name == strings.TrimSpace(name) {
			return fn, true
		}
	}
	return crewFunction{}, false
}

func crewFunctionNames(functions []crewFunction) []string {
	names := make([]string, 0, len(functions))
	for _, fn := range functions {
		names = append(names, fn.Name)
	}
	return names
}

// targetStampID is the ID a trigger caller stamp carries for this target.
func (t triggerTarget) stampID() string {
	if t.Kind == triggerCallerCrew {
		return strings.TrimSpace(t.CrewID)
	}
	if t.Manifest != nil {
		return strings.TrimSpace(t.Manifest.ID)
	}
	return ""
}

func crewFunctionKey(kind, profileID, id string) string {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == triggerCallerCrew {
		profileID = strings.ToLower(strings.TrimSpace(normalizeInternalProfileID(profileID)))
	} else {
		profileID = ""
	}
	return kind + ":" + profileID + ":" + strings.TrimSpace(id)
}

func crewFunctionScopedKey(kind, profileID, id, workspacePath string) string {
	key := crewFunctionKey(kind, profileID, id)

	return key
}

// selfTriggerTarget addresses the calling Crew or workflow itself, for
// managing its own functions.
func selfTriggerTarget(caller triggerLinkCaller) triggerTarget {
	target := triggerTarget{Kind: caller.Stamp.Type, Path: caller.Path, Label: caller.Label}
	if target.Kind == triggerCallerCrew {
		target.CrewID = caller.Stamp.ID
		target.CrewProfile = normalizeInternalProfileID(caller.Stamp.ProfileID)
	} else {
		target.Manifest = &WorkflowManifest{ID: caller.Stamp.ID}
	}
	return target
}

// --- call records ---

type crewFunctionCall struct {
	mu sync.Mutex
	// Joined submissions share one completion watcher per caller session.
	notificationMu  sync.Mutex
	notificationIDs map[string]string

	ID              string `json:"call_id"`
	Function        string `json:"function"`
	UserID          string `json:"-"`
	CallerKind      string `json:"caller_kind"`
	CallerID        string `json:"caller_id"`
	CallerProfileID string `json:"caller_profile_id,omitempty"`
	CallerPath      string `json:"-"`
	CallerLabel     string `json:"caller_label"`
	// ExecutionScope isolates runtime calls by workflow run, step and group.
	ExecutionScope string `json:"execution_scope,omitempty"`
	// RunMode: the owner asked for this call to run in Run mode, to test it as another caller would see it.
	RunMode           bool                        `json:"run_mode,omitempty"`
	TargetKind        string                      `json:"target_kind"`
	TargetID          string                      `json:"target_id"`
	TargetProfileID   string                      `json:"target_profile_id,omitempty"`
	TargetLabel       string                      `json:"target_label"`
	TargetPath        string                      `json:"target_path"`
	Publication       *publishedProject           `json:"publication,omitempty"`
	Chain             []string                    `json:"chain"`
	Root              string                      `json:"root"`
	TriggerID         string                      `json:"trigger_id"`
	RunID             string                      `json:"run_id"`
	RunIDs            []string                    `json:"run_ids"`
	Status            string                      `json:"status"`
	Result            interface{}                 `json:"result,omitempty"`
	Answer            string                      `json:"answer,omitempty"`
	WorkflowRunFolder string                      `json:"workflow_run_folder,omitempty"`
	Usage             interface{}                 `json:"usage,omitempty"`
	SessionID         string                      `json:"session_id,omitempty"`
	IsolatedExecution bool                        `json:"isolated_execution,omitempty"`
	Files             []structuredFunctionFile    `json:"files,omitempty"`
	Messages          []structuredFunctionMessage `json:"messages,omitempty"`
	MessagesBase      int                         `json:"messages_base,omitempty"`
	Error             string                      `json:"error,omitempty"`
	Progress          []crewFunctionProgress      `json:"progress,omitempty"`
	InvalidResults    int                         `json:"invalid_results,omitempty"`
	// PartialResult / FinalReply keep what the target actually produced when
	// the call fails on the result contract, so the caller never loses real
	// work (e.g. test outcomes and video links) to a formatting mistake.
	PartialResult interface{} `json:"partial_result,omitempty"`
	FinalReply    string      `json:"final_reply,omitempty"`
	Retried       bool        `json:"retried,omitempty"`
	// FreeText is retained only to read saved records from the former builtin ask.
	FreeText     bool                   `json:"free_text,omitempty"`
	ResultSchema map[string]interface{} `json:"result_schema,omitempty"`
	// TimedOut marks a call whose caller stopped waiting while the target
	// may still be working; the target's answer is still accepted (Late)
	// and delivered to the caller.
	TimedOut  bool      `json:"timed_out,omitempty"`
	Late      bool      `json:"late,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// Joined counts identical calls made while this one was in flight and
	// answered with it instead of starting another run.
	Joined       int    `json:"joined,omitempty"`
	SubmissionID string `json:"submission_id,omitempty"`
	ArgumentsKey string `json:"arguments_key,omitempty"`
	// A call between two chats of one Code (PLAT-648): the conversation key
	// and session of each side. Only those two chats are its caller and target.
	CallerChat        string `json:"caller_chat,omitempty"`
	CallerChatSession string `json:"caller_chat_session,omitempty"`
	TargetChat        string `json:"target_chat,omitempty"`
	TargetChatSession string `json:"target_chat_session,omitempty"`
	// TabName is the Crew function tab this call runs in; empty for a fresh chat per call.
	TabName string `json:"tab_name,omitempty"`
	// Actor, RequestedBy, and ApprovedBy record attribution for logs and outward actions (#9151).
	Actor       string `json:"actor,omitempty"`
	RequestedBy string `json:"requested_by,omitempty"`
	ApprovedBy  string `json:"approved_by,omitempty"`
	// Approval gate state persisted so a paused call survives restarts and runs at most once (#9151).
	ApprovalRequired       bool                   `json:"approval_required,omitempty"`
	ApprovalState          string                 `json:"approval_state,omitempty"`
	ApprovalCardID         string                 `json:"approval_card_id,omitempty"`
	ApprovalInboxID        string                 `json:"approval_inbox_id,omitempty"`
	ApprovalExpiresAt      time.Time              `json:"approval_expires_at,omitempty"`
	ApprovalMaintainers    []string               `json:"approval_maintainers,omitempty"`
	ApprovalArgs           map[string]interface{} `json:"approval_args,omitempty"`
	ApprovalTimeoutSeconds int                    `json:"approval_timeout_seconds,omitempty"`
	ApprovalDispatched     bool                   `json:"approval_dispatched,omitempty"`
	CallerSessionID        string                 `json:"caller_session_id,omitempty"`
	CallerSessionOwner     string                 `json:"caller_session_owner,omitempty"`
	CallerWorkspacePath    string                 `json:"caller_workspace_path,omitempty"`
	CallerInboxID          string                 `json:"caller_inbox_id,omitempty"`
	CallerAskReadOnly      bool                   `json:"caller_ask_read_only,omitempty"`

	// argsKey identifies the exact arguments, for joining identical calls.
	argsKey            string
	target             triggerTarget
	caller             triggerLinkCaller
	done               chan struct{}
	closed             bool
	admissionHeld      bool
	approvalTimerArmed bool
	// onLate tells the caller's chat about a late answer.
	onLate func()
	// poll is captured at start so a supervisor never reads the package
	// interval after it changes.
	poll time.Duration
}

var crewFunctionCalls = struct {
	sync.Mutex
	m map[string]*crewFunctionCall
}{m: map[string]*crewFunctionCall{}}

// lookupCrewFunctionCall returns a call by ID: from memory, or after a
// server restart from its saved record.
func lookupCrewFunctionCall(id string) *crewFunctionCall {
	id = strings.TrimSpace(id)
	crewFunctionCalls.Lock()
	call := crewFunctionCalls.m[id]
	crewFunctionCalls.Unlock()
	if call != nil {
		return call
	}
	return loadSavedCrewFunctionCall(id)
}

// crewFunctionCallIndexPath points from a call ID to its target, so a call
// saved under the target can be found again after a restart.
func crewFunctionCallIndexPath(id string) string {
	return "_system/function_calls/" + id + ".json"
}

type crewFunctionCallIndex struct {
	TargetPath string `json:"target_path"`
	RecordPath string `json:"record_path,omitempty"`
	CallerPath string `json:"caller_path,omitempty"`
	UserID     string `json:"user_id"`
}

// loadSavedCrewFunctionCall reads a call saved before a restart. A call that
// was still open lost its supervisor with the old process, so it is settled
// as interrupted; its progress is kept.
func loadSavedCrewFunctionCall(id string) *crewFunctionCall {
	if !strings.HasPrefix(id, "fn-") || strings.ContainsAny(id, "/\\") || strings.Contains(id, "..") {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, exists, err := readFileFromWorkspace(ctx, crewFunctionCallIndexPath(id))
	if err != nil || !exists {
		return nil
	}
	var index crewFunctionCallIndex
	if json.Unmarshal([]byte(raw), &index) != nil || strings.TrimSpace(index.TargetPath) == "" {
		return nil
	}
	recordPath := index.RecordPath
	if recordPath == "" {
		recordPath = strings.TrimSuffix(index.TargetPath, "/") + "/functions/calls/" + id + ".json"
	}
	raw, exists, err = readFileFromWorkspace(ctx, recordPath)
	if err != nil || !exists {
		return nil
	}
	call := &crewFunctionCall{}
	if json.Unmarshal([]byte(raw), call) != nil || call.ID != id {
		return nil
	}
	call.UserID, call.CallerPath, call.done = index.UserID, index.CallerPath, make(chan struct{})
	if call.Status == crewFunctionStatusAwaitingApproval && call.ApprovalState == functionApprovalPending && !call.ApprovalDispatched {
		rebuildSavedFunctionCallTarget(call)
		crewFunctionCalls.Lock()
		if existing := crewFunctionCalls.m[id]; existing != nil {
			crewFunctionCalls.Unlock()
			return existing
		}
		crewFunctionCalls.m[id] = call
		crewFunctionCalls.Unlock()
		if !call.ApprovalExpiresAt.IsZero() && !time.Now().UTC().Before(call.ApprovalExpiresAt) {
			if runningServerAPI != nil {
				runningServerAPI.expireFunctionApprovalCall(call)
			} else {
				var nilAPI *StreamingAPI
				nilAPI.expireFunctionApprovalCall(call)
			}
		} else if runningServerAPI != nil {
			runningServerAPI.armFunctionApprovalExpiry(call)
		}
		return call
	}
	call.closed = true
	close(call.done)
	if !call.terminalLocked() || (call.TimedOut && !call.Late) {
		call.Status = "failed"
		call.Error = "interrupted: the server restarted while this call was open (its last progress is kept); call the function again if you still need it"
		call.TimedOut = false
		call.UpdatedAt = time.Now().UTC()
		call.persist()
	}
	crewFunctionCalls.Lock()
	defer crewFunctionCalls.Unlock()
	if existing := crewFunctionCalls.m[id]; existing != nil {
		return existing
	}
	crewFunctionCalls.m[id] = call
	return call
}

func (c *crewFunctionCall) saveIndex() {
	encoded, err := json.Marshal(crewFunctionCallIndex{TargetPath: c.TargetPath, RecordPath: c.recordPath(), CallerPath: c.CallerPath, UserID: c.UserID})
	if err != nil {
		return
	}
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: c.UserID})
	if err := writeFileToWorkspace(ctx, crewFunctionCallIndexPath(c.ID), string(encoded)+"\n"); err != nil {
		log.Printf("[CREW_FUNCTION] could not index call %s: %v", c.ID, err)
	}
}

func (c *crewFunctionCall) terminalLocked() bool {
	return c.Status == "completed" || c.Status == "failed"
}

// acceptsLateLocked reports whether the caller stopped waiting but the
// target may still report progress and deliver its answer.
func (c *crewFunctionCall) acceptsLateLocked() bool {
	return c.TimedOut && !c.Late
}

// timeOut releases the caller's wait without closing the call to the target.
func (c *crewFunctionCall) timeOut(reason string) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.TimedOut = true
	c.mu.Unlock()
	c.finish("failed", nil, reason)
}

// settleLate records the target's answer after the caller's wait timed out,
// and tells the caller's chat.
func (c *crewFunctionCall) settleLate(status string, result interface{}, errText string) bool {
	c.mu.Lock()
	if !c.acceptsLateLocked() {
		c.mu.Unlock()
		return false
	}
	c.Status, c.Result, c.Error, c.Late, c.UpdatedAt = status, result, errText, true, time.Now().UTC()
	onLate := c.onLate
	c.mu.Unlock()
	c.persist()
	virtualtools.GetHumanFeedbackStore().WithdrawOperation(c.ID)
	if onLate != nil {
		go onLate()
	}
	return true
}

// settle finishes the call, or records a late answer after a timeout.
func (c *crewFunctionCall) settle(status string, result interface{}, errText string) bool {
	return c.finish(status, result, errText) || c.settleLate(status, result, errText)
}

// crewFunctionHardCap bounds how long a call may run while its target keeps
// showing activity: four idle timeouts, never beyond the maximum timeout.
func crewFunctionHardCap(timeout time.Duration) time.Duration {
	limit := 4 * timeout
	if limit > triggerTargetMaxTimeout {
		limit = triggerTargetMaxTimeout
	}
	if limit < timeout {
		limit = timeout
	}
	return limit
}

// finish records the outcome once and releases every waiter.
func (c *crewFunctionCall) finish(status string, result interface{}, errText string) bool {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return false
	}
	c.Status, c.Result, c.Error, c.UpdatedAt = status, result, errText, time.Now().UTC()
	withdraw := !c.TimedOut
	if !c.TimedOut {
		c.admissionHeld = false // a call that ended frees its Crew slot even if its run never did
	}
	c.closed = true
	done := c.done
	c.mu.Unlock()
	c.persist()
	close(done)
	logFunctionRunEvent(c, status, func() string {
		if status == "failed" {
			return crewFunctionRefusalReason(fmt.Errorf("%s", errText))
		}
		return ""
	}())
	if withdraw {
		virtualtools.GetHumanFeedbackStore().WithdrawOperation(c.ID)
	}
	return true
}

func (c *crewFunctionCall) snapshot() map[string]interface{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]interface{}{
		"call_id": c.ID, "function": c.Function, "status": c.Status,
		"target":   map[string]interface{}{"kind": c.TargetKind, "name": c.TargetLabel, "workspace_path": c.TargetPath},
		"run_id":   c.RunID,
		"progress": append([]crewFunctionProgress(nil), c.Progress...),
	}
	if c.TargetChat != "" {
		out["target"] = map[string]interface{}{"kind": "chat", "name": c.TargetLabel, "chat": c.TargetChat}
	}
	if c.IsolatedExecution {
		out["isolated_execution"] = true
		out["answer"] = c.Answer
		out["files"] = append([]structuredFunctionFile(nil), c.Files...)
		out["usage"] = c.Usage
	}
	if c.Result != nil {
		out["result"] = c.Result
	}
	if c.Error != "" {
		out["error"] = c.Error
	}
	if c.PartialResult != nil {
		out["partial_result"] = c.PartialResult
	}
	if c.FinalReply != "" {
		out["final_reply"] = c.FinalReply
	}
	if c.acceptsLateLocked() {
		out["timed_out"] = true
		out["note"] = "The wait timed out but the target may still be working. Its answer is still accepted and is sent to the caller's chat when it arrives; ask_function_update still reaches it."
	}
	if c.Late {
		out["late"] = true
	}
	if c.Status == crewFunctionStatusAwaitingApproval {
		out["approval_state"] = c.ApprovalState
		if c.ApprovalCardID != "" {
			out["approval_card_id"] = c.ApprovalCardID
		}
		if !c.ApprovalExpiresAt.IsZero() {
			out["approval_expires_at"] = c.ApprovalExpiresAt.Format(time.RFC3339)
		}
		out["note"] = "Waiting for a maintainer to approve this function via Needs you before it runs."
	}
	if c.Joined > 0 {
		out["joined"] = c.Joined
		if _, ok := out["note"]; !ok {
			out["note"] = "An identical call (same function and arguments) was already running, so this is that call, not a new run. Do not call again; wait for its result or use functions action=status."
		}
	}
	return out
}

// crewFunctionFailureDetail renders what a failed call still produced, for
// the caller's auto-notification.
func crewFunctionFailureDetail(snapshot map[string]interface{}) string {
	var detail strings.Builder
	if partial, ok := snapshot["partial_result"]; ok && partial != nil {
		encoded, _ := json.MarshalIndent(partial, "", "  ")
		detail.WriteString("\n\nThe target's last (non-conforming) result — its work is not lost:\n" + truncateTriggerTargetResult(string(encoded)))
	}
	if reply, _ := snapshot["final_reply"].(string); strings.TrimSpace(reply) != "" {
		detail.WriteString("\n\nThe target's final reply:\n" + truncateTriggerTargetResult(reply))
	}
	return detail.String()
}

// persist keeps a JSON copy next to the target's functions, so
// project_functions_get_call can still answer after a server restart.
func (c *crewFunctionCall) persist() {
	c.mu.Lock()
	encoded, err := json.MarshalIndent(c, "", "  ")
	path := c.recordPath()
	userID := c.UserID
	c.mu.Unlock()
	if err != nil {
		return
	}
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: userID})
	if err := writeFileToWorkspace(ctx, path, string(encoded)+"\n"); err != nil {
		log.Printf("[CREW_FUNCTION] could not save call %s: %v", c.ID, err)
	}
}

func (c *crewFunctionCall) recordPath() string {
	if c.IsolatedExecution {
		return "_system/function_call_records/" + c.ID + ".json"
	}

	return strings.TrimSuffix(c.TargetPath, "/") + "/functions/calls/" + c.ID + ".json"
}

// crewFunctionChatMarker scopes a chain key to one chat of a Code (PLAT-648),
// so the chats of one Code are separate participants of a call chain.
const crewFunctionChatMarker = "#chat:"

func crewFunctionChatChainKey(key, chat string) string {
	if strings.TrimSpace(chat) == "" {
		return key
	}
	return key + crewFunctionChatMarker + chat
}

// crewFunctionChainBase is the Code (or Crew/workflow) a chain key names.
func crewFunctionChainBase(key string) string {
	if i := strings.Index(key, crewFunctionChatMarker); i >= 0 {
		return key[:i]
	}
	return key
}

// crewFunctionChainConflict reports whether target is already in the chain:
// the same participant, or a Code one of whose chats took part (and back).
func crewFunctionChainConflict(chain []string, targetKey string) bool {
	for _, key := range chain {
		if key == targetKey || crewFunctionChainBase(key) == targetKey || key == crewFunctionChainBase(targetKey) {
			return true
		}
	}
	return false
}

func (c *crewFunctionCall) targetChainKeyLocked() string {
	return crewFunctionChatChainKey(crewFunctionScopedKey(c.TargetKind, c.TargetProfileID, c.TargetID, c.TargetPath), c.TargetChat)
}

// crewFunctionChainFor returns the call chain the caller is currently part
// of: the longest chain among in-flight calls whose target is the caller. A
// caller that is not a specific chat (a Code's project_functions_call) is part of the
// chains of calls into any of its chats.
func crewFunctionChainFor(callerKey string, sessionIDs ...string) (chain []string, root string) {
	crewFunctionCalls.Lock()
	defer crewFunctionCalls.Unlock()
	scoped := strings.Contains(callerKey, crewFunctionChatMarker)
	for _, call := range crewFunctionCalls.m {
		call.mu.Lock()
		inFlight := !call.terminalLocked()
		targetKey := call.targetChainKeyLocked()
		matches := targetKey == callerKey || (!scoped && crewFunctionChainBase(targetKey) == callerKey)
		if call.IsolatedExecution && call.TargetKind == triggerCallerCrew {
			matches = matches && len(sessionIDs) > 0 && sessionIDs[0] != "" && call.SessionID == sessionIDs[0]
		}
		if inFlight && matches && len(call.Chain) > len(chain) {
			chain, root = append([]string(nil), call.Chain...), call.Root
		}
		call.mu.Unlock()
	}
	return chain, root
}

func crewFunctionChainCalls(root string) int {
	crewFunctionCalls.Lock()
	defer crewFunctionCalls.Unlock()
	count := 0
	for _, call := range crewFunctionCalls.m {
		if call.Root == root {
			count++
		}
	}
	return count
}

// --- dispatch ---

type crewRunModeKey struct{}

// A declared function dispatch carries its server-created typed admission.
// A public internal-trigger request cannot borrow that admission by ID.
type declaredFunctionDispatchKey struct{}

// withCrewRunMode marks a Crew call to run its turn in Run mode, as a guest's would, whoever calls (PLAT-756).
func withCrewRunMode(ctx context.Context) context.Context {
	return context.WithValue(ctx, crewRunModeKey{}, true)
}

func crewRunModeFromContext(ctx context.Context) bool {
	on, _ := ctx.Value(crewRunModeKey{}).(bool)
	return on
}

// dispatchTargetTrigger fires one internal trigger delivery on target.
func (api *StreamingAPI) dispatchTargetTrigger(ctx context.Context, userID string, caller triggerLinkCaller, target triggerTarget, triggerID, deliveryID, event string, body map[string]interface{}) (internalTriggerDeliveryResult, error) {
	runMode, _ := body["run_mode"].(bool)
	delete(body, "run_mode")
	runAsOwner, _ := body["run_as_owner"].(bool)
	delete(body, "run_as_owner")
	functionTab, _ := body["function_tab"].(string)
	delete(body, "function_tab")
	data, err := json.Marshal(body)
	if err != nil {
		return internalTriggerDeliveryResult{}, fmt.Errorf("invalid payload")
	}
	var delivery internalTriggerDeliveryResult
	switch target.Kind {
	case triggerCallerCrew:
		delivery, err = api.projectActions.dispatchInternalProductTrigger(ctx, internalCrewTriggerCall{
			UserID: userID, ProfileID: target.CrewProfile, ProjectID: target.CrewID, TriggerID: triggerID,
			Caller: caller.Stamp, DeliveryID: deliveryID, Event: event, Payload: data, CallerLabel: caller.Label,
			CallerPath: caller.Path, PinRunMode: runMode, RunAsOwner: runAsOwner, AgentName: functionTab,
		})
	case triggerCallerWorkflow:
		delivery, err = api.scheduler.dispatchInternalWorkflowTrigger(ctx, internalWorkflowTriggerCall{
			WorkflowID: target.Manifest.ID, TriggerID: triggerID, Caller: caller.Stamp,
			DeliveryID: deliveryID, Event: event, Payload: data,
		})
	default:
		return internalTriggerDeliveryResult{}, fmt.Errorf("unknown target kind %q", target.Kind)
	}
	if err != nil {
		return internalTriggerDeliveryResult{}, crewWorkflowRunError(err)
	}
	return delivery, nil
}

func crewFunctionTaskText(call *crewFunctionCall, fn crewFunction, args map[string]interface{}) string {
	encodedArgs, _ := json.MarshalIndent(args, "", "  ")
	instructions := strings.TrimSpace(fn.Instructions)
	if instructions == "" {
		instructions = strings.TrimSpace(fn.Description)
	}
	return fmt.Sprintf(`[Function call %s] The %s %q called your function %q.

What to do:
%s

Arguments (validated against the function's input schema):
%s

%s Read the project's MEMORY.md and relevant skills/files before assuming information is unknown. Shared project files remain available under the owner's existing authority. Your output folder is %s; put files for this caller there. Do not assume an isolated chat isolates shared files.
Report meaningful progress with report_function_progress(call_id=%q, message=...). Complete required work and await any background outcome required by the function before ending. Your final assistant message is automatically returned to the caller; do not call a result-return tool.
%s`, call.ID, call.CallerKind, call.CallerLabel, fn.Name, instructions, string(encodedArgs), crewFunctionPlaceText(call), call.outputRelativeFolder(), call.ID, structuredFunctionOutputInstructions(call))
}

// crewFunctionPlaceText tells the agent where this call runs: its function tab keeps earlier calls, a fresh chat does not.
func crewFunctionPlaceText(call *crewFunctionCall) string {
	if call.TabName != "" {
		return fmt.Sprintf("This call runs in the function tab %q, which keeps earlier calls' history; earlier calls are context only, so answer this call on its own.", call.TabName)
	}
	return "This is a fresh isolated internal trigger execution."
}

// startCrewFunctionCall validates, records and dispatches one call and
// starts its supervisor.
// startCrewFunctionCall is every function call's one entry (agent tool, MCP, dashboard): it logs one line for
// each call admitted or refused, with reason=, so a "my call failed" report is answerable from the log (#5024).
func (api *StreamingAPI) startCrewFunctionCall(ctx context.Context, userID string, caller triggerLinkCaller, target triggerTarget, fn crewFunction, args map[string]interface{}, timeout time.Duration, submissionIDs ...string) (*crewFunctionCall, error) {
	call, err := api.startCrewFunctionCallChecked(ctx, userID, caller, target, fn, args, timeout, submissionIDs...)
	if err != nil {
		log.Printf("[CREW_FUNCTION] event=call_refused function=%q caller_kind=%s caller=%s target_kind=%s target=%s user=%s reason=%s",
			fn.Name, caller.Stamp.Type, caller.Stamp.ID, target.Kind, target.stampID(), logUsernameForUserID(userID), crewFunctionRefusalReason(err))
		return call, err
	}
	if call != nil {
		attr := attributionForCrewFunctionCall(call)
		if call.Status == crewFunctionStatusAwaitingApproval {
			log.Printf("[CREW_FUNCTION] event=call_awaiting_approval call=%s function=%q caller_kind=%s caller=%s target_kind=%s target=%s user=%s actor=%s requested_by=%s card=%s",
				call.ID, fn.Name, caller.Stamp.Type, caller.Stamp.ID, target.Kind, target.stampID(), logUsernameForUserID(userID), attr.Actor, attributionPersonLogLabel(attr.RequestedBy), call.ApprovalCardID)
		} else {
			log.Printf("[CREW_FUNCTION] event=call_admitted call=%s function=%q caller_kind=%s caller=%s target_kind=%s target=%s user=%s actor=%s requested_by=%s approved_by=%s run_mode=%t",
				call.ID, fn.Name, caller.Stamp.Type, caller.Stamp.ID, target.Kind, target.stampID(), logUsernameForUserID(userID), attr.Actor, attributionPersonLogLabel(attr.RequestedBy), attributionPersonLogLabel(attr.ApprovedBy), call.RunMode)
		}
	}
	return call, nil
}

// crewFunctionRefusalReason names a refusal for the log without its detail: argument problems can quote the
// caller's values, which stay out of the log.
func crewFunctionRefusalReason(err error) string {
	msg := err.Error()
	for _, r := range []struct{ match, reason string }{
		{"input schema", "bad_arguments"},
		{"function input", "bad_arguments"},
		{"input \"", "bad_arguments"},
		{"cannot call its own function", "own_function"},
		{"conversations use messages", "conversation_target"},
		{"already took part in this exchange", "call_loop"},
		{"already in this call chain", "call_loop"},
		{"call depth limit", "depth_limit"},
		{"call chain already made", "chain_budget"},
		{"no saved identity", "function_unsaved"},
		{"submission_id", "bad_submission_id"},
		{"busy", "busy"},
	} {
		if strings.Contains(msg, r.match) {
			return r.reason
		}
	}
	if len(msg) > 120 {
		msg = msg[:120]
	}
	return fmt.Sprintf("%q", msg)
}

func (api *StreamingAPI) startCrewFunctionCallChecked(ctx context.Context, userID string, caller triggerLinkCaller, target triggerTarget, fn crewFunction, args map[string]interface{}, timeout time.Duration, submissionIDs ...string) (*crewFunctionCall, error) {
	if err := requireServerInteractive("function_call"); err != nil {
		return nil, err
	}
	if isBuiltinConversationalFunction(target, fn) || target.Chat != nil {
		return nil, fmt.Errorf("conversations use messages action=send; functions action=call accepts declared internal triggers only")
	}
	if caller.isTarget(target) {
		return nil, fmt.Errorf("a %s cannot call its own function", target.Kind)
	}
	if err := requireLinkedOwnCrew(ctx, userID, caller, target); err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]interface{}{}
	}
	// Refuse malformed workflow arguments before recording a call. Dispatch
	// checks them again. Flow dispatch owns its published release's inputs.
	if target.Kind == triggerCallerWorkflow && target.Manifest != nil {
		schedule, err := findWorkflowFunctionTrigger(target.Manifest, fn.Name)
		if err != nil {
			return nil, err
		}
		if _, _, err := workflowFunctionArgs(*schedule, args); err != nil {
			return nil, err
		}
	} else if target.Kind != triggerCallerWorkflow {
		if problems := validateCrewFunctionValue(fn.InputSchema, args); len(problems) > 0 {
			return nil, fmt.Errorf("arguments do not match %s's input schema: %s", fn.Name, strings.Join(problems, "; "))
		}
	}
	// encoding/json sorts map keys, so equal arguments give equal keys.
	argsJSON, _ := json.Marshal(args)
	argsKey := string(argsJSON)
	callerChat, callerChatSession, targetChat, targetChatSession := "", "", "", ""
	if caller.Chat != nil {
		callerChat, callerChatSession = caller.Chat.Key, caller.Chat.SessionID
	}
	if target.Chat != nil {
		targetChat, targetChatSession = target.Chat.Key, target.Chat.SessionID
	}
	submissionID := ""
	if len(submissionIDs) > 0 {
		submissionID = strings.TrimSpace(submissionIDs[0])
		if submissionIDs[0] != "" && submissionID == "" {
			return nil, fmt.Errorf("submission_id cannot be blank")
		}
	}
	if submissionID != "" {
		if len(submissionID) > 128 {
			return nil, fmt.Errorf("submission_id must be at most 128 characters")
		}
		if existing, found, err := lookupCrewFunctionSubmission(ctx, userID, caller.Stamp, agentProfileRuntimeWorkspace(userID, caller.Path), callerChat, submissionID, target, fn.Name, argsKey); err != nil || found {
			return existing, err
		}
	}
	callerKey := crewFunctionChatChainKey(crewFunctionScopedKey(caller.Stamp.Type, caller.Stamp.ProfileID, caller.Stamp.ID, agentProfileRuntimeWorkspace(userID, caller.Path)), callerChat)
	targetKey := crewFunctionChatChainKey(crewFunctionScopedKey(target.Kind, target.CrewProfile, target.stampID(), target.Path), targetChat)
	callerSession, _ := ctx.Value(structuredFunctionCallerSessionKey{}).(string)
	chain, root := crewFunctionChainFor(callerKey, callerSession)
	if len(chain) == 0 {
		chain = []string{callerKey}
	} else if last := chain[len(chain)-1]; last != callerKey && crewFunctionChainBase(last) != callerKey {
		chain = append(chain, callerKey)
	}
	if crewFunctionChainConflict(chain, targetKey) {
		if target.Chat != nil {
			return nil, fmt.Errorf("refused: chat %q already took part in this exchange (%s); your answer goes back to it on its own", target.Label, strings.Join(chain, " -> "))
		}
		return nil, fmt.Errorf("refused: %s %q is already in this call chain (%s); calling it again would loop", target.Kind, target.Label, strings.Join(chain, " -> "))
	}
	if len(chain) >= crewFunctionMaxDepth {
		return nil, fmt.Errorf("refused: call depth limit %d reached (%s)", crewFunctionMaxDepth, strings.Join(chain, " -> "))
	}
	id := "fn-" + uuid.NewString()
	if root == "" {
		root = id
	}
	if crewFunctionChainCalls(root) >= crewFunctionChainBudget {
		return nil, fmt.Errorf("refused: this call chain already made %d function calls", crewFunctionChainBudget)
	}
	// A declared function is its own stable entry point; calling it never
	// creates or saves a caller-specific internal trigger.
	triggerID := fn.TriggerID
	if triggerID == "" {
		return nil, fmt.Errorf("function %s has no saved identity", fn.Name)
	}

	callerAsk, _ := ctx.Value(structuredFunctionCallerAskKey{}).(structuredFunctionCallerAsk)
	callerSessionOwner, callerWorkspacePath := "", ""
	if callerSession != "" && api != nil {
		callerSessionOwner = api.mcpSessionPerson(callerSession)
		callerWorkspacePath = api.projectRootForSession(callerSession)
	}
	now := time.Now().UTC()
	call := &crewFunctionCall{
		ID: id, Function: fn.Name, UserID: userID,
		CallerKind: caller.Stamp.Type, CallerID: caller.Stamp.ID, CallerProfileID: caller.Stamp.ProfileID, CallerPath: agentProfileRuntimeWorkspace(userID, caller.Path), CallerLabel: caller.Label,
		TargetKind: target.Kind, TargetID: target.stampID(), TargetProfileID: target.CrewProfile, TargetLabel: target.Label, TargetPath: crewFunctionRoot(ctx, target),
		Chain: append(chain, targetKey), Root: root, TriggerID: triggerID, Status: "running", IsolatedExecution: true,
		ResultSchema: fn.ResultSchema, CreatedAt: now, UpdatedAt: now,
		SubmissionID: submissionID, ArgumentsKey: crewFunctionArgumentsFingerprint(argsKey),
		CallerChat: callerChat, CallerChatSession: callerChatSession, TargetChat: targetChat, TargetChatSession: targetChatSession,
		CallerSessionID: callerSession, CallerSessionOwner: callerSessionOwner, CallerWorkspacePath: callerWorkspacePath,
		CallerInboxID: strings.TrimSpace(callerAsk.InboxID), CallerAskReadOnly: callerAsk.AskReadOnly,
		target: target, caller: caller, done: make(chan struct{}), poll: triggerTargetPollInterval,
		argsKey: argsKey,
		RunMode: crewRunModeFromContext(ctx), admissionHeld: target.Kind == triggerCallerCrew,
		Actor:       crewFunctionActorLabel(target.stampID(), fn.Name),
		RequestedBy: strings.TrimSpace(userID),
	}
	if target.Kind == triggerCallerCrew {
		call.TabName = fn.tabName()
	}
	call.ExecutionScope, _ = ctx.Value(structuredFunctionExecutionScopeKey{}).(string)
	call.Publication = fn.publication

	needsApproval := false
	var approvalMaintainers []string
	if fn.RequireApproval {
		approvalMaintainers = functionTargetMaintainers(ctx, target)
		if !callerIsFunctionMaintainer(userID, approvalMaintainers) {
			if len(approvalMaintainers) == 0 {
				logFunctionApprovalEvent(call, "denied", "no_active_maintainer")
				return nil, fmt.Errorf("function %q requires maintainer approval, but no active maintainer is available", fn.Name)
			}
			needsApproval = true
			call.admissionHeld = false
		}
	}

	crewFunctionCalls.Lock()
	if submissionID != "" {
		if existing, found, err := inMemoryCrewFunctionSubmissionLocked(userID, caller.Stamp, agentProfileRuntimeWorkspace(userID, caller.Path), callerChat, submissionID, target, fn.Name, argsKey); err != nil || found {
			crewFunctionCalls.Unlock()
			return existing, err
		}
	}
	if !needsApproval {
		if err := admitStructuredFunctionLocked(call); err != nil {
			crewFunctionCalls.Unlock()
			return nil, err
		}
	}
	crewFunctionCalls.m[id] = call
	crewFunctionCalls.Unlock()
	if target.Kind == triggerCallerCrew {
		go sweepStructuredFunctionOutputs(call.TargetPath)
	}
	if submissionID != "" {
		if err := saveCrewFunctionSubmission(ctx, call, caller.Stamp); err != nil {
			releaseStructuredFunctionAdmission(call)
			call.finish("failed", nil, "cannot record submission_id: "+err.Error())
			return nil, fmt.Errorf("cannot record submission_id: %w", err)
		}
	}
	if needsApproval {
		if err := api.pauseCrewFunctionForApproval(ctx, call, args, approvalMaintainers, timeout); err != nil {
			call.finish("failed", nil, "cannot request maintainer approval: "+err.Error())
			return nil, fmt.Errorf("cannot request maintainer approval: %w", err)
		}
		return call, nil
	}
	if err := api.dispatchCrewFunctionCallNow(ctx, call, fn, args, timeout); err != nil {
		if call.settled() {
			return call, nil
		}
		return nil, err
	}
	return call, nil
}

// dispatchCrewFunctionCallNow writes admission/output records, dispatches one
// admitted function call to its Crew or workflow target, and starts its
// supervisor. Used both for immediate calls and for approved gated calls.
func (api *StreamingAPI) dispatchCrewFunctionCallNow(ctx context.Context, call *crewFunctionCall, fn crewFunction, args map[string]interface{}, timeout time.Duration) error {
	target := call.target
	caller := call.caller
	fromPath := caller.Path
	if target.Kind == triggerCallerCrew {
		crewFunctionCalls.Lock()
		if !call.admissionHeld {
			call.admissionHeld = true
			if err := admitStructuredFunctionLocked(call); err != nil {
				call.admissionHeld = false
				crewFunctionCalls.Unlock()
				call.finish("failed", nil, err.Error())
				return err
			}
		}
		crewFunctionCalls.Unlock()
	}
	body := map[string]interface{}{
		"task":    crewFunctionTaskText(call, fn, args),
		"from":    map[string]interface{}{"kind": caller.Stamp.Type, "name": caller.Label, "workspace_path": fromPath},
		"payload": map[string]interface{}{"function": fn.Name, "call_id": call.ID, "args": args},
	}
	if call.TabName != "" {
		body["function_tab"] = call.TabName // read, and removed, by dispatchTargetTrigger
	}
	if call.RunMode {
		body["run_mode"] = true // read, and removed, by dispatchTargetTrigger
	} else if !call.FreeText {
		// A function is the owner's code: it runs with the owner's authority for every caller, so it behaves the same
		// whoever calls it (PLAT-812). Only the free-text ask stays a Run-mode turn.
		body["run_as_owner"] = true // read, and removed, by dispatchTargetTrigger
	}
	if err := persistStructuredFunctionAdmission(ctx, call); err != nil {
		releaseStructuredFunctionAdmission(call)
		call.finish("failed", nil, "cannot save function admission: "+err.Error())
		return fmt.Errorf("cannot save function admission: %w", err)
	}
	if err := writeFileToWorkspace(ctx, call.outputFolder()+"/.output", "Function outputs for "+call.ID+"\n"); err != nil {
		releaseStructuredFunctionAdmission(call)
		call.finish("failed", nil, "cannot create function output folder: "+err.Error())
		return nil
	}
	var delivery internalTriggerDeliveryResult
	var err error
	if target.Kind == triggerCallerWorkflow {
		// Inputs are checked here, before anything runs: a missing or unknown
		// input comes straight back to the caller.
		_, delivery, err = api.scheduler.dispatchWorkflowFunction(ctx, workflowFunctionCall{
			WorkflowID: target.Manifest.ID, Function: fn.Name, Caller: caller.Stamp, DeliveryID: call.ID, Args: args,
			Payload: map[string]interface{}{"call_id": call.ID, "from": body["from"]},
		})
		if err != nil {
			err = crewWorkflowRunError(err)
		}
	} else {
		delivery, err = api.dispatchTargetTrigger(context.WithValue(ctx, declaredFunctionDispatchKey{}, call), call.UserID, caller, target, call.TriggerID, call.ID, crewFunctionEvent, body)
	}
	if err != nil {
		releaseStructuredFunctionAdmission(call)
		call.finish("failed", nil, err.Error())
		return nil
	}

	call.mu.Lock()
	call.RunID, call.RunIDs = delivery.RunID, []string{delivery.RunID}
	call.mu.Unlock()
	call.saveIndex()
	call.persist()
	logFunctionRunEvent(call, "started", "")
	go api.superviseCrewFunctionCall(call, timeout)
	return nil
}

// superviseCrewFunctionCall watches the call's trigger run. A workflow run's
// outcome is the result. Crew file results are checked before the isolated
// execution ends, with at most one correction turn in the same session.
//
// The timeout counts from the target's last sign of life (a progress report
// or any event in its session), bounded by crewFunctionHardCap. When it
// fires the caller stops waiting, but supervision continues until the run
// ends so a late answer still reaches the caller.
func (api *StreamingAPI) superviseCrewFunctionCall(call *crewFunctionCall, timeout time.Duration) {
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: call.UserID})
	started := time.Now()
	hardCap := crewFunctionHardCap(timeout)
	lastSign := started
	lookupFailures := 0
	ticker := time.NewTicker(call.poll)
	defer ticker.Stop()
	for {
		if call.settled() {
			return
		}
		call.mu.Lock()
		runID := call.RunID
		if call.UpdatedAt.After(lastSign) {
			lastSign = call.UpdatedAt
		}
		call.mu.Unlock()
		state, err := api.readTriggerTargetRun(context.WithValue(ctx, declaredFunctionDispatchKey{}, call), call.UserID, call.caller, call.target, call.TriggerID, runID)
		if err == nil {
			lookupFailures = 0
			call.mu.Lock()
			if !call.terminalLocked() && triggerTargetRunIsRunning(call.TargetKind, state.Status) {
				call.Status = "running"
			}
			call.mu.Unlock()
			captureStructuredFunctionRunState(call, state)
			if state.Terminal {
				if api.settleCrewFunctionRun(ctx, call, state) {
					return
				}
			} else if at := api.crewFunctionLastEventAt(crewTargetRunSessionID(state)); at.After(lastSign) {
				lastSign = at
			}
		} else {
			lookupFailures++
			if lookupFailures == 1 {
				log.Printf("[CREW_FUNCTION] call %s cannot read run %s: %v", call.ID, runID, err)
			}
			// A short outage gets retries, but a missing/revoked binding must
			// not leave the caller and its notification watcher running forever.
			if lookupFailures >= 3 {
				call.settle("failed", nil, fmt.Sprintf("cannot check the target run after %d attempts: %v", lookupFailures, err))
				return
			}
		}
		now := time.Now()
		if now.Sub(started) > hardCap {
			if !call.settleLate("failed", nil, fmt.Sprintf("%s %q was still not done after %s; stopped waiting for a late answer", call.TargetKind, call.TargetLabel, hardCap)) {
				call.timeOut(fmt.Sprintf("%s %q was still not done after %s (the limit for a call that keeps showing activity)", call.TargetKind, call.TargetLabel, hardCap))
			}
			return
		}
		if now.Sub(lastSign) > timeout {
			call.timeOut(fmt.Sprintf("no progress or activity from %s %q for %s; stopped waiting. It may still finish: a late answer is sent to you automatically", call.TargetKind, call.TargetLabel, timeout))
		}
		<-ticker.C
	}
}

// settled reports whether nothing more can change the call's outcome.
func (c *crewFunctionCall) settled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed && !c.acceptsLateLocked()
}

// crewFunctionLastEventAt is when the target session last produced an event
// (streamed text, a tool call, a status change): its latest sign of life.
func (api *StreamingAPI) crewFunctionLastEventAt(sessionID string) time.Time {
	if api == nil || api.eventStore == nil || strings.TrimSpace(sessionID) == "" {
		return time.Time{}
	}
	latest, ok := api.eventStore.GetLatestEventIndex(sessionID)
	if !ok || latest < 0 {
		return time.Time{}
	}
	events := api.eventStore.GetEvents(sessionID, storeEvents.GetEventsOptions{SinceIndex: latest - 1, IncludeStreaming: true}).Events
	if len(events) == 0 {
		return time.Time{}
	}
	return events[len(events)-1].Timestamp
}

// settleCrewFunctionRun handles a terminal trigger run. It returns true when
// the call is settled (or already was). After a timeout the outcome is
// recorded as a late answer.
func (api *StreamingAPI) settleCrewFunctionRun(ctx context.Context, call *crewFunctionCall, state triggerTargetRunState) bool {
	if call.settled() {
		return true
	}
	if state.Failed {
		call.mu.Lock()
		call.Answer = state.Result
		if status, ok := state.Raw.(productWebhookRunStatus); ok {
			call.Answer = status.FinalResponse
			call.Usage = status.Usage
			call.SessionID = status.SessionID
		}
		call.FinalReply = call.Answer
		call.PartialResult = call.Answer
		call.mu.Unlock()
		call.settle("failed", nil, fmt.Sprintf("%s %q run ended %s: %s", call.TargetKind, call.TargetLabel, state.Status, truncateTriggerTargetResult(state.Result)))
		return true
	}
	call.mu.Lock()
	call.Answer = state.Result
	call.FinalReply = state.Result
	call.SessionID = firstNonEmptyTrimmed(crewTargetRunSessionID(state), call.SessionID)
	if status, ok := state.Raw.(productWebhookRunStatus); ok {
		call.Usage = status.Usage
	}
	call.mu.Unlock()
	result, problems := readStructuredFunctionResult(ctx, call, state.Result)
	if len(problems) > 0 {
		call.mu.Lock()
		call.PartialResult = state.Result
		call.mu.Unlock()
		call.settle("failed", nil, "result does not match the declared schema: "+strings.Join(problems, "; "))
	} else {
		files, _ := listStructuredFunctionFiles(call)
		call.mu.Lock()
		call.Files = files
		call.mu.Unlock()
		call.settle("completed", result, "")
	}
	return true
}

// startCrewFunctionWatch resumes the caller's chat with the call's outcome
// through the auto-notification pipeline. A call that times out and later
// gets its answer resumes the chat again with that late answer.
func (api *StreamingAPI) startCrewFunctionWatch(parentReq QueryRequest, sessionID, userID string, call *crewFunctionCall, timeout time.Duration) (string, error) {
	call.notificationMu.Lock()
	defer call.notificationMu.Unlock()
	if id := call.notificationIDs[sessionID]; id != "" {
		return id, nil
	}
	notifier, executionID, name, runCtx, cancel, err := api.beginCrewFunctionNotification(parentReq, sessionID, userID, call, crewFunctionHardCap(timeout)+time.Minute)
	if err != nil {
		return "", err
	}
	if call.notificationIDs == nil {
		call.notificationIDs = map[string]string{}
	}
	call.notificationIDs[sessionID] = executionID
	call.mu.Lock()
	call.onLate = func() {
		lateNotifier, lateID, lateName, _, lateCancel, lateErr := api.beginCrewFunctionNotification(parentReq, sessionID, userID, call, time.Minute)
		if lateErr != nil {
			log.Printf("[CREW_FUNCTION] late answer for call %s could not reach the caller: %v", call.ID, lateErr)
			return
		}
		defer lateCancel()
		completeCrewFunctionNotification(lateNotifier, lateID, lateName, call)
	}
	call.mu.Unlock()
	go func() {
		defer cancel()
		select {
		case <-call.done:
		case <-runCtx.Done():
			notifier.OnExecutionComplete(executionID, name, "", nil, fmt.Errorf("function call %s did not settle; check it with functions action=status", call.ID))
			return
		}
		completeCrewFunctionNotification(notifier, executionID, name, call)
	}()
	return executionID, nil
}

func (api *StreamingAPI) beginCrewFunctionNotification(parentReq QueryRequest, sessionID, userID string, call *crewFunctionCall, limit time.Duration) (*workshopExecutionBgNotifier, string, string, context.Context, context.CancelFunc, error) {
	if api == nil || api.bgAgentRegistry == nil {
		return nil, "", "", nil, nil, fmt.Errorf("auto-notification is unavailable in this chat")
	}
	name := "Function " + call.TargetLabel + "." + call.Function
	if call.TargetChat != "" {
		name = "Ask " + call.TargetLabel
	}
	executionID := "function-call-" + api.bgAgentRegistry.NextID(name)
	runCtx, cancel := context.WithTimeout(context.Background(), limit)
	parentExecutionID := api.currentConversationTurnExecutionID(sessionID)
	if strings.TrimSpace(parentExecutionID) == "" {
		parentExecutionID = "session:" + sessionID
	}
	notifier := &workshopExecutionBgNotifier{
		api: api, sessionID: sessionID, workspacePath: parentReq.SelectedFolder,
		presetQueryID: parentReq.PresetQueryID, userID: userID,
	}
	notifier.OnExecutionStart(todo_creation_human.WorkshopExecutionStart{
		ID: executionID, ParentExecutionID: parentExecutionID, Name: name,
		Kind: "trigger_auto_notify", Cancel: func() {
			cancel()
			if call.TargetKind == triggerCallerWorkflow && api.scheduler != nil {
				call.mu.Lock()
				runID := call.RunID
				call.mu.Unlock()
				api.scheduler.stopChatWorkflowRun(runID, call.TriggerID)
			}
		},
		Metadata: map[string]string{
			"execution_type": "function-call-auto-notify",
			"call_id":        call.ID,
			"target_kind":    call.TargetKind,
			"target_path":    call.TargetPath,
		},
	})
	registered := api.bgAgentRegistry.Get(sessionID, executionID)
	if registered == nil || registered.GetStatus() == BGAgentCanceled {
		cancel()
		return nil, "", "", nil, nil, fmt.Errorf("auto-notification could not be registered")
	}
	return notifier, executionID, name, runCtx, cancel, nil
}

// completeCrewFunctionNotification resumes the caller's chat with the call's
// current outcome.
func completeCrewFunctionNotification(notifier *workshopExecutionBgNotifier, executionID, name string, call *crewFunctionCall) {
	snapshot := call.snapshot()
	header := fmt.Sprintf("Function call %s (%s %q, %s)", call.ID, call.TargetKind, call.TargetLabel, call.Function)
	if call.TargetChat != "" {
		header = fmt.Sprintf("Function call %s (ask to chat %q)", call.ID, call.TargetLabel)
	}
	if late, _ := snapshot["late"].(bool); late {
		header += " — late answer, after your wait had timed out"
	}
	if snapshot["status"] == "failed" {
		errText, _ := snapshot["error"].(string)
		notifier.OnExecutionComplete(executionID, name, "", nil, fmt.Errorf("%s failed: %s%s", header, errText, crewFunctionFailureDetail(snapshot)))
		return
	}
	encoded, _ := json.MarshalIndent(snapshot["result"], "", "  ")
	notifier.OnExecutionComplete(executionID, name, header+" completed.\n\nResult:\n"+truncateTriggerTargetResult(string(encoded)), nil, nil)
}

// --- activity tail ---

// crewFunctionActivity summarises what a target session is doing right now
// from its recent events: its latest assistant text and any tool it started
// after that text. It never interrupts the session.
func (api *StreamingAPI) crewFunctionActivity(sessionID string) map[string]interface{} {
	if api == nil || api.eventStore == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	result := api.eventStore.GetEvents(sessionID, storeGetEventsAll())
	events := result.Events
	if len(events) > crewFunctionActivityEventsScan {
		events = events[len(events)-crewFunctionActivityEventsScan:]
	}
	activity := map[string]interface{}{}
	for i := len(events) - 1; i >= 0; i-- {
		event := events[i]
		if event.Data == nil {
			continue
		}
		fields := map[string]interface{}{}
		if encoded, err := json.Marshal(event.Data.Data); err == nil {
			_ = json.Unmarshal(encoded, &fields)
		}
		kind := strings.ToLower(string(event.Data.Type))
		if _, seen := activity["current_tool"]; !seen && strings.Contains(kind, "tool_call_start") {
			if tool, _ := fields["tool_name"].(string); tool != "" {
				activity["current_tool"] = tool
				activity["tool_started_at"] = event.Timestamp
			}
		}
		if text := crewFunctionEventText(fields); text != "" && (strings.Contains(kind, "llm_generation_end") || strings.Contains(kind, "streaming_chunk") || strings.Contains(kind, "assistant")) {
			if len(text) > crewFunctionActivityTextLimit {
				text = "…" + text[len(text)-crewFunctionActivityTextLimit:]
			}
			activity["last_text"] = text
			activity["last_text_at"] = event.Timestamp
			break
		}
	}
	if len(activity) == 0 {
		return nil
	}
	return activity
}

func storeGetEventsAll() storeEvents.GetEventsOptions {
	return storeEvents.GetEventsOptions{SinceIndex: -1, IncludeStreaming: true}
}

func crewFunctionEventText(fields map[string]interface{}) string {
	for _, key := range []string{"content", "text", "final_response", "response", "chunk"} {
		if value, ok := fields[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// crewTargetRunSessionID is the session a Crew trigger run executes in.
func crewTargetRunSessionID(state triggerTargetRunState) string {
	if status, ok := state.Raw.(productWebhookRunStatus); ok {
		return strings.TrimSpace(status.SessionID)
	}
	return ""
}

// --- tools ---

// registerCrewFunctionTools registers the function tools for one calling
// Crew or workflow Builder chat, plus one generated tool per function of the
// Crews and workflows tagged or attached to this chat. declare, when set,
// admits generated tool names through the product tool gate.
func (api *StreamingAPI) registerCrewFunctionTools(registrar definitionToolRegistrar, userID, sessionID string, parentReq QueryRequest, resolveCaller func(context.Context) (triggerLinkCaller, error), declare func(string)) error {
	return api.registerCrewFunctionToolSet(registrar, userID, sessionID, parentReq, resolveCaller, declare, crewFunctionToolOptions{})
}

type crewFunctionToolOptions struct {
	Claims         *UserClaims
	ExecutionScope string
	FunctionTools  agentprofiles.ExecutionFunctionTools
	CheckTarget    func(context.Context, triggerTarget, bool) error
	// Only the admitted interactive Builder registers this path. Executions
	// retain their product caller and the existing self-call/chain guards.
	InteractiveOwnCalls bool
}

func (api *StreamingAPI) registerCrewFunctionToolSet(registrar definitionToolRegistrar, userID, sessionID string, parentReq QueryRequest, resolveCaller func(context.Context) (triggerLinkCaller, error), declare func(string), options crewFunctionToolOptions) error {
	if api == nil || api.scheduler == nil || api.projectActions == nil {
		return nil
	}
	if options.ExecutionScope == "" {
		if err := api.registerAgentMessagingTools(registrar, userID, sessionID, parentReq, resolveCaller, declare); err != nil {
			return err
		}
	}
	claims := &UserClaims{UserID: strings.TrimSpace(userID)}
	if options.Claims != nil {
		copy := *options.Claims
		claims = &copy
	}
	withClaims := func(ctx context.Context) context.Context {
		copy := *claims
		return context.WithValue(ctx, UserContextKey, &copy)
	}
	register := func(name, description string, parameters map[string]interface{}, execute func(context.Context, map[string]interface{}) (string, error)) error {
		// Functions are online only and a Mac project has none (#4078): its chats get no function tools.
		if IsLocalMode() && crewFunctionToolName(name) {
			return nil
		}
		if name == "project_functions_define" || name == "project_functions_call" {
			run := execute
			execute = func(ctx context.Context, args map[string]interface{}) (string, error) {
				if err := requireServerInteractive(name); err != nil {
					return "", err
				}
				return run(ctx, args)
			}
		}

		category := crewFunctionToolCategory
		if options.ExecutionScope != "" {
			if !slices.Contains(options.FunctionTools.Tools, name) {
				return nil
			}
			category = options.FunctionTools.Category
			if name == "project_functions_call" {
				description = "Call a declared function of another project, workflow or published Flow. Inputs and declared results are validated. Returns a call_id; poll functions action=status until it settles before using the result. With no submission_id, identical target, function and arguments within the same run, step and group reuse the first call, including its completed result. Use a new explicit submission_id for intentionally repeated work; reuse that ID after an uncertain retry. No chat auto-notification is scheduled."
				parameters["properties"].(map[string]interface{})["notify"] = map[string]interface{}{"type": "boolean", "enum": []interface{}{false}, "description": "Execution agents poll results; only false is accepted."}
			}
		}
		return registrar.RegisterCustomTool(name, description, parameters, execute, category)
	}
	jsonOut := func(value interface{}) (string, error) {
		encoded, err := json.MarshalIndent(value, "", "  ")
		return string(encoded), err
	}
	// resolveOptionalTarget returns the named target, or the caller itself.
	resolveOptionalTarget := func(ctx context.Context, caller triggerLinkCaller, raw interface{}) (triggerTarget, error) {
		name, _ := raw.(string)
		if strings.TrimSpace(name) == "" {
			return selfTriggerTarget(caller), nil
		}
		return resolveFunctionTarget(ctx, claims, caller, name)
	}
	targetSchema := map[string]interface{}{"type": "string", "description": "The project or workflow name/tag/path. For a shared project use workspace:work:<id>."}
	callFunction := func(ctx context.Context, caller triggerLinkCaller, target triggerTarget, function string, args map[string]interface{}, submissionID string, notify bool, timeout, wait time.Duration) (string, error) {
		if args == nil {
			args = map[string]interface{}{}
		}
		if options.CheckTarget != nil {
			if err := options.CheckTarget(ctx, target, true); err != nil {
				return "", err
			}
		}
		if options.ExecutionScope != "" {
			ctx = context.WithValue(ctx, structuredFunctionExecutionScopeKey{}, options.ExecutionScope)
			if notify {
				return "", fmt.Errorf("execution agents poll functions action=status; notify must be false")
			}
			if len(submissionID) > 128 || submissionID != "" && strings.TrimSpace(submissionID) == "" {
				return "", fmt.Errorf("submission_id must be nonblank and at most 128 characters")
			}
			// Retry IDs belong to this run/step/group. With no explicit ID,
			// equal function arguments within that scope reuse the same call.
			key := submissionID
			if key == "" {
				encoded, err := json.Marshal(args)
				if err != nil {
					return "", err
				}
				key = crewFunctionSubmissionFingerprint(target, function, string(encoded))
			}
			submissionID = "agent-" + crewFunctionArgumentsFingerprint(options.ExecutionScope+"\x00"+key)
		}
		functions, err := callableFunctions(ctx, target)
		if err != nil {
			return "", err
		}
		fn, ok := findCrewFunction(functions, function)
		if !ok {
			if len(functions) == 0 {
				return "", fmt.Errorf("%s %q offers no functions; ask the project's chat to expose one (a function trigger with typed inputs)", target.Kind, target.Label)
			}
			return "", fmt.Errorf("%s %q has no function %q; it has: %s", target.Kind, target.Label, function, strings.Join(crewFunctionNames(functions), ", "))
		}
		callCaller := caller
		if options.InteractiveOwnCalls && options.ExecutionScope == "" && caller.Stamp.Type == triggerCallerCrew && caller.isTarget(target) && crewProjectOwnedByCaller(userID, target.Path) {
			// The person asked their own Crew to use a published entry point.
			// This is the same caller as a dashboard button or external MCP,
			// rather than a new Crew-to-itself execution chain.
			callCaller = externalCrewCaller(claims)
			callCaller.Path, callCaller.Chat = caller.Path, caller.Chat
		}
		callCtx := context.WithValue(ctx, structuredFunctionCallerSessionKey{}, sessionID)
		if len(turnReachReferences(callCtx)) == 0 && len(parentReq.WorkflowContextPaths) > 0 {
			callCtx = withTurnReachReferences(callCtx, parentReq.WorkflowContextPaths)
		}
		call, err := api.startCrewFunctionCall(callCtx, userID, callCaller, target, fn, args, timeout, submissionID)
		if err != nil {
			return "", err
		}
		if wait > 0 {
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-call.done:
				out := call.snapshot()
				addFunctionCallPending(out, call)
				return jsonOut(out)
			case <-timer.C:
			case <-ctx.Done():
			}
		} else {
			select {
			case <-call.done: // already settled (e.g. a joined call that finished)
				out := call.snapshot()
				addFunctionCallPending(out, call)
				return jsonOut(out)
			default:
			}
		}
		response := call.snapshot()
		addFunctionCallPending(response, call)
		if response["status"] != crewFunctionStatusAwaitingApproval {
			response["status"] = "running"
			if _, joined := response["joined"]; !joined {
				response["note"] = "Started; the target is working on it. Poll with functions action=status, or ask a project target for an update with ask_function_update. Do not call again for the same work."
				if options.ExecutionScope != "" {
					response["note"] = "Started; poll functions action=status until the target finishes. Do not call again for the same work."
				}
			}
		}
		if notify {
			executionID, watchErr := api.startCrewFunctionWatch(parentReq, sessionID, userID, call, timeout)
			if watchErr != nil {
				response["auto_notification"] = "unavailable: " + watchErr.Error() + "; poll with functions action=status"
			} else {
				response["auto_notification"] = map[string]interface{}{"execution_id": executionID}
				response["next"] = "Tell the user what was called and end your turn; the result arrives as an [AUTO-NOTIFICATION] in this chat."
			}
		}
		return jsonOut(response)
	}
	for _, operation := range []string{"define", "delete"} {
		operation := operation
		schema := projectFunctionAuthoringSchema()
		if operation == "delete" {
			schema = map[string]interface{}{"type": "object", "required": []string{"name"}, "properties": map[string]interface{}{"project": targetSchema, "name": map[string]interface{}{"type": "string"}}}
		}
		if err := register("project_functions_"+operation, "Create, replace or remove this project's function using its saved action and typed input contract.", schema, func(ctx context.Context, args map[string]interface{}) (string, error) {
			ctx = withClaims(ctx)
			caller, err := resolveCaller(ctx)
			if err != nil {
				return "", err
			}
			target, err := resolveOptionalTarget(ctx, caller, args["project"])
			if err != nil {
				return "", err
			}
			out, err := manageProjectFunction(ctx, claims, target, args, operation == "delete")
			if err != nil {
				return "", err
			}
			return jsonOut(out)
		}); err != nil {
			return err
		}
	}

	if err := register("project_functions_list", "List the typed functions a project or workflow offers (name, description, input and result schemas). Omit target for this workspace's own functions.", map[string]interface{}{
		"type": "object", "properties": map[string]interface{}{"project": targetSchema},
	}, func(ctx context.Context, args map[string]interface{}) (string, error) {
		ctx = withClaims(ctx)
		caller, err := resolveCaller(ctx)
		if err != nil {
			return "", err
		}
		target, err := resolveOptionalTarget(ctx, caller, args["project"])
		if err != nil {
			return "", err
		}
		if options.CheckTarget != nil {
			if err := options.CheckTarget(ctx, target, false); err != nil {
				return "", err
			}
		}
		functions, err := callableFunctions(ctx, target)
		if err != nil {
			return "", err
		}
		listed := make([]map[string]interface{}, 0, len(functions))
		for _, fn := range functions {
			entry := map[string]interface{}{"name": fn.Name, "description": fn.Description, "input_schema": fn.InputSchema, "result_schema": fn.ResultSchema, "created_by": fn.CreatedBy}
			if fn.RequireApproval {
				entry["require_approval"] = true
			}
			listed = append(listed, entry)
		}
		return jsonOut(map[string]interface{}{"target": target.describe(), "functions": listed, "call_with": "functions action=call(project, function, input)"})
	}); err != nil {
		return err
	}

	if err := register("project_functions_call", "Call a declared function of a project or workflow. In an interactive Builder chat you may also call this project's own published functions as the signed-in person. Arguments are validated against its input schema; the target follows its declared execution policy and returns its final message plus file outputs. Project functions default to their own named tab, retain earlier calls and queue to take turns; execution=new starts a new chat per call. It returns status=running and a call_id; the result arrives later as an [AUTO-NOTIFICATION] unless notify=false. Reuse submission_id after an uncertain retry. Poll with functions action=status and answer pending_inputs with functions action=reply.", map[string]interface{}{
		"type": "object", "required": []string{"project", "function"}, "properties": map[string]interface{}{
			"project":         targetSchema,
			"function":        map[string]interface{}{"type": "string", "description": "Function name from functions action=list."},
			"input":           map[string]interface{}{"type": "object", "description": "Arguments matching the function's input schema."},
			"submission_id":   map[string]interface{}{"type": "string", "minLength": 1, "maxLength": 128, "description": "Stable ID for this intended call; reuse it after an uncertain retry to get the original call_id."},
			"notify":          map[string]interface{}{"type": "boolean", "description": "Resume this chat with the result when it arrives (default true)."},
			"wait_seconds":    map[string]interface{}{"type": "integer", "minimum": 0, "maximum": int(crewFunctionFastWait / time.Second), "description": "Wait up to this long for the result before returning status=running (default 0: return at once)."},
			"timeout_minutes": map[string]interface{}{"type": "integer", "minimum": 1, "maximum": int(triggerTargetMaxTimeout / time.Minute), "description": "How long the call may take before it fails (default 60)."},
		},
	}, func(ctx context.Context, args map[string]interface{}) (string, error) {
		ctx = withClaims(ctx)
		caller, err := resolveCaller(ctx)
		if err != nil {
			return "", err
		}
		raw, _ := args["project"].(string)
		target, err := resolveFunctionTarget(ctx, claims, caller, raw)
		if err != nil {
			return "", err
		}
		function, _ := args["function"].(string)
		callArgs, _ := args["input"].(map[string]interface{})
		if raw, present := args["input"]; present && raw != nil && callArgs == nil {
			return "", fmt.Errorf("input must be a JSON object")
		}
		notify := options.ExecutionScope == ""
		if value, ok := args["notify"].(bool); ok {
			notify = value
		}
		timeout, err := triggerTargetTimeout(args["timeout_minutes"])
		if err != nil {
			return "", err
		}
		submissionID, _ := args["submission_id"].(string)
		return callFunction(ctx, caller, target, function, callArgs, submissionID, notify, timeout, crewFunctionWait(args["wait_seconds"]))
	}); err != nil {
		return err
	}

	callRecord := func(ctx context.Context, args map[string]interface{}) (*crewFunctionCall, triggerLinkCaller, error) {
		caller, err := resolveCaller(ctx)
		if err != nil {
			return nil, triggerLinkCaller{}, err
		}
		id, _ := args["call_id"].(string)
		call := lookupCrewFunctionCall(id)
		if call == nil {
			return nil, caller, fmt.Errorf("unknown function call %q (saved call history is retained across restarts)", id)
		}
		if options.ExecutionScope != "" {
			if call.ExecutionScope != options.ExecutionScope || call.UserID != userID {
				return nil, caller, fmt.Errorf("function call %s belongs to another execution", id)
			}
			current, err := resolveFunctionTarget(ctx, claims, caller, call.TargetPath)
			if err != nil || current.Kind != call.TargetKind || current.stampID() != call.TargetID {
				return nil, caller, fmt.Errorf("function call %s target is unavailable or access denied", id)
			}
			if err := options.CheckTarget(ctx, current, true); err != nil {
				return nil, caller, err
			}
		}
		// A published Code function is served by its own isolated target turn,
		// including calls made by a different person. Legacy chat peer calls
		// keep their original participant checks below.

		return call, caller, nil
	}
	// A call between two chats of one Code belongs to exactly those two chats:
	// this turn's session must be the sending (or receiving) chat.
	isCaller := func(call *crewFunctionCall, caller triggerLinkCaller) bool {
		if call.CallerChatSession != "" && call.CallerChatSession != sessionID {
			return false
		}
		ownTarget := triggerTarget{Kind: call.TargetKind, CrewProfile: call.TargetProfileID, CrewID: call.TargetID}
		if options.InteractiveOwnCalls && call.CallerKind == triggerCallerUser && call.CallerID == userID && call.UserID == userID && caller.isTarget(ownTarget) && canonicalCrewWorkspaceRoot(call.TargetPath) == canonicalCrewWorkspaceRoot(agentProfileRuntimeWorkspace(userID, caller.Path)) && crewProjectOwnedByCaller(userID, call.TargetPath) {
			return true
		}
		return crewFunctionKey(call.CallerKind, call.CallerProfileID, call.CallerID) == crewFunctionKey(caller.Stamp.Type, caller.Stamp.ProfileID, caller.Stamp.ID)
	}
	isTargetOf := func(call *crewFunctionCall, caller triggerLinkCaller) bool {
		if call.TargetChatSession != "" && call.TargetChatSession != sessionID {
			return false
		}

		return crewFunctionKey(call.TargetKind, call.TargetProfileID, call.TargetID) == crewFunctionKey(caller.Stamp.Type, caller.Stamp.ProfileID, caller.Stamp.ID)
	}
	callIDSchema := map[string]interface{}{"type": "string", "description": "call_id from functions action=call, or from the [Function call ...] task you received."}

	if err := register("project_functions_get_call", "Check a function call you made: status, result or error, pending_inputs, the target's latest progress reports, and a short tail of what the target is doing right now. Answer a pending request with functions action=reply. Does not interrupt the target.", map[string]interface{}{
		"type": "object", "required": []string{"call_id"}, "properties": map[string]interface{}{"call_id": callIDSchema, "file": map[string]interface{}{"type": "string"}, "offset": map[string]interface{}{"type": "integer"}, "limit": map[string]interface{}{"type": "integer"}, "after": map[string]interface{}{"type": "integer"}, "after_event": map[string]interface{}{"type": "integer"}},
	}, func(ctx context.Context, args map[string]interface{}) (string, error) {
		ctx = withClaims(ctx)
		call, caller, err := callRecord(ctx, args)
		if err != nil {
			return "", err
		}
		if !isCaller(call, caller) && !isTargetOf(call, caller) {
			return "", fmt.Errorf("function call %s belongs to another caller", call.ID)
		}
		out := call.snapshot()
		api.addCrewFunctionReadDetails(ctx, out, call, externalInt(args, "after", -1), externalInt(args, "limit", 50), externalInt(args, "after_event", -1))
		if name, _ := args["file"].(string); name != "" {
			file, err := readCrewFunctionOutput(ctx, call, name, externalInt(args, "offset", 0), externalInt(args, "limit", 256<<10))
			if err != nil {
				return "", err
			}
			out["file"] = file
		}
		addFunctionCallPending(out, call)
		call.mu.Lock()
		terminal, runID := call.terminalLocked(), call.RunID
		call.mu.Unlock()
		if !terminal && call.TargetChat != "" {
			// A sibling chat call runs in that chat's own conversation.
			out["run_status"] = "idle"
			if api.conversationTurnOccupied(call.TargetChatSession) {
				out["run_status"] = "busy"
			}
			if activity := api.crewFunctionActivity(call.TargetChatSession); activity != nil {
				out["recent_activity"] = activity
			}
		} else if !terminal && call.TargetKind == triggerCallerCrew && runID != "" {
			state, stateErr := api.readTriggerTargetRun(context.WithValue(ctx, declaredFunctionDispatchKey{}, call), userID, call.caller, call.target, call.TriggerID, runID)
			if stateErr != nil {
				return "", fmt.Errorf("cannot check function call %s: %w", call.ID, stateErr)
			}
			out["run_status"] = state.Status
			if activity := api.crewFunctionActivity(crewTargetRunSessionID(state)); activity != nil {
				out["recent_activity"] = activity
			}
		}
		return jsonOut(out)
	}); err != nil {
		return err
	}

	if err := register("project_functions_reply", "Answer a pending input request on a function call you made. Use the request_id in functions action=status.pending_inputs; a listed choice must match exactly. Works for project and workflow targets.", map[string]interface{}{
		"type": "object", "required": []string{"call_id", "request_id", "response"}, "properties": map[string]interface{}{
			"call_id":    callIDSchema,
			"request_id": map[string]interface{}{"type": "string", "description": "Pending request ID from functions action=status."},
			"response":   map[string]interface{}{"type": "string", "description": "Answer or exact listed choice."},
		},
	}, func(ctx context.Context, args map[string]interface{}) (string, error) {
		ctx = withClaims(ctx)
		call, caller, err := callRecord(ctx, args)
		if err != nil {
			return "", err
		}
		if !isCaller(call, caller) || call.UserID != userID {
			return "", fmt.Errorf("only the caller of function call %s can answer its pending input", call.ID)
		}
		// The call may have started before the actor lost access. Resolve the
		// exact target again before letting an answer steer its live turn.
		currentTarget, err := resolveFunctionTarget(ctx, claims, caller, call.TargetPath)
		if err != nil || currentTarget.Kind != call.TargetKind || currentTarget.stampID() != call.TargetID ||
			(currentTarget.Kind == triggerCallerCrew && crewFunctionKey(currentTarget.Kind, currentTarget.CrewProfile, currentTarget.CrewID) != crewFunctionKey(call.TargetKind, call.TargetProfileID, call.TargetID)) ||
			canonicalCrewWorkspaceRoot(crewFunctionRoot(ctx, currentTarget)) != canonicalCrewWorkspaceRoot(call.TargetPath) {
			return "", fmt.Errorf("function call %s target is unavailable or access denied", call.ID)
		}
		requestID, _ := args["request_id"].(string)
		response, _ := args["response"].(string)
		if err := submitFunctionCallInput(call, strings.TrimSpace(requestID), response); err != nil {
			return "", err
		}
		return jsonOut(map[string]interface{}{"call_id": call.ID, "request_id": requestID, "status": "submitted"})
	}); err != nil {
		return err
	}

	if err := register("ask_function_update", "Ask a project that is running your function call how it is going. The question is delivered into its running turn (Project targets only; workflow runs do not take mid-run messages). It answers with report_function_progress; read the answer with functions action=status, or it arrives with the final result.", map[string]interface{}{
		"type": "object", "required": []string{"call_id", "question"}, "properties": map[string]interface{}{
			"call_id":  callIDSchema,
			"question": map[string]interface{}{"type": "string", "description": "What you want to know, self-contained."},
		},
	}, func(ctx context.Context, args map[string]interface{}) (string, error) {
		ctx = withClaims(ctx)
		call, caller, err := callRecord(ctx, args)
		if err != nil {
			return "", err
		}
		if !isCaller(call, caller) || call.UserID != userID {
			return "", fmt.Errorf("only the caller of function call %s can ask for an update", call.ID)
		}
		if call.TargetKind != triggerCallerCrew {
			return "", fmt.Errorf("workflow runs do not accept mid-run messages; use functions action=status for status and progress")
		}
		if call.TargetChat != "" {
			return "", fmt.Errorf("a chat of this project takes no mid-turn questions; read its progress and recent activity with functions action=status")
		}
		question, _ := args["question"].(string)
		if strings.TrimSpace(question) == "" {
			return "", fmt.Errorf("question is required")
		}
		call.mu.Lock()
		terminal, runID := call.terminalLocked() && !call.acceptsLateLocked(), call.RunID
		call.mu.Unlock()
		if terminal {
			return "", fmt.Errorf("function call %s already finished; read it with functions action=status", call.ID)
		}
		message := fmt.Sprintf("[Update request for function call %s] %s\nAnswer with report_function_progress(call_id=%q, message=...) and keep working on the call.", call.ID, strings.TrimSpace(question), call.ID)
		result, err := api.sendToCrewTriggerRun(ctx, userID, call.caller, call.target, call.TriggerID, runID, message)
		if err != nil {
			return "", err
		}
		result["call_id"] = call.ID
		result["next"] = "The answer arrives as a progress report: read it with functions action=status."
		return jsonOut(result)
	}); err != nil {
		return err
	}

	if err := register("report_function_progress", "While working on a function call you received ([Function call <call_id>] task), report a milestone or answer an update request. The caller sees the latest reports without interrupting you.", map[string]interface{}{
		"type": "object", "required": []string{"call_id", "message"}, "properties": map[string]interface{}{
			"call_id": callIDSchema,
			"message": map[string]interface{}{"type": "string"},
			"percent": map[string]interface{}{"type": "number", "minimum": 0, "maximum": 100},
		},
	}, func(ctx context.Context, args map[string]interface{}) (string, error) {
		ctx = withClaims(ctx)
		call, caller, err := callRecord(ctx, args)
		if err != nil {
			return "", err
		}
		if !isTargetOf(call, caller) {
			return "", fmt.Errorf("only the target of function call %s can report its progress", call.ID)
		}
		call.mu.Lock()
		wrongSession := call.IsolatedExecution && call.TargetKind == triggerCallerCrew && call.SessionID != sessionID
		call.mu.Unlock()
		if wrongSession {
			return "", fmt.Errorf("progress belongs to the receiving isolated execution")
		}
		message, _ := args["message"].(string)
		if strings.TrimSpace(message) == "" {
			return "", fmt.Errorf("message is required")
		}
		entry := crewFunctionProgress{At: time.Now().UTC(), Message: strings.TrimSpace(message)}
		if percent, ok := crewFunctionNumber(args["percent"]); ok {
			entry.Percent = &percent
		}
		call.mu.Lock()
		if call.terminalLocked() && !call.acceptsLateLocked() {
			call.mu.Unlock()
			return "", fmt.Errorf("function call %s already finished", call.ID)
		}
		call.Progress = append(call.Progress, entry)
		if len(call.Progress) > crewFunctionProgressKeep {
			call.Progress = call.Progress[len(call.Progress)-crewFunctionProgressKeep:]
		}
		if call.Status == "queued" {
			call.Status = "running"
		}
		call.UpdatedAt = entry.At
		call.mu.Unlock()
		call.appendExecutionMessage("progress", entry.Message)
		return jsonOut(map[string]interface{}{"call_id": call.ID, "recorded": true})
	}); err != nil {
		return err
	}

	return nil
}

// crewFunctionToolName is a tool for defining, calling or answering functions.
func crewFunctionToolName(name string) bool {
	return strings.HasPrefix(name, "project_functions_") || name == "ask_function_update" || name == "report_function_progress"
}
