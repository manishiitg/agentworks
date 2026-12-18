package server

import (
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

// The watcher card's icon comes only from the watcher's saved setup; a script that touches several apps, or none,
// gets the plain watcher icon rather than a guessed brand (#8880).
func TestWatcherAppFromSavedSetup(t *testing.T) {
	cases := []struct {
		name string
		cfg  *conditiontrigger.Config
		want string
	}{
		{"native slack reply wait", &conditiontrigger.Config{ReplyWait: &conditiontrigger.ReplyWait{Source: conditiontrigger.ReplySourceSlack}}, "slack"},
		{"github pr", &conditiontrigger.Config{GitHubPR: &conditiontrigger.GitHubPR{}}, "github"},
		{"personal gmail inbox", &conditiontrigger.Config{CheckMode: "inbox", EmailSource: "personal_gmail"}, "gmail"},
		{"project inbox", &conditiontrigger.Config{CheckMode: "inbox", EmailSource: "crew_inbox"}, ""},
		{"notion secret", &conditiontrigger.Config{Secrets: []string{"NOTION_API_KEY"}}, "notion"},
		{"linear host", &conditiontrigger.Config{Script: `fetch("https://api.linear.app/graphql")`}, "linear"},
		{"sheets host", &conditiontrigger.Config{Script: "GET https://sheets.googleapis.com/v4/spreadsheets/x"}, "googlesheets"},
		{"two apps", &conditiontrigger.Config{Secrets: []string{"SLACK_BOT"}, Script: "https://api.notion.com/v1"}, ""},
		{"plain web check", &conditiontrigger.Config{Script: "curl https://status.example.com"}, ""},
	}
	for _, tc := range cases {
		if got, _ := watcherApp(tc.cfg); got != tc.want {
			t.Errorf("%s: watcherApp = %q, want %q", tc.name, got, tc.want)
		}
	}
}
