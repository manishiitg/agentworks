package server

import (
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// #8102: a person's Team panel line is their agents' newest work from the past day; older work reads "Quiet today".
// The viewer's own agents count too: they are not reach rows, and "you" read Quiet today all day (owner, 14 Dec 22:51).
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
	if counts := crewTeamFillToday(&out, now); counts["teammate"] != 2 || counts["viewer"] != 1 || counts["quiet"] != 0 {
		t.Fatalf("today counts = %v", counts)
	}
	if got := out.People[2]; got.Today != "Ship the Team panel" {
		t.Fatalf("you today = %q, want your own agent's newest work", got.Today)
	}
	if got := out.People[0]; got.Today != "Reviewing the release notes" || got.TodayAt != now.Add(-time.Hour).Format(time.RFC3339) {
		t.Fatalf("teammate today = %q at %q", got.Today, got.TodayAt)
	}
	if got := out.People[1]; got.Today != "" || got.TodayAt != "" {
		t.Fatalf("work older than a day should read Quiet today, got %q", got.Today)
	}
}
