package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentusage"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// TestBullpenWireContractsMatch verifies that AgentBridge/Bullpen server and
// agentusage DTOs stay 1:1 on JSON tags with pkg/apicontract and round-trip cleanly.
func TestBullpenWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "agentusage.Counters", reflect.TypeOf(agentusage.Counters{}), "apicontract.UsageCounters", reflect.TypeOf(apicontract.UsageCounters{}))
	assertWireStructFieldParity(t, "agentusage.Native", reflect.TypeOf(agentusage.Native{}), "apicontract.UsageSession", reflect.TypeOf(apicontract.UsageSession{}))
	assertWireStructFieldParity(t, "agentusage.Reading", reflect.TypeOf(agentusage.Reading{}), "apicontract.UsageReading", reflect.TypeOf(apicontract.UsageReading{}))
	assertWireStructFieldParity(t, "usageState", reflect.TypeOf(usageState{}), "apicontract.BullpenUsage", reflect.TypeOf(apicontract.BullpenUsage{}))
	assertWireStructFieldParity(t, "bullpenUsageHistoryResponse", reflect.TypeOf(bullpenUsageHistoryResponse{}), "apicontract.UsageHistory", reflect.TypeOf(apicontract.UsageHistory{}))
	assertWireStructFieldParity(t, "bullpenSharesResponse", reflect.TypeOf(bullpenSharesResponse{}), "apicontract.BullpenSharing", reflect.TypeOf(apicontract.BullpenSharing{}))

	now := time.Date(2026, 12, 12, 7, 0, 0, 0, time.UTC)
	turns := int64(3)
	calls := int64(5)
	state := usageState{
		Current: agentusage.Current{
			Reading: agentusage.Reading{
				ID:           "r-1",
				AgentID:      "agent-1",
				AttachmentID: "att-1",
				Generation:   "gen-1",
				Sequence:     2,
				At:           now,
				Since:        now.Add(-time.Hour),
				Native: agentusage.Native{
					Counters: agentusage.Counters{Input: 100, Output: 40, Cached: 20},
					Model:    "claude-sonnet",
					Source:   "claude",
					Turns:    &turns,
					Calls:    &calls,
				},
				Delta:    agentusage.Counters{Input: 50, Output: 20, Cached: 10},
				Baseline: false,
			},
			Reporting: true,
		},
		Available:     true,
		Today:         agentusage.Counters{Input: 200, Output: 80, Cached: 40},
		TodayTimezone: "UTC",
	}
	rawUsage, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("marshal usageState: %v", err)
	}
	var decodedUsage apicontract.BullpenUsage
	if err := json.Unmarshal(rawUsage, &decodedUsage); err != nil {
		t.Fatalf("unmarshal into apicontract.BullpenUsage: %v", err)
	}
	if !decodedUsage.Reporting || !decodedUsage.Available || decodedUsage.Today.Input != 200 || decodedUsage.Native.Source != "claude" || decodedUsage.Native.Turns == nil || *decodedUsage.Native.Turns != 3 {
		t.Fatalf("BullpenUsage round-trip mismatch: %+v", decodedUsage)
	}

	exp := now.Add(24 * time.Hour)
	sharesResp := bullpenSharesResponse{
		Shares: []apicontract.BullpenShare{
			{
				ShareID:    "sh-1",
				AgentName:  "helper",
				AgentID:    "agent-1",
				Person:     "everyone",
				Capability: "chat",
				CreatedAt:  now,
				Scope:      apicontract.BullpenShareScopeEveryone,
				State:      apicontract.BullpenShareStateActive,
			},
			{
				ShareID:    "sh-2",
				AgentName:  "helper",
				AgentID:    "agent-1",
				Person:     "teammate",
				Capability: "chat",
				CreatedAt:  now,
				ExpiresAt:  &exp,
				Scope:      apicontract.BullpenShareScopePerson,
				State:      apicontract.BullpenShareStateActive,
			},
		},
		Blocks: []apicontract.BullpenBlock{{Person: "blocked-user", BlockedAt: now}},
		SharedWithMe: []map[string]interface{}{{
			"agent_id":   "agent-2",
			"agent_name": "other/bot",
			"target":     "agent:other/bot",
			"owner":      "other",
			"shared":     true,
			"scope":      "person",
			"online":     true,
		}},
		Incoming: []apicontract.BullpenIncomingShare{{
			Person:      "teammate",
			SenderAgent: "peer",
			AgentName:   "helper",
			Messages:    4,
			LastAt:      now,
		}},
	}
	rawShares, err := json.Marshal(sharesResp)
	if err != nil {
		t.Fatalf("marshal bullpenSharesResponse: %v", err)
	}
	var decodedShares apicontract.BullpenSharing
	if err := json.Unmarshal(rawShares, &decodedShares); err != nil {
		t.Fatalf("unmarshal into apicontract.BullpenSharing: %v", err)
	}
	if len(decodedShares.Shares) != 2 || decodedShares.Shares[0].ExpiresAt != nil || decodedShares.Shares[1].ExpiresAt == nil || len(decodedShares.Blocks) != 1 || len(decodedShares.SharedWithMe) != 1 || len(decodedShares.Incoming) != 1 {
		t.Fatalf("BullpenSharing round-trip mismatch: %+v", decodedShares)
	}

	rawNotices, err := json.Marshal(apicontract.BullpenNoticesResponse{
		Notices: []apicontract.BullpenNotice{{NoticeID: "n-1", AgentName: "helper", Text: "Notice", At: now}},
	})
	if err != nil {
		t.Fatalf("marshal BullpenNoticesResponse: %v", err)
	}
	if !strings.Contains(string(rawNotices), `"notice_id":"n-1"`) {
		t.Fatalf("unexpected notices JSON: %s", string(rawNotices))
	}
}
