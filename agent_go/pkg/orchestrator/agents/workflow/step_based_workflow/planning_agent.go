package step_based_workflow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	loggerv2 "github.com/manishiitg/mcpagent/logger/v2"
)

// FlexibleContextOutput handles both string and array types for context_output field
// This prevents JSON parsing errors when LLM returns arrays instead of strings
type FlexibleContextOutput string

// PlanOrchestrationRoute represents a possible route/sub-agent for planning
type PlanOrchestrationRoute struct {
	RouteID       string            `json:"route_id"`                  // Unique ID for this route
	RouteName     string            `json:"route_name"`                // Human-readable name
	Condition     string            `json:"condition"`                 // Condition description (e.g., "If error is authentication-related")
	SubAgentStep  PlanStepInterface `json:"sub_agent_step"`            // The sub-agent step to execute (private, not in main workflow) - must have "type" field
	OrphanStepRef string            `json:"orphan_step_ref,omitempty"` // Optional: reference to a reusable orphan step definition in the same plan
}

// MarshalJSON implements custom marshaling for PlanOrchestrationRoute
// This is needed to properly handle the SubAgentStep field which is a PlanStepInterface
func (r PlanOrchestrationRoute) MarshalJSON() ([]byte, error) {
	type routeJSON struct {
		RouteID       string          `json:"route_id"`
		RouteName     string          `json:"route_name"`
		Condition     string          `json:"condition"`
		SubAgentStep  json.RawMessage `json:"sub_agent_step,omitempty"`
		OrphanStepRef string          `json:"orphan_step_ref,omitempty"`
	}

	result := routeJSON{
		RouteID:       r.RouteID,
		RouteName:     r.RouteName,
		Condition:     r.Condition,
		OrphanStepRef: r.OrphanStepRef,
	}

	// For reusable orphan step references, persist only the reference in plan.json.
	if r.OrphanStepRef != "" {
		result.SubAgentStep = nil
	} else if r.SubAgentStep != nil {
		subAgentJSON, err := json.Marshal(r.SubAgentStep)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal sub_agent_step: %w", err)
		}
		result.SubAgentStep = subAgentJSON
	}

	return json.Marshal(result)
}

// UnmarshalJSON implements custom unmarshaling for PlanOrchestrationRoute
// This is needed to properly handle the SubAgentStep field which is a PlanStepInterface
func (r *PlanOrchestrationRoute) UnmarshalJSON(data []byte) error {
	// First, unmarshal into a temporary struct to extract SubAgentStep as raw JSON
	var temp struct {
		RouteID       string          `json:"route_id"`
		RouteName     string          `json:"route_name"`
		Condition     string          `json:"condition"`
		SubAgentStep  json.RawMessage `json:"sub_agent_step"`
		OrphanStepRef string          `json:"orphan_step_ref,omitempty"`
	}

	if err := json.Unmarshal(data, &temp); err != nil {
		return fmt.Errorf("failed to unmarshal orchestration route: %w", err)
	}

	// Copy basic fields
	r.RouteID = temp.RouteID
	r.RouteName = temp.RouteName
	r.Condition = temp.Condition
	r.OrphanStepRef = temp.OrphanStepRef

	// Unmarshal nested SubAgentStep
	if len(temp.SubAgentStep) > 0 {
		// Check if it's null
		subAgentStepStr := string(temp.SubAgentStep)
		if subAgentStepStr != "null" {
			step, err := unmarshalStepFromJSON(temp.SubAgentStep)
			if err != nil {
				return fmt.Errorf("failed to unmarshal sub_agent_step: %w", err)
			}
			r.SubAgentStep = step
		} else {
			r.SubAgentStep = nil
		}
	} else {
		r.SubAgentStep = nil
	}

	return nil
}

// UnmarshalJSON implements custom unmarshaling for FlexibleContextOutput
// Handles both string and array formats to prevent parsing errors
func (f *FlexibleContextOutput) UnmarshalJSON(data []byte) error {
	// Try to unmarshal as string first
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*f = FlexibleContextOutput(s)
		return nil
	}

	// Try to unmarshal as array
	var arr []string
	if err := json.Unmarshal(data, &arr); err == nil {
		// Join array elements with comma and space
		*f = FlexibleContextOutput(strings.Join(arr, ", "))
		return nil
	}

	// If both fail, return the error from string unmarshal
	return fmt.Errorf(fmt.Sprintf("failed to unmarshal context_output as string or array"), nil)
}

// String returns the string value
func (f FlexibleContextOutput) String() string {
	return string(f)
}

// AgentLLMConfig represents LLM configuration for an agent
type AgentLLMConfig struct {
	ConnectionID   string                 `json:"connection_id,omitempty"`
	PublishedLLMID string                 `json:"published_llm_id,omitempty"` // Optional published LLM registry reference
	Provider       string                 `json:"provider,omitempty"`         // coding-agent CLI, e.g. "claude-code", "codex-cli", "pi-cli"
	ModelID        string                 `json:"model_id,omitempty"`         // e.g., "gpt-4o", "claude-3-5-sonnet-20241022"
	Options        map[string]interface{} `json:"options,omitempty"`          // Provider-specific runtime options
}

// ValidationSchema represents structured validation rules for step outputs
type ValidationSchema struct {
	Files []FileValidationRule `json:"files,omitempty"`
	// DB gates the step on read-only SQL queries against db/db.sqlite — the source
	// of truth — instead of (or alongside) a hand-written output file. Lets a step
	// be validated on what it actually produced in the db, so context_output files
	// don't have to exist just to be validatable.
	DB []DBValidationRule `json:"db,omitempty"`
}

// DBValidationRule asserts on a read-only SQL query against db/db.sqlite.
type DBValidationRule struct {
	Name    string                `json:"name,omitempty"`     // label shown in failure feedback
	SQL     string                `json:"sql"`                // read-only SELECT against db/db.sqlite
	MinRows *int                  `json:"min_rows,omitempty"` // result must have >= N rows
	MaxRows *int                  `json:"max_rows,omitempty"` // result must have <= N rows
	Checks  []JSONValidationCheck `json:"checks,omitempty"`   // JSONPath asserts on the FIRST result row (row = object keyed by column)
}

// UnmarshalJSON implements custom unmarshaling to fix double-escaped regex patterns
// This fixes patterns at the source (during JSON unmarshaling) rather than during validation
func (vs *ValidationSchema) UnmarshalJSON(data []byte) error {
	// Use type alias to avoid infinite recursion
	type Alias ValidationSchema
	alias := (*Alias)(vs)

	// Unmarshal normally first
	if err := json.Unmarshal(data, alias); err != nil {
		return err
	}

	// Fix double-escaped patterns in all checks, file-based and DB-based alike
	// -- both run the same JSONValidationCheck through the same pattern
	// matcher at runtime (pre_validation.go / pre_validation_db.go).
	forEachSchemaCheck(vs, func(_ string, check *JSONValidationCheck) {
		if check.Pattern != "" {
			check.Pattern = fixDoubleEscapedPattern(check.Pattern)
		}
	})

	return nil
}

// forEachSchemaCheck calls fn once for every JSONValidationCheck in the
// schema, across both file-based rules (schema.Files[].JSONChecks) and
// DB-based rules (schema.DB[].Checks) -- the same JSONValidationCheck type,
// evaluated by the same validateJSONCheck/validatePattern logic at runtime
// (pre_validation.go, pre_validation_db.go). label identifies which rule the
// check belongs to, for error messages. Every write-time schema validator
// must walk both rule kinds through this helper: an unsatisfiable or
// malformed check is exactly as real in a DB rule as in a file rule.
func forEachSchemaCheck(schema *ValidationSchema, fn func(label string, check *JSONValidationCheck)) {
	if schema == nil {
		return
	}
	for i := range schema.Files {
		fileRule := &schema.Files[i]
		for j := range fileRule.JSONChecks {
			fn(fmt.Sprintf("File '%s'", fileRule.FileName), &fileRule.JSONChecks[j])
		}
	}
	for i := range schema.DB {
		dbRule := &schema.DB[i]
		label := strings.TrimSpace(dbRule.Name)
		if label == "" {
			label = fmt.Sprintf("DB check #%d", i+1)
		}
		for j := range dbRule.Checks {
			fn(fmt.Sprintf("DB rule '%s'", label), &dbRule.Checks[j])
		}
	}
}

// FileValidationRule represents validation rules for a specific file
type FileValidationRule struct {
	FileName   string                `json:"file_name"`             // e.g., "results.json"
	MustExist  bool                  `json:"must_exist"`            // File must exist
	JSONChecks []JSONValidationCheck `json:"json_checks,omitempty"` // JSON structure checks
}

