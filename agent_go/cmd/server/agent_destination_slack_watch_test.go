package server

import (
	"errors"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

// #8433: only a verified, paused copy may take over an idle source. Even if
// the enable response is lost, don't start another poller on a retry.
func TestSlackHandoffSinglePoller(t *testing.T) {
	for _, tc := range []struct {
		name            string
		pauses, enables int
		success         bool
	}{
		{"account_mismatch", 0, 0, false}, {"stale_cursor", 0, 0, false}, {"failed_pause", 1, 0, false}, {"lost_response", 1, 1, false}, {"paused", 0, 0, true}, {"ready", 1, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &conditiontrigger.ReplyWait{Source: conditiontrigger.ReplySourceSlack, Ongoing: true, ChatKey: "source:chat:old", ConnectionID: "local", SessionID: "old", TargetID: "C12345678", SinceTS: "1700000000.000001", Preview: "private", SkipBots: true, CustomRule: "draft"}
			s := productschedule.Schedule{ID: "watch", Enabled: tc.name != "paused", Condition: &conditiontrigger.Config{ReplyWait: w, Target: conditiontrigger.Target{Kind: "agent", ChatID: "old", Message: "summarize"}}}
			if !portableSlackWatch(s) {
				t.Fatal("ongoing watch missing")
			}
			plan := &continueOnlinePlan{}
			row := plan.option("Slack Watchers", slackWatchKind, s.ID, "test", "")
			if row.Selected || !plan.chooseReview(map[string]bool{row.ID: true}) || !plan.wants(slackWatchKind, s.ID) {
				t.Fatal("watch must be opt-in")
			}
			const cursor = "1700000001.000001"
			var staged apicontract.ConditionTrigger
			var request string
			pauses, enables := 0, 0
			post := func(args map[string]any) (apicontract.ConditionTrigger, error) {
				trigger := args["trigger"].(map[string]any)
				if args["action"] == "create" {
					if request != "" {
						if request != args["request_id"] {
							t.Fatal("retry changed idempotency key")
						}
						return staged, errors.New("already active")
					}
					request = args["request_id"].(string)
					copy := trigger["reply_wait"].(conditiontrigger.ReplyWait)
					if trigger["enabled"] != false || copy.ChatKey != "" || copy.SessionID != "" || copy.ConnectionID != "" || copy.Preview != "" || copy.SinceTS != cursor || !copy.SkipBots || copy.CustomRule != w.CustomRule {
						t.Fatal("incorrect staged config")
					}
					copy.ChatKey, copy.SessionID, copy.ConnectionID = "project"+codeChatSideMarker+"new", "new-session", "remote"
					if tc.name == "stale_cursor" {
						copy.SinceTS = w.SinceTS
					}
					staged = apicontract.ConditionTrigger{ID: "remote", Revision: "rev", ReplyWait: conditionReplyWaitContract(&copy), Target: apicontract.ConditionTarget{Kind: "agent", ChatID: "new", Message: "summarize"}}
					return staged, nil
				}
				if pauses != 1 || trigger["enabled"] != true || args["expected_revision"] != "rev" || args["id"] != "remote" {
					t.Fatal("enabled before confirmed pause or wrong revision")
				}
				enables++
				staged.Enabled = true
				if tc.name == "lost_response" {
					return staged, errors.New("timeout")
				}
				return staged, nil
			}
			move := func() error {
				_, err := stageSlackWatch(s, "project", "new", cursor, post, func(apicontract.ConditionTrigger) bool { return tc.name != "account_mismatch" }, func() bool { pauses++; return tc.name != "failed_pause" })
				return err
			}
			if (move() == nil) != tc.success {
				t.Fatal("unexpected transfer result")
			}
			if tc.name == "lost_response" && move() == nil {
				t.Fatal("uncertain enable should require reconciliation")
			}
			if pauses != tc.pauses || enables != tc.enables || w.ConnectionID != "local" {
				t.Fatalf("pauses=%d enables=%d", pauses, enables)
			}
			w.Ongoing = false
			if portableSlackWatch(s) {
				t.Fatal("one-shot wait offered")
			}
		})
	}
}
