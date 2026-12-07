package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

// TestConditionTriggersWireContractsMatch ensures the Condition Triggers / Watchers
// wire DTOs in pkg/apicontract stay field-and-tag-identical to pkg/conditiontrigger
// structs and preserve exact wire JSON semantics (explicit reply_wait_replies:0,
// omitted summary fields, non-null history slices, and no legacy slack_thread key).
func TestConditionTriggersWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "conditiontrigger.GitHubPR", reflect.TypeOf(conditiontrigger.GitHubPR{}), "apicontract.ConditionGitHubPR", reflect.TypeOf(apicontract.ConditionGitHubPR{}))
	assertWireStructFieldParity(t, "conditiontrigger.ReplyWait", reflect.TypeOf(conditiontrigger.ReplyWait{}), "apicontract.ReplyWaitConfig", reflect.TypeOf(apicontract.ReplyWaitConfig{}))
	assertWireStructFieldParity(t, "conditiontrigger.Target", reflect.TypeOf(conditiontrigger.Target{}), "apicontract.ConditionTarget", reflect.TypeOf(apicontract.ConditionTarget{}))
	assertWireStructFieldParity(t, "conditiontrigger.Event", reflect.TypeOf(conditiontrigger.Event{}), "apicontract.ConditionEvent", reflect.TypeOf(apicontract.ConditionEvent{}))
	assertWireStructFieldParity(t, "conditiontrigger.Row", reflect.TypeOf(conditiontrigger.Row{}), "apicontract.ConditionHistoryEvent", reflect.TypeOf(apicontract.ConditionHistoryEvent{}))

	zero := 0
	listResp := apicontract.ConditionTriggerListResponse{
		Triggers: []apicontract.ConditionTrigger{{
			ID:               "cond-1",
			Name:             "Slack replies: #ops",
			Enabled:          true,
			CronExpression:   "* * * * *",
			Timezone:         "UTC",
			Script:           "",
			SHA256:           "",
			Revision:         "rev-1",
			ReplyWaitReplies: &zero,
			ReplyWait: &apicontract.ReplyWaitConfig{
				Source:   apicontract.ReplyWaitSourceSlack,
				TargetID: "C0OPS0001",
				Ongoing:  true,
			},
			Target: apicontract.ConditionTarget{
				Kind:   apicontract.ConditionTargetKindAgent,
				ChatID: "ops",
			},
		}},
	}
	rawList, err := json.Marshal(listResp)
	if err != nil {
		t.Fatalf("marshal ConditionTriggerListResponse: %v", err)
	}
	listJSON := string(rawList)
	for _, want := range []string{`"reply_wait_replies":0`, `"source":"slack"`, `"kind":"agent"`, `"triggers":[`} {
		if !strings.Contains(listJSON, want) {
			t.Fatalf("expected %s in list JSON, got %s", want, listJSON)
		}
	}
	for _, unwanted := range []string{`"callers"`, `"chats"`, `"made_by"`, `"slack_thread"`} {
		if strings.Contains(listJSON, unwanted) {
			t.Fatalf("unexpected %s in summary list JSON: %s", unwanted, listJSON)
		}
	}

	now := time.Date(2026, 12, 7, 5, 0, 0, 0, time.UTC)
	historyResp := apicontract.ConditionHistory{
		Pending: 1,
		Events: conditionHistoryEventsContract([]conditiontrigger.Row{{
			Event:    conditiontrigger.Event{ID: "evt-1", Payload: map[string]any{"subject": "hello"}},
			Revision: "rev-1",
			Status:   "pending",
			SeenAt:   now,
		}}),
		Checks: conditionHistoryChecksContract([]ScheduleRunEntry{{
			ID:         "run-1",
			ScheduleID: "sched-1",
			Status:     "success",
			GroupNames: []string{},
			StartedAt:  now,
		}}),
	}
	rawHist, err := json.Marshal(historyResp)
	if err != nil {
		t.Fatalf("marshal ConditionHistory: %v", err)
	}
	histJSON := string(rawHist)
	for _, want := range []string{`"pending":1`, `"events":[{`, `"checks":[{`, `"seen_at":"2026-12-07T05:00:00Z"`, `"started_at":"2026-12-07T05:00:00Z"`} {
		if !strings.Contains(histJSON, want) {
			t.Fatalf("expected %s in history JSON, got %s", want, histJSON)
		}
	}

	var decoded apicontract.ConditionHistory
	if err := json.Unmarshal(rawHist, &decoded); err != nil {
		t.Fatalf("unmarshal ConditionHistory: %v", err)
	}
	if decoded.Pending != 1 || len(decoded.Events) != 1 || len(decoded.Checks) != 1 || decoded.Events[0].Event.ID != "evt-1" || decoded.Checks[0].ID != "run-1" {
		t.Fatalf("round-trip mismatch: %+v", decoded)
	}
}
