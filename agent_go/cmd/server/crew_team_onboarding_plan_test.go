package server

import "testing"

// #8644: featuring an agent in the onboarding plan must never expose an agent the whole Team can't already reach
// (a private agent or one paired with chosen people only), and the draft only uses Team-wide agents.
func TestOnboardingPlanFeaturesOnlyTeamWideAgents(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","products":["work"]},{"id":"mate","products":["work"]}]}`)
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "mate"}}, Agents: map[string]crewTeamRegisteredAgent{
		"asked":   {ID: "asked", OwnerID: "owner", Name: "Guide", Purpose: "Project questions", Examples: []string{"What should I look at first?"}, Shared: true},
		"private": {ID: "private", OwnerID: "owner", Name: "Notes", Purpose: "Personal notes"},
		"chosen":  {ID: "chosen", OwnerID: "mate", Name: "Pair", Purpose: "Shared with one person", People: []string{"owner"}},
	}}
	view, err := crewOnboardingView(team, "mate")
	if err != nil {
		t.Fatal(err)
	}
	if ids := view["featured"].([]string); len(ids) != 1 || ids[0] != "asked" || view["first_task"] != "Ask Guide: What should I look at first?" {
		t.Fatalf("draft = %v %q, want only the Team-wide agent", ids, view["first_task"])
	}
	for _, id := range []string{"private", "chosen"} {
		if _, err := saveCrewOnboardingPlan(team, "mate", map[string]any{"featured": []any{"asked", id}}); err == nil {
			t.Fatalf("featuring %s was saved, want refused", id)
		}
	}
	saved, err := saveCrewOnboardingPlan(team, "mate", map[string]any{"first_task": "Run the checkout test", "featured": []any{}})
	if err != nil || saved["saved"] != true || saved["first_task"] != "Run the checkout test" || len(saved["featured"].([]string)) != 0 {
		t.Fatalf("save = %v, %v", saved, err)
	}
}
