package server

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/workproduct"
)

func TestParseLearnSlashCommand(t *testing.T) {
	cases := []struct {
		query   string
		matched bool
		extra   string
	}{
		{"/learn", true, ""},
		{"  /LEARN  ", true, ""},
		{"/learn always use --rebase", true, "always use --rebase"},
		{"/learn\nkeep it short", true, "keep it short"},
		{"/learning something", false, ""},
		{"/learn-more", false, ""},
		{"please /learn this", false, ""},
		{"", false, ""},
	}
	for _, tc := range cases {
		matched, extra := parseLearnSlashCommand(tc.query)
		if matched != tc.matched || extra != tc.extra {
			t.Errorf("parseLearnSlashCommand(%q) = (%v, %q), want (%v, %q)", tc.query, matched, extra, tc.matched, tc.extra)
		}
	}
}

func TestRenderLearnCommandPrompt(t *testing.T) {
	tmpl := workproduct.LearnCommandPrompt()
	if tmpl == "" {
		t.Fatal("LearnCommandPrompt returned empty string")
	}
	withoutCtx := renderLearnCommandPrompt(tmpl, "")
	if strings.Contains(withoutCtx, "{{context}}") || strings.Contains(withoutCtx, "What I want to learn") {
		t.Fatalf("expected empty context line to be dropped, got %q", withoutCtx)
	}
	if !strings.HasPrefix(withoutCtx, learnCommandExpandedPrefix) {
		t.Fatalf("expected expanded prefix %q, got %q", learnCommandExpandedPrefix, withoutCtx)
	}
	withCtx := renderLearnCommandPrompt(tmpl, "always quote paths")
	if !strings.Contains(withCtx, "always quote paths") || strings.Contains(withCtx, "{{context}}") {
		t.Fatalf("expected context substituted, got %q", withCtx)
	}
}

