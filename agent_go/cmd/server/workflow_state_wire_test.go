package server

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	todo_creation_human "github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/agents/workflow/step_based_workflow"
	orchtypes "github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/types"
)

// TestWorkflowStateWireContractsMatch pins GET /api/workspace/state, GET /api/workspace/run-evidence and
// GET /api/workflow/active-executions to pkg/apicontract. The server keeps its
// own structs (run_metadata.json is storage), so every pair must match on JSON
// names, and a fully populated reply must decode strictly into the contract.
func TestWorkflowStateWireContractsMatch(t *testing.T) {
	pairs := []struct {
		name         string
		server, wire any
	}{
		{"ActiveWorkflowExecution", ActiveWorkflowExecution{}, apicontract.ActiveWorkflowExecution{}},
		{"RunMetadataLLM", RunMetadataLLM{}, apicontract.RunMetadataLLM{}},
		{"RunMetadataModels", RunMetadataModels{}, apicontract.RunMetadataModels{}},
		{"RunMetadataFailedStep", RunMetadataFailedStep{}, apicontract.RunMetadataFailedStep{}},
		{"PythonAskEvidence", todo_creation_human.PythonAskEvidence{}, apicontract.RunPythonAsk{}},
		{"PythonStepEvidence", todo_creation_human.PythonStepEvidence{}, apicontract.RunPythonStep{}},
		{"PythonAgentEvidence", todo_creation_human.PythonAgentEvidence{}, apicontract.RunPythonAgent{}},
		{"PythonRunEvidence", todo_creation_human.PythonRunEvidence{}, apicontract.RunPythonEvidence{}},
		{"RunMetadata", RunMetadata{}, apicontract.RunMetadata{}},
		{"StepProgress", StepProgress{}, apicontract.StepProgress{}},
		{"RunFolderInfo", RunFolderInfo{}, apicontract.RunFolderInfo{}},
		{"Variable", Variable{}, apicontract.Variable{}},
		{"VariableGroup", VariableGroup{}, apicontract.VariableGroup{}},
		{"VariablesManifest", VariablesManifest{}, apicontract.VariablesManifest{}},
		{"WorkflowPhaseOption", orchtypes.WorkflowPhaseOption{}, apicontract.WorkflowPhaseOption{}},
		{"WorkflowPhase", orchtypes.WorkflowPhase{}, apicontract.WorkflowPhase{}},
		{"WorkspaceState", WorkspaceState{}, apicontract.WorkflowWorkspaceState{}},
		{"WorkspaceStateResponse", WorkspaceStateResponse{}, apicontract.WorkflowWorkspaceStateResponse{}},
	}
	for _, p := range pairs {
		assertWireStructFieldParity(t, p.name, reflect.TypeOf(p.server), "apicontract."+reflect.TypeOf(p.wire).Name(), reflect.TypeOf(p.wire))
	}

	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	yes := true
	ms := int64(1200)
	llm := &RunMetadataLLM{Provider: "provider", ModelID: "model"}
	execution := ActiveWorkflowExecution{QueryID: "q1", SessionID: "s1", Kind: "workflow", PresetQueryID: "p1", PresetName: "Daily", WorkspacePath: "Workflow/example", RunFolder: "iteration-0", PhaseID: "run", PhaseName: "Run", Status: "running", UserID: "owner", Title: "Daily", Query: "go", TriggeredBy: "manual", StartedAt: now, IsMinimized: true, MinimizedAt: 1, CurrentStepID: "step-1", CurrentStepTitle: "Fetch", NeedsUserInput: true, WaitingMessage: "Waiting", WaitingSince: &now, RuntimeState: &RuntimeSnapshot{SessionID: "s1"}, DisplayStatus: "busy"}
	metadata := &RunMetadata{
		PythonAsks:         map[string]todo_creation_human.PythonAskEvidence{"a1": {ID: "a1", Crew: "crew", Status: "answered", InboxID: "i", MessageID: "m", ReplyMessageID: "r", Detail: "d", LogFile: "l", AnswerFile: "f"}},
		CanResume:          &yes,
		SourceSnapshotHash: "h1", InputsSnapshotHash: "h2", ResumeOf: "e0",
		Attempts:          []map[string]interface{}{{"n": 1}},
		PythonResumeCalls: []map[string]interface{}{{"key": "k", "action": "step", "reused": true, "reason": "same", "source_call": "main.py:1", "execution_id": "e1", "at": "2026-12-01T09:00:00Z"}},
		InputPreset:       "Daily", ExecutionID: "e1",
		PythonSteps:     map[string]todo_creation_human.PythonStepEvidence{"st": {ExecutionID: "e1", ID: "st", Name: "Fetch", SourceCall: "main.py:2", StartedAt: "t", CompletedAt: "t", DurationMs: 5, Status: "completed", Detail: "d", LogNote: "n", ParallelGroup: "g"}},
		PythonAgents:    map[string]todo_creation_human.PythonAgentEvidence{"ag": {ID: "ag", Name: "agent", Provider: "p", Model: "m", SourceCall: "s", StepExecutionID: "se", StepName: "Fetch", ConversationID: "c", StartedAt: "t", CompletedAt: "t", DurationMs: 5, Status: "completed", Detail: "d"}},
		PythonEvidence:  []todo_creation_human.PythonRunEvidence{{StepExecutionID: "se", StepName: "Fetch", ID: "ev", Kind: "check", At: "t", Name: "n", OK: &yes, Detail: "d", SourceCall: "s"}},
		Recovery:        map[string]interface{}{"state": "none"},
		RecoveryHistory: []map[string]interface{}{{"state": "none"}},
		CreatedAt:       now, StartedAt: now, CompletedAt: &now, DurationMs: &ms, Status: "completed",
		Warnings: []string{"w"}, TriggeredBy: "cron", TriggerLabel: "Daily", TriggerSource: "cron", RunKind: "python", ScheduleID: "sch",
		Error: "e", FailedStep: &RunMetadataFailedStep{ID: "st", Name: "Fetch"}, Stopped: true, UpdatesTo: "s1",
		Models: &RunMetadataModels{AllocationMode: "manual", ExecutionLLM: llm, BuilderLLM: llm, Tier1: llm, Tier2: llm, Tier3: llm, TempOverride: llm, TempOverride2: llm},
	}
	progress := &StepProgress{CompletedStepIndices: []int{0}, TotalSteps: 2, LastUpdated: now}
	response := WorkspaceStateResponse{Success: true, Error: "partial", Data: &WorkspaceState{
		RunFolders:        []RunFolderInfo{{Name: "iteration-0", Progress: progress, Metadata: metadata}},
		DefaultRunFolder:  "iteration-0",
		SelectedProgress:  progress,
		VariablesManifest: &VariablesManifest{Variables: []Variable{{Name: "REGION", Value: "eu", Description: "Region", Type: "string", Required: true, Schema: map[string]interface{}{"minLength": 1}}}, Groups: []VariableGroup{{Name: "Prod", Values: map[string]string{"REGION": "eu"}}}, ExtractionDate: "2026-12-01"},
		Phases:            []orchtypes.WorkflowPhase{{ID: "run", Title: "Run", Description: "Run it", Options: []orchtypes.WorkflowPhaseOption{{ID: "o", Label: "O", Description: "d", Group: "g", Default: true}}}},
		ActiveExecutions:  []ActiveWorkflowExecution{execution},
	}}
	strictDecode := func(name string, value, into any) {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(into); err != nil {
			t.Fatalf("%s does not match its apicontract type: %v\n%s", name, err, raw)
		}
	}
	var wire apicontract.WorkflowWorkspaceStateResponse
	strictDecode("workspace state", response, &wire)
	folder := wire.Data.RunFolders[0]
	if folder.Metadata == nil || folder.Metadata.PythonResumeCalls[0].Key != "k" || folder.Metadata.PythonResumeCalls[0].ExecutionID == nil || folder.Metadata.PythonSteps["st"].LogNote != "n" || folder.Progress == nil || len(wire.Data.ActiveExecutions) != 1 {
		t.Fatalf("workspace state round-trip lost data: %+v", wire.Data)
	}
	var executions apicontract.ActiveExecutionsResponse
	strictDecode("active executions", map[string]interface{}{"executions": []ActiveWorkflowExecution{execution}}, &executions)
	if len(executions.Executions) != 1 || executions.Executions[0].RuntimeState == nil {
		t.Fatalf("active executions round-trip lost data: %+v", executions)
	}
}
