package server

import (
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// #8102: a person's Team panel line is their agents' newest work from the past day; older work reads "Quiet today".
// All of a person's agents count, not only the rows the viewer can reach (owner, 14 Dec 22:51): a chat private to its
// person counts without its title.
func TestTeamPanelTodayLineIsNewestWorkFromThePastDay(t *testing.T) {
	now := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
	row := func(person, title, last string, ago time.Duration) crewTeamPanelReach {
		var r crewTeamPanelReach
		r.PersonID, r.Title, r.LastMessage = person, title, last
		r.LastMessageAt = now.Add(-ago).Format(time.RFC3339Nano)
		return r
	}
	out := crewTeamTabReply{
		People: []apicontract.TeamTabPerson{{UserID: "teammate"}, {UserID: "quiet"}, {UserID: "viewer", You: true}},
		Reachable: []crewTeamPanelReach{
			row("teammate", "Fix login page", "", 3*time.Hour),
			row("teammate", "", "Reviewing the  release\nnotes", time.Hour),
			row("quiet", "Old work", "", 30*time.Hour),
		},
	}
	var mine apicontract.TeamTabAgent
	mine.Mine, mine.OwnerID, mine.Title, mine.LastMessageAt = true, "viewer", "Ship the Team panel", now.Add(-2*time.Hour).Format(time.RFC3339)
	out.Agents = []apicontract.TeamTabAgent{mine}
	people := []crewTeamAgentsPerson{{UserID: "quiet", Agents: []crewTeamAgent{{ID: "private", lastWorkedAt: now.Add(-20 * time.Minute)}}}}
	if counts := crewTeamFillToday(&out, people, now); counts["teammate"] != 2 || counts["viewer"] != 1 || counts["quiet"] != 1 {
		t.Fatalf("today counts = %v", counts)
	}
	if got := out.People[2]; got.Today != "Ship the Team panel" {
		t.Fatalf("you today = %q, want your own agent's newest work", got.Today)
	}
	if got := out.People[0]; got.Today != "Reviewing the release notes" || got.TodayAt != now.Add(-time.Hour).Format(time.RFC3339) {
		t.Fatalf("teammate today = %q at %q", got.Today, got.TodayAt)
	}
	if got := out.People[1]; got.Today != "Working in a private chat" {
		t.Fatalf("a private chat today should count without its title, got %q", got.Today)
	}
	// #8127: a person whose agent runs a turn now (a private chat too) is marked running, for the row's green dot.
	people[0].Agents[0].Activity = "running"
	if n, _ := crewTeamMarkRunning(&out, people); n != 1 || !out.People[1].Running || out.People[0].Running {
		t.Fatalf("running = %d, people = %+v; want only the person with a running turn", n, out.People)
	}
	out.People[1].Today, out.People[1].TodayAt = "", ""
	crewTeamFillToday(&out, nil, now)
	if got := out.People[1]; got.Today != "" || got.TodayAt != "" {
		t.Fatalf("work older than a day should read Quiet today, got %q", got.Today)
	}
}