// JSONValidationCheck represents a validation check on JSON content
type JSONValidationCheck struct {
	Path             string           `json:"path"`                        // JSONPath, e.g., "$.status", "$.databases[0].name"
	MustExist        bool             `json:"must_exist"`                  // Key/path must exist
	ValueType        string           `json:"value_type,omitempty"`        // "string", "number", "boolean", "array", "object"
	MinLength        *int             `json:"min_length,omitempty"`        // For arrays/strings
	MaxLength        *int             `json:"max_length,omitempty"`        // For arrays/strings
	Pattern          string           `json:"pattern,omitempty"`           // Regex for format validation
	MinValue         *float64         `json:"min_value,omitempty"`         // For numbers
	MaxValue         *float64         `json:"max_value,omitempty"`         // For numbers
	ConsistencyCheck *ConsistencyRule `json:"consistency_check,omitempty"` // Compare with other fields
}

// ConsistencyRule represents a consistency check between fields
type ConsistencyRule struct {
	Type            string `json:"type"`              // "equals", "greater_than", "less_than", "array_length", "in_array"
	CompareWithPath string `json:"compare_with_path"` // JSONPath to compare with
}

// AgentConfigs represents per-agent configuration for a step
type AgentConfigs struct {
	ExecutionLLM              *AgentLLMConfig  `json:"execution_llm,omitempty"`
	ExecutionLLMReason        string           `json:"execution_llm_reason,omitempty"`        // PLAT-060. Why this step is pinned to a specific model. Required whenever execution_llm is set — update_step_config rejects the pin without it. A pin outranks execution_tier entirely, so it silently overrides every tier decision above it. Cite the owning architecture_review finding id, and the human_input_id when the pin was user-approved.
	ExecutionTier             string           `json:"execution_tier,omitempty"`              // Persistent execution tier override in tiered mode: "high" | "medium" | "low"
	ExecutionTierReason       string           `json:"execution_tier_reason,omitempty"`       // PLAT-060. Why this step's tier is pinned. Required whenever execution_tier is set — update_step_config rejects the override without it. The tier stays configured until explicitly changed; run counters do not select tiers. Cite the owning architecture_review finding id, and the human_input_id when approved.
	LearningObjective         string           `json:"learning_objective,omitempty"`          // Archived input for the one-off skills converter; put new instructions in the task.
	LearningsAccess           string           `json:"learnings_access,omitempty"`            // Archived input for the one-off skills converter; no execution effect.
	LegacyLockLearnings       *bool            `json:"lock_learnings,omitempty"`              // Archived input only; never consumed by runtime.
	LegacyLockLearningsReason string           `json:"lock_learnings_reason,omitempty"`       // PLAT-263 migration-only audit residue; removed with LegacyLockLearnings.
	SelectedServers           []string         `json:"selected_servers,omitempty"`            // step-level MCP server selection (subset of preset servers)
	SelectedTools             []string         `json:"selected_tools,omitempty"`              // step-level tool selection (format: "server:tool" or "server:*" for all tools)
	EnabledCustomTools        []string         `json:"enabled_custom_tools,omitempty"`        // optional additions, e.g. ["human_tools:get_notification_history"]; baseline is the workspace tools; name send_email or send_slack_message when a step needs them
	UseCodeExecutionMode      *bool            `json:"use_code_execution_mode,omitempty"`     // Step-level code execution mode override (nil = use preset default, true/false = override)
	EnabledSkills             []string         `json:"enabled_skills,omitempty"`              // Step-level skill selection (skill folder names, overrides preset if specified)
	AdditionalReadPaths       []string         `json:"additional_read_paths,omitempty"`       // Extra workflow-relative folders/files this step may read (for example "variables" or "reports/reference.json"). Paths are read-only, must stay inside this workflow, and never widen write access.
	KnowledgebaseAccess       string           `json:"knowledgebase_access,omitempty"`        // "read" | "write" | "read-write" | "none". Empty defaults to "read" so every step can consume shared context; "none" explicitly opts out. A non-empty knowledgebase_contribution promotes an unset mode to "read-write", but writes still require that contribution contract. Read access includes knowledgebase/context/context.md. knowledgebase/context/ is excluded from KB health/fixer passes — user-supplied content is never silently rewritten.
	KnowledgebaseContribution string           `json:"knowledgebase_contribution,omitempty"`  // Legacy automatic KB contribution instruction, archived with its destination by contract 1.0.50.
	CodingAgentTmuxLifecycle  string           `json:"coding_agent_tmux_lifecycle,omitempty"` // Tmux lifecycle for CLI coding providers: "close_on_completion" (default for steps) or "keep_alive" (only when a step intentionally needs the native coding session after completion).
	SuccessfulRuns            *int             `json:"successful_runs,omitempty"`             // System-managed counter. Written by syncSuccessfulRunsToStepConfig after each successful validation; mirrors the authoritative count in learning metadata. Read by the readiness checklist to gauge optimization progress (3+ = ready). Agents must NOT set this directly.
	DescriptionReviewed       *bool            `json:"description_reviewed,omitempty"`        // True when the step description has been reviewed — clarity AND secrets/hardcoded values.
	ReviewNotes               string           `json:"review_notes,omitempty"`                // Free-form rationale covering why config, learning/KB choices, code locks, or description review state are justified.
	DriftReview               *StepDriftReview `json:"drift_review,omitempty"`                // Plan-drift review record: evidence from the last completed plan_drift_review pass over this step, plus a NeedsReview flag every persisted field change or unresolved failed drift check keeps true. Nil (no record yet) or NeedsReview==true both mean "due." Set by that module or its manual slash-command equivalent; never by a step-editing agent directly.
}

// StepDriftReview is the "stale flag" model (superseding the earlier
// null-on-edit design): evidence is preserved across edits rather than
// destroyed, and a step's due-ness is its own NeedsReview flag, not the
// presence/absence of the whole record. Every persisted plan-step field
// change sets NeedsReview=true and leaves everything else untouched; only a
// completed plan_drift_review turn replaces Checks/ReviewedAt/ReviewedBy/
// ReviewedThroughChangeID and clears the flag only when no check remains failed.
// This means a step's last real
// review is always available as evidence, even while a newer edit has made it
// stale — the reviewer reads it plus only the changelog entries after
// ReviewedThroughChangeID, instead of starting from nothing.
type StepDriftReview struct {
	NeedsReview             bool             `json:"needs_review"`
	ReviewedAt              string           `json:"reviewed_at"`                          // RFC3339, of the last completed review
	ReviewedBy              string           `json:"reviewed_by"`                          // e.g. "pulse:plan_drift_review" or a user-invoked slash-command session id
	ReviewedThroughChangeID string           `json:"reviewed_through_change_id,omitempty"` // the latest planning/changelog change_id this review consumed
	Checks                  []StepDriftCheck `json:"checks"`
	// ContractVersion is the planDriftReviewContractVersion (plan_drift_candidates.go)
	// in effect when this review was recorded. A step's own field edits are
	// what NeedsReview tracks; a *global* change to which checks the reviewer
	// turn is required to run (e.g. PLAT-259 phase B adding
	// route_structural_isolation/route_eval_pairing) is not a per-step plan
	// edit and would never set NeedsReview -- so an old review recorded under
	// a lower contract version is treated as due again even though nothing
	// about the step itself changed. Zero (the JSON-omitted default) means
	// "recorded before this field existed," which is always < the current
	// version and therefore always due -- the correct behavior, since no
	// review recorded before this field existed could have run the checks a
	// later contract version added.
	ContractVersion int `json:"contract_version,omitempty"`
}

// StepDriftCheck is the evidence-required record for one drift check against
// one step. Status "fixed" means the check found real drift AND a repair was
// applied in this same review pass — not merely flagged.
type StepDriftCheck struct {
	CheckID  string `json:"check_id"` // stable id, e.g. "report_query_compatibility", "kb_access_mode"
	Status   string `json:"status"`   // "pass" | "fail" | "fixed"
	Evidence string `json:"evidence"` // what was compared and what was found — required, not optional

}

// WorkflowDriftReviewStepID is the reserved step_config.json ID that carries
// the workflow-level (not per-step) drift review record — deletion coverage.
// Deleting a step cascade-removes ITS OWN drift_review record along with its
// step_config.json entry (correct: the step is gone, its per-step evidence is
// moot), but that also means CollectPlanDriftCandidates — which derives its
// candidate set from plan.json's current step list — structurally cannot see
// anything requiring review for a step that no longer exists. A deletion can
// still leave dangling references in dependent artifacts (reports, evals,
// other steps' next_step_id/routes, learnings/KB mentions, DB contracts) that
// need auditing. This sentinel ID reuses the exact same StepDriftReview record
// shape and record_plan_drift_review write path a real step uses — it is
// never a valid plan.json step id, so it can never collide with one, and
// cleanup_orphan_step_configs must explicitly exempt it (it is not "live" in
// plan.json by definition, but is also never orphaned garbage).
type StepType string

