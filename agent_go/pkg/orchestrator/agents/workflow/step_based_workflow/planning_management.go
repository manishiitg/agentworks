package step_based_workflow

import (
	"fmt"
	"strings"
)

// validateRoutingStepTyped validates that a routing/branch step has all
// required fields. Operates on the shared routeSwitchStep interface (see
// planning_agent.go, PLAT-259) rather than a concrete *RoutingPlanStep, so it
// applies identically to *BranchPlanStep — no-op for every other step type.
func validateRoutingStepTyped(step PlanStepInterface, stepIndex int) error {
	if routingStep, ok := step.(routeSwitchStep); ok {
		if routingStep.GetID() == "" {
			return fmt.Errorf("routing step at index %d (title: %q) is missing required ID field", stepIndex, step.GetTitle())
		}
		if routingStep.GetRoutingQuestionText() == "" {
			return fmt.Errorf("routing step at index %d (title: %q) is missing required routing_question field", stepIndex, step.GetTitle())
		}
		if len(routingStep.GetRoutes()) < 2 {
			return fmt.Errorf("routing step at index %d (title: %q) must have at least 2 routes, got %d", stepIndex, step.GetTitle(), len(routingStep.GetRoutes()))
		}
		routeIDs := make(map[string]bool)
		for _, route := range routingStep.GetRoutes() {
			if route.RouteID == "" {
				return fmt.Errorf("routing step at index %d (title: %q) has a route with empty route_id", stepIndex, step.GetTitle())
			}
			if route.NextStepID == "" {
				return fmt.Errorf("routing step at index %d (title: %q) route %q is missing next_step_id", stepIndex, step.GetTitle(), route.RouteID)
			}
			if routeIDs[route.RouteID] {
				return fmt.Errorf("routing step at index %d (title: %q) has duplicate route_id %q", stepIndex, step.GetTitle(), route.RouteID)
			}
			routeIDs[route.RouteID] = true
		}
		if routingStep.GetDefaultRouteID() != "" && !routeIDs[routingStep.GetDefaultRouteID()] {
			return fmt.Errorf("routing step at index %d (title: %q) has default_route_id %q that doesn't match any route_id", stepIndex, step.GetTitle(), routingStep.GetDefaultRouteID())
		}
	}
	return nil
}

// validatePlanStepIDs recursively validates that all steps have IDs
// Throws error if any step is missing an ID
func validatePlanStepIDsAtPath(steps []PlanStepInterface, pathPrefix string) error {
	for i, step := range steps {
		thisLoc := fmt.Sprintf("%s[%d]", pathPrefix, i)
		if step.GetID() == "" {
			return fmt.Errorf("step at %s is missing required ID field. Step title: %q", thisLoc, step.GetTitle())
		}

		// Validate routing step fields
		if err := validateRoutingStepTyped(step, i); err != nil {
			return err
		}
		var agentRoutes []PlanOrchestrationRoute
		switch agentStep := step.(type) {
		case *AgentPlanStep:
			agentRoutes = agentStep.PredefinedRoutes
		}
		for routeIndex, route := range agentRoutes {
			if route.SubAgentStep == nil {
				continue
			}
			routePath := fmt.Sprintf("%s.predefined_routes[%d].sub_agent_step", thisLoc, routeIndex)
			if err := validatePlanStepIDsAtPath([]PlanStepInterface{route.SubAgentStep}, routePath); err != nil {
				return err
			}
		}
	}
	return nil
}

func validatePlanStepIDs(steps []PlanStepInterface) error {
	return validatePlanStepIDsAtPath(steps, "steps")
}

// collectStepIDsRecursive walks steps and nested todo-task sub-agents and records
// each ID against the location where it was first seen. Returns a duplicate error
// on the first collision it encounters. Empty IDs are skipped — presence is the
// job of validatePlanStepIDs.
func collectStepIDsRecursive(steps []PlanStepInterface, pathPrefix string, seen map[string]string) error {
	for i, step := range steps {
		id := step.GetID()
		thisLoc := fmt.Sprintf("%s[%d] (title: %q)", pathPrefix, i, step.GetTitle())
		if id != "" {
			if prev, dup := seen[id]; dup {
				return fmt.Errorf("duplicate step ID %q: first at %s, again at %s", id, prev, thisLoc)
			}
			seen[id] = thisLoc
		}
		var agentRoutes []PlanOrchestrationRoute
		switch agentStep := step.(type) {
		case *AgentPlanStep:
			agentRoutes = agentStep.PredefinedRoutes
		}
		for routeIndex, route := range agentRoutes {
			if route.SubAgentStep == nil {
				continue
			}
			routePath := fmt.Sprintf("%s.predefined_routes[%d].sub_agent_step", thisLoc, routeIndex)
			if err := collectStepIDsRecursive([]PlanStepInterface{route.SubAgentStep}, routePath, seen); err != nil {
				return err
			}
		}
	}
	return nil
}

