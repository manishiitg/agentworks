package server

import (
	"strings"
	"testing"
)

// #8529: even a builder who can read this chat cannot look up the
// maker's watch configuration. The opaque row ID is not the schedule key.
func TestCrewSharePlaceTargetOnlyUsesOwnChat(t *testing.T) {
	team := crewTeam{ProjectID: "p", Agents: map[string]crewTeamRegisteredAgent{
		"a": {OwnerID: "maker", ChatKey: "p:chat:one"},
	}}
	row := crewTeamTabAgent{Key: "a", OwnerID: "maker", Mine: true, WatchKey: "p:chat:two"}
	if p, c := crewSharePlaceTarget(team, "maker", row); p != "p" || c != "p:chat:one" {
		t.Fatalf("wrong registered target %q %q", p, c)
	}
	if _, c := crewSharePlaceTarget(team, "other", row); c != "" {
		t.Fatal("another builder got the maker's target")
	}
	row.OwnerID = "other"
	if _, c := crewSharePlaceTarget(team, "other", row); c != "" {
		t.Fatal("mismatched registry owner")
	}
	row.Key = "p:chat:two"
	if _, c := crewSharePlaceTarget(team, "other", row); c != "p:chat:two" {
		t.Fatal("new own chat missing before registration")
	}
	row.Mine = false
	if _, c := crewSharePlaceTarget(team, "other", row); c != "" {
		t.Fatal("peer row selected")
	}
}

func TestCrewSharePlaceSuggestionsDoNotActivateHints(t *testing.T) {
	places := crewShareWatchSuggestions("release reviews", map[string]string{"slack": "#releases", "github": "org/project"}, map[string]bool{"gmail": true})
	byID := map[string]bool{}
	for _, p := range places {
		byID[p.ID] = true
		if p.Enabled != (p.ID == "gmail") {
			t.Errorf("%s: a connection is not a saved watch", p.ID)
		}
		if p.ID == "google_chat" {
			if p.Action != "" {
				t.Error("unsupported service offered setup")
			}
			continue
		}
		if p.Action == "" || !strings.Contains(p.Action, "release reviews") {
			t.Errorf("%s: missing setup scope", p.ID)
		}
		if (p.ID == "slack" && !strings.Contains(p.Action, "#releases")) || (p.ID == "github" && !strings.Contains(p.Action, "org/project")) {
			t.Errorf("%s: lost project hint", p.ID)
		}
	}
	for _, id := range []string{"slack", "github", "gmail", "google_chat"} {
		if !byID[id] {
			t.Errorf("missing %s", id)
		}
	}
}