const (
	StepTypeScripted StepType = "scripted"
	StepTypeRouting  StepType = "routing"
	StepTypeAgent    StepType = "agent"
	// StepTypeBranch is a small in-flow next-step decision — same executor
	// as StepTypeRouting, distinct type so guidance/reporting/eval tooling
	// can tell it apart from routing, which is now the "route" (major fork)
	// concept. See PLAT-259.
	StepTypeBranch StepType = "branch"
)

// CommonStepFields contains fields shared by all step types
type CommonStepFields struct {
	GoalAgentMigration json.RawMessage `json:"goal_agent_migration,omitempty"` // Historical instructions, never executed or injected.

	RequiredVariables   []string              `json:"required_variables,omitempty"` // Launch values required before this step can run.
	ID                  string                `json:"id"`                           // Stable step ID (generated from title) - required
	Title               string                `json:"title"`
	Description         string                `json:"description"`
	ContextDependencies []string              `json:"context_dependencies"`
	ContextOutput       FlexibleContextOutput `json:"context_output"`              // Use flexible type to handle string or array
	ValidationSchema    *ValidationSchema     `json:"validation_schema,omitempty"` // Optional structured validation schema for step outputs
	// ScriptParameters is the public runtime-input contract for a scripted
	// (scripted) step. Todo-task orchestrators discover this contract from the
	// route and pass matching values to main.py through STEP_PARAMS_JSON.
	ScriptParameters map[string]ScriptParameterDefinition `json:"script_parameters,omitempty"`
	// ScriptParametersSchema is the alternative contract: one full JSON Schema
	// (type object) for the whole parameters object, for nested or constrained
	// inputs. A step declares one or the other, never both (PLAT-432).
	ScriptParametersSchema map[string]interface{} `json:"script_parameters_schema,omitempty"`
	SharedWith             *StepSharing           `json:"shared_with,omitempty"` // Optional: visibility rules for reusable orphan steps
}

// ScriptParameterDefinition describes one input accepted by a scripted step.
// It deliberately stays smaller than full JSON Schema: these values cross a
// workflow boundary and should remain easy for builders, orchestrators, and
// repair agents to understand identically.
type ScriptParameterDefinition struct {
	Type        string        `json:"type"`
	Description string        `json:"description"`
	Required    bool          `json:"required,omitempty"`
	Default     interface{}   `json:"default,omitempty"`
	Enum        []interface{} `json:"enum,omitempty"`
}

// StepSharing defines which agents in the same plan may reuse an orphan step.
type StepSharing struct {
	AgentIDs []string `json:"agent_ids,omitempty"`
}

// PlanStepInterface is the interface that all step types must implement
// PlanStep is a type alias for PlanStepInterface for convenience
type PlanStepInterface interface {
	GetID() string
	GetTitle() string
	GetDescription() string
	GetContextDependencies() []string
	GetContextOutput() FlexibleContextOutput
	GetValidationSchema() *ValidationSchema
	StepType() StepType
	// GetCommonFields returns a copy of common fields for convenience
	GetCommonFields() CommonStepFields
}

// ScriptedPlanStep represents a scripted step
type ScriptedPlanStep struct {
	Type StepType `json:"type"` // Always "scripted" - required for JSON marshaling/unmarshaling
	CommonStepFields
	Script       string                        `json:"script,omitempty"`
	ScriptInputs map[string]ScriptInputBinding `json:"script_inputs,omitempty"`
	crewScript   *CrewScriptConfiguration
	NextStepID   string        `json:"next_step_id,omitempty"` // Optional explicit successor; empty preserves sequential execution
	AgentConfigs *AgentConfigs `json:"-"`                      // runtime: per-agent configuration (LLM, max turns, toggles) - not stored in plan.json
}

// Implement PlanStepInterface for ScriptedPlanStep
func (r *ScriptedPlanStep) GetID() string                           { return r.ID }
func (r *ScriptedPlanStep) GetTitle() string                        { return r.Title }
func (r *ScriptedPlanStep) GetDescription() string                  { return r.Description }
func (r *ScriptedPlanStep) GetContextDependencies() []string        { return r.ContextDependencies }
func (r *ScriptedPlanStep) GetContextOutput() FlexibleContextOutput { return r.ContextOutput }
func (r *ScriptedPlanStep) GetValidationSchema() *ValidationSchema  { return r.ValidationSchema }
func (r *ScriptedPlanStep) StepType() StepType                      { return StepTypeScripted }
func (r *ScriptedPlanStep) GetCommonFields() CommonStepFields       { return r.CommonStepFields }

// MarshalJSON ensures the type field is always set when marshaling
func (r *ScriptedPlanStep) MarshalJSON() ([]byte, error) {
	// Ensure type is set
	r.Type = StepTypeScripted
	// Use type alias to avoid infinite recursion
	type Alias ScriptedPlanStep
	return json.Marshal((*Alias)(r))
}

// RoutingRoute represents a single route option in a routing step
type RoutingRoute struct {
	RouteID    string `json:"route_id"`
	RouteName  string `json:"route_name"`
	Condition  string `json:"condition"`
	NextStepID string `json:"next_step_id"`
}

// RoutingResponse represents the structured response from routing evaluation
type RoutingResponse struct {
	SelectedRouteID string `json:"selected_route_id"` // The selected route ID
	Reasoning       string `json:"reasoning"`         // Reasoning for the selection
}

// routeSwitchStep is implemented by both RoutingPlanStep and BranchPlanStep --
// identical deterministic-switch shape and evaluation logic, just a
// different step-type tag (routing is now the "route"/major-fork concept
// going forward; branch is the small in-flow decision). Lets the shared
// executor (executeRoutingStep in controller_routing.go,
// resolveDeterministicRoutingSelection and its helpers in
// controller_routing_deterministic.go) operate on either without
// duplicating that logic. See PLAT-259.
type routeSwitchStep interface {
	PlanStepInterface
	GetRoutes() []RoutingRoute
	GetDefaultRouteID() string
	GetRouteSourceFile() string
	GetRouteSource() string // "" for a purely preseeded switch; "human" when the branch asks a person if nothing was preseeded (branch only)
	GetRoutingQuestionText() string
	SetSelectedRouteID(string)
	SetRoutingResponse(*RoutingResponse)
}

// RoutingPlanStep represents a deterministic N-way switch.
// Routing steps never execute agents. If an agent/probe/judgment is needed, put
// it in a prior agent step that writes route_selection.json, then point this
// routing step at that file via route_source_file or context_dependencies.
type RoutingPlanStep struct {
	Type StepType `json:"type"` // Always "routing" - required for JSON marshaling/unmarshaling
	CommonStepFields
	RoutingQuestion string           `json:"routing_question"`            // Human-readable route decision prompt; retained for compatibility/readability
	Routes          []RoutingRoute   `json:"routes"`                      // Available routes (min 2, required)
	DefaultRouteID  string           `json:"default_route_id,omitempty"`  // Optional fallback route_id when no route file is available
	RouteSourceFile string           `json:"route_source_file,omitempty"` // Optional route_selection.json source produced by a prior step
	SelectedRouteID string           `json:"-"`                           // runtime: stores selected route ID
	RoutingResponse *RoutingResponse `json:"-"`                           // runtime: stores structured routing response
	AgentConfigs    *AgentConfigs    `json:"-"`                           // runtime: per-agent configuration
}

// Implement PlanStepInterface for RoutingPlanStep
func (r *RoutingPlanStep) GetID() string                           { return r.ID }
func (r *RoutingPlanStep) GetTitle() string                        { return r.Title }
func (r *RoutingPlanStep) GetDescription() string                  { return r.Description }
func (r *RoutingPlanStep) GetContextDependencies() []string        { return r.ContextDependencies }
func (r *RoutingPlanStep) GetContextOutput() FlexibleContextOutput { return r.ContextOutput }
func (r *RoutingPlanStep) GetValidationSchema() *ValidationSchema  { return r.ValidationSchema }
func (r *RoutingPlanStep) StepType() StepType                      { return StepTypeRouting }
func (r *RoutingPlanStep) GetCommonFields() CommonStepFields {
	return r.CommonStepFields
}

// MarshalJSON ensures the type field is always set when marshaling
func (r *RoutingPlanStep) MarshalJSON() ([]byte, error) {
	r.Type = StepTypeRouting
	type Alias RoutingPlanStep
	return json.Marshal((*Alias)(r))
}

// UnmarshalJSON implements custom unmarshaling for RoutingPlanStep
func (r *RoutingPlanStep) UnmarshalJSON(data []byte) error {
	type Alias RoutingPlanStep
	var temp Alias
	if err := json.Unmarshal(data, &temp); err != nil {
		return fmt.Errorf("failed to unmarshal routing step: %w", err)
	}
	*r = RoutingPlanStep(temp)
	return nil
}

