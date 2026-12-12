package server

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// #2980: a 110-agent listing exceeded the tool budget and led to miscopied
// addresses. Check the actual JSON, not just the row count; queries must still
// find a Team or exact address beyond the default first page.
func TestAgentDirectoryToolOutputIsBoundedAndSearchable(t *testing.T) {
	_ = newTriggerLinkEnv(t)
	rows := []map[string]any{}
	for i := 0; i < 110; i++ {
		rows = append(rows, map[string]any{"kind": "team_agent", "agent_id": fmt.Sprint(i), "name": fmt.Sprintf("Helper %d", i), "target": fmt.Sprintf("network:connection:agent:peer/helper-%d", i), "team_name": fmt.Sprintf("Team %d", i), "purpose": strings.Repeat("<long description>", 1000), "examples": []string{strings.Repeat("x", 5000)}, "chats": []string{strings.Repeat("nested", 5000)}, "can_read_chat": i == 109})
	}
	original := map[string]any{"agents": rows, "chats_inside_agentworks": rows, "note": strings.Repeat("note", 10000)}
	for _, query := range []string{"", "Team 109", "network:connection:agent:peer/helper-109", "Helper"} {
		out := compactAgentDirectory(t.Context(), "owner", original, query, 0)
		raw, err := json.Marshal(out)
		if err != nil || len(raw) >= agentDirectoryMaxBytes {
			t.Fatalf("query=%q bytes=%d err=%v", query, len(raw), err)
		}
		got := out["agents"].([]map[string]any)
		if len(got) > 20 || len(got) == 0 {
			t.Fatalf("query=%q rows=%d", query, len(got))
		}
		for _, row := range got {
			if row["chats"] != nil || (query == "" && row["examples"] != nil) {
				t.Fatal("nested inventory leaked into tool output")
			}
			if query != "" {
				if ex, ok := row["examples"].([]string); !ok || len(ex) != 1 || len([]rune(ex[0])) > 121 {
					t.Fatalf("filtered examples not bounded: %v", row["examples"])
				}
			}
		}
		if strings.Contains(query, "109") && (len(got) != 1 || got[0]["target"] != rows[109]["target"] || got[0]["can_read_chat"] != true) {
			t.Fatalf("lost exact target or can_read_chat beyond default list: %v", got)
		}
	}
	// Oversized addresses are omitted intact, never turned into plausible but
	// wrong targets by substring truncation. Hostile labels cannot bust the cap.
	rows[0]["target"] = strings.Repeat("a", 30_000)
	out := compactAgentDirectory(t.Context(), "owner", original, "", 0)
	raw, _ := json.Marshal(out)
	if len(raw) >= agentDirectoryMaxBytes {
		t.Fatalf("oversized response: %d", len(raw))
	}
	for _, row := range out["agents"].([]map[string]any) {
		if row["target"] == rows[0]["target"] {
			t.Fatal("oversized address included")
		}
	}
	if len(original["agents"].([]map[string]any)) != 110 {
		t.Fatal("compaction changed resolution inventory")
	}
	// #3364: following next_offset lists every reachable agent exactly once,
	// except the one oversized address, which is omitted, never clipped.
	seen := map[string]int{}
	for offset, pages := 0, 0; ; pages++ {
		if pages > 20 {
			t.Fatal("paging did not finish")
		}
		page := compactAgentDirectory(t.Context(), "owner", original, "", offset)
		for _, row := range page["agents"].([]map[string]any) {
			seen[row["agent_id"].(string)]++
		}
		next, more := page["next_offset"].(int)
		if !more {
			if page["truncated"] != false {
				t.Fatalf("last page still truncated: %v", page["truncated"])
			}
			break
		}
		if next <= offset {
			t.Fatalf("next_offset did not move: %d -> %d", offset, next)
		}
		offset = next
	}
	if len(seen) != 109 || seen["0"] != 0 {
		t.Fatalf("paging listed %d agents (oversized seen %d times)", len(seen), seen["0"])
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("agent %s listed %d times", id, n)
		}
	}
}

