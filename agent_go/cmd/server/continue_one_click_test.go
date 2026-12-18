package server

import "testing"

// Online Agents v1 (#9057, owner 18 Dec 19:25): Run online is one click. A chat shared with the Team goes to the
// Team's online project (created when it has none); a private chat, or one whose Team can't take it, goes to the
// person's private online space. Two Team online projects is the one case that stops with a message.
func TestRunOnlinePlacesByChatStatus(t *testing.T) {
	mine := continuePlace{Kind: "server", Space: "mine", Name: "Just me", Team: "t1", Project: "p-mine"}
	team := continuePlace{Kind: "server", Space: "team", Name: "Team", Team: "t1", Project: "p-team"}
	newTeam := continuePlace{Kind: "server", Space: "team", Name: "Team", Team: "t1", ProjectName: "Create the Team online project"}
	twoTeam := continuePlace{Kind: "server", Space: "team", Team: "t1", Problem: "Ask the owner to keep one Team online project."}
	noTeam := continuePlace{Kind: "server", Space: "team", Team: "t1", Problem: "The Team is unavailable for this chat."}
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
		})
	}
	tabs := continueTeamView{}
	tabs.Agents = []continueTeamAgent{{Tab: "a", Mine: true, InTeam: true}, {Tab: "b", Mine: true, Audience: "only_me"}, {Tab: "c", Mine: true, Audience: "chosen"}, {Tab: "d", Mine: false, InTeam: true}}
	for tab, want := range map[string]bool{"a": true, "b": false, "c": true, "d": false, "missing": false} {
		if got := tabs.chatIsTeam(tab); got != want {
			t.Fatalf("chatIsTeam(%s) = %t, want %t", tab, got, want)
		}
	}
}