// Implement routeSwitchStep for RoutingPlanStep
func (r *RoutingPlanStep) GetRoutes() []RoutingRoute                { return r.Routes }
func (r *RoutingPlanStep) GetDefaultRouteID() string                { return r.DefaultRouteID }
func (r *RoutingPlanStep) GetRouteSourceFile() string               { return r.RouteSourceFile }
func (r *RoutingPlanStep) GetRoutingQuestionText() string           { return r.RoutingQuestion }
func (r *RoutingPlanStep) SetSelectedRouteID(id string)             { r.SelectedRouteID = id }
func (r *RoutingPlanStep) SetRoutingResponse(resp *RoutingResponse) { r.RoutingResponse = resp }

// BranchPlanStep represents a small in-flow deterministic N-way switch.
// Identical mechanics to RoutingPlanStep (never executes an agent, resolves
// its route from a preseeded route_selection.json / route_source_file /
// context_dependencies entry / default_route_id) -- the only difference is
// intent: branch is for a lightweight next-step decision, while routing is
// now the "route" (major sub-workflow fork) concept. See PLAT-259.
type BranchPlanStep struct {
	Type StepType `json:"type"` // Always "branch" - required for JSON marshaling/unmarshaling
	CommonStepFields
	BranchQuestion  string         `json:"branch_question"`             // Human-readable decision prompt; retained for compatibility/readability
	Routes          []RoutingRoute `json:"routes"`                      // Available routes (min 2, required)
	DefaultRouteID  string         `json:"default_route_id,omitempty"`  // Optional fallback route_id when no route file is available
	RouteSourceFile string         `json:"route_source_file,omitempty"` // Optional route_selection.json source produced by a prior step
	RouteSource     string         `json:"route_source,omitempty"`      // "human": when no route was preseeded, ask the person (routes are the options) instead of falling to default_route_id. Successor to yesno/multiple_choice human_input. See controller_branch_human.go.
	// ValuePath is one authored input or prior JSON output reference, for
	// example {{input.kind}}. ValueCases maps exact values to route IDs.
	ValuePath       string            `json:"value_path,omitempty"`
	ValueCases      map[string]string `json:"value_cases,omitempty"`
	SelectedRouteID string            `json:"-"` // runtime: stores selected route ID
	RoutingResponse *RoutingResponse  `json:"-"` // runtime: stores structured routing response
	AgentConfigs    *AgentConfigs     `json:"-"` // runtime: per-agent configuration
}

// Implement PlanStepInterface for BranchPlanStep
func (b *BranchPlanStep) GetID() string                           { return b.ID }
func (b *BranchPlanStep) GetTitle() string                        { return b.Title }
func (b *BranchPlanStep) GetDescription() string                  { return b.Description }
func (b *BranchPlanStep) GetContextDependencies() []string        { return b.ContextDependencies }
func (b *BranchPlanStep) GetContextOutput() FlexibleContextOutput { return b.ContextOutput }
func (b *BranchPlanStep) GetValidationSchema() *ValidationSchema  { return b.ValidationSchema }
func (b *BranchPlanStep) StepType() StepType                      { return StepTypeBranch }
func (b *BranchPlanStep) GetCommonFields() CommonStepFields {
	return b.CommonStepFields
}

// Implement routeSwitchStep for BranchPlanStep
func (b *BranchPlanStep) GetRoutes() []RoutingRoute                { return b.Routes }
func (b *BranchPlanStep) GetDefaultRouteID() string                { return b.DefaultRouteID }
func (b *BranchPlanStep) GetRouteSourceFile() string               { return b.RouteSourceFile }
func (b *BranchPlanStep) GetRoutingQuestionText() string           { return b.BranchQuestion }
func (b *BranchPlanStep) SetSelectedRouteID(id string)             { b.SelectedRouteID = id }
func (b *BranchPlanStep) SetRoutingResponse(resp *RoutingResponse) { b.RoutingResponse = resp }

// MarshalJSON ensures the type field is always set when marshaling
func (b *BranchPlanStep) MarshalJSON() ([]byte, error) {
	b.Type = StepTypeBranch
	type Alias BranchPlanStep
	return json.Marshal((*Alias)(b))
}

// UnmarshalJSON implements custom unmarshaling for BranchPlanStep
func (b *BranchPlanStep) UnmarshalJSON(data []byte) error {
	type Alias BranchPlanStep
	var temp Alias
	if err := json.Unmarshal(data, &temp); err != nil {
		return fmt.Errorf("failed to unmarshal branch step: %w", err)
	}
	*b = BranchPlanStep(temp)
	return nil
}

// These labels are retained only for archived configs. Workflow execution does not grant learning access.
const (
	LearningsAccessRead      = "read"
	LearningsAccessReadWrite = "read-write"
	LearningsAccessNone      = "none"
)

type AgentWriteAccess struct {
	Knowledgebase bool `json:"knowledgebase,omitempty"`
	DB            bool `json:"db,omitempty"`
	Learnings     bool `json:"learnings,omitempty"` // Archived field; never grants access.
}

// UnmarshalJSON rejects per-file scoping attempts on write_access. The access is
// folder-level booleans (knowledgebase/db); authors frequently try
// {"db": true, "paths": ["db/foo.json"]} expecting a single file to be writable.
// Standard decoding silently drops the unknown "paths" key, granting the whole
// db/ folder while the author thinks it was scoped — a real footgun. Catch the
// path-like keys with an explicit, actionable error instead.
func (w *AgentWriteAccess) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for _, key := range []string{"paths", "path", "files", "file"} {
		if _, ok := raw[key]; ok {
			return fmt.Errorf("write_access does not support per-file scoping (%q): it is folder-level booleans only — use {\"db\": true}, {\"knowledgebase\": true}, only", key)
		}
	}
	type alias AgentWriteAccess
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*w = AgentWriteAccess(a)
	return nil
}

type AgentItem struct {
	ID               string            `json:"id"`
	Type             string            `json:"type"` // "user_message" | "prevalidation" | "foreach" | "scripted"
	Kind             string            `json:"kind,omitempty"`
	Title            string            `json:"title,omitempty"`
	Message          string            `json:"message,omitempty"`
	RetainedReason   string            `json:"retained_reason,omitempty"` // reviewed reason this phase follows the description instead of repeating it
	WriteAccess      AgentWriteAccess  `json:"write_access,omitempty"`
	ValidationSchema *ValidationSchema `json:"validation_schema,omitempty"`
	Prevalidation    *ValidationSchema `json:"prevalidation,omitempty"`
	// foreach items: iterate db/db.sqlite table rows, one templated user_message
	// per row. source_sql is a read-only query; each result row binds to '.'.
	SourceSQL     string `json:"source_sql,omitempty"`     // read-only SQL against db/db.sqlite
	MaxIterations int    `json:"max_iterations,omitempty"` // optional cap on rows (0 = all)
	// scripted items run a declared batch of saved scripts, without agent sessions.
	ScriptedSteps []AgentScriptCall `json:"scripted_steps,omitempty"`
	MaxParallel   int               `json:"max_parallel,omitempty"`
	// prevalidation entries: corrective turns allowed on gate failure. Used by the
	// orchestrator's scripted sequence (todo_task); a standalone agent
	// uses its own fixed repair cap. Default 1 when unset.
	MaxCorrections int `json:"max_corrections,omitempty"`
	// Synthetic marks an item the runtime appended itself rather than one an
	// author wrote in plan.json — today only the final validation gate from
	// appendAgentFinalValidation. Never serialized: these items exist
	// only for the duration of a run, and writing them back would turn a
	// generated gate into authored plan content.
	Synthetic bool `json:"-"`
}

type AgentPlanStep struct {
	Type StepType `json:"type"`
	CommonStepFields
	// CrewAgent selects configuration from this workflow's owning Crew. It
	// never selects a conversation to continue or imports that chat's messages.
	Inputs            map[string]ScriptInputBinding `json:"inputs,omitempty"`
	CrewAgent         string                        `json:"crew_agent,omitempty"`
	crewAgentResolved bool                          // runtime snapshot only; never serialized into the plan
	Items             []AgentItem                   `json:"items,omitempty"`
	// Empty contract retains the saved system-charter semantics until reviewed migration.
	PromptContract     string            `json:"prompt_contract,omitempty"`
	SystemRules        string            `json:"system_rules,omitempty"`
	InitialWriteAccess *AgentWriteAccess `json:"initial_write_access,omitempty"`
	// AuthoredPrompt runs the exact system prompt and user messages supplied by
	// the author. It is used by Flows on the shared agent executor.
	AuthoredPrompt          bool                     `json:"authored_prompt,omitempty"`
	SystemPrompt            string                   `json:"system_prompt,omitempty"`
	PredefinedRoutes        []PlanOrchestrationRoute `json:"predefined_routes,omitempty"`
	NextStepID              string                   `json:"next_step_id,omitempty"`
	AgentConfigs            *AgentConfigs            `json:"-"`
	AgentDelegationDecision *AgentDelegationDecision `json:"-"`
}