func TestAgentDirectoryRanksOnlyCallersContacts(t *testing.T) {
	store := agentMessageStore{Conversations: []agentConversation{
		{Endpoints: [2]agentMessageEndpoint{{UserID: "owner"}, {UserID: "peer", NamedAgentID: "frequent"}}, Messages: []agentMessage{{From: 0}, {From: 0}}},
		{Endpoints: [2]agentMessageEndpoint{{UserID: "other"}, {UserID: "peer", NamedAgentID: "private"}}, Messages: []agentMessage{{From: 0}}},
	}}
	counts := agentDirectoryContactFrequency(store, "owner")
	if counts["frequent"] != 2 || counts["private"] != 0 {
		t.Fatalf("ranking used another person's traffic: %v", counts)
	}
}

// #7368: list_agents exposes shared agent card fields (purpose + features in compact results;
// examples, responsibilities, and teammate-facing when_others_ask on filtered/detail results),
// searches across all of them before pagination, and reports visible totals by owner and Team.
func TestCompactAgentDirectoryCardFieldsAndOwnerTotals(t *testing.T) {
	team := crewTeam{
		ProjectID: "team-1",
		Name:      "Core",
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-1": {
				ID:      "team-agent-1",
				OwnerID: "teammate",
				Rule: crewTeamAgentRule{
					Features:         "Billing, Invoices",
					Responsibilities: "Answer invoice reconciliation questions",
					WhenOthersAsk:    "Read-only; do not issue refunds",
				},
			},
		},
	}
	reaches := []crewTeamReachableAgent{{
		Team:         "team-1",
		TeamName:     "Core",
		ID:           "team-agent-1",
		Name:         "Billing Helper",
		Person:       "Saurabh",
		Address:      "agent:saurabh/team-agent-1",
		Purpose:      "Billing support",
		Examples:     []string{"Check invoice status for Acme"},
		Online:       true,
		ChatReadable: true,
	}}
	items := crewTeamBridgeDirectoryItemsWithLoader(reaches, nil, func(id string) (crewTeam, error) {
		if id == "team-1" {
			return team, nil
		}
		return crewTeam{}, os.ErrNotExist
	})
	if len(items) != 1 || items[0]["features"] != "Billing, Invoices" || items[0]["responsibilities"] != "Answer invoice reconciliation questions" || items[0]["when_others_ask"] != "Read-only; do not issue refunds" {
		t.Fatalf("team bridge item missing card fields: %+v", items)
	}
	all := append(items,
		map[string]any{"agent_id": "own-1", "kind": "connected_agent", "name": "Mine 1", "yours": true},
		map[string]any{"agent_id": "own-2", "kind": "connected_agent", "name": "Mine 2", "yours": true},
	)
	compact := compactAgentDirectory(t.Context(), "owner", map[string]any{"agents": all}, "", 0)
	if compact["owner_count"] != 2 {
		t.Fatalf("owner_count=%v want 2 (owners=%v)", compact["owner_count"], compact["owners"])
	}
	var billingRow map[string]any
	for _, row := range compact["agents"].([]map[string]any) {
		if row["agent_id"] == "team-agent-1" {
			billingRow = row
		}
	}
	if billingRow == nil || billingRow["purpose"] != "Billing support" || billingRow["features"] != "Billing, Invoices" {
		t.Fatalf("compact row missing purpose/features: %+v", billingRow)
	}
	if billingRow["examples"] != nil || billingRow["responsibilities"] != nil || billingRow["when_others_ask"] != nil {
		t.Fatalf("compact row must omit detail-only fields: %+v", billingRow)
	}

	// Search by responsibilities, examples, and when_others_ask must match and include detail fields.
	for _, q := range []string{"reconciliation", "Acme", "refunds", "Invoices"} {
		filtered := compactAgentDirectory(t.Context(), "owner", map[string]any{"agents": all}, q, 0)
		got := filtered["agents"].([]map[string]any)
		if len(got) != 1 || got[0]["agent_id"] != "team-agent-1" {
			t.Fatalf("query %q did not match team-agent-1: %+v", q, got)
		}
		if got[0]["responsibilities"] != "Answer invoice reconciliation questions" || got[0]["when_others_ask"] != "Read-only; do not issue refunds" || len(got[0]["examples"].([]string)) != 1 {
			t.Fatalf("filtered query %q missing detail fields: %+v", q, got[0])
		}
	}
}
