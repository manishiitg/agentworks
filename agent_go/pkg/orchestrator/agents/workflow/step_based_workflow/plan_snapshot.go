package step_based_workflow

import "context"

type executionPlanContextKey struct{}

// withExecutionPlan scopes a loaded plan to one execution context. Queries and
// subsequent dispatches never replace this snapshot through controller state.
// Runtime fields are populated by the owner before execution starts.
func withExecutionPlan(ctx context.Context, plan *PlanningResponse) context.Context {
	return context.WithValue(ctx, executionPlanContextKey{}, plan)
}

func executionPlanFromContext(ctx context.Context) *PlanningResponse {
	plan, _ := ctx.Value(executionPlanContextKey{}).(*PlanningResponse)
	return plan
}

// ReadCurrentPlan always reads the workspace service; it has no session cache
// and does not mutate execution state.
func (hcpo *StepBasedWorkflowOrchestrator) ReadCurrentPlan(ctx context.Context) (*PlanningResponse, error) {
	if err := hcpo.loadCodeLayout(ctx); err != nil {
		return nil, err
	}
	if hcpo.directCrewScript != nil {
		plan := CrewScriptPlan(hcpo.directCrewScript, hcpo.GetWorkspacePath())
		if hcpo.directCrewScriptConfig != nil {
			plan.Steps[0].(*ScriptedPlanStep).crewScript = hcpo.directCrewScriptConfig
		}
		return plan, nil
	}
	plan, err := readPlanFromFile(ctx, hcpo.GetWorkspacePath(), hcpo.ReadWorkspaceFile)
	if err != nil {
		return nil, err
	}
	if err := hcpo.hydrateCrewScripts(ctx, plan); err != nil {
		return nil, err
	}
	return plan, nil
}