func (m *AgentPlanStep) GetID() string                           { return m.ID }
func (m *AgentPlanStep) GetTitle() string                        { return m.Title }
func (m *AgentPlanStep) GetDescription() string                  { return m.Description }
func (m *AgentPlanStep) GetContextDependencies() []string        { return m.ContextDependencies }
func (m *AgentPlanStep) GetContextOutput() FlexibleContextOutput { return m.ContextOutput }
func (m *AgentPlanStep) GetValidationSchema() *ValidationSchema  { return m.ValidationSchema }
func (m *AgentPlanStep) StepType() StepType                      { return StepTypeAgent }
func (m *AgentPlanStep) GetCommonFields() CommonStepFields       { return m.CommonStepFields }

func (m *AgentPlanStep) MarshalJSON() ([]byte, error) {
	m.Type = StepTypeAgent
	type Alias AgentPlanStep
	return json.Marshal((*Alias)(m))
}

// UnmarshalJSON handles the interface-valued sub_agent_step fields in optional
// delegation routes. An agent with predefined_routes is still a
// agent plan step; the routes only add bounded, agent-decided
// delegation capabilities to its conversation.
func (m *AgentPlanStep) UnmarshalJSON(data []byte) error {
	type agentSequenceAlias struct {
		Type StepType `json:"type"`
		CommonStepFields
		Inputs              map[string]ScriptInputBinding `json:"inputs,omitempty"`
		CrewAgent           string                        `json:"crew_agent,omitempty"`
		Items               []AgentItem                   `json:"items,omitempty"`
		PromptContract      string                        `json:"prompt_contract,omitempty"`
		SystemRules         string                        `json:"system_rules,omitempty"`
		InitialWriteAccess  *AgentWriteAccess             `json:"initial_write_access,omitempty"`
		AuthoredPrompt      bool                          `json:"authored_prompt,omitempty"`
		SystemPrompt        string                        `json:"system_prompt,omitempty"`
		PredefinedRoutesRaw []json.RawMessage             `json:"predefined_routes,omitempty"`
		NextStepID          string                        `json:"next_step_id,omitempty"`
	}
	var raw agentSequenceAlias
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("failed to unmarshal agent step: %w", err)
	}

	m.Type = StepTypeAgent
	m.CommonStepFields = raw.CommonStepFields
	m.CrewAgent = raw.CrewAgent
	m.Inputs = raw.Inputs
	m.Items = raw.Items
	m.PromptContract = raw.PromptContract
	m.SystemRules = raw.SystemRules
	m.InitialWriteAccess = raw.InitialWriteAccess
	m.AuthoredPrompt = raw.AuthoredPrompt
	m.SystemPrompt = raw.SystemPrompt
	m.NextStepID = raw.NextStepID
	m.PredefinedRoutes = nil
	for i, routeJSON := range raw.PredefinedRoutesRaw {
		var route struct {
			RouteID       string          `json:"route_id"`
			RouteName     string          `json:"route_name"`
			Condition     string          `json:"condition"`
			SubAgentStep  json.RawMessage `json:"sub_agent_step"`
			OrphanStepRef string          `json:"orphan_step_ref,omitempty"`
		}
		if err := json.Unmarshal(routeJSON, &route); err != nil {
			return fmt.Errorf("failed to unmarshal agent predefined_route[%d]: %w", i, err)
		}
		parsed := PlanOrchestrationRoute{
			RouteID:       route.RouteID,
			RouteName:     route.RouteName,
			Condition:     route.Condition,
			OrphanStepRef: route.OrphanStepRef,
		}
		if len(route.SubAgentStep) > 0 && string(route.SubAgentStep) != "null" {
			step, err := unmarshalStepFromJSON(route.SubAgentStep)
			if err != nil {
				return fmt.Errorf("failed to unmarshal sub_agent_step in agent predefined_route[%d]: %w", i, err)
			}
			parsed.SubAgentStep = step
		}
		m.PredefinedRoutes = append(m.PredefinedRoutes, parsed)
	}
	return nil
}

// AgentDelegationDecision represents the structured output from the Orchestrator orchestrator agent
type AgentDelegationDecision struct {
	// Task management (via tools, not structured output - these are for reference)
	TasksCreated   []string `json:"tasks_created,omitempty"`   // IDs of tasks created this turn
	TasksUpdated   []string `json:"tasks_updated,omitempty"`   // IDs of tasks updated this turn
	TasksCompleted []string `json:"tasks_completed,omitempty"` // IDs of tasks completed this turn

	// Agent assignment decision
	NextAction      string `json:"next_action"`                 // "delegate", "complete", "continue"
	SelectedRouteID string `json:"selected_route_id,omitempty"` // Route ID for predefined agent
	UseGenericAgent bool   `json:"use_generic_agent,omitempty"` // Use generic agent instead

	// Delegation instructions
	TodoIDToExecute            string                 `json:"todo_id_to_execute,omitempty"`             // Which todo to work on
	InstructionsToSubAgent     string                 `json:"instructions_to_sub_agent,omitempty"`      // Detailed instructions
	ScriptParameters           map[string]interface{} `json:"script_parameters,omitempty"`              // Typed inputs for a scripted predefined route
	SuccessCriteriaForSubAgent string                 `json:"success_criteria_for_sub_agent,omitempty"` // Measurable criteria

	// Overall status
	AllTasksComplete bool   `json:"all_tasks_complete"`          // True when all todos are completed
	ProgressSummary  string `json:"progress_summary"`            // Human-readable progress
	CompletionReason string `json:"completion_reason,omitempty"` // Why the step is complete
}

// PlanStep is now an alias for PlanStepInterface for convenience
// All code should use PlanStepInterface directly
type PlanStep = PlanStepInterface

// PlanningResponse represents the structured response from planning
// Uses type-safe PlanStepInterface - all plans must be in new format with "type" field
type PlanningResponse struct {
	Objective       string              `json:"objective,omitempty"`
	SuccessCriteria string              `json:"success_criteria,omitempty"`
	Steps           []PlanStepInterface `json:"-"`
	OrphanSteps     []PlanStepInterface `json:"-"`
}

// parseStepFromJSON parses a single step from raw JSON using the type field
func parseStepFromJSON(stepData json.RawMessage, index int, label string) (PlanStepInterface, error) {
	var stepWithType struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}
	if err := json.Unmarshal(stepData, &stepWithType); err != nil {
		return nil, fmt.Errorf("failed to parse %s %d type: %w", label, index, err)
	}

	if stepWithType.Type == "" {
		return nil, fmt.Errorf("%s %d is missing required 'type' field (must be: scripted, agent, routing, or branch)", label, index)
	}

	if stepWithType.Type == "human_input" {
		return nil, fmt.Errorf("%s %d (id %q): human_input steps are retired; ask Builder to replace this step with a supported human interaction before running again. See docs/workflow/human-input-step-retirement.md", label, index, stepWithType.ID)
	}

	switch stepWithType.Type {
	case "scripted", "regular":
		var step ScriptedPlanStep
		if err := json.Unmarshal(stepData, &step); err != nil {
			return nil, fmt.Errorf("failed to parse scripted %s %d: %w", label, index, err)
		}
		step.Type = StepTypeScripted
		return &step, nil
	case "routing":
		var step RoutingPlanStep
		if err := json.Unmarshal(stepData, &step); err != nil {
			return nil, fmt.Errorf("failed to parse routing %s %d: %w", label, index, err)
		}
		return &step, nil
	case "branch":
		var step BranchPlanStep
		if err := json.Unmarshal(stepData, &step); err != nil {
			return nil, fmt.Errorf("failed to parse branch %s %d: %w", label, index, err)
		}
		return &step, nil
	case "agent":
		var step AgentPlanStep
		if err := json.Unmarshal(stepData, &step); err != nil {
			return nil, fmt.Errorf("failed to parse agent %s %d: %w", label, index, err)
		}
		return &step, nil
	default:
		return nil, fmt.Errorf("unknown step type %q in %s %d (must be: scripted, agent, routing, or branch)", stepWithType.Type, label, index)
	}
}

