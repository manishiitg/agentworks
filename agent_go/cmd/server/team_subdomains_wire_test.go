package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// TestTeamSubdomainsWireContractsMatch ensures every non-aliased Team sub-domain
// server struct (those carrying unexported helper fields like lastWorkedAt)
// stays field-and-tag-identical to its apicontract projection, and that
// CrewPeopleReply preserves explicit `"changed": false` vs omitted `changed`.
func TestTeamSubdomainsWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "crewTeamCatchUpOwnAgent", reflect.TypeOf(crewTeamCatchUpOwnAgent{}), "apicontract.TeamCatchUpOwnAgent", reflect.TypeOf(apicontract.TeamCatchUpOwnAgent{}))
	assertWireStructFieldParity(t, "crewTeamCatchUpView", reflect.TypeOf(crewTeamCatchUpView{}), "apicontract.TeamCatchUpView", reflect.TypeOf(apicontract.TeamCatchUpView{}))
	assertWireStructFieldParity(t, "crewTeamAskTeamView", reflect.TypeOf(crewTeamAskTeamView{}), "apicontract.TeamAskTeamView", reflect.TypeOf(apicontract.TeamAskTeamView{}))
	assertWireStructFieldParity(t, "crewTeamDigestView", reflect.TypeOf(crewTeamDigestView{}), "apicontract.TeamDigestView", reflect.TypeOf(apicontract.TeamDigestView{}))
	assertWireStructFieldParity(t, "crewTeamSearchLiveAgent", reflect.TypeOf(crewTeamSearchLiveAgent{}), "apicontract.TeamSearchLiveAgent", reflect.TypeOf(apicontract.TeamSearchLiveAgent{}))
	assertWireStructFieldParity(t, "crewTeamSearchDocHit", reflect.TypeOf(crewTeamSearchDocHit{}), "apicontract.TeamSearchDocHit", reflect.TypeOf(apicontract.TeamSearchDocHit{}))
	assertWireStructFieldParity(t, "crewTeamSearchChatHit", reflect.TypeOf(crewTeamSearchChatHit{}), "apicontract.TeamSearchChatHit", reflect.TypeOf(apicontract.TeamSearchChatHit{}))
	assertWireStructFieldParity(t, "crewTeamSearchVisibility", reflect.TypeOf(crewTeamSearchVisibility{}), "apicontract.TeamSearchVisibility", reflect.TypeOf(apicontract.TeamSearchVisibility{}))
	assertWireStructFieldParity(t, "crewTeamSearchReply", reflect.TypeOf(crewTeamSearchReply{}), "apicontract.TeamSearchReply", reflect.TypeOf(apicontract.TeamSearchReply{}))
	assertWireStructFieldParity(t, "crewTeamSearchAllTeam", reflect.TypeOf(crewTeamSearchAllTeam{}), "apicontract.TeamSearchAllTeam", reflect.TypeOf(apicontract.TeamSearchAllTeam{}))
	assertWireStructFieldParity(t, "crewTeamSearchAllReply", reflect.TypeOf(crewTeamSearchAllReply{}), "apicontract.TeamSearchAllReply", reflect.TypeOf(apicontract.TeamSearchAllReply{}))

	// TeamSearchReply and TeamSearchAllReply JSON wire shape checks:
	// - single-team replies carry visibility + team_name and omit teams_checked
	// - cross-team replies carry teams_checked even when active_teams is omitted
	rawSingle, err := json.Marshal(crewTeamSearchReply{
		ProjectID:   "proj-1",
		TeamName:    "Core",
		GeneratedAt: "2026-12-06T00:00:00Z",
		Mode:        "browse",
		Since:       "24h",
		Live: []crewTeamSearchLiveAgent{{
			Person:    "alice",
			AgentName: "api",
			Online:    true,
			ChatShare: "whole_chat",
			PRNumber:  42,
			PRURL:     "https://example.com/pr/42",
			IssueRef:  "#42",
		}},
		Visibility: crewTeamSearchVisibility{
			WholeChatAgents:   1,
			PrivateAgentNames: []string{"secret-agent"},
			UnsyncedAgents:    1,
		},
	})
	if err != nil {
		t.Fatalf("marshal crewTeamSearchReply: %v", err)
	}
	singleJSON := string(rawSingle)
	for _, want := range []string{`"team_name":"Core"`, `"pr_number":42`, `"pr_url":"https://example.com/pr/42"`, `"issue_ref":"#42"`, `"private_agent_names":["secret-agent"]`, `"unsynced_agents":1`} {
		if !strings.Contains(singleJSON, want) {
			t.Fatalf("expected %s in TeamSearchReply JSON, got %s", want, singleJSON)
		}
	}
	if strings.Contains(singleJSON, `"teams_checked"`) {
		t.Fatalf("unexpected teams_checked in single-team reply: %s", singleJSON)
	}

	rawAll, err := json.Marshal(crewTeamSearchAllReply{
		ProjectID:    "all",
		GeneratedAt:  "2026-12-06T00:00:00Z",
		Mode:         "search",
		Since:        "7d",
		TeamsChecked: 2,
		QuietTeams:   []string{"Core", "Infra"},
	})
	if err != nil {
		t.Fatalf("marshal crewTeamSearchAllReply: %v", err)
	}
	allJSON := string(rawAll)
	for _, want := range []string{`"teams_checked":2`, `"quiet_teams":["Core","Infra"]`} {
		if !strings.Contains(allJSON, want) {
			t.Fatalf("expected %s in TeamSearchAllReply JSON, got %s", want, allJSON)
		}
	}
	if strings.Contains(allJSON, `"active_teams"`) {
		t.Fatalf("expected empty active_teams to be omitted, got %s", allJSON)
	}

	// Explicit false must serialize as `"changed":false`, whereas preview replies omit `changed`.
	unchanged := false
	rawUnchanged, err := json.Marshal(apicontract.CrewPeopleReply{Changed: &unchanged, Note: "Already there."})
	if err != nil {
		t.Fatalf("marshal CrewPeopleReply(changed=false): %v", err)
	}
	if !strings.Contains(string(rawUnchanged), `"changed":false`) {
		t.Fatalf("expected explicit changed:false in JSON, got %s", string(rawUnchanged))
	}

	rawPreview, err := json.Marshal(apicontract.CrewPeopleReply{ConfirmNeeded: true})
	if err != nil {
		t.Fatalf("marshal CrewPeopleReply(confirm_needed=true): %v", err)
	}
	if strings.Contains(string(rawPreview), `"changed"`) {
		t.Fatalf("expected changed to be omitted on preview reply, got %s", string(rawPreview))
	}
}