// validateStepIDUniqueness enforces that every step ID is unique across the plan —
// main steps, orphan steps, and nested sub-agent steps share the same namespace
// because step IDs are used as learnings/{stepID}/ folder names and collisions
// silently clobber saved scripts and metadata.
func validateStepIDUniqueness(plan *PlanningResponse) error {
	if plan == nil {
		return nil
	}
	seen := make(map[string]string)
	if err := collectStepIDsRecursive(plan.Steps, "steps", seen); err != nil {
		return err
	}
	if err := collectStepIDsRecursive(plan.OrphanSteps, "orphan_steps", seen); err != nil {
		return err
	}
	return nil
}

func validateLoadedPlanStep(typedStep PlanStepInterface, stepIndex int) error {
	switch step := typedStep.(type) {
	case *ScriptedPlanStep:
		if err := validateScriptParameterContract(&step.CommonStepFields); err != nil {
			return fmt.Errorf("invalid script_parameters: %w", err)
		}
		return nil

	case *AgentPlanStep:
		if err := validateAgentStepFieldsTyped(step); err != nil {
			return err
		}
		for i, route := range step.PredefinedRoutes {
			if route.SubAgentStep != nil {
				if err := validateLoadedPlanStep(route.SubAgentStep, i); err != nil {
					return fmt.Errorf("predefined_route[%d] (route_id: %s): %w", i, route.RouteID, err)
				}
			}
		}
		return nil

	case *RoutingPlanStep, *BranchPlanStep:
		if err := validateRoutingStepTyped(step, stepIndex); err != nil {
			return err
		}
		return nil

	default:
		return fmt.Errorf("unsupported step type %T during loaded plan validation", typedStep)
	}
}

func validateLoadedPlanStructure(plan *PlanningResponse) error {
	if err := validateLoadedPlanStructureCore(plan); err != nil {
		return err
	}
	if err := validateNextStepIDReferences(plan); err != nil {
		return err
	}
	if err := validateAgentScriptReferences(plan); err != nil {
		return err
	}
	return nil
}

// validateLoadedPlanStructureCore validates the plan representation while
// deliberately excluding cross-step graph references. Mutation tools use this
// read mode so they can load and repair a graph left dangling by older code;
// every write still calls ValidatePlanStructure and therefore remains atomic.
func validateLoadedPlanStructureCore(plan *PlanningResponse) error {
	if plan == nil {
		return fmt.Errorf("plan is nil")
	}
	if err := validatePlanStepIDs(plan.Steps); err != nil {
		return err
	}
	if err := validateStepIDUniqueness(plan); err != nil {
		return err
	}
	for i, step := range plan.Steps {
		if err := validateLoadedPlanStep(step, i); err != nil {
			return fmt.Errorf("steps[%d] (id=%s): %w", i, step.GetID(), err)
		}
	}
	for i, step := range plan.OrphanSteps {
		if err := validateLoadedPlanStep(step, i); err != nil {
			return fmt.Errorf("orphan_steps[%d] (id=%s): %w", i, step.GetID(), err)
		}
	}
	return nil
}

// nextStepIDSentinelEnd is the literal value that any next_step_id may
// take to mean "end the workflow here" — it is NOT required to match a
// real step ID in the plan.
const nextStepIDSentinelEnd = "end"

// collectKnownStepIDs walks main steps, orphan steps, and sub-agent steps
// inside todo_task predefined routes, returning every declared step ID
// the plan declares. The set is the legal universe for any
// next_step_id reference; anything outside it (other than the "end"
// sentinel) is a dangling reference that would surface at runtime
// only after the LLM had already been billed for the routing
// decision.
func collectKnownStepIDs(plan *PlanningResponse) map[string]struct{} {
	out := make(map[string]struct{})
	if plan == nil {
		return out
	}
	var walk func(steps []PlanStepInterface)
	walk = func(steps []PlanStepInterface) {
		for _, step := range steps {
			if id := step.GetID(); id != "" {
				out[id] = struct{}{}
			}
			switch s := step.(type) {
			case *AgentPlanStep:
				for _, route := range s.PredefinedRoutes {
					if route.SubAgentStep != nil {
						walk([]PlanStepInterface{route.SubAgentStep})
					}
				}
			}
		}
	}
	walk(plan.Steps)
	walk(plan.OrphanSteps)
	return out
}