// UnmarshalJSON implements custom unmarshaling for typed steps
func (pr *PlanningResponse) UnmarshalJSON(data []byte) error {
	var temp struct {
		Objective       string            `json:"objective"`
		SuccessCriteria string            `json:"success_criteria"`
		Steps           []json.RawMessage `json:"steps"`
		OrphanSteps     []json.RawMessage `json:"orphan_steps"`
	}
	if err := json.Unmarshal(data, &temp); err != nil {
		return fmt.Errorf("failed to unmarshal plan: %w", err)
	}

	pr.Objective = temp.Objective
	pr.SuccessCriteria = temp.SuccessCriteria
	pr.Steps = make([]PlanStepInterface, len(temp.Steps))
	for i, stepData := range temp.Steps {
		typedStep, err := parseStepFromJSON(stepData, i, "step")
		if err != nil {
			return err
		}
		pr.Steps[i] = typedStep
	}

	if len(temp.OrphanSteps) > 0 {
		pr.OrphanSteps = make([]PlanStepInterface, len(temp.OrphanSteps))
		for i, stepData := range temp.OrphanSteps {
			typedStep, err := parseStepFromJSON(stepData, i, "orphan step")
			if err != nil {
				return err
			}
			pr.OrphanSteps[i] = typedStep
		}
	}

	return nil
}

// MarshalJSON implements custom marshaling for typed steps
func (pr PlanningResponse) MarshalJSON() ([]byte, error) {
	wrappedSteps := make([]json.RawMessage, len(pr.Steps))
	for i, step := range pr.Steps {
		stepJSON, err := json.Marshal(step)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal step %d: %w", i, err)
		}
		wrappedSteps[i] = stepJSON
	}

	result := map[string]interface{}{
		"steps": wrappedSteps,
	}

	if pr.Objective != "" {
		result["objective"] = pr.Objective
	}
	if pr.SuccessCriteria != "" {
		result["success_criteria"] = pr.SuccessCriteria
	}
	if len(pr.OrphanSteps) > 0 {
		wrappedOrphans := make([]json.RawMessage, len(pr.OrphanSteps))
		for i, step := range pr.OrphanSteps {
			stepJSON, err := json.Marshal(step)
			if err != nil {
				return nil, fmt.Errorf("failed to marshal orphan step %d: %w", i, err)
			}
			wrappedOrphans[i] = stepJSON
		}
		result["orphan_steps"] = wrappedOrphans
	}

	return json.Marshal(result)
}

// planFileMutex ensures thread-safe access to plan.json
var planFileMutex sync.Mutex

// PlanFieldChange represents a single field change with old and new values
type PlanFieldChange struct {
	StepID   string      `json:"step_id"`   // Step ID that was changed
	Field    string      `json:"field"`     // Field name (title, description, success_criteria, etc.)
	OldValue interface{} `json:"old_value"` // Old value (can be nil if field didn't exist)
	NewValue interface{} `json:"new_value"` // New value
}

// Every plan-mod tool requires a `reason` field — a one-line rationale captured
// at tool-invocation time so the plan changelog can store the why alongside the
// diff. The schema fragment is hard-coded in each schema; keep them in sync.

// PlanChangelogEntry is one entry in the per-session plan changelog. Each
// successful plan-mod tool call appends one entry to the active session file
// under planning/changelog/.
type PlanChangelogEntry struct {
	ChangeID        string                       `json:"change_id"`
	Timestamp       string                       `json:"timestamp"`                 // ISO 8601 UTC
	Tool            string                       `json:"tool"`                      // tool name (e.g. "update_scripted_step")
	Reason          string                       `json:"reason"`                    // mandatory rationale supplied by the agent
	StepIDs         []string                     `json:"step_ids,omitempty"`        // affected step IDs
	Changes         []PlanFieldChange            `json:"changes,omitempty"`         // per-field old/new values when known
	AddedSteps      []json.RawMessage            `json:"added_steps,omitempty"`     // full JSON of steps added (for revert)
	DeletedSteps    []json.RawMessage            `json:"deleted_steps,omitempty"`   // full JSON of steps deleted (for revert)
	ArtifactReview  *PlanChangelogArtifactReview `json:"artifact_review,omitempty"` // Pulse Artifact Review completion metadata
	Target          string                       `json:"target"`                    // canonical artifact path or surface
	BeforeRef       string                       `json:"before_ref"`                // immutable digest of the pre-mutation state
	AfterRef        string                       `json:"after_ref"`                 // immutable digest of the post-mutation state
	NoOp            bool                         `json:"no_op,omitempty"`           // true when BeforeSnapshot/AfterSnapshot were both real and identical
	Actor           string                       `json:"actor"`                     // managed mutation authority
	DependencyClass string                       `json:"dependency_class"`          // review domain affected by the mutation
	Origin          PlanChangeOrigin             `json:"origin"`

	// BeforeSnapshot / AfterSnapshot are the actual target-artifact content
	// before and after the mutation, captured by the caller. When set, these
	// — not Changes — are what BeforeRef/AfterRef hash, so the recorded refs
	// always reflect the real artifact instead of a caller-reported diff
	// that can be incomplete or entirely absent (PLAT-033: before_ref ==
	// after_ref == sha256("[]") whenever a caller left Changes empty, even
	// though the artifact demonstrably changed). Never persisted — only the
	// resulting hashes are, not the raw content.
	BeforeSnapshot interface{} `json:"-"`
	AfterSnapshot  interface{} `json:"-"`
}

type PlanChangelogArtifactReview struct {
	Done          bool                                   `json:"done"`
	ReviewedAt    string                                 `json:"reviewed_at,omitempty"`
	ReviewedBy    string                                 `json:"reviewed_by,omitempty"`
	Result        string                                 `json:"result,omitempty"`
	ReportEntryID string                                 `json:"report_entry_id,omitempty"`
	Surfaces      map[string]PlanDependencySurfaceReview `json:"surfaces,omitempty"`
}

type PlanDependencySurfaceReview struct {
	Disposition string   `json:"disposition"`
	Evidence    []string `json:"evidence,omitempty"`
}

// PlanChangelog is the per-session changelog file under planning/changelog/.
type PlanChangelog struct {
	Entries []PlanChangelogEntry `json:"entries"`
}

// Session-file tracking — one file per workshop run, rotated after an hour
// of inactivity.
var (
	planChangelogSessionMutex sync.Mutex
	planChangelogSessionFile  string
	planChangelogSessionStart time.Time
)

// logPlanChange is the non-fatal wrapper every plan-mod executor calls after a
// successful writePlanToFile. A changelog write failure is logged at warn
// level but never blocks the actual plan mutation.
// planChangelogWritingKey marks a context that is inside writePlanChangelogEntry.
type planChangelogWritingKey struct{}

func logPlanChange(
	ctx context.Context,
	workspacePath string,
	entry PlanChangelogEntry,
	readFile func(context.Context, string) (string, error),
	writeFile func(context.Context, string, string) error,
	logger loggerv2.Logger,
) {
	if err := writePlanChangelogEntry(ctx, workspacePath, entry, readFile, writeFile, logger); err != nil {
		logger.Warn(fmt.Sprintf("⚠️ Plan changelog write failed (non-fatal): %v", err))
	}
}

// writePlanChangelogEntry appends entry to the active session changelog file
// under planning/changelog/. The file is created if missing; subsequent calls
// within the same hour append to the same file. Errors are logged at warn
// level by the caller — a changelog write must never block the actual plan
// mutation.
func writePlanChangelogEntry(
	ctx context.Context,
	workspacePath string,
	entry PlanChangelogEntry,
	readFile func(context.Context, string) (string, error),
	writeFile func(context.Context, string, string) error,
	logger loggerv2.Logger,
) error {
	// Writing the changelog file can itself rewrite workflow.json (a manifest read that migrates it), which logs a change
	// of its own. That nested entry is part of this one: it must not wait on the lock this call already holds.
	if ctx.Value(planChangelogWritingKey{}) != nil {
		return nil
	}
	ctx = context.WithValue(ctx, planChangelogWritingKey{}, true)
	planChangelogSessionMutex.Lock()
	defer planChangelogSessionMutex.Unlock()

	now := time.Now().UTC()
	if planChangelogSessionFile == "" || now.Sub(planChangelogSessionStart) > time.Hour {
		planChangelogSessionStart = now
		planChangelogSessionFile = fmt.Sprintf("changelog-%s.json", now.Format("2006-01-02-15-04-05"))
		logger.Info(fmt.Sprintf("📝 Plan changelog: starting new session file %s", planChangelogSessionFile))
	}

	if entry.Timestamp == "" {
		entry.Timestamp = now.Format(time.RFC3339)
	}
	entry.Origin = planChangeOriginFromContext(ctx, workspacePath)

	completePlanChangelogEntry(&entry)
	if entry.ChangeID == "" {
		entry.ChangeID = strings.TrimPrefix(artifactContentRef(map[string]interface{}{
			"timestamp": entry.Timestamp, "tool": entry.Tool, "target": entry.Target,
			"before_ref": entry.BeforeRef, "after_ref": entry.AfterRef,
			"session_id": entry.Origin.SessionID,
		}), "sha256:")[:20]
		entry.ChangeID = "change-" + entry.ChangeID
	}

	relPath := filepath.Join("planning", "changelog", planChangelogSessionFile)
	changelogPath := normalizePathForWorkspaceAPI(relPath, workspacePath)

	var clog PlanChangelog
	if existing, err := readFile(ctx, changelogPath); err == nil && strings.TrimSpace(existing) != "" {
		if err := json.Unmarshal([]byte(existing), &clog); err != nil {
			logger.Warn(fmt.Sprintf("⚠️ Plan changelog: failed to parse existing file, starting fresh: %v", err))
			clog = PlanChangelog{}
		}
	}
	clog.Entries = append(clog.Entries, entry)

	data, err := json.MarshalIndent(clog, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal plan changelog: %w", err)
	}
	writeCtx := withPlanningFileMutationWriteAccess(ctx, workspacePath, filepath.Join("changelog", planChangelogSessionFile))
	if err := writeFile(writeCtx, changelogPath, string(data)); err != nil {
		return fmt.Errorf("write plan changelog: %w", err)
	}
	logger.Info(fmt.Sprintf("📝 Plan changelog: %s — %s", entry.Tool, entry.Reason))
	return nil
}

