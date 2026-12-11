package server

import (
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// A person's line in the Team panel: the summary's unfinished work, else agents at work. A Private chat's agent is
// never named by it.
func TestCrewTeamDoingLine(t *testing.T) {
	rows := []crewTeamReachableAgent{
		{PersonID: "a", Name: "Invoice page", Activity: "running", ChatShare: "full"},
		{PersonID: "a", Name: "Secret plan", Activity: "running", ChatShare: "agent"},
		{PersonID: "a", Name: "Helper", Activity: "running", ChatShare: "full", Worker: true},
		{PersonID: "b", Name: "Idle one", ChatShare: "full"},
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
		{briefing, "b", "Blair", ""},
	} {
		if got, _ := crewTeamDoingLine(c.briefing, rows, c.user, c.name); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