func TestApplyLearnCommandExpandsGuardsAndLogsWithoutContent(t *testing.T) {
	var buf bytes.Buffer
	origOut := log.Writer()
	origFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(origOut)
		log.SetFlags(origFlags)
	}()

	ctx := context.Background()
	secretPhrase := "TOP_SECRET_NEVER_LOG_ME"
	req := &QueryRequest{Query: "/learn " + secretPhrase}
	if !applyLearnCommand(ctx, req, workproduct.ProfileID, "sess-1", "alice", "proj-1", true, "") {
		t.Fatal("expected /learn to expand on maintainer typed turn")
	}
	if !strings.HasPrefix(req.Query, learnCommandExpandedPrefix) || !strings.Contains(req.Query, secretPhrase) {
		t.Fatalf("expected expanded learn prompt with context, got %q", req.Query)
	}
	if isSlashCommandQuery(req.Query) {
		t.Fatal("expanded /learn prompt must no longer start with a slash")
	}
	logged := buf.String()
	if !strings.Contains(logged, "[LEARN] trigger=manual target=auto outcome=started reason=slash_command_with_context session=sess-1 user=alice project=proj-1") {
		t.Fatalf("unexpected [LEARN] log: %q", logged)
	}
	if strings.Contains(logged, secretPhrase) {
		t.Fatalf("[LEARN] log leaked user content: %q", logged)
	}

	// Teammates' Asks, Slack/bot messages, agent messages, schedules, and non-maintainers
	// must NEVER trigger raw `/learn` or mutate req.Query.
	blockedCases := []struct {
		name         string
		ctx          context.Context
		req          QueryRequest
		crewOwned    bool
		othersAsking string
		wantReason   string
	}{
		{
			name:         "non_maintainer",
			ctx:          ctx,
			req:          QueryRequest{Query: "/learn " + secretPhrase},
			crewOwned:    false,
			othersAsking: "",
			wantReason:   "not_maintainer",
		},
		{
			name:         "teammate_ask_prefix",
			ctx:          ctx,
			req:          QueryRequest{Query: "/learn " + secretPhrase},
			crewOwned:    true,
			othersAsking: "[When others ask]",
			wantReason:   "teammate_ask",
		},
		{
			name:         "teammate_shared_sender",
			ctx:          ctx,
			req:          QueryRequest{Query: "/learn " + secretPhrase, SharedAgentSender: "bob"},
			crewOwned:    true,
			othersAsking: "",
			wantReason:   "teammate_ask",
		},
		{
			name:         "slack_text",
			ctx:          ctx,
			req:          QueryRequest{Query: "/learn " + secretPhrase, BotPlatform: "slack"},
			crewOwned:    true,
			othersAsking: "",
			wantReason:   "bot_channel",
		},
		{
			name:         "agent_message",
			ctx:          ctx,
			req:          QueryRequest{Query: "/learn " + secretPhrase, AgentMessageInbox: "inbox-1"},
			crewOwned:    true,
			othersAsking: "",
			wantReason:   "agent_message",
		},
		{
			name:         "delivered_agent_message",
			ctx:          context.WithValue(ctx, deliveredAgentMessageKey{}, map[string]interface{}{"source": "agent_message"}),
			req:          QueryRequest{Query: "/learn " + secretPhrase},
			crewOwned:    true,
			othersAsking: "",
			wantReason:   "agent_message",
		},
		{
			name:         "schedule_trigger",
			ctx:          ctx,
			req:          QueryRequest{Query: "/learn " + secretPhrase, TriggeredBy: "schedule"},
			crewOwned:    true,
			othersAsking: "",
			wantReason:   "non_interactive_source",
		},
		{
			name:         "auto_notification",
			ctx:          ctx,
			req:          QueryRequest{Query: "/learn " + secretPhrase, IsAutoNotification: true},
			crewOwned:    true,
			othersAsking: "",
			wantReason:   "non_interactive_source",
		},
	}
	for _, tc := range blockedCases {
		buf.Reset()
		r := tc.req
		orig := r.Query
		if applyLearnCommand(tc.ctx, &r, workproduct.ProfileID, "sess-blocked", "bob", "proj-1", tc.crewOwned, tc.othersAsking) {
			t.Fatalf("%s: expected /learn not to trigger", tc.name)
		}
		if r.Query != orig {
			t.Fatalf("%s: expected query unchanged, got %q", tc.name, r.Query)
		}
		wantLog := "[LEARN] trigger=manual target=none outcome=skipped reason=" + tc.wantReason
		if !strings.Contains(buf.String(), wantLog) || strings.Contains(buf.String(), secretPhrase) {
			t.Fatalf("%s: expected log %q without secret, got %q", tc.name, wantLog, buf.String())
		}
	}

	// Composer-expanded /learn logs once without modifying maintainer query, and refuses unauthorized turns.
	buf.Reset()
	expanded := renderLearnCommandPrompt(workproduct.LearnCommandPrompt(), "")
	compReq := &QueryRequest{Query: expanded}
	if applyLearnCommand(ctx, compReq, workproduct.ProfileID, "sess-3", "alice", "proj-1", true, "") {
		t.Fatal("composer-expanded maintainer /learn should keep query intact")
	}
	if compReq.Query != expanded {
		t.Fatal("composer-expanded maintainer query unexpectedly mutated")
	}
	if !strings.Contains(buf.String(), "[LEARN] trigger=manual target=auto outcome=started reason=composer_command") {
		t.Fatalf("expected composer_command [LEARN] log, got %q", buf.String())
	}

	buf.Reset()
	compAsk := &QueryRequest{Query: expanded}
	if !applyLearnCommand(ctx, compAsk, workproduct.ProfileID, "sess-4", "bob", "proj-1", false, "") {
		t.Fatal("composer-expanded /learn on non-maintainer turn should be refused")
	}
	if compAsk.Query != learnReadOnlyRefusalPrompt {
		t.Fatalf("expected refusal prompt on non-maintainer composer /learn, got %q", compAsk.Query)
	}
	if !strings.Contains(buf.String(), "[LEARN] trigger=manual target=none outcome=refused reason=not_maintainer") {
		t.Fatalf("expected refused log for non-maintainer composer /learn, got %q", buf.String())
	}
}
