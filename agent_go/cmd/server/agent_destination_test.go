package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/projectactions"
)

// #7535: a teammate's job, a workflow or a dedicated chat is not part of
// the owner's move, even if the saved source tab matches.
func TestDestinationInventoryOnlySourceChat(t *testing.T) {
	chat := "p" + codeChatSideMarker + "a"
	native := &conditiontrigger.Config{Target: conditiontrigger.Target{Kind: "agent"}, GitHubPR: &conditiontrigger.GitHubPR{ChatKey: chat}}
	script := &conditiontrigger.Config{Target: conditiontrigger.Target{Kind: "agent", ChatID: "a"}}
	job := productScheduleJob{UserID: "owner", ProjectID: "p"}
	job.Profile.ID = crewProfileID
	var matches []productScheduleJob
	for _, s := range []productschedule.Schedule{
		{ChatKey: chat, Enabled: true},
		{Condition: native},
		{Condition: script, Enabled: true},
		{ChatKey: chat, Isolated: true},
		{ChatKey: chat, WorkflowID: "flow"},
		{ChatKey: "p" + codeChatSideMarker + "b"},
		{ChatKey: chat, Condition: &conditiontrigger.Config{Target: conditiontrigger.Target{Kind: "function"}}},
	} {
		job.Schedule = s
		if destinationJobTargetsChat(job, "owner", "p", chat) {
			matches = append(matches, job)
		}
		if destinationJobTargetsChat(job, "other", "p", chat) || destinationJobTargetsChat(job, "owner", "p", "p") {
			t.Fatal("another person's or main chat got the job")
		}
	}
	if got := chatAutomationInventory(matches); got.Schedules != 1 || got.PausedWatchers != 1 || got.Watchers != 1 || got.PausedSchedules != 0 {
		t.Fatalf("wrong chat inventory: %+v", got)
	}
}

// A provider being offered is not proof of the same account. Neither local
// nor remote account identifiers belong in the plan passed to the agent.
func TestDestinationProviderIsNotAccountMatch(t *testing.T) {
	needs := requirementsFromChat(ProductConversationRecord{Provider: "codex-cli", ConnectionID: "private-source"})
	place := aiPlaceView{Reachable: true, Tools: []aiPlaceToolView{
		{Provider: "claude-code", State: "yours"},
		{Provider: "codex-cli", State: "company", AccountID: "private-target"},
	}}
	report := agentDestinationReport{Source: needs, ProviderState: destinationProviderState(place, needs.Provider)}
	data, err := json.Marshal(report)
	if err != nil || strings.Contains(string(data), "private-") || report.SameAccountVerified || report.ProviderState != "company" {
		t.Fatal("incorrect destination scope")
	}
	place.Reachable = false
	if destinationProviderState(place, needs.Provider) != "unreachable" {
		t.Fatal("stale provider advertised while offline")
	}
}

// #7535: moving a chat must not switch between personal and company billing
// or select an unrelated login of the same provider.
func TestDestinationAccountRoute(t *testing.T) {
	yes := true
	needs := agentRequirements{Provider: "codex-cli", Model: "chosen"}
	company := providerAccountView{ProviderConnection: ProviderConnection{ID: "global:codex-cli", Provider: needs.Provider}, Relation: "server", Usable: true, Configured: &yes}
	personal := providerAccountView{ProviderConnection: ProviderConnection{ID: "own-login", Provider: needs.Provider, AuthMethod: providerAuthServerLogin}, Relation: "own", Usable: true, Configured: &yes}
	other := personal
	other.AuthMethod = "cli_login"
	blocked := personal
	blocked.AllowedModels = []string{"different"}
	unknown := company
	unknown.Configured = nil
	for _, tc := range []struct {
		route        string
		views        []providerAccountView
		want, reason string
	}{
		{"company", []providerAccountView{other, company}, company.ID, "same_server_route"},
		{"personal", []providerAccountView{company, other, personal}, personal.ID, "same_server_route"},
		{"company", []providerAccountView{company, personal}, "", "route_changed"},
		{"personal", []providerAccountView{company, other}, "", "account_missing"},
		{"personal", []providerAccountView{blocked}, "", "model_not_allowed"},
		{"company", []providerAccountView{unknown}, "", "not_verified"},
		{"", []providerAccountView{company, personal}, "", "no_shared_route"},
	} {
		if id, reason := matchDestinationAccount(tc.route, needs, tc.views); id != tc.want || reason != tc.reason {
			t.Errorf("route %s want %s, got %s / %s", tc.route, tc.reason, id, reason)
		}
	}
}

