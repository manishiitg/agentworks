package server

import (
	"strings"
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

// The parent's chat shows a worker's hand-up without the tag and the closing instructions meant for the agent, and a
// function call keeps the plain message instead of a Schedule card (#8880).
func TestAutomationOriginDisplay(t *testing.T) {
	text := workerNextCardText("Deploy monitor", "agent:example", &workerNextCard{Minutes: 15, Question: "Promote build 419?", Options: []string{"Promote now", "Hold"}}, "timeout")
	got := workerForwardDisplay(text)
	if strings.HasPrefix(got, "[") || strings.Contains(got, "agent:example") || !strings.Contains(got, "Promote build 419?") || !strings.Contains(got, "Promote now / Hold") {
		t.Fatalf("workerForwardDisplay = %q: want the question and options without the tag or the agent instructions", got)
	}
	if kind, _, ok := scheduleTurnOrigin("webhook", "Deploy hook"); !ok || kind != automationOriginWebhook {
		t.Fatalf("webhook run = %q %v", kind, ok)
	}
	if _, _, ok := scheduleTurnOrigin("cron", "Called by example"); ok {
		t.Fatal("a function call must not be stamped as a schedule")
	}
}
