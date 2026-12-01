package step_based_workflow

import (
	"fmt"
	"strings"
)

func validateStepRequiredVariables(step PlanStep, values map[string]string) error {
	var missing []string
	for _, name := range step.GetCommonFields().RequiredVariables {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("step %q declares an empty required_variables name", step.GetID())
		}
		if strings.TrimSpace(values[name]) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required launch variables for step %q: %s; supply declared variables at launch or in the selected variable group", step.GetID(), strings.Join(missing, ", "))
	}
	return nil
}

// Follow the known execution path, rather than requiring inputs for every mode.
// A decision produced during execution is checked again at its consumer boundary.
func validateRequiredLaunchVariables(steps []PlanStep, values map[string]string, selections map[string]string, start int, single bool) error {
	visited := map[int]bool{}
	for i := start; i >= 0 && i < len(steps) && !visited[i]; {
		visited[i] = true
		step := steps[i]
		if err := validateStepRequiredVariables(step, values); err != nil {
			return err
		}
		if single {
			return nil
		}
		next := ""
		if _, ok := step.(routeSwitchStep); ok {
			return nil
		} else {
			switch s := step.(type) {
			case *AgentPlanStep:
				next = s.NextStepID
			case *ScriptedPlanStep:
				next = s.NextStepID
			}
		}
		if strings.EqualFold(next, "end") {
			return nil
		}
		if next == "" {
			i++
			continue
		}
		i = planStepIndexByID(steps, next)
	}
	return nil
}

// This is the same immutable run selection used by seedRouteSelectionsForRun.
func (hcpo *StepBasedWorkflowOrchestrator) requiredLaunchRouteSelections() map[string]string {
	if hcpo.executionOptions == nil {
		return nil
	}
	return hcpo.executionOptions.RouteSelections
}
