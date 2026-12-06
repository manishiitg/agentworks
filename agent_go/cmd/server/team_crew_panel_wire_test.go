package server

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

func flatJSONFieldTags(rt reflect.Type) map[string]string {
	out := make(map[string]string)
	var collect func(t reflect.Type)
	collect = func(t reflect.Type) {
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			tag := f.Tag.Get("json")
			if tag == "-" {
				continue
			}
			if f.Anonymous && f.Type.Kind() == reflect.Struct && tag == "" {
				collect(f.Type)
				continue
			}
			if !f.IsExported() {
				continue
			}
			out[f.Name] = tag
		}
	}
	collect(rt)
	return out
}

func assertWireStructFieldParity(t *testing.T, serverName string, serverType reflect.Type, wireName string, wireType reflect.Type) {
	t.Helper()
	serverFields := flatJSONFieldTags(serverType)
	wireFields := flatJSONFieldTags(wireType)
	for name, serverTag := range serverFields {
		wireTag, ok := wireFields[name]
		if !ok {
			t.Errorf("%s.%s (json:%q) missing from %s — add it and regenerate schemas", serverName, name, serverTag, wireName)
			continue
		}
		if serverTag != wireTag {
			t.Errorf("%s.%s json tag %q != %s json tag %q", serverName, name, serverTag, wireName, wireTag)
		}
	}
	for name, wireTag := range wireFields {
		if _, ok := serverFields[name]; !ok {
			t.Errorf("%s.%s (json:%q) not present on %s", wireName, name, wireTag, serverName)
		}
	}
}

