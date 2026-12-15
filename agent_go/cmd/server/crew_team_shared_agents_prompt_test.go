package server

import (
	"fmt"
	"strings"
	"testing"
)

// The prompt names only agents with "Let the Team ask it" on (#8197, owner 15 Dec): a paired or private chat is never
// listed, nor the agent itself, and a long list stops at 15 lines.
func TestSharedAgentsPromptListsOnlySharedAgentsButSelf(t *testing.T) {
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"member","products":["work"]}]}`)
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, Agents: map[string]crewTeamRegisteredAgent{
		"a1": {OwnerID: "owner", ChatKey: "team:chat:qa", Name: "QA", Purpose: "Release checks", Shared: true},
		"a2": {OwnerID: "owner", ChatKey: "team:chat:paired", Name: "Paired", InTeam: true},
		"a3": {OwnerID: "owner", ChatKey: "team:chat:private", Name: "Private"},
		"a4": {OwnerID: "owner", ChatKey: "team:chat:self", Name: "Self", Shared: true},
	}}
	agents := crewTeamSharedAgents(team)
	section, count := sharedAgentsPromptSection(agents, map[string]bool{"a4": true})
	if count != 1 || !strings.Contains(section, "- QA (owner): Release checks") {
		t.Fatalf("count=%d section=%q", count, section)
	}
	for _, name := range []string{"Paired", "Private", "Self"} {
		if strings.Contains(section, "- "+name) {
			t.Fatalf("%s listed: %q", name, section)
		}
	}

	var many []crewTeamSharedAgent
	for i := range 17 {
		many = append(many, crewTeamSharedAgent{ID: fmt.Sprint(i), Name: fmt.Sprintf("Agent %02d", i)})
	}
	section, count = sharedAgentsPromptSection(many, nil)
	if count != 17 || strings.Count(section, "\n- ") != sharedAgentsPromptMax || !strings.HasSuffix(section, "and 2 more: search by topic") {
		t.Fatalf("count=%d section=%q", count, section)
	}
}
