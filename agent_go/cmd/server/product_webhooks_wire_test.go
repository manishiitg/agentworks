package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// TestProductWebhooksWireContractsMatch verifies that Product Webhooks server
// DTOs and response envelopes stay 1:1 with pkg/apicontract.
func TestProductWebhooksWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "triggerCaller", reflect.TypeOf(triggerCaller{}), "apicontract.ProductTriggerCaller", reflect.TypeOf(apicontract.ProductTriggerCaller{}))
	assertWireStructFieldParity(t, "ScheduleRunDestination", reflect.TypeOf(ScheduleRunDestination{}), "apicontract.RunDestinationChoice", reflect.TypeOf(apicontract.RunDestinationChoice{}))
	assertWireStructFieldParity(t, "productWebhookResponse", reflect.TypeOf(productWebhookResponse{}), "apicontract.ProductAPITrigger", reflect.TypeOf(apicontract.ProductAPITrigger{}))
	assertWireStructFieldParity(t, "productWebhookRequest", reflect.TypeOf(productWebhookRequest{}), "apicontract.ProductWebhookRequest", reflect.TypeOf(apicontract.ProductWebhookRequest{}))
	assertWireStructFieldParity(t, "productWebhookListResponse", reflect.TypeOf(productWebhookListResponse{}), "apicontract.ProductWebhookListResponse", reflect.TypeOf(apicontract.ProductWebhookListResponse{}))

	listResp := productWebhookListResponse{
		Triggers: []productWebhookResponse{{
			ID:             "4c98bba9-b433-4bf8-b1de-68eebd143a6c",
			Name:           "GitHub PRs",
			Enabled:        true,
			Message:        "Review incoming PR",
			AuthMode:       "github",
			Path:           "/api/hooks/4c98bba9-b433-4bf8-b1de-68eebd143a6c",
			ChatID:         "tab-1",
			RunDestination: runDestinationChat,
			EventFilter:    []string{"pull_request"},
			ChangedBy:      "Changed by Owner, Dec 14",
		}},
		RunDestinations: []ScheduleRunDestination{{ID: "chat", Label: "Main chat"}},
	}
	rawList, err := json.Marshal(listResp)
	if err != nil {
		t.Fatalf("marshal productWebhookListResponse: %v", err)
	}
	var decodedList apicontract.ProductWebhookListResponse
	if err := json.Unmarshal(rawList, &decodedList); err != nil {
		t.Fatalf("unmarshal into apicontract.ProductWebhookListResponse: %v", err)
	}
	if len(decodedList.Triggers) != 1 || decodedList.Triggers[0].AuthMode != apicontract.ProductWebhookAuthModeGitHub || decodedList.Triggers[0].RunDestination != apicontract.ProductWebhookRunDestinationChat || len(decodedList.RunDestinations) != 1 {
		t.Fatalf("ProductWebhookListResponse round-trip mismatch: %+v", decodedList)
	}

	req := apicontract.ProductWebhookRequest{
		ProfileID:      "work",
		ProjectID:      "project-1",
		Name:           "Alerts",
		Enabled:        true,
		Message:        "Triage alert",
		AuthMode:       apicontract.ProductWebhookAuthModeBearer,
		RotateSecret:   true,
		RunDestination: apicontract.ProductWebhookRunDestinationNew,
		EventFilter:    []string{"alert"},
	}
	rawReq, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal apicontract.ProductWebhookRequest: %v", err)
	}
	var decodedReq productWebhookRequest
	if err := json.Unmarshal(rawReq, &decodedReq); err != nil {
		t.Fatalf("unmarshal into productWebhookRequest: %v", err)
	}
	if decodedReq.ProfileID != "work" || decodedReq.ProjectID != "project-1" || decodedReq.AuthMode != "bearer" || !decodedReq.RotateSecret || decodedReq.RunDestination != runDestinationNew {
		t.Fatalf("ProductWebhookRequest round-trip mismatch: %+v", decodedReq)
	}

	rawPayload, err := json.Marshal(apicontract.ProductWebhookPayloadResponse{RawPayload: `{"ok":true}`})
	if err != nil {
		t.Fatalf("marshal ProductWebhookPayloadResponse: %v", err)
	}
	if !strings.Contains(string(rawPayload), `"raw_payload":"{\"ok\":true}"`) {
		t.Fatalf("unexpected ProductWebhookPayloadResponse JSON: %s", string(rawPayload))
	}

	emptyEvent := ""
	rawIgnored, err := json.Marshal(apicontract.ProductWebhookDeliveryResponse{Status: "ignored", Event: &emptyEvent})
	if err != nil {
		t.Fatalf("marshal ignored delivery response: %v", err)
	}
	if string(rawIgnored) != `{"status":"ignored","event":""}` {
		t.Fatalf("ignored delivery JSON = %s, want {\"status\":\"ignored\",\"event\":\"\"}", string(rawIgnored))
	}

	rawDup, err := json.Marshal(apicontract.ProductWebhookDeliveryResponse{Status: "queued", RunID: "run-1", Duplicate: true})
	if err != nil {
		t.Fatalf("marshal duplicate delivery response: %v", err)
	}
	if string(rawDup) != `{"status":"queued","run_id":"run-1","duplicate":true}` {
		t.Fatalf("duplicate delivery JSON = %s", string(rawDup))
	}

	rawAccepted, err := json.Marshal(apicontract.ProductWebhookDeliveryResponse{Status: "accepted", RunID: "run-2", DeliveryID: "deliv-2"})
	if err != nil {
		t.Fatalf("marshal accepted delivery response: %v", err)
	}
	if string(rawAccepted) != `{"status":"accepted","run_id":"run-2","delivery_id":"deliv-2"}` {
		t.Fatalf("accepted delivery JSON = %s", string(rawAccepted))
	}
}
