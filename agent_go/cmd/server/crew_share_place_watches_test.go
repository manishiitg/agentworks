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
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/projectactions"
)

// #8529, #8557: crewShareActivePlaces attributes only enabled ongoing owner watches and
// recurring [Share:<id>]-tagged schedules to their exact chat key (modern default/side chats
// and legacy main native watches), ignoring disabled, completed, expired, unrelated one-shot,
// and foreign-scoped jobs with no global fallback.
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
	defaultChat := crewOwnerDefaultChatKey("proj", "owner")

	jobs := []productScheduleJob{
		// Modern default ("main") chat: ongoing Slack watch, GitHub PR (ready), Personal Gmail.
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-slack-main", Name: "[Share:slack] Release questions", Enabled: true,
			Condition: &conditiontrigger.Config{
				ReplyWait: &conditiontrigger.ReplyWait{
					Source:  conditiontrigger.ReplySourceSlack,
					ChatKey: defaultChat,
					Ongoing: true,
				},
				Target: conditiontrigger.Target{Kind: "agent", ChatID: defaultChat[len("proj:chat:"):]},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-gh-pr", Enabled: true,
			Condition: &conditiontrigger.Config{
				GitHubPR: &conditiontrigger.GitHubPR{
					ChatKey:    defaultChat,
					Repository: "example/app",
					Number:     18,
					Mode:       "ready",
				},
				Target: conditiontrigger.Target{Kind: "agent", ChatID: defaultChat[len("proj:chat:"):]},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-gmail", Name: "[Share:gmail] Release emails", Enabled: true,
			Condition: &conditiontrigger.Config{
				CheckMode:      "inbox",
				EmailSource:    "personal_gmail",
				EmailAccountID: "g-own",
				Target:         conditiontrigger.Target{Kind: "agent", ChatID: defaultChat[len("proj:chat:"):]},
			},
		}),

		// Legacy main chat (bare project ID) with explicitly bound native Slack watch.
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-legacy-main-slack", Name: "[Share:slack] Legacy main", Enabled: true,
			Condition: &conditiontrigger.Config{
				ReplyWait: &conditiontrigger.ReplyWait{
					Source:  conditiontrigger.ReplySourceSlack,
					ChatKey: "proj",
					Ongoing: true,
				},
				Target: conditiontrigger.Target{Kind: "agent", ChatID: "proj"},
			},
		}),

		// Side chat proj:chat:t2: ongoing GitHub issue wait, Share-tagged PR checks watch,
		// recurring [Share:<id>] schedules (including Mac Gmail fallback), and scripted Linear watch.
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
			ID: "s-gmail-mac", Name: "[Share:gmail] Mac label check", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "proj:chat:t2",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-notion", Name: "[share:notion] Watch release notes", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "proj:chat:t2",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-gchat", Name: "[Share:google_chat] Launch room", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "proj:chat:t2",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-gdocs", Name: "[Share:google_docs] Launch checklist", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "proj:chat:t2",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-gsheets", Name: "[Share:google_sheets] Release tracker", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "proj:chat:t2",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-gcal", Name: "[Share:google_calendar] Release window", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "proj:chat:t2",
		}),

		// Side chat proj:chat:t3: Share-tagged PR checks watch and GitHub webhook event watch.
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-gh-tagged-checks", Name: "[Share:github] PR #42 checks", Enabled: true,
			Condition: &conditiontrigger.Config{
				GitHubPR: &conditiontrigger.GitHubPR{
					ChatKey:    "proj:chat:t3",
					Repository: "example/app",
					Number:     42,
					Mode:       "checks",
				},
				Target: conditiontrigger.Target{Kind: "agent", ChatID: "t3"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-gh-hook", Enabled: true,
			Condition: &conditiontrigger.Config{
				CheckMode:     "event",
				EventAuthMode: "github",
				Target:        conditiontrigger.Target{Kind: "agent", ChatID: "t3"},
			},
		}),

		// Must be ignored: unrelated one-shot waits/watches, one-time schedules, completed/disabled/expired,
		// non-owner, foreign project, non-agent, main/new/empty/isolated/workflow, and invalid/non-prefix tags.
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-oneshot-slack-reply", Name: "Wait for Alex reply", Enabled: true,
			Condition: &conditiontrigger.Config{
				ReplyWait: &conditiontrigger.ReplyWait{
					Source:    conditiontrigger.ReplySourceSlack,
					ChatKey:   "proj:chat:t3",
					SentID:    "1750000000.000100",
					ExpiresAt: now.Add(time.Hour).Unix(),
					Ongoing:   false,
				},
				Target: conditiontrigger.Target{Kind: "agent", ChatID: "t3"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-legacy-oneshot-slack", Enabled: true,
			Condition: &conditiontrigger.Config{
				SlackThread: &conditiontrigger.SlackThread{
					ChatKey:   "proj:chat:t3",
					SentTS:    "1750000000.000100",
					ExpiresAt: now.Add(time.Hour).Unix(),
				},
				Target: conditiontrigger.Target{Kind: "agent", ChatID: "t3"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-oneshot-gh-issue", Enabled: true,
			Condition: &conditiontrigger.Config{
				ReplyWait: &conditiontrigger.ReplyWait{
					Source:    conditiontrigger.ReplySourceGitHubIssue,
					ChatKey:   "proj:chat:t4",
					ExpiresAt: now.Add(time.Hour).Unix(),
					Ongoing:   false,
				},
				Target: conditiontrigger.Target{Kind: "agent", ChatID: "t4"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-untagged-pr-checks", Name: "Watch PR #99 checks", Enabled: true,
			Condition: &conditiontrigger.Config{
				GitHubPR: &conditiontrigger.GitHubPR{
					ChatKey:    "proj:chat:t4",
					Repository: "example/app",
					Number:     99,
					Mode:       "checks",
				},
				Target: conditiontrigger.Target{Kind: "agent", ChatID: "t4"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-once-gmail", Name: "[Share:gmail] One-time check", Enabled: true,
			Condition: &conditiontrigger.Config{
				Once:           true,
				CheckMode:      "inbox",
				EmailSource:    "personal_gmail",
				EmailAccountID: "g-own",
				Target:         conditiontrigger.Target{Kind: "agent", ChatID: "t4"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-completed-pr", Name: "[Share:github] Done PR", Enabled: true,
			Condition: &conditiontrigger.Config{
				GitHubPR: &conditiontrigger.GitHubPR{
					ChatKey:    "proj:chat:t4",
					Repository: "example/app",
					Number:     100,
					Mode:       "ready",
				},
				Target: conditiontrigger.Target{Kind: "agent", ChatID: "t4"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-onetime-runat", Name: "[Share:notion] One-time reminder", Enabled: true,
			RunAt: now.Add(time.Hour).UTC().Format(time.RFC3339), ChatKey: "proj:chat:t4",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-onetime-dates", Name: "[Share:linear] Saved one-time date", Enabled: true,
			When: &projectactions.When{Dates: []projectactions.Date{{Date: "2026-12-16", Time: "12:00"}}}, ChatKey: "proj:chat:t4",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-no-clock", Name: "[Share:google_docs] Missing cron", Enabled: true, ChatKey: "proj:chat:t4",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-disabled", Enabled: false,
			Condition: &conditiontrigger.Config{
				ReplyWait: &conditiontrigger.ReplyWait{Source: conditiontrigger.ReplySourceSlack, ChatKey: "proj:chat:t4", Ongoing: true},
				Target:    conditiontrigger.Target{Kind: "agent", ChatID: "t4"},
			},
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-expired", Enabled: true,
			Condition: &conditiontrigger.Config{
				ReplyWait: &conditiontrigger.ReplyWait{Source: conditiontrigger.ReplySourceSlack, ChatKey: "proj:chat:t4", Ongoing: true, ExpiresAt: now.Unix()},
				Target:    conditiontrigger.Target{Kind: "agent", ChatID: "t4"},
			},
		}),
		makeJob("teammate", "proj", productschedule.Schedule{
			ID: "s-other-user", Name: "[Share:slack] Teammate check", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "proj:chat:t4",
		}),
		makeJob("owner", "other", productschedule.Schedule{
			ID: "s-other-project", Name: "[Share:slack] Other project", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "other:chat:t1",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "w-foreign-bound", Enabled: true,
			Condition: &conditiontrigger.Config{
				ReplyWait: &conditiontrigger.ReplyWait{Source: conditiontrigger.ReplySourceSlack, ChatKey: "other:chat:t1", Ongoing: true},
				Target:    conditiontrigger.Target{Kind: "agent", ChatID: "t4"},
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
			ID: "s-empty-chat", Name: "[Share:linear] Global schedule", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-bare-project-sched", Name: "[Share:linear] Bare project schedule", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "proj",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-isolated", Name: "[Share:linear] Isolated schedule", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "proj:chat:t4", Isolated: true,
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-workflow", Name: "[Share:linear] Workflow clock", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "proj:chat:t4", WorkflowID: "wf-1",
		}),
		{
			UserID:    "owner",
			Profile:   agentprofiles.Profile{ID: "agentworks", Product: "agentworks"},
			ProjectID: "proj",
			Schedule:  productschedule.Schedule{ID: "s-non-crew", Name: "[Share:linear] Non-crew", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "proj:chat:t4"},
		},
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-mid-title", Name: "Notes about [Share:linear] later", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "proj:chat:t4",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-unsupported", Name: "[Share:team] Team tag", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "proj:chat:t4",
		}),
		makeJob("owner", "proj", productschedule.Schedule{
			ID: "s-untagged", Name: "Daily status check", Enabled: true, CronExpression: "*/30 * * * *", ChatKey: "proj:chat:t4",
		}),
	}

	isCompleted := func(job productScheduleJob) bool {
		return job.Schedule.ID == "w-completed-pr"
	}
	got := crewShareActivePlacesFromJobs("owner", "proj", jobs, now, isCompleted)
	want := map[string]map[string]bool{
		defaultChat: {
			"slack":  true,
			"github": true,
			"gmail":  true,
		},
		"proj": {
			"slack": true,
		},
		"proj:chat:t2": {
			"github":          true,
			"gmail":           true,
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
