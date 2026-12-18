package server

import (
	"context"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// Online Agents v1 §9: a place sender (Slack) matches an AgentWorks person by email first, then by a connected account
// ID, then by a manual match. Email wins a conflict.
func TestPlaceSenderMatchOrder(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	withMemoryUserDirectory(t, `{"users":[{"id":"ana","username":"ana","role":"member","email":"ana@example.com"},{"id":"ben","username":"ben","role":"member","email":"ben@example.com"},{"id":"cy","username":"cy","role":"member","email":"cy@example.com"},{"id":"gone","username":"gone","role":"member","disabled":true}]}`)
	ctx := context.Background()
	recordConnectedPlaceID("slack", "U1", "ben")
	if err := savePlaceMapping(ctx, "ana", "slack", "U1", "cy"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ email, who, method string }{
		{"ana@example.com", "ana", "email"},
		{"", "ben", "connected_id"},
	} {
		if who, method := resolvePlaceSender(ctx, "slack", "U1", c.email); who != c.who || method != c.method {
			t.Fatalf("email %q: got %s/%s, want %s/%s", c.email, who, method, c.who, c.method)
		}
	}
	recordConnectedPlaceID("slack", "U1", "")
	if who, method := resolvePlaceSender(ctx, "slack", "U1", ""); who != "cy" || method != "manual" {
		t.Fatalf("manual: got %s/%s", who, method)
	}
	if who, _ := resolvePlaceSender(ctx, "slack", "U9", ""); who != "" {
		t.Fatalf("unknown sender matched %s", who)
	}
	if err := savePlaceMapping(ctx, "ana", "slack", "U2", "gone"); err == nil {
		t.Fatal("matched a sender to an inactive account")
	}
	// Flag off (customer servers): email only, as before v1.
	t.Setenv(featureflags.RingEnv, featureflags.RingCustomer)
	if who, _ := resolvePlaceSender(ctx, "slack", "U1", ""); who != "" {
		t.Fatalf("flag off: manual match used for %s", who)
	}
	if who, _ := resolvePlaceSender(ctx, "slack", "U1", "ana@example.com"); who != "ana" {
		t.Fatalf("flag off: email match = %q", who)
	}
}

// Access rule: a Slack sender matched to the agent's owner (by connected ID or a manual match) is still someone else on
// the bot route. Only the signed-in owner may change the agent's instructions, limits or sharing.
func TestBotRouteSenderMatchedToOwnerIsNotOwner(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"member"}]}`)
	if err := savePlaceMapping(context.Background(), "owner", "slack", "U1", "owner"); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner", Provider: "bot_route"})
	asker, _, _, _, ok := askerIsNotAgentOwner(ctx, &QueryRequest{BotPlatform: "slack", BotUserID: "U1"}, "owner", "owner")
	if !ok || asker != "slack:U1" {
		t.Fatalf("asker=%q other=%t, want slack:U1 treated as someone else", asker, ok)
	}
}

// With a per-person line set, a sender nobody can match is no longer skipped: they get the general rule.
func TestUnmatchedSenderGetsGeneralRule(t *testing.T) {
	a := crewTeamRegisteredAgent{Rule: crewTeamAgentRule{WhenOthersAsk: "Be brief.", WhenAsks: map[string]string{"ana": "Ana gets detail."}}}
	run := func() slackMsg {
		msgs := []slackMsg{{UID: "U2", Text: "hi"}}
		applyWatchRules(a, msgs, func(string) string { return "" })
		return msgs[0]
	}
	t.Setenv(featureflags.RingEnv, "")
	if m := run(); m.smartSkip != "sender_unresolved" {
		t.Fatalf("flag off: skip = %q", m.smartSkip)
	}
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	if m := run(); m.smartSkip != "" || m.smartGuidance != a.Rule.forAsker("") {
		t.Fatalf("flag on: skip=%q guidance=%q", m.smartSkip, m.smartGuidance)
	}
}
