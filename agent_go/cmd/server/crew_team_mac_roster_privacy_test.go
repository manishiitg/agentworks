package server

import (
	"slices"
	"testing"
	"time"
)

// #8444: a teammate's Mac agents reach a viewer only as their Pair and Share allow. The Team list read the Mac's tabs
// without marking Only me ones, so every tab passed its filter; and a row the viewer may only ask (Share, no Pair)
// carried its chat preview and changed files.
func TestCrewTeamMacRosterPrivacyFollowsPairAndShare(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	yes := true
	reg := func(tab string) crewTeamRegisteredAgent {
		return crewTeamRegisteredAgent{ID: "team-agent-" + tab, OwnerID: "member", Tab: tab, ChatKey: "p:chat:" + tab, Name: tab, Place: "mac"}
	}
	whole, chosen, shared, private := reg("whole"), reg("chosen"), reg("shared"), reg("private")
	whole.InTeam = true
	chosen.People = []string{"picked"}
	shared.Shared = true
	team := crewTeam{ProjectID: "p", OwnerID: "owner", On: true,
		People: []crewTeamPerson{{UserID: "member"}, {UserID: "picked"}, {UserID: "other"}},
		Agents: map[string]crewTeamRegisteredAgent{whole.ID: whole, chosen.ID: chosen, shared.ID: shared, private.ID: private}}
	// As the Mac lists them: no Only me mark, and one agent the Team has not saved yet.
	tabs := []crewMacTeamTab{{Tab: "whole"}, {Tab: "chosen"}, {Tab: "shared"}, {Tab: "private"}, {Tab: "unsaved", InitialInTeam: &yes}}
	listed := func(tm crewTeam, viewer string) []string {
		var names []string
		for _, tab := range filterCrewMacTabsForTeam(markCrewMacOnlyMe(tm, "member", tabs), "member", viewer, tm, true) {
			names = append(names, tab.Tab)
		}
		return names
	}
	for _, c := range []struct {
		name, viewer string
		want         []string
	}{
		{"a chosen teammate", "picked", []string{"whole", "chosen", "shared"}},
		{"a teammate not chosen", "other", []string{"whole", "shared"}},
	} {
		if got := listed(team, c.viewer); !slices.Equal(got, c.want) {
			t.Errorf("%s is listed %v, want %v", c.name, got, c.want)
		}
	}
	revoked := team
	revoked.Agents = map[string]crewTeamRegisteredAgent{whole.ID: whole, shared.ID: shared, private.ID: private}
	unpicked := chosen
	unpicked.People = nil
	revoked.Agents[chosen.ID] = unpicked
	if got := listed(revoked, "picked"); !slices.Equal(got, []string{"whole", "shared"}) {
		t.Errorf("after the Pair was taken back the teammate is listed %v", got)
	}

	// The rows that reach a teammate: Pair readers keep the chat preview and work, an ask-only viewer the public card.
	row := func(a crewTeamRegisteredAgent) crewTeamAgent {
		return crewTeamAgent{ID: a.ID, Tab: a.Tab, Name: a.Name, Purpose: "line", lastMessage: crewTeamMessagePreview{LastMessage: "chat text"},
			workFiles:   []crewTeamWorkFileSet{{Repo: "app", Files: []string{"main.go"}}},
			WorkContext: &crewTeamWorkContext{Repo: "app", Branch: "fix", IssueRef: "#1", TeamIssue: true}}
	}
	now := time.Now().UTC()
	for _, c := range []struct {
		name, viewer string
		tm           crewTeam
		agent        crewTeamRegisteredAgent
		readable     bool
	}{
		{"whole Team Pair", "other", team, whole, true},
		{"chosen viewer", "picked", team, chosen, true},
		{"ask only", "other", team, shared, false},
		{"Pair taken back", "picked", revoked, chosen, false},
	} {
		rows := []crewTeamAgent{row(c.agent)}
		crewTeamKeepAskOnlyCards(c.tm, c.viewer, rows, now)
		got := rows[0]
		hasChat := got.lastMessage.LastMessage != "" || len(got.workFiles) > 0 || got.WorkContext == nil || got.WorkContext.Repo != ""
		if hasChat != c.readable {
			t.Errorf("%s: chat preview and work kept=%v, want %v", c.name, hasChat, c.readable)
		}
		if !c.readable && (got.Purpose != "line" || got.WorkContext == nil || got.WorkContext.IssueRef != "#1") {
			t.Errorf("%s: the public card lost its line or Team issue: %+v", c.name, got)
		}
	}
}
