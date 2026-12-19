package server

import (
	"context"
	"testing"
)

// Online Agents v1 (#9057, owner 18 Dec 19:25): Run online is one click. A chat shared with the Team goes to the
// Team's online project (created when it has none); a private chat, or one whose Team can't take it, goes to the
// person's private online space. Two Team online projects is the one case that stops with a message.
func TestRunOnlinePlacesByChatStatus(t *testing.T) {
	mine := continuePlace{Kind: "server", Space: "mine", Name: "Just me", Team: "t1", Project: "p-mine"}
	team := continuePlace{Kind: "server", Space: "team", Name: "Team", Team: "t1", Project: "p-team"}
	newTeam := continuePlace{Kind: "server", Space: "team", Name: "Team", Team: "t1", ProjectName: "Create the Team online project"}
	twoTeam := continuePlace{Kind: "server", Space: "team", Team: "t1", Problem: "Ask the owner to keep one Team online project."}
	noTeam := continuePlace{Kind: "server", Space: "team", Team: "t1", Problem: "The Team is unavailable for this chat."}
	serverA := continuePlace{Kind: "server", Space: "mine", Name: "Company A", Connection: "a"}
	serverB := continuePlace{Kind: "server", Space: "mine", Name: "Company B", Connection: "b"}
	usedA, usedB, offline := serverA, serverB, serverA
	usedA.Project, usedB.Project, offline.Problem = "p-a", "p-b", "Check your server sign-in and try again."
	cases := []struct {
		name     string
		rows     []continuePlace
		teamChat bool
		space    string
		reason   string
		problem  bool
	}{
		{"private chat", []continuePlace{mine, team}, false, "mine", "private_chat", false},
		{"team chat", []continuePlace{mine, team}, true, "team", "team_chat", false},
		{"team chat, no Team online project yet", []continuePlace{mine, newTeam}, true, "team", "team_chat", false},
		{"team chat, Team unavailable", []continuePlace{mine, noTeam}, true, "mine", "no_team", false},
		{"no Team at all", []continuePlace{mine}, true, "mine", "no_team", false},
		{"two Team online projects", []continuePlace{mine, twoTeam}, true, "", "", true},
		// A project with no Team link can reach several companies' servers: never pick one by list order.
		{"several servers, none used yet", []continuePlace{serverA, serverB}, false, "", "", true},
		{"several servers, one offline", []continuePlace{offline, serverB}, false, "", "", true},
		{"several servers, space on two", []continuePlace{usedA, usedB}, false, "", "", true},
		{"several servers, space on one", []continuePlace{serverA, usedB}, false, "mine", "private_chat", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, reason, problem := oneClickPlace(tc.rows, tc.teamChat)
			if (problem != "") != tc.problem {
				t.Fatalf("problem = %q, want problem=%t", problem, tc.problem)
			}
			if tc.problem {
				return
			}
			if got.Space != tc.space || reason != tc.reason {
				t.Fatalf("got space=%s reason=%s, want %s %s", got.Space, reason, tc.space, tc.reason)
			}
			if len(tc.rows) > 1 && tc.rows[1] == usedB && got.Connection != "b" {
				t.Fatalf("got server %q, want the one that already has this project's space", got.Connection)
			}
		})
	}
	if got, reason, problem := chosenPlace([]continuePlace{serverA, serverB}, serverB); problem != "" || got.Connection != "b" || reason != "person_choice" {
		t.Fatalf("chosen server = %q %q %q", got.Connection, reason, problem)
	}
	if _, _, problem := chosenPlace([]continuePlace{offline, serverB}, serverA); problem == "" {
		t.Fatal("an offline server was accepted as the person's choice")
	}
	tabs := continueTeamView{}
	tabs.Agents = []continueTeamAgent{{Tab: "a", Mine: true, InTeam: true}, {Tab: "b", Mine: true, Audience: "only_me"}, {Tab: "c", Mine: true, Audience: "chosen"}, {Tab: "d", Mine: false, InTeam: true}}
	for tab, want := range map[string]bool{"a": true, "b": false, "c": true, "d": false, "missing": false} {
		if got := tabs.chatIsTeam(tab); got != want {
			t.Fatalf("chatIsTeam(%s) = %t, want %t", tab, got, want)
		}
	}
}

// Owner 18 Dec 19:25: one click moves the chat's running schedules and Slack Watchers with no question. A paused
// job stays on the Mac: after a first move the Mac copy is paused, so moving again never makes a second online job.
func TestMoveSwitchesSchedulesInOneStep(t *testing.T) {
	p := &continueOnlinePlan{}
	running := p.option(transferSchedules, "timer", "daily", "Daily", "")
	running.running = true
	paused := p.option(transferSchedules, "timer", "moved-before", "Weekly", "")
	watch := p.option("Slack Watchers", slackWatchKind, "w1", "Watch", "")
	watch.running = true
	key := p.option(transferSecrets, "key", "API", "API", "")
	if n := p.moveRunningJobs(); n != 2 {
		t.Fatalf("moveRunningJobs = %d, want 2", n)
	}
	if !p.wants("timer", "daily") || !p.wants(slackWatchKind, "w1") || paused.Selected || !key.Selected {
		t.Fatalf("selection: daily=%t watch=%t paused=%t key=%t", running.Selected, watch.Selected, paused.Selected, key.Selected)
	}

	// Not ready: every job stays on the Mac and the card says so; nothing is staged online.
	session := "one-click-schedules"
	cardKey := continueOnlineCardKey("maker", session)
	p.macProject, p.ProjectID, p.Status = "mac", "srv", "moved"
	p.Done = &continueOnlineDone{ChatID: "new", SetupState: "missing"}
	continueOnlineCards.Lock()
	continueOnlineCards.plans[cardKey] = p
	continueOnlineCards.Unlock()
	defer func() {
		continueOnlineCards.Lock()
		delete(continueOnlineCards.plans, cardKey)
		continueOnlineCards.Unlock()
	}()
	result := new(StreamingAPI).finishContinuationReview(context.Background(), "maker", session, "mac", "srv", "new")
	if result["failed"] != 2 || result["slack_watchers_moved"] != 0 || p.timers["daily"] {
		t.Fatalf("not ready result = %+v", result)
	}
}