// validateNextStepIDReferences enforces that every next_step_id
// emitted by deterministic routes references a
// step that actually exists in the plan (or is the "end" sentinel).
// Without this, a typo in plan.json silently goes to LLM execution;
// the routing call gets billed; the workflow then
// dies trying to look up the missing successor with a runtime error
// that is hard to attribute back to the original mistake.
func validateNextStepIDReferences(plan *PlanningResponse) error {
	known := collectKnownStepIDs(plan)
	issues := make([]string, 0)
	ref := func(stepID, fieldDesc, nextID string) {
		nextID = strings.TrimSpace(nextID)
		if nextID == "" || nextID == nextStepIDSentinelEnd {
			return
		}
		if _, ok := known[nextID]; !ok {
			issues = append(issues, fmt.Sprintf("%s in step %q points to missing step %q", fieldDesc, stepID, nextID))
		}
	}
	var walk func(steps []PlanStepInterface)
	walk = func(steps []PlanStepInterface) {
		for _, step := range steps {
			switch s := step.(type) {
			case *ScriptedPlanStep:
				ref(s.GetID(), "next_step_id", s.NextStepID)
			case *RoutingPlanStep:
				for _, route := range s.Routes {
					ref(s.GetID(), fmt.Sprintf("route %q.next_step_id", route.RouteID), route.NextStepID)
				}
			case *BranchPlanStep:
				for _, route := range s.Routes {
					ref(s.GetID(), fmt.Sprintf("route %q.next_step_id", route.RouteID), route.NextStepID)
				}
			case *AgentPlanStep:
				ref(s.GetID(), "next_step_id", s.NextStepID)
				for _, route := range s.PredefinedRoutes {
					if route.SubAgentStep != nil {
						walk([]PlanStepInterface{route.SubAgentStep})
					}
				}
			}
		}
	}
	walk(plan.Steps)
	walk(plan.OrphanSteps)
	if len(issues) == 0 {
		return nil
	}
	return fmt.Errorf(
		"PLAN_GRAPH_INVALID: %d next-step reference(s) point to missing steps:\n- %s\nNo changes were saved. Update every listed route/next-step reference to an existing step ID or \"end\", then retry the mutation",
		len(issues), strings.Join(issues, "\n- "),
	)
}

// populateRuntimeFields populates runtime fields (AgentConfigs, etc.) on plan steps in-place
// This maintains type safety by working directly with plan step types
func populateRuntimeFields(typedStep PlanStepInterface, stepConfigs []StepConfig) error {
	// Match config by step ID
	var agentConfigs *AgentConfigs
	var validationSchemaOverride *ValidationSchema
	stepID := typedStep.GetID()
	if stepID == "" {
		return fmt.Errorf("step is missing required ID field. Step title: %q", typedStep.GetTitle())
	} else if stepConfigs != nil {
		agentConfigs = MatchStepConfigByID(stepID, stepConfigs)
		// Check for validation schema override in step_config.json
		for i := range stepConfigs {
			if stepConfigs[i].ID == stepID && stepConfigs[i].ValidationSchema != nil {
				validationSchemaOverride = stepConfigs[i].ValidationSchema
				break
			}
		}
	}

	// Use type switch to handle different step types
	switch step := typedStep.(type) {
	case *ScriptedPlanStep:
		// Scripted step (may have loops)
		// Populate runtime field directly on plan step
		step.AgentConfigs = agentConfigs
		if validationSchemaOverride != nil {
			step.ValidationSchema = validationSchemaOverride
		}
		return nil

	case *RoutingPlanStep:
		// Routing step: similar to decision step - evaluates a question and routes to one of N next steps
		// Populate runtime field directly on plan step
		step.AgentConfigs = agentConfigs
		if validationSchemaOverride != nil {
			step.ValidationSchema = validationSchemaOverride
		}
		return nil

	case *BranchPlanStep:
		// Branch step: same deterministic switch mechanics as routing, just the
		// small in-flow decision (PLAT-259). Populate runtime field directly.
		step.AgentConfigs = agentConfigs
		if validationSchemaOverride != nil {
			step.ValidationSchema = validationSchemaOverride
		}
		return nil

	case *AgentPlanStep:
		for i := range step.PredefinedRoutes {
			route := &step.PredefinedRoutes[i]
			if route.SubAgentStep != nil {
				if err := populateRuntimeFields(route.SubAgentStep, stepConfigs); err != nil {
					return fmt.Errorf("failed to populate sub-agent step for route '%s': %w", route.RouteID, err)
				}
			}
		}
		step.AgentConfigs = agentConfigs
		if validationSchemaOverride != nil {
			step.ValidationSchema = validationSchemaOverride
		}
		return nil

	default:
		return fmt.Errorf("unknown step type: %T", typedStep)
	}
}

