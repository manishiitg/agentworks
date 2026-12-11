package server

import (
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// A person's line in the Team panel: the summary's unfinished work, else agents at work. A Private chat's agent is
// never named by it.
func TestCrewTeamDoingLine(t *testing.T) {
	row := func(person, name, activity, share, at string, worker bool) crewTeamPanelReach {
		r := crewTeamPanelReach{}
		r.ID, r.PersonID, r.Name, r.Activity, r.ChatShare, r.LastMessageAt, r.Worker = name, person, name, activity, share, at, worker
		return r
	}
	rows := []crewTeamPanelReach{
		row("a", "Invoice page", "running", "full", "", false),
		row("a", "Secret plan", "running", crewChatShareAgent, "", false),
		row("a", "Helper", "running", "full", "", true),
		row("b", "Older", "", "full", "2026-12-10T10:00:00Z", false),
		row("b", "Newer", "", "full", "2026-12-11T10:00:00Z", false),
		row("b", "Secret newest", "", crewChatShareAgent, "2026-12-11T11:00:00Z", false),
	}
	briefing := &crewTeamDigestBriefing{People: []apicontract.TeamDigestPersonSection{
		{Name: "Alex", Items: []apicontract.TeamDigestPersonItem{{Status: "done", Text: "Old"}, {Status: "in_progress", Text: "Part refunds"}}},
	}}
	for _, c := range []struct {
		briefing         *crewTeamDigestBriefing
		user, name, want string
	}{
		{briefing, "a", "Alex", "Part refunds"},
		{nil, "a", "Alex", "Invoice page"},
		{briefing, "b", "Blair", "Newer"},
		{briefing, "c", "Casey", "No agents shared yet"},
	} {
		if got, _, _ := crewTeamDoingLine(c.briefing, rows, c.user, c.name); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
