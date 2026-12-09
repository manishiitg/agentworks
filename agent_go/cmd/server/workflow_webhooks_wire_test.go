package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowtrigger"
)

// TestWorkflowWebhooksWireContractsMatch verifies that workflow webhook Go DTOs
// stay 1:1 on JSON tags with pkg/apicontract and preserve exact wire JSON shape.
func TestWorkflowWebhooksWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "triggerCaller", reflect.TypeOf(triggerCaller{}), "apicontract.WorkflowTriggerCaller", reflect.TypeOf(apicontract.WorkflowTriggerCaller{}))
	assertWireStructFieldParity(t, "WorkflowFunctionSpec", reflect.TypeOf(WorkflowFunctionSpec{}), "apicontract.WorkflowFunctionSpec", reflect.TypeOf(apicontract.WorkflowFunctionSpec{}))
	assertWireStructFieldParity(t, "workflowtrigger.ValueMapping", reflect.TypeOf(workflowtrigger.ValueMapping{}), "apicontract.WebhookValueMapping", reflect.TypeOf(apicontract.WebhookValueMapping{}))
	assertWireStructFieldParity(t, "workflowtrigger.InputMapping", reflect.TypeOf(workflowtrigger.InputMapping{}), "apicontract.WebhookInputMapping", reflect.TypeOf(apicontract.WebhookInputMapping{}))
	assertWireStructFieldParity(t, "workflowtrigger.PayloadMappings", reflect.TypeOf(workflowtrigger.PayloadMappings{}), "apicontract.WebhookPayloadMappings", reflect.TypeOf(apicontract.WebhookPayloadMappings{}))
	assertWireStructFieldParity(t, "workflowWebhookResponse", reflect.TypeOf(workflowWebhookResponse{}), "apicontract.WorkflowAPITrigger", reflect.TypeOf(apicontract.WorkflowAPITrigger{}))
	assertWireStructFieldParity(t, "workflowWebhookRequest", reflect.TypeOf(workflowWebhookRequest{}), "apicontract.APITriggerRequest", reflect.TypeOf(apicontract.APITriggerRequest{}))
	assertWireStructFieldParity(t, "webhookRouteOption", reflect.TypeOf(webhookRouteOption{}), "apicontract.WebhookRouteOption", reflect.TypeOf(apicontract.WebhookRouteOption{}))
	assertWireStructFieldParity(t, "webhookStepOption", reflect.TypeOf(webhookStepOption{}), "apicontract.WebhookStepOption", reflect.TypeOf(apicontract.WebhookStepOption{}))
	assertWireStructFieldParity(t, "ScheduleRunDestination", reflect.TypeOf(ScheduleRunDestination{}), "apicontract.WorkflowWebhookChatChoice", reflect.TypeOf(apicontract.WorkflowWebhookChatChoice{}))
	assertWireStructFieldParity(t, "workflowWebhookListResponse", reflect.TypeOf(workflowWebhookListResponse{}), "apicontract.APITriggerOptions", reflect.TypeOf(apicontract.APITriggerOptions{}))

	listResp := workflowWebhookListResponse{
		Triggers: []workflowWebhookResponse{{
			ID:              "wh-1",
			Name:            "Deploy hook",
			Enabled:         true,
			AuthMode:        "bearer",
			Path:            "/api/hooks/wh-1",
			RouteSelections: map[string]string{"step-1": "route-a"},
			MaxConcurrency:  4,
			Kind:            "function",
			Function: &WorkflowFunctionSpec{
				Name:        "deploy_release",
				Description: "Trigger release",
				Inputs:      []string{"env"},
				AllowedCallers: []triggerCaller{{
					Type:      "crew",
					ID:        "proj-1",
					ProfileID: "work",
				}},
			},
			InputSchema: map[string]interface{}{
				"type":                 "object",
				"properties":           map[string]interface{}{"env": map[string]interface{}{"type": "string"}},
				"required":             []string{"env"},
				"additionalProperties": false,
			},
		}},
		Routes:            []webhookRouteOption{{StepID: "step-1", StepTitle: "Route", RouteID: "route-a", RouteName: "Prod"}},
		InputPresets:      []string{"default"},
		DeclaredVariables: []string{"env"},
		Inputs:            []apicontract.WorkflowWebhookInputDef{{Name: "env", Type: "string", Description: "Target env", Required: true}},
		RouteError:        "",
		Steps:             []webhookStepOption{{StepID: "step-1", Title: "Deploy"}},
		ChatChoices:       []ScheduleRunDestination{{ID: "chat", Label: "Main chat"}},
	}

	raw, err := json.Marshal(listResp)
	if err != nil {
		t.Fatalf("marshal workflowWebhookListResponse: %v", err)
	}
	var decoded apicontract.APITriggerOptions
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal into apicontract.APITriggerOptions: %v", err)
	}
	if len(decoded.Triggers) != 1 || decoded.Triggers[0].AuthMode != apicontract.WorkflowWebhookAuthModeBearer || decoded.Triggers[0].Kind != apicontract.WorkflowWebhookKindFunction || decoded.Triggers[0].InputSchema == nil || decoded.Triggers[0].InputSchema.Properties["env"].Type != "string" || len(decoded.ChatChoices) != 1 {
		t.Fatalf("round-trip mismatch: %+v", decoded)
	}

	rawPayload, err := json.Marshal(apicontract.WorkflowWebhookPayloadResponse{RawPayload: `{"ok":true}`})
	if err != nil {
		t.Fatalf("marshal WorkflowWebhookPayloadResponse: %v", err)
	}
	if !strings.Contains(string(rawPayload), `"raw_payload":"{\"ok\":true}"`) {
		t.Fatalf("unexpected payload JSON: %s", string(rawPayload))
	}
}
