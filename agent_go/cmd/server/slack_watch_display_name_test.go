package server

import (
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

// #8894: a Slack watch saved with a raw channel ID as its label showed "C08…" in the chat.
func TestSlackWatchDisplayLabelNeverRawID(t *testing.T) {
	var api *StreamingAPI
	named := &conditiontrigger.ReplyWait{Source: conditiontrigger.ReplySourceSlack, TargetID: "C0EXAMPLE1", Label: "#team-updates"}
	if got := api.slackWatchDisplayLabel("owner", named); got != "#team-updates" {
		t.Fatalf("real name should be kept, got %q", got)
	}
	for _, target := range []string{"C0EXAMPLE1", "D0EXAMPLE1"} {
		raw := &conditiontrigger.ReplyWait{Source: conditiontrigger.ReplySourceSlack, TargetID: target, Label: target}
		if got := api.slackWatchDisplayLabel("owner", raw); got == "" || strings.Contains(got, target) {
			t.Fatalf("raw ID label for %s should become a plain place name, got %q", target, got)
		}
	}
}