func artifactContentRef(value interface{}) string {
	encoded, _ := json.Marshal(value)
	sum := sha256.Sum256(encoded)
	return fmt.Sprintf("sha256:%x", sum[:])
}

func completePlanChangelogEntry(entry *PlanChangelogEntry) {
	if entry == nil {
		return
	}
	tool := strings.ToLower(strings.TrimSpace(entry.Tool))
	if entry.Target == "" {
		switch {
		case strings.Contains(tool, "learning"):
			entry.Target = "learnings/_global"
		case strings.Contains(tool, "workflow_config"):
			entry.Target = "workflow.json"
		case strings.Contains(tool, "step_config"):
			entry.Target = "planning/step_config.json"
		default:
			entry.Target = "planning/plan.json"
		}
	}
	if entry.BeforeRef == "" {
		switch {
		case entry.BeforeSnapshot != nil:
			entry.BeforeRef = artifactContentRef(entry.BeforeSnapshot)
		case len(entry.DeletedSteps) > 0:
			// No explicit snapshot, but the caller captured the real
			// pre-mutation content as DeletedSteps (e.g. delete_plan_steps,
			// delete_agent_route) — hash that instead of collapsing to
			// the empty-Changes placeholder (PLAT-074).
			entry.BeforeRef = artifactContentRef(entry.DeletedSteps)
		default:
			before := make([]interface{}, 0, len(entry.Changes))
			for _, change := range entry.Changes {
				before = append(before, change.OldValue)
			}
			entry.BeforeRef = artifactContentRef(before)
		}
	}
	if entry.AfterRef == "" {
		switch {
		case entry.AfterSnapshot != nil:
			entry.AfterRef = artifactContentRef(entry.AfterSnapshot)
		case len(entry.AddedSteps) > 0:
			// Same fallback for the add side (e.g. add_scripted_step and its
			// siblings) — AddedSteps already carries the real added content.
			entry.AfterRef = artifactContentRef(entry.AddedSteps)
		default:
			after := make([]interface{}, 0, len(entry.Changes))
			for _, change := range entry.Changes {
				after = append(after, change.NewValue)
			}
			entry.AfterRef = artifactContentRef(after)
		}
	}
	// Only claim a no-op when both sides came from a real snapshot — an empty
	// Changes list with no snapshot is "unknown," not "nothing changed."
	if entry.BeforeSnapshot != nil && entry.AfterSnapshot != nil && entry.BeforeRef == entry.AfterRef {
		entry.NoOp = true
	}
	if entry.Actor == "" {
		entry.Actor = "managed_tool:" + strings.TrimSpace(entry.Tool)
	}
	if entry.DependencyClass == "" {
		switch {
		case strings.HasPrefix(entry.Target, "knowledgebase/"):
			entry.DependencyClass = "knowledge_base"
		case strings.Contains(tool, "evaluation"):
			entry.DependencyClass = "evaluation_contract"
		case strings.Contains(tool, "learning"):
			entry.DependencyClass = "runtime_guidance"
		case strings.Contains(tool, "workflow_config") || strings.Contains(tool, "step_config"):
			entry.DependencyClass = "runtime_configuration"
		default:
			entry.DependencyClass = "workflow_plan"
		}
	}
}

// readPlanFromFile reads plan.json from the workspace.
// Uses normalizePathForWorkspaceAPI to build the full path, so the readFile function
// does not need to auto-prepend the workspace path (works with both orchestrator and chat-mode readers).
func readPlanFromFile(ctx context.Context, workspacePath string, readFile func(context.Context, string) (string, error)) (*PlanningResponse, error) {
	return readPlanFromFileWithGraphValidation(ctx, workspacePath, readFile, true)
}

func readPlanFromFileWithGraphValidation(ctx context.Context, workspacePath string, readFile func(context.Context, string) (string, error), validateGraph bool) (*PlanningResponse, error) {
	planPath := normalizePathForWorkspaceAPI(filepath.Join("planning", "plan.json"), workspacePath)

	planFileMutex.Lock()
	defer planFileMutex.Unlock()

	content, err := readFile(ctx, planPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read plan.json: %w", err)
	}

	var plan PlanningResponse
	if err := json.Unmarshal([]byte(content), &plan); err != nil {
		return nil, fmt.Errorf("failed to parse plan.json: %w", err)
	}
	if err := resolvePlanOrphanStepRefs(&plan); err != nil {
		return nil, fmt.Errorf("failed to resolve orphan step references in plan.json: %w", err)
	}
	validate := validateLoadedPlanStructureCore
	if validateGraph {
		validate = validateLoadedPlanStructure
	}
	if err := validate(&plan); err != nil {
		return nil, fmt.Errorf("plan.json uses an invalid or legacy format: %w", err)
	}

	return &plan, nil
}

// unmarshalStepFromJSON unmarshals a single step from JSON by checking its type field
// This is a helper function used by custom UnmarshalJSON methods for step types with nested steps
func unmarshalStepFromJSON(stepData json.RawMessage) (PlanStepInterface, error) {
	// Check for type field
	var stepWithType struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(stepData, &stepWithType); err != nil {
		return nil, fmt.Errorf("failed to parse step type: %w", err)
	}

	// Default to "scripted" type if not specified (common for sub_agent_steps in routes)
	stepType := stepWithType.Type
	if stepType == "" {
		stepType = "scripted"
	}

	// Unmarshal based on type
	var typedStep PlanStepInterface
	switch stepType {
	case "scripted", "regular":
		var step ScriptedPlanStep
		if err := json.Unmarshal(stepData, &step); err != nil {
			return nil, fmt.Errorf("failed to parse scripted step: %w", err)
		}
		// Ensure Type field is set (may be empty if not in JSON)
		step.Type = StepTypeScripted
		typedStep = &step
	case "routing":
		var step RoutingPlanStep
		if err := json.Unmarshal(stepData, &step); err != nil {
			return nil, fmt.Errorf("failed to parse routing step: %w", err)
		}
		step.Type = StepTypeRouting
		typedStep = &step
	case "branch":
		var step BranchPlanStep
		if err := json.Unmarshal(stepData, &step); err != nil {
			return nil, fmt.Errorf("failed to parse branch step: %w", err)
		}
		step.Type = StepTypeBranch
		typedStep = &step
	case "agent":
		var step AgentPlanStep
		if err := json.Unmarshal(stepData, &step); err != nil {
			return nil, fmt.Errorf("failed to parse agent step: %w", err)
		}
		step.Type = StepTypeAgent
		typedStep = &step
	default:
		return nil, fmt.Errorf("unknown step type %q (must be: scripted, agent, routing, or branch)", stepType)
	}

	return typedStep, nil
}

func equalValidationSchemas(a, b *ValidationSchema) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	aJSON, _ := json.Marshal(a)
	bJSON, _ := json.Marshal(b)
	return string(aJSON) == string(bJSON)
}

// updateSingleStep is a helper function that updates a single step in the plan
// Returns the step index and field changes for changelog
// findStepByID recursively searches for a step with the given ID in the plan steps.
// It returns the step interface, its index at the current level, and the slice it belongs to.
func findStepByID(steps []PlanStepInterface, id string) (PlanStepInterface, int, []PlanStepInterface) {
	for i, step := range steps {
		if step.GetID() == id {
			return step, i, steps
		}

		// Search in nested structures
		switch s := step.(type) {
		case *AgentPlanStep:
			for _, route := range s.PredefinedRoutes {
				if route.SubAgentStep != nil {
					if foundStep, idx, slice := findStepByID([]PlanStepInterface{route.SubAgentStep}, id); foundStep != nil {
						return foundStep, idx, slice
					}
				}
			}
		}
	}
	return nil, -1, nil
}