// No duplicate runs: the remote clock cannot start until the old one stops.
func TestDestinationTimerCutover(t *testing.T) {
	for _, mode := range []string{"active", "paused", "wrong_chat", "pause_failed", "lost_reply", "workflow", "wrong_workflow"} {
		t.Run(mode, func(t *testing.T) {
			s := productschedule.Schedule{ID: "source", Name: "Daily", Enabled: mode != "paused", CronExpression: "0 9 * * *", Timezone: "Asia/Kolkata", Messages: []string{"Check"}}
			tab, wf, key := "tab", "", "target"+codeChatSideMarker+"tab"
			if mode == "workflow" || mode == "wrong_workflow" {
				tab, wf, key = "", "installed", ""
				// #7858: workflow-owned timers are separate from project jobs.
				var ok bool
				s, ok = appWorkflowTimer("source-id", WorkflowSchedule{ID: s.ID, Name: s.Name, Enabled: true, WorkshopMode: "run", CronExpression: s.CronExpression, Timezone: s.Timezone, Inputs: map[string]string{"region": "west"}}, time.Now())
				if !ok {
					t.Fatal("workflow timer missing from app review")
				}
			}
			paused, enabled := false, false
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reply := ScheduledJobResponse{WorkflowID: "target", ChatKey: key, TargetWorkflowID: wf, Inputs: s.Inputs, ID: "remote", Messages: s.Messages, CronExpression: s.CronExpression, Timezone: s.Timezone}
				switch r.URL.Path {
				case "/api/scheduler/jobs":
					var in CreateScheduleRequest
					if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Enabled || in.ChatID != tab || in.TargetWorkflowID != wf || in.ProductProjectID != "target" || in.Timezone != s.Timezone || in.CronExpression != s.CronExpression {
						t.Error("not staged paused in the selected target")
					}
					if mode == "wrong_workflow" {
						reply.TargetWorkflowID = "unrelated"
					}
					if mode == "wrong_chat" {
						reply.ChatKey = "another"
					}
				case "/api/scheduler/jobs/remote/enable":
					if !paused {
						t.Error("both timers could run")
					}
					enabled, reply.Enabled = true, true
					if mode == "lost_reply" {
						w.WriteHeader(504)
						return
					}
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
				}
				_ = json.NewEncoder(w).Encode(reply)
			}))
			defer remote.Close()
			_, err := stageAppTimer(context.Background(), "owner", desktopConnection{Server: remote.URL}, "target", tab, wf, s, func() bool { paused = mode != "pause_failed"; return paused })
			if (err == nil) != (mode == "active" || mode == "paused" || mode == "workflow") || enabled != (mode == "active" || mode == "lost_reply" || mode == "workflow") || paused != enabled {
				t.Fatalf("mode=%s paused=%t enabled=%t err=%v", mode, paused, enabled, err)
			}
		})
	}
}

func TestPRWatcherMoveBindsDestinationBeforePause(t *testing.T) {
	for _, mode := range []string{"match", "different_login", "different_head", "wrong_chat", "paused"} {
		t.Run(mode, func(t *testing.T) {
			original := conditiontrigger.GitHubPR{Login: "author", ConnectionID: "source-id", ChatKey: "source-chat", SessionID: "source-session", Worktree: "source-path", Repository: "example/repo", Number: 1, Mode: "checks", HeadSHA: "commit"}
			s := productschedule.Schedule{ID: "one", Name: "status", Enabled: mode != "paused", Condition: &conditiontrigger.Config{GitHubPR: &original, Target: conditiontrigger.Target{Kind: "agent"}}}
			paused, enabled := false, false
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var args map[string]any
				if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
					t.Error(err)
					return
				}
				data, _ := json.Marshal(args)
				if strings.Contains(string(data), "source-") || strings.Contains(string(data), "author") || strings.Contains(string(data), "commit") {
					t.Error("sent a local binding")
				}
				if args["action"] == "update" {
					if !paused || args["expected_revision"] != "rev" || args["id"] != "dest-watch" {
						t.Error("unverified activation")
					}
					enabled = true
				} else if args["trigger"].(map[string]any)["enabled"] != false {
					t.Error("must stage paused")
				}
				got := original
				got.ChatKey = "dest" + codeChatSideMarker + "online"
				got.SessionID = "target-session"
				got.ConnectionID = "target-account"
				switch mode {
				case "different_login":
					got.Login = "other"
				case "different_head":
					got.HeadSHA = "different"
				case "wrong_chat":
					got.ChatKey = "different"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "dest-watch", "revision": "rev", "enabled": enabled, "github_pr": got})
			}))
			defer remote.Close()
			_, err := stagePRWatch(context.Background(), "owner", desktopConnection{Server: remote.URL}, "dest", "online", s, func() bool { paused = true; return true })
			if (err == nil) != (mode == "match" || mode == "paused") || paused != (mode == "match") || enabled != paused {
				t.Fatalf("paused=%t active=%t err=%v", paused, enabled, err)
			}
		})
	}
}

func TestDestinationTimerPreservesFutureOccurrences(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := productschedule.Schedule{Messages: []string{"Check"}, Timezone: "Asia/Kolkata", RunAt: "2026-01-01T00:15:00Z"}
	req, ok := destinationTimerRequest(s, now)
	if !ok || len(req.CalendarItems) != 1 || req.CalendarItems[0].Time != "05:45" || req.Enabled {
		t.Fatal("one-time instant was not staged in the source time zone")
	}
	s.RunAt = ""
	s.When = &projectactions.When{Timezone: "Asia/Kolkata", Dates: []projectactions.Date{{Date: "2026-01-01", Time: "05:45"}, {Date: "2026-01-02", Time: "05:45"}}}
	req, ok = destinationTimerRequest(s, now)
	svc, _ := newProductScheduleTestService(t, []string{"u1"})
	job, err := svc.Job(context.Background(), "u1", "product:family:checkin")
	if err != nil {
		t.Fatal(err)
	}
	job.Schedule = productschedule.Schedule{ID: "checkin", Timezone: req.Timezone, Messages: req.Messages, When: &projectactions.When{Timezone: req.Timezone, Dates: crewScheduleDates(req.CalendarItems)}}
	reply := svc.jobResponse(job, "_users/u1/Chats")
	if !ok || len(req.CalendarItems) != 2 || !stagedTimerMatches(req, reply) {
		t.Fatal("calendar dates were lost")
	}
	reply.CalendarItems = reply.CalendarItems[:1]
	if stagedTimerMatches(req, reply) {
		t.Fatal("a partial calendar must never pause the original")
	}
	if _, ok := destinationTimerRequest(s, now.Add(time.Hour)); ok {
		t.Fatal("past or pending date cannot be replayed")
	}
	s.When.Dates[1].Input = json.RawMessage(`{"messages":["different"]}`)
	if _, ok := destinationTimerRequest(s, now); ok {
		t.Fatal("a per-date override must not be dropped")
	}
}
