package server

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// TestCrewInspectionWireContractsMatch verifies that Crew Builder workflow
// inspection server DTOs and response envelopes stay 1:1 with pkg/apicontract.
func TestCrewInspectionWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "crewCodeFile", reflect.TypeOf(crewCodeFile{}), "apicontract.CrewCodeFile", reflect.TypeOf(apicontract.CrewCodeFile{}))
	assertWireStructFieldParity(t, "crewRunFile", reflect.TypeOf(crewRunFile{}), "apicontract.CrewRunFileItem", reflect.TypeOf(apicontract.CrewRunFileItem{}))
	assertWireStructFieldParity(t, "crewTaskStep", reflect.TypeOf(crewTaskStep{}), "apicontract.CrewTaskStep", reflect.TypeOf(apicontract.CrewTaskStep{}))
	assertWireStructFieldParity(t, "crewWorkflowUsesItem", reflect.TypeOf(crewWorkflowUsesItem{}), "apicontract.CrewWorkflowUsesItem", reflect.TypeOf(apicontract.CrewWorkflowUsesItem{}))
	assertWireStructFieldParity(t, "crewWorkflowUses", reflect.TypeOf(crewWorkflowUses{}), "apicontract.CrewWorkflowUses", reflect.TypeOf(apicontract.CrewWorkflowUses{}))

	steps := crewTaskStepsOf(`@step("Fetch data")
def fetch():
    """Load latest records."""
    return []

@step("Summarize")
def summarize():
    return agent("summarize")
`)
	if len(steps) != 2 {
		t.Fatalf("crewTaskStepsOf count = %d, want 2", len(steps))
	}
	if steps[0].Kind != apicontract.CrewTaskStepKindScript || steps[1].Kind != apicontract.CrewTaskStepKindAgent {
		t.Fatalf("unexpected step kinds: %+v", steps)
	}
	if steps[0].Description != "Load latest records." || steps[1].Description != "" {
		t.Fatalf("unexpected step descriptions: %+v", steps)
	}

	rawSteps, err := json.Marshal(apicontract.CrewTaskStepsResponse{
		Files: map[string][]apicontract.CrewTaskStep{"main.py": steps},
	})
	if err != nil {
		t.Fatalf("marshal CrewTaskStepsResponse: %v", err)
	}
	var decodedSteps apicontract.CrewTaskStepsResponse
	if err := json.Unmarshal(rawSteps, &decodedSteps); err != nil {
		t.Fatalf("unmarshal CrewTaskStepsResponse: %v", err)
	}
	if len(decodedSteps.Files["main.py"]) != 2 || decodedSteps.Files["main.py"][1].Kind != apicontract.CrewTaskStepKindAgent {
		t.Fatalf("CrewTaskStepsResponse round-trip mismatch: %+v", decodedSteps)
	}

	rawCode, err := json.Marshal(apicontract.CrewCodeFilesResponse{
		Files: []apicontract.CrewCodeFile{{Name: "main.py", Size: 120, Lines: 8}},
	})
	if err != nil {
		t.Fatalf("marshal CrewCodeFilesResponse: %v", err)
	}
	var decodedCode apicontract.CrewCodeFilesResponse
	if err := json.Unmarshal(rawCode, &decodedCode); err != nil {
		t.Fatalf("unmarshal CrewCodeFilesResponse: %v", err)
	}
	if len(decodedCode.Files) != 1 || decodedCode.Files[0].Name != "main.py" || decodedCode.Files[0].Lines != 8 {
		t.Fatalf("CrewCodeFilesResponse round-trip mismatch: %+v", decodedCode)
	}

	rawRun, err := json.Marshal(apicontract.CrewRunFilesResponse{
		Files: []apicontract.CrewRunFileItem{{Name: "report.md", Path: "Workflow/report/runs/run-1/report.md", Size: 42}},
	})
	if err != nil {
		t.Fatalf("marshal CrewRunFilesResponse: %v", err)
	}
	var decodedRun apicontract.CrewRunFilesResponse
	if err := json.Unmarshal(rawRun, &decodedRun); err != nil {
		t.Fatalf("unmarshal CrewRunFilesResponse: %v", err)
	}
	if len(decodedRun.Files) != 1 || decodedRun.Files[0].Path != "Workflow/report/runs/run-1/report.md" {
		t.Fatalf("CrewRunFilesResponse round-trip mismatch: %+v", decodedRun)
	}

	rawUses, err := json.Marshal(apicontract.CrewWorkflowUses{
		Place:   "Online",
		Inputs:  []apicontract.CrewWorkflowUsesItem{{Name: "topic", Value: "daily", Ready: true}},
		Presets: []string{"default"},
		Keys:    []apicontract.CrewWorkflowUsesItem{{Name: "API_KEY", Ready: false}},
		Apps:    []apicontract.CrewWorkflowUsesItem{{Name: "Slack", Ready: true}},
		Skills:  []string{"panel-data"},
	})
	if err != nil {
		t.Fatalf("marshal CrewWorkflowUses: %v", err)
	}
	var usesMap map[string]any
	if err := json.Unmarshal(rawUses, &usesMap); err != nil {
		t.Fatalf("unmarshal CrewWorkflowUses map: %v", err)
	}
	for _, key := range []string{"place", "inputs", "presets", "keys", "apps", "skills"} {
		if _, ok := usesMap[key]; !ok {
			t.Errorf("CrewWorkflowUses JSON missing required key %q: %s", key, string(rawUses))
		}
	}
}
