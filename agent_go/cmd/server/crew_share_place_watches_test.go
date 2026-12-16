package server

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

// #8529: crewShareActivePlaces attributes only enabled owner watches and [Share:<id>]-tagged
// schedules to their exact "<project>:chat:<tabID>" key, with no global or cross-chat fallback.
func TestCrewShareActivePlacesEnabledOwnerChatScoped(t *testing.T) {
	now := time.Unix(1_750_000_000, 0)
	crewProf := agentprofiles.Profile{ID: crewProfileID, Product: crewProfileID}
	makeJob := func(user, project string, sched productschedule.Schedule) productScheduleJob {
		return productScheduleJob{
			UserID:    user,
			Profile:   crewProf,
			ProjectID: project,
			Schedule:  sched,
		}
	}

	jobs := []productScheduleJob{
		// Enabled owner native watches on proj:chat:t1 (Slack ongoing, GitHub PR, Personal Gmail).
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-slack", Enabled: true,
			Condition: &conditiontrigger.Config{
				ReplyWait: &conditiontrigger.ReplyWait{
					Source:  conditiontrigger.ReplySourceSlack,
					ChatKey: "proj:chat:t1",
					Ongoing: true,
				},
				Target: conditiontrigger.Target{Kind: "agent", ChatID: "t1"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-gh-pr", Enabled: true,
			Condition: &conditiontrigger.Config{
				GitHubPR: &conditiontrigger.GitHubPR{
					ChatKey:    "proj:chat:t1",
					Repository: "example/app",
					Number:     18,
					Mode:       "ready",
				},
				Target: conditiontrigger.Target{Kind: "agent", ChatID: "t1"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-gmail", Enabled: true,
			Condition: &conditiontrigger.Config{
				CheckMode:      "inbox",
				EmailSource:    "personal_gmail",
				EmailAccountID: "g-own",
				Target:         conditiontrigger.Target{Kind: "agent", ChatID: "t1"},
			},
		}),

		// Separate chat proj:chat:t2: legacy SlackThread, GitHub issue wait, and tagged schedules/scripted watcher.
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-legacy-slack", Enabled: true,
			Condition: &conditiontrigger.Config{
				SlackThread: &conditiontrigger.SlackThread{
					ChatKey:   "proj:chat:t2",
					ExpiresAt: now.Add(time.Hour).Unix(),
				},
				Target: conditiontrigger.Target{Kind: "agent", ChatID: "t2"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-gh-issue", Enabled: true,
			Condition: &conditiontrigger.Config{
				ReplyWait: &conditiontrigger.ReplyWait{
					Source:  conditiontrigger.ReplySourceGitHubIssue,
					ChatKey: "proj:chat:t2",
					Ongoing: true,
				},
				Target: conditiontrigger.Target{Kind: "agent", ChatID: "t2"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-script-linear", Name: "[Share:linear] Check assigned issues", Enabled: true,
			Condition: &conditiontrigger.Config{
				CheckMode: "schedule",
				Script:    "watchers/linear.py",
				Target:    conditiontrigger.Target{Kind: "agent", ChatID: "t2"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-notion", Name: "[share:notion] Watch release notes", Enabled: true, ChatKey: "proj:chat:t2",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-gchat", Name: "[Share:google_chat] Launch room", Enabled: true, ChatKey: "proj:chat:t2",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-gdocs", Name: "[Share:google_docs] Launch checklist", Enabled: true, ChatKey: "proj:chat:t2",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-gsheets", Name: "[Share:google_sheets] Release tracker", Enabled: true, ChatKey: "proj:chat:t2",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-gcal", Name: "[Share:google_calendar] Release window", Enabled: true, ChatKey: "proj:chat:t2",
		}),

		// Separate chat proj:chat:t3: GitHub webhook event watcher.
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-gh-hook", Enabled: true,
			Condition: &conditiontrigger.Config{
				CheckMode:     "event",
				EventAuthMode: "github",
				Target:        conditiontrigger.Target{Kind: "agent", ChatID: "t3"},
			},
		}),

		// Must be ignored: disabled, expired, non-owner, other project, foreign bound chat,
		// non-agent targets, main/new/empty/isolated/workflow/named-agent, and invalid or non-prefix tags.
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-disabled", Enabled: false,
			Condition: &conditiontrigger.Config{
				ReplyWait: &conditiontrigger.ReplyWait{Source: conditiontrigger.ReplySourceSlack, ChatKey: "proj:chat:t3", Ongoing: true},
				Target:    conditiontrigger.Target{Kind: "agent", ChatID: "t3"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-expired", Enabled: true,
			Condition: &conditiontrigger.Config{
				ReplyWait: &conditiontrigger.ReplyWait{Source: conditiontrigger.ReplySourceSlack, ChatKey: "proj:chat:t3", ExpiresAt: now.Unix()},
				Target:    conditiontrigger.Target{Kind: "agent", ChatID: "t3"},
			},
		}),
		makeJob("teammate", "proj", productschedule.Schedule{
			ID: "s-other-user", Name: "[Share:slack] Teammate check", Enabled: true, ChatKey: "proj:chat:t3",
		}),
		makeJob("owner", "other", productschedule.Schedule{
			ID: "s-other-project", Name: "[Share:slack] Other project", Enabled: true, ChatKey: "other:chat:t1",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-foreign-bound", Enabled: true,
			Condition: &conditiontrigger.Config{
				ReplyWait: &conditiontrigger.ReplyWait{Source: conditiontrigger.ReplySourceSlack, ChatKey: "other:chat:t1", Ongoing: true},
				Target:    conditiontrigger.Target{Kind: "agent", ChatID: "t3"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-feed", Enabled: true,
			Condition: &conditiontrigger.Config{
				CheckMode:   "inbox",
				EmailSource: "personal_gmail",
				Target:      conditiontrigger.Target{Kind: "feed", App: "mail"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-new-tab", Enabled: true,
			Condition: &conditiontrigger.Config{
				CheckMode:   "inbox",
				EmailSource: "personal_gmail",
				Target:      conditiontrigger.Target{Kind: "agent", ChatID: conditionNewChatTab},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-main-tab", Enabled: true,
			Condition: &conditiontrigger.Config{
				CheckMode:   "inbox",
				EmailSource: "personal_gmail",
				Target:      conditiontrigger.Target{Kind: "agent", ChatID: codeChatMainName},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-empty-chat", Name: "[Share:linear] Global schedule", Enabled: true, ChatKey: "",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-isolated", Name: "[Share:linear] Isolated schedule", Enabled: true, ChatKey: "proj:chat:t3", Isolated: true,
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-workflow", Name: "[Share:linear] Workflow clock", Enabled: true, ChatKey: "proj:chat:t3", WorkflowID: "wf-1",
		}),
		{
			UserID:    "owner",
			Profile:   agentprofiles.Profile{ID: "agentworks", Product: "agentworks"},
			ProjectID: "proj",
			Schedule:  productschedule.Schedule{ID: "s-non-crew", Name: "[Share:linear] Non-crew", Enabled: true, ChatKey: "proj:chat:t3"},
		},
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-mid-title", Name: "Notes about [Share:linear] later", Enabled: true, ChatKey: "proj:chat:t3",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-unsupported", Name: "[Share:team] Team tag", Enabled: true, ChatKey: "proj:chat:t3",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-untagged", Name: "Daily status check", Enabled: true, ChatKey: "proj:chat:t3",
		}),
	}

	got := crewShareActivePlacesFromJobs("owner", "proj", jobs, now)
	want := map[string]map[string]bool{
		"proj:chat:t1": {
			"slack":  true,
			"github": true,
			"gmail":  true,
		},
		"proj:chat:t2": {
			"slack":           true,
			"github":          true,
			"linear":          true,
			"notion":          true,
			"google_chat":     true,
			"google_docs":     true,
			"google_sheets":   true,
			"google_calendar": true,
		},
		"proj:chat:t3": {
			"github": true,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("crewShareActivePlacesFromJobs =\n%#v\nwant:\n%#v", got, want)
	}

	// Empty inputs fail closed to empty map without touching global state.
	if empty := crewShareActivePlaces(context.Background(), "", "proj"); len(empty) != 0 {
		t.Fatalf("empty user returned %#v", empty)
	}
	if empty := crewShareActivePlaces(context.Background(), "owner", ""); len(empty) != 0 {
		t.Fatalf("empty project returned %#v", empty)
	}
}

// #8529: crewShareWatchHints returns only the first safe Team context hint per slack/github key
// from local admitted Team records, with zero external requests.
func TestCrewShareWatchHintsFirstSafeTeamContextOnly(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("AGENTWORKS_PRODUCTS_AVAILABLE_TO_ALL", "")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","role":"member","products":["work"]},
		{"id":"outsider","role":"member","products":["work"]},
		{"id":"disabled","role":"member","disabled":true,"products":["work"]}
	]}`)
	owners := withProjectOwnerRegistry(t)
	if err := owners.Register(projectOwnerRecord{
		Product:   crewProfileID,
		Folder:    "test-team",
		ProjectID: "team",
		OwnerID:   "owner",
		Shared:    true,
	}); err != nil {
		t.Fatal(err)
	}

	if err := writeCrewTeamAgentFixture(crewTeam{
		ProjectID: "team",
		OwnerID:   "owner",
		On:        true,
		Repos:     []string{"Example/Zeta", "Example/Alpha", "local/private-clone"},
		Folder:    crewTeamFolder{ID: "shared", Folders: []string{"team"}},
	}); err != nil {
		t.Fatal(err)
	}
	dir, err := crewTeamDir("team")
	if err != nil {
		t.Fatal(err)
	}
	book := teamSourceBook{
		Version: 4,
		Sources: []teamSource{
			{ID: "ref-1", Kind: "Slack", Title: "#releases — Prod deploys", URL: "https://example.slack.com/archives/C01234567"},
			{ID: "ref-2", Kind: "Slack", Title: "#alerts", URL: "https://example.slack.com/archives/C07654321"},
			{ID: "ref-3", Kind: "Slack", Title: "DM with Alex", URL: "https://example.slack.com/archives/D01234567"},
			{ID: "ref-4", Kind: "Slack", Title: "xoxb-secret-token", URL: "https://example.slack.com/archives/C09999999"},
			{ID: "ref-5", Kind: "GitHub", Title: "Docs", URL: "https://github.com/Example/Beta/issues"},
		},
	}
	if err := fsutil.WriteJSONAtomic(filepath.Join(dir, "team-context.json"), book, 0600); err != nil {
		t.Fatal(err)
	}

	got := crewShareWatchHints("owner", "team")
	want := map[string]string{
		"slack":  "#alerts",
		"github": "example/alpha",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("crewShareWatchHints(owner, team) = %#v, want %#v", got, want)
	}

	for name, tc := range map[string]struct{ user, project string }{
		"outsider":        {"outsider", "team"},
		"disabled":        {"disabled", "team"},
		"unknown project": {"owner", "missing"},
		"empty user":      {"", "team"},
		"empty project":   {"owner", ""},
	} {
		if res := crewShareWatchHints(tc.user, tc.project); len(res) != 0 {
			t.Fatalf("%s: got %#v, want empty", name, res)
		}
	}
}