// TestTeamAndCrewPanelWireContractsMatch verifies every server struct with
// unexported or internal fields stays 1:1 on JSON tags with its pkg/apicontract
// wire contract, and that toWire projections emit identical JSON bytes.
func TestTeamAndCrewPanelWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "crewTeamLiveView", reflect.TypeOf(crewTeamLiveView{}), "apicontract.TeamLiveView", reflect.TypeOf(apicontract.TeamLiveView{}))
	assertWireStructFieldParity(t, "crewTeamFeedItem", reflect.TypeOf(crewTeamFeedItem{}), "apicontract.TeamFeedItem", reflect.TypeOf(apicontract.TeamFeedItem{}))
	assertWireStructFieldParity(t, "crewTeamRound", reflect.TypeOf(crewTeamRound{}), "apicontract.TeamSyncProgress", reflect.TypeOf(apicontract.TeamSyncProgress{}))
	assertWireStructFieldParity(t, "crewTeamOverview", reflect.TypeOf(crewTeamOverview{}), "apicontract.TeamOverview", reflect.TypeOf(apicontract.TeamOverview{}))
	assertWireStructFieldParity(t, "crewTeamOverviewChat", reflect.TypeOf(crewTeamOverviewChat{}), "apicontract.TeamOverviewChat", reflect.TypeOf(apicontract.TeamOverviewChat{}))
	assertWireStructFieldParity(t, "crewTeamOverviewTokens", reflect.TypeOf(crewTeamOverviewTokens{}), "apicontract.TeamOverviewTokens", reflect.TypeOf(apicontract.TeamOverviewTokens{}))
	assertWireStructFieldParity(t, "crewTeamTabReply", reflect.TypeOf(crewTeamTabReply{}), "apicontract.TeamTabView", reflect.TypeOf(apicontract.TeamTabView{}))
	assertWireStructFieldParity(t, "crewTeamMonitorConnection", reflect.TypeOf(crewTeamMonitorConnection{}), "apicontract.TeamMonitorConnection", reflect.TypeOf(apicontract.TeamMonitorConnection{}))
	assertWireStructFieldParity(t, "crewTeamMonitorReply", reflect.TypeOf(crewTeamMonitorReply{}), "apicontract.TeamMonitorResponse", reflect.TypeOf(apicontract.TeamMonitorResponse{}))
	assertWireStructFieldParity(t, "crewPanelRow", reflect.TypeOf(crewPanelRow{}), "apicontract.CrewPanelRow", reflect.TypeOf(apicontract.CrewPanelRow{}))
	assertWireStructFieldParity(t, "crewPanelSection", reflect.TypeOf(crewPanelSection{}), "apicontract.CrewPanelSection", reflect.TypeOf(apicontract.CrewPanelSection{}))
	assertWireStructFieldParity(t, "crewPanelReply", reflect.TypeOf(crewPanelReply{}), "apicontract.CrewPanel", reflect.TypeOf(apicontract.CrewPanel{}))
	assertWireStructFieldParity(t, "crewDashboardsTabItem", reflect.TypeOf(crewDashboardsTabItem{}), "apicontract.CrewDashboardsTabItem", reflect.TypeOf(apicontract.CrewDashboardsTabItem{}))
	assertWireStructFieldParity(t, "crewDashboardsTab", reflect.TypeOf(crewDashboardsTab{}), "apicontract.CrewDashboardsTab", reflect.TypeOf(apicontract.CrewDashboardsTab{}))
	assertWireStructFieldParity(t, "crewShareOption", reflect.TypeOf(crewShareOption{}), "apicontract.CrewShareOption", reflect.TypeOf(apicontract.CrewShareOption{}))
	assertWireStructFieldParity(t, "crewShareAsk", reflect.TypeOf(crewShareAsk{}), "apicontract.CrewShareAsk", reflect.TypeOf(apicontract.CrewShareAsk{}))
	assertWireStructFieldParity(t, "crewShareAction", reflect.TypeOf(crewShareAction{}), "apicontract.CrewShareAction", reflect.TypeOf(apicontract.CrewShareAction{}))
	assertWireStructFieldParity(t, "crewShareAgent", reflect.TypeOf(crewShareAgent{}), "apicontract.CrewShareAgent", reflect.TypeOf(apicontract.CrewShareAgent{}))
	assertWireStructFieldParity(t, "crewShareActionsGroup", reflect.TypeOf(crewShareActionsGroup{}), "apicontract.CrewShareActionsGroup", reflect.TypeOf(apicontract.CrewShareActionsGroup{}))
	assertWireStructFieldParity(t, "crewShareSlack", reflect.TypeOf(crewShareSlack{}), "apicontract.CrewShareSlack", reflect.TypeOf(apicontract.CrewShareSlack{}))
	assertWireStructFieldParity(t, "crewShareSharedPerson", reflect.TypeOf(crewShareSharedPerson{}), "apicontract.CrewShareShared", reflect.TypeOf(apicontract.CrewShareShared{}))
	assertWireStructFieldParity(t, "crewSharePage", reflect.TypeOf(crewSharePage{}), "apicontract.CrewSharePage", reflect.TypeOf(apicontract.CrewSharePage{}))
	assertWireStructFieldParity(t, "crewChatPresencePerson", reflect.TypeOf(crewChatPresencePerson{}), "apicontract.ChatPresencePerson", reflect.TypeOf(apicontract.ChatPresencePerson{}))
	assertWireStructFieldParity(t, "crewChatPresencePayload", reflect.TypeOf(crewChatPresencePayload{}), "apicontract.ChatPresencePayload", reflect.TypeOf(apicontract.ChatPresencePayload{}))
	assertWireStructFieldParity(t, "crewPairQueuedRow", reflect.TypeOf(crewPairQueuedRow{}), "apicontract.PairQueuedMessage", reflect.TypeOf(apicontract.PairQueuedMessage{}))
	assertWireStructFieldParity(t, "crewPairAttachment", reflect.TypeOf(crewPairAttachment{}), "apicontract.PairAttachment", reflect.TypeOf(apicontract.PairAttachment{}))

	// crewTeam includes internal/storage fields (Agents, Pairs, Projects, etc.)
	// alongside its viewer-projected wire fields, so verify every field in
	// apicontract.Team exists on crewTeam with an identical json tag.
	teamServerFields := flatJSONFieldTags(reflect.TypeOf(crewTeam{}))
	teamWireFields := flatJSONFieldTags(reflect.TypeOf(apicontract.Team{}))
	for name, wireTag := range teamWireFields {
		serverTag, ok := teamServerFields[name]
		if !ok {
			t.Errorf("apicontract.Team.%s (json:%q) not present on crewTeam", name, wireTag)
			continue
		}
		if serverTag != wireTag {
			t.Errorf("crewTeam.%s json tag %q != apicontract.Team json tag %q", name, serverTag, wireTag)
		}
	}

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	sample := crewTeamLiveView{
		lastWorkedAt: now,
		Work: &crewTeamMonitorWork{
			Working:         1,
			Label:           "1 working",
			LastWorkedAt:    now.Format(time.RFC3339),
			LastWorkedLabel: "just now",
		},
		Overview: &crewTeamOverview{
			Period: apicontract.TeamOverviewPeriodDay,
			Label:  "today",
			Now:    []crewTeamOverviewNow{{Agent: "Lead", Person: "Teammate"}},
			Counts: crewTeamOverviewCounts{Chats: 2, Decisions: 1, Tokens: 1000},
			Tokens: []crewTeamOverviewTokens{{Person: "Teammate", Tokens: 1000, userID: "internal"}},
			People: []crewTeamOverviewPerson{},
		},
		ProjectID: "proj-1",
		Name:      "Example Team",
		Recent: &crewTeamFeedItem{
			ActorID:  "internal-actor",
			NeedsFor: "internal-needs",
			ID:       "decision:1",
			Kind:     "decision",
			At:       now,
			Person:   "Teammate",
			Title:    "Teammate's Lead",
			Verb:     "decided",
			Line:     "Ship Phase 2",
		},
		Agents:  []crewTeamLiveAgent{},
		Idle:    []crewTeamLiveAgent{},
		People:  []crewTeamLivePerson{},
		Summary: "1 working",
	}
	serverJSON, err := json.Marshal(sample)
	if err != nil {
		t.Fatalf("marshal crewTeamLiveView: %v", err)
	}
	wireJSON, err := json.Marshal(sample.toWire())
	if err != nil {
		t.Fatalf("marshal apicontract.TeamLiveView: %v", err)
	}
	if string(serverJSON) != string(wireJSON) {
		t.Fatalf("crewTeamLiveView.toWire JSON mismatch:\nserver: %s\nwire:   %s", serverJSON, wireJSON)
	}

	round := &crewTeamRound{
		Direction:  apicontract.TeamSyncDirectionUpload,
		Files:      12,
		BytesDone:  512,
		BytesTotal: 1024,
		Started:    now,
		project:    "proj-1",
		published:  now,
	}
	roundServerJSON, err := json.Marshal(round)
	if err != nil {
		t.Fatalf("marshal crewTeamRound: %v", err)
	}
	roundWireJSON, err := json.Marshal(round.toWire())
	if err != nil {
		t.Fatalf("marshal apicontract.TeamSyncProgress: %v", err)
	}
	if string(roundServerJSON) != string(roundWireJSON) {
		t.Fatalf("crewTeamRound.toWire JSON mismatch:\nserver: %s\nwire:   %s", roundServerJSON, roundWireJSON)
	}
}