func validateAgentDelegationRoutes(title, stepID string, routes []PlanOrchestrationRoute) error {
	for i, route := range routes {
		if route.RouteID == "" {
			return fmt.Errorf("step (title: %q, ID: %s) has predefined_route[%d] with missing required route_id field", title, stepID, i)
		}
		if route.RouteName == "" {
			return fmt.Errorf("step (title: %q, ID: %s) has predefined_route[%d] (route_id: %s) with missing required route_name field", title, stepID, i, route.RouteID)
		}
		if route.SubAgentStep == nil {
			return fmt.Errorf("step (title: %q, ID: %s) has predefined_route[%d] (route_id: %s) with missing required sub_agent_step field", title, stepID, i, route.RouteID)
		}
		if route.SubAgentStep.GetID() == "" {
			return fmt.Errorf("step (title: %q, ID: %s) has predefined_route[%d] (route_id: %s) with sub_agent_step missing required ID field", title, stepID, i, route.RouteID)
		}
		if route.SubAgentStep.GetID() != route.RouteID {
			return fmt.Errorf("step (title: %q, ID: %s) has predefined_route[%d] with mismatched IDs: route_id=%q but sub_agent_step.id=%q. For agent routes, use a single canonical ID only", title, stepID, i, route.RouteID, route.SubAgentStep.GetID())
		}
		if route.SubAgentStep.GetTitle() == "" {
			return fmt.Errorf("step (title: %q, ID: %s) has predefined_route[%d] (route_id: %s) with sub_agent_step missing required title field", title, stepID, i, route.RouteID)
		}
		switch subStep := route.SubAgentStep.(type) {
		case *AgentPlanStep:
			if err := validateAgentStepFieldsTyped(subStep); err != nil {
				return fmt.Errorf("step (title: %q, ID: %s) predefined_route[%d] (route_id: %s): %w", title, stepID, i, route.RouteID, err)
			}
		case *ScriptedPlanStep:
			if err := validateScriptParameterContract(&subStep.CommonStepFields); err != nil {
				return fmt.Errorf("step (title: %q, ID: %s) predefined_route[%d] (route_id: %s) has invalid script_parameters: %w", title, stepID, i, route.RouteID, err)
			}
		}
	}
	return nil
}

func validateAgentStepFieldsTyped(step *AgentPlanStep) error {
	if step == nil {
		return fmt.Errorf("agent step is nil")
	}
	if strings.TrimSpace(step.ID) == "" {
		return fmt.Errorf("agent step (title: %q) is missing required id field", step.Title)
	}
	if strings.TrimSpace(step.Title) == "" {
		return fmt.Errorf("agent step (ID: %s) is missing required title field", step.ID)
	}
	if strings.TrimSpace(step.Description) == "" {
		return fmt.Errorf("agent step (title: %q, ID: %s) is missing required description field", step.Title, step.ID)
	}
	if err := validateStepInputBindings(step.Inputs, step.ContextDependencies); err != nil {
		return fmt.Errorf("step %q: %w", step.ID, err)
	}
	if step.PromptContract != "" && step.PromptContract != AgentDescriptionFirstPromptContract {
		return fmt.Errorf("agent step %q has unknown prompt_contract %q", step.ID, step.PromptContract)
	}
	if step.AuthoredPrompt && step.PromptContract != "" {
		return fmt.Errorf("agent step %q: authored_prompt cannot use a generated prompt_contract", step.ID)
	}
	if len(step.Items) == 0 && !agentDescriptionFirst(step) {
		return fmt.Errorf("agent step (title: %q, ID: %s) must include at least one item under the legacy or authored prompt contract", step.Title, step.ID)
	}
	if agentDescriptionFirst(step) {
		for _, item := range step.Items {
			if item.ID == AgentDescriptionTurnID {
				return fmt.Errorf("agent step %q: item id %q is reserved for the description turn", step.ID, item.ID)
			}
		}
	}
	if step.AuthoredPrompt {
		if strings.TrimSpace(step.SystemPrompt) == "" {
			return fmt.Errorf("agent step %q: authored_prompt requires system_prompt", step.ID)
		}
		if lastType := strings.TrimSpace(step.Items[len(step.Items)-1].Type); lastType != "" && lastType != "user_message" {
			return fmt.Errorf("agent step %q: authored_prompt must end with a user_message that returns JSON", step.ID)
		}
	}
	seen := make(map[string]bool, len(step.Items))
	for i, item := range step.Items {
		if strings.TrimSpace(item.ID) == "" {
			return fmt.Errorf("agent step %q item[%d] is missing required id", step.ID, i)
		}
		if seen[item.ID] {
			return fmt.Errorf("agent step %q has duplicate item id %q", step.ID, item.ID)
		}
		seen[item.ID] = true
		itemType := strings.TrimSpace(item.Type)
		if itemType == "" {
			itemType = "user_message"
		}
		if itemType != "scripted" && (len(item.ScriptedSteps) > 0 || item.MaxParallel != 0) {
			return fmt.Errorf("agent item %q: scripted_steps/max_parallel require type scripted", item.ID)
		}
		switch itemType {
		case "scripted":
			if err := validateAgentScriptItem(item); err != nil {
				return err
			}
		case "user_message":
			if strings.TrimSpace(item.Message) == "" {
				return fmt.Errorf("agent step %q item %q is a user_message but message is empty", step.ID, item.ID)
			}
		case "code":
			return fmt.Errorf("agent step %q item %q uses removed type \"code\"; ask Builder to replace it with a standalone scripted step", step.ID, item.ID)
		case "prevalidation":
			if item.ValidationSchema == nil && item.Prevalidation == nil && step.ValidationSchema == nil {
				return fmt.Errorf("agent step %q item %q is prevalidation but no validation_schema/prevalidation exists", step.ID, item.ID)
			}
		case "foreach":
			if strings.TrimSpace(item.SourceSQL) == "" {
				return fmt.Errorf("agent step %q item %q is foreach but source_sql is empty", step.ID, item.ID)
			}
			if strings.TrimSpace(item.Message) == "" {
				return fmt.Errorf("agent step %q item %q is foreach but message (the per-row template) is empty", step.ID, item.ID)
			}
		default:
			return fmt.Errorf("agent step %q item %q has unsupported type %q", step.ID, item.ID, item.Type)
		}
		if step.AuthoredPrompt && itemType != "user_message" && itemType != "scripted" {
			return fmt.Errorf("agent step %q item %q: authored_prompt supports only user_message and scripted items", step.ID, item.ID)
		}

		// NOTE: per-item write access (db/kb/learnings) is intentionally NOT
		// validated from the message prose here. Detecting "this item writes the
		// db" from natural language is unreliable (false negatives like "upsert
		// into trade_ideas", false positives on descriptive text), so we don't
		// gate plans on a guess. Enforcement lives at the runtime folder guard
		// (the source of truth — it blocks the write and emits an actionable
		// "grant write_access.db" failure), and structured signals (kind /
		// item kind can auto-grant via resolveAgentItemWriteAccess. The
		// authoring contract is carried by guidance, not a prose regex.
	}
	if err := validateAgentDelegationRoutes(step.Title, step.ID, step.PredefinedRoutes); err != nil {
		return err
	}
	if err := validateAgentNestingDepth(step, 0); err != nil {
		return err
	}
	return nil
}

func setStepIdentity(step PlanStepInterface, id, title string) error {
	switch s := step.(type) {
	case *ScriptedPlanStep:
		s.ID = id
		if strings.TrimSpace(s.Title) == "" {
			s.Title = title
		}
	case *RoutingPlanStep:
		s.ID = id
		if strings.TrimSpace(s.Title) == "" {
			s.Title = title
		}
	case *BranchPlanStep:
		s.ID = id
		if strings.TrimSpace(s.Title) == "" {
			s.Title = title
		}
	case *AgentPlanStep:
		s.ID = id
		if strings.TrimSpace(s.Title) == "" {
			s.Title = title
		}
	default:
		return fmt.Errorf("unsupported sub_agent_step type %T for identity normalization", step)
	}
	return nil
}

func validateAgentNestingDepth(step PlanStepInterface, todoRouteDepth int) error {
	var routes []PlanOrchestrationRoute
	switch s := step.(type) {
	case *AgentPlanStep:
		routes = s.PredefinedRoutes
	}
	if len(routes) > 0 {
		if todoRouteDepth > 1 {
			return fmt.Errorf(
				"delegating agent step %q (ID: %s) exceeds the supported nesting depth. Only one nested delegation layer is allowed under an agent route",
				step.GetTitle(),
				step.GetID(),
			)
		}
		for i, route := range routes {
			if route.SubAgentStep == nil {
				continue
			}
			if err := validateAgentNestingDepth(route.SubAgentStep, todoRouteDepth+1); err != nil {
				return fmt.Errorf("predefined_route[%d] (route_id: %s): %w", i, route.RouteID, err)
			}
		}
	}
	return nil
}

